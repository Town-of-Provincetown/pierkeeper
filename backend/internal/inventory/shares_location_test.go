package inventory_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
)

// TestInventorySharesLocation proves a group shares its own point with the places beneath it,
// but only when it has a point of its own; a unit can never share, and the returned node
// carries the flag.
func TestInventorySharesLocation(t *testing.T) {
	svc, tid, _ := newInventoryService(t, "shares-loc")
	ctx := context.Background()
	actor := inventory.Actor{Email: "boss@inv.test"}

	root, err := svc.CreateRoot(ctx, tid, actor, "Kayak racks", "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	// A location with no point yet, and a spot under it.
	loc, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Washington Ave"})
	if err != nil {
		t.Fatalf("location: %v", err)
	}
	spot, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: loc.ID, Kind: "unit", Name: "001"})
	if err != nil {
		t.Fatalf("spot: %v", err)
	}

	yes := true
	// Sharing is refused on a group that has no point of its own.
	if _, err := svc.UpdateNode(ctx, tid, actor, loc.ID, inventory.UpdateInput{SharesLocation: &yes}); fieldOf(err) != "sharesLocation" {
		t.Fatalf("share without a point: want field sharesLocation, got %v (field %q)", err, fieldOf(err))
	}
	// Sharing is refused on a unit (it holds no places).
	if _, err := svc.UpdateNode(ctx, tid, actor, spot.ID, inventory.UpdateInput{SharesLocation: &yes}); fieldOf(err) != "sharesLocation" {
		t.Fatalf("share on a unit: want field sharesLocation, got %v", err)
	}

	// Give the location a point, then sharing is allowed and the flag comes back on.
	pt := `{"type":"Point","coordinates":[-70.18,42.05]}`
	if _, err := svc.UpdateNode(ctx, tid, actor, loc.ID, inventory.UpdateInput{GeomJSON: &pt}); err != nil {
		t.Fatalf("set point: %v", err)
	}
	shared, err := svc.UpdateNode(ctx, tid, actor, loc.ID, inventory.UpdateInput{SharesLocation: &yes})
	if err != nil {
		t.Fatalf("share with a point: %v", err)
	}
	if !shared.SharesLocation {
		t.Fatal("the shared location should report SharesLocation true")
	}

	// Turning it off is always allowed.
	no := false
	off, err := svc.UpdateNode(ctx, tid, actor, loc.ID, inventory.UpdateInput{SharesLocation: &no})
	if err != nil || off.SharesLocation {
		t.Fatalf("stop sharing: err=%v sharesLocation=%v", err, off.SharesLocation)
	}
}
