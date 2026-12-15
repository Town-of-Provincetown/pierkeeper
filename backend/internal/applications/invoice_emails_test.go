package applications

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/errorreport"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type failingSendMailer struct{ err error }

func (f failingSendMailer) Send(_ context.Context, _ auth.Email) (string, error) {
	return "", f.err
}

func TestNormalizeSelectedInvoicesInput(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()

	t.Run("rejects empty selection", func(t *testing.T) {
		_, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{})
		var ie *SelectedInvoicesInputError
		if !errors.As(err, &ie) || ie.Field != "personIds" || ie.Error() == "" {
			t.Fatalf("got err=%v, want SelectedInvoicesInputError on personIds", err)
		}
	})

	t.Run("rejects both personIds and permitIds", func(t *testing.T) {
		_, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PersonIDs: []uuid.UUID{id1},
			PermitIDs: []uuid.UUID{id2},
		})
		var ie *SelectedInvoicesInputError
		if !errors.As(err, &ie) || ie.Field != "permitIds" {
			t.Fatalf("got err=%v, want SelectedInvoicesInputError on permitIds", err)
		}
	})

	t.Run("rejects nil UUID in selection", func(t *testing.T) {
		_, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PermitIDs: []uuid.UUID{id1, uuid.Nil},
		})
		var ie *SelectedInvoicesInputError
		if !errors.As(err, &ie) || ie.Field != "permitIds" {
			t.Fatalf("got err=%v, want SelectedInvoicesInputError on permitIds", err)
		}
	})

	t.Run("rejects negative skipSentWithinDays", func(t *testing.T) {
		neg := -1
		_, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PersonIDs:          []uuid.UUID{id1},
			SkipSentWithinDays: &neg,
		})
		var ie *SelectedInvoicesInputError
		if !errors.As(err, &ie) || ie.Field != "skipSentWithinDays" {
			t.Fatalf("got err=%v, want SelectedInvoicesInputError on skipSentWithinDays", err)
		}
	})

	t.Run("rejects note over 2000 runes", func(t *testing.T) {
		_, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PersonIDs: []uuid.UUID{id1},
			Note:      strings.Repeat("a", 2001),
		})
		var ie *SelectedInvoicesInputError
		if !errors.As(err, &ie) || ie.Field != "note" {
			t.Fatalf("got err=%v, want SelectedInvoicesInputError on note", err)
		}
	})

	t.Run("deduplicates IDs and applies defaults", func(t *testing.T) {
		got, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PersonIDs: []uuid.UUID{id1, id2, id1},
			Note:      "Reminder",
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.scope != selectedScopePeople || len(got.ids) != 2 || got.ids[0] != id1 || got.ids[1] != id2 {
			t.Fatalf("normalized ids = %+v", got)
		}
		if got.skipDays != 7 || got.override {
			t.Fatalf("defaults = skipDays:%d override:%v", got.skipDays, got.override)
		}
	})

	t.Run("respects permit scope, custom skip days, and override", func(t *testing.T) {
		days := 3
		override := true
		got, err := normalizeSelectedInvoicesInput(SelectedInvoicesInput{
			PermitIDs:            []uuid.UUID{id2, id2},
			SkipSentWithinDays:   &days,
			OverrideResendWindow: &override,
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.scope != selectedScopePermits || len(got.ids) != 1 || got.skipDays != 3 || !got.override {
			t.Fatalf("normalized = %+v", got)
		}
	})
}

func TestClassifySelectedInvoices(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-24 * time.Hour)
	old := now.Add(-10 * 24 * time.Hour)

	invA1 := uuid.New()
	invA2 := uuid.New()
	invRecent := uuid.New()
	invNoEmail := uuid.New()
	invPaid := uuid.New()
	invZeroOpen := uuid.New()
	invVoid := uuid.New()

	rows := []selectedInvoiceRow{
		{ID: invA1, Status: "open", HolderEmail: "Alice@Example.com", BalanceCents: 10000, LastSentAt: nil},
		// Duplicate invoice row should be deduplicated.
		{ID: invA1, Status: "open", HolderEmail: "Alice@Example.com", BalanceCents: 10000, LastSentAt: nil},
		// Same recipient (case-insensitive) with an older email outside the 7-day window.
		{ID: invA2, Status: "open", HolderEmail: "alice@example.com", BalanceCents: 5000, LastSentAt: &old},
		// Recently emailed within the 7-day window.
		{ID: invRecent, Status: "open", HolderEmail: "bob@example.com", BalanceCents: 7500, LastSentAt: &recent},
		// Missing email.
		{ID: invNoEmail, Status: "open", HolderEmail: "  ", BalanceCents: 2500},
		// Paid & zero-balance open & void.
		{ID: invPaid, Status: "paid", HolderEmail: "carol@example.com", BalanceCents: 0},
		{ID: invZeroOpen, Status: "open", HolderEmail: "dave@example.com", BalanceCents: 0},
		{ID: invVoid, Status: "void", HolderEmail: "eve@example.com", BalanceCents: 0},
	}

	got := classifySelectedInvoices(selectedScopePermits, rows, 7, false, now)
	if got.preview.Scope != selectedScopePermits ||
		got.preview.EligibleCount != 2 ||
		got.preview.UniqueRecipientCount != 1 ||
		got.preview.TotalBalanceCents != 15000 ||
		got.preview.ExcludedMissingEmailCount != 1 ||
		got.preview.ExcludedZeroBalanceCount != 2 ||
		got.preview.ExcludedVoidedCount != 1 ||
		got.preview.SkippedRecentlySentCount != 1 {
		t.Fatalf("preview mismatch: %+v", got.preview)
	}
	if len(got.eligibleIDs) != 2 || got.eligibleIDs[0] != invA1 || got.eligibleIDs[1] != invA2 {
		t.Fatalf("eligibleIDs = %+v", got.eligibleIDs)
	}

	// Overriding the resend window includes invRecent and counts Bob as a second unique recipient.
	overridden := classifySelectedInvoices(selectedScopePermits, rows, 7, true, now)
	if overridden.preview.EligibleCount != 3 ||
		overridden.preview.UniqueRecipientCount != 2 ||
		overridden.preview.TotalBalanceCents != 22500 ||
		overridden.preview.SkippedRecentlySentCount != 0 {
		t.Fatalf("overridden preview mismatch: %+v", overridden.preview)
	}

	// skipDays == 0 also disables the resend window.
	zeroDays := classifySelectedInvoices(selectedScopePermits, rows, 0, false, now)
	if zeroDays.preview.EligibleCount != 3 || zeroDays.preview.SkippedRecentlySentCount != 0 {
		t.Fatalf("zeroDays preview mismatch: %+v", zeroDays.preview)
	}
}

