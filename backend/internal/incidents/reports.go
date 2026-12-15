package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// FileReport snapshots the incident's current facts, timeline, selected evidence, and
// chain-of-custody records into an immutable initial or supplemental report version.
func (s *Service) FileReport(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID, selectedOverride *[]uuid.UUID) (IncidentDetail, error) {
	if !isAdminForTenant(actor, tid) {
		return IncidentDetail{}, ErrForbidden
	}
	if incidentID == uuid.Nil {
		return IncidentDetail{}, invalidField("id", "Choose a valid incident.")
	}

	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		inc, err := q.GetIncidentForUpdate(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(inc.Title) == "" {
			return invalidField("title", "Enter an incident title before filing.")
		}
		if strings.TrimSpace(inc.Narrative) == "" {
			return invalidField("narrative", "Enter a narrative before filing the report.")
		}

		entryRows, err := q.ListIncidentEntriesByIncidentID(ctx, incidentID)
		if err != nil {
			return err
		}
		raws := make([]rawLogEntry, 0, len(entryRows))
		for _, r := range entryRows {
			raws = append(raws, incidentEntryRowToRaw(r))
		}
		entries, err := s.hydrateEntriesTx(ctx, q, raws)
		if err != nil {
			return err
		}

		availMap, err := s.availableIncidentAttachmentsTx(ctx, q, incidentID)
		if err != nil {
			return err
		}

		var chosenIDs []uuid.UUID
		if selectedOverride != nil {
			chosenIDs = dedupeUUIDs(*selectedOverride)
			for _, id := range chosenIDs {
				if _, ok := availMap[id]; !ok {
					return invalidField("selectedAttachmentIds", "Choose evidence attached to this incident or its entries.")
				}
			}
		} else {
			for _, id := range inc.SelectedAttachmentIds {
				if _, ok := availMap[id]; ok {
					chosenIDs = append(chosenIDs, id)
				}
			}
			chosenIDs = dedupeUUIDs(chosenIDs)
		}
		chosenSet := make(map[uuid.UUID]struct{}, len(chosenIDs))
		for _, id := range chosenIDs {
			chosenSet[id] = struct{}{}
		}

		timelineSnap := make([]TimelineEntrySnapshot, 0, len(entries))
		var feedTags []feed.SubjectTag
		seenTag := make(map[feed.SubjectTag]struct{})
		for _, e := range entries {
			attIDs := make([]uuid.UUID, 0, len(e.Attachments))
			for _, a := range e.Attachments {
				if _, ok := chosenSet[a.ID]; ok {
					attIDs = append(attIDs, a.ID)
				}
			}
			for _, sub := range e.Subjects {
				t := feed.SubjectTag{Kind: feed.SubjectKind(sub.Kind), ID: sub.ID}
				if _, ok := seenTag[t]; !ok {
					seenTag[t] = struct{}{}
					feedTags = append(feedTags, t)
				}
			}
			timelineSnap = append(timelineSnap, TimelineEntrySnapshot{
				EntryID:         e.ID,
				EntryType:       e.EntryType,
				OccurredAt:      e.OccurredAt,
				RecordedAt:      e.RecordedAt,
				Note:            e.Note,
				LocationText:    e.LocationText,
				AuthorName:      e.AuthorName,
				CorrectsEntryID: e.CorrectsEntryID,
				Subjects:        e.Subjects,
				AttachmentIDs:   attIDs,
			})
		}

		evidenceSnap := make([]EvidenceSnapshot, 0, len(chosenIDs))
		for _, id := range chosenIDs {
			a := availMap[id]
			evidenceSnap = append(evidenceSnap, attachmentToEvidenceSnapshot(a))
		}

		custodyRows, err := q.ListEvidenceCustodyTransfersByIncidentID(ctx, incidentID)
		if err != nil {
			return err
		}
		custodySnap := make([]CustodyTransfer, 0, len(custodyRows))
		for _, cr := range custodyRows {
			custodySnap = append(custodySnap, genCustodyToModel(cr))
		}

		maxVer, err := q.GetMaxIncidentReportVersion(ctx, incidentID)
		if err != nil {
			return err
		}
		nextVer := int(maxVer) + 1
		reportKind := ReportKindInitial
		if nextVer > 1 {
			reportKind = ReportKindSupplemental
		}

		nextStatus := inc.Status
		if nextStatus == IncidentStatusDraft || nextStatus == IncidentStatusOpen {
			nextStatus = IncidentStatusFiled
		}

		timelineJSON, err := json.Marshal(timelineSnap)
		if err != nil {
			return err
		}
		evidenceJSON, err := json.Marshal(evidenceSnap)
		if err != nil {
			return err
		}
		custodyJSON, err := json.Marshal(custodySnap)
		if err != nil {
			return err
		}

		reportID := uuid.New()
		if _, err := q.CreateIncidentReport(ctx, gen.CreateIncidentReportParams{
			ID:                reportID,
			TenantID:          tid,
			IncidentID:        incidentID,
			VersionNumber:     int32(nextVer),
			ReportKind:        reportKind,
			Title:             inc.Title,
			IncidentNumber:    inc.IncidentNumber,
			IncidentType:      inc.IncidentType,
			StatusAtFiling:    nextStatus,
			OccurredAt:        inc.OccurredAt,
			LocationText:      inc.LocationText,
			WeatherText:       inc.WeatherText,
			ResponsibleName:   inc.ResponsibleName,
			InvolvedPeople:    inc.InvolvedPeople,
			Narrative:         inc.Narrative,
			Findings:          inc.Findings,
			ActionsTaken:      inc.ActionsTaken,
			Outcome:           inc.Outcome,
			FollowUp:          inc.FollowUp,
			TimelineSnapshot:  timelineJSON,
			EvidenceSnapshot:  evidenceJSON,
			CustodySnapshot:   custodyJSON,
			FiledByUserID:     act.userID,
			FiledByIdentityID: act.identityID,
			FiledByName:       act.name,
		}); err != nil {
			return err
		}

		if chosenIDs == nil {
			chosenIDs = []uuid.UUID{}
		}
		if _, err := q.UpdateIncident(ctx, gen.UpdateIncidentParams{
			Title: inc.Title, IncidentType: inc.IncidentType, Status: nextStatus,
			OccurredAt: inc.OccurredAt, LocationText: inc.LocationText, WeatherText: inc.WeatherText,
			ResponsibleUserID: inc.ResponsibleUserID, ResponsibleIdentityID: inc.ResponsibleIdentityID, ResponsibleName: inc.ResponsibleName,
			InvolvedPeople: inc.InvolvedPeople, SelectedAttachmentIds: chosenIDs,
			Narrative: inc.Narrative, Findings: inc.Findings, ActionsTaken: inc.ActionsTaken, Outcome: inc.Outcome, FollowUp: inc.FollowUp,
			ID: incidentID,
		}); err != nil {
			return err
		}

		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.report.file", pgtype.UUID{},
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"reportId":       reportID.String(),
				"versionNumber":  nextVer,
				"reportKind":     reportKind,
			},
			"incident.report_filed",
			nil,
			feedTags,
			fmt.Sprintf("%s filed %s report v%d for incident %s", act.name, reportKind, nextVer, inc.IncidentNumber),
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"reportId":       reportID.String(),
				"versionNumber":  nextVer,
				"reportKind":     reportKind,
			},
		)
	})
	if err != nil {
		return IncidentDetail{}, err
	}
	return s.GetIncident(ctx, tid, actor, incidentID)
}

