package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
)

func normalizeIncidentType(raw string) (string, error) {
	it := strings.TrimSpace(strings.ToLower(raw))
	if it == "" {
		return IncidentTypeOther, nil
	}
	if !isValidIncidentType(it) {
		return "", invalidField("incidentType", "Choose a valid incident type.")
	}
	return it, nil
}

// lockIncidentPeople makes an account merge of these people, or of the person who acts, wait until
// the action is saved. Call it before the lock on the incident or its entries, because the merge
// locks the accounts first.
func lockIncidentPeople(ctx context.Context, q *gen.Queries, actor *auth.Identity, responsible *uuid.UUID, people []IncidentPerson) error {
	ids := []uuid.UUID{}
	if responsible != nil {
		ids = append(ids, *responsible)
	}
	for _, p := range people {
		if p.UserID != nil {
			ids = append(ids, *p.UserID)
		}
	}
	return q.LockLogEntryPeople(ctx, gen.LockLogEntryPeopleParams{AuthorID: actor.RealIdentityID(), PersonIds: ids})
}

func validateInvolvedPeople(ctx context.Context, q *gen.Queries, tid uuid.UUID, people []IncidentPerson) ([]IncidentPerson, error) {
	if len(people) == 0 {
		return []IncidentPerson{}, nil
	}
	out := make([]IncidentPerson, 0, len(people))
	for _, p := range people {
		name := strings.TrimSpace(p.Name)
		role := strings.TrimSpace(p.Role)
		phone := strings.TrimSpace(p.Phone)
		email := strings.TrimSpace(p.Email)
		notes := strings.TrimSpace(p.Notes)

		if p.UserID != nil && *p.UserID != uuid.Nil {
			ok, err := q.FeedSubjectExists(ctx, gen.FeedSubjectExistsParams{
				SubjectKind: "person",
				TenantID:    tid,
				SubjectID:   *p.UserID,
			})
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, invalidField("involvedPeople", "Choose a person who belongs to this municipality.")
			}
			if name == "" {
				name, err = feed.Name(ctx, q, p.UserID, "")
				if err != nil {
					return nil, err
				}
			}
		}
		if name == "" {
			return nil, invalidField("involvedPeople", "Enter a name for each person involved.")
		}
		if role == "" {
			role = "Involved"
		}
		if err := checkLen(name, "involvedPeople", "Keep person names under 120 characters.", 120); err != nil {
			return nil, err
		}
		if err := checkLen(role, "involvedPeople", "Keep person roles under 80 characters.", 80); err != nil {
			return nil, err
		}
		if err := checkLen(phone, "involvedPeople", "Keep phone numbers under 40 characters.", 40); err != nil {
			return nil, err
		}
		if err := checkLen(email, "involvedPeople", "Keep email addresses under 160 characters.", 160); err != nil {
			return nil, err
		}
		if err := checkLen(notes, "involvedPeople", "Keep person notes under 500 characters.", 500); err != nil {
			return nil, err
		}
		out = append(out, IncidentPerson{
			UserID: p.UserID,
			Name:   name,
			Role:   role,
			Phone:  phone,
			Email:  email,
			Notes:  notes,
		})
	}
	return out, nil
}

func resolveResponsibleStaff(ctx context.Context, q *gen.Queries, tid uuid.UUID, requested *uuid.UUID, fallback actorInfo) (pgtype.UUID, pgtype.UUID, string, error) {
	if requested == nil || *requested == uuid.Nil {
		return fallback.userID, fallback.identityID, fallback.name, nil
	}
	ok, err := q.FeedSubjectExists(ctx, gen.FeedSubjectExistsParams{
		SubjectKind: "person",
		TenantID:    tid,
		SubjectID:   *requested,
	})
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", err
	}
	if !ok {
		return pgtype.UUID{}, pgtype.UUID{}, "", invalidField("responsibleUserId", "Choose a valid staff member in this municipality.")
	}
	u, err := q.GetUserByID(ctx, *requested)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", err
	}
	if u.Role != auth.RoleAdmin {
		return pgtype.UUID{}, pgtype.UUID{}, "", invalidField("responsibleUserId", "Choose a valid staff member in this municipality.")
	}
	name, err := feed.Name(ctx, q, requested, "")
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, "", err
	}
	return pgtype.UUID{Bytes: u.ID, Valid: true}, pgtype.UUID{Bytes: u.IdentityID, Valid: true}, feed.Or(name, "Staff"), nil
}

func dedupeUUIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[uuid.UUID]struct{}, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// CreateIncident creates a harbor incident and optionally links initial log entries.
func (s *Service) CreateIncident(ctx context.Context, tid uuid.UUID, actor *auth.Identity, in CreateIncidentInput) (IncidentDetail, error) {
	if !isAdminForTenant(actor, tid) {
		return IncidentDetail{}, ErrForbidden
	}
	incType, err := normalizeIncidentType(in.IncidentType)
	if err != nil {
		return IncidentDetail{}, err
	}
	title := strings.TrimSpace(in.Title)
	locationText := strings.TrimSpace(in.LocationText)
	weatherText := strings.TrimSpace(in.WeatherText)
	narrative := strings.TrimSpace(in.Narrative)

	for _, c := range []struct {
		v, field, msg string
		max           int
	}{
		{title, "title", "Keep incident titles under 200 characters.", 200},
		{locationText, "locationText", "Keep locations under 200 characters.", 200},
		{weatherText, "weatherText", "Keep weather notes under 200 characters.", 200},
		{narrative, "narrative", "Keep narratives under 20,000 characters.", 20000},
	} {
		if err := checkLen(c.v, c.field, c.msg, c.max); err != nil {
			return IncidentDetail{}, err
		}
	}

	entryIDs := dedupeUUIDs(in.LogEntryIDs)
	incID := uuid.New()

	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}

		if err := lockIncidentPeople(ctx, q, actor, in.ResponsibleUserID, in.InvolvedPeople); err != nil {
			return err
		}
		entryIDs, entries, err := s.lockCurrentEntriesTx(ctx, q, entryIDs)
		if err != nil {
			return err
		}

		people, err := validateInvolvedPeople(ctx, q, tid, in.InvolvedPeople)
		if err != nil {
			return err
		}
		respUser, respIdent, respName, err := resolveResponsibleStaff(ctx, q, tid, in.ResponsibleUserID, act)
		if err != nil {
			return err
		}

		occ := time.Now().UTC()
		if in.OccurredAt != nil && !in.OccurredAt.IsZero() {
			occ = in.OccurredAt.UTC()
		} else if len(entries) > 0 {
			occ = entries[0].OccurredAt
		}
		if title == "" {
			if len(entries) > 0 && entries[0].Note != "" {
				title = feed.Excerpt(entries[0].Note, 95)
			} else {
				title = "Harbor incident"
			}
		}
		if locationText == "" {
			for _, e := range entries {
				if e.LocationText != "" {
					locationText = e.LocationText
					break
				}
			}
		}

		var selectedAtts []uuid.UUID
		var tags []feed.SubjectTag
		seenTag := make(map[feed.SubjectTag]struct{})
		for _, e := range entries {
			for _, a := range e.Attachments {
				selectedAtts = append(selectedAtts, a.ID)
			}
			for _, s := range e.Subjects {
				t := feed.SubjectTag{Kind: feed.SubjectKind(s.Kind), ID: s.ID}
				if _, ok := seenTag[t]; !ok {
					seenTag[t] = struct{}{}
					tags = append(tags, t)
				}
			}
		}
		selectedAtts = dedupeUUIDs(selectedAtts)
		if selectedAtts == nil {
			selectedAtts = []uuid.UUID{}
		}

		seq, err := q.NextIncidentCounter(ctx, gen.NextIncidentCounterParams{
			TenantID: tid,
			Year:     int32(occ.Year()),
		})
		if err != nil {
			return err
		}
		incNumber := fmt.Sprintf("INC-%04d-%03d", occ.Year(), seq)
		peopleJSON, err := json.Marshal(people)
		if err != nil {
			return err
		}

		if _, err := q.CreateIncident(ctx, gen.CreateIncidentParams{
			ID:                    incID,
			TenantID:              tid,
			IncidentNumber:        incNumber,
			Title:                 title,
			IncidentType:          incType,
			Status:                IncidentStatusDraft,
			OccurredAt:            pgtype.Timestamptz{Time: occ, Valid: true},
			LocationText:          locationText,
			WeatherText:           weatherText,
			ResponsibleUserID:     respUser,
			ResponsibleIdentityID: respIdent,
			ResponsibleName:       respName,
			InvolvedPeople:        peopleJSON,
			SelectedAttachmentIds: selectedAtts,
			Narrative:             narrative,
			CreatedByUserID:       act.userID,
			CreatedByIdentityID:   act.identityID,
			CreatedByName:         act.name,
		}); err != nil {
			return err
		}

		for _, eid := range entryIDs {
			if err := q.InsertIncidentEntry(ctx, gen.InsertIncidentEntryParams{
				TenantID:          tid,
				IncidentID:        incID,
				LogEntryID:        eid,
				AddedByUserID:     act.userID,
				AddedByIdentityID: act.identityID,
			}); err != nil {
				return err
			}
		}

		if err := feed.TouchLogEntries(ctx, q, entryIDs); err != nil {
			return err
		}
		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.create", pgtype.UUID{},
			map[string]any{
				"incidentId":     incID.String(),
				"incidentNumber": incNumber,
				"entryCount":     len(entryIDs),
			},
			"incident.created",
			&occ,
			tags,
			act.name+" opened incident "+incNumber+" ("+title+")",
			"/console/incidents/"+incID.String(),
			map[string]any{
				"incidentId":     incID.String(),
				"incidentNumber": incNumber,
			},
			narrative,
		)
	})
	if err != nil {
		return IncidentDetail{}, err
	}
	return s.GetIncident(ctx, tid, actor, incID)
}

