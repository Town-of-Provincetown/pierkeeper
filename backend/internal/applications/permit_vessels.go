package applications

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

// PermitVessel is one vessel linked to a granted mooring permit.
type PermitVessel struct {
	ID          uuid.UUID  `json:"id"`
	PermitID    uuid.UUID  `json:"permitId"`
	VesselID    uuid.UUID  `json:"vesselId"`
	VesselName  string     `json:"vesselName"`
	VesselType  *string    `json:"vesselType,omitempty"`
	VesselLoaFt *float64   `json:"vesselLoaFt,omitempty"`
	Status      string     `json:"status"`
	IsPrimary   bool       `json:"isPrimary"`
	ReviewNote  string     `json:"reviewNote"`
	CreatedAt   time.Time  `json:"createdAt"`
	ReviewedAt  *time.Time `json:"reviewedAt,omitempty"`
}

var (
	// ErrPermitVesselConflict reports a duplicate active/pending vessel or a non-mooring/inactive permit.
	ErrPermitVesselConflict = errors.New("permit vessel conflict")
	// ErrPermitVesselNotPending reports a state transition attempted on a non-pending link.
	ErrPermitVesselNotPending = errors.New("permit vessel link is not pending approval")
	// ErrPermitVesselNotApproved reports a removal attempted on a non-approved link.
	ErrPermitVesselNotApproved = errors.New("permit vessel link is not approved")
)