func attachmentToEvidenceSnapshot(a attachments.Attachment) EvidenceSnapshot {
	return EvidenceSnapshot{
		ID:                    a.ID,
		EntityType:            a.EntityType,
		EntityID:              a.EntityID,
		Kind:                  a.Kind,
		Caption:               a.Caption,
		OriginalFilename:      a.OriginalFilename,
		ContentType:           a.ContentType,
		SizeBytes:             a.SizeBytes,
		Width:                 a.Width,
		Height:                a.Height,
		CollectedByUserID:     a.CollectedByUserID,
		CollectedByIdentityID: a.CollectedByIdentityID,
		CollectedByName:       a.CollectedByName,
		CollectedAt:           a.CollectedAt,
		CollectedLocation:     a.CollectedLocation,
		EvidenceTag:           a.EvidenceTag,
		CreatedAt:             a.CreatedAt,
	}
}

func genReportToModel(r gen.IncidentReport) (ReportVersion, error) {
	var involved []IncidentPerson
	if len(r.InvolvedPeople) > 0 {
		if err := json.Unmarshal(r.InvolvedPeople, &involved); err != nil {
			return ReportVersion{}, err
		}
	}
	if involved == nil {
		involved = []IncidentPerson{}
	}
	var timeline []TimelineEntrySnapshot
	if len(r.TimelineSnapshot) > 0 {
		if err := json.Unmarshal(r.TimelineSnapshot, &timeline); err != nil {
			return ReportVersion{}, err
		}
	}
	if timeline == nil {
		timeline = []TimelineEntrySnapshot{}
	}
	var evidence []EvidenceSnapshot
	if len(r.EvidenceSnapshot) > 0 {
		if err := json.Unmarshal(r.EvidenceSnapshot, &evidence); err != nil {
			return ReportVersion{}, err
		}
	}
	if evidence == nil {
		evidence = []EvidenceSnapshot{}
	}
	var custody []CustodyTransfer
	if len(r.CustodySnapshot) > 0 {
		if err := json.Unmarshal(r.CustodySnapshot, &custody); err != nil {
			return ReportVersion{}, err
		}
	}
	if custody == nil {
		custody = []CustodyTransfer{}
	}

	return ReportVersion{
		ID:                r.ID,
		IncidentID:        r.IncidentID,
		VersionNumber:     int(r.VersionNumber),
		ReportKind:        r.ReportKind,
		Title:             r.Title,
		IncidentNumber:    r.IncidentNumber,
		IncidentType:      r.IncidentType,
		StatusAtFiling:    r.StatusAtFiling,
		OccurredAt:        r.OccurredAt.Time.UTC(),
		LocationText:      r.LocationText,
		WeatherText:       r.WeatherText,
		ResponsibleName:   r.ResponsibleName,
		InvolvedPeople:    involved,
		Narrative:         r.Narrative,
		Findings:          r.Findings,
		ActionsTaken:      r.ActionsTaken,
		Outcome:           r.Outcome,
		FollowUp:          r.FollowUp,
		Timeline:          timeline,
		Evidence:          evidence,
		Custody:           custody,
		FiledByUserID:     pgUUIDToPtr(r.FiledByUserID),
		FiledByIdentityID: pgUUIDToPtr(r.FiledByIdentityID),
		FiledByName:       r.FiledByName,
		FiledAt:           r.FiledAt.Time.UTC(),
	}, nil
}