func TestSendMessageInlineDoesNotRecordOnMailerError(t *testing.T) {
	wantErr := errors.New("postmark: status 500")
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// store is nil: if recordSentEmail were called on error, this test would panic.
	// sendMessageInline returns the error to its caller without logging an ERROR line itself.
	s := &Service{mailer: failingSendMailer{err: wantErr}}
	id, err := s.sendMessageInline(
		context.Background(),
		uuid.New(),
		"boater@example.com",
		"Invoice 2026-0001",
		email.Message{Heading: "Invoice", Body: []string{"Due: $10.00"}},
		emailMeta{Kind: "invoice"},
		true,
		nil,
	)
	if !errors.Is(err, wantErr) || id != "" {
		t.Fatalf("want (%q, %v), got (%q, %v)", "", wantErr, id, err)
	}
	if strings.Contains(logBuf.String(), "level=ERROR") {
		t.Fatalf("sendMessageInline must not double-log ERROR: %s", logBuf.String())
	}

	// sendMessage (which discards errors) logs ERROR once on delivery failure, and never on blank recipient.
	s.sendMessage(context.Background(), uuid.New(), "  ", "Blank", email.Message{Heading: "Hi", Body: []string{"x"}}, emailMeta{Kind: "test"}, true)
	if strings.Contains(logBuf.String(), "level=ERROR") {
		t.Fatalf("blank recipient must not log ERROR: %s", logBuf.String())
	}
	s.sendMessage(context.Background(), uuid.New(), "boater@example.com", "Fail", email.Message{Heading: "Hi", Body: []string{"x"}}, emailMeta{Kind: "test"}, true)
	if got := strings.Count(logBuf.String(), "level=ERROR"); got != 1 {
		t.Fatalf("sendMessage logged ERROR %d times, want 1: %s", got, logBuf.String())
	}
}

