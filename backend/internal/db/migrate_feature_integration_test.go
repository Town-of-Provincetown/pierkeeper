package db_test

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

// latestMigration is the highest version among the embedded up migrations, so this test
// keeps checking "normal Up reaches the newest migration" as migrations are added.
func latestMigration(t *testing.T) uint {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var latest uint
	for _, e := range entries {
		var n uint
		if _, err := fmt.Sscanf(e.Name(), "%d_", &n); err == nil && strings.HasSuffix(e.Name(), ".up.sql") && n > latest {
			latest = n
		}
	}
	return latest
}

// countMigrations is the number of embedded up migrations.
func countMigrations(t *testing.T) int {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".up.sql") {
			n++
		}
	}
	return n
}

// Exercise the same Up path used by /migrate, with the complete feature tree.
func TestFeatureIntegrationMigrations(t *testing.T) {
	t.Parallel()
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade_from_0095=%v", upgrade), func(t *testing.T) {
			ctx := context.Background()
			dsn := testutil.RequirePostgis(t)
			m, closeM := depthMigrator(t, dsn)
			defer closeM()
			pool, err := pgxpool.New(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if upgrade {
				if err := m.Migrate(95); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `INSERT INTO identities(email,password_hash,profile_values)
					VALUES ('integration-preserve@example.test','existing-synthetic-hash','{"first_name":"Synthetic"}')`); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.RunMigrations(dsn); err != nil {
				t.Fatal(err)
			}
			if version, dirty, err := m.Version(); err != nil || dirty || version != latestMigration(t) {
				t.Fatalf("normal Up: version=%d dirty=%v error=%v", version, dirty, err)
			}
			// Check every feature's schema, so a skipped lower migration fails.
			for _, column := range [][2]string{
				{"vessel_messages", "email_requested"}, {"vessel_messages", "email_status"},
				{"identities", "failed_login_attempts"}, {"identities", "login_locked_until"},
				{"permit_applications", "public_waitlist_details"}, {"permit_applications", "rejected_mooring_offers"},
				{"vessel_photo_drafts", "committed_at"},
				{"compliance_program", "legal_entity"}, {"compliance_reminders_sent", "stage"},
			} {
				var exists bool
				if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns
					WHERE table_schema='public' AND table_name=$1 AND column_name=$2)`, column[0], column[1]).Scan(&exists); err != nil || !exists {
					t.Fatalf("missing %s.%s: %v", column[0], column[1], err)
				}
			}
			for _, table := range []string{"vessel_messages", "public_waitlist_settings", "vessel_photo_drafts"} {
				var forced bool
				if err := pool.QueryRow(ctx, `SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname=$1`, table).Scan(&forced); err != nil || !forced {
					t.Fatalf("forced tenant RLS for %s: %v", table, err)
				}
			}
			var enabled int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM public_waitlist_settings WHERE enabled`).Scan(&enabled); err != nil || enabled != 0 {
				t.Fatalf("publication enabled after Up: %d %v", enabled, err)
			}
			if upgrade {
				var preserved bool
				if err := pool.QueryRow(ctx, `SELECT i.password_hash='existing-synthetic-hash'
					AND i.profile_values->>'first_name'='Synthetic' AND i.failed_login_attempts=0
					FROM identities i JOIN identity_emails ie ON ie.identity_id = i.id
					WHERE ie.email='integration-preserve@example.test'`).Scan(&preserved); err != nil || !preserved {
					t.Fatalf("existing identity changed: %v", err)
				}
			}
			if err := db.RunMigrations(dsn); err != nil {
				t.Fatalf("second normal Up: %v", err)
			}
			// This test covers the integrated feature migrations 0096-0100: start at 0100, so
			// newer migrations do not change the steps below.
			if err := m.Migrate(100); err != nil {
				t.Fatalf("migrate to 100: %v", err)
			}
			// With no feature records to discard, every down step remains available.
			for _, want := range []uint{99, 98, 97, 96, 95} {
				if err := m.Steps(-1); err != nil {
					t.Fatal(err)
				}
				if version, dirty, err := m.Version(); err != nil || dirty || version != want {
					t.Fatalf("down: version=%d want=%d dirty=%v error=%v", version, want, dirty, err)
				}
			}
			for _, want := range []uint{96, 97, 98, 99, 100} {
				if err := m.Steps(1); err != nil {
					t.Fatal(err)
				}
				if version, dirty, err := m.Version(); err != nil || dirty || version != want {
					t.Fatalf("up: version=%d want=%d dirty=%v error=%v", version, want, dirty, err)
				}
			}
		})
	}
}

// Test a refusal in a rolled-back transaction, without dirtying or forcing a version.
func assertIntegrationRollbackGuard(t *testing.T, pool *pgxpool.Pool, file, message string) {
	t.Helper()
	ctx := context.Background()
	var before uint
	var dirty bool
	if err := pool.QueryRow(ctx, `SELECT version,dirty FROM schema_migrations`).Scan(&before, &dirty); err != nil || dirty {
		t.Fatalf("before guard: dirty=%v error=%v", dirty, err)
	}
	script, err := migrations.FS.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, string(script)); err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("expected rollback guard %q: %v", message, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var after uint
	if err := pool.QueryRow(ctx, `SELECT version,dirty FROM schema_migrations`).Scan(&after, &dirty); err != nil || dirty || after != before {
		t.Fatalf("guard changed migration state: before=%d after=%d dirty=%v error=%v", before, after, dirty, err)
	}
}
