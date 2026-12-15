package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

var (
	// ErrBadRequest is a client-side schema/values error (→ 400).
	ErrBadRequest = errors.New("invalid profile request")
)

type Service struct{ store *db.Store }

func NewService(store *db.Store) *Service { return &Service{store: store} }

// ProfileField is the API/service view of one profile-field schema row.
type ProfileField struct {
	Key, Label, Type, Requirement string
	Options                       []string
	Config                        map[string]any // per-field config (e.g. document acceptedTypes/expires/multiple)
	BuiltIn                       bool
	Position                      int
}

// GetSchema returns the tenant's profile-field schema (positioned) and the built-in catalog
// menu the configurator may offer.
func (s *Service) GetSchema(ctx context.Context, tid uuid.UUID) (flds []ProfileField, builtIns []ProfileField, err error) {
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListProfileFields(ctx)
		if e != nil {
			return e
		}
		flds = rowsToSchema(rows)
		return nil
	})
	builtIns = builtInCatalog()
	return flds, builtIns, err
}

func builtInCatalog() []ProfileField {
	out := make([]ProfileField, 0, len(builtins))
	for i, f := range builtins {
		out = append(out, ProfileField{Key: f.Key, Label: f.Label, Type: f.Type, Requirement: f.Requirement, BuiltIn: true, Position: i})
	}
	return out
}

// SaveSchema atomically replaces the tenant's profile-field schema. Built-in integrity: a
// field whose key is in the catalog derives its label/type from the catalog (client
// label/type dropped) and is forced built_in=true; every catalog built-in is guaranteed
// present (re-added if the client dropped it, preserving the client's requirement when given,
// else the default) — built-ins can't be deleted but their requirement is editable. Custom
// fields are fully editable. Validates: requirement enum, field_type enum, select needs ≥1
// option, no duplicate keys.
func (s *Service) SaveSchema(ctx context.Context, tid uuid.UUID, in []ProfileField) ([]ProfileField, error) {
	prepared, err := prepareFields(in)
	if err != nil {
		return nil, err
	}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		existing, e := q.ListProfileFields(ctx)
		if e != nil {
			return e
		}
		if e := validateCustomFieldNames(in, existing); e != nil {
			return e
		}
		if e := q.DeleteProfileFields(ctx, tid); e != nil {
			return e
		}
		for i, f := range prepared {
			if e := q.InsertProfileField(ctx, gen.InsertProfileFieldParams{
				TenantID: tid, FieldKey: f.Key, Label: f.Label, FieldType: f.Type,
				Requirement: f.Requirement, Options: encodeOptions(f.Options), Config: encodeConfig(f.Config),
				Position: int32(i), BuiltIn: f.BuiltIn,
			}); e != nil {
				return e
			}
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{
			Kind: "setup.profile_fields", Link: "/admin/profile-fields", Detail: map[string]any{"fields": len(prepared)},
		}, func(actor string) string { return actor + " changed the applicant information fields" })
	})
	if err != nil {
		return nil, err
	}
	flds, _, err := s.GetSchema(ctx, tid)
	return flds, err
}

