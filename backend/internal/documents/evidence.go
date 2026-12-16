package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// RoleServicer is the role key reserved for Mooring Servicers (#44).
// Until #44 adds the role to users_role_check and mooring assignments,
// callers inject a ServicerAssignmentChecker to authorize assigned moorings.
const RoleServicer = "servicer"

const (
	maxEvidenceIssuerLen = 200
	maxEvidenceNotesLen  = 2000
)

// EvidenceKind identifies one of the four typed evidence categories (#193).
type EvidenceKind string

const (
	EvidenceKindInsurance        EvidenceKind = "insurance"
	EvidenceKindRegistration     EvidenceKind = "registration"
	EvidenceKindResidency        EvidenceKind = "residency"
	EvidenceKindInspectionReport EvidenceKind = "inspection_report"
)

// SubjectKind identifies the record type an evidence row attaches to.
type SubjectKind string

const (
	SubjectKindPerson      SubjectKind = "person"
	SubjectKindVessel      SubjectKind = "vessel"
	SubjectKindMooring     SubjectKind = "mooring"
	SubjectKindPermit      SubjectKind = "permit"
	SubjectKindApplication SubjectKind = "application"
)

// VerificationState tracks whether an evidence row is unverified or checked.
type VerificationState string

const (
	VerificationUnverified VerificationState = "unverified"
	VerificationChecked    VerificationState = "checked"
)

var (
	ErrEvidenceNotFound          = errors.New("evidence record not found")
	ErrEvidenceSuperseded        = errors.New("superseded evidence record is read-only")
	ErrEvidenceCheckForbidden    = errors.New("not authorized to verify this evidence")
	ErrInvalidEvidenceInput      = errors.New("invalid evidence input")
	ErrEvidenceSourceUnavailable = errors.New("evidence source is no longer available")
)

// FieldError wraps a sentinel error with an input field name and safe user message.
type FieldError struct {
	Field   string
	Message string
	Cause   error
}

func (e *FieldError) Error() string { return e.Message }
func (e *FieldError) Unwrap() error { return e.Cause }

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

// EvidenceRecord is the typed evidence metadata DTO stored separately from documents
// and insurance_policies rows.
type EvidenceRecord struct {
	ID                    uuid.UUID
	TenantID              uuid.UUID
	EvidenceKind          EvidenceKind
	SubjectKind           SubjectKind
	SubjectID             uuid.UUID
	DocumentID            *uuid.UUID
	PolicyDocumentID      *uuid.UUID
	InsurancePolicyID     *uuid.UUID
	Issuer                string
	EffectiveOn           *string
	ExpiresOn             *string
	Notes                 string
	VerificationState     VerificationState
	CheckedByUserID       *uuid.UUID
	CheckedByIdentityID   *uuid.UUID
	CheckedByName         string
	CheckedAt             *time.Time
	SubmittedByUserID     *uuid.UUID
	SubmittedByIdentityID *uuid.UUID
	SubmittedByName       string
	SupersededAt          *time.Time
	SupersededByID        *uuid.UUID
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// CreateEvidenceInput holds parameters for creating a typed evidence record.
type CreateEvidenceInput struct {
	EvidenceKind      EvidenceKind
	SubjectKind       SubjectKind
	SubjectID         uuid.UUID
	DocumentID        *uuid.UUID
	InsurancePolicyID *uuid.UUID
	Issuer            string
	EffectiveOn       string
	ExpiresOn         string
	Notes             string
	MarkChecked       bool
}

// UpdateEvidenceMetadataInput holds editable metadata fields on an active evidence record.
// An empty EffectiveOn or ExpiresOn keeps the existing date unless ClearEffectiveOn or ClearExpiresOn is true.
// Set PreserveIssuer or PreserveNotes to keep existing text values during partial PATCH updates.
type UpdateEvidenceMetadataInput struct {
	Issuer           string
	PreserveIssuer   bool
	EffectiveOn      string
	ExpiresOn        string
	ClearEffectiveOn bool
	ClearExpiresOn   bool
	Notes            string
	PreserveNotes    bool
}

// ReplaceEvidenceInput holds parameters to supersede an active evidence record with a new one.
type ReplaceEvidenceInput struct {
	DocumentID        *uuid.UUID
	InsurancePolicyID *uuid.UUID
	Issuer            string
	EffectiveOn       string
	ExpiresOn         string
	Notes             string
	MarkChecked       bool
}

// EvidenceService manages tenant-scoped typed evidence metadata, role-gated verification,
// and atomic read-only supersession history.
type EvidenceService struct {
	store           *db.Store
	servicerChecker ServicerAssignmentChecker
}

// NewEvidenceService constructs an EvidenceService backed by store.
func NewEvidenceService(store *db.Store) *EvidenceService {
	return &EvidenceService{store: store}
}

// SetServicerChecker injects the Mooring Servicer assignment checker (#44 seam).
func (s *EvidenceService) SetServicerChecker(checker ServicerAssignmentChecker) *EvidenceService {
	s.servicerChecker = checker
	return s
}

// ValidEvidenceKind reports whether kind is one of the four supported evidence kinds.
func ValidEvidenceKind(kind EvidenceKind) bool {
	switch kind {
	case EvidenceKindInsurance, EvidenceKindRegistration, EvidenceKindResidency, EvidenceKindInspectionReport:
		return true
	default:
		return false
	}
}

// ValidSubjectKind reports whether kind is a supported evidence subject kind.
func ValidSubjectKind(kind SubjectKind) bool {
	switch kind {
	case SubjectKindPerson, SubjectKindVessel, SubjectKindMooring, SubjectKindPermit, SubjectKindApplication:
		return true
	default:
		return false
	}
}

// CanVerifyEvidence reports whether actor may mark evidence of kind on (subjectKind, subjectID)
// in tenantID as checked:
//   - Town Admins (and Superusers acting inside tenantID) may check any kind.
//   - Mooring Servicers (#44 seam) may check inspection_report only for assigned moorings.
//   - Customers and unassigned servicers cannot check evidence.
func CanVerifyEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, kind EvidenceKind, subjectKind SubjectKind, subjectID uuid.UUID, checker ServicerAssignmentChecker) (bool, error) {
	if tenantID == uuid.Nil || actor == nil || actor.IdentityID == uuid.Nil {
		return false, nil
	}
	if !ValidEvidenceKind(kind) || !ValidSubjectKind(subjectKind) || subjectID == uuid.Nil {
		return false, nil
	}
	if isAdminForTenant(actor, tenantID) {
		return true, nil
	}
	if actor.TenantID == tenantID && kind == EvidenceKindInspectionReport && subjectKind == SubjectKindMooring && checker != nil {
		return checker.IsServicerAssignedToMooring(ctx, tenantID, actor, subjectID)
	}
	return false, nil
}

