package spatial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

const (
	InspectionResultPass      = "pass"
	InspectionResultNeedsWork = "needs_work"
	InspectionResultFail      = "fail"

	InspectionStatusUninspected = "uninspected"

	DepthSourceSurvey  = "survey"
	DepthSourceManual  = "manual"
	DepthSourceUnknown = "unknown"
	DepthDatumMLLW     = "MLLW"

	MooringPhotoKindInspection = "inspection"
	MooringPhotoKindHardware   = "hardware"

	MaxMooringPhotoBytes = 20 << 20
	MaxMooringCaptionLen = 300

	PositionSourceGPS    = "gps"
	PositionSourceSurvey = "survey"
	PositionSourceDive   = "dive"
	PositionSourceManual = "manual"
	PositionSourceOther  = "other"

	MaxBulkInspections        = 200
	BulkInspectionStatusSaved = "saved"
	BulkInspectionStatusError = "error"

	// RoleServicer is the role key reserved for Mooring Servicers (#44).
	// Until #44 adds the role to users_role_check and mooring assignments,
	// callers inject a ServicerAssignmentChecker to authorize assigned moorings.
	RoleServicer = "servicer"

	ftToMeters = 0.3048
)

// ServicerAssignmentChecker reports whether the acting Mooring Servicer is assigned
// to service mooringID within tenantID (#44 integration seam).
type ServicerAssignmentChecker interface {
	IsServicerAssignedToMooring(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error)
}

// ServicerAssignmentFunc adapts a function into a ServicerAssignmentChecker.
type ServicerAssignmentFunc func(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error)

func (f ServicerAssignmentFunc) IsServicerAssignedToMooring(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
	return f(ctx, tenantID, actor, mooringID)
}

var (
	ErrForbidden             = errors.New("forbidden")
	ErrNotMooringHolder      = errors.New("not current mooring holder")
	ErrInspectionNotFound    = errors.New("mooring inspection not found")
	ErrInspectionSuperseded  = errors.New("mooring inspection already superseded")
	ErrPositionCheckNotFound = errors.New("mooring position check not found")
	ErrPositionCheckAdopted  = errors.New("mooring position check already adopted")
	ErrMooringPhotoNotFound    = errors.New("mooring photo not found")
	ErrMooringPhotoTooLarge    = errors.New("mooring photo too large")
	ErrMooringPhotoUnsupported = errors.New("unsupported mooring photo type")
	ErrMooringNoStore          = errors.New("photo storage is not configured")
	ErrBadReportDocument       = errors.New("invalid report document")

	allowedMooringPhotoTypes = map[string]bool{
		"image/jpeg": true,
		"image/png":  true,
		"image/webp": true,
	}
)

// MooringRulesSettings holds the municipality's mooring inspection cadence and
// off-position tolerance from harbor_settings.
type MooringRulesSettings struct {
	MooringInspectionIntervalMonths int     `json:"mooringInspectionIntervalMonths"`
	MooringOffPositionToleranceM    float64 `json:"mooringOffPositionToleranceM"`
}

// MooringInspection is one recorded inspection event on a mooring.
type MooringInspection struct {
	ID                   uuid.UUID  `json:"id"`
	TenantID             uuid.UUID  `json:"tenantId"`
	MooringID            uuid.UUID  `json:"mooringId"`
	InspectedAt          time.Time  `json:"inspectedAt"`
	InspectorName        string     `json:"inspectorName"`
	Result               string     `json:"result"`
	Notes                string     `json:"notes"`
	ReportDocumentID     *uuid.UUID `json:"reportDocumentId,omitempty"`
	RecordedByUserID     *uuid.UUID `json:"recordedByUserId,omitempty"`
	RecordedByIdentityID *uuid.UUID `json:"recordedByIdentityId,omitempty"`
	SupersededAt         *time.Time `json:"supersededAt,omitempty"`
	SupersededByID       *uuid.UUID `json:"supersededById,omitempty"`
	CreatedAt            time.Time  `json:"createdAt"`
	UpdatedAt            time.Time  `json:"updatedAt"`
}

// InspectionSummary reports the active inspection state and due date for a mooring.
type InspectionSummary struct {
	MooringID      uuid.UUID          `json:"mooringId"`
	IntervalMonths int                `json:"intervalMonths"`
	Status         string             `json:"status"`
	Passed         bool               `json:"passed"`
	Compliant      bool               `json:"compliant"`
	Overdue        bool               `json:"overdue"`
	NextDueAt      *time.Time         `json:"nextDueAt,omitempty"`
	Latest         *MooringInspection `json:"latest,omitempty"`
}

// InspectionListResult bundles a mooring's current inspection summary and inspection history.
type InspectionListResult struct {
	Summary     InspectionSummary   `json:"summary"`
	Inspections []MooringInspection `json:"inspections"`
}

// InspectionRecordResult bundles a newly recorded or corrected inspection with the updated summary.
type InspectionRecordResult struct {
	Inspection MooringInspection `json:"inspection"`
	Summary    InspectionSummary `json:"summary"`
}

// CreateInspectionInput validates and creates or corrects a mooring inspection.
type CreateInspectionInput struct {
	InspectedAt      time.Time  `json:"inspectedAt"`
	InspectorName    string     `json:"inspectorName"`
	Result           string     `json:"result"`
	Notes            string     `json:"notes"`
	ReportDocumentID *uuid.UUID `json:"reportDocumentId,omitempty"`
}

// BulkInspectionDefaults holds optional shared values inherited by rows in a bulk inspection batch.
type BulkInspectionDefaults struct {
	InspectedAt      *time.Time
	InspectorName    *string
	Result           *string
	Notes            *string
	ReportDocumentID *uuid.UUID
}

// BulkInspectionItem identifies one mooring in a bulk inspection batch and optional per-mooring overrides.
type BulkInspectionItem struct {
	MooringID             uuid.UUID
	InspectedAt           *time.Time
	InspectorName         *string
	Result                *string
	Notes                 *string
	ReportDocumentID      *uuid.UUID
	ClearReportDocumentID bool
	PreValidationError    *FieldError
}

// BulkInspectionInput carries shared defaults and selected mooring rows for a bulk inspection write.
type BulkInspectionInput struct {
	Defaults *BulkInspectionDefaults
	Items    []BulkInspectionItem
}

// BulkInspectionItemResult reports the outcome for one mooring in a bulk inspection batch.
type BulkInspectionItemResult struct {
	MooringID  uuid.UUID          `json:"mooringId"`
	Status     string             `json:"status"`
	Inspection *MooringInspection `json:"inspection,omitempty"`
	Summary    *InspectionSummary `json:"summary,omitempty"`
	Error      string             `json:"error,omitempty"`
	Field      string             `json:"field,omitempty"`
}

// BulkInspectionResult summarizes all mooring outcomes for a bulk inspection batch.
type BulkInspectionResult struct {
	SavedCount int                        `json:"savedCount"`
	ErrorCount int                        `json:"errorCount"`
	Results    []BulkInspectionItemResult `json:"results"`
}

// PositionCheck records an observed GPS or survey point without moving the mooring.
type PositionCheck struct {
	ID                   uuid.UUID  `json:"id"`
	TenantID             uuid.UUID  `json:"tenantId"`
	MooringID            uuid.UUID  `json:"mooringId"`
	InspectionID         *uuid.UUID `json:"inspectionId,omitempty"`
	ObservedGeomJSON     string     `json:"observedGeom"`
	AccuracyM            *float64   `json:"accuracyM,omitempty"`
	ObservedAt           time.Time  `json:"observedAt"`
	Source               string     `json:"source"`
	DistanceM            float64    `json:"distanceM"`
	ToleranceM           float64    `json:"toleranceM"`
	OffPosition          bool       `json:"offPosition"`
	AdoptedAt            *time.Time `json:"adoptedAt,omitempty"`
	AdoptedByUserID      *uuid.UUID `json:"adoptedByUserId,omitempty"`
	AdoptedByIdentityID  *uuid.UUID `json:"adoptedByIdentityId,omitempty"`
	RecordedByUserID     *uuid.UUID `json:"recordedByUserId,omitempty"`
	RecordedByIdentityID *uuid.UUID `json:"recordedByIdentityId,omitempty"`
	Notes                string     `json:"notes"`
	CreatedAt            time.Time  `json:"createdAt"`
}

// PositionCheckInput holds a field observation for a mooring position check.
type PositionCheckInput struct {
	ObservedGeomJSON string     `json:"observedGeom"`
	AccuracyM        *float64   `json:"accuracyM,omitempty"`
	ObservedAt       *time.Time `json:"observedAt,omitempty"`
	Source           string     `json:"source"`
	InspectionID     *uuid.UUID `json:"inspectionId,omitempty"`
	Notes            string     `json:"notes"`
}

// AdoptPointResult reports the adopted position check, validation check, and updated mooring.
type AdoptPointResult struct {
	Check      PositionCheck    `json:"check"`
	Validation ValidationResult `json:"validation"`
	Mooring    Mooring          `json:"mooring"`
}

// MooringDepthSummary reports surveyed MLLW depth alongside optional manual depth.
type MooringDepthSummary struct {
	MooringID      uuid.UUID `json:"mooringId"`
	DepthM         *float64  `json:"depthM"`
	Source         string    `json:"source"`
	VerticalDatum  string    `json:"verticalDatum"`
	SurveyDepthM          *float64  `json:"surveyDepthM"`
	MeasuredDepthM        *float64  `json:"measuredDepthM"`
	ShallowestSwingDepthM *float64  `json:"shallowestSwingDepthM"`
}

