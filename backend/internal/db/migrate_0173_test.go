package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestMigration0173TrackerProjectStatus(t *testing.T) {
	// The first migrations create roles shared by every test database on the server.
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	move := func(version uint) {
		t.Helper()
		if err := m.Migrate(version); err != nil && err != migrate.ErrNoChange {
			t.Fatal(err)
		}
	}
	move(172)
	cases := map[string]string{
		"backlog": "backlog", "refinement": "backlog", "refinement_review": "backlog",
		"ready": "ready", "in_progress": "in_progress",
		"staging_review": "in_review", "ready_to_promote": "in_review",
		"done": "done", "will_not_do": "will_not_do", "duplicate": "duplicate",
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tracker_items(kind,title,status,reporter_name) VALUES ('feature','Original','ready','tester')"); err != nil {
		t.Fatal(err)
	}
	for old := range cases {
		if _, err := pool.Exec(ctx, `WITH item AS (INSERT INTO tracker_items(kind,title,status,reporter_name,duplicate_of_id)
   VALUES ('feature',$1,$1,'tester',CASE WHEN $1 = 'duplicate' THEN (SELECT id FROM tracker_items WHERE title='Original') END) RETURNING id)
   INSERT INTO tracker_item_transitions(item_id,status,priority) SELECT id,$1,'P2' FROM item`, old); err != nil {
			t.Fatal(err)
		}
	}
	check := func(old, want string) {
		t.Helper()
		var status, hist, prio string
		if err := pool.QueryRow(ctx, `SELECT i.status,h.status,h.priority FROM tracker_items i JOIN tracker_item_transitions h ON h.item_id=i.id WHERE i.title=$1`, old).Scan(&status, &hist, &prio); err != nil {
			t.Fatal(err)
		}
		if status != want || hist != want || prio != "P2" {
			t.Fatalf("%s: %s/%s %s", old, status, hist, prio)
		}
	}
	move(173)
	for old, want := range cases {
		check(old, want)
	}
	if _, err := pool.Exec(ctx, `UPDATE tracker_items SET status='refinement' WHERE title='Original'`); err == nil {
		t.Fatal("accepted removed status")
	}
	move(172)
	check("ready_to_promote", "staging_review")
	if _, err := pool.Exec(ctx, `UPDATE tracker_item_transitions SET status='in_review'`); err == nil {
		t.Fatal("down accepted in_review")
	}
	move(173)
	check("ready_to_promote", "in_review")
}
