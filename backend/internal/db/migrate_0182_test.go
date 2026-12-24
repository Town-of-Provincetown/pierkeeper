package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0182RemovesReportFields verifies that the four fields leave the incident tables,
// that a filed report with text in them can still be shared, that Compliance keeps its own
// fields, and that the down migration brings the columns back empty.
func TestMigration0182RemovesReportFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(m.Migrate(prevMigrationBefore(t, 182)))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	var from, to, incident, report, share uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0182a', 'Town A') RETURNING id`).Scan(&from))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0182b', 'Town B') RETURNING id`).Scan(&to))
	must(pool.QueryRow(ctx, `INSERT INTO incidents (tenant_id, incident_number, title, status, findings, actions_taken, outcome, follow_up)
		VALUES ($1, 'INC-1', 'Loose float', 'filed', 'a', 'b', 'c', 'd') RETURNING id`, from).Scan(&incident))
	must(pool.QueryRow(ctx, `INSERT INTO incident_reports (tenant_id, incident_id, version_number, report_kind, title, incident_number,
		incident_type, status_at_filing, occurred_at, narrative, findings, actions_taken, outcome, follow_up)
		VALUES ($1, $2, 1, 'initial', 'Loose float', 'INC-1', 'other', 'filed', now(), 'The float broke loose.', 'a', 'b', 'c', 'd')
		RETURNING id`, from, incident).Scan(&report))
	must(pool.QueryRow(ctx, `INSERT INTO incident_report_shares (tenant_id, incident_id, report_id, recipient_tenant_id)
		VALUES ($1, $2, $3, $4) RETURNING id`, from, incident, report, to).Scan(&share))

	columns := func() (n int) {
		t.Helper()
		must(pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public'
			AND table_name IN ('incidents', 'incident_reports')
			AND column_name IN ('findings', 'actions_taken', 'outcome', 'follow_up')`).Scan(&n))
		return n
	}
	// The role of the app reads the report, not the owner of the function.
	shared := func() (narrative string) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		must(err)
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, `SET LOCAL ROLE harbor_app`)
		must(err)
		must(tx.QueryRow(ctx, `SELECT narrative FROM get_shared_incident_report_for_recipient($1, $2)`, to, share).Scan(&narrative))
		return narrative
	}

	must(m.Migrate(182))
	if n := columns(); n != 0 {
		t.Fatalf("%d of the removed columns are still there", n)
	}
	if got := shared(); got != "The float broke loose." {
		t.Fatalf("shared narrative %q", got)
	}
	var compliance bool
	must(pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'compliance_incidents' AND column_name = 'follow_up')`).Scan(&compliance))
	if !compliance {
		t.Fatal("the migration changed the compliance incidents")
	}
	var public bool
	must(pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc p, aclexplode(p.proacl) a
		WHERE p.proname = 'get_shared_incident_report_for_recipient' AND a.grantee = 0)`).Scan(&public))
	if public {
		t.Fatal("every database role can read shared reports")
	}

	must(m.Migrate(prevMigrationBefore(t, 182)))
	if n := columns(); n != 8 {
		t.Fatalf("the down migration made %d columns, want 8", n)
	}
	if got := shared(); got != "The float broke loose." {
		t.Fatalf("shared narrative after down %q", got)
	}
	must(m.Migrate(182))
}
