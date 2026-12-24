package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
)

const (
	defaultListLimit = 100
	maxListLimit     = 200
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Service manages staff harbor log entries, incidents, filed reports, evidence custody, and
// cross-municipality report sharing.
type Service struct {
	store       *db.Store
	attachments *attachments.Service
}

func NewService(store *db.Store, att *attachments.Service) *Service {
	return &Service{store: store, attachments: att}
}

type actorInfo struct {
	userID     pgtype.UUID
	identityID pgtype.UUID
	email      string
	name       string
}

func isAdminForTenant(actor *auth.Identity, tid uuid.UUID) bool {
	if actor == nil || tid == uuid.Nil {
		return false
	}
	if actor.IsPlatformAdmin {
		return true
	}
	return actor.Role == auth.RoleAdmin && actor.TenantID == tid
}

func resolveActor(ctx context.Context, q *gen.Queries, actor *auth.Identity, tid uuid.UUID) (actorInfo, error) {
	if !isAdminForTenant(actor, tid) {
		return actorInfo{}, ErrForbidden
	}
	var out actorInfo
	out.email = actor.RealEmail()
	rid := actor.RealIdentityID()
	if rid != uuid.Nil {
		out.identityID = pgtype.UUID{Bytes: rid, Valid: true}
	}
	if actor.IsImpersonating() {
		if actor.Impersonator != nil {
			out.name = feed.Or(actor.Impersonator.DisplayName, feed.Or(actor.Impersonator.Email, "Superuser"))
		} else {
			out.name = "Superuser"
		}
		return out, nil
	}
	if actor.TenantID == tid && actor.MembershipID != uuid.Nil {
		out.userID = pgtype.UUID{Bytes: actor.MembershipID, Valid: true}
	} else if actor.IdentityID != uuid.Nil {
		uid, err := q.GetActiveTenantUserIDByIdentity(ctx, actor.IdentityID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return actorInfo{}, err
		}
		if err == nil && uid != uuid.Nil {
			out.userID = pgtype.UUID{Bytes: uid, Valid: true}
		}
	}
	if out.userID.Valid {
		uid := uuid.UUID(out.userID.Bytes)
		name, err := feed.Name(ctx, q, &uid, "")
		if err != nil {
			return actorInfo{}, err
		}
		out.name = name
	}
	if out.name == "" {
		out.name = feed.Or(actor.DisplayName, feed.Or(actor.Email, feed.Or(actor.RealEmail(), "Harbor staff")))
	}
	return out, nil
}

// recordAudit writes one admin audit row in the caller's transaction.
func recordAudit(
	ctx context.Context,
	q *gen.Queries,
	tid uuid.UUID,
	act actorInfo,
	auditAction string,
	targetUserID pgtype.UUID,
	auditDetail map[string]any,
) error {
	b, err := json.Marshal(auditDetail)
	if err != nil {
		return err
	}
	return q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     act.userID,
		ActorIdentityID: act.identityID,
		ActorEmail:      act.email,
		Action:          auditAction,
		TargetUserID:    targetUserID,
		Detail:          b,
	})
}

func recordAuditAndFeed(
	ctx context.Context,
	q *gen.Queries,
	tid uuid.UUID,
	act actorInfo,
	auditAction string,
	targetUserID pgtype.UUID,
	auditDetail map[string]any,
	feedKind string,
	occurredAt *time.Time,
	subjects []feed.SubjectTag,
	summary string,
	link string,
	feedDetail map[string]any,
	texts ...string, // staff texts whose "@" names put the row in the Logbook of that record
) error {
	if err := recordAudit(ctx, q, tid, act, auditAction, targetUserID, auditDetail); err != nil {
		return err
	}
	if feedDetail == nil {
		feedDetail = auditDetail
	}
	return feed.Record(ctx, q, tid, feed.Event{
		Kind:            feedKind,
		ActorKind:       feed.ActorStaff,
		ActorUserID:     pgUUIDToPtr(act.userID),
		ActorIdentityID: pgUUIDToPtr(act.identityID),
		ActorName:       act.name,
		Subjects:        subjects,
		Texts:           texts,
		Summary:         summary,
		Link:            link,
		Detail:          feedDetail,
		OccurredAt:      occurredAt,
	})
}

func pgUUIDToPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	v := uuid.UUID(u.Bytes)
	return &v
}

