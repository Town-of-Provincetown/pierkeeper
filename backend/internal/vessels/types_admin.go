package vessels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

var (
	ErrInvalidSlug   = errors.New("invalid slug")
	ErrDuplicateSlug = errors.New("vessel type slug already in use")
	ErrBuiltInType   = errors.New("built-in vessel type cannot be modified that way")
	ErrTypeInUse     = errors.New("vessel type is in use by a vessel")
	ErrTypeNotFound  = errors.New("vessel type not found")
)

// RestoreInputError refuses a restore input or slug conflict (→ 400 with field).
type RestoreInputError struct {
	Field   string
	Message string
}

func (e *RestoreInputError) Error() string { return e.Message }

// AdminVesselType is the configurator's view of a type (all types incl. inactive, with
// per-field built_in + a vessel count for the delete guard).
type AdminVesselType struct {
	ID                uuid.UUID
	Name, Slug        string
	Position          int
	BuiltIn, Active   bool
	InsuranceShow     string
	InsuranceRequired string
	Fields            []AdminTypeField
	VesselCount       int
	RemovedAt         *time.Time
}
type AdminTypeField struct {
	Key, Label, Type, Show, Requirement string
	RequiredCommercialOnly              bool
	Options                             []string
	Config                              map[string]any
	BuiltIn                             bool
}

// BuiltInField is one entry of the catalog menu the configurator offers when adding fields.
type BuiltInField struct {
	Key, Label, Type string
	Options          []string
}

type TypeFieldInput struct {
	Key, Label, Type, Show, Requirement string
	RequiredCommercialOnly              bool
	Options                             []string
	Config                              map[string]any
	BuiltIn                             bool
}
type TypeCreateInput struct {
	Name, Slug                       string
	Active                           bool
	InsuranceShow, InsuranceRequired string
	Fields                           []TypeFieldInput
}
type TypeUpdateInput struct {
	Name, Slug                       *string
	Active                           *bool
	Position                         *int
	InsuranceShow, InsuranceRequired *string
	Fields                           *[]TypeFieldInput
}

// BuiltInFields exposes the catalog menu (the built-in field definitions).
func (s *Service) BuiltInFields() []BuiltInField {
	out := make([]BuiltInField, 0, len(builtinFields))
	for _, f := range builtinFields {
		out = append(out, BuiltInField{Key: f.Key, Label: f.Label, Type: f.Type, Options: f.Options})
	}
	return out
}

// ListAllTypes returns every type (active + inactive) with its field schema + a vessel count.
func (s *Service) ListAllTypes(ctx context.Context, tid uuid.UUID) ([]AdminVesselType, error) {
	var out []AdminVesselType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		types, e := q.ListVesselTypes(ctx)
		if e != nil {
			return e
		}
		allFields, e := q.ListVesselTypeFields(ctx)
		if e != nil {
			return e
		}
		byType := map[uuid.UUID][]AdminTypeField{}
		for _, f := range allFields {
			byType[f.VesselTypeID] = append(byType[f.VesselTypeID], AdminTypeField{
				Key: f.FieldKey, Label: f.Label, Type: f.FieldType, Show: f.Show,
				Requirement: f.Requirement, RequiredCommercialOnly: f.RequiredCommercialOnly,
				Options: fields.DecodeOptions(f.Options), Config: decodeConfig(f.Config), BuiltIn: f.BuiltIn,
			})
		}
		for _, t := range types {
			cnt, e := q.CountVesselsForType(ctx, t.ID)
			if e != nil {
				return e
			}
			at := AdminVesselType{
				ID: t.ID, Name: t.Name, Slug: t.Slug, Position: int(t.Position),
				BuiltIn: t.BuiltIn, Active: t.Active, InsuranceShow: t.InsuranceShow,
				InsuranceRequired: t.InsuranceRequired, Fields: byType[t.ID], VesselCount: int(cnt),
			}
			if at.Fields == nil {
				at.Fields = []AdminTypeField{}
			}
			out = append(out, at)
		}
		return nil
	})
	return out, err
}

