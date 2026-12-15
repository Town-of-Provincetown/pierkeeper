package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ---- service <-> API mapping ----

// glCodeNotUsableMsg is the refusal for an active type without a real, active GL code.
const glCodeNotUsableMsg = "Choose a GL code before making this permit type active."

func permitTypeToAPI(p permits.PermitType) PermitType {
	desc := p.Description
	stdCond := p.StandardConditions
	out := PermitType{
		Id: p.ID, Name: p.Name, Slug: p.Slug, Description: &desc, StandardConditions: &stdCond, PriceCents: p.PriceCents, GlCode: p.GLCode, GlCodeId: p.GLCodeID,
		Active: p.Active, BillingPeriod: PermitTypeBillingPeriod(p.BillingPeriod),
		SpatialMode:              PermitTypeSpatialMode(p.SpatialMode),
		WaitlistFeeCents:         &p.WaitlistFeeCents,
		WaitlistMode:             PermitTypeWaitlistMode(p.WaitlistMode),
		CapacityMode:             PermitTypeCapacityMode(p.CapacityMode),
		Capacity:                 p.Capacity,
		WaitlistAutoOffer:        p.WaitlistAutoOffer,
		ExpirationMode:           PermitTypeExpirationMode(p.ExpirationMode),
		ExpirationIntervalMonths: p.ExpirationIntervalMonths,
		Renewable:                p.Renewable,
		RenewalGraceDays:         p.RenewalGraceDays,
		RequiresVessel:           &p.RequiresVessel,
		PricingMode:              (*PermitTypePricingMode)(&p.PricingMode),
		MinimumChargeCents:       &p.MinimumChargeCents,
		Sold:                     p.Sold,
		CapacityTotal:            p.CapacityTotal,
		WaitlistCount:            p.WaitlistCount,
		Fields:                   make([]PermitField, 0, len(p.Fields)),
		InventoryNodeIds:         append([]openapi_types.UUID{}, p.InventoryNodeIDs...),
		RemovedAt:                p.RemovedAt,
	}
	if p.AreaGeomJSON != "" {
		m := geomToMap(p.AreaGeomJSON)
		out.AreaGeom = &m
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, permitFieldToAPI(f))
	}
	return out
}

// permitFieldToAPI maps a service permit Field to the generated PermitField (shared by the admin +
// apply reads).
func permitFieldToAPI(f permits.Field) PermitField {
	id, req, opts, cfg, hm := f.ID, PermitFieldRequirement(f.Requirement), f.Options, f.Config, f.HMAssigned
	return PermitField{
		Id: &id, Label: f.Label, Type: PermitFieldType(f.Type),
		Requirement: &req, Options: &opts, Config: &cfg, HmAssigned: &hm,
	}
}

// buildPermitInput validates a PermitTypeInput and converts it to a service CreateInput.
// ok=false means the input is invalid (handler returns 400).
// inputError is a refusal the caller can act on: a message safe to show the user and,
// where identifiable, the form field that caused it. Returning a bare false meant every
// rejection surfaced as "Something went wrong", which told nobody anything.
type inputError struct {
	Message string
	Field   string
}

// fieldPtr omits an empty field rather than sending "" — the UI treats a present field
// as "highlight this input", and "" would point at nothing.
func fieldPtr(f string) *string {
	if f == "" {
		return nil
	}
	return &f
}

