// Package sales is the counter: the products a municipality sells by the unit (ice, bait, a
// pump-out), the sales staff record for a customer, and the customer accounts that collect
// sales to bill later. A sold line is an ordinary charge (kind 'product'), so invoices,
// payments, refunds and the accounting reports work on it unchanged. The invoice EMAIL lives
// in applications.Service.SendInvoice; callers send it after the commit.
package sales

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Service owns products, sales and customer accounts. Every method runs in WithTenantTx.
type Service struct{ store *db.Store }

func NewService(store *db.Store) *Service { return &Service{store: store} }

// Actor is the staff member who made a change: their membership (nil for a platform
// super-admin with no membership here) and their email, for the admin audit log.
type Actor struct {
	UserID     *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// Error refuses a request and says what was wrong. Status is the HTTP status (400, 404 or
// 409); Field names the input, when one is to blame.
type Error struct {
	Status  int
	Field   string
	Message string
}

func (e *Error) Error() string { return e.Message }

func badRequest(field, msg string) *Error {
	return &Error{Status: http.StatusBadRequest, Field: field, Message: msg}
}

func conflict(field, msg string) *Error {
	return &Error{Status: http.StatusConflict, Field: field, Message: msg}
}

func notFound(msg string) *Error { return &Error{Status: http.StatusNotFound, Message: msg} }

// audit writes one admin_audit_log row in the caller's tx (convention #11).
func audit(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, action string, target *uuid.UUID, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID: tid, ActorUserID: pgUUID(actor.UserID), ActorIdentityID: pgUUID(actor.IdentityID),
		ActorEmail: actor.Email, Action: action, TargetUserID: pgUUID(target), Detail: raw,
	}); err != nil {
		return err
	}
	return recordAudit(ctx, q, tid, actor, action, target, detail)
}

// Money renders integer cents as dollars ("$1,234.50").
func Money(cents int) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := fmt.Sprintf("%d", cents/100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("%s$%s.%02d", sign, whole, cents%100)
}

func pgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil || *p == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

func uuidPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func int32Ptr(p *int) *int32 {
	if p == nil {
		return nil
	}
	v := int32(*p)
	return &v
}

func intPtr(p *int32) *int {
	if p == nil {
		return nil
	}
	v := int(*p)
	return &v
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