// ListArchivedTypes returns archived (soft-deleted) vessel types, newest first.
func (s *Service) ListArchivedTypes(ctx context.Context, tid uuid.UUID) ([]AdminVesselType, error) {
	var out []AdminVesselType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		types, e := q.ListArchivedVesselTypes(ctx)
		if e != nil {
			return e
		}
		allFields, e := q.ListVesselTypeFields(ctx)
		if e != nil {
			return e
		}
		byType := map[uuid.UUID][]AdminTypeField{}
		for _, f := range allFields {
			byType[f.VesselTypeID] = append(byType[f.VesselTypeID], AdminTypeField{
				Key: f.FieldKey, Label: f.Label, Type: f.FieldType, Show: f.Show,
				Requirement: f.Requirement, RequiredCommercialOnly: f.RequiredCommercialOnly,
				Options: fields.DecodeOptions(f.Options), Config: decodeConfig(f.Config), BuiltIn: f.BuiltIn,
			})
		}
		for _, t := range types {
			cnt, e := q.CountVesselsForType(ctx, t.ID)
			if e != nil {
				return e
			}
			var removed *time.Time
			if t.RemovedAt.Valid {
				rt := t.RemovedAt.Time
				removed = &rt
			}
			at := AdminVesselType{
				ID: t.ID, Name: t.Name, Slug: t.Slug, Position: int(t.Position),
				BuiltIn: t.BuiltIn, Active: t.Active, InsuranceShow: t.InsuranceShow,
				InsuranceRequired: t.InsuranceRequired, Fields: byType[t.ID], VesselCount: int(cnt),
				RemovedAt: removed,
			}
			if at.Fields == nil {
				at.Fields = []AdminTypeField{}
			}
			out = append(out, at)
		}
		return nil
	})
	return out, err
}

// GetTypeBySlug resolves a slug to its full AdminVesselType (RLS-scoped) → ErrTypeNotFound.
func (s *Service) GetTypeBySlug(ctx context.Context, tid uuid.UUID, sl string) (AdminVesselType, error) {
	var found AdminVesselType
	var ok bool
	all, err := s.ListAllTypes(ctx, tid)
	if err != nil {
		return AdminVesselType{}, err
	}
	for _, t := range all {
		if t.Slug == sl {
			found, ok = t, true
			break
		}
	}
	if !ok {
		return AdminVesselType{}, ErrTypeNotFound
	}
	return found, nil
}

func (s *Service) CreateType(ctx context.Context, tid uuid.UUID, in TypeCreateInput) (uuid.UUID, error) {
	sl := slug.Slugify(in.Name)
	if in.Slug != "" {
		sl = strings.ToLower(strings.TrimSpace(in.Slug))
		if !slug.Valid(sl) {
			return uuid.Nil, ErrInvalidSlug
		}
	}
	if err := validateTypeCore(in.InsuranceShow, in.InsuranceRequired); err != nil {
		return uuid.Nil, err
	}
	prepared, err := prepareFields(in.Fields)
	if err != nil {
		return uuid.Nil, err
	}
	if err := validateVesselFieldNames(in.Fields, prepared, nil); err != nil {
		return uuid.Nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return uuid.Nil, ErrBadRequest
	}

	var id uuid.UUID
	e := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.CountVesselTypes(ctx)
		if err != nil {
			return err
		}
		newID, err := q.InsertVesselType(ctx, gen.InsertVesselTypeParams{
			TenantID: tid, Name: strings.TrimSpace(in.Name), Slug: sl, Position: int32(n),
			BuiltIn: false, InsuranceShow: in.InsuranceShow, InsuranceRequired: in.InsuranceRequired,
		})
		if err != nil {
			return err
		}
		id = newID
		if err := writeTypeFields(ctx, q, tid, newID, prepared); err != nil {
			return err
		}
		return recordVesselType(ctx, q, tid, "created", strings.TrimSpace(in.Name), sl)
	})
	if pgerr.IsUniqueViolation(e) {
		return uuid.Nil, ErrDuplicateSlug
	}
	return id, e
}

func (s *Service) UpdateType(ctx context.Context, tid, id uuid.UUID, in TypeUpdateInput) error {
	if in.InsuranceShow != nil || in.InsuranceRequired != nil {
		show, req := deref(in.InsuranceShow, "always"), deref(in.InsuranceRequired, "optional")
		if err := validateTypeCore(show, req); err != nil {
			return err
		}
	}
	var prepared []preparedField
	if in.Fields != nil {
		p, err := prepareFields(*in.Fields)
		if err != nil {
			return err
		}
		prepared = p
	}
	var sl *string
	if in.Slug != nil {
		v := strings.ToLower(strings.TrimSpace(*in.Slug))
		if !slug.Valid(v) {
			return ErrInvalidSlug
		}
		sl = &v
	}
	e := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, err := q.GetVesselType(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTypeNotFound
		}
		if err != nil {
			return err
		}
		if in.Fields != nil {
			existing, err := q.ListFieldsForVesselType(ctx, id)
			if err != nil {
				return err
			}
			if err := validateVesselFieldNames(*in.Fields, prepared, existing); err != nil {
				return err
			}
		}
		// Built-in types: slug immutable — drop a slug change rather than error.
		slugArg := sl
		if cur.BuiltIn {
			slugArg = nil
		}
		var pos *int32
		if in.Position != nil {
			v := int32(*in.Position)
			pos = &v
		}
		if err := q.UpdateVesselType(ctx, gen.UpdateVesselTypeParams{
			ID: id, Name: in.Name, Slug: slugArg, Position: pos, Active: in.Active,
			InsuranceShow: in.InsuranceShow, InsuranceRequired: in.InsuranceRequired,
		}); err != nil {
			return err
		}
		if in.Fields != nil {
			if err := q.DeleteVesselTypeFields(ctx, id); err != nil {
				return err
			}
			if err := writeTypeFields(ctx, q, tid, id, prepared); err != nil {
				return err
			}
		}
		name := cur.Name
		if in.Name != nil {
			name = *in.Name
		}
		return recordVesselType(ctx, q, tid, "changed", name, cur.Slug)
	})
	if pgerr.IsUniqueViolation(e) {
		return ErrDuplicateSlug
	}
	return e
}

