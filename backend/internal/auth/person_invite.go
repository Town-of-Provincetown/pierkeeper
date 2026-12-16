package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// InviteCooldown is the waiting period between password setup invitations for one person.
const InviteCooldown = 15 * time.Minute

// InviteBlockedReason names why an admin cannot send a password setup invitation right now.
type InviteBlockedReason string

const (
	InviteBlockedAlreadyClaimed      InviteBlockedReason = "already_claimed"
	InviteBlockedMissingEmail        InviteBlockedReason = "missing_email"
	InviteBlockedMemberDeactivated   InviteBlockedReason = "member_deactivated"
	InviteBlockedIdentityDeactivated InviteBlockedReason = "identity_deactivated"
	InviteBlockedLoginLocked         InviteBlockedReason = "login_locked"
	InviteBlockedCooldown            InviteBlockedReason = "cooldown"
)

// InviteState describes whether an admin can invite a person now, or why not.
type InviteState struct {
	CanInvite     bool
	BlockedReason InviteBlockedReason
	CooldownUntil *time.Time
}

// InviteResult is returned when InvitePerson sends a password setup invitation.
type InviteResult struct {
	Sent          bool
	CooldownUntil time.Time
}

// InviteCooldownError refuses an invitation sent within InviteCooldown of the last one.
type InviteCooldownError struct {
	Until time.Time
}

func (e *InviteCooldownError) Error() string {
	return "An invitation was sent recently. Wait 15 minutes before sending another."
}

type inviteCheckInput struct {
	MemberStatus     string
	IdentityStatus   string
	HasPassword      bool
	LoginLockedUntil pgtype.Timestamptz
	Email            string
	LastInviteSentAt pgtype.Timestamptz
}

// evaluateInviteState applies the server eligibility rules for password setup invitations.
// An unclaimed email shared across towns is allowed; contact locking does not block invites.
func evaluateInviteState(in inviteCheckInput, now time.Time) InviteState {
	if in.HasPassword {
		return InviteState{CanInvite: false, BlockedReason: InviteBlockedAlreadyClaimed}
	}
	if in.MemberStatus != "active" {
		return InviteState{CanInvite: false, BlockedReason: InviteBlockedMemberDeactivated}
	}
	if in.IdentityStatus != "active" {
		return InviteState{CanInvite: false, BlockedReason: InviteBlockedIdentityDeactivated}
	}
	if in.LoginLockedUntil.Valid && in.LoginLockedUntil.Time.After(now) {
		return InviteState{CanInvite: false, BlockedReason: InviteBlockedLoginLocked}
	}
	if strings.TrimSpace(in.Email) == "" {
		return InviteState{CanInvite: false, BlockedReason: InviteBlockedMissingEmail}
	}
	if in.LastInviteSentAt.Valid {
		until := in.LastInviteSentAt.Time.Add(InviteCooldown).UTC()
		if now.Before(until) {
			return InviteState{
				CanInvite:     false,
				BlockedReason: InviteBlockedCooldown,
				CooldownUntil: &until,
			}
		}
	}
	return InviteState{CanInvite: true}
}

// EvaluateInviteState computes the current invitation state using the service clock.
func (s *Service) EvaluateInviteState(memberStatus, identityStatus string, hasPassword bool, loginLockedUntil pgtype.Timestamptz, addr string, lastInviteSentAt pgtype.Timestamptz) InviteState {
	return evaluateInviteState(inviteCheckInput{
		MemberStatus:     memberStatus,
		IdentityStatus:   identityStatus,
		HasPassword:      hasPassword,
		LoginLockedUntil: loginLockedUntil,
		Email:            addr,
		LastInviteSentAt: lastInviteSentAt,
	}, s.now().UTC())
}

