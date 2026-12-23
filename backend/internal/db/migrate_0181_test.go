package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0181OneRowPerEntry verifies that the rows of one entry become one row that points
// to the current version, that 'other' becomes 'observation', and that the down migration works.
func TestMigration0181OneRowPerEntry(t *testing.T) {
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
	must(m.Migrate(prevMigrationBefore(t, 181)))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		must(err)
	}

	var tid uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0181', 'Town 0181') RETURNING id`).Scan(&tid))
	orig, corr, vessel := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO log_entries (id, tenant_id, entry_type, note) VALUES ($1, $2, 'other', 'Old note')`, orig, tid)
	exec(`INSERT INTO log_entries (id, tenant_id, entry_type, note, corrects_entry_id) VALUES ($1, $2, 'patrol', 'New note', $3)`, corr, tid, orig)
	exec(`UPDATE log_entries SET superseded_at = now(), superseded_by_id = $1 WHERE id = $2`, corr, orig)
	exec(`INSERT INTO log_entry_subjects (tenant_id, log_entry_id, subject_kind, subject_id) VALUES ($1, $2, 'vessel', $3)`, tid, corr, vessel)
	for _, row := range []struct {
		kind  string
		entry uuid.UUID
	}{{"log_entry.created", orig}, {"log_entry.updated", orig}, {"log_entry.corrected", corr}} {
		exec(`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, summary, detail)
			VALUES ($1, $2, 'harbor', 'major', 'staff', $2, jsonb_build_object('entryId', $3::text))`, tid, row.kind, row.entry.String())
	}
	exec(`INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, summary)
		VALUES ($1, 'incident.created', 'harbor', 'major', 'staff', 'Incident')`, tid)

	must(m.Migrate(181))
	var incidentCategory string
	must(pool.QueryRow(ctx, `SELECT category FROM activity_feed WHERE kind = 'incident.created'`).Scan(&incidentCategory))
	if incidentCategory != "incidents" {
		t.Fatalf("incident category %q", incidentCategory)
	}
	var rows, tags int
	var entry uuid.UUID
	var summary, origType string
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed`).Scan(&rows))
	if rows != 2 {
		t.Fatalf("feed rows: %d, want one for the entry and one for the incident", rows)
	}
	must(pool.QueryRow(ctx, `SELECT log_entry_id, summary FROM activity_feed WHERE kind = 'log_entry.created'`).Scan(&entry, &summary))
	if entry != corr || summary != "log_entry.created" {
		t.Fatalf("the first row must point to the current version: %s %q", entry, summary)
	}
	must(pool.QueryRow(ctx, `SELECT count(*) FROM activity_subject_tags WHERE subject_id = $1`, vessel).Scan(&tags))
	must(pool.QueryRow(ctx, `SELECT entry_type FROM log_entries WHERE id = $1`, orig).Scan(&origType))
	if tags != 1 || origType != "observation" {
		t.Fatalf("tags %d, type %q", tags, origType)
	}
	_, err = pool.Exec(ctx, `UPDATE log_entries SET entry_type = 'other'`)
	assertPgCode(t, err, "23514")
	exec(`UPDATE log_entries SET entry_type = 'customer' WHERE id = $1`, corr)

	must(m.Migrate(prevMigrationBefore(t, 181)))
	exec(`UPDATE log_entries SET entry_type = 'other'`)
	must(m.Migrate(181))
}
