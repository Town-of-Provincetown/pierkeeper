package previewdb_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/towns"
)

// TestSeedLoadsTheDemoDataOnce: on a migrated, empty database the first Seed loads
// seed.sql and adds the reviewers. harbor_app reads the demo data through RLS. A second
// Seed (the next deploy) loads nothing again and keeps a reviewer's password.
func TestSeedLoadsTheDemoDataOnce(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	cfg := previewdb.Config{
		TargetURL:       target,
		EnvironmentName: "harbor-master-pr-7",
		AdminEmails:     []string{"Reviewer@Example.test"},
	}
	r, err := previewdb.Seed(ctx, cfg)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if !r.Seeded {
		t.Fatalf("Seed = %+v, want Seeded", r)
	}

	conn, err := pgx.Connect(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	var slugs string
	if err := conn.QueryRow(ctx, `SELECT string_agg(slug, ',' ORDER BY slug) FROM tenants`).Scan(&slugs); err != nil || slugs != "gloucester-ma,provincetown-ma,truro-ma,wellfleet-ma" {
		t.Fatalf("tenants = %q, %v", slugs, err)
	}
	checkDemoHarbors(ctx, t, conn)

	// The reviewer is a platform admin with no password.
	var admin bool
	var hasPassword bool
	if err := conn.QueryRow(ctx,
		`SELECT i.is_platform_admin, i.password_hash IS NOT NULL FROM identities i JOIN identity_emails ie ON ie.identity_id = i.id WHERE ie.email = 'reviewer@example.test'`).Scan(&admin, &hasPassword); err != nil {
		t.Fatalf("reviewer: %v", err)
	}
	if !admin || hasPassword {
		t.Fatalf("reviewer admin=%v password=%v; want an admin with no password", admin, hasPassword)
	}

	// harbor_app reads provincetown's demo data through RLS.
	var provincetown uuid.UUID
	if err := conn.QueryRow(ctx, `SELECT id FROM tenants WHERE slug = 'provincetown-ma'`).Scan(&provincetown); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, testutil.AppDSN(t, target))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var moorings int
	if err := db.NewStore(pool).WithTenantTxRaw(ctx, provincetown, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM moorings`).Scan(&moorings)
	}); err != nil || moorings != 3 {
		t.Fatalf("provincetown moorings through harbor_app = %d, %v; want 3", moorings, err)
	}

	// The next deploy: a reviewer has set a password and removed a mooring. Seed loads
	// nothing again and changes neither.
	if _, err := conn.Exec(ctx, `UPDATE identities SET password_hash = 'x' WHERE id = (SELECT identity_id FROM identity_emails WHERE email = 'reviewer@example.test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `DELETE FROM moorings WHERE label = 'PT-3'`); err != nil {
		t.Fatal(err)
	}
	r, err = previewdb.Seed(ctx, cfg)
	if err != nil || r.Seeded || !strings.Contains(r.Reason, "already") {
		t.Fatalf("second Seed = %+v, %v; want a no-op", r, err)
	}
	var left int
	var hash string
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE label = 'PT-3'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("PT-3 came back: %d, %v", left, err)
	}
	if err := conn.QueryRow(ctx, `SELECT i.password_hash FROM identities i JOIN identity_emails ie ON ie.identity_id = i.id WHERE ie.email = 'reviewer@example.test'`).Scan(&hash); err != nil || hash != "x" {
		t.Fatalf("reviewer password = %q, %v; want kept", hash, err)
	}
}

// TestSeedRollsBackAFailedSeed: a seed that fails leaves the database with no
// municipality, so the next deploy tries again.
func TestSeedRollsBackAFailedSeed(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	_, err := previewdb.Seed(ctx, previewdb.Config{
		TargetURL:       target,
		EnvironmentName: "harbor-master-pr-8",
		SeedSQL:         `INSERT INTO tenants (slug, name) VALUES ('a', 'A'); SELECT no_such_function();`,
	})
	if err == nil {
		t.Fatal("Seed: want an error")
	}
	conn, err := pgx.Connect(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tenants after a failed seed = %d, %v; want 0", n, err)
	}
}

