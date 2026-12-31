package incidents

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

func normalizeEntryType(raw string) (string, error) {
	et := strings.TrimSpace(strings.ToLower(raw))
	if et == "" {
		return EntryTypeObservation, nil
	}
	if !isValidEntryType(et) {
		return "", invalidField("entryType", "Choose patrol, assist, enforcement, maintenance or customer, or leave the type empty.")
	}
	return et, nil
}

func lockEntryPeople(ctx context.Context, q *gen.Queries, actor *auth.Identity, entryID uuid.UUID, subjects []SubjectInput) error {
	var people []uuid.UUID
	for _, subject := range subjects {
		if strings.EqualFold(strings.TrimSpace(subject.Kind), "person") {
			people = append(people, subject.ID)
		}
	}
	if entryID == uuid.Nil && len(people) == 0 {
		return nil
	}
	return q.LockLogEntryPeople(ctx, gen.LockLogEntryPeopleParams{
		AuthorID: actor.RealIdentityID(), EntryID: entryID, PersonIds: people,
	})
}

func entryActivity(e LogEntry, tags []feed.SubjectTag) feed.LogEntryUpdate {
	return feed.LogEntryUpdate{
		ID: e.ID, OccurredAt: e.OccurredAt, EntryType: e.EntryType, Note: e.Note,
		EvidenceCount: len(e.Attachments), Subjects: tags,
	}
}

// updateEntryRow brings the feed row of an entry to the entry's current form. An edit or a
// correction never adds a second row.
func updateEntryRow(ctx context.Context, q *gen.Queries, tid uuid.UUID, e LogEntry) error {
	return feed.UpdateLogEntry(ctx, q, tid, entryActivity(e, subjectsToFeedTags(e.Subjects)))
}

func validateEvidenceFields(ev EvidenceMetadata) error {
	if err := checkLen(strings.TrimSpace(ev.Caption), "caption", "Keep captions under 300 characters.", 300); err != nil {
		return err
	}
	if err := checkLen(strings.TrimSpace(ev.CollectedLocation), "collectedLocation", "Keep collection locations under 200 characters.", 200); err != nil {
		return err
	}
	if err := checkLen(strings.TrimSpace(ev.EvidenceTag), "evidenceTag", "Keep evidence tags under 80 characters.", 80); err != nil {
		return err
	}
	return nil
}

// CreateEntry creates a standalone staff harbor log entry without opening an incident.
func (s *Service) CreateEntry(ctx context.Context, tid uuid.UUID, actor *auth.Identity, in CreateEntryInput) (LogEntry, error) {
	return s.createEntryInternal(ctx, tid, actor, in, nil)
}

// CreateEntryWithEvidence creates a log entry and attaches one or more photos or documents atomically.
func (s *Service) CreateEntryWithEvidence(ctx context.Context, tid uuid.UUID, actor *auth.Identity, in CreateEntryInput, files []EvidenceMetadata) (LogEntry, error) {
	if len(files) == 0 {
		return LogEntry{}, invalidField("file", "Choose at least one photo or document.")
	}
	return s.createEntryInternal(ctx, tid, actor, in, files)
}

