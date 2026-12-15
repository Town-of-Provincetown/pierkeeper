package compliance_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type memBlob struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memBlob) Put(_ context.Context, key string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objs[key] = b
	return err
}
func (m *memBlob) Get(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objs[key]
	if !ok {
		return nil, errors.New("absent")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (m *memBlob) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objs, key)
	return nil
}

type mailbox struct {
	mu   sync.Mutex
	sent []auth.Email
	fail bool // every send fails (the provider is down)
}

func (m *mailbox) Send(_ context.Context, e auth.Email) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return "", errors.New("provider down")
	}
	m.sent = append(m.sent, e)
	return "", nil
}
func (m *mailbox) take() []auth.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sent
	m.sent = nil
	return s
}

type fixture struct {
	svc        *compliance.Service
	super      *pgxpool.Pool
	blob       *memBlob
	mail       *mailbox
	arel, pete uuid.UUID
	clerk      uuid.UUID // an ordinary account
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)
	// Start from no records: migration 0102 adds the providers and records of November 2, 2026.
	if _, err := superPool.Exec(ctx, `DELETE FROM compliance_providers; DELETE FROM compliance_devices; DELETE FROM compliance_evidence; DELETE FROM compliance_offboarding`); err != nil {
		t.Fatal(err)
	}
	// The compliance emails are off until a super user turns them on (migration 0117). The
	// tests of the emails start with them on; TestEmailsSwitch tests the switch.
	if _, err := superPool.Exec(ctx, `INSERT INTO compliance_program (id, emails_enabled) VALUES (1, true) ON CONFLICT (id) DO UPDATE SET emails_enabled = true`); err != nil {
		t.Fatal(err)
	}
	f := &fixture{super: superPool, blob: &memBlob{objs: map[string][]byte{}}, mail: &mailbox{}}
	for _, p := range []struct {
		id    *uuid.UUID
		email string
		super bool
	}{{&f.arel, "arel@x.test", true}, {&f.pete, "pete@x.test", false}, {&f.clerk, "clerk@x.test", false}} {
		if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status, is_platform_admin, display_name) VALUES ('active',$2,$1) RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $1, true FROM i) SELECT id FROM i`,
			p.email, p.super).Scan(p.id); err != nil {
			t.Fatal(err)
		}
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	f.svc = compliance.NewService(db.NewStore(appPool), f.blob, f.mail, "https://console.test")
	f.svc.SetClock(func() time.Time { return time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC) })
	return f
}

func refused(t *testing.T, err error, status int, inMessage string) {
	t.Helper()
	var r *compliance.Refusal
	if !errors.As(err, &r) || r.Status != status || !strings.Contains(r.Message, inMessage) {
		t.Fatalf("want a %d refusal containing %q, got %v", status, inMessage, err)
	}
}

// A super user signs in and gets the platform's security emails: an account with only a
// phone cannot become one.
func TestSuperUserNeedsAnEmail(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	var phoneOnly uuid.UUID
	if err := f.super.QueryRow(ctx, `INSERT INTO identities (phone, display_name) VALUES ('+15085550142', 'Sam Fisher') RETURNING id`).Scan(&phoneOnly); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.SetSuperUser(ctx, arel, phoneOnly, true, nil)
	refused(t, err, 409, "Add an email to this account")
	var on bool
	if err := f.super.QueryRow(ctx, `SELECT is_platform_admin FROM identities WHERE id = $1`, phoneOnly).Scan(&on); err != nil || on {
		t.Fatalf("a phone-only account became a super user: %v %v", on, err)
	}
	if mail := f.mail.take(); len(mail) != 0 {
		t.Fatalf("no email may go out: %+v", mail)
	}
}

func TestSuperUserRules(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}

	// Arel is the only super user: cannot remove his own role, cannot be the last one removed.
	_, err := f.svc.SetSuperUser(ctx, arel, f.arel, false, nil)
	refused(t, err, 409, "your own super user role")
	_, err = f.svc.SetStatus(ctx, arel, f.arel, "deactivated", nil)
	refused(t, err, 409, "your own account")

	// Arel makes Pete a super user: Pete gets an email, the change is audited.
	p, err := f.svc.SetSuperUser(ctx, arel, f.pete, true, nil)
	if err != nil || !p.IsPlatformAdmin {
		t.Fatalf("grant: %+v %v", p, err)
	}
	mail := f.mail.take()
	if len(mail) != 1 || mail[0].To != "pete@x.test" || !strings.Contains(mail[0].TextBody, "You are now a super user") {
		t.Fatalf("grant email: %+v", mail)
	}
	var audits int
	if err := f.super.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action='platform.super_user.grant' AND actor_email='arel@x.test'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("grant audit: %d %v", audits, err)
	}
	// Granting again changes nothing and sends nothing.
	if _, err := f.svc.SetSuperUser(ctx, arel, f.pete, true, nil); err != nil || len(f.mail.take()) != 0 {
		t.Fatalf("second grant: %v", err)
	}

	// Pete is the backup: his role cannot be removed, his account cannot be deactivated.
	if _, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "Menantic Aviation LLC", ResponsibleID: &f.arel, BackupID: &f.pete}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SetSuperUser(ctx, arel, f.pete, false, nil)
	refused(t, err, 409, "backup")
	_, err = f.svc.SetStatus(ctx, arel, f.pete, "deactivated", nil)
	refused(t, err, 409, "backup")

	// Pete, now a super user, removes nothing of Arel's: Arel is the responsible person.
	pete := compliance.Actor{ID: f.pete, Email: "pete@x.test"}
	_, err = f.svc.SetSuperUser(ctx, pete, f.arel, false, nil)
	refused(t, err, 409, "responsible person")

	// An ordinary account can be deactivated and reactivated; a deactivated one cannot be promoted.
	if p, err := f.svc.SetStatus(ctx, arel, f.clerk, "deactivated", nil); err != nil || p.Status != "deactivated" {
		t.Fatalf("deactivate: %+v %v", p, err)
	}
	_, err = f.svc.SetSuperUser(ctx, arel, f.clerk, true, nil)
	refused(t, err, 409, "Reactivate")
	if p, err := f.svc.SetStatus(ctx, arel, f.clerk, "active", nil); err != nil || p.Status != "active" {
		t.Fatalf("reactivate: %+v %v", p, err)
	}
	_, err = f.svc.SetStatus(ctx, arel, f.clerk, "gone", nil)
	refused(t, err, 400, "active or deactivated")
	if _, err := f.svc.SetSuperUser(ctx, arel, uuid.New(), true, nil); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}

	// The list: the empty query lists every account; a query finds by email, and % is literal.
	all, err := f.svc.ListAccounts(ctx, "", "", 1)
	if err != nil || all.Total != 3 || len(all.Accounts) != 3 || all.PageSize != compliance.AccountsPageSize {
		t.Fatalf("every account: %+v %v", all, err)
	}
	if res, err := f.svc.ListAccounts(ctx, "", "super_users", 1); err != nil || res.Total != 2 {
		t.Fatalf("super users: %+v %v", res, err)
	}
	if res, err := f.svc.ListAccounts(ctx, "clerk", "", 1); err != nil || len(res.Accounts) != 1 || res.Accounts[0].Email != "clerk@x.test" {
		t.Fatalf("search: %+v %v", res, err)
	}
	if res, err := f.svc.ListAccounts(ctx, "%", "", 1); err != nil || res.Total != 0 {
		t.Fatalf("a literal %%: %+v %v", res, err)
	}
}

// A super user removes or blocks the program's backup or responsible person in one step: the
// request names the new person, and the server changes both in one transaction. Without a new
// person, the refusal names the field replacementId, so the page can ask for one.
func TestReplaceProgramPersonInOneStep(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	for _, id := range []uuid.UUID{f.pete, f.clerk} {
		if _, err := f.svc.SetSuperUser(ctx, arel, id, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "Menantic Aviation LLC", ResponsibleID: &f.arel, BackupID: &f.pete}); err != nil {
		t.Fatal(err)
	}
	roles, err := f.svc.ProgramRoles(ctx)
	if err != nil || roles[f.arel] != "responsible" || roles[f.pete] != "backup" || len(roles) != 2 {
		t.Fatalf("roles: %v %v", roles, err)
	}
	field := func(err error) string {
		var r *compliance.Refusal
		if !errors.As(err, &r) {
			return ""
		}
		return r.Field
	}
	backup := func() uuid.UUID {
		v, err := f.svc.Program(ctx)
		if err != nil || !v.Program.BackupIdentityID.Valid {
			t.Fatalf("program: %+v %v", v.Program, err)
		}
		return uuid.UUID(v.Program.BackupIdentityID.Bytes)
	}

	// No new person: the refusal asks for one, on the field replacementId.
	_, err = f.svc.SetSuperUser(ctx, arel, f.pete, false, nil)
	refused(t, err, 409, "Choose the new backup")
	if field(err) != "replacementId" {
		t.Fatalf("field: %q", field(err))
	}
	// Each choice that cannot hold the role is refused, and nothing changes.
	unknown := uuid.New()
	for _, c := range []struct {
		id   uuid.UUID
		want string
	}{{f.pete, "another active super user"}, {unknown, "another active super user"}, {f.arel, "two different people"}} {
		_, err = f.svc.SetSuperUser(ctx, arel, f.pete, false, &c.id)
		refused(t, err, 409, c.want)
		_, err = f.svc.SetStatus(ctx, arel, f.pete, "deactivated", &c.id)
		refused(t, err, 409, c.want)
	}
	if r, _ := f.svc.ListAccounts(ctx, "pete", "", 1); len(r.Accounts) != 1 || !r.Accounts[0].IsPlatformAdmin || r.Accounts[0].Status != "active" || backup() != f.pete {
		t.Fatalf("a refused change changed something: %+v", r.Accounts)
	}

	// Clerk is the new backup, and Pete loses the role, in one step. The audit log has both.
	if p, err := f.svc.SetSuperUser(ctx, arel, f.pete, false, &f.clerk); err != nil || p.IsPlatformAdmin {
		t.Fatalf("replace and remove: %+v %v", p, err)
	}
	if backup() != f.clerk {
		t.Fatalf("backup: %v", backup())
	}
	var audits int
	if err := f.super.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action IN ('compliance.program.replace','platform.super_user.revoke') AND actor_email='arel@x.test'`).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audit: %d %v", audits, err)
	}

	// Blocking works the same way: Pete, a super user again, becomes the backup and Clerk is blocked.
	if _, err := f.svc.SetSuperUser(ctx, arel, f.pete, true, nil); err != nil {
		t.Fatal(err)
	}
	if p, err := f.svc.SetStatus(ctx, arel, f.clerk, "deactivated", &f.pete); err != nil || p.Status != "deactivated" || backup() != f.pete {
		t.Fatalf("replace and block: %+v %v", p, err)
	}

	// The responsible person too: Pete removes Arel's role and names Clerk, active again.
	if _, err := f.svc.SetStatus(ctx, arel, f.clerk, "active", nil); err != nil {
		t.Fatal(err)
	}
	pete := compliance.Actor{ID: f.pete, Email: "pete@x.test"}
	_, err = f.svc.SetSuperUser(ctx, pete, f.arel, false, nil)
	refused(t, err, 409, "Choose the new responsible person")
	if _, err := f.svc.SetSuperUser(ctx, pete, f.arel, false, &f.clerk); err != nil {
		t.Fatal(err)
	}
	if roles, err := f.svc.ProgramRoles(ctx); err != nil || roles[f.clerk] != "responsible" || roles[f.pete] != "backup" || len(roles) != 2 {
		t.Fatalf("roles after: %v %v", roles, err)
	}
	// A replacement on a person with no role changes nothing in the program.
	if _, err := f.svc.SetSuperUser(ctx, pete, f.arel, true, &f.pete); err != nil {
		t.Fatal(err)
	}
}

