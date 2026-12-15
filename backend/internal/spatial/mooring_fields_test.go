package spatial_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestMooringFieldDefinitionsCRUDAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tidA, tidB uuid.UUID
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mfa', 'Town A') RETURNING id`).Scan(&tidA))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mfb', 'Town B') RETURNING id`).Scan(&tidB))

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	defer appPool.Close()
	svc := spatial.NewService(db.NewStore(appPool))

	// Sensitive field keys/labels (SSN, credit card) are blocked; benign harbor terms succeed.
	for _, bad := range []spatial.CreateMooringFieldDefinitionInput{
		{Key: "owner_ssn", Label: "Owner ID", FieldType: "text"},
		{Key: "holder_ref", Label: "Social Security Number", FieldType: "text"},
		{Key: "billing_ref", Label: "Credit card number", FieldType: "text"},
		{Key: "cvv", Label: "Security digits", FieldType: "text"},
	} {
		if _, err := svc.CreateMooringFieldDefinition(ctx, tidA, bad); err == nil {
			t.Fatalf("expected sensitive field %+v to be rejected", bad)
		}
	}

	// Invalid definitions return *spatial.FieldError naming the offending field.
	checkBadDef := func(name string, in spatial.CreateMooringFieldDefinitionInput, wantField string) {
		t.Helper()
		_, err := svc.CreateMooringFieldDefinition(ctx, tidA, in)
		fe, ok := errors.AsType[*spatial.FieldError](err)
		if !ok || fe.Field != wantField {
			t.Fatalf("%s: got (%T, %v), want *FieldError{Field: %q}", name, err, err, wantField)
		}
	}
	checkBadDef("blank label", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: "  ", FieldType: "text"}, "label")
	checkBadDef("long label", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: strings.Repeat("x", 121), FieldType: "text"}, "label")
	checkBadDef("bad key", spatial.CreateMooringFieldDefinitionInput{Key: "Bad Key!", Label: "Good", FieldType: "text"}, "key")
	checkBadDef("bad type", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: "Good", FieldType: "file"}, "fieldType")
	checkBadDef("empty select options", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: "Bottom", FieldType: "select"}, "options")
	checkBadDef("blank select option", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: "Bottom", FieldType: "select", Options: []string{"sand", " "}}, "options")
	checkBadDef("duplicate select option", spatial.CreateMooringFieldDefinitionInput{Key: "k1", Label: "Bottom", FieldType: "select", Options: []string{"sand", "sand"}}, "options")

	// Create definitions across all supported field types, including auto-derived key.
	dBottom, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Label:     "Bottom type",
		FieldType: "select",
		Required:  true,
		Options:   []string{"sand", "mud", "rock"},
		SortOrder: 1,
	})
	must(err)
	if dBottom.Key != "bottom_type" || dBottom.TenantID != tidA || !dBottom.Required {
		t.Fatalf("unexpected bottom_type def: %+v", dBottom)
	}

	// Duplicate key within the same tenant fails with ErrMooringFieldDefKeyConflict.
	_, dupErr := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "bottom_type", Label: "Duplicate", FieldType: "text",
	})
	if !errors.Is(dupErr, spatial.ErrMooringFieldDefKeyConflict) {
		t.Fatalf("duplicate key got %v, want ErrMooringFieldDefKeyConflict", dupErr)
	}

	dWinter, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key:       "winter_stick",
		Label:     "Winter stick",
		FieldType: "boolean",
		Required:  true,
		SortOrder: 2,
	})
	must(err)
	dChain, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key:       "chain_size_in",
		Label:     "Chain size (in)",
		FieldType: "number",
		Required:  true,
		SortOrder: 3,
	})
	must(err)
	dNotes, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key:       "tackle_notes",
		Label:     "Tackle notes",
		FieldType: "textarea",
		SortOrder: 4,
	})
	must(err)
	dInspected, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key:       "set_date",
		Label:     "Set date",
		FieldType: "date",
		SortOrder: 5,
	})
	must(err)
	dPassNum, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key:       "pass_number",
		Label:     "Pass number",
		FieldType: "text",
		SortOrder: 6,
	})
	must(err)

	listed, err := svc.ListMooringFieldDefinitions(ctx, tidA, false)
	must(err)
	if len(listed) != 6 || listed[0].ID != dBottom.ID || listed[1].ID != dWinter.ID || listed[2].ID != dChain.ID || listed[3].ID != dNotes.ID || listed[4].ID != dInspected.ID || listed[5].ID != dPassNum.ID {
		t.Fatalf("unexpected listed definitions: %+v", listed)
	}

	// Cross-tenant isolation: tenant B cannot list, get, or update tenant A's definitions.
	listedB, err := svc.ListMooringFieldDefinitions(ctx, tidB, true)
	must(err)
	if len(listedB) != 0 {
		t.Fatalf("tenant B saw %d definitions, want 0", len(listedB))
	}
	if _, err := svc.GetMooringFieldDefinition(ctx, tidB, dBottom.ID); !errors.Is(err, spatial.ErrMooringFieldDefNotFound) {
		t.Fatalf("cross-tenant get got %v, want ErrMooringFieldDefNotFound", err)
	}
	newLabel := "Hijack"
	if _, err := svc.UpdateMooringFieldDefinition(ctx, tidB, dBottom.ID, spatial.UpdateMooringFieldDefinitionInput{Label: &newLabel}); !errors.Is(err, spatial.ErrMooringFieldDefNotFound) {
		t.Fatalf("cross-tenant update got %v, want ErrMooringFieldDefNotFound", err)
	}

	// Update definition: rename label, reject sensitive rename, archive and filter.
	ssnLabel := "SSN"
	if _, err := svc.UpdateMooringFieldDefinition(ctx, tidA, dPassNum.ID, spatial.UpdateMooringFieldDefinitionInput{Label: &ssnLabel}); err == nil {
		t.Fatal("expected sensitive rename to fail")
	}
	archTrue := true
	renamed := "Harbor pass number"
	updatedPass, err := svc.UpdateMooringFieldDefinition(ctx, tidA, dPassNum.ID, spatial.UpdateMooringFieldDefinitionInput{
		Label:    &renamed,
		Archived: &archTrue,
	})
	must(err)
	if updatedPass.Label != "Harbor pass number" || !updatedPass.Archived {
		t.Fatalf("unexpected updated definition: %+v", updatedPass)
	}
	activeOnly, err := svc.ListMooringFieldDefinitions(ctx, tidA, false)
	must(err)
	if len(activeOnly) != 5 {
		t.Fatalf("expected 5 active definitions after archiving, got %d", len(activeOnly))
	}
	withArchived, err := svc.ListMooringFieldDefinitions(ctx, tidA, true)
	must(err)
	if len(withArchived) != 6 {
		t.Fatalf("expected 6 total definitions with archived, got %d", len(withArchived))
	}
}

func TestMooringFieldValuesAndHybridColumnsPersistence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tidA, tidB uuid.UUID
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mfva', 'Town A') RETURNING id`).Scan(&tidA))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('mfvb', 'Town B') RETURNING id`).Scan(&tidB))

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	defer appPool.Close()
	svc := spatial.NewService(db.NewStore(appPool))

	// Configure bounded definitions in Town A and a separate definition in Town B.
	dBottom, err := svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "bottom_type", Label: "Bottom type", FieldType: "select", Required: true, Options: []string{"sand", "mud"}, SortOrder: 1,
	})
	must(err)
	_, err = svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "winter_stick", Label: "Winter stick", FieldType: "boolean", Required: true, SortOrder: 2,
	})
	must(err)
	_, err = svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "chain_size_in", Label: "Chain size", FieldType: "number", Required: true, SortOrder: 3,
	})
	must(err)
	_, err = svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "notes", Label: "Notes", FieldType: "textarea", Required: false,
	})
	must(err)
	_, err = svc.CreateMooringFieldDefinition(ctx, tidA, spatial.CreateMooringFieldDefinitionInput{
		Key: "set_date", Label: "Set date", FieldType: "date", Required: false,
	})
	must(err)
	dOtherTenant, err := svc.CreateMooringFieldDefinition(ctx, tidB, spatial.CreateMooringFieldDefinitionInput{
		Key: "other_field", Label: "Other field", FieldType: "text", Required: true,
	})
	must(err)

	// Cross-tenant definition list passed to ValidateMooringValuesForTenant returns ErrCrossTenantDefinition.
	err = spatial.ValidateMooringValuesForTenant(tidA, []spatial.MooringFieldDefinition{dBottom, dOtherTenant}, map[string]any{"bottom_type": "sand"})
	if !errors.Is(err, spatial.ErrCrossTenantDefinition) {
		t.Fatalf("cross-tenant definition got %v, want ErrCrossTenantDefinition", err)
	}

	const pt = `{"type":"Point","coordinates":[-70.18,42.05]}`

	// Invalid values are rejected with *FieldError on CreateMooring.
	badInputs := []struct {
		name      string
		extra     spatial.MooringFieldsInput
		wantField string
	}{
		{
			name:      "missing required custom fields",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand"}},
			wantField: "fieldValues.winter_stick",
		},
		{
			name:      "unknown select option",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "coral", "winter_stick": false, "chain_size_in": 0}},
			wantField: "fieldValues.bottom_type",
		},
		{
			name:      "nil required boolean distinct from false",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": nil, "chain_size_in": 0}},
			wantField: "fieldValues.winter_stick",
		},
		{
			name:      "nil required number distinct from zero",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": nil}},
			wantField: "fieldValues.chain_size_in",
		},
		{
			name:      "invalid number type",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": "thick"}},
			wantField: "fieldValues.chain_size_in",
		},
		{
			name:      "invalid textarea type",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": 0, "notes": 42}},
			wantField: "fieldValues.notes",
		},
		{
			name:      "invalid date",
			extra:     spatial.MooringFieldsInput{FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": 0, "set_date": "13/99/2026"}},
			wantField: "fieldValues.set_date",
		},
		{
			name:      "negative ratedCapacityFt",
			extra:     spatial.MooringFieldsInput{RatedCapacityFt: ptr(-1.0), FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": 0}},
			wantField: "ratedCapacityFt",
		},
	}
	for _, tc := range badInputs {
		_, err := svc.CreateMooring(ctx, tidA, pt, nil, "available", nil, "BAD-1", tc.extra)
		fe, ok := errors.AsType[*spatial.FieldError](err)
		if !ok || fe.Field != tc.wantField {
			t.Fatalf("%s: got (%T, %v), want *FieldError{Field: %q}", tc.name, err, err, tc.wantField)
		}
	}

	// False and zero values (both hybrid columns and custom field_values) persist and stay distinct from nil.
	useClass := "recreational"
	season := "May-Oct"
	capZero := 0.0
	transientFalse := false
	created, err := svc.CreateMooring(ctx, tidA, pt, nil, "available", nil, "ZERO-FALSE-1", spatial.MooringFieldsInput{
		UseClass:        &useClass,
		Season:          &season,
		RatedCapacityFt: &capZero,
		TransientUse:    &transientFalse,
		FieldValues: &map[string]any{
			"bottom_type":   "mud",
			"winter_stick":  false,
			"chain_size_in": json.Number("0"),
			"notes":         "Checked at low tide",
			"set_date":      "2026-05-01",
		},
	})
	must(err)

	got, err := svc.GetMooring(ctx, tidA, created.ID)
	must(err)
	if got.ID != created.ID ||
		got.RatedCapacityFt == nil || *got.RatedCapacityFt != 0 ||
		got.TransientUse == nil || *got.TransientUse != false ||
		got.FieldValues["winter_stick"] != false ||
		got.FieldValues["chain_size_in"] != float64(0) {
		t.Fatalf("expected false and 0 to persist distinctly, got %+v", got)
	}

	// Clearing hybrid columns sets them back to nil (unknown) while preserving mooring ID and field_values.
	must(svc.UpdateMooring(ctx, tidA, created.ID, nil, nil, nil, nil, nil, spatial.MooringFieldsInput{
		ClearUseClass:        true,
		ClearSeason:          true,
		ClearRatedCapacityFt: true,
		ClearTransientUse:    true,
	}))
	cleared, err := svc.GetMooring(ctx, tidA, created.ID)
	must(err)
	if cleared.ID != created.ID || cleared.UseClass != nil || cleared.Season != nil || cleared.RatedCapacityFt != nil || cleared.TransientUse != nil || cleared.FieldValues["bottom_type"] != "mud" {
		t.Fatalf("expected hybrid columns cleared while preserving ID and field_values, got %+v", cleared)
	}
	var updateAuditCount int
	must(superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND action = 'mooring.update'`, tidA).Scan(&updateAuditCount))
	if updateAuditCount != 1 {
		t.Fatalf("expected 1 mooring.update audit row, got %d", updateAuditCount)
	}

	// Updating fieldValues validates against Town A's active definitions and preserves mooring ID.
	err = svc.UpdateMooring(ctx, tidA, created.ID, nil, nil, nil, nil, nil, spatial.MooringFieldsInput{
		FieldValues: &map[string]any{"bottom_type": "gravel", "winter_stick": false, "chain_size_in": 0},
	})
	if fe, ok := errors.AsType[*spatial.FieldError](err); !ok || fe.Field != "fieldValues.bottom_type" {
		t.Fatalf("expected invalid option on update, got (%T, %v)", err, err)
	}

	// Unknown/nil mooring keeps RatedCapacityFt=nil and TransientUse=nil distinct from 0/false on /map.
	mUnknown, err := svc.CreateMooring(ctx, tidA, `{"type":"Point","coordinates":[-70.181,42.051]}`, nil, "available", nil, "UNK-1", spatial.MooringFieldsInput{
		FieldValues: &map[string]any{"bottom_type": "sand", "winter_stick": false, "chain_size_in": 0},
	})
	must(err)
	gotUnk, err := svc.GetMooring(ctx, tidA, mUnknown.ID)
	must(err)
	if gotUnk.RatedCapacityFt != nil || gotUnk.TransientUse != nil {
		t.Fatalf("expected nil ratedCapacityFt and transientUse on unknown mooring, got %+v", gotUnk)
	}
}

func ptr[T any](v T) *T { return &v }
