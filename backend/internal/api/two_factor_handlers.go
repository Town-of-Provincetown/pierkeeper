package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// Two-factor sign-in (#632). Design: docs/superpowers/specs/2026-12-10-two-factor-design.md.

const msgRecentCheck = "Confirm it is you before you change two-factor sign-in."

// twoFactorRefusal maps a check error to the answer for the person. ok is false for an
// error the person cannot act on: the caller returns it as a 500.
func twoFactorRefusal(err error) (status int, body ErrorResponse, ok bool) {
	var locked *auth.FactorLockedError
	switch {
	case errors.As(err, &locked):
		return 429, ErrorResponse{Message: "Too many wrong codes. Try again in 15 minutes.", Field: fieldPtr("code")}, true
	case errors.Is(err, auth.ErrFactorCode):
		return 400, ErrorResponse{Message: "That code is not correct or has expired.", Field: fieldPtr("code")}, true
	case errors.Is(err, auth.ErrFactorMethod):
		return 400, ErrorResponse{Message: "You do not use that kind of second factor. Choose another.", Field: fieldPtr("method")}, true
	case errors.Is(err, auth.ErrEmailCodeTooSoon):
		return 429, ErrorResponse{Message: "We sent a code less than a minute ago. Wait, then ask again.", Field: fieldPtr("code")}, true
	case errors.Is(err, auth.ErrNoEmailAddress):
		return 400, ErrorResponse{Message: "Your account has no email address. Add one in your profile first.", Field: fieldPtr("method")}, true
	case errors.Is(err, auth.ErrInvalidCredentials):
		return 400, ErrorResponse{Message: "That password is not correct.", Field: fieldPtr("password")}, true
	case errors.Is(err, auth.ErrNoPassword):
		return 400, ErrorResponse{Message: "Your account has no password. Set one first.", Field: fieldPtr("password")}, true
	case errors.Is(err, auth.ErrFactorLabel):
		return 400, ErrorResponse{Message: "Use a name of 1 to 80 characters.", Field: fieldPtr("label")}, true
	case errors.Is(err, auth.ErrEmailFactorExists):
		return 400, ErrorResponse{Message: "You already use email codes.", Field: fieldPtr("method")}, true
	case errors.Is(err, auth.ErrNoStrongFactor):
		return 400, ErrorResponse{Message: "Add a passkey or an authenticator app first.", Field: fieldPtr("method")}, true
	}
	return 0, ErrorResponse{}, false
}

func strengthOut(st auth.Strength) Strength { return Strength(st.String()) }

// twoFactorStatus builds the state of the person and of this session.
func (s *Server) twoFactorStatus(ctx context.Context, identityID uuid.UUID) (TwoFactorStatus, auth.TwoFactorState, error) {
	st, err := s.auth.TwoFactorState(ctx, identityID)
	if err != nil {
		return TwoFactorStatus{}, st, err
	}
	factors := make([]Factor, 0, len(st.Factors))
	for _, f := range st.Factors {
		factors = append(factors, Factor{Id: f.ID, Kind: FactorKind(f.Kind), Label: f.Label, CreatedAt: f.CreatedAt, LastUsedAt: f.LastUsedAt})
	}
	need := st.Strongest()
	methods := []TwoFactorMethod{}
	for _, m := range st.Methods() {
		if methodStrength(m) >= need {
			methods = append(methods, TwoFactorMethod(m))
		}
	}
	required := auth.StrengthNone
	if id, ok := auth.IdentityFrom(ctx); ok {
		if required, err = s.twoFactorNeed(ctx, id); err != nil {
			return TwoFactorStatus{}, st, err
		}
	}
	return TwoFactorStatus{
		Factors:           factors,
		RecoveryCodesLeft: st.RecoveryCodesLeft,
		SessionStrength:   strengthOut(auth.SessionStrength(ctx, s.sessions)),
		RequiredStrength:  strengthOut(required),
		RecentCheck:       auth.RecentCheck(ctx, s.sessions, need, s.now()),
		CheckMethods:      methods,
	}, st, nil
}

func methodStrength(m string) auth.Strength {
	if m == auth.MethodEmail {
		return auth.StrengthWeak
	}
	return auth.StrengthStrong
}

func methodsOut(st auth.TwoFactorState) []TwoFactorMethod {
	out := []TwoFactorMethod{}
	for _, m := range st.Methods() {
		out = append(out, TwoFactorMethod(m))
	}
	return out
}

