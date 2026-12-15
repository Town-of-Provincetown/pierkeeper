package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
)

// townAdmin makes an admin record in tenant and returns the actor identity.
func townAdmin(t *testing.T, f *fixture, tenant uuid.UUID, email string) *auth.Identity {
	t.Helper()
	id := newPerson(t, f, email)
	rec, _, err := f.svc.EnsureTownRecord(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	superExec(t, f, `UPDATE users SET role='admin' WHERE id=$1`, rec)
	superExec(t, f, `UPDATE identities SET display_name='Harbor Boss' WHERE id=$1`, id)
	return &auth.Identity{IdentityID: id, MembershipID: rec, TenantID: tenant, Email: email, Role: auth.RoleAdmin, DisplayName: "Harbor Boss"}
}

// accountOf is the setAccount hook the handler passes: it uses the sales code in the same tx.
func accountOf(actor *auth.Identity, tenant uuid.UUID, allowed bool, limit *int) func(context.Context, *gen.Queries, uuid.UUID) error {
	return func(ctx context.Context, q *gen.Queries, member uuid.UUID) error {
		m := actor.MembershipID
		return sales.SetAccountTx(ctx, q, tenant, member, sales.Actor{UserID: &m, Email: actor.Email}, allowed, limit)
	}
}

func personErr(t *testing.T, err error, status int, field string) *auth.PersonError {
	t.Helper()
	pe, ok := errors.AsType[*auth.PersonError](err)
	if !ok {
		t.Fatalf("want a PersonError, got %v", err)
	}
	if pe.Status != status || pe.Field != field {
		t.Fatalf("want %d on %q, got %d on %q (%s)", status, field, pe.Status, pe.Field, pe.Message)
	}
	return pe
}

func count(t *testing.T, f *fixture, sql string, args ...any) string {
	t.Helper()
	return superQuery(t, f, sql, args...)[0]
}

func TestCreatePersonPhoneOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	limit := 50000
	res, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown",
		auth.PersonInput{DisplayName: "Test Fisherman 15", Phone: "508-555-0142"}, accountOf(actor, f.tenantA, true, &limit))
	if err != nil {
		t.Fatal(err)
	}
	if res.Email != "" || res.Phone != "+15085550142" || res.Role != auth.RoleUser || res.Status != "active" || res.ExistingAccount || res.DisplayName != "Test Fisherman 15" {
		t.Fatalf("result: %+v", res)
	}
	if r := superQuery(t, f, `SELECT coalesce(ie.email,'NULL')||'|'||i.phone||'|'||coalesce(i.password_hash,'nopw')||'|'||coalesce(u.email,'NULL')||'|'||u.role||'|'||u.account_allowed||'|'||u.account_limit_cents
		FROM users u JOIN identities i ON i.id=u.identity_id LEFT JOIN identity_emails ie ON ie.identity_id=i.id AND ie.is_primary WHERE u.id=$1`, res.ID); r[0] != "NULL|+15085550142|nopw|NULL|user|true|50000" {
		t.Fatalf("stored: %v", r)
	}
	for action, want := range map[string]string{"member.created": "1", "member.account": "1"} {
		if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action=$1 AND target_user_id=$2`, action, res.ID); n != want {
			t.Fatalf("%s audit rows: %s", action, n)
		}
	}
	if r := superQuery(t, f, `SELECT summary||'|'||link FROM activity_feed WHERE kind='member.created' AND subject_user_id=$1`, res.ID); len(r) != 1 ||
		r[0] != "Harbor Boss added Test Fisherman 15 as a customer|/admin/users/"+res.ID.String() {
		t.Fatalf("logbook: %v", r)
	}
	if f.mailer.Count() != 0 {
		t.Fatalf("a phone-only person gets no email, sent %d", f.mailer.Count())
	}
}

func TestCreatePersonEmailOnlySetPasswordLink(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	res, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown",
		auth.PersonInput{DisplayName: "Email Person", Email: "Email.Person@X.test", SendSetPasswordLink: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Email != "email.person@x.test" || res.Phone != "" {
		t.Fatalf("result: %+v", res)
	}
	if f.mailer.Count() != 1 || f.mailer.Last().To != "email.person@x.test" || tokenFromLink(f.mailer.Last().TextBody) == "" {
		t.Fatalf("want one set-password email, got %d: %+v", f.mailer.Count(), f.mailer.Last())
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='member.account'`); n != "0" {
		t.Fatalf("no account change was asked, but %s audit rows", n)
	}
	// Without the box, no mail.
	before := f.mailer.Count()
	if _, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Quiet", Email: "quiet@x.test"}, nil); err != nil {
		t.Fatal(err)
	}
	if f.mailer.Count() != before {
		t.Fatal("no link was asked, but an email was sent")
	}
}

