// Package permits holds the permit-type catalog: what a municipality issues/charges for
// (mooring permit, kayak rack, dock slip, fees). A permit type carries a price + GL code
// (billing) plus a frequency, a typed custom-field schema, and an optional spatial
// designation (one area, or the inventory units it sells). Tables are tenant-scoped (RLS), so
// everything runs inside WithTenantTx. (Invoicing against these lands later as billing.)
package permits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

var (
	// ErrInvalidSlug is returned when a client-supplied slug is not lowercase
	// alphanumeric words joined by single hyphens.
	ErrInvalidSlug = errors.New("invalid slug")
	// ErrDuplicateSlug is returned when a slug collides with an existing permit type in
	// the same municipality (the (tenant_id, slug) unique constraint).
	ErrDuplicateSlug = errors.New("permit type slug already in use")
	// ErrTypeInUse is returned when deleting a permit type that still has permits or
	// applications (both are RESTRICT FKs). The HM should deactivate it instead.
	ErrTypeInUse = errors.New("permit type is in use by permits or applications")
	// ErrGLCodeUnknown is returned when the supplied gl_code_id isn't in this
	// municipality's GL registry (RLS makes a cross-tenant id invisible too) → 400.
	ErrGLCodeUnknown = errors.New("unknown GL code")
	// ErrGLCodeNotUsable is returned when a write leaves a type active while its GL code is
	// inactive or the 0061 placeholder. The town requires a real GL code on every active
	// product or service (→ 400, field glCodeId).
	ErrGLCodeNotUsable = errors.New("an active permit type needs an active GL code")
	// ErrActiveTypeNeedsGLCode is the same refusal for a type that was ALREADY active before
	// the write and stays active: the admin did not ask to activate it, so the message says
	// to choose a code or turn Active off (→ 400, field glCodeId).
	ErrActiveTypeNeedsGLCode = errors.New("an already-active permit type needs an active GL code")
	// ErrInventoryRequired is returned when an inventory type links to no inventory node.
	ErrInventoryRequired = errors.New("an inventory permit type needs at least one inventory node")
	// ErrInventoryNodeUnknown is returned when a linked node id is not in this municipality's
	// inventory (RLS makes a node of another municipality invisible too).
	ErrInventoryNodeUnknown = errors.New("unknown inventory node")
	// ErrConditionsTooLong is returned when standard_conditions exceeds MaxConditionsRunes.
	ErrConditionsTooLong = errors.New("standard conditions must be 5000 characters or fewer")
	// ErrInvalidField is wrapped when a permit type custom field fails validation (→ 400).
	ErrInvalidField = errors.New("invalid custom field")
)

// RestoreInputError refuses a restore input or slug conflict (→ 400 with field).
type RestoreInputError struct {
	Field   string
	Message string
}

func (e *RestoreInputError) Error() string { return e.Message }

// MaxConditionsRunes is the maximum length of standard_conditions on a permit type.
const MaxConditionsRunes = 5000

// SpatialModeInventory is the mode of a type that sells units from the inventory tree.
const SpatialModeInventory = "inventory"

type Service struct{ store *db.Store }

func NewService(store *db.Store) *Service { return &Service{store: store} }

// Field is one typed piece of information a permit captures (e.g. a slip number, a document).
type Field struct {
	ID          uuid.UUID      `json:"id"`
	Label       string         `json:"label"`
	Type        string         `json:"type"`
	Requirement string         `json:"requirement"` // optional | required_to_submit | required_to_approve
	Options     []string       `json:"options"`
	Config      map[string]any `json:"config"` // per-type config (e.g. document acceptedTypes/expires/multiple)
	HMAssigned  bool           `json:"hmAssigned"`
	Position    int            `json:"position"`
}

// PermitType is the full aggregate: core row + its fields + the inventory nodes it sells from.
type PermitType struct {
	ID                 uuid.UUID `json:"id"`
	Name               string    `json:"name"`
	Slug               string    `json:"slug"`
	Description        string    `json:"description"`
	StandardConditions string    `json:"standardConditions"`
	PriceCents         int       `json:"priceCents"`
	GLCodeID         uuid.UUID `json:"glCodeId"`
	GLCode           string    `json:"glCode"` // resolved registry code text (read-only)
	Active           bool      `json:"active"`
	BillingPeriod    string    `json:"billingPeriod"`
	SpatialMode      string    `json:"spatialMode"`
	AreaGeomJSON     string    `json:"areaGeom"` // "" = none
	WaitlistFeeCents int       `json:"waitlistFeeCents"`
	// RequiresVessel: applying means naming a boat. Independent of SpatialMode.
	RequiresVessel bool `json:"requiresVessel"`
	// PricingMode reinterprets PriceCents: flat = the fee, per_foot = the rate per foot.
	PricingMode        string `json:"pricingMode"`
	MinimumChargeCents int    `json:"minimumChargeCents"`
	WaitlistMode       string `json:"waitlistMode"` // none | always | when_full
	CapacityMode       string `json:"capacityMode"` // unlimited | fixed | inventory
	Capacity           int    `json:"capacity"`     // >= 0
	WaitlistAutoOffer  bool   `json:"waitlistAutoOffer"`
	// Expiration & renewal policy (slice 2a). ExpirationMode: billing_period (default;
	// unchanged behavior) | none | interval | calendar_year_end. ExpirationIntervalMonths
	// applies to interval mode. Renewable/RenewalGraceDays configure the (later) renewal slices.
	ExpirationMode           string `json:"expirationMode"`
	ExpirationIntervalMonths int    `json:"expirationIntervalMonths"`
	Renewable                bool   `json:"renewable"`
	RenewalGraceDays         int    `json:"renewalGraceDays"`
	// Sold/CapacityTotal/WaitlistCount are computed (read-only) for the HM catalog view.
	// Sold = active permits (fixed/unlimited) or taken units (inventory). CapacityTotal is
	// the effective "of N" denominator — capacity (fixed) / total units (inventory) / nil
	// (unlimited). WaitlistCount = applications in line (waitlisted or offered).
	Sold          int     `json:"sold"`
	CapacityTotal *int    `json:"capacityTotal"`
	WaitlistCount int     `json:"waitlistCount"`
	Fields        []Field `json:"fields"`
	// InventoryNodeIDs are the inventory nodes this type sells from (never nil).
	InventoryNodeIDs []uuid.UUID `json:"inventoryNodeIds"`
	RemovedAt        *time.Time  `json:"removedAt,omitempty"`
}

