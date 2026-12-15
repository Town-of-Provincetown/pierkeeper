package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// Passkeys (#633). Design: docs/superpowers/specs/2026-12-10-two-factor-design.md. The data of
// each ceremony stays in the server session for 5 minutes, is bound to the person, and works
// one time (auth.PutPasskeyCeremony, auth.TakePasskeyCeremony).

const (
	msgPasskeyExpired = "The passkey step expired or was already used. Start again."
	msgPasskeyFailed  = "The passkey did not pass the check. Try again, or use another passkey."
	msgPasskeyUnknown = "We do not know this passkey. Sign in with your email and password."
)

// passkeyBodyLimit caps the body of a route that takes a passkey answer. An answer is a few
// kilobytes; two of the routes are open to every visitor.
const passkeyBodyLimit = 64 << 10

func limitPasskeyBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, passkeyBodyLimit)
		next.ServeHTTP(w, r)
	})
}

// passkeyRefusal maps a passkey error to the answer for the person. ok is false for an error
// the person cannot act on: the caller returns it as a 500.
func passkeyRefusal(err error) (status int, body ErrorResponse, ok bool) {
	switch {
	case errors.Is(err, auth.ErrPasskeyFailed):
		return 400, ErrorResponse{Message: msgPasskeyFailed, Field: fieldPtr("passkey")}, true
	case errors.Is(err, auth.ErrPasskeyCloned):
		return 400, ErrorResponse{Message: "This passkey may be a copy. Remove it in My profile and add a new one.", Field: fieldPtr("passkey")}, true
	case errors.Is(err, auth.ErrPasskeyExists):
		return 400, ErrorResponse{Message: "This passkey is already saved.", Field: fieldPtr("passkey")}, true
	case errors.Is(err, auth.ErrPasskeyUnknown):
		return 401, ErrorResponse{Message: msgPasskeyUnknown, Field: fieldPtr("passkey")}, true
	case errors.Is(err, auth.ErrFactorMethod):
		return 400, ErrorResponse{Message: "You have no passkey. Choose another second factor.", Field: fieldPtr("method")}, true
	}
	var locked *auth.FactorLockedError
	if errors.As(err, &locked) {
		return 429, ErrorResponse{Message: "Too many failed checks. Try again in 15 minutes.", Field: fieldPtr("passkey")}, true
	}
	return twoFactorRefusal(err)
}

// credentialJSON is the passkey response of the browser as JSON bytes for the library.
func credentialJSON(credential map[string]any) []byte {
	raw, err := json.Marshal(credential)
	if err != nil {
		return nil
	}
	return raw
}

func expiredPasskey() ErrorResponse {
	return ErrorResponse{Message: msgPasskeyExpired, Field: fieldPtr("passkey")}
}

// beginPasskeyCheck starts a passkey check of a known person and keeps the ceremony data.
func (s *Server) beginPasskeyCheck(ctx context.Context, purpose auth.PasskeyPurpose, identityID uuid.UUID) (map[string]any, error) {
	opts, data, err := s.auth.BeginPasskeyLogin(ctx, &identityID)
	if err != nil {
		return nil, err
	}
	if err := auth.PutPasskeyCeremony(ctx, s.sessions, purpose, identityID, data, s.now()); err != nil {
		return nil, err
	}
	return opts, nil
}

// ---------- add a passkey (My profile) ----------