// TestSeedRefusesBadState: Seed stops the deploy on a database without the migrations,
// and on a reviewer address that is not one plain email address.
func TestSeedRefusesBadState(t *testing.T) {
	ctx := context.Background()
	target := testutil.RequirePostgis(t)
	base := previewdb.Config{TargetURL: target, EnvironmentName: "harbor-master-pr-9"}

	if _, err := previewdb.Seed(ctx, base); err == nil || !strings.Contains(err.Error(), "run the migrations first") {
		t.Fatalf("unmigrated: err = %v", err)
	}
	if err := db.RunMigrations(target); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	bad := base
	bad.AdminEmails = []string{"Reviewer <r@example.test>"}
	if _, err := previewdb.Seed(ctx, bad); err == nil || !strings.Contains(err.Error(), "PREVIEW_ADMIN_EMAILS") {
		t.Fatalf("bad admin email: err = %v", err)
	}
}

// TestSeedLinksTheDemoTowns: /migrate imports the towns before the seed, and the seed links
// each demo municipality to its town when that town is in the database. The three-town
// fixture has Provincetown, Truro and Wellfleet and not Gloucester, so Gloucester stays
// unlinked.
func TestSeedLinksTheDemoTowns(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("../towns/testdata"), "three-towns.geojson.gz", "three-towns-display.geojson.gz"); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	if _, err := previewdb.Seed(ctx, previewdb.Config{TargetURL: target, EnvironmentName: "harbor-master-pr-7"}); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	var links string
	if err := pool.QueryRow(ctx, `SELECT string_agg(slug || '=' || COALESCE(town_geoid, ''), ',' ORDER BY slug) FROM tenants`).Scan(&links); err != nil {
		t.Fatal(err)
	}
	const want = "gloucester-ma=,provincetown-ma=2500155500,truro-ma=2500170605,wellfleet-ma=2500174385"
	if links != want {
		t.Fatalf("links %q, want %q (gloucester unlinked)", links, want)
	}
}

// demoHarbor is what seed.sql gives one demo municipality.
type demoHarbor struct {
	slug, color             string
	lng, lat, zoom          float64
	description, season     string
	vhfChannel              string
	harbor                  string // the name of the approved waters
	restricted              string // the name of the restricted area
	field                   string // the name of the mooring field
	mooringsByStatus        string // "status=count" pairs in alphabetical order
}

var demoHarbors = []demoHarbor{
	{"provincetown-ma", "#0ea5e9", -70.182, 42.049, 14,
		"Town moorings in Provincetown Harbor behind the breakwater.", "Apr 15 – Nov 15", "12",
		"Main Harbor", "Navigation channel", "Seasonal transient zone",
		"assigned=1,available=2"},
	{"gloucester-ma", "#16a34a", -70.667, 42.607, 14,
		"Municipal moorings across Gloucester Harbor.", "May 1 – Oct 31", "16",
		"Main Harbor", "Ferry approach", "Inner harbor transient",
		"assigned=1,available=1"},
	{"truro-ma", "#d97706", -70.0732, 41.9916, 16,
		"Tidal basin moorings in Pamet Harbor.", "May 15 – Oct 15", "9",
		"Pamet Harbor", "Boat ramp approach", "Pamet basin moorings",
		"assigned=2,available=1,derelict=1,expired=1"},
	{"wellfleet-ma", "#7c3aed", -70.0370, 41.9274, 15,
		"Town moorings in Wellfleet Harbor off Mayo Beach.", "May 1 – Oct 31", "9",
		"Wellfleet Harbor", "Town pier channel", "Mayo Beach mooring field",
		"assigned=4,available=3,expired_reserved=1,inactive=1"},
}

