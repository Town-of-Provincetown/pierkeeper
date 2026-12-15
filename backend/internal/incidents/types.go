package incidents

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
)

const (
	EntryTypeObservation = "observation"
	EntryTypePatrol      = "patrol"
	EntryTypeAssist      = "assist"
	EntryTypeEnforcement = "enforcement"
	EntryTypeMaintenance = "maintenance"
	EntryTypeOther       = "other"

	IncidentStatusDraft  = "draft"
	IncidentStatusOpen   = "open"
	IncidentStatusFiled  = "filed"
	IncidentStatusClosed = "closed"

	IncidentTypeNavigation     = "navigation"
	IncidentTypeGrounding      = "grounding"
	IncidentTypeCollision      = "collision"
	IncidentTypeMooring        = "mooring"
	IncidentTypeSalvageDebris  = "salvage_debris"
	IncidentTypeAssist         = "assist"
	IncidentTypeEnforcement    = "enforcement"
	IncidentTypeMedical        = "medical"
	IncidentTypeEnvironmental  = "environmental"
	IncidentTypeWeather        = "weather"
	IncidentTypePropertyDamage = "property_damage"
	IncidentTypeTheftVandalism = "theft_vandalism"
	IncidentTypePatrol         = "patrol"
	IncidentTypeOther          = "other"

	ReportKindInitial      = "initial"
	ReportKindSupplemental = "supplemental"

	ShareStatusActive  = "active"
	ShareStatusRevoked = "revoked"
)

var validEntryTypes = []string{
	EntryTypeObservation, EntryTypePatrol, EntryTypeAssist,
	EntryTypeEnforcement, EntryTypeMaintenance, EntryTypeOther,
}

var validIncidentTypes = []string{
	IncidentTypeNavigation, IncidentTypeGrounding, IncidentTypeCollision,
	IncidentTypeMooring, IncidentTypeSalvageDebris, IncidentTypeAssist,
	IncidentTypeEnforcement, IncidentTypeMedical, IncidentTypeEnvironmental,
	IncidentTypeWeather, IncidentTypePropertyDamage, IncidentTypeTheftVandalism,
	IncidentTypePatrol, IncidentTypeOther,
}

var validIncidentStatuses = []string{
	IncidentStatusDraft, IncidentStatusOpen, IncidentStatusFiled, IncidentStatusClosed,
}

var validSubjectKinds = []string{
	"person", "vessel", "mooring", "application", "permit", "invoice",
}

func isValidEntryType(v string) bool     { return slices.Contains(validEntryTypes, v) }
func isValidIncidentType(v string) bool  { return slices.Contains(validIncidentTypes, v) }
func isValidIncidentStatus(v string) bool { return slices.Contains(validIncidentStatuses, v) }
func isValidSubjectKind(v string) bool   { return slices.Contains(validSubjectKinds, v) }

// SubjectInput names one record linked to a log entry.
type SubjectInput struct {
	Kind      string    `json:"kind"`
	ID        uuid.UUID `json:"id"`
	RoleLabel string    `json:"roleLabel"`
}

// Subject represents one resolved record linked to a log entry.
type Subject struct {
	Kind      string    `json:"kind"`
	ID        uuid.UUID `json:"id"`
	Label     string    `json:"label"`
	RoleLabel string    `json:"roleLabel"`
	Link      string    `json:"link,omitempty"`
}

// LinkedIncidentSummary identifies an incident linked to a log entry.
type LinkedIncidentSummary struct {
	ID             uuid.UUID `json:"id"`
	IncidentNumber string    `json:"incidentNumber"`
	Title          string    `json:"title"`
	Status         string    `json:"status"`
}

