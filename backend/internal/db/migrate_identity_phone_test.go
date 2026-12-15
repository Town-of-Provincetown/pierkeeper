package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0112: an identity may have no email. It gains a phone column (E.164, not unique).
// Every identity needs an email or a phone. users.email also accepts NULL.
// Down restores NOT NULL and drops phone. It refuses while a phone-only identity exists.
func TestMigration0112Up(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(112); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 112: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	var nullable string
	if err := super.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name='identities' AND column_name='email'`).Scan(&nullable); err != nil || nullable != "YES" {
		t.Fatalf("identities.email must be nullable: %q %v", nullable, err)
	}
	var phoneCols int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name='identities' AND column_name='phone'`).Scan(&phoneCols); err != nil || phoneCols != 1 {
		t.Fatalf("identities.phone must exist: %d %v", phoneCols, err)
	}

	expectFail := func(constraint, sql string, args ...any) {
		t.Helper()
		_, err := super.Exec(ctx, sql, args...)
		if err == nil || !strings.Contains(err.Error(), constraint) {
			t.Fatalf("want %s to refuse %q, got %v", constraint, sql, err)
		}
	}
	expectOK := func(sql string, args ...any) {
		t.Helper()
		if _, err := super.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	expectFail("identities_contact_check", `INSERT INTO identities (email, phone) VALUES (NULL, NULL)`)
	expectOK(`INSERT INTO identities (email, phone) VALUES (NULL, '+15085550142')`)
	expectOK(`INSERT INTO identities (email, phone) VALUES (NULL, '+15085550143')`)
	expectOK(`INSERT INTO identities (email, phone) VALUES (NULL, '+15085550142')`) // a phone is not unique
	expectOK(`INSERT INTO identities (email, phone) VALUES ('m112@example.test', NULL)`)
	expectFail("identities_phone_check", `INSERT INTO identities (email, phone) VALUES ('m112b@example.test', '5085550142')`)
	expectFail("identities_phone_check", `INSERT INTO identities (email, phone) VALUES ('m112c@example.test', '+0123')`)
	expectFail("identities_email_key", `INSERT INTO identities (email) VALUES ('m112@example.test')`) // email stays unique

	// users.email is nullable: two records in one town with no email.
	var tid string
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('m112','M town') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	for _, phone := range []string{"+15085550150", "+15085550151"} {
		var iid string
		if err := super.QueryRow(ctx, `INSERT INTO identities (phone) VALUES ($1) RETURNING id`, phone).Scan(&iid); err != nil {
			t.Fatal(err)
		}
		expectOK(`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,NULL,'user')`, tid, iid)
	}
}

func TestMigration0112Down(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	if err := m.Migrate(112); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 112: %v", err)
	}
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()
	var iid string
	if err := super.QueryRow(ctx, `INSERT INTO identities (phone) VALUES ('+15085550199') RETURNING id`).Scan(&iid); err != nil {
		t.Fatal(err)
	}
	// A phone-only identity exists: down must refuse and never invent an email.
	err = m.Migrate(111)
	if err == nil || !strings.Contains(err.Error(), "identities without an email exist") {
		t.Fatalf("down must refuse with a clear message, got %v", err)
	}
	// The failed step leaves the version dirty. The step ran in one transaction and changed
	// nothing, so mark the database as still at 112.
	if _, dirty, _ := m.Version(); dirty {
		if err := m.Force(112); err != nil {
			t.Fatal(err)
		}
	}
	// Remove every row that blocks the down step: phone-only identities and null-email records.
	if _, err := super.Exec(ctx, `DELETE FROM users WHERE email IS NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := super.Exec(ctx, `DELETE FROM identities WHERE email IS NULL`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(111); err != nil {
		t.Fatalf("down after cleanup: %v", err)
	}
	var phoneCols int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name='identities' AND column_name='phone'`).Scan(&phoneCols); err != nil || phoneCols != 0 {
		t.Fatalf("phone must be gone: %d %v", phoneCols, err)
	}
	var nullable string
	if err := super.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name='identities' AND column_name='email'`).Scan(&nullable); err != nil || nullable != "NO" {
		t.Fatalf("identities.email must be NOT NULL again: %q %v", nullable, err)
	}
	if err := super.QueryRow(ctx, `SELECT is_nullable FROM information_schema.columns
		WHERE table_name='users' AND column_name='email'`).Scan(&nullable); err != nil || nullable != "NO" {
		t.Fatalf("users.email must be NOT NULL again: %q %v", nullable, err)
	}
	if err := m.Migrate(112); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
