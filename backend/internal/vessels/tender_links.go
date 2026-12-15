package vessels

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

const (
	TenderSourceStaffEntry       = "staff_entry"
	TenderSourceApplication      = "application"
	TenderSourceDocumentEvidence = "document_evidence"
	TenderSourceImportMigration  = "import_migration"
	TenderSourceSelfService      = "self_service"

	TenderLinkStatusActive     = "active"
	TenderLinkStatusHistorical = "historical"
	TenderLinkStatusAll        = "all"

	maxTenderSourceRefLen = 200
)

var (
	ErrTenderSelfLink         = errors.New("a vessel cannot be its own tender")
	ErrTenderCycle            = errors.New("this tender link would create a cycle")
	ErrTenderLinkDuplicate    = errors.New("this vessel is already linked as an active tender")
	ErrTenderLinkNotFound     = errors.New("tender link not found")
	ErrTenderLinkAlreadyEnded = errors.New("this tender link has already ended")
	ErrTenderVesselNotFound   = errors.New("tender vessel not found")
)

type TenderLink struct {
	ID                    uuid.UUID
	TenantID              uuid.UUID
	ParentVesselID        uuid.UUID
	ParentVesselName      string
	ParentVesselTypeName  string
	ParentVesselLengthFt  float64
	ParentVesselRemovedAt *time.Time
	TenderVesselID        uuid.UUID
	TenderVesselName      string
	TenderVesselTypeName  string
	TenderVesselLengthFt  float64
	TenderVesselRemovedAt *time.Time
	StartAt               time.Time
	EndAt                 *time.Time
	Active                bool
	SourceKind            string
	SourceRef             *string
	RecordedByIdentityID  *uuid.UUID
	RecordedByUserID      *uuid.UUID
	RecordedAt            time.Time
}

type TenderLinks struct {
	VesselID      uuid.UUID
	Tenders       []TenderLink
	ParentVessels []TenderLink
}

type CreateTenderLinkInput struct {
	ParentVesselID uuid.UUID
	TenderVesselID uuid.UUID
	StartAt        *time.Time
	EndAt          *time.Time
	SourceKind     string
	SourceRef      *string
}

func validTenderSourceKind(kind string) bool {
	switch kind {
	case TenderSourceStaffEntry, TenderSourceApplication, TenderSourceDocumentEvidence, TenderSourceImportMigration, TenderSourceSelfService:
		return true
	default:
		return false
	}
}

func validTenderLinkStatus(status string) bool {
	switch status {
	case TenderLinkStatusActive, TenderLinkStatusHistorical, TenderLinkStatusAll:
		return true
	default:
		return false
	}
}

func tenderLinkActive(startAt time.Time, endAt *time.Time, asOf time.Time) bool {
	if startAt.After(asOf) {
		return false
	}
	return endAt == nil || endAt.After(asOf)
}

func tenderLinkFromFields(
	id, tenantID, parentID uuid.UUID,
	parentName, parentTypeName string,
	parentLengthFt float64,
	parentRemovedAt pgtype.Timestamptz,
	tenderID uuid.UUID,
	tenderName, tenderTypeName string,
	tenderLengthFt float64,
	tenderRemovedAt pgtype.Timestamptz,
	startAt, endAt pgtype.Timestamptz,
	sourceKind string,
	sourceRef *string,
	recordedByIdentityID, recordedByUserID pgtype.UUID,
	recordedAt pgtype.Timestamptz,
	asOf time.Time,
) TenderLink {
	endPtr := fromPgTime(endAt)
	return TenderLink{
		ID:                    id,
		TenantID:              tenantID,
		ParentVesselID:        parentID,
		ParentVesselName:      parentName,
		ParentVesselTypeName:  parentTypeName,
		ParentVesselLengthFt:  parentLengthFt,
		ParentVesselRemovedAt: fromPgTime(parentRemovedAt),
		TenderVesselID:        tenderID,
		TenderVesselName:      tenderName,
		TenderVesselTypeName:  tenderTypeName,
		TenderVesselLengthFt:  tenderLengthFt,
		TenderVesselRemovedAt: fromPgTime(tenderRemovedAt),
		StartAt:               startAt.Time,
		EndAt:                 endPtr,
		Active:                tenderLinkActive(startAt.Time, endPtr, asOf),
		SourceKind:            sourceKind,
		SourceRef:             sourceRef,
		RecordedByIdentityID:  fromPgUUID(recordedByIdentityID),
		RecordedByUserID:      fromPgUUID(recordedByUserID),
		RecordedAt:            recordedAt.Time,
	}
}

