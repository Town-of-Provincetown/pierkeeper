package db

import (
	"context"
	"database/sql"
	"fmt"
)

// CheckRollback is a read-only Railway pre-deploy gate. Never run migrations,
// seed data or rotate credentials when restoring an older application.
func CheckRollback(ctx context.Context, url string) error {
	versions, err := migrationVersions()
	if err != nil {
		return err
	}
	if len(versions) == 0 {
		return fmt.Errorf("no embedded migrations")
	}
	pool, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer pool.Close()
	var version uint
	var dirty bool
	var count int
	err = pool.QueryRowContext(ctx, "SELECT version, dirty, (SELECT count(*) FROM schema_migration_ledger) FROM schema_migrations").Scan(&version, &dirty, &count)
	if err != nil {
		return err
	}
	if dirty || version != versions[len(versions)-1] || count != len(versions) {
		return fmt.Errorf("rollback blocked: incompatible migration state at %d", version)
	}
	if err := refuseSkipped(pool, versions, version); err != nil {
		return err
	}
	return checkSchema(ctx, pool)
}
