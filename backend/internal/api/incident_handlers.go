package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/incidents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const (
	maxMultipartEvidenceTotal = int64(55 << 20)
	maxEvidenceFilesPerEntry  = 10
)

func authIdentity(ctx context.Context) *auth.Identity {
	id, _ := auth.IdentityFrom(ctx)
	return id
}

func incidentFieldError(err error) (ErrorResponse, bool) {
	if fe, ok := incidents.AsFieldError(err); ok {
		return ErrorResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, true
	}
	return ErrorResponse{}, false
}

func evidenceURLs(slug, entityType string, entityID, attachmentID uuid.UUID, kind string) (*string, *string) {
	if slug == "" || entityID == uuid.Nil || attachmentID == uuid.Nil {
		return nil, nil
	}
	var base string
	switch entityType {
	case attachments.EntityLogEntry:
		base = fmt.Sprintf("/%s/api/v1/admin/log-entries/%s/evidence/%s/file", slug, entityID.String(), attachmentID.String())
	case attachments.EntityIncident:
		base = fmt.Sprintf("/%s/api/v1/admin/incidents/%s/evidence/%s/file", slug, entityID.String(), attachmentID.String())
	default:
		return nil, nil
	}
	dl := base
	if kind == attachments.KindPhoto {
		th := base + "?thumb=1"
		return &dl, &th
	}
	return &dl, nil
}

func sharedEvidenceURLs(slug string, shareID, attachmentID uuid.UUID, kind string) (*string, *string) {
	if slug == "" || shareID == uuid.Nil || attachmentID == uuid.Nil {
		return nil, nil
	}
	base := fmt.Sprintf("/%s/api/v1/admin/incidents/shared/%s/evidence/%s/file", slug, shareID.String(), attachmentID.String())
	dl := base
	if kind == attachments.KindPhoto {
		th := base + "?thumb=1"
		return &dl, &th
	}
	return &dl, nil
}

func attachmentToEvidenceAPI(a attachments.Attachment, slug string) EvidenceAttachment {
	dl, th := evidenceURLs(slug, a.EntityType, a.EntityID, a.ID, a.Kind)
	return EvidenceAttachment{
		Id:                    a.ID,
		EntityType:            a.EntityType,
		EntityId:              a.EntityID,
		Kind:                  EvidenceAttachmentKind(a.Kind),
		Caption:               a.Caption,
		OriginalFilename:      a.OriginalFilename,
		ContentType:           a.ContentType,
		SizeBytes:             a.SizeBytes,
		Width:                 a.Width,
		Height:                a.Height,
		CollectedByUserId:     a.CollectedByUserID,
		CollectedByIdentityId: a.CollectedByIdentityID,
		CollectedByName:       a.CollectedByName,
		CollectedAt:           a.CollectedAt,
		CollectedLocation:     a.CollectedLocation,
		EvidenceTag:           a.EvidenceTag,
		DownloadUrl:           dl,
		ThumbUrl:              th,
		CreatedAt:             a.CreatedAt,
	}
}

func evidenceSnapshotToAPI(ev incidents.EvidenceSnapshot, slug string, shareID *uuid.UUID) EvidenceAttachment {
	var dl, th *string
	if shareID != nil {
		dl, th = sharedEvidenceURLs(slug, *shareID, ev.ID, ev.Kind)
	} else {
		dl, th = evidenceURLs(slug, ev.EntityType, ev.EntityID, ev.ID, ev.Kind)
	}
	var uid *uuid.UUID
	if shareID == nil {
		uid = ev.CollectedByUserID
	}
	return EvidenceAttachment{
		Id:                    ev.ID,
		EntityType:            ev.EntityType,
		EntityId:              ev.EntityID,
		Kind:                  EvidenceAttachmentKind(ev.Kind),
		Caption:               ev.Caption,
		OriginalFilename:      ev.OriginalFilename,
		ContentType:           ev.ContentType,
		SizeBytes:             ev.SizeBytes,
		Width:                 ev.Width,
		Height:                ev.Height,
		CollectedByUserId:     uid,
		CollectedByIdentityId: ev.CollectedByIdentityID,
		CollectedByName:       ev.CollectedByName,
		CollectedAt:           ev.CollectedAt,
		CollectedLocation:     ev.CollectedLocation,
		EvidenceTag:           ev.EvidenceTag,
		DownloadUrl:           dl,
		ThumbUrl:              th,
		CreatedAt:             ev.CreatedAt,
	}
}

func subjectToAPI(sub incidents.Subject, includeLink bool) LogEntrySubject {
	out := LogEntrySubject{
		Id:        sub.ID,
		Kind:      LogEntrySubjectKind(sub.Kind),
		Label:     sub.Label,
		RoleLabel: sub.RoleLabel,
	}
	if includeLink && sub.Link != "" {
		l := sub.Link
		out.Link = &l
	}
	return out
}

func logEntryToAPI(e incidents.LogEntry, slug string) LogEntry {
	subs := make([]LogEntrySubject, 0, len(e.Subjects))
	for _, s := range e.Subjects {
		subs = append(subs, subjectToAPI(s, true))
	}
	atts := make([]EvidenceAttachment, 0, len(e.Attachments))
	for _, a := range e.Attachments {
		atts = append(atts, attachmentToEvidenceAPI(a, slug))
	}
	incs := make([]LinkedIncidentSummary, 0, len(e.Incidents))
	for _, inc := range e.Incidents {
		incs = append(incs, LinkedIncidentSummary{
			Id:             inc.ID,
			IncidentNumber: inc.IncidentNumber,
			Title:          inc.Title,
			Status:         IncidentStatus(inc.Status),
		})
	}
	return LogEntry{
		Id:               e.ID,
		EntryType:        LogEntryType(e.EntryType),
		OccurredAt:       e.OccurredAt,
		RecordedAt:       e.RecordedAt,
		Note:             e.Note,
		LocationText:     e.LocationText,
		LocationLat:      e.LocationLat,
		LocationLng:      e.LocationLng,
		AuthorUserId:     e.AuthorUserID,
		AuthorIdentityId: e.AuthorIdentityID,
		AuthorName:       e.AuthorName,
		CorrectsEntryId:  e.CorrectsEntryID,
		SupersededAt:     e.SupersededAt,
		SupersededById:   e.SupersededByID,
		Subjects:         subs,
		Attachments:      atts,
		Incidents:        incs,
		CreatedAt:        e.CreatedAt,
		UpdatedAt:        e.UpdatedAt,
	}
}

