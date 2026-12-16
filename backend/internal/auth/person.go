package auth

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
)

// PersonError refuses a request to create a person. Status is the HTTP status (400 or 409).
// Field names the input to blame. Message is safe to show.
type PersonError struct {
	Status  int
	Field   string
	Message string
	// ExistingID is the record in this town that already has the email (409 on "email").
	ExistingID uuid.UUID
}

func (e *PersonError) Error() string { return e.Message }

func personBad(field, msg string) error { return &PersonError{Status: 400, Field: field, Message: msg} }

// PersonInput is what a town admin types to add a person. Phone and Email are raw text.
type PersonInput struct {
	DisplayName         string
	Email               string
	Phone               string
	AllowDuplicatePhone bool // add the person although another record here has this phone
	SendSetPasswordLink bool // email a set-password link when an email is given
}

// PersonResult is the person that CreatePerson made or found.
type PersonResult struct {
	ID              uuid.UUID
	DisplayName     string
	Email           string // "" when the person has no email
	Phone           string // E.164, "" when the person has no phone
	Role            string
	Status          string
	EmailVerified   bool
	ExistingAccount bool // the email already had an account in another town; the record here is new
	Created         bool // this call made the record in this town
	Invite          InviteState
}

// CreatePerson adds a person to the town tid in ONE tenant transaction: it finds or creates the
// account (by email), creates the town record, runs setAccount for a new record (the account
// settings), and writes the audit row and the Logbook row. The person gets no password and
// cannot sign in until an email is added and claimed. A person with an existing email keeps
// the stored name and phone; no data of another town comes back. setAccount may be nil. After
// the commit, a set-password email goes out when asked, the person has an email and no password.
func (s *Service) CreatePerson(ctx context.Context, actor *Identity, tid uuid.UUID, base string, in PersonInput,
	setAccount func(ctx context.Context, q *gen.Queries, member uuid.UUID) error) (PersonResult, error) {
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		return PersonResult{}, personBad("displayName", "Enter the name of the person.")
	}
	rawEmail, rawPhone := strings.TrimSpace(in.Email), strings.TrimSpace(in.Phone)
	if rawEmail == "" && rawPhone == "" {
		return PersonResult{}, personBad("phone", "Enter a phone number or an email address.")
	}
	var e164 string
	if rawPhone != "" {
		p, err := phone.Normalize(rawPhone)
		if err != nil {
			return PersonResult{}, personBad("phone", err.Error())
		}
		e164 = p
	}
	var addr string
	if rawEmail != "" {
		a, err := parseEmail(rawEmail)
		if err != nil {
			return PersonResult{}, err
		}
		addr = a
	}

	var (
		out      PersonResult
		rawToken string
	)
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		identityID, found, e := findOrCreateContactIdentity(ctx, q, addr, e164, name)
		if e != nil {
			return e
		}
		if e164 != "" && !in.AllowDuplicatePhone {
			rows, e := q.GetIdentityByPhoneInTown(ctx, &e164)
			if e != nil {
				return e
			}
			for _, r := range rows {
				if r.IdentityID != identityID {
					who := r.Name
					if who == "" {
						who = phone.Format(e164)
					}
					return &PersonError{Status: 409, Field: "phone", Message: "A person in this town already has this phone number: " +
						who + ". Open that person, or add this one anyway."}
				}
			}
		}
		recordID, created, e := EnsureTownRecordTx(ctx, q, tid, identityID)
		if errors.Is(e, ErrRecordDeactivated) {
			field := "phone"
			if addr != "" {
				field = "email"
			}
			return &PersonError{Status: 409, Field: field, Message: "This person is blocked in this town. Unblock them first."}
		}
		if e != nil {
			return e
		}
		if found && e164 != "" {
			// An existing account keeps its phone; one without a phone gets this one.
			ident, e := q.GetIdentityByID(ctx, identityID)
			if e != nil {
				return e
			}
			if ident.Phone == "" {
				if e := q.SetIdentityPhone(ctx, gen.SetIdentityPhoneParams{ID: identityID, Phone: &e164}); e != nil {
					return e
				}
			}
		}
		if !created && found {
			// The email already has a record in this town. The form's account settings do not
			// apply to it, so say so and change nothing.
			return existingCustomerError(ctx, q, identityID, tid, recordID)
		}
		if created {
			if setAccount != nil {
				if e := setAccount(ctx, q, recordID); e != nil {
					return e
				}
			}
			if e := auditMember(ctx, q, tid, actor, "member.created", recordID, map[string]any{
				"role": RoleUser, "hasEmail": addr != "", "hasPhone": e164 != "", "existingAccount": found,
			}); e != nil {
				return e
			}
		}
		ident, e := q.GetIdentityByID(ctx, identityID)
		if e != nil {
			return e
		}
		out = PersonResult{ID: recordID, Role: RoleUser, Status: "active", ExistingAccount: found, Created: created}
		if created {
			// A record made now shows what the admin typed, never what another town stored.
			out.DisplayName, out.Email, out.Phone = name, addr, e164
		} else {
			out.DisplayName, out.Email, out.Phone = deref(ident.DisplayName), ident.Email, ident.Phone
			out.EmailVerified = ident.EmailVerifiedAt.Valid
			m, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid})
			if e != nil {
				return e
			}
			out.Role, out.Status = m.Role, m.Status
		}
		if created && addr != "" && in.SendSetPasswordLink && ident.PasswordHash == nil {
			raw, e := s.issueIdentityToken(ctx, q, identityID, kindSetPassword)
			if e != nil {
				return e
			}
			rawToken = raw
		}
		invState, e := s.inviteStateForIdentityTx(ctx, q, ident, out.Status)
		if e != nil {
			return e
		}
		out.Invite = invState
		return nil
	})
	if err != nil {
		return PersonResult{}, err
	}
	if rawToken != "" {
		s.email(ctx, &tid, base, addr, kindSetPassword, rawToken)
	}
	return out, nil
}

// findOrCreateContactIdentity finds the account with this email, or makes one with the email
// and phone it was given. It never sets a password. found says the account already existed.
func findOrCreateContactIdentity(ctx context.Context, q *gen.Queries, email, e164, name string) (uuid.UUID, bool, error) {
	if email != "" {
		i, err := q.GetIdentityByEmail(ctx, email)
		if err == nil {
			return i.ID, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, false, err
		}
	}
	c, err := q.CreateIdentity(ctx, gen.CreateIdentityParams{
		Email: ptrOrNil(email), Phone: ptrOrNil(e164), DisplayName: ptrOrNil(name),
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	return c.ID, false, nil
}

// existingCustomerError is the 409 for an email that already has a record in this town. It names
// the person (the name, else the email) and carries the id of the record.
func existingCustomerError(ctx context.Context, q *gen.Queries, identityID, tid, recordID uuid.UUID) error {
	ident, err := q.GetIdentityByID(ctx, identityID)
	if err != nil {
		return err
	}
	who := deref(ident.DisplayName)
	if who == "" {
		who = ident.Email
	}
	msg := who + " is already a customer here. Open their page to change the account."
	if m, e := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid}); e == nil && m.Role != RoleUser {
		msg = who + " is already a person here. Open their page to change the account."
	}
	return &PersonError{Status: 409, Field: "email", Message: msg, ExistingID: recordID}
}

// parseEmail checks an email a town admin typed and returns it in lower case.
func parseEmail(raw string) (string, error) {
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || !strings.Contains(a.Address[strings.LastIndex(a.Address, "@"):], ".") {
		return "", personBad("email", "Enter a valid email address, for example name@example.com.")
	}
	return strings.ToLower(raw), nil
}
