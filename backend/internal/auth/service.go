package auth

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/go-webauthn/webauthn/webauthn"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// Sentinel errors. Handlers collapse login-related errors to a single generic 401
// to avoid account enumeration; the service stays precise so it is testable.
var (
	ErrEmailTaken         = errors.New("email already registered for this tenant")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrInvalidToken       = errors.New("invalid or expired token")
	ErrDeactivated        = errors.New("account deactivated")
)

// LockedOutError is the refusal of the attempt that locked the identity. It is an
// ErrInvalidCredentials, so the response does not change. It carries the identity so the
// handler can record the lock in the Logbook of each town where the person has a record.
// Lock is the id of this one lock. The platform audit row (action AuditAccountLocked) and the
// town rows share it, so the compliance monitoring counts the lock once (201 CMR 17.04(4), #10).
type LockedOutError struct {
	IdentityID uuid.UUID
	Lock       string
}

// AuditAccountLocked is the platform audit action written for every lock of an account, in the
// same transaction as the lock. It does not depend on a town record.
const AuditAccountLocked = "auth.account_locked"

func (e *LockedOutError) Error() string        { return ErrInvalidCredentials.Error() }
func (e *LockedOutError) Is(target error) bool { return target == ErrInvalidCredentials }

const tokenTTL = 24 * time.Hour

const (
	kindVerify      = "email_verification"
	kindSetPassword = "set_password"
)

// SMSSender sends a single text message and returns a provider message id.
// Nil leaves SMS unavailable until an SMS provider is wired (#70).
type SMSSender interface {
	Send(ctx context.Context, to, body string) (string, error)
}

// LinkBuilder builds an absolute URL for an email link from a BASE URL, e.g.
// https://pierkeeper.com/provincetown/set-password?token=RAW
type LinkBuilder func(base, path, rawToken string) string

// Service holds the unified-identity auth flows: one global credential (identities), claimed
// per-host via memberships (users). The credential + claim/reset/verify tokens are global; a
// membership simply links an identity to a tenant with a role.
type Service struct {
	store      *db.Store
	mailer     Mailer
	link       LinkBuilder
	tenantBase func(slug string) string // a town's public base URL, for links with no request
	invalidate func(identityID uuid.UUID) error
	sms        SMSSender
	// Two-factor sign-in (#632): the key that encrypts authenticator secrets, and the issuer
	// name that authenticator apps show.
	twoFactorKey []byte
	totpIssuer   string
	// Passkeys (#633): the WebAuthn relying party of the deployment (SetPasskeys). Nil means
	// that the passkey routes refuse.
	passkeys *webauthn.WebAuthn
	now      func() time.Time
}

func NewService(store *db.Store, mailer Mailer, link LinkBuilder, tenantBase func(slug string) string) *Service {
	return &Service{
		store:      store,
		mailer:     mailer,
		link:       link,
		tenantBase: tenantBase,
		invalidate: func(uuid.UUID) error { return nil },
		now:        time.Now,
	}
}

// SetSessionInvalidator wires the function that kills an identity's other sessions
// (called after a password is set/reset). Defaults to a no-op.
func (s *Service) SetSessionInvalidator(fn func(uuid.UUID) error) { s.invalidate = fn }

// SetSMSSender configures the optional SMS provider.
func (s *Service) SetSMSSender(sms SMSSender) { s.sms = sms }

// SMSAvailable reports whether an SMS sender is configured.
func (s *Service) SMSAvailable() bool { return s.sms != nil }

// AdminMembership is the result of creating/finding a tenant admin: the membership identifiers
// plus the identity-owned display name + verification (which no longer live on users).
type AdminMembership struct {
	ID            uuid.UUID
	Email         string
	Role          string
	Status        string
	DisplayName   *string // identity-owned (nil when unset)
	EmailVerified bool
	Created       bool // true when the grant made a new record; false when it promoted an existing one
	Invite        InviteState
}

// ---------- credential (global identity) ----------

