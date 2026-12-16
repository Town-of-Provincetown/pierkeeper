package documents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// RoleServicer is the role key reserved for Mooring Servicers (#44).
// Until #44 adds the role to users_role_check and mooring assignments,
// callers inject a ServicerAssignmentChecker to authorize assigned moorings.
const RoleServicer = "servicer"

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
	ErrEvidenceNotFound       = errors.New("evidence record not found")
	ErrEvidenceSuperseded     = errors.New("superseded evidence record is read-only")
	ErrEvidenceCheckForbidden = errors.New("not authorized to verify this evidence")
	ErrInvalidEvidenceInput   = errors.New("invalid evidence input")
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

// EvidenceRecord is the typed evidence metadata DTO stored separately from documents
// and insurance_policies rows.
type EvidenceRecord struct {
	ID                    uuid.UUID
	TenantID              uuid.UUID
	EvidenceKind          EvidenceKind
	SubjectKind           SubjectKind
	SubjectID             uuid.UUID
	DocumentID            *uuid.UUID
	InsurancePolicyID     *uuid.UUID
	Issuer                string
	EffectiveOn           *string
	ExpiresOn             *string
	Notes                 string
	VerificationState     VerificationState
	CheckedByUserID       *uuid.UUID
	CheckedByIdentityID   *uuid.UUID
	CheckedAt             *time.Time
	SubmittedByUserID     *uuid.UUID
	SubmittedByIdentityID *uuid.UUID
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
type UpdateEvidenceMetadataInput struct {
	Issuer           string
	EffectiveOn      string
	ExpiresOn        string
	ClearEffectiveOn bool
	ClearExpiresOn   bool
	Notes            string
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
	if isServicerForTenant(actor, tenantID) {
		if kind != EvidenceKindInspectionReport || subjectKind != SubjectKindMooring || checker == nil {
			return false, nil
		}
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
func (s *EvidenceService) CreateEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, in CreateEvidenceInput) (EvidenceRecord, error) {
	if tenantID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: tenant is required", ErrInvalidEvidenceInput)
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}
	if !ValidEvidenceKind(in.EvidenceKind) {
		return EvidenceRecord{}, fmt.Errorf("%w: unsupported evidence kind %q", ErrInvalidEvidenceInput, in.EvidenceKind)
	}
	if !ValidSubjectKind(in.SubjectKind) {
		return EvidenceRecord{}, fmt.Errorf("%w: unsupported subject kind %q", ErrInvalidEvidenceInput, in.SubjectKind)
	}
	if in.SubjectID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: subject id is required", ErrInvalidEvidenceInput)
	}
	if err := validateSourceIDs(in.EvidenceKind, in.DocumentID, in.InsurancePolicyID); err != nil {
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
		subjectOwner, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, in.SubjectKind, in.SubjectID, in.EvidenceKind, s.servicerChecker)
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
		if e := validateEvidenceSources(ctx, q, tenantID, actor, subjectOwner, in.DocumentID, in.InsurancePolicyID, s.servicerChecker, in.SubjectKind, in.SubjectID, in.EvidenceKind); e != nil {
			return e
		}

		params := buildInsertParams(tenantID, actor, in.EvidenceKind, in.SubjectKind, in.SubjectID, in.DocumentID, in.InsurancePolicyID, in.Issuer, effectiveOn, expiresOn, in.Notes, in.MarkChecked, time.Now().UTC())
		row, e := q.InsertEvidenceRecord(ctx, params)
		if e != nil {
			return e
		}
		created = toEvidenceRecord(row)
		return nil
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return created, nil
}

