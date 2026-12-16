package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestOrganizationHelpers(t *testing.T) {
	t.Parallel()

	nameCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   \t\n  ", ""},
		{"Menantic Marine LLC", "menantic marine llc"},
		{"  Menantic   Marine,  LLC.  ", "menantic marine, llc"},
		{"O'Brien Marine & Co., Inc.! ", "o'brien marine & co., inc"},
		{"Cape Cod Marina...", "cape cod marina"},
	}
	for _, tc := range nameCases {
		if got := auth.NormalizeOrganizationName(tc.in); got != tc.want {
			t.Errorf("NormalizeOrganizationName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	stateCases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"  ", "", false},
		{"ma", "MA", false},
		{" MA ", "MA", false},
		{"Massachusetts", "", true},
		{"M", "", true},
		{"1A", "", true},
	}
	for _, tc := range stateCases {
		got, err := auth.NormalizeOrganizationState(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeOrganizationState(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeOrganizationState(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, k := range []string{"corporation", "llc", "nonprofit", "trust", "municipal", "other"} {
		if !auth.IsKnownEntityKind(k) {
			t.Errorf("IsKnownEntityKind(%q) = false, want true", k)
		}
	}
	for _, k := range []string{"", "owner", "partnership", "LLC"} {
		if auth.IsKnownEntityKind(k) {
			t.Errorf("IsKnownEntityKind(%q) = true, want false", k)
		}
	}

	if got := auth.OrganizationSearchPattern("   "); got != "" {
		t.Errorf("empty search pattern = %q, want empty", got)
	}
	if got := auth.OrganizationSearchPattern(` Harbor_100%\Marine! `); got != `%harbor\_100\%\\marine%` {
		t.Errorf("OrganizationSearchPattern = %q", got)
	}
}

func TestSetMemberRoleRequiresEmail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")

	created, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown",
		auth.PersonInput{DisplayName: "Walter Reed", Phone: "508-555-0199"}, nil)
	if err != nil {
		t.Fatalf("CreatePerson: %v", err)
	}

	if err := f.svc.SetMemberRole(ctx, f.tenantA, actor, created.ID, auth.RoleAdmin); !errors.Is(err, auth.ErrAdminRequiresEmail) {
		t.Fatalf("SetMemberRole on email-less person: want ErrAdminRequiresEmail, got %v", err)
	}

	// Adding an email unblocks promotion to Admin.
	email := "walter@ptown.test"
	if err := f.svc.SetPersonContact(ctx, actor, f.tenantA, "http://harbor.app/ptown", created.ID, auth.ContactInput{Email: &email}); err != nil {
		t.Fatalf("SetPersonContact: %v", err)
	}
	if err := f.svc.SetMemberRole(ctx, f.tenantA, actor, created.ID, auth.RoleAdmin); err != nil {
		t.Fatalf("SetMemberRole after adding email: %v", err)
	}
}

func TestCreateTenantAdminRequiresEmail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, raw := range []string{"", "   \t  "} {
		if _, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "http://harbor.app/ptown", raw, "No Email"); !errors.Is(err, auth.ErrAdminRequiresEmail) {
			t.Fatalf("CreateTenantAdmin(%q): want ErrAdminRequiresEmail, got %v", raw, err)
		}
	}
}

func TestResolveEmailLessAdminFailsClosed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")

	created, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown",
		auth.PersonInput{DisplayName: "Phone Contact", Phone: "508-555-0171"}, nil)
	if err != nil {
		t.Fatalf("CreatePerson: %v", err)
	}
	identRows := superQuery(t, f, `SELECT identity_id::text FROM users WHERE id = $1`, created.ID)
	if len(identRows) != 1 {
		t.Fatalf("unexpected identity rows: %v", identRows)
	}
	identID, err := uuid.Parse(identRows[0])
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an inconsistent legacy row where users.role='admin' lacks an identity_emails row.
	superExec(t, f, `ALTER TABLE users DISABLE TRIGGER users_admin_requires_email`)
	superExec(t, f, `UPDATE users SET role = 'admin', permissions = '{messages.send}' WHERE id = $1`, created.ID)
	superExec(t, f, `ALTER TABLE users ENABLE TRIGGER users_admin_requires_email`)

	tenantCtx := tenancy.WithTenant(ctx, &tenancy.Tenant{ID: f.tenantA, Slug: "ptown", Name: "Provincetown"})
	resolved := f.svc.Resolve(tenantCtx, identID)
	if resolved == nil {
		t.Fatal("Resolve returned nil")
	}
	if resolved.Role != auth.RoleUser || len(resolved.Permissions) != 0 || resolved.IsAdminHere() {
		t.Fatalf("expected fail-closed customer role without permissions, got role=%q perms=%v isAdmin=%v",
			resolved.Role, resolved.Permissions, resolved.IsAdminHere())
	}
}

