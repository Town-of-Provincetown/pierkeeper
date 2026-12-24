package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0180IncidentStatus verifies that only a filed report makes an incident Filed,
// that filed reports stay immutable, and that the down migration allows the old statuses again.
func TestMigration0180IncidentStatus(t *testing.T) {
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
	must(m.Migrate(prevMigrationBefore(t, 180)))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	var tid uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0180', 'Town 0180') RETURNING id`).Scan(&tid))
	want := map[string]string{}
	for _, status := range []string{"draft", "open", "filed", "closed"} {
		for _, reported := range []bool{false, true} {
			number := status
			want[number] = "draft"
			if reported {
				number += "-reported"
				want[number] = "filed"
			}
			var id uuid.UUID
			must(pool.QueryRow(ctx, `INSERT INTO incidents (tenant_id, incident_number, title, status)
				VALUES ($1, $2, 'Loose float', $3) RETURNING id`, tid, number, status).Scan(&id))
			if reported {
				_, err := pool.Exec(ctx, `INSERT INTO incident_reports (tenant_id, incident_id, version_number, report_kind,
					title, incident_number, incident_type, status_at_filing, occurred_at, narrative)
					VALUES ($1, $2, 1, 'initial', 'Loose float', $3, 'other', $4, now(), 'Text')`, tid, id, number, status)
				must(err)
			}
		}
	}

	must(m.Migrate(180))
	for number, status := range want {
		var got string
		must(pool.QueryRow(ctx, `SELECT status FROM incidents WHERE incident_number = $1`, number).Scan(&got))
		if got != status {
			t.Fatalf("%s: status %q, want %q", number, got, status)
		}
	}
	var otherReports int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM incident_reports WHERE status_at_filing <> 'filed'`).Scan(&otherReports))
	if otherReports != 0 {
		t.Fatalf("%d reports do not have the status filed", otherReports)
	}
	_, err = pool.Exec(ctx, `UPDATE incidents SET status = 'open'`)
	assertPgCode(t, err, "23514")
	_, err = pool.Exec(ctx, `UPDATE incident_reports SET title = 'Changed'`)
	assertPgCode(t, err, "23514")

	must(m.Migrate(prevMigrationBefore(t, 180)))
	_, err = pool.Exec(ctx, `UPDATE incidents SET status = 'open'`)
	must(err)
	must(m.Migrate(180))
}