func TestProgramAndReviews(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }

	_, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "  "})
	refused(t, err, 400, "legal entity")
	_, err = f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", ResponsibleID: &f.arel, BackupID: &f.arel})
	refused(t, err, 400, "different person")
	_, err = f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", BackupID: &f.clerk})
	refused(t, err, 400, "active super user")
	_, err = f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", AdoptedOn: day("2026-11-03")})
	refused(t, err, 400, "future")

	v, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "PierKeeper Inc.", ResponsibleID: &f.arel, AdoptedOn: day("2026-11-02")})
	if err != nil || v.Program.LegalEntity != "PierKeeper Inc." || !v.Program.AdoptedByIdentityID.Valid || uuid.UUID(v.Program.AdoptedByIdentityID.Bytes) != f.arel {
		t.Fatalf("save: %+v %v", v.Program, err)
	}

	_, err = f.svc.RecordReview(ctx, arel, compliance.ReviewInput{ReviewedOn: *day("2026-11-02"), NextReviewOn: *day("2027-12-01")})
	refused(t, err, 400, "once a year")
	_, err = f.svc.RecordReview(ctx, arel, compliance.ReviewInput{ReviewedOn: *day("2026-11-02"), NextReviewOn: *day("2027-11-02"), Answers: map[string]bool{"nope": true}})
	refused(t, err, 400, "Unknown review question")
	v, err = f.svc.RecordReview(ctx, arel, compliance.ReviewInput{ReviewedOn: *day("2026-11-02"), NextReviewOn: *day("2027-11-02"),
		Answers: map[string]bool{"program_text": true, "access": false}, Notes: "Seth's GitHub access to review."})
	if err != nil || len(v.Reviews) != 1 || v.Reviews[0].Notes != "Seth's GitHub access to review." {
		t.Fatalf("review: %+v %v", v.Reviews, err)
	}
	if !v.Program.NextReviewOn.Valid || v.Program.NextReviewOn.Time.Format("2006-01-02") != "2027-11-02" {
		t.Fatalf("next review: %+v", v.Program.NextReviewOn)
	}
}