// ListIncidents lists harbor incidents in tid with optional status/type/text filters.
func (s *Service) ListIncidents(ctx context.Context, tid uuid.UUID, actor *auth.Identity, f ListIncidentsFilter) ([]IncidentSummary, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	var statusPtr, typePtr *string
	if strings.TrimSpace(f.Status) != "" {
		st := strings.TrimSpace(strings.ToLower(f.Status))
		if !isValidIncidentStatus(st) {
			return nil, invalidField("status", "Choose draft or filed.")
		}
		statusPtr = &st
	}
	if strings.TrimSpace(f.IncidentType) != "" {
		it, err := normalizeIncidentType(f.IncidentType)
		if err != nil {
			return nil, err
		}
		typePtr = &it
	}
	qStr := strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(qStr) > 100 {
		return nil, invalidField("q", "Search for at most 100 characters.")
	}
	var qPtr *string
	if qStr != "" {
		esc := likeEscaper.Replace(qStr)
		qPtr = &esc
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		return nil, invalidField("limit", "Ask for at most 200 incidents.")
	}

	var out []IncidentSummary
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListIncidents(ctx, gen.ListIncidentsParams{
			Status:       statusPtr,
			IncidentType: typePtr,
			Q:            qPtr,
			RowLimit:     int32(limit),
		})
		if err != nil {
			return err
		}
		out = make([]IncidentSummary, 0, len(rows))
		if len(rows) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}

		entryCounts := make(map[uuid.UUID]int)
		if ecRows, err := q.CountIncidentEntriesByIncidentIDs(ctx, ids); err != nil {
			return err
		} else {
			for _, er := range ecRows {
				entryCounts[er.IncidentID] = int(er.EntryCount)
			}
		}

		reportCounts := make(map[uuid.UUID]int)
		if rcRows, err := q.CountIncidentReportsByIncidentIDs(ctx, ids); err != nil {
			return err
		} else {
			for _, rr := range rcRows {
				reportCounts[rr.IncidentID] = int(rr.ReportCount)
			}
		}

		shareCounts := make(map[uuid.UUID]int)
		if scRows, err := q.CountActiveSharesByIncidentIDs(ctx, ids); err != nil {
			return err
		} else {
			for _, sr := range scRows {
				shareCounts[sr.IncidentID] = int(sr.ActiveShareCount)
			}
		}

		for _, r := range rows {
			out = append(out, IncidentSummary{
				ID:               r.ID,
				IncidentNumber:   r.IncidentNumber,
				Title:            r.Title,
				IncidentType:     r.IncidentType,
				Status:           r.Status,
				OccurredAt:       r.OccurredAt.Time.UTC(),
				LocationText:     r.LocationText,
				ResponsibleName:  r.ResponsibleName,
				EntryCount:       entryCounts[r.ID],
				ReportCount:      reportCounts[r.ID],
				ActiveShareCount: shareCounts[r.ID],
				CreatedByName:    r.CreatedByName,
				CreatedAt:        r.CreatedAt.Time.UTC(),
				UpdatedAt:        r.UpdatedAt.Time.UTC(),
			})
		}
		return nil
	})
	return out, err
}

// GetIncident loads the full incident workspace.
func (s *Service) GetIncident(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID) (IncidentDetail, error) {
	if !isAdminForTenant(actor, tid) {
		return IncidentDetail{}, ErrForbidden
	}
	if incidentID == uuid.Nil {
		return IncidentDetail{}, invalidField("id", "Choose a valid incident.")
	}
	var out IncidentDetail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var err error
		out, err = s.loadIncidentDetailTx(ctx, q, incidentID)
		return err
	})
	return out, err
}

func (s *Service) loadIncidentDetailTx(ctx context.Context, q *gen.Queries, incidentID uuid.UUID) (IncidentDetail, error) {
	inc, err := q.GetIncident(ctx, incidentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return IncidentDetail{}, ErrNotFound
	}
	if err != nil {
		return IncidentDetail{}, err
	}

	entryRows, err := q.ListIncidentEntriesByIncidentID(ctx, incidentID)
	if err != nil {
		return IncidentDetail{}, err
	}
	raws := make([]rawLogEntry, 0, len(entryRows))
	for _, r := range entryRows {
		raws = append(raws, incidentEntryRowToRaw(r))
	}
	entries, err := s.hydrateEntriesTx(ctx, q, raws)
	if err != nil {
		return IncidentDetail{}, err
	}

	allAtts, err := incidentAttachmentsTx(ctx, q, incidentID, entries)
	if err != nil {
		return IncidentDetail{}, err
	}

	custodyRows, err := q.ListEvidenceCustodyTransfersByIncidentID(ctx, incidentID)
	if err != nil {
		return IncidentDetail{}, err
	}
	custody := make([]CustodyTransfer, 0, len(custodyRows))
	for _, cr := range custodyRows {
		custody = append(custody, genCustodyToModel(cr))
	}

	reportRows, err := q.ListIncidentReportsByIncidentID(ctx, incidentID)
	if err != nil {
		return IncidentDetail{}, err
	}
	reports := make([]ReportVersion, 0, len(reportRows))
	for _, rr := range reportRows {
		rep, err := genReportToModel(rr)
		if err != nil {
			return IncidentDetail{}, err
		}
		reports = append(reports, rep)
	}

	shareRows, err := q.ListIncidentReportSharesByIncidentID(ctx, incidentID)
	if err != nil {
		return IncidentDetail{}, err
	}
	shares := make([]ReportShare, 0, len(shareRows))
	for _, sr := range shareRows {
		sel := sr.SelectedAttachmentIds
		if sel == nil {
			sel = []uuid.UUID{}
		}
		shares = append(shares, ReportShare{
			ID:                    sr.ID,
			IncidentID:            sr.IncidentID,
			ReportID:              sr.ReportID,
			VersionNumber:         int(sr.VersionNumber),
			ReportKind:            sr.ReportKind,
			RecipientTenantID:     sr.RecipientTenantID,
			RecipientTenantSlug:   sr.RecipientTenantSlug,
			RecipientTenantName:   sr.RecipientTenantName,
			SelectedAttachmentIDs: sel,
			Note:                  sr.Note,
			Status:                sr.Status,
			ApprovedByName:        sr.ApprovedByName,
			ApprovedAt:            sr.ApprovedAt.Time.UTC(),
			RevokedByName:         sr.RevokedByName,
			RevokedAt:             pgTimeToPtr(sr.RevokedAt),
			RevokeReason:          sr.RevokeReason,
		})
	}

	var involved []IncidentPerson
	if len(inc.InvolvedPeople) > 0 {
		_ = json.Unmarshal(inc.InvolvedPeople, &involved)
	}
	if involved == nil {
		involved = []IncidentPerson{}
	}
	selectedIDs := inc.SelectedAttachmentIds
	if selectedIDs == nil {
		selectedIDs = []uuid.UUID{}
	}

	return IncidentDetail{
		ID:                    inc.ID,
		IncidentNumber:        inc.IncidentNumber,
		Title:                 inc.Title,
		IncidentType:          inc.IncidentType,
		Status:                inc.Status,
		OccurredAt:            inc.OccurredAt.Time.UTC(),
		LocationText:          inc.LocationText,
		WeatherText:           inc.WeatherText,
		ResponsibleUserID:     pgUUIDToPtr(inc.ResponsibleUserID),
		ResponsibleIdentityID: pgUUIDToPtr(inc.ResponsibleIdentityID),
		ResponsibleName:       inc.ResponsibleName,
		InvolvedPeople:        involved,
		SelectedAttachmentIDs: selectedIDs,
		Narrative:             inc.Narrative,
		Entries:               entries,
		Attachments:           allAtts,
		CustodyTransfers:      custody,
		Reports:               reports,
		Shares:                shares,
		CreatedByName:         inc.CreatedByName,
		CreatedAt:             inc.CreatedAt.Time.UTC(),
		UpdatedAt:             inc.UpdatedAt.Time.UTC(),
	}, nil
}