type FieldInput struct {
	Label       string
	Type        string
	Requirement string
	Options     []string
	Config      map[string]any
	HMAssigned  bool
}

type CreateInput struct {
	Name, Description          string
	StandardConditions         string
	GLCodeID                   uuid.UUID // a gl_codes registry entry (must exist in this tenant)
	Slug                       string    // optional; empty → derived from Name
	PriceCents                 int
	WaitlistFeeCents           int
	RequiresVessel             bool
	PricingMode                string
	MinimumChargeCents         int
	Active                     bool
	BillingPeriod, SpatialMode string
	WaitlistMode, CapacityMode string
	Capacity                   int
	WaitlistAutoOffer          bool
	ExpirationMode             string
	ExpirationIntervalMonths   int
	Renewable                  bool
	RenewalGraceDays           int
	AreaGeomJSON               *string // nil = none
	Fields                     []FieldInput
	InventoryNodeIDs           []uuid.UUID // the nodes an inventory type sells from
}

type UpdateInput struct {
	Name, Description          *string
	StandardConditions         *string
	GLCodeID                   *uuid.UUID // non-nil = repoint at another registry entry
	Slug                       *string    // non-nil = set the slug
	PriceCents                 *int
	WaitlistFeeCents           *int
	RequiresVessel             *bool
	PricingMode                *string
	MinimumChargeCents         *int
	Active                     *bool
	BillingPeriod, SpatialMode *string
	WaitlistMode, CapacityMode *string
	Capacity                   *int
	WaitlistAutoOffer          *bool
	ExpirationMode             *string
	ExpirationIntervalMonths   *int
	Renewable                  *bool
	RenewalGraceDays           *int
	AreaGeomJSON               *string       // set when SpatialMode resolves to 'area'
	Fields                     *[]FieldInput // non-nil = replace the whole set
	InventoryNodeIDs           *[]uuid.UUID  // non-nil = replace the links; nil = unchanged
}

// ListArchived returns archived (soft-deleted) permit types, newest first.
func (s *Service) ListArchived(ctx context.Context, tid uuid.UUID) ([]PermitType, error) {
	var out []PermitType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListArchivedPermitTypes(ctx)
		if e != nil {
			return e
		}
		fields, e := q.ListPermitTypeFields(ctx)
		if e != nil {
			return e
		}
		links, e := q.ListPermitTypeInventoryLinks(ctx)
		if e != nil {
			return e
		}
		byField := map[uuid.UUID][]Field{}
		for _, f := range fields {
			byField[f.PermitTypeID] = append(byField[f.PermitTypeID], Field{
				ID: f.ID, Label: f.Label, Type: f.FieldType, Requirement: f.Requirement,
				Options: decodeOptions(f.Options), Config: decodeConfig(f.Config), HMAssigned: f.HmAssigned, Position: int(f.Position),
			})
		}
		byType := map[uuid.UUID][]uuid.UUID{}
		for _, l := range links {
			byType[l.PermitTypeID] = append(byType[l.PermitTypeID], l.NodeID)
		}
		for _, r := range rows {
			snap, e := computeCapacity(ctx, q, r.ID, r.CapacityMode, int(r.Capacity))
			if e != nil {
				return e
			}
			waiting, e := q.CountWaitlistedForType(ctx, r.ID)
			if e != nil {
				return e
			}
			var removed *time.Time
			if r.RemovedAt.Valid {
				t := r.RemovedAt.Time
				removed = &t
			}
			pt := PermitType{
				ID: r.ID, Name: r.Name, Slug: r.Slug, Description: r.Description, StandardConditions: r.StandardConditions, PriceCents: int(r.PriceCents),
				GLCodeID: r.GlCodeID, GLCode: r.GlCode, Active: r.Active, BillingPeriod: r.BillingPeriod,
				SpatialMode: r.SpatialMode, AreaGeomJSON: asString(r.AreaGeomJson),
				WaitlistFeeCents:   int(r.WaitlistFeeCents),
				RequiresVessel:     r.RequiresVessel,
				PricingMode:        r.PricingMode,
				MinimumChargeCents: int(r.MinimumChargeCents),
				WaitlistMode:       r.WaitlistMode, CapacityMode: r.CapacityMode,
				Capacity: int(r.Capacity), WaitlistAutoOffer: r.WaitlistAutoOffer,
				ExpirationMode: r.ExpirationMode, ExpirationIntervalMonths: int(r.ExpirationIntervalMonths),
				Renewable: r.Renewable, RenewalGraceDays: int(r.RenewalGraceDays),
				Sold: snap.Sold, CapacityTotal: snap.Total, WaitlistCount: int(waiting),
				Fields: byField[r.ID], InventoryNodeIDs: byType[r.ID], RemovedAt: removed,
			}
			if pt.Fields == nil {
				pt.Fields = []Field{}
			}
			if pt.InventoryNodeIDs == nil {
				pt.InventoryNodeIDs = []uuid.UUID{}
			}
			out = append(out, pt)
		}
		return nil
	})
	return out, err
}

