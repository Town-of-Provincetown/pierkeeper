package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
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
