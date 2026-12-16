package db_test

import (
	"context"
	"errors"
	"strings"
	"sync"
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
)

// TestMigrate0177DatedRelationshipsAndOrgVessels verifies migration 0177 up/down/re-up,
// existing record preservation, forced RLS isolation, role/date/overlap/boundary guarantees,
// concurrent creation safety, organization-owned vessels, and organization-held insurance policies.
func TestMigrate0177DatedRelationshipsAndOrgVessels(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(176); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 176: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superPool: %v", err)
	}
	defer superPool.Close()

	// Seed two towns, identities, users, organizations, town org records, vessel types,
	// vessels, insurance policies, and moorings before applying 0177.
	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0177a', 'Town A'),
			($2, 't0177b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	var identA, identB, identNoEmail uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone, status) VALUES ('Elena Vance', '+15085550101', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'elena@t0177.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&identA); err != nil {
		t.Fatalf("seed identA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone, status) VALUES ('Marcus Cole', '+15085550102', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'marcus@t0177.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&identB); err != nil {
		t.Fatalf("seed identB: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identities (display_name, phone, status)
		VALUES ('Walter Reed', '+15085550103', 'active')
		RETURNING id`).Scan(&identNoEmail); err != nil {
		t.Fatalf("seed identNoEmail: %v", err)
	}

	var userA1, userA2, userB1 uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'elena@t0177.test', 'admin', 'active')
		RETURNING id`, tidA, identA).Scan(&userA1); err != nil {
		t.Fatalf("seed userA1: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, role, status)
		VALUES ($1, $2, 'user', 'active')
		RETURNING id`, tidA, identNoEmail).Scan(&userA2); err != nil {
		t.Fatalf("seed userA2: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'marcus@t0177.test', 'admin', 'active')
		RETURNING id`, tidB, identB).Scan(&userB1); err != nil {
		t.Fatalf("seed userB1: %v", err)
	}

	var orgID, otrA, otrB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, status)
		VALUES ('Menantic Marine Services LLC', 'menantic marine services llc', 'MA', 'llc', 'active')
		RETURNING id`).Scan(&orgID); err != nil {
		t.Fatalf("seed org: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, status)
		VALUES ($1, $2, 'active') RETURNING id`, tidA, orgID).Scan(&otrA); err != nil {
		t.Fatalf("seed otrA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, status)
		VALUES ($1, $2, 'active') RETURNING id`, tidB, orgID).Scan(&otrB); err != nil {
		t.Fatalf("seed otrB: %v", err)
	}

	var vtypeA, vtypeB, policyA, vesselA, vesselB, mooringA uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional') RETURNING id`, tidA).Scan(&vtypeA); err != nil {
		t.Fatalf("seed vtypeA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional') RETURNING id`, tidB).Scan(&vtypeB); err != nil {
		t.Fatalf("seed vtypeB: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO insurance_policies (identity_id, insured_name)
		VALUES ($1, 'Elena Vance') RETURNING id`, identA).Scan(&policyA); err != nil {
		t.Fatalf("seed policyA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, insurance_policy_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, $4, 'Sailboat', 'sailboat', 'S/V Heron', 28) RETURNING id`,
		tidA, identA, policyA, vtypeA).Scan(&vesselA); err != nil {
		t.Fatalf("seed vesselA: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'R/V Chatham', 32) RETURNING id`,
		tidB, identB, vtypeB).Scan(&vesselB); err != nil {
		t.Fatalf("seed vesselB: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($3, $4)`,
		tidA, vesselA, tidB, vesselB); err != nil {
		t.Fatalf("register vessels: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, label, geom)
		VALUES ($1, 'M-101', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326)) RETURNING id`, tidA).Scan(&mooringA); err != nil {
		t.Fatalf("seed mooringA: %v", err)
	}

	// Apply migration 0177 up.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0177 up: %v", err)
	}

	// Verify all pre-existing rows across both towns stay intact.
	var keptUsers, keptVessels, keptPolicies, keptOrgs int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id IN ($1, $2, $3)`, userA1, userA2, userB1).Scan(&keptUsers); err != nil || keptUsers != 3 {
		t.Fatalf("users preserved: count=%d err=%v", keptUsers, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id IN ($1, $2)`, vesselA, vesselB).Scan(&keptVessels); err != nil || keptVessels != 2 {
		t.Fatalf("vessels preserved: count=%d err=%v", keptVessels, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM insurance_policies WHERE id = $1`, policyA).Scan(&keptPolicies); err != nil || keptPolicies != 1 {
		t.Fatalf("policies preserved: count=%d err=%v", keptPolicies, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM organization_town_records WHERE id IN ($1, $2)`, otrA, otrB).Scan(&keptOrgs); err != nil || keptOrgs != 2 {
		t.Fatalf("org town records preserved: count=%d err=%v", keptOrgs, err)
	}

	// Verify RLS flags and harbor_app privileges on relationships.
	var rls, forced bool
	if err := superPool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'relationships'`).Scan(&rls, &forced); err != nil {
		t.Fatalf("check relationships rls: %v", err)
	}
	if !rls || !forced {
		t.Fatalf("relationships rls=%v forced=%v, want true/true", rls, forced)
	}
	var privCount int
	if err := superPool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.role_table_grants
		WHERE table_schema = 'public' AND table_name = 'relationships' AND grantee = 'harbor_app'
		  AND privilege_type IN ('SELECT', 'INSERT', 'UPDATE', 'DELETE')`).Scan(&privCount); err != nil || privCount != 4 {
		t.Fatalf("relationships harbor_app grants count=%d err=%v", privCount, err)
	}
	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must not have superuser or BYPASSRLS")
	}

	// Verify CHECK constraints on relationships.
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

	badRels := []struct {
		name       string
		sql        string
		args       []any
		code       string
		constraint string
	}{
		{
			name:       "self_link",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role) VALUES ($1, 'person', $2, 'person', $2, 'associate')`,
			args:       []any{tidA, userA1},
			code:       "23514",
			constraint: "relationships_no_self_link_check",
		},
		{
			name:       "owner_role_rejected",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role) VALUES ($1, 'person', $2, 'vessel', $3, 'owner')`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_role_check",
		},
		{
			name:       "bad_subject_kind",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role) VALUES ($1, 'permit', $2, 'vessel', $3, 'manager')`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_subject_kind_check",
		},
		{
			name:       "bad_object_kind",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role) VALUES ($1, 'person', $2, 'invoice', $3, 'manager')`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_object_kind_check",
		},
		{
			name:       "bad_context_kind",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, context_kind) VALUES ($1, 'person', $2, 'vessel', $3, 'associate', 'owner')`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_context_kind_check",
		},
		{
			name:       "notes_too_long",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, notes) VALUES ($1, 'person', $2, 'vessel', $3, 'associate', $4)`,
			args:       []any{tidA, userA1, vesselA, strings.Repeat("a", 501)},
			code:       "23514",
			constraint: "relationships_notes_length_check",
		},
		{
			name:       "end_before_start",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', $4, $5)`,
			args:       []any{tidA, userA1, vesselA, t2, t1},
			code:       "23514",
			constraint: "relationships_dates_check",
		},
		{
			name:       "bad_source_kind",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, source_kind) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', 'guess')`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_source_kind_check",
		},
		{
			name:       "ended_recorded_without_end_at",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, ended_recorded_at) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', now())`,
			args:       []any{tidA, userA1, vesselA},
			code:       "23514",
			constraint: "relationships_ended_audit_check",
		},
		{
			name:       "ended_by_without_ended_recorded_at",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at, ended_by_user_id) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', $4, $5, $2)`,
			args:       []any{tidA, userA1, vesselA, t0, t1},
			code:       "23514",
			constraint: "relationships_ended_actor_check",
		},
		{
			name:       "cross_tenant_recorded_by_user",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, recorded_by_user_id) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', $4)`,
			args:       []any{tidA, userA1, vesselA, userB1},
			code:       "23503",
			constraint: "relationships_tenant_id_recorded_by_user_id_fkey",
		},
		{
			name:       "cross_tenant_ended_by_user",
			sql:        `INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at, ended_recorded_at, ended_by_user_id) VALUES ($1, 'person', $2, 'vessel', $3, 'manager', $4, $5, now(), $6)`,
			args:       []any{tidA, userA1, vesselA, t0, t1, userB1},
			code:       "23503",
			constraint: "relationships_tenant_id_ended_by_user_id_fkey",
		},
	}
	for _, tc := range badRels {
		_, err := superPool.Exec(ctx, tc.sql, tc.args...)
		assertPgCodeConstraint(t, err, tc.code, tc.constraint)
	}

	// Verify ON DELETE SET NULL on recorded_by_user_id and ended_by_user_id keeps tenant_id intact.
	var tempUserA, tempRelID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone) VALUES ('Temp Actor', '+15085550198') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, role, status)
		SELECT $1, id, 'user', 'active' FROM i RETURNING id`, tidA).Scan(&tempUserA); err != nil {
		t.Fatalf("seed temp user: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, end_at, recorded_by_user_id, ended_by_user_id, ended_recorded_at)
		VALUES ($1, 'person', $2, 'mooring', $3, 'associate', $4, $5, $6, $6, now()) RETURNING id`,
		tidA, userA2, mooringA, t0, t1, tempUserA).Scan(&tempRelID); err != nil {
		t.Fatalf("insert temp rel: %v", err)
	}
	if _, err := superPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, tempUserA); err != nil {
		t.Fatalf("delete temp actor user: %v", err)
	}
	var keptTid uuid.UUID
	var clearedRecBy, clearedEndBy *uuid.UUID
	if err := superPool.QueryRow(ctx, `
		SELECT tenant_id, recorded_by_user_id, ended_by_user_id FROM relationships WHERE id = $1`, tempRelID).Scan(&keptTid, &clearedRecBy, &clearedEndBy); err != nil {
		t.Fatalf("read temp rel after actor delete: %v", err)
	}
	if keptTid != tidA || clearedRecBy != nil || clearedEndBy != nil {
		t.Fatalf("expected tenant=%s and nil actor users, got tenant=%s rec=%v end=%v", tidA, keptTid, clearedRecBy, clearedEndBy)
	}

	// Exercise forced RLS, sqlc queries, boundary handoffs, overlaps, and concurrency under harbor_app.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	var relOld, relNew gen.Relationship
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		// Create ended interval [t0, t1).
		var e error
		relOld, e = q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:             tidA,
			SubjectKind:          "person",
			SubjectID:            userA1,
			ObjectKind:           "organization",
			ObjectID:             otrA,
			Role:                 "manager",
			ContextKind:          "agent",
			Notes:                "Initial manager",
			StartAt:              pgtype.Timestamptz{Time: t0, Valid: true},
			EndAt:                pgtype.Timestamptz{Time: t1, Valid: true},
			SourceKind:           "staff_entry",
			RecordedByIdentityID: pgtype.UUID{Bytes: identA, Valid: true},
			RecordedByUserID:     pgtype.UUID{Bytes: userA1, Valid: true},
		})
		if e != nil {
			return e
		}
		// Seamless handoff at T=t1: [t1, NULL) MUST succeed.
		relNew, e = q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:             tidA,
			SubjectKind:          "person",
			SubjectID:            userA1,
			ObjectKind:           "organization",
			ObjectID:             otrA,
			Role:                 "manager",
			ContextKind:          "captain",
			Notes:                "Renewed manager",
			StartAt:              pgtype.Timestamptz{Time: t1, Valid: true},
			SourceKind:           "application",
			RecordedByIdentityID: pgtype.UUID{Bytes: identA, Valid: true},
			RecordedByUserID:     pgtype.UUID{Bytes: userA1, Valid: true},
		})
		if e != nil {
			return e
		}

		// Half-open [start_at, end_at) check at exact boundary t1: ONLY relNew is active!
		atT1, e := q.ListRelationshipsBySubject(ctx, gen.ListRelationshipsBySubjectParams{
			SubjectKind: "person",
			SubjectID:   userA1,
			Status:      "active",
			AsOf:        pgtype.Timestamptz{Time: t1, Valid: true},
		})
		if e != nil || len(atT1) != 1 || atT1[0].ID != relNew.ID {
			t.Fatalf("as_of=t1: want only relNew (%s), got %+v err=%v", relNew.ID, atT1, e)
		}
		// One nanosecond before t1: ONLY relOld is active!
		beforeT1, e := q.ListRelationshipsBySubject(ctx, gen.ListRelationshipsBySubjectParams{
			SubjectKind: "person",
			SubjectID:   userA1,
			Status:      "active",
			AsOf:        pgtype.Timestamptz{Time: t1.Add(-time.Microsecond), Valid: true},
		})
		if e != nil || len(beforeT1) != 1 || beforeT1[0].ID != relOld.ID {
			t.Fatalf("as_of=t1-1us: want only relOld (%s), got %+v err=%v", relOld.ID, beforeT1, e)
		}
		// Historical at t1 returns relOld.
		histAtT1, e := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "organization",
			ObjectID:   otrA,
			Status:     "historical",
			AsOf:       pgtype.Timestamptz{Time: t1, Valid: true},
		})
		if e != nil || len(histAtT1) != 1 || histAtT1[0].ID != relOld.ID {
			t.Fatalf("historical as_of=t1: want only relOld, got %+v err=%v", histAtT1, e)
		}
		// Different role ('associate') for same tuple at the same time is allowed.
		if _, e = q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "associate",
			ContextKind: "emergency",
			StartAt:     pgtype.Timestamptz{Time: t1, Valid: true},
			SourceKind:  "staff_entry",
		}); e != nil {
			return e
		}
		return nil
	}); err != nil {
		t.Fatalf("town A handoff checks: %v", err)
	}

	// Duplicate active link fails unique index idx_relationships_active_tuple (23505).
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t2, Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	})
	assertPgCodeConstraint(t, err, "23505", "idx_relationships_active_tuple")

	// Backdated interval overlapping historical [t0, t1) fails trigger (23P01).
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t0.Add(24 * time.Hour), Valid: true},
			EndAt:       pgtype.Timestamptz{Time: t1.Add(-24 * time.Hour), Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	})
	assertPgCodeConstraint(t, err, "23P01", "relationships_no_overlapping_intervals")

	// Backdated interval overlapping active [t1, NULL) fails trigger (23P01).
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t2, Valid: true},
			EndAt:       pgtype.Timestamptz{Time: t3, Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	})
	assertPgCodeConstraint(t, err, "23P01", "relationships_no_overlapping_intervals")

	// Zero-length [t0+1d, t0+1d) inside [t0, t1) fails trigger; zero-length at boundary [t0, t0) succeeds.
	err = store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t0.Add(24 * time.Hour), Valid: true},
			EndAt:       pgtype.Timestamptz{Time: t0.Add(24 * time.Hour), Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	})
	assertPgCodeConstraint(t, err, "23P01", "relationships_no_overlapping_intervals")

	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userA1,
			ObjectKind:  "organization",
			ObjectID:    otrA,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t0, Valid: true},
			EndAt:       pgtype.Timestamptz{Time: t0, Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	}); err != nil {
		t.Fatalf("zero-length boundary interval should succeed: %v", err)
	}

	// Cross-tenant isolation under harbor_app: Town B cannot read or forge Town A's relationships,
	// and Town B endpoint checks reject Town A's person, organization, vessel, and mooring.
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		if _, e := q.GetRelationshipByID(ctx, relNew.ID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("town B read town A relationship: want ErrNoRows, got %v", e)
		}
		rows, e := q.ListRelationshipsForEndpoint(ctx, gen.ListRelationshipsForEndpointParams{
			EndpointKind: "person",
			EndpointID:   userA1,
			Status:       "all",
		})
		if e != nil || len(rows) != 0 {
			t.Fatalf("town B RLS leak: len=%d err=%v", len(rows), e)
		}
		for _, tc := range []struct {
			name string
			fn   func() (bool, error)
		}{
			{"person", func() (bool, error) { return q.RelationshipPersonExistsInTenant(ctx, userA1) }},
			{"organization", func() (bool, error) { return q.RelationshipOrganizationExistsInTenant(ctx, otrA) }},
			{"vessel", func() (bool, error) { return q.RelationshipVesselExistsInTenant(ctx, vesselA) }},
			{"mooring", func() (bool, error) { return q.RelationshipMooringExistsInTenant(ctx, mooringA) }},
		} {
			ok, e := tc.fn()
			if e != nil || ok {
				t.Fatalf("town B endpoint %s check for town A record: ok=%v err=%v", tc.name, ok, e)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("town B isolation checks: %v", err)
	}

	// Cross-tenant insert into tidA from tidB's session fails WITH CHECK RLS.
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		_, e := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
			TenantID:    tidA,
			SubjectKind: "person",
			SubjectID:   userB1,
			ObjectKind:  "vessel",
			ObjectID:    vesselB,
			Role:        "manager",
			StartAt:     pgtype.Timestamptz{Time: t0, Valid: true},
			SourceKind:  "staff_entry",
		})
		return e
	}); err == nil {
		t.Fatal("expected RLS WITH CHECK error inserting tidA row from tidB session")
	}

	// Concurrent duplicate active link creation race: exactly 1 succeeds, others get 23505.
	const workers = 6
	startGate := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			e := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
				_, ce := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
					TenantID:    tidA,
					SubjectKind: "person",
					SubjectID:   userA2,
					ObjectKind:  "vessel",
					ObjectID:    vesselA,
					Role:        "manager",
					StartAt:     pgtype.Timestamptz{Time: t1, Valid: true},
					SourceKind:  "staff_entry",
				})
				return ce
			})
			errs <- e
		}()
	}
	close(startGate)
	wg.Wait()
	close(errs)

	var okCount, dupCount int
	for e := range errs {
		if e == nil {
			okCount++
			continue
		}
		var pgErr *pgconn.PgError
		if errors.As(e, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "idx_relationships_active_tuple" {
			dupCount++
			continue
		}
		t.Fatalf("unexpected concurrent error: %v", e)
	}
	if okCount != 1 || dupCount != workers-1 {
		t.Fatalf("concurrent duplicate active: ok=%d dup=%d, want 1 and %d", okCount, dupCount, workers-1)
	}

	// Deferred #168 checks: vessels.owner_organization_id and organization-held insurance_policies.
	// 1. Insurance policy XOR checks.
	_, err = superPool.Exec(ctx, `
		INSERT INTO insurance_policies (identity_id, owner_organization_id, insured_name)
		VALUES ($1, $2, 'Both Holders')`, identA, orgID)
	assertPgCodeConstraint(t, err, "23514", "insurance_policies_holder_xor_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO insurance_policies (identity_id, owner_organization_id, insured_name)
		VALUES (NULL, NULL, 'No Holder')`)
	assertPgCodeConstraint(t, err, "23514", "insurance_policies_holder_xor_check")

	var orgPolicyID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO insurance_policies (owner_organization_id, insured_name, provider)
		VALUES ($1, 'Menantic Marine Services LLC', 'Harbor Mutual')
		RETURNING id`, orgID).Scan(&orgPolicyID); err != nil {
		t.Fatalf("insert org insurance policy: %v", err)
	}

	// ON DELETE RESTRICT prevents deleting an organization that holds an insurance policy.
	_, err = superPool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, orgID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("expected FK restrict deleting org with policy, got %v", err)
	}

	// 2. Vessel owner_organization_id checks + updated vessels_unknown_owner_no_insurance.
	_, err = superPool.Exec(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, owner_organization_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, $4, 'Sailboat', 'sailboat', 'Dual Owner', 25)`, tidA, identA, orgID, vtypeA)
	assertPgCodeConstraint(t, err, "23514", "vessels_single_owner_holder_check")

	_, err = superPool.Exec(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, owner_organization_id, insurance_policy_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, NULL, NULL, $2, $3, 'Sailboat', 'sailboat', 'Insured Unknown', 25)`, tidA, orgPolicyID, vtypeA)
	assertPgCodeConstraint(t, err, "23514", "vessels_unknown_owner_no_insurance")

	var orgVesselID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, owner_organization_id, insurance_policy_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, NULL, $2, $3, $4, 'Sailboat', 'sailboat', 'R/V Gull', 36)
		RETURNING id`, tidA, orgID, orgPolicyID, vtypeA).Scan(&orgVesselID); err != nil {
		t.Fatalf("insert org-owned insured vessel: %v", err)
	}

	// Verify down migration refuses rollback while org vessel or org insurance policy exists.
	if err := m.Steps(-1); err == nil {
		t.Fatal("expected 0177 down to refuse while org-owned vessel exists")
	}
	if _, err := superPool.Exec(ctx, `DELETE FROM vessels WHERE id = $1`, orgVesselID); err != nil {
		t.Fatalf("delete test org vessel: %v", err)
	}
	// Reset dirty flag caused by refused down migration before testing the second guard.
	if err := m.Force(177); err != nil {
		t.Fatalf("force 177: %v", err)
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("expected 0177 down to refuse while org-held insurance policy exists")
	}
	if _, err := superPool.Exec(ctx, `DELETE FROM insurance_policies WHERE id = $1`, orgPolicyID); err != nil {
		t.Fatalf("delete test org policy: %v", err)
	}
	if err := m.Force(177); err != nil {
		t.Fatalf("force 177 after policy delete: %v", err)
	}

	// Down migration now cleanly restores exact 0176 state while keeping pre-existing data intact.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0177 down: %v", err)
	}
	var relExists bool
	if err := superPool.QueryRow(ctx, `SELECT to_regclass('relationships') IS NOT NULL`).Scan(&relExists); err != nil || relExists {
		t.Fatalf("relationships must not exist after down: exists=%v err=%v", relExists, err)
	}
	var fnExists, trgExists bool
	if err := superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'enforce_relationships_no_overlap')`).Scan(&fnExists); err != nil || fnExists {
		t.Fatalf("function must not exist after down: exists=%v err=%v", fnExists, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'relationships_no_overlap')`).Scan(&trgExists); err != nil || trgExists {
		t.Fatalf("trigger must not exist after down: exists=%v err=%v", trgExists, err)
	}
	var orgColCount int
	if err := superPool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'public' AND column_name = 'owner_organization_id'
		  AND table_name IN ('vessels', 'insurance_policies')`).Scan(&orgColCount); err != nil || orgColCount != 0 {
		t.Fatalf("owner_organization_id columns must be dropped on down: count=%d err=%v", orgColCount, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id IN ($1, $2)`, vesselA, vesselB).Scan(&keptVessels); err != nil || keptVessels != 2 {
		t.Fatalf("pre-existing vessels altered after down: count=%d err=%v", keptVessels, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM insurance_policies WHERE id = $1`, policyA).Scan(&keptPolicies); err != nil || keptPolicies != 1 {
		t.Fatalf("pre-existing insurance policy altered after down: count=%d err=%v", keptPolicies, err)
	}

	// Re-apply 0177 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0177 up: %v", err)
	}
}