func (s *Service) createEntryInternal(ctx context.Context, tid uuid.UUID, actor *auth.Identity, in CreateEntryInput, files []EvidenceMetadata) (LogEntry, error) {
	if !isAdminForTenant(actor, tid) {
		return LogEntry{}, ErrForbidden
	}
	entryType, err := normalizeEntryType(in.EntryType)
	if err != nil {
		return LogEntry{}, err
	}
	note := strings.TrimSpace(in.Note)
	if len(files) == 0 && note == "" {
		return LogEntry{}, invalidField("note", "Enter a note or attach a photo or document.")
	}
	if err := checkLen(note, "note", "Keep notes under 10,000 characters.", 10000); err != nil {
		return LogEntry{}, err
	}
	locationText := strings.TrimSpace(in.LocationText)
	if err := checkLen(locationText, "locationText", "Keep locations under 200 characters.", 200); err != nil {
		return LogEntry{}, err
	}
	if err := validateCoords(in.LocationLat, in.LocationLng); err != nil {
		return LogEntry{}, err
	}
	for _, f := range files {
		if err := validateEvidenceFields(f); err != nil {
			return LogEntry{}, err
		}
	}

	entryID := uuid.New()
	var staged []attachments.StagedFile
	var cleanups []func()
	cleanupAll := func() {
		for _, fn := range cleanups {
			fn()
		}
	}

	// Stage evidence objects outside the transaction; clean up if anything fails.
	if len(files) > 0 {
		if s.attachments == nil {
			return LogEntry{}, attachments.ErrNoStorage
		}
		var actIdent uuid.UUID
		if actor != nil {
			actIdent = actor.RealIdentityID()
		}
		for _, f := range files {
			colAt := f.CollectedAt
			if colAt == nil && in.OccurredAt != nil {
				colAt = in.OccurredAt
			}
			colLoc := strings.TrimSpace(f.CollectedLocation)
			if colLoc == "" {
				colLoc = locationText
			}
			sf, cleanup, err := s.attachments.StageFile(ctx, tid, attachments.UploadFileInput{
				EntityType:            attachments.EntityLogEntry,
				EntityID:              entryID,
				Caption:               f.Caption,
				OriginalFilename:      f.OriginalFilename,
				UploaderIdentityID:    actIdent,
				CollectedByIdentityID: &actIdent,
				CollectedByName:       feed.Or(actor.DisplayName, actor.RealEmail()),
				CollectedAt:           colAt,
				CollectedLocation:     colLoc,
				EvidenceTag:           f.EvidenceTag,
				Source:                f.Source,
			})
			if err != nil {
				cleanupAll()
				return LogEntry{}, err
			}
			staged = append(staged, sf)
			cleanups = append(cleanups, cleanup)
		}
	}

	var out LogEntry
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := lockEntryPeople(ctx, q, actor, uuid.Nil, in.Subjects); err != nil {
			return err
		}
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		subjects, err := dedupeAndValidateSubjects(ctx, q, tid, in.Subjects)
		if err != nil {
			return err
		}
		row, err := q.CreateLogEntry(ctx, gen.CreateLogEntryParams{
			ID:               entryID,
			TenantID:         tid,
			EntryType:        entryType,
			OccurredAt:       timePtrToPG(in.OccurredAt),
			Note:             note,
			LocationText:     locationText,
			LocationLng:      in.LocationLng,
			LocationLat:      in.LocationLat,
			AuthorUserID:     act.userID,
			AuthorIdentityID: act.identityID,
			AuthorName:       act.name,
		})
		if err != nil {
			return err
		}
		for _, sub := range subjects {
			if err := q.InsertLogEntrySubject(ctx, gen.InsertLogEntrySubjectParams{
				TenantID:    tid,
				LogEntryID:  entryID,
				SubjectKind: sub.Kind,
				SubjectID:   sub.ID,
				RoleLabel:   sub.RoleLabel,
			}); err != nil {
				return err
			}
		}
		for _, sf := range staged {
			sf.Params.CollectedByUserID = act.userID
			sf.Params.CollectedByIdentityID = act.identityID
			sf.Params.CollectedByName = act.name
			if !sf.Params.CollectedAt.Valid {
				sf.Params.CollectedAt = row.OccurredAt
			}
			if _, err := s.attachments.CreateEvidenceTx(ctx, q, sf); err != nil {
				return err
			}
		}

		entries, err := s.hydrateEntriesTx(ctx, q, []rawLogEntry{createRowToRaw(row)})
		if err != nil {
			return err
		}
		out = entries[0]

		activity := entryActivity(out, subjectInputsToFeedTags(subjects))
		if err := recordAudit(ctx, q, tid, act, "log_entry.create", pgtype.UUID{}, map[string]any{
			"entryId":       entryID.String(),
			"entryType":     entryType,
			"evidenceCount": len(staged),
			"subjectCount":  len(subjects),
		}); err != nil {
			return err
		}
		return feed.Record(ctx, q, tid, feed.Event{
			Kind:            "log_entry.created",
			ActorKind:       feed.ActorStaff,
			ActorUserID:     pgUUIDToPtr(act.userID),
			ActorIdentityID: pgUUIDToPtr(act.identityID),
			ActorName:       act.name,
			LogEntryID:      &entryID,
			Subjects:        activity.Subjects,
			Summary:         act.name + " " + activity.SummaryTail(),
			Link:            "/console/activity",
			Detail:          activity.Detail(),
			OccurredAt:      &activity.OccurredAt,
		})
	})
	if err != nil {
		cleanupAll()
		return LogEntry{}, err
	}
	return out, nil
}