// checkDemoHarbors checks each demo municipality: its color, its harbor settings, one
// approved water, one restricted area, one mooring field and its moorings by status. Each
// mooring is in the approved water and not in the restricted area, and the mooring field is
// in the approved water. Each municipality also has the mooring permit type, the 7 vessel
// types and the 4 profile fields.
func checkDemoHarbors(ctx context.Context, t *testing.T, conn *pgx.Conn) {
	t.Helper()
	colors := map[string]bool{}
	for _, want := range demoHarbors {
		var id uuid.UUID
		var color string
		if err := conn.QueryRow(ctx, `SELECT id, primary_color FROM tenants WHERE slug = $1`, want.slug).Scan(&id, &color); err != nil {
			t.Fatalf("%s: %v", want.slug, err)
		}
		if color != want.color || colors[color] {
			t.Errorf("%s: color %q, want %q and no other town with it", want.slug, color, want.color)
		}
		colors[color] = true

		var lng, lat, zoom float64
		var desc, season, vhf string
		if err := conn.QueryRow(ctx,
			`SELECT center_lng, center_lat, default_zoom, description, season, vhf_channel FROM harbor_settings WHERE tenant_id = $1`, id).
			Scan(&lng, &lat, &zoom, &desc, &season, &vhf); err != nil {
			t.Fatalf("%s: harbor settings: %v", want.slug, err)
		}
		if lng != want.lng || lat != want.lat || zoom != want.zoom ||
			desc != want.description || season != want.season || vhf != want.vhfChannel {
			t.Errorf("%s: settings (%v, %v, %v, %q, %q, %q); want (%v, %v, %v, %q, %q, %q)",
				want.slug, lng, lat, zoom, desc, season, vhf,
				want.lng, want.lat, want.zoom, want.description, want.season, want.vhfChannel)
		}

		var harbor, restricted, field, statuses string
		var permitTypes, vesselTypes, profileFields, outside, inRestricted int
		var fieldInHarbor, centerInHarbor bool
		if err := conn.QueryRow(ctx, `
			SELECT (SELECT string_agg(name, '|') FROM harbors WHERE tenant_id = $1),
			       (SELECT string_agg(name, '|') FROM restricted_areas WHERE tenant_id = $1),
			       (SELECT string_agg(name, '|') FROM mooring_fields WHERE tenant_id = $1),
			       (SELECT string_agg(status || '=' || n, ',' ORDER BY status)
			          FROM (SELECT status, count(*) AS n FROM moorings WHERE tenant_id = $1 GROUP BY status) s),
			       (SELECT count(*) FROM permit_types WHERE tenant_id = $1 AND spatial_mode = 'mooring'),
			       (SELECT count(*) FROM vessel_types WHERE tenant_id = $1),
			       (SELECT count(*) FROM profile_fields WHERE tenant_id = $1),
			       (SELECT count(*) FROM moorings m WHERE m.tenant_id = $1 AND NOT EXISTS
			          (SELECT 1 FROM harbors h WHERE h.tenant_id = $1 AND ST_Within(m.geom, h.geom))),
			       (SELECT count(*) FROM moorings m JOIN restricted_areas r ON r.tenant_id = m.tenant_id
			         WHERE m.tenant_id = $1 AND ST_Intersects(m.geom, r.geom)),
			       (SELECT bool_and(EXISTS (SELECT 1 FROM harbors h WHERE h.tenant_id = $1 AND ST_Within(f.geom, h.geom)))
			          FROM mooring_fields f WHERE f.tenant_id = $1),
			       (SELECT bool_and(ST_Within(ST_SetSRID(ST_MakePoint($2, $3), 4326), h.geom)) FROM harbors h WHERE h.tenant_id = $1)`,
			id, want.lng, want.lat).Scan(&harbor, &restricted, &field, &statuses, &permitTypes, &vesselTypes, &profileFields,
			&outside, &inRestricted, &fieldInHarbor, &centerInHarbor); err != nil {
			t.Fatalf("%s: harbor data: %v", want.slug, err)
		}
		if harbor != want.harbor || restricted != want.restricted || field != want.field {
			t.Errorf("%s: harbor %q, restricted area %q, mooring field %q; want %q, %q, %q",
				want.slug, harbor, restricted, field, want.harbor, want.restricted, want.field)
		}
		if statuses != want.mooringsByStatus {
			t.Errorf("%s: moorings %q, want %q", want.slug, statuses, want.mooringsByStatus)
		}
		if permitTypes != 1 || vesselTypes != 7 || profileFields != 4 {
			t.Errorf("%s: %d mooring permit type(s), %d vessel type(s), %d profile field(s); want 1, 7, 4",
				want.slug, permitTypes, vesselTypes, profileFields)
		}
		if outside != 0 || inRestricted != 0 || !fieldInHarbor || !centerInHarbor {
			t.Errorf("%s: %d mooring(s) outside the approved water, %d in the restricted area, field in the water %v, center in the water %v",
				want.slug, outside, inRestricted, fieldInHarbor, centerInHarbor)
		}
	}
}