func TestEvidence(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	on, _ := time.Parse("2006-01-02", "2026-11-02")
	pdf := []byte("%PDF-1.4 synthetic evidence")

	_, err := f.svc.CreateEvidence(ctx, arel, compliance.EvidenceInput{Requirement: "17.04(5)", Title: "x", RecordedOn: on, File: []byte{0x00, 0x01, 0x02}})
	refused(t, err, 400, "PDF")
	_, err = f.svc.CreateEvidence(ctx, arel, compliance.EvidenceInput{Title: "x", RecordedOn: on})
	refused(t, err, 400, "requirement")

	row, err := f.svc.CreateEvidence(ctx, arel, compliance.EvidenceInput{Requirement: "17.04(5)", Title: "FileVault on Arel's MacBook", RecordedOn: on, Filename: "filevault.pdf", File: pdf})
	if err != nil || row.ContentType != "application/pdf" || row.StorageKey == "" || row.RecordedByEmail != "arel@x.test" {
		t.Fatalf("create: %+v %v", row, err)
	}
	got, rc, err := f.svc.OpenEvidenceFile(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(b, pdf) || got.Filename != "filevault.pdf" {
		t.Fatalf("open: %q %+v", b, got)
	}
	note, err := f.svc.CreateEvidence(ctx, arel, compliance.EvidenceInput{Requirement: "17.03(2)(f)", Title: "Railway DPA signed", RecordedOn: on})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.OpenEvidenceFile(ctx, note.ID); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("an entry with no file: %v", err)
	}
	if err := f.svc.DeleteEvidence(ctx, arel, row.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.blob.objs) != 0 {
		t.Fatalf("the file stayed in the bucket: %d", len(f.blob.objs))
	}
	if err := f.svc.DeleteEvidence(ctx, arel, row.ID); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestReminders(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	if _, err := f.svc.SetSuperUser(ctx, arel, f.pete, true, nil); err != nil {
		t.Fatal(err)
	}
	f.mail.take()
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	// The program review is due in 30 days (2026-12-02).
	if _, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "Menantic Aviation LLC", ResponsibleID: &f.arel, BackupID: &f.pete,
		AdoptedOn: day("2026-11-02"), NextReviewOn: day("2026-12-02")}); err != nil {
		t.Fatal(err)
	}

	n, err := f.svc.SendReminders(ctx)
	if err != nil || n != 2 {
		t.Fatalf("first run: %d emails, %v", n, err)
	}
	mail := f.mail.take()
	to := map[string]bool{}
	for _, m := range mail {
		to[m.To] = true
		if !strings.Contains(m.TextBody, "Due soon: Yearly program review (due December 2, 2026). Review the program and record the review.") ||
			!strings.Contains(m.TextBody, "Open the Overview: https://console.test/admin/compliance") || !strings.Contains(m.HTMLBody, "<!DOCTYPE html>") {
			t.Fatalf("email body: %s", m.TextBody)
		}
	}
	if !to["arel@x.test"] || !to["pete@x.test"] {
		t.Fatalf("recipients: %v", to)
	}
	// The same day again: nothing new to say.
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 0 || len(f.mail.take()) != 0 {
		t.Fatalf("second run: %d %v", n, err)
	}
	// The due date: a new stage, a new email.
	f.svc.SetClock(func() time.Time { return time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC) })
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 2 {
		t.Fatalf("due date: %d %v", n, err)
	}
	f.mail.take()

	items, err := f.svc.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]compliance.State{}
	for _, it := range items {
		states[it.Key] = it.State
	}
	if states["program.review"] != compliance.StateDueSoon || states["program.people"] != compliance.StateOK || states["drill"] != compliance.StateMissing {
		t.Fatalf("overview: %v", states)
	}
}