// ListEntries returns staff log entries for the current municipality.
func (s *Service) ListEntries(ctx context.Context, tid uuid.UUID, actor *auth.Identity, f ListEntriesFilter) ([]LogEntry, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	var entryType *string
	if strings.TrimSpace(f.EntryType) != "" {
		et, err := normalizeEntryType(f.EntryType)
		if err != nil {
			return nil, err
		}
		entryType = &et
	}
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		return nil, invalidField("from", "Choose a start time on or before the end time.")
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
		return nil, invalidField("limit", "Ask for at most 200 log entries.")
	}

	var out []LogEntry
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListLogEntries(ctx, gen.ListLogEntriesParams{
			EntryType:         entryType,
			Person:            uuidPtrToPG(f.Person),
			Vessel:            uuidPtrToPG(f.Vessel),
			Mooring:           uuidPtrToPG(f.Mooring),
			Permit:            uuidPtrToPG(f.Permit),
			IncidentID:        uuidPtrToPG(f.IncidentID),
			FromAt:            timePtrToPG(f.From),
			ToAt:              timePtrToPG(f.To),
			Q:                 qPtr,
			IncludeSuperseded: f.IncludeSuperseded,
			RowLimit:          int32(limit),
		})
		if err != nil {
			return err
		}
		raws := make([]rawLogEntry, 0, len(rows))
		for _, r := range rows {
			raws = append(raws, listRowToRaw(r))
		}
		out, err = s.hydrateEntriesTx(ctx, q, raws)
		return err
	})
	return out, err
}

// EntriesByIDs returns these entries with their subjects, files and incidents, by id. The number
// of queries does not depend on the number of entries.
func (s *Service) EntriesByIDs(ctx context.Context, tid uuid.UUID, actor *auth.Identity, ids []uuid.UUID) (map[uuid.UUID]LogEntry, error) {
	out := make(map[uuid.UUID]LogEntry, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if !isAdminForTenant(actor, tid) {
		return nil, ErrForbidden
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListLogEntriesByIDs(ctx, ids)
		if err != nil {
			return err
		}
		raws := make([]rawLogEntry, 0, len(rows))
		for _, r := range rows {
			raws = append(raws, byIDsRowToRaw(r))
		}
		entries, err := s.hydrateEntriesTx(ctx, q, raws)
		for _, e := range entries {
			out[e.ID] = e
		}
		return err
	})
	return out, err
}

// GetEntry returns one staff log entry with its subjects, attachments, and linked incidents.
func (s *Service) GetEntry(ctx context.Context, tid uuid.UUID, actor *auth.Identity, entryID uuid.UUID) (LogEntry, error) {
	if !isAdminForTenant(actor, tid) {
		return LogEntry{}, ErrForbidden
	}
	if entryID == uuid.Nil {
		return LogEntry{}, invalidField("id", "Choose a valid log entry.")
	}
	var out LogEntry
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, err := q.GetLogEntry(ctx, entryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		items, err := s.hydrateEntriesTx(ctx, q, []rawLogEntry{getRowToRaw(row)})
		if err != nil {
			return err
		}
		out = items[0]
		return nil
	})
	return out, err
}