func (s *Service) lockCurrentEntriesTx(ctx context.Context, q *gen.Queries, ids []uuid.UUID) ([]uuid.UUID, []LogEntry, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	current, err := lockCurrentEntryIDs(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	rows, err := q.ListLogEntriesByIDs(ctx, current)
	if err != nil {
		return nil, nil, err
	}
	raws := make([]rawLogEntry, 0, len(rows))
	for _, r := range rows {
		raws = append(raws, byIDsRowToRaw(r))
	}
	entries, err := s.hydrateEntriesTx(ctx, q, raws)
	return current, entries, err
}

func incidentAttachmentsTx(ctx context.Context, q *gen.Queries, incidentID uuid.UUID, entries []LogEntry) ([]attachments.Attachment, error) {
	directAttRows, err := q.ListEvidenceAttachmentsForEntities(ctx, gen.ListEvidenceAttachmentsForEntitiesParams{
		EntityType: attachments.EntityIncident,
		EntityIds:  []uuid.UUID{incidentID},
	})
	if err != nil {
		return nil, err
	}
	allAtts := make([]attachments.Attachment, 0, len(directAttRows))
	seenAtt := make(map[uuid.UUID]struct{})
	for _, e := range entries {
		for _, a := range e.Attachments {
			if _, ok := seenAtt[a.ID]; !ok {
				seenAtt[a.ID] = struct{}{}
				allAtts = append(allAtts, a)
			}
		}
	}
	for _, ar := range directAttRows {
		a := genAttachmentToModel(ar)
		if _, ok := seenAtt[a.ID]; !ok {
			seenAtt[a.ID] = struct{}{}
			allAtts = append(allAtts, a)
		}
	}
	return allAtts, nil
}

func (s *Service) availableIncidentAttachmentsTx(ctx context.Context, q *gen.Queries, incidentID uuid.UUID) (map[uuid.UUID]attachments.Attachment, error) {
	entryIDs, err := q.ListIncidentEntryIDs(ctx, incidentID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]attachments.Attachment)
	if len(entryIDs) > 0 {
		attRows, err := q.ListEvidenceAttachmentsForEntities(ctx, gen.ListEvidenceAttachmentsForEntitiesParams{
			EntityType: attachments.EntityLogEntry,
			EntityIds:  entryIDs,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range attRows {
			out[r.ID] = genAttachmentToModel(r)
		}
	}
	incAttRows, err := q.ListEvidenceAttachmentsForEntities(ctx, gen.ListEvidenceAttachmentsForEntitiesParams{
		EntityType: attachments.EntityIncident,
		EntityIds:  []uuid.UUID{incidentID},
	})
	if err != nil {
		return nil, err
	}
	for _, r := range incAttRows {
		out[r.ID] = genAttachmentToModel(r)
	}
	return out, nil
}

// UpdateIncident updates editable incident draft facts without altering filed versions or original log entries.
func (s *Service) UpdateIncident(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID, in UpdateIncidentInput) (IncidentDetail, error) {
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
		var people []IncidentPerson
		if in.InvolvedPeople != nil {
			people = *in.InvolvedPeople
		}
		if err := lockIncidentPeople(ctx, q, actor, in.ResponsibleUserID, people); err != nil {
			return err
		}
		inc, err := q.GetIncidentForUpdate(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}

		title := inc.Title
		if in.Title != nil {
			title = strings.TrimSpace(*in.Title)
			if title == "" {
				return invalidField("title", "Enter an incident title.")
			}
			if err := checkLen(title, "title", "Keep incident titles under 200 characters.", 200); err != nil {
				return err
			}
		}
		incType := inc.IncidentType
		if in.IncidentType != nil {
			incType, err = normalizeIncidentType(*in.IncidentType)
			if err != nil {
				return err
			}
		}
		occ := inc.OccurredAt
		if in.OccurredAt != nil && !in.OccurredAt.IsZero() {
			occ = pgtype.Timestamptz{Time: in.OccurredAt.UTC(), Valid: true}
		}
		locationText := inc.LocationText
		if in.LocationText != nil {
			locationText = strings.TrimSpace(*in.LocationText)
			if err := checkLen(locationText, "locationText", "Keep locations under 200 characters.", 200); err != nil {
				return err
			}
		}
		weatherText := inc.WeatherText
		if in.WeatherText != nil {
			weatherText = strings.TrimSpace(*in.WeatherText)
			if err := checkLen(weatherText, "weatherText", "Keep weather notes under 200 characters.", 200); err != nil {
				return err
			}
		}
		narrative := inc.Narrative
		if in.Narrative != nil {
			narrative = strings.TrimSpace(*in.Narrative)
			if err := checkLen(narrative, "narrative", "Keep narratives under 20,000 characters.", 20000); err != nil {
				return err
			}
		}

		respUser := inc.ResponsibleUserID
		respIdent := inc.ResponsibleIdentityID
		respName := inc.ResponsibleName
		if in.ClearResponsibleUser {
			respUser = pgtype.UUID{}
			respIdent = pgtype.UUID{}
			respName = ""
		} else if in.ResponsibleUserID != nil && *in.ResponsibleUserID != uuid.Nil {
			respUser, respIdent, respName, err = resolveResponsibleStaff(ctx, q, tid, in.ResponsibleUserID, act)
			if err != nil {
				return err
			}
		}

		peopleJSON := inc.InvolvedPeople
		if in.InvolvedPeople != nil {
			people, err := validateInvolvedPeople(ctx, q, tid, *in.InvolvedPeople)
			if err != nil {
				return err
			}
			peopleJSON, err = json.Marshal(people)
			if err != nil {
				return err
			}
		}

		selectedAtts := inc.SelectedAttachmentIds
		if in.SelectedAttachmentIDs != nil {
			avail, err := s.availableIncidentAttachmentsTx(ctx, q, incidentID)
			if err != nil {
				return err
			}
			next := dedupeUUIDs(*in.SelectedAttachmentIDs)
			for _, id := range next {
				if _, ok := avail[id]; !ok {
					return invalidField("selectedAttachmentIds", "Choose evidence attached to this incident or its entries.")
				}
			}
			if next == nil {
				next = []uuid.UUID{}
			}
			selectedAtts = next
		}
		if selectedAtts == nil {
			selectedAtts = []uuid.UUID{}
		}

		if _, err := q.UpdateIncident(ctx, gen.UpdateIncidentParams{
			Title:                 title,
			IncidentType:          incType,
			Status:                inc.Status,
			OccurredAt:            occ,
			LocationText:          locationText,
			WeatherText:           weatherText,
			ResponsibleUserID:     respUser,
			ResponsibleIdentityID: respIdent,
			ResponsibleName:       respName,
			InvolvedPeople:        peopleJSON,
			SelectedAttachmentIds: selectedAtts,
			Narrative:             narrative,
			ID:                    incidentID,
		}); err != nil {
			return err
		}

		// Each autosave keeps its audit row. The Logbook shows one line for a run of edits: the
		// first edit writes it, and later edits add nothing, so the live feed never repeats it.
		sameRun, err := q.IncidentEditRunOpen(ctx, gen.IncidentEditRunOpenParams{
			TenantID:        tid,
			ActorIdentityID: act.identityID,
			ActorUserID:     act.userID,
			IncidentID:      incidentID.String(),
		})
		if err != nil {
			return err
		}
		detail := map[string]any{
			"incidentId":     incidentID.String(),
			"incidentNumber": inc.IncidentNumber,
		}
		// A person or a vessel that this edit names for the first time gets a line of its own.
		var named []string
		if err := feed.Guard(ctx, q, "incident.updated", func() (err error) {
			named, err = newMentions(ctx, q, inc.Narrative, narrative)
			return err
		}); err != nil {
			return err
		}
		if sameRun && len(named) == 0 {
			return recordAudit(ctx, q, tid, act, "incident.update", pgtype.UUID{}, detail)
		}
		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.update", pgtype.UUID{},
			detail,
			"incident.updated",
			nil,
			nil,
			act.name+" updated incident "+inc.IncidentNumber,
			"/console/incidents/"+incidentID.String(),
			detail,
			named...,
		)
	})
	if err != nil {
		return IncidentDetail{}, err
	}
	return s.GetIncident(ctx, tid, actor, incidentID)
}