func custodyTransferToAPI(ct incidents.CustodyTransfer) CustodyTransfer {
	return CustodyTransfer{
		Id:                   ct.ID,
		IncidentId:           ct.IncidentID,
		AttachmentId:         ct.AttachmentID,
		ItemLabel:            ct.ItemLabel,
		EvidenceTag:          ct.EvidenceTag,
		FromCustodian:        ct.FromCustodian,
		ToCustodian:          ct.ToCustodian,
		TransferredAt:        ct.TransferredAt,
		LocationText:         ct.LocationText,
		Notes:                ct.Notes,
		RecordedByUserId:     ct.RecordedByUserID,
		RecordedByIdentityId: ct.RecordedByIdentityID,
		RecordedByName:       ct.RecordedByName,
		CreatedAt:            ct.CreatedAt,
	}
}

func incidentPeopleToAPI(people []incidents.IncidentPerson) []IncidentPerson {
	out := make([]IncidentPerson, 0, len(people))
	for _, p := range people {
		row := IncidentPerson{
			UserId: p.UserID,
			Name:   p.Name,
			Role:   p.Role,
		}
		if p.Phone != "" {
			v := p.Phone
			row.Phone = &v
		}
		if p.Email != "" {
			v := p.Email
			row.Email = &v
		}
		if p.Notes != "" {
			v := p.Notes
			row.Notes = &v
		}
		out = append(out, row)
	}
	return out
}

func incidentPeopleFromAPI(people []IncidentPerson) []incidents.IncidentPerson {
	out := make([]incidents.IncidentPerson, 0, len(people))
	for _, p := range people {
		out = append(out, incidents.IncidentPerson{
			UserID: p.UserId,
			Name:   p.Name,
			Role:   p.Role,
			Phone:  strOrEmpty(p.Phone),
			Email:  strOrEmpty(p.Email),
			Notes:  strOrEmpty(p.Notes),
		})
	}
	return out
}

func reportShareToAPI(sh incidents.ReportShare) IncidentReportShare {
	selected := make([]openapi_types.UUID, 0, len(sh.SelectedAttachmentIDs))
	selected = append(selected, sh.SelectedAttachmentIDs...)
	return IncidentReportShare{
		Id:                    sh.ID,
		IncidentId:            sh.IncidentID,
		ReportId:              sh.ReportID,
		VersionNumber:         sh.VersionNumber,
		ReportKind:            IncidentReportKind(sh.ReportKind),
		RecipientTenantId:     sh.RecipientTenantID,
		RecipientTenantSlug:   sh.RecipientTenantSlug,
		RecipientTenantName:   sh.RecipientTenantName,
		SelectedAttachmentIds: selected,
		Note:                  sh.Note,
		Status:                IncidentShareStatus(sh.Status),
		ApprovedByName:        sh.ApprovedByName,
		ApprovedAt:            sh.ApprovedAt,
		RevokedByName:         sh.RevokedByName,
		RevokedAt:             sh.RevokedAt,
		RevokeReason:          sh.RevokeReason,
	}
}

func reportVersionToAPI(rv incidents.ReportVersion, slug string) IncidentReportVersion {
	timeline := make([]IncidentReportTimelineEntry, 0, len(rv.Timeline))
	for _, t := range rv.Timeline {
		subs := make([]LogEntrySubject, 0, len(t.Subjects))
		for _, sub := range t.Subjects {
			subs = append(subs, subjectToAPI(sub, true))
		}
		attIDs := make([]openapi_types.UUID, 0, len(t.AttachmentIDs))
		attIDs = append(attIDs, t.AttachmentIDs...)
		timeline = append(timeline, IncidentReportTimelineEntry{
			EntryId:         t.EntryID,
			EntryType:       LogEntryType(t.EntryType),
			OccurredAt:      t.OccurredAt,
			RecordedAt:      t.RecordedAt,
			Note:            t.Note,
			LocationText:    t.LocationText,
			AuthorName:      t.AuthorName,
			CorrectsEntryId: t.CorrectsEntryID,
			Subjects:        subs,
			AttachmentIds:   attIDs,
		})
	}
	evidence := make([]EvidenceAttachment, 0, len(rv.Evidence))
	for _, ev := range rv.Evidence {
		evidence = append(evidence, evidenceSnapshotToAPI(ev, slug, nil))
	}
	custody := make([]CustodyTransfer, 0, len(rv.Custody))
	for _, ct := range rv.Custody {
		custody = append(custody, custodyTransferToAPI(ct))
	}
	return IncidentReportVersion{
		Id:                rv.ID,
		IncidentId:        rv.IncidentID,
		VersionNumber:     rv.VersionNumber,
		ReportKind:        IncidentReportKind(rv.ReportKind),
		Title:             rv.Title,
		IncidentNumber:    rv.IncidentNumber,
		IncidentType:      IncidentType(rv.IncidentType),
		StatusAtFiling:    IncidentStatus(rv.StatusAtFiling),
		OccurredAt:        rv.OccurredAt,
		LocationText:      rv.LocationText,
		WeatherText:       rv.WeatherText,
		ResponsibleName:   rv.ResponsibleName,
		InvolvedPeople:    incidentPeopleToAPI(rv.InvolvedPeople),
		Narrative:         rv.Narrative,
		Findings:          rv.Findings,
		ActionsTaken:      rv.ActionsTaken,
		Outcome:           rv.Outcome,
		FollowUp:          rv.FollowUp,
		Timeline:          timeline,
		Evidence:          evidence,
		Custody:           custody,
		FiledByUserId:     rv.FiledByUserID,
		FiledByIdentityId: rv.FiledByIdentityID,
		FiledByName:       rv.FiledByName,
		FiledAt:           rv.FiledAt,
	}
}