// UpdateEntry adjusts event time, location, and/or linked subjects while preserving the original note.
func (s *Service) UpdateEntry(ctx context.Context, tid uuid.UUID, actor *auth.Identity, entryID uuid.UUID, in UpdateEntryInput) (LogEntry, error) {
	if !isAdminForTenant(actor, tid) {
		return LogEntry{}, ErrForbidden
	}
	if entryID == uuid.Nil {
		return LogEntry{}, invalidField("id", "Choose a valid log entry.")
	}
	var locPtr *string
	if in.LocationText != nil {
		trimmed := strings.TrimSpace(*in.LocationText)
		if err := checkLen(trimmed, "locationText", "Keep locations under 200 characters.", 200); err != nil {
			return LogEntry{}, err
		}
		locPtr = &trimmed
	}
	if !in.ClearLocationCoords {
		if err := validateCoords(in.LocationLat, in.LocationLng); err != nil {
			return LogEntry{}, err
		}
	}

	var out LogEntry
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var links []SubjectInput
		if in.Subjects != nil {
			links = *in.Subjects
		}
		if err := lockEntryPeople(ctx, q, actor, entryID, links); err != nil {
			return err
		}
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		if _, err := lockCurrentEntry(ctx, q, entryID); err != nil {
			return err
		}

		updated, err := q.UpdateLogEntryMeta(ctx, gen.UpdateLogEntryMetaParams{
			OccurredAt:        timePtrToPG(in.OccurredAt),
			LocationText:      locPtr,
			ClearLocationGeom: in.ClearLocationCoords,
			LocationLng:       in.LocationLng,
			LocationLat:       in.LocationLat,
			ID:                entryID,
		})
		if err != nil {
			return err
		}

		if in.Subjects != nil {
			subjects, err := dedupeAndValidateSubjects(ctx, q, tid, links)
			if err != nil {
				return err
			}
			if err := q.DeleteLogEntrySubjects(ctx, entryID); err != nil {
				return err
			}
			for _, sub := range subjects {
				if err := q.InsertLogEntrySubject(ctx, gen.InsertLogEntrySubjectParams{
					TenantID:    tid,
					LogEntryID:  entryID,
					SubjectKind: sub.Kind,
					SubjectID:   sub.ID,
					RoleLabel:   sub.RoleLabel,
				}); err != nil {
					return err
				}
			}
		}

		items, err := s.hydrateEntriesTx(ctx, q, []rawLogEntry{updateRowToRaw(updated)})
		if err != nil {
			return err
		}
		out = items[0]

		if err := recordAudit(ctx, q, tid, act, "log_entry.update", pgtype.UUID{}, map[string]any{
			"entryId":      entryID.String(),
			"subjectCount": len(out.Subjects),
		}); err != nil {
			return err
		}
		return updateEntryRow(ctx, q, tid, out)
	})
	return out, err
}