// MarkEvidenceChecked transitions an active evidence record to 'checked'.
// Refuses superseded rows with ErrEvidenceSuperseded and unauthorized actors with ErrEvidenceCheckForbidden.
func (s *EvidenceService) MarkEvidenceChecked(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, evidenceID uuid.UUID) (EvidenceRecord, error) {
	if tenantID == uuid.Nil || evidenceID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: tenant and evidence id are required", ErrInvalidEvidenceInput)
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
		if row.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		allowed, ve := s.CanVerify(ctx, tenantID, actor, EvidenceKind(row.EvidenceKind), SubjectKind(row.SubjectKind), row.SubjectID)
		if ve != nil {
			return ve
		}
		if !allowed {
			return ErrEvidenceCheckForbidden
		}
		now := time.Now().UTC()
		res, e := q.MarkEvidenceChecked(ctx, gen.MarkEvidenceCheckedParams{
			CheckedByUserID:     actorUserPGUUID(actor, tenantID),
			CheckedByIdentityID: pgtype.UUID{Bytes: actor.IdentityID, Valid: true},
			CheckedAt:           pgtype.Timestamptz{Time: now, Valid: true},
			ID:                  evidenceID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceSuperseded
		}
		if e != nil {
			return e
		}
		updated = toEvidenceRecord(res)
		return nil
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
	if tenantID == uuid.Nil || evidenceID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: tenant and evidence id are required", ErrInvalidEvidenceInput)
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
	}
	if in.ClearEffectiveOn && strings.TrimSpace(in.EffectiveOn) != "" {
		return EvidenceRecord{}, fmt.Errorf("%w: cannot both set and clear effectiveOn", ErrInvalidEvidenceInput)
	}
	if in.ClearExpiresOn && strings.TrimSpace(in.ExpiresOn) != "" {
		return EvidenceRecord{}, fmt.Errorf("%w: cannot both set and clear expiresOn", ErrInvalidEvidenceInput)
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
		if row.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		if _, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, SubjectKind(row.SubjectKind), row.SubjectID, EvidenceKind(row.EvidenceKind), s.servicerChecker); e != nil {
			return e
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

		res, e := q.UpdateEvidenceMetadata(ctx, gen.UpdateEvidenceMetadataParams{
			Issuer:      strings.TrimSpace(in.Issuer),
			EffectiveOn: resultingEffectiveOn,
			ExpiresOn:   resultingExpiresOn,
			Notes:       strings.TrimSpace(in.Notes),
			ID:          evidenceID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrEvidenceSuperseded
		}
		if e != nil {
			return e
		}
		updated = toEvidenceRecord(res)
		return nil
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return updated, nil
}

// ReplaceEvidence atomically inserts a replacement evidence record and marks the prior row
// superseded (superseded_at + superseded_by_id) in one WithTenantTx.
// Refuses already-superseded rows with ErrEvidenceSuperseded so history stays read-only.
func (s *EvidenceService) ReplaceEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, priorID uuid.UUID, in ReplaceEvidenceInput) (EvidenceRecord, error) {
	if tenantID == uuid.Nil || priorID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: tenant and prior evidence id are required", ErrInvalidEvidenceInput)
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return EvidenceRecord{}, ErrEvidenceCheckForbidden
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
		if prior.SupersededAt.Valid {
			return ErrEvidenceSuperseded
		}
		kind := EvidenceKind(prior.EvidenceKind)
		subjectKind := SubjectKind(prior.SubjectKind)
		if e := validateSourceIDs(kind, in.DocumentID, in.InsurancePolicyID); e != nil {
			return e
		}
		subjectOwner, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, subjectKind, prior.SubjectID, kind, s.servicerChecker)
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
		if e := validateEvidenceSources(ctx, q, tenantID, actor, subjectOwner, in.DocumentID, in.InsurancePolicyID, s.servicerChecker, subjectKind, prior.SubjectID, kind); e != nil {
			return e
		}

		now := time.Now().UTC()
		params := buildInsertParams(tenantID, actor, kind, subjectKind, prior.SubjectID, in.DocumentID, in.InsurancePolicyID, in.Issuer, effectiveOn, expiresOn, in.Notes, in.MarkChecked, now)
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
		replacement = toEvidenceRecord(newRow)
		return nil
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return replacement, nil
}

