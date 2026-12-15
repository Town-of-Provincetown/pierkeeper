package api

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// ---- service <-> API mapping ----

func vesselRolesToAPI(roles []vessels.VesselRole) *[]VesselRoleEntry {
	out := make([]VesselRoleEntry, 0, len(roles))
	for _, r := range roles {
		entry := VesselRoleEntry{
			Role:        VesselRole(r.Role),
			IdentityId:  r.IdentityID,
			DisplayName: r.DisplayName,
			Email:       r.Email,
			Verified:    r.Verified,
		}
		if r.UserID != nil {
			uid := *r.UserID
			entry.UserId = &uid
		}
		out = append(out, entry)
	}
	return &out
}

func vesselToAPI(v vessels.Vessel) Vessel {
	out := Vessel{
		Id:           v.ID,
		VesselTypeId: v.VesselTypeID,
		TypeName:     v.TypeName,
		Name:         v.Name,
		LengthFt:     float32(v.LengthFt),
		Commercial:   v.Commercial,
		FieldValues:  v.FieldValues,
		Roles:        vesselRolesToAPI(v.Roles),
	}
	if out.FieldValues == nil {
		out.FieldValues = map[string]any{}
	}
	if v.InsurancePolicyID != nil {
		id := *v.InsurancePolicyID
		out.InsurancePolicyId = &id
	}
	out.HeroPhotoId = v.HeroPhotoID
	out.RemovedAt = v.RemovedAt
	return out
}

func vesselTypeToAPI(t vessels.VesselType) VesselType {
	out := VesselType{
		Id:                t.ID,
		Name:              t.Name,
		Slug:              t.Slug,
		InsuranceShow:     VesselTypeInsuranceShow(t.InsuranceShow),
		InsuranceRequired: VesselTypeInsuranceRequired(t.InsuranceRequired),
		Fields:            make([]VesselTypeField, 0, len(t.Fields)),
	}
	for _, f := range t.Fields {
		opts := f.Options
		rco := f.RequiredCommercialOnly
		cfg := f.Config
		out.Fields = append(out.Fields, VesselTypeField{
			Key:                    f.Key,
			Label:                  f.Label,
			Type:                   VesselTypeFieldType(f.Type),
			Show:                   VesselTypeFieldShow(f.Show),
			Requirement:            VesselTypeFieldRequirement(f.Requirement),
			RequiredCommercialOnly: &rco,
			Options:                &opts,
			Config:                 &cfg,
		})
	}
	return out
}

func policyToAPI(p vessels.Policy) InsurancePolicy {
	provider, number := p.Provider, p.PolicyNumber
	vessel, hull := p.VesselName, p.HullID
	an, ap, ae := p.AgentName, p.AgentPhone, p.AgentEmail
	return InsurancePolicy{
		Id:                  p.ID,
		InsuredName:         p.InsuredName,
		Provider:            &provider,
		PolicyNumber:        &number,
		EffectiveDate:       p.EffectiveDate,
		ExpiryDate:          p.ExpiryDate,
		DocumentId:          p.DocumentID,
		LiabilityLimitCents: p.LiabilityLimitCents,
		VesselName:          &vessel,
		HullId:              &hull,
		AgentName:           &an,
		AgentPhone:          &ap,
		AgentEmail:          &ae,
		RemovedAt:           p.RemovedAt,
	}
}

// buildVesselWrite maps the generated VesselInput onto the service write DTO.
func buildVesselWrite(b VesselInput) vessels.VesselWrite {
	w := vessels.VesselWrite{
		VesselTypeID: b.VesselTypeId,
		LengthFt:     float64(b.LengthFt),
		Commercial:   b.Commercial,
		FieldValues:  map[string]any{},
	}
	if b.Name != nil {
		w.Name = *b.Name
	}
	if b.InsurancePolicyId != nil {
		id := *b.InsurancePolicyId
		w.InsurancePolicyID = &id
	}
	if b.FieldValues != nil {
		w.FieldValues = *b.FieldValues
	}
	return w
}