// CorrectEntry records a new entry referencing targetEntryID and marks the original superseded.
// The new entry takes over the incident links and the files of the original. Each file keeps its
// id, so selected files, custody records and filed versions still point to it. A filed version is
// a snapshot, so a correction never changes it.
func (s *Service) CorrectEntry(ctx context.Context, tid uuid.UUID, actor *auth.Identity, targetEntryID uuid.UUID, in CreateEntryInput) (LogEntry, error) {
	if !isAdminForTenant(actor, tid) {
		return LogEntry{}, ErrForbidden
	}
	if targetEntryID == uuid.Nil {
		return LogEntry{}, invalidField("id", "Choose a valid log entry.")
	}
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return LogEntry{}, invalidField("note", "Enter the corrected note.")
	}
	if err := checkLen(note, "note", "Keep notes under 10,000 characters.", 10000); err != nil {
		return LogEntry{}, err
	}
	locationText := strings.TrimSpace(in.LocationText)
	if err := checkLen(locationText, "locationText", "Keep locations under 200 characters.", 200); err != nil {
		return LogEntry{}, err
	}
	if err := validateCoords(in.LocationLat, in.LocationLng); err != nil {
		return LogEntry{}, err
	}

	var out LogEntry
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := lockEntryPeople(ctx, q, actor, targetEntryID, in.Subjects); err != nil {
			return err
		}
		act, err := resolveActor(ctx, q, actor, tid)
		if err != nil {
			return err
		}
		orig, err := lockCurrentEntry(ctx, q, targetEntryID)
		if err != nil {
			return err
		}

		entryType := orig.EntryType
		if strings.TrimSpace(in.EntryType) != "" {
			entryType, err = normalizeEntryType(in.EntryType)
			if err != nil {
				return err
			}
		}

		occPG := orig.OccurredAt
		if in.OccurredAt != nil && !in.OccurredAt.IsZero() {
			occPG = pgtype.Timestamptz{Time: in.OccurredAt.UTC(), Valid: true}
		}
		if locationText == "" {
			locationText = orig.LocationText
		}
		lat, lng := in.LocationLat, in.LocationLng
		if lat == nil {
			lat, lng = parseGeoJSONPoint(orig.LocationGeomJson)
		}

		var subjects []SubjectInput
		if in.Subjects != nil {
			subjects, err = dedupeAndValidateSubjects(ctx, q, tid, in.Subjects)
			if err != nil {
				return err
			}
		} else {
			existingSubs, err := q.ListLogEntrySubjectsByEntryIDs(ctx, []uuid.UUID{targetEntryID})
			if err != nil {
				return err
			}
			for _, es := range existingSubs {
				subjects = append(subjects, SubjectInput{
					Kind:      es.SubjectKind,
					ID:        es.SubjectID,
					RoleLabel: es.RoleLabel,
				})
			}
		}

		newID := uuid.New()
		row, err := q.CreateLogEntry(ctx, gen.CreateLogEntryParams{
			ID:               newID,
			TenantID:         tid,
			EntryType:        entryType,
			OccurredAt:       occPG,
			Note:             note,
			LocationText:     locationText,
			LocationLng:      lng,
			LocationLat:      lat,
			AuthorUserID:     act.userID,
			AuthorIdentityID: act.identityID,
			AuthorName:       act.name,
			CorrectsEntryID:  pgtype.UUID{Bytes: targetEntryID, Valid: true},
		})
		if err != nil {
			return err
		}
		if err := q.MarkLogEntrySuperseded(ctx, gen.MarkLogEntrySupersededParams{
			SupersededByID: pgtype.UUID{Bytes: newID, Valid: true},
			ID:             targetEntryID,
		}); err != nil {
			return err
		}
		if err := q.MoveIncidentEntryLinks(ctx, gen.MoveIncidentEntryLinksParams{
			ToEntryID: newID, FromEntryID: targetEntryID,
		}); err != nil {
			return err
		}
		if err := q.MoveAttachmentsToEntity(ctx, gen.MoveAttachmentsToEntityParams{
			EntityType: attachments.EntityLogEntry, ToEntityID: newID, FromEntityID: targetEntryID,
		}); err != nil {
			return err
		}
		for _, sub := range subjects {
			if err := q.InsertLogEntrySubject(ctx, gen.InsertLogEntrySubjectParams{
				TenantID:    tid,
				LogEntryID:  newID,
				SubjectKind: sub.Kind,
				SubjectID:   sub.ID,
				RoleLabel:   sub.RoleLabel,
			}); err != nil {
				return err
			}
		}

		items, err := s.hydrateEntriesTx(ctx, q, []rawLogEntry{createRowToRaw(row)})
		if err != nil {
			return err
		}
		out = items[0]

		if err := recordAudit(ctx, q, tid, act, "log_entry.correct", pgtype.UUID{}, map[string]any{
			"entryId":         newID.String(),
			"correctsEntryId": targetEntryID.String(),
		}); err != nil {
			return err
		}
		return updateEntryRow(ctx, q, tid, out)
	})
	return out, err
}

// AttachEntryEvidence uploads a photo or document and attaches it to an existing log entry.
func (s *Service) AttachEntryEvidence(ctx context.Context, tid uuid.UUID, actor *auth.Identity, entryID uuid.UUID, ev EvidenceMetadata) (attachments.Attachment, error) {
	if !isAdminForTenant(actor, tid) {
		return attachments.Attachment{}, ErrForbidden
	}
	if entryID == uuid.Nil {
		return attachments.Attachment{}, invalidField("id", "Choose a valid log entry.")
	}
	if err := validateEvidenceFields(ev); err != nil {
		return attachments.Attachment{}, err
	}
	if s.attachments == nil {
		return attachments.Attachment{}, attachments.ErrNoStorage
	}

	var exists bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, err := q.GetLogEntry(ctx, entryID)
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
		EntityType:            attachments.EntityLogEntry,
		EntityID:              entryID,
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
		entry, err := lockCurrentEntry(ctx, q, entryID)
		if err != nil {
			return err
		}
		staged.Params.CollectedByUserID = act.userID
		staged.Params.CollectedByIdentityID = act.identityID
		staged.Params.CollectedByName = act.name
		if !staged.Params.CollectedAt.Valid {
			staged.Params.CollectedAt = entry.OccurredAt
		}
		if strings.TrimSpace(staged.Params.CollectedLocation) == "" {
			staged.Params.CollectedLocation = entry.LocationText
		}
		out, err = s.attachments.CreateEvidenceTx(ctx, q, staged)
		if err != nil {
			return err
		}

		if err := recordAudit(ctx, q, tid, act, "log_entry.evidence.add", pgtype.UUID{}, map[string]any{
			"entryId":      entryID.String(),
			"attachmentId": out.ID.String(),
			"kind":         out.Kind,
			"filename":     out.OriginalFilename,
		}); err != nil {
			return err
		}
		return feed.TouchLogEntries(ctx, q, []uuid.UUID{entryID})
	})
	if err != nil {
		cleanup()
		return attachments.Attachment{}, err
	}
	return out, nil
}