// LinkEntries links existing log entries to an incident without altering the original entries.
func (s *Service) LinkEntries(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID, logEntryIDs []uuid.UUID) (IncidentDetail, error) {
	if !isAdminForTenant(actor, tid) {
		return IncidentDetail{}, ErrForbidden
	}
	if incidentID == uuid.Nil {
		return IncidentDetail{}, invalidField("id", "Choose a valid incident.")
	}
	entryIDs := dedupeUUIDs(logEntryIDs)
	if len(entryIDs) == 0 {
		return IncidentDetail{}, invalidField("logEntryIds", "Select at least one log entry.")
	}

	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if err := lockIncidentPeople(ctx, q, actor, nil, nil); err != nil {
			return err
		}
		inc, err := q.GetIncidentForUpdate(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		entryIDs, hydrated, err := s.lockCurrentEntriesTx(ctx, q, entryIDs)
		if err != nil {
			return err
		}

		for _, eid := range entryIDs {
			if err := q.InsertIncidentEntry(ctx, gen.InsertIncidentEntryParams{
				TenantID:          tid,
				IncidentID:        incidentID,
				LogEntryID:        eid,
				AddedByUserID:     act.userID,
				AddedByIdentityID: act.identityID,
			}); err != nil {
				return err
			}
		}

		// Auto-select attachments from newly linked entries unless already selected.
		nextSelected := slices.Clone(inc.SelectedAttachmentIds)
		var tags []feed.SubjectTag
		seenTag := make(map[feed.SubjectTag]struct{})
		for _, e := range hydrated {
			for _, a := range e.Attachments {
				nextSelected = append(nextSelected, a.ID)
			}
			for _, sub := range e.Subjects {
				t := feed.SubjectTag{Kind: feed.SubjectKind(sub.Kind), ID: sub.ID}
				if _, ok := seenTag[t]; !ok {
					seenTag[t] = struct{}{}
					tags = append(tags, t)
				}
			}
		}
		nextSelected = dedupeUUIDs(nextSelected)
		if nextSelected == nil {
			nextSelected = []uuid.UUID{}
		}
		if _, err := q.UpdateIncident(ctx, gen.UpdateIncidentParams{
			Title: inc.Title, IncidentType: inc.IncidentType, Status: inc.Status,
			OccurredAt: inc.OccurredAt, LocationText: inc.LocationText, WeatherText: inc.WeatherText,
			ResponsibleUserID: inc.ResponsibleUserID, ResponsibleIdentityID: inc.ResponsibleIdentityID, ResponsibleName: inc.ResponsibleName,
			InvolvedPeople: inc.InvolvedPeople, SelectedAttachmentIds: nextSelected,
			Narrative: inc.Narrative,
			ID:        incidentID,
		}); err != nil {
			return err
		}

		if err := feed.TouchLogEntries(ctx, q, entryIDs); err != nil {
			return err
		}
		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.entry.link", pgtype.UUID{},
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"entryCount":     len(entryIDs),
			},
			"incident.entry_linked",
			nil,
			tags,
			fmt.Sprintf("%s linked %d log entries to incident %s", act.name, len(entryIDs), inc.IncidentNumber),
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
			},
		)
	})
	if err != nil {
		return IncidentDetail{}, err
	}
	return s.GetIncident(ctx, tid, actor, incidentID)
}

