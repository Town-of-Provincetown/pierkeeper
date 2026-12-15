package sales

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The live activity feed. audit maps its action to a feed kind (feed.AuditKind) and writes
// the row in the same tx, so a site makes no second call. sale.record and sale.bill_accounts
// have no mapped kind: RecordSale and BillAccounts write sale.recorded and
// sale.accounts_billed themselves, with the facts the audit detail does not carry.

// staff returns the feed actor of a sales change: the membership when it is one here, and a
// name (the member's name, else the request actor's name, else the email, else "Staff").
func staff(ctx context.Context, q *gen.Queries, actor Actor) (*uuid.UUID, string, error) {
	id, err := feed.MemberHere(ctx, q, actor.UserID)
	if err != nil {
		return nil, "", err
	}
	name, err := feed.Name(ctx, q, id, feed.CtxName(ctx, feed.Or(actor.Email, "Staff")))
	return id, name, err
}

// recordAudit writes the feed row of an audited sales action, when it has a kind.
func recordAudit(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, target *uuid.UUID, detail any) error {
	return feed.Guard(ctx, q, action, func() error { return recordAuditRow(ctx, q, tid, actor, action, target, detail) })
}

// recordAuditRow is the body of recordAudit; recordAudit runs it inside a feed savepoint.
func recordAuditRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, target *uuid.UUID, detail any) error {
	kind, ok := feed.AuditKind(action)
	if !ok {
		return nil
	}
	id, name, err := staff(ctx, q, actor)
	if err != nil {
		return err
	}
	var targetID *uuid.UUID
	targetName := ""
	if target != nil {
		if targetID, err = feed.MemberHere(ctx, q, target); err != nil {
			return err
		}
		if targetName, err = feed.Name(ctx, q, targetID, ""); err != nil {
			return err
		}
	}
	d, _ := detail.(map[string]any)
	summary, link := auditSentence(action, name, feed.Or(targetName, "a customer"), d)
	if targetID != nil && link == "" {
		link = "/admin/users/" + targetID.String()
	}
	fd := map[string]any{"action": action}
	maps.Copy(fd, d)
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: kind, ActorKind: feed.ActorStaff, ActorUserID: id, ActorIdentityID: actor.IdentityID, ActorName: name,
		SubjectUserID: targetID, SubjectName: targetName, Summary: summary, Link: link, Detail: fd,
	})
}

// auditSentence is the feed sentence and link of an audited sales action. Pure.
func auditSentence(action, actor, target string, d map[string]any) (summary, link string) {
	str := func(m map[string]any, k string) string {
		if m == nil {
			return ""
		}
		if s, ok := m[k].(string); ok {
			return s
		}
		return ""
	}
	sub := func(k string) map[string]any {
		if m, ok := d[k].(map[string]any); ok {
			return m
		}
		return nil
	}
	switch action {
	case "product.create":
		return actor + " created the product " + str(d, "name"), "/admin/products"
	case "product.update":
		return actor + " changed the product " + feed.Or(str(sub("to"), "name"), str(sub("from"), "name")), "/admin/products"
	case "product.delete":
		return actor + " deleted the product " + str(d, "name"), "/admin/products"
	case "product.restore":
		return actor + " restored the product " + str(d, "name"), "/admin/products"
	case "sale.void_line":
		amount := ""
		if c, ok := d["amountCents"].(int); ok {
			amount = " (" + feed.Money(c) + ")"
		}
		return actor + " voided the purchase “" + str(d, "description") + "”" + amount + " of " + target, ""
	case "member.account":
		return actor + " changed the account settings of " + target, ""
	}
	return actor + " " + strings.ReplaceAll(action, ".", " "), ""
}

// recordSale writes sale.recorded.
func recordSale(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, res SaleResult, settlement, method string, total int) error {
	return feed.Guard(ctx, q, "sale.recorded", func() error { return recordSaleRow(ctx, q, tid, actor, res, settlement, method, total) })
}

// recordSaleRow is the body of recordSale; recordSale runs it inside a feed savepoint.
func recordSaleRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, res SaleResult, settlement, method string, total int) error {
	id, name, err := staff(ctx, q, actor)
	if err != nil {
		return err
	}
	customer, err := feed.Name(ctx, q, &res.CustomerID, "")
	if err != nil {
		return err
	}
	items := make([]string, 0, len(res.Lines))
	for _, l := range res.Lines {
		items = append(items, l.Description)
	}
	how := " on account"
	switch settlement {
	case SettlePaid:
		how = ", paid by " + feed.Or(method, "cash")
	case SettlePayOnPhone:
		how = ", to pay online"
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorUserID: id, ActorIdentityID: actor.IdentityID, ActorName: name,
		SubjectUserID: feed.Member(res.CustomerID), SubjectName: customer, InvoiceID: res.InvoiceID,
		Summary: fmt.Sprintf("%s sold %s %s (%s)%s", name, feed.Or(customer, "a customer"), strings.Join(items, ", "), feed.Money(total), how),
		Link:    "/admin/users/" + res.CustomerID.String(),
		Detail:  map[string]any{"saleId": res.SaleID, "totalCents": total, "settlement": settlement, "method": method},
	})
}

// recordAccountsBilled writes sale.accounts_billed.
func recordAccountsBilled(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, res BillResult, through string, customerID *uuid.UUID, customerName string) error {
	return feed.Guard(ctx, q, "sale.accounts_billed", func() error {
		return recordAccountsBilledRow(ctx, q, tid, actor, res, through, customerID, customerName)
	})
}