// LoginIdentity authenticates the global credential at ANY host. Returns the identity id.
// Distinct errors (collapsed to 401 by handlers) keep it testable without enabling enumeration.
func (s *Service) LoginIdentity(ctx context.Context, email, password string) (uuid.UUID, error) {
	var identityID uuid.UUID
	denied := ErrInvalidCredentials
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		i, err := q.GetIdentityForLogin(ctx, strings.ToLower(email))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if i.Status != "active" {
			denied = ErrDeactivated
			return nil
		}
		// Sample after taking the row lock. Concurrent attempts must see committed state.
		now := s.now()
		attempts := loginAttempts{failures: i.FailedLoginAttempts, windowStart: i.LoginWindowStartedAt.Time, lockedUntil: i.LoginLockedUntil.Time}
		if attempts.blocked(now) {
			return nil
		}
		ok, err := Verify(password, deref(i.PasswordHash))
		if err != nil {
			return err
		}
		if ok {
			identityID = i.ID
			attempts = loginAttempts{}
		} else {
			attempts = attempts.failed(now)
			if attempts.blocked(now) {
				// This attempt caused the lock. One platform audit row records it, whether or
				// not the person has a record in any town.
				lock := uuid.NewString()
				detail, _ := json.Marshal(map[string]any{"lock": lock, "identity": i.ID})
				if e := q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
					ActorEmail: strings.ToLower(email), Action: AuditAccountLocked, Detail: detail,
				}); e != nil {
					return e
				}
				denied = &LockedOutError{IdentityID: i.ID, Lock: lock}
			}
		}
		return q.SetIdentityLoginAttempts(ctx, gen.SetIdentityLoginAttemptsParams{
			ID: i.ID, FailedLoginAttempts: attempts.failures,
			LoginWindowStartedAt: pgtype.Timestamptz{Time: attempts.windowStart, Valid: !attempts.windowStart.IsZero()},
			LoginLockedUntil:     pgtype.Timestamptz{Time: attempts.lockedUntil, Valid: !attempts.lockedUntil.IsZero()},
		})
	})
	if err != nil {
		return uuid.Nil, err
	}
	if identityID == uuid.Nil {
		// Return denial after commit, so failed attempts never roll back their counter.
		return uuid.Nil, denied
	}
	return identityID, nil
}

// Register creates a new account: a global identity with the password, and a verification link
// by email. It creates no town record and no town feed row; the record comes with the first
// application or purchase in a town. tenantID is the town of the request, or nil at the root. It
// only picks the brand of the email. ErrEmailTaken when the email already has an account, with
// or without a password. Sign-up never reuses an existing account: the caller has not proved that
// they own it, and the handler starts a session for the result. The owner signs in instead; a
// guest account with no password is claimed through the emailed link.
func (s *Service) Register(ctx context.Context, tenantID *uuid.UUID, base, email, password, displayName string) (*Identity, error) {
	email = strings.ToLower(email)
	hash, err := Hash(password)
	if err != nil {
		return nil, err
	}
	var ident *Identity
	var rawToken string
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		identityID, created, e := ensureIdentityID(ctx, q, email, displayName, &hash)
		if e != nil {
			return e
		}
		if !created {
			return ErrEmailTaken // never sign in as an account that this request did not create
		}
		raw, e := s.issueIdentityToken(ctx, q, identityID, kindVerify)
		if e != nil {
			return e
		}
		rawToken = raw
		ident = &Identity{IdentityID: identityID, Email: email, DisplayName: displayName}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.email(ctx, tenantID, base, email, kindVerify, rawToken)
	return ident, nil
}

// GetOrCreateMembership returns the membership user-id for (email, tenant), minting an unclaimed
// global identity and/or a membership as needed. Used by seamless apply. Idempotent.
func (s *Service) GetOrCreateMembership(ctx context.Context, tenantID uuid.UUID, email, displayName string) (uuid.UUID, error) {
	id, _, err := s.GetOrCreateMembershipCreated(ctx, tenantID, email, displayName)
	return id, err
}