// List returns every permit type with its fields and inventory links assembled.
func (s *Service) List(ctx context.Context, tid uuid.UUID) ([]PermitType, error) {
	var out []PermitType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListPermitTypes(ctx)
		if e != nil {
			return e
		}
		fields, e := q.ListPermitTypeFields(ctx)
		if e != nil {
			return e
		}
		links, e := q.ListPermitTypeInventoryLinks(ctx)
		if e != nil {
			return e
		}
		byField := map[uuid.UUID][]Field{}
		for _, f := range fields {
			byField[f.PermitTypeID] = append(byField[f.PermitTypeID], Field{
				ID: f.ID, Label: f.Label, Type: f.FieldType, Requirement: f.Requirement,
				Options: decodeOptions(f.Options), Config: decodeConfig(f.Config), HMAssigned: f.HmAssigned, Position: int(f.Position),
			})
		}
		byType := map[uuid.UUID][]uuid.UUID{}
		for _, l := range links {
			byType[l.PermitTypeID] = append(byType[l.PermitTypeID], l.NodeID)
		}
		for _, r := range rows {
			// Computed counts for the HM catalog view (N small count queries per type).
			snap, e := computeCapacity(ctx, q, r.ID, r.CapacityMode, int(r.Capacity))
			if e != nil {
				return e
			}
			waiting, e := q.CountWaitlistedForType(ctx, r.ID)
			if e != nil {
				return e
			}
			pt := PermitType{
				ID: r.ID, Name: r.Name, Slug: r.Slug, Description: r.Description, StandardConditions: r.StandardConditions, PriceCents: int(r.PriceCents),
				GLCodeID: r.GlCodeID, GLCode: r.GlCode, Active: r.Active, BillingPeriod: r.BillingPeriod,
				SpatialMode: r.SpatialMode, AreaGeomJSON: asString(r.AreaGeomJson),
				WaitlistFeeCents:   int(r.WaitlistFeeCents),
				RequiresVessel:     r.RequiresVessel,
				PricingMode:        r.PricingMode,
				MinimumChargeCents: int(r.MinimumChargeCents),
				WaitlistMode:       r.WaitlistMode, CapacityMode: r.CapacityMode,
				Capacity: int(r.Capacity), WaitlistAutoOffer: r.WaitlistAutoOffer,
				ExpirationMode: r.ExpirationMode, ExpirationIntervalMonths: int(r.ExpirationIntervalMonths),
				Renewable: r.Renewable, RenewalGraceDays: int(r.RenewalGraceDays),
				Sold: snap.Sold, CapacityTotal: snap.Total, WaitlistCount: int(waiting),
				Fields: byField[r.ID], InventoryNodeIDs: byType[r.ID],
			}
			if pt.Fields == nil {
				pt.Fields = []Field{}
			}
			if pt.InventoryNodeIDs == nil {
				pt.InventoryNodeIDs = []uuid.UUID{}
			}
			out = append(out, pt)
		}
		return nil
	})
	return out, err
}

// SpatialModeMooring is the built-in reserved mode: a mooring is placed on the harbor
// map AND always collects a boat.
const SpatialModeMooring = "mooring"

// ApplyPermitType is a permit type as the public Apply page sees it: the core facts + its
// custom fields + the inventory tree it sells (inventory types only).
type ApplyPermitType struct {
	ID                 uuid.UUID `json:"id"`
	Name               string    `json:"name"`
	Slug               string    `json:"slug"`
	Description        string    `json:"description"`
	StandardConditions string    `json:"standardConditions"`
	PriceCents         int       `json:"priceCents"`
	BillingPeriod string    `json:"billingPeriod"`
	SpatialMode   string    `json:"spatialMode"`
	// Live availability (computed). WaitlistMode/CapacityMode are passthrough; Available is
	// the remaining count (nil = unbounded/unlimited); SoldOut is true at capacity; State is
	// the boater-facing action: open | waitlist | closed (see availabilityState).
	WaitlistMode string `json:"waitlistMode"`
	CapacityMode string `json:"capacityMode"`
	Available    *int   `json:"available"`
	SoldOut      bool   `json:"soldOut"`
	State        string `json:"state"`
	// RequiresVessel drives the Apply form's boat picker; PricingMode/MinimumChargeCents
	// let it show what the permit will actually cost for the chosen boat.
	RequiresVessel     bool                     `json:"requiresVessel"`
	PricingMode        string                   `json:"pricingMode"`
	MinimumChargeCents int                      `json:"minimumChargeCents"`
	Fields             []Field                  `json:"fields"`
	Inventory          *inventory.AvailableTree `json:"inventory"` // nil for a type that is not inventory
}

// applyTypeCore is the subset of a permit-type core row the apply assembly needs, extracted
// from either ListPermitTypesRow or GetPermitTypeBySlugRow (structurally identical).
type applyTypeCore struct {
	ID                 uuid.UUID
	Name               string
	Slug               string
	Description        string
	StandardConditions string
	PriceCents         int32
	BillingPeriod string
	SpatialMode   string
	WaitlistMode  string
	CapacityMode  string
	Capacity      int32
	// Carried through to the boater read so the Apply form knows to collect a boat and
	// can price a per-foot type. Omitting these silently disabled the vessel picker.
	RequiresVessel     bool
	PricingMode        string
	MinimumChargeCents int32
}

