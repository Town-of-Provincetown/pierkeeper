package vessels

import (
	"context"
	"errors"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrCustomerUnavailable = errors.New("Choose an active customer at this municipality.")

// CreateForAdmin creates a vessel for an active customer, or with an unknown owner when memberID is nil.
// It atomically writes the vessel, its explicit town registration,
// the staff audit row and live activity. A membership from another town never resolves through RLS.
func (s *Service) CreateForAdmin(ctx context.Context, tid uuid.UUID, memberID *uuid.UUID, actor Actor, in VesselWrite) (TenantVessel, error) {
	var out TenantVessel
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		owner := uuid.Nil
		if memberID != nil {
			customer, err := q.GetUserByID(ctx, *memberID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrCustomerUnavailable
			}
			if err != nil {
				return err
			}
			if customer.Status != "active" || customer.IdentityID == uuid.Nil {
				return ErrCustomerUnavailable
			}
			owner = customer.IdentityID
		}
		// The active catalog is town-scoped. Inactive types remain readable for old vessels only.
		vt, err := q.GetVesselType(ctx, in.VesselTypeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrVesselTypeUnknown
		}
		if err != nil {
			return err
		}
		if !vt.Active {
			return ErrVesselTypeUnknown
		}
		if memberID != nil && in.InsurancePolicyID != nil {
			// Staff can select only policies already visible here, never the customer's private fleet elsewhere.
			visible, err := q.ListInsuranceUsedAtTenantForIdentity(ctx, pgUUID(owner))
			if err != nil {
				return err
			}
			found := false
			for _, p := range visible {
				if p.ID == *in.InsurancePolicyID && !p.RemovedAt.Valid {
					found = true
				}
			}
			if !found {
				return ErrInvalidInsurance
			}
		}
		schema, _, err := s.typeSchemaForVessel(ctx, q, in.VesselTypeID)
		if err != nil {
			return err
		}
		for _, f := range schema {
			if memberID == nil || f.Type != "document" {
				continue
			}
			for _, ref := range fields.DocumentIDs(in.FieldValues[f.Key]) {
				docID, err := uuid.Parse(ref)
				if err != nil {
					return &ValidationError{Field: "field." + f.Key, Message: "Choose a document uploaded for this customer."}
				}
				doc, err := q.GetDocument(ctx, docID)
				if errors.Is(err, pgx.ErrNoRows) {
					return &ValidationError{Field: "field." + f.Key, Message: "Choose a document uploaded for this customer."}
				}
				if err != nil {
					return err
				}
				if doc.IdentityID != owner || doc.RemovedAt.Valid || !doc.TenantID.Valid || uuid.UUID(doc.TenantID.Bytes) != tid {
					return &ValidationError{Field: "field." + f.Key, Message: "Choose a document uploaded for this customer."}
				}
			}
		}
		in.Name = strings.TrimSpace(in.Name)
		id, err := s.createTx(ctx, q, owner, tid, in)
		if err != nil {
			return err
		}
		if err = q.RegisterVesselAtTenant(ctx, gen.RegisterVesselAtTenantParams{TenantID: tid, VesselID: id}); err != nil {
			return err
		}
		out, err = s.tenantVessel(ctx, q, id)
		if err != nil {
			return err
		}
		sentence := "added the vessel " + in.Name + " (owner unknown)"
		if memberID != nil {
			sentence = "added the vessel " + in.Name + " for " + strOr(out.OwnerName, out.OwnerEmail)
		}
		return s.auditVessel(ctx, q, tid, actor, out, "vessel.create", "vessel.added", sentence,
			map[string]any{"vesselId": id, "customerUserId": memberID, "type": out.TypeName, "lengthFt": in.LengthFt})
	})
	return out, err
}
