package inventory_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventoryService walks the tree through its life: create, traits, duplicate, bulk,
// move (and a refused move), retire, delete rules and the trait-schema rules.
func TestInventoryService(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('inv-svc','Inv') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	svc := inventory.NewService(db.NewStore(appPool))
	actor := inventory.Actor{Email: "boss@inv.test"}

	field := func(err error) string {
		if fe, ok := errors.AsType[*inventory.FieldError](err); ok {
			return fe.Field
		}
		return ""
	}

	// --- create a root + a trait schema ---
	if _, err := svc.CreateRoot(ctx, tid, actor, "  ", ""); field(err) != "name" {
		t.Fatalf("blank root name: %v", err)
	}
	root, err := svc.CreateRoot(ctx, tid, actor, "Town Beach", "")
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "Level", Label: "Level", FieldType: "select", Options: []string{"ground"}},
	}); field(err) != "traitDefs" {
		t.Fatalf("bad key: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "level", Label: "Level", FieldType: "select", Options: []string{"ground", "middle", "top"}},
	}); err != nil {
		t.Fatalf("save traits: %v", err)
	}

	// --- two racks: create + duplicate; 12 units by bulk ---
	rack1, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Rack 1"})
	if err != nil {
		t.Fatalf("create rack: %v", err)
	}
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack1.ID, Prefix: "Slot ", Start: 1, Count: 501}); field(err) != "count" {
		t.Fatalf("bulk over the limit: %v", err)
	}
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack1.ID, Prefix: "Slot ", Start: 1, Count: 2,
		Traits: map[string]any{"level": "basement"}}); field(err) != "traits" {
		t.Fatalf("bad trait value: %v", err)
	}
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack1.ID, Prefix: "Slot ", Start: 1, Count: 2,
		Traits: map[string]any{"colour": "red"}}); field(err) != "traits" {
		t.Fatalf("unknown trait: %v", err)
	}
	units, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack1.ID, Prefix: "Slot ", Start: 1, Count: 12,
		Traits: map[string]any{"level": "ground"}})
	if err != nil || len(units) != 12 || units[11].Name != "Slot 12" {
		t.Fatalf("bulk: %v %d", err, len(units))
	}
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: units[0].ID, Kind: "unit", Name: "X"}); field(err) != "parentId" {
		t.Fatalf("unit under a unit: %v", err)
	}
	rack2, err := svc.Duplicate(ctx, tid, actor, rack1.ID, "Rack 2", "")
	if err != nil || rack2.TotalCount != 12 || rack2.Position != rack1.Position+1 {
		t.Fatalf("duplicate: %v %+v", err, rack2)
	}
	tree, err := svc.Tree(ctx, tid, root.ID, true)
	if err != nil || tree.Root.TotalCount != 24 || tree.Root.OpenCount != 24 || len(tree.Nodes) != 27 {
		t.Fatalf("tree: %v root=%d/%d nodes=%d", err, tree.Root.OpenCount, tree.Root.TotalCount, len(tree.Nodes))
	}

	// --- move a unit to the other rack: its path is rewritten ---
	moved, err := svc.UpdateNode(ctx, tid, actor, units[0].ID, inventory.UpdateInput{ParentID: &rack2.ID})
	if err != nil || !slices.Equal(moved.Path, []uuid.UUID{root.ID, rack2.ID, units[0].ID}) || *moved.ParentID != rack2.ID {
		t.Fatalf("move: %v %+v", err, moved)
	}
	// --- move a rack under its own unit, or under itself: refused ---
	if _, err := svc.UpdateNode(ctx, tid, actor, rack2.ID, inventory.UpdateInput{ParentID: &units[0].ID}); field(err) != "parentId" {
		t.Fatalf("move under own unit: %v", err)
	}
	if _, err := svc.UpdateNode(ctx, tid, actor, rack2.ID, inventory.UpdateInput{ParentID: &rack2.ID}); err != nil {
		// Same parent id as itself is a self-move; it must be refused, not ignored.
		if field(err) != "parentId" {
			t.Fatalf("move under itself: %v", err)
		}
	} else {
		t.Fatal("move under itself was accepted")
	}

	// --- move a rack to another root: traits must fit the new root's schema ---
	dock, err := svc.CreateRoot(ctx, tid, actor, "Dock", "")
	if err != nil {
		t.Fatalf("create dock: %v", err)
	}
	if _, err := svc.UpdateNode(ctx, tid, actor, rack1.ID, inventory.UpdateInput{ParentID: &dock.ID}); field(err) != "parentId" {
		t.Fatalf("move to a root without the trait: %v", err)
	}

	// --- retire Rack 1: counts drop; restoring a unit under it is refused ---
	f := false
	if _, err := svc.UpdateNode(ctx, tid, actor, rack1.ID, inventory.UpdateInput{Active: &f}); err != nil {
		t.Fatalf("retire: %v", err)
	}
	roots, err := svc.ListRoots(ctx, tid)
	if err != nil || len(roots) != 2 || roots[0].TotalCount != 13 { // Rack 2 (12) + the moved unit
		t.Fatalf("roots after retire: %v %+v", err, roots)
	}
	if _, err := svc.UpdateNode(ctx, tid, actor, units[1].ID, inventory.UpdateInput{Active: &f}); err != nil {
		t.Fatalf("retire a unit: %v", err)
	}
	tr := true
	if _, err := svc.UpdateNode(ctx, tid, actor, units[1].ID, inventory.UpdateInput{Active: &tr}); field(err) != "active" {
		t.Fatalf("restore under a retired group: %v", err)
	}
	if _, err := svc.UpdateNode(ctx, tid, actor, rack1.ID, inventory.UpdateInput{Active: &tr}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if r, _ := svc.ListRoots(ctx, tid); r[0].TotalCount != 23 { // units[1] stays retired on its own
		t.Fatalf("after restore: %+v", r[0])
	}

	// --- delete: a unit named by a permit is in use; an unused group goes, subtree and all ---
	var ptID, userID uuid.UUID
	if err := superPool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4500') RETURNING id)
		INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		SELECT $1,'Rack','rack','',0,g.id,true,'annual','none' FROM g RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed type: %v", err)
	}
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'h@inv.test',true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT $1,i.id,'h@inv.test','user','active' FROM i RETURNING id`, tid).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO permits (tenant_id,permit_type_id,holder_user_id,permit_number,status,inventory_unit_id)
		VALUES ($1,$2,$3,'R-1','active',$4)`, tid, ptID, userID, units[2].ID); err != nil {
		t.Fatalf("seed permit: %v", err)
	}
	if err := svc.DeleteNode(ctx, tid, actor, rack1.ID); !errors.Is(err, inventory.ErrInUse) {
		t.Fatalf("delete a used rack: %v", err)
	}
	held, _ := svc.Tree(ctx, tid, root.ID, true)
	for _, n := range held.Nodes {
		if n.ID == units[2].ID && (n.Holder == nil || n.Holder.PermitNumber != "R-1" || !n.Taken) {
			t.Fatalf("holder on the taken unit: %+v", n)
		}
	}
	pub, _ := svc.Tree(ctx, tid, root.ID, false)
	for _, n := range pub.Nodes {
		if n.Holder != nil {
			t.Fatal("a non-admin tree carries a holder")
		}
	}
	if err := svc.DeleteNode(ctx, tid, actor, rack2.ID); err != nil {
		t.Fatalf("delete an unused rack: %v", err)
	}
	if after, _ := svc.Tree(ctx, tid, root.ID, true); len(after.Nodes) != 13 { // root + Rack 1 + its 11 (one moved to Rack 2 and went with it)
		t.Fatalf("after delete: %d nodes", len(after.Nodes))
	}
	if err := svc.DeleteNode(ctx, tid, actor, uuid.New()); !errors.Is(err, inventory.ErrNotFound) {
		t.Fatalf("delete unknown: %v", err)
	}

	// --- trait schema: a used key cannot be removed; a value that no longer fits is refused ---
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, nil); !errors.Is(err, inventory.ErrTraitInUse) || field(err) != "traitDefs" {
		t.Fatalf("remove a used trait: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "level", Label: "Level", FieldType: "select", Options: []string{"top"}},
	}); field(err) != "traitDefs" {
		t.Fatalf("drop a used choice: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, units[3].ID, nil); !errors.Is(err, inventory.ErrNotFound) {
		t.Fatalf("traits on a non-root: %v", err)
	}

	// --- every mutation was audited ---
	var n int
	if err := superPool.QueryRow(ctx, `SELECT COUNT(*) FROM admin_audit_log WHERE tenant_id=$1 AND action LIKE 'inventory.%'`, tid).Scan(&n); err != nil || n < 10 {
		t.Fatalf("audit rows: %d %v", n, err)
	}
}
