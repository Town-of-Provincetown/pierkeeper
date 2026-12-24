package previewdb_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestOpenSignInOnlyOnAPreviewHost(t *testing.T) {
	const host = "web-pierkeeper-pr-12.up.railway.app"
	for _, c := range []struct {
		env, host string
		want      bool
	}{
		{"pierkeeper-pr-12", host, true},
		{"pierkeeper-pr-12", "staging.pierkeeper.com", false},
		{"pierkeeper-pr-12", "up.railway.app.example.com", false},
		{"staging", host, false},
		{"production", host, false},
		{"dev", host, false},
		{"", host, false},
	} {
		if got := previewdb.OpenSignIn(c.env, c.host); got != c.want {
			t.Errorf("OpenSignIn(%q, %q) = %v, want %v", c.env, c.host, got, c.want)
		}
	}
}

// A preview gets the three demo people once, with no password. A later deploy keeps the changes
// of a reviewer. The shared dev site does not get them.
func TestSeedMakesTheDemoPeopleOfAPreview(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	conn, err := pgx.Connect(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	people := func() (n, superusers, passwords int) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE i.is_platform_admin), count(i.password_hash)
			FROM identities i JOIN identity_emails e ON e.identity_id = i.id WHERE e.email = ANY($1)`,
			[]string{previewdb.CustomerEmail, previewdb.AdminEmail, previewdb.SuperuserEmail}).Scan(&n, &superusers, &passwords); err != nil {
			t.Fatal(err)
		}
		return
	}

	if _, err := previewdb.Seed(ctx, previewdb.Config{TargetURL: target, EnvironmentName: "dev"}); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := people(); n != 0 {
		t.Fatalf("dev got %d demo people, want 0", n)
	}

	cfg := previewdb.Config{TargetURL: target, EnvironmentName: "pierkeeper-pr-12"}
	if _, err := previewdb.Seed(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if n, su, pw := people(); n != 3 || su != 1 || pw != 0 {
		t.Fatalf("people = %d, superusers = %d, passwords = %d; want 3, 1, 0", n, su, pw)
	}
	var records string
	if err := conn.QueryRow(ctx, `SELECT string_agg(t.slug || ' ' || u.role || ' ' || cardinality(u.permissions), ', ' ORDER BY u.role)
		FROM users u JOIN tenants t ON t.id = u.tenant_id WHERE u.email LIKE 'preview-%@example.com'`).Scan(&records); err != nil || records != "provincetown-ma admin 2, provincetown-ma user 0" {
		t.Fatalf("records = %q, %v", records, err)
	}

	// The harbormaster can find the vessel. A preview from before the registration gets it too.
	registered := func() (n int) {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM tenant_vessel_usage u JOIN vessels v ON v.id = u.vessel_id
			JOIN tenants t ON t.id = u.tenant_id AND t.slug = 'provincetown-ma'
			JOIN identity_emails e ON e.identity_id = v.identity_id WHERE e.email = $1`, previewdb.CustomerEmail).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	if n := registered(); n != 4 {
		t.Fatalf("the municipality sees %d demo vessels, want 4", n)
	}
	if _, err := conn.Exec(ctx, `DELETE FROM tenant_vessel_registrations`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE vessels SET name = 'Renamed' WHERE name = 'Demo Tide'`); err != nil {
		t.Fatal(err)
	}
	if _, err := previewdb.Seed(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	var vessels string
	if err := conn.QueryRow(ctx, `SELECT string_agg(v.name, ',' ORDER BY v.name) FROM vessels v JOIN identity_emails e ON e.identity_id = v.identity_id WHERE e.email = $1`, previewdb.CustomerEmail).Scan(&vessels); err != nil || vessels != "Renamed,Sea Breeze,Sea Breeze,Sea Breeze" {
		t.Fatalf("the customer's vessels after the next deploy = %q, %v; want the renamed one", vessels, err)
	}
	if n := registered(); n != 4 {
		t.Fatalf("after the next deploy the municipality sees %d demo vessels, want 4", n)
	}
}