func buildPermitInput(b PermitTypeInput) (permits.CreateInput, *inputError) {
	if b.Name == "" || b.GlCodeId == uuid.Nil || b.PriceCents < 0 {
		return permits.CreateInput{}, &inputError{Message: "Name, GL code and a price of 0 or more are required.", Field: "name"}
	}
	waitlistFee := 0
	if b.WaitlistFeeCents != nil {
		if *b.WaitlistFeeCents < 0 {
			return permits.CreateInput{}, &inputError{Message: "Waitlist fee must be 0 or more.", Field: "waitlistFeeDollars"}
		}
		waitlistFee = *b.WaitlistFeeCents
	}
	if !b.BillingPeriod.Valid() || !b.SpatialMode.Valid() {
		return permits.CreateInput{}, &inputError{Message: "Choose a valid billing frequency and spatial mode.", Field: "billingPeriod"}
	}

	// Resolve the capacity/waitlist policy (server defaults), validate the enums, then
	// enforce the cross-field rules.
	waitlistMode := "none"
	if b.WaitlistMode != nil {
		if !b.WaitlistMode.Valid() {
			return permits.CreateInput{}, &inputError{Message: "Choose a valid waitlist mode.", Field: "waitlistMode"}
		}
		waitlistMode = string(*b.WaitlistMode)
	}
	capacityMode := "unlimited"
	if b.CapacityMode != nil {
		if !b.CapacityMode.Valid() {
			return permits.CreateInput{}, &inputError{Message: "Choose a valid capacity mode.", Field: "capacityMode"}
		}
		capacityMode = string(*b.CapacityMode)
	}
	capacity := 0
	if b.Capacity != nil {
		if *b.Capacity < 0 {
			return permits.CreateInput{}, &inputError{Message: "Capacity must be 0 or more.", Field: "capacity"}
		}
		capacity = *b.Capacity
	}
	autoOffer := b.WaitlistAutoOffer != nil && *b.WaitlistAutoOffer

	// A permit that sells places takes its quantity from them: each place says how many
	// permits it holds. The type's own quantity is not used, so two quantities never disagree.
	if string(b.SpatialMode) == permits.SpatialModeInventory {
		capacityMode, capacity = "inventory", 0
	}
	// Cross-field rules: when_full needs a real capacity; inventory needs the inventory mode; fixed
	// needs a positive capacity.
	if waitlistMode == "when_full" && capacityMode != "fixed" && capacityMode != "inventory" {
		return permits.CreateInput{}, &inputError{Message: "“Only when full” needs a capacity — choose a fixed number or per-spot inventory.", Field: "capacityMode"}
	}
	if capacityMode == "inventory" && string(b.SpatialMode) != permits.SpatialModeInventory {
		return permits.CreateInput{}, &inputError{Message: "Per-spot inventory only works when the permit sells places from inventory.", Field: "capacityMode"}
	}
	if capacityMode == "fixed" && capacity < 1 {
		return permits.CreateInput{}, &inputError{Message: "A fixed capacity must be at least 1.", Field: "capacity"}
	}

	// Vessel requirement + pricing mode. requires_vessel is independent of spatial_mode:
	// kayak rack, dry storage and dinghy dock all name a boat without being placed on the
	// harbor map. per_foot prices off the vessel's LOA, so it is only coherent when a
	// vessel is actually collected — reject the pairing rather than silently charging
	// every applicant the minimum.
	requiresVessel := b.RequiresVessel != nil && *b.RequiresVessel
	if string(b.SpatialMode) == "mooring" {
		requiresVessel = true // a mooring application has always required vessel details
	}
	pricingMode := billing.PricingModeFlat
	if b.PricingMode != nil {
		if !b.PricingMode.Valid() {
			return permits.CreateInput{}, &inputError{Message: "Choose a valid pricing mode.", Field: "pricingMode"}
		}
		pricingMode = string(*b.PricingMode)
	}
	if pricingMode == billing.PricingModePerFoot && !requiresVessel {
		return permits.CreateInput{}, &inputError{Message: "Per-foot pricing needs a boat to measure — turn on “Requires a vessel” first.", Field: "pricingMode"}
	}
	minimumCharge := 0
	if b.MinimumChargeCents != nil {
		if *b.MinimumChargeCents < 0 {
			return permits.CreateInput{}, &inputError{Message: "Minimum charge must be 0 or more.", Field: "minimumChargeDollars"}
		}
		minimumCharge = *b.MinimumChargeCents
	}

	// Expiration & renewal policy (slice 2a). Default 'billing_period' = unchanged behavior.
	expirationMode := "billing_period"
	if b.ExpirationMode != nil {
		if !b.ExpirationMode.Valid() {
			return permits.CreateInput{}, &inputError{Message: "Choose a valid expiration mode.", Field: "expirationMode"}
		}
		expirationMode = string(*b.ExpirationMode)
	}
	expirationIntervalMonths := 0
	if b.ExpirationIntervalMonths != nil {
		if *b.ExpirationIntervalMonths < 0 {
			return permits.CreateInput{}, &inputError{Message: "Expiration interval must be 0 or more.", Field: "expirationInterval"}
		}
		expirationIntervalMonths = *b.ExpirationIntervalMonths
	}
	// interval mode requires a positive interval (>= 1 month).
	if expirationMode == "interval" && expirationIntervalMonths < 1 {
		return permits.CreateInput{}, &inputError{Message: "An “every N” expiration needs an interval of at least 1 month.", Field: "expirationInterval"}
	}
	renewable := b.Renewable != nil && *b.Renewable
	renewalGraceDays := 0
	if b.RenewalGraceDays != nil {
		if *b.RenewalGraceDays < 0 {
			return permits.CreateInput{}, &inputError{Message: "Renewal grace period must be 0 or more days.", Field: "renewalGraceDays"}
		}
		renewalGraceDays = *b.RenewalGraceDays
	}

	fields := []permits.FieldInput{}
	if b.Fields != nil {
		for _, f := range *b.Fields {
			if f.Label == "" || !f.Type.Valid() {
				return permits.CreateInput{}, &inputError{Message: "Every custom field needs a label and a valid type.", Field: "fields"}
			}
			opts := []string{}
			if f.Options != nil {
				opts = *f.Options
			}
			if f.Type == PermitFieldTypeSelect && len(opts) == 0 {
				return permits.CreateInput{}, &inputError{Message: "A dropdown field needs at least one choice.", Field: "fields"}
			}
			req := ""
			if f.Requirement != nil {
				req = string(*f.Requirement)
			}
			hm := f.HmAssigned != nil && *f.HmAssigned
			cfg := map[string]any{}
			if f.Config != nil {
				cfg = *f.Config
			}
			fields = append(fields, permits.FieldInput{Label: f.Label, Type: string(f.Type), Requirement: req, Options: opts, Config: cfg, HMAssigned: hm})
		}
	}

	var nodeIDs []uuid.UUID
	if b.InventoryNodeIds != nil {
		nodeIDs = append([]uuid.UUID{}, *b.InventoryNodeIds...)
	}
	var area *string
	switch string(b.SpatialMode) {
	case "area":
		if b.AreaGeom == nil {
			return permits.CreateInput{}, &inputError{Message: "Area mode needs a designated area drawn on the map.", Field: "areaGeom"}
		}
		area = marshalGeomPtr(b.AreaGeom)
	}

	active := b.Active == nil || *b.Active
	// Slug is optional; the service validates its format and derives one from the name when
	// omitted. Empty string passes through as "derive from name".
	slug := ""
	if b.Slug != nil {
		slug = *b.Slug
	}
	stdCond := strings.TrimSpace(strOrEmpty(b.StandardConditions))
	if utf8.RuneCountInString(stdCond) > permits.MaxConditionsRunes {
		return permits.CreateInput{}, &inputError{Message: "Standard conditions must be 5000 characters or fewer.", Field: "standardConditions"}
	}
	return permits.CreateInput{
		Name: b.Name, Slug: slug, Description: strOrEmpty(b.Description), StandardConditions: stdCond, GLCodeID: b.GlCodeId, PriceCents: b.PriceCents,
		WaitlistFeeCents: waitlistFee,
		Active:           active, BillingPeriod: string(b.BillingPeriod), SpatialMode: string(b.SpatialMode),
		WaitlistMode: waitlistMode, CapacityMode: capacityMode, Capacity: capacity, WaitlistAutoOffer: autoOffer,
		ExpirationMode: expirationMode, ExpirationIntervalMonths: expirationIntervalMonths,
		Renewable: renewable, RenewalGraceDays: renewalGraceDays,
		RequiresVessel: requiresVessel, PricingMode: pricingMode, MinimumChargeCents: minimumCharge,
		AreaGeomJSON: area, Fields: fields, InventoryNodeIDs: nodeIDs,
	}, nil
}

