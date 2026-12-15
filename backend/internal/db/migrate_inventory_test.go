package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventoryMigration proves 0079 replaces the flat permit_spots list with an inventory
// tree (inventory_nodes, inventory_trait_defs, permit_type_inventory — each RLS forced), and
// that it moves today's spots into that tree without losing any existing reference:
//   - a spots-mode permit type gets one root group (named after the type) plus one unit per
//     spot, keeping the spot's id; a blank label becomes "Spot N"
//   - a permit/application pointing at a spot keeps pointing at the same id, now a unit
//   - a permit type that merely OWNS an orphaned permit_spots row (its mode is something
//     else) still gets its spot migrated into its own root, but is not linked or switched
//   - permit_spots is gone, and the new partial unique index enforces one active permit per
//     unit
//
// It also proves the down migration restores permit_spots (for a type the up migration
// actually linked) and that 0079 round-trips cleanly.
func TestInventoryMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(78); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 78: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	// --- seed at 78 ---

	var tid uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('inv79','Inv79') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}

	var glID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1,'4200-KAYAK','Kayak rack fees') RETURNING id`,
		tid).Scan(&glID); err != nil {
		t.Fatalf("gl code: %v", err)
	}

	// The spots-mode type: two spots, labels "A1" and "" (blank -> "Spot 2").
	var ptSpots uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1,'Kayak rack','kayak-rack',12000,$2,true,'annual','spots') RETURNING id`,
		tid, glID).Scan(&ptSpots); err != nil {
		t.Fatalf("permit type (spots): %v", err)
	}

	var spotA1 uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_spots (tenant_id, permit_type_id, label, geom)
		 VALUES ($1,$2,'A1', ST_SetSRID(ST_MakePoint(-70.18,42.05),4326)) RETURNING id`,
		tid, ptSpots).Scan(&spotA1); err != nil {
		t.Fatalf("spot A1: %v", err)
	}
	var spot2 uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_spots (tenant_id, permit_type_id, label, geom)
		 VALUES ($1,$2,'', ST_SetSRID(ST_MakePoint(-70.181,42.051),4326)) RETURNING id`,
		tid, ptSpots).Scan(&spot2); err != nil {
		t.Fatalf("spot 2: %v", err)
	}

	// An identity + tenant membership to hold the permit / submit the application.
	var identityID, userID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO identities (email, status) VALUES ('inv79@example.com','active') RETURNING id`).Scan(&identityID); err != nil {
		t.Fatalf("identity: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1,$2,'inv79@example.com','user') RETURNING id`,
		tid, identityID).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}

	// One ACTIVE permit on spot A1.
	var permitID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_spot_id, status)
		 VALUES ($1,$2,$3,$4,'active') RETURNING id`,
		tid, ptSpots, userID, spotA1).Scan(&permitID); err != nil {
		t.Fatalf("permit: %v", err)
	}

	// One application referencing spot 2.
	var appID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, permit_spot_id, status)
		 VALUES ($1,$2,$3,1,$4,'submitted') RETURNING id`,
		tid, userID, ptSpots, spot2).Scan(&appID); err != nil {
		t.Fatalf("application: %v", err)
	}

	// Orphan case: a second permit type whose mode is 'none' (switched away from spots, say)
	// but which still owns a permit_spots row that an application still references.
	var ptNone uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1,'Dock pass','dock-pass',5000,$2,true,'annual','none') RETURNING id`,
		tid, glID).Scan(&ptNone); err != nil {
		t.Fatalf("permit type (none): %v", err)
	}
	var orphanSpot uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_spots (tenant_id, permit_type_id, label, geom)
		 VALUES ($1,$2,'Orphan', ST_SetSRID(ST_MakePoint(-70.19,42.06),4326)) RETURNING id`,
		tid, ptNone).Scan(&orphanSpot); err != nil {
		t.Fatalf("orphan spot: %v", err)
	}
	var orphanAppID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, permit_spot_id, status)
		 VALUES ($1,$2,$3,2,$4,'submitted') RETURNING id`,
		tid, userID, ptNone, orphanSpot).Scan(&orphanAppID); err != nil {
		t.Fatalf("orphan application: %v", err)
	}

	// --- up to 79 ---

	if err := m.Migrate(79); err != nil {
		t.Fatalf("migrate to 79: %v", err)
	}

	for _, tbl := range []string{"inventory_nodes", "inventory_trait_defs", "permit_type_inventory"} {
		var forced bool
		if err := pool.QueryRow(ctx,
			`SELECT relforcerowsecurity FROM pg_class WHERE relname=$1`, tbl).Scan(&forced); err != nil {
			t.Fatalf("%s rls lookup: %v", tbl, err)
		}
		if !forced {
			t.Fatalf("%s must FORCE row level security", tbl)
		}
		var hasPolicy bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_policies WHERE tablename=$1 AND policyname='tenant_isolation')`,
			tbl).Scan(&hasPolicy); err != nil || !hasPolicy {
			t.Fatalf("%s needs the tenant_isolation policy: %v %v", tbl, hasPolicy, err)
		}
	}

	// One root named after the spots type, linked via permit_type_inventory.
	var rootID uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT node_id FROM permit_type_inventory WHERE tenant_id=$1 AND permit_type_id=$2`,
		tid, ptSpots).Scan(&rootID); err != nil {
		t.Fatalf("permit_type_inventory link for the spots type: %v", err)
	}
	var rootName, rootKind string
	var rootParent *uuid.UUID
	var rootRootID uuid.UUID
	var rootPath []uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT name, kind, parent_id, root_id, path FROM inventory_nodes WHERE id=$1`,
		rootID).Scan(&rootName, &rootKind, &rootParent, &rootRootID, &rootPath); err != nil {
		t.Fatalf("root node: %v", err)
	}
	if rootKind != "group" || rootParent != nil || rootRootID != rootID || rootName != "Kayak rack" {
		t.Fatalf("root node wrong: name=%q kind=%q parent=%v root_id=%v", rootName, rootKind, rootParent, rootRootID)
	}
	if len(rootPath) != 1 || rootPath[0] != rootID {
		t.Fatalf("root path = %v, want [%v]", rootPath, rootID)
	}

	// The two units keep the old spot ids; path = [root, unit].
	var a1Name, a1Kind string
	var a1Parent, a1Root uuid.UUID
	var a1Path []uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT name, kind, parent_id, root_id, path FROM inventory_nodes WHERE id=$1`,
		spotA1).Scan(&a1Name, &a1Kind, &a1Parent, &a1Root, &a1Path); err != nil {
		t.Fatalf("unit A1: %v", err)
	}
	if a1Kind != "unit" || a1Name != "A1" || a1Parent != rootID || a1Root != rootID {
		t.Fatalf("unit A1 wrong: name=%q kind=%q parent=%v root=%v", a1Name, a1Kind, a1Parent, a1Root)
	}
	if len(a1Path) != 2 || a1Path[0] != rootID || a1Path[1] != spotA1 {
		t.Fatalf("unit A1 path = %v, want [%v %v]", a1Path, rootID, spotA1)
	}

	var spot2Name, spot2Kind string
	var spot2Parent, spot2Root uuid.UUID
	var spot2Path []uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT name, kind, parent_id, root_id, path FROM inventory_nodes WHERE id=$1`,
		spot2).Scan(&spot2Name, &spot2Kind, &spot2Parent, &spot2Root, &spot2Path); err != nil {
		t.Fatalf("unit spot2: %v", err)
	}
	if spot2Kind != "unit" || spot2Name != "Spot 2" || spot2Parent != rootID || spot2Root != rootID {
		t.Fatalf("blank-labeled spot should become unit %q under %v, got kind=%q name=%q parent=%v root=%v",
			"Spot 2", rootID, spot2Kind, spot2Name, spot2Parent, spot2Root)
	}
	if len(spot2Path) != 2 || spot2Path[0] != rootID || spot2Path[1] != spot2 {
		t.Fatalf("unit spot2 path = %v, want [%v %v]", spot2Path, rootID, spot2)
	}

	// Exactly one permit_type_inventory row links the spots type to its root.
	var linkCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM permit_type_inventory WHERE permit_type_id=$1`, ptSpots).Scan(&linkCount); err != nil {
		t.Fatalf("spots type link count: %v", err)
	}
	if linkCount != 1 {
		t.Fatalf("spots type should have exactly one permit_type_inventory row, got %d", linkCount)
	}

	// The type switched to inventory mode.
	var mode string
	if err := pool.QueryRow(ctx, `SELECT spatial_mode FROM permit_types WHERE id=$1`, ptSpots).Scan(&mode); err != nil {
		t.Fatalf("permit type mode: %v", err)
	}
	if mode != "inventory" {
		t.Fatalf("spots type spatial_mode = %q, want inventory", mode)
	}

	// permits/permit_applications now point at the unit via inventory_unit_id.
	var permitUnit uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT inventory_unit_id FROM permits WHERE id=$1`, permitID).Scan(&permitUnit); err != nil {
		t.Fatalf("permit inventory_unit_id: %v", err)
	}
	if permitUnit != spotA1 {
		t.Fatalf("permit.inventory_unit_id = %v, want spot A1 %v", permitUnit, spotA1)
	}
	var appUnit uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT inventory_unit_id FROM permit_applications WHERE id=$1`, appID).Scan(&appUnit); err != nil {
		t.Fatalf("application inventory_unit_id: %v", err)
	}
	if appUnit != spot2 {
		t.Fatalf("application.inventory_unit_id = %v, want spot 2 %v", appUnit, spot2)
	}

	// permit_spots is gone.
	var spotsTableExists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='permit_spots')`).Scan(&spotsTableExists); err != nil {
		t.Fatalf("permit_spots exists check: %v", err)
	}
	if spotsTableExists {
		t.Fatal("permit_spots should be dropped after 0079 up")
	}

	// Orphan case: the 'none' type's spot still migrated, under its OWN root, but the type
	// kept its mode and got no permit_type_inventory link.
	var orphanRootID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT root_id FROM inventory_nodes WHERE id=$1`, orphanSpot).Scan(&orphanRootID); err != nil {
		t.Fatalf("orphan unit: %v", err)
	}
	var orphanRootName, orphanRootKind string
	if err := pool.QueryRow(ctx,
		`SELECT name, kind FROM inventory_nodes WHERE id=$1`, orphanRootID).Scan(&orphanRootName, &orphanRootKind); err != nil {
		t.Fatalf("orphan root: %v", err)
	}
	if orphanRootKind != "group" || orphanRootName != "Dock pass" || orphanRootID == rootID {
		t.Fatalf("orphan root wrong: name=%q kind=%q id=%v (main root=%v)", orphanRootName, orphanRootKind, orphanRootID, rootID)
	}
	var orphanLinkCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM permit_type_inventory WHERE permit_type_id=$1`, ptNone).Scan(&orphanLinkCount); err != nil {
		t.Fatalf("orphan link count: %v", err)
	}
	if orphanLinkCount != 0 {
		t.Fatalf("the 'none' type should have no permit_type_inventory link, got %d", orphanLinkCount)
	}
	var orphanMode string
	if err := pool.QueryRow(ctx, `SELECT spatial_mode FROM permit_types WHERE id=$1`, ptNone).Scan(&orphanMode); err != nil {
		t.Fatalf("orphan type mode: %v", err)
	}
	if orphanMode != "none" {
		t.Fatalf("the 'none' type's spatial_mode changed to %q, want none", orphanMode)
	}
	var orphanAppUnit uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT inventory_unit_id FROM permit_applications WHERE id=$1`, orphanAppID).Scan(&orphanAppUnit); err != nil {
		t.Fatalf("orphan application inventory_unit_id: %v", err)
	}
	if orphanAppUnit != orphanSpot {
		t.Fatalf("orphan application.inventory_unit_id = %v, want %v", orphanAppUnit, orphanSpot)
	}

	// A second ACTIVE permit on the same unit violates the new partial unique index.
	if _, err := pool.Exec(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, inventory_unit_id, status)
		 VALUES ($1,$2,$3,$4,'active')`,
		tid, ptSpots, userID, spotA1); err == nil {
		t.Fatal("a second active permit on the same unit should violate permits_active_unit_key")
	} else if !strings.Contains(err.Error(), "permits_active_unit_key") {
		t.Fatalf("expected a permits_active_unit_key violation, got: %v", err)
	}

	// --- down to 78 ---

	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0079: %v", err)
	}

	var spotsTableExistsAfterDown bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='permit_spots')`).Scan(&spotsTableExistsAfterDown); err != nil {
		t.Fatalf("permit_spots exists check after down: %v", err)
	}
	if !spotsTableExistsAfterDown {
		t.Fatal("permit_spots should be restored after 0079 down")
	}

	var restoredCount int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM permit_spots WHERE id IN ($1,$2)`, spotA1, spot2).Scan(&restoredCount); err != nil {
		t.Fatalf("restored spot count: %v", err)
	}
	if restoredCount != 2 {
		t.Fatalf("expected both original spot ids restored into permit_spots, got %d", restoredCount)
	}

	var restoredPermitSpot uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT permit_spot_id FROM permits WHERE id=$1`, permitID).Scan(&restoredPermitSpot); err != nil {
		t.Fatalf("restored permit.permit_spot_id: %v", err)
	}
	if restoredPermitSpot != spotA1 {
		t.Fatalf("permit.permit_spot_id after down = %v, want %v", restoredPermitSpot, spotA1)
	}
	var restoredAppSpot uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT permit_spot_id FROM permit_applications WHERE id=$1`, appID).Scan(&restoredAppSpot); err != nil {
		t.Fatalf("restored application.permit_spot_id: %v", err)
	}
	if restoredAppSpot != spot2 {
		t.Fatalf("application.permit_spot_id after down = %v, want %v", restoredAppSpot, spot2)
	}

	// The orphan application's unit had no permit_spots row to come back as (its type was
	// never in spots mode, so the up migration linked no permit_type_inventory row for it).
	// Down documents this with a WARNING and clears the reference; assert the clearing here.
	var orphanAppSpotAfterDown *uuid.UUID
	if err := pool.QueryRow(ctx,
		`SELECT permit_spot_id FROM permit_applications WHERE id=$1`, orphanAppID).Scan(&orphanAppSpotAfterDown); err != nil {
		t.Fatalf("orphan application.permit_spot_id after down: %v", err)
	}
	if orphanAppSpotAfterDown != nil {
		t.Fatalf("orphan application.permit_spot_id after down = %v, want NULL", *orphanAppSpotAfterDown)
	}

	var modeAfterDown string
	if err := pool.QueryRow(ctx, `SELECT spatial_mode FROM permit_types WHERE id=$1`, ptSpots).Scan(&modeAfterDown); err != nil {
		t.Fatalf("permit type mode after down: %v", err)
	}
	if modeAfterDown != "spots" {
		t.Fatalf("permit type spatial_mode after down = %q, want spots", modeAfterDown)
	}

	var inventoryTablesLeft int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM information_schema.tables
		 WHERE table_name IN ('inventory_nodes','inventory_trait_defs','permit_type_inventory')`).Scan(&inventoryTablesLeft); err != nil {
		t.Fatalf("inventory tables check after down: %v", err)
	}
	if inventoryTablesLeft != 0 {
		t.Fatalf("0079 down should drop all three inventory tables, %d remain", inventoryTablesLeft)
	}

	// --- re-apply 79: clean round-trip ---

	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0079: %v", err)
	}
	var spotsTableExistsAgain bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='permit_spots')`).Scan(&spotsTableExistsAgain); err != nil {
		t.Fatalf("permit_spots exists check after re-apply: %v", err)
	}
	if spotsTableExistsAgain {
		t.Fatal("permit_spots should be dropped again after re-applying 0079")
	}
	var modeAfterReapply string
	if err := pool.QueryRow(ctx, `SELECT spatial_mode FROM permit_types WHERE id=$1`, ptSpots).Scan(&modeAfterReapply); err != nil {
		t.Fatalf("permit type mode after re-apply: %v", err)
	}
	if modeAfterReapply != "inventory" {
		t.Fatalf("permit type spatial_mode after re-apply = %q, want inventory", modeAfterReapply)
	}
}

