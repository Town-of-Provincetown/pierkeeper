package api

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
)

// PreviewSignIn signs in as one of the three demo people of a pull request preview, with no
// password. The request names a role, never an account, so it cannot reach another person.
// On every other site the endpoint answers 404 (previewdb.OpenSignIn).
func (s *Server) PreviewSignIn(ctx context.Context, req PreviewSignInRequestObject) (PreviewSignInResponseObject, error) {
	if !s.PreviewSignInEnabled {
		return PreviewSignIn404Response{}, nil
	}
	var email string
	if req.Body != nil {
		switch req.Body.Role {
		case PreviewSignInRequestRoleCustomer:
			email = previewdb.CustomerEmail
		case PreviewSignInRequestRoleAdmin:
			email = previewdb.AdminEmail
		case PreviewSignInRequestRoleSuperuser:
			email = previewdb.SuperuserEmail
		}
	}
	if email == "" {
		return PreviewSignIn400JSONResponse{Message: "Choose customer, admin or superuser.", Field: fieldPtr("role")}, nil
	}
	person, err := s.store.Queries().GetIdentityByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errors.New("preview sign-in: the seed did not make " + email)
	}
	if err != nil {
		return nil, err
	}
	// Strong: the demo people have no second factor, and the Superuser needs a strong session.
	if err := s.startSession(ctx, person.ID, auth.StrengthStrong); err != nil {
		return nil, err
	}
	id := s.auth.Resolve(ctx, person.ID)
	if id == nil {
		return nil, errors.New("preview sign-in: could not resolve " + email)
	}
	s.recordSignIn(ctx, id, " on the preview sign-in page")
	return PreviewSignIn200JSONResponse(s.meFrom(ctx, id)), nil
}