func (s *Server) permitByID(ctx context.Context, tid, id uuid.UUID) (PermitType, error) {
	pts, err := s.permits.List(ctx, tid)
	if err != nil {
		return PermitType{}, err
	}
	for _, p := range pts {
		if p.ID == id {
			return permitTypeToAPI(p), nil
		}
	}
	return PermitType{}, fmt.Errorf("permit type %s not found", id)
}

// ---- handlers ----

// ListApplyPermitTypes is the public boater Apply read: active permit types with their
// fields and, for inventory types, the tree they sell. Tenant-scoped (404 in platform context),
// auth optional.
func (s *Server) ListApplyPermitTypes(ctx context.Context, _ ListApplyPermitTypesRequestObject) (ListApplyPermitTypesResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListApplyPermitTypes404Response{}, nil
	}
	ps, err := s.permits.ListApplyPermitTypes(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ApplyPermitType, 0, len(ps))
	for _, p := range ps {
		out = append(out, applyPermitTypeToAPI(p))
	}
	return ListApplyPermitTypes200JSONResponse(out), nil
}

// GetApplyPermitTypeBySlug is the public Apply read for one active permit type by slug.
// Tenant-scoped (404 in platform context), auth optional. Unknown/inactive slug → 404.
func (s *Server) GetApplyPermitTypeBySlug(ctx context.Context, req GetApplyPermitTypeBySlugRequestObject) (GetApplyPermitTypeBySlugResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetApplyPermitTypeBySlug404Response{}, nil
	}
	p, err := s.permits.GetApplyPermitTypeBySlug(ctx, t.ID, req.Slug)
	if errors.Is(err, permits.ErrPermitTypeNotFound) {
		return GetApplyPermitTypeBySlug404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetApplyPermitTypeBySlug200JSONResponse(applyPermitTypeToAPI(p)), nil
}