// inviteStateForIdentityTx loads the latest set-password token timestamp inside an open tx and
// evaluates the invitation state for a person.
func (s *Service) inviteStateForIdentityTx(ctx context.Context, q *gen.Queries, ident gen.GetIdentityByIDRow, memberStatus string) (InviteState, error) {
	var lastSent pgtype.Timestamptz
	tok, err := q.GetLatestSetPasswordToken(ctx, ident.ID)
	if err == nil {
		lastSent = tok.CreatedAt
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return InviteState{}, err
	}
	return s.EvaluateInviteState(
		memberStatus,
		ident.Status,
		ident.PasswordHash != nil && *ident.PasswordHash != "",
		ident.LoginLockedUntil,
		ident.Email,
		lastSent,
	), nil
}

// InvitePerson sends a password setup email to an eligible unclaimed person in tid.
// It locks the global identity row inside WithTenantTx so concurrent requests wait before
// checking eligibility and the 15-minute cooldown. When mail delivery fails, the transaction
// rolls back so the database keeps no token, cooldown, audit row, or Logbook row.
func (s *Service) InvitePerson(ctx context.Context, actor *Identity, tid uuid.UUID, base string, memberID uuid.UUID) (InviteResult, error) {
	var out InviteResult
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, err := q.GetUserForInvite(ctx, memberID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMemberNotFound
		}
		if err != nil {
			return err
		}
		// Sample the clock after acquiring FOR UPDATE OF i so parallel requests see committed state.
		// Truncate to microsecond precision to match Postgres timestamptz storage.
		now := s.now().UTC().Truncate(time.Microsecond)
		var lastSent pgtype.Timestamptz
		tok, err := q.GetLatestSetPasswordToken(ctx, row.IdentityID)
		if err == nil {
			lastSent = tok.CreatedAt
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		st := evaluateInviteState(inviteCheckInput{
			MemberStatus:     row.Status,
			IdentityStatus:   row.IdentityStatus,
			HasPassword:      row.HasPassword,
			LoginLockedUntil: row.LoginLockedUntil,
			Email:            row.Email,
			LastInviteSentAt: lastSent,
		}, now)
		if !st.CanInvite {
			switch st.BlockedReason {
			case InviteBlockedAlreadyClaimed:
				return &PersonError{Status: 409, Field: "account", Message: "This person already has a password and can sign in."}
			case InviteBlockedMemberDeactivated:
				return &PersonError{Status: 409, Field: "status", Message: "This person is blocked in this town. Unblock them before sending an invitation."}
			case InviteBlockedIdentityDeactivated:
				return &PersonError{Status: 409, Field: "status", Message: "This account is deactivated and cannot receive an invitation."}
			case InviteBlockedLoginLocked:
				return &PersonError{Status: 409, Field: "status", Message: "This account is temporarily locked. Try again after the lock expires."}
			case InviteBlockedMissingEmail:
				return &PersonError{Status: 400, Field: "email", Message: "This person has no email address. Add an email address first."}
			case InviteBlockedCooldown:
				until := now.Add(InviteCooldown)
				if st.CooldownUntil != nil {
					until = *st.CooldownUntil
				}
				return &InviteCooldownError{Until: until}
			default:
				return &PersonError{Status: 409, Field: "account", Message: "This person cannot receive an invitation right now."}
			}
		}

		rawToken, err := s.issueIdentityTokenAt(ctx, q, row.IdentityID, kindSetPassword, now)
		if err != nil {
			return err
		}
		if err := auditMember(ctx, q, tid, actor, "member.invited", memberID, map[string]any{"channel": "email"}); err != nil {
			return err
		}

		t, err := q.GetTenantByID(ctx, tid)
		if err != nil {
			return err
		}
		brand := email.Brand{Name: t.Name, Color: t.PrimaryColor}
		if err := s.sendAuthEmail(ctx, brand, base, row.Email, kindSetPassword, rawToken); err != nil {
			// Log only the email kind and error (never the recipient, link, or token).
			// Returning the error rolls back the token, audit row, and Logbook row atomically.
			slog.ErrorContext(ctx, "auth: send invitation email", "kind", kindSetPassword, "err", err)
			return err
		}

		out = InviteResult{
			Sent:          true,
			CooldownUntil: now.Add(InviteCooldown),
		}
		return nil
	})
	if err != nil {
		return InviteResult{}, err
	}
	return out, nil
}
