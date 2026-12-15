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
	return CreatePerson200JSONResponse(CreatePersonResult{
		ExistingAccount: res.ExistingAccount,
		Person: AdminUser{
			Id: res.ID, Email: res.Email, Phone: strPtrIfSet(res.Phone), Role: res.Role, Status: res.Status,
			DisplayName: &name, EmailVerified: res.EmailVerified,
		},
	}), nil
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
	return SetPersonContact200JSONResponse(AdminUser{
		Id: row.ID, Email: row.Email, Phone: strPtrIfSet(row.Phone), Role: row.Role, Status: row.Status,
		DisplayName: row.DisplayName, EmailVerified: row.EmailVerifiedAt.Valid, PhotoUpdatedAt: tsPtr(row.PhotoUpdatedAt),
		ContactLockedReason: strPtrIfSet(locked),
	}), nil
}