func (s *Service) DeleteType(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, err := q.GetVesselType(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTypeNotFound
		}
		if err != nil {
			return err
		}
		if cur.BuiltIn {
			return ErrBuiltInType
		}
		cnt, err := q.CountVesselsForType(ctx, id)
		if err != nil {
			return err
		}
		if cnt > 0 {
			return ErrTypeInUse
		}
		n, err := q.DeleteVesselType(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrTypeNotFound
		}
		return recordVesselType(ctx, q, tid, "deleted", cur.Name, "")
	})
}

// RestoreType restores an archived vessel type, optionally updating its name and/or slug.
// Slug conflicts return *RestoreInputError on field "slug" (→ 400).
func (s *Service) RestoreType(ctx context.Context, tid, id uuid.UUID, newName, newSlug *string) (AdminVesselType, error) {
	var cleanName, cleanSlug *string
	if newName != nil {
		n := strings.TrimSpace(*newName)
		if n == "" {
			return AdminVesselType{}, &RestoreInputError{Field: "name", Message: "Name is required."}
		}
		cleanName = &n
	}
	if newSlug != nil {
		sl := strings.ToLower(strings.TrimSpace(*newSlug))
		if !slug.Valid(sl) {
			return AdminVesselType{}, ErrInvalidSlug
		}
		cleanSlug = &sl
	}
	var effectiveSlug string
	var restoredSlug string
	e := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, err := q.GetVesselTypeForRestore(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTypeNotFound
		}
		if err != nil {
			return err
		}
		if cleanSlug == nil && cleanName != nil {
			sl := slug.Slugify(*cleanName)
			cleanSlug = &sl
		}
		effectiveSlug = cur.Slug
		if cleanSlug != nil {
			effectiveSlug = *cleanSlug
		}
		r, err := q.RestoreVesselType(ctx, gen.RestoreVesselTypeParams{
			ID: id, Name: cleanName, Slug: cleanSlug,
		})
		if err != nil {
			return err
		}
		restoredSlug = r.Slug
		return recordVesselType(ctx, q, tid, "restored", r.Name, r.Slug)
	})
	if pgerr.IsUniqueViolation(e) {
		return AdminVesselType{}, &RestoreInputError{
			Field:   "slug",
			Message: fmt.Sprintf("An active vessel type already uses the link %q. Enter a new link to restore this one.", effectiveSlug),
		}
	}
	if e != nil {
		return AdminVesselType{}, e
	}
	return s.GetTypeBySlug(ctx, tid, restoredSlug)
}

type preparedField struct {
	Key, Label, Type, Show, Requirement string
	RequiredCommercialOnly              bool
	Options                             []string
	Config                              map[string]any
	BuiltIn                             bool
}

func validateTypeCore(insuranceShow, insuranceRequired string) error {
	if !in3(insuranceShow, "never", "always", "commercial") {
		return ErrBadRequest
	}
	if !in3(insuranceRequired, "optional", "required", "required_if_commercial") {
		return ErrBadRequest
	}
	return nil
}

