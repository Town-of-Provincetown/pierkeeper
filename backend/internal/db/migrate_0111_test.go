package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0111: has_activity also counts a sale, an invoice and a charge held by the identity
// in that town. Each case has a person with one such row in town A and nothing in town B. The app
// role reads the function. Down restores the 0110 behaviour (a sale alone is false); up again works.
func TestMigration0111MembershipPurchaseActivity(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(111); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 111: %v", err)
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
	a := id(`INSERT INTO tenants (slug,name) VALUES ('m111a','A town') RETURNING id`)
	b := id(`INSERT INTO tenants (slug,name) VALUES ('m111b','B town') RETURNING id`)
	// One person for each kind of row. Each is a member of A and B.
	people := map[string]string{}  // kind -> identity id
	holders := map[string]string{} // kind -> user id in A
	for _, kind := range []string{"sale", "invoice", "charge"} {
		email := kind + "@m111.io"
		ident := id(`INSERT INTO identities (email,status) VALUES ($1,'active') RETURNING id`, email)
		people[kind] = ident
		holders[kind] = id(`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user') RETURNING id`, a, ident, email)
		exec(`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user')`, b, ident, email)
	}
	exec(`INSERT INTO sales (tenant_id,holder_user_id,settlement,total_cents) VALUES ($1,$2,'paid',100)`, a, holders["sale"])
	exec(`INSERT INTO invoices (tenant_id,holder_user_id,invoice_number) VALUES ($1,$2,1)`, a, holders["invoice"])
	exec(`INSERT INTO charges (tenant_id,holder_user_id,amount_cents,description,gl_code,kind)
		VALUES ($1,$2,100,'Fee','4000','manual')`, a, holders["charge"])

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

	for kind, ident := range people {
		if got := activity(ident); len(got) != 2 || !got["m111a"] || got["m111b"] {
			t.Fatalf("%s: want m111a=true m111b=false, got %v", kind, got)
		}
	}

	// Down restores 0110: a sale, an invoice or a charge alone is not activity.
	if err := m.Migrate(110); err != nil {
		t.Fatalf("down: %v", err)
	}
	for kind, ident := range people {
		if got := activity(ident); len(got) != 2 || got["m111a"] || got["m111b"] {
			t.Fatalf("after down, %s alone must be false, got %v", kind, got)
		}
	}
	if err := m.Migrate(111); err != nil {
		t.Fatalf("up again: %v", err)
	}
	for kind, ident := range people {
		if got := activity(ident); !got["m111a"] || got["m111b"] {
			t.Fatalf("after up again, %s: got %v", kind, got)
		}
	}
}
