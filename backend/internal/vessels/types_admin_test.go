package vessels_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// findType returns the AdminVesselType with the given slug (and whether found).
func findType(types []vessels.AdminVesselType, slug string) (vessels.AdminVesselType, bool) {
	for _, t := range types {
		if t.Slug == slug {
			return t, true
		}
	}
	return vessels.AdminVesselType{}, false
}

// fieldByKey returns the AdminTypeField with the given key (and whether found).
func fieldByKey(fs []vessels.AdminTypeField, key string) (vessels.AdminTypeField, bool) {
	for _, f := range fs {
		if f.Key == key {
			return f, true
		}
	}
	return vessels.AdminTypeField{}, false
}

func TestAdmin_ListAllTypesAndBuiltInFields(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	all, err := svc.ListAllTypes(ctx, tid)
	if err != nil {
		t.Fatalf("ListAllTypes: %v", err)
	}
	if len(all) != 7 {
		t.Fatalf("ListAllTypes: want 7 seeded types, got %d", len(all))
	}
	for _, ty := range all {
		if !ty.BuiltIn {
			t.Fatalf("seeded type %q should be built-in", ty.Slug)
		}
		if len(ty.Fields) == 0 {
			t.Fatalf("seeded type %q should have fields", ty.Slug)
		}
		if ty.VesselCount != 0 {
			t.Fatalf("seeded type %q should have 0 vessels, got %d", ty.Slug, ty.VesselCount)
		}
	}

	if got := svc.BuiltInFields(); len(got) != 11 {
		t.Fatalf("BuiltInFields: want 11 catalog entries, got %d", len(got))
	}
}