func (s *Server) BeginPasskeySetup(ctx context.Context, _ BeginPasskeySetupRequestObject) (BeginPasskeySetupResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return BeginPasskeySetup401Response{}, nil
	case 403:
		return BeginPasskeySetup403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	opts, data, err := s.auth.BeginPasskeyRegistration(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	if err := auth.PutPasskeyCeremony(ctx, s.sessions, auth.PasskeyRegister, id.IdentityID, data, s.now()); err != nil {
		return nil, err
	}
	return BeginPasskeySetup200JSONResponse{Options: opts}, nil
}

func (s *Server) AddPasskeyFactor(ctx context.Context, req AddPasskeyFactorRequestObject) (AddPasskeyFactorResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return AddPasskeyFactor401Response{}, nil
	case 403:
		return AddPasskeyFactor403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	data, ok := auth.TakePasskeyCeremony(ctx, s.sessions, auth.PasskeyRegister, id.IdentityID, s.now())
	if !ok {
		return AddPasskeyFactor400JSONResponse(expiredPasskey()), nil
	}
	label := ""
	if req.Body.Label != nil {
		label = *req.Body.Label
	}
	before, err := s.auth.TwoFactorState(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	added, err := s.auth.FinishPasskeyRegistration(ctx, id.IdentityID, requestTenantID(ctx), data, credentialJSON(req.Body.Credential), label)
	if err != nil {
		if _, body, ok := passkeyRefusal(err); ok {
			return AddPasskeyFactor400JSONResponse(body), nil
		}
		return nil, err
	}
	// The same rule as AddTotpFactor: a new passkey proves nothing about the account of a
	// person who already had a factor, so only a first factor counts as a strong check.
	if len(before.Factors) == 0 {
		auth.PutCheck(ctx, s.sessions, auth.StrengthStrong, s.now())
	}
	s.afterFactorChange(ctx, id.IdentityID)
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	resp := AddPasskeyFactor200JSONResponse{Status: out}
	if added.RecoveryCodes != nil {
		resp.RecoveryCodes = &added.RecoveryCodes
	}
	return resp, nil
}

// ---------- the second step of a sign-in ----------

func (s *Server) BeginTwoFactorPasskey(ctx context.Context, _ BeginTwoFactorPasskeyRequestObject) (BeginTwoFactorPasskeyResponseObject, error) {
	identityID, ok := auth.SignInPending(ctx, s.sessions, s.now())
	if !ok {
		return BeginTwoFactorPasskey401Response{}, nil
	}
	opts, err := s.beginPasskeyCheck(ctx, auth.PasskeySecondStep, identityID)
	if err != nil {
		if _, body, ok := passkeyRefusal(err); ok {
			return BeginTwoFactorPasskey400JSONResponse(body), nil
		}
		return nil, err
	}
	return BeginTwoFactorPasskey200JSONResponse{Options: opts}, nil
}

func (s *Server) TwoFactorPasskeySignIn(ctx context.Context, req TwoFactorPasskeySignInRequestObject) (TwoFactorPasskeySignInResponseObject, error) {
	identityID, ok := auth.SignInPending(ctx, s.sessions, s.now())
	if !ok {
		return TwoFactorPasskeySignIn401Response{}, nil
	}
	data, ok := auth.TakePasskeyCeremony(ctx, s.sessions, auth.PasskeySecondStep, identityID, s.now())
	if !ok {
		return TwoFactorPasskeySignIn400JSONResponse(expiredPasskey()), nil
	}
	if err := s.auth.FinishPasskeyLogin(ctx, identityID, data, credentialJSON(req.Body.Credential)); err != nil {
		if status, body, ok := passkeyRefusal(err); ok {
			if status == 429 {
				return TwoFactorPasskeySignIn429JSONResponse(body), nil
			}
			return TwoFactorPasskeySignIn400JSONResponse(body), nil
		}
		return nil, err
	}
	if err := s.startSession(ctx, identityID, auth.StrengthStrong); err != nil {
		return nil, err
	}
	id := s.auth.Resolve(ctx, identityID)
	if id == nil {
		if err := s.sessions.Destroy(ctx); err != nil {
			slog.ErrorContext(ctx, "passkey: end the session of an account that cannot sign in", "err", err)
		}
		return TwoFactorPasskeySignIn401Response{}, nil
	}
	s.recordSignIn(ctx, id, "")
	return TwoFactorPasskeySignIn200JSONResponse(s.meFrom(ctx, id)), nil
}

// ---------- a sign-in with only a passkey ----------

func (s *Server) BeginPasskeyLogin(ctx context.Context, _ BeginPasskeyLoginRequestObject) (BeginPasskeyLoginResponseObject, error) {
	opts, data, err := s.auth.BeginPasskeyLogin(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err := auth.PutPasskeyCeremony(ctx, s.sessions, auth.PasskeySignIn, uuid.Nil, data, s.now()); err != nil {
		return nil, err
	}
	return BeginPasskeyLogin200JSONResponse{Options: opts}, nil
}

func (s *Server) PasskeyLogin(ctx context.Context, req PasskeyLoginRequestObject) (PasskeyLoginResponseObject, error) {
	data, ok := auth.TakePasskeyCeremony(ctx, s.sessions, auth.PasskeySignIn, uuid.Nil, s.now())
	if !ok {
		return PasskeyLogin400JSONResponse(expiredPasskey()), nil
	}
	identityID, err := s.auth.FinishDiscoverablePasskeyLogin(ctx, data, credentialJSON(req.Body.Credential))
	if err != nil {
		if status, body, ok := passkeyRefusal(err); ok {
			switch status {
			case 401:
				return PasskeyLogin401JSONResponse(body), nil
			case 429:
				return PasskeyLogin429JSONResponse(body), nil
			}
			return PasskeyLogin400JSONResponse(body), nil
		}
		return nil, err
	}
	// A passkey requires user verification (face, fingerprint or device PIN), so it is two
	// factors by itself: the session is strong.
	if err := s.startSession(ctx, identityID, auth.StrengthStrong); err != nil {
		return nil, err
	}
	id := s.auth.Resolve(ctx, identityID)
	if id == nil {
		if err := s.sessions.Destroy(ctx); err != nil {
			slog.ErrorContext(ctx, "passkey: end the session of an account that cannot sign in", "err", err)
		}
		return PasskeyLogin401JSONResponse{Message: msgPasskeyUnknown, Field: fieldPtr("passkey")}, nil
	}
	s.recordSignIn(ctx, id, " with a passkey")
	return PasskeyLogin200JSONResponse(s.meFrom(ctx, id)), nil
}

// ---------- a recent check with a passkey ----------

func (s *Server) BeginPasskeyCheck(ctx context.Context, _ BeginPasskeyCheckRequestObject) (BeginPasskeyCheckResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || id.Impersonator != nil {
		return BeginPasskeyCheck401Response{}, nil
	}
	opts, err := s.beginPasskeyCheck(ctx, auth.PasskeyCheck, id.IdentityID)
	if err != nil {
		if _, body, ok := passkeyRefusal(err); ok {
			return BeginPasskeyCheck400JSONResponse(body), nil
		}
		return nil, err
	}
	return BeginPasskeyCheck200JSONResponse{Options: opts}, nil
}

func (s *Server) CheckTwoFactorPasskey(ctx context.Context, req CheckTwoFactorPasskeyRequestObject) (CheckTwoFactorPasskeyResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || id.Impersonator != nil {
		return CheckTwoFactorPasskey401Response{}, nil
	}
	data, ok := auth.TakePasskeyCeremony(ctx, s.sessions, auth.PasskeyCheck, id.IdentityID, s.now())
	if !ok {
		return CheckTwoFactorPasskey400JSONResponse(expiredPasskey()), nil
	}
	if err := s.auth.FinishPasskeyLogin(ctx, id.IdentityID, data, credentialJSON(req.Body.Credential)); err != nil {
		if status, body, ok := passkeyRefusal(err); ok {
			if status == 429 {
				return CheckTwoFactorPasskey429JSONResponse(body), nil
			}
			return CheckTwoFactorPasskey400JSONResponse(body), nil
		}
		return nil, err
	}
	auth.PutCheck(ctx, s.sessions, auth.StrengthStrong, s.now())
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return CheckTwoFactorPasskey200JSONResponse(out), nil
}