func orgErr(t *testing.T, err error, status int, field string) *auth.OrganizationError {
	t.Helper()
	oe, ok := errors.AsType[*auth.OrganizationError](err)
	if !ok {
		t.Fatalf("want an OrganizationError, got %T: %v", err, err)
	}
	if oe.Status != status || oe.Field != field {
		t.Fatalf("want %d on %q, got %d on %q (%s)", status, field, oe.Status, oe.Field, oe.Message)
	}
	return oe
}

func TestCreateOrganizationAndCredentialSeparation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")

	identsBefore := count(t, f, `SELECT count(*)::text FROM identities`)
	emailsBefore := count(t, f, `SELECT count(*)::text FROM identity_emails`)
	usersBefore := count(t, f, `SELECT count(*)::text FROM users`)
	tokensBefore := count(t, f, `SELECT count(*)::text FROM identity_auth_tokens`)

	limit := 250000
	res, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, auth.OrganizationInput{
		LegalName:          "  Menantic   Marine Services, LLC. ",
		LocalDisplayName:   "Menantic Marine (Ptown)",
		State:              "ma",
		RegistrationNumber: "MA-100",
		EntityKind:         "llc",
		MailingAddress: &auth.OrganizationAddress{
			Street: "1 Pier Way",
			City:   "Provincetown",
			State:  "MA",
			Zip:    "02657",
		},
		Phone:             "(508) 555-0142",
		ContactEmail:      "Billing@Menantic.TEST",
		AccountAllowed:    true,
		AccountLimitCents: &limit,
	})
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if res.ID == uuid.Nil || res.OrganizationID == uuid.Nil || res.ID == res.OrganizationID {
		t.Fatalf("unexpected IDs: %+v", res)
	}
	if res.LegalName != "Menantic   Marine Services, LLC." || res.State != "MA" || res.RegistrationNumber != "MA-100" ||
		res.EntityKind != "llc" || res.Status != "active" || !res.AccountAllowed ||
		res.AccountLimitCents == nil || *res.AccountLimitCents != 250000 ||
		res.LocalDisplayName == nil || *res.LocalDisplayName != "Menantic Marine (Ptown)" || res.ExistingOrganization {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Stored global organization row has normalized name, uppercase state, E.164 phone, and lowercase contact email.
	orgRow := superQuery(t, f, `SELECT normalized_name||'|'||state||'|'||registration_number||'|'||entity_kind||'|'||phone||'|'||contact_email||'|'||(mailing_address->>'street')
		FROM organizations WHERE id = $1`, res.OrganizationID)
	if len(orgRow) != 1 || orgRow[0] != "menantic marine services, llc|MA|MA-100|llc|+15085550142|billing@menantic.test|1 Pier Way" {
		t.Fatalf("stored organization: %v", orgRow)
	}

	// Strict credential separation: zero writes to identities, identity_emails, users, or identity_auth_tokens, and zero emails sent.
	if got := count(t, f, `SELECT count(*)::text FROM identities`); got != identsBefore {
		t.Fatalf("identities changed: before=%s after=%s", identsBefore, got)
	}
	if got := count(t, f, `SELECT count(*)::text FROM identity_emails`); got != emailsBefore {
		t.Fatalf("identity_emails changed: before=%s after=%s", emailsBefore, got)
	}
	if got := count(t, f, `SELECT count(*)::text FROM users`); got != usersBefore {
		t.Fatalf("users changed: before=%s after=%s", usersBefore, got)
	}
	if got := count(t, f, `SELECT count(*)::text FROM identity_auth_tokens`); got != tokensBefore {
		t.Fatalf("identity_auth_tokens changed: before=%s after=%s", tokensBefore, got)
	}
	if f.mailer.Count() != 0 {
		t.Fatalf("expected 0 emails sent, got %d", f.mailer.Count())
	}

	// Audit and Logbook entries were written atomically with NULL target_user_id / subject_user_id.
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='organization.created' AND target_user_id IS NULL AND detail->>'organizationRecordId'=$1`, res.ID.String()); n != "1" {
		t.Fatalf("audit rows: %s", n)
	}
	feedRow := superQuery(t, f, `SELECT category||'|'||prominence||'|'||actor_kind||'|'||coalesce(subject_user_id::text,'NULL')||'|'||summary||'|'||link
		FROM activity_feed WHERE kind='organization.created' AND tenant_id=$1`, f.tenantA)
	wantFeed := "people|major|staff|NULL|Harbor Boss added the organization Menantic Marine (Ptown)|/console/organizations/" + res.ID.String()
	if len(feedRow) != 1 || feedRow[0] != wantFeed {
		t.Fatalf("activity_feed row = %v, want [%s]", feedRow, wantFeed)
	}
}

func TestCreateOrganizationValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	neg, big := -1, 100_000_001
	nilID := uuid.Nil
	someID := uuid.New()

	cases := []struct {
		name  string
		in    auth.OrganizationInput
		field string
	}{
		{"sendSetPasswordLink on new", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", SendSetPasswordLink: true}, "sendSetPasswordLink"},
		{"sendSetPasswordLink on link", auth.OrganizationInput{OrganizationID: &someID, SendSetPasswordLink: true}, "sendSetPasswordLink"},
		{"individual email field", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", Email: "a@b.test"}, "email"},
		{"missing legalName", auth.OrganizationInput{EntityKind: "llc"}, "legalName"},
		{"punctuation-only legalName", auth.OrganizationInput{LegalName: " ... !!! ", EntityKind: "llc"}, "legalName"},
		{"bad state", auth.OrganizationInput{LegalName: "Acme LLC", State: "Massachusetts", EntityKind: "llc"}, "state"},
		{"missing entityKind", auth.OrganizationInput{LegalName: "Acme LLC"}, "entityKind"},
		{"bad entityKind", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "owner"}, "entityKind"},
		{"bad phone", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", Phone: "555-0100"}, "phone"},
		{"bad contactEmail", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", ContactEmail: "nope"}, "contactEmail"},
		{"incomplete address", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", MailingAddress: &auth.OrganizationAddress{Street: "1 Main"}}, "mailingAddress"},
		{"negative limit", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", AccountAllowed: true, AccountLimitCents: &neg}, "accountLimitCents"},
		{"excessive limit", auth.OrganizationInput{LegalName: "Acme LLC", EntityKind: "llc", AccountAllowed: true, AccountLimitCents: &big}, "accountLimitCents"},
		{"nil organizationId", auth.OrganizationInput{OrganizationID: &nilID}, "organizationId"},
	}
	for _, tc := range cases {
		_, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, tc.in)
		orgErr(t, err, 400, tc.field)
	}
	if n := count(t, f, `SELECT count(*)::text FROM organizations`); n != "0" {
		t.Fatalf("validation refusals left %s organizations", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM organization_town_records`); n != "0" {
		t.Fatalf("validation refusals left %s town records", n)
	}
}

