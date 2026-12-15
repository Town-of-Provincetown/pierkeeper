package applications

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// IssueInput is one in-person issue: the harbormaster signs a customer up for a permit at the
// counter and settles the fee, in one step.
type IssueInput struct {
	// The customer: an existing member (CustomerUserID), or a new one by email (+ name, phone).
	CustomerUserID *uuid.UUID
	Email          string
	Name           string
	Phone          string

	PermitTypeID    uuid.UUID
	FieldValues     map[string]any // the applicant's answers, keyed by field id
	HMValues        map[string]any // the harbormaster-assigned fields, keyed by field id
	InventoryUnitID *uuid.UUID     // an inventory type: the chosen unit
	MooringID       *uuid.UUID     // a mooring type: an existing available mooring, or:
	Point           *string        // a mooring type: a NEW mooring here (GeoJSON Point), validated like an application
	VesselID        *uuid.UUID     // one of the customer's saved vessels, or:
	VesselName      string
	VesselType      string
	VesselLoaFt       *float64
	PermitNumber      string
	SpecialConditions string

	// Payment: "paid" (recorded now with Method + Reference), "invoice" (emailed, pay later),
	// or "waive" (no charge: the fee's invoice is voided).
	Payment   string
	Method    string
	Reference string
}

// IssueResult says what was issued and how the fee was settled.
type IssueResult struct {
	ApplicationID  uuid.UUID
	PermitID       uuid.UUID
	PermitNumber   string
	CustomerUserID uuid.UUID
	NewCustomer    bool
	Conditional    bool       // the customer's required profile is incomplete; they finish it later
	InvoiceID      *uuid.UUID // the fee's invoice (nil for a free permit)
	FeeCents       int
	Payment        string // what happened to the fee: paid | invoice | waived | none
}

// ErrPaymentFailed: the permit was issued, but recording the payment or waiving the fee failed.
// The result is still returned; the harbormaster settles the fee from the invoice.
var ErrPaymentFailed = errors.New("the permit was issued, but the payment was not recorded")

