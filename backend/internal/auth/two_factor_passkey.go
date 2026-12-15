package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Passkeys (#633). Design: docs/superpowers/specs/2026-12-10-two-factor-design.md.
//
// The library github.com/go-webauthn/webauthn does every check of a ceremony: the challenge,
// the origin, the RP ID hash, the signature, and the flags. This file adds the rules of
// PierKeeper: user verification on every ceremony, the shared lockout, the signature count,
// and the storage in identity_factors.

// MethodPasskey is the method name of a passkey check. A passkey has its own routes: it is
// never a code for CheckFactor.
const MethodPasskey = "passkey"

// PasskeyCeremonyTTL is how long the options of one passkey ceremony stay valid.
const PasskeyCeremonyTTL = 5 * time.Minute

var (
	// ErrPasskeyFailed is a passkey response that did not pass a check of the ceremony.
	ErrPasskeyFailed = errors.New("the passkey did not pass the check")
	// ErrPasskeyUnknown is a passkey that belongs to no active account.
	ErrPasskeyUnknown = errors.New("the passkey belongs to no active account")
	// ErrPasskeyExists is a passkey that is already saved.
	ErrPasskeyExists = errors.New("the passkey is already saved")
	// ErrPasskeyCloned is a passkey whose signature count went back: a copy of the key can exist.
	ErrPasskeyCloned = errors.New("the passkey signature count went back")
	// ErrPasskeysOff is a server with no passkey configuration.
	ErrPasskeysOff = errors.New("passkeys are not configured")
)

// PasskeyRelyingParty returns the RP ID and the allowed origins for the PLATFORM_HOST of the
// deployment. The RP ID is the host name without the port. It is never a parent domain, so a
// passkey made on staging.pierkeeper.com never works on pierkeeper.com. The only origin is
// https://<platformHost>. Outside Railway, a "localhost" host also allows http://<platformHost>
// for local development. A Railway deployment never allows an http origin.
func PasskeyRelyingParty(platformHost string, railway bool) (string, []string, error) {
	host := strings.ToLower(strings.TrimSpace(platformHost))
	if host == "" || strings.ContainsAny(host, "/?#@ ") {
		return "", nil, fmt.Errorf("PLATFORM_HOST %q is not a host name", platformHost)
	}
	u, err := url.Parse("https://" + host)
	if err != nil || u.Host != host {
		return "", nil, fmt.Errorf("PLATFORM_HOST %q is not a host name", platformHost)
	}
	rpID := u.Hostname()
	if net.ParseIP(rpID) != nil {
		return "", nil, fmt.Errorf("PLATFORM_HOST %q is an IP address; a passkey needs a domain name", platformHost)
	}
	origins := []string{"https://" + host}
	if !railway && rpID == "localhost" {
		origins = append(origins, "http://"+host)
	}
	return rpID, origins, nil
}

// SetPasskeys configures passkeys for the deployment. displayName is the name that the
// browser shows ("PierKeeper", or "PierKeeper (Staging)").
func (s *Service) SetPasskeys(platformHost string, railway bool, displayName string) error {
	rpID, origins, err := PasskeyRelyingParty(platformHost, railway)
	if err != nil {
		return err
	}
	if displayName == "" {
		displayName = "PierKeeper"
	}
	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: PasskeyCeremonyTTL, TimeoutUVD: PasskeyCeremonyTTL}
	w, err := webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: displayName,
		RPOrigins:     origins,
		// No attestation: PierKeeper accepts any authenticator, and attestation data can
		// identify the device of the person.
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return err
	}
	s.passkeys = w
	return nil
}

// PasskeyRPID is the RP ID of the deployment, or "" when passkeys are not configured.
func (s *Service) PasskeyRPID() string {
	if s.passkeys == nil {
		return ""
	}
	return s.passkeys.Config.RPID
}

// passkeyUser is a person as the webauthn library sees them. The user handle is the 16 bytes
// of the identity id: random, stable, and with no personal data.
type passkeyUser struct {
	id          uuid.UUID
	name        string
	displayName string
	credentials []webauthn.Credential
	factorIDs   [][]byte // the factor id of each credential, in the same order
}

