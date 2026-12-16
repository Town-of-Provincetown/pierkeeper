// Package relationships stores and queries tenant-scoped dated relationships
// between people, organizations, vessels, and moorings (#188, GH151-P02).
//
// Authority uses two roles only: manager and associate (never owner).
// Descriptive context stays separate from authority, and ending a link sets
// end_at without deleting historical rows.
package relationships

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

const (
	EndpointPerson       = "person"
	EndpointOrganization = "organization"
	EndpointVessel       = "vessel"
	EndpointMooring      = "mooring"

	// RoleManager grants full edit and billing authority for the linked record.
	RoleManager = "manager"
	// RoleAssociate grants read-only visibility and contact status with zero edit or billing rights.
	RoleAssociate = "associate"

	ContextNone      = ""
	ContextEmergency = "emergency"
	ContextHousehold = "household"
	ContextAgent     = "agent"
	ContextCrew      = "crew"
	ContextServicer  = "servicer"
	ContextCaptain   = "captain"
	ContextBilling   = "billing"
	ContextOther     = "other"

	SourceStaffEntry       = "staff_entry"
	SourceApplication      = "application"
	SourceDocumentEvidence = "document_evidence"
	SourceImportMigration  = "import_migration"
	SourceSelfService      = "self_service"

	StatusActive     = "active"
	StatusHistorical = "historical"
	StatusAll        = "all"

	DirectionOutgoing = "outgoing"
	DirectionIncoming = "incoming"

	MaxSourceRefLen = 200
	MaxNotesLen     = 500
)

var (
	ErrNotFound         = errors.New("relationship not found")
	ErrEndpointNotFound = errors.New("relationship endpoint not found in this municipality")
	ErrSelfLink         = errors.New("a record cannot link to itself")
	ErrDuplicateActive  = errors.New("an active relationship with this role already exists")
	ErrOverlap          = errors.New("this date window overlaps an existing relationship with the same role")
	ErrAlreadyEnded     = errors.New("this relationship has already ended")
)

// ValidationError describes a field-level input refusal.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// EndpointNotFoundError identifies which endpoint does not exist in the municipality.
type EndpointNotFoundError struct {
	Field    string
	Endpoint Endpoint
}

func (e *EndpointNotFoundError) Error() string { return ErrEndpointNotFound.Error() }
func (e *EndpointNotFoundError) Unwrap() error { return ErrEndpointNotFound }

// Endpoint identifies one record inside a municipality.
// Person uses users.id, organization uses organization_town_records.id,
// vessel uses vessels.id (authorized via tenant_vessel_usage), and mooring uses moorings.id.
type Endpoint struct {
	Kind string
	ID   uuid.UUID
}

// Actor identifies the staff member or system actor recording or ending a relationship.
type Actor struct {
	IdentityID *uuid.UUID
	UserID     *uuid.UUID
}

// Relationship is one dated tenant-scoped link row.
type Relationship struct {
	ID                   uuid.UUID
	TenantID             uuid.UUID
	Subject              Endpoint
	Object               Endpoint
	Role                 string
	ContextKind          string
	Notes                string
	StartAt              time.Time
	EndAt                *time.Time
	Active               bool
	SourceKind           string
	SourceRef            *string
	RecordedByIdentityID *uuid.UUID
	RecordedByUserID     *uuid.UUID
	RecordedAt           time.Time
	EndedByIdentityID    *uuid.UUID
	EndedByUserID        *uuid.UUID
	EndedRecordedAt      *time.Time
	UpdatedAt            time.Time
}

// CreateInput holds parameters for creating one dated relationship.
type CreateInput struct {
	Subject     Endpoint
	Object      Endpoint
	Role        string
	ContextKind string
	Notes       string
	StartAt     *time.Time
	EndAt       *time.Time
	SourceKind  string
	SourceRef   *string
}

// Service validates, writes, ends, and queries dated relationships inside WithTenantTx.
type Service struct {
	store *db.Store
	now   func() time.Time
}