// prepareFields validates + normalizes the field set. Built-in fields derive label/type/
// options from the catalog (server integrity); custom fields use the input + a slug key.
// Rejects duplicate keys, invalid types/show/requirement, and select-without-options.
func prepareFields(in []TypeFieldInput) ([]preparedField, error) {
	out := make([]preparedField, 0, len(in))
	seen := map[string]bool{}
	for _, f := range in {
		if !in2(f.Show, "always", "commercial") {
			return nil, ErrBadRequest
		}
		if !fields.ValidRequirement(f.Requirement) {
			return nil, ErrBadRequest
		}
		pf := preparedField{
			Show: f.Show, Requirement: f.Requirement,
			RequiredCommercialOnly: f.RequiredCommercialOnly, Config: f.Config, BuiltIn: f.BuiltIn,
		}
		if f.BuiltIn {
			cf, ok := catalogLookup(f.Key)
			if !ok {
				return nil, ErrBadRequest // built-in key must be in the catalog
			}
			pf.Key, pf.Label, pf.Type, pf.Options = cf.Key, cf.Label, cf.Type, cf.Options
		} else {
			label := strings.TrimSpace(f.Label)
			if label == "" {
				return nil, ErrBadRequest
			}
			ft := f.Type
			if !in6(ft, "text", "number", "date", "select", "boolean", "document") {
				return nil, ErrBadRequest
			}
			key := strings.ToLower(strings.TrimSpace(f.Key))
			if key == "" || !slug.Valid(key) {
				key = slug.Slugify(label)
			}
			opts := f.Options
			if ft == "select" && len(opts) == 0 {
				return nil, ErrBadRequest
			}
			if ft != "select" {
				opts = nil
			}
			pf.Key, pf.Label, pf.Type, pf.Options = key, label, ft, opts
		}
		if seen[pf.Key] {
			return nil, ErrBadRequest // duplicate field key in the type
		}
		seen[pf.Key] = true
		out = append(out, pf)
	}
	return out, nil
}

// validateVesselFieldNames rejects newly added or renamed custom fields whose label or key
// collects prohibited sensitive data (such as SSNs or credit card numbers), while allowing
// unchanged pre-existing fields already stored on the vessel type.
func validateVesselFieldNames(raw []TypeFieldInput, prepared []preparedField, existing []gen.ListFieldsForVesselTypeRow) error {
	for i, f := range raw {
		pf := prepared[i]
		if pf.BuiltIn {
			continue
		}
		rawKey := strings.ToLower(strings.TrimSpace(f.Key))
		err := fields.ValidateCustomFieldName(pf.Label, rawKey)
		if err == nil && pf.Key != rawKey {
			err = fields.ValidateCustomFieldName(pf.Label, pf.Key)
		}
		if err == nil {
			continue
		}
		if isPreExistingVesselField(existing, rawKey, pf.Key, pf.Label) {
			continue
		}
		return &fields.InputError{Index: i, Field: "label", Message: err.Error(), Err: ErrBadRequest}
	}
	return nil
}

func isPreExistingVesselField(existing []gen.ListFieldsForVesselTypeRow, rawKey, key, label string) bool {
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

func writeTypeFields(ctx context.Context, q *gen.Queries, tid, typeID uuid.UUID, fs []preparedField) error {
	for i, f := range fs {
		if err := q.InsertVesselTypeField(ctx, gen.InsertVesselTypeFieldParams{
			TenantID: tid, VesselTypeID: typeID, FieldKey: f.Key, Label: f.Label, FieldType: f.Type,
			Show: f.Show, Requirement: f.Requirement, Options: encodeOptions(f.Options),
			Config: encodeConfig(f.Config), RequiredCommercialOnly: f.RequiredCommercialOnly,
			Position: int32(i), BuiltIn: f.BuiltIn,
		}); err != nil {
			return err
		}
	}
	return nil
}

func encodeOptions(opts []string) []byte {
	if opts == nil {
		opts = []string{}
	}
	b, _ := json.Marshal(opts)
	return b
}

// encodeConfig/decodeConfig (de)serialize a field's per-type config jsonb (e.g. a document
// field's acceptedTypes/expires/multiple/instructions). Absent → an empty object.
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
func in2(v, a, b string) bool          { return v == a || v == b }
func in3(v, a, b, c string) bool       { return v == a || v == b || v == c }
func in5(v, a, b, c, d, e string) bool { return v == a || v == b || v == c || v == d || v == e }
func in6(v, a, b, c, d, e, f string) bool {
	return v == a || v == b || v == c || v == d || v == e || v == f
}
func deref(p *string, d string) string {
	if p != nil {
		return *p
	}
	return d
}

// recordVesselType writes setup.vessel_type with the request's actor (the live feed).
func recordVesselType(ctx context.Context, q *gen.Queries, tid uuid.UUID, verb, name, sl string) error {
	link := "/admin/vessel-types"
	if sl != "" {
		link += "/" + sl
	}
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.vessel_type", Link: link,
		Detail: map[string]any{"action": verb, "name": name}},
		func(actor string) string { return actor + " " + verb + " the vessel type " + name })
}