// GetOrCreateMembershipCreated is GetOrCreateMembership that also says whether it made the
// membership now (the caller then records the account-created feed row).
func (s *Service) GetOrCreateMembershipCreated(ctx context.Context, tenantID uuid.UUID, email, displayName string) (uuid.UUID, bool, error) {
	email = strings.ToLower(email)
	var membershipID uuid.UUID
	created := false
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		identityID, _, e := ensureIdentityID(ctx, q, email, displayName, nil)
		if e != nil {
			return e
		}
		id, c, e := EnsureTownRecordTx(ctx, q, tenantID, identityID)
		if errors.Is(e, ErrRecordDeactivated) {
			// A deactivated record keeps its id. The sale refuses it with a general message
			// that does not name the person, so the email is not revealed.
			m, ge := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tenantID})
			if ge != nil {
				return ge
			}
			id, c, e = m.ID, false, nil
		}
		if e != nil {
			return e
		}
		membershipID, created = id, c
		return nil
	})
	return membershipID, created, err
}

// RequestSetPassword emails an identity-wide set-password link (claim or reset). The link
// covers every municipality (one credential). Enumeration-safe: returns nil whether or not the
// identity exists; no token for a deactivated identity. tenantID is the town of the request,
// for the email brand. It is nil at the root.
func (s *Service) RequestSetPassword(ctx context.Context, tenantID *uuid.UUID, base, email string) error {
	addr := strings.ToLower(strings.TrimSpace(email))
	if addr == "" {
		return nil // a person with no email has no address to send to: the usual answer
	}
	i, err := s.store.Queries().GetIdentityByEmail(ctx, addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // no-op, no enumeration
	} else if err != nil {
		return err
	}
	if i.Status != "active" || i.Email == "" {
		return nil // never issue a token for a deactivated identity or one with no email
	}
	raw, err := s.issueIdentityToken(ctx, s.store.Queries(), i.ID, kindSetPassword)
	if err != nil {
		return err
	}
	s.email(ctx, tenantID, base, addr, kindSetPassword, raw)
	return nil
}

// ClaimLink issues a set-password token for the identity with this email and returns the link
// WITHOUT emailing it: the caller puts it in its own message (the in-person welcome email). The
// link also carries the email (so the set-password page can sign the person in at once) and the
// page to open next (their invoice or permit). Empty for an unknown or deactivated identity.
func (s *Service) ClaimLink(ctx context.Context, base, email, next string) (string, error) {
	if strings.TrimSpace(email) == "" {
		return "", nil // a person with no email has no link
	}
	i, err := s.store.Queries().GetIdentityByEmail(ctx, strings.ToLower(email))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	if i.Status != "active" || i.Email == "" {
		return "", nil
	}
	raw, err := s.issueIdentityToken(ctx, s.store.Queries(), i.ID, kindSetPassword)
	if err != nil {
		return "", err
	}
	link := s.link(base, "/set-password", raw)
	sep := "?"
	if strings.Contains(link, "?") {
		sep = "&"
	}
	link += sep + "email=" + url.QueryEscape(i.Email)
	if next != "" {
		link += "&next=" + url.QueryEscape(next)
	}
	return link, nil
}