// NewService creates a relationship service backed by store.
func NewService(store *db.Store) *Service {
	return &Service{
		store: store,
		now:   func() time.Time { return time.Now().UTC() },
	}
}

// IsValidEndpointKind reports whether kind is a supported relationship endpoint kind.
func IsValidEndpointKind(kind string) bool {
	switch kind {
	case EndpointPerson, EndpointOrganization, EndpointVessel, EndpointMooring:
		return true
	default:
		return false
	}
}

// IsValidRole reports whether role is an allowed authority role (manager or associate only).
func IsValidRole(role string) bool {
	return role == RoleManager || role == RoleAssociate
}

// IsValidContextKind reports whether kind is an allowed descriptive context value.
func IsValidContextKind(kind string) bool {
	switch kind {
	case ContextNone, ContextEmergency, ContextHousehold, ContextAgent, ContextCrew, ContextServicer, ContextCaptain, ContextBilling, ContextOther:
		return true
	default:
		return false
	}
}

// IsValidSourceKind reports whether kind is an allowed provenance source kind.
func IsValidSourceKind(kind string) bool {
	switch kind {
	case SourceStaffEntry, SourceApplication, SourceDocumentEvidence, SourceImportMigration, SourceSelfService:
		return true
	default:
		return false
	}
}

// IsValidStatus reports whether status is a supported temporal query filter.
func IsValidStatus(status string) bool {
	switch status {
	case StatusActive, StatusHistorical, StatusAll:
		return true
	default:
		return false
	}
}

// IsActiveAt evaluates the half-open interval [startAt, endAt) at timestamp asOf.
func IsActiveAt(startAt time.Time, endAt *time.Time, asOf time.Time) bool {
	if startAt.After(asOf) {
		return false
	}
	return endAt == nil || endAt.After(asOf)
}

// RoleLabel returns the user-facing display label for an authority role.
func RoleLabel(role string) string {
	switch role {
	case RoleManager:
		return "Manager"
	case RoleAssociate:
		return "Associate"
	default:
		return ""
	}
}

// ContextLabel returns the user-facing display label for a descriptive context kind.
func ContextLabel(contextKind string) string {
	switch contextKind {
	case ContextEmergency:
		return "Emergency contact"
	case ContextHousehold:
		return "Household"
	case ContextAgent:
		return "Agent"
	case ContextCrew:
		return "Crew"
	case ContextServicer:
		return "Servicer"
	case ContextCaptain:
		return "Captain"
	case ContextBilling:
		return "Billing contact"
	case ContextOther:
		return "Other"
	default:
		return ""
	}
}

// Perspective describes a relationship viewed from one focal record without storing
// a duplicate reciprocal row.
type Perspective struct {
	Direction    string
	Counterparty Endpoint
	Label        string
}

// Project derives the direction, counterparty endpoint, and reciprocal label for focal.
// It returns false when focal is neither the subject nor the object of r.
func (r Relationship) Project(focal Endpoint) (Perspective, bool) {
	if r.Subject == focal {
		return Perspective{
			Direction:    DirectionOutgoing,
			Counterparty: r.Object,
			Label:        ReciprocalLabel(r.Role, r.ContextKind, true),
		}, true
	}
	if r.Object == focal {
		return Perspective{
			Direction:    DirectionIncoming,
			Counterparty: r.Subject,
			Label:        ReciprocalLabel(r.Role, r.ContextKind, false),
		}, true
	}
	return Perspective{}, false
}

// ReciprocalLabel derives a display label for a relationship from the focal record's
// perspective without storing duplicate rows.
// When focalIsSubject is false, the counterparty acts in role on the focal record
// ("Manager" or "Associate"). When focalIsSubject is true, the focal record acts in
// role for the counterparty ("Manager for" or "Associate for").
func ReciprocalLabel(role, contextKind string, focalIsSubject bool) string {
	ctxLabel := ContextLabel(contextKind)
	base := RoleLabel(role)
	if base == "" {
		return ctxLabel
	}
	if focalIsSubject {
		base += " for"
	}
	if ctxLabel != "" {
		return base + " (" + ctxLabel + ")"
	}
	return base
}