// assembleApplyPermitType builds ONE ApplyPermitType: it computes the type's live
// availability (computeCapacity/availabilityState) and, for an inventory type, the tree it
// sells. inv is the inventory read once for the whole request; nil reads it for this type.
// Runs inside the caller's tenant tx (RLS).
func (s *Service) assembleApplyPermitType(ctx context.Context, q *gen.Queries, r applyTypeCore, fields []Field, inv *inventory.Snapshot) (ApplyPermitType, error) {
	snap, err := computeCapacity(ctx, q, r.ID, r.CapacityMode, int(r.Capacity))
	if err != nil {
		return ApplyPermitType{}, err
	}
	var tree *inventory.AvailableTree
	if r.SpatialMode == SpatialModeInventory {
		if inv == nil {
			if inv, err = inventory.LoadSnapshot(ctx, q); err != nil {
				return ApplyPermitType{}, err
			}
		}
		t := inv.ForType(r.ID)
		tree = &t
	}
	if fields == nil {
		fields = []Field{}
	}
	return ApplyPermitType{
		ID: r.ID, Name: r.Name, Slug: r.Slug, Description: r.Description, StandardConditions: r.StandardConditions, PriceCents: int(r.PriceCents),
		BillingPeriod: r.BillingPeriod, SpatialMode: r.SpatialMode,
		WaitlistMode: r.WaitlistMode, CapacityMode: r.CapacityMode,
		Available: snap.Available, SoldOut: snap.Full,
		State: availabilityState(r.WaitlistMode, snap.Full),
		// Derived exactly as Submit gates it (requires_vessel OR mooring), so the form
		// and the server can never disagree about whether a boat is needed. Reading the
		// column alone would let a mooring row that predates 0066 — or one inserted by
		// direct SQL — report false while Submit still rejects the application.
		RequiresVessel:     r.RequiresVessel || r.SpatialMode == SpatialModeMooring,
		PricingMode:        pricingModeOr(r.PricingMode),
		MinimumChargeCents: int(r.MinimumChargeCents),
		Fields:             fields, Inventory: tree,
	}, nil
}

// ListApplyPermitTypes returns every ACTIVE permit type with its fields and, for
// spatial_mode='inventory' types, the tree it sells. Used by the public boater Apply page.
// Runs inside one WithTenantTx (RLS).
func (s *Service) ListApplyPermitTypes(ctx context.Context, tid uuid.UUID) ([]ApplyPermitType, error) {
	var out []ApplyPermitType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListPermitTypes(ctx)
		if e != nil {
			return e
		}
		fields, e := q.ListPermitTypeFields(ctx)
		if e != nil {
			return e
		}
		byField := map[uuid.UUID][]Field{}
		for _, f := range fields {
			byField[f.PermitTypeID] = append(byField[f.PermitTypeID], Field{
				ID: f.ID, Label: f.Label, Type: f.FieldType, Requirement: f.Requirement,
				Options: decodeOptions(f.Options), Config: decodeConfig(f.Config), HMAssigned: f.HmAssigned, Position: int(f.Position),
			})
		}
		// One inventory read for every inventory type on the page.
		var inv *inventory.Snapshot
		for _, r := range rows {
			if r.Active && r.SpatialMode == SpatialModeInventory {
				if inv, e = inventory.LoadSnapshot(ctx, q); e != nil {
					return e
				}
				break
			}
		}
		for _, r := range rows {
			if !r.Active {
				continue
			}
			pt, e := s.assembleApplyPermitType(ctx, q, applyTypeCore{
				ID: r.ID, Name: r.Name, Slug: r.Slug, Description: r.Description, StandardConditions: r.StandardConditions, PriceCents: r.PriceCents,
				BillingPeriod: r.BillingPeriod, SpatialMode: r.SpatialMode,
				WaitlistMode: r.WaitlistMode, CapacityMode: r.CapacityMode, Capacity: r.Capacity,
				RequiresVessel: r.RequiresVessel, PricingMode: r.PricingMode,
				MinimumChargeCents: r.MinimumChargeCents,
			}, byField[r.ID], inv)
			if e != nil {
				return e
			}
			out = append(out, pt)
		}
		return nil
	})
	return out, err
}

// ErrPermitTypeNotFound is returned by GetApplyPermitTypeBySlug when no ACTIVE permit type
// with the given slug exists in the current tenant.
var ErrPermitTypeNotFound = errors.New("permit type not found")

// pricingModeOr defaults an empty pricing mode to flat, so an older client that omits
// the field keeps the pre-per-foot behavior instead of writing an invalid enum.
func pricingModeOr(mode string) string {
	if mode == "" {
		return billing.PricingModeFlat
	}
	return mode
}

// GetApplyPermitTypeBySlug returns the single ACTIVE permit type with the given slug as the
// public Apply page sees it (fields + its inventory tree + live availability). An unknown
// slug or an inactive type → ErrPermitTypeNotFound. Runs inside one WithTenantTx (RLS).
func (s *Service) GetApplyPermitTypeBySlug(ctx context.Context, tid uuid.UUID, slug string) (ApplyPermitType, error) {
	var out ApplyPermitType
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.GetPermitTypeBySlug(ctx, slug)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPermitTypeNotFound
		}
		if e != nil {
			return e
		}
		if !r.Active {
			return ErrPermitTypeNotFound
		}
		fields, e := q.ListPermitTypeFields(ctx)
		if e != nil {
			return e
		}
		var myFields []Field
		for _, f := range fields {
			if f.PermitTypeID != r.ID {
				continue
			}
			myFields = append(myFields, Field{
				ID: f.ID, Label: f.Label, Type: f.FieldType, Requirement: f.Requirement,
				Options: decodeOptions(f.Options), Config: decodeConfig(f.Config), HMAssigned: f.HmAssigned, Position: int(f.Position),
			})
		}
		pt, e := s.assembleApplyPermitType(ctx, q, applyTypeCore{
			ID: r.ID, Name: r.Name, Slug: r.Slug, Description: r.Description, StandardConditions: r.StandardConditions, PriceCents: r.PriceCents,
			BillingPeriod: r.BillingPeriod, SpatialMode: r.SpatialMode,
			WaitlistMode: r.WaitlistMode, CapacityMode: r.CapacityMode, Capacity: r.Capacity,
			RequiresVessel: r.RequiresVessel, PricingMode: r.PricingMode,
			MinimumChargeCents: r.MinimumChargeCents,
		}, myFields, nil)
		if e != nil {
			return e
		}
		out = pt
		return nil
	})
	return out, err
}

