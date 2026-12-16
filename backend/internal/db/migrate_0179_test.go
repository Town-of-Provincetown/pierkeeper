package db_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// prevMigrationBefore returns the highest embedded up-migration version strictly less than target.
// This keeps migration tests independent of whether intermediate numbered slots exist on the branch.
func prevMigrationBefore(t *testing.T, target uint) uint {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var prev uint
	for _, e := range entries {
		var n uint
		if _, err := fmt.Sscanf(e.Name(), "%d_", &n); err == nil && strings.HasSuffix(e.Name(), ".up.sql") && n < target && n > prev {
			prev = n
		}
	}
	if prev == 0 {
		t.Fatalf("no migration found before %d", target)
	}
	return prev
}

func assertPgCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error code %s, got nil", wantCode)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != wantCode {
		t.Fatalf("got code=%q constraint=%q (%s), want code=%q",
			pgErr.Code, pgErr.ConstraintName, pgErr.Message, wantCode)
	}
}

// TestMigration0179MooringTackleHistory verifies migration 0179 up/down/re-up, forced RLS and
// harbor_app grants on all five tables, unit and measurement CHECK constraints, placement moves
// and removals, ownership independence from permit tenure, cross-town FK and RLS isolation,
// document download authorization, delete cascade semantics, and sqlc queries.
func TestMigration0179MooringTackleHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	prev := prevMigrationBefore(t, 179)
	if err := m.Migrate(prev); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("migrate to %d: %v", prev, err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superPool: %v", err)
	}
	defer superPool.Close()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	tackleTables := []string{
		"mooring_tackle_items",
		"mooring_tackle_revisions",
		"mooring_tackle_placements",
		"mooring_tackle_ownerships",
		"mooring_tackle_idempotency_keys",
	}
	for _, tbl := range tackleTables {
		var exists bool
		must(superPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists))
		if exists {
			t.Fatalf("before 0179, %s must not exist", tbl)
		}
	}

	// Seed pre-0179 tenants, identities, users, organizations, moorings, permits, tenures, and documents.
	var tidA, tidB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0179a', 'Town 0179 A') RETURNING id`).Scan(&tidA))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0179b', 'Town 0179 B') RETURNING id`).Scan(&tidB))

	seedIdent := func(name, email string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		must(superPool.QueryRow(ctx, `
			WITH i AS (INSERT INTO identities (display_name, status) VALUES ($1, 'active') RETURNING id),
			     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, $2, true, now() FROM i)
			SELECT id FROM i`, name, email).Scan(&id))
		return id
	}
	idStaffA := seedIdent("Staff A", "staff-a@0179.test")
	idEnderA := seedIdent("Staff Ender A", "ender-a@0179.test")
	idOwnerA := seedIdent("Maria Costa", "maria@0179.test")
	idUnrelatedA := seedIdent("Unrelated A", "unrelated@0179.test")
	idTempA := seedIdent("Temp Recorder", "temp-rec@0179.test")
	idB := seedIdent("Staff B", "staff-b@0179.test")

	seedUser := func(tid, identID uuid.UUID, email, role string) uuid.UUID {
		t.Helper()
		var uid uuid.UUID
		must(superPool.QueryRow(ctx, `
			INSERT INTO users (tenant_id, identity_id, email, role, status)
			VALUES ($1, $2, $3, $4, 'active')
			RETURNING id`, tid, identID, email, role).Scan(&uid))
		return uid
	}
	uStaffA := seedUser(tidA, idStaffA, "staff-a@0179.test", "admin")
	uOwnerA := seedUser(tidA, idOwnerA, "maria@0179.test", "user")
	uTempA := seedUser(tidA, idTempA, "temp-rec@0179.test", "user")
	uB := seedUser(tidB, idB, "staff-b@0179.test", "admin")

	var orgGlobalID, orgRecordA, orgRecordB uuid.UUID
	must(superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, entity_kind)
		VALUES ('Cape Tackle Co LLC', 'cape tackle co llc', 'MA', 'llc')
		RETURNING id`).Scan(&orgGlobalID))
	must(superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, local_display_name)
		VALUES ($1, $2, 'Cape Tackle Co (Ptown)')
		RETURNING id`, tidA, orgGlobalID).Scan(&orgRecordA))
	must(superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, local_display_name)
		VALUES ($1, $2, 'Cape Tackle Co (Town B)')
		RETURNING id`, tidB, orgGlobalID).Scan(&orgRecordB))

	var mooringA1, mooringA2, mooringB1 uuid.UUID
	must(superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.180, 42.050), 4326), 'assigned', 'set_in_service', $2, 'M-101')
		RETURNING id`, tidA, uOwnerA).Scan(&mooringA1))
	must(superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326), 'available', 'set_in_service', 'M-102')
		RETURNING id`, tidA).Scan(&mooringA2))
	must(superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.200, 42.060), 4326), 'assigned', 'set_in_service', $2, 'B-201')
		RETURNING id`, tidB, uB).Scan(&mooringB1))

	var glA, ptA, permitA1 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, tidA).Scan(&glA))
	must(superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring')
		RETURNING id`, tidA, glA).Scan(&ptA))
	must(superPool.QueryRow(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, $3, $4, 'P-101', 'active', '2026-04-01', '2026-10-31')
		RETURNING id`, tidA, ptA, uOwnerA, mooringA1).Scan(&permitA1))
	must(func() error {
		_, e := superPool.Exec(ctx, `
			INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, started_at, source_kind)
			VALUES ($1, $2, $3, $4, '2026-04-01T00:00:00Z', 'grant')`, tidA, mooringA1, uOwnerA, permitA1)
		return e
	}())

	seedDoc := func(identID uuid.UUID, tid *uuid.UUID, key, filename string, removed bool) uuid.UUID {
		t.Helper()
		var docID uuid.UUID
		if removed {
			must(superPool.QueryRow(ctx, `
				INSERT INTO documents (identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes, removed_at)
				VALUES ($1, $2, $3, $4, 'application/pdf', 1024, now())
				RETURNING id`, identID, tid, key, filename).Scan(&docID))
			return docID
		}
		must(superPool.QueryRow(ctx, `
			INSERT INTO documents (identity_id, tenant_id, storage_key, original_filename, content_type, size_bytes)
			VALUES ($1, $2, $3, $4, 'application/pdf', 1024)
			RETURNING id`, identID, tid, key, filename).Scan(&docID))
		return docID
	}
	docStaffA := seedDoc(idStaffA, &tidA, "tackle/staff-a.pdf", "tackle-report-a.pdf", false)
	docPlacementEndA := seedDoc(idEnderA, &tidA, "tackle/placement-end-a.pdf", "removal-report-a.pdf", false)
	docOwnerA := seedDoc(idOwnerA, nil, "tackle/owner-a.pdf", "bill-of-sale-a.pdf", false)
	docRemovedA := seedDoc(idStaffA, &tidA, "tackle/removed-a.pdf", "removed-report.pdf", true)
	docUnrelatedA := seedDoc(idUnrelatedA, nil, "tackle/unrelated.pdf", "unrelated.pdf", false)
	docForeignTenantB := seedDoc(idStaffA, &tidB, "tackle/foreign-b.pdf", "foreign-b.pdf", false)

	// 1. Apply migration 0179 up (prev -> 179).
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0179 up: %v", err)
	}
	ver, dirty, err := m.Version()
	must(err)
	if ver != 179 || dirty {
		t.Fatalf("version after up = %d dirty=%v, want 179/false", ver, dirty)
	}

	// Pre-existing records remain intact.
	var keptMoorings, keptPermits, keptDocs int
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE id IN ($1, $2, $3)`, mooringA1, mooringA2, mooringB1).Scan(&keptMoorings))
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE id = $1`, permitA1).Scan(&keptPermits))
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM documents WHERE id IN ($1, $2, $3, $4, $5, $6)`,
		docStaffA, docPlacementEndA, docOwnerA, docRemovedA, docUnrelatedA, docForeignTenantB).Scan(&keptDocs))
	if keptMoorings != 3 || keptPermits != 1 || keptDocs != 6 {
		t.Fatalf("pre-0179 rows altered: moorings=%d permits=%d docs=%d", keptMoorings, keptPermits, keptDocs)
	}

	// 2. Verify forced RLS, tenant_isolation policy, and harbor_app privileges on all 5 tables.
	for _, tbl := range tackleTables {
		var rls, forced, hasPolicy bool
		must(superPool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, tbl).Scan(&rls, &forced))
		if !rls || !forced {
			t.Fatalf("%s rls=%v forced=%v, want true/true", tbl, rls, forced)
		}
		must(superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_policies WHERE tablename = $1 AND policyname = 'tenant_isolation')`, tbl).Scan(&hasPolicy))
		if !hasPolicy {
			t.Fatalf("%s missing tenant_isolation policy", tbl)
		}
		var privCount int
		must(superPool.QueryRow(ctx, `
			SELECT count(*) FROM information_schema.role_table_grants
			WHERE table_schema = 'public' AND table_name = $1 AND grantee = 'harbor_app'
			  AND privilege_type IN ('SELECT', 'INSERT', 'UPDATE', 'DELETE')`, tbl).Scan(&privCount))
		if privCount != 4 {
			t.Fatalf("%s harbor_app grants count=%d, want 4", tbl, privCount)
		}
	}
	var isSuper, bypassRLS bool
	must(superPool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS))
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must not have superuser (%v) or BYPASSRLS (%v)", isSuper, bypassRLS)
	}

	// 3. Spec, unit, and text CHECK constraints on mooring_tackle_items and mooring_tackle_revisions.
	tooLong121 := strings.Repeat("x", 121)
	tooLong241 := strings.Repeat("y", 241)
	tooLong4001 := strings.Repeat("z", 4001)
	badItems := []struct {
		name string
		sql  string
		args []any
	}{
		{"version_zero", `INSERT INTO mooring_tackle_items (tenant_id, version) VALUES ($1, 0)`, []any{tidA}},
		{"anchor_weight_zero", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, 0, 'lb')`, []any{tidA}},
		{"anchor_weight_negative", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, -10, 'lb')`, []any{tidA}},
		{"anchor_weight_nan", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, 'NaN'::double precision, 'lb')`, []any{tidA}},
		{"anchor_weight_pos_inf", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, 'Infinity'::double precision, 'lb')`, []any{tidA}},
		{"anchor_weight_neg_inf", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, '-Infinity'::double precision, 'lb')`, []any{tidA}},
		{"anchor_weight_missing_unit", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight) VALUES ($1, 500)`, []any{tidA}},
		{"anchor_unit_without_weight", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight_unit) VALUES ($1, 'lb')`, []any{tidA}},
		{"anchor_unit_invalid", `INSERT INTO mooring_tackle_items (tenant_id, anchor_weight, anchor_weight_unit) VALUES ($1, 500, 'tons')`, []any{tidA}},
		{"buoy_size_missing_unit", `INSERT INTO mooring_tackle_items (tenant_id, buoy_size) VALUES ($1, 18)`, []any{tidA}},
		{"buoy_unit_invalid", `INSERT INTO mooring_tackle_items (tenant_id, buoy_size, buoy_size_unit) VALUES ($1, 18, 'yd')`, []any{tidA}},
		{"buoy_size_nan", `INSERT INTO mooring_tackle_items (tenant_id, buoy_size, buoy_size_unit) VALUES ($1, $2, 'in')`, []any{tidA, math.NaN()}},
		{"bottom_chain_size_missing_unit", `INSERT INTO mooring_tackle_items (tenant_id, bottom_chain_size) VALUES ($1, 1)`, []any{tidA}},
		{"bottom_chain_size_bad_unit", `INSERT INTO mooring_tackle_items (tenant_id, bottom_chain_size, bottom_chain_size_unit) VALUES ($1, 1, 'cm')`, []any{tidA}},
		{"bottom_chain_length_missing_unit", `INSERT INTO mooring_tackle_items (tenant_id, bottom_chain_length) VALUES ($1, 30)`, []any{tidA}},
		{"bottom_chain_length_bad_unit", `INSERT INTO mooring_tackle_items (tenant_id, bottom_chain_length, bottom_chain_length_unit) VALUES ($1, 30, 'in')`, []any{tidA}},
		{"top_chain_size_unit_only", `INSERT INTO mooring_tackle_items (tenant_id, top_chain_size_unit) VALUES ($1, 'in')`, []any{tidA}},
		{"top_chain_length_zero", `INSERT INTO mooring_tackle_items (tenant_id, top_chain_length, top_chain_length_unit) VALUES ($1, 0, 'ft')`, []any{tidA}},
		{"pennant_size_inf", `INSERT INTO mooring_tackle_items (tenant_id, pennant_size, pennant_size_unit) VALUES ($1, $2, 'in')`, []any{tidA, math.Inf(1)}},
		{"pennant_length_bad_unit", `INSERT INTO mooring_tackle_items (tenant_id, pennant_length, pennant_length_unit) VALUES ($1, 16, 'yd')`, []any{tidA}},
		{"swivel_size_missing_unit", `INSERT INTO mooring_tackle_items (tenant_id, swivel_size) VALUES ($1, 0.625)`, []any{tidA}},
		{"swivel_unit_bad", `INSERT INTO mooring_tackle_items (tenant_id, swivel_size, swivel_size_unit) VALUES ($1, 0.625, 'ft')`, []any{tidA}},
		{"blank_anchor_type", `INSERT INTO mooring_tackle_items (tenant_id, anchor_type) VALUES ($1, '   ')`, []any{tidA}},
		{"too_long_anchor_type", `INSERT INTO mooring_tackle_items (tenant_id, anchor_type) VALUES ($1, $2)`, []any{tidA, tooLong121}},
		{"too_long_notes", `INSERT INTO mooring_tackle_items (tenant_id, notes) VALUES ($1, $2)`, []any{tidA, tooLong4001}},
	}
	for _, tc := range badItems {
		_, err := superPool.Exec(ctx, tc.sql, tc.args...)
		if err == nil {
			t.Fatalf("expected CHECK violation (23514) for %s, got nil", tc.name)
		}
		assertPgCode(t, err, "23514")
	}

	// Seed a baseline tackle item in Town A and Town B for constraint & FK tests.
	var itemCheckA, itemB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO mooring_tackle_items (tenant_id, anchor_type, anchor_weight, anchor_weight_unit) VALUES ($1, 'Mushroom', 500, 'lb') RETURNING id`, tidA).Scan(&itemCheckA))
	must(superPool.QueryRow(ctx, `INSERT INTO mooring_tackle_items (tenant_id, anchor_type, anchor_weight, anchor_weight_unit) VALUES ($1, 'Pyramid', 300, 'lb') RETURNING id`, tidB).Scan(&itemB))

	// Check revision constraints (source_kind, source_ref, NaN, unit pairing).
	badRevisions := []struct {
		name string
		sql  string
		args []any
	}{
		{"rev_version_zero", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version) VALUES ($1, $2, 0)`, []any{tidA, itemCheckA}},
		{"rev_bad_source_kind", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, source_kind) VALUES ($1, $2, 1, 'rumor')`, []any{tidA, itemCheckA}},
		{"rev_blank_source_ref", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, source_ref) VALUES ($1, $2, 1, '  ')`, []any{tidA, itemCheckA}},
		{"rev_long_source_ref", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, source_ref) VALUES ($1, $2, 1, $3)`, []any{tidA, itemCheckA, tooLong241}},
		{"rev_nan_weight", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, anchor_weight, anchor_weight_unit) VALUES ($1, $2, 1, 'NaN'::double precision, 'kg')`, []any{tidA, itemCheckA}},
		{"rev_missing_unit", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, swivel_size) VALUES ($1, $2, 1, 0.5)`, []any{tidA, itemCheckA}},
	}
	for _, tc := range badRevisions {
		_, err := superPool.Exec(ctx, tc.sql, tc.args...)
		if err == nil {
			t.Fatalf("expected CHECK violation (23514) for %s, got nil", tc.name)
		}
		assertPgCode(t, err, "23514")
	}

	// 4. Interval and owner-target CHECK constraints on placements and ownerships.
	now := time.Now().UTC().Truncate(time.Second)
	earlier := now.Add(-2 * time.Hour)
	badIntervalsAndOwners := []struct {
		name string
		sql  string
		args []any
	}{
		{
			"placement_ended_before_started",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, started_at, ended_at, recorded_at, ended_recorded_at, end_reason)
			 VALUES ($1, $2, $3, $4, $5, $5, $4, 'removed')`,
			[]any{tidA, itemCheckA, mooringA2, now, earlier},
		},
		{
			"placement_ended_at_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, ended_at) VALUES ($1, $2, $3, $4)`,
			[]any{tidA, itemCheckA, mooringA2, now},
		},
		{
			"placement_ended_recorded_before_recorded",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, recorded_at, ended_recorded_at, end_reason) VALUES ($1, $2, $3, $4, $5, 'removed')`,
			[]any{tidA, itemCheckA, mooringA2, now, earlier},
		},
		{
			"placement_end_reason_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, end_reason) VALUES ($1, $2, $3, 'moved')`,
			[]any{tidA, itemCheckA, mooringA2},
		},
		{
			"placement_ended_actor_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, ended_by_user_id) VALUES ($1, $2, $3, $4)`,
			[]any{tidA, itemCheckA, mooringA2, uStaffA},
		},
		{
			"placement_bad_end_reason",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, ended_recorded_at, end_reason) VALUES ($1, $2, $3, now(), 'lost')`,
			[]any{tidA, itemCheckA, mooringA2},
		},
		{
			"ownership_person_without_user",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind) VALUES ($1, $2, 'person')`,
			[]any{tidA, itemCheckA},
		},
		{
			"ownership_person_with_org_too",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_user_id, owner_organization_record_id) VALUES ($1, $2, 'person', $3, $4)`,
			[]any{tidA, itemCheckA, uOwnerA, orgRecordA},
		},
		{
			"ownership_org_without_org_record",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind) VALUES ($1, $2, 'organization')`,
			[]any{tidA, itemCheckA},
		},
		{
			"ownership_org_with_user",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_user_id, owner_organization_record_id) VALUES ($1, $2, 'organization', $3, $4)`,
			[]any{tidA, itemCheckA, uOwnerA, orgRecordA},
		},
		{
			"ownership_unknown_with_user",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_user_id) VALUES ($1, $2, 'unknown', $3)`,
			[]any{tidA, itemCheckA, uOwnerA},
		},
		{
			"ownership_municipal_with_org",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_organization_record_id) VALUES ($1, $2, 'municipal', $3)`,
			[]any{tidA, itemCheckA, orgRecordA},
		},
		{
			"ownership_bad_owner_kind",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind) VALUES ($1, $2, 'trust')`,
			[]any{tidA, itemCheckA},
		},
		{
			"ownership_ended_before_started",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, started_at, ended_at, recorded_at, ended_recorded_at, end_reason)
			 VALUES ($1, $2, 'unknown', $3, $4, $4, $3, 'sold')`,
			[]any{tidA, itemCheckA, now, earlier},
		},
		{
			"ownership_ended_recorded_before_recorded",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, recorded_at, ended_recorded_at, end_reason)
			 VALUES ($1, $2, 'unknown', $3, $4, 'sold')`,
			[]any{tidA, itemCheckA, now, earlier},
		},
		{
			"ownership_ended_at_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, ended_at) VALUES ($1, $2, 'unknown', $3)`,
			[]any{tidA, itemCheckA, now},
		},
		{
			"ownership_end_reason_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, end_reason) VALUES ($1, $2, 'unknown', 'sold')`,
			[]any{tidA, itemCheckA},
		},
		{
			"ownership_ended_actor_without_ended_recorded_at",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, ended_by_identity_id) VALUES ($1, $2, 'unknown', $3)`,
			[]any{tidA, itemCheckA, idStaffA},
		},
		{
			"idempotency_bad_operation",
			`INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, result_version)
			 VALUES ($1, 'destroy', 'k1', repeat('a', 64), $2, 1)`,
			[]any{tidA, itemCheckA},
		},
		{
			"idempotency_short_hash",
			`INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, result_version)
			 VALUES ($1, 'upsert_specs', 'k1', 'short', $2, 1)`,
			[]any{tidA, itemCheckA},
		},
	}
	for _, tc := range badIntervalsAndOwners {
		_, err := superPool.Exec(ctx, tc.sql, tc.args...)
		if err == nil {
			t.Fatalf("expected CHECK violation (23514) for %s, got nil", tc.name)
		}
		assertPgCode(t, err, "23514")
	}

	// 5. Cross-town composite foreign key rejections (23503).
	crossTownFKBad := []struct {
		name string
		sql  string
		args []any
	}{
		{
			"item_cross_town_recorder_user",
			`INSERT INTO mooring_tackle_items (tenant_id, recorded_by_user_id) VALUES ($1, $2)`,
			[]any{tidA, uB},
		},
		{
			"revision_cross_town_tackle_item",
			`INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version) VALUES ($1, $2, 1)`,
			[]any{tidA, itemB},
		},
		{
			"placement_cross_town_mooring",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id) VALUES ($1, $2, $3)`,
			[]any{tidA, itemCheckA, mooringB1},
		},
		{
			"placement_cross_town_tackle_item",
			`INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id) VALUES ($1, $2, $3)`,
			[]any{tidA, itemB, mooringA1},
		},
		{
			"ownership_cross_town_person",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_user_id) VALUES ($1, $2, 'person', $3)`,
			[]any{tidA, itemCheckA, uB},
		},
		{
			"ownership_cross_town_org",
			`INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_organization_record_id) VALUES ($1, $2, 'organization', $3)`,
			[]any{tidA, itemCheckA, orgRecordB},
		},
		{
			"idempotency_cross_town_item",
			`INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, result_version)
			 VALUES ($1, 'place', 'k-x', repeat('b', 64), $2, 1)`,
			[]any{tidA, itemB},
		},
		{
			"idempotency_cross_town_mooring",
			`INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, mooring_id, result_version)
			 VALUES ($1, 'place', 'k-xm', repeat('b', 64), $2, $3, 1)`,
			[]any{tidA, itemCheckA, mooringB1},
		},
	}
	for _, tc := range crossTownFKBad {
		_, err := superPool.Exec(ctx, tc.sql, tc.args...)
		if err == nil {
			t.Fatalf("expected composite FK error (23503) for %s, got nil", tc.name)
		}
		assertPgCode(t, err, "23503")
	}

	// Clean up scratch itemCheckA so Town A starts clean for harbor_app workflows.
	_, err = superPool.Exec(ctx, `DELETE FROM mooring_tackle_items WHERE id = $1`, itemCheckA)
	must(err)

	// 6. Full harbor_app workflows inside WithTenantTx: specs, revisions, moves, removals,
	// ownership intervals, permit expiry independence, idempotency, and document authorization.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	must(err)
	defer appPool.Close()
	store := db.NewStore(appPool)

	f64 := func(v float64) *float64 { return &v }
	strPtr := func(s string) *string { return &s }
	ts := func(y int, mo time.Month, d int) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: time.Date(y, mo, d, 0, 0, 0, 0, time.UTC), Valid: true}
	}

	var mainItemID, otherItemID uuid.UUID
	must(store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		// Create tackle item with full specifications & explicit units.
		item, e := q.CreateMooringTackleItem(ctx, gen.CreateMooringTackleItemParams{
			TenantID:              tidA,
			AnchorType:            strPtr("Mushroom"),
			AnchorWeight:          f64(500),
			AnchorWeightUnit:      strPtr("lb"),
			BuoyType:              strPtr("Ball"),
			BuoySize:              f64(18),
			BuoySizeUnit:          strPtr("in"),
			BuoyColor:             strPtr("white, blue band"),
			BottomChainSize:       f64(1),
			BottomChainSizeUnit:   strPtr("in"),
			BottomChainLength:     f64(30),
			BottomChainLengthUnit: strPtr("ft"),
			TopChainSize:          f64(0.625),
			TopChainSizeUnit:      strPtr("in"),
			TopChainLength:        f64(15),
			TopChainLengthUnit:    strPtr("ft"),
			PennantMaterial:       strPtr("nylon"),
			PennantSize:           f64(0.75),
			PennantSizeUnit:       strPtr("in"),
			PennantLength:         f64(16),
			PennantLengthUnit:     strPtr("ft"),
			SwivelSize:            f64(0.625),
			SwivelSizeUnit:        strPtr("in"),
			SwivelSpec:            strPtr("moused"),
			ReportDocumentID:      pgtype.UUID{Bytes: docStaffA, Valid: true},
			Notes:                 "Initial survey",
			EffectiveAt:           pgtype.Timestamptz{}, // unknown effective date
			RecordedAt:            ts(2026, time.May, 1),
			RecordedByUserID:      pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID:  pgtype.UUID{Bytes: idStaffA, Valid: true},
		})
		if e != nil {
			return e
		}
		mainItemID = item.ID
		if item.Version != 1 || item.EffectiveAt.Valid {
			t.Fatalf("unexpected initial item: version=%d effectiveAt=%v", item.Version, item.EffectiveAt)
		}

		// Record revision v1.
		if _, e := q.InsertMooringTackleRevision(ctx, gen.InsertMooringTackleRevisionParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			Version:              1,
			AnchorType:           strPtr("Mushroom"),
			AnchorWeight:         f64(500),
			AnchorWeightUnit:     strPtr("lb"),
			ReportDocumentID:     pgtype.UUID{Bytes: docStaffA, Valid: true},
			Notes:                "Initial survey",
			SourceKind:           "servicer_report",
			SourceRef:            strPtr("SR-2026-01"),
			RecordedAt:           ts(2026, time.May, 1),
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}

		// Update specs with optimistic concurrency check (1 -> 2) and insert revision v2.
		updated, e := q.UpdateMooringTackleItemSpecs(ctx, gen.UpdateMooringTackleItemSpecsParams{
			ID:                    mainItemID,
			ExpectedVersion:       1,
			AnchorType:            strPtr("Mushroom"),
			AnchorWeight:          f64(550),
			AnchorWeightUnit:      strPtr("lb"),
			BottomChainSize:       f64(1),
			BottomChainSizeUnit:   strPtr("in"),
			BottomChainLength:     f64(32),
			BottomChainLengthUnit: strPtr("ft"),
			ReportDocumentID:      pgtype.UUID{Bytes: docStaffA, Valid: true},
			Notes:                 "Replaced anchor",
			EffectiveAt:           ts(2026, time.June, 1),
			RecordedAt:            ts(2026, time.June, 2),
			RecordedByUserID:      pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID:  pgtype.UUID{Bytes: idStaffA, Valid: true},
		})
		if e != nil {
			return e
		}
		if updated.Version != 2 || updated.AnchorWeight == nil || *updated.AnchorWeight != 550 {
			t.Fatalf("unexpected updated item: %+v", updated)
		}
		// Stale expectedVersion returns ErrNoRows.
		if _, e := q.UpdateMooringTackleItemSpecs(ctx, gen.UpdateMooringTackleItemSpecsParams{
			ID:              mainItemID,
			ExpectedVersion: 1,
			Notes:           "stale",
		}); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("stale UpdateMooringTackleItemSpecs: want ErrNoRows, got %v", e)
		}
		if _, e := q.InsertMooringTackleRevision(ctx, gen.InsertMooringTackleRevisionParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			Version:              2,
			AnchorType:           strPtr("Mushroom"),
			AnchorWeight:         f64(550),
			AnchorWeightUnit:     strPtr("lb"),
			ReportDocumentID:     pgtype.UUID{Bytes: docStaffA, Valid: true},
			Notes:                "Replaced anchor",
			SourceKind:           "inspection",
			EffectiveAt:          ts(2026, time.June, 1),
			RecordedAt:           ts(2026, time.June, 2),
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}

		revs, e := q.ListMooringTackleRevisions(ctx, mainItemID)
		if e != nil {
			return e
		}
		if len(revs) != 2 || revs[0].Version != 2 || revs[1].Version != 1 || revs[0].RecordedByEmail != "staff-a@0179.test" || revs[0].ReportDocumentFilename == nil || *revs[0].ReportDocumentFilename != "tackle-report-a.pdf" {
			t.Fatalf("unexpected revisions: %+v", revs)
		}

		// Place tackle item on mooringA1 with unknown start date (started_at IS NULL).
		if _, e := q.CreateMooringTacklePlacement(ctx, gen.CreateMooringTacklePlacementParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			MooringID:            mooringA1,
			StartedAt:            pgtype.Timestamptz{}, // unknown date
			RecordedAt:           ts(2026, time.May, 1),
			SourceKind:           "staff_entry",
			Notes:                "Found installed at M-101",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}

		// Seed a second item to test active mooring uniqueness after transaction commits.
		other, e := q.CreateMooringTackleItem(ctx, gen.CreateMooringTackleItemParams{
			TenantID: tidA,
			Notes:    "Second item",
		})
		if e != nil {
			return e
		}
		otherItemID = other.ID

		// Start ownership as unknown with unknown dates, then transfer to Maria Costa (uOwnerA).
		if _, e := q.CreateMooringTackleOwnership(ctx, gen.CreateMooringTackleOwnershipParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			OwnerKind:            "unknown",
			StartedAt:            pgtype.Timestamptz{}, // unknown date
			RecordedAt:           ts(2026, time.May, 1),
			SourceKind:           "unknown",
			Notes:                "Original owner unknown",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}
		closedOwn, e := q.CloseActiveOwnershipByTackleItem(ctx, gen.CloseActiveOwnershipByTackleItemParams{
			EndedAt:           pgtype.Timestamptz{}, // unknown end date
			EndedRecordedAt:   ts(2026, time.May, 15),
			EndReason:         strPtr("correction"),
			EndedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			EndedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
			Notes:             "",
			TackleItemID:      mainItemID,
		})
		if e != nil || closedOwn != 1 {
			t.Fatalf("close initial unknown ownership: count=%d err=%v", closedOwn, e)
		}
		if _, e := q.CreateMooringTackleOwnership(ctx, gen.CreateMooringTackleOwnershipParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			OwnerKind:            "person",
			OwnerUserID:          pgtype.UUID{Bytes: uOwnerA, Valid: true},
			StartedAt:            ts(2026, time.May, 15),
			RecordedAt:           ts(2026, time.May, 15),
			SourceKind:           "bill_of_sale",
			SourceRef:            strPtr("BOS-2026-42"),
			ReportDocumentID:     pgtype.UUID{Bytes: docOwnerA, Valid: true},
			Notes:                "Bought from Robert Silva",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}

		// Record idempotency key.
		idem, e := q.InsertTackleIdempotencyKey(ctx, gen.InsertTackleIdempotencyKeyParams{
			TenantID:       tidA,
			Operation:      "place",
			IdempotencyKey: "req-place-001",
			RequestHash:    strings.Repeat("a", 64),
			TackleItemID:   mainItemID,
			MooringID:      pgtype.UUID{Bytes: mooringA1, Valid: true},
			ResultVersion:  2,
		})
		if e != nil {
			return e
		}
		gotIdem, e := q.GetTackleIdempotencyKey(ctx, "req-place-001")
		if e != nil || gotIdem.ID != idem.ID {
			t.Fatalf("GetTackleIdempotencyKey: got=%+v err=%v", gotIdem, e)
		}

		// Verify lookup and lock helpers.
		gotItem, e := q.GetMooringTackleItem(ctx, mainItemID)
		if e != nil || gotItem.ID != mainItemID || gotItem.Version != 2 || gotItem.AnchorWeight == nil || *gotItem.AnchorWeight != 550 {
			t.Fatalf("GetMooringTackleItem: %+v err=%v", gotItem, e)
		}
		lockedItem, e := q.LockMooringTackleItemForUpdate(ctx, mainItemID)
		if e != nil || lockedItem.ID != mainItemID {
			t.Fatalf("LockMooringTackleItemForUpdate: %+v err=%v", lockedItem, e)
		}
		lockedMoorings, e := q.LockMooringsForUpdateByIDs(ctx, []uuid.UUID{mooringA2, mooringA1})
		if e != nil || len(lockedMoorings) != 2 {
			t.Fatalf("LockMooringsForUpdateByIDs: len=%d err=%v", len(lockedMoorings), e)
		}
		uLookup, e := q.GetTenantUserIdentityForTackle(ctx, uOwnerA)
		if e != nil || uLookup.IdentityID != idOwnerA || uLookup.DisplayName != "Maria Costa" {
			t.Fatalf("GetTenantUserIdentityForTackle: %+v err=%v", uLookup, e)
		}
		oLookup, e := q.GetTenantOrgRecordForTackle(ctx, orgRecordA)
		if e != nil || oLookup.OrganizationID != orgGlobalID || oLookup.DisplayName != "Cape Tackle Co (Ptown)" {
			t.Fatalf("GetTenantOrgRecordForTackle: %+v err=%v", oLookup, e)
		}
		return nil
	}))

	// Duplicate active placement on same tackle item -> 23505.
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateMooringTacklePlacement(ctx, gen.CreateMooringTacklePlacementParams{
			TenantID:     tidA,
			TackleItemID: mainItemID,
			MooringID:    mooringA2,
			SourceKind:   "staff_entry",
			Notes:        "dup active item",
		})
		return e
	})
	assertPgCode(t, err, "23505")

	// Duplicate active placement on same mooring -> 23505.
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateMooringTacklePlacement(ctx, gen.CreateMooringTacklePlacementParams{
			TenantID:     tidA,
			TackleItemID: otherItemID,
			MooringID:    mooringA1,
			SourceKind:   "staff_entry",
			Notes:        "dup active mooring",
		})
		return e
	})
	assertPgCode(t, err, "23505")

	// Duplicate active ownership on same tackle item -> 23505.
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateMooringTackleOwnership(ctx, gen.CreateMooringTackleOwnershipParams{
			TenantID:     tidA,
			TackleItemID: mainItemID,
			OwnerKind:    "municipal",
			SourceKind:   "staff_entry",
			Notes:        "dup active owner",
		})
		return e
	})
	assertPgCode(t, err, "23505")

	// Duplicate idempotency key in same town -> 23505.
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.InsertTackleIdempotencyKey(ctx, gen.InsertTackleIdempotencyKeyParams{
			TenantID:       tidA,
			Operation:      "place",
			IdempotencyKey: "req-place-001",
			RequestHash:    strings.Repeat("b", 64),
			TackleItemID:   mainItemID,
			ResultVersion:  2,
		})
		return e
	})
	assertPgCode(t, err, "23505")

	// 7. Permit expiry or revocation and mooring tenure close NEVER transfer or end tackle ownership.
	must(store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		closedTenure, e := q.CloseActiveMooringTenureForPermit(ctx, gen.CloseActiveMooringTenureForPermitParams{
			EndedAt:         ts(2026, time.October, 31),
			EndedRecordedAt: ts(2026, time.November, 1),
			EndReason:       strPtr("expired"),
			MooringID:       mooringA1,
			PermitID:        pgtype.UUID{Bytes: permitA1, Valid: true},
		})
		if e != nil || closedTenure != 1 {
			t.Fatalf("close tenure for expired permit: closed=%d err=%v", closedTenure, e)
		}
		return nil
	}))
	for _, permitStatus := range []string{"expired", "revoked"} {
		_, err = superPool.Exec(ctx, `UPDATE permits SET status = $1 WHERE id = $2`, permitStatus, permitA1)
		must(err)

		must(store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
			activeOwn, e := q.GetActiveOwnershipByTackleItem(ctx, mainItemID)
			if e != nil {
				return e
			}
			if activeOwn.OwnerKind != "person" || !activeOwn.OwnerUserID.Valid || activeOwn.OwnerUserID.Bytes != uOwnerA || activeOwn.EndedRecordedAt.Valid {
				t.Fatalf("permit %s must not alter tackle ownership: got %+v", permitStatus, activeOwn)
			}
			return nil
		}))
	}

	// 8. Move tackle from mooringA1 to mooringA2, then remove from mooringA2, then transfer ownership
	// to organization and municipal, verifying all history is preserved and mooring IDs stay intact.
	must(store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		closedP, e := q.CloseActivePlacementByTackleItem(ctx, gen.CloseActivePlacementByTackleItemParams{
			EndedAt:           ts(2026, time.July, 1),
			EndedRecordedAt:   ts(2026, time.July, 1),
			EndReason:         strPtr("moved"),
			EndedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			EndedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
			Notes:             "", // empty notes preserves "Found installed at M-101"
			TackleItemID:      mainItemID,
		})
		if e != nil || closedP != 1 {
			t.Fatalf("close placement for move: closed=%d err=%v", closedP, e)
		}
		bumped, e := q.BumpMooringTackleItemVersion(ctx, gen.BumpMooringTackleItemVersionParams{
			ID:              mainItemID,
			ExpectedVersion: 2,
		})
		if e != nil || bumped.Version != 3 {
			t.Fatalf("BumpMooringTackleItemVersion: %+v err=%v", bumped, e)
		}
		if _, e := q.CreateMooringTacklePlacement(ctx, gen.CreateMooringTacklePlacementParams{
			TenantID:             tidA,
			TackleItemID:         mainItemID,
			MooringID:            mooringA2,
			StartedAt:            ts(2026, time.July, 1),
			RecordedAt:           ts(2026, time.July, 1),
			SourceKind:           "staff_entry",
			Notes:                "Moved to M-102",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}

		// Active placement is now on mooringA2; mooringA1 has no active placement but keeps history.
		if _, e := q.GetActivePlacementByMooring(ctx, mooringA1); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("mooringA1 should have no active placement after move: %v", e)
		}
		activeM2, e := q.GetActivePlacementByMooring(ctx, mooringA2)
		if e != nil || activeM2.TackleItemID != mainItemID {
			t.Fatalf("mooringA2 active placement mismatch: %+v err=%v", activeM2, e)
		}
		histM1, e := q.ListPlacementsByMooring(ctx, mooringA1)
		if e != nil || len(histM1) != 1 || histM1[0].MooringLabel != "M-101" || histM1[0].Notes != "Found installed at M-101" || histM1[0].EndReason == nil || *histM1[0].EndReason != "moved" {
			t.Fatalf("mooringA1 history mismatch: %+v err=%v", histM1, e)
		}
		itemMoves, e := q.ListPlacementsByTackleItem(ctx, mainItemID)
		if e != nil || len(itemMoves) != 2 || itemMoves[0].MooringID != mooringA2 || itemMoves[1].MooringID != mooringA1 {
			t.Fatalf("item placement history mismatch: %+v err=%v", itemMoves, e)
		}

		// Remove tackle from mooringA2 (unknown removal date); ownership and history persist.
		closedRem, e := q.CloseActivePlacementByTackleItem(ctx, gen.CloseActivePlacementByTackleItemParams{
			EndedAt:           pgtype.Timestamptz{}, // unknown removal date
			EndedRecordedAt:   ts(2026, time.August, 1),
			EndReason:         strPtr("removed"),
			ReportDocumentID:  pgtype.UUID{Bytes: docPlacementEndA, Valid: true},
			EndedByUserID:     pgtype.UUID{Bytes: uStaffA, Valid: true},
			EndedByIdentityID: pgtype.UUID{Bytes: idEnderA, Valid: true},
			Notes:             "Pulled onto dock for repair",
			TackleItemID:      mainItemID,
		})
		if e != nil || closedRem != 1 {
			t.Fatalf("remove placement: closed=%d err=%v", closedRem, e)
		}
		if _, e := q.GetActivePlacementByTackleItem(ctx, mainItemID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("removed item should have no active placement: %v", e)
		}
		if _, e := q.GetActivePlacementByMooring(ctx, mooringA2); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("mooringA2 should have no active placement after removal: %v", e)
		}

		// Ownership still belongs to uOwnerA after removal.
		stillOwner, e := q.GetActiveOwnershipByTackleItem(ctx, mainItemID)
		if e != nil || stillOwner.OwnerKind != "person" || stillOwner.OwnerUserID.Bytes != uOwnerA {
			t.Fatalf("removal must preserve ownership: %+v err=%v", stillOwner, e)
		}

		// Transfer ownership: person -> organization -> municipal.
		if _, e := q.CloseActiveOwnershipByTackleItem(ctx, gen.CloseActiveOwnershipByTackleItemParams{
			EndedAt:         ts(2026, time.September, 1),
			EndedRecordedAt: ts(2026, time.September, 1),
			EndReason:       strPtr("sold"),
			TackleItemID:    mainItemID,
		}); e != nil {
			return e
		}
		if _, e := q.CreateMooringTackleOwnership(ctx, gen.CreateMooringTackleOwnershipParams{
			TenantID:                  tidA,
			TackleItemID:              mainItemID,
			OwnerKind:                 "organization",
			OwnerOrganizationRecordID: pgtype.UUID{Bytes: orgRecordA, Valid: true},
			StartedAt:                 ts(2026, time.September, 1),
			RecordedAt:                ts(2026, time.September, 1),
			SourceKind:                "bill_of_sale",
			Notes:                     "Sold to Cape Tackle Co",
		}); e != nil {
			return e
		}
		if _, e := q.CloseActiveOwnershipByTackleItem(ctx, gen.CloseActiveOwnershipByTackleItemParams{
			EndedAt:         ts(2026, time.October, 1),
			EndedRecordedAt: ts(2026, time.October, 1),
			EndReason:       strPtr("municipal_takeover"),
			TackleItemID:    mainItemID,
		}); e != nil {
			return e
		}
		if _, e := q.CreateMooringTackleOwnership(ctx, gen.CreateMooringTackleOwnershipParams{
			TenantID:     tidA,
			TackleItemID: mainItemID,
			OwnerKind:    "municipal",
			StartedAt:    ts(2026, time.October, 1),
			RecordedAt:   ts(2026, time.October, 1),
			SourceKind:   "staff_entry",
			Notes:        "Town assumed abandoned gear",
		}); e != nil {
			return e
		}

		ownHist, e := q.ListOwnershipsByTackleItem(ctx, mainItemID)
		if e != nil {
			return e
		}
		if len(ownHist) != 4 {
			t.Fatalf("expected 4 ownership intervals, got %d", len(ownHist))
		}
		if ownHist[0].OwnerKind != "municipal" || ownHist[1].OwnerKind != "organization" || ownHist[2].OwnerKind != "person" || ownHist[3].OwnerKind != "unknown" {
			t.Fatalf("unexpected ownership history order: [%s, %s, %s, %s]",
				ownHist[0].OwnerKind, ownHist[1].OwnerKind, ownHist[2].OwnerKind, ownHist[3].OwnerKind)
		}
		if ownHist[1].OwnerOrganizationName != "Cape Tackle Co (Ptown)" {
			t.Fatalf("org owner display name = %q, want Cape Tackle Co (Ptown)", ownHist[1].OwnerOrganizationName)
		}
		if ownHist[2].OwnerPersonName != "Maria Costa" || ownHist[2].OwnerPersonEmail != "maria@0179.test" {
			t.Fatalf("person owner metadata mismatch: name=%q email=%q", ownHist[2].OwnerPersonName, ownHist[2].OwnerPersonEmail)
		}
		return nil
	}))

	// 9. DocumentReferencedInTenant authorization tests across towns & invalid links.
	must(store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		okStaff, e := q.DocumentReferencedInTenant(ctx, docStaffA)
		if e != nil || !okStaff {
			t.Fatalf("docStaffA in Town A: ok=%v err=%v, want true", okStaff, e)
		}
		okPlacementEnd, e := q.DocumentReferencedInTenant(ctx, docPlacementEndA)
		if e != nil || !okPlacementEnd {
			t.Fatalf("docPlacementEndA in Town A: ok=%v err=%v, want true", okPlacementEnd, e)
		}
		okOwner, e := q.DocumentReferencedInTenant(ctx, docOwnerA)
		if e != nil || !okOwner {
			t.Fatalf("docOwnerA in Town A: ok=%v err=%v, want true", okOwner, e)
		}
		// Attach removed, unrelated, and foreign-tenant documents to scratch item otherItemID and verify all are refused.
		if _, e := q.InsertMooringTackleRevision(ctx, gen.InsertMooringTackleRevisionParams{
			TenantID:             tidA,
			TackleItemID:         otherItemID,
			Version:              1,
			ReportDocumentID:     pgtype.UUID{Bytes: docRemovedA, Valid: true},
			Notes:                "removed doc",
			SourceKind:           "staff_entry",
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}
		if _, e := q.InsertMooringTackleRevision(ctx, gen.InsertMooringTackleRevisionParams{
			TenantID:             tidA,
			TackleItemID:         otherItemID,
			Version:              2,
			ReportDocumentID:     pgtype.UUID{Bytes: docUnrelatedA, Valid: true},
			Notes:                "unrelated doc",
			SourceKind:           "staff_entry",
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}
		if _, e := q.InsertMooringTackleRevision(ctx, gen.InsertMooringTackleRevisionParams{
			TenantID:             tidA,
			TackleItemID:         otherItemID,
			Version:              3,
			ReportDocumentID:     pgtype.UUID{Bytes: docForeignTenantB, Valid: true},
			Notes:                "foreign tenant doc",
			SourceKind:           "staff_entry",
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaffA, Valid: true},
		}); e != nil {
			return e
		}
		for _, tc := range []struct {
			name string
			id   uuid.UUID
		}{
			{"removed_doc", docRemovedA},
			{"unrelated_uploader_doc", docUnrelatedA},
			{"foreign_tenant_doc", docForeignTenantB},
		} {
			ok, e := q.DocumentReferencedInTenant(ctx, tc.id)
			if e != nil || ok {
				t.Fatalf("%s must return false in Town A: ok=%v err=%v", tc.name, ok, e)
			}
		}
		return nil
	}))

	// 10. Forced RLS cross-town isolation as harbor_app in Town B.
	must(store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		if _, e := q.GetMooringTackleItem(ctx, mainItemID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("Town B read Town A tackle item: %v", e)
		}
		if revs, e := q.ListMooringTackleRevisions(ctx, mainItemID); e != nil || len(revs) != 0 {
			t.Fatalf("Town B read Town A revisions: len=%d err=%v", len(revs), e)
		}
		if pls, e := q.ListPlacementsByMooring(ctx, mooringA1); e != nil || len(pls) != 0 {
			t.Fatalf("Town B read Town A placements by mooring: len=%d err=%v", len(pls), e)
		}
		if pls, e := q.ListPlacementsByTackleItem(ctx, mainItemID); e != nil || len(pls) != 0 {
			t.Fatalf("Town B read Town A placements by item: len=%d err=%v", len(pls), e)
		}
		if owns, e := q.ListOwnershipsByTackleItem(ctx, mainItemID); e != nil || len(owns) != 0 {
			t.Fatalf("Town B read Town A ownerships: len=%d err=%v", len(owns), e)
		}
		if _, e := q.GetTackleIdempotencyKey(ctx, "req-place-001"); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("Town B read Town A idempotency key: %v", e)
		}
		// Same idempotency key string is allowed independently in Town B.
		if _, e := q.InsertTackleIdempotencyKey(ctx, gen.InsertTackleIdempotencyKeyParams{
			TenantID:       tidB,
			Operation:      "place",
			IdempotencyKey: "req-place-001",
			RequestHash:    strings.Repeat("c", 64),
			TackleItemID:   itemB,
			MooringID:      pgtype.UUID{Bytes: mooringB1, Valid: true},
			ResultVersion:  1,
		}); e != nil {
			return e
		}
		// Town B cannot download Town A's tackle documents.
		for _, docID := range []uuid.UUID{docStaffA, docPlacementEndA, docOwnerA} {
			ok, e := q.DocumentReferencedInTenant(ctx, docID)
			if e != nil || ok {
				t.Fatalf("Town B DocumentReferencedInTenant(%s): ok=%v err=%v, want false", docID, ok, e)
			}
		}
		return nil
	}))

	// Direct cross-tenant INSERT WITH CHECK violations (42501) on all 5 tables under harbor_app.
	rlsInsertBad := []struct {
		name string
		sql  string
		args []any
	}{
		{"items", `INSERT INTO mooring_tackle_items (tenant_id) VALUES ($1)`, []any{tidA}},
		{"revisions", `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version) VALUES ($1, $2, 99)`, []any{tidA, mainItemID}},
		{"placements", `INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id) VALUES ($1, $2, $3)`, []any{tidA, mainItemID, mooringA1}},
		{"ownerships", `INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind) VALUES ($1, $2, 'unknown')`, []any{tidA, mainItemID}},
		{"idempotency", `INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, result_version) VALUES ($1, 'place', 'rls-forge', repeat('d', 64), $2, 1)`, []any{tidA, mainItemID}},
	}
	for _, tc := range rlsInsertBad {
		txB, err := appPool.Begin(ctx)
		must(err)
		_, err = txB.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String())
		must(err)
		_, execErr := txB.Exec(ctx, tc.sql, tc.args...)
		_ = txB.Rollback(ctx)
		assertPgCode(t, execErr, "42501")
	}

	// Cross-tenant UPDATE/DELETE on all 5 tables in Town B session affects 0 rows.
	txB2, err := appPool.Begin(ctx)
	must(err)
	_, err = txB2.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String())
	must(err)
	for _, q := range []string{
		`UPDATE mooring_tackle_items SET notes = 'hacked' WHERE id = $1`,
		`DELETE FROM mooring_tackle_revisions WHERE tackle_item_id = $1`,
		`DELETE FROM mooring_tackle_placements WHERE tackle_item_id = $1`,
		`DELETE FROM mooring_tackle_ownerships WHERE tackle_item_id = $1`,
		`DELETE FROM mooring_tackle_idempotency_keys WHERE tackle_item_id = $1`,
	} {
		tag, e := txB2.Exec(ctx, q, mainItemID)
		must(e)
		if tag.RowsAffected() != 0 {
			t.Fatalf("RLS leak: %q affected %d rows in Town B", q, tag.RowsAffected())
		}
	}
	_ = txB2.Rollback(ctx)

	// 11. Delete semantics: ON DELETE NO ACTION blocks direct user/org deletion, ON DELETE SET NULL
	// preserves tenant_id for recorder user deletion, and DELETE FROM tenants cascades cleanly.
	_, err = superPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, uOwnerA)
	assertPgCode(t, err, "23503")
	_, err = superPool.Exec(ctx, `DELETE FROM organization_town_records WHERE id = $1`, orgRecordA)
	assertPgCode(t, err, "23503")

	// Deleting a non-owning recorder user sets recorded_by_user_id = NULL while preserving tenant_id.
	var recTestItemID uuid.UUID
	must(superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_items (tenant_id, recorded_by_user_id, recorded_by_identity_id)
		VALUES ($1, $2, $3) RETURNING id`, tidA, uTempA, idTempA).Scan(&recTestItemID))
	_, err = superPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, uTempA)
	must(err)
	var keptTenant uuid.UUID
	var clearedRecorder *uuid.UUID
	must(superPool.QueryRow(ctx, `SELECT tenant_id, recorded_by_user_id FROM mooring_tackle_items WHERE id = $1`, recTestItemID).Scan(&keptTenant, &clearedRecorder))
	if keptTenant != tidA || clearedRecorder != nil {
		t.Fatalf("ON DELETE SET NULL mismatch: tenant=%s recorder=%v", keptTenant, clearedRecorder)
	}

	// Deleting a tenant with person-owned and org-owned tackle cascades cleanly despite ON DELETE NO ACTION.
	var tidDisp, uDisp, otrDisp, mDisp, itemDisp uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0179disp', 'Disposable Town') RETURNING id`).Scan(&tidDisp))
	uDisp = seedUser(tidDisp, idOwnerA, "maria@0179.test", "user")
	must(superPool.QueryRow(ctx, `INSERT INTO organization_town_records (tenant_id, organization_id) VALUES ($1, $2) RETURNING id`, tidDisp, orgGlobalID).Scan(&otrDisp))
	must(superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'available', 'set_in_service', 'D-1') RETURNING id`, tidDisp).Scan(&mDisp))
	must(superPool.QueryRow(ctx, `INSERT INTO mooring_tackle_items (tenant_id, recorded_by_user_id) VALUES ($1, $2) RETURNING id`, tidDisp, uDisp).Scan(&itemDisp))
	_, err = superPool.Exec(ctx, `INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version) VALUES ($1, $2, 1)`, tidDisp, itemDisp)
	must(err)
	_, err = superPool.Exec(ctx, `INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id) VALUES ($1, $2, $3)`, tidDisp, itemDisp, mDisp)
	must(err)
	_, err = superPool.Exec(ctx, `INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_user_id, ended_recorded_at, end_reason) VALUES ($1, $2, 'person', $3, now(), 'sold')`, tidDisp, itemDisp, uDisp)
	must(err)
	_, err = superPool.Exec(ctx, `INSERT INTO mooring_tackle_ownerships (tenant_id, tackle_item_id, owner_kind, owner_organization_record_id) VALUES ($1, $2, 'organization', $3)`, tidDisp, itemDisp, otrDisp)
	must(err)
	_, err = superPool.Exec(ctx, `INSERT INTO mooring_tackle_idempotency_keys (tenant_id, operation, idempotency_key, request_hash, tackle_item_id, mooring_id, result_version) VALUES ($1, 'place', 'disp-1', repeat('e', 64), $2, $3, 1)`, tidDisp, itemDisp, mDisp)
	must(err)
	_, err = superPool.Exec(ctx, `DELETE FROM tenants WHERE id = $1`, tidDisp)
	must(err)

	// 12. Down migration (179 -> prev) drops all 5 tables cleanly while preserving pre-existing data.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0179 down: %v", err)
	}
	ver, dirty, err = m.Version()
	must(err)
	if ver != prev || dirty {
		t.Fatalf("version after down = %d dirty=%v, want %d/false", ver, dirty, prev)
	}
	for _, tbl := range tackleTables {
		var exists bool
		must(superPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists))
		if exists {
			t.Fatalf("after 0179 down, %s must not exist", tbl)
		}
	}
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE id IN ($1, $2, $3)`, mooringA1, mooringA2, mooringB1).Scan(&keptMoorings))
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE id = $1`, permitA1).Scan(&keptPermits))
	if keptMoorings != 3 || keptPermits != 1 {
		t.Fatalf("0179 down altered pre-existing rows: moorings=%d permits=%d", keptMoorings, keptPermits)
	}

	// Re-apply 0179 cleanly (prev -> 179).
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0179 up: %v", err)
	}
	ver, dirty, err = m.Version()
	must(err)
	if ver != 179 || dirty {
		t.Fatalf("version after re-up = %d dirty=%v, want 179/false", ver, dirty)
	}
	for _, tbl := range tackleTables {
		var exists bool
		must(superPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists))
		if !exists {
			t.Fatalf("after re-applying 0179, %s is missing", tbl)
		}
	}
}