// TestInventoryMigrationRejectsSharedActiveSpot proves 0079's up-migration pre-check: two
// ACTIVE permits sharing one permit_spots row (a state the app can't reach, since nothing
// before 0079 enforces it, but one raw SQL or a bug could leave behind) must stop the
// migration outright — the new permits_active_unit_key index could not otherwise be
// created. Runs against its own fresh database, separate from TestInventoryMigration.
func TestInventoryMigrationRejectsSharedActiveSpot(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(78); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 78: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	var tid uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('inv79c','Inv79c') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	var glID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1,'4200-KAYAK','Kayak rack fees') RETURNING id`,
		tid).Scan(&glID); err != nil {
		t.Fatalf("gl code: %v", err)
	}
	var ptSpots uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1,'Kayak rack','kayak-rack',12000,$2,true,'annual','spots') RETURNING id`,
		tid, glID).Scan(&ptSpots); err != nil {
		t.Fatalf("permit type: %v", err)
	}
	var spotID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO permit_spots (tenant_id, permit_type_id, label, geom)
		 VALUES ($1,$2,'A1', ST_SetSRID(ST_MakePoint(-70.18,42.05),4326)) RETURNING id`,
		tid, ptSpots).Scan(&spotID); err != nil {
		t.Fatalf("spot: %v", err)
	}

	// Two holders, two ACTIVE permits, the SAME spot — nothing before 0079 stops this.
	for i, email := range []string{"inv79c-1@example.com", "inv79c-2@example.com"} {
		var identityID, userID uuid.UUID
		if err := pool.QueryRow(ctx,
			`INSERT INTO identities (email, status) VALUES ($1,'active') RETURNING id`, email).Scan(&identityID); err != nil {
			t.Fatalf("identity %d: %v", i, err)
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1,$2,$3,'user') RETURNING id`,
			tid, identityID, email).Scan(&userID); err != nil {
			t.Fatalf("user %d: %v", i, err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_spot_id, status)
			 VALUES ($1,$2,$3,$4,'active')`, tid, ptSpots, userID, spotID); err != nil {
			t.Fatalf("seed shared-spot active permit %d: %v", i, err)
		}
	}

	if err := m.Migrate(79); err == nil {
		t.Fatal("migrate to 79 should fail: two active permits share one spot")
	} else if !strings.Contains(err.Error(), "0079: two active permits share one spot") {
		t.Fatalf("expected the 0079 pre-check message, got: %v", err)
	}
}