// GetPermitTypeBySlug resolves a permit-type slug to its id within the tenant (admin path).
// Unknown slug → ErrPermitTypeNotFound.
func (s *Service) GetPermitTypeBySlug(ctx context.Context, tid uuid.UUID, slug string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.GetPermitTypeBySlug(ctx, slug)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPermitTypeNotFound
		}
		if e != nil {
			return e
		}
		id = r.ID
		return nil
	})
	return id, err
}

// SeedMooringType creates the built-in 'mooring' permit type for a tenant if none exists.
// Idempotent. permit_types is RLS-forced, so this runs inside WithTenantTx (sets the tenant
// GUC); the existence check is RLS-scoped to this tenant. Callers must run this AFTER the
// tenant row is committed (WithTenantTx uses a separate pooled connection, so the FK
// permit_types.tenant_id -> tenants(id) needs the tenant visible there).
func (s *Service) SeedMooringType(ctx context.Context, tid uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.CountMooringTypes(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		// The built-in type's GL code is itself a registry entry (find-or-create, so
		// re-seeding or a pre-existing '4000-MOORING' row is fine).
		gl, err := q.UpsertGLCode(ctx, gen.UpsertGLCodeParams{
			TenantID: tid, Code: "4000-MOORING", Description: "Mooring fees",
		})
		if err != nil {
			return err
		}
		_, err = q.CreatePermitType(ctx, gen.CreatePermitTypeParams{
			TenantID: tid, Name: "Mooring permit", Slug: "mooring-permit", Description: "", PriceCents: 0,
			GlCodeID: gl.ID, Active: true, BillingPeriod: "seasonal",
			SpatialMode: "mooring", WaitlistMode: "none", CapacityMode: "unlimited",
			ExpirationMode: "billing_period",
			// A mooring application has always collected vessel name/type/LOA, so the
			// built-in type says so explicitly (migration 0066 backfills existing rows).
			RequiresVessel: true,
			PricingMode:    billing.PricingModeFlat,
			AreaGeom:       nil,
		})
		return err
	})
}

// Create writes the core row + fields + inventory links atomically and returns the id. The slug is
// either the (normalized, format-validated) client-supplied one or derived from the name;
// a collision with an existing permit type in the same tenant → ErrDuplicateSlug.
func (s *Service) Create(ctx context.Context, tid uuid.UUID, in CreateInput) (uuid.UUID, error) {
	sc := strings.TrimSpace(in.StandardConditions)
	if utf8.RuneCountInString(sc) > MaxConditionsRunes {
		return uuid.Nil, ErrConditionsTooLong
	}
	sl := slug.Slugify(in.Name)
	if in.Slug != "" {
		sl = strings.ToLower(strings.TrimSpace(in.Slug))
		if !slug.Valid(sl) {
			return uuid.Nil, ErrInvalidSlug
		}
	}
	if err := validateFieldNames(in.Fields, nil); err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		// The FK target must be a registry entry visible under this tenant's RLS.
		if _, e := q.GetGLCode(ctx, in.GLCodeID); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrGLCodeUnknown
			}
			return e
		}
		newID, e := q.CreatePermitType(ctx, gen.CreatePermitTypeParams{
			TenantID: tid, Name: in.Name, Slug: sl, Description: in.Description, StandardConditions: sc, PriceCents: int32(in.PriceCents),
			GlCodeID: in.GLCodeID, Active: in.Active, BillingPeriod: in.BillingPeriod,
			SpatialMode: in.SpatialMode, WaitlistFeeCents: int32(in.WaitlistFeeCents),
			RequiresVessel: in.RequiresVessel, PricingMode: pricingModeOr(in.PricingMode),
			MinimumChargeCents: int32(in.MinimumChargeCents),
			WaitlistMode:       defaultStr(in.WaitlistMode, "none"),
			CapacityMode:       defaultStr(in.CapacityMode, "unlimited"),
			Capacity:           int32(in.Capacity), WaitlistAutoOffer: in.WaitlistAutoOffer,
			ExpirationMode:           defaultStr(in.ExpirationMode, "billing_period"),
			ExpirationIntervalMonths: int32(in.ExpirationIntervalMonths),
			Renewable:                in.Renewable,
			RenewalGraceDays:         int32(in.RenewalGraceDays),
			AreaGeom:                 areaArg(in.SpatialMode, in.AreaGeomJSON),
		})
		if e != nil {
			return e
		}
		id = newID
		if e := requireUsableGLCode(ctx, q, newID); e != nil {
			return e
		}
		if e := writeFields(ctx, q, tid, newID, in.Fields); e != nil {
			return e
		}
		if e := writeInventoryLinks(ctx, q, tid, newID, in.SpatialMode, in.InventoryNodeIDs); e != nil {
			return e
		}
		return recordPermitType(ctx, q, tid, newID, in.Name, "created", map[string]any{"slug": sl, "active": in.Active})
	})
	if pgerr.IsUniqueViolation(err) {
		return uuid.Nil, ErrDuplicateSlug
	}
	return id, err
}

