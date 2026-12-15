package inventory_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
)

// TestInventoryCodes covers the code rules: units only, trimmed, at most 50 characters,
// unique in the municipality (409 naming the unit that has it), changed or removed with an
// update, and empty on a copy. It also covers a multi-row bulk add with codes and traits.
func TestInventoryCodes(t *testing.T) {
	ctx := context.Background()
	svc, tid, _ := newInventoryService(t, "inv-codes")
	actor := inventory.Actor{Email: "boss@inv.test"}

	root, err := svc.CreateRoot(ctx, tid, actor, "Kayak racks", "")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if _, err := svc.SaveTraitDefs(ctx, tid, actor, root.ID, []inventory.TraitDefInput{
		{Key: "level", Label: "Level", FieldType: "select", Options: []string{"Top", "Bottom"}},
	}); err != nil {
		t.Fatalf("traits: %v", err)
	}
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Bad", Code: "G1"}); fieldOf(err) != "code" {
		t.Fatalf("a group with a code: %v", err)
	}
	ryder, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Ryder St."})
	if err != nil {
		t.Fatalf("group: %v", err)
	}
	if _, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: ryder.ID, Kind: "unit", Name: "X", Code: strings.Repeat("9", 51)}); fieldOf(err) != "code" {
		t.Fatalf("a code that is too long: %v", err)
	}
	u97, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: ryder.ID, Kind: "unit", Name: "Spot 97", Code: "  097 "})
	if err != nil || u97.Code != "097" {
		t.Fatalf("unit with a code: %v %q", err, u97.Code)
	}
	_, err = svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: ryder.ID, Kind: "unit", Name: "Other", Code: "097"})
	if !errors.Is(err, inventory.ErrCodeTaken) || fieldOf(err) != "code" ||
		messageOf(err) != "Code 097 is already used by Ryder St. › 097." {
		t.Fatalf("a duplicate code: %v (%q)", err, messageOf(err))
	}

	// Update: change, keep (its own code is not a clash), remove; a group cannot take one.
	other, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: ryder.ID, Kind: "unit", Name: "Other"})
	if err != nil || other.Code != "" {
		t.Fatalf("unit without a code: %v", err)
	}
	c := "097"
	if _, err := svc.UpdateNode(ctx, tid, actor, other.ID, inventory.UpdateInput{Code: &c}); !errors.Is(err, inventory.ErrCodeTaken) {
		t.Fatalf("update to a used code: %v", err)
	}
	if n, err := svc.UpdateNode(ctx, tid, actor, u97.ID, inventory.UpdateInput{Code: &c}); err != nil || n.Code != "097" {
		t.Fatalf("update to its own code: %v", err)
	}
	// A rows list that is present but empty is refused (not read as the single-row body).
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: ryder.ID, Prefix: "S", Start: 1, Count: 1,
		Rows: []inventory.BulkRow{}}); fieldOf(err) != "rows" || messageOf(err) != "Add at least one row." {
		t.Fatalf("empty rows: %v", err)
	}
	c2 := "098"
	if n, err := svc.UpdateNode(ctx, tid, actor, other.ID, inventory.UpdateInput{Code: &c2}); err != nil || n.Code != "098" {
		t.Fatalf("update to a free code: %v %q", err, n.Code)
	}
	if _, err := svc.UpdateNode(ctx, tid, actor, ryder.ID, inventory.UpdateInput{Code: &c2}); fieldOf(err) != "code" {
		t.Fatalf("a group code by update: %v", err)
	}
	empty := ""
	if n, err := svc.UpdateNode(ctx, tid, actor, other.ID, inventory.UpdateInput{Code: &empty}); err != nil || n.Code != "" {
		t.Fatalf("remove a code: %v", err)
	}

	// Duplicate: the copies get empty codes, because codes are unique.
	cp, err := svc.Duplicate(ctx, tid, actor, ryder.ID, "Ryder St. copy", "")
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	tree, err := svc.Tree(ctx, tid, root.ID, true)
	if err != nil {
		t.Fatalf("tree: %v", err)
	}
	for _, n := range tree.Nodes {
		if n.ParentID != nil && *n.ParentID == cp.ID && n.Code != "" {
			t.Fatalf("a copy kept the code %q", n.Code)
		}
	}

	// Multi-row bulk with codes and traits, in one go.
	wash, err := svc.CreateNode(ctx, tid, actor, inventory.NodeInput{ParentID: root.ID, Kind: "group", Name: "Washington Ave"})
	if err != nil {
		t.Fatalf("group: %v", err)
	}
	units, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: wash.ID, Rows: []inventory.BulkRow{
		{Prefix: "Top", Start: 1, Count: 3, CodeStart: "0001", Traits: map[string]any{"level": "Top"}},
		{Prefix: "Bottom", Start: 1, Count: 2, CodeStart: "0004", Traits: map[string]any{"level": "Bottom"}},
		{Prefix: "Spare", Start: 1, Count: 1},
	}})
	if err != nil || len(units) != 6 {
		t.Fatalf("multi-row bulk: %v %d", err, len(units))
	}
	wantCodes := []string{"0001", "0002", "0003", "0004", "0005", ""}
	wantNames := []string{"Top 1", "Top 2", "Top 3", "Bottom 1", "Bottom 2", "Spare 1"}
	for i, u := range units {
		if u.Code != wantCodes[i] || u.Name != wantNames[i] || u.Position != i {
			t.Fatalf("unit %d = %q/%q pos %d", i, u.Name, u.Code, u.Position)
		}
	}
	if units[4].Traits["level"] != "Bottom" || units[0].Traits["level"] != "Top" {
		t.Fatalf("traits per row: %v %v", units[0].Traits, units[4].Traits)
	}

	// A collision with an existing code refuses the whole request; nothing is written.
	_, err = svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: wash.ID, Rows: []inventory.BulkRow{
		{Prefix: "More", Start: 1, Count: 2, CodeStart: "0090"},
		{Prefix: "Clash", Start: 1, Count: 3, CodeStart: "096"},
	}})
	if !errors.Is(err, inventory.ErrCodeTaken) || messageOf(err) != "Code 097 is already used by Ryder St. › 097." {
		t.Fatalf("bulk collision: %v (%q)", err, messageOf(err))
	}
	after, _ := svc.Tree(ctx, tid, root.ID, true)
	if len(after.Nodes) != len(tree.Nodes)+1+6 {
		t.Fatalf("the refused bulk wrote nodes: %d, want %d", len(after.Nodes), len(tree.Nodes)+7)
	}

	// A row with no prefix: each unit's name is its code.
	coded, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: wash.ID, Rows: []inventory.BulkRow{
		{Count: 2, CodeStart: "0300", Traits: map[string]any{"level": "Top"}},
	}})
	if err != nil || len(coded) != 2 || coded[0].Name != "0300" || coded[1].Name != "0301" || coded[1].Code != "0301" {
		t.Fatalf("no-prefix row: %v %+v", err, coded)
	}
	if _, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: wash.ID, Rows: []inventory.BulkRow{{Count: 2}}}); fieldOf(err) != "prefix" || messageOf(err) != "Give a code start or a name." {
		t.Fatalf("no prefix and no code start: %v", err)
	}

	// The old single-row body still works, with a code start.
	single, err := svc.BulkCreateUnits(ctx, tid, actor, inventory.BulkInput{ParentID: wash.ID, Prefix: "Slot", Start: 1, Count: 2, CodeStart: "240"})
	if err != nil || len(single) != 2 || single[1].Code != "241" {
		t.Fatalf("single-row bulk with codes: %v %+v", err, single)
	}
}