// ResendVerification re-issues an identity-wide verification email (enumeration-safe).
// tenantID is the town of the request, for the email brand. It is nil at the root.
func (s *Service) ResendVerification(ctx context.Context, tenantID *uuid.UUID, base, email string) error {
	addr := strings.ToLower(strings.TrimSpace(email))
	if addr == "" {
		return nil
	}
	match, err := s.store.Queries().GetIdentityEmailMatch(ctx, addr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if !match.IsPrimary || match.VerifiedAt.Valid {
		return nil
	}
	i, err := s.store.Queries().GetIdentityByID(ctx, match.IdentityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	if i.Status != "active" || i.Email == "" {
		return nil
	}
	raw, err := s.issueIdentityToken(ctx, s.store.Queries(), i.ID, kindVerify)
	if err != nil {
		return err
	}
	s.email(ctx, tenantID, base, i.Email, kindVerify, raw)
	return nil
}

// SetPassword consumes an identity-wide set-password token, sets the credential + verifies the
// email, and invalidates the identity's other sessions. Serves both claim and reset.
func (s *Service) SetPassword(ctx context.Context, rawToken, newPassword string) error {
	_, _, err := s.SetPasswordFor(ctx, rawToken, newPassword)
	return err
}

// SetPasswordFor is SetPassword that also returns the identity and whether this was its FIRST
// password (the person claimed an account made for them), for the live feed.
func (s *Service) SetPasswordFor(ctx context.Context, rawToken, newPassword string) (uuid.UUID, bool, error) {
	hash, err := Hash(newPassword)
	if err != nil {
		return uuid.Nil, false, err
	}
	identityID, err := s.store.Queries().ConsumeIdentityAuthToken(ctx, gen.ConsumeIdentityAuthTokenParams{
		TokenHash: HashToken(rawToken), Kind: kindSetPassword,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, ErrInvalidToken
	} else if err != nil {
		return uuid.Nil, false, err
	}
	i, err := s.store.Queries().GetIdentityByID(ctx, identityID)
	if err != nil {
		return uuid.Nil, false, err
	}
	if i.Status != "active" {
		return uuid.Nil, false, ErrInvalidToken // reject reactivation via token
	}
	// The new password and the removal of every passkey are one transaction (#633). A passkey
	// signs in alone, so a passkey that someone added with a stolen password must not survive
	// a reset by the emailed link. The other factors stay: they do not sign in alone.
	var removed int64
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.SetIdentityPassword(ctx, gen.SetIdentityPasswordParams{ID: identityID, PasswordHash: &hash}); err != nil {
			return err
		}
		var err error
		removed, err = q.DeleteIdentityPasskeys(ctx, identityID)
		if err != nil || removed == 0 {
			return err
		}
		left, err := q.CountIdentityFactors(ctx, identityID)
		if err != nil {
			return err
		}
		if left == 0 {
			return q.DeleteRecoveryCodes(ctx, identityID)
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	if removed > 0 {
		s.passkeysRemovedOnReset(ctx, identityID, removed)
	}
	return identityID, i.PasswordHash == nil, s.invalidate(identityID)
}

// VerifyEmail consumes an identity-wide email_verification token and marks the identity verified.
func (s *Service) VerifyEmail(ctx context.Context, rawToken string) error {
	identityID, err := s.store.Queries().ConsumeIdentityAuthToken(ctx, gen.ConsumeIdentityAuthTokenParams{
		TokenHash: HashToken(rawToken), Kind: kindVerify,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidToken
	} else if err != nil {
		return err
	}
	return s.store.Queries().SetIdentityVerified(ctx, identityID)
}

// MembershipRow is one navigable tenant membership for the apex chooser.
type MembershipRow struct {
	TenantID uuid.UUID
	Slug     string
	Name     string
	Role     string
	// HasActivity is true when the identity holds a permit or an application (of any status)
	// in this municipality. The root map frames these towns.
	HasActivity bool
}

// ListMemberships lists an identity's navigable tenant memberships (for the apex chooser). This
// reads `users` CROSS-TENANT, which the NOBYPASSRLS app role can't do on the plain pool — so it
// goes through the SECURITY DEFINER identity_memberships() function (migration 0051; migration
// 0110 added has_activity, which reads permits and permit_applications), which bypasses RLS yet
// returns ONLY the passed identity's rows. Hand-written pgx because sqlc's
// analyzer can't infer a RETURNS TABLE function's columns.
func (s *Service) ListMemberships(ctx context.Context, identityID uuid.UUID) ([]MembershipRow, error) {
	rows, err := s.store.Pool().Query(ctx,
		`SELECT tenant_id, slug, name, role, has_activity FROM identity_memberships($1)`, identityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MembershipRow
	for rows.Next() {
		var m MembershipRow
		if err := rows.Scan(&m.TenantID, &m.Slug, &m.Name, &m.Role, &m.HasActivity); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Resolve builds the request principal for identityID at the current host (identity + the
// membership for the resolved tenant, if any). Mirrors the request middleware; used right
// after login to return a Me that reflects the principal's role at this host.
func (s *Service) Resolve(ctx context.Context, identityID uuid.UUID) *Identity {
	return resolveIdentity(ctx, s.store, identityID)
}

// ResolveImpersonated builds the request principal for targetID while impersonated by imp.
// Allows deactivated non-Superuser targets and refuses Superuser or self targets.
func (s *Service) ResolveImpersonated(ctx context.Context, targetID uuid.UUID, imp *Impersonator) *Identity {
	if imp == nil || imp.IdentityID == uuid.Nil || imp.IdentityID == targetID {
		return nil
	}
	id := resolveIdentityWithOpts(ctx, s.store, targetID, true)
	if id == nil || id.IsPlatformAdmin {
		return nil
	}
	id.Impersonator = imp
	return id
}

// idTokenInserter is satisfied by *gen.Queries whether obtained from a tx or the plain pool.
type idTokenInserter interface {
	InsertIdentityAuthToken(ctx context.Context, arg gen.InsertIdentityAuthTokenParams) error
}

// issueIdentityToken stores HashToken(raw) in identity_auth_tokens and returns the raw token.
func (s *Service) issueIdentityToken(ctx context.Context, q idTokenInserter, identityID uuid.UUID, kind string) (string, error) {
	return s.issueIdentityTokenAt(ctx, q, identityID, kind, s.now().UTC())
}

// issueIdentityTokenAt stores HashToken(raw) in identity_auth_tokens at createdAt and returns the raw token.
func (s *Service) issueIdentityTokenAt(ctx context.Context, q idTokenInserter, identityID uuid.UUID, kind string, createdAt time.Time) (string, error) {
	raw, err := NewToken()
	if err != nil {
		return "", err
	}
	err = q.InsertIdentityAuthToken(ctx, gen.InsertIdentityAuthTokenParams{
		IdentityID: identityID,
		Kind:       kind,
		TokenHash:  HashToken(raw),
		ExpiresAt:  pgtype.Timestamptz{Time: createdAt.Add(tokenTTL), Valid: true},
		CreatedAt:  pgtype.Timestamptz{Time: createdAt, Valid: true},
	})
	if err != nil {
		return "", err
	}
	return raw, nil
}

// ensureIdentityID finds (or creates, when absent) the global identity for email, returning its
// id + whether it was just created. passwordHash is applied ONLY on create (an existing
// identity's credential is never overwritten here — claiming is the token flow). Non-RLS, so it
// works inside any tx (including a WithTenantTx).
func ensureIdentityID(ctx context.Context, q *gen.Queries, email, displayName string, passwordHash *string) (uuid.UUID, bool, error) {
	i, e := q.GetIdentityByEmail(ctx, email)
	if e == nil {
		return i.ID, false, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return uuid.Nil, false, e
	}
	c, e := q.CreateIdentity(ctx, gen.CreateIdentityParams{
		Email: ptrOrNil(email), PasswordHash: passwordHash, DisplayName: ptrOrNil(displayName),
	})
	if e != nil {
		return uuid.Nil, false, e
	}
	return c.ID, true, nil
}

// ---------- admin management (tenant memberships) ----------

// CreateTenantAdmin makes the email's global identity an active `admin` of the given tenant
// (minting an unclaimed identity if new). It creates the per-town record when none exists and
// promotes (and reactivates) an existing record. It emails a set-password (claim) link when the
// identity has no credential yet. ErrEmailTaken when the person is already an active admin.
// actor is the person who grants. When the actor is a super user, the grant is also written to
// the platform audit log (`platform.town_admin.grant`) in the same transaction.
func (s *Service) CreateTenantAdmin(ctx context.Context, actor *Identity, tenantID uuid.UUID, base, email, displayName string) (AdminMembership, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return AdminMembership{}, ErrAdminRequiresEmail
	}
	var out AdminMembership
	var rawToken string
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		identityID, _, e := ensureIdentityID(ctx, q, email, displayName, nil)
		if e != nil {
			return e
		}
		var m gen.CreateMembershipRow
		existing, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tenantID})
		switch {
		case e == nil:
			if existing.Role == RoleAdmin && existing.Status == "active" {
				return ErrEmailTaken
			}
			p, e := q.PromoteToAdmin(ctx, existing.ID)
			if e != nil {
				return e
			}
			m = gen.CreateMembershipRow{ID: p.ID, TenantID: p.TenantID, IdentityID: p.IdentityID, Email: existing.Email, Role: p.Role, Status: p.Status}
			out.Created = false
			if e := auditMember(ctx, q, tenantID, actor, "member.role", m.ID, map[string]any{"from": existing.Role, "to": RoleAdmin}); e != nil {
				return e
			}
		case errors.Is(e, pgx.ErrNoRows):
			m, e = q.CreateMembership(ctx, gen.CreateMembershipParams{
				TenantID: tenantID, IdentityID: identityID, Email: ptrOrNil(email), Role: RoleAdmin,
			})
			if e != nil {
				return e
			}
			out.Created = true
			if e := recordMember(ctx, q, tenantID, nil, "member.created", m.ID, func(a, member string) string {
				return a + " added " + member + " as an admin"
			}, map[string]any{"role": RoleAdmin}); e != nil {
				return e
			}
		default:
			return e
		}
		i, e := q.GetIdentityByID(ctx, identityID)
		if e != nil {
			return e
		}
		if actor != nil && actor.IsPlatformAdmin {
			detail, _ := json.Marshal(map[string]any{"email": email, "self": identityID == actor.IdentityID, "created": out.Created})
			p := gen.InsertPlatformAuditParams{
				ActorEmail: actor.Email, Action: "platform.town_admin.grant", Detail: detail,
				TenantID: pgtype.UUID{Bytes: tenantID, Valid: true},
			}
			if actor.IdentityID != uuid.Nil {
				p.ActorAdminID = pgtype.UUID{Bytes: actor.IdentityID, Valid: true}
			}
			if e := q.InsertPlatformAudit(ctx, p); e != nil {
				return e
			}
		}
		out.ID, out.Email, out.Role, out.Status = m.ID, m.Email, m.Role, m.Status
		out.DisplayName, out.EmailVerified = i.DisplayName, i.EmailVerifiedAt.Valid
		if i.PasswordHash == nil { // unclaimed identity -> send a claim link
			raw, e := s.issueIdentityToken(ctx, q, identityID, kindSetPassword)
			if e != nil {
				return e
			}
			rawToken = raw
		}
		invState, e := s.inviteStateForIdentityTx(ctx, q, i, m.Status)
		if e != nil {
			return e
		}
		out.Invite = invState
		return nil
	})
	if err != nil {
		return AdminMembership{}, err
	}
	if rawToken != "" {
		s.email(ctx, &tenantID, base, email, kindSetPassword, rawToken)
	}
	return out, nil
}

// ListAdmins lists the admins of a tenant.
func (s *Service) ListAdmins(ctx context.Context, tenantID uuid.UUID) ([]gen.ListTenantAdminsRow, error) {
	var rows []gen.ListTenantAdminsRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.ListTenantAdmins(ctx)
		rows = r
		return e
	})
	return rows, err
}

// ListTenantUsers lists a tenant's users (optionally filtered by role) with a vessel
// count, for the broadened admin users directory. RLS-scoped. role ∈ {all, admin, user}.
func (s *Service) ListTenantUsers(ctx context.Context, tenantID uuid.UUID, role string) ([]gen.ListTenantUsersRow, error) {
	var rows []gen.ListTenantUsersRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.ListTenantUsers(ctx, role)
		rows = r
		return e
	})
	return rows, err
}

