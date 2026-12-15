package compliance

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// Accounts (#315): a super user sees every account and helps a person who cannot sign in. The
// actions are: send a password reset email, set a password, unlock, and sign out everywhere.
// Each action writes a platform audit row. A row never holds a password.

// AccountsPageSize is the number of accounts on one page of the list.
const AccountsPageSize = 50

// maxAccountsPage keeps the offset of a page inside an int32.
const maxAccountsPage = 100000

// AccountFilters are the filters of the list. An empty filter lists every account.
var AccountFilters = []string{"super_users", "blocked", "locked", "no_password", "unverified"}

// Audit actions of the account actions.
const (
	AuditPasswordEmail    = "platform.account.password_email"
	AuditPasswordSet      = "platform.account.password_set"
	AuditUnlock           = "platform.account.unlock"
	AuditSignOut          = "platform.account.sign_out"
	AuditImpersonateStart = "platform.account.impersonate_start"
	AuditImpersonateEnd   = "platform.account.impersonate_end"
)

// Municipality is one municipality where a person has an active record.
type Municipality struct {
	Slug string
	Name string
}

// AccountsPage is one page of the list.
type AccountsPage struct {
	Accounts []gen.GetPlatformPersonRow
	Total    int
	Page     int
	PageSize int
}

// SetAccountHooks wires the two actions that belong to the auth service: sendLink emails a
// set-password link (the normal reset or set-password email) to the address, with links to the
// console base, and endSessions
// ends every session of the identity except the session with the token keep ("" keeps none).
func (s *Service) SetAccountHooks(sendLink func(ctx context.Context, base, email string) error, endSessions func(ctx context.Context, id uuid.UUID, keep string) error) {
	s.sendLink, s.endSessions = sendLink, endSessions
}

// IsLocked reports whether the lock after five failed sign-ins lasts at the time now.
func IsLocked(p gen.GetPlatformPersonRow, now time.Time) bool {
	return p.LoginLockedUntil.Valid && now.Before(p.LoginLockedUntil.Time)
}

// Now is the clock of the service.
func (s *Service) Now() time.Time { return s.now() }

// ListAccounts lists every account, in pages, with a search by email, name or phone and an
// optional filter. page starts at 1.
func (s *Service) ListAccounts(ctx context.Context, query, filter string, page int) (AccountsPage, error) {
	query = strings.TrimSpace(query)
	if len([]rune(query)) > 100 {
		return AccountsPage{}, bad("q", "Use at most 100 characters.")
	}
	if filter != "" && !contains(AccountFilters, filter) {
		return AccountsPage{}, bad("filter", "Choose one of the filters: super_users, blocked, locked, no_password or unverified.")
	}
	if page < 1 || page > maxAccountsPage {
		return AccountsPage{}, bad("page", "The page is a number from 1 to 100000.")
	}
	pattern := ""
	if query != "" {
		r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
		pattern = "%" + r.Replace(query) + "%"
	}
	now := s.now()
	q := s.store.Queries()
	total, err := q.CountPlatformAccounts(ctx, gen.CountPlatformAccountsParams{Pattern: pattern, Filter: filter, Now: pgTime(now)})
	if err != nil {
		return AccountsPage{}, err
	}
	rows, err := q.ListPlatformAccounts(ctx, gen.ListPlatformAccountsParams{Pattern: pattern, Filter: filter, Now: pgTime(now),
		PageSize: AccountsPageSize, PageOffset: int32((page - 1) * AccountsPageSize)}) // #nosec G115 -- page is at most maxAccountsPage, so the offset fits in int32
	if err != nil {
		return AccountsPage{}, err
	}
	out := AccountsPage{Total: int(total), Page: page, PageSize: AccountsPageSize, Accounts: make([]gen.GetPlatformPersonRow, 0, len(rows))}
	for _, r := range rows {
		out.Accounts = append(out.Accounts, gen.GetPlatformPersonRow(r))
	}
	return out, nil
}

