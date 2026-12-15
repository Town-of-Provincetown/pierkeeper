package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ListShareTargets lists other municipalities eligible to receive a shared incident report.
func (s *Service) ListShareTargets(ctx context.Context, tid uuid.UUID, actor *auth.Identity) ([]ShareTarget, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	rows, err := s.store.Queries().ListOtherTenantsForSharing(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make([]ShareTarget, 0, len(rows))
	for _, r := range rows {
		out = append(out, ShareTarget{
			ID:   r.ID,
			Slug: r.Slug,
			Name: r.Name,
		})
	}
	return out, nil
}

// ApproveShare grants a recipient Authority read access to one filed report version and a selected subset of its evidence.
func (s *Service) ApproveShare(
	ctx context.Context,
	tid uuid.UUID,
	actor *auth.Identity,
	incidentID, reportID uuid.UUID,
	recipientTenantID uuid.UUID,
	selectedAttachmentIDs []uuid.UUID,
	note string,
) (ReportShare, error) {
	if !isAdminForTenant(actor, tid) {
		return ReportShare{}, ErrForbidden
	}
	if incidentID == uuid.Nil || reportID == uuid.Nil {
		return ReportShare{}, invalidField("reportId", "Choose a valid filed report.")
	}
	if recipientTenantID == uuid.Nil || recipientTenantID == tid {
		return ReportShare{}, invalidField("recipientTenantId", "Choose another municipality to share this report with.")
	}
	note = strings.TrimSpace(note)
	if err := checkLen(note, "note", "Keep share notes under 1,000 characters.", 1000); err != nil {
		return ReportShare{}, err
	}

	recipient, err := s.store.Queries().GetTenantBasicByID(ctx, recipientTenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReportShare{}, invalidField("recipientTenantId", "Choose a valid recipient municipality.")
	}
	if err != nil {
		return ReportShare{}, err
	}

	selectedIDs := dedupeUUIDs(selectedAttachmentIDs)
	if selectedIDs == nil {
		selectedIDs = []uuid.UUID{}
	}

	var out ReportShare
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		repRow, err := q.GetIncidentReport(ctx, gen.GetIncidentReportParams{
			ID:         reportID,
			IncidentID: incidentID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		rep, err := genReportToModel(repRow)
		if err != nil {
			return err
		}

		inReport := make(map[uuid.UUID]struct{}, len(rep.Evidence))
		for _, ev := range rep.Evidence {
			inReport[ev.ID] = struct{}{}
		}
		for _, id := range selectedIDs {
			if _, ok := inReport[id]; !ok {
				return invalidField("selectedAttachmentIds", "Choose evidence included in this filed report version.")
			}
		}

		shareRow, err := q.CreateIncidentReportShare(ctx, gen.CreateIncidentReportShareParams{
			ID:                    uuid.New(),
			TenantID:              tid,
			IncidentID:            incidentID,
			ReportID:              reportID,
			RecipientTenantID:     recipientTenantID,
			SelectedAttachmentIds: selectedIDs,
			Note:                  note,
			ApprovedByUserID:      act.userID,
			ApprovedByIdentityID:  act.identityID,
			ApprovedByName:        act.name,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return ErrAlreadyShared
			}
			return err
		}

		out = ReportShare{
			ID:                    shareRow.ID,
			IncidentID:            shareRow.IncidentID,
			ReportID:              shareRow.ReportID,
			VersionNumber:         rep.VersionNumber,
			ReportKind:            rep.ReportKind,
			RecipientTenantID:     recipient.ID,
			RecipientTenantSlug:   recipient.Slug,
			RecipientTenantName:   recipient.Name,
			SelectedAttachmentIDs: selectedIDs,
			Note:                  shareRow.Note,
			Status:                shareRow.Status,
			ApprovedByName:        shareRow.ApprovedByName,
			ApprovedAt:            shareRow.ApprovedAt.Time.UTC(),
			RevokedByName:         shareRow.RevokedByName,
			RevokedAt:             pgTimeToPtr(shareRow.RevokedAt),
			RevokeReason:          shareRow.RevokeReason,
		}

		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.share.approve", pgtype.UUID{},
			map[string]any{
				"incidentId":        incidentID.String(),
				"incidentNumber":    rep.IncidentNumber,
				"reportId":          reportID.String(),
				"versionNumber":     rep.VersionNumber,
				"shareId":           shareRow.ID.String(),
				"recipientTenantId": recipient.ID.String(),
				"recipientSlug":     recipient.Slug,
				"evidenceCount":     len(selectedIDs),
			},
			"incident.share_approved",
			nil,
			nil,
			fmt.Sprintf("%s shared %s report v%d with %s", act.name, rep.IncidentNumber, rep.VersionNumber, recipient.Name),
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":        incidentID.String(),
				"incidentNumber":    rep.IncidentNumber,
				"reportId":          reportID.String(),
				"shareId":           shareRow.ID.String(),
				"recipientTenantId": recipient.ID.String(),
			},
		)
	})
	return out, err
}

