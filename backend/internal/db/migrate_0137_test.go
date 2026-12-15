package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0137TypedEvidence checks up, down, re-up, constraints, forced RLS,
// non-destructive preservation of documents and insurance_policies, harbor_app CRUD,
// and cross-tenant RLS isolation for migration 0137.
func TestMigration0137TypedEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(136); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 136: %v", err)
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
	must(pool.QueryRow(ctx, `SELECT to_regclass('evidence_records') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("before 0137, evidence_records should not exist")
	}

	// Seed two tenants, identities, town users, existing document, and existing insurance_policy before 0137.
	var t1, t2, id1, id2, u1, u2, doc1, pol1 uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig137a', 'Mig137A') RETURNING id`).Scan(&t1))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mig137b', 'Mig137B') RETURNING id`).Scan(&t2))
	must(pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('a137@x.test', 'active') RETURNING id`).Scan(&id1))
	must(pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('b137@x.test', 'active') RETURNING id`).Scan(&id2))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'a137@x.test', 'admin') RETURNING id`, t1, id1).Scan(&u1))
	must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, 'b137@x.test', 'user') RETURNING id`, t2, id2).Scan(&u2))
	must(pool.QueryRow(ctx, `INSERT INTO documents (identity_id, storage_key, original_filename, content_type, size_bytes)
		VALUES ($1, 'documents/pre137/1', 'legacy.pdf', 'application/pdf', 128) RETURNING id`, id1).Scan(&doc1))
	must(pool.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number, document_id)
		VALUES ($1, 'Alice', 'Harbor Mutual', 'HM-137', $2) RETURNING id`, id1, doc1).Scan(&pol1))

	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0137: %v", err)
	}

	// Table, RLS, forced RLS, and policy checks.
	var rls, force bool
	must(pool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'evidence_records'`).Scan(&rls, &force))
	if !rls || !force {
		t.Fatalf("evidence_records: RLS enabled=%v forced=%v, want both", rls, force)
	}
	var hasPolicy bool
	must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename = 'evidence_records' AND policyname = 'tenant_isolation')`).Scan(&hasPolicy))
	if !hasPolicy {
		t.Fatal("evidence_records missing tenant_isolation policy")
	}

	// Existing documents and insurance_policies remain untouched.
	var docName, polNum string
	must(pool.QueryRow(ctx, `SELECT original_filename FROM documents WHERE id = $1`, doc1).Scan(&docName))
	must(pool.QueryRow(ctx, `SELECT policy_number FROM insurance_policies WHERE id = $1`, pol1).Scan(&polNum))
	if docName != "legacy.pdf" || polNum != "HM-137" {
		t.Fatalf("legacy rows altered: doc=%q pol=%q", docName, polNum)
	}

	// Valid combinations across all 4 evidence kinds and 5 subject kinds.
	subjectID := uuid.New()
	for _, tc := range []struct {
		evKind  string
		subKind string
	}{
		{"insurance", "vessel"},
		{"registration", "vessel"},
		{"residency", "person"},
		{"inspection_report", "mooring"},
		{"insurance", "permit"},
		{"residency", "application"},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id)
			VALUES ($1, $2, $3, $4, $5)`,
			t1, tc.evKind, tc.subKind, subjectID, doc1); err != nil {
			t.Fatalf("valid insert (%s, %s) failed: %v", tc.evKind, tc.subKind, err)
		}
	}

	// Policy-only source succeeds (no document_id needed when insurance_policy_id is set).
	var evPolID uuid.UUID
	must(pool.QueryRow(ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, insurance_policy_id, effective_on, expires_on, verification_state, checked_by_user_id, checked_by_identity_id, checked_at)
		VALUES ($1, 'insurance', 'vessel', $2, $3, '2026-01-01', '2026-01-01', 'checked', $4, $5, now())
		RETURNING id`,
		t1, subjectID, pol1, u1, id1).Scan(&evPolID))

	// Check constraints & composite FK enforcement.
	badStmts := map[string]struct {
		sql  string
		args []any
	}{
		"inverted date range": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, effective_on, expires_on) VALUES ($1, 'residency', 'person', $2, $3, '2026-06-02', '2026-06-01')`,
			[]any{t1, subjectID, doc1},
		},
		"invalid evidence_kind": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id) VALUES ($1, 'passport', 'person', $2, $3)`,
			[]any{t1, subjectID, doc1},
		},
		"invalid subject_kind": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id) VALUES ($1, 'residency', 'harbor', $2, $3)`,
			[]any{t1, subjectID, doc1},
		},
		"missing both sources": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id) VALUES ($1, 'residency', 'person', $2)`,
			[]any{t1, subjectID},
		},
		"invalid verification_state": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, verification_state) VALUES ($1, 'residency', 'person', $2, $3, 'approved')`,
			[]any{t1, subjectID, doc1},
		},
		"unverified with checked_at": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, verification_state, checked_at) VALUES ($1, 'residency', 'person', $2, $3, 'unverified', now())`,
			[]any{t1, subjectID, doc1},
		},
		"unverified with checked_by_identity_id": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, verification_state, checked_by_identity_id) VALUES ($1, 'residency', 'person', $2, $3, 'unverified', $4)`,
			[]any{t1, subjectID, doc1, id1},
		},
		"checked without checked_at": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, verification_state) VALUES ($1, 'residency', 'person', $2, $3, 'checked')`,
			[]any{t1, subjectID, doc1},
		},
		"superseded_at without superseded_by_id": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, superseded_at) VALUES ($1, 'residency', 'person', $2, $3, now())`,
			[]any{t1, subjectID, doc1},
		},
		"superseded_by_id without superseded_at": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, superseded_by_id) VALUES ($1, 'residency', 'person', $2, $3, $4)`,
			[]any{t1, subjectID, doc1, evPolID},
		},
		"self supersession": {
			`UPDATE evidence_records SET superseded_at = now(), superseded_by_id = id WHERE id = $1`,
			[]any{evPolID},
		},
		"cross-tenant checked_by_user_id": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, verification_state, checked_by_user_id, checked_at) VALUES ($1, 'residency', 'person', $2, $3, 'checked', $4, now())`,
			[]any{t1, subjectID, doc1, u2},
		},
		"cross-tenant submitted_by_user_id": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, submitted_by_user_id) VALUES ($1, 'residency', 'person', $2, $3, $4)`,
			[]any{t1, subjectID, doc1, u2},
		},
		"cross-tenant superseded_by_id": {
			`INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, superseded_at, superseded_by_id) VALUES ($1, 'residency', 'person', $2, $3, now(), $4)`,
			[]any{t2, subjectID, doc1, evPolID},
		},
		"ON DELETE RESTRICT document": {
			`DELETE FROM documents WHERE id = $1`,
			[]any{doc1},
		},
		"ON DELETE RESTRICT insurance_policy": {
			`DELETE FROM insurance_policies WHERE id = $1`,
			[]any{pol1},
		},
	}
	for name, tc := range badStmts {
		if _, err := pool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected constraint/FK rejection for %s", name)
		}
	}

	// harbor_app CRUD + RLS isolation.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()

	tx1, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx1.Rollback(ctx) }()
	_, err = tx1.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t1.String())
	must(err)

	var appEv1, appEv2 uuid.UUID
	must(tx1.QueryRow(ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, issuer, submitted_by_user_id, submitted_by_identity_id)
		VALUES ($1, 'registration', 'vessel', $2, $3, 'USCG', $4, $5)
		RETURNING id`, t1, subjectID, doc1, u1, id1).Scan(&appEv1))
	must(tx1.QueryRow(ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, issuer, verification_state, checked_by_user_id, checked_by_identity_id, checked_at)
		VALUES ($1, 'registration', 'vessel', $2, $3, 'USCG', 'checked', $4, $5, now())
		RETURNING id`, t1, subjectID, doc1, u1, id1).Scan(&appEv2))
	_, err = tx1.Exec(ctx, `UPDATE evidence_records SET superseded_at = now(), superseded_by_id = $1 WHERE id = $2`, appEv2, appEv1)
	must(err)
	// Cannot delete appEv2 while appEv1 references it via superseded_by_id (ON DELETE RESTRICT).
	if _, err := tx1.Exec(ctx, `DELETE FROM evidence_records WHERE id = $1`, appEv2); err == nil {
		t.Fatal("expected ON DELETE RESTRICT when deleting replacement evidence row")
	}
	must(tx1.Rollback(ctx))

	// Re-run clean CRUD commit on t1.
	tx1b, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx1b.Rollback(ctx) }()
	_, err = tx1b.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t1.String())
	must(err)
	must(tx1b.QueryRow(ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, issuer)
		VALUES ($1, 'residency', 'person', $2, $3, 'Town Clerk') RETURNING id`, t1, u1, doc1).Scan(&appEv1))
	_, err = tx1b.Exec(ctx, `UPDATE evidence_records SET notes = 'verified address' WHERE id = $1`, appEv1)
	must(err)
	_, err = tx1b.Exec(ctx, `DELETE FROM evidence_records WHERE id = $1`, appEv1)
	must(err)
	must(tx1b.Commit(ctx))

	// Under t2, harbor_app sees 0 rows from t1 and cannot insert into t1.
	tx2, err := appPool.Begin(ctx)
	must(err)
	defer func() { _ = tx2.Rollback(ctx) }()
	_, err = tx2.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, t2.String())
	must(err)
	var countT2 int
	must(tx2.QueryRow(ctx, `SELECT count(*) FROM evidence_records`).Scan(&countT2))
	if countT2 != 0 {
		t.Fatalf("RLS leak: tenant t2 saw %d rows in evidence_records", countT2)
	}
	if _, err := tx2.Exec(ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id)
		VALUES ($1, 'residency', 'person', $2, $3)`, t1, u1, doc1); err == nil {
		t.Fatal("RLS allowed cross-tenant insert into evidence_records")
	}
	_ = tx2.Rollback(ctx)

	// Down rollback drops evidence_records cleanly while preserving documents and insurance_policies.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0137: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('evidence_records') IS NOT NULL`).Scan(&exists))
	if exists {
		t.Fatal("after 0137 down, evidence_records still exists")
	}
	must(pool.QueryRow(ctx, `SELECT original_filename FROM documents WHERE id = $1`, doc1).Scan(&docName))
	must(pool.QueryRow(ctx, `SELECT policy_number FROM insurance_policies WHERE id = $1`, pol1).Scan(&polNum))
	if docName != "legacy.pdf" || polNum != "HM-137" {
		t.Fatalf("after 0137 down, legacy rows altered: doc=%q pol=%q", docName, polNum)
	}

	// Re-up restores evidence_records cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0137: %v", err)
	}
	must(pool.QueryRow(ctx, `SELECT to_regclass('evidence_records') IS NOT NULL`).Scan(&exists))
	if !exists {
		t.Fatal("after re-applying 0137, evidence_records is missing")
	}
}