// Municipalities gives, for each identity, the municipalities where it has an active record.
// It reads the records of every town through identity_memberships (SECURITY DEFINER, migration
// 0111), which returns only the rows of the identity that it gets. Hand-written pgx, because
// sqlc cannot read the columns of a function that returns a table.
func (s *Service) Municipalities(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID][]Municipality, error) {
	out := map[uuid.UUID][]Municipality{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.Pool().Query(ctx,
		`SELECT i.id, m.slug, m.name FROM unnest($1::uuid[]) AS i(id) CROSS JOIN LATERAL identity_memberships(i.id) m ORDER BY m.name`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var m Municipality
		if err := rows.Scan(&id, &m.Slug, &m.Name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}

// Person reads one account.
func (s *Service) Person(ctx context.Context, id uuid.UUID) (gen.GetPlatformPersonRow, error) {
	p, err := s.store.Queries().GetPlatformPerson(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// accountAction locks the account, runs fn and writes the audit row, in one transaction.
func (s *Service) accountAction(ctx context.Context, actor Actor, id uuid.UUID, action string, fn func(q *gen.Queries, p *gen.GetPlatformPersonRow) error) (gen.GetPlatformPersonRow, error) {
	var person gen.GetPlatformPersonRow
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.LockPlatformPerson(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		person = gen.GetPlatformPersonRow(row)
		if err := fn(q, &person); err != nil {
			return err
		}
		return audit(ctx, q, actor, action, map[string]any{"identityId": id, "email": person.Email, "self": id == actor.ID})
	})
	return person, err
}

// SendPasswordEmail emails the person a link to set a new password: the normal reset email, or
// the normal set-password email when the account has no password yet. Rules: the account has
// an email, and it is not blocked (a blocked account cannot use the link).
func (s *Service) SendPasswordEmail(ctx context.Context, actor Actor, id uuid.UUID) (gen.GetPlatformPersonRow, error) {
	p, err := s.accountAction(ctx, actor, id, AuditPasswordEmail, func(_ *gen.Queries, p *gen.GetPlatformPersonRow) error {
		if strings.TrimSpace(p.Email) == "" {
			return conflict("This account has no email, so it cannot get a password email. Set a password instead.")
		}
		if p.Status != "active" {
			return conflict("This account is blocked. Unblock it before you send a password email.")
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	if s.sendLink != nil {
		if err := s.sendLink(ctx, s.baseURL, p.Email); err != nil {
			return p, err
		}
	}
	return p, nil
}

// SetPassword sets the password of an account. The super user types it two times; the server
// refuses the change when the entries differ. The normal rules apply (at least 10 characters).
// It clears the lock, ends every other session of the person (keep is the session of the request,
// kept when the super user sets their own password), and emails the person that the password
// changed. The email never holds the password. Rule: the account is not blocked.
func (s *Service) SetPassword(ctx context.Context, actor Actor, id uuid.UUID, password, confirm, keep string) (gen.GetPlatformPersonRow, error) {
	if password != confirm {
		return gen.GetPlatformPersonRow{}, bad("confirmPassword", "The two passwords are not the same. Type the same password two times.")
	}
	hash, err := auth.Hash(password)
	if errors.Is(err, auth.ErrWeakPassword) {
		return gen.GetPlatformPersonRow{}, bad("password", "Use at least 10 characters.")
	} else if err != nil {
		return gen.GetPlatformPersonRow{}, err
	}
	p, err := s.accountAction(ctx, actor, id, AuditPasswordSet, func(q *gen.Queries, p *gen.GetPlatformPersonRow) error {
		if p.Status != "active" {
			return conflict("This account is blocked. Unblock it before you set a password.")
		}
		if err := q.SetIdentityPasswordBySuperUser(ctx, gen.SetIdentityPasswordBySuperUserParams{ID: id, PasswordHash: &hash}); err != nil {
			return err
		}
		p.HasPassword = true
		p.LoginLockedUntil.Valid = false
		return nil
	})
	if err != nil {
		return p, err
	}
	if id != actor.ID {
		keep = "" // the session of the request belongs to the super user, not to the person
	}
	if err := s.end(ctx, id, keep); err != nil {
		return p, err
	}
	s.emailPasswordChanged(ctx, p, id == actor.ID)
	return p, nil
}

// Unlock clears the lock after five failed sign-ins. Rule: the account is locked.
func (s *Service) Unlock(ctx context.Context, actor Actor, id uuid.UUID) (gen.GetPlatformPersonRow, error) {
	now := s.now()
	return s.accountAction(ctx, actor, id, AuditUnlock, func(q *gen.Queries, p *gen.GetPlatformPersonRow) error {
		if !IsLocked(*p, now) {
			return conflict("This account is not locked.")
		}
		if err := q.UnlockIdentity(ctx, id); err != nil {
			return err
		}
		p.LoginLockedUntil.Valid = false
		return nil
	})
}

// SignOut ends every session of the person. On the super user's own account, it keeps the
// session of the request (keep).
func (s *Service) SignOut(ctx context.Context, actor Actor, id uuid.UUID, keep string) (gen.GetPlatformPersonRow, error) {
	p, err := s.accountAction(ctx, actor, id, AuditSignOut, func(*gen.Queries, *gen.GetPlatformPersonRow) error { return nil })
	if err != nil {
		return p, err
	}
	if id != actor.ID {
		keep = ""
	}
	return p, s.end(ctx, id, keep)
}

// StartImpersonation authorizes and audits a Superuser signing in as a non-Superuser account
// for one hour. Active and deactivated non-Superusers (including phone-only accounts) are
// permitted. Targeting any Superuser or self is refused with 403. When the target account has
// an email address, the server sends a notice using email.Render.
func (s *Service) StartImpersonation(ctx context.Context, actor Actor, id uuid.UUID) (gen.GetPlatformPersonRow, time.Time, error) {
	expiresAt := s.now().Add(auth.ImpersonationTTL).UTC()
	var person gen.GetPlatformPersonRow
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		imp, err := q.GetPlatformPerson(ctx, actor.ID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (imp.Status != "active" || !imp.IsPlatformAdmin)) {
			return forbidden("Only an active super user can sign in as another person.")
		} else if err != nil {
			return err
		}
		row, err := q.LockPlatformPerson(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		person = gen.GetPlatformPersonRow(row)
		if id == actor.ID {
			return forbidden("You cannot sign in as your own account.")
		}
		if person.IsPlatformAdmin {
			return forbidden("You cannot sign in as a super user.")
		}
		return audit(ctx, q, actor, AuditImpersonateStart, map[string]any{
			"identityId": id,
			"email":      person.Email,
			"phone":      person.Phone,
			"status":     person.Status,
			"expiresAt":  expiresAt.Format(time.RFC3339),
		})
	})
	if err != nil {
		return gen.GetPlatformPersonRow{}, time.Time{}, err
	}
	s.emailImpersonationStarted(ctx, actor, person)
	return person, expiresAt, nil
}

// EndImpersonation verifies the Superuser is still active and writes the end-impersonation
// audit row.
func (s *Service) EndImpersonation(ctx context.Context, actor Actor, targetID uuid.UUID) error {
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		imp, err := q.GetPlatformPerson(ctx, actor.ID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (imp.Status != "active" || !imp.IsPlatformAdmin)) {
			return forbidden("Only an active super user can return to their account.")
		} else if err != nil {
			return err
		}
		detail := map[string]any{"identityId": targetID}
		if target, err := q.GetPlatformPerson(ctx, targetID); err == nil {
			detail["email"] = target.Email
			detail["phone"] = target.Phone
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return audit(ctx, q, actor, AuditImpersonateEnd, detail)
	})
}

func (s *Service) end(ctx context.Context, id uuid.UUID, keep string) error {
	if s.endSessions == nil {
		return nil
	}
	return s.endSessions(ctx, id, keep)
}

// emailImpersonationStarted tells the person when a Superuser signs in as their account.
// Skips accounts with no email address (phone-only accounts) without failing.
func (s *Service) emailImpersonationStarted(ctx context.Context, actor Actor, p gen.GetPlatformPersonRow) {
	if s.mailer == nil || strings.TrimSpace(p.Email) == "" {
		return
	}
	who := strings.TrimSpace(actor.Name)
	if who == "" {
		who = actor.Email
	} else if actor.Email != "" && who != actor.Email {
		who = who + " (" + actor.Email + ")"
	}
	htmlBody, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: "A PierKeeper super user signed in as your account to help you.",
		Heading:   "A PierKeeper super user signed in as you",
		Body: []string{
			"Hello " + PersonName(p.DisplayName, p.Email, p.Phone) + ",",
			who + " signed in as your PierKeeper account to help resolve a problem.",
			"This access lasts up to one hour, or until they return to their account.",
			"If you did not expect this, reset your password now with the button below.",
		},
		Button: &email.Button{Text: "Reset your password", URL: s.baseURL + "/reset"},
	})
	if _, err := s.mailer.Send(ctx, auth.Email{
		To:       p.Email,
		Subject:  "A PierKeeper super user signed in as your account",
		TextBody: text,
		HTMLBody: htmlBody,
	}); err != nil {
		slog.ErrorContext(ctx, "compliance: impersonation notice email failed", "identity", p.ID, "err", err)
	}
}

// emailPasswordChanged tells the person that the password changed. Best effort: a failed send
// is logged, and the change stays.
func (s *Service) emailPasswordChanged(ctx context.Context, p gen.GetPlatformPersonRow, self bool) {
	if s.mailer == nil || strings.TrimSpace(p.Email) == "" {
		return
	}
	who := "A PierKeeper super user set a new password for your account."
	if self {
		who = "You set a new password for your account in the PierKeeper console."
	}
	htmlBody, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: "The password of your PierKeeper account changed.",
		Heading:   "Your password changed",
		Body: []string{
			"Hello " + PersonName(p.DisplayName, p.Email, p.Phone) + ",",
			who + " PierKeeper signed you out on your other devices. This email does not hold the password.",
			"If you did not expect this change, reset your password now with the button below.",
		},
		Button: &email.Button{Text: "Reset your password", URL: s.baseURL + "/reset"},
	})
	if _, err := s.mailer.Send(ctx, auth.Email{To: p.Email, Subject: "Your PierKeeper password changed", TextBody: text, HTMLBody: htmlBody}); err != nil {
		slog.Warn("compliance: password changed email failed", "identity", p.ID, "err", err)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
