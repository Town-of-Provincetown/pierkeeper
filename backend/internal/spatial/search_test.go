package spatial_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestSearchPublicChart(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}

	var ptownID, glouID, hiddenID uuid.UUID
	_, err = pool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, census_kind, suggested_slug, geom, display_geom)
		VALUES (
			'2500155500',
			'Provincetown',
			'MA',
			'town',
			'provincetown-ma',
			ST_Multi(ST_GeomFromText('POLYGON((-70.20 42.03,-70.16 42.03,-70.16 42.07,-70.20 42.07,-70.20 42.03))',4326)),
			ST_Multi(ST_GeomFromText('POLYGON((-70.20 42.03,-70.16 42.03,-70.16 42.07,-70.20 42.07,-70.20 42.03))',4326))
		)`)
	must(err)
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name, town_geoid) VALUES ('provincetown', 'Provincetown Harbor', '2500155500') RETURNING id`).Scan(&ptownID))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('gloucester', 'Gloucester Harbor') RETURNING id`).Scan(&glouID))
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('hidden-bay', 'Hidden Bay') RETURNING id`).Scan(&hiddenID))

	for _, s := range []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, ownership_visibility) VALUES ('%s', 'occupancy_only')`, ptownID),
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, ownership_visibility) VALUES ('%s', 'fully_hidden')`, hiddenID),
		fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', 'MacMillan Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.19 42.04,-70.17 42.04,-70.17 42.06,-70.19 42.06,-70.19 42.04))',4326)))`, ptownID),
		fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', 'Inner Harbor Basin', ST_Multi(ST_GeomFromText('POLYGON((-70.67 42.60,-70.65 42.60,-70.65 42.62,-70.67 42.62,-70.67 42.60))',4326)))`, glouID),
		fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', '100%% Wildcard_Harbor', ST_Multi(ST_GeomFromText('POLYGON((-70.67 42.60,-70.65 42.60,-70.65 42.62,-70.67 42.62,-70.67 42.60))',4326)))`, glouID),
		// Moorings across statuses and labels
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.181 42.049)',4326), 'available', 'M-101')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.182 42.050)',4326), 'assigned', 'A-101')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.183 42.051)',4326), 'applied_for', '101')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.184 42.052)',4326), 'expired_reserved', '101-GRACE')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.185 42.053)',4326), 'expired', '101-EXP')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.186 42.054)',4326), 'removed', '101-REM')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.187 42.055)',4326), 'derelict', '101-DER')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.188 42.056)',4326), 'available', '')`, ptownID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.665 42.605)',4326), 'available', 'GL-101')`, glouID),
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.500 42.300)',4326), 'assigned', 'HB-101')`, hiddenID),
	} {
		_, execErr := pool.Exec(ctx, s)
		must(execErr)
	}

	// Extra moorings to verify the 8-result cap.
	for i := range 10 {
		_, execErr := pool.Exec(ctx, fmt.Sprintf(
			`INSERT INTO moorings (tenant_id, geom, status, label) VALUES ('%s', ST_GeomFromText('POINT(-70.66%d 42.60%d)',4326), 'available', 'CAP-%02d')`,
			glouID, i, i, i,
		))
		must(execErr)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	t.Cleanup(appPool.Close)
	svc := spatial.NewService(db.NewStore(appPool))

	// Blank query returns empty slices.
	blank, err := svc.SearchPublicChart(ctx, "   ")
	must(err)
	if len(blank.Harbors) != 0 || len(blank.Moorings) != 0 {
		t.Fatalf("blank search should return empty slices, got %+v", blank)
	}

	// Long query (>100 runes) does not fail.
	longRes, err := svc.SearchPublicChart(ctx, strings.Repeat("a", 120))
	must(err)
	if len(longRes.Harbors) != 0 || len(longRes.Moorings) != 0 {
		t.Fatalf("long unmatched query should return empty slices, got %+v", longRes)
	}

	// Harbor substring search returns state for town-linked tenant and nil state otherwise.
	harborRes, err := svc.SearchPublicChart(ctx, "harbor")
	must(err)
	if len(harborRes.Harbors) != 3 {
		t.Fatalf("expected 3 harbors matching 'harbor', got %d (%+v)", len(harborRes.Harbors), harborRes.Harbors)
	}
	var foundPtown, foundGlou bool
	for _, h := range harborRes.Harbors {
		if h.TenantSlug == "provincetown" && h.Name == "MacMillan Harbor" {
			foundPtown = true
			if h.State == nil || *h.State != "MA" {
				t.Fatalf("expected Provincetown harbor state MA, got %v", h.State)
			}
			if h.Lng == 0 || h.Lat == 0 {
				t.Fatalf("expected non-zero harbor coordinates, got %v, %v", h.Lng, h.Lat)
			}
		}
		if h.TenantSlug == "gloucester" && h.Name == "Inner Harbor Basin" {
			foundGlou = true
			if h.State != nil {
				t.Fatalf("expected unlinked tenant state nil, got %v", *h.State)
			}
		}
	}
	if !foundPtown || !foundGlou {
		t.Fatalf("missing expected harbor results: %+v", harborRes.Harbors)
	}

	// Wildcard characters in query match literally.
	wildRes, err := svc.SearchPublicChart(ctx, "100% Wildcard_")
	must(err)
	if len(wildRes.Harbors) != 1 || wildRes.Harbors[0].Name != "100% Wildcard_Harbor" {
		t.Fatalf("wildcard search should match literal harbor, got %+v", wildRes.Harbors)
	}

	// Mooring search orders exact > prefix > substring, excludes expired/removed/derelict,
	// and omits status for fully_hidden tenants.
	moorRes, err := svc.SearchPublicChart(ctx, "101")
	must(err)
	if len(moorRes.Moorings) != 6 {
		t.Fatalf("expected 6 visible moorings matching '101', got %d (%+v)", len(moorRes.Moorings), moorRes.Moorings)
	}
	if moorRes.Moorings[0].Label != "101" {
		t.Fatalf("expected exact match '101' first, got %q", moorRes.Moorings[0].Label)
	}
	if moorRes.Moorings[1].Label != "101-GRACE" {
		t.Fatalf("expected prefix match '101-GRACE' second, got %q", moorRes.Moorings[1].Label)
	}
	statusByLabel := map[string]*string{}
	for _, m := range moorRes.Moorings {
		statusByLabel[m.Label] = m.Status
		if m.Label == "101-EXP" || m.Label == "101-REM" || m.Label == "101-DER" {
			t.Fatalf("hidden status mooring leaked into search: %+v", m)
		}
	}
	if statusByLabel["M-101"] == nil || *statusByLabel["M-101"] != "available" {
		t.Fatalf("expected M-101 status 'available', got %v", statusByLabel["M-101"])
	}
	if statusByLabel["GL-101"] == nil || *statusByLabel["GL-101"] != "available" {
		t.Fatalf("expected GL-101 status 'available' (default settings), got %v", statusByLabel["GL-101"])
	}
	if statusByLabel["HB-101"] != nil {
		t.Fatalf("expected fully_hidden mooring HB-101 status nil, got %q", *statusByLabel["HB-101"])
	}

	// Cap at 8 results per kind.
	capRes, err := svc.SearchPublicChart(ctx, "CAP-")
	must(err)
	if len(capRes.Moorings) != 8 {
		t.Fatalf("expected cap of 8 moorings, got %d", len(capRes.Moorings))
	}
}