// UnlinkEntry removes an entry link from an incident while keeping the original log entry intact.
func (s *Service) UnlinkEntry(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID, entryID uuid.UUID) (IncidentDetail, error) {
	if !isAdminForTenant(actor, tid) {
		return IncidentDetail{}, ErrForbidden
	}
	if incidentID == uuid.Nil || entryID == uuid.Nil {
		return IncidentDetail{}, invalidField("id", "Choose a valid incident and log entry.")
	}

	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if err := lockIncidentPeople(ctx, q, actor, nil, nil); err != nil {
			return err
		}
		inc, err := q.GetIncidentForUpdate(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.DeleteIncidentEntry(ctx, gen.DeleteIncidentEntryParams{
			IncidentID: incidentID,
			LogEntryID: entryID,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}

		// Prune any attachments that were only on the unlinked entry from selectedAttachmentIds.
		avail, err := s.availableIncidentAttachmentsTx(ctx, q, incidentID)
		if err != nil {
			return err
		}
		nextSelected := make([]uuid.UUID, 0, len(inc.SelectedAttachmentIds))
		for _, id := range inc.SelectedAttachmentIds {
			if _, ok := avail[id]; ok {
				nextSelected = append(nextSelected, id)
			}
		}
		if _, err := q.UpdateIncident(ctx, gen.UpdateIncidentParams{
			Title: inc.Title, IncidentType: inc.IncidentType, Status: inc.Status,
			OccurredAt: inc.OccurredAt, LocationText: inc.LocationText, WeatherText: inc.WeatherText,
			ResponsibleUserID: inc.ResponsibleUserID, ResponsibleIdentityID: inc.ResponsibleIdentityID, ResponsibleName: inc.ResponsibleName,
			InvolvedPeople: inc.InvolvedPeople, SelectedAttachmentIds: nextSelected,
			Narrative: inc.Narrative,
			ID:        incidentID,
		}); err != nil {
			return err
		}

		if err := feed.TouchLogEntries(ctx, q, []uuid.UUID{entryID}); err != nil {
			return err
		}
		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.entry.unlink", pgtype.UUID{},
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"entryId":        entryID.String(),
			},
			"incident.entry_unlinked",
			nil,
			nil,
			act.name+" removed a log entry from incident "+inc.IncidentNumber,
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"entryId":        entryID.String(),
			},
		)
	})
	if err != nil {
		return IncidentDetail{}, err
	}
	return s.GetIncident(ctx, tid, actor, incidentID)
}

