package api

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// SuperUsersSignInStrong makes a password sign-in of a super user strong in the API tests, as
// if the super user passed an authenticator app. Tests about other features use it; the tests
// of the super user rule call RealSignInStrength to turn it off. This file is compiled only
// for tests.
func SuperUsersSignInStrong(s *Server) {
	s.testSignInStrength = func(ctx context.Context, identityID uuid.UUID) auth.Strength {
		ident, err := s.store.Queries().GetIdentityByID(ctx, identityID)
		if err == nil && ident.IsPlatformAdmin {
			return auth.StrengthStrong
		}
		return auth.StrengthNone
	}
}

// RealSignInStrength turns off SuperUsersSignInStrong: a password sign-in is never strong.
func RealSignInStrength(s *Server) { s.testSignInStrength = nil }

// DeactivateDuringPasswordSignIn makes the account of each password sign-in inactive. The
// tests of inactive accounts use it.
func DeactivateDuringPasswordSignIn(s *Server) {
	s.testSignInStrength = func(ctx context.Context, identityID uuid.UUID) auth.Strength {
		if _, err := s.store.Pool().Exec(ctx, `UPDATE identities SET status = 'deactivated' WHERE id = $1`, identityID); err != nil {
			panic(err)
		}
		return auth.StrengthNone
	}
}
