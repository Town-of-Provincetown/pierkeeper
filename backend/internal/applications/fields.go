package applications

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
)

// fieldDefs loads a permit type's APPLICANT-FILLED field schema (RLS-scoped) and maps it to
// the pure fields.FieldDef shape fields.ValidateFieldValues consumes. HM-assigned fields are
// EXCLUDED — the applicant never provides them (the harbormaster fills them at grant), so a
// required HM-assigned field must NOT block submit.
func (s *Service) fieldDefs(ctx context.Context, q *gen.Queries, permitTypeID uuid.UUID) ([]fields.FieldDef, error) {
	rows, err := q.ListFieldsForPermitType(ctx, permitTypeID)
	if err != nil {
		return nil, err
	}
	defs := make([]fields.FieldDef, 0, len(rows))
	for _, r := range rows {
		if r.HmAssigned {
			continue
		}
		defs = append(defs, fields.FieldDef{
			ID:       r.ID.String(),
			Label:    r.Label,
			Type:     r.FieldType,
			Required: fields.RequiredAtSubmit(r.Requirement), // applicant submit gate
			Options:  fields.DecodeOptions(r.Options),
		})
	}
	return defs, nil
}

// hmAssignedDefs loads ONLY a permit type's HM-assigned field schema (RLS-scoped). The
// harbormaster fills these at grant; their values are validated against this subset.
func (s *Service) hmAssignedDefs(ctx context.Context, q *gen.Queries, permitTypeID uuid.UUID) ([]fields.FieldDef, error) {
	rows, err := q.ListFieldsForPermitType(ctx, permitTypeID)
	if err != nil {
		return nil, err
	}
	defs := make([]fields.FieldDef, 0, len(rows))
	for _, r := range rows {
		if !r.HmAssigned {
			continue
		}
		defs = append(defs, fields.FieldDef{
			ID:       r.ID.String(),
			Label:    r.Label,
			Type:     r.FieldType,
			Required: fields.IsRequired(r.Requirement), // HM fills these at grant
			Options:  fields.DecodeOptions(r.Options),
		})
	}
	return defs, nil
}

// mergeHMFieldValues merges the harbormaster's hm-assigned field values (keyed by field id)
// onto the application's stored field_values jsonb. Only keys in hmDefs are taken from input
// (so a stray non-hm key can't be smuggled in), and the result is re-marshaled to jsonb bytes
// suitable for permits.field_values.
func mergeHMFieldValues(stored []byte, hmDefs []fields.FieldDef, input map[string]any) ([]byte, error) {
	merged := map[string]any{}
	if len(stored) > 0 {
		if err := json.Unmarshal(stored, &merged); err != nil {
			return nil, err
		}
	}
	for _, d := range hmDefs {
		if v, ok := input[d.ID]; ok {
			merged[d.ID] = v
		}
	}
	return json.Marshal(merged)
}