// changeGate is the shared gate of every factor change: a signed-in person, not an
// impersonation, and a recent check at the strength of the strongest factor.
func (s *Server) changeGate(ctx context.Context) (*auth.Identity, *ErrorResponse, int) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return nil, nil, 401
	}
	if id.Impersonator != nil {
		return nil, &ErrorResponse{Message: "Stop signing in as this person before you change their two-factor sign-in."}, 403
	}
	st, err := s.auth.TwoFactorState(ctx, id.IdentityID)
	if err != nil {
		slog.ErrorContext(ctx, "two-factor: load state", "err", err)
		return nil, &ErrorResponse{Message: "We could not load your two-factor sign-in. Try again."}, 500
	}
	if !auth.RecentCheck(ctx, s.sessions, st.Strongest(), s.now()) {
		return nil, &ErrorResponse{Message: msgRecentCheck, Field: fieldPtr("recentCheck")}, 403
	}
	return id, nil, 0
}

// afterFactorChange signs out the other sessions of the person. A failure is logged: the
// change is already saved.
func (s *Server) afterFactorChange(ctx context.Context, identityID uuid.UUID) {
	if err := auth.InvalidateOtherSessions(ctx, s.sessions, identityID.String(), s.sessions.Token(ctx)); err != nil {
		slog.ErrorContext(ctx, "two-factor: sign out other sessions", "err", err)
	}
}

// ---------- sign-in ----------

func (s *Server) TwoFactorSignIn(ctx context.Context, req TwoFactorSignInRequestObject) (TwoFactorSignInResponseObject, error) {
	identityID, ok := auth.SignInPending(ctx, s.sessions, s.now())
	if !ok {
		return TwoFactorSignIn401Response{}, nil
	}
	strength, err := s.auth.CheckFactor(ctx, identityID, string(req.Body.Method), req.Body.Code)
	if err != nil {
		if status, body, ok := twoFactorRefusal(err); ok {
			if status == 429 {
				return TwoFactorSignIn429JSONResponse(body), nil
			}
			return TwoFactorSignIn400JSONResponse(body), nil
		}
		return nil, err
	}
	if err := s.startSession(ctx, identityID, strength); err != nil {
		return nil, err
	}
	id := s.auth.Resolve(ctx, identityID)
	if id == nil {
		if err := s.sessions.Destroy(ctx); err != nil {
			slog.ErrorContext(ctx, "two-factor: end the session of an account that cannot sign in", "err", err)
		}
		return TwoFactorSignIn401Response{}, nil
	}
	s.recordSignIn(ctx, id, "")
	return TwoFactorSignIn200JSONResponse(s.meFrom(ctx, id)), nil
}

func (s *Server) SendTwoFactorEmailCode(ctx context.Context, _ SendTwoFactorEmailCodeRequestObject) (SendTwoFactorEmailCodeResponseObject, error) {
	identityID, ok := auth.SignInPending(ctx, s.sessions, s.now())
	if !ok {
		id, signedIn := auth.IdentityFrom(ctx)
		if !signedIn || id.Impersonator != nil {
			return SendTwoFactorEmailCode401Response{}, nil
		}
		identityID = id.IdentityID
	}
	st, err := s.auth.TwoFactorState(ctx, identityID)
	if err != nil {
		return nil, err
	}
	if !st.Has(auth.FactorEmail) {
		return SendTwoFactorEmailCode400JSONResponse{Message: "You do not use email codes. Choose another second factor.", Field: fieldPtr("method")}, nil
	}
	masked, err := s.auth.SendEmailCode(ctx, identityID, requestTenantID(ctx), "sign-in")
	if err != nil {
		if status, body, ok := twoFactorRefusal(err); ok {
			if status == 429 {
				return SendTwoFactorEmailCode429JSONResponse(body), nil
			}
			return SendTwoFactorEmailCode400JSONResponse(body), nil
		}
		return nil, err
	}
	return SendTwoFactorEmailCode200JSONResponse{MaskedEmail: masked}, nil
}

// ---------- status and checks ----------

