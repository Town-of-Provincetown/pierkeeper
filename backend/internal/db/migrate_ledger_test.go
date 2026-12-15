package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// The migration ledger records each migration that ran. RunMigrations refuses to continue
// when a migration older than the database's version never ran: that is how 0097 and 0098
// were skipped on staging (October 27 to November 2, 2026), and any feature can break that way.
func TestMigrationLedger(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ledger := func() (n int, applied int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE how='applied') FROM schema_migration_ledger`).Scan(&n, &applied); err != nil {
			t.Fatal(err)
		}
		return n, applied
	}
	latest := int(latestMigration(t))

	// A new database: every migration runs, and each is recorded as applied.
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatal(err)
	}
	if n, applied := ledger(); n != countMigrations(t) || applied != n {
		t.Fatalf("ledger after a fresh run: %d rows, %d applied, want %d", n, applied, countMigrations(t))
	}
	var max int
	if err := pool.QueryRow(ctx, `SELECT max(version) FROM schema_migration_ledger`).Scan(&max); err != nil || max != latest {
		t.Fatalf("latest in ledger: %d %v", max, err)
	}

	// A second run changes nothing.
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatalf("second run: %v", err)
	}

	// A database from before the ledger (staging, production): the first run records the
	// migrations up to its version as the baseline.
	if _, err := pool.Exec(ctx, `DROP TABLE schema_migration_ledger`); err != nil {
		t.Fatal(err)
	}
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatalf("baseline run: %v", err)
	}
	if n, applied := ledger(); n != countMigrations(t) || applied != 0 {
		t.Fatalf("baseline ledger: %d rows, %d applied", n, applied)
	}

	// The skipped case: the database is at the latest version, but 0097 and 0098 never ran
	// (they arrived after a higher migration). The run stops and names them.
	if _, err := pool.Exec(ctx, `DELETE FROM schema_migration_ledger WHERE version IN (97, 98)`); err != nil {
		t.Fatal(err)
	}
	err = db.RunMigrations(superDSN)
	if err == nil {
		t.Fatal("a skipped migration must stop the run")
	}
	for _, want := range []string{"0097", "0098", "never ran", "renumber"} {
		if !strings.Contains(strings.ToLower(err.Error()), want) {
			t.Fatalf("the error must say %q: %v", want, err)
		}
	}
	// Nothing was recorded by the refused run.
	if n, _ := ledger(); n != countMigrations(t)-2 {
		t.Fatalf("a refused run changed the ledger: %d rows", n)
	}
}

// The refusals besides a skipped migration: a dirty database, a damaged ledger, and a role
// that may not create the ledger. Each stops the run with a message, before any change.
func TestMigrationLedgerRefusals(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(name, want string) {
		t.Helper()
		err := db.RunMigrations(superDSN)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want an error containing %q", name, err, want)
		}
	}

	exec(`UPDATE schema_migrations SET dirty = true`)
	refused("dirty", "dirty at version")
	exec(`UPDATE schema_migrations SET dirty = false`)

	// A ledger with the wrong shape: the baseline insert fails.
	exec(`DROP TABLE schema_migration_ledger; CREATE TABLE schema_migration_ledger (version text)`)
	refused("ledger without its columns", "baseline the migration ledger")
	// A ledger whose versions are not numbers: reading it fails.
	exec(`INSERT INTO schema_migration_ledger VALUES ('x')`)
	refused("ledger with a bad version", "converting")

	// A migration that fails stops the run, names its version, and is not recorded.
	exec(`DROP TABLE schema_migration_ledger`)
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatal(err)
	}
	m, closeM := depthMigrator(t, superDSN)
	if err := m.Migrate(100); err != nil {
		t.Fatal(err)
	}
	closeM()
	exec(`DELETE FROM schema_migration_ledger WHERE version > 100; CREATE TABLE compliance_program (id int)`)
	refused("a failing migration", "migrate up to 0101")
	var recorded int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migration_ledger WHERE version = 101`).Scan(&recorded); err != nil || recorded != 0 {
		t.Fatalf("the failed migration was recorded: %d %v", recorded, err)
	}
	exec(`DROP TABLE compliance_program; UPDATE schema_migrations SET dirty = false, version = 100`)

	// The app role may not create tables: the ledger cannot be made.
	exec(`DROP TABLE schema_migration_ledger`)
	if err := db.RunMigrations(testutil.AppDSN(t, superDSN)); err == nil {
		t.Fatal("the app role created the migration ledger")
	}
	if err := db.RunMigrations(superDSN); err != nil {
		t.Fatalf("the owner recovers: %v", err)
	}
}