func TestCreateOrganizationCrossTownReuseAndLookup(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actorA := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	actorB := townAdmin(t, f, f.tenantB, "boss@glou.test")

	limitA := 50000
	recA, err := f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
		LegalName:          "Harbor Fuel & Ice Corp",
		LocalDisplayName:   "Fuel Co (Town A Private)",
		State:              "MA",
		RegistrationNumber: "MA-770",
		EntityKind:         "corporation",
		Phone:              "508-555-0191",
		ContactEmail:       "private-a@harborfuel.test",
		AccountAllowed:     true,
		AccountLimitCents:  &limitA,
	})
	if err != nil {
		t.Fatalf("town A create: %v", err)
	}

	// Lookup validation and blank query behavior.
	if empty, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantB, auth.OrganizationLookupInput{Query: "   "}); err != nil || len(empty) != 0 {
		t.Fatalf("blank lookup = %v err=%v", empty, err)
	}
	badLimit := 51
	if _, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantB, auth.OrganizationLookupInput{Query: "fuel", Limit: &badLimit}); err == nil {
		t.Fatal("expected 400 for limit > 50")
	} else {
		orgErr(t, err, 400, "limit")
	}
	if _, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantB, auth.OrganizationLookupInput{Query: "fuel", State: "MASS"}); err == nil {
		t.Fatal("expected 400 for invalid state")
	} else {
		orgErr(t, err, 400, "state")
	}

	// Town B lookup sees only global safe fields with AlreadyInThisTown=false and nil LocalRecordID.
	hitsB, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantB, auth.OrganizationLookupInput{Query: "harbor fuel", State: "ma"})
	if err != nil || len(hitsB) != 1 {
		t.Fatalf("town B lookup: %+v err=%v", hitsB, err)
	}
	if hitsB[0].ID != recA.OrganizationID || hitsB[0].AlreadyInThisTown || hitsB[0].LocalRecordID != nil {
		t.Fatalf("town B lookup leak: %+v", hitsB[0])
	}
	// Town A lookup sees AlreadyInThisTown=true and its own LocalRecordID.
	hitsA, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantA, auth.OrganizationLookupInput{RegistrationNumber: "ma-770"})
	if err != nil || len(hitsA) != 1 || !hitsA[0].AlreadyInThisTown || hitsA[0].LocalRecordID == nil || *hitsA[0].LocalRecordID != recA.ID {
		t.Fatalf("town A lookup: %+v err=%v", hitsA, err)
	}

	// Town A creating same org again gets 409 with ExistingID == recA.ID.
	_, err = f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
		LegalName:  "Harbor Fuel & Ice Corp!",
		State:      "MA",
		EntityKind: "corporation",
	})
	dupA := orgErr(t, err, 409, "legalName")
	if dupA.ExistingID != recA.ID {
		t.Fatalf("dupA ExistingID=%s, want %s", dupA.ExistingID, recA.ID)
	}

	// Town A with a conflicting registration number gets 409 on registrationNumber with its own ExistingID.
	_, err = f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
		LegalName:          "Harbor Fuel & Ice Corp",
		State:              "MA",
		RegistrationNumber: "MA-999",
		EntityKind:         "corporation",
	})
	conflictRegA := orgErr(t, err, 409, "registrationNumber")
	if conflictRegA.ExistingID != recA.ID {
		t.Fatalf("conflictRegA ExistingID=%s, want %s", conflictRegA.ExistingID, recA.ID)
	}

	// Town B with same (normalized_name, state) and a conflicting registration number gets 409 with safe candidates (zero Town A leaks).
	_, err = f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{
		LegalName:          "Harbor Fuel & Ice Corp",
		State:              "MA",
		RegistrationNumber: "MA-999",
		EntityKind:         "corporation",
	})
	conflictRegB := orgErr(t, err, 409, "registrationNumber")
	if conflictRegB.ExistingID != uuid.Nil || len(conflictRegB.Candidates) != 1 ||
		conflictRegB.Candidates[0].ID != recA.OrganizationID ||
		conflictRegB.Candidates[0].RegistrationNumber != "MA-770" ||
		conflictRegB.Candidates[0].AlreadyInThisTown ||
		conflictRegB.Candidates[0].LocalRecordID != nil {
		t.Fatalf("conflictRegB = %+v", conflictRegB)
	}

	// Town B matches by registration number (even with different typed name) and reuses global org without seeing Town A's local settings.
	recB, err := f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{
		LegalName:          "Harbor Fuel Alias",
		State:              "MA",
		RegistrationNumber: "ma-770",
		EntityKind:         "corporation",
	})
	if err != nil {
		t.Fatalf("town B link by reg: %v", err)
	}
	if !recB.ExistingOrganization || recB.OrganizationID != recA.OrganizationID || recB.ID == recA.ID {
		t.Fatalf("town B link result: %+v", recB)
	}
	if recB.LocalDisplayName != nil || recB.AccountAllowed || recB.AccountLimitCents != nil {
		t.Fatalf("town B leaked town A local settings: %+v", recB)
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE tenant_id=$1 AND action='organization.linked' AND detail->>'organizationRecordId'=$2`, f.tenantB, recB.ID.String()); n != "1" {
		t.Fatalf("town B linked audit rows: %s", n)
	}

	// Explicit organizationId link + 404 on unknown and deactivated global orgs.
	missingID := uuid.New()
	_, err = f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{OrganizationID: &missingID})
	orgErr(t, err, 404, "organizationId")

	var deactivatedOrgID uuid.UUID
	superExec(t, f, `INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, status) VALUES ('Closed Marine LLC', 'closed marine llc', 'MA', 'llc', 'deactivated')`)
	deactRows := superQuery(t, f, `SELECT id::text FROM organizations WHERE normalized_name = 'closed marine llc'`)
	deactivatedOrgID, err = uuid.Parse(deactRows[0])
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{OrganizationID: &deactivatedOrgID})
	orgErr(t, err, 404, "organizationId")
}

func TestCreateOrganizationNamelessStateWarningAndOverride(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actorA := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	actorB := townAdmin(t, f, f.tenantB, "boss@glou.test")

	recA, err := f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
		LegalName:    "Cape Cod Boatyard LLC",
		State:        "MA",
		EntityKind:   "llc",
		ContactEmail: "secret@boatyard.test",
		Phone:        "508-555-0177",
	})
	if err != nil {
		t.Fatalf("seed org A: %v", err)
	}

	// Empty state in Town B warns with safe candidates (AlreadyInThisTown=false, LocalRecordID=nil).
	_, err = f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{
		LegalName:  "  Cape   Cod Boatyard LLC! ",
		EntityKind: "llc",
	})
	warnB := orgErr(t, err, 409, "legalName")
	if len(warnB.Candidates) != 1 || warnB.Candidates[0].ID != recA.OrganizationID || warnB.Candidates[0].AlreadyInThisTown || warnB.Candidates[0].LocalRecordID != nil {
		t.Fatalf("warnB candidates: %+v", warnB.Candidates)
	}

	// Empty state in Town A warns with AlreadyInThisTown=true and LocalRecordID=&recA.ID.
	_, err = f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
		LegalName:  "Cape Cod Boatyard LLC",
		EntityKind: "llc",
	})
	warnA := orgErr(t, err, 409, "legalName")
	if len(warnA.Candidates) != 1 || !warnA.Candidates[0].AlreadyInThisTown || warnA.Candidates[0].LocalRecordID == nil || *warnA.Candidates[0].LocalRecordID != recA.ID {
		t.Fatalf("warnA candidates: %+v", warnA.Candidates)
	}

	// AllowDuplicateName=true creates a separate global org and links it to Town B.
	recB, err := f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{
		LegalName:          "Cape Cod Boatyard LLC",
		EntityKind:         "llc",
		AllowDuplicateName: true,
	})
	if err != nil {
		t.Fatalf("override create: %v", err)
	}
	if recB.ExistingOrganization || recB.OrganizationID == recA.OrganizationID || recB.State != "" {
		t.Fatalf("override result: %+v", recB)
	}
}

func TestCreateOrganizationRollbackAndFeedGuard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")

	// 1. Audit failure rolls back BOTH organizations and organization_town_records atomically.
	superExec(t, f, `ALTER TABLE admin_audit_log ADD CONSTRAINT test_no_org_audit CHECK (false) NOT VALID`)
	_, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, auth.OrganizationInput{
		LegalName:  "Rollback Marine LLC",
		State:      "MA",
		EntityKind: "llc",
	})
	superExec(t, f, `ALTER TABLE admin_audit_log DROP CONSTRAINT IF EXISTS test_no_org_audit`)
	if err == nil {
		t.Fatal("expected audit failure to fail CreateOrganization")
	}
	if n := count(t, f, `SELECT count(*)::text FROM organizations WHERE normalized_name='rollback marine llc'`); n != "0" {
		t.Fatalf("organization survived rollback: %s", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM organization_town_records`); n != "0" {
		t.Fatalf("town record survived rollback: %s", n)
	}

	// 2. Feed failure inside feed.Guard is dropped and reported, while organization + audit still commit.
	var dropped []string
	prev := feed.OnDrop(func(kind string, _ error) { dropped = append(dropped, kind) })
	t.Cleanup(func() { feed.OnDrop(prev) })
	superExec(t, f, `ALTER TABLE activity_feed ADD CONSTRAINT test_no_org_feed CHECK (false) NOT VALID`)
	t.Cleanup(func() { superExec(t, f, `ALTER TABLE activity_feed DROP CONSTRAINT IF EXISTS test_no_org_feed`) })

	res, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, auth.OrganizationInput{
		LegalName:  "Feed Guard Marine LLC",
		State:      "MA",
		EntityKind: "llc",
	})
	if err != nil {
		t.Fatalf("feed failure must not fail CreateOrganization: %v", err)
	}
	if n := count(t, f, `SELECT count(*)::text FROM organization_town_records WHERE id=$1`, res.ID); n != "1" {
		t.Fatalf("town record missing after feed drop: %s", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='organization.created' AND detail->>'organizationRecordId'=$1`, res.ID.String()); n != "1" {
		t.Fatalf("audit row missing after feed drop: %s", n)
	}
	if len(dropped) != 1 || dropped[0] != "organization.created" {
		t.Fatalf("dropped feed rows = %v, want [organization.created]", dropped)
	}
}

func TestCreateOrganizationConcurrentDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actorA := townAdmin(t, f, f.tenantA, "boss@ptown.test")
	actorB := townAdmin(t, f, f.tenantB, "boss@glou.test")

	// Same-town race: 6 concurrent creates -> 1 success, 5 deterministic 409s with matching ExistingID, zero 500s.
	const workers = 6
	start := make(chan struct{})
	type outcome struct {
		res auth.OrganizationResult
		err error
	}
	results := make(chan outcome, workers)
	for range workers {
		go func() {
			<-start
			r, err := f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
				LegalName:          "Concurrent Harbor LLC",
				State:              "MA",
				RegistrationNumber: "MA-RACE-1",
				EntityKind:         "llc",
			})
			results <- outcome{res: r, err: err}
		}()
	}
	close(start)

	var winner auth.OrganizationResult
	wins, conflicts := 0, 0
	var conflictIDs []uuid.UUID
	for range workers {
		o := <-results
		if o.err == nil {
			wins++
			winner = o.res
			continue
		}
		oe, ok := errors.AsType[*auth.OrganizationError](o.err)
		if !ok || oe.Status != 409 || oe.ExistingID == uuid.Nil {
			t.Fatalf("unexpected concurrent error: %v", o.err)
		}
		conflicts++
		conflictIDs = append(conflictIDs, oe.ExistingID)
	}
	if wins != 1 || conflicts != workers-1 {
		t.Fatalf("same-town race: wins=%d conflicts=%d, want 1 and %d", wins, conflicts, workers-1)
	}
	for _, cid := range conflictIDs {
		if cid != winner.ID {
			t.Fatalf("conflict ExistingID=%s, want winner %s", cid, winner.ID)
		}
	}

	// Cross-town race: Town A and Town B concurrently create the same global organization -> both succeed sharing one global ID.
	for i := range 5 {
		name := "Cross Town Race " + string(rune('A'+i)) + " LLC"
		reg := "MA-XRACE-" + string(rune('A'+i))
		gate := make(chan struct{})
		chA := make(chan outcome, 1)
		chB := make(chan outcome, 1)
		go func() {
			<-gate
			r, err := f.svc.CreateOrganization(ctx, actorA, f.tenantA, auth.OrganizationInput{
				LegalName: name, State: "MA", RegistrationNumber: reg, EntityKind: "llc",
			})
			chA <- outcome{res: r, err: err}
		}()
		go func() {
			<-gate
			r, err := f.svc.CreateOrganization(ctx, actorB, f.tenantB, auth.OrganizationInput{
				LegalName: name, State: "MA", RegistrationNumber: reg, EntityKind: "llc",
			})
			chB <- outcome{res: r, err: err}
		}()
		close(gate)
		outA, outB := <-chA, <-chB
		if outA.err != nil || outB.err != nil {
			t.Fatalf("cross-town race %d failed: errA=%v errB=%v", i, outA.err, outB.err)
		}
		if outA.res.OrganizationID != outB.res.OrganizationID || outA.res.ID == outB.res.ID {
			t.Fatalf("cross-town race %d mismatch: A=%+v B=%+v", i, outA.res, outB.res)
		}
	}
}

func TestOrganizationInputSanitizationAndLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	actor := townAdmin(t, f, f.tenantA, "boss@ptown.test")

	for _, badState := range []string{"M\x00", "MA\x00", "\x00", "M\xff"} {
		if _, err := auth.NormalizeOrganizationState(badState); err == nil {
			t.Fatalf("NormalizeOrganizationState(%q): want error, got nil", badState)
		}
	}

	validAddr := func(mut func(*auth.OrganizationAddress)) *auth.OrganizationAddress {
		a := &auth.OrganizationAddress{
			Street:  "1 Pier Way",
			Street2: "Suite 2",
			City:    "Provincetown",
			State:   "MA",
			Zip:     "02657",
		}
		mut(a)
		return a
	}

	someOrgID := uuid.New()
	createCases := []struct {
		name  string
		in    auth.OrganizationInput
		field string
	}{
		// NUL byte rejection across every string input.
		{"nul legalName", auth.OrganizationInput{LegalName: "Acme\x00LLC", State: "MA", EntityKind: "llc"}, "legalName"},
		{"nul only legalName", auth.OrganizationInput{LegalName: "\x00", State: "MA", EntityKind: "llc"}, "legalName"},
		{"nul localDisplayName new", auth.OrganizationInput{LegalName: "Acme LLC", LocalDisplayName: "Bad\x00Alias", State: "MA", EntityKind: "llc"}, "localDisplayName"},
		{"nul localDisplayName link", auth.OrganizationInput{OrganizationID: &someOrgID, LocalDisplayName: "Bad\x00Alias"}, "localDisplayName"},
		{"nul registrationNumber", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", RegistrationNumber: "MA\x00999", EntityKind: "llc"}, "registrationNumber"},
		{"nul state", auth.OrganizationInput{LegalName: "Acme LLC", State: "M\x00", EntityKind: "llc"}, "state"},
		{"nul entityKind", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc\x00"}, "entityKind"},
		{"nul phone", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", Phone: "508-555-0199\x00"}, "phone"},
		{"nul email", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", Email: "\x00"}, "email"},
		{"nul contactEmail", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", ContactEmail: "a\x00b@example.test"}, "contactEmail"},
		{"nul quoted contactEmail", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", ContactEmail: "\"a\x00b\"@example.test"}, "contactEmail"},
		{"nul mailingAddress street", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street = "1\x00Main" })}, "mailingAddress"},
		{"nul mailingAddress street2", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street2 = "Suite\x002" })}, "mailingAddress"},
		{"nul mailingAddress city", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.City = "P\x00town" })}, "mailingAddress"},
		{"nul mailingAddress state", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.State = "M\x00" })}, "mailingAddress"},
		{"nul mailingAddress zip", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Zip = "026\x007" })}, "mailingAddress"},
		{"nul mailingAddress incomplete street2", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: &auth.OrganizationAddress{Street2: "\x00"}}, "mailingAddress"},

		// Invalid UTF-8 byte rejection across every string input.
		{"invalid utf8 legalName", auth.OrganizationInput{LegalName: "Acme\xffLLC", State: "MA", EntityKind: "llc"}, "legalName"},
		{"invalid utf8 localDisplayName new", auth.OrganizationInput{LegalName: "Acme LLC", LocalDisplayName: "Bad\xffAlias", State: "MA", EntityKind: "llc"}, "localDisplayName"},
		{"invalid utf8 localDisplayName link", auth.OrganizationInput{OrganizationID: &someOrgID, LocalDisplayName: "Bad\xffAlias"}, "localDisplayName"},
		{"invalid utf8 registrationNumber", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", RegistrationNumber: "MA\xff999", EntityKind: "llc"}, "registrationNumber"},
		{"invalid utf8 state", auth.OrganizationInput{LegalName: "Acme LLC", State: "M\xff", EntityKind: "llc"}, "state"},
		{"invalid utf8 entityKind", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc\xff"}, "entityKind"},
		{"invalid utf8 phone", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", Phone: "508-555-0199\xff"}, "phone"},
		{"invalid utf8 contactEmail", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", ContactEmail: "a\xff@example.test"}, "contactEmail"},
		{"invalid utf8 mailingAddress street", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street = "1\xffMain" })}, "mailingAddress"},
		{"invalid utf8 mailingAddress street2", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street2 = "Suite\xff2" })}, "mailingAddress"},
		{"invalid utf8 mailingAddress city", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.City = "P\xfftown" })}, "mailingAddress"},
		{"invalid utf8 mailingAddress state", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.State = "M\xff" })}, "mailingAddress"},
		{"invalid utf8 mailingAddress zip", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Zip = "026\xff7" })}, "mailingAddress"},

		// Maximum rune length limits.
		{"legalName over 200 ascii", auth.OrganizationInput{LegalName: strings.Repeat("a", 201), State: "MA", EntityKind: "llc"}, "legalName"},
		{"legalName over 200 multibyte", auth.OrganizationInput{LegalName: strings.Repeat("é", 201), State: "MA", EntityKind: "llc"}, "legalName"},
		{"legalName 10000 chars", auth.OrganizationInput{LegalName: strings.Repeat("a", 10000), State: "MA", EntityKind: "llc"}, "legalName"},
		{"localDisplayName over 200 new", auth.OrganizationInput{LegalName: "Acme LLC", LocalDisplayName: strings.Repeat("b", 201), State: "MA", EntityKind: "llc"}, "localDisplayName"},
		{"localDisplayName over 200 link", auth.OrganizationInput{OrganizationID: &someOrgID, LocalDisplayName: strings.Repeat("b", 201)}, "localDisplayName"},
		{"registrationNumber over 100", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", RegistrationNumber: strings.Repeat("9", 101), EntityKind: "llc"}, "registrationNumber"},
		{"contactEmail over 254", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", ContactEmail: strings.Repeat("a", 245) + "@example.test"}, "contactEmail"},
		{"mailingAddress street over 200", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street = strings.Repeat("s", 201) })}, "mailingAddress"},
		{"mailingAddress street2 over 200", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Street2 = strings.Repeat("s", 201) })}, "mailingAddress"},
		{"mailingAddress city over 100", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.City = strings.Repeat("c", 101) })}, "mailingAddress"},
		{"mailingAddress state over 20", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.State = strings.Repeat("M", 21) })}, "mailingAddress"},
		{"mailingAddress zip over 20", auth.OrganizationInput{LegalName: "Acme LLC", State: "MA", EntityKind: "llc", MailingAddress: validAddr(func(a *auth.OrganizationAddress) { a.Zip = strings.Repeat("0", 21) })}, "mailingAddress"},
	}
	for _, tc := range createCases {
		t.Run("create/"+tc.name, func(t *testing.T) {
			_, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, tc.in)
			orgErr(t, err, 400, tc.field)
		})
	}

	lookupCases := []struct {
		name  string
		in    auth.OrganizationLookupInput
		field string
	}{
		{"nul q", auth.OrganizationLookupInput{Query: "acme\x00llc"}, "q"},
		{"nul spaces q", auth.OrganizationLookupInput{Query: " \x00 "}, "q"},
		{"invalid utf8 q", auth.OrganizationLookupInput{Query: "acme\xffllc"}, "q"},
		{"over-length q", auth.OrganizationLookupInput{Query: strings.Repeat("q", 101)}, "q"},
		{"nul registrationNumber", auth.OrganizationLookupInput{RegistrationNumber: "ma\x001"}, "registrationNumber"},
		{"invalid utf8 registrationNumber", auth.OrganizationLookupInput{RegistrationNumber: "ma\xff1"}, "registrationNumber"},
		{"over-length registrationNumber", auth.OrganizationLookupInput{RegistrationNumber: strings.Repeat("9", 101)}, "registrationNumber"},
		{"nul state", auth.OrganizationLookupInput{Query: "acme", State: "M\x00"}, "state"},
		{"invalid utf8 state", auth.OrganizationLookupInput{Query: "acme", State: "M\xff"}, "state"},
	}
	for _, tc := range lookupCases {
		t.Run("lookup/"+tc.name, func(t *testing.T) {
			_, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantA, tc.in)
			orgErr(t, err, 400, tc.field)
		})
	}

	if n := count(t, f, `SELECT count(*)::text FROM organizations`); n != "0" {
		t.Fatalf("sanitization refusals left %s organizations", n)
	}
	if n := count(t, f, `SELECT count(*)::text FROM organization_town_records`); n != "0" {
		t.Fatalf("sanitization refusals left %s town records", n)
	}

	// Exact rune boundaries succeed and remain searchable through lookup.
	maxReg := strings.Repeat("R", 100)
	maxName := "Harbor " + strings.Repeat("é", 193)
	res, err := f.svc.CreateOrganization(ctx, actor, f.tenantA, auth.OrganizationInput{
		LegalName:          "  " + maxName + "  ",
		LocalDisplayName:   strings.Repeat("é", 200),
		State:              "MA",
		RegistrationNumber: maxReg,
		EntityKind:         "llc",
		MailingAddress: &auth.OrganizationAddress{
			Street:  strings.Repeat("S", 200),
			Street2: strings.Repeat("T", 200),
			City:    strings.Repeat("C", 100),
			State:   strings.Repeat("M", 20),
			Zip:     strings.Repeat("0", 20),
		},
	})
	if err != nil {
		t.Fatalf("exact boundary CreateOrganization: %v", err)
	}
	hits, err := f.svc.LookupGlobalOrganizations(ctx, f.tenantA, auth.OrganizationLookupInput{
		RegistrationNumber: maxReg,
	})
	if err != nil || len(hits) != 1 || hits[0].ID != res.OrganizationID {
		t.Fatalf("lookup exact 100-rune registrationNumber: hits=%+v err=%v", hits, err)
	}
}
