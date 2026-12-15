package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib" // register "pgx" database/sql driver

	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// The migration tool stores only the highest version it applied, not which versions ran. A
// migration numbered below the database's version is then skipped without a word: on staging,
// 0099 arrived before 0097 and 0098, and sign-in failed for six days (October 27 to November 2,
// 2026). So RunMigrations keeps a ledger of every version that ran, and refuses to continue
// when an older migration never ran. The deploy then fails and names it, instead of a feature
// breaking later.
const ledgerDDL = `CREATE TABLE IF NOT EXISTS schema_migration_ledger (
  version    bigint PRIMARY KEY,
  how        text NOT NULL CHECK (how IN ('applied', 'baseline')), -- baseline: recorded at the ledger's start
  applied_at timestamptz NOT NULL DEFAULT now()
)`

// RunMigrations applies all up migrations using the given (superuser/owner) DSN, one at a
// time, and records each in schema_migration_ledger. Then it compares the database with
// internal/db/schema.sql and fails on a difference (schema.go).
func RunMigrations(databaseURL string) error {
	return runMigrations(databaseURL, true)
}

// MigrateWithoutSchemaCheck is RunMigrations without the comparison with schema.sql. Only
// `make schema` uses it, to write that file from a fresh database.
func MigrateWithoutSchemaCheck(databaseURL string) error {
	return runMigrations(databaseURL, false)
}

func runMigrations(databaseURL string, checkFile bool) error {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("migration source: %w", err)
	}
	sqlDB, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer sqlDB.Close()

	driver, err := postgres.WithInstance(sqlDB, &postgres.Config{})
	if err != nil {
		return fmt.Errorf("migrate driver: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		return fmt.Errorf("migrate init: %w", err)
	}
	versions, err := migrationVersions()
	if err != nil {
		return err
	}
	if _, err := sqlDB.Exec(ledgerDDL); err != nil {
		return fmt.Errorf("migration ledger: %w", err)
	}

	current, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		current = 0
	} else if err != nil {
		return fmt.Errorf("migrate version: %w", err)
	}
	if dirty {
		return fmt.Errorf("migrate: the database is dirty at version %d; fix the failed migration first", current)
	}
	if err := baseline(sqlDB, versions, current); err != nil {
		return err
	}
	if err := refuseSkipped(sqlDB, versions, current); err != nil {
		return err
	}

	for _, v := range versions {
		if v <= current {
			continue
		}
		if err := m.Migrate(v); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("migrate up to %04d: %w", v, err)
		}
		if _, err := sqlDB.Exec(`INSERT INTO schema_migration_ledger (version, how) VALUES ($1, 'applied') ON CONFLICT (version) DO NOTHING`, v); err != nil {
			return fmt.Errorf("record migration %04d: %w", v, err)
		}
	}
	if checkFile {
		return checkSchema(context.Background(), sqlDB)
	}
	return nil
}

// baseline: a database from before the ledger records the migrations up to its version once.
func baseline(sqlDB *sql.DB, versions []uint, current uint) error {
	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM schema_migration_ledger`).Scan(&n); err != nil {
		return fmt.Errorf("read the migration ledger: %w", err)
	}
	if n > 0 || current == 0 {
		return nil
	}
	for _, v := range versions {
		if v > current {
			break
		}
		if _, err := sqlDB.Exec(`INSERT INTO schema_migration_ledger (version, how) VALUES ($1, 'baseline') ON CONFLICT (version) DO NOTHING`, v); err != nil {
			return fmt.Errorf("baseline the migration ledger: %w", err)
		}
	}
	return nil
}

// refuseSkipped fails when a migration at or below the database's version never ran.
func refuseSkipped(sqlDB *sql.DB, versions []uint, current uint) error {
	rows, err := sqlDB.Query(`SELECT version FROM schema_migration_ledger`)
	if err != nil {
		return fmt.Errorf("read the migration ledger: %w", err)
	}
	defer rows.Close()
	ran := map[uint]bool{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			return err
		}
		ran[uint(v)] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var skipped []string
	for _, v := range versions {
		if v <= current && !ran[v] {
			skipped = append(skipped, fmt.Sprintf("%04d", v))
		}
	}
	if len(skipped) == 0 {
		return nil
	}
	return fmt.Errorf("migration(s) %s never ran, but the database is already at %04d: a higher migration was deployed first. "+
		"Nothing was changed. Renumber the new migration(s) above %04d, or apply them with a repair migration "+
		"(see docs/architecture/deployment.md)", strings.Join(skipped, ", "), current, current)
}

// migrationVersions lists the versions of the embedded up migrations, in order.
func migrationVersions() ([]uint, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("migration source: %w", err)
	}
	var out []uint
	for _, e := range entries {
		var v uint
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		if _, err := fmt.Sscanf(e.Name(), "%d_", &v); err != nil {
			return nil, fmt.Errorf("migration %s has no version: %w", e.Name(), os.ErrInvalid)
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}
