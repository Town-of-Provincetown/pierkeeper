package applications

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

type permitConditions struct {
	Standard string
	Special  string
}

func appendConditionLines(body []string, conds permitConditions) []string {
	body = appendConditionGroup(body, "Standard conditions", conds.Standard)
	body = appendConditionGroup(body, "Special conditions", conds.Special)
	return body
}

func appendConditionGroup(body []string, heading, raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return body
	}
	body = append(body, heading+":")
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		if l := strings.TrimSpace(line); l != "" {
			body = append(body, l)
		}
	}
	return body
}

// sendGrantEmails sends what a grant owes the holder: the "granted" email and, when the grant
// raised a fee, the invoice. When both are due they are ONE email, because the holder views
// the permit and pays its fee on the same page (the permit page's Cost section). Sending them
// apart gave every holder two emails for one event. Either part can be skipped
// (AssignOpts.SkipStatusEmail / SkipInvoiceEmail); a skipped part is not merged in.
// Best-effort, after the commit.
func (s *Service) sendGrantEmails(ctx context.Context, tenantID uuid.UUID, to, typeName, base string, permitID, invoiceID uuid.UUID, conds permitConditions, meta emailMeta, sendStatus, sendInvoice bool) {
	hasInvoice := invoiceID != uuid.Nil && sendInvoice
	switch {
	case sendStatus && hasInvoice:
		if s.sendGrantedWithFee(ctx, tenantID, to, typeName, base, permitID, invoiceID, conds, meta) {
			return
		}
		// Nothing is due on the invoice (or it could not be read): the plain granted email.
		s.sendGrantedStatus(ctx, tenantID, to, typeName, base, permitID, conds, meta)
	case sendStatus:
		s.sendGrantedStatus(ctx, tenantID, to, typeName, base, permitID, conds, meta)
	case hasInvoice:
		_ = s.SendInvoiceEmail(ctx, tenantID, invoiceID, base)
	}
}

// sendGrantedWithFee sends the one email for a grant with a fee due. It reports false (and
// sends nothing) when the invoice has nothing due, so the caller sends the plain granted email.
func (s *Service) sendGrantedWithFee(ctx context.Context, tenantID uuid.UUID, to, typeName, base string, permitID, invoiceID uuid.UUID, conds permitConditions, meta emailMeta) bool {
	if to == "" || permitID == uuid.Nil {
		return false
	}
	inv, err := s.billing.GetInvoiceDetail(ctx, tenantID, invoiceID)
	if err != nil || inv.BalanceCents <= 0 {
		return false
	}
	lines := make([]invoiceEmailLine, 0, len(inv.Charges))
	for _, c := range inv.Charges {
		if c.Status != "void" {
			lines = append(lines, invoiceEmailLine{c.Description, c.AmountCents})
		}
	}
	unclaimed, _ := s.memberUnclaimed(ctx, tenantID, inv.HolderUserID)
	name := typeNameOr(typeName)
	body := appendConditionLines(grantedWithFeeBody(name, inv.Reference, lines, inv.BalanceCents, s.acceptsCards(ctx, tenantID), unclaimed), conds)

	// The permit page shows the permit AND takes the payment. A holder with no password gets a
	// single-use set-password link to it, so that email is not tracked.
	btn := &email.Button{Text: "View your permit and pay", URL: permitLink(base, permitID)}
	track := true
	if unclaimed && s.claimLink != nil {
		if link, e := s.claimLink(ctx, base, to, "/permits/"+permitID.String()); e == nil && link != "" {
			btn = &email.Button{Text: "Set your password and pay", URL: link}
			track = false
		}
	}
	meta.Kind = "status_granted"
	meta.PermitID = &permitID
	meta.InvoiceID = &inv.ID
	meta.RecipientUserID = &inv.HolderUserID
	s.sendMessage(ctx, tenantID, to, "Your "+name+" permit is granted — "+money(inv.BalanceCents)+" due", email.Message{
		Brand: s.brandForTenant(ctx, tenantID), Preheader: body[0], Heading: "Your " + name + " permit is granted",
		Body: body, Button: btn,
	}, meta, track)
	return true
}

// grantedWithFeeBody is the text of the one grant email with a fee due: the news, the invoice
// lines, the total due, and how to pay. Pure, so what it promises is checkable.
func grantedWithFeeBody(name, reference string, lines []invoiceEmailLine, balanceCents int, acceptsCards, unclaimed bool) []string {
	body := []string{"Your " + name + " application has been granted."}
	body = append(body, "Invoice "+reference+":")
	for _, l := range lines {
		body = append(body, l.Description+" — "+money(l.AmountCents))
	}
	body = append(body, "Total due: "+money(balanceCents)+".")
	switch {
	case acceptsCards && unclaimed:
		body = append(body, "Set your password with the button below to see your permit and pay online. The link works once.",
			"You can also pay by check or cash at the harbormaster's office.")
	case acceptsCards:
		body = append(body, "Your permit and its fee are on the same page: open it with the button below to pay online.",
			"You can also pay by check or cash at the harbormaster's office.")
	default:
		body = append(body, "You can pay by check or cash at the harbormaster's office.")
	}
	return body
}