// adminTowns lists the towns where the actor holds an active admin grant. The town of the
// request comes first, and it is always in the list. Each entry carries the actor's own record id
// in that town, so the audit and Logbook rows name the actor correctly.
func (s *Service) adminTowns(ctx context.Context, actor *Identity) ([]*Identity, error) {
	out := []*Identity{actor}
	rows, err := s.ListMemberships(ctx, actor.IdentityID)
	if err != nil {
		return nil, err
	}
	for _, m := range rows {
		if m.Role != RoleAdmin || m.TenantID == actor.TenantID {
			continue
		}
		var rec uuid.UUID
		if err := s.store.WithTenantTx(ctx, m.TenantID, func(q *gen.Queries) error {
			g, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: actor.IdentityID, TenantID: m.TenantID})
			rec = g.ID
			return e
		}); err != nil {
			return nil, err
		}
		here := *actor
		here.TenantID, here.MembershipID, here.Role = m.TenantID, rec, RoleAdmin
		out = append(out, &here)
	}
	return out, nil
}

// BlockPerson blocks the person with the record userID in the town of the actor, and in every
// other town where the actor holds an active admin grant. It creates a blocked record in such a
// town when the person has none, so the person cannot start in that town later. It refuses
// (ErrLastAdmin) when the person is the last active admin of any of these towns, and then it
// changes nothing. Each town gets its own admin audit row and Logbook row.
func (s *Service) BlockPerson(ctx context.Context, actor *Identity, userID uuid.UUID) error {
	return s.setBlocked(ctx, actor, userID, true)
}

