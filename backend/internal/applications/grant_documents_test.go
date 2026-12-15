package applications

import (
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
)

func permitField(id, ftype, req string, hm bool) gen.ListFieldsForPermitTypeRow {
	return gen.ListFieldsForPermitTypeRow{ID: uuid.MustParse(id), FieldType: ftype, Requirement: req, HmAssigned: hm}
}

func TestApproveRequirementsMet(t *testing.T) {
	docID := "11111111-1111-1111-1111-111111111111"
	textID := "22222222-2222-2222-2222-222222222222"
	pf := []gen.ListFieldsForPermitTypeRow{
		permitField(docID, "document", "required_to_approve", false),
		permitField(textID, "text", "optional", false),
	}
	pschema := []profile.ProfileField{
		{Key: "full_name", Type: "text", Requirement: "required_to_submit"},
		{Key: "boat_card", Type: "document", Requirement: "required_to_approve"},
	}

	// Missing the required-to-approve permit document → not met.
	if approveRequirementsMet(pf, map[string]any{textID: "hi"}, pschema, map[string]any{"full_name": "Ahab"}) {
		t.Fatal("expected NOT met when the required-to-approve document is absent")
	}
	// Permit doc present but the required-to-approve profile document is absent → still not met.
	if approveRequirementsMet(pf, map[string]any{docID: docID}, pschema, map[string]any{"full_name": "Ahab"}) {
		t.Fatal("expected NOT met when the required-to-approve profile document is absent")
	}
	// Both required-to-approve documents present → met.
	if !approveRequirementsMet(pf, map[string]any{docID: docID}, pschema, map[string]any{"full_name": "Ahab", "boat_card": "33333333-3333-3333-3333-333333333333"}) {
		t.Fatal("expected met when every required-to-approve field is present")
	}

	// An HM-assigned required-to-approve field never blocks (the HM fills it at grant).
	hmField := []gen.ListFieldsForPermitTypeRow{permitField(docID, "document", "required_to_approve", true)}
	if !approveRequirementsMet(hmField, map[string]any{}, nil, nil) {
		t.Fatal("expected met — an hm_assigned field is excluded from the approve-gate")
	}
}

func TestCollectGrantDocumentIDs(t *testing.T) {
	docA := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	docB := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	pf := []gen.ListFieldsForPermitTypeRow{
		permitField("cccccccc-cccc-cccc-cccc-cccccccccccc", "document", "optional", false),
		permitField("dddddddd-dddd-dddd-dddd-dddddddddddd", "text", "optional", false),
	}
	appValues := map[string]any{"cccccccc-cccc-cccc-cccc-cccccccccccc": docA, "dddddddd-dddd-dddd-dddd-dddddddddddd": "ignored"}
	pschema := []profile.ProfileField{{Key: "boat_card", Type: "document"}, {Key: "full_name", Type: "text"}}
	pvalues := map[string]any{"boat_card": docB, "full_name": "Ahab"}

	got := collectGrantDocumentIDs(pf, appValues, pschema, pvalues)
	if len(got) != 2 {
		t.Fatalf("expected 2 document ids, got %d (%v)", len(got), got)
	}
	want := map[string]bool{docA: true, docB: true}
	for _, id := range got {
		if !want[id.String()] {
			t.Fatalf("unexpected id %s", id)
		}
	}
}