func policyFromInput(b InsurancePolicyInput) vessels.Policy {
	p := vessels.Policy{InsuredName: b.InsuredName, EffectiveDate: b.EffectiveDate, ExpiryDate: b.ExpiryDate,
		DocumentID: b.DocumentId, LiabilityLimitCents: b.LiabilityLimitCents}
	str := func(dst *string, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	str(&p.Provider, b.Provider)
	str(&p.PolicyNumber, b.PolicyNumber)
	str(&p.VesselName, b.VesselName)
	str(&p.HullID, b.HullId)
	str(&p.AgentName, b.AgentName)
	str(&p.AgentPhone, b.AgentPhone)
	str(&p.AgentEmail, b.AgentEmail)
	return p
}

// policyFieldRefusal names the first bad value of a policy body that needs no database, or ""
// when all are fine. Lengths count characters, as the contract's maxLength does.
func policyFieldRefusal(b InsurancePolicyInput) (message, field string) {
	if strings.TrimSpace(b.InsuredName) == "" {
		return "Insured name is required.", "insuredName"
	}
	if b.LiabilityLimitCents != nil && *b.LiabilityLimitCents < 0 {
		return "The liability limit cannot be negative.", "liabilityLimitCents"
	}
	for _, f := range []struct {
		v    *string
		name string
	}{{b.Provider, "provider"}, {b.PolicyNumber, "policyNumber"}, {b.VesselName, "vesselName"}, {b.HullId, "hullId"}, {b.AgentName, "agentName"}, {b.AgentPhone, "agentPhone"}, {b.AgentEmail, "agentEmail"}} {
		if f.v != nil && utf8.RuneCountInString(strings.TrimSpace(*f.v)) > 200 {
			return "This value is too long (200 characters at most).", f.name
		}
	}
	return "", ""
}

// policyInputRefusal runs the pure checks, then checks that the certificate is a document the
// caller owns (convention #6: the client never decides). A database error is returned as err,
// never as a refusal.
func (s *Server) policyInputRefusal(ctx context.Context, identityID uuid.UUID, b InsurancePolicyInput) (message, field string, err error) {
	if msg, f := policyFieldRefusal(b); msg != "" {
		return msg, f, nil
	}
	if b.DocumentId != nil {
		meta, err := s.documents.Meta(ctx, *b.DocumentId)
		if errors.Is(err, documents.ErrNotFound) || (err == nil && (meta.IdentityID != identityID || meta.RemovedAt != nil)) {
			return "That certificate is not one of your documents.", "documentId", nil
		}
		if err != nil {
			return "", "", err
		}
	}
	return "", "", nil
}

// isVesselBadRequest reports whether a service sentinel is a client error (400).
func isVesselBadRequest(err error) bool {
	return errors.Is(err, vessels.ErrBadRequest) ||
		errors.Is(err, vessels.ErrInsuranceRequired) ||
		errors.Is(err, vessels.ErrInvalidInsurance)
}

// echoVessel re-reads the holder's vessels and returns the one with id as an API Vessel
// (the same shape the list returns).
func (s *Server) echoVessel(ctx context.Context, identityID, id uuid.UUID) (Vessel, error) {
	vs, err := s.vessels.ListMine(ctx, identityID)
	if err != nil {
		return Vessel{}, err
	}
	for _, v := range vs {
		if v.ID == id {
			return vesselToAPI(v), nil
		}
	}
	return Vessel{}, errors.New("vessel not found after write")
}

// ---- vessel type read (tenant required, auth optional) ----

func (s *Server) ListVesselTypes(ctx context.Context, _ ListVesselTypesRequestObject) (ListVesselTypesResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListVesselTypes404Response{}, nil
	}
	ts, err := s.vessels.ListTypes(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	out := make([]VesselType, 0, len(ts))
	for _, vt := range ts {
		out = append(out, vesselTypeToAPI(vt))
	}
	return ListVesselTypes200JSONResponse(out), nil
}

// ---- vessel CRUD (holder-scoped self-service) ----

func (s *Server) ListMyVessels(ctx context.Context, _ ListMyVesselsRequestObject) (ListMyVesselsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListMyVessels401Response{}, nil
	}
	vs, err := s.vessels.ListMine(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	out := make([]Vessel, 0, len(vs))
	for _, v := range vs {
		out = append(out, vesselToAPI(v))
	}
	return ListMyVessels200JSONResponse(out), nil
}

func (s *Server) CreateVessel(ctx context.Context, req CreateVesselRequestObject) (CreateVesselResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return CreateVessel401Response{}, nil
	}
	if req.Body == nil {
		return CreateVessel400Response{}, nil
	}
	newID, err := s.vessels.Create(ctx, id.IdentityID, id.TenantID, buildVesselWrite(*req.Body))
	switch {
	case errors.Is(err, vessels.ErrVesselTypeUnknown):
		return CreateVessel400Response{}, nil // unknown type on create is a bad request body
	case isVesselBadRequest(err):
		return CreateVessel400Response{}, nil
	case err != nil:
		return nil, err
	}
	v, err := s.echoVessel(ctx, id.IdentityID, newID)
	if err != nil {
		return nil, err
	}
	s.recordPersonal(ctx, "vessel.added", &newID, v.Name, "added the vessel "+v.Name,
		map[string]any{"type": v.TypeName, "lengthFt": v.LengthFt})
	return CreateVessel200JSONResponse(v), nil
}

