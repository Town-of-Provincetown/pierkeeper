package db_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestMigration0187FiledReportAuthor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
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
	must(m.Migrate(187))
	const move = "UPDATE incident_reports SET filed_by_user_id = $1, filed_by_identity_id = $2"
	refused := func(err error) {
		t.Helper()
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.ConstraintName != "incident_reports_immutable" {
			t.Errorf("expected the filed report to stay locked, got %v", err)
		}
	}
	// A verified code alone does not move a report. The person must also confirm the merge.
	_, err = pool.Exec(ctx, `INSERT INTO identity_merge_challenges
		(primary_identity_id, secondary_identity_id, channel, destination, code_hash, challenge_token_hash, expires_at, verified_at)
		VALUES ($1, $2, 'email', 'second@x.test', 'code', 'token', now() + interval '5 minutes', now())`, identities[1], identities[0])
	must(err)
	for _, pair := range [][2]uuid.UUID{
		{users[1], identities[0]},
		{users[0], identities[1]},
		{users[1], identities[1]},
	} {
		_, err := pool.Exec(ctx, move, pair[0], pair[1])
		refused(err)
	}
	// Even a confirmed merge cannot change the name or leave the old town user on the report.
	tx, err := pool.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	_, err = tx.Exec(ctx, `UPDATE identity_merge_challenges SET executed_at = now()`)
	must(err)
	for _, change := range []struct {
		query string
		user  uuid.UUID
	}{
		{move, users[0]},
		{move + ", filed_by_name = 'Changed'", users[1]},
		{move + ", narrative = 'Changed'", users[1]},
	} {
		savepoint, err := tx.Begin(ctx)
		must(err)
		_, err = savepoint.Exec(ctx, change.query, change.user, identities[1])
		refused(err)
		must(savepoint.Rollback(ctx))
	}
	_, err = tx.Exec(ctx, move, users[1], identities[1])
	must(err)
	must(tx.Rollback(ctx))
	must(m.Migrate(186))
	_, err = pool.Exec(ctx, move, users[1], identities[1])
	must(err)
}
