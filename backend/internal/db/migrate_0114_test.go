package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0114: identity_in_other_towns(identity, town) is true when the identity has a record
// (any status) in a town other than the passed one. The app role runs it with no tenant set.
// Down drops the function; up again restores it.
func TestMigration0114IdentityInOtherTowns(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(114); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 114: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()
	id := func(sql string, args ...any) string {
		t.Helper()
		var out string
		if err := super.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	a := id(`INSERT INTO tenants (slug,name) VALUES ('m114a','A town') RETURNING id`)
	b := id(`INSERT INTO tenants (slug,name) VALUES ('m114b','B town') RETURNING id`)
	alone := id(`INSERT INTO identities (email) VALUES ('alone@m114.io') RETURNING id`)
	both := id(`INSERT INTO identities (email) VALUES ('both@m114.io') RETURNING id`)
	blocked := id(`INSERT INTO identities (email) VALUES ('blocked@m114.io') RETURNING id`)
	for i, row := range [][]string{{a, alone}, {a, both}, {b, both}, {a, blocked}} {
		id(`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user') RETURNING id`, row[0], row[1], string(rune('a'+i))+"@m114.io")
	}
	id(`INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,'y@m114.io','user','deactivated') RETURNING id`, b, blocked)

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	other := func(identity, town string) bool {
		t.Helper()
		var v bool
		if err := app.QueryRow(ctx, `SELECT identity_in_other_towns($1,$2)`, identity, town).Scan(&v); err != nil {
			t.Fatalf("identity_in_other_towns: %v", err)
		}
		return v
	}
	if other(alone, a) || other(alone, b) == false {
		t.Fatalf("alone: false in own town, true from another town")
	}
	if !other(both, a) || !other(both, b) {
		t.Fatal("both: true from each town")
	}
	if !other(blocked, a) {
		t.Fatal("a deactivated record in another town counts")
	}
	if err := m.Migrate(113); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM pg_proc WHERE proname='identity_in_other_towns'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("down must drop the function: %d %v", n, err)
	}
	if err := m.Migrate(114); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
