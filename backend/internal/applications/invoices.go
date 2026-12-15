package applications

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// invoiceForCharge wraps ONE freshly-raised charge in a fresh system invoice inside
// the caller's tenant tx (finance slice 2: one lifecycle event → one invoice → one
// email post-commit). Returns the invoice id for the post-commit SendInvoiceEmail.
func invoiceForCharge(ctx context.Context, q *gen.Queries, tenantID, holderID, chargeID uuid.UUID, memo string) (uuid.UUID, error) {
	id, _, err := billing.CreateInvoiceTx(ctx, q, tenantID, holderID, []uuid.UUID{chargeID}, memo, nil)
	return id, err
}

// syncVoidedInvoices re-derives the stored status of every invoice whose lines a void
// query just touched (the :many RETURNING invoice_id shape). Nil/absent ids skip.
func syncVoidedInvoices(ctx context.Context, q *gen.Queries, invoiceIDs []pgtype.UUID) error {
	seen := map[uuid.UUID]bool{}
	for _, raw := range invoiceIDs {
		if !raw.Valid {
			continue
		}
		id := uuid.UUID(raw.Bytes)
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := billing.SyncInvoiceStatusTx(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}