// RevokeShare ends a recipient Authority's access to a shared report immediately.
func (s *Service) RevokeShare(
	ctx context.Context,
	tid uuid.UUID,
	actor *auth.Identity,
	incidentID, shareID uuid.UUID,
	reason string,
) (ReportShare, error) {
	if !isAdminForTenant(actor, tid) {
		return ReportShare{}, ErrForbidden
	}
	if incidentID == uuid.Nil || shareID == uuid.Nil {
		return ReportShare{}, invalidField("shareId", "Choose a valid share.")
	}
	reason = strings.TrimSpace(reason)
	if err := checkLen(reason, "reason", "Keep revocation reasons under 500 characters.", 500); err != nil {
		return ReportShare{}, err
	}

	var out ReportShare
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		existing, err := q.GetIncidentReportShare(ctx, gen.GetIncidentReportShareParams{
			ID:         shareID,
			IncidentID: incidentID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if existing.Status == ShareStatusRevoked {
			return ErrShareAlreadyRevoked
		}

		updated, err := q.RevokeIncidentReportShare(ctx, gen.RevokeIncidentReportShareParams{
			RevokedByUserID:     act.userID,
			RevokedByIdentityID: act.identityID,
			RevokedByName:       act.name,
			RevokeReason:        reason,
			ID:                  shareID,
			IncidentID:          incidentID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrShareAlreadyRevoked
		}
		if err != nil {
			return err
		}

		rep, err := q.GetIncidentReport(ctx, gen.GetIncidentReportParams{
			ID:         updated.ReportID,
			IncidentID: incidentID,
		})
		if err != nil {
			return err
		}
		recipient, err := q.GetTenantBasicByID(ctx, updated.RecipientTenantID)
		if err != nil {
			return err
		}

		sel := updated.SelectedAttachmentIds
		if sel == nil {
			sel = []uuid.UUID{}
		}
		out = ReportShare{
			ID:                    updated.ID,
			IncidentID:            updated.IncidentID,
			ReportID:              updated.ReportID,
			VersionNumber:         int(rep.VersionNumber),
			ReportKind:            rep.ReportKind,
			RecipientTenantID:     recipient.ID,
			RecipientTenantSlug:   recipient.Slug,
			RecipientTenantName:   recipient.Name,
			SelectedAttachmentIDs: sel,
			Note:                  updated.Note,
			Status:                updated.Status,
			ApprovedByName:        updated.ApprovedByName,
			ApprovedAt:            updated.ApprovedAt.Time.UTC(),
			RevokedByName:         updated.RevokedByName,
			RevokedAt:             pgTimeToPtr(updated.RevokedAt),
			RevokeReason:          updated.RevokeReason,
		}

		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.share.revoke", pgtype.UUID{},
			map[string]any{
				"incidentId":        incidentID.String(),
				"incidentNumber":    rep.IncidentNumber,
				"shareId":           shareID.String(),
				"recipientTenantId": recipient.ID.String(),
				"recipientSlug":     recipient.Slug,
				"reason":            reason,
			},
			"incident.share_revoked",
			nil,
			nil,
			fmt.Sprintf("%s revoked %s report access for %s", act.name, rep.IncidentNumber, recipient.Name),
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":        incidentID.String(),
				"incidentNumber":    rep.IncidentNumber,
				"shareId":           shareID.String(),
				"recipientTenantId": recipient.ID.String(),
			},
		)
	})
	return out, err
}

