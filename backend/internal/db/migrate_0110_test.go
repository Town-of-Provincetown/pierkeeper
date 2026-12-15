package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0110: identity_memberships() returns has_activity: the identity holds a permit or
// an application (of any status) in that town. Two towns prove that the function reads only the
// passed identity's rows. The app role reads it, because the app role is NOBYPASSRLS and gets
// the rows only through the SECURITY DEFINER function. Down restores the 0106 shape.
func TestMigration0110MembershipActivity(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(110); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 110: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := super.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	id := func(sql string, args ...any) string {
		t.Helper()
		var out string
		if err := super.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	tenant := func(slug, name string) string {
		return id(`INSERT INTO tenants (slug,name) VALUES ($1,$2) RETURNING id`, slug, name)
	}
	identity := func(email string) string {
		return id(`INSERT INTO identities (email,status) VALUES ($1,'active') RETURNING id`, email)
	}
	user := func(tenantID, identityID, email string) string {
		return id(`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user') RETURNING id`,
			tenantID, identityID, email)
	}
	permitType := func(tenantID string) string {
		return id(`WITH g AS (
			   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'5110')
			   ON CONFLICT (tenant_id, code) DO UPDATE SET code = EXCLUDED.code RETURNING id
			 )
			 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
			 SELECT $1,'General permit','general-0110','',0,g.id,'t','annual','none' FROM g RETURNING id`, tenantID)
	}

	// Town A and town B. Ann is a member of both. Bob is a member of B only.
	// Ann has an application in A. Bob has a permit in B. Ann has nothing in B.
	a := tenant("m110a", "A town")
	b := tenant("m110b", "B town")
	ann := identity("ann@m110.io")
	bob := identity("bob@m110.io")
	annA := user(a, ann, "ann@m110.io")
	_ = user(b, ann, "ann@m110.io")
	bobB := user(b, bob, "bob@m110.io")
	ptA := permitType(a)
	ptB := permitType(b)
	exec(`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,application_number,status)
		VALUES ($1,$2,$3,1,'submitted')`, a, annA, ptA)
	exec(`INSERT INTO permits (tenant_id,holder_user_id,permit_type_id,status)
		VALUES ($1,$2,$3,'active')`, b, bobB, ptB)

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn)) // the app role, no tenant set
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	activity := func(identityID string) map[string]bool {
		t.Helper()
		rows, err := app.Query(ctx, `SELECT slug, has_activity FROM identity_memberships($1)`, identityID)
		if err != nil {
			t.Fatalf("identity_memberships: %v", err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var slug string
			var has bool
			if err := rows.Scan(&slug, &has); err != nil {
				t.Fatal(err)
			}
			out[slug] = has
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if got := activity(ann); len(got) != 2 || !got["m110a"] || got["m110b"] {
		t.Fatalf("ann: want m110a=true m110b=false, got %v", got)
	}
	if got := activity(bob); len(got) != 1 || !got["m110b"] {
		t.Fatalf("bob: want only m110b=true, got %v", got)
	}
	// A permit counts on its own (no application), and of any status: give Ann an expired
	// permit in B.
	exec(`INSERT INTO permits (tenant_id,holder_user_id,permit_type_id,status)
		SELECT $1, u.id, $2, 'expired' FROM users u WHERE u.tenant_id=$1 AND u.identity_id=$3`, b, ptB, ann)
	if got := activity(ann); !got["m110b"] {
		t.Fatalf("a permit of any status must count, got %v", got)
	}

	// Down restores the 0106 shape (no has_activity); up again works.
	if err := m.Migrate(109); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := super.Exec(ctx, `SELECT has_activity FROM identity_memberships($1)`, ann); err == nil {
		t.Fatal("down must remove has_activity")
	}
	var slug string
	if err := app.QueryRow(ctx, `SELECT slug FROM identity_memberships($1)`, bob).Scan(&slug); err != nil || slug != "m110b" {
		t.Fatalf("after down, the app role must still read the 0106 shape: %q %v", slug, err)
	}
	if err := m.Migrate(110); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if got := activity(bob); !got["m110b"] {
		t.Fatalf("after up again: got %v", got)
	}
}