func incidentDetailToAPI(d incidents.IncidentDetail, slug string) IncidentDetail {
	entries := make([]LogEntry, 0, len(d.Entries))
	for _, e := range d.Entries {
		entries = append(entries, logEntryToAPI(e, slug))
	}
	atts := make([]EvidenceAttachment, 0, len(d.Attachments))
	for _, a := range d.Attachments {
		atts = append(atts, attachmentToEvidenceAPI(a, slug))
	}
	custody := make([]CustodyTransfer, 0, len(d.CustodyTransfers))
	for _, ct := range d.CustodyTransfers {
		custody = append(custody, custodyTransferToAPI(ct))
	}
	reports := make([]IncidentReportVersion, 0, len(d.Reports))
	for _, rv := range d.Reports {
		reports = append(reports, reportVersionToAPI(rv, slug))
	}
	shares := make([]IncidentReportShare, 0, len(d.Shares))
	for _, sh := range d.Shares {
		shares = append(shares, reportShareToAPI(sh))
	}
	selected := make([]openapi_types.UUID, 0, len(d.SelectedAttachmentIDs))
	selected = append(selected, d.SelectedAttachmentIDs...)
	return IncidentDetail{
		Id:                    d.ID,
		IncidentNumber:        d.IncidentNumber,
		Title:                 d.Title,
		IncidentType:          IncidentType(d.IncidentType),
		Status:                IncidentStatus(d.Status),
		OccurredAt:            d.OccurredAt,
		LocationText:          d.LocationText,
		WeatherText:           d.WeatherText,
		ResponsibleUserId:     d.ResponsibleUserID,
		ResponsibleIdentityId: d.ResponsibleIdentityID,
		ResponsibleName:       d.ResponsibleName,
		InvolvedPeople:        incidentPeopleToAPI(d.InvolvedPeople),
		SelectedAttachmentIds: selected,
		Narrative:             d.Narrative,
		Findings:              d.Findings,
		ActionsTaken:          d.ActionsTaken,
		Outcome:               d.Outcome,
		FollowUp:              d.FollowUp,
		Entries:               entries,
		Attachments:           atts,
		CustodyTransfers:      custody,
		Reports:               reports,
		Shares:                shares,
		CreatedByName:         d.CreatedByName,
		CreatedAt:             d.CreatedAt,
		UpdatedAt:             d.UpdatedAt,
	}
}

func subjectsFromAPI(subs *[]LogEntrySubjectInput) []incidents.SubjectInput {
	if subs == nil {
		return nil
	}
	out := make([]incidents.SubjectInput, 0, len(*subs))
	for _, s := range *subs {
		out = append(out, incidents.SubjectInput{
			Kind:      string(s.Kind),
			ID:        s.Id,
			RoleLabel: strOrEmpty(s.RoleLabel),
		})
	}
	return out
}

// ListLogEntries returns filtered staff harbor log entries for the municipality.
func (s *Server) ListLogEntries(ctx context.Context, req ListLogEntriesRequestObject) (ListLogEntriesResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListLogEntries404Response{}, nil
	}
	p := req.Params
	var f incidents.ListEntriesFilter
	if p.EntryType != nil {
		f.EntryType = string(*p.EntryType)
	}
	f.Person = p.Person
	f.Vessel = p.Vessel
	f.Mooring = p.Mooring
	f.Permit = p.Permit
	f.IncidentID = p.IncidentId
	f.From = p.From
	f.To = p.To
	if p.Q != nil {
		f.Q = *p.Q
	}
	if p.IncludeSuperseded != nil {
		f.IncludeSuperseded = *p.IncludeSuperseded
	}
	if p.Limit != nil {
		f.Limit = *p.Limit
	}
	rows, err := s.incidents.ListEntries(ctx, t.ID, authIdentity(ctx), f)
	if fe, ok := incidentFieldError(err); ok {
		return ListLogEntries400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return ListLogEntries403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return ListLogEntries404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(ListLogEntries200JSONResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, logEntryToAPI(row, t.Slug))
	}
	return out, nil
}

