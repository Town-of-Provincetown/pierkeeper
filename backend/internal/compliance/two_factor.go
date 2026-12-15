package compliance

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// AuditTwoFactorRemoved is the platform audit action when a super user removes every second
// factor of a person who lost them (issue #635).
const AuditTwoFactorRemoved = "platform.account.two_factor_removed"

// FeedTwoFactorRemoved is the Logbook kind of the same action, in each town of the person.
const FeedTwoFactorRemoved = "person.two_factor_removed"

// FactorKinds returns the kinds of second factor of each person (passkey, totp, email). It
// never returns a label or a secret. A person with no factor is not in the map.
func (s *Service) FactorKinds(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]string, error) {
	out := map[uuid.UUID][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.Queries().FactorKindsForIdentities(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.IdentityID] = r.Kinds
	}
	return out, nil
}

// RemoveAllFactors removes every second factor, recovery code and email code of a person who
// lost them, after the super user confirmed the identity of the person outside the app. Rules:
// a reason of 5 to 500 characters, never the own account (another super user must do it), and
// the person has a factor. It writes the platform audit with the reason and a Logbook row in
// each town of the person, signs out every session of the person, and emails the person.
func (s *Service) RemoveAllFactors(ctx context.Context, actor Actor, id uuid.UUID, reason string) (gen.GetPlatformPersonRow, error) {
	reason = strings.TrimSpace(reason)
	if n := utf8.RuneCountInString(reason); n < 5 || n > 500 {
		return gen.GetPlatformPersonRow{}, bad("reason", "Write how you confirmed who this person is (5 to 500 characters).")
	}
	if id == actor.ID {
		return gen.GetPlatformPersonRow{}, forbidden("Ask another super user to remove your own two-factor sign-in.")
	}
	towns, err := s.townIDs(ctx, id)
	if err != nil {
		return gen.GetPlatformPersonRow{}, err
	}
	var person gen.GetPlatformPersonRow
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.LockPlatformPerson(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		person = gen.GetPlatformPersonRow(row)
		kinds, err := q.FactorKindsForIdentities(ctx, []uuid.UUID{id})
		if err != nil {
			return err
		}
		if len(kinds) == 0 {
			return conflict("This person has no second factor to remove.")
		}
		for _, del := range []func(context.Context, uuid.UUID) error{
			q.DeleteAllIdentityFactors, q.DeleteRecoveryCodes, q.DeleteIdentityEmailCodes, q.ResetFactorAttempts,
		} {
			if err := del(ctx, id); err != nil {
				return err
			}
		}
		if err := audit(ctx, q, actor, AuditTwoFactorRemoved, map[string]any{
			"identityId": id, "email": person.Email, "kinds": kinds[0].Kinds, "reason": reason,
		}); err != nil {
			return err
		}
		name := PersonName(person.DisplayName, person.Email, person.Phone)
		actorName := feed.Or(strings.TrimSpace(actor.Name), actor.Email)
		actorID := actor.ID
		for _, t := range towns {
			if err := q.SetFeedTenant(ctx, t.String()); err != nil {
				return err
			}
			// A feed write never fails the removal (feed.Guard).
			if err := feed.Guard(ctx, q, FeedTwoFactorRemoved, func() error {
				return feed.Record(ctx, q, t, feed.Event{
					Kind:            FeedTwoFactorRemoved,
					ActorKind:       feed.ActorStaff,
					ActorIdentityID: &actorID,
					ActorName:       actorName,
					SubjectName:     name,
					Summary:         actorName + " removed the two-factor sign-in of " + name,
				})
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return person, err
	}
	if err := s.end(ctx, id, ""); err != nil {
		return person, err
	}
	s.emailFactorsRemoved(ctx, person)
	return person, nil
}

// townIDs lists the towns where the person has an active record.
func (s *Service) townIDs(ctx context.Context, id uuid.UUID) ([]uuid.UUID, error) {
	rows, err := s.store.Pool().Query(ctx, `SELECT tenant_id FROM identity_memberships($1)`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var t uuid.UUID
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// emailFactorsRemoved tells the person that a super user removed their two-factor sign-in. A
// person with no email gets no notice. A failure is logged: the removal already happened.
func (s *Service) emailFactorsRemoved(ctx context.Context, p gen.GetPlatformPersonRow) {
	if s.mailer == nil || strings.TrimSpace(p.Email) == "" {
		return
	}
	htmlBody, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: "A PierKeeper super user removed the two-factor sign-in of your account.",
		Heading:   "Your two-factor sign-in was removed",
		Body: []string{
			"Hello " + PersonName(p.DisplayName, p.Email, p.Phone) + ",",
			"A PierKeeper super user removed every second factor and recovery code of your account, after confirming who you are. Every session of your account was signed out.",
			"Sign in with your password, then add a second factor again in My profile.",
			"If you did not ask for this, reset your password now with the button below and contact support@pierkeeper.com.",
		},
		Button: &email.Button{Text: "Reset your password", URL: s.baseURL + "/reset"},
	})
	if _, err := s.mailer.Send(ctx, auth.Email{To: p.Email, Subject: "Your two-factor sign-in was removed", HTMLBody: htmlBody, TextBody: text}); err != nil {
		slog.ErrorContext(ctx, "compliance: send two-factor removal email", "err", err)
	}
}