// Update partially updates the core row (COALESCE) and, when provided, replaces the
// whole field set and the inventory links. The area is kept consistent with the resolved
// spatial mode. Inventory nodes are never changed here: only the links are replaced.
func (s *Service) Update(ctx context.Context, tid, id uuid.UUID, in UpdateInput) error {
	var price *int32
	if in.PriceCents != nil {
		v := int32(*in.PriceCents)
		price = &v
	}
	var pricingMode *string
	if in.PricingMode != nil {
		v := pricingModeOr(*in.PricingMode)
		pricingMode = &v
	}
	var minimumCharge *int32
	if in.MinimumChargeCents != nil {
		v := int32(*in.MinimumChargeCents)
		minimumCharge = &v
	}
	var waitlistFee *int32
	if in.WaitlistFeeCents != nil {
		v := int32(*in.WaitlistFeeCents)
		waitlistFee = &v
	}
	var capacity *int32
	if in.Capacity != nil {
		v := int32(*in.Capacity)
		capacity = &v
	}
	var expInterval *int32
	if in.ExpirationIntervalMonths != nil {
		v := int32(*in.ExpirationIntervalMonths)
		expInterval = &v
	}
	var graceDays *int32
	if in.RenewalGraceDays != nil {
		v := int32(*in.RenewalGraceDays)
		graceDays = &v
	}
	// Normalize + format-validate a supplied slug. The DB's (tenant_id, slug) unique
	// constraint is the only collision check — a row never conflicts with itself, so
	// re-saving an unchanged slug is fine (no hand-rolled exclude-self pre-check).
	var sl *string
	if in.Slug != nil {
		s := strings.ToLower(strings.TrimSpace(*in.Slug))
		if !slug.Valid(s) {
			return ErrInvalidSlug
		}
		sl = &s
	}
	var stdCond *string
	if in.StandardConditions != nil {
		sc := strings.TrimSpace(*in.StandardConditions)
		if utf8.RuneCountInString(sc) > MaxConditionsRunes {
			return ErrConditionsTooLong
		}
		stdCond = &sc
	}
	glID := pgtype.UUID{} // sqlc.narg(gl_code_id) — invalid = leave unchanged
	if in.GLCodeID != nil {
		glID = pgtype.UUID{Bytes: *in.GLCodeID, Valid: true}
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := func() error {
			if in.Fields != nil {
				allFields, e := q.ListPermitTypeFields(ctx)
				if e != nil {
					return e
				}
				var existingForType []gen.ListPermitTypeFieldsRow
				for _, f := range allFields {
					if f.PermitTypeID == id {
						existingForType = append(existingForType, f)
					}
				}
				if e := validateFieldNames(*in.Fields, existingForType); e != nil {
					return e
				}
			}
			if in.GLCodeID != nil {
				if _, e := q.GetGLCode(ctx, *in.GLCodeID); e != nil {
					if errors.Is(e, pgx.ErrNoRows) {
						return ErrGLCodeUnknown
					}
					return e
				}
			}
			// Was the type active before this write? It decides which refusal the admin reads.
			wasActive := false
			if before, e := q.GetPermitTypeGLState(ctx, id); e == nil {
				wasActive = before.Active
			} else if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			mode := ""
			if in.SpatialMode != nil {
				mode = *in.SpatialMode
			}
			n, e := q.UpdatePermitType(ctx, gen.UpdatePermitTypeParams{
				ID: id, Name: in.Name, Slug: sl, Description: in.Description, StandardConditions: stdCond, PriceCents: price, GlCodeID: glID,
				Active: in.Active, BillingPeriod: in.BillingPeriod, SpatialMode: in.SpatialMode,
				WaitlistFeeCents: waitlistFee, WaitlistMode: in.WaitlistMode, CapacityMode: in.CapacityMode,
				Capacity: capacity, WaitlistAutoOffer: in.WaitlistAutoOffer,
				ExpirationMode: in.ExpirationMode, ExpirationIntervalMonths: expInterval,
				Renewable: in.Renewable, RenewalGraceDays: graceDays,
				RequiresVessel: in.RequiresVessel, PricingMode: pricingMode,
				MinimumChargeCents: minimumCharge,
				AreaGeom:           areaArg(mode, in.AreaGeomJSON),
			})
			if e != nil {
				return e
			}
			if n == 0 {
				return ErrPermitTypeNotFound
			}
			// Check the RESULTING state: a partial update can activate a type whose stored GL
			// code is inactive. An unknown id has no row; the caller's read reports it.
			if e := requireUsableGLCode(ctx, q, id); errors.Is(e, ErrGLCodeNotUsable) && wasActive {
				return ErrActiveTypeNeedsGLCode
			} else if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			// When the mode is explicitly not 'area', drop any stored area geometry.
			if in.SpatialMode != nil && *in.SpatialMode != "area" {
				if e := q.ClearPermitTypeArea(ctx, id); e != nil {
					return e
				}
			}
			if in.Fields != nil {
				if e := q.DeletePermitTypeFields(ctx, id); e != nil {
					return e
				}
				if e := writeFields(ctx, q, tid, id, *in.Fields); e != nil {
					return e
				}
			}
			// Resolve the mode after the update, then keep the links in step with it.
			info, e := q.GetPermitTypeGrantInfo(ctx, id)
			if errors.Is(e, pgx.ErrNoRows) {
				return nil // unknown id: nothing to link (the caller's read reports it)
			}
			if e != nil {
				return e
			}
			if in.InventoryNodeIDs != nil {
				return writeInventoryLinks(ctx, q, tid, id, info.SpatialMode, *in.InventoryNodeIDs)
			}
			if info.SpatialMode != SpatialModeInventory {
				return q.DeletePermitTypeInventoryLinks(ctx, id)
			}
			// An inventory type with no new ids keeps its links, but it must have at least one.
			has, e := q.PermitTypeHasInventoryLinks(ctx, id)
			if e != nil {
				return e
			}
			if !has {
				return ErrInventoryRequired
			}
			return nil
		}(); e != nil {
			return e
		}
		name, e := q.FeedPermitTypeName(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil // unknown id: the caller's read reports it
		}
		if e != nil {
			return e
		}
		return recordPermitType(ctx, q, tid, id, name, "changed", map[string]any{"active": in.Active})
	})
	if pgerr.IsUniqueViolation(err) {
		return ErrDuplicateSlug
	}
	return err
}