// recordAccountsBilledRow is the body of recordAccountsBilled; recordAccountsBilled runs it inside a feed savepoint.
func recordAccountsBilledRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, res BillResult, through string, customerID *uuid.UUID, customerName string) error {
	id, name, err := staff(ctx, q, actor)
	if err != nil {
		return err
	}
	noun := "invoices"
	if res.Invoices == 1 {
		noun = "invoice"
	}
	ev := feed.Event{
		Kind: "sale.accounts_billed", ActorKind: feed.ActorStaff, ActorUserID: id, ActorIdentityID: actor.IdentityID, ActorName: name,
		Summary: fmt.Sprintf("%s billed %d account %s (%s) through %s", name, res.Invoices, noun, feed.Money(res.TotalCents), through),
		Link:    "/admin/permits?tab=payments",
		Detail:  map[string]any{"invoices": res.Invoices, "customers": res.Customers, "totalCents": res.TotalCents},
	}
	if customerID != nil {
		subject := feed.Member(*customerID)
		ev.SubjectUserID = subject
		ev.SubjectName = customerName
		ev.Summary = fmt.Sprintf("%s billed %s %d account %s (%s) through %s", name, feed.Or(customerName, "a customer"), res.Invoices, noun, feed.Money(res.TotalCents), through)
		ev.Detail["customerUserId"] = *customerID
		if len(res.InvoiceIDs) == 1 {
			invID := res.InvoiceIDs[0]
			ev.InvoiceID = &invID
			ev.Link = "/admin/invoices/" + invID.String()
		} else {
			ev.Link = "/admin/users/" + customerID.String()
		}
	}
	return feed.Record(ctx, q, tid, ev)
}

// purchaseSentence is the feed sentence of an online purchase. Pure.
func purchaseSentence(buyer string, items []string, total int, settlement string) string {
	how := "to pay"
	if settlement == SettleAccount {
		how = "on account"
	}
	return fmt.Sprintf("%s bought %s online (%s, %s)", buyer, strings.Join(items, ", "), feed.Money(total), how)
}

// recordPurchase writes sale.purchased_online: the buyer is the actor (a resident), named now.
// It is written with an explicit actor, not RecordActing: a guest has no request actor, and
// RecordActing would name the system.
func recordPurchase(ctx context.Context, q *gen.Queries, tid uuid.UUID, res SaleResult) error {
	return feed.Guard(ctx, q, "sale.purchased_online", func() error { return recordPurchaseRow(ctx, q, tid, res) })
}

// recordPurchaseRow is the body of recordPurchase; recordPurchase runs it inside a feed savepoint.
func recordPurchaseRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, res SaleResult) error {
	buyer := res.CustomerID
	id, name, err := feed.MemberAndName(ctx, q, &buyer, "A resident")
	if err != nil {
		return err
	}
	items := make([]string, 0, len(res.Lines))
	for _, l := range res.Lines {
		items = append(items, l.Description)
	}
	link := "/admin/users/" + buyer.String()
	if res.InvoiceID != nil {
		link = "/admin/invoices/" + res.InvoiceID.String()
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "sale.purchased_online", ActorKind: feed.ActorResident, ActorUserID: id, ActorName: name,
		SubjectUserID: id, SubjectName: name, InvoiceID: res.InvoiceID,
		Summary: purchaseSentence(name, items, res.TotalCents, res.Settlement),
		Link:    link,
		Detail:  map[string]any{"saleId": res.SaleID, "totalCents": res.TotalCents, "settlement": res.Settlement},
	})
}

// recordPurchaseAbandoned writes sale.purchase_abandoned (minor, the system) when the sweep
// voids an unpaid online purchase.
func recordPurchaseAbandoned(ctx context.Context, q *gen.Queries, tid, holder, invoiceID uuid.UUID, total int) error {
	return feed.Guard(ctx, q, "sale.purchase_abandoned", func() error {
		id, name, err := feed.MemberAndName(ctx, q, &holder, "A resident")
		if err != nil {
			return err
		}
		return feed.Record(ctx, q, tid, feed.Event{
			Kind: "sale.purchase_abandoned", ActorKind: feed.ActorSystem, ActorName: feed.SystemName,
			SubjectUserID: id, SubjectName: name, InvoiceID: &invoiceID,
			Summary: fmt.Sprintf("%s's online purchase of %s was not paid and was voided", name, feed.Money(total)),
			Link:    "/admin/invoices/" + invoiceID.String(),
			Detail:  map[string]any{"totalCents": total},
		})
	})
}

// recordAccountCreatedOnline writes person.account_created for a guest whose account the shop
// made (no password yet), the row apply writes for an anonymous applicant.
func recordAccountCreatedOnline(ctx context.Context, q *gen.Queries, tid, userID uuid.UUID) error {
	return feed.Guard(ctx, q, "person.account_created", func() error {
		name, err := feed.Name(ctx, q, &userID, "a resident")
		if err != nil {
			return err
		}
		return feed.Record(ctx, q, tid, feed.Event{
			Kind: "person.account_created", ActorKind: feed.ActorResident, ActorUserID: &userID, ActorName: name,
			SubjectUserID: &userID, SubjectName: name,
			Summary: "An account was made for " + name + " when they bought online (no password yet)",
			Link:    "/admin/users/" + userID.String(), Detail: map[string]any{"joined": false, "shop": true},
		})
	})
}
