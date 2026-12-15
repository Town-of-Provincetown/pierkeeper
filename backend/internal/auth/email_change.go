package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// AuditEmailChanged is the platform audit action recorded when an identity confirms a primary email change.
const AuditEmailChanged = "auth.email_changed"

var (
	ErrNoPassword           = errors.New("password not set")
	ErrInvalidEmail         = errors.New("invalid email address")
	ErrSameEmail            = errors.New("new email matches current email")
	ErrNoPendingEmailChange = errors.New("no pending email change")
)

// PendingEmailChange describes an active unconfirmed email change request.
type PendingEmailChange struct {
	NewEmail  string
	ExpiresAt time.Time
}

// PendingEmail returns the identity's active pending new email address, or "" if none.
func (s *Service) PendingEmail(ctx context.Context, identityID uuid.UUID) (string, error) {
	row, err := s.store.Queries().GetPendingEmailChange(ctx, identityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.NewEmail, nil
}

// RequestEmailChange verifies the current password, checks email uniqueness, stores an expiring
// token, emails a verification link to the new address, and emails a security alert to the old address.
func (s *Service) RequestEmailChange(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, base, currentPassword, newEmail string) (PendingEmailChange, error) {
	addr, err := normalizeEmailAddress(newEmail)
	if err != nil {
		return PendingEmailChange{}, err
	}

	ident, err := s.store.Queries().GetIdentityByID(ctx, identityID)
	if err != nil {
		return PendingEmailChange{}, err
	}
	if ident.PasswordHash == nil {
		return PendingEmailChange{}, ErrNoPassword
	}
	ok, err := Verify(currentPassword, deref(ident.PasswordHash))
	if err != nil {
		return PendingEmailChange{}, err
	}
	if !ok {
		return PendingEmailChange{}, ErrInvalidCredentials
	}
	if strings.EqualFold(ident.Email, addr) {
		return PendingEmailChange{}, ErrSameEmail
	}

	match, err := s.store.Queries().GetIdentityEmailMatch(ctx, addr)
	if err == nil {
		if match.IdentityID != identityID {
			return PendingEmailChange{}, ErrEmailTaken
		}
		if match.IsPrimary {
			return PendingEmailChange{}, ErrSameEmail
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return PendingEmailChange{}, err
	}

	rawToken, err := NewToken()
	if err != nil {
		return PendingEmailChange{}, err
	}
	expiresAt := s.expiry()
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.InvalidatePendingEmailChanges(ctx, identityID); err != nil {
			return err
		}
		_, err := q.InsertEmailChangeToken(ctx, gen.InsertEmailChangeTokenParams{
			IdentityID: identityID,
			NewEmail:   addr,
			TokenHash:  HashToken(rawToken),
			ExpiresAt:  expiresAt,
		})
		return err
	})
	if err != nil {
		return PendingEmailChange{}, err
	}

	s.sendEmailChangeVerification(ctx, tenantID, base, addr, rawToken)
	if ident.Email != "" {
		s.sendEmailChangeAlert(ctx, tenantID, ident.Email, addr)
	}
	return PendingEmailChange{NewEmail: addr, ExpiresAt: expiresAt.Time}, nil
}

// ResendEmailChange issues a fresh verification token for an active pending email change and resends the email.
func (s *Service) ResendEmailChange(ctx context.Context, identityID uuid.UUID, tenantID *uuid.UUID, base string) (PendingEmailChange, error) {
	pending, err := s.store.Queries().GetPendingEmailChange(ctx, identityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PendingEmailChange{}, ErrNoPendingEmailChange
	}
	if err != nil {
		return PendingEmailChange{}, err
	}

	rawToken, err := NewToken()
	if err != nil {
		return PendingEmailChange{}, err
	}
	expiresAt := s.expiry()
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.InvalidatePendingEmailChanges(ctx, identityID); err != nil {
			return err
		}
		_, err := q.InsertEmailChangeToken(ctx, gen.InsertEmailChangeTokenParams{
			IdentityID: identityID,
			NewEmail:   pending.NewEmail,
			TokenHash:  HashToken(rawToken),
			ExpiresAt:  expiresAt,
		})
		return err
	})
	if err != nil {
		return PendingEmailChange{}, err
	}

	s.sendEmailChangeVerification(ctx, tenantID, base, pending.NewEmail, rawToken)
	return PendingEmailChange{NewEmail: pending.NewEmail, ExpiresAt: expiresAt.Time}, nil
}