// The Overview reads every kind of record: providers, devices, training, drills and evidence.
func TestOverviewReadsEveryRecord(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.super.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO compliance_providers (name, terms_state, next_review_on) VALUES ('Stripe','accepted','2026-11-20'), ('Railway','action_needed','2027-11-02')`)
	exec(`INSERT INTO compliance_devices (owner_identity_id, name, disk_encrypted, automatic_updates, firewall_on, malware_protection, checked_on, next_check_on)
		VALUES ($1, 'Arel''s Mac', false, false, true, false, '2026-11-02', '2027-11-02')`, f.arel)
	exec(`INSERT INTO compliance_training (identity_id, briefing_version, confirmed_at) VALUES ($1, '2026-11', '2026-11-02 12:00-05')`, f.arel)
	exec(`INSERT INTO compliance_incidents (kind, occurred_on, title) VALUES ('drill', '2025-11-01', 'Lost laptop drill')`)
	exec(`INSERT INTO compliance_evidence (requirement, title, recorded_on, next_review_on) VALUES ('17.04(5)', 'FileVault', '2026-11-01', '2026-11-03')`)

	items, err := f.svc.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]compliance.Item{}
	for _, it := range items {
		got[it.Title] = it
	}
	for title, want := range map[string]compliance.State{
		"Stripe: security terms":         compliance.StateDueSoon,
		"Railway: security terms":        compliance.StateMissing,
		"Arel's Mac: device check":       compliance.StateMissing,
		"arel@x.test: security briefing": compliance.StateOK,
		"Yearly incident drill":          compliance.StateLate, // the last drill was more than a year ago
		"FileVault":                      compliance.StateDueSoon,
	} {
		if it, ok := got[title]; !ok || it.State != want {
			t.Errorf("%s: %+v, want %s", title, it, want)
		}
	}
	if a := got["Arel's Mac: device check"].Action; a != "Fix Arel's Mac: turn on disk encryption, turn on automatic updates, turn on malware protection." {
		t.Errorf("device action: %q", a)
	}
}

// A failed send forgets the reminder, so the next run sends it.
func TestRemindersRetryAfterAFailedSend(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.mail.fail = true
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 0 {
		t.Fatalf("failed run: %d %v", n, err)
	}
	var marks int
	if err := f.super.QueryRow(ctx, `SELECT count(*) FROM compliance_reminders_sent`).Scan(&marks); err != nil || marks != 0 {
		t.Fatalf("a failed send kept %d marks: %v", marks, err)
	}
	f.mail.fail = false
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	mail := f.mail.take()
	if len(mail) != 1 || mail[0].To != "arel@x.test" || !strings.Contains(mail[0].Subject, "need you") || !strings.Contains(mail[0].HTMLBody, "Not done") {
		t.Fatalf("retry email: %+v", mail)
	}
}

func TestProviders(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }

	_, err := f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: " "})
	refused(t, err, 400, "provider's name")
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "X", Links: []compliance.Link{{Label: "DPA", URL: "http://insecure.test"}}})
	refused(t, err, 400, "https://")
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "X", Links: []compliance.Link{{Label: "", URL: "https://a.test"}}})
	refused(t, err, 400, "label")
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "X", ReviewedOn: day("2026-11-02"), NextReviewOn: day("2028-01-01")})
	refused(t, err, 400, "once a year")
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "X", ReviewedOn: day("2026-11-03")})
	refused(t, err, 400, "future")
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "X", Purpose: strings.Repeat("a", 5001)})
	refused(t, err, 400, "5000")

	row, err := f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "Postmark", Purpose: "Email", TermsAccepted: false,
		Links: []compliance.Link{{Label: "DPA", URL: "https://postmarkapp.com/dpa"}}, ReviewedOn: day("2026-11-02"), NextReviewOn: day("2027-11-02")})
	if err != nil || row.TermsState != "action_needed" || !strings.Contains(string(row.Links), "postmarkapp.com/dpa") {
		t.Fatalf("create: %+v %v", row, err)
	}
	_, err = f.svc.CreateProvider(ctx, arel, compliance.ProviderInput{Name: "Postmark"})
	refused(t, err, 409, "exists already")

	upd, err := f.svc.UpdateProvider(ctx, arel, row.ID, compliance.ProviderInput{Name: "Renamed", Purpose: "Transactional email", TermsAccepted: true,
		ReviewedOn: day("2026-11-02"), NextReviewOn: day("2027-11-02")})
	if err != nil || upd.Name != "Postmark" || upd.TermsState != "accepted" || upd.Purpose != "Transactional email" || string(upd.Links) != "[]" {
		t.Fatalf("update: %+v %v", upd, err)
	}
	if _, err := f.svc.UpdateProvider(ctx, arel, uuid.New(), compliance.ProviderInput{}); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("unknown provider: %v", err)
	}
	if rows, err := f.svc.ListProviders(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("list: %d %v", len(rows), err)
	}
}

func TestDevices(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	on, _ := time.Parse("2006-01-02", "2026-11-02")
	next := on.AddDate(1, 0, 0)
	in := compliance.DeviceInput{OwnerID: &f.arel, Name: "Arel's Mac", OperatingSystem: "macOS 26.5.1", DiskEncrypted: true,
		AutomaticUpdates: true, MalwareProtection: true, CheckedOn: on, NextCheckOn: next}

	bad := in
	bad.Name = ""
	_, err := f.svc.CreateDevice(ctx, arel, bad)
	refused(t, err, 400, "name for the computer")
	bad = in
	bad.OwnerID = nil
	_, err = f.svc.CreateDevice(ctx, arel, bad)
	refused(t, err, 400, "super user who uses")
	bad = in
	bad.OwnerID = &f.clerk
	_, err = f.svc.CreateDevice(ctx, arel, bad)
	refused(t, err, 400, "active super user")
	bad = in
	bad.NextCheckOn = on
	_, err = f.svc.CreateDevice(ctx, arel, bad)
	refused(t, err, 400, "after the last one")

	row, err := f.svc.CreateDevice(ctx, arel, in)
	if err != nil || row.FirewallOn || !row.DiskEncrypted {
		t.Fatalf("create: %+v %v", row, err)
	}
	in.FirewallOn = true
	upd, err := f.svc.UpdateDevice(ctx, arel, row.ID, in)
	if err != nil || !upd.FirewallOn {
		t.Fatalf("update: %+v %v", upd, err)
	}
	rows, err := f.svc.ListDevices(ctx)
	if err != nil || len(rows) != 1 || rows[0].OwnerEmail != "arel@x.test" {
		t.Fatalf("list: %+v %v", rows, err)
	}
	if _, err := f.svc.UpdateDevice(ctx, arel, uuid.New(), in); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("unknown device: %v", err)
	}
	if err := f.svc.DeleteDevice(ctx, arel, row.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteDevice(ctx, arel, row.ID); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestTraining(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	refused(t, f.svc.ConfirmTraining(ctx, arel, "2025-01"), 400, "briefing has changed")
	rows, err := f.svc.Training(ctx)
	if err != nil || len(rows) != 1 || rows[0].State != compliance.StateMissing || rows[0].DueOn != nil {
		t.Fatalf("before: %+v %v", rows, err)
	}
	if err := f.svc.ConfirmTraining(ctx, arel, compliance.BriefingVersion); err != nil {
		t.Fatal(err)
	}
	rows, err = f.svc.Training(ctx)
	if err != nil || rows[0].State != compliance.StateOK || rows[0].DueOn == nil || rows[0].ConfirmedOn == nil || !rows[0].DueOn.Equal(rows[0].ConfirmedOn.AddDate(1, 0, 0)) || rows[0].Version != compliance.BriefingVersion {
		t.Fatalf("after: %+v %v", rows, err)
	}
}

func TestOffboarding(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	on, _ := time.Parse("2006-01-02", "2026-11-02")
	_, err := f.svc.StartOffboarding(ctx, arel, compliance.OffboardingInput{StartedOn: on})
	refused(t, err, 400, "name of the person")
	_, err = f.svc.StartOffboarding(ctx, arel, compliance.OffboardingInput{PersonName: "Seth", StartedOn: on.AddDate(0, 0, 1)})
	refused(t, err, 400, "future")
	row, err := f.svc.StartOffboarding(ctx, arel, compliance.OffboardingInput{PersonName: "Seth Webster", PersonEmail: "seth@x.test", StartedOn: on})
	if err != nil || row.CompletedOn.Valid || !strings.Contains(string(row.Steps), `"github": "open"`) && !strings.Contains(string(row.Steps), `"github":"open"`) {
		t.Fatalf("start: %+v %v", row, err)
	}
	items, _ := f.svc.Overview(ctx)
	found := false
	for _, it := range items {
		found = found || (it.Key == "offboarding."+row.ID.String() && it.State == compliance.StateMissing)
	}
	if !found {
		t.Fatal("an open offboarding is not on the Overview")
	}

	_, err = f.svc.UpdateOffboarding(ctx, arel, row.ID, map[string]string{"github": "maybe"}, "")
	refused(t, err, 400, "open, done or not applicable")
	_, err = f.svc.UpdateOffboarding(ctx, arel, row.ID, map[string]string{"nope": "done"}, "")
	refused(t, err, 400, "Unknown step")
	part, err := f.svc.UpdateOffboarding(ctx, arel, row.ID, map[string]string{"github": "done"}, "Removed from the organization.")
	if err != nil || part.CompletedOn.Valid || part.Notes != "Removed from the organization." {
		t.Fatalf("partial: %+v %v", part, err)
	}
	all := map[string]string{}
	for _, st := range compliance.OffboardingSteps {
		all[st.Key] = compliance.StepNotApplicable
	}
	all["github"] = compliance.StepDone
	full, err := f.svc.UpdateOffboarding(ctx, arel, row.ID, all, "")
	if err != nil || !full.CompletedOn.Valid {
		t.Fatalf("complete: %+v %v", full, err)
	}
	if _, err := f.svc.UpdateOffboarding(ctx, arel, uuid.New(), all, ""); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if rows, err := f.svc.ListOffboarding(ctx); err != nil || len(rows) != 1 {
		t.Fatalf("list: %d %v", len(rows), err)
	}
}

func TestIncidents(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	on, _ := time.Parse("2006-01-02", "2026-11-01")
	_, err := f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "rumor", Title: "x", OccurredOn: on})
	refused(t, err, 400, "drill or a real incident")
	_, err = f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "drill", OccurredOn: on})
	refused(t, err, 400, "short title")
	_, err = f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "drill", Title: "x", OccurredOn: on.AddDate(0, 0, 5)})
	refused(t, err, 400, "future")
	_, err = f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "drill", Title: "x", OccurredOn: on, Summary: strings.Repeat("a", 5001)})
	refused(t, err, 400, "5000")

	drill, err := f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "drill", Title: "Lost license document", OccurredOn: on,
		Participants: "Arel, Pete", Actions: "Called the backup; checked the logbook.", FollowUp: "Test the backup's phone number."})
	if err != nil || drill.Kind != "drill" || drill.RecordedByEmail != "arel@x.test" {
		t.Fatalf("drill: %+v %v", drill, err)
	}
	items, _ := f.svc.Overview(ctx)
	for _, it := range items {
		if it.Key == "drill" && (it.State != compliance.StateOK || it.DueOn.Format("2006-01-02") != "2027-11-01") {
			t.Fatalf("drill item: %+v", it)
		}
	}
	if _, err := f.svc.RecordIncident(ctx, arel, compliance.IncidentInput{Kind: "incident", Title: "Wrong recipient", OccurredOn: on, PersonalInfoInvolved: true}); err != nil {
		t.Fatal(err)
	}
	if rows, err := f.svc.ListIncidents(ctx); err != nil || len(rows) != 2 {
		t.Fatalf("list: %d %v", len(rows), err)
	}
}

// A lock at the root writes one row in each town where the person is a member, with one shared
// lock id. Each town line counts its row; the platform total counts the lock once. A row with
// no lock id (a lock in a town path, or an older row) counts by itself.
func TestMonitoringCountsOneRootLockOnce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	lock := func(slug, detail string) {
		t.Helper()
		if _, err := f.super.Exec(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind, actor_name, subject_name, summary, detail)
			SELECT id, '2026-10-20 09:00-04', 'person.locked_out', 'people', 'major', 'system', 'System', 'Two Towns', 'synthetic', $2::jsonb
			FROM tenants WHERE slug = $1`, slug, detail); err != nil {
			t.Fatal(err)
		}
	}
	for _, stmt := range []string{`INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown')`, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester')`} {
		if _, err := f.super.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	lock("ptown", `{"lock": "11111111-1111-1111-1111-111111111111"}`)
	lock("glou", `{"lock": "11111111-1111-1111-1111-111111111111"}`)
	lock("ptown", `{}`)

	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	if n, err := f.svc.PlatformLocks(ctx, from, from.AddDate(0, 1, 0)); err != nil || n != 2 {
		t.Fatalf("platform locks: %d %v, want 2", n, err)
	}
	if _, err := f.svc.RunMonitoring(ctx); err != nil {
		t.Fatal(err)
	}
	var notes string
	if err := f.super.QueryRow(ctx, `SELECT notes FROM compliance_evidence WHERE title = 'Automatic monitoring: October 2026'`).Scan(&notes); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"In total: 0 download(s) by 0 staff member(s), 2 lock(s).",
		"Provincetown: 0 document download(s) by 0 staff member(s), 2 account lock(s).",
		"Gloucester: 0 document download(s) by 0 staff member(s), 1 account lock(s).",
	} {
		if !strings.Contains(notes, want) {
			t.Fatalf("monthly notes miss %q: %s", want, notes)
		}
	}
}