func (s *Server) GetVessel(ctx context.Context, req GetVesselRequestObject) (GetVesselResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetVessel401Response{}, nil
	}
	v, err := s.vessels.Get(ctx, id.IdentityID, req.Id)
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, vessels.ErrRemoved):
		return GetVessel404Response{}, nil
	case errors.Is(err, vessels.ErrNotOwner):
		return GetVessel403Response{}, nil
	case err != nil:
		return nil, err
	}
	return GetVessel200JSONResponse(vesselToAPI(v)), nil
}

func (s *Server) UpdateVessel(ctx context.Context, req UpdateVesselRequestObject) (UpdateVesselResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return UpdateVessel401Response{}, nil
	}
	if req.Body == nil {
		return UpdateVessel400Response{}, nil
	}
	// Resolve ownership first so a cross-user edit returns a precise 404/403 rather than the
	// service's silent WHERE id AND user_id no-op.
	if _, err := s.vessels.Get(ctx, id.IdentityID, req.Id); err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, vessels.ErrRemoved):
			return UpdateVessel404Response{}, nil
		case errors.Is(err, vessels.ErrNotOwner):
			return UpdateVessel403Response{}, nil
		default:
			return nil, err
		}
	}
	err := s.vessels.Update(ctx, id.IdentityID, req.Id, buildVesselWrite(*req.Body))
	switch {
	case errors.Is(err, vessels.ErrVesselTypeUnknown):
		return UpdateVessel400Response{}, nil
	case isVesselBadRequest(err):
		return UpdateVessel400Response{}, nil
	case err != nil:
		return nil, err
	}
	v, err := s.echoVessel(ctx, id.IdentityID, req.Id)
	if err != nil {
		return nil, err
	}
	vid := req.Id
	s.recordPersonal(ctx, "vessel.updated", &vid, v.Name, "updated the vessel "+v.Name,
		map[string]any{"type": v.TypeName, "lengthFt": v.LengthFt})
	return UpdateVessel200JSONResponse(v), nil
}

func (s *Server) DeleteVessel(ctx context.Context, req DeleteVesselRequestObject) (DeleteVesselResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return DeleteVessel401Response{}, nil
	}
	// Resolve ownership first (precise 404/403 instead of a silent no-op delete).
	old, err := s.vessels.Get(ctx, id.IdentityID, req.Id)
	if err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows), errors.Is(err, vessels.ErrRemoved):
			return DeleteVessel404Response{}, nil
		case errors.Is(err, vessels.ErrNotOwner):
			return DeleteVessel403Response{}, nil
		default:
			return nil, err
		}
	}
	if err := s.vessels.Delete(ctx, id.IdentityID, req.Id); err != nil {
		if errors.Is(err, vessels.ErrRemoved) {
			return DeleteVessel404Response{}, nil
		}
		return nil, err
	}
	vid := req.Id
	s.recordPersonal(ctx, "vessel.removed", &vid, old.Name, "removed the vessel "+old.Name, nil)
	return DeleteVessel204Response{}, nil
}

// ---- insurance policy CRUD (holder-scoped self-service) ----

func (s *Server) ListMyInsurance(ctx context.Context, req ListMyInsuranceRequestObject) (ListMyInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListMyInsurance401Response{}, nil
	}
	var (
		ps  []vessels.Policy
		err error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		ps, err = s.vessels.ListArchivedPolicies(ctx, id.IdentityID)
	} else {
		ps, err = s.vessels.ListPolicies(ctx, id.IdentityID)
	}
	if err != nil {
		return nil, err
	}
	out := make([]InsurancePolicy, 0, len(ps))
	for _, p := range ps {
		out = append(out, policyToAPI(p))
	}
	return ListMyInsurance200JSONResponse(out), nil
}

func (s *Server) CreateInsurance(ctx context.Context, req CreateInsuranceRequestObject) (CreateInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return CreateInsurance401Response{}, nil
	}
	if req.Body == nil {
		return CreateInsurance400JSONResponse(ErrorResponse{Message: "A policy is required."}), nil
	}
	msg, field, err := s.policyInputRefusal(ctx, id.IdentityID, *req.Body)
	if err != nil {
		return nil, err
	}
	if msg != "" {
		return CreateInsurance400JSONResponse(ErrorResponse{Message: msg, Field: &field}), nil
	}
	newID, err := s.vessels.CreatePolicy(ctx, id.IdentityID, policyFromInput(*req.Body))
	if err != nil {
		return nil, err
	}
	ps, err := s.vessels.ListPolicies(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.ID == newID {
			out := policyToAPI(p)
			s.recordPersonal(ctx, "insurance.added", nil, "", "added an insurance policy for "+out.InsuredName,
				map[string]any{"policyId": newID, "provider": out.Provider, "documentId": out.DocumentId})
			return CreateInsurance200JSONResponse(out), nil
		}
	}
	return nil, errors.New("created insurance policy not found")
}