func TestCreatePersonBothStored(t *testing.T) {
	f := newFixture(t)
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	res, err := f.svc.CreatePerson(context.Background(), actor, f.tenantA, "b",
		auth.PersonInput{DisplayName: "Both", Email: "both@x.test", Phone: "(508) 555 0199"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Email != "both@x.test" || res.Phone != "+15085550199" {
		t.Fatalf("result: %+v", res)
	}
}

func TestCreatePersonValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	neg, big := -1, 100_000_001
	for _, tt := range []struct {
		name   string
		in     auth.PersonInput
		field  string
		set    func(context.Context, *gen.Queries, uuid.UUID) error
		prefix string
	}{
		{"neither", auth.PersonInput{DisplayName: "A"}, "phone", nil, "Enter a phone number or an email address."},
		{"no name", auth.PersonInput{Phone: "508-555-0142"}, "displayName", nil, "Enter the name"},
		{"bad phone", auth.PersonInput{DisplayName: "A", Phone: "555-0142"}, "phone", nil, "Enter a 10-digit phone number"},
		{"bad email", auth.PersonInput{DisplayName: "A", Email: "not-an-email"}, "email", nil, "Enter a valid email"},
		{"negative limit", auth.PersonInput{DisplayName: "A", Phone: "508-555-0142"}, "limitCents", accountOf(actor, f.tenantA, true, &neg), "The limit cannot be negative."},
		{"high limit", auth.PersonInput{DisplayName: "A", Phone: "508-555-0142"}, "limitCents", accountOf(actor, f.tenantA, true, &big), "The limit is too high"},
	} {
		_, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", tt.in, tt.set)
		if err == nil {
			t.Fatalf("%s: want an error", tt.name)
		}
		if tt.field == "limitCents" {
			se, ok := errors.AsType[*sales.Error](err)
			if !ok || se.Status != 400 || se.Field != "limitCents" || !strings.HasPrefix(se.Message, tt.prefix) {
				t.Fatalf("%s: %v", tt.name, err)
			}
			continue
		}
		pe := personErr(t, err, 400, tt.field)
		if !strings.HasPrefix(pe.Message, tt.prefix) {
			t.Fatalf("%s: message %q", tt.name, pe.Message)
		}
	}
	if n := count(t, f, `SELECT count(*)::text FROM identities WHERE display_name='A'`); n != "0" {
		t.Fatalf("a refused request left %s identities", n)
	}
}

func TestCreatePersonExistingEmailReusesTheAccount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	// An account with a record only in the other town.
	other := newPerson(t, f, "shared@x.test")
	superExec(t, f, `UPDATE identities SET display_name='Stored Name', phone='+15085550111' WHERE id=$1`, other)
	if _, _, err := f.svc.EnsureTownRecord(ctx, f.tenantB, other); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b",
		auth.PersonInput{DisplayName: "Typed Name", Email: "shared@x.test", Phone: "508-555-0142"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.ExistingAccount || res.DisplayName != "Typed Name" || res.Phone != "+15085550142" {
		t.Fatalf("no data of the other town may come back: %+v", res)
	}
	if r := superQuery(t, f, `SELECT display_name||'|'||phone FROM identities WHERE id=$1`, other); r[0] != "Stored Name|+15085550111" {
		t.Fatalf("an existing account keeps its name and phone: %v", r)
	}
	if n := countRecords(t, f, other, f.tenantA); n != 1 {
		t.Fatalf("record here: %d", n)
	}
	// A second create for the same email says the person is already a customer here. It changes
	// nothing, and it carries the id of the record so the form can link to the person page.
	_, err = f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Typed Name", Email: "shared@x.test"},
		accountOf(actor, f.tenantA, true, nil))
	pe := personErr(t, err, 409, "email")
	if pe.ExistingID != res.ID {
		t.Fatalf("want the id of the existing record %s, got %s", res.ID, pe.ExistingID)
	}
	if want := "Stored Name is already a customer here. Open their page to change the account."; pe.Message != want {
		t.Fatalf("message %q, want %q", pe.Message, want)
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='member.created' AND target_user_id=$1`, res.ID); n != "1" {
		t.Fatalf("member.created audit rows: %s", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM users WHERE id=$1 AND account_allowed`, res.ID); n != "0" {
		t.Fatal("the account settings of the form must not apply to an existing customer")
	}
	if n := count(t, f, `SELECT count(*)::text FROM identity_emails WHERE email='shared@x.test'`); n != "1" {
		t.Fatalf("identities: %s", n)
	}
}

