// Package testutil provides integration-test database setup.
//
// Two servers, selected at runtime:
//   - If HARBOR_TEST_DATABASE_URL is set, tests run against that external
//     PostgreSQL+PostGIS server. Use this when Docker is unavailable.
//   - Otherwise, one ephemeral testcontainers PostGIS container is started for each test
//     process (hermetic; the default for CI). Requires a running Docker daemon.
//
// On either server, each call creates a fresh, uniquely-named database (dropped on cleanup),
// so packages can run with `go test ./...` without colliding.
//
// Two kinds of database:
//   - MigratedPostgis: every migration applied. This is the one a test normally wants. The
//     migrations run once into a template database; each test gets a copy of it, which takes
//     a fraction of a second instead of the several seconds the migrations take.
//   - RequirePostgis: no migration applied; only the postgis extension is there. Only a test
//     of the migrations themselves needs it.
//
// Both return a superuser/owner DSN.
package testutil

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// The feed never fails an action: a feed row that cannot be written is logged and dropped
// (feed.Guard). In tests a dropped row is a defect, so every test that uses a database fails
// when a row was dropped while it ran. A test that drops a row on purpose replaces the hook
// with feed.OnDrop for that step and puts this one back.
var (
	dropMu sync.Mutex
	drops  []string
)

func init() {
	feed.OnDrop(RecordFeedDrop)
}

// RecordFeedDrop is the test hook for a dropped feed row (see feed.OnDrop).
func RecordFeedDrop(kind string, err error) {
	dropMu.Lock()
	defer dropMu.Unlock()
	drops = append(drops, fmt.Sprintf("%s: %v", kind, err))
}

// failOnFeedDrops fails t when a feed row was dropped after the test started. With parallel
// tests, a drop can also fail a test that ran at the same time; the message names the row.
func failOnFeedDrops(t *testing.T) {
	dropMu.Lock()
	start := len(drops)
	dropMu.Unlock()
	t.Cleanup(func() {
		dropMu.Lock()
		defer dropMu.Unlock()
		for _, d := range drops[start:] {
			t.Errorf("a feed row was dropped: %s", d)
		}
	})
}

// RequirePostgis returns a superuser DSN to a PostgreSQL+PostGIS database with no migration
// applied. Use it only to test the migrations themselves. Every other test uses
// MigratedPostgis.
//
// The database already has the postgis extension, as the first database of the container
// image always had. CREATE EXTENSION postgis is the slowest statement of the migrations, and
// a migration test does not need to run it again: migration 0001 finds the extension and
// continues. The migrated template (MigratedPostgis) and TestSchemaFile still run every
// migration on a database without extensions.
func RequirePostgis(t *testing.T) string {
	t.Helper()
	failOnFeedDrops(t)
	return freshDB(t, server(t), baseTemplate)
}

// MigratedPostgis returns a superuser DSN to a database with every migration applied
// (db.RunMigrations, with its comparison against schema.sql). The database is the test's own:
// it is a copy of a template that is migrated once.
func MigratedPostgis(t *testing.T) string {
	t.Helper()
	failOnFeedDrops(t)
	return freshDB(t, server(t), migratedTemplate)
}

// ── The server ─────────────────────────────────────────────────────────────

var (
	serverOnce sync.Once
	serverDSN  string
	serverErr  error
)

// server returns the admin DSN of the PostGIS server: the external one, or this process's
// container.
func server(t *testing.T) string {
	t.Helper()
	if base := os.Getenv("HARBOR_TEST_DATABASE_URL"); base != "" {
		return base
	}
	serverOnce.Do(func() { serverDSN, serverErr = startContainer() })
	if serverErr != nil {
		t.Fatalf("start container (is Docker running? set HARBOR_TEST_DATABASE_URL to use an external DB): %v", serverErr)
	}
	return serverDSN
}

// startContainer starts the one PostGIS container of this test process. Nothing stops it
// here: the testcontainers reaper (Ryuk) removes it when the process ends. The module runs
// the server with fsync off, which is correct for data that nobody keeps.
func startContainer() (string, error) {
	ctx := context.Background()
	// Several test processes start at the same moment, and each one asks for the reaper
	// container. The one that loses that race gets an error from testcontainers ("wait for
	// reaper … unexpected container status"). A second attempt finds the reaper running.
	var c *tcpostgres.PostgresContainer
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		// Multi-arch PostGIS (native arm64 + amd64); official postgis/postgis is
		// amd64-only and segfaults under QEMU on Apple Silicon.
		c, err = tcpostgres.Run(ctx, "imresamu/postgis:16-3.4",
			tcpostgres.WithDatabase("harbor"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).WithStartupTimeout(90*time.Second)),
		)
		if err == nil {
			break
		}
		if c != nil {
			_ = c.Terminate(ctx)
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}
	if err != nil {
		return "", err
	}
	return c.ConnectionString(ctx, "sslmode=disable")
}