// UnblockPerson reverses BlockPerson in the same towns. It creates no record.
func (s *Service) UnblockPerson(ctx context.Context, actor *Identity, userID uuid.UUID) error {
	return s.setBlocked(ctx, actor, userID, false)
}

func (s *Service) setBlocked(ctx context.Context, actor *Identity, userID uuid.UUID, block bool) error {
	var personID uuid.UUID
	err := s.store.WithTenantTx(ctx, actor.TenantID, func(q *gen.Queries) error {
		u, e := q.GetUserByID(ctx, userID)
		personID = u.IdentityID
		return e
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // nothing changed, so nothing to record
	}
	if err != nil {
		return err
	}
	towns, err := s.adminTowns(ctx, actor)
	if err != nil {
		return err
	}
	if block {
		// Check every town first, so a refusal in one town changes none.
		for _, t := range towns {
			if err := s.store.WithTenantTx(ctx, t.TenantID, func(q *gen.Queries) error {
				return checkNotLastAdmin(ctx, q, t.TenantID, personID)
			}); err != nil {
				return err
			}
		}
	}
	for _, t := range towns {
		if err := s.store.WithTenantTx(ctx, t.TenantID, func(q *gen.Queries) error {
			return setRecordBlocked(ctx, q, t, personID, block)
		}); err != nil {
			return err
		}
	}
	return nil
}

// checkNotLastAdmin returns ErrLastAdmin when the person is the only active admin of the town.
func checkNotLastAdmin(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID) error {
	m, err := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Role != RoleAdmin || m.Status != "active" {
		return nil
	}
	// The admin rows are locked, so two blocks cannot remove the last two admins together.
	if _, err := q.LockMemberForRole(ctx, m.ID); err != nil {
		return err
	}
	others, err := q.LockOtherActiveAdmins(ctx, m.ID)
	if err != nil {
		return err
	}
	if len(others) == 0 {
		return ErrLastAdmin
	}
	return nil
}

// setRecordBlocked blocks or unblocks the record of the person in one town and writes the audit
// and Logbook rows. actor is the acting admin as seen in this town. It writes nothing when the
// record already has the status.
func setRecordBlocked(ctx context.Context, q *gen.Queries, actor *Identity, identityID uuid.UUID, block bool) error {
	tid := actor.TenantID
	m, err := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid})
	recordID := m.ID
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if !block {
			return nil
		}
		ident, e := q.GetIdentityByID(ctx, identityID)
		if e != nil {
			return e
		}
		cm, e := q.CreateMembership(ctx, gen.CreateMembershipParams{TenantID: tid, IdentityID: identityID, Email: ptrOrNil(ident.Email), Role: RoleUser})
		if e != nil {
			return e
		}
		recordID = cm.ID
	case err != nil:
		return err
	}
	var n int64
	action := "member.reactivated"
	if block {
		action = "member.deactivated"
		n, err = q.DeactivateUser(ctx, recordID)
	} else {
		n, err = q.ReactivateUser(ctx, recordID)
	}
	if err != nil || n == 0 {
		return err // 0 rows: nothing changed, so nothing to record
	}
	return auditMember(ctx, q, tid, actor, action, recordID, map[string]any{})
}