// MooringPhoto represents a physical evidence photo on a mooring.
type MooringPhoto struct {
	ID              uuid.UUID  `json:"id"`
	TenantID        uuid.UUID  `json:"tenantId"`
	MooringID       uuid.UUID  `json:"mooringId"`
	InspectionID    *uuid.UUID `json:"inspectionId,omitempty"`
	Kind            string     `json:"kind"`
	StorageKey      string     `json:"storageKey"`
	ThumbStorageKey string     `json:"thumbStorageKey"`
	ContentType     string     `json:"contentType"`
	SizeBytes       int64      `json:"sizeBytes"`
	Width           int32      `json:"width"`
	Height          int32      `json:"height"`
	Caption         string     `json:"caption"`
	UploadedByName  string     `json:"uploadedByName,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	RemovedAt       *time.Time `json:"removedAt,omitempty"`
}

// AddMooringPhotoInput validates metadata for a newly attached mooring photo.
type AddMooringPhotoInput struct {
	InspectionID    *uuid.UUID `json:"inspectionId,omitempty"`
	Kind            string     `json:"kind"`
	StorageKey      string     `json:"storageKey"`
	ThumbStorageKey string     `json:"thumbStorageKey"`
	ContentType     string     `json:"contentType"`
	SizeBytes       int64      `json:"sizeBytes"`
	Width           int32      `json:"width"`
	Height          int32      `json:"height"`
	Caption         string     `json:"caption"`
}

// UploadMooringPhotoInput validates and stores a multipart mooring photo upload.
type UploadMooringPhotoInput struct {
	InspectionID *uuid.UUID
	Kind         string
	ContentType  string
	Data         []byte
	Caption      string
}

// GetMooringRulesSettings returns inspection interval and off-position tolerance settings.
func (s *Service) GetMooringRulesSettings(ctx context.Context, tid uuid.UUID) (MooringRulesSettings, error) {
	out := MooringRulesSettings{
		MooringInspectionIntervalMonths: DefaultMooringInspectionIntervalMonths,
		MooringOffPositionToleranceM:    DefaultOffPositionToleranceM,
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, err := q.GetHarborSettings(ctx, tid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.MooringInspectionIntervalMonths > 0 {
			out.MooringInspectionIntervalMonths = int(row.MooringInspectionIntervalMonths)
		}
		out.MooringOffPositionToleranceM = row.MooringOffPositionToleranceM
		return nil
	})
	return out, err
}

// UpdateMooringRulesSettings updates inspection cadence and position tolerance (Town Admin only).
func (s *Service) UpdateMooringRulesSettings(
	ctx context.Context,
	tid uuid.UUID,
	actor *auth.Identity,
	intervalMonths int,
	toleranceM float64,
) (MooringRulesSettings, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringRulesSettings{}, ErrForbidden
	}
	if intervalMonths <= 0 || intervalMonths > 120 {
		return MooringRulesSettings{}, invalidMooringField("mooringInspectionIntervalMonths", "must be between 1 and 120 months")
	}
	if math.IsNaN(toleranceM) || math.IsInf(toleranceM, 0) || toleranceM < 0 {
		return MooringRulesSettings{}, invalidMooringField("mooringOffPositionToleranceM", "must be zero or greater")
	}
	out := MooringRulesSettings{
		MooringInspectionIntervalMonths: intervalMonths,
		MooringOffPositionToleranceM:    toleranceM,
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := q.UpdateHarborInspectionSettings(ctx, gen.UpdateHarborInspectionSettingsParams{
			TenantID:                        tid,
			MooringInspectionIntervalMonths: int32(intervalMonths),
			MooringOffPositionToleranceM:    toleranceM,
		}); err != nil {
			return err
		}
		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "harbor.inspection_rules.updated", map[string]any{
			"mooringInspectionIntervalMonths": intervalMonths,
			"mooringOffPositionToleranceM":    toleranceM,
		}); err != nil {
			return err
		}
		return feed.Record(ctx, q, tid, feed.Event{
			Kind:            "setup.harbor",
			ActorKind:       feed.ActorStaff,
			ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
			ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
			Summary:         "updated the mooring inspection rules",
			Link:            "/admin/harbor",
			Detail: map[string]any{
				"mooring_inspection_interval_months": intervalMonths,
				"mooring_off_position_tolerance_m":    toleranceM,
			},
		})
	})
	return out, err
}

// SetMooringMeasuredDepth sets or clears the optional manual measured depth on a mooring (Town Admin only).
func (s *Service) SetMooringMeasuredDepth(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	measuredDepthM *float64,
) error {
	if !isAdminForTenant(actor, tid) {
		return ErrForbidden
	}
	if measuredDepthM != nil && (math.IsNaN(*measuredDepthM) || math.IsInf(*measuredDepthM, 0) || *measuredDepthM < 0) {
		return invalidMooringField("measuredDepthM", "must be zero or greater")
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, err := q.SetMooringMeasuredDepth(ctx, gen.SetMooringMeasuredDepthParams{
			MeasuredDepthM: measuredDepthM,
			ID:             mooringID,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrMooringNotFound
		}
		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		return writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), pgtype.UUID{}, "mooring.measured_depth.updated", map[string]any{
			"mooringId":      mooringID.String(),
			"measuredDepthM": measuredDepthM,
		})
	})
}

// CreateMooringInspection validates and inserts an authoritative mooring inspection record.
func (s *Service) CreateMooringInspection(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in CreateInspectionInput,
) (MooringInspection, error) {
	res, err := s.CreateMooringInspectionWithSummary(ctx, tid, mooringID, actor, in)
	if err != nil {
		return MooringInspection{}, err
	}
	return res.Inspection, nil
}

// CreateMooringInspectionWithSummary validates and inserts a mooring inspection and returns the recomputed summary.
func (s *Service) CreateMooringInspectionWithSummary(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in CreateInspectionInput,
) (InspectionRecordResult, error) {
	if !isAdminForTenant(actor, tid) {
		return InspectionRecordResult{}, ErrForbidden
	}
	if err := validateInspectionInput(in); err != nil {
		return InspectionRecordResult{}, err
	}

	var out InspectionRecordResult
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		if in.ReportDocumentID != nil {
			if err := validateReportDocument(ctx, q, tid, actor, mctx, *in.ReportDocumentID); err != nil {
				return err
			}
		}

		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		res, err := recordMooringInspectionInTx(ctx, q, tid, mooringID, actor, actorUserID, actorIdentID, mctx, in, time.Now().UTC(), false)
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	return out, err
}

// BulkCreateMooringInspections validates and saves inspections across selected moorings inside WithTenantTx.
// It supports shared defaults with per-mooring overrides, rejects removed moorings, enforces Town Admin
// or assigned Mooring Servicer (#44) authorization, and saves valid rows even when other moorings fail.
func (s *Service) BulkCreateMooringInspections(
	ctx context.Context,
	tid uuid.UUID,
	actor *auth.Identity,
	in BulkInspectionInput,
) (BulkInspectionResult, error) {
	allowedBatch, err := s.canAttemptBulkInspection(ctx, actor, tid, in.Items)
	if err != nil {
		return BulkInspectionResult{}, err
	}
	if !allowedBatch {
		return BulkInspectionResult{}, ErrForbidden
	}
	if len(in.Items) == 0 {
		return BulkInspectionResult{}, invalidMooringField("items", "Select at least one mooring.")
	}
	if len(in.Items) > MaxBulkInspections {
		return BulkInspectionResult{}, invalidMooringField("items", fmt.Sprintf("Select %d or fewer moorings in one batch.", MaxBulkInspections))
	}
	seen := make(map[uuid.UUID]struct{}, len(in.Items))
	for _, item := range in.Items {
		if item.MooringID == uuid.Nil {
			return BulkInspectionResult{}, invalidMooringField("items", "Choose valid moorings.")
		}
		if _, dup := seen[item.MooringID]; dup {
			return BulkInspectionResult{}, invalidMooringField("items", "Each mooring can appear only once in a batch.")
		}
		seen[item.MooringID] = struct{}{}
	}

	out := BulkInspectionResult{
		Results: make([]BulkInspectionItemResult, 0, len(in.Items)),
	}

	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		now := time.Now().UTC()

		for _, item := range in.Items {
			if item.PreValidationError != nil {
				out.ErrorCount++
				out.Results = append(out.Results, BulkInspectionItemResult{
					MooringID: item.MooringID,
					Status:    BulkInspectionStatusError,
					Error:     item.PreValidationError.Message,
					Field:     item.PreValidationError.Field,
				})
				continue
			}

			resolvedIn, err := resolveBulkInspectionInput(in.Defaults, item)
			if err != nil {
				if fe, ok := errors.AsType[*FieldError](err); ok {
					out.ErrorCount++
					out.Results = append(out.Results, BulkInspectionItemResult{
						MooringID: item.MooringID,
						Status:    BulkInspectionStatusError,
						Error:     fe.Message,
						Field:     fe.Field,
					})
					continue
				}
				return err
			}

			if err := q.BulkInspectionSavepoint(ctx); err != nil {
				return err
			}
			res, itemErr := s.recordBulkInspectionItemInTx(ctx, q, tid, item.MooringID, actor, actorUserID, actorIdentID, resolvedIn, now)
			if itemErr != nil {
				if rerr := q.BulkInspectionRollbackToSavepoint(ctx); rerr != nil {
					return rerr
				}
				if fe, ok := errors.AsType[*FieldError](itemErr); ok {
					out.ErrorCount++
					out.Results = append(out.Results, BulkInspectionItemResult{
						MooringID: item.MooringID,
						Status:    BulkInspectionStatusError,
						Error:     fe.Message,
						Field:     fe.Field,
					})
					continue
				}
				return itemErr
			}
			if err := q.BulkInspectionReleaseSavepoint(ctx); err != nil {
				return err
			}

			inspCopy := res.Inspection
			sumCopy := res.Summary
			out.SavedCount++
			out.Results = append(out.Results, BulkInspectionItemResult{
				MooringID:  item.MooringID,
				Status:     BulkInspectionStatusSaved,
				Inspection: &inspCopy,
				Summary:    &sumCopy,
			})
		}
		return nil
	})
	if err != nil {
		return BulkInspectionResult{}, err
	}
	return out, nil
}

func (s *Service) canAttemptBulkInspection(ctx context.Context, actor *auth.Identity, tid uuid.UUID, items []BulkInspectionItem) (bool, error) {
	if isAdminForTenant(actor, tid) {
		return true, nil
	}
	if actor == nil || actor.IdentityID == uuid.Nil || tid == uuid.Nil {
		return false, nil
	}
	if actor.TenantID != uuid.Nil && actor.TenantID != tid {
		return false, nil
	}
	// Fail closed until a #44 ServicerAssignmentChecker is injected.
	if s.servicerChecker == nil {
		return false, nil
	}
	if isServicerForTenant(actor, tid) {
		return true, nil
	}
	for _, item := range items {
		if item.MooringID == uuid.Nil {
			continue
		}
		assigned, err := s.servicerChecker.IsServicerAssignedToMooring(ctx, tid, actor, item.MooringID)
		if err != nil {
			return false, err
		}
		if assigned {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) recordBulkInspectionItemInTx(
	ctx context.Context,
	q *gen.Queries,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	actorUserID, actorIdentID pgtype.UUID,
	resolvedIn CreateInspectionInput,
	now time.Time,
) (InspectionRecordResult, error) {
	mctx, err := q.GetMooringAccessContext(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
		return InspectionRecordResult{}, &FieldError{
			Field:   "mooringId",
			Message: "We did not find an eligible mooring for this municipality.",
			Cause:   ErrMooringNotFound,
		}
	}
	if err != nil {
		return InspectionRecordResult{}, err
	}
	allowed, err := s.canInspectMooring(ctx, actor, tid, mooringID)
	if err != nil {
		return InspectionRecordResult{}, err
	}
	if !allowed {
		return InspectionRecordResult{}, &FieldError{
			Field:   "mooringId",
			Message: "You do not have permission to inspect this mooring.",
			Cause:   ErrForbidden,
		}
	}
	if mctx.PhysicalState == "removed" || mctx.Status == "removed" {
		return InspectionRecordResult{}, &FieldError{
			Field:   "mooringId",
			Message: "Removed moorings are not eligible for inspection.",
			Cause:   ErrInvalidMooring,
		}
	}
	if resolvedIn.ReportDocumentID != nil {
		if err := validateReportDocument(ctx, q, tid, actor, mctx, *resolvedIn.ReportDocumentID); err != nil {
			return InspectionRecordResult{}, err
		}
	}
	return recordMooringInspectionInTx(ctx, q, tid, mooringID, actor, actorUserID, actorIdentID, mctx, resolvedIn, now, true)
}

func recordMooringInspectionInTx(
	ctx context.Context,
	q *gen.Queries,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	actorUserID, actorIdentID pgtype.UUID,
	mctx gen.GetMooringAccessContextRow,
	in CreateInspectionInput,
	now time.Time,
	bulk bool,
) (InspectionRecordResult, error) {
	row, err := q.InsertMooringInspection(ctx, gen.InsertMooringInspectionParams{
		TenantID:             tid,
		MooringID:            mooringID,
		InspectedAt:          pgtype.Timestamptz{Time: in.InspectedAt.UTC(), Valid: true},
		InspectorName:        strings.TrimSpace(in.InspectorName),
		Result:               in.Result,
		Notes:                strings.TrimSpace(in.Notes),
		ReportDocumentID:     pgUUID(in.ReportDocumentID),
		RecordedByUserID:     actorUserID,
		RecordedByIdentityID: actorIdentID,
	})
	if err != nil {
		return InspectionRecordResult{}, err
	}
	insp := inspectionFromGen(row)
	summary, err := computeInspectionSummaryInTx(ctx, q, tid, mooringID, now)
	if err != nil {
		return InspectionRecordResult{}, err
	}
	out := InspectionRecordResult{
		Inspection: insp,
		Summary:    summary,
	}

	auditDetail := map[string]any{
		"mooringId":     mooringID.String(),
		"inspectionId":  insp.ID.String(),
		"result":        insp.Result,
		"inspectorName": insp.InspectorName,
		"inspectedAt":   insp.InspectedAt.Format(time.RFC3339),
	}
	if bulk {
		auditDetail["bulk"] = true
	}

	subjectUserID := mooringSubjectUserPGUUID(mctx)
	if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.inspection.recorded", auditDetail); err != nil {
		return InspectionRecordResult{}, err
	}

	occurred := insp.InspectedAt
	if err := feed.Guard(ctx, q, "mooring.inspection_recorded", func() error {
		mfeed, err := feed.LoadMooring(ctx, q, mooringID)
		if err != nil {
			return err
		}
		actorName := resolveInspectionFeedActor(ctx, q, actor)
		return feed.Record(ctx, q, tid, feed.Event{
			Kind:            "mooring.inspection_recorded",
			Texts:           []string{insp.Notes},
			ActorKind:       feed.ActorStaff,
			ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
			ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
			ActorName:       actorName,
			SubjectUserID:   mfeed.OwnerUserID,
			SubjectName:     mfeed.OwnerName,
			MooringID:       &mooringID,
			Summary:         fmt.Sprintf("%s recorded a %s inspection on mooring %s", actorName, inspectionResultLabel(insp.Result), mfeed.Label),
			Link:            mfeed.Link(),
			OccurredAt:      &occurred,
			Detail: map[string]any{
				"inspection_id":  insp.ID.String(),
				"result":         insp.Result,
				"inspector_name": insp.InspectorName,
			},
		})
	}); err != nil {
		return InspectionRecordResult{}, err
	}
	return out, nil
}

func resolveBulkInspectionInput(defaults *BulkInspectionDefaults, item BulkInspectionItem) (CreateInspectionInput, error) {
	var resolved CreateInspectionInput
	if item.InspectedAt != nil {
		resolved.InspectedAt = *item.InspectedAt
	} else if defaults != nil && defaults.InspectedAt != nil {
		resolved.InspectedAt = *defaults.InspectedAt
	}
	if item.InspectorName != nil {
		resolved.InspectorName = *item.InspectorName
	} else if defaults != nil && defaults.InspectorName != nil {
		resolved.InspectorName = *defaults.InspectorName
	}
	if item.Result != nil {
		resolved.Result = *item.Result
	} else if defaults != nil && defaults.Result != nil {
		resolved.Result = *defaults.Result
	}
	if item.Notes != nil {
		resolved.Notes = *item.Notes
	} else if defaults != nil && defaults.Notes != nil {
		resolved.Notes = *defaults.Notes
	}
	if item.ClearReportDocumentID && item.ReportDocumentID != nil {
		return CreateInspectionInput{}, &FieldError{
			Field:   "reportDocumentId",
			Message: "Choose whether to set or clear the report document.",
			Cause:   ErrBadReportDocument,
		}
	}
	if !item.ClearReportDocumentID {
		if item.ReportDocumentID != nil {
			id := *item.ReportDocumentID
			resolved.ReportDocumentID = &id
		} else if defaults != nil && defaults.ReportDocumentID != nil {
			id := *defaults.ReportDocumentID
			resolved.ReportDocumentID = &id
		}
	}
	if err := validateInspectionInput(resolved); err != nil {
		return CreateInspectionInput{}, err
	}
	if resolved.ReportDocumentID != nil && *resolved.ReportDocumentID == uuid.Nil {
		return CreateInspectionInput{}, &FieldError{
			Field:   "reportDocumentId",
			Message: "Choose a valid report document for this mooring.",
			Cause:   ErrBadReportDocument,
		}
	}
	return resolved, nil
}

// CorrectMooringInspection supersedes an existing active inspection with a replacement record.
func (s *Service) CorrectMooringInspection(
	ctx context.Context,
	tid, mooringID, priorInspectionID uuid.UUID,
	actor *auth.Identity,
	in CreateInspectionInput,
) (MooringInspection, error) {
	res, err := s.CorrectMooringInspectionWithSummary(ctx, tid, mooringID, priorInspectionID, actor, in)
	if err != nil {
		return MooringInspection{}, err
	}
	return res.Inspection, nil
}

// CorrectMooringInspectionWithSummary supersedes an active inspection and returns the recomputed summary.
func (s *Service) CorrectMooringInspectionWithSummary(
	ctx context.Context,
	tid, mooringID, priorInspectionID uuid.UUID,
	actor *auth.Identity,
	in CreateInspectionInput,
) (InspectionRecordResult, error) {
	if !isAdminForTenant(actor, tid) {
		return InspectionRecordResult{}, ErrForbidden
	}
	if err := validateInspectionInput(in); err != nil {
		return InspectionRecordResult{}, err
	}

	var out InspectionRecordResult
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		prior, err := q.GetMooringInspectionForUpdate(ctx, priorInspectionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInspectionNotFound
		}
		if err != nil {
			return err
		}
		if prior.MooringID != mooringID {
			return ErrInspectionNotFound
		}
		if prior.SupersededAt.Valid {
			return ErrInspectionSuperseded
		}

		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		if in.ReportDocumentID != nil {
			if err := validateReportDocument(ctx, q, tid, actor, mctx, *in.ReportDocumentID); err != nil {
				return err
			}
		}

		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		row, err := q.InsertMooringInspection(ctx, gen.InsertMooringInspectionParams{
			TenantID:             tid,
			MooringID:            mooringID,
			InspectedAt:          pgtype.Timestamptz{Time: in.InspectedAt.UTC(), Valid: true},
			InspectorName:        strings.TrimSpace(in.InspectorName),
			Result:               in.Result,
			Notes:                strings.TrimSpace(in.Notes),
			ReportDocumentID:     pgUUID(in.ReportDocumentID),
			RecordedByUserID:     actorUserID,
			RecordedByIdentityID: actorIdentID,
		})
		if err != nil {
			return err
		}
		if _, err := q.SupersedeMooringInspection(ctx, gen.SupersedeMooringInspectionParams{
			SupersededAt:   pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
			SupersededByID: pgtype.UUID{Bytes: row.ID, Valid: true},
			ID:             prior.ID,
		}); err != nil {
			return err
		}
		insp := inspectionFromGen(row)
		summary, err := computeInspectionSummaryInTx(ctx, q, tid, mooringID, time.Now().UTC())
		if err != nil {
			return err
		}
		out = InspectionRecordResult{
			Inspection: insp,
			Summary:    summary,
		}

		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.inspection.corrected", map[string]any{
			"mooringId":         mooringID.String(),
			"priorInspectionId": prior.ID.String(),
			"newInspectionId":   insp.ID.String(),
			"result":            insp.Result,
		}); err != nil {
			return err
		}

		return feed.Guard(ctx, q, "mooring.inspection_corrected", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, mooringID)
			if err != nil {
				return err
			}
			actorName := resolveInspectionFeedActor(ctx, q, actor)
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.inspection_corrected",
				Texts:           []string{insp.Notes},
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				ActorName:       actorName,
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &mooringID,
				Summary:         fmt.Sprintf("%s corrected an inspection on mooring %s to %s", actorName, mfeed.Label, inspectionResultLabel(insp.Result)),
				Link:            mfeed.Link(),
				Detail: map[string]any{
					"prior_inspection_id": prior.ID.String(),
					"new_inspection_id":   insp.ID.String(),
					"result":              insp.Result,
				},
			})
		})
	})
	return out, err
}

// ListMooringInspections lists inspections for a mooring, optionally including superseded records.
func (s *Service) ListMooringInspections(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	includeSuperseded bool,
) ([]MooringInspection, error) {
	res, err := s.ListMooringInspectionsWithSummary(ctx, tid, mooringID, includeSuperseded, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return res.Inspections, nil
}

// ListMooringInspectionsWithSummary returns a mooring's inspection summary and history in one transaction.
func (s *Service) ListMooringInspectionsWithSummary(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	includeSuperseded bool,
	now time.Time,
) (InspectionListResult, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out InspectionListResult
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		summary, err := computeInspectionSummaryInTx(ctx, q, tid, mooringID, now)
		if err != nil {
			return err
		}
		rows, err := q.ListMooringInspections(ctx, gen.ListMooringInspectionsParams{
			MooringID:         mooringID,
			IncludeSuperseded: includeSuperseded,
		})
		if err != nil {
			return err
		}
		inspections := make([]MooringInspection, 0, len(rows))
		for _, r := range rows {
			inspections = append(inspections, inspectionFromGen(r))
		}
		out = InspectionListResult{
			Summary:     summary,
			Inspections: inspections,
		}
		return nil
	})
	return out, err
}

// GetMooringInspectionSummary computes the current inspection status and due date for a mooring.
func (s *Service) GetMooringInspectionSummary(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	now time.Time,
) (InspectionSummary, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out InspectionSummary
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		summary, err := computeInspectionSummaryInTx(ctx, q, tid, mooringID, now)
		if err != nil {
			return err
		}
		out = summary
		return nil
	})
	return out, err
}

func computeInspectionSummaryInTx(
	ctx context.Context,
	q *gen.Queries,
	tid, mooringID uuid.UUID,
	now time.Time,
) (InspectionSummary, error) {
	intervalMonths := DefaultMooringInspectionIntervalMonths
	if hs, err := q.GetHarborSettings(ctx, tid); err == nil && hs.MooringInspectionIntervalMonths > 0 {
		intervalMonths = int(hs.MooringInspectionIntervalMonths)
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return InspectionSummary{}, err
	}

	out := InspectionSummary{
		MooringID:      mooringID,
		IntervalMonths: intervalMonths,
		Status:         InspectionStatusUninspected,
		Overdue:        true,
	}

	latestRow, err := q.GetLatestActiveMooringInspection(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return InspectionSummary{}, err
	}
	latest := inspectionFromGen(latestRow)
	nextDue := latest.InspectedAt.UTC().AddDate(0, intervalMonths, 0)
	overdue := !now.UTC().Before(nextDue)
	passed := latest.Result == InspectionResultPass
	out.Latest = &latest
	out.NextDueAt = &nextDue
	out.Overdue = overdue
	out.Status = latest.Result
	out.Passed = passed
	out.Compliant = passed && !overdue
	return out, nil
}

// RecordPositionCheck records an observed position check WITHOUT altering the permitted mooring point.
func (s *Service) RecordPositionCheck(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in PositionCheckInput,
) (PositionCheck, error) {
	if !isAdminForTenant(actor, tid) {
		return PositionCheck{}, ErrForbidden
	}
	cleanGeom, err := validateGeoJSONPoint(in.ObservedGeomJSON)
	if err != nil {
		return PositionCheck{}, invalidMooringField("observedGeom", err.Error())
	}
	src := strings.TrimSpace(in.Source)
	switch src {
	case PositionSourceGPS, PositionSourceSurvey, PositionSourceDive, PositionSourceManual, PositionSourceOther:
	default:
		return PositionCheck{}, invalidMooringField("source", "source must be gps, survey, dive, manual, or other")
	}
	if in.AccuracyM != nil && (math.IsNaN(*in.AccuracyM) || math.IsInf(*in.AccuracyM, 0) || *in.AccuracyM < 0) {
		return PositionCheck{}, invalidMooringField("accuracyM", "accuracyM must be zero or greater")
	}
	if hasInvalidText(in.Notes) {
		return PositionCheck{}, invalidMooringField("notes", "Remove invalid characters from the notes.")
	}
	notes := strings.TrimSpace(in.Notes)
	if utf8.RuneCountInString(notes) > 4000 {
		return PositionCheck{}, invalidMooringField("notes", "Keep notes under 4000 characters.")
	}
	now := time.Now().UTC()
	obsAt := now
	if in.ObservedAt != nil {
		if in.ObservedAt.IsZero() {
			return PositionCheck{}, invalidMooringField("observedAt", "Enter a valid observation date.")
		}
		obsAt = in.ObservedAt.UTC()
		if obsAt.After(now) {
			return PositionCheck{}, invalidMooringField("observedAt", "The observation date cannot be in the future.")
		}
	}
	if in.InspectionID != nil && *in.InspectionID == uuid.Nil {
		return PositionCheck{}, invalidMooringField("inspectionId", "Choose a valid inspection for this mooring.")
	}

	var out PositionCheck
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		if in.InspectionID != nil {
			insp, err := q.GetMooringInspection(ctx, *in.InspectionID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrInspectionNotFound
			}
			if err != nil {
				return err
			}
			if insp.MooringID != mooringID {
				return invalidMooringField("inspectionId", "Choose a valid inspection for this mooring.")
			}
		}

		toleranceM := DefaultOffPositionToleranceM
		if hs, err := q.GetHarborSettings(ctx, tid); err == nil {
			toleranceM = hs.MooringOffPositionToleranceM
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		row, err := q.InsertMooringPositionCheck(ctx, gen.InsertMooringPositionCheckParams{
			TenantID:             tid,
			MooringID:            mooringID,
			InspectionID:         pgUUID(in.InspectionID),
			AccuracyM:            in.AccuracyM,
			ObservedAt:           pgtype.Timestamptz{Time: obsAt, Valid: true},
			Source:               src,
			ToleranceM:           toleranceM,
			RecordedByUserID:     actorUserID,
			RecordedByIdentityID: actorIdentID,
			Notes:                notes,
			ObservedGeom:         cleanGeom,
		})
		if err != nil {
			return err
		}
		out = positionCheckFromInsert(row)

		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.position_check.recorded", map[string]any{
			"mooringId":   mooringID.String(),
			"checkId":     out.ID.String(),
			"distanceM":   out.DistanceM,
			"toleranceM":  out.ToleranceM,
			"offPosition": out.OffPosition,
			"source":      out.Source,
		}); err != nil {
			return err
		}

		return feed.Guard(ctx, q, "mooring.position_checked", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, mooringID)
			if err != nil {
				return err
			}
			actorName := resolveInspectionFeedActor(ctx, q, actor)
			summary := fmt.Sprintf("checked the position of mooring %s (%.1f m from permitted)", mfeed.Label, out.DistanceM)
			if out.OffPosition {
				summary = fmt.Sprintf("flagged mooring %s as off position (%.1f m vs %.1f m tolerance)", mfeed.Label, out.DistanceM, out.ToleranceM)
			}
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.position_checked",
				Texts:           []string{notes},
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				ActorName:       actorName,
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &mooringID,
				Summary:         summary,
				Link:            mfeed.Link(),
				OccurredAt:      &obsAt,
				Detail: map[string]any{
					"check_id":     out.ID.String(),
					"distance_m":   out.DistanceM,
					"tolerance_m":  out.ToleranceM,
					"off_position": out.OffPosition,
				},
			})
		})
	})
	return out, err
}

// ListMooringPositionChecks lists recorded position checks for a mooring.
func (s *Service) ListMooringPositionChecks(ctx context.Context, tid, mooringID uuid.UUID) ([]PositionCheck, error) {
	var out []PositionCheck
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		rows, err := q.ListMooringPositionChecks(ctx, mooringID)
		if err != nil {
			return err
		}
		out = make([]PositionCheck, 0, len(rows))
		for _, r := range rows {
			out = append(out, positionCheckFromList(r))
		}
		return nil
	})
	return out, err
}

// AdoptObservedPoint promotes an observed position check onto the mooring's permitted point (Town Admin only).
// It re-runs ValidateMooringPoint inside WithTenantTx, updates moorings.geom only when valid,
// and writes both admin_audit_log and activity_feed entries.
func (s *Service) AdoptObservedPoint(
	ctx context.Context,
	tid, checkID uuid.UUID,
	actor *auth.Identity,
) (AdoptPointResult, error) {
	if !isAdminForTenant(actor, tid) {
		return AdoptPointResult{}, ErrForbidden
	}

	var out AdoptPointResult
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		chk, err := q.GetMooringPositionCheckForUpdate(ctx, checkID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPositionCheckNotFound
		}
		if err != nil {
			return err
		}
		if chk.AdoptedAt.Valid {
			return ErrPositionCheckAdopted
		}

		if _, err := q.LockMooringForUpdate(ctx, chk.MooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}

		mRow, err := q.GetMooring(ctx, chk.MooringID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		mctx, err := q.GetMooringAccessContext(ctx, chk.MooringID)
		if err != nil {
			return err
		}

		defaultRadius := 15.0
		if hs, err := q.GetHarborSettings(ctx, tid); err == nil && hs.DefaultReservedRadiusM > 0 {
			defaultRadius = hs.DefaultReservedRadiusM
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		candidateRadius := defaultRadius
		if mRow.ReservedRadiusM != nil && *mRow.ReservedRadiusM > 0 {
			candidateRadius = *mRow.ReservedRadiusM
		}
		var candidateDraftM float64
		if mctx.ActiveVesselDraftFt != nil && *mctx.ActiveVesselDraftFt > 0 {
			candidateDraftM = *mctx.ActiveVesselDraftFt * ftToMeters
		}

		vrow, err := q.ValidateMooringPoint(ctx, gen.ValidateMooringPointParams{
			CandidateRadius:  candidateRadius,
			ExcludeMooringID: pgtype.UUID{Bytes: chk.MooringID, Valid: true},
			CandidateDraftM:  candidateDraftM,
			Point:            chk.ObservedGeomJson,
		})
		if err != nil {
			return err
		}
		reasons := ReasonsFor(vrow.InMooringField, vrow.InRestricted, vrow.TooClose, vrow.TooShallow)
		val := ValidationResult{
			Valid:     len(reasons) == 0,
			Reasons:   reasons,
			MinDepthM: vrow.MinDepthM,
		}
		if !val.Valid {
			out.Validation = val
			return invalidMooringField("observedGeom", fmt.Sprintf("observed point fails placement validation: %s", strings.Join(reasons, ", ")))
		}

		if err := q.AdoptMooringGeomFromCheck(ctx, chk.ID); err != nil {
			return err
		}

		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		adoptedRow, err := q.AdoptMooringPositionCheck(ctx, gen.AdoptMooringPositionCheckParams{
			AdoptedAt:           pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
			AdoptedByUserID:     actorUserID,
			AdoptedByIdentityID: actorIdentID,
			ID:                  chk.ID,
		})
		if err != nil {
			return err
		}

		updatedMooringRow, err := q.GetMooring(ctx, chk.MooringID)
		if err != nil {
			return err
		}

		out = AdoptPointResult{
			Check:      positionCheckFromAdopt(adoptedRow),
			Validation: val,
			Mooring: Mooring{
				ID:              updatedMooringRow.ID,
				GeomJSON:        updatedMooringRow.GeomJson,
				ReservedRadiusM: updatedMooringRow.ReservedRadiusM,
				Status:          updatedMooringRow.Status,
				PhysicalState:   updatedMooringRow.PhysicalState,
				OwnerUserID:     pgUUIDToStr(updatedMooringRow.OwnerUserID),
				Label:           updatedMooringRow.Label,
				UseClass:        updatedMooringRow.UseClass,
				Season:          updatedMooringRow.Season,
				RatedCapacityFt: updatedMooringRow.RatedCapacityFt,
				TransientUse:    updatedMooringRow.TransientUse,
				MeasuredDepthM:  updatedMooringRow.MeasuredDepthM,
				FieldValues:     unmarshalMooringFieldValues(updatedMooringRow.FieldValues),
			},
		}

		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.position.adopted", map[string]any{
			"mooringId": chk.MooringID.String(),
			"checkId":   chk.ID.String(),
			"distanceM": chk.DistanceM,
			"point":     chk.ObservedGeomJson,
		}); err != nil {
			return err
		}

		return feed.Guard(ctx, q, "mooring.position_adopted", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, chk.MooringID)
			if err != nil {
				return err
			}
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.position_adopted",
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &chk.MooringID,
				Summary:         fmt.Sprintf("adopted the observed position for mooring %s", mfeed.Label),
				Link:            mfeed.Link(),
				Detail: map[string]any{
					"check_id":   chk.ID.String(),
					"distance_m": chk.DistanceM,
				},
			})
		})
	})
	return out, err
}

// GetMooringDepthSummary reads DepthAtPoint as primary surveyed MLLW depth alongside optional manual measured_depth_m.
func (s *Service) GetMooringDepthSummary(ctx context.Context, tid, mooringID uuid.UUID) (MooringDepthSummary, error) {
	m, err := s.GetMooring(ctx, tid, mooringID)
	if err != nil {
		return MooringDepthSummary{}, err
	}
	lng, lat, err := parsePointCoords(m.GeomJSON)
	if err != nil {
		return MooringDepthSummary{}, err
	}
	surveyDepth, err := s.DepthAtPoint(ctx, tid, lng, lat)
	if err != nil {
		return MooringDepthSummary{}, err
	}
	out := MooringDepthSummary{
		MooringID:      mooringID,
		VerticalDatum:  DepthDatumMLLW,
		SurveyDepthM:          surveyDepth,
		MeasuredDepthM:        m.MeasuredDepthM,
		ShallowestSwingDepthM: m.ShallowestSwingDepthM,
		Source:                DepthSourceUnknown,
	}
	if surveyDepth != nil {
		out.DepthM = surveyDepth
		out.Source = DepthSourceSurvey
	} else if m.MeasuredDepthM != nil {
		out.DepthM = m.MeasuredDepthM
		out.Source = DepthSourceManual
	}
	return out, nil
}

// AddMooringPhoto attaches an inspection or hardware photo to a mooring (Town Admin only).
func (s *Service) AddMooringPhoto(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in AddMooringPhotoInput,
) (MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringPhoto{}, ErrForbidden
	}
	if in.Kind != MooringPhotoKindInspection && in.Kind != MooringPhotoKindHardware {
		return MooringPhoto{}, invalidMooringField("kind", "kind must be inspection or hardware")
	}
	if strings.TrimSpace(in.StorageKey) == "" || hasInvalidText(in.StorageKey) {
		return MooringPhoto{}, invalidMooringField("storageKey", "storageKey is required")
	}
	if strings.TrimSpace(in.ContentType) == "" || hasInvalidText(in.ContentType) {
		return MooringPhoto{}, invalidMooringField("contentType", "contentType is required")
	}
	if in.SizeBytes <= 0 {
		return MooringPhoto{}, invalidMooringField("sizeBytes", "sizeBytes must be greater than 0")
	}
	if in.Width <= 0 || in.Height <= 0 {
		return MooringPhoto{}, invalidMooringField("dimensions", "width and height must be greater than 0")
	}
	if in.InspectionID != nil && *in.InspectionID == uuid.Nil {
		return MooringPhoto{}, invalidMooringField("inspectionId", "Choose a valid inspection for this mooring.")
	}
	caption, err := validateMooringPhotoCaption(in.Caption)
	if err != nil {
		return MooringPhoto{}, err
	}
	if hasInvalidText(in.ThumbStorageKey) {
		return MooringPhoto{}, invalidMooringField("thumbStorageKey", "Remove invalid characters from the thumbnail key.")
	}
	thumbKey := strings.TrimSpace(in.ThumbStorageKey)
	if thumbKey == "" {
		thumbKey = strings.TrimSpace(in.StorageKey)
	}
	in.Caption = caption
	in.ThumbStorageKey = thumbKey

	var out MooringPhoto
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, err := insertMooringPhotoInTx(ctx, q, tid, mooringID, actor, in)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// UploadMooringPhoto validates, thumbnails, stores blobs, and inserts a mooring photo (Town Admin only).
// Any failed write removes newly uploaded storage objects so no orphaned blobs remain.
func (s *Service) UploadMooringPhoto(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in UploadMooringPhotoInput,
) (MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringPhoto{}, ErrForbidden
	}
	if s.blob == nil {
		return MooringPhoto{}, ErrMooringNoStore
	}
	if in.Kind != MooringPhotoKindInspection && in.Kind != MooringPhotoKindHardware {
		return MooringPhoto{}, invalidMooringField("kind", "kind must be inspection or hardware")
	}
	if len(in.Data) == 0 {
		return MooringPhoto{}, invalidMooringField("file", "Choose a photo to upload.")
	}
	if int64(len(in.Data)) > MaxMooringPhotoBytes {
		return MooringPhoto{}, ErrMooringPhotoTooLarge
	}
	ct := cleanMooringPhotoContentType(in.ContentType)
	if !allowedMooringPhotoTypes[ct] {
		return MooringPhoto{}, ErrMooringPhotoUnsupported
	}
	caption, err := validateMooringPhotoCaption(in.Caption)
	if err != nil {
		return MooringPhoto{}, err
	}
	if in.InspectionID != nil && *in.InspectionID == uuid.Nil {
		return MooringPhoto{}, invalidMooringField("inspectionId", "Choose a valid inspection for this mooring.")
	}

	th, err := images.Thumbnail(in.Data, ct)
	if err != nil {
		if errors.Is(err, images.ErrTooManyPixels) {
			return MooringPhoto{}, invalidMooringField("file", "That photo has too many pixels. Use a smaller image.")
		}
		return MooringPhoto{}, ErrMooringPhotoUnsupported
	}

	blobID := uuid.New()
	key := fmt.Sprintf("mooring-photos/%s/%s/%s", tid.String(), mooringID.String(), blobID.String())
	tkey := key + ".thumb.jpg"
	if err := s.blob.Put(ctx, key, bytes.NewReader(in.Data), int64(len(in.Data))); err != nil {
		return MooringPhoto{}, err
	}
	if err := s.blob.Put(ctx, tkey, bytes.NewReader(th.JPEG), int64(len(th.JPEG))); err != nil {
		_ = s.blob.Delete(ctx, key)
		return MooringPhoto{}, err
	}

	var out MooringPhoto
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		p, txErr := insertMooringPhotoInTx(ctx, q, tid, mooringID, actor, AddMooringPhotoInput{
			InspectionID:    in.InspectionID,
			Kind:            in.Kind,
			StorageKey:      key,
			ThumbStorageKey: tkey,
			ContentType:     ct,
			SizeBytes:       int64(len(in.Data)),
			Width:           int32(th.Width),
			Height:          int32(th.Height),
			Caption:         caption,
		})
		if txErr != nil {
			return txErr
		}
		out = p
		return nil
	})
	if err != nil {
		_ = s.blob.Delete(ctx, key)
		_ = s.blob.Delete(ctx, tkey)
		return MooringPhoto{}, err
	}
	return out, nil
}

func insertMooringPhotoInTx(
	ctx context.Context,
	q *gen.Queries,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
	in AddMooringPhotoInput,
) (MooringPhoto, error) {
	mctx, err := q.GetMooringAccessContext(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
		return MooringPhoto{}, ErrMooringNotFound
	}
	if err != nil {
		return MooringPhoto{}, err
	}
	if in.InspectionID != nil {
		insp, err := q.GetMooringInspection(ctx, *in.InspectionID)
		if errors.Is(err, pgx.ErrNoRows) {
			return MooringPhoto{}, ErrInspectionNotFound
		}
		if err != nil {
			return MooringPhoto{}, err
		}
		if insp.MooringID != mooringID {
			return MooringPhoto{}, invalidMooringField("inspectionId", "inspection belongs to a different mooring")
		}
	}

	actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
	if err != nil {
		return MooringPhoto{}, err
	}
	actorIdentID := actorIdentityPGUUID(actor)
	row, err := q.InsertMooringPhoto(ctx, gen.InsertMooringPhotoParams{
		TenantID:           tid,
		MooringID:          mooringID,
		InspectionID:       pgUUID(in.InspectionID),
		Kind:               in.Kind,
		UploaderIdentityID: actorIdentID,
		UploaderUserID:     actorUserID,
		StorageKey:         strings.TrimSpace(in.StorageKey),
		ThumbStorageKey:    strings.TrimSpace(in.ThumbStorageKey),
		ContentType:        strings.TrimSpace(in.ContentType),
		SizeBytes:          in.SizeBytes,
		Width:              in.Width,
		Height:             in.Height,
		Caption:            in.Caption,
	})
	if err != nil {
		return MooringPhoto{}, err
	}
	full, err := q.GetMooringPhotoForAdmin(ctx, gen.GetMooringPhotoForAdminParams{
		ID:        row.ID,
		MooringID: mooringID,
	})
	var out MooringPhoto
	if err == nil {
		out = photoFromAdminRow(full)
	} else {
		out = photoFromGen(row, actorDisplayLabel(actor))
	}

	subjectUserID := mooringSubjectUserPGUUID(mctx)
	if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.photo.added", map[string]any{
		"mooringId": mooringID.String(),
		"photoId":   out.ID.String(),
		"kind":      out.Kind,
	}); err != nil {
		return MooringPhoto{}, err
	}

	if err := feed.Guard(ctx, q, "mooring.photo_added", func() error {
		mfeed, err := feed.LoadMooring(ctx, q, mooringID)
		if err != nil {
			return err
		}
		return feed.Record(ctx, q, tid, feed.Event{
			Kind:            "mooring.photo_added",
			ActorKind:       feed.ActorStaff,
			ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
			ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
			SubjectUserID:   mfeed.OwnerUserID,
			SubjectName:     mfeed.OwnerName,
			MooringID:       &mooringID,
			Summary:         fmt.Sprintf("added a %s photo to mooring %s", out.Kind, mfeed.Label),
			Link:            mfeed.Link(),
			Detail: map[string]any{
				"photo_id": out.ID.String(),
				"kind":     out.Kind,
			},
		})
	}); err != nil {
		return MooringPhoto{}, err
	}
	return out, nil
}

func validateMooringPhotoCaption(raw string) (string, error) {
	if hasInvalidText(raw) {
		return "", invalidMooringField("caption", "Remove invalid characters from the caption.")
	}
	caption := strings.TrimSpace(raw)
	if utf8.RuneCountInString(caption) > MaxMooringCaptionLen {
		return "", invalidMooringField("caption", "caption must be 300 characters or fewer")
	}
	return caption, nil
}

func cleanMooringPhotoContentType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct
}

func photoFromAdminRow(r gen.GetMooringPhotoForAdminRow) MooringPhoto {
	return MooringPhoto{
		ID:              r.ID,
		TenantID:        r.TenantID,
		MooringID:       r.MooringID,
		InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
		Kind:            r.Kind,
		StorageKey:      r.StorageKey,
		ThumbStorageKey: r.ThumbStorageKey,
		ContentType:     r.ContentType,
		SizeBytes:       r.SizeBytes,
		Width:           r.Width,
		Height:          r.Height,
		Caption:         r.Caption,
		UploadedByName:  r.UploadedByName,
		CreatedAt:       r.CreatedAt.Time,
	}
}

// ListMooringPhotosForAdmin lists all mooring photos for a Town Admin.
func (s *Service) ListMooringPhotosForAdmin(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
) ([]MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	var out []MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		rows, err := q.ListMooringPhotosForAdmin(ctx, mooringID)
		if err != nil {
			return err
		}
		out = make([]MooringPhoto, 0, len(rows))
		for _, r := range rows {
			out = append(out, MooringPhoto{
				ID:              r.ID,
				TenantID:        r.TenantID,
				MooringID:       r.MooringID,
				InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
				Kind:            r.Kind,
				StorageKey:      r.StorageKey,
				ThumbStorageKey: r.ThumbStorageKey,
				ContentType:     r.ContentType,
				SizeBytes:       r.SizeBytes,
				Width:           r.Width,
				Height:          r.Height,
				Caption:         r.Caption,
				UploadedByName:  r.UploadedByName,
				CreatedAt:       r.CreatedAt.Time,
			})
		}
		return nil
	})
	return out, err
}

// ListArchivedMooringPhotosForAdmin lists soft-deleted mooring photos for a Town Admin.
func (s *Service) ListArchivedMooringPhotosForAdmin(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
) ([]MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	var out []MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		rows, err := q.ListArchivedMooringPhotosForAdmin(ctx, mooringID)
		if err != nil {
			return err
		}
		out = make([]MooringPhoto, 0, len(rows))
		for _, r := range rows {
			out = append(out, MooringPhoto{
				ID:              r.ID,
				TenantID:        r.TenantID,
				MooringID:       r.MooringID,
				InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
				Kind:            r.Kind,
				StorageKey:      r.StorageKey,
				ThumbStorageKey: r.ThumbStorageKey,
				ContentType:     r.ContentType,
				SizeBytes:       r.SizeBytes,
				Width:           r.Width,
				Height:          r.Height,
				Caption:         r.Caption,
				UploadedByName:  r.UploadedByName,
				CreatedAt:       r.CreatedAt.Time,
				RemovedAt:       pgTimestamptzToPtr(r.RemovedAt),
			})
		}
		return nil
	})
	return out, err
}

// ListMooringPhotosForHolder lists inspection and hardware photos visible to the current permit holder
// (or a Town Admin). Non-holders, former holders, and other municipalities are denied.
func (s *Service) ListMooringPhotosForHolder(
	ctx context.Context,
	tid, mooringID uuid.UUID,
	actor *auth.Identity,
) ([]MooringPhoto, error) {
	if actor == nil || actor.IdentityID == uuid.Nil {
		return nil, ErrForbidden
	}
	if isAdminForTenant(actor, tid) {
		return s.ListMooringPhotosForAdmin(ctx, tid, mooringID, actor)
	}
	var out []MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		holderUserID, ok, err := resolveHolderUserID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotMooringHolder
		}
		isHolder, err := q.IsCurrentMooringHolder(ctx, gen.IsCurrentMooringHolderParams{
			MooringID:    pgtype.UUID{Bytes: mooringID, Valid: true},
			HolderUserID: holderUserID,
		})
		if err != nil {
			return err
		}
		if !isHolder {
			return ErrNotMooringHolder
		}
		rows, err := q.ListMooringPhotosForCurrentHolder(ctx, gen.ListMooringPhotosForCurrentHolderParams{
			MooringID:    mooringID,
			HolderUserID: holderUserID,
		})
		if err != nil {
			return err
		}
		out = make([]MooringPhoto, 0, len(rows))
		for _, r := range rows {
			out = append(out, MooringPhoto{
				ID:              r.ID,
				TenantID:        r.TenantID,
				MooringID:       r.MooringID,
				InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
				Kind:            r.Kind,
				StorageKey:      r.StorageKey,
				ThumbStorageKey: r.ThumbStorageKey,
				ContentType:     r.ContentType,
				SizeBytes:       r.SizeBytes,
				Width:           r.Width,
				Height:          r.Height,
				Caption:         r.Caption,
				CreatedAt:       r.CreatedAt.Time,
			})
		}
		return nil
	})
	return out, err
}

// GetMooringPhoto returns one mooring photo to a Town Admin or the current permit holder.
func (s *Service) GetMooringPhoto(
	ctx context.Context,
	tid, mooringID, photoID uuid.UUID,
	actor *auth.Identity,
) (MooringPhoto, error) {
	if actor == nil || actor.IdentityID == uuid.Nil {
		return MooringPhoto{}, ErrForbidden
	}
	var out MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		if isAdminForTenant(actor, tid) {
			r, err := q.GetMooringPhotoForAdmin(ctx, gen.GetMooringPhotoForAdminParams{
				ID:        photoID,
				MooringID: mooringID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrMooringPhotoNotFound
			}
			if err != nil {
				return err
			}
			out = MooringPhoto{
				ID:              r.ID,
				TenantID:        r.TenantID,
				MooringID:       r.MooringID,
				InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
				Kind:            r.Kind,
				StorageKey:      r.StorageKey,
				ThumbStorageKey: r.ThumbStorageKey,
				ContentType:     r.ContentType,
				SizeBytes:       r.SizeBytes,
				Width:           r.Width,
				Height:          r.Height,
				Caption:         r.Caption,
				UploadedByName:  r.UploadedByName,
				CreatedAt:       r.CreatedAt.Time,
			}
			return nil
		}

		holderUserID, ok, err := resolveHolderUserID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotMooringHolder
		}
		isHolder, err := q.IsCurrentMooringHolder(ctx, gen.IsCurrentMooringHolderParams{
			MooringID:    pgtype.UUID{Bytes: mooringID, Valid: true},
			HolderUserID: holderUserID,
		})
		if err != nil {
			return err
		}
		if !isHolder {
			return ErrNotMooringHolder
		}
		r, err := q.GetMooringPhotoForCurrentHolder(ctx, gen.GetMooringPhotoForCurrentHolderParams{
			ID:           photoID,
			MooringID:    mooringID,
			HolderUserID: holderUserID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if err != nil {
			return err
		}
		out = MooringPhoto{
			ID:              r.ID,
			TenantID:        r.TenantID,
			MooringID:       r.MooringID,
			InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
			Kind:            r.Kind,
			StorageKey:      r.StorageKey,
			ThumbStorageKey: r.ThumbStorageKey,
			ContentType:     r.ContentType,
			SizeBytes:       r.SizeBytes,
			Width:           r.Width,
			Height:          r.Height,
			Caption:         r.Caption,
			CreatedAt:       r.CreatedAt.Time,
		}
		return nil
	})
	return out, err
}

// GetArchivedMooringPhoto returns one soft-deleted mooring photo to a Town Admin.
func (s *Service) GetArchivedMooringPhoto(
	ctx context.Context,
	tid, mooringID, photoID uuid.UUID,
	actor *auth.Identity,
) (MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringPhoto{}, ErrForbidden
	}
	var out MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetMooringAccessContext(ctx, mooringID); errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringNotFound
		} else if err != nil {
			return err
		}
		r, err := q.GetArchivedMooringPhotoForAdmin(ctx, gen.GetArchivedMooringPhotoForAdminParams{
			ID:        photoID,
			MooringID: mooringID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if err != nil {
			return err
		}
		out = MooringPhoto{
			ID:              r.ID,
			TenantID:        r.TenantID,
			MooringID:       r.MooringID,
			InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
			Kind:            r.Kind,
			StorageKey:      r.StorageKey,
			ThumbStorageKey: r.ThumbStorageKey,
			ContentType:     r.ContentType,
			SizeBytes:       r.SizeBytes,
			Width:           r.Width,
			Height:          r.Height,
			Caption:         r.Caption,
			UploadedByName:  r.UploadedByName,
			CreatedAt:       r.CreatedAt.Time,
			RemovedAt:       pgTimestamptzToPtr(r.RemovedAt),
		}
		return nil
	})
	return out, err
}

// HasBlobStore reports whether object storage is configured on the spatial service.
func (s *Service) HasBlobStore() bool { return s.blob != nil }

// OpenMooringPhotoBlob opens the stored original or thumbnail stream for an authorized MooringPhoto.
func (s *Service) OpenMooringPhotoBlob(ctx context.Context, p MooringPhoto, size string) (io.ReadCloser, string, error) {
	if s.blob == nil {
		return nil, "", ErrMooringNoStore
	}
	key := p.StorageKey
	ct := p.ContentType
	if size == "thumb" {
		key = p.ThumbStorageKey
		ct = "image/jpeg"
	}
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	return rc, ct, nil
}

// UpdateMooringPhotoCaption updates the caption of an active mooring photo (Town Admin only).
func (s *Service) UpdateMooringPhotoCaption(
	ctx context.Context,
	tid, mooringID, photoID uuid.UUID,
	actor *auth.Identity,
	caption string,
) (MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringPhoto{}, ErrForbidden
	}
	trimmed, err := validateMooringPhotoCaption(caption)
	if err != nil {
		return MooringPhoto{}, err
	}

	var out MooringPhoto
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		row, err := q.UpdateMooringPhotoCaption(ctx, gen.UpdateMooringPhotoCaptionParams{
			Caption:   trimmed,
			ID:        photoID,
			MooringID: mooringID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if err != nil {
			return err
		}
		full, err := q.GetMooringPhotoForAdmin(ctx, gen.GetMooringPhotoForAdminParams{
			ID:        row.ID,
			MooringID: mooringID,
		})
		if err == nil {
			out = photoFromAdminRow(full)
		} else {
			out = photoFromGen(row, actorDisplayLabel(actor))
		}

		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.photo.updated", map[string]any{
			"mooringId": mooringID.String(),
			"photoId":   out.ID.String(),
			"caption":   out.Caption,
		}); err != nil {
			return err
		}

		return feed.Guard(ctx, q, "mooring.photo_updated", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, mooringID)
			if err != nil {
				return err
			}
			actorName := resolveInspectionFeedActor(ctx, q, actor)
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.photo_updated",
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				ActorName:       actorName,
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &mooringID,
				Summary:         fmt.Sprintf("%s updated a photo caption on mooring %s", actorName, mfeed.Label),
				Link:            mfeed.Link(),
				Detail: map[string]any{
					"photo_id": out.ID.String(),
					"kind":     out.Kind,
				},
			})
		})
	})
	return out, err
}

// DeleteMooringPhoto soft-deletes one mooring photo (Town Admin only), preserving its storage keys and blobs.
func (s *Service) DeleteMooringPhoto(
	ctx context.Context,
	tid, mooringID, photoID uuid.UUID,
	actor *auth.Identity,
) (storageKey string, thumbStorageKey string, err error) {
	if !isAdminForTenant(actor, tid) {
		return "", "", ErrForbidden
	}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		deleted, err := q.DeleteMooringPhoto(ctx, gen.DeleteMooringPhotoParams{
			ID:        photoID,
			MooringID: mooringID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if err != nil {
			return err
		}
		storageKey = deleted.StorageKey
		thumbStorageKey = deleted.ThumbStorageKey
		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.photo.deleted", map[string]any{
			"mooringId": mooringID.String(),
			"photoId":   photoID.String(),
		}); err != nil {
			return err
		}
		return feed.Guard(ctx, q, "mooring.photo_removed", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, mooringID)
			if err != nil {
				return err
			}
			actorName := resolveInspectionFeedActor(ctx, q, actor)
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.photo_removed",
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				ActorName:       actorName,
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &mooringID,
				Summary:         fmt.Sprintf("%s removed a photo from mooring %s", actorName, mfeed.Label),
				Link:            mfeed.Link(),
				Detail: map[string]any{
					"photo_id": photoID.String(),
				},
			})
		})
	})
	return storageKey, thumbStorageKey, err
}

// RestoreMooringPhoto restores one soft-deleted mooring photo (Town Admin only).
func (s *Service) RestoreMooringPhoto(
	ctx context.Context,
	tid, mooringID, photoID uuid.UUID,
	actor *auth.Identity,
) (MooringPhoto, error) {
	if !isAdminForTenant(actor, tid) {
		return MooringPhoto{}, ErrForbidden
	}
	var out MooringPhoto
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mctx, err := q.GetMooringAccessContext(ctx, mooringID)
		if errors.Is(err, pgx.ErrNoRows) || mctx.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if err != nil {
			return err
		}
		row, err := q.RestoreMooringPhoto(ctx, gen.RestoreMooringPhotoParams{
			ID:        photoID,
			MooringID: mooringID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMooringPhotoNotFound
		}
		if err != nil {
			return err
		}
		full, err := q.GetMooringPhotoForAdmin(ctx, gen.GetMooringPhotoForAdminParams{
			ID:        row.ID,
			MooringID: mooringID,
		})
		if err != nil {
			return err
		}
		out = MooringPhoto{
			ID:              full.ID,
			TenantID:        full.TenantID,
			MooringID:       full.MooringID,
			InspectionID:    pgUUIDToUUIDPtr(full.InspectionID),
			Kind:            full.Kind,
			StorageKey:      full.StorageKey,
			ThumbStorageKey: full.ThumbStorageKey,
			ContentType:     full.ContentType,
			SizeBytes:       full.SizeBytes,
			Width:           full.Width,
			Height:          full.Height,
			Caption:         full.Caption,
			UploadedByName:  full.UploadedByName,
			CreatedAt:       full.CreatedAt.Time,
		}
		actorUserID, err := resolveActorUserPGUUID(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		actorIdentID := actorIdentityPGUUID(actor)
		subjectUserID := mooringSubjectUserPGUUID(mctx)
		if err := writeSpatialAudit(ctx, q, tid, actorUserID, actorIdentID, actorEmail(actor), subjectUserID, "mooring.photo.restored", map[string]any{
			"mooringId": mooringID.String(),
			"photoId":   photoID.String(),
			"kind":      out.Kind,
		}); err != nil {
			return err
		}
		return feed.Guard(ctx, q, "mooring.photo_restored", func() error {
			mfeed, err := feed.LoadMooring(ctx, q, mooringID)
			if err != nil {
				return err
			}
			actorName := resolveInspectionFeedActor(ctx, q, actor)
			return feed.Record(ctx, q, tid, feed.Event{
				Kind:            "mooring.photo_restored",
				ActorKind:       feed.ActorStaff,
				ActorUserID:     pgUUIDToUUIDPtr(actorUserID),
				ActorIdentityID: pgUUIDToUUIDPtr(actorIdentID),
				ActorName:       actorName,
				SubjectUserID:   mfeed.OwnerUserID,
				SubjectName:     mfeed.OwnerName,
				MooringID:       &mooringID,
				Summary:         fmt.Sprintf("%s restored a %s photo on mooring %s", actorName, out.Kind, mfeed.Label),
				Link:            mfeed.Link(),
				Detail: map[string]any{
					"photo_id": out.ID.String(),
					"kind":     out.Kind,
				},
			})
		})
	})
	return out, err
}

func hasInvalidText(s string) bool {
	return strings.ContainsRune(s, 0) || !utf8.ValidString(s)
}

func validateInspectionInput(in CreateInspectionInput) error {
	if in.InspectedAt.IsZero() {
		return invalidMooringField("inspectedAt", "Enter the inspection date.")
	}
	if in.InspectedAt.After(time.Now().UTC()) {
		return invalidMooringField("inspectedAt", "The inspection date cannot be in the future.")
	}
	if hasInvalidText(in.InspectorName) {
		return invalidMooringField("inspectorName", "Remove invalid characters from the inspector name.")
	}
	name := strings.TrimSpace(in.InspectorName)
	if name == "" {
		return invalidMooringField("inspectorName", "Enter the inspector name.")
	}
	if utf8.RuneCountInString(name) > 200 {
		return invalidMooringField("inspectorName", "Keep the inspector name under 200 characters.")
	}
	if hasInvalidText(in.Notes) {
		return invalidMooringField("notes", "Remove invalid characters from the notes.")
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.Notes)) > 4000 {
		return invalidMooringField("notes", "Keep notes under 4000 characters.")
	}
	switch in.Result {
	case InspectionResultPass, InspectionResultNeedsWork, InspectionResultFail:
		return nil
	default:
		return invalidMooringField("result", "Choose pass, needs_work, or fail.")
	}
}

func validateReportDocument(
	ctx context.Context,
	q *gen.Queries,
	tid uuid.UUID,
	actor *auth.Identity,
	mctx gen.GetMooringAccessContextRow,
	docID uuid.UUID,
) error {
	const invalidDocMsg = "Choose a valid report document for this mooring."
	doc, err := q.GetDocument(ctx, docID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && doc.RemovedAt.Valid) {
		return &FieldError{Field: "reportDocumentId", Message: invalidDocMsg, Cause: ErrBadReportDocument}
	}
	if err != nil {
		return err
	}
	if doc.TenantID.Valid && uuid.UUID(doc.TenantID.Bytes) != tid {
		return &FieldError{Field: "reportDocumentId", Message: invalidDocMsg, Cause: ErrBadReportDocument}
	}
	ownedByActor := actor != nil && (doc.IdentityID == actor.IdentityID || (actor.RealIdentityID() != uuid.Nil && doc.IdentityID == actor.RealIdentityID()))
	if !isAdminForTenant(actor, tid) {
		if actor == nil || actor.RealIdentityID() == uuid.Nil || doc.IdentityID != actor.RealIdentityID() {
			return &FieldError{Field: "reportDocumentId", Message: invalidDocMsg, Cause: ErrBadReportDocument}
		}
		return nil
	}
	ownedByOwner := mctx.OwnerIdentityID.Valid && doc.IdentityID == uuid.UUID(mctx.OwnerIdentityID.Bytes)
	ownedByHolder := mctx.ActiveHolderIdentityID != "" && doc.IdentityID.String() == mctx.ActiveHolderIdentityID
	if !ownedByActor && !ownedByOwner && !ownedByHolder {
		return &FieldError{Field: "reportDocumentId", Message: invalidDocMsg, Cause: ErrBadReportDocument}
	}
	return nil
}

func resolveInspectionFeedActor(ctx context.Context, q *gen.Queries, actor *auth.Identity) string {
	if _, ok := feed.ActorFrom(ctx); ok {
		if _, _, name, err := feed.Acting(ctx, q); err == nil && strings.TrimSpace(name) != "" {
			return name
		}
	}
	if name := strings.TrimSpace(actorDisplayLabel(actor)); name != "" {
		return name
	}
	return "Staff"
}

// ValidatePointGeoJSON checks that raw is a valid 2D WGS84 GeoJSON Point and returns normalized JSON.
func ValidatePointGeoJSON(raw string) (string, error) {
	return validateGeoJSONPoint(raw)
}

func validateGeoJSONPoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("observedGeom is required")
	}
	clean, hasCRS, err := stripCRS84(trimmed)
	if err != nil {
		return "", err
	}
	if hasCRS {
		return "", errors.New("observedGeom must use WGS84 (CRS84) coordinates")
	}
	var obj struct {
		Type        string     `json:"type"`
		Coordinates []*float64 `json:"coordinates"`
	}
	if err := json.Unmarshal([]byte(clean), &obj); err != nil {
		return "", fmt.Errorf("invalid GeoJSON point: %w", err)
	}
	if obj.Type != "Point" || len(obj.Coordinates) != 2 || obj.Coordinates[0] == nil || obj.Coordinates[1] == nil {
		return "", errors.New("observedGeom must be a 2D GeoJSON Point with [lng, lat]")
	}
	lng, lat := *obj.Coordinates[0], *obj.Coordinates[1]
	if math.IsNaN(lng) || math.IsInf(lng, 0) || lng < -180 || lng > 180 {
		return "", errors.New("longitude must be between -180 and 180")
	}
	if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 {
		return "", errors.New("latitude must be between -90 and 90")
	}
	normalized, err := json.Marshal(struct {
		Type        string     `json:"type"`
		Coordinates [2]float64 `json:"coordinates"`
	}{
		Type:        "Point",
		Coordinates: [2]float64{lng, lat},
	})
	if err != nil {
		return "", err
	}
	return string(normalized), nil
}

func parsePointCoords(geomJSON string) (lng, lat float64, err error) {
	var obj struct {
		Type        string    `json:"type"`
		Coordinates []float64 `json:"coordinates"`
	}
	if err := json.Unmarshal([]byte(geomJSON), &obj); err != nil {
		return 0, 0, err
	}
	if obj.Type != "Point" || len(obj.Coordinates) < 2 {
		return 0, 0, errors.New("mooring geometry is not a GeoJSON Point")
	}
	return obj.Coordinates[0], obj.Coordinates[1], nil
}

func isAdminForTenant(actor *auth.Identity, tenantID uuid.UUID) bool {
	if actor == nil || tenantID == uuid.Nil {
		return false
	}
	if actor.IsPlatformAdmin {
		return actor.TenantID == uuid.Nil || actor.TenantID == tenantID
	}
	return actor.TenantID == tenantID && actor.IsAdminHere()
}

func isServicerForTenant(actor *auth.Identity, tenantID uuid.UUID) bool {
	if actor == nil || tenantID == uuid.Nil {
		return false
	}
	return actor.TenantID == tenantID && actor.Role == RoleServicer
}

// canInspectMooring reports whether actor can record an inspection on mooringID in tid.
// Town Admins and unbound Superusers are always allowed. Non-admin Mooring Servicers (#44)
// are allowed only when servicerChecker is injected and confirms mooring assignment.
func (s *Service) canInspectMooring(ctx context.Context, actor *auth.Identity, tid, mooringID uuid.UUID) (bool, error) {
	if isAdminForTenant(actor, tid) {
		return true, nil
	}
	if actor == nil || actor.IdentityID == uuid.Nil || tid == uuid.Nil {
		return false, nil
	}
	if actor.TenantID != uuid.Nil && actor.TenantID != tid {
		return false, nil
	}
	if s.servicerChecker == nil {
		return false, nil
	}
	return s.servicerChecker.IsServicerAssignedToMooring(ctx, tid, actor, mooringID)
}

func actorIdentityPGUUID(actor *auth.Identity) pgtype.UUID {
	if actor == nil || actor.RealIdentityID() == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: actor.RealIdentityID(), Valid: true}
}

func resolveActorUserPGUUID(ctx context.Context, q *gen.Queries, actor *auth.Identity, tid uuid.UUID) (pgtype.UUID, error) {
	if actor == nil || actor.IsImpersonating() {
		return pgtype.UUID{}, nil
	}
	if actor.TenantID == tid && actor.MembershipID != uuid.Nil {
		return pgtype.UUID{Bytes: actor.MembershipID, Valid: true}, nil
	}
	if actor.IdentityID == uuid.Nil {
		return pgtype.UUID{}, nil
	}
	uid, err := q.GetActiveTenantUserIDByIdentity(ctx, actor.IdentityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: uid, Valid: true}, nil
}

func resolveHolderUserID(ctx context.Context, q *gen.Queries, actor *auth.Identity, tid uuid.UUID) (uuid.UUID, bool, error) {
	if actor == nil || actor.IdentityID == uuid.Nil {
		return uuid.Nil, false, nil
	}
	if actor.TenantID == tid && actor.MembershipID != uuid.Nil {
		return actor.MembershipID, true, nil
	}
	uid, err := q.GetActiveTenantUserIDByIdentity(ctx, actor.IdentityID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, err
	}
	return uid, true, nil
}

func actorEmail(actor *auth.Identity) string {
	if actor == nil {
		return ""
	}
	return actor.RealEmail()
}

func mooringSubjectUserPGUUID(mctx gen.GetMooringAccessContextRow) pgtype.UUID {
	if mctx.ActiveHolderUserID != "" {
		if id, err := uuid.Parse(mctx.ActiveHolderUserID); err == nil {
			return pgtype.UUID{Bytes: id, Valid: true}
		}
	}
	return mctx.OwnerUserID
}

func pgUUIDToUUIDPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func pgTimestamptzToPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func inspectionResultLabel(result string) string {
	switch result {
	case InspectionResultNeedsWork:
		return "needs-work"
	default:
		return result
	}
}

func writeSpatialAudit(
	ctx context.Context,
	q *gen.Queries,
	tid uuid.UUID,
	actorUserID pgtype.UUID,
	actorIdentID pgtype.UUID,
	email string,
	targetUserID pgtype.UUID,
	action string,
	detail map[string]any,
) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     actorUserID,
		ActorIdentityID: actorIdentID,
		ActorEmail:      email,
		Action:          action,
		TargetUserID:    targetUserID,
		Detail:          b,
	})
}

func unmarshalMooringFieldValues(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var fv map[string]any
	if err := json.Unmarshal(raw, &fv); err != nil || fv == nil {
		return map[string]any{}
	}
	return fv
}

func inspectionFromGen(r gen.MooringInspection) MooringInspection {
	return MooringInspection{
		ID:                   r.ID,
		TenantID:             r.TenantID,
		MooringID:            r.MooringID,
		InspectedAt:          r.InspectedAt.Time,
		InspectorName:        r.InspectorName,
		Result:               r.Result,
		Notes:                r.Notes,
		ReportDocumentID:     pgUUIDToUUIDPtr(r.ReportDocumentID),
		RecordedByUserID:     pgUUIDToUUIDPtr(r.RecordedByUserID),
		RecordedByIdentityID: pgUUIDToUUIDPtr(r.RecordedByIdentityID),
		SupersededAt:         pgTimestamptzToPtr(r.SupersededAt),
		SupersededByID:       pgUUIDToUUIDPtr(r.SupersededByID),
		CreatedAt:            r.CreatedAt.Time,
		UpdatedAt:            r.UpdatedAt.Time,
	}
}

func positionCheckFromInsert(r gen.InsertMooringPositionCheckRow) PositionCheck {
	return PositionCheck{
		ID:                   r.ID,
		TenantID:             r.TenantID,
		MooringID:            r.MooringID,
		InspectionID:         pgUUIDToUUIDPtr(r.InspectionID),
		ObservedGeomJSON:     r.ObservedGeomJson,
		AccuracyM:            r.AccuracyM,
		ObservedAt:           r.ObservedAt.Time,
		Source:               r.Source,
		DistanceM:            r.DistanceM,
		ToleranceM:           r.ToleranceM,
		OffPosition:          r.OffPosition,
		AdoptedAt:            pgTimestamptzToPtr(r.AdoptedAt),
		AdoptedByUserID:      pgUUIDToUUIDPtr(r.AdoptedByUserID),
		AdoptedByIdentityID:  pgUUIDToUUIDPtr(r.AdoptedByIdentityID),
		RecordedByUserID:     pgUUIDToUUIDPtr(r.RecordedByUserID),
		RecordedByIdentityID: pgUUIDToUUIDPtr(r.RecordedByIdentityID),
		Notes:                r.Notes,
		CreatedAt:            r.CreatedAt.Time,
	}
}

func positionCheckFromAdopt(r gen.AdoptMooringPositionCheckRow) PositionCheck {
	return PositionCheck{
		ID:                   r.ID,
		TenantID:             r.TenantID,
		MooringID:            r.MooringID,
		InspectionID:         pgUUIDToUUIDPtr(r.InspectionID),
		ObservedGeomJSON:     r.ObservedGeomJson,
		AccuracyM:            r.AccuracyM,
		ObservedAt:           r.ObservedAt.Time,
		Source:               r.Source,
		DistanceM:            r.DistanceM,
		ToleranceM:           r.ToleranceM,
		OffPosition:          r.OffPosition,
		AdoptedAt:            pgTimestamptzToPtr(r.AdoptedAt),
		AdoptedByUserID:      pgUUIDToUUIDPtr(r.AdoptedByUserID),
		AdoptedByIdentityID:  pgUUIDToUUIDPtr(r.AdoptedByIdentityID),
		RecordedByUserID:     pgUUIDToUUIDPtr(r.RecordedByUserID),
		RecordedByIdentityID: pgUUIDToUUIDPtr(r.RecordedByIdentityID),
		Notes:                r.Notes,
		CreatedAt:            r.CreatedAt.Time,
	}
}

func positionCheckFromList(r gen.ListMooringPositionChecksRow) PositionCheck {
	return PositionCheck{
		ID:                   r.ID,
		TenantID:             r.TenantID,
		MooringID:            r.MooringID,
		InspectionID:         pgUUIDToUUIDPtr(r.InspectionID),
		ObservedGeomJSON:     r.ObservedGeomJson,
		AccuracyM:            r.AccuracyM,
		ObservedAt:           r.ObservedAt.Time,
		Source:               r.Source,
		DistanceM:            r.DistanceM,
		ToleranceM:           r.ToleranceM,
		OffPosition:          r.OffPosition,
		AdoptedAt:            pgTimestamptzToPtr(r.AdoptedAt),
		AdoptedByUserID:      pgUUIDToUUIDPtr(r.AdoptedByUserID),
		AdoptedByIdentityID:  pgUUIDToUUIDPtr(r.AdoptedByIdentityID),
		RecordedByUserID:     pgUUIDToUUIDPtr(r.RecordedByUserID),
		RecordedByIdentityID: pgUUIDToUUIDPtr(r.RecordedByIdentityID),
		Notes:                r.Notes,
		CreatedAt:            r.CreatedAt.Time,
	}
}

func photoFromGen(r gen.MooringPhoto, uploadedByName string) MooringPhoto {
	return MooringPhoto{
		ID:              r.ID,
		TenantID:        r.TenantID,
		MooringID:       r.MooringID,
		InspectionID:    pgUUIDToUUIDPtr(r.InspectionID),
		Kind:            r.Kind,
		StorageKey:      r.StorageKey,
		ThumbStorageKey: r.ThumbStorageKey,
		ContentType:     r.ContentType,
		SizeBytes:       r.SizeBytes,
		Width:           r.Width,
		Height:          r.Height,
		Caption:         r.Caption,
		UploadedByName:  uploadedByName,
		CreatedAt:       r.CreatedAt.Time,
		RemovedAt:       pgTimestamptzToPtr(r.RemovedAt),
	}
}