// CanVerify reports whether actor may verify the given evidence target using the service's
// configured ServicerAssignmentChecker.
func (s *EvidenceService) CanVerify(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, kind EvidenceKind, subjectKind SubjectKind, subjectID uuid.UUID) (bool, error) {
	return CanVerifyEvidence(ctx, tenantID, actor, kind, subjectKind, subjectID, s.servicerChecker)
}

// CreateEvidence creates a typed evidence record inside WithTenantTx.
// Customer submissions default to 'unverified' and return ErrEvidenceCheckForbidden when MarkChecked is true.
// When MarkChecked is true, the server atomically locks and finalizes linked active documents in the same transaction.
func (s *EvidenceService) CreateEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, in CreateEvidenceInput) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}
	if !ValidEvidenceKind(in.EvidenceKind) {
		return EvidenceRecord{}, &FieldError{Field: "evidenceKind", Message: "Choose a valid evidence kind.", Cause: ErrInvalidEvidenceInput}
	}
	if !ValidSubjectKind(in.SubjectKind) {
		return EvidenceRecord{}, &FieldError{Field: "subjectKind", Message: "Choose a valid subject kind.", Cause: ErrInvalidEvidenceInput}
	}
	if in.SubjectID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "subjectId", Message: "Choose a valid subject.", Cause: ErrInvalidEvidenceInput}
	}
	if err := validateSourceIDs(in.EvidenceKind, in.DocumentID, in.InsurancePolicyID); err != nil {
		return EvidenceRecord{}, err
	}
	if err := validateTextLengths(in.Issuer, false, in.Notes, false); err != nil {
		return EvidenceRecord{}, err
	}
	effectiveOn, err := parseOptionalDate("effectiveOn", in.EffectiveOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	expiresOn, err := parseOptionalDate("expiresOn", in.ExpiresOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	if err := validateDateRange(effectiveOn, expiresOn); err != nil {
		return EvidenceRecord{}, err
	}

	var created EvidenceRecord
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		info, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, in.SubjectKind, in.SubjectID, in.EvidenceKind, s.servicerChecker)
		if e != nil {
			return e
		}
		if in.MarkChecked {
			allowed, ve := s.CanVerify(ctx, tenantID, actor, in.EvidenceKind, in.SubjectKind, in.SubjectID)
			if ve != nil {
				return ve
			}
			if !allowed {
				return ErrEvidenceCheckForbidden
			}
		}
		finalizeIDs, polDocID, e := validateAndLockEvidenceSources(ctx, q, tenantID, actor, info, in.DocumentID, in.InsurancePolicyID, s.servicerChecker, in.SubjectKind, in.SubjectID, in.EvidenceKind)
		if e != nil {
			return e
		}
		if in.MarkChecked {
			if e := Finalize(ctx, q, finalizeIDs); e != nil {
				return e
			}
		}
		effectiveDocID := in.DocumentID
		if in.MarkChecked && effectiveDocID == nil && polDocID != nil {
			effectiveDocID = polDocID
		}

		params := buildInsertParams(tenantID, actor, in.EvidenceKind, in.SubjectKind, in.SubjectID, effectiveDocID, in.InsurancePolicyID, in.Issuer, effectiveOn, expiresOn, in.Notes, in.MarkChecked, time.Now().UTC())
		row, e := q.InsertEvidenceRecord(ctx, params)
		if e != nil {
			return e
		}
		full, e := q.GetEvidenceRecord(ctx, row.ID)
		if e != nil {
			return e
		}
		created = toEvidenceRecordFromGet(full)

		if shouldAuditEvidence(actor, tenantID, info) {
			if e := writeEvidenceAudit(ctx, q, tenantID, actor, info.TargetUserID, "evidence.create", evidenceAuditDetail(created, nil)); e != nil {
				return e
			}
		}
		return recordEvidenceFeed(ctx, q, tenantID, actor, info, created, "evidence.added", func(name string) string {
			if created.VerificationState == VerificationChecked {
				return name + " added checked " + evidenceKindPhrase(created.EvidenceKind)
			}
			return name + " added " + evidenceKindPhrase(created.EvidenceKind)
		}, nil)
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return created, nil
}

// MarkEvidenceChecked transitions an active evidence record to 'checked'.
// It locks and re-validates linked source documents and policies, finalizes active documents atomically,
// refuses superseded rows with ErrEvidenceSuperseded, refuses unavailable sources with ErrEvidenceSourceUnavailable,
// and refuses unauthorized actors with ErrEvidenceCheckForbidden.
func (s *EvidenceService) MarkEvidenceChecked(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, evidenceID uuid.UUID) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if evidenceID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "id", Message: "Choose a valid evidence record.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}

	var updated EvidenceRecord
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.GetEvidenceRecordForUpdate(ctx, evidenceID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceNotFound
		}
		if e != nil {
			return e
		}
		kind := EvidenceKind(row.EvidenceKind)
		subjectKind := SubjectKind(row.SubjectKind)
		allowed, ve := s.CanVerify(ctx, tenantID, actor, kind, subjectKind, row.SubjectID)
		if ve != nil {
			return ve
		}
		if !allowed {
			return ErrEvidenceCheckForbidden
		}
		info, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, subjectKind, row.SubjectID, kind, s.servicerChecker)
		if e != nil {
			return e
		}
		if row.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		finalizeIDs, polDocID, e := validateAndLockExistingEvidenceSourcesForCheck(ctx, q, tenantID, actor, info, row)
		if e != nil {
			return e
		}
		if e := Finalize(ctx, q, finalizeIDs); e != nil {
			return e
		}

		var pinDocID *uuid.UUID
		if !row.DocumentID.Valid && polDocID != nil {
			pinDocID = polDocID
		}
		now := time.Now().UTC()
		if _, e := q.MarkEvidenceChecked(ctx, gen.MarkEvidenceCheckedParams{
			DocumentID:          pgUUID(pinDocID),
			CheckedByUserID:     actorUserPGUUID(actor, tenantID),
			CheckedByIdentityID: actorIdentityPGUUID(actor),
			CheckedAt:           pgtype.Timestamptz{Time: now, Valid: true},
			ID:                  evidenceID,
		}); errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceSuperseded
		} else if e != nil {
			return e
		}
		full, e := q.GetEvidenceRecord(ctx, evidenceID)
		if e != nil {
			return e
		}
		updated = toEvidenceRecordFromGet(full)

		if shouldAuditEvidence(actor, tenantID, info) {
			if e := writeEvidenceAudit(ctx, q, tenantID, actor, info.TargetUserID, "evidence.check", evidenceAuditDetail(updated, nil)); e != nil {
				return e
			}
		}
		return recordEvidenceFeed(ctx, q, tenantID, actor, info, updated, "evidence.checked", func(name string) string {
			return name + " checked " + evidenceKindPhrase(updated.EvidenceKind)
		}, nil)
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return updated, nil
}