// prepareFields validates + normalizes the incoming schema and guarantees the built-in set is
// present, in a stable order (built-ins first in catalog order, then custom fields in input
// order).
func prepareFields(in []ProfileField) ([]ProfileField, error) {
	seen := map[string]bool{}
	// Capture the client's requirement override for any built-in it sent.
	reqOverride := map[string]string{}
	var custom []ProfileField
	for _, f := range in {
		if cf, ok := catalogLookup(f.Key); ok {
			if f.Requirement != "" {
				if !validRequirement(f.Requirement) {
					return nil, ErrBadRequest
				}
				reqOverride[cf.Key] = f.Requirement
			}
			continue // built-ins are emitted from the catalog below
		}
		// Custom field.
		label := strings.TrimSpace(f.Label)
		if label == "" {
			return nil, ErrBadRequest
		}
		if !validFieldType(f.Type) {
			return nil, ErrBadRequest
		}
		if !validRequirement(f.Requirement) {
			return nil, ErrBadRequest
		}
		key := strings.ToLower(strings.TrimSpace(f.Key))
		if key == "" || !slug.Valid(key) {
			key = slug.Slugify(label)
		}
		if catalogLookupOK(key) {
			// A custom field can't reuse a built-in key.
			return nil, ErrBadRequest
		}
		opts := f.Options
		if f.Type == "select" {
			if len(opts) == 0 {
				return nil, ErrBadRequest
			}
		} else {
			opts = nil
		}
		if seen[key] {
			return nil, ErrBadRequest
		}
		seen[key] = true
		var cfg map[string]any
		if f.Type == "document" {
			cfg = f.Config
		}
		custom = append(custom, ProfileField{Key: key, Label: label, Type: f.Type, Requirement: f.Requirement, Options: opts, Config: cfg, BuiltIn: false})
	}

	out := make([]ProfileField, 0, len(builtins)+len(custom))
	for _, b := range builtins {
		req := b.Requirement
		if r, ok := reqOverride[b.Key]; ok {
			req = r
		}
		out = append(out, ProfileField{Key: b.Key, Label: b.Label, Type: b.Type, Requirement: req, BuiltIn: true})
		seen[b.Key] = true
	}
	out = append(out, custom...)
	return out, nil
}

// validateCustomFieldNames rejects newly added or renamed custom fields whose label or key
// collects prohibited sensitive data (such as SSNs or credit card numbers), while allowing
// unchanged pre-existing fields already saved in the municipality's schema.
func validateCustomFieldNames(in []ProfileField, existing []gen.ListProfileFieldsRow) error {
	for i, f := range in {
		if catalogLookupOK(f.Key) {
			continue
		}
		label := strings.TrimSpace(f.Label)
		rawKey := strings.ToLower(strings.TrimSpace(f.Key))
		key := rawKey
		if key == "" || !slug.Valid(key) {
			key = slug.Slugify(label)
		}
		err := fields.ValidateCustomFieldName(label, rawKey)
		if err == nil && key != rawKey {
			err = fields.ValidateCustomFieldName(label, key)
		}
		if err == nil {
			continue
		}
		if isPreExistingProfileField(existing, rawKey, key, label) {
			continue
		}
		return &fields.InputError{Index: i, Field: "label", Message: err.Error(), Err: ErrBadRequest}
	}
	return nil
}

func isPreExistingProfileField(existing []gen.ListProfileFieldsRow, rawKey, key, label string) bool {
	for _, ex := range existing {
		if ex.BuiltIn {
			continue
		}
		if (ex.FieldKey == key || (rawKey != "" && ex.FieldKey == rawKey)) && strings.EqualFold(strings.TrimSpace(ex.Label), label) {
			return true
		}
	}
	return false
}