// RequestAddPermitVessel creates a pending_approval vessel link on an active mooring permit.
// Both Customers (for their own permit and vessel) and Admins may submit a request; Admin
// approval is always required before the vessel takes effect.
func (s *Service) RequestAddPermitVessel(
	ctx context.Context,
	tenantID, permitID, vesselID, actorUserID uuid.UUID,
	actorIdentityID *uuid.UUID,
	isAdmin bool,
) (PermitVessel, error) {
	var out PermitVessel
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pm, err := q.GetPermitForVesselChange(ctx, permitID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && pm.HolderUserID != actorUserID {
			return ErrNotFound
		}
		if pm.Status != "active" || pm.SpatialMode != "mooring" || !pm.MooringID.Valid {
			return fmt.Errorf("%w: only active mooring permits can link additional vessels", ErrPermitVesselConflict)
		}

		// Verify the vessel exists (and for non-admins, belongs to the caller's identity).
		var vesselName string
		var vesselType string
		var vesselLoa *float64
		if !isAdmin && actorIdentityID != nil {
			v, err := q.GetVesselForIdentity(ctx, gen.GetVesselForIdentityParams{
				ID:         vesselID,
				IdentityID: pgUUID(actorIdentityID),
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			vesselName = v.Name
			vesselType = v.TypeName
			vesselLoa = floatPtrIfPositive(v.LengthFt)
		} else {
			v, err := q.GetVesselForAdmin(ctx, vesselID)
			if errors.Is(err, pgx.ErrNoRows) || v.RemovedAt.Valid {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			vesselName = v.Name
			vesselType = v.TypeName
			vesselLoa = floatPtrIfPositive(v.LengthFt)
		}

		created, err := q.CreatePermitVessel(ctx, gen.CreatePermitVesselParams{
			TenantID:             tenantID,
			PermitID:             permitID,
			VesselID:             vesselID,
			Status:               "pending_approval",
			IsPrimary:            false,
			RequestedByUserID:    pgUUID(&actorUserID),
			RequestedByIdentityID: pgUUID(actorIdentityID),
		})
		if err != nil {
			if pgerr.IsUniqueViolation(err) {
				return fmt.Errorf("%w: this vessel is already linked or pending approval on this permit", ErrPermitVesselConflict)
			}
			return err
		}

		out = PermitVessel{
			ID:          created.ID,
			PermitID:    created.PermitID,
			VesselID:    created.VesselID,
			VesselName:  vesselName,
			VesselType:  strPtrIfNonEmpty(vesselType),
			VesselLoaFt: vesselLoa,
			Status:      created.Status,
			IsPrimary:   created.IsPrimary,
			ReviewNote:  created.ReviewNote,
			CreatedAt:   created.CreatedAt.Time.UTC(),
		}

		actorRole := feed.ActorResident
		actorKind := "applicant"
		if isAdmin {
			actorRole = feed.ActorStaff
			actorKind = "admin"
		}
		if err := recordPermitFeed(ctx, q, tenantID, permitID, "permit.vessel_requested", actorRole, feed.Member(actorUserID),
			func(actor, _ string, p feed.Permit) string {
				return fmt.Sprintf("%s requested to add vessel %s to the %s permit", actor, vesselName, p.TypeName)
			}, map[string]any{"vesselId": vesselID.String(), "vesselName": vesselName}); err != nil {
			return err
		}
		if pm.ApplicationID.Valid {
			if err := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:        tenantID,
				ApplicationID:   uuid.UUID(pm.ApplicationID.Bytes),
				FromStatus:      nil,
				ToStatus:        "permit.vessel_requested",
				ActorUserID:     pgUUID(&actorUserID),
				ActorIdentityID: pgUUID(actorIdentityID),
				ActorKind:       actorKind,
				Note:            fmt.Sprintf("Requested to add vessel %s", vesselName),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// ApprovePermitVessel approves a pending_approval vessel link on a mooring permit,
// validates the resulting largest-vessel swing circle, and updates the mooring.
func (s *Service) ApprovePermitVessel(
	ctx context.Context,
	tenantID, permitID, linkID, adminUserID uuid.UUID,
	adminIdentityID *uuid.UUID,
) (PermitVessel, error) {
	var out PermitVessel
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pm, err := q.GetPermitForVesselChange(ctx, permitID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		link, err := q.GetPermitVessel(ctx, gen.GetPermitVesselParams{ID: linkID, PermitID: permitID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if link.Status != "pending_approval" {
			return ErrPermitVesselNotPending
		}

		approved, err := q.ApprovePermitVessel(ctx, gen.ApprovePermitVesselParams{
			ID:                 linkID,
			PermitID:           permitID,
			ReviewedByUserID:   pgUUID(&adminUserID),
			ReviewedByIdentityID: pgUUID(adminIdentityID),
			ReviewNote:         "",
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPermitVesselNotPending
		}
		if err != nil {
			return err
		}

		if err := syncMooringFromPermitVessels(ctx, q, tenantID, pm); err != nil {
			return err
		}

		out = PermitVessel{
			ID:          approved.ID,
			PermitID:    approved.PermitID,
			VesselID:    approved.VesselID,
			VesselName:  link.VesselName,
			VesselType:  strPtrIfNonEmpty(link.VesselType),
			VesselLoaFt: floatPtrIfPositive(link.VesselLoaFt),
			Status:      approved.Status,
			IsPrimary:   approved.IsPrimary,
			ReviewNote:  approved.ReviewNote,
			CreatedAt:   approved.CreatedAt.Time.UTC(),
		}
		if approved.ReviewedAt.Valid {
			t := approved.ReviewedAt.Time.UTC()
			out.ReviewedAt = &t
		}

		if err := recordPermitFeed(ctx, q, tenantID, permitID, "permit.vessel_approved", feed.ActorStaff, feed.Member(adminUserID),
			func(actor, _ string, p feed.Permit) string {
				return fmt.Sprintf("%s approved vessel %s on the %s permit", actor, link.VesselName, p.TypeName)
			}, map[string]any{"vesselId": link.VesselID.String(), "vesselName": link.VesselName}); err != nil {
			return err
		}
		if pm.ApplicationID.Valid {
			if err := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:        tenantID,
				ApplicationID:   uuid.UUID(pm.ApplicationID.Bytes),
				FromStatus:      nil,
				ToStatus:        "permit.vessel_approved",
				ActorUserID:     pgUUID(&adminUserID),
				ActorIdentityID: pgUUID(adminIdentityID),
				ActorKind:       "admin",
				Note:            fmt.Sprintf("Approved vessel %s", link.VesselName),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// RejectPermitVessel rejects a pending_approval vessel link on a mooring permit.
func (s *Service) RejectPermitVessel(
	ctx context.Context,
	tenantID, permitID, linkID, adminUserID uuid.UUID,
	adminIdentityID *uuid.UUID,
	reviewNote string,
) (PermitVessel, error) {
	var out PermitVessel
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pm, err := q.GetPermitForVesselChange(ctx, permitID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		link, err := q.GetPermitVessel(ctx, gen.GetPermitVesselParams{ID: linkID, PermitID: permitID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if link.Status != "pending_approval" {
			return ErrPermitVesselNotPending
		}

		note := strings.TrimSpace(reviewNote)
		rejected, err := q.RejectPermitVessel(ctx, gen.RejectPermitVesselParams{
			ID:                   linkID,
			PermitID:             permitID,
			ReviewedByUserID:     pgUUID(&adminUserID),
			ReviewedByIdentityID: pgUUID(adminIdentityID),
			ReviewNote:           note,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPermitVesselNotPending
		}
		if err != nil {
			return err
		}

		out = PermitVessel{
			ID:          rejected.ID,
			PermitID:    rejected.PermitID,
			VesselID:    rejected.VesselID,
			VesselName:  link.VesselName,
			VesselType:  strPtrIfNonEmpty(link.VesselType),
			VesselLoaFt: floatPtrIfPositive(link.VesselLoaFt),
			Status:      rejected.Status,
			IsPrimary:   rejected.IsPrimary,
			ReviewNote:  rejected.ReviewNote,
			CreatedAt:   rejected.CreatedAt.Time.UTC(),
		}
		if rejected.ReviewedAt.Valid {
			t := rejected.ReviewedAt.Time.UTC()
			out.ReviewedAt = &t
		}

		if err := recordPermitFeed(ctx, q, tenantID, permitID, "permit.vessel_rejected", feed.ActorStaff, feed.Member(adminUserID),
			func(actor, _ string, p feed.Permit) string {
				return fmt.Sprintf("%s rejected vessel %s on the %s permit", actor, link.VesselName, p.TypeName)
			}, map[string]any{"vesselId": link.VesselID.String(), "vesselName": link.VesselName}); err != nil {
			return err
		}
		if pm.ApplicationID.Valid {
			if err := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:        tenantID,
				ApplicationID:   uuid.UUID(pm.ApplicationID.Bytes),
				FromStatus:      nil,
				ToStatus:        "permit.vessel_rejected",
				ActorUserID:     pgUUID(&adminUserID),
				ActorIdentityID: pgUUID(adminIdentityID),
				ActorKind:       "admin",
				Note:            fmt.Sprintf("Rejected vessel %s", link.VesselName),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// RemovePermitVessel removes an approved vessel link and recalculates the mooring's swing
// circle from the remaining largest approved vessel.
func (s *Service) RemovePermitVessel(
	ctx context.Context,
	tenantID, permitID, linkID, adminUserID uuid.UUID,
	adminIdentityID *uuid.UUID,
) error {
	return s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		pm, err := q.GetPermitForVesselChange(ctx, permitID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		link, err := q.GetPermitVessel(ctx, gen.GetPermitVesselParams{ID: linkID, PermitID: permitID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if link.Status != "approved" {
			return ErrPermitVesselNotApproved
		}

		if _, err := q.RemovePermitVessel(ctx, gen.RemovePermitVesselParams{
			ID:       linkID,
			PermitID: permitID,
		}); errors.Is(err, pgx.ErrNoRows) {
			return ErrPermitVesselNotApproved
		} else if err != nil {
			return err
		}

		if err := syncMooringFromPermitVessels(ctx, q, tenantID, pm); err != nil {
			return err
		}

		if err := recordPermitFeed(ctx, q, tenantID, permitID, "permit.vessel_removed", feed.ActorStaff, feed.Member(adminUserID),
			func(actor, _ string, p feed.Permit) string {
				return fmt.Sprintf("%s removed vessel %s from the %s permit", actor, link.VesselName, p.TypeName)
			}, map[string]any{"vesselId": link.VesselID.String(), "vesselName": link.VesselName}); err != nil {
			return err
		}
		if pm.ApplicationID.Valid {
			if err := q.InsertApplicationEvent(ctx, gen.InsertApplicationEventParams{
				TenantID:        tenantID,
				ApplicationID:   uuid.UUID(pm.ApplicationID.Bytes),
				FromStatus:      nil,
				ToStatus:        "permit.vessel_removed",
				ActorUserID:     pgUUID(&adminUserID),
				ActorIdentityID: pgUUID(adminIdentityID),
				ActorKind:       "admin",
				Note:            fmt.Sprintf("Removed vessel %s", link.VesselName),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func syncMooringFromPermitVessels(ctx context.Context, q *gen.Queries, tenantID uuid.UUID, pm gen.GetPermitForVesselChangeRow) error {
	if !pm.MooringID.Valid {
		return nil
	}
	mooringID := pm.MooringID.Bytes
	stats, err := q.GetPermitApprovedMaxVessel(ctx, pm.ID)
	if err != nil {
		return err
	}
	if stats.ApprovedCount == 0 {
		return q.UpdateMooringForPermitVessels(ctx, gen.UpdateMooringForPermitVesselsParams{
			ID: mooringID,
		})
	}
	largest, err := q.GetLargestApprovedPermitVessel(ctx, pm.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	var radiusPtr *float64
	var loaPtr *float64
	if stats.MaxLoaFt > 0 {
		loa := stats.MaxLoaFt
		loaPtr = &loa
		r := spatial.SwingRadiusM(loa, tenantAllowanceM(ctx, q, tenantID))
		radiusPtr = &r
		if pm.MooringGeomJson != "" {
			vr, err := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
				Point:            pm.MooringGeomJson,
				CandidateRadius:  r,
				CandidateDraftM:  spatial.DefaultDraftMetersFromLoaFt(loa),
				ExcludeMooringID: pm.MooringID,
			})
			if err != nil {
				return err
			}
			reasons := spatial.ReasonsFor(vr.InMooringField, vr.InRestricted, vr.TooClose, vr.TooShallow)
			if len(reasons) > 0 {
				return ErrInvalidPlacement{Reasons: reasons}
			}
		}
	}
	vType := largest.VesselType
	return q.UpdateMooringForPermitVessels(ctx, gen.UpdateMooringForPermitVesselsParams{
		ID:              mooringID,
		ReservedRadiusM: radiusPtr,
		VesselLoaFt:     loaPtr,
		VesselName:      largest.Name,
		VesselType:      vType,
	})
}

func strPtrIfNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func floatPtrIfPositive(v float64) *float64 {
	if v <= 0 {
		return nil
	}
	return &v
}