// UpdateEvidenceMetadata updates issuer, dates, and notes on an active evidence record
// without modifying finalized documents or insurance_policies rows.
// Refuses superseded rows with ErrEvidenceSuperseded.
func (s *EvidenceService) UpdateEvidenceMetadata(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, evidenceID uuid.UUID, in UpdateEvidenceMetadataInput) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if evidenceID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "id", Message: "Choose a valid evidence record.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}
	if err := validateTextLengths(in.Issuer, in.PreserveIssuer, in.Notes, in.PreserveNotes); err != nil {
		return EvidenceRecord{}, err
	}
	if in.ClearEffectiveOn && strings.TrimSpace(in.EffectiveOn) != "" {
		return EvidenceRecord{}, &FieldError{Field: "effectiveOn", Message: "Choose whether to set or clear effectiveOn.", Cause: ErrInvalidEvidenceInput}
	}
	if in.ClearExpiresOn && strings.TrimSpace(in.ExpiresOn) != "" {
		return EvidenceRecord{}, &FieldError{Field: "expiresOn", Message: "Choose whether to set or clear expiresOn.", Cause: ErrInvalidEvidenceInput}
	}
	parsedEffectiveOn, err := parseOptionalDate("effectiveOn", in.EffectiveOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	parsedExpiresOn, err := parseOptionalDate("expiresOn", in.ExpiresOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	if err := validateDateRange(parsedEffectiveOn, parsedExpiresOn); err != nil {
		return EvidenceRecord{}, err
	}

	var updated EvidenceRecord
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.GetEvidenceRecordForUpdate(ctx, evidenceID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceNotFound
		}
		if e != nil {
			return e
		}
		info, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, SubjectKind(row.SubjectKind), row.SubjectID, EvidenceKind(row.EvidenceKind), s.servicerChecker)
		if e != nil {
			return e
		}
		if row.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		if row.VerificationState == string(VerificationChecked) {
			allowed, ve := s.CanVerify(ctx, tenantID, actor, EvidenceKind(row.EvidenceKind), SubjectKind(row.SubjectKind), row.SubjectID)
			if ve != nil {
				return ve
			}
			if !allowed {
				return ErrEvidenceCheckForbidden
			}
		}

		resultingEffectiveOn := row.EffectiveOn
		if in.ClearEffectiveOn {
			resultingEffectiveOn = pgtype.Date{}
		} else if parsedEffectiveOn.Valid {
			resultingEffectiveOn = parsedEffectiveOn
		}
		resultingExpiresOn := row.ExpiresOn
		if in.ClearExpiresOn {
			resultingExpiresOn = pgtype.Date{}
		} else if parsedExpiresOn.Valid {
			resultingExpiresOn = parsedExpiresOn
		}
		if e := validateDateRange(resultingEffectiveOn, resultingExpiresOn); e != nil {
			return e
		}

		issuer := strings.TrimSpace(in.Issuer)
		if in.PreserveIssuer {
			issuer = row.Issuer
		}
		notes := strings.TrimSpace(in.Notes)
		if in.PreserveNotes {
			notes = row.Notes
		}

		if _, e := q.UpdateEvidenceMetadata(ctx, gen.UpdateEvidenceMetadataParams{
			Issuer:      issuer,
			EffectiveOn: resultingEffectiveOn,
			ExpiresOn:   resultingExpiresOn,
			Notes:       notes,
			ID:          evidenceID,
		}); errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceSuperseded
		} else if e != nil {
			return e
		}
		full, e := q.GetEvidenceRecord(ctx, evidenceID)
		if e != nil {
			return e
		}
		updated = toEvidenceRecordFromGet(full)

		if shouldAuditEvidence(actor, tenantID, info) {
			if e := writeEvidenceAudit(ctx, q, tenantID, actor, info.TargetUserID, "evidence.update", evidenceAuditDetail(updated, nil)); e != nil {
				return e
			}
		}
		return recordEvidenceFeed(ctx, q, tenantID, actor, info, updated, "evidence.updated", func(name string) string {
			return name + " updated " + evidenceKindPhrase(updated.EvidenceKind) + " metadata"
		}, nil)
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return updated, nil
}

// ReplaceEvidence atomically inserts a replacement evidence record and marks the prior row
// superseded (superseded_at + superseded_by_id) in one WithTenantTx.
// When MarkChecked is true, linked active documents are finalized atomically in the same transaction.
// Refuses already-superseded rows with ErrEvidenceSuperseded so history stays read-only.
func (s *EvidenceService) ReplaceEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, priorID uuid.UUID, in ReplaceEvidenceInput) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if priorID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "id", Message: "Choose a valid evidence record.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}
	if err := validateTextLengths(in.Issuer, false, in.Notes, false); err != nil {
		return EvidenceRecord{}, err
	}
	effectiveOn, err := parseOptionalDate("effectiveOn", in.EffectiveOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	expiresOn, err := parseOptionalDate("expiresOn", in.ExpiresOn)
	if err != nil {
		return EvidenceRecord{}, err
	}
	if err := validateDateRange(effectiveOn, expiresOn); err != nil {
		return EvidenceRecord{}, err
	}

	var replacement EvidenceRecord
	err = s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		prior, e := q.GetEvidenceRecordForUpdate(ctx, priorID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceNotFound
		}
		if e != nil {
			return e
		}
		kind := EvidenceKind(prior.EvidenceKind)
		subjectKind := SubjectKind(prior.SubjectKind)
		info, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, subjectKind, prior.SubjectID, kind, s.servicerChecker)
		if e != nil {
			return e
		}
		if in.MarkChecked {
			allowed, ve := s.CanVerify(ctx, tenantID, actor, kind, subjectKind, prior.SubjectID)
			if ve != nil {
				return ve
			}
			if !allowed {
				return ErrEvidenceCheckForbidden
			}
		}
		if prior.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		if e := validateSourceIDs(kind, in.DocumentID, in.InsurancePolicyID); e != nil {
			return e
		}
		finalizeIDs, polDocID, e := validateAndLockEvidenceSources(ctx, q, tenantID, actor, info, in.DocumentID, in.InsurancePolicyID, s.servicerChecker, subjectKind, prior.SubjectID, kind)
		if e != nil {
			return e
		}
		if in.MarkChecked {
			if e := Finalize(ctx, q, finalizeIDs); e != nil {
				return e
			}
		}
		effectiveDocID := in.DocumentID
		if in.MarkChecked && effectiveDocID == nil && polDocID != nil {
			effectiveDocID = polDocID
		}

		now := time.Now().UTC()
		params := buildInsertParams(tenantID, actor, kind, subjectKind, prior.SubjectID, effectiveDocID, in.InsurancePolicyID, in.Issuer, effectiveOn, expiresOn, in.Notes, in.MarkChecked, now)
		newRow, e := q.InsertEvidenceRecord(ctx, params)
		if e != nil {
			return e
		}
		if _, e := q.SupersedeEvidenceRecord(ctx, gen.SupersedeEvidenceRecordParams{
			SupersededAt:   pgtype.Timestamptz{Time: now, Valid: true},
			SupersededByID: pgtype.UUID{Bytes: newRow.ID, Valid: true},
			ID:             priorID,
		}); errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceSuperseded
		} else if e != nil {
			return e
		}
		full, e := q.GetEvidenceRecord(ctx, newRow.ID)
		if e != nil {
			return e
		}
		replacement = toEvidenceRecordFromGet(full)

		if shouldAuditEvidence(actor, tenantID, info) {
			if e := writeEvidenceAudit(ctx, q, tenantID, actor, info.TargetUserID, "evidence.replace", evidenceAuditDetail(replacement, &priorID)); e != nil {
				return e
			}
		}
		return recordEvidenceFeed(ctx, q, tenantID, actor, info, replacement, "evidence.replaced", func(name string) string {
			return name + " replaced " + evidenceKindPhrase(replacement.EvidenceKind)
		}, map[string]any{"priorEvidenceId": priorID.String()})
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return replacement, nil
}