// IssueForCustomer issues a permit for a customer in person: find or create the customer, file
// the application as the harbormaster (Submit with IssuedBy), grant it at once with the permit
// number (a conditional grant when the customer's profile is incomplete), then settle the fee:
// record the payment, leave the invoice to pay online, or waive it. It reuses the ONE apply and
// grant path, so an in-person permit is the same record as any other: application, events,
// permit, invoice, emails.
func (s *Service) IssueForCustomer(ctx context.Context, tenantID, adminID uuid.UUID, base string, in IssueInput) (IssueResult, error) {
	var res IssueResult
	if strings.TrimSpace(in.PermitNumber) == "" {
		return res, ErrPermitNumberRequired
	}
	specialConditions, err := validateSpecialConditions(in.SpecialConditions)
	if err != nil {
		return res, err
	}
	switch in.Payment {
	case "paid":
		switch in.Method {
		case "cash", "check", "other":
		default:
			return res, badField("method", "Choose how the customer paid: cash, check or other.")
		}
	case "invoice", "waive":
	default:
		return res, badField("payment", "Choose how the fee is settled.")
	}

	sub := SubmitInput{
		PermitTypeID:    &in.PermitTypeID,
		FieldValues:     in.FieldValues,
		InventoryUnitID: in.InventoryUnitID,
		MooringID:       in.MooringID,
		VesselID:        in.VesselID,
		VesselName:      strings.TrimSpace(in.VesselName),
		VesselType:      strings.TrimSpace(in.VesselType),
		VesselLoaFt:     in.VesselLoaFt,
		Base:            base,
		IssuedBy:        &adminID,
		Profile:         map[string]any{},
	}
	switch {
	case in.MooringID != nil:
		sub.Kind = KindClaimExisting
	case in.Point != nil:
		sub.Kind, sub.Point = KindPoint, in.Point
	}
	if n := strings.TrimSpace(in.Name); n != "" {
		sub.Profile["full_name"] = n
	}
	if ph := strings.TrimSpace(in.Phone); ph != "" {
		sub.Profile["phone"] = ph
	}
	if in.CustomerUserID != nil {
		sub.AuthedUserID = in.CustomerUserID
	} else {
		email := strings.ToLower(strings.TrimSpace(in.Email))
		if email == "" {
			return res, badField("email", "Choose a customer, or enter the new customer's email.")
		}
		sub.ApplicantEmail = email
		sub.ApplicantName = strings.TrimSpace(in.Name)
	}

	appID, created, err := s.Submit(ctx, tenantID, sub)
	if err != nil {
		return res, err
	}
	res.ApplicationID, res.NewCustomer = appID, created

	// A customer with no password yet (new here, or signed up once and never claimed) gets ONE
	// welcome email instead of the granted and invoice emails: those emails' links would stop at a
	// sign-in page they cannot pass. Someone with a password gets the normal emails.
	unclaimed, err := s.customerUnclaimed(ctx, tenantID, appID)
	if err != nil {
		return res, err
	}

	// Grant now. Conditional is always asked for: a complete profile ignores it, an incomplete
	// one gets a conditional permit instead of a refusal.
	opts := AssignOpts{
		PermitNumber:      strings.TrimSpace(in.PermitNumber),
		Conditional:       true,
		FieldValues:       in.HMValues,
		SpecialConditions: specialConditions,
		SkipInvoiceEmail:  in.Payment != "invoice" || unclaimed,
		SkipStatusEmail:   unclaimed,
		counterIssue:      true,
	}
	if err := s.Assign(ctx, tenantID, appID, adminID, base, "Issued in person", opts); err != nil {
		// The application stays filed; the harbormaster can finish it from the record page.
		return res, err
	}

	// What was issued, and the fee's invoice.
	var typeName, customerEmail string
	var conds permitConditions
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pm, e := q.GetPermitViewByApplicationID(ctx, pgUUID(&appID))
		if e != nil {
			return e
		}
		res.PermitID, res.PermitNumber, res.CustomerUserID, res.Conditional = pm.ID, pm.PermitNumber, pm.HolderUserID, pm.Conditional
		typeName = pm.PermitTypeName
		conds = permitConditions{Standard: pm.StandardConditions, Special: pm.SpecialConditions}
		if pm.HolderEmail != nil {
			customerEmail = *pm.HolderEmail
		}
		charges, e := q.ListChargesForPermitRecord(ctx, gen.ListChargesForPermitRecordParams{PermitID: pgUUID(&pm.ID), ApplicationID: pgUUID(&appID)})
		if e != nil {
			return e
		}
		for _, c := range charges {
			if c.Status == "owed" && c.InvoiceID.Valid {
				id := uuid.UUID(c.InvoiceID.Bytes)
				res.InvoiceID = &id
				res.FeeCents += int(c.AmountCents)
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}

	switch {
	case res.InvoiceID == nil:
		res.Payment = "none"
	case in.Payment == "paid":
		if e := s.billing.RecordInvoicePayment(ctx, tenantID, *res.InvoiceID, in.Method, strings.TrimSpace(in.Reference), adminID, 0); e != nil {
			return res, errors.Join(ErrPaymentFailed, e)
		}
		res.Payment = "paid"
	case in.Payment == "waive":
		if e := s.billing.VoidInvoice(ctx, tenantID, *res.InvoiceID, adminID); e != nil {
			return res, errors.Join(ErrPaymentFailed, e)
		}
		res.Payment = "waived"
	default:
		res.Payment = "invoice"
	}
	if unclaimed {
		s.sendWelcome(ctx, tenantID, base, customerEmail, typeName, res, in.Method, conds)
	}
	return res, nil
}

// customerUnclaimed reports whether the application's applicant has no password yet.
func (s *Service) customerUnclaimed(ctx context.Context, tenantID, appID uuid.UUID) (bool, error) {
	var userID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplication(ctx, appID)
		userID = app.UserID
		return e
	})
	if err != nil {
		return false, err
	}
	return s.memberUnclaimed(ctx, tenantID, userID)
}

// memberUnclaimed reports whether a membership's person has no password yet, so a link that
// stops at sign-in would stop them.
func (s *Service) memberUnclaimed(ctx context.Context, tenantID, membershipID uuid.UUID) (bool, error) {
	var unclaimed bool
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		identityID, e := holderIdentityID(ctx, q, membershipID)
		if e != nil {
			return e
		}
		i, e := q.GetIdentityByID(ctx, identityID)
		if e != nil {
			return e
		}
		unclaimed = i.PasswordHash == nil || *i.PasswordHash == ""
		return nil
	})
	return unclaimed, err
}