// GetAdminUser fetches a single user by ID within a tenant (RLS confines it to that tenant).
// Returns pgx.ErrNoRows if not found.
func (s *Service) GetAdminUser(ctx context.Context, tenantID, userID uuid.UUID) (gen.GetUserByIDRow, error) {
	var row gen.GetUserByIDRow
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := q.GetUserByID(ctx, userID)
		row = r
		return e
	})
	return row, err
}

// TenantIDBySlug resolves a tenant slug to its id (non-RLS; for super-admin targeting).
func (s *Service) TenantIDBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	t, err := s.store.Queries().GetTenantBySlug(ctx, slug)
	if err != nil {
		return uuid.Nil, err
	}
	return t.ID, nil
}

// ---------- helpers ----------

func (s *Service) expiry() pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: s.now().Add(tokenTTL), Valid: true}
}

// sendAuthEmail renders and delivers a verify or set-password email with link tracking disabled.
func (s *Service) sendAuthEmail(ctx context.Context, brand email.Brand, base, to, kind, rawToken string) error {
	var subject, path, heading, intro, button string
	switch kind {
	case kindVerify:
		subject, path = "Verify your email", "/verify-email"
		heading, intro, button = "Verify your email", "Confirm your email address to activate your account.", "Verify email"
	default: // kindSetPassword
		subject, path = "Set your password", "/set-password"
		heading, intro, button = "Set your password", "Use the button below to set or reset your account password.", "Set password"
	}
	link := s.link(base, path, rawToken)
	htmlBody, textBody := email.Render(email.Message{
		Brand:     brand,
		Preheader: intro,
		Heading:   heading,
		Body:      []string{intro},
		Button:    &email.Button{Text: button, URL: link},
	})
	// NB: Track is false — these carry single-use tokens; click-tracking would let inbox scanners
	// consume the link (see Email.Track).
	msg := Email{To: to, Subject: subject, HTMLBody: htmlBody, TextBody: textBody, Track: false}
	_, err := s.mailer.Send(ctx, msg)
	return err
}

