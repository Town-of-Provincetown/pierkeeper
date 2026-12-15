package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0169MooringTenureHistory verifies migration 0169 up, down, re-up, honest
// backfill of provable current permits without fabricating missing historical dates or reading
// static moorings fields, composite cross-municipality FK rejection, single-active-tenure
// constraint, forced RLS, and harbor_app isolation.
func TestMigration0169MooringTenureHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(168); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("migrate to 168: %v", err)
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var exists bool
	must(pool.QueryRow(ctx, `SELECT to_regclass('mooring_tenure_history') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("before 0169, mooring_tenure_history should not exist")
	}

	// Seed two municipalities (tenants), identities, members, vessels, moorings, apps, and permits.
	var t1, t2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig169a', 'Mig169A') RETURNING id`).Scan(&t1))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig169b', 'Mig169B') RETURNING id`).Scan(&t2))

	var id1a, id1b, id2 uuid.UUID
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Holder 1A', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'h1a@169.test', true FROM i) SELECT id FROM i`).Scan(&id1a))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Holder 1B', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'h1b@169.test', true FROM i) SELECT id FROM i`).Scan(&id1b))
	must(pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Holder 2', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'h2@169.test', true FROM i) SELECT id FROM i`).Scan(&id2))

	var u1a, u1b, u2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'h1a@169.test', 'user') RETURNING id`, t1, id1a).Scan(&u1a))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'h1b@169.test', 'user') RETURNING id`, t1, id1b).Scan(&u1b))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'h2@169.test', 'user') RETURNING id`, t2, id2).Scan(&u2))

	var vt1, vt2, v1, v2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sloop', 'sloop') RETURNING id`, t1).Scan(&vt1))
	must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sloop', 'sloop') RETURNING id`, t2).Scan(&vt2))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sloop', 'sloop', 'Sea Fox', 28) RETURNING id`, id1a, t1, vt1).Scan(&v1))
	must(pool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sloop', 'sloop', 'North Star', 32) RETURNING id`, id2, t2, vt2).Scan(&v2))

	var m1, m2, m3StaticOnly, m4EndedOnly, m5Removed, mT2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, holder_name, permit_number, label, created_at)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', 'set_in_service', $2, 'Holder 1A', 'M-1', 'M-1', '2020-01-01T00:00:00Z') RETURNING id`, t1, u1a).Scan(&m1))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, holder_name, permit_number, label, created_at)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.181, 42.05), 4326), 'assigned', 'unknown', $2, 'Holder 1B', 'M-2', 'M-2', '2019-06-15T00:00:00Z') RETURNING id`, t1, u1b).Scan(&m2))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, holder_name, permit_number, label, created_at)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.182, 42.05), 4326), 'assigned', 'out_of_water', $2, 'Static Only', 'M-3', 'M-3', '2018-05-01T00:00:00Z') RETURNING id`, t1, u1b).Scan(&m3StaticOnly))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.183, 42.05), 4326), 'expired', 'damaged', 'M-4') RETURNING id`, t1).Scan(&m4EndedOnly))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, label, removed_at)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.184, 42.05), 4326), 'removed', 'removed', $2, 'M-5', '2025-01-01T00:00:00Z') RETURNING id`, t1, u1a).Scan(&m5Removed))
	must(pool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, owner_user_id, holder_name, permit_number, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.06), 4326), 'assigned', 'set_in_service', $2, 'Holder 2', 'M-T2', 'M-T2') RETURNING id`, t2, u2).Scan(&mT2))

	var gl1, gl2, pt1, pt2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, t1).Scan(&gl1))
	must(pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, t2).Scan(&gl2))
	must(pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, t1, gl1).Scan(&pt1))
	must(pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, t2, gl2).Scan(&pt2))

	var app1, appT2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, t1, u1a, pt1, v1, m1).Scan(&app1))
	must(pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, t2, u2, pt2, v2, mT2).Scan(&appT2))

	// pm1Old / pm1: multiple active permits on m1; backfill picks newest (pm1) via DISTINCT ON.
	// pm2: provable active permit with NULL period_start and NULL application (like 0025 backfill).
	// pm4Exp / pm4Rev: expired and revoked permits without a current permit.
	// pm5Removed: active permit pointing to a removed mooring.
	// pmT2: tenant 2 active permit.
	var pm1Old, pm1, pm2, pm4Exp, pm4Rev, pm5Removed, pmT2 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end, created_at)
		VALUES ($1, $2, NULL, $3, $4, 'M-1-OLD', 'active', '2025-04-01', '2025-10-31', '2025-03-15T12:00:00Z') RETURNING id`,
		t1, pt1, u1b, m1).Scan(&pm1Old))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end, created_at)
		VALUES ($1, $2, $3, $4, $5, 'M-1', 'active', '2026-04-01', '2026-10-31', '2026-03-15T12:00:00Z') RETURNING id`,
		t1, pt1, app1, u1a, m1).Scan(&pm1))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end, created_at)
		VALUES ($1, $2, NULL, $3, $4, 'M-2', 'active', NULL, NULL, '2024-01-10T08:00:00Z') RETURNING id`,
		t1, pt1, u1b, m2).Scan(&pm2))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, NULL, $3, $4, 'M-4E', 'expired', '2024-05-01', '2024-10-31') RETURNING id`,
		t1, pt1, u1a, m4EndedOnly).Scan(&pm4Exp))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, NULL, $3, $4, 'M-4R', 'revoked', '2025-05-01', '2025-10-31') RETURNING id`,
		t1, pt1, u1b, m4EndedOnly).Scan(&pm4Rev))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, NULL, $3, $4, 'M-5', 'active') RETURNING id`,
		t1, pt1, u1a, m5Removed).Scan(&pm5Removed))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start)
		VALUES ($1, $2, $3, $4, $5, 'M-T2', 'active', '2026-05-01') RETURNING id`,
		t2, pt2, appT2, u2, mT2).Scan(&pmT2))

	// Step up 0169.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0169: %v", err)
	}

	// Verify table, RLS, policies, unique constraints, and harbor_app privileges.
	var rls, forced, hasPolicy, hasPermitKey, hasAppKey bool
	must(pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'mooring_tenure_history'`).Scan(&rls, &forced))
	if !rls || !forced {
		t.Fatalf("mooring_tenure_history rls=%v forced=%v, want true/true", rls, forced)
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename = 'mooring_tenure_history' AND policyname = 'tenant_isolation')`).Scan(&hasPolicy))
	if !hasPolicy {
		t.Fatal("mooring_tenure_history missing tenant_isolation policy")
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'permits'::regclass AND conname = 'permits_tenant_id_id_key')`).Scan(&hasPermitKey))
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'permit_applications'::regclass AND conname = 'permit_applications_tenant_id_id_key')`).Scan(&hasAppKey))
	if !hasPermitKey || !hasAppKey {
		t.Fatalf("missing composite unique keys: permits=%v permit_applications=%v", hasPermitKey, hasAppKey)
	}
	var isSuper, bypassRLS bool
	must(pool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS))
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must lack superuser and BYPASSRLS (super=%v bypass=%v)", isSuper, bypassRLS)
	}

	// Verify backfill results:
	// 1. m1 gets active tenure with period_start -> started_at = 2026-04-01 UTC, application & vessel linked.
	var holderGot uuid.UUID
	var permitGot, appGot, vesselGot *uuid.UUID
	var startedAt, endedAt, recordedAt, endedRecordedAt *time.Time
	var sourceKind string
	var sourceRef *string
	must(pool.QueryRow(ctx, `
		SELECT holder_user_id, permit_id, application_id, vessel_id,
		       started_at, ended_at, recorded_at, ended_recorded_at, source_kind, source_ref
		FROM mooring_tenure_history WHERE mooring_id = $1`, m1).Scan(
		&holderGot, &permitGot, &appGot, &vesselGot,
		&startedAt, &endedAt, &recordedAt, &endedRecordedAt, &sourceKind, &sourceRef,
	))
	wantStart := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	if holderGot != u1a || permitGot == nil || *permitGot != pm1 || appGot == nil || *appGot != app1 || vesselGot == nil || *vesselGot != v1 {
		t.Fatalf("m1 backfill links mismatch: holder=%s permit=%v app=%v vessel=%v", holderGot, permitGot, appGot, vesselGot)
	}
	if startedAt == nil || !startedAt.UTC().Equal(wantStart) {
		t.Fatalf("m1 backfill started_at = %v, want %v", startedAt, wantStart)
	}
	if endedAt != nil || endedRecordedAt != nil || recordedAt == nil || sourceKind != "backfill" || sourceRef != nil {
		t.Fatalf("m1 backfill provenance mismatch: ended_at=%v ended_recorded_at=%v recorded_at=%v source=%q ref=%v",
			endedAt, endedRecordedAt, recordedAt, sourceKind, sourceRef)
	}

	// 2. m2 gets active tenure with NULL started_at (never fabricated from moorings.created_at or permits.created_at).
	must(pool.QueryRow(ctx, `
		SELECT holder_user_id, permit_id, application_id, vessel_id,
		       started_at, ended_at, ended_recorded_at, source_kind
		FROM mooring_tenure_history WHERE mooring_id = $1`, m2).Scan(
		&holderGot, &permitGot, &appGot, &vesselGot,
		&startedAt, &endedAt, &endedRecordedAt, &sourceKind,
	))
	if holderGot != u1b || permitGot == nil || *permitGot != pm2 || appGot != nil || vesselGot != nil {
		t.Fatalf("m2 backfill links mismatch: holder=%s permit=%v app=%v vessel=%v", holderGot, permitGot, appGot, vesselGot)
	}
	if startedAt != nil || endedAt != nil || endedRecordedAt != nil || sourceKind != "backfill" {
		t.Fatalf("m2 missing historical dates must stay NULL: started_at=%v ended_at=%v ended_recorded_at=%v source=%q",
			startedAt, endedAt, endedRecordedAt, sourceKind)
	}

	// 3. Static-only mooring (m3), ended-only mooring (m4), and removed mooring (m5) get 0 backfilled rows.
	for _, tc := range []struct {
		name string
		id   uuid.UUID
	}{
		{"m3StaticOnly", m3StaticOnly},
		{"m4EndedOnly", m4EndedOnly},
		{"m5Removed", m5Removed},
	} {
		var cnt int
		must(pool.QueryRow(ctx, `SELECT count(*) FROM mooring_tenure_history WHERE mooring_id = $1`, tc.id).Scan(&cnt))
		if cnt != 0 {
			t.Fatalf("%s expected 0 backfilled rows, got %d", tc.name, cnt)
		}
	}

	// 4. moorings.physical_state was never modified by 0169.
	for id, wantPS := range map[uuid.UUID]string{
		m1:           "set_in_service",
		m2:           "unknown",
		m3StaticOnly: "out_of_water",
		m4EndedOnly:  "damaged",
		m5Removed:    "removed",
	} {
		var ps string
		must(pool.QueryRow(ctx, `SELECT physical_state FROM moorings WHERE id = $1`, id).Scan(&ps))
		if ps != wantPS {
			t.Fatalf("mooring %s physical_state changed to %q, want %q", id, ps, wantPS)
		}
	}

	// Composite FKs must reject cross-municipality references across every tenant-scoped FK.
	crossTenantBad := []struct {
		name string
		sql  string
		args []any
	}{
		{
			"cross_tenant_mooring",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, source_kind) VALUES ($1, $2, $3, 'grant')`,
			[]any{t1, mT2, u1a},
		},
		{
			"cross_tenant_holder",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, source_kind) VALUES ($1, $2, $3, 'grant')`,
			[]any{t1, m3StaticOnly, u2},
		},
		{
			"cross_tenant_permit",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, source_kind) VALUES ($1, $2, $3, $4, 'grant')`,
			[]any{t1, m3StaticOnly, u1a, pmT2},
		},
		{
			"cross_tenant_application",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, application_id, source_kind) VALUES ($1, $2, $3, $4, 'grant')`,
			[]any{t1, m3StaticOnly, u1a, appT2},
		},
		{
			"cross_tenant_recorded_by_user",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, recorded_by_user_id, source_kind) VALUES ($1, $2, $3, $4, 'staff_entry')`,
			[]any{t1, m3StaticOnly, u1a, u2},
		},
		{
			"cross_tenant_ended_by_user",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, ended_recorded_at, end_reason, ended_by_user_id, source_kind)
			 VALUES ($1, $2, $3, now(), 'revoked', $4, 'staff_entry')`,
			[]any{t1, m3StaticOnly, u1a, u2},
		},
	}
	for _, tc := range crossTenantBad {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected composite FK error for %s, got nil", tc.name)
		}
	}

	// CHECK constraints & single-active-tenure partial unique index.
	now := time.Now().UTC()
	earlier := now.Add(-2 * time.Hour)
	constraintBad := []struct {
		name string
		sql  string
		args []any
	}{
		{
			"ended_before_started",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, ended_at, ended_recorded_at, end_reason, source_kind)
			 VALUES ($1, $2, $3, $4, $5, now(), 'expired', 'staff_entry')`,
			[]any{t1, m4EndedOnly, u1a, now, earlier},
		},
		{
			"ended_at_without_ended_recorded_at",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, ended_at, source_kind)
			 VALUES ($1, $2, $3, $4, 'staff_entry')`,
			[]any{t1, m4EndedOnly, u1a, now},
		},
		{
			"end_reason_without_ended_recorded_at",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, end_reason, source_kind)
			 VALUES ($1, $2, $3, 'revoked', 'staff_entry')`,
			[]any{t1, m4EndedOnly, u1a},
		},
		{
			"ended_actor_without_ended_recorded_at",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, ended_by_user_id, source_kind)
			 VALUES ($1, $2, $3, $4, 'staff_entry')`,
			[]any{t1, m4EndedOnly, u1a, u1b},
		},
		{
			"invalid_source_kind",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, source_kind)
			 VALUES ($1, $2, $3, 'guess')`,
			[]any{t1, m4EndedOnly, u1a},
		},
		{
			"invalid_end_reason",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, ended_recorded_at, end_reason, source_kind)
			 VALUES ($1, $2, $3, now(), 'lost', 'staff_entry')`,
			[]any{t1, m4EndedOnly, u1a},
		},
		{
			"duplicate_active_tenure_for_mooring",
			`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, source_kind)
			 VALUES ($1, $2, $3, 'grant')`,
			[]any{t1, m1, u1b},
		},
	}
	for _, tc := range constraintBad {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint error for %s, got nil", tc.name)
		}
	}

	// Verify harbor_app RLS isolation and cross-tenant write rejection.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	must(err)
	defer appPool.Close()

	tx1, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx1.Rollback(ctx) }()
	_, err = tx1.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t1.String())
	must(err)

	var t1Count int
	must(tx1.QueryRow(ctx, `SELECT count(*) FROM mooring_tenure_history`).Scan(&t1Count))
	if t1Count != 2 {
		t.Fatalf("t1 expected 2 backfilled tenure rows (m1, m2), got %d", t1Count)
	}
	// Closing m1's active tenure allows recording a successive holder on m1 while preserving history.
	_, err = tx1.Exec(ctx, `
		UPDATE mooring_tenure_history
		SET ended_at = now(), ended_recorded_at = now(), end_reason = 'revoked'
		WHERE mooring_id = $1 AND ended_recorded_at IS NULL`, m1)
	must(err)
	_, err = tx1.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, source_kind)
		VALUES ($1, $2, $3, now(), 'grant')`, t1, m1, u1b)
	must(err)
	var m1History int
	must(tx1.QueryRow(ctx, `SELECT count(*) FROM mooring_tenure_history WHERE mooring_id = $1`, m1).Scan(&m1History))
	if m1History != 2 {
		t.Fatalf("m1 expected 2 separate holder intervals, got %d", m1History)
	}
	must(tx1.Commit(ctx))

	tx2, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx2.Rollback(ctx) }()
	_, err = tx2.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t2.String())
	must(err)
	var t2Count int
	must(tx2.QueryRow(ctx, `SELECT count(*) FROM mooring_tenure_history`).Scan(&t2Count))
	if t2Count != 1 {
		t.Fatalf("RLS leak: t2 expected 1 own row, got %d", t2Count)
	}
	if _, err := tx2.Exec(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, source_kind)
		VALUES ($1, $2, $3, 'grant')`, t1, m3StaticOnly, u1a); err == nil {
		t.Fatal("RLS allowed t2 session to insert into t1")
	}
	_ = tx2.Rollback(ctx)

	// Column-targeted composite ON DELETE SET NULL preserves tenant_id and history row when
	// a referenced permit or application is deleted.
	var cascadeRowID, appDel, pmDel uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, mooring_id)
		VALUES ($1, $2, $3, 99, 'granted', $4) RETURNING id`, t1, u1a, pt1, m4EndedOnly).Scan(&appDel))
	must(pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'M-4DEL', 'expired') RETURNING id`, t1, pt1, appDel, u1a, m4EndedOnly).Scan(&pmDel))
	must(pool.QueryRow(ctx, `
		INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, application_id, ended_recorded_at, end_reason, source_kind)
		VALUES ($1, $2, $3, $4, $5, now(), 'expired', 'staff_entry')
		RETURNING id`, t1, m4EndedOnly, u1a, pmDel, appDel).Scan(&cascadeRowID))
	_, err = pool.Exec(ctx, `DELETE FROM permits WHERE id = $1`, pmDel)
	must(err)
	_, err = pool.Exec(ctx, `DELETE FROM permit_applications WHERE id = $1`, appDel)
	must(err)
	var gotTenant uuid.UUID
	var gotPermit, gotApp *uuid.UUID
	must(pool.QueryRow(ctx, `SELECT tenant_id, permit_id, application_id FROM mooring_tenure_history WHERE id = $1`, cascadeRowID).Scan(&gotTenant, &gotPermit, &gotApp))
	if gotTenant != t1 || gotPermit != nil || gotApp != nil {
		t.Fatalf("ON DELETE SET NULL mismatch: tenant=%s permit=%v app=%v", gotTenant, gotPermit, gotApp)
	}

	// Down migration (169 -> 168) drops table and composite unique keys cleanly without
	// altering moorings, permits, or permit_applications rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0169: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('mooring_tenure_history') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("after 0169 down, mooring_tenure_history still exists")
	}
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'permits'::regclass AND conname = 'permits_tenant_id_id_key')`).Scan(&hasPermitKey))
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid = 'permit_applications'::regclass AND conname = 'permit_applications_tenant_id_id_key')`).Scan(&hasAppKey))
	if hasPermitKey || hasAppKey {
		t.Fatalf("after 0169 down, composite keys still exist: permits=%v permit_applications=%v", hasPermitKey, hasAppKey)
	}
	var permitCount int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE id IN ($1, $2, $3)`, pm1, pm2, pmT2).Scan(&permitCount))
	if permitCount != 3 {
		t.Fatalf("0169 down altered permits count = %d, want 3", permitCount)
	}

	// Re-up (168 -> 169) restores table and backfill cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0169: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('mooring_tenure_history') IS NOT NULL`).Scan(&exists))
	if !exists {
		t.Fatal("after re-applying 0169, mooring_tenure_history is missing")
	}
	var reupCount int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM mooring_tenure_history`).Scan(&reupCount))
	if reupCount != 3 {
		t.Fatalf("after re-applying 0169, expected 3 backfilled rows (m1, m2, mT2), got %d", reupCount)
	}
}

// TestMooringTenureQueries verifies sqlc queries in mooring_tenure.sql via harbor_app inside
// WithTenantTx: successive holders across renewals/expirations/revocations, unknown historical
// dates, idempotent closing, and cross-tenant isolation.
func TestMooringTenureQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var t1, t2 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mth-q1', 'Town Q1') RETURNING id`).Scan(&t1))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mth-q2', 'Town Q2') RETURNING id`).Scan(&t2))

	var idA, idB, idStaff, idOther uuid.UUID
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Alice Holder', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'alice@q.test', true FROM i) SELECT id FROM i`).Scan(&idA))
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Bob Holder', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'bob@q.test', true FROM i) SELECT id FROM i`).Scan(&idB))
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Harbor Staff', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'staff@q.test', true FROM i) SELECT id FROM i`).Scan(&idStaff))
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Other Town', 'active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'other@q.test', true FROM i) SELECT id FROM i`).Scan(&idOther))

	var uA, uB, uStaff, uOther uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'alice@q.test', 'user') RETURNING id`, t1, idA).Scan(&uA))
	must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'bob@q.test', 'user') RETURNING id`, t1, idB).Scan(&uB))
	must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'staff@q.test', 'admin') RETURNING id`, t1, idStaff).Scan(&uStaff))
	must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'other@q.test', 'user') RETURNING id`, t2, idOther).Scan(&uOther))

	var vt1, vA, vB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Catboat', 'catboat') RETURNING id`, t1).Scan(&vt1))
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Catboat', 'catboat', 'Alice Cat', 22) RETURNING id`, idA, t1, vt1).Scan(&vA))
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Catboat', 'catboat', 'Bob Cat', 25) RETURNING id`, idB, t1, vt1).Scan(&vB))

	var m1, mOther uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-101') RETURNING id`, t1).Scan(&m1))
	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.05), 4326), 'available', 'set_in_service', 'M-202') RETURNING id`, t2).Scan(&mOther))

	var gl1, pt1 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, t1).Scan(&gl1))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, t1, gl1).Scan(&pt1))

	var appA, appB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, t1, uA, pt1, vA, m1).Scan(&appA))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 2, 'granted', $4, $5) RETURNING id`, t1, uB, pt1, vB, m1).Scan(&appB))

	var pmA, pmB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, $3, $4, $5, 'P-101', 'active', '2025-05-01', '2025-10-31') RETURNING id`, t1, pt1, appA, uA, m1).Scan(&pmA))
	must(superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		VALUES ($1, $2, $3, $4, $5, 'P-102', 'active', '2026-05-01', '2026-10-31') RETURNING id`, t1, pt1, appB, uB, m1).Scan(&pmB))

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	defer appPool.Close()
	store := db.NewStore(appPool)

	ts := func(y int, m time.Month, d int) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
	}
	strPtr := func(s string) *string { return &s }

	var firstID, renewID, bobID uuid.UUID
	err = store.WithTenantTx(ctx, t1, func(q *gen.Queries) error {
		// 1. Historical entry with unknown start and end dates (ended_recorded_at set, ended_at NULL).
		hist, e := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID:             t1,
			MooringID:            m1,
			HolderUserID:         uA,
			StartedAt:            pgtype.Timestamptz{}, // unknown
			EndedAt:              pgtype.Timestamptz{}, // unknown
			RecordedAt:           ts(2024, time.January, 15),
			EndedRecordedAt:      ts(2024, time.December, 1),
			SourceKind:           "document_evidence",
			SourceRef:            strPtr("ledger-1998"),
			EndReason:            strPtr("unknown"),
			Notes:                "legacy ledger entry",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaff, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaff, Valid: true},
		})
		if e != nil {
			return e
		}
		if hist.StartedAt.Valid || hist.EndedAt.Valid || !hist.EndedRecordedAt.Valid {
			t.Fatalf("historical unknown dates mismatch: %+v", hist)
		}

		// 2. Alice granted initial permit term.
		row1, e := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID:             t1,
			MooringID:            m1,
			HolderUserID:         uA,
			PermitID:             pgtype.UUID{Bytes: pmA, Valid: true},
			ApplicationID:        pgtype.UUID{Bytes: appA, Valid: true},
			VesselID:             pgtype.UUID{Bytes: vA, Valid: true},
			StartedAt:            ts(2025, time.May, 1),
			RecordedAt:           ts(2025, time.May, 1),
			SourceKind:           "grant",
			RecordedByUserID:     pgtype.UUID{Bytes: uStaff, Valid: true},
			RecordedByIdentityID: pgtype.UUID{Bytes: idStaff, Valid: true},
		})
		if e != nil {
			return e
		}
		firstID = row1.ID

		// Active tenure returns Alice.
		active, e := q.GetActiveMooringTenure(ctx, m1)
		if e != nil {
			return e
		}
		if active.ID != firstID || active.HolderName != "Alice Holder" || active.VesselName == nil || *active.VesselName != "Alice Cat" {
			t.Fatalf("unexpected active tenure after grant: %+v", active)
		}

		// 3. Alice renews: close term 1 ('renewed') and insert term 2.
		closed, e := q.CloseActiveMooringTenure(ctx, gen.CloseActiveMooringTenureParams{
			EndedAt:           ts(2025, time.October, 31),
			EndedRecordedAt:   ts(2025, time.October, 15),
			EndReason:         strPtr("renewed"),
			EndedByUserID:     pgtype.UUID{Bytes: uA, Valid: true},
			EndedByIdentityID: pgtype.UUID{Bytes: idA, Valid: true},
			MooringID:         m1,
		})
		if e != nil {
			return e
		}
		if closed != 1 {
			t.Fatalf("closed = %d, want 1", closed)
		}
		// Repeat close is idempotent (0 rows).
		again, e := q.CloseActiveMooringTenure(ctx, gen.CloseActiveMooringTenureParams{
			EndedAt:   ts(2025, time.October, 31),
			EndReason: strPtr("renewed"),
			MooringID: m1,
		})
		if e != nil || again != 0 {
			t.Fatalf("repeat close = %d (err=%v), want 0", again, e)
		}

		row2, e := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID:      t1,
			MooringID:     m1,
			HolderUserID:  uA,
			PermitID:      pgtype.UUID{Bytes: pmA, Valid: true},
			ApplicationID: pgtype.UUID{Bytes: appA, Valid: true},
			VesselID:      pgtype.UUID{Bytes: vA, Valid: true},
			StartedAt:     ts(2025, time.November, 1),
			RecordedAt:    ts(2025, time.October, 15),
			SourceKind:    "renewal",
		})
		if e != nil {
			return e
		}
		renewID = row2.ID

		// 4. Alice's renewed term expires: close by ID ('expired').
		closedByID, e := q.CloseMooringTenureByID(ctx, gen.CloseMooringTenureByIDParams{
			EndedAt:         ts(2026, time.April, 30),
			EndedRecordedAt: ts(2026, time.May, 1),
			EndReason:       strPtr("expired"),
			Notes:           "grace window lapsed",
			ID:              renewID,
		})
		if e != nil || closedByID != 1 {
			t.Fatalf("close by id = %d (err=%v), want 1", closedByID, e)
		}

		// After expiration, GetActiveMooringTenure returns ErrNoRows.
		if _, e := q.GetActiveMooringTenure(ctx, m1); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("expected ErrNoRows when no active tenure, got %v", e)
		}

		// 5. Bob accepts freed mooring offer ('offer_accept'), keeping Alice's terms separate.
		row3, e := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID:      t1,
			MooringID:     m1,
			HolderUserID:  uB,
			PermitID:      pgtype.UUID{Bytes: pmB, Valid: true},
			ApplicationID: pgtype.UUID{Bytes: appB, Valid: true},
			VesselID:      pgtype.UUID{Bytes: vB, Valid: true},
			StartedAt:     ts(2026, time.May, 2),
			RecordedAt:    ts(2026, time.May, 2),
			SourceKind:    "offer_accept",
			Notes:         "waitlist offer accepted",
		})
		if e != nil {
			return e
		}
		bobID = row3.ID

		// ListMooringTenureHistory returns all 4 intervals, active (Bob) first, then newest historical first.
		history, e := q.ListMooringTenureHistory(ctx, m1)
		if e != nil {
			return e
		}
		if len(history) != 4 {
			t.Fatalf("expected 4 tenure intervals on m1, got %d", len(history))
		}
		if history[0].ID != bobID || history[1].ID != renewID || history[2].ID != firstID || history[3].ID != hist.ID {
			t.Fatalf("unexpected history ordering: got [%s, %s, %s, %s]", history[0].ID, history[1].ID, history[2].ID, history[3].ID)
		}
		if history[0].HolderUserID != uB || history[1].HolderUserID != uA || history[2].HolderUserID != uA {
			t.Fatalf("successive holders not kept separate: %+v", history)
		}

		// GetMooringTenureByID & ListMooringTenuresByHolder.
		byID, e := q.GetMooringTenureByID(ctx, renewID)
		if e != nil {
			return e
		}
		if byID.EndReason == nil || *byID.EndReason != "expired" || byID.Notes != "grace window lapsed" {
			t.Fatalf("unexpected GetMooringTenureByID result: %+v", byID)
		}
		aliceTenures, e := q.ListMooringTenuresByHolder(ctx, uA)
		if e != nil {
			return e
		}
		if len(aliceTenures) != 3 || aliceTenures[0].MooringLabel != "M-101" {
			t.Fatalf("expected 3 Alice tenure rows, got %d", len(aliceTenures))
		}
		return nil
	})
	must(err)

	// Cross-tenant isolation: t2 sees 0 rows for t1's mooring/holder and cannot close t1's tenure.
	err = store.WithTenantTx(ctx, t2, func(q *gen.Queries) error {
		if _, e := q.GetActiveMooringTenure(ctx, m1); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("t2 saw t1 active tenure: %v", e)
		}
		if _, e := q.GetMooringTenureByID(ctx, bobID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("t2 saw t1 tenure by ID: %v", e)
		}
		rows, e := q.ListMooringTenureHistory(ctx, m1)
		if e != nil {
			return e
		}
		if len(rows) != 0 {
			t.Fatalf("t2 saw %d history rows for t1 mooring", len(rows))
		}
		closed, e := q.CloseActiveMooringTenure(ctx, gen.CloseActiveMooringTenureParams{
			EndReason: strPtr("revoked"),
			MooringID: m1,
		})
		if e != nil || closed != 0 {
			t.Fatalf("t2 close of t1 mooring = %d (err=%v), want 0", closed, e)
		}
		holderRows, e := q.ListMooringTenuresByHolder(ctx, uA)
		if e != nil || len(holderRows) != 0 {
			t.Fatalf("t2 saw %d holder rows for t1 user (err=%v)", len(holderRows), e)
		}
		closedID, e := q.CloseMooringTenureByID(ctx, gen.CloseMooringTenureByIDParams{
			EndReason: strPtr("revoked"),
			ID:        bobID,
		})
		if e != nil || closedID != 0 {
			t.Fatalf("t2 close by ID of t1 tenure = %d (err=%v), want 0", closedID, e)
		}
		// Seed a t2 tenure on mOther to confirm t2 works cleanly for itself, and verify empty
		// notes on CloseActiveMooringTenure preserves existing notes.
		t2Row, e := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID:     t2,
			MooringID:    mOther,
			HolderUserID: uOther,
			SourceKind:   "grant",
			Notes:        "original note",
		})
		if e != nil {
			return e
		}
		if _, e := q.CloseActiveMooringTenure(ctx, gen.CloseActiveMooringTenureParams{
			EndReason: strPtr("released"),
			Notes:     "",
			MooringID: mOther,
		}); e != nil {
			return e
		}
		closedT2, e := q.GetMooringTenureByID(ctx, t2Row.ID)
		if e != nil {
			return e
		}
		if closedT2.Notes != "original note" {
			t.Fatalf("empty close notes overwrote existing notes: got %q, want %q", closedT2.Notes, "original note")
		}
		return nil
	})
	must(err)
}
