package api

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ListActivity reads the municipality's activity feed: a page by id, or the live window
// (since). A bad filter is a 400 that names the parameter. The apex has no feed (404).
func (s *Server) ListActivity(ctx context.Context, req ListActivityRequestObject) (ListActivityResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ListActivity404Response{}, nil
	}
	p := req.Params
	f := feed.Filter{
		Since: p.Since, Before: p.Before, From: p.From, To: p.To,
		Person: p.Person, Vessel: p.Vessel, Mooring: p.Mooring, Permit: p.Permit,
		IncludeMinor: p.Minor == nil || *p.Minor, Limit: p.Limit,
	}
	if p.SinceKey != nil {
		f.SinceKey = *p.SinceKey
	}
	if p.Categories != nil {
		f.Categories = feed.SplitCategories(*p.Categories)
	}
	if p.Q != nil {
		f.Q = *p.Q
	}
	if p.Order != nil {
		f.Order = string(*p.Order)
	}
	page, err := s.feed.List(ctx, tid, f)
	if fe, ok := feed.AsError(err); ok {
		return ListActivity400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if err != nil {
		return nil, err
	}
	out := ListActivity200JSONResponse{
		Items:            make([]ActivityItem, 0, len(page.Items)),
		LatestRecordedAt: page.LatestRecordedAt,
		NextBefore:       page.NextBefore,
	}
	if page.NextSinceKey != "" {
		k := page.NextSinceKey
		out.NextSinceKey = &k
	}
	entries, err := s.activityEntries(ctx, tid, page.Items)
	if err != nil {
		return nil, err
	}
	for _, r := range page.Items {
		item := activityItemToAPI(r, page.Subjects[r.ID])
		if e, ok := entries[uuid.UUID(r.LogEntryID.Bytes)]; ok && r.LogEntryID.Valid {
			item.Entry = &e
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// activityEntries reads the staff log entries of one page together, not one for each row.
func (s *Server) activityEntries(ctx context.Context, tid uuid.UUID, rows []gen.ActivityFeed) (map[uuid.UUID]LogEntry, error) {
	var ids []uuid.UUID
	for _, r := range rows {
		if r.LogEntryID.Valid {
			ids = append(ids, r.LogEntryID.Bytes)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	t, _ := tenancy.FromContext(ctx)
	entries, err := s.incidents.EntriesByIDs(ctx, tid, authIdentity(ctx), ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]LogEntry, len(entries))
	for id, e := range entries {
		out[id] = logEntryToAPI(e, t.Slug)
	}
	return out, nil
}

// GetActivityCounts returns the number of feed rows per category, for the filter chips.
func (s *Server) GetActivityCounts(ctx context.Context, req GetActivityCountsRequestObject) (GetActivityCountsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetActivityCounts404Response{}, nil
	}
	p := req.Params
	f := feed.Filter{
		From: p.From, To: p.To, Person: p.Person, Vessel: p.Vessel,
		Mooring: p.Mooring, Permit: p.Permit,
		IncludeMinor: p.Minor == nil || *p.Minor,
	}
	if p.Q != nil {
		f.Q = *p.Q
	}
	counts, err := s.feed.Counts(ctx, tid, f)
	if fe, ok := feed.AsError(err); ok {
		return GetActivityCounts400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if err != nil {
		return nil, err
	}
	out := GetActivityCounts200JSONResponse{Counts: make(map[string]int, len(counts))}
	for c, n := range counts {
		out.Counts[c] = int(n)
	}
	return out, nil
}

// ListActivityVessels returns the vessel choices for one person's Logbook (#826).
func (s *Server) ListActivityVessels(ctx context.Context, req ListActivityVesselsRequestObject) (ListActivityVesselsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ListActivityVessels404Response{}, nil
	}
	rows, err := s.feed.VesselsForPerson(ctx, tid, req.Params.Person)
	if err != nil {
		return nil, err
	}
	out := make(ListActivityVessels200JSONResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, ActivityVessel{Id: r.ID, Name: r.Name, OwnerName: r.OwnerName})
	}
	return out, nil
}

func activityItemToAPI(r gen.ActivityFeed, tags []feed.SubjectTag) ActivityItem {
	detail := map[string]any{}
	if len(r.Detail) > 0 {
		_ = json.Unmarshal(r.Detail, &detail)
	}
	subjects := make([]ActivitySubject, 0, len(tags))
	for _, tag := range tags {
		id := tag.ID
		link := subjectAdminLink(tag.Kind, tag.ID)
		subjects = append(subjects, ActivitySubject{
			Kind: ActivitySubjectKind(tag.Kind),
			Id:   id,
			Link: &link,
		})
	}
	return ActivityItem{
		Id: r.ID, OccurredAt: r.OccurredAt.Time, RecordedAt: r.RecordedAt.Time,
		Kind: r.Kind, Category: ActivityItemCategory(r.Category), Prominence: ActivityItemProminence(r.Prominence),
		ActorKind: ActivityItemActorKind(r.ActorKind), ActorUserId: pgUUIDPtr(r.ActorUserID), ActorName: r.ActorName,
		SubjectUserId: pgUUIDPtr(r.SubjectUserID), SubjectName: r.SubjectName,
		VesselId: pgUUIDPtr(r.VesselID), VesselName: r.VesselName,
		MooringId:     pgUUIDPtr(r.MooringID),
		ApplicationId: pgUUIDPtr(r.ApplicationID), PermitId: pgUUIDPtr(r.PermitID), InvoiceId: pgUUIDPtr(r.InvoiceID),
		Subjects: &subjects,
		Summary:  r.Summary, Link: r.Link, Detail: detail,
	}
}

func subjectAdminLink(kind feed.SubjectKind, id uuid.UUID) string {
	switch kind {
	case feed.SubjectPerson:
		return "/console/users/" + id.String()
	case feed.SubjectVessel:
		return "/console/vessels/" + id.String()
	case feed.SubjectMooring:
		return "/console/moorings/" + id.String()
	case feed.SubjectApplication:
		return "/console/applications/" + id.String()
	case feed.SubjectPermit:
		return "/console/permits/" + id.String()
	case feed.SubjectInvoice:
		return "/console/invoices/" + id.String()
	default:
		return ""
	}
}

func pgUUIDPtr(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	v := uuid.UUID(u.Bytes)
	return &v
}