func TestAdmin_CreateCustomType(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	id, err := svc.CreateType(ctx, tid, vessels.TypeCreateInput{
		Name: "Tall ship", Active: true,
		InsuranceShow: "always", InsuranceRequired: "required",
		Fields: []vessels.TypeFieldInput{
			{Key: "rig_type", Label: "Rig type", Type: "text", Show: "always", Requirement: "optional", BuiltIn: false},
			{Key: "color", Show: "always", Requirement: "optional", BuiltIn: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateType: %v", err)
	}
	if id == uuid.Nil {
		t.Fatalf("CreateType returned nil id")
	}

	all, err := svc.ListAllTypes(ctx, tid)
	if err != nil {
		t.Fatalf("ListAllTypes: %v", err)
	}
	ty, ok := findType(all, "tall-ship")
	if !ok {
		t.Fatalf("custom type not found by derived slug; types=%v", all)
	}
	if ty.BuiltIn {
		t.Fatalf("custom type should be BuiltIn=false")
	}
	if len(ty.Fields) != 2 {
		t.Fatalf("custom type: want 2 fields, got %d", len(ty.Fields))
	}
	// The built-in "color" field must have its label/type derived from the catalog.
	color, ok := fieldByKey(ty.Fields, "color")
	if !ok {
		t.Fatalf("custom type missing the built-in color field")
	}
	if color.Label != "Color" || color.Type != "text" || !color.BuiltIn {
		t.Fatalf("color field: want catalog label/type + BuiltIn, got %+v", color)
	}
}

func TestAdmin_CreateDuplicateSlug(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	// "kayak" is already a seeded slug.
	if _, err := svc.CreateType(ctx, tid, vessels.TypeCreateInput{
		Name: "My Kayak", Slug: "kayak", Active: true,
		InsuranceShow: "always", InsuranceRequired: "optional",
	}); !errors.Is(err, vessels.ErrDuplicateSlug) {
		t.Fatalf("duplicate slug: want ErrDuplicateSlug, got %v", err)
	}
}

func TestAdmin_CreateInvalidInsurance(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	if _, err := svc.CreateType(ctx, tid, vessels.TypeCreateInput{
		Name: "Bad insurance", Active: true,
		InsuranceShow: "sometimes", InsuranceRequired: "optional",
	}); !errors.Is(err, vessels.ErrBadRequest) {
		t.Fatalf("invalid insurance enum: want ErrBadRequest, got %v", err)
	}
}

func TestAdmin_UpdateBuiltInTypeFields(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	pb := typeIDBySlug(ctx, t, store, tid, "powerboat")

	// Replace the field set: a required color (built-in) + a new custom field.
	fields := []vessels.TypeFieldInput{
		{Key: "color", Show: "always", Requirement: "required_to_submit", BuiltIn: true},
		{Key: "nickname", Label: "Nickname", Type: "text", Show: "always", Requirement: "optional", BuiltIn: false},
	}
	if err := svc.UpdateType(ctx, tid, pb, vessels.TypeUpdateInput{Fields: &fields}); err != nil {
		t.Fatalf("UpdateType: %v", err)
	}

	got, err := svc.GetTypeBySlug(ctx, tid, "powerboat")
	if err != nil {
		t.Fatalf("GetTypeBySlug: %v", err)
	}
	if len(got.Fields) != 2 {
		t.Fatalf("field set replaced: want 2 fields, got %d", len(got.Fields))
	}
	color, ok := fieldByKey(got.Fields, "color")
	if !ok || color.Requirement != "required_to_submit" {
		t.Fatalf("color requirement not updated: %+v", color)
	}
	if _, ok := fieldByKey(got.Fields, "nickname"); !ok {
		t.Fatalf("custom nickname field not added")
	}
}

func TestAdmin_BuiltInTypeSlugChangeIgnored(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	pb := typeIDBySlug(ctx, t, store, tid, "powerboat")
	newSlug := "speedboat"
	if err := svc.UpdateType(ctx, tid, pb, vessels.TypeUpdateInput{Slug: &newSlug}); err != nil {
		t.Fatalf("UpdateType slug: %v", err)
	}

	// The slug must remain "powerboat" (built-in slug immutable).
	if _, err := svc.GetTypeBySlug(ctx, tid, "powerboat"); err != nil {
		t.Fatalf("built-in slug should be unchanged: %v", err)
	}
	if _, err := svc.GetTypeBySlug(ctx, tid, "speedboat"); !errors.Is(err, vessels.ErrTypeNotFound) {
		t.Fatalf("slug change should be ignored, got %v", err)
	}
}

func TestAdmin_DeleteCustomType(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	id, err := svc.CreateType(ctx, tid, vessels.TypeCreateInput{
		Name: "Disposable", Active: true,
		InsuranceShow: "always", InsuranceRequired: "optional",
	})
	if err != nil {
		t.Fatalf("CreateType: %v", err)
	}
	if err := svc.DeleteType(ctx, tid, id); err != nil {
		t.Fatalf("DeleteType custom-no-vessels: %v", err)
	}
	if _, err := svc.GetTypeBySlug(ctx, tid, "disposable"); !errors.Is(err, vessels.ErrTypeNotFound) {
		t.Fatalf("deleted type should be gone, got %v", err)
	}
}

func TestAdmin_DeleteBuiltInType(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	pb := typeIDBySlug(ctx, t, store, tid, "powerboat")
	if err := svc.DeleteType(ctx, tid, pb); !errors.Is(err, vessels.ErrBuiltInType) {
		t.Fatalf("delete built-in: want ErrBuiltInType, got %v", err)
	}
}

func TestAdmin_DeleteCustomTypeInUse(t *testing.T) {
	ctx, store, _, tid, userA, _ := setup(t)
	svc := vessels.NewService(store)

	id, err := svc.CreateType(ctx, tid, vessels.TypeCreateInput{
		Name: "In Use", Active: true,
		InsuranceShow: "always", InsuranceRequired: "optional",
	})
	if err != nil {
		t.Fatalf("CreateType: %v", err)
	}
	if _, err := svc.Create(ctx, userA, tid, vessels.VesselWrite{
		VesselTypeID: id, Name: "Boaty", LengthFt: 10,
	}); err != nil {
		t.Fatalf("create vessel on custom type: %v", err)
	}
	if err := svc.DeleteType(ctx, tid, id); !errors.Is(err, vessels.ErrTypeInUse) {
		t.Fatalf("delete in-use type: want ErrTypeInUse, got %v", err)
	}
}

func TestAdmin_DeleteUnknownType(t *testing.T) {
	ctx, store, _, tid, _, _ := setup(t)
	svc := vessels.NewService(store)

	if err := svc.DeleteType(ctx, tid, uuid.New()); !errors.Is(err, vessels.ErrTypeNotFound) {
		t.Fatalf("delete unknown: want ErrTypeNotFound, got %v", err)
	}
}
