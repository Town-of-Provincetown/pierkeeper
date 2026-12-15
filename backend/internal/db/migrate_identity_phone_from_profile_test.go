package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0113: the profile "phone" value that can become a phone moves to identities.phone.
// A value that does not read as a phone ("call after 5") stays in profile_values. An identity
// that already has a phone keeps it. Down copies the column back into profile_values.
func TestMigration0113UpAndDown(t *testing.T) {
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

	seed := func(email, profile string, phone *string) string {
		t.Helper()
		var id string
		if err := super.QueryRow(ctx, `INSERT INTO identities (email, phone, profile_values)
			VALUES ($1, $2, $3::jsonb) RETURNING id`, email, phone, profile).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	existing := "+15085550199"
	us := seed("m113a@example.test", `{"phone":"508-555-0142","full_name":"A"}`, nil)
	paren := seed("m113b@example.test", `{"phone":"(508) 555 0142"}`, nil)
	intl := seed("m113c@example.test", `{"phone":"+44 20 7946 0958"}`, nil)
	text := seed("m113d@example.test", `{"phone":"call after 5"}`, nil)
	blank := seed("m113e@example.test", `{"phone":""}`, nil)
	kept := seed("m113f@example.test", `{"phone":"508-555-0142"}`, &existing)

	if err := m.Migrate(113); err != nil {
		t.Fatalf("up: %v", err)
	}
	read := func(id string) (phone *string, key *string) {
		t.Helper()
		if err := super.QueryRow(ctx, `SELECT phone, profile_values->>'phone' FROM identities WHERE id=$1`, id).Scan(&phone, &key); err != nil {
			t.Fatal(err)
		}
		return
	}
	for id, want := range map[string]string{us: "+15085550142", paren: "+15085550142", intl: "+442079460958"} {
		p, k := read(id)
		if p == nil || *p != want || k != nil {
			t.Fatalf("%s: phone %v key %v, want %s and no key", id, p, k, want)
		}
	}
	var name string
	if err := super.QueryRow(ctx, `SELECT profile_values->>'full_name' FROM identities WHERE id=$1`, us).Scan(&name); err != nil || name != "A" {
		t.Fatalf("other keys must stay: %q %v", name, err)
	}
	if p, k := read(text); p != nil || k == nil || *k != "call after 5" {
		t.Fatalf("text value must stay: %v %v", p, k)
	}
	if p, k := read(blank); p != nil || k == nil || *k != "" {
		t.Fatalf("blank value must stay: %v %v", p, k)
	}
	if p, _ := read(kept); p == nil || *p != existing {
		t.Fatalf("existing phone must stay: %v", p)
	}

	// Down copies the column back as stored. It is idempotent and does not clear the column.
	for i := 0; i < 2; i++ {
		if err := m.Migrate(112); err != nil {
			t.Fatalf("down: %v", err)
		}
		if p, k := read(us); p == nil || *p != "+15085550142" || k == nil || *k != "+15085550142" {
			t.Fatalf("down: %v %v", p, k)
		}
		if _, k := read(text); k == nil || *k != "call after 5" {
			t.Fatalf("down must not touch a text value: %v", k)
		}
		if err := m.Migrate(113); err != nil {
			t.Fatalf("up again: %v", err)
		}
	}
}