func (u *passkeyUser) WebAuthnID() []byte                         { return bytes.Clone(u.id[:]) }
func (u *passkeyUser) WebAuthnName() string                       { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string                { return u.displayName }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

// factorFor returns the factor id of a credential id.
func (u *passkeyUser) factorFor(credentialID []byte) (uuid.UUID, bool) {
	for i, c := range u.credentials {
		if bytes.Equal(c.ID, credentialID) {
			id, err := uuid.FromBytes(u.factorIDs[i])
			return id, err == nil
		}
	}
	return uuid.Nil, false
}

// loadPasskeyUser reads the person and the passkeys of the person.
func (s *Service) loadPasskeyUser(ctx context.Context, identityID uuid.UUID) (*passkeyUser, error) {
	q := s.store.Queries()
	ident, err := q.GetIdentityByID(ctx, identityID)
	if err != nil {
		return nil, err
	}
	name := ident.Email
	if name == "" {
		name = ident.Phone
	}
	if name == "" {
		name = "PierKeeper account"
	}
	display := name
	if ident.DisplayName != nil && strings.TrimSpace(*ident.DisplayName) != "" {
		display = strings.TrimSpace(*ident.DisplayName)
	}
	rows, err := q.GetIdentityPasskeys(ctx, identityID)
	if err != nil {
		return nil, err
	}
	u := &passkeyUser{id: identityID, name: name, displayName: display}
	for _, r := range rows {
		transports := make([]protocol.AuthenticatorTransport, 0, len(r.Transports))
		for _, t := range r.Transports {
			transports = append(transports, protocol.AuthenticatorTransport(t))
		}
		var count uint32
		if r.SignCount != nil && *r.SignCount > 0 && *r.SignCount <= int64(^uint32(0)) {
			count = uint32(*r.SignCount) // #nosec G115 -- the range is checked on the line above
		}
		u.credentials = append(u.credentials, webauthn.Credential{
			ID:        r.CredentialID,
			PublicKey: r.PublicKey,
			Transport: transports,
			Flags: webauthn.CredentialFlags{
				UserPresent:    true,
				UserVerified:   true,
				BackupEligible: r.BackupEligible != nil && *r.BackupEligible,
				BackupState:    r.BackupState != nil && *r.BackupState,
			},
			Authenticator: webauthn.Authenticator{AAGUID: r.Aaguid, SignCount: count},
		})
		u.factorIDs = append(u.factorIDs, bytes.Clone(r.ID[:]))
	}
	return u, nil
}

// optionsJSON turns the options of a ceremony into the JSON object for the browser.
func optionsJSON(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------- registration ----------

// BeginPasskeyRegistration makes the options to add a passkey. The options require a
// discoverable credential and user verification, and they exclude the passkeys that the
// person has, so one authenticator is not saved two times.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, identityID uuid.UUID) (map[string]any, *webauthn.SessionData, error) {
	if s.passkeys == nil {
		return nil, nil, ErrPasskeysOff
	}
	u, err := s.loadPasskeyUser(ctx, identityID)
	if err != nil {
		return nil, nil, err
	}
	exclude := webauthn.Credentials(u.credentials).CredentialDescriptors()
	creation, session, err := s.passkeys.BeginRegistration(u,
		webauthn.WithExclusions(exclude),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
	)
	if err != nil {
		return nil, nil, err
	}
	opts, err := optionsJSON(creation.Response)
	if err != nil {
		return nil, nil, err
	}
	return opts, session, nil
}

// FinishPasskeyRegistration verifies the new passkey against the options of
// BeginPasskeyRegistration and saves it. The first strong factor makes the recovery codes.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, session webauthn.SessionData, credential []byte, label string) (AddedFactor, error) {
	if s.passkeys == nil {
		return AddedFactor{}, ErrPasskeysOff
	}
	label, err := cleanLabel(label, "Passkey")
	if err != nil {
		return AddedFactor{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credential)
	if err != nil {
		return AddedFactor{}, ErrPasskeyFailed
	}
	u, err := s.loadPasskeyUser(ctx, identityID)
	if err != nil {
		return AddedFactor{}, err
	}
	cred, err := s.passkeys.CreateCredential(u, session, parsed)
	if err != nil {
		return AddedFactor{}, ErrPasskeyFailed
	}
	// The library checks the flag because the options require user verification. PierKeeper
	// checks it again: a passkey without user verification is not two factors.
	if !parsed.Response.AttestationObject.AuthData.Flags.HasUserVerified() || !cred.Flags.UserVerified {
		return AddedFactor{}, ErrPasskeyFailed
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, t := range cred.Transport {
		transports = append(transports, string(t))
	}
	count := int64(cred.Authenticator.SignCount)
	be, bs := cred.Flags.BackupEligible, cred.Flags.BackupState
	var out AddedFactor
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		id, err := q.InsertPasskeyFactor(ctx, gen.InsertPasskeyFactorParams{
			IdentityID:     identityID,
			Label:          label,
			CredentialID:   cred.ID,
			PublicKey:      cred.PublicKey,
			SignCount:      &count,
			Transports:     transports,
			Aaguid:         cred.Authenticator.AAGUID,
			BackupEligible: &be,
			BackupState:    &bs,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrPasskeyExists
			}
			return err
		}
		out.ID = id
		out.RecoveryCodes, err = s.firstRecoveryCodes(ctx, q, identityID)
		return err
	})
	if err != nil {
		return AddedFactor{}, err
	}
	if out.RecoveryCodes != nil {
		s.audit(ctx, identityID, AuditRecoveryCodesMade, nil)
	}
	s.factorChanged(ctx, identityID, tenantID, AuditTwoFactorAdded, FactorPasskey, label)
	return out, nil
}