// LogEntry is one immutable-note harbor observation or action recorded by staff.
type LogEntry struct {
	ID               uuid.UUID                `json:"id"`
	TenantID         uuid.UUID                `json:"-"`
	EntryType        string                   `json:"entryType"`
	OccurredAt       time.Time                `json:"occurredAt"`
	RecordedAt       time.Time                `json:"recordedAt"`
	Note             string                   `json:"note"`
	LocationText     string                   `json:"locationText"`
	LocationLat      *float64                 `json:"locationLat,omitempty"`
	LocationLng      *float64                 `json:"locationLng,omitempty"`
	AuthorUserID     *uuid.UUID               `json:"authorUserId,omitempty"`
	AuthorIdentityID *uuid.UUID               `json:"authorIdentityId,omitempty"`
	AuthorName       string                   `json:"authorName"`
	CorrectsEntryID  *uuid.UUID               `json:"correctsEntryId,omitempty"`
	SupersededAt     *time.Time               `json:"supersededAt,omitempty"`
	SupersededByID   *uuid.UUID               `json:"supersededById,omitempty"`
	Subjects         []Subject                `json:"subjects"`
	Attachments      []attachments.Attachment `json:"attachments"`
	Incidents        []LinkedIncidentSummary  `json:"incidents"`
	CreatedAt        time.Time                `json:"createdAt"`
	UpdatedAt        time.Time                `json:"updatedAt"`
}

// ListEntriesFilter scopes GET /admin/log-entries.
type ListEntriesFilter struct {
	EntryType         string
	Person            *uuid.UUID
	Vessel            *uuid.UUID
	Mooring           *uuid.UUID
	Permit            *uuid.UUID
	IncidentID        *uuid.UUID
	From              *time.Time
	To                *time.Time
	Q                 string
	IncludeSuperseded bool
	Limit             int
}

// CreateEntryInput holds inputs to create a new staff log entry.
type CreateEntryInput struct {
	EntryType    string
	OccurredAt   *time.Time
	Note         string
	LocationText string
	LocationLat  *float64
	LocationLng  *float64
	Subjects     []SubjectInput
}

// UpdateEntryInput updates event time, location, and/or linked subjects on an entry.
type UpdateEntryInput struct {
	OccurredAt          *time.Time
	LocationText        *string
	LocationLat         *float64
	LocationLng         *float64
	ClearLocationCoords bool
	Subjects            *[]SubjectInput
}

// EvidenceMetadata holds collector, time, location, tag, and caption details for an upload.
type EvidenceMetadata struct {
	Caption             string
	OriginalFilename    string
	DeclaredContentType string
	CollectedAt         *time.Time
	CollectedLocation   string
	EvidenceTag         string
	Raw                 []byte
}

// IncidentPerson captures one person involved in an incident and their role.
type IncidentPerson struct {
	UserID *uuid.UUID `json:"userId,omitempty"`
	Name   string     `json:"name"`
	Role   string     `json:"role"`
	Phone  string     `json:"phone,omitempty"`
	Email  string     `json:"email,omitempty"`
	Notes  string     `json:"notes,omitempty"`
}

// CustodyTransfer captures one chain-of-custody handoff for physical evidence.
type CustodyTransfer struct {
	ID                   uuid.UUID  `json:"id"`
	IncidentID           uuid.UUID  `json:"incidentId"`
	AttachmentID         *uuid.UUID `json:"attachmentId,omitempty"`
	ItemLabel            string     `json:"itemLabel"`
	EvidenceTag          string     `json:"evidenceTag"`
	FromCustodian        string     `json:"fromCustodian"`
	ToCustodian          string     `json:"toCustodian"`
	TransferredAt        time.Time  `json:"transferredAt"`
	LocationText         string     `json:"locationText"`
	Notes                string     `json:"notes"`
	RecordedByUserID     *uuid.UUID `json:"recordedByUserId,omitempty"`
	RecordedByIdentityID *uuid.UUID `json:"recordedByIdentityId,omitempty"`
	RecordedByName       string     `json:"recordedByName"`
	CreatedAt            time.Time  `json:"createdAt"`
}

