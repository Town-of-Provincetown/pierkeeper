package api

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
)

// CreatePerson adds a person to the town with a phone number, an email, or both (admin). The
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
	in := auth.PersonInput{
		DisplayName:         b.DisplayName,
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
				id := pe.ExistingID
				body.ExistingPersonId = &id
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
		ExistingAccount: res.ExistingAccount,
		Person:          person,
	}), nil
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
