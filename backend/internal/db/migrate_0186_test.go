package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0186MovesOnlyTheAccountOfAFiledReport verifies that the account that filed a report
// can move to another account, and that nothing else in a filed report can change.
func TestMigration0186MovesOnlyTheAccountOfAFiledReport(t *testing.T) {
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
	must(m.Migrate(186))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	identities, users := seedFiledReport(t, pool)

	const move = `UPDATE incident_reports SET filed_by_user_id = $1, filed_by_identity_id = $2`
	_, err = pool.Exec(ctx, move, users[1], identities[1])
	must(err)

	for _, change := range []string{
		`UPDATE incident_reports SET narrative = 'Changed'`,
		`UPDATE incident_reports SET filed_by_name = 'Ash Lee'`,
		`UPDATE incident_reports SET filed_at = filed_at + interval '1 second'`,
		`UPDATE incident_reports SET timeline_snapshot = '[{}]'`,
		`UPDATE incident_reports SET filed_by_user_id = NULL`,
		`UPDATE incident_reports SET filed_by_identity_id = NULL`,
	} {
		if _, err := pool.Exec(ctx, change); err == nil {
			t.Errorf("the database accepted: %s", change)
		}
	}
	// A move of the account cannot carry another change with it.
	if _, err := pool.Exec(ctx, move+`, title = 'Changed'`, users[0], identities[0]); err == nil {
		t.Error("the database changed the title together with the account")
	}

	must(m.Migrate(prevMigrationBefore(t, 186)))
	if _, err := pool.Exec(ctx, move, users[0], identities[0]); err == nil {
		t.Error("the down migration does not block a move of the account")
	}
}

func seedFiledReport(t *testing.T, pool *pgxpool.Pool) (identities, users [2]uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var tenant, incident uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0186', 'Town') RETURNING id`).Scan(&tenant))

	for i := range identities {
		must(pool.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ('Ash Lee', 'active') RETURNING id`).Scan(&identities[i]))
		must(pool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
			tenant, identities[i]).Scan(&users[i]))
	}
	must(pool.QueryRow(ctx, `INSERT INTO incidents (tenant_id, incident_number, title, status)
		VALUES ($1, 'INC-1', 'Loose float', 'filed') RETURNING id`, tenant).Scan(&incident))
	_, err := pool.Exec(ctx, `INSERT INTO incident_reports (tenant_id, incident_id, version_number, report_kind, title, incident_number,
		incident_type, status_at_filing, occurred_at, narrative, filed_by_user_id, filed_by_identity_id, filed_by_name)
		VALUES ($1, $2, 1, 'initial', 'Loose float', 'INC-1', 'other', 'filed', now(), 'The float broke loose.', $3, $4, 'A. Lee')`,
		tenant, incident, users[0], identities[0])
	must(err)

	return identities, users
}