// requireUsableGLCode refuses a type that is active after the write while its GL code
// is not usable (billing.GLCodeUsable). It runs in the write's transaction, so the
// refusal rolls the write back. An inactive type may keep any existing GL code.
func requireUsableGLCode(ctx context.Context, q *gen.Queries, id uuid.UUID) error {
	st, err := q.GetPermitTypeGLState(ctx, id)
	if err != nil {
		return err
	}
	if st.Active && !billing.GLCodeUsable(st.GlCode, st.GlActive) {
		return ErrGLCodeNotUsable
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, tid, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		// The built-in 'mooring' type is the seeded mooring permit — it must never be
		// deleted (the apply→grant flow depends on it). Reuse ErrTypeInUse (→ 409).
		info, err := q.GetPermitTypeGrantInfo(ctx, id)
		if err == nil && info.SpatialMode == "mooring" {
			return ErrTypeInUse
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// permits.permit_type_id and permit_applications.permit_type_id are RESTRICT FKs,
		// so a type with any permit or application can't be deleted — guard with a clear
		// error (→ 409) so the HM deactivates it instead of hitting a raw FK violation.
		np, err := q.CountPermitsForType(ctx, id)
		if err != nil {
			return err
		}
		na, err := q.CountApplicationsForType(ctx, id)
		if err != nil {
			return err
		}
		if np > 0 || na > 0 {
			return ErrTypeInUse
		}
		name, err := q.FeedPermitTypeName(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := q.DeletePermitType(ctx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		return recordPermitType(ctx, q, tid, uuid.Nil, name, "deleted", nil)
	})
}

// Restore restores an archived permit type, optionally updating its name and/or slug.
// Slug conflicts return *RestoreInputError on field "slug" (→ 400). If the stored GL code is
// archived or inactive, Active is cleared so the invariant holds until staff pick an active code.
func (s *Service) Restore(ctx context.Context, tid, id uuid.UUID, newName, newSlug *string) error {
	var cleanName, cleanSlug *string
	if newName != nil {
		n := strings.TrimSpace(*newName)
		if n == "" {
			return &RestoreInputError{Field: "name", Message: "Name is required."}
		}
		cleanName = &n
	}
	if newSlug != nil {
		sl := strings.ToLower(strings.TrimSpace(*newSlug))
		if !slug.Valid(sl) {
			return ErrInvalidSlug
		}
		cleanSlug = &sl
	}
	var effectiveSlug string
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		cur, e := q.GetPermitTypeForRestore(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPermitTypeNotFound
		}
		if e != nil {
			return e
		}
		if cleanSlug == nil && cleanName != nil {
			sl := slug.Slugify(*cleanName)
			cleanSlug = &sl
		}
		effectiveSlug = cur.Slug
		if cleanSlug != nil {
			effectiveSlug = *cleanSlug
		}
		var activePtr *bool
		if cur.Active && !billing.GLCodeUsable(cur.GlCode, cur.GlActive) {
			f := false
			activePtr = &f
		}
		res, e := q.RestorePermitType(ctx, gen.RestorePermitTypeParams{
			ID: id, Name: cleanName, Slug: cleanSlug, Active: activePtr,
		})
		if e != nil {
			return e
		}
		return recordPermitType(ctx, q, tid, res.ID, res.Name, "restored", map[string]any{"slug": res.Slug})
	})
	if pgerr.IsUniqueViolation(err) {
		return &RestoreInputError{
			Field:   "slug",
			Message: fmt.Sprintf("An active permit type already uses the link %q. Enter a new link to restore this one.", effectiveSlug),
		}
	}
	return err
}

// --- availability (computed, read-only) ---

// Capacity / waitlist mode constants (mirror permit_types.capacity_mode / waitlist_mode).
const (
	capacityUnlimited = "unlimited"
	capacityFixed     = "fixed"
	capacityInventory = "inventory"

	waitlistNone     = "none"
	waitlistAlways   = "always"
	waitlistWhenFull = "when_full"
)

// capacitySnapshot is the computed state of a permit type's capacity. "Sold" = active permits
// only (matches the Submit-path permitTypeFull semantics in internal/applications). Total is
// the effective denominator (nil = unbounded for unlimited). Available is max(0, total-sold)
// (nil for unlimited). Full is sold >= total.
type capacitySnapshot struct {
	Sold      int
	Total     *int
	Available *int
	Full      bool
}

// computeCapacity runs the small count queries (under the caller's tenant tx, RLS-scoped) and
// derives the snapshot for a permit type. unlimited → never full, unbounded available; fixed →
// active permits vs capacity; inventory → taken units vs total units. N small count queries per
// type is acceptable for catalog sizes (one pass over the active types in the list path).
func computeCapacity(ctx context.Context, q *gen.Queries, typeID uuid.UUID, capacityMode string, capacity int) (capacitySnapshot, error) {
	switch capacityMode {
	case capacityFixed:
		sold, e := q.CountActivePermitsForType(ctx, typeID)
		if e != nil {
			return capacitySnapshot{}, e
		}
		total := capacity
		avail := max(total-int(sold), 0)
		return capacitySnapshot{Sold: int(sold), Total: &total, Available: &avail, Full: int(sold) >= total}, nil
	case capacityInventory:
		// The places set the quantity. Sold = the active permits on them. A place with no limit
		// makes the type unbounded, like capacityUnlimited.
		c, e := q.InventoryCapacityForType(ctx, typeID)
		if e != nil {
			return capacitySnapshot{}, e
		}
		if c.Unlimited {
			return capacitySnapshot{Sold: int(c.Held), Total: nil, Available: nil, Full: false}, nil
		}
		t, avail := int(c.Total), int(c.Open)
		return capacitySnapshot{Sold: int(c.Held), Total: &t, Available: &avail, Full: avail == 0}, nil
	default: // unlimited (and any unknown) → never full, unbounded available, informational sold
		sold, e := q.CountActivePermitsForType(ctx, typeID)
		if e != nil {
			return capacitySnapshot{}, e
		}
		return capacitySnapshot{Sold: int(sold), Total: nil, Available: nil, Full: false}, nil
	}
}