// ---------- sign-in and checks ----------

// BeginPasskeyLogin makes the options of a passkey check. For a known person (identityID not
// nil) the options list only the passkeys of that person. Without a person, the options name
// no passkey: the browser offers the discoverable passkeys for the RP ID.
func (s *Service) BeginPasskeyLogin(ctx context.Context, identityID *uuid.UUID) (map[string]any, *webauthn.SessionData, error) {
	if s.passkeys == nil {
		return nil, nil, ErrPasskeysOff
	}
	var (
		assertion *protocol.CredentialAssertion
		session   *webauthn.SessionData
		err       error
	)
	uv := webauthn.WithUserVerification(protocol.VerificationRequired)
	if identityID != nil {
		u, lerr := s.loadPasskeyUser(ctx, *identityID)
		if lerr != nil {
			return nil, nil, lerr
		}
		if len(u.credentials) == 0 {
			return nil, nil, ErrFactorMethod
		}
		assertion, session, err = s.passkeys.BeginLogin(u, uv)
	} else {
		assertion, session, err = s.passkeys.BeginDiscoverableLogin(uv)
	}
	if err != nil {
		return nil, nil, err
	}
	opts, err := optionsJSON(assertion.Response)
	if err != nil {
		return nil, nil, err
	}
	return opts, session, nil
}

// FinishPasskeyLogin checks a passkey of a known person: the second step of a sign-in, or a
// recent check. A failure counts toward the lockout of the person, across all sessions.
func (s *Service) FinishPasskeyLogin(ctx context.Context, identityID uuid.UUID, session webauthn.SessionData, credential []byte) error {
	if s.passkeys == nil {
		return ErrPasskeysOff
	}
	u, err := s.loadPasskeyUser(ctx, identityID)
	if err != nil {
		return err
	}
	if len(u.credentials) == 0 {
		return ErrFactorMethod
	}
	now := s.now()
	attempt, err := s.takeAttempt(ctx, identityID, now)
	if err != nil {
		return err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return s.passkeyFailed(ctx, identityID, attempt, now)
	}
	cred, err := s.passkeys.ValidateLogin(u, session, parsed)
	if err != nil {
		return s.passkeyFailed(ctx, identityID, attempt, now)
	}
	return s.passkeyPassed(ctx, u, parsed, cred, attempt, now)
}