// TestSeedDemoTownsMatchTheTownsFile: with the embedded towns file (the one /migrate
// imports), the seed links all four demo municipalities, each to the town of its name. All
// the harbor geometry of Truro and of Wellfleet is inside the boundary of that town.
func TestSeedDemoTownsMatchTheTownsFile(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := towns.SyncPair(ctx, pool, towns.Data, towns.FileName, towns.DisplayFileName); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	if _, err := previewdb.Seed(ctx, previewdb.Config{TargetURL: target, EnvironmentName: "harbor-master-pr-7"}); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	var links string
	if err := pool.QueryRow(ctx, `
		SELECT string_agg(t.slug || '=' || w.name || ' ' || w.state, ',' ORDER BY t.slug)
		FROM tenants t JOIN towns w ON w.geoid = t.town_geoid`).Scan(&links); err != nil {
		t.Fatal(err)
	}
	const want = "gloucester-ma=Gloucester MA,provincetown-ma=Provincetown MA,truro-ma=Truro MA,wellfleet-ma=Wellfleet MA"
	if links != want {
		t.Fatalf("links %q, want %q", links, want)
	}
	var outside int
	if err := pool.QueryRow(ctx, `
		WITH g AS (
			SELECT tenant_id, geom FROM harbors
			UNION ALL SELECT tenant_id, geom FROM restricted_areas
			UNION ALL SELECT tenant_id, geom FROM mooring_fields
			UNION ALL SELECT tenant_id, geom FROM moorings
		)
		SELECT count(*) FROM g
		JOIN tenants t ON t.id = g.tenant_id AND t.slug IN ('truro-ma', 'wellfleet-ma')
		JOIN towns w ON w.geoid = t.town_geoid
		WHERE NOT ST_Within(g.geom, w.geom)`).Scan(&outside); err != nil {
		t.Fatal(err)
	}
	if outside != 0 {
		t.Fatalf("%d geometry row(s) of Truro or Wellfleet are outside the town boundary", outside)
	}
}