// availabilityState maps the waitlist policy + fullness to the boater-facing action:
//
//	always    → waitlist (everyone joins the list, regardless of fullness — matches Submit)
//	when_full → full ? waitlist : open
//	none      → full ? closed : open
//
// soldOut/available come from the capacity snapshot independent of policy.
func availabilityState(waitlistMode string, full bool) string {
	switch waitlistMode {
	case waitlistAlways:
		return "waitlist"
	case waitlistWhenFull:
		if full {
			return "waitlist"
		}
		return "open"
	default: // waitlistNone (and any unknown)
		if full {
			return "closed"
		}
		return "open"
	}
}

// --- helpers ---

// defaultStr returns def when v is empty, so a zero-value create input still satisfies
// the NOT NULL + CHECK constraints on the catalog enum columns.
func defaultStr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// areaArg returns the GeoJSON to store only when the mode is 'area'; otherwise nil so
// the query leaves/clears the column.
func areaArg(mode string, area *string) *string {
	if mode == "area" {
		return area
	}
	return nil
}

func writeFields(ctx context.Context, q *gen.Queries, tid, ptID uuid.UUID, fields []FieldInput) error {
	for i, f := range fields {
		if err := q.InsertPermitTypeField(ctx, gen.InsertPermitTypeFieldParams{
			TenantID: tid, PermitTypeID: ptID, Label: f.Label, FieldType: f.Type,
			Requirement: requirementOr(f.Requirement), Options: encodeOptions(f.Options),
			Config: encodeConfig(f.Config), HmAssigned: f.HMAssigned, Position: int32(i),
		}); err != nil {
			return err
		}
	}
	return nil
}

// validateFieldNames rejects newly added or renamed custom fields whose label collects
// prohibited sensitive data, while allowing unchanged pre-existing sensitive fields already
// stored on the permit type.
func validateFieldNames(in []FieldInput, existing []gen.ListPermitTypeFieldsRow) error {
	allowed := sensitiveAllowedLabels(existing)
	for i, f := range in {
		label := strings.TrimSpace(f.Label)
		err := fields.ValidateCustomFieldName(label, "")
		if err == nil {
			continue
		}
		norm := strings.ToLower(label)
		if allowed[norm] > 0 {
			allowed[norm]--
			continue
		}
		return &fields.InputError{Index: i, Field: "label", Message: err.Error(), Err: ErrInvalidField}
	}
	return nil
}

func sensitiveAllowedLabels(existing []gen.ListPermitTypeFieldsRow) map[string]int {
	allowed := map[string]int{}
	for _, ex := range existing {
		label := strings.TrimSpace(ex.Label)
		if fields.ValidateCustomFieldName(label, "") != nil {
			allowed[strings.ToLower(label)]++
		}
	}
	return allowed
}

// writeInventoryLinks replaces the type's links to inventory nodes. An inventory type needs
// at least one node, and every node must exist in this municipality (RLS-scoped). Any other
// mode keeps no links. Only the links change: the nodes themselves are never touched, so a
// permit on a unit stays linked to it when the type is saved again.
func writeInventoryLinks(ctx context.Context, q *gen.Queries, tid, ptID uuid.UUID, mode string, ids []uuid.UUID) error {
	if mode != SpatialModeInventory {
		return q.DeletePermitTypeInventoryLinks(ctx, ptID)
	}
	// Remove duplicate ids once, up front.
	seen := map[uuid.UUID]bool{}
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return ErrInventoryRequired
	}
	for _, id := range unique {
		// A link may point at any node: active or not, a group or a unit.
		ok, err := q.NodeExists(ctx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInventoryNodeUnknown
		}
	}
	if err := q.DeletePermitTypeInventoryLinks(ctx, ptID); err != nil {
		return err
	}
	for _, id := range unique {
		if err := q.InsertPermitTypeInventoryLink(ctx, gen.InsertPermitTypeInventoryLinkParams{
			TenantID: tid, PermitTypeID: ptID, NodeID: id,
		}); err != nil {
			return err
		}
	}
	return nil
}

// asString narrows the interface{} that sqlc infers for COALESCE(...::text, ”).
func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func encodeOptions(opts []string) []byte {
	if opts == nil {
		opts = []string{}
	}
	b, _ := json.Marshal(opts)
	return b
}

func decodeOptions(b []byte) []string {
	out := []string{}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// requirementOr normalizes a field requirement, defaulting an empty/unknown value to optional.
func requirementOr(req string) string {
	if fields.ValidRequirement(req) {
		return req
	}
	return fields.RequirementOptional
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

// recordPermitType writes setup.permit_type with the request's actor (the live feed). id is
// uuid.Nil for a deleted type (the link then opens the list).
func recordPermitType(ctx context.Context, q *gen.Queries, tid, id uuid.UUID, name, verb string, detail map[string]any) error {
	link := "/admin/permit-types"
	if id != uuid.Nil {
		if sl, e := q.FeedPermitTypeSlug(ctx, id); e == nil && sl != "" {
			link += "/" + sl
		}
	}
	d := map[string]any{"action": verb, "name": name}
	maps.Copy(d, detail)
	return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.permit_type", Link: link, Detail: d},
		func(actor string) string { return actor + " " + verb + " the permit type " + name })
}