// FinishDiscoverablePasskeyLogin checks a sign-in with only a passkey and returns the person.
// The passkey must belong to an active person, and the user handle must name that person. A
// passkey of no person does not count toward any lockout.
func (s *Service) FinishDiscoverablePasskeyLogin(ctx context.Context, session webauthn.SessionData, credential []byte) (uuid.UUID, error) {
	if s.passkeys == nil {
		return uuid.Nil, ErrPasskeysOff
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return uuid.Nil, ErrPasskeyFailed
	}
	q := s.store.Queries()
	owner, err := q.GetPasskeyOwner(ctx, parsed.RawID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrPasskeyUnknown
	} else if err != nil {
		return uuid.Nil, err
	}
	// The same refusal as a password sign-in for an account that is not active.
	ident, err := q.GetIdentityByID(ctx, owner)
	if err != nil {
		return uuid.Nil, err
	}
	if ident.Status != "active" {
		return uuid.Nil, ErrPasskeyUnknown
	}
	// The user handle must name the owner before an attempt counts: a stranger who knows a
	// credential id must not lock the person out.
	if !bytes.Equal(parsed.Response.UserHandle, owner[:]) {
		return uuid.Nil, ErrPasskeyFailed
	}
	now := s.now()
	attempt, err := s.takeAttempt(ctx, owner, now)
	if err != nil {
		return uuid.Nil, err
	}
	u, err := s.loadPasskeyUser(ctx, owner)
	if err != nil {
		return uuid.Nil, err
	}
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		if !bytes.Equal(userHandle, owner[:]) {
			return nil, errors.New("the user handle does not name the owner of the passkey")
		}
		return u, nil
	}
	_, cred, err := s.passkeys.ValidatePasskeyLogin(handler, session, parsed)
	if err != nil {
		return uuid.Nil, s.passkeyFailed(ctx, owner, attempt, now)
	}
	if err := s.passkeyPassed(ctx, u, parsed, cred, attempt, now); err != nil {
		return uuid.Nil, err
	}
	return owner, nil
}

// passkeyFailed logs a failed passkey check and counts it toward the lockout.
func (s *Service) passkeyFailed(ctx context.Context, identityID uuid.UUID, attempt int32, now time.Time) error {
	if err := s.attemptFailed(ctx, identityID, MethodPasskey, attempt, now); !errors.Is(err, ErrFactorCode) {
		return err
	}
	return ErrPasskeyFailed
}

// passkeyPassed finishes a check that the library accepted: it checks user verification and
// the signature count, then saves the new count.
func (s *Service) passkeyPassed(ctx context.Context, u *passkeyUser, parsed *protocol.ParsedCredentialAssertionData, cred *webauthn.Credential, attempt int32, now time.Time) error {
	if !parsed.Response.AuthenticatorData.Flags.HasUserVerified() {
		return s.passkeyFailed(ctx, u.id, attempt, now)
	}
	factorID, ok := u.factorFor(cred.ID)
	if !ok {
		return s.passkeyFailed(ctx, u.id, attempt, now)
	}
	if cred.Authenticator.CloneWarning {
		slog.ErrorContext(ctx, "auth: passkey signature count went back; refused",
			"err", ErrPasskeyCloned, "identity", u.id, "factor", factorID,
			"stored", cred.Authenticator.SignCount, "received", parsed.Response.AuthenticatorData.Counter)
		if err := s.passkeyFailed(ctx, u.id, attempt, now); !errors.Is(err, ErrPasskeyFailed) {
			return err
		}
		return ErrPasskeyCloned
	}
	var oldCount int64
	for _, c := range u.credentials {
		if bytes.Equal(c.ID, cred.ID) {
			oldCount = int64(c.Authenticator.SignCount)
		}
	}
	newCount := int64(cred.Authenticator.SignCount)
	bs := parsed.Response.AuthenticatorData.Flags.HasBackupState()
	n, err := s.store.Queries().AcceptPasskeyUse(ctx, gen.AcceptPasskeyUseParams{
		ID: factorID, NewCount: &newCount, OldCount: &oldCount, BackupState: &bs,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		// Another check of the same passkey saved a count first, or the passkey was removed.
		return s.passkeyFailed(ctx, u.id, attempt, now)
	}
	s.attemptPassed(ctx, u.id, now)
	return nil
}