// TestSeedAddsAMissingDemoTown: a preview database from an older seed has Provincetown
// only, a reviewer changed its data, and a reviewer made one more municipality in the
// console. The next Seed adds the demo municipalities that are missing, with their harbor
// data. It writes nothing to the two municipalities that were there. A further Seed adds
// nothing.
func TestSeedAddsAMissingDemoTown(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("../towns/testdata"), "three-towns.geojson.gz", "three-towns-display.geojson.gz"); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	// The old preview: Provincetown with one mooring and nothing else (the reviewer removed
	// the rest and the town link), and "rockport" from the console with no data.
	cfg := previewdb.Config{TargetURL: target, EnvironmentName: "harbor-master-pr-7"}
	old := cfg
	old.SeedSQL = `
		INSERT INTO tenants (slug, name, primary_color) VALUES
			('provincetown-ma', 'Changed by a reviewer', '#000000'), ('rockport', 'Rockport', '#111111');
		INSERT INTO moorings (tenant_id, geom, status, label)
		SELECT id, ST_GeomFromText('POINT(-70.18 42.05)', 4326), 'inactive', 'OLD-1' FROM tenants WHERE slug = 'provincetown-ma';`
	if r, err := previewdb.Seed(ctx, old); err != nil || !r.Seeded {
		t.Fatalf("old Seed = %+v, %v", r, err)
	}
	// Every row count of the two old municipalities, to compare after the next Seed.
	const snapshot = `
		SELECT string_agg(row, ';' ORDER BY row) FROM (
			SELECT t.slug || ' ' || t.name || ' ' || t.primary_color || ' town=' || COALESCE(t.town_geoid, '') ||
			       ' settings=' || (SELECT count(*) FROM harbor_settings x WHERE x.tenant_id = t.id) ||
			       ' harbors=' || (SELECT count(*) FROM harbors x WHERE x.tenant_id = t.id) ||
			       ' restricted=' || (SELECT count(*) FROM restricted_areas x WHERE x.tenant_id = t.id) ||
			       ' fields=' || (SELECT count(*) FROM mooring_fields x WHERE x.tenant_id = t.id) ||
			       ' moorings=' || (SELECT COALESCE(string_agg(x.label || ':' || x.status, ',' ORDER BY x.label), '') FROM moorings x WHERE x.tenant_id = t.id) ||
			       ' gl=' || (SELECT count(*) FROM gl_codes x WHERE x.tenant_id = t.id) ||
			       ' permit_types=' || (SELECT count(*) FROM permit_types x WHERE x.tenant_id = t.id) ||
			       ' vessel_types=' || (SELECT count(*) FROM vessel_types x WHERE x.tenant_id = t.id) ||
			       ' profile_fields=' || (SELECT count(*) FROM profile_fields x WHERE x.tenant_id = t.id) AS row
			FROM tenants t WHERE t.slug IN ('provincetown-ma', 'rockport')) s`
	var before, after string
	if err := pool.QueryRow(ctx, snapshot).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(before, "moorings=OLD-1:inactive gl=0 permit_types=0 vessel_types=0 profile_fields=0") {
		t.Fatalf("the old preview is not as expected: %s", before)
	}

	r, err := previewdb.Seed(ctx, cfg)
	if err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if !r.Seeded || strings.Join(r.Added, ",") != "gloucester-ma,truro-ma,wellfleet-ma" || !strings.Contains(r.Reason, "truro-ma") {
		t.Fatalf("Seed = %+v, want gloucester-ma, truro-ma and wellfleet-ma added", r)
	}
	if err := pool.QueryRow(ctx, snapshot).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("Seed changed a municipality that was there before:\n before %s\n after  %s", before, after)
	}
	// The added municipalities are complete and linked to their towns (the fixture has no
	// Gloucester).
	var added string
	if err := pool.QueryRow(ctx, `
		SELECT string_agg(t.slug || '=' || COALESCE(t.town_geoid, '') || ' moorings=' ||
		       (SELECT count(*) FROM moorings m WHERE m.tenant_id = t.id) || ' harbors=' ||
		       (SELECT count(*) FROM harbors h WHERE h.tenant_id = t.id) || ' vessel_types=' ||
		       (SELECT count(*) FROM vessel_types v WHERE v.tenant_id = t.id), ',' ORDER BY t.slug)
		FROM tenants t WHERE t.slug IN ('gloucester-ma', 'truro-ma', 'wellfleet-ma')`).Scan(&added); err != nil {
		t.Fatal(err)
	}
	const want = "gloucester-ma= moorings=2 harbors=1 vessel_types=7," +
		"truro-ma=2500170605 moorings=5 harbors=1 vessel_types=7," +
		"wellfleet-ma=2500174385 moorings=9 harbors=1 vessel_types=7"
	if added != want {
		t.Fatalf("added municipalities:\n got  %s\n want %s", added, want)
	}

	// The next deploy: a reviewer removed a Truro mooring. Seed adds nothing.
	if _, err := pool.Exec(ctx, `DELETE FROM moorings WHERE label = 'TR-5'`); err != nil {
		t.Fatal(err)
	}
	r, err = previewdb.Seed(ctx, cfg)
	if err != nil || r.Seeded || len(r.Added) != 0 || !strings.Contains(r.Reason, "already") {
		t.Fatalf("third Seed = %+v, %v; want a no-op", r, err)
	}
	var truro int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM moorings m JOIN tenants t ON t.id = m.tenant_id WHERE t.slug = 'truro-ma'`).Scan(&truro); err != nil || truro != 4 {
		t.Fatalf("truro moorings after the third Seed = %d, %v; want 4", truro, err)
	}
}

// TestSeedAddsTheDemoTownsToStaging: staging gets the demo municipalities that are missing.
// The municipalities that staging made by hand keep their data: Provincetown and Wellfleet
// get only their town link, and Wellfleet gets demo moorings inside its own mooring field.
func TestSeedAddsTheDemoTownsToStaging(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("../towns/testdata"), "three-towns.geojson.gz", "three-towns-display.geojson.gz"); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	cfg := previewdb.Config{TargetURL: target, EnvironmentName: "staging", AdminEmails: []string{"reviewer@example.test"}}

	// An empty staging database stays empty: staging is seeded by hand.
	r, err := previewdb.Seed(ctx, cfg)
	if err != nil || r.Seeded {
		t.Fatalf("Seed on an empty staging = %+v, %v; want a no-op", r, err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tenants = %d, %v; want 0", n, err)
	}

	// Staging as it is: Provincetown with one mooring, and a Wellfleet made in the console
	// with its own color, harbor and mooring field, and no mooring.
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenants (slug, name, primary_color) VALUES
			('provincetown-ma', 'Provincetown Harbor', '#0ea5e9'), ('wellfleet-ma', 'Wellfleet', '#0de744');
		INSERT INTO moorings (tenant_id, geom, status, label)
		SELECT id, ST_GeomFromText('POINT(-70.18 42.05)', 4326), 'inactive', 'OLD-1' FROM tenants WHERE slug = 'provincetown-ma';
		INSERT INTO harbors (tenant_id, name, geom)
		SELECT id, 'Hand-made harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.040 41.924,-70.024 41.924,-70.024 41.930,-70.040 41.930,-70.040 41.924))', 4326)) FROM tenants WHERE slug = 'wellfleet-ma';
		INSERT INTO mooring_fields (tenant_id, name, geom)
		SELECT id, 'Hand-made field', ST_GeomFromText('POLYGON((-70.036 41.9265,-70.0316 41.9265,-70.0316 41.9294,-70.03424 41.9294,-70.036 41.9265))', 4326) FROM tenants WHERE slug = 'wellfleet-ma';`); err != nil {
		t.Fatalf("set up staging: %v", err)
	}

	const snapshot = `
		SELECT string_agg(row, ';' ORDER BY row) FROM (
			SELECT t.slug || ' ' || t.name || ' ' || t.primary_color || ' town=' || COALESCE(t.town_geoid, '') ||
			       ' harbors=' || (SELECT COALESCE(string_agg(x.name, ','), '') FROM harbors x WHERE x.tenant_id = t.id) ||
			       ' fields=' || (SELECT COALESCE(string_agg(x.name, ','), '') FROM mooring_fields x WHERE x.tenant_id = t.id) ||
			       ' restricted=' || (SELECT count(*) FROM restricted_areas x WHERE x.tenant_id = t.id) ||
			       ' settings=' || (SELECT count(*) FROM harbor_settings x WHERE x.tenant_id = t.id) ||
			       ' moorings=' || (SELECT COALESCE(string_agg(x.label || ':' || x.status, ',' ORDER BY x.label), '') FROM moorings x WHERE x.tenant_id = t.id) ||
			       ' gl=' || (SELECT count(*) FROM gl_codes x WHERE x.tenant_id = t.id) ||
			       ' permit_types=' || (SELECT count(*) FROM permit_types x WHERE x.tenant_id = t.id) ||
			       ' vessel_types=' || (SELECT count(*) FROM vessel_types x WHERE x.tenant_id = t.id) ||
			       ' profile_fields=' || (SELECT count(*) FROM profile_fields x WHERE x.tenant_id = t.id) AS row
			FROM tenants t WHERE t.slug IN ('provincetown-ma', 'wellfleet-ma')) s`
	// The field has a slanted west side: the one point of the grid outside it (D-7) is left out.
	const want = "provincetown-ma Provincetown Harbor #0ea5e9 town=2500155500 harbors= fields= restricted=0 settings=0 moorings=OLD-1:inactive gl=0 permit_types=0 vessel_types=0 profile_fields=0;" +
		"wellfleet-ma Wellfleet #0de744 town=2500174385 harbors=Hand-made harbor fields=Hand-made field restricted=0 settings=0 " +
		"moorings=D-1:assigned,D-2:assigned,D-3:available,D-4:assigned,D-5:available,D-6:expired_reserved,D-8:available,D-9:inactive gl=0 permit_types=0 vessel_types=0 profile_fields=0"
	for run := 1; run <= 2; run++ {
		r, err := previewdb.Seed(ctx, cfg)
		if err != nil {
			t.Fatalf("run %d: Seed: %v", run, err)
		}
		if run == 1 && (!r.Seeded || strings.Join(r.Added, ",") != "gloucester-ma,truro-ma") {
			t.Fatalf("run 1: Seed = %+v, want gloucester-ma and truro-ma added", r)
		}
		if run == 2 && (r.Seeded || len(r.Added) != 0) {
			t.Fatalf("run 2: Seed = %+v, want a no-op", r)
		}
		var got string
		if err := pool.QueryRow(ctx, snapshot).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("run %d: the municipalities of staging:\n got  %s\n want %s", run, got, want)
		}
	}
	// The demo moorings of Wellfleet are inside its own mooring field.
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM moorings m JOIN tenants t ON t.id = m.tenant_id
		WHERE t.slug = 'wellfleet-ma' AND NOT EXISTS (
			SELECT 1 FROM mooring_fields f WHERE f.tenant_id = t.id AND ST_Contains(f.geom, m.geom))`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("moorings outside the field = %d, %v", n, err)
	}
	// Truro is complete and linked; staging gets no reviewer account.
	var truro string
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(t.town_geoid, '') || ' moorings=' || (SELECT count(*) FROM moorings m WHERE m.tenant_id = t.id) ||
		       ' identities=' || (SELECT count(*) FROM identities)
		FROM tenants t WHERE t.slug = 'truro-ma'`).Scan(&truro); err != nil {
		t.Fatal(err)
	}
	if truro != "2500170605 moorings=5 identities=0" {
		t.Fatalf("truro = %q", truro)
	}
}

