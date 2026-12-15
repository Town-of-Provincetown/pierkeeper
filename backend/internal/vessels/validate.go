package vessels

import (
	"errors"
	"fmt"
	"math"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
)

var (
	ErrBadRequest        = errors.New("invalid vessel")
	ErrInsuranceRequired = errors.New("insurance policy required")
)

// ValidationError identifies a field without making API handlers parse an error message.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return ErrBadRequest }

// SchemaField is a type's field as the validator/renderer sees it.
type SchemaField struct {
	Key, Type, Show, Requirement string
	RequiredCommercialOnly       bool
	Options                      []string
}

// VesselInput is the data to validate (core + field_values + the chosen type's insurance settings).
type VesselInput struct {
	LengthFt          float64
	Commercial        bool
	InsurancePolicyID *string
	FieldValues       map[string]any
	InsuranceShow     string // from the vessel type
	InsuranceRequired string // from the vessel type
}

// effectiveRequired reports whether a vessel field must be filled when SAVING the vessel (the
// submit gate). A required_to_submit field is required; the commercial-only modifier (migrated
// from the old required_if_commercial) narrows that to commercial vessels. required_to_approve is
// checked later at permit grant, not here.
func effectiveRequired(req string, commercialOnly, commercial bool) bool {
	return fields.RequiredAtSubmit(req) && (!commercialOnly || commercial)
}
func effectiveVisible(show string, commercial bool) bool {
	return show == "always" || (show == "commercial" && commercial)
}

// insuranceRequired is the type-level insurance-policy requirement (a separate enum from the
// field requirement): required, or required only for commercial vessels.
func insuranceRequired(req string, commercial bool) bool {
	return req == "required" || (req == "required_if_commercial" && commercial)
}

// ValidateVessel checks core fields + the conditional schema + the type-level insurance
// rule. Pure (the policy-ownership check is done by the service, not here).
func ValidateVessel(schema []SchemaField, in VesselInput) error {
	if in.LengthFt <= 0 || math.IsNaN(in.LengthFt) || math.IsInf(in.LengthFt, 0) {
		return &ValidationError{Field: "length", Message: "Length must be greater than 0."}
	}
	// Build the effective FieldDef set (only visible fields), then reuse fields.ValidateFieldValues.
	defs := make([]fields.FieldDef, 0, len(schema))
	allowed := map[string]bool{}
	for _, f := range schema {
		if !effectiveVisible(f.Show, in.Commercial) {
			continue
		}
		allowed[f.Key] = true
		defs = append(defs, fields.FieldDef{
			ID: f.Key, Type: f.Type, Required: effectiveRequired(f.Requirement, f.RequiredCommercialOnly, in.Commercial), Options: f.Options,
		})
	}
	// Reject unknown keys (not in the visible schema).
	for k := range in.FieldValues {
		if !allowed[k] {
			return &ValidationError{Field: "field." + k, Message: fmt.Sprintf("Field %q is not available for this vessel type.", k)}
		}
	}
	for _, def := range defs {
		if err := fields.ValidateFieldValues([]fields.FieldDef{def}, in.FieldValues); err != nil {
			return &ValidationError{Field: "field." + def.ID, Message: err.Error()}
		}
	}
	// Type-level insurance: when effectively required, a policy must be linked. The insurance
	// requirement enum (never|optional|required|required_if_commercial) is independent of the
	// field requirement model, so it keeps its own predicate.
	if effectiveVisible(in.InsuranceShow, in.Commercial) && insuranceRequired(in.InsuranceRequired, in.Commercial) {
		if in.InsurancePolicyID == nil || *in.InsurancePolicyID == "" {
			return ErrInsuranceRequired
		}
	}
	return nil
}
