package applications

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
)

// loadProfileSchema reads the tenant's applicant-profile field schema inside the caller's
// tx (q is tx-scoped) and maps it to []profile.ProfileField so profile.ProfileComplete can
// be used. Reading via the shared tx-scoped queries avoids opening a nested transaction.
func loadProfileSchema(ctx context.Context, q *gen.Queries) ([]profile.ProfileField, error) {
	rows, err := q.ListProfileFields(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]profile.ProfileField, 0, len(rows))
	for _, r := range rows {
		out = append(out, profile.ProfileField{
			Key: r.FieldKey, Label: r.Label, Type: r.FieldType, Requirement: r.Requirement,
			Options: fields.DecodeOptions(r.Options), Config: decodeConfigMap(r.Config),
			BuiltIn: r.BuiltIn, Position: int(r.Position),
		})
	}
	return out, nil
}

// decodeConfigMap unmarshals a field's per-field config jsonb (e.g. a document field's
// accepted-types/expires options), or an empty map.
func decodeConfigMap(b []byte) map[string]any {
	out := map[string]any{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// loadProfileValues reads the GLOBAL profile_values (jsonb → map) for an identity inside the
// caller's tx. Profile values belong to the person (identity), shared across municipalities;
// each tenant's schema (profile_fields, tenant-scoped) is applied against them.
func loadProfileValues(ctx context.Context, q *gen.Queries, identityID uuid.UUID) (map[string]any, error) {
	raw, err := q.GetIdentityProfileValues(ctx, identityID)
	if err != nil {
		return nil, err
	}
	return decodeProfileValues(raw), nil
}

// holderIdentityID resolves a membership (users.id) to its global identity id, for loading the
// holder's global profile from an application that is keyed by membership.
func holderIdentityID(ctx context.Context, q *gen.Queries, membershipID uuid.UUID) (uuid.UUID, error) {
	u, err := q.GetUserByID(ctx, membershipID)
	if err != nil {
		return uuid.Nil, err
	}
	return u.IdentityID, nil
}

func decodeProfileValues(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out
}

// mergeProfileNotBlank overlays incoming onto cur, only overwriting a key when the incoming
// value is non-empty (so a partial apply never blanks an existing profile field). Mirrors
// profile.SaveProfile's merge semantics.
func mergeProfileNotBlank(cur, incoming map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, cur)
	for k, v := range incoming {
		if profileValueBlank(v) {
			continue
		}
		out[k] = v
	}
	return out
}

func profileValueBlank(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case map[string]any:
		for _, val := range t {
			if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
				return false
			}
			if _, ok := val.(string); !ok && val != nil {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// missingRequiredProfileDetails returns the keys and labels of required profile fields that
// are not satisfied by values (empty when the profile is complete).
func missingRequiredProfileDetails(schema []profile.ProfileField, values map[string]any) (keys, labels []string) {
	for _, f := range schema {
		if !fields.RequiredAtSubmit(f.Requirement) {
			continue
		}
		if !profile.ProfileComplete([]profile.ProfileField{f}, values) {
			keys = append(keys, f.Key)
			labels = append(labels, f.Label)
		}
	}
	return keys, labels
}

// profileFieldDefs builds field validation definitions for incoming profile keys.
func profileFieldDefs(schema []profile.ProfileField, incoming map[string]any) []fields.FieldDef {
	defs := make([]fields.FieldDef, 0, len(incoming))
	for _, f := range schema {
		if _, ok := incoming[f.Key]; !ok {
			continue
		}
		defs = append(defs, fields.FieldDef{
			ID:       f.Key,
			Label:    f.Label,
			Type:     f.Type,
			Required: false,
			Options:  f.Options,
		})
	}
	return defs
}

// profileNameValue extracts the full_name string from a profile-values map (trimmed), or "".
func profileNameValue(values map[string]any) string {
	if v, ok := values[profileNameKey].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// profileNameKey is the built-in profile field that syncs to users.display_name (mirrors
// profile's nameFieldKey, kept local to avoid exporting it).
const profileNameKey = "full_name"