func (s *Server) GetTwoFactor(ctx context.Context, _ GetTwoFactorRequestObject) (GetTwoFactorResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetTwoFactor401Response{}, nil
	}
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	// A super user who signs in as the person sees the kinds of factor, never the labels the
	// person wrote.
	if id.Impersonator != nil {
		for i := range out.Factors {
			out.Factors[i].Label = ""
		}
	}
	return GetTwoFactor200JSONResponse(out), nil
}

func (s *Server) CheckTwoFactor(ctx context.Context, req CheckTwoFactorRequestObject) (CheckTwoFactorResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || id.Impersonator != nil {
		return CheckTwoFactor401Response{}, nil
	}
	strength, err := s.auth.CheckFactor(ctx, id.IdentityID, string(req.Body.Method), req.Body.Code)
	if err != nil {
		if status, body, ok := twoFactorRefusal(err); ok {
			if status == 429 {
				return CheckTwoFactor429JSONResponse(body), nil
			}
			return CheckTwoFactor400JSONResponse(body), nil
		}
		return nil, err
	}
	auth.PutCheck(ctx, s.sessions, strength, s.now())
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return CheckTwoFactor200JSONResponse(out), nil
}

func (s *Server) CheckTwoFactorPassword(ctx context.Context, req CheckTwoFactorPasswordRequestObject) (CheckTwoFactorPasswordResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || id.Impersonator != nil {
		return CheckTwoFactorPassword401Response{}, nil
	}
	st, err := s.auth.TwoFactorState(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	if len(st.Factors) > 0 {
		return CheckTwoFactorPassword400JSONResponse{Message: "Use your second factor to confirm it is you.", Field: fieldPtr("method")}, nil
	}
	if err := s.auth.CheckPassword(ctx, id.IdentityID, req.Body.Password); err != nil {
		if _, body, ok := twoFactorRefusal(err); ok {
			return CheckTwoFactorPassword400JSONResponse(body), nil
		}
		return nil, err
	}
	auth.PutCheck(ctx, s.sessions, auth.StrengthNone, s.now())
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return CheckTwoFactorPassword200JSONResponse(out), nil
}

// ---------- changes ----------

func (s *Server) BeginTotpSetup(ctx context.Context, _ BeginTotpSetupRequestObject) (BeginTotpSetupResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return BeginTotpSetup401Response{}, nil
	case 403:
		return BeginTotpSetup403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	account := id.Email
	if account == "" {
		account = id.Phone
	}
	setup, err := s.auth.BeginTOTP(account)
	if err != nil {
		return nil, err
	}
	if err := s.auth.PutTOTPSetup(ctx, s.sessions, id.IdentityID, setup.Secret, s.now()); err != nil {
		return nil, err
	}
	return BeginTotpSetup200JSONResponse{Secret: setup.Secret, OtpauthUrl: setup.OTPAuthURL, QrCode: setup.QRCodePNG}, nil
}

func (s *Server) AddTotpFactor(ctx context.Context, req AddTotpFactorRequestObject) (AddTotpFactorResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return AddTotpFactor401Response{}, nil
	case 403:
		return AddTotpFactor403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	secret, ok := s.auth.TOTPSetupSecret(ctx, s.sessions, id.IdentityID, s.now())
	if !ok {
		return AddTotpFactor400JSONResponse{Message: "Start the setup again: it expired after 10 minutes.", Field: fieldPtr("code")}, nil
	}
	label := ""
	if req.Body.Label != nil {
		label = *req.Body.Label
	}
	before, err := s.auth.TwoFactorState(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	added, err := s.auth.AddTOTP(ctx, id.IdentityID, requestTenantID(ctx), secret, req.Body.Code, label)
	if err != nil {
		if _, body, ok := twoFactorRefusal(err); ok {
			return AddTotpFactor400JSONResponse(body), nil
		}
		return nil, err
	}
	auth.ClearTOTPSetup(ctx, s.sessions)
	// For a first factor the password was all the protection, so the code from the new
	// authenticator counts as a strong check. For a person who had a factor, a new
	// authenticator proves nothing about the account: someone with the password and the inbox
	// of an email-codes person must not get a strong session from an app they own.
	if len(before.Factors) == 0 {
		auth.PutCheck(ctx, s.sessions, auth.StrengthStrong, s.now())
	}
	s.afterFactorChange(ctx, id.IdentityID)
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	resp := AddTotpFactor200JSONResponse{Status: out}
	if added.RecoveryCodes != nil {
		resp.RecoveryCodes = &added.RecoveryCodes
	}
	return resp, nil
}

func (s *Server) BeginEmailFactorSetup(ctx context.Context, _ BeginEmailFactorSetupRequestObject) (BeginEmailFactorSetupResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return BeginEmailFactorSetup401Response{}, nil
	case 403:
		return BeginEmailFactorSetup403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	st, err := s.auth.TwoFactorState(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	if st.Has(auth.FactorEmail) {
		return BeginEmailFactorSetup400JSONResponse{Message: "You already use email codes.", Field: fieldPtr("method")}, nil
	}
	masked, err := s.auth.SendEmailCode(ctx, id.IdentityID, requestTenantID(ctx), "setup")
	if err != nil {
		if status, body, ok := twoFactorRefusal(err); ok {
			if status == 429 {
				return BeginEmailFactorSetup429JSONResponse(body), nil
			}
			return BeginEmailFactorSetup400JSONResponse(body), nil
		}
		return nil, err
	}
	return BeginEmailFactorSetup200JSONResponse{MaskedEmail: masked}, nil
}

func (s *Server) AddEmailFactor(ctx context.Context, req AddEmailFactorRequestObject) (AddEmailFactorResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return AddEmailFactor401Response{}, nil
	case 403:
		return AddEmailFactor403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	if _, err := s.auth.AddEmailFactor(ctx, id.IdentityID, requestTenantID(ctx), req.Body.Code); err != nil {
		if status, body, ok := twoFactorRefusal(err); ok {
			if status == 429 {
				return AddEmailFactor429JSONResponse(body), nil
			}
			return AddEmailFactor400JSONResponse(body), nil
		}
		return nil, err
	}
	auth.PutCheck(ctx, s.sessions, auth.StrengthWeak, s.now())
	s.afterFactorChange(ctx, id.IdentityID)
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return AddEmailFactor200JSONResponse{Status: out}, nil
}

func (s *Server) RemoveFactor(ctx context.Context, req RemoveFactorRequestObject) (RemoveFactorResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return RemoveFactor401Response{}, nil
	case 403:
		return RemoveFactor403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	// A policy of this town, or the super user rule, may need the factor (#634). The person
	// adds another factor first; the card offers that in the same place.
	need, err := s.twoFactorNeed(ctx, id)
	if err != nil {
		return nil, err
	}
	if need > auth.StrengthNone {
		st, err := s.auth.TwoFactorState(ctx, id.IdentityID)
		if err != nil {
			return nil, err
		}
		if st.WithoutFactor(req.FactorId).Strongest() < need {
			return RemoveFactor400JSONResponse{Message: keepFactorMessage(id), Field: fieldPtr("factor")}, nil
		}
	}
	if err := s.auth.RemoveFactor(ctx, id.IdentityID, req.FactorId, requestTenantID(ctx)); err != nil {
		if errors.Is(err, auth.ErrFactorNotFound) {
			return RemoveFactor404Response{}, nil
		}
		return nil, err
	}
	s.afterFactorChange(ctx, id.IdentityID)
	out, _, err := s.twoFactorStatus(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return RemoveFactor200JSONResponse(out), nil
}

func (s *Server) NewRecoveryCodes(ctx context.Context, _ NewRecoveryCodesRequestObject) (NewRecoveryCodesResponseObject, error) {
	id, refusal, status := s.changeGate(ctx)
	switch status {
	case 401:
		return NewRecoveryCodes401Response{}, nil
	case 403:
		return NewRecoveryCodes403JSONResponse(*refusal), nil
	case 500:
		return nil, errors.New(refusal.Message)
	}
	codes, err := s.auth.NewRecoveryCodes(ctx, id.IdentityID, requestTenantID(ctx))
	if err != nil {
		if _, body, ok := twoFactorRefusal(err); ok {
			return NewRecoveryCodes400JSONResponse(body), nil
		}
		return nil, err
	}
	return NewRecoveryCodes200JSONResponse{Codes: codes}, nil
}

// keepFactorMessage says why the last factor that a rule needs cannot go.
func keepFactorMessage(id *auth.Identity) string {
	if id.IsPlatformAdmin {
		return "Super users must keep an authenticator app or a passkey. Add another one first, then remove this one."
	}
	return "This town requires two-factor sign-in. Add another factor first, then remove this one."
}