// ValidateEndpoint checks that ep exists and is authorized in municipality tid.
func (s *Service) ValidateEndpoint(ctx context.Context, tid uuid.UUID, ep Endpoint) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return ValidateEndpointTx(ctx, q, ep)
	})
}

// ValidateEndpointTx checks inside an active WithTenantTx that ep exists and is
// authorized in the current municipality.
func ValidateEndpointTx(ctx context.Context, q *gen.Queries, ep Endpoint) error {
	if !IsValidEndpointKind(ep.Kind) {
		return &ValidationError{Field: "endpointKind", Message: "Choose a valid record kind."}
	}
	if ep.ID == uuid.Nil {
		return &ValidationError{Field: "endpointId", Message: "Choose a valid record."}
	}
	var (
		exists bool
		err    error
	)
	switch ep.Kind {
	case EndpointPerson:
		exists, err = q.RelationshipPersonExistsInTenant(ctx, ep.ID)
	case EndpointOrganization:
		exists, err = q.RelationshipOrganizationExistsInTenant(ctx, ep.ID)
	case EndpointVessel:
		exists, err = q.RelationshipVesselExistsInTenant(ctx, ep.ID)
	case EndpointMooring:
		exists, err = q.RelationshipMooringExistsInTenant(ctx, ep.ID)
	}
	if err != nil {
		return err
	}
	if !exists {
		return &EndpointNotFoundError{Endpoint: ep}
	}
	return nil
}

// Create inserts one validated dated relationship inside WithTenantTx.
func (s *Service) Create(ctx context.Context, tid uuid.UUID, actor Actor, in CreateInput) (Relationship, error) {
	var out Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.CreateTx(ctx, q, tid, actor, in)
		return e
	})
	return out, err
}

// CreateTx validates endpoints, authority role, context, dates, and provenance, then
// inserts the relationship inside the caller's active WithTenantTx.
func (s *Service) CreateTx(ctx context.Context, q *gen.Queries, tid uuid.UUID, actor Actor, in CreateInput) (Relationship, error) {
	if !IsValidEndpointKind(in.Subject.Kind) {
		return Relationship{}, &ValidationError{Field: "subjectKind", Message: "Choose a valid subject record kind."}
	}
	if in.Subject.ID == uuid.Nil {
		return Relationship{}, &ValidationError{Field: "subjectId", Message: "Choose a valid subject record."}
	}
	if !IsValidEndpointKind(in.Object.Kind) {
		return Relationship{}, &ValidationError{Field: "objectKind", Message: "Choose a valid target record kind."}
	}
	if in.Object.ID == uuid.Nil {
		return Relationship{}, &ValidationError{Field: "objectId", Message: "Choose a valid target record."}
	}
	if in.Subject.Kind == in.Object.Kind && in.Subject.ID == in.Object.ID {
		return Relationship{}, ErrSelfLink
	}

	role := strings.TrimSpace(in.Role)
	if !IsValidRole(role) {
		return Relationship{}, &ValidationError{Field: "role", Message: "Role must be manager or associate."}
	}

	contextKind := strings.TrimSpace(in.ContextKind)
	if !IsValidContextKind(contextKind) {
		return Relationship{}, &ValidationError{Field: "contextKind", Message: "Choose a valid relationship context."}
	}

	notes, err := cleanNotes(in.Notes)
	if err != nil {
		return Relationship{}, err
	}

	sourceKind := strings.TrimSpace(in.SourceKind)
	if sourceKind == "" {
		sourceKind = SourceStaffEntry
	}
	if !IsValidSourceKind(sourceKind) {
		return Relationship{}, &ValidationError{Field: "sourceKind", Message: "Choose a valid source kind."}
	}

	sourceRef, err := cleanSourceRef(in.SourceRef)
	if err != nil {
		return Relationship{}, err
	}

	now := s.now().UTC()
	startTime := now
	if in.StartAt != nil {
		startTime = in.StartAt.UTC()
	}
	var endPG pgtype.Timestamptz
	if in.EndAt != nil {
		endTime := in.EndAt.UTC()
		if endTime.Before(startTime) {
			return Relationship{}, &ValidationError{Field: "endAt", Message: "End date must be on or after start date."}
		}
		endPG = pgtype.Timestamptz{Time: endTime, Valid: true}
	}

	if err := ValidateEndpointTx(ctx, q, in.Subject); err != nil {
		var notFound *EndpointNotFoundError
		if errors.As(err, &notFound) {
			notFound.Field = "subjectId"
			return Relationship{}, notFound
		}
		return Relationship{}, err
	}
	if err := ValidateEndpointTx(ctx, q, in.Object); err != nil {
		var notFound *EndpointNotFoundError
		if errors.As(err, &notFound) {
			notFound.Field = "objectId"
			return Relationship{}, notFound
		}
		return Relationship{}, err
	}

	row, err := q.CreateRelationship(ctx, gen.CreateRelationshipParams{
		TenantID:             tid,
		SubjectKind:          in.Subject.Kind,
		SubjectID:            in.Subject.ID,
		ObjectKind:           in.Object.Kind,
		ObjectID:             in.Object.ID,
		Role:                 role,
		ContextKind:          contextKind,
		Notes:                notes,
		StartAt:              pgtype.Timestamptz{Time: startTime, Valid: true},
		EndAt:                endPG,
		SourceKind:           sourceKind,
		SourceRef:            sourceRef,
		RecordedByIdentityID: toPgUUID(actor.IdentityID),
		RecordedByUserID:     toPgUUID(actor.UserID),
	})
	if err != nil {
		return Relationship{}, mapWriteErr(err)
	}
	return fromGen(row, now), nil
}