// CreateCustodyTransferInput captures inputs to record a custody transfer.
type CreateCustodyTransferInput struct {
	AttachmentID  *uuid.UUID
	ItemLabel     string
	EvidenceTag   string
	FromCustodian string
	ToCustodian   string
	TransferredAt *time.Time
	LocationText  string
	Notes         string
}

// TimelineEntrySnapshot stores a frozen observation inside a filed report version.
type TimelineEntrySnapshot struct {
	EntryID         uuid.UUID  `json:"entryId"`
	EntryType       string     `json:"entryType"`
	OccurredAt      time.Time  `json:"occurredAt"`
	RecordedAt      time.Time  `json:"recordedAt"`
	Note            string     `json:"note"`
	LocationText    string     `json:"locationText"`
	AuthorName      string     `json:"authorName"`
	CorrectsEntryID *uuid.UUID `json:"correctsEntryId,omitempty"`
	Subjects        []Subject  `json:"subjects"`
	AttachmentIDs   []uuid.UUID `json:"attachmentIds"`
}

// EvidenceSnapshot stores frozen attachment metadata inside a filed report version.
type EvidenceSnapshot struct {
	ID                    uuid.UUID  `json:"id"`
	EntityType            string     `json:"entityType"`
	EntityID              uuid.UUID  `json:"entityId"`
	Kind                  string     `json:"kind"`
	Caption               string     `json:"caption"`
	OriginalFilename      string     `json:"originalFilename"`
	ContentType           string     `json:"contentType"`
	SizeBytes             int64      `json:"sizeBytes"`
	Width                 int        `json:"width"`
	Height                int        `json:"height"`
	CollectedByUserID     *uuid.UUID `json:"collectedByUserId,omitempty"`
	CollectedByIdentityID *uuid.UUID `json:"collectedByIdentityId,omitempty"`
	CollectedByName       string     `json:"collectedByName"`
	CollectedAt           *time.Time `json:"collectedAt,omitempty"`
	CollectedLocation     string     `json:"collectedLocation"`
	EvidenceTag           string     `json:"evidenceTag"`
	CreatedAt             time.Time  `json:"createdAt"`
}

// ReportVersion is an immutable filed incident report (initial or supplemental).
type ReportVersion struct {
	ID                uuid.UUID               `json:"id"`
	IncidentID        uuid.UUID               `json:"incidentId"`
	VersionNumber     int                     `json:"versionNumber"`
	ReportKind        string                  `json:"reportKind"`
	Title             string                  `json:"title"`
	IncidentNumber    string                  `json:"incidentNumber"`
	IncidentType      string                  `json:"incidentType"`
	StatusAtFiling    string                  `json:"statusAtFiling"`
	OccurredAt        time.Time               `json:"occurredAt"`
	LocationText      string                  `json:"locationText"`
	WeatherText       string                  `json:"weatherText"`
	ResponsibleName   string                  `json:"responsibleName"`
	InvolvedPeople    []IncidentPerson        `json:"involvedPeople"`
	Narrative         string                  `json:"narrative"`
	Findings          string                  `json:"findings"`
	ActionsTaken      string                  `json:"actionsTaken"`
	Outcome           string                  `json:"outcome"`
	FollowUp          string                  `json:"followUp"`
	Timeline          []TimelineEntrySnapshot `json:"timeline"`
	Evidence          []EvidenceSnapshot      `json:"evidence"`
	Custody           []CustodyTransfer       `json:"custody"`
	FiledByUserID     *uuid.UUID              `json:"filedByUserId,omitempty"`
	FiledByIdentityID *uuid.UUID              `json:"filedByIdentityId,omitempty"`
	FiledByName       string                  `json:"filedByName"`
	FiledAt           time.Time               `json:"filedAt"`
}

// ShareTarget names another municipality that can receive a shared incident report.
type ShareTarget struct {
	ID   uuid.UUID `json:"id"`
	Slug string    `json:"slug"`
	Name string    `json:"name"`
}

