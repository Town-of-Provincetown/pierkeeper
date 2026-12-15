package spatial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	// ValidMooringFieldTypes lists the bounded custom-field types supported on moorings.
	ValidMooringFieldTypes = []string{"text", "textarea", "number", "boolean", "select", "date"}

	// ErrMooringFieldDefNotFound reports a missing mooring field definition for the current tenant.
	ErrMooringFieldDefNotFound = errors.New("mooring field definition not found")
	// ErrMooringFieldDefKeyConflict reports a duplicate mooring field key within the same municipality.
	ErrMooringFieldDefKeyConflict = errors.New("mooring field key already exists")
	// ErrCrossTenantDefinition reports a mooring field definition belonging to another municipality.
	ErrCrossTenantDefinition = errors.New("mooring field definition belongs to another municipality")

	mooringFieldKeyRe = regexp.MustCompile(`^[a-z0-9]+(?:[_-][a-z0-9]+)*$`)
)

// MooringFieldDefinition describes one town-configured custom field stored in moorings.field_values.
type MooringFieldDefinition struct {
	ID        uuid.UUID `json:"id"`
	TenantID  uuid.UUID `json:"tenantId"`
	Key       string    `json:"key"`
	Label     string    `json:"label"`
	FieldType string    `json:"fieldType"`
	Required  bool      `json:"required"`
	Options   []string  `json:"options"`
	SortOrder int       `json:"sortOrder"`
	Archived  bool      `json:"archived"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// CreateMooringFieldDefinitionInput holds validated inputs to create a mooring field definition.
type CreateMooringFieldDefinitionInput struct {
	Key       string
	Label     string
	FieldType string
	Required  bool
	Options   []string
	SortOrder int
	Archived  bool
}

// UpdateMooringFieldDefinitionInput holds partial inputs to update a mooring field definition.
type UpdateMooringFieldDefinitionInput struct {
	Label     *string
	FieldType *string
	Required  *bool
	Options   *[]string
	SortOrder *int
	Archived  *bool
}

func mooringFieldDefFromRow(r gen.MooringFieldDefinition) MooringFieldDefinition {
	return MooringFieldDefinition{
		ID:        r.ID,
		TenantID:  r.TenantID,
		Key:       r.Key,
		Label:     r.Label,
		FieldType: r.FieldType,
		Required:  r.Required,
		Options:   fields.DecodeOptions(r.Options),
		SortOrder: int(r.SortOrder),
		Archived:  r.Archived,
		CreatedAt: r.CreatedAt.Time,
		UpdatedAt: r.UpdatedAt.Time,
	}
}

// ToFieldDefs converts active mooring field definitions into pure fields.FieldDef descriptors.
func ToFieldDefs(defs []MooringFieldDefinition) []fields.FieldDef {
	out := make([]fields.FieldDef, 0, len(defs))
	for _, d := range defs {
		if d.Archived {
			continue
		}
		out = append(out, fields.FieldDef{
			ID:       d.Key,
			Label:    d.Label,
			Type:     d.FieldType,
			Required: d.Required,
			Options:  d.Options,
		})
	}
	return out
}

// ListMooringFieldDefinitions returns the current municipality's mooring field definitions.
func (s *Service) ListMooringFieldDefinitions(ctx context.Context, tid uuid.UUID, includeArchived bool) ([]MooringFieldDefinition, error) {
	var out []MooringFieldDefinition
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListMooringFieldDefinitions(ctx, includeArchived)
		if e != nil {
			return e
		}
		out = make([]MooringFieldDefinition, 0, len(rows))
		for _, r := range rows {
			out = append(out, mooringFieldDefFromRow(r))
		}
		return nil
	})
	return out, err
}

// GetMooringFieldDefinition returns one mooring field definition for the current municipality.
func (s *Service) GetMooringFieldDefinition(ctx context.Context, tid, id uuid.UUID) (MooringFieldDefinition, error) {
	var out MooringFieldDefinition
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.GetMooringFieldDefinition(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringFieldDefNotFound
		}
		if e != nil {
			return e
		}
		out = mooringFieldDefFromRow(r)
		return nil
	})
	return out, err
}

// CreateMooringFieldDefinition validates and creates a town-scoped mooring field definition.
func (s *Service) CreateMooringFieldDefinition(ctx context.Context, tid uuid.UUID, in CreateMooringFieldDefinitionInput) (MooringFieldDefinition, error) {
	cleanKey, cleanLabel, cleanType, cleanOpts, err := validateMooringFieldDefinitionInput(in.Key, in.Label, in.FieldType, in.Options, true)
	if err != nil {
		return MooringFieldDefinition{}, err
	}
	optsJSON, err := json.Marshal(cleanOpts)
	if err != nil {
		return MooringFieldDefinition{}, invalidMooringField("options", "Select options must be a valid list.")
	}

	var out MooringFieldDefinition
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.CreateMooringFieldDefinition(ctx, gen.CreateMooringFieldDefinitionParams{
			TenantID:  tid,
			Key:       cleanKey,
			Label:     cleanLabel,
			FieldType: cleanType,
			Required:  in.Required,
			Options:   optsJSON,
			SortOrder: int32(in.SortOrder),
			Archived:  in.Archived,
		})
		if pgerr.IsUniqueViolation(e) {
			return &FieldError{
				Field:   "key",
				Message: "A mooring field with that key already exists.",
				Cause:   ErrMooringFieldDefKeyConflict,
			}
		}
		if e != nil {
			return e
		}
		out = mooringFieldDefFromRow(r)
		detail := map[string]any{
			"definitionId": out.ID,
			"key":          out.Key,
			"fieldType":    out.FieldType,
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring_field_definition.create", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "added the mooring field definition"+named(out.Label), detail)
	})
	return out, err
}

// UpdateMooringFieldDefinition validates and updates an existing mooring field definition.
func (s *Service) UpdateMooringFieldDefinition(ctx context.Context, tid, id uuid.UUID, in UpdateMooringFieldDefinitionInput) (MooringFieldDefinition, error) {
	var out MooringFieldDefinition
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		existing, e := q.GetMooringFieldDefinition(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringFieldDefNotFound
		}
		if e != nil {
			return e
		}

		label := existing.Label
		if in.Label != nil {
			label = *in.Label
		}
		fieldType := existing.FieldType
		if in.FieldType != nil {
			fieldType = *in.FieldType
		}
		required := existing.Required
		if in.Required != nil {
			required = *in.Required
		}
		opts := fields.DecodeOptions(existing.Options)
		if in.Options != nil {
			opts = *in.Options
		}
		sortOrder := int(existing.SortOrder)
		if in.SortOrder != nil {
			sortOrder = *in.SortOrder
		}
		archived := existing.Archived
		if in.Archived != nil {
			archived = *in.Archived
		}

		checkSensitive := in.Label != nil && !strings.EqualFold(strings.TrimSpace(label), strings.TrimSpace(existing.Label))
		_, cleanLabel, cleanType, cleanOpts, ve := validateMooringFieldDefinitionInput(existing.Key, label, fieldType, opts, checkSensitive)
		if ve != nil {
			return ve
		}
		optsJSON, je := json.Marshal(cleanOpts)
		if je != nil {
			return invalidMooringField("options", "Select options must be a valid list.")
		}

		updated, ue := q.UpdateMooringFieldDefinition(ctx, gen.UpdateMooringFieldDefinitionParams{
			ID:        id,
			Label:     cleanLabel,
			FieldType: cleanType,
			Required:  required,
			Options:   optsJSON,
			SortOrder: int32(sortOrder),
			Archived:  archived,
		})
		if errors.Is(ue, pgx.ErrNoRows) {
			return ErrMooringFieldDefNotFound
		}
		if ue != nil {
			return ue
		}
		out = mooringFieldDefFromRow(updated)
		detail := map[string]any{
			"definitionId": out.ID,
			"key":          out.Key,
			"fieldType":    out.FieldType,
			"archived":     out.Archived,
		}
		if e := auditSpatialCtx(ctx, q, tid, "mooring_field_definition.update", detail); e != nil {
			return e
		}
		return recordHarbor(ctx, q, tid, "changed the mooring field definition"+named(out.Label), detail)
	})
	return out, err
}

func validateMooringFieldDefinitionInput(rawKey, rawLabel, rawType string, rawOpts []string, checkSensitive bool) (cleanKey, cleanLabel, cleanType string, cleanOpts []string, err error) {
	cleanLabel = strings.TrimSpace(rawLabel)
	if cleanLabel == "" {
		return "", "", "", nil, invalidMooringField("label", "Enter a field label.")
	}
	if utf8.RuneCountInString(cleanLabel) > 120 {
		return "", "", "", nil, invalidMooringField("label", "Keep the field label under 120 characters.")
	}

	if strings.TrimSpace(rawKey) == "" {
		cleanKey = deriveMooringFieldKey(cleanLabel)
	} else {
		cleanKey = strings.ToLower(strings.TrimSpace(rawKey))
		if len(cleanKey) > 64 || !mooringFieldKeyRe.MatchString(cleanKey) {
			return "", "", "", nil, invalidMooringField("key", "Use lowercase letters, numbers, underscores, or hyphens for the field key.")
		}
	}

	if checkSensitive {
		if se := fields.ValidateCustomFieldName(cleanLabel, ""); se != nil {
			return "", "", "", nil, invalidMooringField("label", se.Error())
		}
		if se := fields.ValidateCustomFieldName("", cleanKey); se != nil {
			return "", "", "", nil, invalidMooringField("key", se.Error())
		}
	}

	cleanType = strings.TrimSpace(rawType)
	if !slices.Contains(ValidMooringFieldTypes, cleanType) {
		return "", "", "", nil, invalidMooringField("fieldType", "Choose a valid field type.")
	}

	cleanOpts = []string{}
	if cleanType == "select" {
		seen := map[string]bool{}
		for _, opt := range rawOpts {
			trimmed := strings.TrimSpace(opt)
			if trimmed == "" {
				return "", "", "", nil, invalidMooringField("options", "Select options cannot be blank.")
			}
			if seen[trimmed] {
				return "", "", "", nil, invalidMooringField("options", fmt.Sprintf("Duplicate select option %q.", trimmed))
			}
			seen[trimmed] = true
			cleanOpts = append(cleanOpts, trimmed)
		}
		if len(cleanOpts) == 0 {
			return "", "", "", nil, invalidMooringField("options", "Add at least one option for a select field.")
		}
	}

	return cleanKey, cleanLabel, cleanType, cleanOpts, nil
}

func deriveMooringFieldKey(label string) string {
	lower := strings.ToLower(strings.TrimSpace(label))
	var b strings.Builder
	prevSep := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSep = false
		} else if !prevSep && b.Len() > 0 {
			b.WriteByte('_')
			prevSep = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if len(out) > 64 {
		out = strings.Trim(out[:64], "_")
	}
	if out == "" {
		return "field"
	}
	return out
}

// ValidateMooringValuesForTenant checks mooring field_values against a tenant's field definitions.
// Any definition owned by another municipality returns ErrCrossTenantDefinition wrapped in *FieldError.
// Boolean false and numeric 0 stay distinct from nil/missing values.
func ValidateMooringValuesForTenant(tenantID uuid.UUID, defs []MooringFieldDefinition, values map[string]any) error {
	for _, d := range defs {
		if d.TenantID != uuid.Nil && d.TenantID != tenantID {
			return &FieldError{
				Field:   "fieldValues",
				Message: "Mooring field definition belongs to another municipality.",
				Cause:   ErrCrossTenantDefinition,
			}
		}
	}
	if values == nil {
		values = map[string]any{}
	}
	fieldDefs := ToFieldDefs(defs)
	if err := fields.ValidateMooringFieldValues(fieldDefs, values); err != nil {
		var verr *fields.ValidationError
		if errors.As(err, &verr) {
			field := "fieldValues"
			if verr.FieldID != "" {
				field = "fieldValues." + verr.FieldID
			}
			return invalidMooringField(field, verr.Message)
		}
		return invalidMooringField("fieldValues", err.Error())
	}
	return nil
}

// ValidateMooringRecord validates core/hybrid mooring fields and configured custom field values
// for a single municipality. When validateFieldValues is true, it validates extra.FieldValues
// (treating nil as an empty map) against defs and marshals them for storage.
func ValidateMooringRecord(tenantID uuid.UUID, defs []MooringFieldDefinition, status *string, radius *float64, extra MooringFieldsInput, validateFieldValues bool) (MooringFieldsInput, []byte, error) {
	clean, err := validateMooringCoreWrite(status, radius, extra)
	if err != nil {
		return clean, nil, err
	}
	if !validateFieldValues {
		return clean, nil, nil
	}
	vals := map[string]any{}
	if clean.FieldValues != nil {
		vals = *clean.FieldValues
	}
	if err := ValidateMooringValuesForTenant(tenantID, defs, vals); err != nil {
		return clean, nil, err
	}
	fvBytes, err := fields.MarshalFieldValues(vals)
	if err != nil {
		return clean, nil, invalidMooringField("fieldValues", "Field values must be a valid JSON object.")
	}
	return clean, fvBytes, nil
}