// CreateLogEntry records a new staff harbor log entry.
func (s *Server) CreateLogEntry(ctx context.Context, req CreateLogEntryRequestObject) (CreateLogEntryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return CreateLogEntry404Response{}, nil
	}
	if req.Body == nil {
		return CreateLogEntry400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := incidents.CreateEntryInput{
		OccurredAt:   b.OccurredAt,
		Note:         strOrEmpty(b.Note),
		LocationText: strOrEmpty(b.LocationText),
		LocationLat:  b.LocationLat,
		LocationLng:  b.LocationLng,
		Subjects:     subjectsFromAPI(b.Subjects),
	}
	if b.EntryType != nil {
		in.EntryType = string(*b.EntryType)
	}
	entry, err := s.incidents.CreateEntry(ctx, t.ID, authIdentity(ctx), in)
	if fe, ok := incidentFieldError(err); ok {
		return CreateLogEntry400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return CreateLogEntry403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return CreateLogEntry404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateLogEntry201JSONResponse(logEntryToAPI(entry, t.Slug)), nil
}

// GetLogEntry returns one staff harbor log entry.
func (s *Server) GetLogEntry(ctx context.Context, req GetLogEntryRequestObject) (GetLogEntryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetLogEntry404JSONResponse{Message: "Not found."}, nil
	}
	entry, err := s.incidents.GetEntry(ctx, t.ID, authIdentity(ctx), req.Id)
	if fe, ok := incidentFieldError(err); ok {
		return GetLogEntry400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return GetLogEntry403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return GetLogEntry404JSONResponse{Message: "Log entry not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetLogEntry200JSONResponse(logEntryToAPI(entry, t.Slug)), nil
}

// UpdateLogEntry adjusts event time, location, or linked subjects on an entry.
func (s *Server) UpdateLogEntry(ctx context.Context, req UpdateLogEntryRequestObject) (UpdateLogEntryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return UpdateLogEntry404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return UpdateLogEntry400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := incidents.UpdateEntryInput{
		OccurredAt:          b.OccurredAt,
		LocationText:        b.LocationText,
		LocationLat:         b.LocationLat,
		LocationLng:         b.LocationLng,
		ClearLocationCoords: b.ClearLocationCoords != nil && *b.ClearLocationCoords,
	}
	if b.Subjects != nil {
		subs := subjectsFromAPI(b.Subjects)
		in.Subjects = &subs
	}
	entry, err := s.incidents.UpdateEntry(ctx, t.ID, authIdentity(ctx), req.Id, in)
	if fe, ok := incidentFieldError(err); ok {
		return UpdateLogEntry400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrEntrySuperseded) {
		return UpdateLogEntry409JSONResponse{Message: err.Error(), Field: fieldPtr("id")}, nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return UpdateLogEntry403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return UpdateLogEntry404JSONResponse{Message: "Log entry not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateLogEntry200JSONResponse(logEntryToAPI(entry, t.Slug)), nil
}

// CorrectLogEntry records a correction entry that supersedes the original entry.
func (s *Server) CorrectLogEntry(ctx context.Context, req CorrectLogEntryRequestObject) (CorrectLogEntryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return CorrectLogEntry404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return CorrectLogEntry400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := incidents.CreateEntryInput{
		OccurredAt:   b.OccurredAt,
		Note:         b.Note,
		LocationText: strOrEmpty(b.LocationText),
		LocationLat:  b.LocationLat,
		LocationLng:  b.LocationLng,
		Subjects:     subjectsFromAPI(b.Subjects),
	}
	if b.EntryType != nil {
		in.EntryType = string(*b.EntryType)
	}
	entry, err := s.incidents.CorrectEntry(ctx, t.ID, authIdentity(ctx), req.Id, in)
	if fe, ok := incidentFieldError(err); ok {
		return CorrectLogEntry400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrEntrySuperseded) {
		return CorrectLogEntry409JSONResponse{Message: err.Error(), Field: fieldPtr("id")}, nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return CorrectLogEntry403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return CorrectLogEntry404JSONResponse{Message: "Log entry not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return CorrectLogEntry201JSONResponse(logEntryToAPI(entry, t.Slug)), nil
}

// ListIncidents lists harbor incidents for the current municipality.
func (s *Server) ListIncidents(ctx context.Context, req ListIncidentsRequestObject) (ListIncidentsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListIncidents404Response{}, nil
	}
	var f incidents.ListIncidentsFilter
	if req.Params.Status != nil {
		f.Status = string(*req.Params.Status)
	}
	if req.Params.IncidentType != nil {
		f.IncidentType = string(*req.Params.IncidentType)
	}
	if req.Params.Q != nil {
		f.Q = *req.Params.Q
	}
	if req.Params.Limit != nil {
		f.Limit = *req.Params.Limit
	}
	rows, err := s.incidents.ListIncidents(ctx, t.ID, authIdentity(ctx), f)
	if fe, ok := incidentFieldError(err); ok {
		return ListIncidents400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return ListIncidents403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return ListIncidents404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(ListIncidents200JSONResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, IncidentSummary{
			Id:               r.ID,
			IncidentNumber:   r.IncidentNumber,
			Title:            r.Title,
			IncidentType:     IncidentType(r.IncidentType),
			Status:           IncidentStatus(r.Status),
			OccurredAt:       r.OccurredAt,
			LocationText:     r.LocationText,
			ResponsibleName:  r.ResponsibleName,
			EntryCount:       r.EntryCount,
			ReportCount:      r.ReportCount,
			ActiveShareCount: r.ActiveShareCount,
			CreatedByName:    r.CreatedByName,
			CreatedAt:        r.CreatedAt,
			UpdatedAt:        r.UpdatedAt,
		})
	}
	return out, nil
}

// CreateIncident starts a new harbor incident and links any selected log entries.
func (s *Server) CreateIncident(ctx context.Context, req CreateIncidentRequestObject) (CreateIncidentResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return CreateIncident404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return CreateIncident400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := incidents.CreateIncidentInput{
		Title:             strOrEmpty(b.Title),
		OccurredAt:        b.OccurredAt,
		LocationText:      strOrEmpty(b.LocationText),
		WeatherText:       strOrEmpty(b.WeatherText),
		ResponsibleUserID: b.ResponsibleUserId,
		Narrative:         strOrEmpty(b.Narrative),
		Findings:          strOrEmpty(b.Findings),
		ActionsTaken:      strOrEmpty(b.ActionsTaken),
		Outcome:           strOrEmpty(b.Outcome),
		FollowUp:          strOrEmpty(b.FollowUp),
	}
	if b.IncidentType != nil {
		in.IncidentType = string(*b.IncidentType)
	}
	if b.InvolvedPeople != nil {
		in.InvolvedPeople = incidentPeopleFromAPI(*b.InvolvedPeople)
	}
	if b.LogEntryIds != nil {
		in.LogEntryIDs = append(in.LogEntryIDs, (*b.LogEntryIds)...)
	}
	detail, err := s.incidents.CreateIncident(ctx, t.ID, authIdentity(ctx), in)
	if fe, ok := incidentFieldError(err); ok {
		return CreateIncident400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return CreateIncident403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return CreateIncident404JSONResponse{Message: "Not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateIncident201JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// ListIncidentShareTargets returns other municipalities eligible for incident sharing.
func (s *Server) ListIncidentShareTargets(ctx context.Context, _ ListIncidentShareTargetsRequestObject) (ListIncidentShareTargetsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListIncidentShareTargets404Response{}, nil
	}
	targets, err := s.incidents.ListShareTargets(ctx, t.ID, authIdentity(ctx))
	if errors.Is(err, incidents.ErrForbidden) {
		return ListIncidentShareTargets403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return ListIncidentShareTargets404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(ListIncidentShareTargets200JSONResponse, 0, len(targets))
	for _, tgt := range targets {
		out = append(out, IncidentShareTarget{
			Id:   tgt.ID,
			Slug: tgt.Slug,
			Name: tgt.Name,
		})
	}
	return out, nil
}

// ListSharedIncidentReports lists active incident report shares granted to this municipality.
func (s *Server) ListSharedIncidentReports(ctx context.Context, _ ListSharedIncidentReportsRequestObject) (ListSharedIncidentReportsResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListSharedIncidentReports404Response{}, nil
	}
	rows, err := s.incidents.ListSharedReports(ctx, t.ID, authIdentity(ctx))
	if errors.Is(err, incidents.ErrForbidden) {
		return ListSharedIncidentReports403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return ListSharedIncidentReports404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make(ListSharedIncidentReports200JSONResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, SharedIncidentReportSummary{
			ShareId:                 r.ShareID,
			OriginatingTenantId:     r.OriginatingTenantID,
			OriginatingTenantSlug:   r.OriginatingTenantSlug,
			OriginatingTenantName:   r.OriginatingTenantName,
			IncidentId:              r.IncidentID,
			ReportId:                r.ReportID,
			IncidentNumber:          r.IncidentNumber,
			VersionNumber:           r.VersionNumber,
			ReportKind:              IncidentReportKind(r.ReportKind),
			Title:                   r.Title,
			IncidentType:            IncidentType(r.IncidentType),
			OccurredAt:              r.OccurredAt,
			LocationText:            r.LocationText,
			ApprovedByName:          r.ApprovedByName,
			ApprovedAt:              r.ApprovedAt,
			Note:                    r.Note,
			SelectedAttachmentCount: r.SelectedAttachmentCount,
		})
	}
	return out, nil
}

// GetSharedIncidentReport returns one active shared incident report version.
func (s *Server) GetSharedIncidentReport(ctx context.Context, req GetSharedIncidentReportRequestObject) (GetSharedIncidentReportResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetSharedIncidentReport404JSONResponse{Message: "Not found."}, nil
	}
	d, err := s.incidents.GetSharedReport(ctx, t.ID, authIdentity(ctx), req.ShareId)
	if fe, ok := incidentFieldError(err); ok {
		return GetSharedIncidentReport400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return GetSharedIncidentReport403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return GetSharedIncidentReport404JSONResponse{Message: "Shared report not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	timeline := make([]IncidentReportTimelineEntry, 0, len(d.Timeline))
	for _, row := range d.Timeline {
		subs := make([]LogEntrySubject, 0, len(row.Subjects))
		for _, sub := range row.Subjects {
			subs = append(subs, subjectToAPI(sub, false))
		}
		attIDs := make([]openapi_types.UUID, 0, len(row.AttachmentIDs))
		attIDs = append(attIDs, row.AttachmentIDs...)
		timeline = append(timeline, IncidentReportTimelineEntry{
			EntryId:         row.EntryID,
			EntryType:       LogEntryType(row.EntryType),
			OccurredAt:      row.OccurredAt,
			RecordedAt:      row.RecordedAt,
			Note:            row.Note,
			LocationText:    row.LocationText,
			AuthorName:      row.AuthorName,
			CorrectsEntryId: row.CorrectsEntryID,
			Subjects:        subs,
			AttachmentIds:   attIDs,
		})
	}
	evidence := make([]EvidenceAttachment, 0, len(d.Evidence))
	for _, ev := range d.Evidence {
		evidence = append(evidence, evidenceSnapshotToAPI(ev, t.Slug, &d.ShareID))
	}
	custody := make([]CustodyTransfer, 0, len(d.Custody))
	for _, ct := range d.Custody {
		custody = append(custody, custodyTransferToAPI(ct))
	}
	return GetSharedIncidentReport200JSONResponse(SharedIncidentReportDetail{
		ShareId:               d.ShareID,
		OriginatingTenantId:   d.OriginatingTenantID,
		OriginatingTenantSlug: d.OriginatingTenantSlug,
		OriginatingTenantName: d.OriginatingTenantName,
		IncidentId:            d.IncidentID,
		ReportId:              d.ReportID,
		IncidentNumber:        d.IncidentNumber,
		VersionNumber:         d.VersionNumber,
		ReportKind:            IncidentReportKind(d.ReportKind),
		Title:                 d.Title,
		IncidentType:          IncidentType(d.IncidentType),
		StatusAtFiling:        IncidentStatus(d.StatusAtFiling),
		OccurredAt:            d.OccurredAt,
		LocationText:          d.LocationText,
		WeatherText:           d.WeatherText,
		ResponsibleName:       d.ResponsibleName,
		InvolvedPeople:        incidentPeopleToAPI(d.InvolvedPeople),
		Narrative:             d.Narrative,
		Findings:              d.Findings,
		ActionsTaken:          d.ActionsTaken,
		Outcome:               d.Outcome,
		FollowUp:              d.FollowUp,
		Timeline:              timeline,
		Evidence:              evidence,
		Custody:               custody,
		FiledByName:           d.FiledByName,
		FiledAt:               d.FiledAt,
		ApprovedByName:        d.ApprovedByName,
		ApprovedAt:            d.ApprovedAt,
		Note:                  d.Note,
	}), nil
}

// GetIncident returns the complete incident workspace.
func (s *Server) GetIncident(ctx context.Context, req GetIncidentRequestObject) (GetIncidentResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetIncident404JSONResponse{Message: "Not found."}, nil
	}
	detail, err := s.incidents.GetIncident(ctx, t.ID, authIdentity(ctx), req.Id)
	if fe, ok := incidentFieldError(err); ok {
		return GetIncident400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return GetIncident403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return GetIncident404JSONResponse{Message: "Incident not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetIncident200JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// UpdateIncident saves updates to incident fields, people involved, and evidence selection.
func (s *Server) UpdateIncident(ctx context.Context, req UpdateIncidentRequestObject) (UpdateIncidentResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return UpdateIncident404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return UpdateIncident400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	in := incidents.UpdateIncidentInput{
		Title:                b.Title,
		OccurredAt:           b.OccurredAt,
		LocationText:         b.LocationText,
		WeatherText:          b.WeatherText,
		ResponsibleUserID:    b.ResponsibleUserId,
		ClearResponsibleUser: b.ClearResponsibleUser != nil && *b.ClearResponsibleUser,
		Narrative:            b.Narrative,
		Findings:             b.Findings,
		ActionsTaken:         b.ActionsTaken,
		Outcome:              b.Outcome,
		FollowUp:             b.FollowUp,
	}
	if b.IncidentType != nil {
		v := string(*b.IncidentType)
		in.IncidentType = &v
	}
	if b.InvolvedPeople != nil {
		people := incidentPeopleFromAPI(*b.InvolvedPeople)
		in.InvolvedPeople = &people
	}
	if b.SelectedAttachmentIds != nil {
		ids := append([]uuid.UUID(nil), (*b.SelectedAttachmentIds)...)
		in.SelectedAttachmentIDs = &ids
	}
	detail, err := s.incidents.UpdateIncident(ctx, t.ID, authIdentity(ctx), req.Id, in)
	if fe, ok := incidentFieldError(err); ok {
		return UpdateIncident400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return UpdateIncident403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return UpdateIncident404JSONResponse{Message: "Incident not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateIncident200JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// LinkIncidentEntries attaches existing log entries to an incident without changing them.
func (s *Server) LinkIncidentEntries(ctx context.Context, req LinkIncidentEntriesRequestObject) (LinkIncidentEntriesResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return LinkIncidentEntries404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return LinkIncidentEntries400JSONResponse(msgNoBody), nil
	}
	detail, err := s.incidents.LinkEntries(ctx, t.ID, authIdentity(ctx), req.Id, req.Body.LogEntryIds)
	if fe, ok := incidentFieldError(err); ok {
		return LinkIncidentEntries400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return LinkIncidentEntries403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return LinkIncidentEntries404JSONResponse{Message: "Incident not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return LinkIncidentEntries200JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// UnlinkIncidentEntry removes the link between an entry and an incident.
func (s *Server) UnlinkIncidentEntry(ctx context.Context, req UnlinkIncidentEntryRequestObject) (UnlinkIncidentEntryResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return UnlinkIncidentEntry404JSONResponse{Message: "Not found."}, nil
	}
	detail, err := s.incidents.UnlinkEntry(ctx, t.ID, authIdentity(ctx), req.Id, req.EntryId)
	if fe, ok := incidentFieldError(err); ok {
		return UnlinkIncidentEntry400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return UnlinkIncidentEntry403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return UnlinkIncidentEntry404JSONResponse{Message: "Incident entry link not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return UnlinkIncidentEntry200JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// RecordIncidentCustodyTransfer records a chain-of-custody handoff on an incident.
func (s *Server) RecordIncidentCustodyTransfer(ctx context.Context, req RecordIncidentCustodyTransferRequestObject) (RecordIncidentCustodyTransferResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return RecordIncidentCustodyTransfer404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return RecordIncidentCustodyTransfer400JSONResponse(msgNoBody), nil
	}
	b := req.Body
	ct, err := s.incidents.RecordCustodyTransfer(ctx, t.ID, authIdentity(ctx), req.Id, incidents.CreateCustodyTransferInput{
		AttachmentID:  b.AttachmentId,
		ItemLabel:     b.ItemLabel,
		EvidenceTag:   strOrEmpty(b.EvidenceTag),
		FromCustodian: b.FromCustodian,
		ToCustodian:   b.ToCustodian,
		TransferredAt: b.TransferredAt,
		LocationText:  strOrEmpty(b.LocationText),
		Notes:         strOrEmpty(b.Notes),
	})
	if fe, ok := incidentFieldError(err); ok {
		return RecordIncidentCustodyTransfer400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return RecordIncidentCustodyTransfer403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return RecordIncidentCustodyTransfer404JSONResponse{Message: "Incident not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RecordIncidentCustodyTransfer201JSONResponse(custodyTransferToAPI(ct)), nil
}

// FileIncidentReport freezes a permanent initial or supplemental report snapshot.
func (s *Server) FileIncidentReport(ctx context.Context, req FileIncidentReportRequestObject) (FileIncidentReportResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return FileIncidentReport404JSONResponse{Message: "Not found."}, nil
	}
	var selectedOverride *[]uuid.UUID
	if req.Body != nil && req.Body.SelectedAttachmentIds != nil {
		ids := append([]uuid.UUID(nil), (*req.Body.SelectedAttachmentIds)...)
		selectedOverride = &ids
	}
	detail, err := s.incidents.FileReport(ctx, t.ID, authIdentity(ctx), req.Id, selectedOverride)
	if fe, ok := incidentFieldError(err); ok {
		return FileIncidentReport400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return FileIncidentReport403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return FileIncidentReport404JSONResponse{Message: "Incident not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return FileIncidentReport201JSONResponse(incidentDetailToAPI(detail, t.Slug)), nil
}

// CreateIncidentReportShare approves sharing one filed report version with another municipality.
func (s *Server) CreateIncidentReportShare(ctx context.Context, req CreateIncidentReportShareRequestObject) (CreateIncidentReportShareResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return CreateIncidentReportShare404JSONResponse{Message: "Not found."}, nil
	}
	if req.Body == nil {
		return CreateIncidentReportShare400JSONResponse(msgNoBody), nil
	}
	var selected []uuid.UUID
	if req.Body.SelectedAttachmentIds != nil {
		selected = append(selected, (*req.Body.SelectedAttachmentIds)...)
	}
	share, err := s.incidents.ApproveShare(
		ctx,
		t.ID,
		authIdentity(ctx),
		req.Id,
		req.ReportId,
		req.Body.RecipientTenantId,
		selected,
		strOrEmpty(req.Body.Note),
	)
	if fe, ok := incidentFieldError(err); ok {
		return CreateIncidentReportShare400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrAlreadyShared) {
		return CreateIncidentReportShare409JSONResponse{Message: err.Error(), Field: fieldPtr("recipientTenantId")}, nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return CreateIncidentReportShare403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return CreateIncidentReportShare404JSONResponse{Message: "Incident report not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return CreateIncidentReportShare201JSONResponse(reportShareToAPI(share)), nil
}

// RevokeIncidentReportShare ends cross-municipality access to a shared report.
func (s *Server) RevokeIncidentReportShare(ctx context.Context, req RevokeIncidentReportShareRequestObject) (RevokeIncidentReportShareResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return RevokeIncidentReportShare404JSONResponse{Message: "Not found."}, nil
	}
	reason := ""
	if req.Body != nil {
		reason = strOrEmpty(req.Body.Reason)
	}
	share, err := s.incidents.RevokeShare(ctx, t.ID, authIdentity(ctx), req.Id, req.ShareId, reason)
	if fe, ok := incidentFieldError(err); ok {
		return RevokeIncidentReportShare400JSONResponse(fe), nil
	}
	if errors.Is(err, incidents.ErrShareAlreadyRevoked) {
		return RevokeIncidentReportShare409JSONResponse{Message: err.Error(), Field: fieldPtr("shareId")}, nil
	}
	if errors.Is(err, incidents.ErrForbidden) {
		return RevokeIncidentReportShare403Response{}, nil
	}
	if errors.Is(err, incidents.ErrNotFound) {
		return RevokeIncidentReportShare404JSONResponse{Message: "Report share not found."}, nil
	}
	if err != nil {
		return nil, err
	}
	return RevokeIncidentReportShare200JSONResponse(reportShareToAPI(share)), nil
}

func parseOptionalIncidentTimestamp(raw, field string) (*time.Time, *ErrorResponse) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			u := parsed.UTC()
			return &u, nil
		}
	}
	return nil, &ErrorResponse{Message: "Enter a valid date and time.", Field: fieldPtr(field)}
}

func parseOptionalFloat(raw, field string) (*float64, *ErrorResponse) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return nil, &ErrorResponse{Message: "Enter a valid coordinate.", Field: fieldPtr(field)}
	}
	return &v, nil
}

func readEvidenceFormHeader(r *http.Request) (caption, location, tag string, collectedAt *time.Time, errResp *ErrorResponse) {
	caption = strings.TrimSpace(r.FormValue("caption"))
	location = strings.TrimSpace(r.FormValue("collectedLocation"))
	tag = strings.TrimSpace(r.FormValue("evidenceTag"))
	collectedAt, errResp = parseOptionalIncidentTimestamp(r.FormValue("collectedAt"), "collectedAt")
	return caption, location, tag, collectedAt, errResp
}

func readMultipartFileBytes(fh *multipart.FileHeader, caption, location, tag string, collectedAt *time.Time) (incidents.EvidenceMetadata, int, *ErrorResponse) {
	f, err := fh.Open()
	if err != nil {
		return incidents.EvidenceMetadata{}, http.StatusBadRequest, &ErrorResponse{Message: "Could not read the uploaded file.", Field: fieldPtr("file")}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, attachments.MaxFileBytes+1))
	if err != nil {
		return incidents.EvidenceMetadata{}, http.StatusBadRequest, &ErrorResponse{Message: "Could not read the uploaded file.", Field: fieldPtr("file")}
	}
	if int64(len(raw)) > attachments.MaxFileBytes {
		return incidents.EvidenceMetadata{}, http.StatusRequestEntityTooLarge, &ErrorResponse{Message: "Upload a file up to 25 MB.", Field: fieldPtr("file")}
	}
	return incidents.EvidenceMetadata{
		Caption:             caption,
		OriginalFilename:    fh.Filename,
		DeclaredContentType: fh.Header.Get("Content-Type"),
		CollectedAt:         collectedAt,
		CollectedLocation:   location,
		EvidenceTag:         tag,
		Raw:                 raw,
	}, 0, nil
}

func writeIncidentServiceError(ctx context.Context, w http.ResponseWriter, err error, notFoundMsg string) {
	if fe, ok := incidentFieldError(err); ok {
		writeAPIErrorField(w, http.StatusBadRequest, fe.Message, strOrEmpty(fe.Field))
		return
	}
	switch {
	case errors.Is(err, attachments.ErrInvalidFile):
		writeAPIErrorField(w, http.StatusBadRequest, err.Error(), "file")
	case errors.Is(err, attachments.ErrNoStorage):
		writeAPIError(w, http.StatusServiceUnavailable, "File storage is not available right now.")
	case errors.Is(err, incidents.ErrForbidden):
		writeAPIError(w, http.StatusForbidden, "Forbidden.")
	case errors.Is(err, incidents.ErrNotFound), errors.Is(err, attachments.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, notFoundMsg)
	case errors.Is(err, incidents.ErrEntrySuperseded):
		writeAPIErrorField(w, http.StatusConflict, "This entry was corrected. Add the file to the current entry.", "id")
	default:
		slog.ErrorContext(ctx, "incidents: request failed", "err", err)
		writeAPIError(w, http.StatusInternalServerError, "The request failed. Please try again.")
	}
}

func (s *Server) handleCreateLogEntryWithEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMultipartEvidenceTotal)
	if err := r.ParseMultipartForm(attachments.MaxFileBytes); err != nil { // #nosec G120 -- MaxBytesReader caps the full request body above.
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "Upload files up to 55 MB in one entry.", "file")
			return
		}
		writeAPIErrorField(w, http.StatusBadRequest, "Send the log entry as multipart form data.", "file")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	occurredAt, errResp := parseOptionalIncidentTimestamp(r.FormValue("occurredAt"), "occurredAt")
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	lat, errResp := parseOptionalFloat(r.FormValue("locationLat"), "locationLat")
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	lng, errResp := parseOptionalFloat(r.FormValue("locationLng"), "locationLng")
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}

	var subjects []incidents.SubjectInput
	if rawSubs := strings.TrimSpace(r.FormValue("subjectsJson")); rawSubs != "" {
		var parsed []LogEntrySubjectInput
		if err := json.Unmarshal([]byte(rawSubs), &parsed); err != nil {
			writeAPIErrorField(w, http.StatusBadRequest, "Send linked records as valid JSON.", "subjects")
			return
		}
		subjects = subjectsFromAPI(&parsed)
	}

	caption, collectedLoc, evidenceTag, collectedAt, errResp := readEvidenceFormHeader(r)
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}

	var headers []*multipart.FileHeader
	if r.MultipartForm != nil {
		headers = append(headers, r.MultipartForm.File["files"]...)
		headers = append(headers, r.MultipartForm.File["file"]...)
	}
	if len(headers) > maxEvidenceFilesPerEntry {
		writeAPIErrorField(w, http.StatusBadRequest, "Upload at most 10 files in one log entry.", "file")
		return
	}

	files := make([]incidents.EvidenceMetadata, 0, len(headers))
	for _, fh := range headers {
		ev, status, errResp := readMultipartFileBytes(fh, caption, collectedLoc, evidenceTag, collectedAt)
		if errResp != nil {
			writeAPIErrorField(w, status, errResp.Message, strOrEmpty(errResp.Field))
			return
		}
		files = append(files, ev)
	}

	in := incidents.CreateEntryInput{
		EntryType:    r.FormValue("entryType"),
		OccurredAt:   occurredAt,
		Note:         r.FormValue("note"),
		LocationText: r.FormValue("locationText"),
		LocationLat:  lat,
		LocationLng:  lng,
		Subjects:     subjects,
	}
	entry, err := s.incidents.CreateEntryWithEvidence(ctx, t.ID, authIdentity(ctx), in, files)
	if err != nil {
		writeIncidentServiceError(ctx, w, err, "Not found.")
		return
	}
	writeJSON(w, http.StatusCreated, logEntryToAPI(entry, t.Slug))
}

func (s *Server) handleUploadLogEntryEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	entryID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid log entry.", "id")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxFileBytes+(1<<20))
	if err := r.ParseMultipartForm(attachments.MaxFileBytes); err != nil { // #nosec G120 -- MaxBytesReader caps the full request body above.
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "Upload a file up to 25 MB.", "file")
			return
		}
		writeAPIErrorField(w, http.StatusBadRequest, "Send the evidence file as multipart form data.", "file")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	_, fh, err := r.FormFile("file")
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a photo or document file to upload.", "file")
		return
	}
	caption, collectedLoc, evidenceTag, collectedAt, errResp := readEvidenceFormHeader(r)
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	ev, status, errResp := readMultipartFileBytes(fh, caption, collectedLoc, evidenceTag, collectedAt)
	if errResp != nil {
		writeAPIErrorField(w, status, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	att, err := s.incidents.AttachEntryEvidence(ctx, t.ID, authIdentity(ctx), entryID, ev)
	if err != nil {
		writeIncidentServiceError(ctx, w, err, "Log entry not found.")
		return
	}
	writeJSON(w, http.StatusCreated, attachmentToEvidenceAPI(att, t.Slug))
}

func (s *Server) handleDownloadLogEntryEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	entryID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	attID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	thumb := r.URL.Query().Get("thumb") == "1" || r.URL.Query().Get("size") == "thumb"
	b, ct, filename, err := s.incidents.OpenEntryEvidence(ctx, t.ID, authIdentity(ctx), entryID, attID, thumb)
	if err != nil {
		writeEvidenceDownloadError(w, err)
		return
	}
	writeEvidenceFile(w, b, ct, filename)
}

func (s *Server) handleUploadIncidentEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "Not found.")
		return
	}
	incidentID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a valid incident.", "id")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxFileBytes+(1<<20))
	if err := r.ParseMultipartForm(attachments.MaxFileBytes); err != nil { // #nosec G120 -- MaxBytesReader caps the full request body above.
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "Upload a file up to 25 MB.", "file")
			return
		}
		writeAPIErrorField(w, http.StatusBadRequest, "Send the evidence file as multipart form data.", "file")
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	_, fh, err := r.FormFile("file")
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a photo or document file to upload.", "file")
		return
	}
	caption, collectedLoc, evidenceTag, collectedAt, errResp := readEvidenceFormHeader(r)
	if errResp != nil {
		writeAPIErrorField(w, http.StatusBadRequest, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	ev, status, errResp := readMultipartFileBytes(fh, caption, collectedLoc, evidenceTag, collectedAt)
	if errResp != nil {
		writeAPIErrorField(w, status, errResp.Message, strOrEmpty(errResp.Field))
		return
	}
	att, err := s.incidents.AttachIncidentEvidence(ctx, t.ID, authIdentity(ctx), incidentID, ev)
	if err != nil {
		writeIncidentServiceError(ctx, w, err, "Incident not found.")
		return
	}
	writeJSON(w, http.StatusCreated, attachmentToEvidenceAPI(att, t.Slug))
}

func (s *Server) handleDownloadIncidentEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	incidentID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	attID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	thumb := r.URL.Query().Get("thumb") == "1" || r.URL.Query().Get("size") == "thumb"
	b, ct, filename, err := s.incidents.OpenIncidentEvidence(ctx, t.ID, authIdentity(ctx), incidentID, attID, thumb)
	if err != nil {
		writeEvidenceDownloadError(w, err)
		return
	}
	writeEvidenceFile(w, b, ct, filename)
}

func (s *Server) handleDownloadSharedIncidentEvidence(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	shareID, err := uuid.Parse(chi.URLParam(r, "shareId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	attID, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	thumb := r.URL.Query().Get("thumb") == "1" || r.URL.Query().Get("size") == "thumb"
	b, ct, filename, err := s.incidents.OpenSharedAttachment(ctx, t.ID, authIdentity(ctx), shareID, attID, thumb)
	if err != nil {
		writeEvidenceDownloadError(w, err)
		return
	}
	writeEvidenceFile(w, b, ct, filename)
}

func writeEvidenceDownloadError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, incidents.ErrForbidden):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, incidents.ErrNotFound), errors.Is(err, attachments.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	default:
		http.Error(w, "unavailable", http.StatusInternalServerError)
	}
}

func writeEvidenceFile(w http.ResponseWriter, b []byte, ct, filename string) {
	safe := strings.NewReplacer(";", "_", "/", "_", `\`, "_").Replace(sanitizeFilename(filename))
	disposition := "attachment; filename=\"" + safe + "\""
	switch ct {
	case "image/jpeg", "image/png", "image/webp":
		disposition = "inline; filename=\"" + safe + "\""
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(b) // #nosec G705 -- Served types are validated raster/document bytes with nosniff and sandbox CSP.
}