// ListSharedReports lists active incident report shares addressed to recipientTID.
func (s *Service) ListSharedReports(ctx context.Context, recipientTID uuid.UUID, actor *auth.Identity) ([]SharedReportSummary, error) {
	if !isAdminForTenant(actor, recipientTID) {
		return nil, ErrForbidden
	}
	rows, err := s.store.ListSharedIncidentReportsForRecipient(ctx, recipientTID)
	if err != nil {
		return nil, err
	}
	out := make([]SharedReportSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, SharedReportSummary{
			ShareID:                 r.ShareID,
			OriginatingTenantID:     r.OriginatingTenantID,
			OriginatingTenantSlug:   r.OriginatingTenantSlug,
			OriginatingTenantName:   r.OriginatingTenantName,
			IncidentID:              r.IncidentID,
			ReportID:                r.ReportID,
			IncidentNumber:          r.IncidentNumber,
			VersionNumber:           int(r.VersionNumber),
			ReportKind:              r.ReportKind,
			Title:                   r.Title,
			IncidentType:            r.IncidentType,
			OccurredAt:              r.OccurredAt.UTC(),
			LocationText:            r.LocationText,
			ApprovedByName:          r.ApprovedByName,
			ApprovedAt:              r.ApprovedAt.UTC(),
			Note:                    r.Note,
			SelectedAttachmentCount: int(r.SelectedAttachmentCount),
		})
	}
	return out, nil
}

// GetSharedReport reads one active shared incident report version, exposing only the approved
// version and selected evidence without any originating-town Logbook links.
func (s *Service) GetSharedReport(ctx context.Context, recipientTID uuid.UUID, actor *auth.Identity, shareID uuid.UUID) (SharedReportDetail, error) {
	if !isAdminForTenant(actor, recipientTID) {
		return SharedReportDetail{}, ErrForbidden
	}
	if shareID == uuid.Nil {
		return SharedReportDetail{}, invalidField("shareId", "Choose a valid shared report.")
	}
	row, err := s.store.GetSharedIncidentReportForRecipient(ctx, recipientTID, shareID)
	if errors.Is(err, db.ErrSharedReportNotFound) {
		return SharedReportDetail{}, ErrNotFound
	}
	if err != nil {
		return SharedReportDetail{}, err
	}

	var involved []IncidentPerson
	if len(row.InvolvedPeopleJSON) > 0 {
		if err := json.Unmarshal(row.InvolvedPeopleJSON, &involved); err != nil {
			return SharedReportDetail{}, err
		}
	}
	if involved == nil {
		involved = []IncidentPerson{}
	}
	// Strip originating-town internal user IDs from recipient view.
	for i := range involved {
		involved[i].UserID = nil
	}

	selectedSet := make(map[uuid.UUID]struct{}, len(row.SelectedAttachmentIDs))
	for _, id := range row.SelectedAttachmentIDs {
		selectedSet[id] = struct{}{}
	}

	var timeline []TimelineEntrySnapshot
	if len(row.TimelineSnapshotJSON) > 0 {
		if err := json.Unmarshal(row.TimelineSnapshotJSON, &timeline); err != nil {
			return SharedReportDetail{}, err
		}
	}
	if timeline == nil {
		timeline = []TimelineEntrySnapshot{}
	}
	for i := range timeline {
		// Never expose originating-town admin URLs or unselected attachment IDs.
		for j := range timeline[i].Subjects {
			timeline[i].Subjects[j].Link = ""
		}
		filteredAtts := make([]uuid.UUID, 0, len(timeline[i].AttachmentIDs))
		for _, aid := range timeline[i].AttachmentIDs {
			if _, ok := selectedSet[aid]; ok {
				filteredAtts = append(filteredAtts, aid)
			}
		}
		timeline[i].AttachmentIDs = filteredAtts
	}

	var allEvidence []EvidenceSnapshot
	if len(row.EvidenceSnapshotJSON) > 0 {
		if err := json.Unmarshal(row.EvidenceSnapshotJSON, &allEvidence); err != nil {
			return SharedReportDetail{}, err
		}
	}
	evidence := make([]EvidenceSnapshot, 0, len(row.SelectedAttachmentIDs))
	for _, ev := range allEvidence {
		if _, ok := selectedSet[ev.ID]; ok {
			// Strip originating-town internal user IDs from recipient view.
			ev.CollectedByUserID = nil
			evidence = append(evidence, ev)
		}
	}

	var custody []CustodyTransfer
	if len(row.CustodySnapshotJSON) > 0 {
		if err := json.Unmarshal(row.CustodySnapshotJSON, &custody); err != nil {
			return SharedReportDetail{}, err
		}
	}
	if custody == nil {
		custody = []CustodyTransfer{}
	}
	for i := range custody {
		custody[i].RecordedByUserID = nil
		if custody[i].AttachmentID != nil {
			if _, ok := selectedSet[*custody[i].AttachmentID]; !ok {
				custody[i].AttachmentID = nil
			}
		}
	}

	return SharedReportDetail{
		ShareID:               row.ShareID,
		OriginatingTenantID:   row.OriginatingTenantID,
		OriginatingTenantSlug: row.OriginatingTenantSlug,
		OriginatingTenantName: row.OriginatingTenantName,
		IncidentID:            row.IncidentID,
		ReportID:              row.ReportID,
		IncidentNumber:        row.IncidentNumber,
		VersionNumber:         int(row.VersionNumber),
		ReportKind:            row.ReportKind,
		Title:                 row.Title,
		IncidentType:          row.IncidentType,
		StatusAtFiling:        row.StatusAtFiling,
		OccurredAt:            row.OccurredAt.UTC(),
		LocationText:          row.LocationText,
		WeatherText:           row.WeatherText,
		ResponsibleName:       row.ResponsibleName,
		InvolvedPeople:        involved,
		Narrative:             row.Narrative,
		Findings:              row.Findings,
		ActionsTaken:          row.ActionsTaken,
		Outcome:               row.Outcome,
		FollowUp:              row.FollowUp,
		Timeline:              timeline,
		Evidence:              evidence,
		Custody:               custody,
		FiledByName:           row.FiledByName,
		FiledAt:               row.FiledAt.UTC(),
		ApprovedByName:        row.ApprovedByName,
		ApprovedAt:            row.ApprovedAt.UTC(),
		Note:                  row.Note,
	}, nil
}

