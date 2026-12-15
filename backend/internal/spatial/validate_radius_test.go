package spatial_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestValidateMooringPointTwoSided exercises the swing-circle (candidate_radius) behavior of
// the authoritative ValidateMooringPoint query, in a metric-friendly spot near lng -70.18,
// lat 41.05 where degree<->meter is locally near-linear. The CRITICAL invariant is that
// candidate_radius=0 is bit-identical to the legacy point-only check.
//
// Scene (seeded as superuser, RLS bypassed):
//   - one big mooring field F covering lng -70.190..-70.170, lat 41.040..41.060
//   - one existing mooring M at (-70.180, 41.050) with reserved_radius_m = 20
//   - one restricted area RA: a box whose south edge sits ~10 m north of (-70.185, 41.055)
func seedTwoSidedHarbor(t *testing.T, superDSN string) (uuid.UUID, *db.Store) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var tid uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('swing','Swing Harbor') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m) VALUES ('%s', 15)`, tid),
		// big mooring field (placement gate)
		fmt.Sprintf(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ('%s', 'Field A',
			ST_GeomFromText('POLYGON((-70.190 41.040,-70.170 41.040,-70.170 41.060,-70.190 41.060,-70.190 41.040))',4326))`, tid),
		// restricted box: south edge ~10 m north of (-70.185, 41.055); spans lng -70.186..-70.184
		fmt.Sprintf(`INSERT INTO restricted_areas (tenant_id, name, geom) VALUES ('%s', 'RA',
			ST_GeomFromText('POLYGON((-70.186 41.05509004559849,-70.184 41.05509004559849,-70.184 41.055360182393954,-70.186 41.055360182393954,-70.186 41.05509004559849))',4326))`, tid),
		// existing mooring at (-70.180, 41.050), reserved radius 20 m
		fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, reserved_radius_m) VALUES ('%s',
			ST_GeomFromText('POINT(-70.180 41.050)',4326), 20)`, tid),
	}
	for _, s := range stmts {
		if _, err := pool.Exec(ctx, s); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	return tid, db.NewStore(appPool)
}

func TestValidateMooringPointTwoSided(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	tid, store := seedTwoSidedHarbor(t, superDSN)

	pt := func(lng, lat float64) string {
		return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
	}
	// check runs ValidateMooringPoint inside the tenant tx and returns the row.
	check := func(point string, radius float64) gen.ValidateMooringPointRow {
		t.Helper()
		var row gen.ValidateMooringPointRow
		if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			var e error
			row, e = q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{Point: point, CandidateRadius: radius})
			return e
		}); err != nil {
			t.Fatalf("ValidateMooringPoint(%s, r=%g): %v", point, radius, err)
		}
		return row
	}

	// Meters-per-degree-latitude at lat 41.05 (see seed comment).
	const mlat = 111054.84518809509
	offN := func(lat, meters float64) float64 { return lat + meters/mlat }

	// --- (a) radius=0 regression guard: one-sided reserved-radius check around M (20 m) ---
	// 25 m north of M -> NOT within the 20 m reserved radius.
	if r := check(pt(-70.180, offN(41.050, 25)), 0); r.TooClose {
		t.Fatalf("(a) point 25m from M should NOT be too_close at radius 0, got %+v", r)
	}
	// 10 m north of M -> within the 20 m reserved radius.
	if r := check(pt(-70.180, offN(41.050, 10)), 0); !r.TooClose {
		t.Fatalf("(a) point 10m from M should be too_close at radius 0, got %+v", r)
	}

	// --- (b) two-sided too_close: centers 30 m apart, both radius 20 -> circles overlap ---
	candB := pt(-70.180, offN(41.050, 30))
	// radius 0: 30 m > 20 m reserved -> NOT too close (legacy behavior)
	if r := check(candB, 0); r.TooClose {
		t.Fatalf("(b) candidate 30m from M should NOT be too_close at radius 0, got %+v", r)
	}
	// radius 20: 20+20=40 m >= 30 m center distance -> circles overlap -> too close
	if r := check(candB, 20); !r.TooClose {
		t.Fatalf("(b) candidate 30m from M with radius 20 should be too_close, got %+v", r)
	}

	// --- (c) restricted circle, bit-exact gate ---
	// Candidate block at (-70.185, 41.055): ~10 m SOUTH of RA's south edge.
	candC := pt(-70.185, 41.055)
	// radius 0: block is outside RA -> planar ST_Intersects false -> NOT in_restricted
	if r := check(candC, 0); r.InRestricted {
		t.Fatalf("(c) block outside RA should NOT be in_restricted at radius 0, got %+v", r)
	}
	// radius 20: circle reaches ~20 m north -> ~10 m inside RA -> in_restricted
	if r := check(candC, 20); !r.InRestricted {
		t.Fatalf("(c) sized circle poking into RA should be in_restricted, got %+v", r)
	}

	// --- (c2) radius=0 uses the PLANAR ST_Intersects gate, not the geography circle ---
	// A block whose footprint is INSIDE RA must be in_restricted at radius 0 (the circle term
	// is short-circuited off when radius=0, so this asserts the ST_Intersects point gate is
	// alive). This is the case that distinguishes the guarded `ST_Intersects OR (r>0 AND ...)`
	// form from an (incorrect) blanket `ST_DWithin(...,0)` that dropped the planar gate — and
	// from any regression that removed the point gate entirely.
	insideRA := pt(-70.185, 41.0552) // within RA (lng -70.186..-70.184, lat 41.05509..41.05536)
	if r := check(insideRA, 0); !r.InRestricted {
		t.Fatalf("(c2) block inside RA should be in_restricted at radius 0 (planar gate), got %+v", r)
	}

	// --- (d) field gate: block outside every mooring field -> in_mooring_field false, any radius ---
	outside := pt(-70.180, 41.030) // south of the field
	if r := check(outside, 0); r.InMooringField {
		t.Fatalf("(d) block outside the field should NOT be in_mooring_field at radius 0, got %+v", r)
	}
	if r := check(outside, 20); r.InMooringField {
		t.Fatalf("(d) block outside the field should NOT be in_mooring_field at radius 20, got %+v", r)
	}
	// block inside the field -> in_mooring_field true
	if r := check(pt(-70.180, 41.045), 0); !r.InMooringField {
		t.Fatalf("(d) block inside the field should be in_mooring_field, got %+v", r)
	}

	// --- (e) fits: inside a field, clear of restricted + neighbors, radius>0 -> all false ---
	// Far from M (~555 m) and far from RA, inside the field.
	fits := check(pt(-70.182, 41.045), 20)
	if !fits.InMooringField || fits.InRestricted || fits.TooClose {
		t.Fatalf("(e) candidate should fit (in field, not restricted, not too close), got %+v", fits)
	}
}
