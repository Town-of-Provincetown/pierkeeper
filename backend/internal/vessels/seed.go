package vessels

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// SeedDefaults inserts the built-in vessel types + their default field schemas for a
// tenant. Idempotent: no-op if the tenant already has any vessel types. RLS-scoped.
func (s *Service) SeedDefaults(ctx context.Context, tid uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.CountVesselTypes(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		for ti, t := range defaultTypes {
			typeID, err := q.InsertVesselType(ctx, gen.InsertVesselTypeParams{
				TenantID: tid, Name: t.Name, Slug: t.Slug, Position: int32(ti), BuiltIn: true,
				InsuranceShow: t.InsuranceShow, InsuranceRequired: t.InsuranceRequired,
			})
			if err != nil {
				return err
			}
			for fi, f := range t.Fields {
				cf, ok := catalogLookup(f.Key)
				if !ok {
					continue
				}
				opts, _ := json.Marshal(cf.Options)
				if cf.Options == nil {
					opts = []byte("[]")
				}
				req, commercialOnly := mapSeedRequirement(f.Requirement)
				if err := q.InsertVesselTypeField(ctx, gen.InsertVesselTypeFieldParams{
					TenantID: tid, VesselTypeID: typeID, FieldKey: f.Key, Label: cf.Label, FieldType: cf.Type,
					Show: f.Show, Requirement: req, RequiredCommercialOnly: commercialOnly,
					Options: opts, Config: []byte("{}"), Position: int32(fi), BuiltIn: true,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