func vesselLabel(name, typeName string) string {
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(typeName); trimmed != "" {
		return trimmed
	}
	return "vessel"
}

func cleanTenderSourceRef(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	if !utf8.ValidString(*raw) || strings.ContainsRune(*raw, '\x00') {
		return nil, &ValidationError{Field: "sourceRef", Message: "Source reference contains invalid characters."}
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(trimmed) > maxTenderSourceRefLen {
		return nil, &ValidationError{Field: "sourceRef", Message: "Source reference must be 200 characters or fewer."}
	}
	return &trimmed, nil
}

// ListTenderLinks returns both parent -> tenders and tender -> parent vessels for vesselID
// in the municipality, enforcing tenant_vessel_usage on both endpoints.
func (s *Service) ListTenderLinks(ctx context.Context, tid, vesselID uuid.UUID, status string, asOf *time.Time) (TenderLinks, error) {
	if status == "" {
		status = TenderLinkStatusActive
	}
	if !validTenderLinkStatus(status) {
		return TenderLinks{}, &ValidationError{Field: "status", Message: "Status must be active, historical, or all."}
	}
	evalAt := time.Now().UTC()
	if asOf != nil {
		evalAt = asOf.UTC()
	}
	out := TenderLinks{
		VesselID:      vesselID,
		Tenders:       []TenderLink{},
		ParentVessels: []TenderLink{},
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := s.tenantVessel(ctx, q, vesselID); err != nil {
			return err
		}
		pgAsOf := pgtype.Timestamptz{Time: evalAt, Valid: true}
		parentRows, err := q.ListVesselTenderLinksForParent(ctx, gen.ListVesselTenderLinksForParentParams{
			VesselID: vesselID,
			Status:   status,
			AsOf:     pgAsOf,
		})
		if err != nil {
			return err
		}
		for _, r := range parentRows {
			out.Tenders = append(out.Tenders, tenderLinkFromFields(
				r.ID, r.TenantID, r.ParentVesselID,
				r.ParentVesselName, r.ParentVesselTypeName, r.ParentVesselLengthFt, r.ParentVesselRemovedAt,
				r.TenderVesselID, r.TenderVesselName, r.TenderVesselTypeName, r.TenderVesselLengthFt, r.TenderVesselRemovedAt,
				r.StartAt, r.EndAt, r.SourceKind, r.SourceRef,
				r.RecordedByIdentityID, r.RecordedByUserID, r.RecordedAt, evalAt,
			))
		}
		tenderRows, err := q.ListVesselTenderLinksForTender(ctx, gen.ListVesselTenderLinksForTenderParams{
			VesselID: vesselID,
			Status:   status,
			AsOf:     pgAsOf,
		})
		if err != nil {
			return err
		}
		for _, r := range tenderRows {
			out.ParentVessels = append(out.ParentVessels, tenderLinkFromFields(
				r.ID, r.TenantID, r.ParentVesselID,
				r.ParentVesselName, r.ParentVesselTypeName, r.ParentVesselLengthFt, r.ParentVesselRemovedAt,
				r.TenderVesselID, r.TenderVesselName, r.TenderVesselTypeName, r.TenderVesselLengthFt, r.TenderVesselRemovedAt,
				r.StartAt, r.EndAt, r.SourceKind, r.SourceRef,
				r.RecordedByIdentityID, r.RecordedByUserID, r.RecordedAt, evalAt,
			))
		}
		return nil
	})
	return out, err
}

