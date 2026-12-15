package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestComplianceMigration applies 0101: Pete becomes a super user, the program names Arel and
// Pete and Menantic Aviation LLC, the down refuses while a record exists, then round-trips.
func TestComplianceMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(100); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 100: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var arel, pete string
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status, is_platform_admin) VALUES ('arelenglish@gmail.com','active',true) RETURNING id::text`).Scan(&arel); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('Peter.Whinn@gmail.com','active') RETURNING id::text`).Scan(&pete); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(101); err != nil {
		t.Fatalf("0101 up: %v", err)
	}
	var super bool
	if err := pool.QueryRow(ctx, `SELECT is_platform_admin FROM identities WHERE id=$1`, pete).Scan(&super); err != nil || !super {
		t.Fatalf("Pete is not a super user: %v %v", super, err)
	}
	var entity, responsible, backup string
	if err := pool.QueryRow(ctx, `SELECT legal_entity, responsible_identity_id::text, backup_identity_id::text FROM compliance_program`).
		Scan(&entity, &responsible, &backup); err != nil {
		t.Fatal(err)
	}
	if entity != "Menantic Aviation LLC" || responsible != arel || backup != pete {
		t.Fatalf("program: %q %s %s", entity, responsible, backup)
	}
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action='platform.super_user.grant' AND detail->>'identityId'=$1`, pete).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("grant audit rows: %d %v", audits, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO compliance_reviews (reviewed_on, next_review_on) VALUES ('2026-11-02','2027-11-02')`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("0101 down must refuse while a compliance record exists")
	}
	if err := m.Force(101); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM compliance_reviews`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0101 down: %v", err)
	}
	var has bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('compliance_program') IS NOT NULL`).Scan(&has); err != nil || has {
		t.Fatal("down must drop the compliance tables")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0101 up again: %v", err)
	}
}

// TestComplianceRecordsMigration applies 0102: the five providers, Arel's Mac and the access
// record; the down removes them again.
func TestComplianceRecordsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(101); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 101: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `INSERT INTO identities (email, status, is_platform_admin) VALUES ('arelenglish@gmail.com','active',true)`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(102); err != nil {
		t.Fatalf("0102 up: %v", err)
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM compliance_providers`); n != 5 {
		t.Fatalf("providers: %d", n)
	}
	if n := count(`SELECT count(*) FROM compliance_providers WHERE terms_state='action_needed' AND name IN ('Railway','GitHub')`); n != 2 {
		t.Fatalf("Railway and GitHub need action: %d", n)
	}
	if n := count(`SELECT count(*) FROM compliance_devices d JOIN identities i ON i.id=d.owner_identity_id WHERE i.email='arelenglish@gmail.com' AND NOT d.firewall_on AND d.disk_encrypted`); n != 1 {
		t.Fatalf("Arel's Mac: %d", n)
	}
	if n := count(`SELECT count(*) FROM compliance_evidence WHERE requirement='17.04(2)' AND notes LIKE '%sethwebster%removed%'`); n != 1 {
		t.Fatalf("access record: %d", n)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0102 down: %v", err)
	}
	if n := count(`SELECT (SELECT count(*) FROM compliance_providers) + (SELECT count(*) FROM compliance_devices) + (SELECT count(*) FROM compliance_evidence)`); n != 0 {
		t.Fatalf("down left %d rows", n)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0102 up again: %v", err)
	}
}

// TestComplianceOffboardingSethMigration applies 0103: Seth's record, GitHub done, the rest open.
func TestComplianceOffboardingSethMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(103); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 103: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var github, app string
	var complete bool
	if err := pool.QueryRow(ctx, `SELECT steps->>'github', steps->>'app_account', completed_on IS NOT NULL FROM compliance_offboarding WHERE person_name='Seth Webster'`).Scan(&github, &app, &complete); err != nil {
		t.Fatal(err)
	}
	if github != "done" || app != "open" || complete {
		t.Fatalf("Seth's record: github=%s app=%s complete=%v", github, app, complete)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0103 down: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM compliance_offboarding`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("down left %d rows: %v", n, err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0103 up again: %v", err)
	}
}

// TestComplianceMonitoringMigration applies 0105 (the program's legal and contact fields, the
// monitoring findings, two evidence entries) and round-trips it.
func TestComplianceMonitoringMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(105); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 105: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM compliance_evidence WHERE requirement IN ('17.04(1)','17.04(3)') AND recorded_by_email='review of November 2, 2026'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("evidence entries: %d %v", n, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO compliance_monitoring_findings (key, kind, summary, found_on, event_on) VALUES ('k','many_locks','s','2026-11-02','2026-11-02')`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0105 down: %v", err)
	}
	var has bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('compliance_monitoring_findings') IS NOT NULL OR EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='compliance_program' AND column_name='counsel_contact')`).Scan(&has); err != nil || has {
		t.Fatal("down must remove the 0105 table and columns")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0105 up again: %v", err)
	}
}
