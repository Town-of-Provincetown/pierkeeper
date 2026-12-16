package api

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
)

// CreatePerson adds an individual (default) or an organization to the town (admin). The
// route sits behind auth.RequireAdmin: an anonymous caller gets 401 and anyone who is not an
// admin of this town gets 403. The town comes from the URL path (convention 4).
func (s *Server) CreatePerson(ctx context.Context, req CreatePersonRequestObject) (CreatePersonResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okID := auth.IdentityFrom(ctx)
	if !ok || !okID {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return CreatePerson400JSONResponse(ErrorResponse{Message: "Send the details of the person."}), nil
	}
	b := req.Body
	kind := "individual"
	if b.Kind != nil && strings.TrimSpace(string(*b.Kind)) != "" {
		kind = strings.TrimSpace(string(*b.Kind))
	}
	switch kind {
	case "individual":
		return s.createIndividual(ctx, id, tid, b)
	case "organization":
		return s.createOrganization(ctx, id, tid, b)
	default:
		return CreatePerson400JSONResponse(ErrorResponse{
			Message: "Choose individual or organization.",
			Field:   fieldPtr("kind"),
		}), nil
	}
}

func (s *Server) createIndividual(ctx context.Context, id *auth.Identity, tid uuid.UUID, b *CreatePersonRequest) (CreatePersonResponseObject, error) {
	in := auth.PersonInput{
		DisplayName:         deref(b.DisplayName),
		Email:               deref(b.Email),
		Phone:               deref(b.Phone),
		AllowDuplicatePhone: b.AllowDuplicatePhone != nil && *b.AllowDuplicatePhone,
		SendSetPasswordLink: b.SendSetPasswordLink != nil && *b.SendSetPasswordLink,
	}
	var setAccount func(context.Context, *gen.Queries, uuid.UUID) error
	if b.AccountAllowed != nil && *b.AccountAllowed {
		actor, limit := salesActor(ctx), b.AccountLimitCents
		setAccount = func(ctx context.Context, q *gen.Queries, member uuid.UUID) error {
			return sales.SetAccountTx(ctx, q, tid, member, actor, true, limit)
		}
	}
	res, err := s.auth.CreatePerson(ctx, id, tid, baseFrom(ctx), in, setAccount)
	if pe, ok := errors.AsType[*auth.PersonError](err); ok {
		if pe.Status == 409 {
			body := CreatePersonConflict{Message: pe.Message, Field: fieldPtr(pe.Field)}
			if pe.ExistingID != uuid.Nil {
				eid := pe.ExistingID
				body.ExistingPersonId = &eid
			}
			return CreatePerson409JSONResponse(body), nil
		}
		return CreatePerson400JSONResponse(ErrorResponse{Message: pe.Message, Field: fieldPtr(pe.Field)}), nil
	}
	if _, body, ok := salesRefusal(err); ok {
		return CreatePerson400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	name := res.DisplayName
	person := AdminUser{
		Id: res.ID, Email: res.Email, Phone: strPtrIfSet(res.Phone), Role: res.Role, Status: res.Status,
		DisplayName: &name, EmailVerified: res.EmailVerified,
	}
	applyInviteState(&person, res.Invite)
	return CreatePerson200JSONResponse(CreatePersonResult{
		RecordKind:      CreatePersonResultRecordKindIndividual,
		ExistingAccount: res.ExistingAccount,
		Person:          &person,
	}), nil
}

func (s *Server) createOrganization(ctx context.Context, id *auth.Identity, tid uuid.UUID, b *CreatePersonRequest) (CreatePersonResponseObject, error) {
	in := auth.OrganizationInput{
		LegalName:           deref(b.LegalName),
		LocalDisplayName:    deref(b.LocalDisplayName),
		State:               deref(b.State),
		RegistrationNumber:  deref(b.RegistrationNumber),
		Phone:               deref(b.Phone),
		Email:               deref(b.Email),
		ContactEmail:        deref(b.ContactEmail),
		AccountAllowed:      b.AccountAllowed != nil && *b.AccountAllowed,
		AccountLimitCents:   b.AccountLimitCents,
		SendSetPasswordLink: b.SendSetPasswordLink != nil && *b.SendSetPasswordLink,
		AllowDuplicateName:  b.AllowDuplicateName != nil && *b.AllowDuplicateName,
	}
	if b.OrganizationId != nil {
		oid := uuid.UUID(*b.OrganizationId)
		in.OrganizationID = &oid
	}
	if b.EntityKind != nil {
		in.EntityKind = string(*b.EntityKind)
	}
	if b.MailingAddress != nil {
		in.MailingAddress = &auth.OrganizationAddress{
			Street:  deref(b.MailingAddress.Street),
			Street2: deref(b.MailingAddress.Street2),
			City:    deref(b.MailingAddress.City),
			State:   deref(b.MailingAddress.State),
			Zip:     deref(b.MailingAddress.Zip),
		}
	}

	res, err := s.auth.CreateOrganization(ctx, id, tid, in)
	if oe, ok := errors.AsType[*auth.OrganizationError](err); ok {
		switch oe.Status {
		case 404:
			return CreatePerson404JSONResponse(ErrorResponse{Message: oe.Message, Field: fieldPtr(oe.Field)}), nil
		case 409:
			body := CreatePersonConflict{Message: oe.Message, Field: fieldPtr(oe.Field)}
			if oe.ExistingID != uuid.Nil {
				eid := openapi_types.UUID(oe.ExistingID)
				body.ExistingId = &eid
			}
			if len(oe.Candidates) > 0 {
				cands := toAPILookupItems(oe.Candidates)
				body.Candidates = &cands
			}
			return CreatePerson409JSONResponse(body), nil
		default:
			return CreatePerson400JSONResponse(ErrorResponse{Message: oe.Message, Field: fieldPtr(oe.Field)}), nil
		}
	}
	if err != nil {
		return nil, err
	}

	existingOrg := res.ExistingOrganization
	org := OrganizationRecordSummary{
		Id:                 openapi_types.UUID(res.ID),
		OrganizationId:     openapi_types.UUID(res.OrganizationID),
		LegalName:          res.LegalName,
		LocalDisplayName:   res.LocalDisplayName,
		EntityKind:         OrganizationEntityKind(res.EntityKind),
		State:              res.State,
		RegistrationNumber: res.RegistrationNumber,
		Status:             OrganizationRecordSummaryStatus(res.Status),
		AccountAllowed:     res.AccountAllowed,
		AccountLimitCents:  res.AccountLimitCents,
	}
	return CreatePerson200JSONResponse(CreatePersonResult{
		RecordKind:           CreatePersonResultRecordKindOrganization,
		ExistingAccount:      false,
		ExistingOrganization: &existingOrg,
		Organization:         &org,
	}), nil
}

// LookupGlobalOrganizations searches active global organizations across towns behind
// auth.RequireAdmin. It returns only the 7 fields permitted by ADR #158 d2 (opt_b).
func (s *Server) LookupGlobalOrganizations(ctx context.Context, req LookupGlobalOrganizationsRequestObject) (LookupGlobalOrganizationsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	items, err := s.auth.LookupGlobalOrganizations(ctx, tid, auth.OrganizationLookupInput{
		Query:              deref(req.Params.Q),
		State:              deref(req.Params.State),
		RegistrationNumber: deref(req.Params.RegistrationNumber),
		Limit:              req.Params.Limit,
	})
	if oe, ok := errors.AsType[*auth.OrganizationError](err); ok {
		return LookupGlobalOrganizations400JSONResponse(ErrorResponse{
			Message: oe.Message,
			Field:   fieldPtr(oe.Field),
		}), nil
	}
	if err != nil {
		return nil, err
	}
	return LookupGlobalOrganizations200JSONResponse(OrganizationLookupResponse{
		Items: toAPILookupItems(items),
	}), nil
}

func toAPILookupItems(rows []auth.OrganizationLookupItem) []OrganizationLookupItem {
	out := make([]OrganizationLookupItem, 0, len(rows))
	for _, r := range rows {
		item := OrganizationLookupItem{
			Id:                 openapi_types.UUID(r.ID),
			LegalName:          r.LegalName,
			State:              r.State,
			EntityKind:         OrganizationEntityKind(r.EntityKind),
			RegistrationNumber: r.RegistrationNumber,
			AlreadyInThisTown:  r.AlreadyInThisTown,
		}
		if r.AlreadyInThisTown && r.LocalRecordID != nil {
			recID := openapi_types.UUID(*r.LocalRecordID)
			item.LocalRecordId = &recID
		}
		out = append(out, item)
	}
	return out
}

// applyInviteState copies server-computed invitation eligibility onto an AdminUser response.
func applyInviteState(u *AdminUser, st auth.InviteState) {
	u.CanInvite = st.CanInvite
	if st.BlockedReason != "" {
		reason := InviteBlockedReason(st.BlockedReason)
		u.InviteBlockedReason = &reason
	}
	if st.CooldownUntil != nil {
		until := st.CooldownUntil.UTC()
		u.InviteCooldownUntil = &until
	}
}

// SetPersonContact adds an email to a person who has none, or changes the phone (admin). It
// answers with the person as the list shows them.
func (s *Server) SetPersonContact(ctx context.Context, req SetPersonContactRequestObject) (SetPersonContactResponseObject, error) {
	tid, ok := adminTenant(ctx)
	id, okID := auth.IdentityFrom(ctx)
	if !ok || !okID {
		return nil, errNoTenant
	}
	if req.Body == nil {
		return SetPersonContact400JSONResponse(ErrorResponse{Message: "Send an email address or a phone number.", Field: fieldPtr("email")}), nil
	}
	err := s.auth.SetPersonContact(ctx, id, tid, baseFrom(ctx), req.Id, auth.ContactInput{Email: req.Body.Email, Phone: req.Body.Phone})
	if errors.Is(err, auth.ErrMemberNotFound) {
		return SetPersonContact404Response{}, nil
	}
	if pe, ok := errors.AsType[*auth.PersonError](err); ok {
		body := ErrorResponse{Message: pe.Message, Field: fieldPtr(pe.Field)}
		if pe.Status == 409 {
			return SetPersonContact409JSONResponse(body), nil
		}
		return SetPersonContact400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	row, err := s.auth.GetAdminUser(ctx, tid, req.Id)
	if err != nil {
		return nil, err
	}
	locked, err := s.auth.ContactLockReason(ctx, tid, req.Id)
	if err != nil {
		return nil, err
	}
	out := AdminUser{
		Id: row.ID, Email: row.Email, Phone: strPtrIfSet(row.Phone), Role: row.Role, Status: row.Status,
		DisplayName: row.DisplayName, EmailVerified: row.EmailVerifiedAt.Valid, PhotoUpdatedAt: tsPtr(row.PhotoUpdatedAt),
		ContactLockedReason: strPtrIfSet(locked),
	}
	applyInviteState(&out, s.auth.EvaluateInviteState(
		row.Status, row.IdentityStatus, row.HasPassword, row.LoginLockedUntil, row.Email, row.LastInviteSentAt,
	))
	return SetPersonContact200JSONResponse(out), nil
}

// InviteAdminUser sends a password setup invitation to an eligible unclaimed person in the
// current town (admin). Eligibility and the 15-minute cooldown are rechecked server-side.
func (s *Server) InviteAdminUser(ctx context.Context, req InviteAdminUserRequestObject) (InviteAdminUserResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return InviteAdminUser401Response{}, nil
	}
	if !id.IsAdminHere() {
		return InviteAdminUser403Response{}, nil
	}
	tid, ok := adminTenant(ctx)
	if !ok {
		return InviteAdminUser404Response{}, nil
	}
	res, err := s.auth.InvitePerson(ctx, id, tid, baseFrom(ctx), req.Id)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return InviteAdminUser404Response{}, nil
	}
	if ce, ok := errors.AsType[*auth.InviteCooldownError](err); ok {
		return InviteAdminUser429JSONResponse(InviteCooldownResponse{
			Message:       ce.Error(),
			Field:         fieldPtr("invite"),
			CooldownUntil: ce.Until.UTC(),
		}), nil
	}
	if pe, ok := errors.AsType[*auth.PersonError](err); ok {
		body := ErrorResponse{Message: pe.Message, Field: fieldPtr(pe.Field)}
		if pe.Status == 409 {
			return InviteAdminUser409JSONResponse(body), nil
		}
		return InviteAdminUser400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return InviteAdminUser200JSONResponse(InvitePersonResult{
		Sent:          res.Sent,
		CooldownUntil: res.CooldownUntil.UTC(),
	}), nil
}