// GetEvidence reads one typed evidence record inside WithTenantTx after verifying subject access.
func (s *EvidenceService) GetEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, evidenceID uuid.UUID) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if evidenceID == uuid.Nil {
		return EvidenceRecord{}, &FieldError{Field: "id", Message: "Choose a valid evidence record.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}

	var out EvidenceRecord
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.GetEvidenceRecord(ctx, evidenceID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceNotFound
		}
		if e != nil {
			return e
		}
		if _, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, SubjectKind(row.SubjectKind), row.SubjectID, EvidenceKind(row.EvidenceKind), s.servicerChecker); e != nil {
			return e
		}
		out = toEvidenceRecordFromGet(row)
		return nil
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return out, nil
}

// ListEvidence returns active (and optionally superseded historical) evidence records for a subject.
func (s *EvidenceService) ListEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, subjectKind SubjectKind, subjectID uuid.UUID, kindFilter *EvidenceKind, includeSuperseded bool) ([]EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return nil, &FieldError{Field: "tenantId", Message: "Municipality is required.", Cause: ErrInvalidEvidenceInput}
	}
	if !ValidSubjectKind(subjectKind) {
		return nil, &FieldError{Field: "subjectKind", Message: "Choose a valid subject kind.", Cause: ErrInvalidEvidenceInput}
	}
	if subjectID == uuid.Nil {
		return nil, &FieldError{Field: "subjectId", Message: "Choose a valid subject.", Cause: ErrInvalidEvidenceInput}
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return nil, ErrEvidenceCheckForbidden
	}
	var kindPtr *string
	if kindFilter != nil {
		if !ValidEvidenceKind(*kindFilter) {
			return nil, &FieldError{Field: "evidenceKind", Message: "Choose a valid evidence kind.", Cause: ErrInvalidEvidenceInput}
		}
		k := string(*kindFilter)
		kindPtr = &k
	}

	var out []EvidenceRecord
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		effectiveKind := EvidenceKind("")
		if kindFilter != nil {
			effectiveKind = *kindFilter
		}
		if isServicerForTenant(actor, tenantID) && !isAdminForTenant(actor, tenantID) {
			if kindFilter != nil && *kindFilter != EvidenceKindInspectionReport {
				return ErrEvidenceCheckForbidden
			}
			k := string(EvidenceKindInspectionReport)
			kindPtr = &k
			effectiveKind = EvidenceKindInspectionReport
		}
		info, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, subjectKind, subjectID, effectiveKind, s.servicerChecker)
		if e != nil {
			return e
		}
		if info.ActingAsServicer {
			if kindFilter != nil && *kindFilter != EvidenceKindInspectionReport {
				return ErrEvidenceCheckForbidden
			}
			k := string(EvidenceKindInspectionReport)
			kindPtr = &k
		}
		rows, e := q.ListEvidenceBySubject(ctx, gen.ListEvidenceBySubjectParams{
			SubjectKind:       string(subjectKind),
			SubjectID:         subjectID,
			EvidenceKind:      kindPtr,
			IncludeSuperseded: includeSuperseded,
		})
		if e != nil {
			return e
		}
		out = make([]EvidenceRecord, 0, len(rows))
		for _, r := range rows {
			out = append(out, toEvidenceRecordFromSubjectRow(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type subjectAuthInfo struct {
	OwnerIdentityID  *uuid.UUID
	TargetUserID     *uuid.UUID
	ActingAsServicer bool
}

func isAdminForTenant(actor *auth.Identity, tenantID uuid.UUID) bool {
	if actor == nil || tenantID == uuid.Nil {
		return false
	}
	if actor.IsPlatformAdmin {
		return actor.TenantID == uuid.Nil || actor.TenantID == tenantID
	}
	return actor.TenantID == tenantID && actor.Role == auth.RoleAdmin
}

func isServicerForTenant(actor *auth.Identity, tenantID uuid.UUID) bool {
	if actor == nil || tenantID == uuid.Nil {
		return false
	}
	return actor.TenantID == tenantID && actor.Role == RoleServicer
}

func shouldAuditEvidence(actor *auth.Identity, tenantID uuid.UUID, info subjectAuthInfo) bool {
	return isAdminForTenant(actor, tenantID) || isServicerForTenant(actor, tenantID) || info.ActingAsServicer
}

func actorUserPGUUID(actor *auth.Identity, tenantID uuid.UUID) pgtype.UUID {
	if actor == nil || tenantID == uuid.Nil {
		return pgtype.UUID{}
	}
	uid := actor.RealUserID()
	if uid == uuid.Nil || actor.TenantID != tenantID {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: uid, Valid: true}
}

func actorIdentityPGUUID(actor *auth.Identity) pgtype.UUID {
	if actor == nil {
		return pgtype.UUID{}
	}
	id := actor.RealIdentityID()
	if id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func validateTextLengths(issuer string, preserveIssuer bool, notes string, preserveNotes bool) error {
	if !preserveIssuer && len(strings.TrimSpace(issuer)) > maxEvidenceIssuerLen {
		return &FieldError{Field: "issuer", Message: "Issuer must be 200 characters or fewer.", Cause: ErrInvalidEvidenceInput}
	}
	if !preserveNotes && len(strings.TrimSpace(notes)) > maxEvidenceNotesLen {
		return &FieldError{Field: "notes", Message: "Notes must be 2000 characters or fewer.", Cause: ErrInvalidEvidenceInput}
	}
	return nil
}

func validateDateRange(effectiveOn, expiresOn pgtype.Date) error {
	if effectiveOn.Valid && expiresOn.Valid && effectiveOn.Time.After(expiresOn.Time) {
		return &FieldError{Field: "expiresOn", Message: "Expiry date must be on or after the effective date.", Cause: ErrInvalidEvidenceInput}
	}
	return nil
}

func validateSourceIDs(kind EvidenceKind, docID, policyID *uuid.UUID) error {
	if docID != nil && *docID == uuid.Nil {
		return &FieldError{Field: "documentId", Message: "Choose a valid document.", Cause: ErrInvalidEvidenceInput}
	}
	if policyID != nil && *policyID == uuid.Nil {
		return &FieldError{Field: "insurancePolicyId", Message: "Choose a valid insurance policy.", Cause: ErrInvalidEvidenceInput}
	}
	if docID == nil && policyID == nil {
		return &FieldError{Field: "documentId", Message: "Select a document or an insurance policy.", Cause: ErrInvalidEvidenceInput}
	}
	if policyID != nil && kind != EvidenceKindInsurance {
		return &FieldError{Field: "insurancePolicyId", Message: "Only insurance evidence can link an insurance policy.", Cause: ErrInvalidEvidenceInput}
	}
	return nil
}

func parseOptionalDate(field, s string) (pgtype.Date, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return pgtype.Date{}, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}, &FieldError{Field: field, Message: fmt.Sprintf("Enter %s as YYYY-MM-DD.", field), Cause: ErrInvalidEvidenceInput}
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

// resolveAndAuthorizeSubject verifies that the subject exists/is used in the current tenant
// and that actor is permitted to access it, returning subject owner/user context and servicer status.
func resolveAndAuthorizeSubject(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	subjectKind SubjectKind,
	subjectID uuid.UUID,
	evidenceKind EvidenceKind,
	checker ServicerAssignmentChecker,
) (subjectAuthInfo, error) {
	var info subjectAuthInfo
	isAdmin := isAdminForTenant(actor, tenantID)
	isExplicitServicer := !isAdmin && isServicerForTenant(actor, tenantID)
	if !isAdmin && !isExplicitServicer && actor.TenantID != uuid.Nil && actor.TenantID != tenantID {
		return info, ErrNotOwner
	}

	if isExplicitServicer {
		if subjectKind != SubjectKindMooring || (evidenceKind != "" && evidenceKind != EvidenceKindInspectionReport) || checker == nil {
			return info, ErrEvidenceCheckForbidden
		}
	}

	switch subjectKind {
	case SubjectKindPerson:
		u, err := q.GetUserByID(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrSubjectNotFound
		}
		if err != nil {
			return info, err
		}
		uid := u.ID
		info.TargetUserID = &uid
		info.OwnerIdentityID = &u.IdentityID
		if !isAdmin && u.IdentityID != actor.IdentityID {
			return info, ErrNotOwner
		}

	case SubjectKindVessel:
		v, err := q.GetVessel(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrSubjectNotFound
		}
		if err != nil {
			return info, err
		}
		if v.IdentityID.Valid {
			id := uuid.UUID(v.IdentityID.Bytes)
			info.OwnerIdentityID = &id
			if uid, ue := q.GetActiveTenantUserIDByIdentity(ctx, id); ue == nil {
				info.TargetUserID = &uid
			} else if !errors.Is(ue, pgx.ErrNoRows) {
				return info, ue
			}
		}
		if isAdmin {
			used, err := q.VesselUsedAtTenant(ctx, pgtype.UUID{Bytes: subjectID, Valid: true})
			if err != nil {
				return info, err
			}
			if !used {
				return info, ErrSubjectNotFound
			}
		} else {
			if info.OwnerIdentityID == nil || *info.OwnerIdentityID != actor.IdentityID {
				return info, ErrNotOwner
			}
			if v.RemovedAt.Valid {
				return info, ErrSubjectNotFound
			}
		}

	case SubjectKindMooring:
		m, err := q.GetMooring(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrSubjectNotFound
		}
		if err != nil {
			return info, err
		}
		if m.OwnerUserID.Valid {
			ownerUID := uuid.UUID(m.OwnerUserID.Bytes)
			info.TargetUserID = &ownerUID
			u, err := q.GetUserByID(ctx, ownerUID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return info, err
			}
			if err == nil {
				info.OwnerIdentityID = &u.IdentityID
			}
		}
		if isExplicitServicer {
			assigned, err := checker.IsServicerAssignedToMooring(ctx, tenantID, actor, subjectID)
			if err != nil {
				return info, err
			}
			if !assigned {
				return info, ErrEvidenceCheckForbidden
			}
			info.ActingAsServicer = true
		} else if !isAdmin {
			if info.OwnerIdentityID != nil && *info.OwnerIdentityID == actor.IdentityID {
				return info, nil
			}
			if actor.TenantID == tenantID && checker != nil && (evidenceKind == "" || evidenceKind == EvidenceKindInspectionReport) {
				assigned, err := checker.IsServicerAssignedToMooring(ctx, tenantID, actor, subjectID)
				if err != nil {
					return info, err
				}
				if assigned {
					info.ActingAsServicer = true
					return info, nil
				}
			}
			return info, ErrNotOwner
		}

	case SubjectKindApplication:
		app, err := q.GetApplication(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrSubjectNotFound
		}
		if err != nil {
			return info, err
		}
		appUID := app.UserID
		info.TargetUserID = &appUID
		u, err := q.GetUserByID(ctx, app.UserID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return info, err
		}
		if err == nil {
			info.OwnerIdentityID = &u.IdentityID
		}
		if !isAdmin && (info.OwnerIdentityID == nil || *info.OwnerIdentityID != actor.IdentityID) {
			return info, ErrNotOwner
		}

	case SubjectKindPermit:
		pm, err := q.GetPermitForEvidence(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return info, ErrSubjectNotFound
		}
		if err != nil {
			return info, err
		}
		holderUID := pm.HolderUserID
		info.TargetUserID = &holderUID
		u, err := q.GetUserByID(ctx, pm.HolderUserID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return info, err
		}
		if err == nil {
			info.OwnerIdentityID = &u.IdentityID
		}
		if !isAdmin && (info.OwnerIdentityID == nil || *info.OwnerIdentityID != actor.IdentityID) {
			return info, ErrNotOwner
		}

	default:
		return info, &FieldError{Field: "subjectKind", Message: "Choose a valid subject kind.", Cause: ErrInvalidEvidenceInput}
	}

	return info, nil
}

// validateAndLockEvidenceSources enforces strict document and policy ownership/tenancy rules,
// locks referenced document rows with FOR UPDATE in deterministic order, and returns the
// active document IDs to finalize plus any active policy certificate ID to pin on verification.
func validateAndLockEvidenceSources(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	info subjectAuthInfo,
	docID *uuid.UUID,
	policyID *uuid.UUID,
	checker ServicerAssignmentChecker,
	subjectKind SubjectKind,
	subjectID uuid.UUID,
	kind EvidenceKind,
) ([]uuid.UUID, *uuid.UUID, error) {
	isAdmin := isAdminForTenant(actor, tenantID)
	isServicer := !isAdmin && (isServicerForTenant(actor, tenantID) || info.ActingAsServicer)
	if !isAdmin && !isServicer && actor.TenantID != uuid.Nil && actor.TenantID != tenantID {
		return nil, nil, ErrNotOwner
	}

	var polDocID *uuid.UUID
	var polOwnerID uuid.UUID
	if policyID != nil {
		pol, err := q.GetInsurancePolicy(ctx, *policyID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && pol.RemovedAt.Valid) {
			return nil, nil, &FieldError{Field: "insurancePolicyId", Message: "Choose an active insurance policy.", Cause: ErrNotFound}
		}
		if err != nil {
			return nil, nil, err
		}
		if isAdmin {
			if info.OwnerIdentityID == nil || !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != *info.OwnerIdentityID {
				return nil, nil, ErrNotOwner
			}
		} else if !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != actor.IdentityID {
			return nil, nil, ErrNotOwner
		}
		polOwnerID = uuid.UUID(pol.IdentityID.Bytes)
		if pol.DocumentID.Valid {
			id := uuid.UUID(pol.DocumentID.Bytes)
			polDocID = &id
		}
	}

	lockIDs := collectUniqueSortedUUIDs(docID, polDocID)
	lockedDocs := make(map[uuid.UUID]gen.Document, len(lockIDs))
	for _, id := range lockIDs {
		doc, err := q.GetDocumentForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			if docID != nil && id == *docID {
				return nil, nil, &FieldError{Field: "documentId", Message: "Choose an active uploaded document.", Cause: ErrNotFound}
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		lockedDocs[id] = doc
	}

	var finalizeIDs []uuid.UUID
	if docID != nil {
		doc, ok := lockedDocs[*docID]
		if !ok || doc.RemovedAt.Valid || strings.TrimSpace(doc.StorageKey) == "" || doc.SizeBytes <= 0 {
			return nil, nil, &FieldError{Field: "documentId", Message: "Choose an active uploaded document.", Cause: ErrNotFound}
		}
		if doc.TenantID.Valid && uuid.UUID(doc.TenantID.Bytes) != tenantID {
			return nil, nil, ErrNotOwner
		}
		switch {
		case isAdmin:
			ownedBySubject := info.OwnerIdentityID != nil && doc.IdentityID == *info.OwnerIdentityID
			ownedByActor := doc.IdentityID == actor.RealIdentityID()
			if !ownedBySubject && !ownedByActor {
				return nil, nil, ErrNotOwner
			}
		case isServicer:
			if kind != EvidenceKindInspectionReport || subjectKind != SubjectKindMooring || checker == nil {
				return nil, nil, ErrEvidenceCheckForbidden
			}
			if doc.IdentityID != actor.RealIdentityID() {
				return nil, nil, ErrNotOwner
			}
		default:
			if doc.IdentityID != actor.IdentityID {
				return nil, nil, ErrNotOwner
			}
		}
		finalizeIDs = append(finalizeIDs, doc.ID)
	}

	if polDocID != nil {
		polDoc, ok := lockedDocs[*polDocID]
		if !ok {
			return nil, nil, &FieldError{
				Field:   "insurancePolicyId",
				Message: "This insurance policy certificate is not an active uploaded document.",
				Cause:   ErrNotFound,
			}
		}
		if polDoc.TenantID.Valid && uuid.UUID(polDoc.TenantID.Bytes) != tenantID {
			return nil, nil, ErrNotOwner
		}
		if polDoc.IdentityID != polOwnerID {
			return nil, nil, ErrNotOwner
		}
		if polDoc.RemovedAt.Valid || strings.TrimSpace(polDoc.StorageKey) == "" || polDoc.SizeBytes <= 0 {
			return nil, nil, &FieldError{
				Field:   "insurancePolicyId",
				Message: "This insurance policy certificate is not an active uploaded document.",
				Cause:   ErrNotFound,
			}
		}
		if docID == nil || *polDocID != *docID {
			finalizeIDs = append(finalizeIDs, polDoc.ID)
		}
	}

	return finalizeIDs, polDocID, nil
}

// validateAndLockExistingEvidenceSourcesForCheck re-validates and locks source documents and
// insurance policies before transitioning an existing evidence record to 'checked'.
func validateAndLockExistingEvidenceSourcesForCheck(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	info subjectAuthInfo,
	row gen.EvidenceRecord,
) ([]uuid.UUID, *uuid.UUID, error) {
	var docID *uuid.UUID
	if row.DocumentID.Valid {
		id := uuid.UUID(row.DocumentID.Bytes)
		docID = &id
	}
	var polDocID *uuid.UUID
	var polOwnerID uuid.UUID
	if row.InsurancePolicyID.Valid {
		polID := uuid.UUID(row.InsurancePolicyID.Bytes)
		pol, err := q.GetInsurancePolicy(ctx, polID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && pol.RemovedAt.Valid) {
			return nil, nil, &FieldError{Field: "insurancePolicyId", Message: "This insurance policy is no longer available to verify.", Cause: ErrEvidenceSourceUnavailable}
		}
		if err != nil {
			return nil, nil, err
		}
		if info.OwnerIdentityID == nil || !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != *info.OwnerIdentityID {
			return nil, nil, ErrNotOwner
		}
		polOwnerID = uuid.UUID(pol.IdentityID.Bytes)
		if pol.DocumentID.Valid {
			id := uuid.UUID(pol.DocumentID.Bytes)
			polDocID = &id
		}
	}

	lockIDs := collectUniqueSortedUUIDs(docID, polDocID)
	lockedDocs := make(map[uuid.UUID]gen.Document, len(lockIDs))
	for _, id := range lockIDs {
		doc, err := q.GetDocumentForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			if docID != nil && id == *docID {
				return nil, nil, &FieldError{Field: "documentId", Message: "This document is no longer available to verify.", Cause: ErrEvidenceSourceUnavailable}
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		lockedDocs[id] = doc
	}

	var finalizeIDs []uuid.UUID
	if docID != nil {
		doc, ok := lockedDocs[*docID]
		if !ok || doc.RemovedAt.Valid || strings.TrimSpace(doc.StorageKey) == "" || doc.SizeBytes <= 0 {
			return nil, nil, &FieldError{Field: "documentId", Message: "This document is no longer available to verify.", Cause: ErrEvidenceSourceUnavailable}
		}
		if doc.TenantID.Valid && uuid.UUID(doc.TenantID.Bytes) != tenantID {
			return nil, nil, ErrNotOwner
		}
		allowedOwner := (row.SubmittedByIdentityID.Valid && doc.IdentityID == uuid.UUID(row.SubmittedByIdentityID.Bytes)) ||
			(info.OwnerIdentityID != nil && doc.IdentityID == *info.OwnerIdentityID) ||
			doc.IdentityID == actor.RealIdentityID()
		if !allowedOwner {
			return nil, nil, ErrNotOwner
		}
		finalizeIDs = append(finalizeIDs, doc.ID)
	}

	if polDocID != nil {
		polDoc, ok := lockedDocs[*polDocID]
		if !ok {
			return nil, nil, &FieldError{
				Field:   "insurancePolicyId",
				Message: "This insurance policy certificate is no longer available to verify.",
				Cause:   ErrEvidenceSourceUnavailable,
			}
		}
		if polDoc.TenantID.Valid && uuid.UUID(polDoc.TenantID.Bytes) != tenantID {
			return nil, nil, ErrNotOwner
		}
		if polDoc.IdentityID != polOwnerID {
			return nil, nil, ErrNotOwner
		}
		if polDoc.RemovedAt.Valid || strings.TrimSpace(polDoc.StorageKey) == "" || polDoc.SizeBytes <= 0 {
			return nil, nil, &FieldError{
				Field:   "insurancePolicyId",
				Message: "This insurance policy certificate is no longer available to verify.",
				Cause:   ErrEvidenceSourceUnavailable,
			}
		}
		if docID == nil || *polDocID != *docID {
			finalizeIDs = append(finalizeIDs, polDoc.ID)
		}
	}

	return finalizeIDs, polDocID, nil
}

func collectUniqueSortedUUIDs(ids ...*uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(ids))
	for _, ptr := range ids {
		if ptr == nil || *ptr == uuid.Nil {
			continue
		}
		dup := false
		for _, existing := range out {
			if existing == *ptr {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, *ptr)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func buildInsertParams(
	tenantID uuid.UUID,
	actor *auth.Identity,
	kind EvidenceKind,
	subjectKind SubjectKind,
	subjectID uuid.UUID,
	docID, policyID *uuid.UUID,
	issuer string,
	effectiveOn, expiresOn pgtype.Date,
	notes string,
	markChecked bool,
	now time.Time,
) gen.InsertEvidenceRecordParams {
	userID := actorUserPGUUID(actor, tenantID)
	identityID := actorIdentityPGUUID(actor)
	state := string(VerificationUnverified)
	var checkedByUser, checkedByIdentity pgtype.UUID
	var checkedAt pgtype.Timestamptz
	if markChecked {
		state = string(VerificationChecked)
		checkedByUser = userID
		checkedByIdentity = identityID
		checkedAt = pgtype.Timestamptz{Time: now, Valid: true}
	}

	return gen.InsertEvidenceRecordParams{
		TenantID:              tenantID,
		EvidenceKind:          string(kind),
		SubjectKind:           string(subjectKind),
		SubjectID:             subjectID,
		DocumentID:            pgUUID(docID),
		InsurancePolicyID:     pgUUID(policyID),
		Issuer:                strings.TrimSpace(issuer),
		EffectiveOn:           effectiveOn,
		ExpiresOn:             expiresOn,
		Notes:                 strings.TrimSpace(notes),
		VerificationState:     state,
		CheckedByUserID:       checkedByUser,
		CheckedByIdentityID:   checkedByIdentity,
		CheckedAt:             checkedAt,
		SubmittedByUserID:     userID,
		SubmittedByIdentityID: identityID,
	}
}

func evidenceAuditDetail(rec EvidenceRecord, priorID *uuid.UUID) map[string]any {
	d := map[string]any{
		"evidenceId":        rec.ID.String(),
		"evidenceKind":      string(rec.EvidenceKind),
		"subjectKind":       string(rec.SubjectKind),
		"subjectId":         rec.SubjectID.String(),
		"verificationState": string(rec.VerificationState),
	}
	if rec.DocumentID != nil {
		d["documentId"] = rec.DocumentID.String()
	}
	if rec.InsurancePolicyID != nil {
		d["insurancePolicyId"] = rec.InsurancePolicyID.String()
	}
	if priorID != nil {
		d["priorEvidenceId"] = priorID.String()
	}
	return d
}

func writeEvidenceAudit(ctx context.Context, q *gen.Queries, tenantID uuid.UUID, actor *auth.Identity, targetUserID *uuid.UUID, action string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tenantID,
		ActorUserID:     actorUserPGUUID(actor, tenantID),
		ActorIdentityID: actorIdentityPGUUID(actor),
		ActorEmail:      actor.RealEmail(),
		Action:          action,
		TargetUserID:    pgUUID(targetUserID),
		Detail:          raw,
	})
}

func evidenceKindPhrase(kind EvidenceKind) string {
	switch kind {
	case EvidenceKindInsurance:
		return "insurance evidence"
	case EvidenceKindRegistration:
		return "registration evidence"
	case EvidenceKindResidency:
		return "residency evidence"
	case EvidenceKindInspectionReport:
		return "inspection report"
	default:
		return "evidence"
	}
}

func recordEvidenceFeed(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	info subjectAuthInfo,
	rec EvidenceRecord,
	feedKind string,
	summaryFn func(name string) string,
	extraDetail map[string]any,
) error {
	return feed.Guard(ctx, q, feedKind, func() error {
		detail := evidenceAuditDetail(rec, nil)
		for k, v := range extraDetail {
			detail[k] = v
		}
		ev := feed.Event{
			Kind:   feedKind,
			Detail: detail,
		}
		switch rec.SubjectKind {
		case SubjectKindPerson:
			sid := rec.SubjectID
			ev.SubjectUserID = &sid
			ev.Link = "/admin/users/" + sid.String()
		case SubjectKindVessel:
			vid := rec.SubjectID
			ev.VesselID = &vid
			ev.Link = "/admin/vessels/" + vid.String()
			if v, err := q.GetVessel(ctx, vid); err == nil {
				ev.VesselName = v.Name
			}
			if uid, err := feed.MemberHere(ctx, q, info.TargetUserID); err == nil {
				ev.SubjectUserID = uid
			}
		case SubjectKindMooring:
			m, err := feed.LoadMooring(ctx, q, rec.SubjectID)
			if err != nil {
				return err
			}
			mid := rec.SubjectID
			ev.MooringID = &mid
			ev.SubjectUserID = m.OwnerUserID
			ev.SubjectName = m.OwnerName
			ev.Link = m.Link()
		case SubjectKindApplication:
			a, err := feed.LoadApplication(ctx, q, rec.SubjectID)
			if err != nil {
				return err
			}
			ev.ApplicationID = &a.ID
			ev.SubjectUserID = &a.UserID
			ev.SubjectName = a.SubjectName
			ev.VesselID = a.VesselID
			ev.VesselName = a.VesselName
			ev.MooringID = a.MooringID
			ev.PermitID = a.PermitID
			ev.Link = a.Link()
		case SubjectKindPermit:
			p, err := feed.LoadPermit(ctx, q, rec.SubjectID)
			if err != nil {
				return err
			}
			ev.PermitID = &p.ID
			ev.SubjectUserID = &p.HolderID
			ev.SubjectName = p.HolderName
			ev.ApplicationID = p.ApplicationID
			ev.MooringID = p.MooringID
			ev.VesselID = p.VesselID
			ev.VesselName = p.VesselName
			ev.Link = p.Link()
		}

		if _, hasCtxActor := feed.ActorFrom(ctx); hasCtxActor {
			return feed.RecordActing(ctx, q, tenantID, ev, summaryFn)
		}

		actorKind := feed.ActorResident
		fallbackName := "Customer"
		if shouldAuditEvidence(actor, tenantID, info) {
			actorKind = feed.ActorStaff
			fallbackName = "Staff"
		}
		actorUID, err := feed.MemberHere(ctx, q, uuidPtr(actorUserPGUUID(actor, tenantID)))
		if err != nil {
			return err
		}
		actorName := feed.Or(actor.RealDisplayName(), actor.RealEmail())
		if actorName == "" {
			actorName, err = feed.Name(ctx, q, actorUID, fallbackName)
			if err != nil {
				return err
			}
		}
		ev.ActorKind = actorKind
		ev.ActorUserID = actorUID
		ev.ActorIdentityID = uuidPtr(actorIdentityPGUUID(actor))
		ev.ActorName = actorName
		ev.Summary = summaryFn(actorName)
		return feed.Record(ctx, q, tenantID, ev)
	})
}

func mapEvidenceRecordFields(
	id, tenantID uuid.UUID,
	evidenceKind, subjectKind string,
	subjectID uuid.UUID,
	documentID, insurancePolicyID pgtype.UUID,
	issuer string,
	effectiveOn, expiresOn pgtype.Date,
	notes, verificationState string,
	checkedByUserID, checkedByIdentityID pgtype.UUID,
	checkedAt pgtype.Timestamptz,
	submittedByUserID, submittedByIdentityID pgtype.UUID,
	supersededAt pgtype.Timestamptz,
	supersededByID pgtype.UUID,
	createdAt, updatedAt pgtype.Timestamptz,
	checkedByName, submittedByName string,
	policyDocumentID pgtype.UUID,
) EvidenceRecord {
	out := EvidenceRecord{
		ID:                    id,
		TenantID:              tenantID,
		EvidenceKind:          EvidenceKind(evidenceKind),
		SubjectKind:           SubjectKind(subjectKind),
		SubjectID:             subjectID,
		DocumentID:            uuidPtr(documentID),
		PolicyDocumentID:      uuidPtr(policyDocumentID),
		InsurancePolicyID:     uuidPtr(insurancePolicyID),
		Issuer:                issuer,
		Notes:                 notes,
		VerificationState:     VerificationState(verificationState),
		CheckedByUserID:       uuidPtr(checkedByUserID),
		CheckedByIdentityID:   uuidPtr(checkedByIdentityID),
		CheckedByName:         checkedByName,
		SubmittedByUserID:     uuidPtr(submittedByUserID),
		SubmittedByIdentityID: uuidPtr(submittedByIdentityID),
		SubmittedByName:       submittedByName,
		SupersededByID:        uuidPtr(supersededByID),
		CreatedAt:             createdAt.Time,
		UpdatedAt:             updatedAt.Time,
	}
	if effectiveOn.Valid {
		s := effectiveOn.Time.Format("2006-01-02")
		out.EffectiveOn = &s
	}
	if expiresOn.Valid {
		s := expiresOn.Time.Format("2006-01-02")
		out.ExpiresOn = &s
	}
	if checkedAt.Valid {
		t := checkedAt.Time
		out.CheckedAt = &t
	}
	if supersededAt.Valid {
		t := supersededAt.Time
		out.SupersededAt = &t
	}
	return out
}

func toEvidenceRecordFromGet(r gen.GetEvidenceRecordRow) EvidenceRecord {
	return mapEvidenceRecordFields(
		r.ID, r.TenantID, r.EvidenceKind, r.SubjectKind, r.SubjectID,
		r.DocumentID, r.InsurancePolicyID, r.Issuer, r.EffectiveOn, r.ExpiresOn, r.Notes,
		r.VerificationState, r.CheckedByUserID, r.CheckedByIdentityID, r.CheckedAt,
		r.SubmittedByUserID, r.SubmittedByIdentityID, r.SupersededAt, r.SupersededByID,
		r.CreatedAt, r.UpdatedAt, r.CheckedByName, r.SubmittedByName, r.PolicyDocumentID,
	)
}

func toEvidenceRecordFromSubjectRow(r gen.ListEvidenceBySubjectRow) EvidenceRecord {
	return mapEvidenceRecordFields(
		r.ID, r.TenantID, r.EvidenceKind, r.SubjectKind, r.SubjectID,
		r.DocumentID, r.InsurancePolicyID, r.Issuer, r.EffectiveOn, r.ExpiresOn, r.Notes,
		r.VerificationState, r.CheckedByUserID, r.CheckedByIdentityID, r.CheckedAt,
		r.SubmittedByUserID, r.SubmittedByIdentityID, r.SupersededAt, r.SupersededByID,
		r.CreatedAt, r.UpdatedAt, r.CheckedByName, r.SubmittedByName, r.PolicyDocumentID,
	)
}

func toEvidenceRecordFromAdminUserRow(r gen.ListEvidenceForAdminUserRow) EvidenceRecord {
	return mapEvidenceRecordFields(
		r.ID, r.TenantID, r.EvidenceKind, r.SubjectKind, r.SubjectID,
		r.DocumentID, r.InsurancePolicyID, r.Issuer, r.EffectiveOn, r.ExpiresOn, r.Notes,
		r.VerificationState, r.CheckedByUserID, r.CheckedByIdentityID, r.CheckedAt,
		r.SubmittedByUserID, r.SubmittedByIdentityID, r.SupersededAt, r.SupersededByID,
		r.CreatedAt, r.UpdatedAt, r.CheckedByName, r.SubmittedByName, r.PolicyDocumentID,
	)
}

func toEvidenceRecordFromAdminVesselRow(r gen.ListEvidenceForAdminVesselRow) EvidenceRecord {
	return mapEvidenceRecordFields(
		r.ID, r.TenantID, r.EvidenceKind, r.SubjectKind, r.SubjectID,
		r.DocumentID, r.InsurancePolicyID, r.Issuer, r.EffectiveOn, r.ExpiresOn, r.Notes,
		r.VerificationState, r.CheckedByUserID, r.CheckedByIdentityID, r.CheckedAt,
		r.SubmittedByUserID, r.SubmittedByIdentityID, r.SupersededAt, r.SupersededByID,
		r.CreatedAt, r.UpdatedAt, r.CheckedByName, r.SubmittedByName, r.PolicyDocumentID,
	)
}

func toEvidenceRecordFromMyRow(r gen.ListMyEvidenceRecordsRow) EvidenceRecord {
	return mapEvidenceRecordFields(
		r.ID, r.TenantID, r.EvidenceKind, r.SubjectKind, r.SubjectID,
		r.DocumentID, r.InsurancePolicyID, r.Issuer, r.EffectiveOn, r.ExpiresOn, r.Notes,
		r.VerificationState, r.CheckedByUserID, r.CheckedByIdentityID, r.CheckedAt,
		r.SubmittedByUserID, r.SubmittedByIdentityID, r.SupersededAt, r.SupersededByID,
		r.CreatedAt, r.UpdatedAt, r.CheckedByName, r.SubmittedByName, r.PolicyDocumentID,
	)
}

func uuidPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}