// ── One database for each test ─────────────────────────────────────────────

// freshDB creates the test's own database on the server, as a copy of the template, and
// drops it on cleanup.
func freshDB(t *testing.T, baseDSN string, tmpl templateSpec) string {
	t.Helper()
	ctx := context.Background()
	dbName := uniqueDBName(t)

	admin, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		t.Fatalf("connect test server: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName)); err != nil {
		t.Fatalf("drop pre-existing test db: %v", err)
	}
	if err := copyTemplate(ctx, admin, baseDSN, tmpl, dbName); err != nil {
		t.Fatalf("create test db from the template %q: %v", tmpl.what, err)
	}

	t.Cleanup(func() {
		a, err := pgx.Connect(context.Background(), baseDSN)
		if err != nil {
			return
		}
		defer a.Close(context.Background())
		_, _ = a.Exec(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", dbName))
	})

	dsn, err := dsnFor(baseDSN, dbName)
	if err != nil {
		t.Fatalf("parse base dsn: %v", err)
	}
	return dsn
}

// uniqueDBName derives a Postgres-safe, per-test, per-process database name.
func uniqueDBName(t *testing.T) string {
	repl := strings.NewReplacer("/", "_", " ", "_", "-", "_", ".", "_")
	name := strings.ToLower(repl.Replace(t.Name()))
	if len(name) > 40 {
		name = name[:40]
	}
	return fmt.Sprintf("harbor_test_%s_%d", name, os.Getpid())
}

func dsnFor(baseDSN, dbName string) (string, error) {
	u, err := url.Parse(baseDSN)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

// ── The templates ──────────────────────────────────────────────────────────

// A templateSpec is a database that is built once on the server and copied for each test.
type templateSpec struct {
	what  string                 // for a failure message
	name  func() (string, error) // the name of the database on the server
	build func(dsn string) error // fills a new, empty database
}

// migratedTemplate has every migration applied. Its name holds a hash of the migrations, so
// a changed migration gets a new template.
var migratedTemplate = templateSpec{
	what: "every migration applied",
	name: migrationsDBName,
	build: func(dsn string) error {
		if err := db.RunMigrations(dsn); err != nil {
			return fmt.Errorf("migrations: %w", err)
		}
		return nil
	},
}

// baseTemplate has the postgis extension and nothing else (see RequirePostgis).
var baseTemplate = templateSpec{
	what: "postgis only",
	name: func() (string, error) { return "harbor_base_postgis", nil },
	build: func(dsn string) error {
		ctx := context.Background()
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return err
		}
		defer c.Close(ctx)
		_, err = c.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS postgis")
		return err
	},
}

// migratedPrefix starts the name of every migrated template.
const migratedPrefix = "harbor_tmpl_"

// templateLock is the advisory lock that makes one process at a time build a template.
// `go test ./...` runs several packages at once against one external server.
const templateLock = 4827115002

var (
	templateMu sync.Mutex
	templates  = map[string]bool{} // the templates this process knows to be on the server
)

// template returns the name of the template database, and builds it when the server does not
// have it. With rebuild, it does not trust what this process remembers.
func template(baseDSN string, spec templateSpec, rebuild bool) (string, error) {
	templateMu.Lock()
	defer templateMu.Unlock()
	name, err := spec.name()
	if err != nil {
		return "", err
	}
	if templates[name] && !rebuild {
		return name, nil
	}

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		return "", fmt.Errorf("connect test server: %w", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(templateLock)); err != nil {
		return "", err
	}
	defer admin.Exec(ctx, "SELECT pg_advisory_unlock($1)", int64(templateLock)) //nolint:errcheck

	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		if err := buildTemplate(ctx, admin, baseDSN, name, spec.build); err != nil {
			return "", err
		}
		dropOldDatabases(ctx, admin, name)
	}
	templates[name] = true
	return name, nil
}

