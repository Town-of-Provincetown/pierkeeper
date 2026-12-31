package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0184RecordMentions verifies the table of linked names, that one municipality never
// reads the names of another, and the down migration.
func TestMigration0184RecordMentions(t *testing.T) {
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
	must(m.Migrate(184))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	ids := map[string]string{}
	for _, slug := range []string{"t0184a", "t0184b"} {
		var id string
		must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1, $1) RETURNING id::text`, slug).Scan(&id))
		_, err := pool.Exec(ctx, `INSERT INTO record_mentions (tenant_id, name, subject_kind, subject_id) VALUES ($1, 'Sea Breeze', 'vessel', gen_random_uuid())`, id)
		must(err)
		ids[slug] = id
	}
	tx, err := pool.Begin(ctx)
	must(err)
	_, err = tx.Exec(ctx, `SET LOCAL ROLE harbor_app`)
	must(err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, ids["t0184a"])
	must(err)
	var n int
	must(tx.QueryRow(ctx, `SELECT count(*) FROM record_mentions`).Scan(&n))
	if n != 1 {
		t.Errorf("one municipality reads %d names, want 1", n)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_mentions (tenant_id, name, subject_kind, subject_id) VALUES ($1, 'x', 'vessel', gen_random_uuid())`, ids["t0184b"]); err == nil {
		t.Error("one municipality wrote a name of another")
	}
	must(tx.Rollback(ctx))

	must(m.Migrate(prevMigrationBefore(t, 184)))
	var there bool
	must(pool.QueryRow(ctx, `SELECT to_regclass('record_mentions') IS NOT NULL`).Scan(&there))
	if there {
		t.Error("the down migration left the table")
	}
	must(m.Migrate(184))
}