// ReportShare records one approved or revoked cross-municipality report share.
type ReportShare struct {
	ID                    uuid.UUID   `json:"id"`
	IncidentID            uuid.UUID   `json:"incidentId"`
	ReportID              uuid.UUID   `json:"reportId"`
	VersionNumber         int         `json:"versionNumber"`
	ReportKind            string      `json:"reportKind"`
	RecipientTenantID     uuid.UUID   `json:"recipientTenantId"`
	RecipientTenantSlug   string      `json:"recipientTenantSlug"`
	RecipientTenantName   string      `json:"recipientTenantName"`
	SelectedAttachmentIDs []uuid.UUID `json:"selectedAttachmentIds"`
	Note                  string      `json:"note"`
	Status                string      `json:"status"`
	ApprovedByName        string      `json:"approvedByName"`
	ApprovedAt            time.Time   `json:"approvedAt"`
	RevokedByName         string      `json:"revokedByName"`
	RevokedAt             *time.Time  `json:"revokedAt,omitempty"`
	RevokeReason          string      `json:"revokeReason"`
}

// IncidentSummary is one row in the incidents directory.
type IncidentSummary struct {
	ID               uuid.UUID `json:"id"`
	IncidentNumber   string    `json:"incidentNumber"`
	Title            string    `json:"title"`
	IncidentType     string    `json:"incidentType"`
	Status           string    `json:"status"`
	OccurredAt       time.Time `json:"occurredAt"`
	LocationText     string    `json:"locationText"`
	ResponsibleName  string    `json:"responsibleName"`
	EntryCount       int       `json:"entryCount"`
	ReportCount      int       `json:"reportCount"`
	ActiveShareCount int       `json:"activeShareCount"`
	CreatedByName    string    `json:"createdByName"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// IncidentDetail holds the complete incident workspace.
type IncidentDetail struct {
	ID                    uuid.UUID                `json:"id"`
	IncidentNumber        string                   `json:"incidentNumber"`
	Title                 string                   `json:"title"`
	IncidentType          string                   `json:"incidentType"`
	Status                string                   `json:"status"`
	OccurredAt            time.Time                `json:"occurredAt"`
	LocationText          string                   `json:"locationText"`
	WeatherText           string                   `json:"weatherText"`
	ResponsibleUserID     *uuid.UUID               `json:"responsibleUserId,omitempty"`
	ResponsibleIdentityID *uuid.UUID               `json:"responsibleIdentityId,omitempty"`
	ResponsibleName       string                   `json:"responsibleName"`
	InvolvedPeople        []IncidentPerson         `json:"involvedPeople"`
	SelectedAttachmentIDs []uuid.UUID              `json:"selectedAttachmentIds"`
	Narrative             string                   `json:"narrative"`
	Findings              string                   `json:"findings"`
	ActionsTaken          string                   `json:"actionsTaken"`
	Outcome               string                   `json:"outcome"`
	FollowUp              string                   `json:"followUp"`
	Entries               []LogEntry               `json:"entries"`
	Attachments           []attachments.Attachment `json:"attachments"`
	CustodyTransfers      []CustodyTransfer        `json:"custodyTransfers"`
	Reports               []ReportVersion          `json:"reports"`
	Shares                []ReportShare            `json:"shares"`
	CreatedByName         string                   `json:"createdByName"`
	CreatedAt             time.Time                `json:"createdAt"`
	UpdatedAt             time.Time                `json:"updatedAt"`
}

// ListIncidentsFilter scopes GET /admin/incidents.
type ListIncidentsFilter struct {
	Status       string
	IncidentType string
	Q            string
	Limit        int
}

// CreateIncidentInput holds inputs to start a new incident.
type CreateIncidentInput struct {
	Title             string
	IncidentType      string
	OccurredAt        *time.Time
	LocationText      string
	WeatherText       string
	ResponsibleUserID *uuid.UUID
	InvolvedPeople    []IncidentPerson
	Narrative         string
	Findings          string
	ActionsTaken      string
	Outcome           string
	FollowUp          string
	LogEntryIDs       []uuid.UUID
}

// UpdateIncidentInput updates draft or active incident fields.
type UpdateIncidentInput struct {
	Title                 *string
	IncidentType          *string
	Status                *string
	OccurredAt            *time.Time
	LocationText          *string
	WeatherText           *string
	ResponsibleUserID     *uuid.UUID
	ClearResponsibleUser  bool
	InvolvedPeople        *[]IncidentPerson
	SelectedAttachmentIDs *[]uuid.UUID
	Narrative             *string
	Findings              *string
	ActionsTaken          *string
	Outcome               *string
	FollowUp              *string
}

// SharedReportSummary is one active share visible to a recipient Authority.
type SharedReportSummary struct {
	ShareID                 uuid.UUID `json:"shareId"`
	OriginatingTenantID     uuid.UUID `json:"originatingTenantId"`
	OriginatingTenantSlug   string    `json:"originatingTenantSlug"`
	OriginatingTenantName   string    `json:"originatingTenantName"`
	IncidentID              uuid.UUID `json:"incidentId"`
	ReportID                uuid.UUID `json:"reportId"`
	IncidentNumber          string    `json:"incidentNumber"`
	VersionNumber           int       `json:"versionNumber"`
	ReportKind              string    `json:"reportKind"`
	Title                   string    `json:"title"`
	IncidentType            string    `json:"incidentType"`
	OccurredAt              time.Time `json:"occurredAt"`
	LocationText            string    `json:"locationText"`
	ApprovedByName          string    `json:"approvedByName"`
	ApprovedAt              time.Time `json:"approvedAt"`
	Note                    string    `json:"note"`
	SelectedAttachmentCount int       `json:"selectedAttachmentCount"`
}

// SharedReportDetail holds the frozen approved report version and selected evidence for a recipient Authority.
type SharedReportDetail struct {
	ShareID               uuid.UUID               `json:"shareId"`
	OriginatingTenantID   uuid.UUID               `json:"originatingTenantId"`
	OriginatingTenantSlug string                  `json:"originatingTenantSlug"`
	OriginatingTenantName string                  `json:"originatingTenantName"`
	IncidentID            uuid.UUID               `json:"incidentId"`
	ReportID              uuid.UUID               `json:"reportId"`
	IncidentNumber        string                  `json:"incidentNumber"`
	VersionNumber         int                     `json:"versionNumber"`
	ReportKind            string                  `json:"reportKind"`
	Title                 string                  `json:"title"`
	IncidentType          string                  `json:"incidentType"`
	StatusAtFiling        string                  `json:"statusAtFiling"`
	OccurredAt            time.Time               `json:"occurredAt"`
	LocationText          string                  `json:"locationText"`
	WeatherText           string                  `json:"weatherText"`
	ResponsibleName       string                  `json:"responsibleName"`
	InvolvedPeople        []IncidentPerson        `json:"involvedPeople"`
	Narrative             string                  `json:"narrative"`
	Findings              string                  `json:"findings"`
	ActionsTaken          string                  `json:"actionsTaken"`
	Outcome               string                  `json:"outcome"`
	FollowUp              string                  `json:"followUp"`
	Timeline              []TimelineEntrySnapshot `json:"timeline"`
	Evidence              []EvidenceSnapshot      `json:"evidence"`
	Custody               []CustodyTransfer       `json:"custody"`
	FiledByName           string                  `json:"filedByName"`
	FiledAt               time.Time               `json:"filedAt"`
	ApprovedByName        string                  `json:"approvedByName"`
	ApprovedAt            time.Time               `json:"approvedAt"`
	Note                  string                  `json:"note"`
}
