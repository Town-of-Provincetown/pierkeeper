package db_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// dropPreinstalledExtensions removes extensions that a container image pre-installs in its
// initial database (for example fuzzystrmatch, postgis_topology, postgis_tiger_geocoder) so
// only migrations add extensions, matching CI's fresh database.
func dropPreinstalledExtensions(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	_, err = sqlDB.ExecContext(ctx, `DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT extname FROM pg_extension WHERE extname <> 'plpgsql' LOOP
    EXECUTE format('DROP EXTENSION IF EXISTS %I CASCADE', r.extname);
  END LOOP;
END $$;`)
	if err != nil {
		t.Fatalf("drop pre-installed extensions: %v", err)
	}
}

// TestSchemaFile builds a fresh database from the migrations and compares it with schema.sql.
// With UPDATE_SCHEMA=1 (`make schema`) it writes the file instead.
func TestSchemaFile(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	dropPreinstalledExtensions(t, ctx, dsn)
	if err := db.MigrateWithoutSchemaCheck(dsn); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	facts, err := db.SchemaFacts(ctx, sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	want := db.SchemaFile(facts)
	if os.Getenv("UPDATE_SCHEMA") == "1" {
		if err := os.WriteFile("schema.sql", []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote internal/db/schema.sql: %d facts", len(facts))
		return
	}
	got, err := os.ReadFile("schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatal("internal/db/schema.sql is not current: run `make schema` and commit it")
	}
	if !strings.Contains(want, "table identities column failed_login_attempts integer not null default 0") {
		t.Fatal("schema.sql does not show the identities columns")
	}
}

// A change made outside a migration stops RunMigrations and is named: a dropped column, an
// extra index, a removed policy. An extra extension is allowed.
func TestSchemaDriftStopsTheRun(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	dropPreinstalledExtensions(t, ctx, dsn)
	if err := db.RunMigrations(dsn); err != nil {
		t.Fatalf("a fresh database must match schema.sql: %v", err)
	}
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE EXTENSION IF NOT EXISTS fuzzystrmatch`)
	if err := db.RunMigrations(dsn); err != nil {
		t.Fatalf("an extra extension must be allowed: %v", err)
	}
	exec(`ALTER TABLE compliance_incidents DROP COLUMN follow_up; CREATE INDEX hand_made ON identities (phone); DROP POLICY tenant_isolation ON public_waitlist_settings`)
	err = db.RunMigrations(dsn)
	if err == nil {
		t.Fatal("a change outside a migration must stop the run")
	}
	for _, want := range []string{"differs from internal/db/schema.sql", "make schema",
		"Expected but missing in the database (2)", "table compliance_incidents column follow_up text not null default ''::text",
		"table public_waitlist_settings policy tenant_isolation", "In the database but not expected (1)", "index hand_made"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the error must say %q:\n%v", want, err)
		}
	}
}