// AttachIncidentEvidence attaches a photo or document directly to an incident.
func (s *Service) AttachIncidentEvidence(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID, ev EvidenceMetadata) (attachments.Attachment, error) {
	if !isAdminForTenant(actor, tid) {
		return attachments.Attachment{}, ErrForbidden
	}
	if incidentID == uuid.Nil {
		return attachments.Attachment{}, invalidField("id", "Choose a valid incident.")
	}
	if err := validateEvidenceFields(ev); err != nil {
		return attachments.Attachment{}, err
	}
	if s.attachments == nil {
		return attachments.Attachment{}, attachments.ErrNoStorage
	}

	var exists bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, err := q.GetIncident(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		exists = true
		return nil
	})
	if err != nil {
		return attachments.Attachment{}, err
	}
	if !exists {
		return attachments.Attachment{}, ErrNotFound
	}

	actIdent := actor.RealIdentityID()
	staged, cleanup, err := s.attachments.StageFile(ctx, tid, attachments.UploadFileInput{
		EntityType:            attachments.EntityIncident,
		EntityID:              incidentID,
		Caption:               ev.Caption,
		OriginalFilename:      ev.OriginalFilename,
		UploaderIdentityID:    actIdent,
		CollectedByIdentityID: &actIdent,
		CollectedByName:       feed.Or(actor.DisplayName, actor.RealEmail()),
		CollectedAt:           ev.CollectedAt,
		CollectedLocation:     ev.CollectedLocation,
		EvidenceTag:           ev.EvidenceTag,
		Source:                ev.Source,
	})
	if err != nil {
		return attachments.Attachment{}, err
	}

	var out attachments.Attachment
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if err := lockIncidentPeople(ctx, q, actor, nil, nil); err != nil {
			return err
		}
		inc, err := q.GetIncidentForUpdate(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		staged.Params.CollectedByUserID = act.userID
		staged.Params.CollectedByIdentityID = act.identityID
		staged.Params.CollectedByName = act.name
		if !staged.Params.CollectedAt.Valid {
			staged.Params.CollectedAt = pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
		}
		if strings.TrimSpace(staged.Params.CollectedLocation) == "" {
			staged.Params.CollectedLocation = inc.LocationText
		}
		out, err = s.attachments.CreateEvidenceTx(ctx, q, staged)
		if err != nil {
			return err
		}

		nextSelected := dedupeUUIDs(append(slices.Clone(inc.SelectedAttachmentIds), out.ID))
		if _, err := q.UpdateIncident(ctx, gen.UpdateIncidentParams{
			Title: inc.Title, IncidentType: inc.IncidentType, Status: inc.Status,
			OccurredAt: inc.OccurredAt, LocationText: inc.LocationText, WeatherText: inc.WeatherText,
			ResponsibleUserID: inc.ResponsibleUserID, ResponsibleIdentityID: inc.ResponsibleIdentityID, ResponsibleName: inc.ResponsibleName,
			InvolvedPeople: inc.InvolvedPeople, SelectedAttachmentIds: nextSelected,
			Narrative: inc.Narrative,
			ID:        incidentID,
		}); err != nil {
			return err
		}

		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.evidence.add", pgtype.UUID{},
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"attachmentId":   out.ID.String(),
				"kind":           out.Kind,
			},
			"incident.evidence_added",
			nil,
			nil,
			act.name+" added "+out.Kind+" evidence to incident "+inc.IncidentNumber,
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"attachmentId":   out.ID.String(),
			},
		)
	})
	if err != nil {
		cleanup()
		return attachments.Attachment{}, err
	}
	return out, nil
}

// OpenIncidentEvidence streams an attachment visible in the incident workspace.
func (s *Service) OpenIncidentEvidence(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID, attachmentID uuid.UUID, thumb bool) (*attachments.Content, string, string, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, "", "", ErrForbidden
	}
	if incidentID == uuid.Nil || attachmentID == uuid.Nil || s.attachments == nil {
		return nil, "", "", ErrNotFound
	}
	var allowed bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, err := q.GetIncident(ctx, incidentID); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		avail, err := s.availableIncidentAttachmentsTx(ctx, q, incidentID)
		if err != nil {
			return err
		}
		_, allowed = avail[attachmentID]
		return nil
	})
	if err != nil {
		return nil, "", "", err
	}
	if !allowed {
		return nil, "", "", ErrNotFound
	}
	b, ct, name, err := s.attachments.GetFile(ctx, tid, attachmentID, thumb)
	if errors.Is(err, attachments.ErrNotFound) {
		return nil, "", "", ErrNotFound
	}
	return b, ct, name, err
}