// CancelEmailChange invalidates any active pending email change for the identity.
func (s *Service) CancelEmailChange(ctx context.Context, identityID uuid.UUID) error {
	return s.store.Queries().InvalidatePendingEmailChanges(ctx, identityID)
}

// ConfirmEmailChange consumes a pending email change token, updates the primary email, and writes a platform audit row.
func (s *Service) ConfirmEmailChange(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return ErrInvalidToken
	}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		tok, err := q.ConsumeEmailChangeToken(ctx, HashToken(rawToken))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		ident, err := q.GetIdentityByID(ctx, tok.IdentityID)
		if err != nil {
			return err
		}
		if ident.Status != "active" {
			return ErrInvalidToken
		}
		match, err := q.GetIdentityEmailMatch(ctx, tok.NewEmail)
		if err == nil {
			if match.IdentityID != tok.IdentityID {
				return ErrEmailTaken
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := q.DeleteIdentityEmailAlias(ctx, gen.DeleteIdentityEmailAliasParams{
			IdentityID: tok.IdentityID,
			Email:      tok.NewEmail,
		}); err != nil {
			return err
		}
		if err := q.UpsertIdentityPrimaryEmail(ctx, gen.UpsertIdentityPrimaryEmailParams{
			IdentityID: tok.IdentityID,
			Email:      tok.NewEmail,
		}); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrEmailTaken
			}
			return err
		}
		detail, _ := json.Marshal(map[string]any{
			"identity": tok.IdentityID,
			"from":     ident.Email,
			"to":       tok.NewEmail,
		})
		return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
			ActorEmail: strings.ToLower(tok.NewEmail),
			Action:     AuditEmailChanged,
			Detail:     detail,
		})
	})
}

func normalizeEmailAddress(raw string) (string, error) {
	addr := strings.ToLower(strings.TrimSpace(raw))
	if addr == "" || strings.ContainsAny(addr, " \t\r\n") {
		return "", ErrInvalidEmail
	}
	parsed, err := mail.ParseAddress(addr)
	if err != nil || !strings.EqualFold(parsed.Address, addr) || !strings.Contains(addr, "@") {
		return "", ErrInvalidEmail
	}
	return addr, nil
}

func (s *Service) sendEmailChangeVerification(ctx context.Context, tenantID *uuid.UUID, base, newEmail, rawToken string) {
	link := s.link(base, "/verify-email-change", rawToken)
	intro := "Confirm this email address to finish updating your PierKeeper account."
	htmlBody, textBody := email.Render(email.Message{
		Brand:     s.brand(ctx, tenantID),
		Preheader: intro,
		Heading:   "Confirm your new email address",
		Body:      []string{intro},
		Button:    &email.Button{Text: "Confirm email change", URL: link},
	})
	if _, err := s.mailer.Send(ctx, Email{
		To:       newEmail,
		Subject:  "Confirm your new email address",
		HTMLBody: htmlBody,
		TextBody: textBody,
	}); err != nil {
		slog.ErrorContext(ctx, "auth: send email change verification", "err", err)
	}
}

func (s *Service) sendEmailChangeAlert(ctx context.Context, tenantID *uuid.UUID, oldEmail, newEmail string) {
	preheader := "Someone requested an email change on your PierKeeper account."
	htmlBody, textBody := email.Render(email.Message{
		Brand:     s.brand(ctx, tenantID),
		Preheader: preheader,
		Heading:   "Email change requested",
		Body: []string{
			"Someone requested to change the email address on your PierKeeper account to " + newEmail + ".",
			"Your current email address stays active until the new address is verified. If you did not make this request, sign in to cancel the change or reset your password.",
		},
	})
	if _, err := s.mailer.Send(ctx, Email{
		To:       oldEmail,
		Subject:  "Email change requested on your account",
		HTMLBody: htmlBody,
		TextBody: textBody,
	}); err != nil {
		slog.ErrorContext(ctx, "auth: send email change alert", "err", err)
	}
}
