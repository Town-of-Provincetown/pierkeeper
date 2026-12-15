package applications_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func emailsForRecipient(m *capMailer, to string) []auth.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.Email
	for _, e := range m.all {
		if e.To == to {
			out = append(out, e)
		}
	}
	return out
}

func TestProcessExpirationsRenewalEmailsPostGIS(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	// Create a renewable permit type (14-day grace) and a non-renewable permit type.
	var glID, renewTypeID, fixedTypeID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`SELECT id FROM gl_codes WHERE tenant_id = $1 AND code = '4000-MOORING' LIMIT 1`,
		f.tenant).Scan(&glID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, expiration_mode, renewable, renewal_grace_days, spatial_mode)
		 VALUES ($1, 'Kayak rack', 'kayak-rack', '', 0, $2, true, 'annual', 'billing_period', true, 14, 'none') RETURNING id`,
		f.tenant, glID).Scan(&renewTypeID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, expiration_mode, renewable, renewal_grace_days, spatial_mode)
		 VALUES ($1, 'Day pass', 'day-pass', '', 0, $2, true, 'annual', 'billing_period', false, 0, 'none') RETURNING id`,
		f.tenant, glID).Scan(&fixedTypeID))

	// Holder 1: has email address.
	var holder1ID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Jane Holder', 'active') RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'jane-renew@app.test', true FROM i)
		 INSERT INTO users (tenant_id, identity_id, email, role, status)
		 SELECT $1, id, 'jane-renew@app.test', 'user', 'active' FROM i RETURNING id`,
		f.tenant).Scan(&holder1ID))

	// Holder 2: phone-only customer without an email address.
	var holderNoEmailID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (phone, display_name, status) VALUES ('+15085550199', 'Phone Only', 'active') RETURNING id)
		 INSERT INTO users (tenant_id, identity_id, email, role, status)
		 SELECT $1, id, '', 'user', 'active' FROM i RETURNING id`,
		f.tenant).Scan(&holderNoEmailID))

	term1End := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	term1Start := time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC)

	// Permit 1: renewable, held by holder1, expires 2026-06-30.
	var p1ID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, period_start, period_end)
		 VALUES ($1, $2, $3, 'KR-101', 'active', $4, $5) RETURNING id`,
		f.tenant, renewTypeID, holder1ID, term1Start, term1End).Scan(&p1ID))

	// Permit 2: non-renewable, held by holder1, same period_end (must never receive renewal emails).
	var pFixedID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, period_start, period_end)
		 VALUES ($1, $2, $3, 'DP-201', 'active', $4, $5) RETURNING id`,
		f.tenant, fixedTypeID, holder1ID, term1Start, term1End).Scan(&pFixedID))

	// Permit 3: renewable, held by phone-only customer (must not fail the sweep).
	var pNoEmailID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, period_start, period_end)
		 VALUES ($1, $2, $3, 'KR-102', 'active', $4, $5) RETURNING id`,
		f.tenant, renewTypeID, holderNoEmailID, term1Start, term1End).Scan(&pNoEmailID))

	// 1. 31 days before expiry: outside renewalLeadDays (30) -> no emails sent.
	beforeLead := term1End.AddDate(0, 0, -31)
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, beforeLead); err != nil {
		t.Fatalf("sweep before lead: %v", err)
	}
	if got := len(emailsForRecipient(f.mailer, "jane-renew@app.test")); got != 0 {
		t.Fatalf("expected 0 emails 31 days before expiry, got %d", got)
	}

	// 2. 30 days before expiry (inside renewalLeadDays): sends ONE tracked renewal_notice.
	leadStart := term1End.AddDate(0, 0, -30)
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, leadStart); err != nil {
		t.Fatalf("sweep at lead start: %v", err)
	}
	sent := emailsForRecipient(f.mailer, "jane-renew@app.test")
	if len(sent) != 1 {
		t.Fatalf("expected 1 renewal_notice email, got %d", len(sent))
	}
	noticeMail := sent[0]
	if !noticeMail.Track {
		t.Error("renewal_notice email should enable provider tracking")
	}
	wantURL := "http://harbor.app/app/permits/" + p1ID.String()
	if !strings.Contains(noticeMail.HTMLBody, wantURL) || !strings.Contains(noticeMail.TextBody, wantURL) {
		t.Errorf("renewal_notice missing CTA URL %q", wantURL)
	}
	if !strings.Contains(noticeMail.HTMLBody, "#C8197C") {
		t.Errorf("renewal_notice CTA missing Chart magenta #C8197C")
	}
	if !strings.Contains(noticeMail.Subject, "Jun 30, 2026") {
		t.Errorf("renewal_notice subject %q should include formatted term date", noticeMail.Subject)
	}

	// Verify email_messages row recorded with kind='renewal_notice' and permit_id.
	var noticeMsgID uuid.UUID
	var noticeProviderID string
	must(f.superPool.QueryRow(ctx,
		`SELECT id, provider_message_id FROM email_messages WHERE permit_id = $1 AND kind = 'renewal_notice'`,
		p1ID).Scan(&noticeMsgID, &noticeProviderID))
	if noticeProviderID == "" {
		t.Fatal("expected non-empty provider_message_id on renewal_notice row")
	}

	// Verify webhook delivery/open/click tracking works on the renewal_notice row.
	at := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	for _, ev := range []applications.ProviderEmailEvent{
		{ProviderMessageID: noticeProviderID, Type: applications.EmailEventDelivered, OccurredAt: at},
		{ProviderMessageID: noticeProviderID, Type: applications.EmailEventOpened, OccurredAt: at.Add(time.Minute)},
		{ProviderMessageID: noticeProviderID, Type: applications.EmailEventClicked, OccurredAt: at.Add(2 * time.Minute), ClickedURL: wantURL},
	} {
		ok, err := f.svc.RecordProviderEmailEvent(ctx, ev)
		if err != nil || !ok {
			t.Fatalf("RecordProviderEmailEvent(%s): ok=%v err=%v", ev.Type, ok, err)
		}
	}
	var openCount, clickCount int
	must(f.superPool.QueryRow(ctx,
		`SELECT open_count, click_count FROM email_messages WHERE id = $1`, noticeMsgID).Scan(&openCount, &clickCount))
	if openCount != 1 || clickCount != 1 {
		t.Fatalf("tracking counts: open=%d click=%d, want 1, 1", openCount, clickCount)
	}

	// 3. Idempotency: running ProcessExpirations again on the same day AND later in the same
	// lead window sends NO duplicate renewal_notice.
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, leadStart); err != nil {
		t.Fatalf("sweep repeat same day: %v", err)
	}
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, term1End.AddDate(0, 0, -5)); err != nil {
		t.Fatalf("sweep later in lead window: %v", err)
	}
	if got := len(emailsForRecipient(f.mailer, "jane-renew@app.test")); got != 1 {
		t.Fatalf("idempotency failed: expected still 1 email, got %d", got)
	}

	// 4. Grace window (period_end < today <= graceEnd): sends ONE tracked renewal_warning.
	inGrace := term1End.AddDate(0, 0, 3)
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, inGrace); err != nil {
		t.Fatalf("sweep in grace: %v", err)
	}
	sent = emailsForRecipient(f.mailer, "jane-renew@app.test")
	if len(sent) != 2 {
		t.Fatalf("expected 2 emails (notice + warning), got %d", len(sent))
	}
	warningMail := sent[1]
	if !warningMail.Track {
		t.Error("renewal_warning email should enable provider tracking")
	}
	if !strings.Contains(warningMail.HTMLBody, wantURL) || !strings.Contains(warningMail.TextBody, wantURL) {
		t.Errorf("renewal_warning missing CTA URL %q", wantURL)
	}
	if !strings.Contains(warningMail.HTMLBody, "#C8197C") {
		t.Errorf("renewal_warning CTA missing Chart magenta #C8197C")
	}

	var warningCount int
	must(f.superPool.QueryRow(ctx,
		`SELECT count(*) FROM email_messages WHERE permit_id = $1 AND kind = 'renewal_warning'`,
		p1ID).Scan(&warningCount))
	if warningCount != 1 {
		t.Fatalf("expected 1 renewal_warning row in email_messages, got %d", warningCount)
	}

	// Idempotency in grace: running again sends no duplicate warning.
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, term1End.AddDate(0, 0, 10)); err != nil {
		t.Fatalf("sweep repeat in grace: %v", err)
	}
	if got := len(emailsForRecipient(f.mailer, "jane-renew@app.test")); got != 2 {
		t.Fatalf("idempotency in grace failed: expected 2 emails, got %d", got)
	}

	// Phone-only permit produced zero email_messages rows and did not fail the sweep.
	var noEmailRows int
	must(f.superPool.QueryRow(ctx, `SELECT count(*) FROM email_messages WHERE permit_id = $1`, pNoEmailID).Scan(&noEmailRows))
	if noEmailRows != 0 {
		t.Fatalf("expected 0 email_messages for phone-only holder, got %d", noEmailRows)
	}

	// Non-renewable permit produced zero email_messages rows.
	var fixedRows int
	must(f.superPool.QueryRow(ctx, `SELECT count(*) FROM email_messages WHERE permit_id = $1`, pFixedID).Scan(&fixedRows))
	if fixedRows != 0 {
		t.Fatalf("expected 0 email_messages for non-renewable permit, got %d", fixedRows)
	}

	// 5. Next term: advancing period_end to 2027-06-30 allows a fresh notice and warning for the new term.
	term2End := time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC)
	_, err := f.superPool.Exec(ctx, `UPDATE permits SET period_start = $2, period_end = $3 WHERE id = $1`, p1ID, term1End, term2End)
	must(err)

	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, term2End.AddDate(0, 0, -10)); err != nil {
		t.Fatalf("sweep term 2 notice: %v", err)
	}
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, term2End.AddDate(0, 0, 2)); err != nil {
		t.Fatalf("sweep term 2 warning: %v", err)
	}
	if got := len(emailsForRecipient(f.mailer, "jane-renew@app.test")); got != 4 {
		t.Fatalf("expected 4 emails across two terms, got %d", got)
	}
	var totalNotice, totalWarning int
	must(f.superPool.QueryRow(ctx,
		`SELECT count(*) FROM email_messages WHERE permit_id = $1 AND kind = 'renewal_notice'`, p1ID).Scan(&totalNotice))
	must(f.superPool.QueryRow(ctx,
		`SELECT count(*) FROM email_messages WHERE permit_id = $1 AND kind = 'renewal_warning'`, p1ID).Scan(&totalWarning))
	if totalNotice != 2 || totalWarning != 2 {
		t.Fatalf("expected 2 renewal_notice and 2 renewal_warning rows, got %d, %d", totalNotice, totalWarning)
	}
}