// RecordCustodyTransfer records a chain-of-custody handoff on an incident.
func (s *Service) RecordCustodyTransfer(ctx context.Context, tid uuid.UUID, actor *auth.Identity, incidentID uuid.UUID, in CreateCustodyTransferInput) (CustodyTransfer, error) {
	if !isAdminForTenant(actor, tid) {
		return CustodyTransfer{}, ErrForbidden
	}
	if incidentID == uuid.Nil {
		return CustodyTransfer{}, invalidField("id", "Choose a valid incident.")
	}
	itemLabel := strings.TrimSpace(in.ItemLabel)
	fromCust := strings.TrimSpace(in.FromCustodian)
	toCust := strings.TrimSpace(in.ToCustodian)
	tag := strings.TrimSpace(in.EvidenceTag)
	loc := strings.TrimSpace(in.LocationText)
	notes := strings.TrimSpace(in.Notes)

	if itemLabel == "" {
		return CustodyTransfer{}, invalidField("itemLabel", "Enter the item description.")
	}
	if fromCust == "" {
		return CustodyTransfer{}, invalidField("fromCustodian", "Enter who transferred the item.")
	}
	if toCust == "" {
		return CustodyTransfer{}, invalidField("toCustodian", "Enter who received the item.")
	}
	for _, c := range []struct {
		v, field, msg string
		max           int
	}{
		{itemLabel, "itemLabel", "Keep item labels under 200 characters.", 200},
		{tag, "evidenceTag", "Keep evidence tags under 80 characters.", 80},
		{fromCust, "fromCustodian", "Keep custodian names under 160 characters.", 160},
		{toCust, "toCustodian", "Keep custodian names under 160 characters.", 160},
		{loc, "locationText", "Keep locations under 200 characters.", 200},
		{notes, "notes", "Keep notes under 2,000 characters.", 2000},
	} {
		if err := checkLen(c.v, c.field, c.msg, c.max); err != nil {
			return CustodyTransfer{}, err
		}
	}

	var out CustodyTransfer
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		inc, err := q.GetIncident(ctx, incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if in.AttachmentID != nil && *in.AttachmentID != uuid.Nil {
			avail, err := s.availableIncidentAttachmentsTx(ctx, q, incidentID)
			if err != nil {
				return err
			}
			if _, ok := avail[*in.AttachmentID]; !ok {
				return invalidField("attachmentId", "Choose an attachment linked to this incident.")
			}
		}

		at := time.Now().UTC()
		if in.TransferredAt != nil && !in.TransferredAt.IsZero() {
			at = in.TransferredAt.UTC()
		}
		row, err := q.CreateEvidenceCustodyTransfer(ctx, gen.CreateEvidenceCustodyTransferParams{
			ID:                   uuid.New(),
			TenantID:             tid,
			IncidentID:           incidentID,
			AttachmentID:         uuidPtrToPG(in.AttachmentID),
			ItemLabel:            itemLabel,
			EvidenceTag:          tag,
			FromCustodian:        fromCust,
			ToCustodian:          toCust,
			TransferredAt:        pgtype.Timestamptz{Time: at, Valid: true},
			LocationText:         loc,
			Notes:                notes,
			RecordedByUserID:     act.userID,
			RecordedByIdentityID: act.identityID,
			RecordedByName:       act.name,
		})
		if err != nil {
			return err
		}
		out = genCustodyToModel(row)

		return recordAuditAndFeed(
			ctx, q, tid, act,
			"incident.custody.record", pgtype.UUID{},
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"custodyId":      out.ID.String(),
				"itemLabel":      itemLabel,
			},
			"incident.custody_recorded",
			&at,
			nil,
			act.name+" recorded custody transfer for "+itemLabel+" on incident "+inc.IncidentNumber,
			"/console/incidents/"+incidentID.String(),
			map[string]any{
				"incidentId":     incidentID.String(),
				"incidentNumber": inc.IncidentNumber,
				"custodyId":      out.ID.String(),
			},
			notes,
		)
	})
	return out, err
}

func genCustodyToModel(r gen.EvidenceCustodyTransfer) CustodyTransfer {
	return CustodyTransfer{
		ID:                   r.ID,
		IncidentID:           r.IncidentID,
		AttachmentID:         pgUUIDToPtr(r.AttachmentID),
		ItemLabel:            r.ItemLabel,
		EvidenceTag:          r.EvidenceTag,
		FromCustodian:        r.FromCustodian,
		ToCustodian:          r.ToCustodian,
		TransferredAt:        r.TransferredAt.Time.UTC(),
		LocationText:         r.LocationText,
		Notes:                r.Notes,
		RecordedByUserID:     pgUUIDToPtr(r.RecordedByUserID),
		RecordedByIdentityID: pgUUIDToPtr(r.RecordedByIdentityID),
		RecordedByName:       r.RecordedByName,
		CreatedAt:            r.CreatedAt.Time.UTC(),
	}
}

// newMentions gives, as "@" texts, the people and vessels that the text after an edit names and
// the text before it does not.
func newMentions(ctx context.Context, q *gen.Queries, before, after string) ([]string, error) {
	if before == after {
		return nil, nil
	}
	was, err := recordname.InTexts(ctx, q, before)
	if err != nil {
		return nil, err
	}
	is, err := recordname.InTexts(ctx, q, after)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range is {
		if !slices.ContainsFunc(was, func(w recordname.Mention) bool { return w.ID == m.ID }) {
			out = append(out, "@"+m.Name)
		}
	}
	return out, nil
}