// migrationsDBName hashes the name and the text of each migration.
func migrationsDBName() (string, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	h := sha256.New()
	for _, e := range entries {
		body, err := fs.ReadFile(migrations.FS, e.Name())
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", e.Name(), len(body))
		h.Write(body)
	}
	return fmt.Sprintf("%s%x", migratedPrefix, h.Sum(nil)[:8]), nil
}

// buildTemplate fills a new database under a temporary name, then gives it its name. A build
// that stops halfway thus never leaves a template that looks complete.
func buildTemplate(ctx context.Context, admin *pgx.Conn, baseDSN, name string, fill func(dsn string) error) error {
	build := name + "_build"
	if _, err := admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", build)); err != nil {
		return err
	}
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", build)); err != nil {
		return err
	}
	dsn, err := dsnFor(baseDSN, build)
	if err != nil {
		return err
	}
	if err := fill(dsn); err != nil {
		return err
	}
	// db.RunMigrations leaves a connection open for some time after it returns, and PostgreSQL
	// refuses the rename while a connection is open (it waits 5 seconds, then fails). The build
	// is complete, so end those connections first.
	rename := fmt.Sprintf("ALTER DATABASE %s RENAME TO %s", build, name)
	for attempt := 0; ; attempt++ {
		if _, err := admin.Exec(ctx,
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", build); err != nil {
			return err
		}
		_, err = admin.Exec(ctx, rename)
		if err == nil || !isPgError(err, "55006") || attempt == 5 {
			return err
		}
	}
}

// dropOldDatabases removes what earlier runs left on an external server, so that it does not
// fill the disk: the templates of other sets of migrations, and the test databases of a run
// that was killed before its cleanup. It removes only a database that is more than one day
// old: another checkout may be running its tests against a newer one now. A failure here is
// not a failure of the test.
func dropOldDatabases(ctx context.Context, admin *pgx.Conn, keep string) {
	rows, err := admin.Query(ctx, `
		SELECT datname FROM pg_database
		WHERE (datname LIKE 'harbor\_tmpl\_%' OR datname LIKE 'harbor\_test\_%') AND datname <> $1
		  AND (pg_stat_file('base/' || oid || '/PG_VERSION')).modification < now() - interval '1 day'`,
		keep)
	if err != nil {
		return
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, name := range old {
		_, _ = admin.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", pgx.Identifier{name}.Sanitize()))
	}
}

// copyTemplate creates dbName as a copy of the template. When the template is not on the
// server any more (another checkout removed it), it builds the template again and tries once
// more.
func copyTemplate(ctx context.Context, admin *pgx.Conn, baseDSN string, spec templateSpec, dbName string) error {
	tmpl, err := template(baseDSN, spec, false)
	if err != nil {
		return err
	}
	create := func() error {
		_, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", dbName, tmpl))
		return err
	}
	err = create()
	if isPgError(err, "3D000") { // invalid_catalog_name: the template is gone
		if tmpl, err = template(baseDSN, spec, true); err != nil {
			return err
		}
		err = create()
	}
	if err != nil {
		return err
	}
	return copyDatabaseSettings(ctx, admin, tmpl, dbName)
}

// copyDatabaseSettings gives dbName the settings that the migrations put on the template with
// ALTER DATABASE … SET (the GDAL drivers of migrations 0035 and 0036). CREATE DATABASE copies
// the contents of a template, but not these settings.
func copyDatabaseSettings(ctx context.Context, admin *pgx.Conn, tmpl, dbName string) error {
	rows, err := admin.Query(ctx, `
		SELECT unnest(s.setconfig)
		FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase
		WHERE d.datname = $1 AND s.setrole = 0`, tmpl)
	if err != nil {
		return err
	}
	settings, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, s := range settings {
		key, value, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("database setting %q has no value", s)
		}
		// ALTER DATABASE takes no parameters; the value is quoted as a literal.
		stmt := fmt.Sprintf("ALTER DATABASE %s SET %s = '%s'", dbName, key, strings.ReplaceAll(value, "'", "''"))
		if _, err := admin.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("copy the database setting %s: %w", key, err)
		}
	}
	return nil
}

func isPgError(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// AppDSN rewrites a superuser DSN to connect as the non-superuser harbor_app role
// (created by migration 0005). RLS applies to this role.
func AppDSN(t *testing.T, superDSN string) string {
	t.Helper()
	u, err := url.Parse(superDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	u.User = url.UserPassword("harbor_app", "harbor_app_dev_pw")
	return u.String()
}
