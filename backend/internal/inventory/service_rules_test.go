package inventory_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// newInventoryService migrates a fresh database, adds a tenant and returns the service.
func newInventoryService(t *testing.T, slug string) (*inventory.Service, uuid.UUID, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	t.Cleanup(superPool.Close)
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ($1,'Inv') RETURNING id`, slug).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(appPool.Close)
	return inventory.NewService(db.NewStore(appPool)), tid, superPool
}

func fieldOf(err error) string {
	if fe, ok := errors.AsType[*inventory.FieldError](err); ok {
		return fe.Field
	}
	return ""
}

func messageOf(err error) string {
	if fe, ok := errors.AsType[*inventory.FieldError](err); ok {
		return fe.Message
	}
	return ""
}

// assertNoCycle checks every node of every tree: its path is its parent's path plus itself,
// and no id appears twice in a path.
func assertNoCycle(t *testing.T, svc *inventory.Service, tid uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	roots, err := svc.ListRoots(ctx, tid)
	if err != nil {
		t.Fatalf("list roots: %v", err)
	}
	for _, r := range roots {
		tree, err := svc.Tree(ctx, tid, r.ID, true)
		if err != nil {
			t.Fatalf("tree: %v", err)
		}
		by := map[uuid.UUID]inventory.Node{}
		for _, n := range tree.Nodes {
			by[n.ID] = n
		}
		for _, n := range tree.Nodes {
			seen := map[uuid.UUID]bool{}
			for _, id := range n.Path {
				if seen[id] {
					t.Fatalf("cycle: %s has path %v", n.Name, n.Path)
				}
				seen[id] = true
			}
			if n.ParentID == nil {
				continue
			}
			p, ok := by[*n.ParentID]
			if !ok || !slices.Equal(append(slices.Clone(p.Path), n.ID), n.Path) || n.RootID != r.ID {
				t.Fatalf("broken path: %s path %v, parent %+v", n.Name, n.Path, p)
			}
		}
	}
}

// TestInventoryConcurrentSwapMove: two transactions move X under Y and Y under X at the same
// time. The root lock runs them one after the other: exactly one succeeds, the other sees the
// new state and refuses the cycle. It runs for groups in one tree and in two trees.
func TestInventoryConcurrentSwapMove(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "inv-swap")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	r1, err := svc.CreateRoot(ctx, tid, actor, "Beach", "")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.CreateRoot(ctx, tid, actor, "Dock", "")
	if err != nil {
		t.Fatal(err)
	}
	group := func(parent uuid.UUID, name string) inventory.Node {
		t.Helper()
		n, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: parent, Kind: "group", Name: name})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return n
	}
	for i := range 12 {
		x := group(r1.ID, "X")
		yParent := r1.ID
		if i%2 == 1 {
			yParent = r2.ID // across two trees: both roots are locked, in uuid order
		}
		y := group(yParent, "Y")
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, 2)
		for j, mv := range [][2]uuid.UUID{{x.ID, y.ID}, {y.ID, x.ID}} {
			wg.Add(1)
			go func(j int, node, parent uuid.UUID) {
				defer wg.Done()
				<-start
				_, errs[j] = svc.UpdateNode(ctx, tid, actor, node, inventory.UpdateInput{ParentID: &parent})
			}(j, mv[0], mv[1])
		}
		close(start)
		wg.Wait()
		ok := 0
		for _, e := range errs {
			if e == nil {
				ok++
			} else if fieldOf(e) != "parentId" {
				t.Fatalf("round %d: the losing move failed with %v, want a parentId refusal", i, e)
			}
		}
		if ok != 1 {
			t.Fatalf("round %d: %d moves succeeded (%v), want exactly 1", i, ok, errs)
		}
		assertNoCycle(t, svc, tid)
	}
}

// TestInventoryPositions: an explicit position moves later siblings down; a move without a
// position goes last; a copy sits right after its source.
func TestInventoryPositions(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "inv-pos")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	root, _ := svc.CreateRoot(ctx, tid, actor, "Beach", "")
	rack, _ := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Rack"})
	other, _ := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Other"})
	units, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack.ID, Prefix: "  Slot  ", Start: 1, Count: 3})
	if err != nil || units[0].Name != "Slot 1" {
		t.Fatalf("bulk with a padded prefix: %v %+v", err, units)
	}
	dashed, _ := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: other.ID, Prefix: "A-", Start: 1, Count: 2})
	if dashed[0].Name != "A-1" {
		t.Fatalf("prefix ending in a dash: %q", dashed[0].Name)
	}

	order := func(parent uuid.UUID) []string {
		t.Helper()
		tree, err := svc.Tree(ctx, tid, root.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		var kids []inventory.Node
		for _, n := range tree.Nodes {
			if n.ParentID != nil && *n.ParentID == parent {
				kids = append(kids, n)
			}
		}
		slices.SortStableFunc(kids, func(a, b inventory.Node) int { return a.Position - b.Position })
		names := []string{}
		for _, k := range kids {
			names = append(names, k.Name)
		}
		return names
	}

	// Move A-1 into the rack at position 0: it goes first, the slots move down.
	zero := 0
	if _, err := svc.UpdateNode(ctx, tid, actor, dashed[0].ID, inventory.UpdateInput{ParentID: &rack.ID, Position: &zero}); err != nil {
		t.Fatalf("move with a position: %v", err)
	}
	if got := order(rack.ID); !slices.Equal(got, []string{"A-1", "Slot 1", "Slot 2", "Slot 3"}) {
		t.Fatalf("after a move to position 0: %v", got)
	}
	// Move A-2 without a position: it goes last.
	if _, err := svc.UpdateNode(ctx, tid, actor, dashed[1].ID, inventory.UpdateInput{ParentID: &rack.ID}); err != nil {
		t.Fatalf("move to the end: %v", err)
	}
	if got := order(rack.ID); !slices.Equal(got, []string{"A-1", "Slot 1", "Slot 2", "Slot 3", "A-2"}) {
		t.Fatalf("after a move to the end: %v", got)
	}
	// Reorder in place: Slot 3 to position 1.
	one := 1
	if _, err := svc.UpdateNode(ctx, tid, actor, units[2].ID, inventory.UpdateInput{Position: &one}); err != nil {
		t.Fatalf("reorder: %v", err)
	}
	if got := order(rack.ID); !slices.Equal(got, []string{"A-1", "Slot 3", "Slot 1", "Slot 2", "A-2"}) {
		t.Fatalf("after a reorder: %v", got)
	}
	// A copy of Slot 1 sits right after it.
	if _, err := svc.Duplicate(ctx, tid, actor, units[0].ID, "Slot 1 copy", ""); err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if got := order(rack.ID); !slices.Equal(got, []string{"A-1", "Slot 3", "Slot 1", "Slot 1 copy", "Slot 2", "A-2"}) {
		t.Fatalf("after a duplicate: %v", got)
	}
	// Rack copy goes right after Rack, before Other.
	if _, err := svc.Duplicate(ctx, tid, actor, rack.ID, "Rack copy", ""); err != nil {
		t.Fatalf("duplicate rack: %v", err)
	}
	if got := order(root.ID); !slices.Equal(got, []string{"Rack", "Rack copy", "Other"}) {
		t.Fatalf("root children after a duplicate: %v", got)
	}
}

// TestInventoryGeometry: the database checks every shape before it is stored.
func TestInventoryGeometry(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "inv-geom")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	root, _ := svc.CreateRoot(ctx, tid, actor, "Beach", "")

	bad := map[string]string{
		"2-point polygon":    `{"type":"Polygon","coordinates":[[[-70.18,42.05],[-70.17,42.05]]]}`,
		"bowtie polygon":     `{"type":"Polygon","coordinates":[[[0,0],[1,1],[1,0],[0,1],[0,0]]]}`,
		"1-coordinate point": `{"type":"Point","coordinates":[-70.18]}`,
		"line":               `{"type":"LineString","coordinates":[[0,0],[1,1]]}`,
		"out of bounds":      `{"type":"Point","coordinates":[-270,42]}`,
		"not json":           `{"type":`,
		"unknown srid":       `{"type":"Point","coordinates":[1,2],"crs":{"type":"name","properties":{"name":"EPSG:999999"}}}`,
		"unclosed polygon":   `{"type":"Polygon","coordinates":[[[0,0],[1,0],[1,1],[0,1]]]}`,
	}
	for name, g := range bad {
		if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "U", GeomJSON: g}); fieldOf(err) != "geom" {
			t.Fatalf("%s: got %v, want a geom refusal", name, err)
		}
	}
	// A refused shape on update does not end the transaction and changes nothing.
	u, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "U",
		GeomJSON: `{"type":"Point","coordinates":[-70.18,42.05]}`})
	if err != nil || u.GeomJSON == "" || u.MarkerPoint == nil {
		t.Fatalf("a good point: %v %+v", err, u)
	}
	bow := bad["bowtie polygon"]
	if _, err := svc.UpdateNode(ctx, tid, actor, u.ID, inventory.UpdateInput{GeomJSON: &bow}); fieldOf(err) != "geom" {
		t.Fatalf("update with a bowtie: %v", err)
	}
	// The OGC CRS84 names mean lng/lat on WGS 84: stored as they are.
	for _, name := range []string{"urn:ogc:def:crs:OGC:1.3:CRS84", "urn:ogc:def:crs:OGC::CRS84", "OGC:CRS84"} {
		g := `{"type":"Point","coordinates":[-70.19,42.06],"crs":{"type":"name","properties":{"name":"` + name + `"}}}`
		c, err := svc.UpdateNode(ctx, tid, actor, u.ID, inventory.UpdateInput{GeomJSON: &g})
		if err != nil || c.MarkerPoint == nil || c.MarkerPoint[0] != -70.19 || c.MarkerPoint[1] != 42.06 {
			t.Fatalf("CRS84 %q: %v %+v", name, err, c.MarkerPoint)
		}
	}
	// A shape in Web Mercator (EPSG:3857) is reprojected to lng/lat, not relabeled.
	merc := `{"type":"Point","coordinates":[-7812552.0,5167000.0],"crs":{"type":"name","properties":{"name":"EPSG:3857"}}}`
	m, err := svc.UpdateNode(ctx, tid, actor, u.ID, inventory.UpdateInput{GeomJSON: &merc})
	if err != nil || m.MarkerPoint == nil || m.MarkerPoint[0] < -71 || m.MarkerPoint[0] > -70 || m.MarkerPoint[1] < 41 || m.MarkerPoint[1] > 43 {
		t.Fatalf("reprojected point: %v %+v", err, m.MarkerPoint)
	}
}

// TestInventoryInputLimits: names, prefixes and text trait values have limits, and a schema
// change that a unit no longer fits names the unit and the trait.
func TestInventoryInputLimits(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "inv-limits")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	long := strings.Repeat("x", 201)
	if _, err := svc.CreateRoot(ctx, tid, actor, long, ""); fieldOf(err) != "name" {
		t.Fatalf("a long root name: %v", err)
	}
	root, _ := svc.CreateRoot(ctx, tid, actor, "Beach", "")
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "   "}); fieldOf(err) != "name" {
		t.Fatalf("a blank name: %v", err)
	}
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: root.ID, Prefix: strings.Repeat("p", 101), Start: 1, Count: 1}); fieldOf(err) != "prefix" {
		t.Fatalf("a long prefix: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "level", Label: "Level", FieldType: "select", Options: []string{"ground", "top"}},
		{Key: "note", Label: "Note", FieldType: "text"},
		{Key: "weight", Label: "Weight", FieldType: "number"},
		{Key: "covered", Label: "Covered", FieldType: "boolean"},
	}); err != nil {
		t.Fatal(err)
	}
	for k, bad := range map[string]string{"level": "   ", "weight": "   ", "covered": "   "} {
		if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "Blank " + k,
			Traits: map[string]any{k: bad}}); fieldOf(err) != "traits" {
			t.Fatalf("whitespace %s trait: got %v, want traits refusal", k, err)
		}
	}
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "Slot 1",
		Traits: map[string]any{"note": long}}); fieldOf(err) != "traits" {
		t.Fatalf("a long text trait: %v", err)
	}
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "Slot 3",
		Traits: map[string]any{"level": "top"}}); err != nil {
		t.Fatal(err)
	}
	n, _ := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "unit", Name: "Slot 4"})
	if _, err := svc.UpdateNode(ctx, tid, actor, n.ID, inventory.UpdateInput{Name: &long}); fieldOf(err) != "name" {
		t.Fatalf("a long new name: %v", err)
	}
	_, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "level", Label: "Level", FieldType: "select", Options: []string{"ground"}},
		{Key: "note", Label: "Note", FieldType: "text"},
	})
	if fieldOf(err) != "traitDefs" || !strings.Contains(messageOf(err), `Slot 3 has Level = "top", which is no longer a choice.`) {
		t.Fatalf("a dropped choice: %v", err)
	}
}

// TestInventoryDeleteWaitsForGrant: a delete cannot remove a unit that a grant is adding a
// permit on. The delete waits for the grant's transaction, then refuses with ErrInUse, and the
// permit keeps its unit (the reference is ON DELETE SET NULL, so a lost race would clear it).
func TestInventoryDeleteWaitsForGrant(t *testing.T) {
	svc, tid, superPool := newInventoryService(t, "inv-race")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	root, _ := svc.CreateRoot(ctx, tid, actor, "Beach", "")
	rack, _ := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Rack"})
	units, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: rack.ID, Prefix: "Slot", Start: 1, Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	var ptID, userID uuid.UUID
	if err := superPool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4500') RETURNING id)
		INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		SELECT $1,'Rack','rack','',0,g.id,true,'annual','none' FROM g RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed type: %v", err)
	}
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'h@race.test',true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT $1,i.id,'h@race.test','user','active' FROM i RETURNING id`, tid).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// The "grant": an active permit on Slot 1, not committed yet.
	grant, err := superPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Rollback(ctx) //nolint:errcheck
	var permitID uuid.UUID
	if err := grant.QueryRow(ctx, `INSERT INTO permits (tenant_id,permit_type_id,holder_user_id,permit_number,status,inventory_unit_id)
		VALUES ($1,$2,$3,'R-1','active',$4) RETURNING id`, tid, ptID, userID, units[0].ID).Scan(&permitID); err != nil {
		t.Fatalf("insert permit: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- svc.DeleteNode(ctx, tid, actor, rack.ID) }()
	select {
	case err := <-done:
		t.Fatalf("the delete did not wait for the grant: %v", err)
	case <-time.After(700 * time.Millisecond):
	}
	if err := grant.Commit(ctx); err != nil {
		t.Fatalf("commit the grant: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, inventory.ErrInUse) {
			t.Fatalf("delete after the grant: %v, want ErrInUse", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the delete still waits after the grant committed")
	}
	var unit *uuid.UUID
	if err := superPool.QueryRow(ctx, `SELECT inventory_unit_id FROM permits WHERE id=$1`, permitID).Scan(&unit); err != nil {
		t.Fatalf("read permit: %v", err)
	}
	if unit == nil || *unit != units[0].ID {
		t.Fatalf("the permit lost its unit: %v", unit)
	}
}

// TestInventoryRootOrder: roots created and copied at the same time get distinct positions.
func TestInventoryRootOrder(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "inv-roots")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}
	first, err := svc.CreateRoot(ctx, tid, actor, "Root 0", "")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 6 {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := svc.CreateRoot(ctx, tid, actor, fmt.Sprintf("Root %d", i+1), "")
			errs <- err
		}(i)
		go func(i int) {
			defer wg.Done()
			_, err := svc.Duplicate(ctx, tid, actor, first.ID, fmt.Sprintf("Copy %d", i+1), "")
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent root change: %v", err)
		}
	}
	roots, err := svc.ListRoots(ctx, tid)
	if err != nil || len(roots) != 13 {
		t.Fatalf("roots: %v %d", err, len(roots))
	}
	seen := map[int]string{}
	for _, r := range roots {
		if other, dup := seen[r.Position]; dup {
			t.Fatalf("%s and %s share position %d", r.Name, other, r.Position)
		}
		seen[r.Position] = r.Name
	}
}