// OpenSharedAttachment streams one selected evidence item from an active share to the recipient Authority
// and records access in the recipient's audit log and Logbook (201 CMR 17.04(4)).
func (s *Service) OpenSharedAttachment(ctx context.Context, recipientTID uuid.UUID, actor *auth.Identity, shareID, attachmentID uuid.UUID, thumb bool) ([]byte, string, string, error) {
	if !isAdminForTenant(actor, recipientTID) {
		return nil, "", "", ErrForbidden
	}
	if shareID == uuid.Nil || attachmentID == uuid.Nil || s.attachments == nil {
		return nil, "", "", ErrNotFound
	}
	ptr, err := s.store.GetSharedIncidentAttachmentForRecipient(ctx, recipientTID, shareID, attachmentID)
	if errors.Is(err, db.ErrSharedReportNotFound) {
		return nil, "", "", ErrNotFound
	}
	if err != nil {
		return nil, "", "", err
	}
	b, ct, name, err := s.attachments.ReadBlob(ctx, ptr.StorageKey, ptr.ThumbStorageKey, ptr.ContentType, ptr.OriginalFilename, thumb)
	if err != nil {
		if errors.Is(err, attachments.ErrNotFound) {
			return nil, "", "", ErrNotFound
		}
		return nil, "", "", err
	}

	// Best-effort monitoring record inside recipient Authority (201 CMR 17.04(4)).
	if !thumb {
		_ = s.store.WithTenantTx(ctx, recipientTID, func(q *gen.Queries) error {
			act, err := resolveActor(ctx, q, actor, recipientTID)
			if err != nil {
				return err
			}
			return recordAuditAndFeed(
				ctx, q, recipientTID, act,
				"incident.shared_evidence.download", pgtype.UUID{},
				map[string]any{
					"shareId":      shareID.String(),
					"attachmentId": attachmentID.String(),
					"filename":     name,
				},
				"incident.shared_evidence_downloaded",
				nil,
				nil,
				act.name+" opened shared incident evidence "+name,
				"/console/incidents/shared/"+shareID.String(),
				map[string]any{
					"shareId":      shareID.String(),
					"attachmentId": attachmentID.String(),
				},
			)
		})
	}
	return b, ct, name, nil
}