func TestSeedStagingFillsEmptyProvincetownPublicDetails(t *testing.T) {
	ctx := context.Background()
	target := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := towns.SyncPair(ctx, pool, os.DirFS("../towns/testdata"), "three-towns.geojson.gz", "three-towns-display.geojson.gz"); err != nil {
		t.Fatalf("import the towns: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		WITH ins AS (
			INSERT INTO tenants (slug, name, primary_color) VALUES ('provincetown-ma', 'Provincetown Harbor', '#0ea5e9') RETURNING id
		)
		INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom)
		SELECT id, 15, 'occupancy_only', -70.182, 42.049, 14 FROM ins`); err != nil {
		t.Fatal(err)
	}

	cfg := previewdb.Config{TargetURL: target, EnvironmentName: "staging"}
	if _, err := previewdb.Seed(ctx, cfg); err != nil {
		t.Fatalf("staging seed: %v", err)
	}
	var desc, season, vhf string
	if err := pool.QueryRow(ctx, `
		SELECT description, season, vhf_channel FROM harbor_settings
		WHERE tenant_id = (SELECT id FROM tenants WHERE slug = 'provincetown-ma')`).Scan(&desc, &season, &vhf); err != nil {
		t.Fatal(err)
	}
	if desc == "" || season == "" || vhf == "" {
		t.Fatalf("expected staging seed to fill empty public details, got (%q, %q, %q)", desc, season, vhf)
	}

	// Custom admin edits must not be overwritten on the next deploy.
	if _, err := pool.Exec(ctx, `
		UPDATE harbor_settings SET description = 'Custom harbor text.', season = 'Jun 1 – Sep 30', vhf_channel = '9'
		WHERE tenant_id = (SELECT id FROM tenants WHERE slug = 'provincetown-ma')`); err != nil {
		t.Fatal(err)
	}
	if _, err := previewdb.Seed(ctx, cfg); err != nil {
		t.Fatalf("second staging seed: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT description, season, vhf_channel FROM harbor_settings
		WHERE tenant_id = (SELECT id FROM tenants WHERE slug = 'provincetown-ma')`).Scan(&desc, &season, &vhf); err != nil {
		t.Fatal(err)
	}
	if desc != "Custom harbor text." || season != "Jun 1 – Sep 30" || vhf != "9" {
		t.Fatalf("staging seed overwrote custom edits: (%q, %q, %q)", desc, season, vhf)
	}
}

func TestDevOnlySeedsEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	cfg := previewdb.Config{EnvironmentName: "dev", TargetURL: testutil.MigratedPostgis(t)}
	if _, err := previewdb.Seed(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, cfg.TargetURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err = conn.Exec(ctx, "UPDATE vessels SET name='Edited'"); err != nil {
		t.Fatal(err)
	}
	if _, err = previewdb.Seed(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM vessels WHERE name='Edited')=500
 AND (SELECT count(*) FROM invoices)=500 AND (SELECT count(*) FROM permit_applications)=500
 AND (SELECT count(*) FROM moorings WHERE label LIKE 'DEV-%')=500
 AND EXISTS (SELECT FROM insurance_policies WHERE expiry_date<current_date)
 AND EXISTS (SELECT FROM charges WHERE status='owed' AND created_at<now()-interval '90 days')`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("dev fixtures: %v %v", ok, err)
	}
}