// CreateTenderLink links tenderVesselID as a tender to parentVesselID inside the town context.
// It authorizes both vessels via tenant_vessel_usage, enforces DAG acyclicity and active uniqueness,
// and records admin audit + Logbook feed entries in the same transaction without touching permits or owners.
func (s *Service) CreateTenderLink(ctx context.Context, tid uuid.UUID, actor Actor, in CreateTenderLinkInput) (TenderLink, error) {
	if in.ParentVesselID == uuid.Nil {
		return TenderLink{}, &ValidationError{Field: "id", Message: "Choose a valid parent vessel."}
	}
	if in.TenderVesselID == uuid.Nil {
		return TenderLink{}, &ValidationError{Field: "tenderVesselId", Message: "Choose a tender vessel."}
	}
	if in.ParentVesselID == in.TenderVesselID {
		return TenderLink{}, ErrTenderSelfLink
	}
	sourceKind := strings.TrimSpace(in.SourceKind)
	if sourceKind == "" {
		sourceKind = TenderSourceStaffEntry
	}
	if !validTenderSourceKind(sourceKind) {
		return TenderLink{}, &ValidationError{Field: "sourceKind", Message: "Choose a valid source kind."}
	}
	sourceRef, err := cleanTenderSourceRef(in.SourceRef)
	if err != nil {
		return TenderLink{}, err
	}
	now := time.Now().UTC()
	var startPG pgtype.Timestamptz
	if in.StartAt != nil {
		t := in.StartAt.UTC()
		startPG = pgtype.Timestamptz{Time: t, Valid: true}
	} else {
		startPG = pgtype.Timestamptz{Time: now, Valid: true}
	}
	var endPG pgtype.Timestamptz
	if in.EndAt != nil {
		t := in.EndAt.UTC()
		if t.Before(startPG.Time) {
			return TenderLink{}, &ValidationError{Field: "endAt", Message: "End date must be on or after start date."}
		}
		endPG = pgtype.Timestamptz{Time: t, Valid: true}
	}

	var out TenderLink
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := q.LockTenantTenderLinks(ctx, tid); err != nil {
			return err
		}
		parent, err := s.tenantVessel(ctx, q, in.ParentVesselID)
		if err != nil {
			return err
		}
		tender, err := s.tenantVessel(ctx, q, in.TenderVesselID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrTenderVesselNotFound
			}
			return err
		}
		if !endPG.Valid {
			dup, err := q.HasActiveTenderLinkPair(ctx, gen.HasActiveTenderLinkPairParams{
				ParentVesselID: in.ParentVesselID,
				TenderVesselID: in.TenderVesselID,
			})
			if err != nil {
				return err
			}
			if dup {
				return ErrTenderLinkDuplicate
			}
		}
		// Reject cycles across active links in this town: adding parent -> tender creates a cycle
		// whenever tender can already reach parent.
		if !endPG.Valid || endPG.Time.After(now) {
			cycle, err := q.TenderLinkPathExists(ctx, gen.TenderLinkPathExistsParams{
				StartVesselID:  in.TenderVesselID,
				TargetVesselID: in.ParentVesselID,
			})
			if err != nil {
				return err
			}
			if cycle {
				return ErrTenderCycle
			}
		}

		linkID, err := q.InsertVesselTenderLink(ctx, gen.InsertVesselTenderLinkParams{
			TenantID:             tid,
			ParentVesselID:       in.ParentVesselID,
			TenderVesselID:       in.TenderVesselID,
			StartAt:              startPG,
			EndAt:                endPG,
			SourceKind:           sourceKind,
			SourceRef:            sourceRef,
			RecordedByIdentityID: toPgUUID(actor.IdentityID),
			RecordedByUserID:     toPgUUID(actor.UserID),
		})
		if err != nil {
			if pgerr.IsUniqueViolation(err) {
				return ErrTenderLinkDuplicate
			}
			return err
		}
		row, err := q.GetVesselTenderLink(ctx, linkID)
		if err != nil {
			return err
		}
		evalAt := time.Now().UTC()
		out = tenderLinkFromFields(
			row.ID, row.TenantID, row.ParentVesselID,
			row.ParentVesselName, row.ParentVesselTypeName, row.ParentVesselLengthFt, row.ParentVesselRemovedAt,
			row.TenderVesselID, row.TenderVesselName, row.TenderVesselTypeName, row.TenderVesselLengthFt, row.TenderVesselRemovedAt,
			row.StartAt, row.EndAt, row.SourceKind, row.SourceRef,
			row.RecordedByIdentityID, row.RecordedByUserID, row.RecordedAt, evalAt,
		)
		detail := map[string]any{
			"linkId":           linkID,
			"parentVesselId":   parent.ID,
			"parentVesselName": parent.Name,
			"tenderVesselId":   tender.ID,
			"tenderVesselName": tender.Name,
			"startAt":          out.StartAt,
			"sourceKind":       out.SourceKind,
		}
		if out.EndAt != nil {
			detail["endAt"] = out.EndAt
		}
		if out.SourceRef != nil {
			detail["sourceRef"] = *out.SourceRef
		}
		sentence := "linked " + vesselLabel(tender.Name, tender.TypeName) + " as a tender to " + vesselLabel(parent.Name, parent.TypeName)
		return s.auditVessel(ctx, q, tid, actor, parent, "vessel.tender_link.add", "vessel.tender_link_added", sentence, detail)
	})
	return out, err
}