func TestCreatePersonSamePhoneInTown(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	first, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Test Fisherman 15", Phone: "508-555-0142"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Test Fisherman 15 Wife", Phone: "(508) 555-0142"}, nil)
	pe := personErr(t, err, 409, "phone")
	if !strings.Contains(pe.Message, "Test Fisherman 15.") || !strings.Contains(pe.Message, "add this one anyway") {
		t.Fatalf("message: %q", pe.Message)
	}
	second, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b",
		auth.PersonInput{DisplayName: "Test Fisherman 15 Wife", Phone: "508-555-0142", AllowDuplicatePhone: true}, nil)
	if err != nil || second.ID == first.ID {
		t.Fatalf("add anyway: %v %+v", err, second)
	}
	// The same phone in another town is no conflict: RLS hides that town.
	otherActor := townAdmin(t, f, f.tenantB, "boss@glou.test")
	if _, err := f.svc.CreatePerson(ctx, otherActor, f.tenantB, "b", auth.PersonInput{DisplayName: "Glou Person", Phone: "508-555-0142"}, nil); err != nil {
		t.Fatalf("same phone in another town: %v", err)
	}
}

func TestCreatePersonBlockedRecord(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	res, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Blocked", Email: "blocked@x.test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	superExec(t, f, `UPDATE users SET status='deactivated' WHERE id=$1`, res.ID)
	_, err = f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Blocked", Email: "blocked@x.test"}, nil)
	pe := personErr(t, err, 409, "email")
	if pe.Message != "This person is blocked in this town. Unblock them first." {
		t.Fatalf("message: %q", pe.Message)
	}
}

func TestCreatePersonIsAtomic(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	boom := errors.New("boom")
	_, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Gone", Phone: "508-555-0150"},
		func(context.Context, *gen.Queries, uuid.UUID) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("want the hook error, got %v", err)
	}
	if n := count(t, f, `SELECT count(*)::text FROM identities WHERE phone='+15085550150'`); n != "0" {
		t.Fatalf("identity survived a rollback: %s", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM users WHERE tenant_id=$1 AND role='user'`, f.tenantA); n != "0" {
		t.Fatalf("record survived a rollback: %s", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='member.created'`); n != "0" {
		t.Fatalf("audit survived a rollback: %s", n)
	}
}

func TestCreatePersonFeedFailureNeverFailsTheAction(t *testing.T) {
	f := newFixture(t)
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	var dropped []string
	prev := feed.OnDrop(func(kind string, _ error) { dropped = append(dropped, kind) })
	t.Cleanup(func() { feed.OnDrop(prev) })
	// The feed insert fails, the action still succeeds.
	superExec(t, f, `ALTER TABLE activity_feed ADD CONSTRAINT test_no_feed CHECK (false) NOT VALID`)
	t.Cleanup(func() { superExec(t, f, `ALTER TABLE activity_feed DROP CONSTRAINT IF EXISTS test_no_feed`) })
	res, err := f.svc.CreatePerson(context.Background(), actor, f.tenantA, "b", auth.PersonInput{DisplayName: "No Feed", Phone: "508-555-0151"}, nil)
	if err != nil {
		t.Fatalf("a feed failure must not fail the action: %v", err)
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='member.created' AND target_user_id=$1`, res.ID); n != "1" {
		t.Fatalf("audit rows: %s", n)
	}
	if len(dropped) != 1 || dropped[0] != "member.created" {
		t.Fatalf("the dropped row must be reported once: %v", dropped)
	}
}

// A person with no email cannot be reached by an account email. Each path answers as usual
// and sends nothing.
func TestAccountEmailsSendNothingToAPersonWithNoEmail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	if _, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "b", auth.PersonInput{DisplayName: "Phone Only", Phone: "508-555-0142"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"", "  ", "phone.only@x.test"} {
		if err := f.svc.RequestSetPassword(ctx, &f.tenantA, "b", in); err != nil {
			t.Fatalf("RequestSetPassword(%q): %v", in, err)
		}
		if err := f.svc.ResendVerification(ctx, &f.tenantA, "b", in); err != nil {
			t.Fatalf("ResendVerification(%q): %v", in, err)
		}
		link, err := f.svc.ClaimLink(ctx, "b", in, "")
		if err != nil || link != "" {
			t.Fatalf("ClaimLink(%q) = %q, %v", in, link, err)
		}
	}
	if f.mailer.Count() != 0 {
		t.Fatalf("sent %d emails", f.mailer.Count())
	}
	if n := count(t, f, `SELECT count(*)::text FROM identity_auth_tokens`); n != "0" {
		t.Fatalf("issued %s tokens", n)
	}
}