func applyPermitTypeToAPI(p permits.ApplyPermitType) ApplyPermitType {
	desc := p.Description
	stdCond := p.StandardConditions
	out := ApplyPermitType{
		Id: p.ID, Name: p.Name, Slug: p.Slug, Description: &desc, StandardConditions: &stdCond, PriceCents: p.PriceCents,
		BillingPeriod: p.BillingPeriod, SpatialMode: p.SpatialMode,
		WaitlistMode: ApplyPermitTypeWaitlistMode(p.WaitlistMode),
		CapacityMode: ApplyPermitTypeCapacityMode(p.CapacityMode),
		Available:    p.Available,
		SoldOut:      p.SoldOut,
		State:        ApplyPermitTypeState(p.State),
		// Without these the Apply form can't know to collect a boat, and a per-foot type
		// can't show what it will cost.
		RequiresVessel:     &p.RequiresVessel,
		PricingMode:        (*ApplyPermitTypePricingMode)(&p.PricingMode),
		MinimumChargeCents: &p.MinimumChargeCents,
		Fields:             make([]PermitField, 0, len(p.Fields)),
	}
	for _, f := range p.Fields {
		out.Fields = append(out.Fields, permitFieldToAPI(f))
	}
	if p.Inventory != nil {
		out.Inventory = &AvailableInventoryTree{
			TraitDefs: traitDefsToAPI(p.Inventory.TraitDefs),
			Nodes:     inventoryNodesToAPI(p.Inventory.Nodes),
		}
	}
	return out
}

func (s *Server) ListPermitTypes(ctx context.Context, req ListPermitTypesRequestObject) (ListPermitTypesResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var (
		ps  []permits.PermitType
		err error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		ps, err = s.permits.ListArchived(ctx, tid)
	} else {
		ps, err = s.permits.List(ctx, tid)
	}
	if err != nil {
		return nil, err
	}
	out := make([]PermitType, 0, len(ps))
	for _, p := range ps {
		out = append(out, permitTypeToAPI(p))
	}
	return ListPermitTypes200JSONResponse(out), nil
}