func TestSendSelectedInvoicesSingleSentryReportOnMailerError(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var tid, holderID, invID uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('sentry-inv', 'Sentry Harbor') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		WITH ident AS (
			INSERT INTO identities (display_name, status) VALUES ('Sentry Boater', 'active') RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'sentry-boater@x.test', true FROM ident
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, id, 'sentry-boater@x.test', 'user', 'active' FROM ident RETURNING id
	`, tid).Scan(&holderID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO invoices (tenant_id, invoice_number, holder_user_id, status)
		VALUES ($1, 1, $2, 'open') RETURNING id
	`, tid, holderID).Scan(&invID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, invoice_id, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'manual', $3, 'Slip fee', 5000, '4000-MOORING', 'owed')
	`, tid, holderID, invID); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	tr := &sentry.MockTransport{}
	on, err := errorreport.Init(errorreport.Options{DSN: "https://public@example.invalid/1", Environment: "test", Transport: tr})
	if err != nil || !on {
		t.Fatalf("errorreport.Init = %v, %v", on, err)
	}
	t.Cleanup(func() { sentry.CurrentHub().BindClient(nil) })

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(errorreport.NewHandler(ctx, slog.NewTextHandler(&logBuf, nil), true)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	svc := NewService(store, failingSendMailer{err: errors.New("postmark: status 503")}, func(slug string) string {
		return "https://pierkeeper.test/" + slug
	}, billing.NewService(store))

	res, err := svc.SendSelectedInvoices(ctx, tid, uuid.Nil, "https://pierkeeper.test/sentry-inv", SelectedInvoicesInput{
		PersonIDs: []uuid.UUID{holderID},
	}, time.Now())
	if err != nil {
		t.Fatalf("SendSelectedInvoices returned err: %v", err)
	}
	if res.Failed != 1 || res.Sent != 0 {
		t.Fatalf("want failed=1 sent=0, got %+v", res)
	}
	if got := strings.Count(logBuf.String(), "level=ERROR"); got != 1 {
		t.Fatalf("expected exactly 1 ERROR log line, got %d:\n%s", got, logBuf.String())
	}
	if events := tr.Events(); len(events) != 1 {
		t.Fatalf("expected exactly 1 Sentry issue on delivery failure, got %d: %+v", len(events), events)
	}
	var emailRows int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM email_messages WHERE invoice_id = $1`, invID).Scan(&emailRows); err != nil {
		t.Fatal(err)
	}
	if emailRows != 0 {
		t.Fatalf("failed delivery recorded %d email_messages rows, want 0", emailRows)
	}

	// Best-effort SendInvoiceEmail wrapper also logs/reports exactly once on mailer error.
	if err := svc.SendInvoiceEmail(ctx, tid, invID, "https://pierkeeper.test/sentry-inv"); err == nil {
		t.Fatal("expected error from SendInvoiceEmail")
	}
	if got := strings.Count(logBuf.String(), "level=ERROR"); got != 2 {
		t.Fatalf("expected total 2 ERROR log lines (1 from SendSelectedInvoices + 1 from SendInvoiceEmail), got %d:\n%s", got, logBuf.String())
	}
	if events := tr.Events(); len(events) != 2 {
		t.Fatalf("expected total 2 Sentry issues, got %d", len(events))
	}
}