// End sets end_at on an active relationship inside WithTenantTx without deleting history.
func (s *Service) End(ctx context.Context, tid uuid.UUID, actor Actor, id uuid.UUID, endAt *time.Time) (Relationship, error) {
	var out Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.EndTx(ctx, q, actor, id, endAt)
		return e
	})
	return out, err
}

// EndTx locks and ends an active relationship inside the caller's active WithTenantTx.
func (s *Service) EndTx(ctx context.Context, q *gen.Queries, actor Actor, id uuid.UUID, endAt *time.Time) (Relationship, error) {
	if id == uuid.Nil {
		return Relationship{}, &ValidationError{Field: "id", Message: "Choose a valid relationship."}
	}
	cur, err := q.LockRelationshipByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Relationship{}, ErrNotFound
	}
	if err != nil {
		return Relationship{}, err
	}
	if cur.EndAt.Valid {
		return Relationship{}, ErrAlreadyEnded
	}

	now := s.now().UTC()
	endTime := now
	if endAt != nil {
		endTime = endAt.UTC()
	}
	if endTime.Before(cur.StartAt.Time) {
		return Relationship{}, &ValidationError{Field: "endAt", Message: "End date must be on or after start date."}
	}

	updated, err := q.EndRelationship(ctx, gen.EndRelationshipParams{
		ID:                id,
		EndAt:             pgtype.Timestamptz{Time: endTime, Valid: true},
		EndedByIdentityID: toPgUUID(actor.IdentityID),
		EndedByUserID:     toPgUUID(actor.UserID),
		EndedRecordedAt:   pgtype.Timestamptz{Time: now, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Relationship{}, ErrAlreadyEnded
	}
	if err != nil {
		return Relationship{}, mapWriteErr(err)
	}
	return fromGen(updated, now), nil
}

// GetByID fetches one relationship inside WithTenantTx.
func (s *Service) GetByID(ctx context.Context, tid, id uuid.UUID, asOf *time.Time) (Relationship, error) {
	var out Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.GetByIDTx(ctx, q, id, asOf)
		return e
	})
	return out, err
}

// GetByIDTx fetches one relationship inside the caller's active WithTenantTx.
func (s *Service) GetByIDTx(ctx context.Context, q *gen.Queries, id uuid.UUID, asOf *time.Time) (Relationship, error) {
	if id == uuid.Nil {
		return Relationship{}, &ValidationError{Field: "id", Message: "Choose a valid relationship."}
	}
	row, err := q.GetRelationshipByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Relationship{}, ErrNotFound
	}
	if err != nil {
		return Relationship{}, err
	}
	return fromGen(row, s.evalAt(asOf)), nil
}