// GetPermitTypeBySlug resolves a slug to its id, then reuses permitByID to return the full
// aggregate (matching the list/create shape). Unknown slug → 404. Admin-only.
func (s *Server) GetPermitTypeBySlug(ctx context.Context, req GetPermitTypeBySlugRequestObject) (GetPermitTypeBySlugResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	id, err := s.permits.GetPermitTypeBySlug(ctx, tid, req.Slug)
	if errors.Is(err, permits.ErrPermitTypeNotFound) {
		return GetPermitTypeBySlug404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	pt, err := s.permitByID(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	return GetPermitTypeBySlug200JSONResponse(pt), nil
}

func (s *Server) CreatePermitType(ctx context.Context, req CreatePermitTypeRequestObject) (CreatePermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return CreatePermitType403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	in, bad := buildPermitInput(*req.Body)
	if bad != nil {
		return CreatePermitType400JSONResponse{Message: bad.Message, Field: fieldPtr(bad.Field)}, nil
	}
	// The built-in 'mooring' type is seeded exactly once per tenant; the builder may edit
	// it (Update) but must never mint another mooring type.
	if in.SpatialMode == "mooring" {
		return CreatePermitType400JSONResponse{
			Message: "Moorings are built in — this municipality already has its Mooring permit type. Edit that one instead.",
			Field:   fieldPtr("spatialMode"),
		}, nil
	}
	id, err := s.permits.Create(ctx, tid, in)
	var fe *fields.InputError
	switch {
	case errors.As(err, &fe):
		return CreatePermitType400JSONResponse{
			Message: fe.Message,
			Field:   fieldPtr(fe.FieldPath()),
		}, nil
	case errors.Is(err, permits.ErrInvalidSlug):
		return CreatePermitType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, permits.ErrConditionsTooLong):
		return CreatePermitType400JSONResponse{
			Message: "Standard conditions must be 5000 characters or fewer.",
			Field:   fieldPtr("standardConditions"),
		}, nil
	case errors.Is(err, permits.ErrGLCodeNotUsable):
		return CreatePermitType400JSONResponse{
			Message: glCodeNotUsableMsg,
			Field:   fieldPtr("glCodeId"),
		}, nil
	case errors.Is(err, permits.ErrGLCodeUnknown):
		return CreatePermitType400JSONResponse{
			Message: "That GL code isn't in this municipality's registry.",
			Field:   fieldPtr("glCode"),
		}, nil
	case errors.Is(err, permits.ErrInventoryRequired):
		return CreatePermitType400JSONResponse{
			Message: "Choose at least one place from inventory that this permit sells.",
			Field:   fieldPtr("inventoryNodeIds"),
		}, nil
	case errors.Is(err, permits.ErrInventoryNodeUnknown):
		return CreatePermitType400JSONResponse{
			Message: "One of the chosen places is not in this municipality's inventory.",
			Field:   fieldPtr("inventoryNodeIds"),
		}, nil
	case errors.Is(err, permits.ErrDuplicateSlug):
		return CreatePermitType409Response{}, nil
	case err != nil:
		return nil, err
	}
	pt, err := s.permitByID(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	return CreatePermitType200JSONResponse(pt), nil
}

func (s *Server) UpdatePermitType(ctx context.Context, req UpdatePermitTypeRequestObject) (UpdatePermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return UpdatePermitType403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	in, bad := buildPermitInput(*req.Body)
	if bad != nil {
		return UpdatePermitType400JSONResponse{Message: bad.Message, Field: fieldPtr(bad.Field)}, nil
	}
	// The builder always sends the full permit type, so update every field + replace
	// the field set (core columns still go through COALESCE in the query).
	name, desc, gl, price := in.Name, in.Description, in.GLCodeID, in.PriceCents
	active, bp, sm := in.Active, in.BillingPeriod, in.SpatialMode
	waitlistFee := in.WaitlistFeeCents
	wlMode, capMode, capacity, autoOffer := in.WaitlistMode, in.CapacityMode, in.Capacity, in.WaitlistAutoOffer
	expMode, expInterval, renewable, graceDays := in.ExpirationMode, in.ExpirationIntervalMonths, in.Renewable, in.RenewalGraceDays
	// Vessel requirement + per-foot pricing. These were once omitted here while Create
	// passed them, so the builder's "How it's priced" and "Minimum charge" were parsed,
	// validated, and then silently dropped: the COALESCE in UpdatePermitType left the
	// columns untouched and the type stayed flat. The built-in mooring type is only ever
	// edited, never created, so a mooring permit could never be priced per foot at all.
	requiresVessel, pricingMode, minimumCharge := in.RequiresVessel, in.PricingMode, in.MinimumChargeCents
	fieldsSlice := in.Fields
	// Inventory links: replaced when the body names them, else left unchanged.
	var nodeIDs *[]uuid.UUID
	if req.Body.InventoryNodeIds != nil {
		ids := in.InventoryNodeIDs
		nodeIDs = &ids
	}
	// Carry the slug through only when the client sent one — omitting it leaves the slug
	// unchanged (a rename without a slug keeps the existing slug).
	var slug *string
	if req.Body.Slug != nil {
		slug = req.Body.Slug
	}
	// A missing "active" leaves the stored value unchanged (buildPermitInput defaults it to
	// true for a create only). Reading it as true once turned an inactive type on silently.
	var activePtr *bool
	if req.Body.Active != nil {
		activePtr = &active
	}
	var stdCondPtr *string
	if req.Body.StandardConditions != nil {
		sc := in.StandardConditions
		stdCondPtr = &sc
	}
	err := s.permits.Update(ctx, tid, req.Id, permits.UpdateInput{
		Name: &name, Slug: slug, Description: &desc, StandardConditions: stdCondPtr, GLCodeID: &gl, PriceCents: &price, WaitlistFeeCents: &waitlistFee,
		Active: activePtr, BillingPeriod: &bp, SpatialMode: &sm, AreaGeomJSON: in.AreaGeomJSON,
		WaitlistMode: &wlMode, CapacityMode: &capMode, Capacity: &capacity, WaitlistAutoOffer: &autoOffer,
		ExpirationMode: &expMode, ExpirationIntervalMonths: &expInterval, Renewable: &renewable, RenewalGraceDays: &graceDays,
		RequiresVessel: &requiresVessel, PricingMode: &pricingMode, MinimumChargeCents: &minimumCharge,
		Fields: &fieldsSlice, InventoryNodeIDs: nodeIDs,
	})
	var fe *fields.InputError
	switch {
	case errors.As(err, &fe):
		return UpdatePermitType400JSONResponse{
			Message: fe.Message,
			Field:   fieldPtr(fe.FieldPath()),
		}, nil
	case errors.Is(err, permits.ErrInvalidSlug):
		return UpdatePermitType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, permits.ErrConditionsTooLong):
		return UpdatePermitType400JSONResponse{
			Message: "Standard conditions must be 5000 characters or fewer.",
			Field:   fieldPtr("standardConditions"),
		}, nil
	case errors.Is(err, permits.ErrActiveTypeNeedsGLCode):
		return UpdatePermitType400JSONResponse{
			Message: "This active permit type needs a real GL code. Choose one, or turn Active off.",
			Field:   fieldPtr("glCodeId"),
		}, nil
	case errors.Is(err, permits.ErrGLCodeNotUsable):
		return UpdatePermitType400JSONResponse{
			Message: glCodeNotUsableMsg,
			Field:   fieldPtr("glCodeId"),
		}, nil
	case errors.Is(err, permits.ErrGLCodeUnknown):
		return UpdatePermitType400JSONResponse{
			Message: "That GL code isn't in this municipality's registry.",
			Field:   fieldPtr("glCode"),
		}, nil
	case errors.Is(err, permits.ErrInventoryRequired):
		return UpdatePermitType400JSONResponse{
			Message: "Choose at least one place from inventory that this permit sells.",
			Field:   fieldPtr("inventoryNodeIds"),
		}, nil
	case errors.Is(err, permits.ErrInventoryNodeUnknown):
		return UpdatePermitType400JSONResponse{
			Message: "One of the chosen places is not in this municipality's inventory.",
			Field:   fieldPtr("inventoryNodeIds"),
		}, nil
	case errors.Is(err, permits.ErrPermitTypeNotFound):
		return UpdatePermitType404Response{}, nil
	case errors.Is(err, permits.ErrDuplicateSlug):
		return UpdatePermitType409Response{}, nil
	case err != nil:
		return nil, err
	}
	pt, err := s.permitByID(ctx, tid, req.Id)
	if err != nil {
		return nil, err
	}
	return UpdatePermitType200JSONResponse(pt), nil
}

func (s *Server) DeletePermitType(ctx context.Context, req DeletePermitTypeRequestObject) (DeletePermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if err := s.permits.Delete(ctx, tid, req.Id); err != nil {
		if errors.Is(err, permits.ErrTypeInUse) {
			return DeletePermitType409Response{}, nil
		}
		return nil, err
	}
	return DeletePermitType204Response{}, nil
}

// RestorePermitType restores an archived permit type (admin), optionally renaming/reslugging on conflict.
func (s *Server) RestorePermitType(ctx context.Context, req RestorePermitTypeRequestObject) (RestorePermitTypeResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsPermits() {
		return RestorePermitType403JSONResponse{Message: "Permits are not enabled for this Authority.", Field: fieldPtr("permits")}, nil
	}
	var newName, newSlug *string
	if req.Body != nil {
		newName = req.Body.Name
		newSlug = req.Body.Slug
	}
	err := s.permits.Restore(ctx, tid, req.Id, newName, newSlug)
	var rie *permits.RestoreInputError
	switch {
	case errors.As(err, &rie):
		return RestorePermitType400JSONResponse{Message: rie.Message, Field: fieldPtr(rie.Field)}, nil
	case errors.Is(err, permits.ErrInvalidSlug):
		return RestorePermitType400JSONResponse{
			Message: "That link/slug isn't valid — use lowercase letters, numbers and hyphens.",
			Field:   fieldPtr("slug"),
		}, nil
	case errors.Is(err, permits.ErrPermitTypeNotFound):
		return RestorePermitType404JSONResponse{Message: "This archived permit type does not exist. Reload the page."}, nil
	case err != nil:
		return nil, err
	}
	pt, err := s.permitByID(ctx, tid, req.Id)
	if err != nil {
		return nil, err
	}
	return RestorePermitType200JSONResponse(pt), nil
}