func TestMonitoring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	var tid uuid.UUID
	if err := f.super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	feed := func(kind, actor, subject string, at string, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if _, err := f.super.Exec(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind, actor_name, subject_name, summary)
				VALUES ($1, $2, $3, 'people', 'major', 'staff', $4, $5, 'synthetic')`, tid, at, kind, actor, subject); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Today is November 2, 2026 (the fixture's clock): 26 downloads by one person today,
	// 3 locks of one account in 30 days, and 10 locks on October 20.
	feed("document.downloaded", "Boss Admin", "Jane", "2026-11-02 10:00-05", compliance.BulkDocumentsPerDay+1)
	feed("document.downloaded", "Quiet Clerk", "Jane", "2026-11-02 10:00-05", 2)
	feed("person.locked_out", "System", "Lou Locked", "2026-10-15 09:00-04", 1)
	feed("person.locked_out", "System", "Lou Locked", "2026-10-25 09:00-04", 1)
	feed("person.locked_out", "System", "Lou Locked", "2026-11-01 09:00-04", 1)
	for i := 0; i < compliance.ManyLocksPerDay; i++ { // many different accounts in one day
		feed("person.locked_out", "System", fmt.Sprintf("Sprayed %d", i), "2026-10-20 09:00-04", 1)
	}
	feed("person.locked_out", "System", "Old Lock", "2026-09-01 09:00-04", 5) // before the look-back

	n, err := f.svc.RunMonitoring(ctx)
	if err != nil || n != 3 {
		t.Fatalf("first run: %d findings, %v", n, err)
	}
	mail := f.mail.take()
	if len(mail) != 1 || mail[0].To != "arel@x.test" || !strings.Contains(mail[0].Subject, "3 finding(s)") ||
		!strings.Contains(mail[0].TextBody, "Boss Admin opened 26 documents at Provincetown on November 2, 2026") ||
		!strings.Contains(mail[0].TextBody, "Lou Locked's account was locked 3 times in 30 days") ||
		!strings.Contains(mail[0].TextBody, "10 accounts were locked on October 20, 2026") || !strings.Contains(mail[0].HTMLBody, "<!DOCTYPE html>") {
		t.Fatalf("finding email: %+v", mail)
	}
	// The same day again: nothing new, no email, one monthly record.
	if n, err := f.svc.RunMonitoring(ctx); err != nil || n != 0 || len(f.mail.take()) != 0 {
		t.Fatalf("second run: %d %v", n, err)
	}
	var notes string
	var records int
	if err := f.super.QueryRow(ctx, `SELECT count(*), max(notes) FROM compliance_evidence WHERE requirement='17.04(4)' AND title='Automatic monitoring: October 2026' AND recorded_by_email='automatic monitoring'`).Scan(&records, &notes); err != nil || records != 1 {
		t.Fatalf("monthly record: %d %v", records, err)
	}
	// October: 12 locks, and 2 findings happened in October (the repeated locks end on November 1).
	if !strings.Contains(notes, "Provincetown: 0 document download(s) by 0 staff member(s), 12 account lock(s).") || !strings.Contains(notes, "1 finding(s): see the Monitoring page.") {
		t.Fatalf("monthly notes: %s", notes)
	}

	// The findings are open on the Overview until a super user reviews them.
	open := func() int {
		items, err := f.svc.Overview(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, it := range items {
			if strings.HasPrefix(it.Key, "monitoring.finding.") {
				n++
			}
			if it.Key == "monitoring.monthly" && it.State != compliance.StateOK {
				t.Fatalf("monitoring item after a record: %s", it.State)
			}
		}
		return n
	}
	if open() != 3 {
		t.Fatal("the findings are not on the Overview")
	}
	findings, err := f.svc.ListFindings(ctx)
	if err != nil || len(findings) != 3 {
		t.Fatalf("findings: %d %v", len(findings), err)
	}
	_, err = f.svc.ReviewFinding(ctx, arel, findings[0].ID, " ")
	refused(t, err, 400, "expected")
	row, err := f.svc.ReviewFinding(ctx, arel, findings[0].ID, "Expected: the season's renewals.")
	if err != nil || !row.ReviewedOn.Valid || row.ReviewedByEmail != "arel@x.test" {
		t.Fatalf("review: %+v %v", row, err)
	}
	if open() != 2 {
		t.Fatal("a reviewed finding is still open")
	}
	if _, err := f.svc.ReviewFinding(ctx, arel, uuid.New(), "x"); !errors.Is(err, compliance.ErrNotFound) {
		t.Fatalf("unknown finding: %v", err)
	}
}

func TestProgramLegalAndContacts(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	day := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	_, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", LegalConfirmedOn: day("2026-11-01")})
	refused(t, err, 400, "lawyer or firm")
	_, err = f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", LegalConfirmedOn: day("2026-12-01"), LegalConfirmedBy: "A"})
	refused(t, err, 400, "future")
	v, err := f.svc.UpdateProgram(ctx, arel, compliance.ProgramInput{LegalEntity: "X", LegalConfirmedOn: day("2026-11-01"), LegalConfirmedBy: " Firm LLP ",
		LegalNotes: "Applies: license scans.", BackupContact: "Pete: 555-0100", CounselContact: "Firm LLP: 555-0101", MunicipalContacts: "Provincetown: the harbormaster"})
	if err != nil || v.Program.LegalConfirmedBy != "Firm LLP" || v.Program.MunicipalContacts != "Provincetown: the harbormaster" {
		t.Fatalf("save: %+v %v", v.Program, err)
	}
	items, _ := f.svc.Overview(ctx)
	for _, it := range items {
		if (it.Key == "program.legal" || it.Key == "program.contacts") && it.State != compliance.StateOK {
			t.Fatalf("%s: %s", it.Key, it.State)
		}
		if it.Key == "coverage.17.04(1)" && it.State != compliance.StateMissing {
			t.Fatalf("coverage without evidence: %s", it.State)
		}
	}
}

// The daily lock checks read the platform audit rows too. A lock of an account with no town
// record leaves only the platform row, and it still counts.
func TestMonitoringFindsLocksWithNoTownRecord(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	acct := uuid.NewString()
	platformLock := func(identity, at string) {
		t.Helper()
		if _, err := f.super.Exec(ctx, `INSERT INTO platform_audit_log (actor_email, action, detail, created_at)
			VALUES ('nobody@x.test', 'auth.account_locked', jsonb_build_object('lock', gen_random_uuid()::text, 'identity', $1::text), $2)`, identity, at); err != nil {
			t.Fatal(err)
		}
	}
	// Three locks of one account in 30 days, and ten locks of different accounts in one day.
	platformLock(acct, "2026-10-15 09:00-04")
	platformLock(acct, "2026-10-25 09:00-04")
	platformLock(acct, "2026-11-01 09:00-04")
	for i := 0; i < compliance.ManyLocksPerDay; i++ {
		platformLock(uuid.NewString(), "2026-10-20 09:00-04")
	}
	n, err := f.svc.RunMonitoring(ctx)
	if err != nil || n != 2 {
		t.Fatalf("run: %d findings, %v, want 2 (repeated locks, many locks)", n, err)
	}
	var kinds []string
	rows, err := f.super.Query(ctx, `SELECT kind FROM compliance_monitoring_findings ORDER BY kind`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		kinds = append(kinds, k)
	}
	if strings.Join(kinds, ",") != "many_locks,repeated_locks" {
		t.Fatalf("kinds: %v", kinds)
	}
}

// One lock writes a platform row and one Logbook row in each town of the person. The daily check
// counts the lock once, not once for each town.
func TestMonitoringCountsOneLockOnceInTheDailyCheck(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, stmt := range []string{`INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown')`, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester')`} {
		if _, err := f.super.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Six locks, each written in both towns and in the platform log: 12 town rows, 6 locks.
	for i := 0; i < compliance.ManyLocksPerDay/2+1; i++ {
		lock := uuid.NewString()
		if _, err := f.super.Exec(ctx, `INSERT INTO platform_audit_log (actor_email, action, detail, created_at)
			VALUES ('p@x.test', 'auth.account_locked', jsonb_build_object('lock', $1::text, 'identity', $1::text), '2026-10-20 09:00-04')`, lock); err != nil {
			t.Fatal(err)
		}
		for _, slug := range []string{"ptown", "glou"} {
			if _, err := f.super.Exec(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind, actor_name, subject_name, summary, detail)
				SELECT id, '2026-10-20 09:00-04', 'person.locked_out', 'people', 'major', 'system', 'System', 'Person', 'synthetic', jsonb_build_object('lock', $2::text)
				FROM tenants WHERE slug = $1`, slug, lock); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := f.svc.RunMonitoring(ctx); err != nil || n != 0 {
		t.Fatalf("run: %d findings, %v, want 0 (6 locks are fewer than %d)", n, err, compliance.ManyLocksPerDay)
	}
}