// ListBySubject returns relationships where subject is the subject endpoint.
func (s *Service) ListBySubject(ctx context.Context, tid uuid.UUID, subject Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	var out []Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.ListBySubjectTx(ctx, q, subject, status, asOf)
		return e
	})
	return out, err
}

// ListBySubjectTx returns relationships where subject is the subject endpoint inside WithTenantTx.
func (s *Service) ListBySubjectTx(ctx context.Context, q *gen.Queries, subject Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	status, evalAt, err := s.normalizeListParams(subject, status, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListRelationshipsBySubject(ctx, gen.ListRelationshipsBySubjectParams{
		SubjectKind: subject.Kind,
		SubjectID:   subject.ID,
		Status:      status,
		AsOf:        pgtype.Timestamptz{Time: evalAt, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	return fromGenSlice(rows, evalAt), nil
}

// ListByObject returns relationships where object is the target endpoint.
func (s *Service) ListByObject(ctx context.Context, tid uuid.UUID, object Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	var out []Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.ListByObjectTx(ctx, q, object, status, asOf)
		return e
	})
	return out, err
}

// ListByObjectTx returns relationships where object is the target endpoint inside WithTenantTx.
func (s *Service) ListByObjectTx(ctx context.Context, q *gen.Queries, object Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	status, evalAt, err := s.normalizeListParams(object, status, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
		ObjectKind: object.Kind,
		ObjectID:   object.ID,
		Status:     status,
		AsOf:       pgtype.Timestamptz{Time: evalAt, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	return fromGenSlice(rows, evalAt), nil
}

// ListForEndpoint returns both outgoing and incoming relationships touching ep.
func (s *Service) ListForEndpoint(ctx context.Context, tid uuid.UUID, ep Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	var out []Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.ListForEndpointTx(ctx, q, ep, status, asOf)
		return e
	})
	return out, err
}

// ListForEndpointTx returns both outgoing and incoming relationships touching ep inside WithTenantTx.
func (s *Service) ListForEndpointTx(ctx context.Context, q *gen.Queries, ep Endpoint, status string, asOf *time.Time) ([]Relationship, error) {
	status, evalAt, err := s.normalizeListParams(ep, status, asOf)
	if err != nil {
		return nil, err
	}
	rows, err := q.ListRelationshipsForEndpoint(ctx, gen.ListRelationshipsForEndpointParams{
		EndpointKind: ep.Kind,
		EndpointID:   ep.ID,
		Status:       status,
		AsOf:         pgtype.Timestamptz{Time: evalAt, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	return fromGenSlice(rows, evalAt), nil
}

// ListActiveForObjects returns active relationships targeting any ID in objectIDs at asOf.
func (s *Service) ListActiveForObjects(ctx context.Context, tid uuid.UUID, objectKind string, objectIDs []uuid.UUID, asOf *time.Time) ([]Relationship, error) {
	var out []Relationship
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		out, e = s.ListActiveForObjectsTx(ctx, q, objectKind, objectIDs, asOf)
		return e
	})
	return out, err
}

// ListActiveForObjectsTx returns active relationships targeting any ID in objectIDs inside WithTenantTx.
func (s *Service) ListActiveForObjectsTx(ctx context.Context, q *gen.Queries, objectKind string, objectIDs []uuid.UUID, asOf *time.Time) ([]Relationship, error) {
	if !IsValidEndpointKind(objectKind) {
		return nil, &ValidationError{Field: "objectKind", Message: "Choose a valid target record kind."}
	}
	if len(objectIDs) == 0 {
		return []Relationship{}, nil
	}
	evalAt := s.evalAt(asOf)
	rows, err := q.ListActiveRelationshipsForObjects(ctx, gen.ListActiveRelationshipsForObjectsParams{
		ObjectKind: objectKind,
		ObjectIds:  objectIDs,
		AsOf:       pgtype.Timestamptz{Time: evalAt, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	return fromGenSlice(rows, evalAt), nil
}

func (s *Service) evalAt(asOf *time.Time) time.Time {
	if asOf != nil {
		return asOf.UTC()
	}
	return s.now().UTC()
}

func (s *Service) normalizeListParams(ep Endpoint, status string, asOf *time.Time) (string, time.Time, error) {
	if !IsValidEndpointKind(ep.Kind) {
		return "", time.Time{}, &ValidationError{Field: "endpointKind", Message: "Choose a valid record kind."}
	}
	if ep.ID == uuid.Nil {
		return "", time.Time{}, &ValidationError{Field: "endpointId", Message: "Choose a valid record."}
	}
	if status == "" {
		status = StatusActive
	}
	if !IsValidStatus(status) {
		return "", time.Time{}, &ValidationError{Field: "status", Message: "Status must be active, historical, or all."}
	}
	return status, s.evalAt(asOf), nil
}

func cleanSourceRef(raw *string) (*string, error) {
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
	if utf8.RuneCountInString(trimmed) > MaxSourceRefLen {
		return nil, &ValidationError{Field: "sourceRef", Message: "Source reference must be 200 characters or fewer."}
	}
	return &trimmed, nil
}

func cleanNotes(raw string) (string, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, '\x00') {
		return "", &ValidationError{Field: "notes", Message: "Notes contain invalid characters."}
	}
	trimmed := strings.TrimSpace(raw)
	if utf8.RuneCountInString(trimmed) > MaxNotesLen {
		return "", &ValidationError{Field: "notes", Message: "Notes must be 500 characters or fewer."}
	}
	return trimmed, nil
}

func mapWriteErr(err error) error {
	if pgerr.IsUniqueViolation(err) || pgerr.IsConstraint(err, "idx_relationships_active_tuple") {
		return ErrDuplicateActive
	}
	if pgerr.IsConstraint(err, "relationships_no_overlapping_intervals") {
		return ErrOverlap
	}
	if pgerr.IsConstraint(err, "relationships_no_self_link_check") {
		return ErrSelfLink
	}
	if pgerr.IsConstraint(err, "relationships_dates_check") {
		return &ValidationError{Field: "endAt", Message: "End date must be on or after start date."}
	}
	if pgerr.IsConstraint(err, "relationships_role_check") {
		return &ValidationError{Field: "role", Message: "Role must be manager or associate."}
	}
	return err
}

func fromGenSlice(rows []gen.Relationship, evalAt time.Time) []Relationship {
	out := make([]Relationship, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromGen(r, evalAt))
	}
	return out
}

func fromGen(r gen.Relationship, evalAt time.Time) Relationship {
	endPtr := fromPgTime(r.EndAt)
	return Relationship{
		ID:                   r.ID,
		TenantID:             r.TenantID,
		Subject:              Endpoint{Kind: r.SubjectKind, ID: r.SubjectID},
		Object:               Endpoint{Kind: r.ObjectKind, ID: r.ObjectID},
		Role:                 r.Role,
		ContextKind:          r.ContextKind,
		Notes:                r.Notes,
		StartAt:              r.StartAt.Time,
		EndAt:                endPtr,
		Active:               IsActiveAt(r.StartAt.Time, endPtr, evalAt),
		SourceKind:           r.SourceKind,
		SourceRef:            r.SourceRef,
		RecordedByIdentityID: fromPgUUID(r.RecordedByIdentityID),
		RecordedByUserID:     fromPgUUID(r.RecordedByUserID),
		RecordedAt:           r.RecordedAt.Time,
		EndedByIdentityID:    fromPgUUID(r.EndedByIdentityID),
		EndedByUserID:        fromPgUUID(r.EndedByUserID),
		EndedRecordedAt:      fromPgTime(r.EndedRecordedAt),
		UpdatedAt:            r.UpdatedAt.Time,
	}
}

func toPgUUID(p *uuid.UUID) pgtype.UUID {
	if p == nil || *p == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *p, Valid: true}
}

func fromPgUUID(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func fromPgTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}