func (s *Server) UpdateInsurance(ctx context.Context, req UpdateInsuranceRequestObject) (UpdateInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return UpdateInsurance401Response{}, nil
	}
	if req.Body == nil {
		return UpdateInsurance400JSONResponse(ErrorResponse{Message: "A policy is required."}), nil
	}
	msg, field, err := s.policyInputRefusal(ctx, id.IdentityID, *req.Body)
	if err != nil {
		return nil, err
	}
	if msg != "" {
		return UpdateInsurance400JSONResponse(ErrorResponse{Message: msg, Field: &field}), nil
	}
	err = s.vessels.UpdatePolicy(ctx, id.IdentityID, req.Id, policyFromInput(*req.Body))
	switch {
	case errors.Is(err, vessels.ErrNotOwner):
		return UpdateInsurance403Response{}, nil
	case errors.Is(err, vessels.ErrPolicyNotFound):
		return UpdateInsurance404Response{}, nil
	case err != nil:
		return nil, err
	}
	ps, err := s.vessels.ListPolicies(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.ID == req.Id {
			out := policyToAPI(p)
			s.recordPersonal(ctx, "insurance.updated", nil, "", "updated the insurance policy for "+out.InsuredName,
				map[string]any{"policyId": req.Id, "expiryDate": out.ExpiryDate, "documentId": out.DocumentId})
			return UpdateInsurance200JSONResponse(out), nil
		}
	}
	return UpdateInsurance404Response{}, nil
}

func (s *Server) DeleteInsurance(ctx context.Context, req DeleteInsuranceRequestObject) (DeleteInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return DeleteInsurance401Response{}, nil
	}
	err := s.vessels.DeletePolicy(ctx, id.IdentityID, req.Id)
	switch {
	case errors.Is(err, vessels.ErrNotOwner):
		return DeleteInsurance403Response{}, nil
	case errors.Is(err, vessels.ErrPolicyNotFound):
		return DeleteInsurance404Response{}, nil
	case err != nil:
		return nil, err
	}
	s.recordPersonal(ctx, "insurance.removed", nil, "", "removed an insurance policy", map[string]any{"policyId": req.Id})
	return DeleteInsurance204Response{}, nil
}

func (s *Server) RestoreInsurance(ctx context.Context, req RestoreInsuranceRequestObject) (RestoreInsuranceResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return RestoreInsurance401Response{}, nil
	}
	p, err := s.vessels.RestorePolicy(ctx, id.IdentityID, req.Id)
	switch {
	case errors.Is(err, vessels.ErrNotOwner):
		return RestoreInsurance403Response{}, nil
	case errors.Is(err, vessels.ErrPolicyNotFound):
		return RestoreInsurance404Response{}, nil
	case err != nil:
		return nil, err
	}
	out := policyToAPI(p)
	s.recordPersonal(ctx, "insurance.restored", nil, "", "restored the insurance policy for "+out.InsuredName,
		map[string]any{"policyId": req.Id})
	return RestoreInsurance200JSONResponse(out), nil
}

// ListAdminVessels lists every vessel in the tenant with owner info (tenant admin only).
func (s *Server) ListAdminVessels(ctx context.Context, _ ListAdminVesselsRequestObject) (ListAdminVesselsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListAdminVessels401Response{}, nil
	}
	if !id.IsAdminHere() {
		return ListAdminVessels403Response{}, nil
	}
	vs, err := s.vessels.ListForTenant(ctx, id.TenantID)
	if err != nil {
		return nil, err
	}
	out := make([]AdminVessel, 0, len(vs))
	for _, v := range vs {
		out = append(out, adminVesselToAPI(v))
	}
	return ListAdminVessels200JSONResponse(out), nil
}

func adminVesselToAPI(v vessels.TenantVessel) AdminVessel {
	out := AdminVessel{
		Id: v.ID, UserId: v.IdentityID, OwnerEmail: v.OwnerEmail, OwnerName: v.OwnerName,
		VesselTypeId: v.VesselTypeID, TypeName: v.TypeName, Name: v.Name,
		LengthFt: float32(v.LengthFt), Commercial: v.Commercial, FieldValues: v.FieldValues,
	}
	if out.FieldValues == nil {
		out.FieldValues = map[string]any{}
	}
	if v.InsurancePolicyID != nil {
		idv := *v.InsurancePolicyID
		out.InsurancePolicyId = &idv
	}
	out.OwnerMemberId = v.OwnerMemberID
	out.HeroPhotoId = v.HeroPhotoID
	out.RemovedAt = v.RemovedAt
	out.Roles = vesselRolesToAPI(v.Roles)
	return out
}