func uuidPtrToPG(id *uuid.UUID) pgtype.UUID {
	if id == nil || *id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func pgTimeToPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func timePtrToPG(t *time.Time) pgtype.Timestamptz {
	if t == nil || t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func validateCoords(lat, lng *float64) error {
	if (lat == nil) != (lng == nil) {
		return invalidField("locationLat", "Provide both latitude and longitude.")
	}
	if lat == nil {
		return nil
	}
	if math.IsNaN(*lat) || math.IsInf(*lat, 0) || *lat < -90 || *lat > 90 {
		return invalidField("locationLat", "Enter a latitude between -90 and 90.")
	}
	if math.IsNaN(*lng) || math.IsInf(*lng, 0) || *lng < -180 || *lng > 180 {
		return invalidField("locationLng", "Enter a longitude between -180 and 180.")
	}
	return nil
}

func parseGeoJSONPoint(raw string) (*float64, *float64) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var pt struct {
		Type        string    `json:"type"`
		Coordinates []float64 `json:"coordinates"`
	}
	if err := json.Unmarshal([]byte(raw), &pt); err != nil {
		return nil, nil
	}
	if pt.Type != "Point" || len(pt.Coordinates) < 2 {
		return nil, nil
	}
	lng, lat := pt.Coordinates[0], pt.Coordinates[1]
	return &lat, &lng
}

func checkLen(val, field, msg string, maxRunes int) error {
	if utf8.RuneCountInString(val) > maxRunes {
		return invalidField(field, msg)
	}
	return nil
}

func subjectAdminLink(kind string, id uuid.UUID) string {
	switch kind {
	case "person":
		return "/console/users/" + id.String()
	case "vessel":
		return "/console/vessels/" + id.String()
	case "mooring":
		return "/console/moorings/" + id.String()
	case "application":
		return "/console/applications/" + id.String()
	case "permit":
		return "/console/permits/" + id.String()
	case "invoice":
		return "/console/invoices/" + id.String()
	default:
		return ""
	}
}

func dedupeAndValidateSubjects(ctx context.Context, q *gen.Queries, tid uuid.UUID, raw []SubjectInput) ([]SubjectInput, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	type key struct {
		kind string
		id   uuid.UUID
	}
	seen := make(map[key]int, len(raw))
	out := make([]SubjectInput, 0, len(raw))
	for _, s := range raw {
		kind := strings.TrimSpace(strings.ToLower(s.Kind))
		if !isValidSubjectKind(kind) {
			return nil, invalidField("subjects", fmt.Sprintf("Unknown subject kind %q.", s.Kind))
		}
		if s.ID == uuid.Nil {
			return nil, invalidField("subjects", "Choose a valid linked record.")
		}
		roleLabel := strings.TrimSpace(s.RoleLabel)
		if err := checkLen(roleLabel, "subjects", "Keep role labels under 80 characters.", 80); err != nil {
			return nil, err
		}
		ok, err := q.FeedSubjectExists(ctx, gen.FeedSubjectExistsParams{
			SubjectKind: kind,
			TenantID:    tid,
			SubjectID:   s.ID,
		})
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, invalidField("subjects", "Choose a linked record that belongs to this municipality.")
		}
		k := key{kind: kind, id: s.ID}
		if idx, exists := seen[k]; exists {
			if roleLabel != "" {
				out[idx].RoleLabel = roleLabel
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, SubjectInput{Kind: kind, ID: s.ID, RoleLabel: roleLabel})
	}
	return out, nil
}

func subjectsToFeedTags(subjects []Subject) []feed.SubjectTag {
	if len(subjects) == 0 {
		return nil
	}
	out := make([]feed.SubjectTag, 0, len(subjects))
	for _, s := range subjects {
		out = append(out, feed.SubjectTag{
			Kind: feed.SubjectKind(s.Kind),
			ID:   s.ID,
		})
	}
	return out
}

func subjectInputsToFeedTags(subjects []SubjectInput) []feed.SubjectTag {
	if len(subjects) == 0 {
		return nil
	}
	out := make([]feed.SubjectTag, 0, len(subjects))
	for _, s := range subjects {
		out = append(out, feed.SubjectTag{
			Kind: feed.SubjectKind(s.Kind),
			ID:   s.ID,
		})
	}
	return out
}

type rawLogEntry struct {
	ID               uuid.UUID
	TenantID         uuid.UUID
	EntryType        string
	OccurredAt       pgtype.Timestamptz
	RecordedAt       pgtype.Timestamptz
	Note             string
	LocationText     string
	LocationGeomJSON string
	AuthorUserID     pgtype.UUID
	AuthorIdentityID pgtype.UUID
	AuthorName       string
	CorrectsEntryID  pgtype.UUID
	SupersededAt     pgtype.Timestamptz
	SupersededByID   pgtype.UUID
	CreatedAt        pgtype.Timestamptz
	UpdatedAt        pgtype.Timestamptz
}

// subjectNames gives the unique names of the people and the vessels that these entries name.
func subjectNames(ctx context.Context, q *gen.Queries, rows []gen.ListLogEntrySubjectsByEntryIDsRow) (map[uuid.UUID]recordname.Name, error) {
	var people, vessels []uuid.UUID
	for _, r := range rows {
		switch r.SubjectKind {
		case "person":
			people = append(people, r.SubjectID)
		case "vessel":
			vessels = append(vessels, r.SubjectID)
		}
	}
	out, err := recordname.Vessels(ctx, q, vessels)
	if err != nil {
		return nil, err
	}
	byPerson, err := recordname.People(ctx, q, people)
	if err != nil {
		return nil, err
	}
	for id, n := range byPerson {
		out[id] = n
	}
	return out, nil
}

func (s *Service) hydrateEntriesTx(ctx context.Context, q *gen.Queries, rows []rawLogEntry) ([]LogEntry, error) {
	out := make([]LogEntry, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}

	subRows, err := q.ListLogEntrySubjectsByEntryIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	names, err := subjectNames(ctx, q, subRows)
	if err != nil {
		return nil, err
	}
	subsByEntry := make(map[uuid.UUID][]Subject, len(ids))
	for _, sr := range subRows {
		label := sr.SubjectLabel
		if n := names[sr.SubjectID]; n.Label != "" {
			label = n.Label
		}
		subsByEntry[sr.LogEntryID] = append(subsByEntry[sr.LogEntryID], Subject{
			Kind:      sr.SubjectKind,
			ID:        sr.SubjectID,
			Name:      sr.SubjectLabel,
			Label:     label,
			RoleLabel: sr.RoleLabel,
			Link:      subjectAdminLink(sr.SubjectKind, sr.SubjectID),
		})
	}

	attRows, err := q.ListEvidenceAttachmentsForEntities(ctx, gen.ListEvidenceAttachmentsForEntitiesParams{
		EntityType: attachments.EntityLogEntry,
		EntityIds:  ids,
	})
	if err != nil {
		return nil, err
	}
	attsByEntry := make(map[uuid.UUID][]attachments.Attachment, len(ids))
	for _, ar := range attRows {
		attsByEntry[ar.EntityID] = append(attsByEntry[ar.EntityID], genAttachmentToModel(ar))
	}

	incRows, err := q.ListIncidentSummariesByEntryIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	incsByEntry := make(map[uuid.UUID][]LinkedIncidentSummary, len(ids))
	for _, ir := range incRows {
		incsByEntry[ir.LogEntryID] = append(incsByEntry[ir.LogEntryID], LinkedIncidentSummary{
			ID:             ir.IncidentID,
			IncidentNumber: ir.IncidentNumber,
			Title:          ir.Title,
			Status:         ir.Status,
		})
	}

	for _, r := range rows {
		lat, lng := parseGeoJSONPoint(r.LocationGeomJSON)
		subs := subsByEntry[r.ID]
		if subs == nil {
			subs = []Subject{}
		}
		atts := attsByEntry[r.ID]
		if atts == nil {
			atts = []attachments.Attachment{}
		}
		incs := incsByEntry[r.ID]
		if incs == nil {
			incs = []LinkedIncidentSummary{}
		}
		out = append(out, LogEntry{
			ID:               r.ID,
			TenantID:         r.TenantID,
			EntryType:        r.EntryType,
			OccurredAt:       r.OccurredAt.Time.UTC(),
			RecordedAt:       r.RecordedAt.Time.UTC(),
			Note:             r.Note,
			LocationText:     r.LocationText,
			LocationLat:      lat,
			LocationLng:      lng,
			AuthorUserID:     pgUUIDToPtr(r.AuthorUserID),
			AuthorIdentityID: pgUUIDToPtr(r.AuthorIdentityID),
			AuthorName:       r.AuthorName,
			CorrectsEntryID:  pgUUIDToPtr(r.CorrectsEntryID),
			SupersededAt:     pgTimeToPtr(r.SupersededAt),
			SupersededByID:   pgUUIDToPtr(r.SupersededByID),
			Subjects:         subs,
			Attachments:      atts,
			Incidents:        incs,
			CreatedAt:        r.CreatedAt.Time.UTC(),
			UpdatedAt:        r.UpdatedAt.Time.UTC(),
		})
	}
	return out, nil
}

func genAttachmentToModel(r gen.Attachment) attachments.Attachment {
	return attachments.Attachment{
		ID:                    r.ID,
		EntityType:            r.EntityType,
		EntityID:              r.EntityID,
		Scope:                 r.Scope,
		Caption:               r.Caption,
		OriginalFilename:      r.OriginalFilename,
		Kind:                  r.Kind,
		ContentType:           r.ContentType,
		SizeBytes:             r.SizeBytes,
		Width:                 int(r.Width),
		Height:                int(r.Height),
		CollectedByUserID:     pgUUIDToPtr(r.CollectedByUserID),
		CollectedByIdentityID: pgUUIDToPtr(r.CollectedByIdentityID),
		CollectedByName:       r.CollectedByName,
		CollectedAt:           pgTimeToPtr(r.CollectedAt),
		CollectedLocation:     r.CollectedLocation,
		EvidenceTag:           r.EvidenceTag,
		CreatedAt:             r.CreatedAt.Time.UTC(),
		RemovedAt:             pgTimeToPtr(r.RemovedAt),
	}
}