// sendWelcome is the ONE email a customer signed up in person gets: what the harbormaster just
// did for them (the permit, and how the fee stands), and a button to set their password. The
// button opens their permit, signed in; the permit page also takes the fee. NOT tracked:
// the link carries a single-use token, and click-tracking would let inbox scanners spend it.
// Best-effort, after the commits.
func (s *Service) sendWelcome(ctx context.Context, tenantID uuid.UUID, base, to, typeName string, res IssueResult, method string, conds permitConditions) {
	if to == "" {
		return
	}
	brand := s.brandForTenant(ctx, tenantID)
	lines := appendConditionLines(welcomeLines(typeName, res, method), conds)
	next := "/permits/" + res.PermitNumber
	if res.PermitNumber == "" {
		next = "/permits/" + res.PermitID.String()
	}
	// The permit page shows the permit and takes its fee (its Cost section), so the button opens
	// it whether or not a fee is waiting.
	var btn *email.Button
	if s.claimLink != nil {
		if link, err := s.claimLink(ctx, base, to, next); err == nil && link != "" {
			label := "Set your password"
			if res.Payment == "invoice" {
				label = "Set your password and pay"
			}
			btn = &email.Button{Text: label, URL: link}
		}
	}
	subject := "Welcome — your " + typeNameOr(typeName) + " permit"
	// Recorded against the permit and its invoice, so the invoice shows it was emailed.
	meta := emailMeta{Kind: "welcome", RecipientUserID: &res.CustomerUserID, ApplicationID: &res.ApplicationID, PermitID: &res.PermitID, InvoiceID: res.InvoiceID}
	s.sendMessage(ctx, tenantID, to, subject, email.Message{
		Brand: brand, Preheader: lines[0], Heading: "Welcome to " + brand.Name, Body: lines, Button: btn,
	}, meta, false)
}

// welcomeLines is the welcome email's text: what was done, how the fee stands, what to do next.
// Pure, so the promises it makes are checkable.
func welcomeLines(typeName string, res IssueResult, method string) []string {
	name := typeNameOr(typeName)
	lines := []string{"The harbormaster set up your account and issued your " + name + " permit #" + res.PermitNumber + "."}
	switch res.Payment {
	case "paid":
		how := ""
		switch method {
		case "cash":
			how = " in cash"
		case "check":
			how = " by check"
		}
		lines = append(lines, "Your "+money(res.FeeCents)+" fee is paid"+how+". Thank you.")
	case "invoice":
		lines = append(lines, "Your "+money(res.FeeCents)+" fee is due. Set your password to pay it online, from your phone if you like.")
	case "waived":
		lines = append(lines, "There is no fee for this permit.")
	}
	if res.Conditional {
		lines = append(lines, "To finalize the permit, complete your profile after you sign in.")
	}
	lines = append(lines, "Set your password to see your permit, pay online, and keep your details up to date. The link works once.")
	return lines
}

// IssueQuote is what the issue form shows before the harbormaster confirms: the fee for this
// type (and boat length, for a per-foot type), and a suggested next permit number.
type IssueQuote struct {
	FeeCents              int
	SuggestedPermitNumber string
}

// QuoteIssue prices a permit type with the ONE pricing rule the grant uses, and suggests the
// number after the type's newest numbered permit.
func (s *Service) QuoteIssue(ctx context.Context, tenantID, permitTypeID uuid.UUID, loaFt float64) (IssueQuote, error) {
	var out IssueQuote
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		info, e := q.GetPermitTypeGrantInfo(ctx, permitTypeID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrInvalidPermitType
		} else if e != nil {
			return e
		}
		out.FeeCents = billing.PermitFeeCents(info.PricingMode, int(info.PriceCents), loaFt, int(info.MinimumChargeCents))
		last, e := q.LastPermitNumberForType(ctx, permitTypeID)
		if e == nil {
			out.SuggestedPermitNumber = NextPermitNumber(last)
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		return nil
	})
	return out, err
}

// QuoteFee prices an ACTIVE permit type for the apply form, with the ONE pricing rule the
// grant uses. An unknown or inactive type is ErrInvalidPermitType.
func (s *Service) QuoteFee(ctx context.Context, tenantID, permitTypeID uuid.UUID, loaFt float64) (int, error) {
	var fee int
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pt, e := q.GetActivePermitType(ctx, permitTypeID)
		if errors.Is(e, pgx.ErrNoRows) || (e == nil && !pt.Active) {
			return ErrInvalidPermitType
		} else if e != nil {
			return e
		}
		info, e := q.GetPermitTypeGrantInfo(ctx, permitTypeID)
		if e != nil {
			return e
		}
		fee = billing.PermitFeeCents(info.PricingMode, int(info.PriceCents), loaFt, int(info.MinimumChargeCents))
		return nil
	})
	return fee, err
}

var trailingDigits = regexp.MustCompile(`^(.*?)(\d+)$`)

// NextPermitNumber suggests the number after `last`: its trailing digits plus one, keeping
// their width ("K-009" → "K-010", "2026-41" → "2026-42"). A number that does not end in digits
// gets no suggestion. It is only a suggestion; the unique index is the guard.
func NextPermitNumber(last string) string {
	m := trailingDigits.FindStringSubmatch(strings.TrimSpace(last))
	if m == nil {
		return ""
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return ""
	}
	next := strconv.Itoa(n + 1)
	if len(next) < len(m[2]) {
		next = strings.Repeat("0", len(m[2])-len(next)) + next
	}
	return m[1] + next
}
