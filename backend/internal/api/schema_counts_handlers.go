package api

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// GetSchemaCounts returns how many records of each kind the authority in the address has. The
// Schema page of the Engine Room shows the numbers in its diagram.
func (s *Server) GetSchemaCounts(ctx context.Context, _ GetSchemaCountsRequestObject) (GetSchemaCountsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	c, err := s.schemaCounts(ctx, tid)
	if err != nil {
		slog.ErrorContext(ctx, "api: count the records for the Schema page", "err", err)
		return nil, err
	}
	return GetSchemaCounts200JSONResponse(c), nil
}

// GetPlatformSchemaCounts returns the same numbers for all authorities together, and the numbers of
// the parts that only Superusers have. RLS hides the records of a town from a query without a town
// scope, so it counts each town in its own scope and adds the numbers. The router lets only a
// Superuser in.
func (s *Server) GetPlatformSchemaCounts(ctx context.Context, _ GetPlatformSchemaCountsRequestObject) (GetPlatformSchemaCountsResponseObject, error) {
	p, err := s.platformSchemaCounts(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "api: count the records for the Schema page of the platform", "err", err)
		return nil, err
	}
	return GetPlatformSchemaCounts200JSONResponse(p), nil
}

func (s *Server) platformSchemaCounts(ctx context.Context) (PlatformSchemaCounts, error) {
	g, err := s.store.Queries().GetPlatformSchemaCounts(ctx)
	if err != nil {
		return PlatformSchemaCounts{}, err
	}
	out := PlatformSchemaCounts{
		Authorities: int(g.Authorities), People: int(g.People), Superusers: int(g.Superusers),
		Organizations: int(g.Organizations), Vessels: int(g.Vessels), TrackerItems: int(g.TrackerItems),
		ComplianceProviders: int(g.ComplianceProviders), ComplianceDevices: int(g.ComplianceDevices),
		ResearchSources: int(g.ResearchSources), ResearchLogos: int(g.ResearchLogos),
	}
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		return PlatformSchemaCounts{}, err
	}
	for _, t := range tenants {
		c, err := s.schemaCounts(ctx, t.ID)
		if err != nil {
			return PlatformSchemaCounts{}, err
		}
		out.Admins += c.Admins
		out.Customers += c.Customers
		out.Moorings += c.Moorings
		out.Areas += c.Areas
		out.Patons += c.Patons
		out.VesselTypes += c.VesselTypes
		out.PermitTypes += c.PermitTypes
		out.Products += c.Products
		out.ApplicationsInReview += c.ApplicationsInReview
		out.WaitlistPlaces += c.WaitlistPlaces
		out.ActivePermits += c.ActivePermits
		out.Sales += c.Sales
		out.ChargesOwed += c.ChargesOwed
		out.OpenInvoices += c.OpenInvoices
		out.Payments += c.Payments
		out.Inspections += c.Inspections
		out.LogEntries += c.LogEntries
		out.Messages += c.Messages
		out.Notices += c.Notices
	}
	return out, nil
}

// schemaCounts counts the records of one town, in the scope of that town.
func (s *Server) schemaCounts(ctx context.Context, tid uuid.UUID) (SchemaCounts, error) {
	var c gen.GetSchemaCountsRow
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) (err error) {
		c, err = q.GetSchemaCounts(ctx)
		return err
	})
	return SchemaCounts{
		People: int(c.People), Admins: int(c.Admins), Customers: int(c.Customers), Organizations: int(c.Organizations),
		Moorings: int(c.Moorings), Areas: int(c.Areas), Vessels: int(c.Vessels), Patons: int(c.Patons),
		VesselTypes: int(c.VesselTypes), PermitTypes: int(c.PermitTypes), Products: int(c.Products),
		ApplicationsInReview: int(c.ApplicationsInReview), WaitlistPlaces: int(c.WaitlistPlaces),
		ActivePermits: int(c.ActivePermits), Sales: int(c.Sales),
		ChargesOwed: int(c.ChargesOwed), OpenInvoices: int(c.OpenInvoices),
		Payments: int(c.Payments), Inspections: int(c.Inspections),
		LogEntries: int(c.LogEntries),
		Messages:   int(c.Messages), Notices: int(c.Notices),
	}, err
}