// OpenEntryEvidence streams one attachment attached to a log entry inside tid.
func (s *Service) OpenEntryEvidence(ctx context.Context, tid uuid.UUID, actor *auth.Identity, entryID, attachmentID uuid.UUID, thumb bool) (*attachments.Content, string, string, error) {
	if !isAdminForTenant(actor, tid) {
		return nil, "", "", ErrForbidden
	}
	if entryID == uuid.Nil || attachmentID == uuid.Nil || s.attachments == nil {
		return nil, "", "", ErrNotFound
	}
	var belongs bool
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		row, err := q.GetEvidenceAttachment(ctx, attachmentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.EntityType != attachments.EntityLogEntry {
			return nil
		}
		// A correction moves the files to the new entry. An address with the original entry
		// still opens them.
		for id := entryID; ; {
			if row.EntityID == id {
				belongs = true
				return nil
			}
			entry, err := q.GetLogEntry(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if !entry.SupersededByID.Valid {
				return nil
			}
			id = entry.SupersededByID.Bytes
		}
	})
	if err != nil {
		return nil, "", "", err
	}
	if !belongs {
		return nil, "", "", ErrNotFound
	}
	b, ct, name, err := s.attachments.GetFile(ctx, tid, attachmentID, thumb)
	if errors.Is(err, attachments.ErrNotFound) {
		return nil, "", "", ErrNotFound
	}
	return b, ct, name, err
}

// lockCurrentEntry locks one entry and refuses an entry that a correction replaced.
func lockCurrentEntry(ctx context.Context, q *gen.Queries, entryID uuid.UUID) (gen.GetLogEntryForUpdateRow, error) {
	row, err := q.GetLogEntryForUpdate(ctx, entryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrNotFound
	}
	if err != nil {
		return row, err
	}
	if row.SupersededAt.Valid {
		return row, ErrEntrySuperseded
	}
	return row, nil
}

// lockCurrentEntryIDs locks the entries to link to an incident and returns their current
// versions. A page can still show an entry that a coworker corrected a moment ago. The lock
// makes a correction wait until the link is saved, so the correction then moves the link.
func lockCurrentEntryIDs(ctx context.Context, q *gen.Queries, ids []uuid.UUID) ([]uuid.UUID, error) {
	for {
		rows, err := q.LockLogEntriesByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		if len(rows) != len(ids) {
			return nil, invalidField("logEntryIds", "Choose valid log entries in this municipality.")
		}
		replaced := false
		next := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			if r.SupersededByID.Valid {
				replaced = true
				next = append(next, r.SupersededByID.Bytes)
			} else {
				next = append(next, r.ID)
			}
		}
		if !replaced {
			return ids, nil
		}
		ids = dedupeUUIDs(next)
	}
}

func createRowToRaw(r gen.CreateLogEntryRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func getRowToRaw(r gen.GetLogEntryRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func listRowToRaw(r gen.ListLogEntriesRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func updateRowToRaw(r gen.UpdateLogEntryMetaRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func incidentEntryRowToRaw(r gen.ListIncidentEntriesByIncidentIDRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func byIDsRowToRaw(r gen.ListLogEntriesByIDsRow) rawLogEntry {
	return rawLogEntry{
		ID: r.ID, TenantID: r.TenantID, EntryType: r.EntryType, OccurredAt: r.OccurredAt,
		RecordedAt: r.RecordedAt, Note: r.Note, LocationText: r.LocationText,
		LocationGeomJSON: r.LocationGeomJson, AuthorUserID: r.AuthorUserID,
		AuthorIdentityID: r.AuthorIdentityID, AuthorName: r.AuthorName,
		CorrectsEntryID: r.CorrectsEntryID, SupersededAt: r.SupersededAt,
		SupersededByID: r.SupersededByID, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