// SeedDefaults inserts the 4 built-in profile fields for a tenant. Idempotent: no-op if the
// tenant already has any profile_fields. RLS-scoped. (The 0038 migration backfill does this
// for existing tenants; SeedDefaults covers NEW tenants — mirrors vessels.SeedDefaults.)
func (s *Service) SeedDefaults(ctx context.Context, tid uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.CountProfileFields(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		for i, f := range builtins {
			if err := q.InsertProfileField(ctx, gen.InsertProfileFieldParams{
				TenantID: tid, FieldKey: f.Key, Label: f.Label, FieldType: f.Type,
				Requirement: f.Requirement, Options: []byte("[]"), Config: []byte("{}"), Position: int32(i), BuiltIn: true,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetProfileForUser returns the tenant's profile-field schema plus one person's GLOBAL stored
// profile_values (identity-owned) — the admin view. The schema is tenant-scoped (RLS); the
// values are read by identity (non-RLS, works inside the same tx).
func (s *Service) GetProfileForUser(ctx context.Context, tid, identityID uuid.UUID) (flds []ProfileField, values map[string]any, err error) {
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListProfileFields(ctx)
		if e != nil {
			return e
		}
		flds = rowsToSchema(rows)
		raw, e := q.GetIdentityProfileValues(ctx, identityID)
		if e != nil {
			return e
		}
		values = decodeValues(raw)
		return nil
	})
	return flds, values, err
}

// GetProfile returns a person's GLOBAL profile_values (jsonb → map), keyed by identity — the
// same answers everywhere they go.
func (s *Service) GetProfile(ctx context.Context, identityID uuid.UUID) (map[string]any, error) {
	raw, err := s.store.Queries().GetIdentityProfileValues(ctx, identityID)
	if err != nil {
		return nil, err
	}
	return decodeValues(raw), nil
}

// SaveProfile validates the incoming values against THIS tenant's schema (required enforced),
// merge-not-blanks them into the person's GLOBAL profile_values (identity-owned; a key is only
// overwritten when the incoming value is non-empty), stores the merge on the identity, syncs
// full_name → the identity's display_name, and — if the merged profile is complete for this
// tenant's schema — clears the conditional flag on the person's permits AT THIS tenant. One
// WithTenantTx (schema is RLS-scoped; identity values are non-RLS).
func (s *Service) SaveProfile(ctx context.Context, tid, identityID uuid.UUID, incoming map[string]any) (map[string]any, error) {
	var merged map[string]any
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListProfileFields(ctx)
		if e != nil {
			return e
		}
		schema := rowsToSchema(rows)

		cur, e := q.GetIdentityProfileValues(ctx, identityID)
		if e != nil {
			return e
		}
		merged = mergeNotBlank(decodeValues(cur), incoming)

		if e := fields.ValidateFieldValues(toFieldDefs(schema), merged); e != nil {
			return ErrBadRequest
		}
		var stored map[string]any
		merged, stored, e = SyncPhone(ctx, q, identityID, merged, incoming)
		if errors.Is(e, ErrPhone) {
			return fmt.Errorf("%w: %v", ErrBadRequest, e)
		}
		if e != nil {
			return e
		}

		raw, e := json.Marshal(stored)
		if e != nil {
			return e
		}
		if len(stored) == 0 {
			raw = []byte("{}")
		}
		if e := q.UpdateIdentityProfileValues(ctx, gen.UpdateIdentityProfileValuesParams{
			ID: identityID, ProfileValues: raw,
		}); e != nil {
			return e
		}
		if v, ok := merged[nameFieldKey].(string); ok && strings.TrimSpace(v) != "" {
			name := strings.TrimSpace(v)
			if e := q.SetIdentityDisplayName(ctx, gen.SetIdentityDisplayNameParams{ID: identityID, DisplayName: &name}); e != nil {
				return e
			}
		}
		if e := recordProfileUpdated(ctx, q, tid, identityID, incoming); e != nil {
			return e
		}
		if ProfileComplete(schema, merged) {
			// Clear the person's conditional permits at THIS tenant (their membership here).
			if m, e := q.GetMembership(ctx, gen.GetMembershipParams{
				IdentityID: identityID, TenantID: tid,
			}); e == nil {
				cleared, e := q.ClearConditionalForHolder(ctx, m.ID)
				if e != nil {
					return e
				}
				if e := feed.RecordConditionalCleared(ctx, q, tid, cleared); e != nil {
					return e
				}
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		return nil
	})
	return merged, err
}

// ProfileComplete reports whether every required field has a non-empty value present
// (addresses require non-empty street/city/state/zip). Pure — used by Phase 2's conditional
// grant. Exported.
func ProfileComplete(schema []ProfileField, values map[string]any) bool {
	for _, f := range schema {
		if !fields.RequiredAtSubmit(f.Requirement) {
			continue
		}
		v, present := values[f.Key]
		if !present {
			return false
		}
		if f.Type == "address" {
			if !fields.AddressComplete(v) {
				return false
			}
			continue
		}
		if f.Type == "document" {
			if len(fields.DocumentIDs(v)) == 0 {
				return false
			}
			continue
		}
		s, ok := v.(string)
		if ok {
			if strings.TrimSpace(s) == "" {
				return false
			}
			continue
		}
		// Non-string required value (number/boolean/date as non-string) — present is enough,
		// except nil.
		if v == nil {
			return false
		}
	}
	return true
}

// --- helpers ---

func toFieldDefs(schema []ProfileField) []fields.FieldDef {
	out := make([]fields.FieldDef, 0, len(schema))
	for _, f := range schema {
		out = append(out, fields.FieldDef{
			ID: f.Key, Type: f.Type, Required: fields.RequiredAtSubmit(f.Requirement), Options: f.Options,
		})
	}
	return out
}

func rowsToSchema(rows []gen.ListProfileFieldsRow) []ProfileField {
	out := make([]ProfileField, 0, len(rows))
	for _, r := range rows {
		out = append(out, ProfileField{
			Key: r.FieldKey, Label: r.Label, Type: r.FieldType, Requirement: r.Requirement,
			Options: fields.DecodeOptions(r.Options), Config: decodeConfig(r.Config), BuiltIn: r.BuiltIn, Position: int(r.Position),
		})
	}
	return out
}

// mergeNotBlank overlays incoming onto cur, only overwriting a key when the incoming value is
// non-empty (so a partial save never blanks an existing field). Empty = nil, empty string, or
// an address object with no non-empty required part.
func mergeNotBlank(cur, incoming map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, cur)
	for k, v := range incoming {
		if valueBlank(v) {
			continue
		}
		out[k] = v
	}
	return out
}

func valueBlank(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []string:
		for _, s := range t {
			if strings.TrimSpace(s) != "" {
				return false
			}
		}
		return true
	case []any:
		return len(fields.DocumentIDs(t)) == 0
	case map[string]any:
		// Treat an address-shaped object with no non-empty parts as blank.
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

func decodeValues(raw []byte) map[string]any {
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func encodeOptions(opts []string) []byte {
	if opts == nil {
		opts = []string{}
	}
	b, _ := json.Marshal(opts)
	return b
}

func validFieldType(t string) bool {
	switch t {
	case "text", "number", "date", "select", "boolean", "address", "document":
		return true
	}
	return false
}

// encodeConfig/decodeConfig (de)serialize a profile field's per-field config jsonb (e.g. a document
// field's accepted-types/expiry/multiple options). The column is NOT NULL DEFAULT '{}', so a nil
// config encodes to '{}'.
func encodeConfig(cfg map[string]any) []byte {
	if cfg == nil {
		cfg = map[string]any{}
	}
	b, _ := json.Marshal(cfg)
	return b
}
func decodeConfig(b []byte) map[string]any {
	out := map[string]any{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func validRequirement(r string) bool { return fields.ValidRequirement(r) }

func catalogLookupOK(key string) bool {
	_, ok := catalogLookup(key)
	return ok
}

// recordProfileUpdated writes person.profile_updated with the request's actor (the person, or
// an admin who edited it). The subject is the person's membership here (none: no subject id).
func recordProfileUpdated(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID, incoming map[string]any) error {
	return feed.Guard(ctx, q, "person.profile_updated", func() error { return recordProfileUpdatedRow(ctx, q, tid, identityID, incoming) })
}

// recordProfileUpdatedRow is the body of recordProfileUpdated; recordProfileUpdated runs it inside a feed savepoint.
func recordProfileUpdatedRow(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID, incoming map[string]any) error {
	var subject *uuid.UUID
	if m, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid}); e == nil {
		subject = &m.ID
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	name, err := feed.Name(ctx, q, subject, "a resident")
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(incoming))
	for k := range incoming {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	e := feed.Event{Kind: "person.profile_updated", SubjectUserID: subject, SubjectName: name,
		Detail: map[string]any{"fields": keys}}
	if subject != nil {
		e.Link = "/admin/users/" + subject.String()
	}
	return feed.RecordActing(ctx, q, tid, e, func(actor string) string {
		if actor == name {
			return name + " updated their profile"
		}
		return actor + " updated the profile of " + name
	})
}