// email sends a verify or set-password link built from base. A tenant id gives the town's
// brand. With no tenant id (a root flow), the email has the default brand.
func (s *Service) email(ctx context.Context, tenantID *uuid.UUID, base, to, kind, rawToken string) {
	if err := s.sendAuthEmail(ctx, s.brand(ctx, tenantID), base, to, kind, rawToken); err != nil {
		// Best-effort: the user can re-request, so the calling action does not fail. The log
		// line (and so the error report) has the kind of email and the error, never the
		// recipient or the link.
		slog.ErrorContext(ctx, "auth: send email", "kind", kind, "err", err)
	}
}

// brand gives the email brand: the town's name and color, or the default brand when no
// tenant id is given or the tenant cannot be read.
func (s *Service) brand(ctx context.Context, tenantID *uuid.UUID) email.Brand {
	if tenantID == nil {
		return email.DefaultBrand
	}
	t, err := s.store.Queries().GetTenantByID(ctx, *tenantID)
	if err != nil {
		return email.DefaultBrand
	}
	return email.Brand{Name: t.Name, Color: t.PrimaryColor}
}

// TenantBase returns a town's public base URL for a link built with no request at hand, for
// example a super-admin's invite from the console.
func (s *Service) TenantBase(ctx context.Context, tenantID uuid.UUID) (string, error) {
	t, err := s.store.Queries().GetTenantByID(ctx, tenantID)
	if err != nil {
		return "", err
	}
	return s.tenantBase(t.Slug), nil
}

func ptrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
