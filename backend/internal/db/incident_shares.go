package db

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SharedIncidentReportSummary is one active incident report share addressed to a recipient Authority.
type SharedIncidentReportSummary struct {
	ShareID                 uuid.UUID
	OriginatingTenantID     uuid.UUID
	OriginatingTenantSlug   string
	OriginatingTenantName   string
	IncidentID              uuid.UUID
	ReportID                uuid.UUID
	IncidentNumber          string
	VersionNumber           int32
	ReportKind              string
	Title                   string
	IncidentType            string
	OccurredAt              time.Time
	LocationText            string
	ApprovedByName          string
	ApprovedAt              time.Time
	Note                    string
	SelectedAttachmentCount int32
}

// SharedIncidentReportDetail is the frozen report version and selected attachment IDs for one active share.
type SharedIncidentReportDetail struct {
	ShareID               uuid.UUID
	OriginatingTenantID   uuid.UUID
	OriginatingTenantSlug string
	OriginatingTenantName string
	IncidentID            uuid.UUID
	ReportID              uuid.UUID
	IncidentNumber        string
	VersionNumber         int32
	ReportKind            string
	Title                 string
	IncidentType          string
	StatusAtFiling        string
	OccurredAt            time.Time
	LocationText          string
	WeatherText           string
	ResponsibleName       string
	InvolvedPeopleJSON    []byte
	Narrative             string
	Findings              string
	ActionsTaken          string
	Outcome               string
	FollowUp              string
	TimelineSnapshotJSON  []byte
	EvidenceSnapshotJSON  []byte
	CustodySnapshotJSON   []byte
	FiledByName           string
	FiledAt               time.Time
	SelectedAttachmentIDs []uuid.UUID
	ApprovedByName        string
	ApprovedAt            time.Time
	Note                  string
}

// SharedIncidentAttachment is the storage pointer for one selected attachment in an active share.
type SharedIncidentAttachment struct {
	StorageKey       string
	ThumbStorageKey  string
	OriginalFilename string
	ContentType      string
	SizeBytes        int64
}

var ErrSharedReportNotFound = errors.New("shared incident report not found")

// ListSharedIncidentReportsForRecipient calls the SECURITY DEFINER reader for active shares
// addressed to recipientTenantID. Hand-written pgx because sqlc cannot infer RETURNS TABLE columns.
func (s *Store) ListSharedIncidentReportsForRecipient(ctx context.Context, recipientTenantID uuid.UUID) ([]SharedIncidentReportSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT share_id, originating_tenant_id, originating_tenant_slug, originating_tenant_name,
		       incident_id, report_id, incident_number, version_number, report_kind,
		       title, incident_type, occurred_at, location_text, approved_by_name, approved_at,
		       note, selected_attachment_count
		FROM list_shared_incident_reports_for_recipient($1)
	`, recipientTenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SharedIncidentReportSummary
	for rows.Next() {
		var r SharedIncidentReportSummary
		if err := rows.Scan(
			&r.ShareID, &r.OriginatingTenantID, &r.OriginatingTenantSlug, &r.OriginatingTenantName,
			&r.IncidentID, &r.ReportID, &r.IncidentNumber, &r.VersionNumber, &r.ReportKind,
			&r.Title, &r.IncidentType, &r.OccurredAt, &r.LocationText, &r.ApprovedByName, &r.ApprovedAt,
			&r.Note, &r.SelectedAttachmentCount,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetSharedIncidentReportForRecipient calls the SECURITY DEFINER reader for one active share.
func (s *Store) GetSharedIncidentReportForRecipient(ctx context.Context, recipientTenantID, shareID uuid.UUID) (SharedIncidentReportDetail, error) {
	var r SharedIncidentReportDetail
	err := s.pool.QueryRow(ctx, `
		SELECT share_id, originating_tenant_id, originating_tenant_slug, originating_tenant_name,
		       incident_id, report_id, incident_number, version_number, report_kind,
		       title, incident_type, status_at_filing, occurred_at, location_text, weather_text,
		       responsible_name, involved_people, narrative, findings, actions_taken, outcome, follow_up,
		       timeline_snapshot, evidence_snapshot, custody_snapshot, filed_by_name, filed_at,
		       selected_attachment_ids, approved_by_name, approved_at, note
		FROM get_shared_incident_report_for_recipient($1, $2)
	`, recipientTenantID, shareID).Scan(
		&r.ShareID, &r.OriginatingTenantID, &r.OriginatingTenantSlug, &r.OriginatingTenantName,
		&r.IncidentID, &r.ReportID, &r.IncidentNumber, &r.VersionNumber, &r.ReportKind,
		&r.Title, &r.IncidentType, &r.StatusAtFiling, &r.OccurredAt, &r.LocationText, &r.WeatherText,
		&r.ResponsibleName, &r.InvolvedPeopleJSON, &r.Narrative, &r.Findings, &r.ActionsTaken, &r.Outcome, &r.FollowUp,
		&r.TimelineSnapshotJSON, &r.EvidenceSnapshotJSON, &r.CustodySnapshotJSON, &r.FiledByName, &r.FiledAt,
		&r.SelectedAttachmentIDs, &r.ApprovedByName, &r.ApprovedAt, &r.Note,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharedIncidentReportDetail{}, ErrSharedReportNotFound
	}
	if err != nil {
		return SharedIncidentReportDetail{}, err
	}
	return r, nil
}

// GetSharedIncidentAttachmentForRecipient returns the storage pointer for one selected attachment in an active share.
func (s *Store) GetSharedIncidentAttachmentForRecipient(ctx context.Context, recipientTenantID, shareID, attachmentID uuid.UUID) (SharedIncidentAttachment, error) {
	var a SharedIncidentAttachment
	err := s.pool.QueryRow(ctx, `
		SELECT storage_key, thumb_storage_key, original_filename, content_type, size_bytes
		FROM get_shared_incident_attachment_for_recipient($1, $2, $3)
	`, recipientTenantID, shareID, attachmentID).Scan(
		&a.StorageKey, &a.ThumbStorageKey, &a.OriginalFilename, &a.ContentType, &a.SizeBytes,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return SharedIncidentAttachment{}, ErrSharedReportNotFound
	}
	if err != nil {
		return SharedIncidentAttachment{}, err
	}
	return a, nil
}