// EndTenderLink sets end_at on an active tender link in this town while preserving the historical row.
func (s *Service) EndTenderLink(ctx context.Context, tid uuid.UUID, actor Actor, vesselID, linkID uuid.UUID, endAt *time.Time) (TenderLink, error) {
	if vesselID == uuid.Nil {
		return TenderLink{}, &ValidationError{Field: "id", Message: "Choose a valid vessel."}
	}
	if linkID == uuid.Nil {
		return TenderLink{}, &ValidationError{Field: "linkId", Message: "Choose a valid tender link."}
	}

	var out TenderLink
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := q.LockTenantTenderLinks(ctx, tid); err != nil {
			return err
		}
		if _, err := s.tenantVessel(ctx, q, vesselID); err != nil {
			return err
		}
		row, err := q.GetVesselTenderLink(ctx, linkID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTenderLinkNotFound
		}
		if err != nil {
			return err
		}
		if row.ParentVesselID != vesselID && row.TenderVesselID != vesselID {
			return ErrTenderLinkNotFound
		}
		parent, err := s.tenantVessel(ctx, q, row.ParentVesselID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrTenderLinkNotFound
			}
			return err
		}
		tender, err := s.tenantVessel(ctx, q, row.TenderVesselID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrTenderLinkNotFound
			}
			return err
		}
		if row.EndAt.Valid {
			return ErrTenderLinkAlreadyEnded
		}
		endTime := time.Now().UTC()
		if endAt != nil {
			endTime = endAt.UTC()
		}
		if endTime.Before(row.StartAt.Time) {
			return &ValidationError{Field: "endAt", Message: "End date must be on or after start date."}
		}
		n, err := q.EndVesselTenderLink(ctx, gen.EndVesselTenderLinkParams{
			ID:    linkID,
			EndAt: pgtype.Timestamptz{Time: endTime, Valid: true},
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrTenderLinkAlreadyEnded
		}
		updated, err := q.GetVesselTenderLink(ctx, linkID)
		if err != nil {
			return err
		}
		evalAt := time.Now().UTC()
		out = tenderLinkFromFields(
			updated.ID, updated.TenantID, updated.ParentVesselID,
			updated.ParentVesselName, updated.ParentVesselTypeName, updated.ParentVesselLengthFt, updated.ParentVesselRemovedAt,
			updated.TenderVesselID, updated.TenderVesselName, updated.TenderVesselTypeName, updated.TenderVesselLengthFt, updated.TenderVesselRemovedAt,
			updated.StartAt, updated.EndAt, updated.SourceKind, updated.SourceRef,
			updated.RecordedByIdentityID, updated.RecordedByUserID, updated.RecordedAt, evalAt,
		)
		detail := map[string]any{
			"linkId":           linkID,
			"parentVesselId":   parent.ID,
			"parentVesselName": parent.Name,
			"tenderVesselId":   tender.ID,
			"tenderVesselName": tender.Name,
			"startAt":          out.StartAt,
			"endAt":            out.EndAt,
		}
		sentence := "ended the tender link from " + vesselLabel(tender.Name, tender.TypeName) + " to " + vesselLabel(parent.Name, parent.TypeName)
		return s.auditVessel(ctx, q, tid, actor, parent, "vessel.tender_link.end", "vessel.tender_link_ended", sentence, detail)
	})
	return out, err
}