// GetEvidence reads one typed evidence record inside WithTenantTx after verifying subject access.
func (s *EvidenceService) GetEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, evidenceID uuid.UUID) (EvidenceRecord, error) {
	if tenantID == uuid.Nil || evidenceID == uuid.Nil {
		return EvidenceRecord{}, fmt.Errorf("%w: tenant and evidence id are required", ErrInvalidEvidenceInput)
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
		out = toEvidenceRecord(row)
		return nil
	})
	if err != nil {
		return EvidenceRecord{}, err
	}
	return out, nil
}

// ListEvidence returns active (and optionally superseded historical) evidence records for a subject.
func (s *EvidenceService) ListEvidence(ctx context.Context, tenantID uuid.UUID, actor *auth.Identity, subjectKind SubjectKind, subjectID uuid.UUID, kindFilter *EvidenceKind, includeSuperseded bool) ([]EvidenceRecord, error) {
	if tenantID == uuid.Nil || !ValidSubjectKind(subjectKind) || subjectID == uuid.Nil {
		return nil, fmt.Errorf("%w: valid tenant, subjectKind, and subjectID are required", ErrInvalidEvidenceInput)
	}
	if actor == nil || actor.IdentityID == uuid.Nil {
		return nil, ErrEvidenceCheckForbidden
	}
	var kindPtr *string
	if kindFilter != nil {
		if !ValidEvidenceKind(*kindFilter) {
			return nil, fmt.Errorf("%w: unsupported evidence kind %q", ErrInvalidEvidenceInput, *kindFilter)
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
		if _, e := resolveAndAuthorizeSubject(ctx, q, tenantID, actor, subjectKind, subjectID, effectiveKind, s.servicerChecker); e != nil {
			return e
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
			out = append(out, toEvidenceRecord(r))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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

func actorUserPGUUID(actor *auth.Identity, tenantID uuid.UUID) pgtype.UUID {
	if actor == nil || actor.MembershipID == uuid.Nil || tenantID == uuid.Nil {
		return pgtype.UUID{}
	}
	if actor.TenantID != tenantID {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: actor.MembershipID, Valid: true}
}

func validateDateRange(effectiveOn, expiresOn pgtype.Date) error {
	if effectiveOn.Valid && expiresOn.Valid && effectiveOn.Time.After(expiresOn.Time) {
		return fmt.Errorf("%w: effectiveOn must be on or before expiresOn", ErrInvalidEvidenceInput)
	}
	return nil
}

func validateSourceIDs(kind EvidenceKind, docID, policyID *uuid.UUID) error {
	if docID != nil && *docID == uuid.Nil {
		return fmt.Errorf("%w: documentId cannot be nil uuid", ErrInvalidEvidenceInput)
	}
	if policyID != nil && *policyID == uuid.Nil {
		return fmt.Errorf("%w: insurancePolicyId cannot be nil uuid", ErrInvalidEvidenceInput)
	}
	if docID == nil && policyID == nil {
		return fmt.Errorf("%w: documentId or insurancePolicyId is required", ErrInvalidEvidenceInput)
	}
	if policyID != nil && kind != EvidenceKindInsurance {
		return fmt.Errorf("%w: insurancePolicyId is only valid for insurance evidence", ErrInvalidEvidenceInput)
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
		return pgtype.Date{}, fmt.Errorf("%w: %s must use YYYY-MM-DD", ErrInvalidEvidenceInput, field)
	}
	return pgtype.Date{Time: t, Valid: true}, nil
}

// resolveAndAuthorizeSubject verifies that the subject exists/is used in the current tenant
// and that actor is permitted to access it, returning the subject owner's identity_id (if any).
func resolveAndAuthorizeSubject(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	subjectKind SubjectKind,
	subjectID uuid.UUID,
	evidenceKind EvidenceKind,
	checker ServicerAssignmentChecker,
) (*uuid.UUID, error) {
	isAdmin := isAdminForTenant(actor, tenantID)
	isServicer := !isAdmin && isServicerForTenant(actor, tenantID)
	if !isAdmin && !isServicer && actor.TenantID != uuid.Nil && actor.TenantID != tenantID {
		return nil, ErrNotOwner
	}

	if isServicer {
		if subjectKind != SubjectKindMooring || (evidenceKind != "" && evidenceKind != EvidenceKindInspectionReport) || checker == nil {
			return nil, ErrEvidenceCheckForbidden
		}
	}

	var ownerIdentityID *uuid.UUID
	switch subjectKind {
	case SubjectKindPerson:
		u, err := q.GetUserByID(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubjectNotFound
		}
		if err != nil {
			return nil, err
		}
		ownerIdentityID = &u.IdentityID
		if !isAdmin && u.IdentityID != actor.IdentityID {
			return nil, ErrNotOwner
		}

	case SubjectKindVessel:
		v, err := q.GetVessel(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubjectNotFound
		}
		if err != nil {
			return nil, err
		}
		if v.IdentityID.Valid {
			id := uuid.UUID(v.IdentityID.Bytes)
			ownerIdentityID = &id
		}
		if isAdmin {
			used, err := q.VesselUsedAtTenant(ctx, pgtype.UUID{Bytes: subjectID, Valid: true})
			if err != nil {
				return nil, err
			}
			if !used {
				return nil, ErrSubjectNotFound
			}
		} else {
			if v.RemovedAt.Valid {
				return nil, ErrSubjectNotFound
			}
			if ownerIdentityID == nil || *ownerIdentityID != actor.IdentityID {
				return nil, ErrNotOwner
			}
		}

	case SubjectKindMooring:
		m, err := q.GetMooring(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubjectNotFound
		}
		if err != nil {
			return nil, err
		}
		if m.OwnerUserID.Valid {
			u, err := q.GetUserByID(ctx, uuid.UUID(m.OwnerUserID.Bytes))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if err == nil {
				ownerIdentityID = &u.IdentityID
			}
		}
		if isServicer {
			assigned, err := checker.IsServicerAssignedToMooring(ctx, tenantID, actor, subjectID)
			if err != nil {
				return nil, err
			}
			if !assigned {
				return nil, ErrEvidenceCheckForbidden
			}
		} else if !isAdmin {
			if ownerIdentityID == nil || *ownerIdentityID != actor.IdentityID {
				return nil, ErrNotOwner
			}
		}

	case SubjectKindApplication:
		app, err := q.GetApplication(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubjectNotFound
		}
		if err != nil {
			return nil, err
		}
		u, err := q.GetUserByID(ctx, app.UserID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			ownerIdentityID = &u.IdentityID
		}
		if !isAdmin && (ownerIdentityID == nil || *ownerIdentityID != actor.IdentityID) {
			return nil, ErrNotOwner
		}

	case SubjectKindPermit:
		pm, err := q.GetPermitForEvidence(ctx, subjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSubjectNotFound
		}
		if err != nil {
			return nil, err
		}
		u, err := q.GetUserByID(ctx, pm.HolderUserID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			ownerIdentityID = &u.IdentityID
		}
		if !isAdmin && (ownerIdentityID == nil || *ownerIdentityID != actor.IdentityID) {
			return nil, ErrNotOwner
		}

	default:
		return nil, fmt.Errorf("%w: unsupported subject kind %q", ErrInvalidEvidenceInput, subjectKind)
	}

	return ownerIdentityID, nil
}

// validateEvidenceSources enforces strict document and policy ownership/tenancy rules
// so attaching a document_id or insurance_policy_id never leaks unpermitted records.
func validateEvidenceSources(
	ctx context.Context,
	q *gen.Queries,
	tenantID uuid.UUID,
	actor *auth.Identity,
	subjectOwnerIdentityID *uuid.UUID,
	docID *uuid.UUID,
	policyID *uuid.UUID,
	checker ServicerAssignmentChecker,
	subjectKind SubjectKind,
	subjectID uuid.UUID,
	kind EvidenceKind,
) error {
	isAdmin := isAdminForTenant(actor, tenantID)
	isServicer := !isAdmin && isServicerForTenant(actor, tenantID)
	if !isAdmin && !isServicer && actor.TenantID != uuid.Nil && actor.TenantID != tenantID {
		return ErrNotOwner
	}

	if docID != nil {
		doc, err := q.GetDocument(ctx, *docID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && doc.RemovedAt.Valid) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if doc.TenantID.Valid && uuid.UUID(doc.TenantID.Bytes) != tenantID {
			return ErrNotOwner
		}
		switch {
		case isAdmin:
			ownedBySubject := subjectOwnerIdentityID != nil && doc.IdentityID == *subjectOwnerIdentityID
			ownedByActor := doc.IdentityID == actor.IdentityID
			if !ownedBySubject && !ownedByActor {
				return ErrNotOwner
			}
		case isServicer:
			if kind != EvidenceKindInspectionReport || subjectKind != SubjectKindMooring || checker == nil {
				return ErrEvidenceCheckForbidden
			}
			if doc.IdentityID != actor.IdentityID {
				return ErrNotOwner
			}
		default:
			if doc.IdentityID != actor.IdentityID {
				return ErrNotOwner
			}
		}
	}

	if policyID != nil {
		pol, err := q.GetInsurancePolicy(ctx, *policyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if pol.RemovedAt.Valid {
			return ErrNotFound
		}
		if isAdmin {
			if subjectOwnerIdentityID == nil || !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != *subjectOwnerIdentityID {
				return ErrNotOwner
			}
		} else if !pol.IdentityID.Valid || uuid.UUID(pol.IdentityID.Bytes) != actor.IdentityID {
			return ErrNotOwner
		}
	}

	return nil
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
	identityID := pgtype.UUID{Bytes: actor.IdentityID, Valid: true}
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

func toEvidenceRecord(r gen.EvidenceRecord) EvidenceRecord {
	out := EvidenceRecord{
		ID:                r.ID,
		TenantID:          r.TenantID,
		EvidenceKind:      EvidenceKind(r.EvidenceKind),
		SubjectKind:       SubjectKind(r.SubjectKind),
		SubjectID:         r.SubjectID,
		DocumentID:        uuidPtr(r.DocumentID),
		InsurancePolicyID: uuidPtr(r.InsurancePolicyID),
		Issuer:            r.Issuer,
		Notes:             r.Notes,
		VerificationState: VerificationState(r.VerificationState),
		CheckedByUserID:   uuidPtr(r.CheckedByUserID),
		CheckedByIdentityID: uuidPtr(r.CheckedByIdentityID),
		SubmittedByUserID: uuidPtr(r.SubmittedByUserID),
		SubmittedByIdentityID: uuidPtr(r.SubmittedByIdentityID),
		SupersededByID:    uuidPtr(r.SupersededByID),
		CreatedAt:         r.CreatedAt.Time,
		UpdatedAt:         r.UpdatedAt.Time,
	}
	if r.EffectiveOn.Valid {
		s := r.EffectiveOn.Time.Format("2006-01-02")
		out.EffectiveOn = &s
	}
	if r.ExpiresOn.Valid {
		s := r.ExpiresOn.Time.Format("2006-01-02")
		out.ExpiresOn = &s
	}
	if r.CheckedAt.Valid {
		t := r.CheckedAt.Time
		out.CheckedAt = &t
	}
	if r.SupersededAt.Valid {
		t := r.SupersededAt.Time
		out.SupersededAt = &t
	}
	return out
}

func uuidPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}
