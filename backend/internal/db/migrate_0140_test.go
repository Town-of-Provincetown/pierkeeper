package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// Migration 0140: authority_fields and authority_facts platform tables (#424).
// Verifies up, down, relrowsecurity = false, 31 seeded v1 fields, CHECK constraints,
// unique approved slot index, and harbor_app CRUD.
func TestMigration0140AuthorityFacts(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	tableCount := func() int {
		t.Helper()
		var n int
		if err := super.QueryRow(ctx, `
			SELECT count(*) FROM pg_class
			WHERE relname IN ('authority_fields', 'authority_facts') AND relkind = 'r'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if err := m.Migrate(139); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 139: %v", err)
	}
	if tableCount() != 0 {
		t.Fatal("authority_fields / authority_facts exist before 0140")
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0140 up: %v", err)
	}
	if tableCount() != 2 {
		t.Fatalf("tableCount = %d, want 2", tableCount())
	}

	// Both tables are platform data: RLS must be false.
	for _, tbl := range []string{"authority_fields", "authority_facts"} {
		var rls bool
		if err := super.QueryRow(ctx, `SELECT relrowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls); err != nil || rls {
			t.Fatalf("%s relrowsecurity = %v (%v), want false", tbl, rls, err)
		}
	}

	// Seed a town (non-customer town, no tenants row).
	if _, err := super.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, geom, display_geom)
		VALUES (
			'2500155535', 'Provincetown', 'MA', 'provincetown-ma',
			ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.2 42.0,-70.1 42.0,-70.1 42.1,-70.2 42.1,-70.2 42.0))', 4326))
		)`); err != nil {
		t.Fatalf("seed town: %v", err)
	}

	app, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Verify 31 v1 fields seeded as approved and is_public = true.
	var seededCount, approvedPublicCount int
	if err := app.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE state = 'approved' AND is_public = true AND built_in = true)
		FROM authority_fields`).Scan(&seededCount, &approvedPublicCount); err != nil {
		t.Fatalf("count seeded fields: %v", err)
	}
	if seededCount != 31 || approvedPublicCount != 31 {
		t.Fatalf("seededCount=%d approvedPublicCount=%d, want 31 and 31", seededCount, approvedPublicCount)
	}

	// harbor_app CRUD on authority_fields.
	if _, err := app.Exec(ctx, `
		INSERT INTO authority_fields (key, label, group_key, value_type, state)
		VALUES ('moorings.custom_note', 'Custom note', 'moorings', 'text', 'proposed')`); err != nil {
		t.Fatalf("insert custom field as harbor_app: %v", err)
	}
	if _, err := app.Exec(ctx, `UPDATE authority_fields SET state = 'approved' WHERE key = 'moorings.custom_note'`); err != nil {
		t.Fatalf("update custom field as harbor_app: %v", err)
	}
	if _, err := app.Exec(ctx, `DELETE FROM authority_fields WHERE key = 'moorings.custom_note'`); err != nil {
		t.Fatalf("delete custom field as harbor_app: %v", err)
	}

	// harbor_app CRUD + partial unique approved slot on authority_facts.
	var fact1, fact2, fact3 string
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key, display_order,
			source_url, source_kind, quote, confidence, state
		) VALUES (
			'2500155535', 'moorings.seasonal_fee',
			'{"amount_cents": 20000, "period": "season", "basis": "per_vessel"}'::jsonb,
			'{"residency": "resident"}'::jsonb, 'residency=resident', 1,
			'https://provincetown-ma.gov/harbor', 'official', 'Mooring fee $200/season', 0.95, 'approved'
		) RETURNING id::text`).Scan(&fact1); err != nil {
		t.Fatalf("insert approved fact1: %v", err)
	}

	// Second approved fact in the same slot must fail the partial unique index.
	if _, err := app.Exec(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key,
			source_url, source_kind, state
		) VALUES (
			'2500155535', 'moorings.seasonal_fee',
			'{"amount_cents": 25000, "period": "season", "basis": "per_vessel"}'::jsonb,
			'{"residency": "resident"}'::jsonb, 'residency=resident',
			'https://provincetown-ma.gov/harbor', 'official', 'approved'
		)`); err == nil {
		t.Fatal("duplicate approved fact in same slot succeeded, want unique violation")
	}

	// Proposed and rejected facts in the same slot are allowed alongside approved.
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key,
			source_url, source_kind, state
		) VALUES (
			'2500155535', 'moorings.seasonal_fee',
			'{"amount_cents": 26000, "period": "season", "basis": "per_vessel"}'::jsonb,
			'{"residency": "resident"}'::jsonb, 'residency=resident',
			'https://provincetown-ma.gov/harbor', 'official', 'proposed'
		) RETURNING id::text`).Scan(&fact2); err != nil {
		t.Fatalf("insert proposed fact in occupied slot: %v", err)
	}
	if err := app.QueryRow(ctx, `
		INSERT INTO authority_facts (
			town_geoid, field_key, value, qualifiers, qualifier_key,
			source_url, source_kind, state
		) VALUES (
			'2500155535', 'moorings.seasonal_fee',
			'{"amount_cents": 99900, "period": "season", "basis": "per_vessel"}'::jsonb,
			'{"residency": "resident"}'::jsonb, 'residency=resident',
			'https://provincetown-ma.gov/harbor', 'official', 'rejected'
		) RETURNING id::text`).Scan(&fact3); err != nil {
		t.Fatalf("insert rejected fact in occupied slot: %v", err)
	}

	// Superseding fact1 allows promoting fact2 in the same transaction.
	if _, err := app.Exec(ctx, `
		UPDATE authority_facts
		SET state = 'superseded', superseded_by_fact_id = $2, superseded_at = now()
		WHERE id = $1`, fact1, fact2); err != nil {
		t.Fatalf("supersede fact1: %v", err)
	}
	if _, err := app.Exec(ctx, `UPDATE authority_facts SET state = 'approved' WHERE id = $1`, fact2); err != nil {
		t.Fatalf("approve fact2 after supersede: %v", err)
	}
	if _, err := app.Exec(ctx, `DELETE FROM authority_facts WHERE id = $1`, fact3); err != nil {
		t.Fatalf("delete fact3 as harbor_app: %v", err)
	}

	// CHECK constraints on authority_fields and authority_facts.
	longQuote := strings.Repeat("q", 301)
	badStmts := map[string]string{
		"field bad key format":   `INSERT INTO authority_fields (key, label, group_key, value_type) VALUES ('Office.Bad', 'Bad', 'office', 'text')`,
		"field group mismatch":   `INSERT INTO authority_fields (key, label, group_key, value_type) VALUES ('moorings.test', 'Test', 'office', 'text')`,
		"field empty label":      `INSERT INTO authority_fields (key, label, group_key, value_type) VALUES ('office.test', '  ', 'office', 'text')`,
		"field bad group":        `INSERT INTO authority_fields (key, label, group_key, value_type) VALUES ('other.test', 'Test', 'other', 'text')`,
		"field bad value_type":   `INSERT INTO authority_fields (key, label, group_key, value_type) VALUES ('office.test', 'Test', 'office', 'currency')`,
		"field bad state":        `INSERT INTO authority_fields (key, label, group_key, value_type, state) VALUES ('office.test', 'Test', 'office', 'text', 'superseded')`,
		"field empty unit":       `INSERT INTO authority_fields (key, label, group_key, value_type, unit) VALUES ('office.test', 'Test', 'office', 'text', ' ')`,
		"fact bad source_url":    `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind) VALUES ('2500155535', 'office.hours', '"9-5"', 'ftp://example.com', 'official')`,
		"fact bad source_kind":   `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'blog')`,
		"fact bad linked_from":   `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, linked_from_url) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', 'javascript:alert(1)')`,
		"fact quote > 300":       `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, quote) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', '` + longQuote + `')`,
		"fact confidence < 0":    `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, confidence) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', -0.1)`,
		"fact confidence > 1":    `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, confidence) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', 1.1)`,
		"fact bad state":         `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, state) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', 'archived')`,
		"fact qualifiers array":  `INSERT INTO authority_facts (town_geoid, field_key, value, qualifiers, source_url, source_kind) VALUES ('2500155535', 'office.hours', '"9-5"', '[]'::jsonb, 'https://example.com', 'official')`,
		"fact self supersede":    `UPDATE authority_facts SET state = 'superseded', superseded_by_fact_id = id, superseded_at = now() WHERE id = '` + fact2 + `'`,
		"fact supersede no time": `UPDATE authority_facts SET state = 'superseded', superseded_by_fact_id = '` + fact1 + `', superseded_at = NULL WHERE id = '` + fact2 + `'`,
		"fact superseded no ref": `INSERT INTO authority_facts (town_geoid, field_key, value, source_url, source_kind, state) VALUES ('2500155535', 'office.hours', '"9-5"', 'https://example.com', 'official', 'superseded')`,
	}
	for name, stmt := range badStmts {
		if _, err := app.Exec(ctx, stmt); err == nil {
			t.Fatalf("%s: database accepted invalid row", name)
		}
	}

	// Down migration drops both tables cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0140 down: %v", err)
	}
	if tableCount() != 0 {
		t.Fatalf("tableCount after down = %d, want 0", tableCount())
	}

	// Re-apply 0140 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("0140 up again: %v", err)
	}
	if tableCount() != 2 {
		t.Fatalf("tableCount after re-up = %d, want 2", tableCount())
	}
	if err := app.QueryRow(ctx, `SELECT count(*) FROM authority_fields`).Scan(&seededCount); err != nil || seededCount != 31 {
		t.Fatalf("seededCount after re-up = %d (%v), want 31", seededCount, err)
	}
}
