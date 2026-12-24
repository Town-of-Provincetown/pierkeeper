package api

import (
	"context"
	"log/slog"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// GetSchemaCounts returns how many records of each kind the authority in the address has. The
// Schema page of the Engine Room shows the numbers in its diagram.
func (s *Server) GetSchemaCounts(ctx context.Context, _ GetSchemaCountsRequestObject) (GetSchemaCountsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	var c gen.GetSchemaCountsRow
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) (err error) {
		c, err = q.GetSchemaCounts(ctx)
		return err
	})
	if err != nil {
		slog.ErrorContext(ctx, "api: count the records for the Schema page", "err", err)
		return nil, err
	}
	return GetSchemaCounts200JSONResponse{
		People: int(c.People), Admins: int(c.Admins), Customers: int(c.Customers), Organizations: int(c.Organizations),
		Moorings: int(c.Moorings), Areas: int(c.Areas), Vessels: int(c.Vessels), Patons: int(c.Patons),
		VesselTypes: int(c.VesselTypes), PermitTypes: int(c.PermitTypes), Products: int(c.Products),
		ApplicationsInReview: int(c.ApplicationsInReview), WaitlistPlaces: int(c.WaitlistPlaces),
		ActivePermits: int(c.ActivePermits), Sales: int(c.Sales),
		ChargesOwed: int(c.ChargesOwed), OpenInvoices: int(c.OpenInvoices),
		Payments: int(c.Payments), Inspections: int(c.Inspections),
		LogEntries: int(c.LogEntries),
		Messages:   int(c.Messages), Notices: int(c.Notices),
	}, nil
}
