package applications

import (
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
)

// approveRequirementsMet reports whether every field required AT APPROVE is satisfied at grant —
// across the applicant's permit-type fields (excluding HM-assigned ones, which the HM fills here)
// and their profile. False ⇒ the HM must grant conditionally (or complete the data first).
func approveRequirementsMet(permitFields []gen.ListFieldsForPermitTypeRow, appValues map[string]any, pschema []profile.ProfileField, pvalues map[string]any) bool {
	pdefs := make([]fields.FieldDef, 0, len(permitFields))
	for _, f := range permitFields {
		if f.HmAssigned {
			continue
		}
		pdefs = append(pdefs, fields.FieldDef{
			ID: f.ID.String(), Type: f.FieldType,
			Required: fields.RequiredAtApprove(f.Requirement), Options: fields.DecodeOptions(f.Options),
		})
	}
	if fields.ValidateFieldValues(pdefs, appValues) != nil {
		return false
	}
	prdefs := make([]fields.FieldDef, 0, len(pschema))
	for _, f := range pschema {
		prdefs = append(prdefs, fields.FieldDef{
			ID: f.Key, Type: f.Type, Required: fields.RequiredAtApprove(f.Requirement), Options: f.Options,
		})
	}
	return fields.ValidateFieldValues(prdefs, pvalues) == nil
}

// collectGrantDocumentIDs gathers the document-ids an about-to-be-granted application relied on —
// from its own permit-type document fields + the holder's profile document fields — so they can be
// finalized (locked from deletion) as part of the approved record. (Vessel documents are a
// follow-up: the vessel row isn't loaded in the grant tx.)
func collectGrantDocumentIDs(permitFields []gen.ListFieldsForPermitTypeRow, appValues map[string]any, pschema []profile.ProfileField, pvalues map[string]any) []uuid.UUID {
	var ids []uuid.UUID
	add := func(refs []string) {
		for _, s := range refs {
			if id, err := uuid.Parse(s); err == nil {
				ids = append(ids, id)
			}
		}
	}
	for _, f := range permitFields {
		if f.FieldType == "document" {
			add(fields.DocumentIDs(appValues[f.ID.String()]))
		}
	}
	for _, f := range pschema {
		if f.Type == "document" {
			add(fields.DocumentIDs(pvalues[f.Key]))
		}
	}
	return ids
}