// The switch of the compliance emails. While it is off, no reminder goes out and no stage is
// marked as sent, and a new finding of the monitoring is stored with no email. When a super
// user turns it on, the next run sends the reminder. Each change is in the audit log.
func TestEmailsSwitch(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	arel := compliance.Actor{ID: f.arel, Email: "arel@x.test"}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := f.super.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}

	v, err := f.svc.SetEmails(ctx, arel, false)
	if err != nil || v.Program.EmailsEnabled {
		t.Fatalf("turn off: enabled=%v err=%v", v.Program.EmailsEnabled, err)
	}
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 0 || len(f.mail.take()) != 0 {
		t.Fatalf("reminders while off: %d emails, %v", n, err)
	}
	if n := count(`SELECT count(*) FROM compliance_reminders_sent`); n != 0 {
		t.Fatalf("reminders while off marked %d stages as sent", n)
	}
	// One person opens many documents in one day: a finding. It is stored; no email goes out.
	var tid uuid.UUID
	if err := f.super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('switchtown', 'Switch Town') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= compliance.BulkDocumentsPerDay; i++ {
		if _, err := f.super.Exec(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind, actor_name, subject_name, summary)
			VALUES ($1, '2026-11-02 10:00-05', 'document.downloaded', 'people', 'major', 'staff', 'Boss Admin', 'Jane', 'synthetic')`, tid); err != nil {
			t.Fatal(err)
		}
	}
	found, err := f.svc.RunMonitoring(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mail := f.mail.take(); found != 1 || len(mail) != 0 {
		t.Fatalf("monitoring while off: %d findings (want 1), %d emails (want 0)", found, len(mail))
	}
	if n := count(`SELECT count(*) FROM compliance_monitoring_findings`); n != 1 {
		t.Fatalf("the finding is not stored while the emails are off: %d rows", n)
	}

	v, err = f.svc.SetEmails(ctx, arel, true)
	if err != nil || !v.Program.EmailsEnabled {
		t.Fatalf("turn on: enabled=%v err=%v", v.Program.EmailsEnabled, err)
	}
	if n, err := f.svc.SendReminders(ctx); err != nil || n == 0 || len(f.mail.take()) != n {
		t.Fatalf("reminders after the switch is on: %d emails, %v", n, err)
	}
	if n := count(`SELECT count(*) FROM platform_audit_log WHERE action = 'compliance.emails.update'`); n != 2 {
		t.Fatalf("audit rows for the switch: %d, want 2", n)
	}
}

// A database fault is an error, never a silent "on": no reminder goes out, and the switch
// reports the fault.
func TestEmailsSwitchDatabaseFault(t *testing.T) {
	setup(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testutil.AppDSN(t, testutil.RequirePostgis(t)))
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	mail := &mailbox{}
	svc := compliance.NewService(db.NewStore(pool), &memBlob{objs: map[string][]byte{}}, mail, "https://console.test")
	if _, err := svc.SetEmails(ctx, compliance.Actor{Email: "arel@x.test"}, true); err == nil {
		t.Fatal("the switch on a closed database: want an error")
	}
	if n, err := svc.SendReminders(ctx); err == nil || n != 0 || len(mail.take()) != 0 {
		t.Fatalf("reminders on a closed database: %d emails, err=%v", n, err)
	}
}
