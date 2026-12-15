package vessels

import "github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"

// catalogField maps a built-in field_key to its label, field_type, and options
// (for the catalog + seed).
type catalogField struct {
	Key, Label, Type string
	Options          []string
}

// builtinFields is the known built-in field menu (the configurator + seed draw from it).
var builtinFields = []catalogField{
	{"propulsion", "Propulsion", "select", []string{"human", "power", "sail", "sail+power"}},
	{"beam_ft", "Beam (ft)", "number", nil},
	{"draft_ft", "Draft (ft)", "number", nil},
	{"registration_number", "Registration #", "text", nil},
	{"hull_id", "Hull ID (HIN)", "text", nil},
	{"town_permit_number", "Town permit #", "text", nil},
	{"commercial_use", "Commercial use", "select", []string{"fishing", "charter", "passenger", "rental", "other"}},
	{"year", "Year", "number", nil},
	{"make", "Make", "text", nil},
	{"model", "Model", "text", nil},
	{"color", "Color", "text", nil},
}

// seedField is one default schema row (show/requirement per the spec §4 matrix). Requirement
// uses the legacy seed vocabulary (optional|required|required_if_commercial); mapSeedRequirement
// translates it to the unified model at insert time.
type seedField struct {
	Key, Show, Requirement string
}

// mapSeedRequirement translates a seed's legacy requirement string to the unified (requirement,
// commercialOnly) model: required → required_to_submit; required_if_commercial → required_to_submit
// + commercialOnly; anything else → optional.
func mapSeedRequirement(legacy string) (requirement string, commercialOnly bool) {
	switch legacy {
	case "required":
		return fields.RequirementSubmit, false
	case "required_if_commercial":
		return fields.RequirementSubmit, true
	default:
		return fields.RequirementOptional, false
	}
}

// seedType is a seeded vessel type + its insurance settings + default field schema.
type seedType struct {
	Name, Slug                       string
	InsuranceShow, InsuranceRequired string
	Fields                           []seedField
}

// defaultTypes encodes the spec §4 matrix. (Show: "always"|"commercial"; Requirement:
// "optional"|"required"|"required_if_commercial".)
var defaultTypes = []seedType{
	{Name: "Kayak / Canoe / Paddleboard", Slug: "kayak", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"color", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}}},
	{Name: "Dinghy / Tender", Slug: "dinghy", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"propulsion", "always", "optional"}, {"beam_ft", "always", "optional"}, {"registration_number", "always", "optional"}, {"hull_id", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
	{Name: "Powerboat", Slug: "powerboat", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"propulsion", "always", "optional"}, {"beam_ft", "always", "optional"}, {"draft_ft", "always", "optional"}, {"registration_number", "always", "required"}, {"hull_id", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
	{Name: "Sailboat", Slug: "sailboat", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"propulsion", "always", "optional"}, {"beam_ft", "always", "optional"}, {"draft_ft", "always", "optional"}, {"registration_number", "always", "optional"}, {"hull_id", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
	{Name: "Personal watercraft", Slug: "pwc", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"registration_number", "always", "required"}, {"hull_id", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
	{Name: "Commercial / working vessel", Slug: "commercial", InsuranceShow: "always", InsuranceRequired: "required",
		Fields: []seedField{{"propulsion", "always", "optional"}, {"beam_ft", "always", "optional"}, {"draft_ft", "always", "optional"}, {"registration_number", "always", "required"}, {"hull_id", "always", "optional"}, {"commercial_use", "always", "required"}, {"town_permit_number", "always", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
	{Name: "Other", Slug: "other", InsuranceShow: "always", InsuranceRequired: "required_if_commercial",
		Fields: []seedField{{"propulsion", "always", "optional"}, {"beam_ft", "always", "optional"}, {"draft_ft", "always", "optional"}, {"registration_number", "always", "optional"}, {"hull_id", "always", "optional"}, {"commercial_use", "commercial", "required"}, {"town_permit_number", "commercial", "optional"}, {"year", "always", "optional"}, {"make", "always", "optional"}, {"model", "always", "optional"}, {"color", "always", "optional"}}},
}

// catalogLookup resolves a built-in field_key from the catalog.
func catalogLookup(key string) (catalogField, bool) {
	for _, f := range builtinFields {
		if f.Key == key {
			return f, true
		}
	}
	return catalogField{}, false
}
