package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

// The tracker of the platform console (#301). The routes sit in the RequireSuperAdmin group;
// trackerActor checks again (defense in depth). The middleware already refuses a blocked
// account: resolveIdentity gives no principal unless the identity is active.

// SetTracker wires the tracker service (cmd/server and the e2e tests).
func (s *Server) SetTracker(t *tracker.Service) { s.tracker = t }

// trackerActor is the super user acting. false when there is none, or when no tracker service
// is wired (a test server built without it).
func (s *Server) trackerActor(ctx context.Context) (tracker.Actor, bool) {
	a, ok := platformActor(ctx)
	return tracker.Actor{ID: a.ID, Email: a.Email}, ok && s.tracker != nil
}

// trackerRefusal splits a service error: a rule's refusal (400, safe to show), else nil.
func trackerRefusal(err error) (ErrorResponse, bool) {
	var r *tracker.Refusal
	if !errors.As(err, &r) {
		return ErrorResponse{}, false
	}
	e := ErrorResponse{Message: r.Message}
	if r.Field != "" {
		e.Field = &r.Field
	}
	return e, true
}

func optStr(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func trackerFields(in TrackerItemInput) tracker.Fields {
	f := tracker.Fields{
		Kind: string(in.Kind), Title: in.Title, WhatItDoes: optStr(in.WhatItDoes), HowItDoesIt: optStr(in.HowItDoesIt),
		WhatHappened: optStr(in.WhatHappened), WhatShouldHaveHappened: optStr(in.WhatShouldHaveHappened),
		StepsToRecreate: optStr(in.StepsToRecreate), PageURL: optStr(in.PageUrl), Areas: []string{},
	}
	if in.Priority != nil {
		p := string(*in.Priority)
		f.Priority = &p
	}
	if in.Areas != nil {
		for _, a := range *in.Areas {
			f.Areas = append(f.Areas, string(a))
		}
	}
	if in.MunicipalityId != nil {
		id := uuid.UUID(*in.MunicipalityId)
		f.TenantID = &id
	}
	return f
}

func trackerAreas(in []string) []TrackerArea {
	out := make([]TrackerArea, 0, len(in))
	for _, a := range in {
		out = append(out, TrackerArea(a))
	}
	return out
}

func trackerPriority(p *string) *TrackerPriority {
	if p == nil {
		return nil
	}
	v := TrackerPriority(*p)
	return &v
}

func trackerSummary(item tracker.ListItem) TrackerItemSummary {
	r := item.ListTrackerItemsRow
	assignees := r.GithubAssignees
	if assignees == nil {
		assignees = []string{}
	}
	var ghState *TrackerGitHubState
	if r.GithubState != nil {
		v := TrackerGitHubState(*r.GithubState)
		ghState = &v
	}
	return TrackerItemSummary{
		Id: r.ID, Number: r.Number, Kind: TrackerKind(r.Kind), Title: r.Title, Status: TrackerStatus(r.Status),
		Priority: trackerPriority(r.Priority), Areas: trackerAreas(r.Areas), Verified: r.Verified,
		PartlyBuilt: r.PartlyBuilt, ReporterName: r.ReporterName, Source: TrackerSource(r.Source),
		GithubIssueNumber: r.GithubIssueNumber, GithubState: ghState, GithubUrl: strPtrIfSet(r.GithubUrl),
		Assignees: assignees, PullRequests: trackerPullRequestsOut(item.PullRequests),
		CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time, ClosedAt: tsPtr(r.ClosedAt),
	}
}

func trackerItemOut(it tracker.Item) TrackerItem {
	r := it.GetTrackerItemByNumberRow
	assignees := r.GithubAssignees
	if assignees == nil {
		assignees = []string{}
	}
	var ghState *TrackerGitHubState
	if r.GithubState != nil {
		v := TrackerGitHubState(*r.GithubState)
		ghState = &v
	}
	out := TrackerItem{
		Id: r.ID, Number: r.Number, Kind: TrackerKind(r.Kind), Title: r.Title, Status: TrackerStatus(r.Status),
		Priority: trackerPriority(r.Priority), Areas: trackerAreas(r.Areas), Verified: r.Verified,
		PartlyBuilt: r.PartlyBuilt, ReporterName: r.ReporterName, Source: TrackerSource(r.Source),
		CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time, ClosedAt: tsPtr(r.ClosedAt),
		WhatItDoes: r.WhatItDoes, HowItDoesIt: r.HowItDoesIt, WhatHappened: r.WhatHappened,
		WhatShouldHaveHappened: r.WhatShouldHaveHappened, StepsToRecreate: r.StepsToRecreate,
		GithubBody: r.GithubBody,
		PageUrl:    r.PageUrl, DuplicateOf: r.DuplicateOfNumber, GithubIssueNumber: r.GithubIssueNumber,
		GithubState: ghState, GithubUrl: strPtrIfSet(r.GithubUrl), Assignees: assignees,
		PullRequests: trackerPullRequestsOut(it.PullRequests),
		GithubIssues: trackerLinkedGitHubIssuesOut(it.GitHubIssues),
		SourceItems:  trackerSourceItemsOut(it.SourceItems),
		Links:        make([]TrackerLink, 0, len(it.Links)), Attachments: trackerAttachmentsOut(it.Attachments),
	}
	if r.TenantID.Valid && r.MunicipalitySlug != nil && r.MunicipalityName != nil {
		out.Municipality = &TrackerMunicipality{Id: uuid.UUID(r.TenantID.Bytes), Slug: *r.MunicipalitySlug, Name: *r.MunicipalityName}
	}
	if r.Source == "feedback" && r.SenderKnown {
		role := TrackerSenderRoleCustomer
		if r.SenderIsSuperuser {
			role = TrackerSenderRoleSuperuser
		} else if r.SenderIsTownAdmin {
			role = TrackerSenderRoleAdmin
		}
		out.Sender = &TrackerSender{Name: r.SenderName, Email: r.SenderEmail, Role: role}
	}
	for _, l := range it.Links {
		out.Links = append(out.Links, TrackerLink{Id: l.ID, Kind: TrackerLinkKind(l.Kind), Url: l.Url, CreatedAt: l.CreatedAt.Time})
	}
	return out
}

func enumPtr[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

func (s *Server) ListTrackerItems(ctx context.Context, req ListTrackerItemsRequestObject) (ListTrackerItemsResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return ListTrackerItems403Response{}, nil
	}
	f := tracker.Filter{
		Kind:     enumPtr(req.Params.Kind),
		Status:   enumPtr(req.Params.Status),
		Priority: enumPtr(req.Params.Priority),
		Area:     enumPtr(req.Params.Area),
		Source:   enumPtr(req.Params.Source),
		Q:        req.Params.Q,
	}
	rows, err := s.tracker.List(ctx, f)
	if e, ok := trackerRefusal(err); ok {
		return ListTrackerItems400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	out := make(ListTrackerItems200JSONResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, trackerSummary(r))
	}
	return out, nil
}

// GetTrackerCharts computes launch burnup, live column aging, and cumulative flow series.
func (s *Server) GetTrackerCharts(ctx context.Context, req GetTrackerChartsRequestObject) (GetTrackerChartsResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return GetTrackerCharts403Response{}, nil
	}
	opts := tracker.ChartsOptions{
		Filter: tracker.Filter{
			Kind:     enumPtr(req.Params.Kind),
			Status:   enumPtr(req.Params.Status),
			Priority: enumPtr(req.Params.Priority),
			Area:     enumPtr(req.Params.Area),
			Source:   enumPtr(req.Params.Source),
			Q:        req.Params.Q,
		},
		Range:                 enumPtr(req.Params.Range),
		Scope:                 enumPtr(req.Params.Scope),
		KeepEffectivePriority: req.Params.KeepEffectivePriority,
	}
	rep, err := s.tracker.Charts(ctx, opts)
	if e, ok := trackerRefusal(err); ok {
		return GetTrackerCharts400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return GetTrackerCharts200JSONResponse(trackerChartsOut(rep)), nil
}

func trackerChartsOut(rep tracker.ChartsReport) TrackerChartsResponse {
	burnSeries := make([]TrackerChartBurnupPoint, 0, len(rep.Burnup.Series))
	for _, pt := range rep.Burnup.Series {
		burnSeries = append(burnSeries, TrackerChartBurnupPoint{
			Date:       pt.Date,
			Scope:      pt.Scope,
			ReviewPlus: pt.ReviewPlus,
			Done:       pt.Done,
		})
	}
	cols := make([]TrackerChartColumnAging, 0, len(rep.ColumnAging.Columns))
	for _, c := range rep.ColumnAging.Columns {
		cols = append(cols, trackerColumnAgingOut(c))
	}
	cfd := make([]TrackerChartCfdPoint, 0, len(rep.CumulativeFlow))
	for _, pt := range rep.CumulativeFlow {
		cfd = append(cfd, TrackerChartCfdPoint{
			Date:    pt.Date,
			Backlog: pt.Backlog,

			Ready:      pt.Ready,
			InProgress: pt.InProgress,
			InReview:   pt.InReview,

			Done:        pt.Done,
			DoneInRange: pt.DoneInRange,
		})
	}
	return TrackerChartsResponse{
		AsOfDate:              rep.AsOfDate,
		GeneratedAt:           rep.GeneratedAt,
		Range:                 TrackerChartRange(rep.Range),
		Scope:                 TrackerChartScope(rep.Scope),
		KeepEffectivePriority: rep.KeepEffectivePriority,
		Burnup: TrackerChartBurnup{
			Series: burnSeries,
			Summary: TrackerChartBurnupSummary{
				Scope:            rep.Burnup.Summary.Scope,
				ReviewPlus:       rep.Burnup.Summary.ReviewPlus,
				Done:             rep.Burnup.Summary.Done,
				InReview:         rep.Burnup.Summary.InReview,
				RemainingToBuild: rep.Burnup.Summary.RemainingToBuild,
				RemainingToMerge: rep.Burnup.Summary.RemainingToMerge,
				DoneLast28Days:   rep.Burnup.Summary.DoneLast28Days,
				WeeklyPace:       rep.Burnup.Summary.WeeklyPace,
				ForecastDate:     rep.Burnup.Summary.ForecastDate,
			},
		},
		ColumnAging: TrackerChartAging{
			Columns: cols,
			Done14d: trackerColumnAgingOut(rep.ColumnAging.Done14d),
		},
		CumulativeFlow: cfd,
	}
}

func trackerColumnAgingOut(c tracker.ChartColumnAging) TrackerChartColumnAging {
	items := make([]TrackerChartAgingItem, 0, len(c.OldestItems))
	for _, it := range c.OldestItems {
		items = append(items, TrackerChartAgingItem{
			Number:            it.Number,
			Title:             it.Title,
			Status:            TrackerStatus(it.Status),
			Priority:          trackerPriority(it.Priority),
			EffectivePriority: trackerPriority(it.EffectivePriority),
			AgeDays:           it.AgeDays,
			EnteredAt:         it.EnteredAt,
			GithubIssueNumber: it.GithubIssueNumber,
			GithubUrl:         strPtrIfSet(it.GithubURL),
		})
	}
	return TrackerChartColumnAging{
		Column:      TrackerBoardColumn(c.Column),
		Count:       c.Count,
		MedianDays:  c.MedianDays,
		OldestDays:  c.OldestDays,
		OldestItems: items,
	}
}

func (s *Server) CreateTrackerItem(ctx context.Context, req CreateTrackerItemRequestObject) (CreateTrackerItemResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return CreateTrackerItem403Response{}, nil
	}
	if req.Body == nil {
		return CreateTrackerItem400JSONResponse{Message: "Send the item."}, nil
	}
	it, err := s.tracker.Create(ctx, actor, trackerFields(TrackerItemInput(*req.Body)))
	if e, ok := trackerRefusal(err); ok {
		return CreateTrackerItem400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return CreateTrackerItem201JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) GetTrackerItem(ctx context.Context, req GetTrackerItemRequestObject) (GetTrackerItemResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return GetTrackerItem403Response{}, nil
	}
	it, err := s.tracker.Get(ctx, req.Number)
	if errors.Is(err, tracker.ErrNotFound) {
		return GetTrackerItem404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return GetTrackerItem200JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) UpdateTrackerItem(ctx context.Context, req UpdateTrackerItemRequestObject) (UpdateTrackerItemResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return UpdateTrackerItem403Response{}, nil
	}
	if req.Body == nil {
		return UpdateTrackerItem400JSONResponse{Message: "Send the item."}, nil
	}
	b := req.Body
	u := tracker.Update{
		Fields: trackerFields(TrackerItemInput{
			Kind: b.Kind, Title: b.Title, WhatItDoes: b.WhatItDoes, HowItDoesIt: b.HowItDoesIt,
			WhatHappened: b.WhatHappened, WhatShouldHaveHappened: b.WhatShouldHaveHappened,
			StepsToRecreate: b.StepsToRecreate, Priority: b.Priority, Areas: &b.Areas,
			MunicipalityId: b.MunicipalityId, PageUrl: b.PageUrl,
		}),
		Status: string(b.Status), DuplicateOf: b.DuplicateOf, Verified: b.Verified, PartlyBuilt: b.PartlyBuilt,
	}
	it, err := s.tracker.Update(ctx, actor, req.Number, u)
	if errors.Is(err, tracker.ErrNotFound) {
		return UpdateTrackerItem404Response{}, nil
	} else if e, ok := trackerRefusal(err); ok {
		return UpdateTrackerItem400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateTrackerItem200JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) AddTrackerItemLink(ctx context.Context, req AddTrackerItemLinkRequestObject) (AddTrackerItemLinkResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return AddTrackerItemLink403Response{}, nil
	}
	if req.Body == nil {
		return AddTrackerItemLink400JSONResponse{Message: "Send the address."}, nil
	}
	it, err := s.tracker.AddLink(ctx, actor, req.Number, req.Body.Url)
	if errors.Is(err, tracker.ErrNotFound) {
		return AddTrackerItemLink404Response{}, nil
	} else if e, ok := trackerRefusal(err); ok {
		return AddTrackerItemLink400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return AddTrackerItemLink200JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) RemoveTrackerItemLink(ctx context.Context, req RemoveTrackerItemLinkRequestObject) (RemoveTrackerItemLinkResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return RemoveTrackerItemLink403Response{}, nil
	}
	it, err := s.tracker.RemoveLink(ctx, actor, req.Number, uuid.UUID(req.LinkId))
	if errors.Is(err, tracker.ErrNotFound) {
		return RemoveTrackerItemLink404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return RemoveTrackerItemLink200JSONResponse(trackerItemOut(it)), nil
}

// ---------- comments, history and emails (#303) ----------

func trackerTimelineOut(in []tracker.Entry) []TrackerTimelineEntry {
	out := make([]TrackerTimelineEntry, 0, len(in))
	for _, e := range in {
		en := TrackerTimelineEntry{
			Id: e.ID, Type: TrackerTimelineEntryType(e.Type), At: e.At, ActorName: e.ActorName,
			EditedAt: e.EditedAt, Mine: e.Mine, Changes: make([]TrackerChange, 0, len(e.Changes)),
		}
		if e.Type == "comment" {
			b := e.Body
			en.Body = &b
		}
		for _, c := range e.Changes {
			en.Changes = append(en.Changes, TrackerChange{Field: c.Field, From: c.From, To: c.To})
		}
		out = append(out, en)
	}
	return out
}

func (s *Server) GetTrackerTimeline(ctx context.Context, req GetTrackerTimelineRequestObject) (GetTrackerTimelineResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return GetTrackerTimeline403Response{}, nil
	}
	tl, err := s.tracker.Timeline(ctx, actor.ID, req.Number)
	if errors.Is(err, tracker.ErrNotFound) {
		return GetTrackerTimeline404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return GetTrackerTimeline200JSONResponse(trackerTimelineOut(tl)), nil
}

func (s *Server) AddTrackerComment(ctx context.Context, req AddTrackerCommentRequestObject) (AddTrackerCommentResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return AddTrackerComment403Response{}, nil
	}
	if req.Body == nil {
		return AddTrackerComment400JSONResponse{Message: "Send the comment."}, nil
	}
	tl, err := s.tracker.AddComment(ctx, actor, req.Number, req.Body.Body)
	if errors.Is(err, tracker.ErrNotFound) {
		return AddTrackerComment404Response{}, nil
	} else if e, ok := trackerRefusal(err); ok {
		return AddTrackerComment400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return AddTrackerComment201JSONResponse(trackerTimelineOut(tl)), nil
}

func (s *Server) UpdateTrackerComment(ctx context.Context, req UpdateTrackerCommentRequestObject) (UpdateTrackerCommentResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return UpdateTrackerComment403JSONResponse{Message: "Only a super user can do this."}, nil
	}
	if req.Body == nil {
		return UpdateTrackerComment400JSONResponse{Message: "Send the comment."}, nil
	}
	tl, err := s.tracker.EditComment(ctx, actor, req.Number, uuid.UUID(req.CommentId), req.Body.Body)
	var r *tracker.Refusal
	switch {
	case errors.Is(err, tracker.ErrNotFound):
		return UpdateTrackerComment404Response{}, nil
	case errors.As(err, &r) && r.Status == http.StatusForbidden:
		return UpdateTrackerComment403JSONResponse{Message: r.Message}, nil
	}
	if e, ok := trackerRefusal(err); ok {
		return UpdateTrackerComment400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateTrackerComment200JSONResponse(trackerTimelineOut(tl)), nil
}

func trackerEmailSettingsOut(v tracker.EmailSettings) TrackerEmailSettings {
	return TrackerEmailSettings{EmailsEnabled: v.NewItems || v.NewComments, NewItems: v.NewItems, NewComments: v.NewComments}
}

func (s *Server) GetTrackerEmailSettings(ctx context.Context, _ GetTrackerEmailSettingsRequestObject) (GetTrackerEmailSettingsResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return GetTrackerEmailSettings403Response{}, nil
	}
	v, err := s.tracker.Emails(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	return GetTrackerEmailSettings200JSONResponse(trackerEmailSettingsOut(v)), nil
}

// UpdateTrackerEmailSettings: emailsEnabled sets both kinds; newItems and newComments set one
// kind each and win over emailsEnabled. A kind that the body does not name keeps its value.
func (s *Server) UpdateTrackerEmailSettings(ctx context.Context, req UpdateTrackerEmailSettingsRequestObject) (UpdateTrackerEmailSettingsResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return UpdateTrackerEmailSettings403Response{}, nil
	}
	b := req.Body
	if b == nil || (b.EmailsEnabled == nil && b.NewItems == nil && b.NewComments == nil) {
		return UpdateTrackerEmailSettings400JSONResponse{Message: "Send the setting.", Field: fieldPtr("emailsEnabled")}, nil
	}
	want, err := s.tracker.Emails(ctx, actor.ID)
	if err != nil {
		return nil, err
	}
	if b.EmailsEnabled != nil {
		want = tracker.EmailSettings{NewItems: *b.EmailsEnabled, NewComments: *b.EmailsEnabled}
	}
	if b.NewItems != nil {
		want.NewItems = *b.NewItems
	}
	if b.NewComments != nil {
		want.NewComments = *b.NewComments
	}
	v, err := s.tracker.SetEmailSettings(ctx, actor, want)
	if e, ok := trackerRefusal(err); ok {
		return UpdateTrackerEmailSettings400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateTrackerEmailSettings200JSONResponse(trackerEmailSettingsOut(v)), nil
}

// UnsubscribeTrackerEmails is the unsubscribe link of one tracker email. No session and no
// key: the token is the proof.
func (s *Server) UnsubscribeTrackerEmails(ctx context.Context, req UnsubscribeTrackerEmailsRequestObject) (UnsubscribeTrackerEmailsResponseObject, error) {
	kind, err := s.tracker.Unsubscribe(ctx, req.Params.Token)
	if errors.Is(err, tracker.ErrNotFound) {
		return UnsubscribeTrackerEmails404JSONResponse{Message: "This unsubscribe link does not work. It is older than one year, or it is not complete. Change your email settings in the tracker."}, nil
	} else if err != nil {
		return nil, err
	}
	return UnsubscribeTrackerEmails200JSONResponse{Kind: TrackerEmailUnsubscribedKind(kind)}, nil
}

// ---------- attachments (#304) ----------

// trackerContentType is the type that the API shows: the stored text type without its charset.
func trackerContentType(stored string) TrackerAttachmentContentType {
	if strings.HasPrefix(stored, "text/plain") {
		return Textplain
	}
	return TrackerAttachmentContentType(stored)
}

func trackerAttachmentsOut(in []gen.TrackerAttachment) []TrackerAttachment {
	out := make([]TrackerAttachment, 0, len(in))
	for _, f := range in {
		a := TrackerAttachment{Id: f.ID, Filename: f.Filename, ContentType: trackerContentType(f.ContentType),
			SizeBytes: f.SizeBytes, UploaderName: f.UploaderName, CreatedAt: f.CreatedAt.Time}
		if f.CommentID.Valid {
			id := uuid.UUID(f.CommentID.Bytes)
			a.CommentId = &id
		}
		out = append(out, a)
	}
	return out
}

// AddTrackerAttachment and DownloadTrackerAttachment satisfy the generated interface but are
// NOT mounted: handleAddTrackerAttachment (multipart) and handleTrackerAttachmentFile (a
// stream) win in router.go, as for the compliance evidence.
func (s *Server) AddTrackerAttachment(_ context.Context, _ AddTrackerAttachmentRequestObject) (AddTrackerAttachmentResponseObject, error) {
	return AddTrackerAttachment403Response{}, nil
}

func (s *Server) DownloadTrackerAttachment(_ context.Context, _ DownloadTrackerAttachmentRequestObject) (DownloadTrackerAttachmentResponseObject, error) {
	return DownloadTrackerAttachment404Response{}, nil
}

// trackerNumber reads the number of the item from the path. false when it is not a number.
func trackerNumber(r *http.Request) (int32, bool) {
	n, err := strconv.ParseInt(chi.URLParam(r, "number"), 10, 32)
	return int32(n), err == nil && n >= 1
}

// handleAddTrackerAttachment (RequireSuperAdmin) reads the multipart form: one `file` of at
// most 25 MB and an optional `commentId`.
func (s *Server) handleAddTrackerAttachment(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.trackerActor(r.Context())
	if !ok {
		writeAPIError(w, http.StatusForbidden, "Only a super user can do this.")
		return
	}
	number, ok := trackerNumber(r)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "There is no such item.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, tracker.AttachmentMaxBytes+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil { // #nosec G120 -- the body is capped by MaxBytesReader above
		if tooLarge(err) {
			writeAPIErrorField(w, http.StatusRequestEntityTooLarge, "The file is larger than 25 MB.", "file")
			return
		}
		writeAPIErrorField(w, http.StatusBadRequest, "The form could not be read. Please try again.", "file")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	in := tracker.AttachmentInput{}
	if v := strings.TrimSpace(r.FormValue("commentId")); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			writeAPIErrorField(w, http.StatusBadRequest, "The comment is not valid.", "commentId")
			return
		}
		in.CommentID = &id
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Choose a file.", "file")
		return
	}
	in.Filename = hdr.Filename
	in.File, err = io.ReadAll(io.LimitReader(f, tracker.AttachmentMaxBytes+1))
	_ = f.Close()
	if err != nil {
		writeAPIErrorField(w, http.StatusBadRequest, "The file could not be read. Please try again.", "file")
		return
	}
	it, err := s.tracker.AddAttachment(r.Context(), actor, number, in)
	if errors.Is(err, tracker.ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "There is no such item or comment.")
		return
	} else if e, ok := trackerRefusal(err); ok {
		writeJSON(w, http.StatusBadRequest, e)
		return
	} else if err != nil {
		slog.ErrorContext(r.Context(), "tracker: add file", "item", number, "err", err)
		writeAPIError(w, http.StatusInternalServerError, "The file could not be saved. Please try again.")
		return
	}
	writeJSON(w, http.StatusCreated, trackerItemOut(it))
}

// handleTrackerAttachmentFile (RequireSuperAdmin) streams a file. The type is the one the
// server found at the upload, and nosniff stops the browser from guessing another.
func (s *Server) handleTrackerAttachmentFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.trackerActor(r.Context()); !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	number, ok := trackerNumber(r)
	id, err := uuid.Parse(chi.URLParam(r, "attachmentId"))
	if !ok || err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	row, rc, err := s.tracker.OpenAttachment(r.Context(), number, id)
	if errors.Is(err, tracker.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	} else if err != nil {
		slog.ErrorContext(r.Context(), "tracker: open file", "attachment", id, "err", err)
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", row.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": row.Filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(row.SizeBytes, 10))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := io.Copy(w, rc); err != nil {
		slog.WarnContext(r.Context(), "tracker: file stream stopped", "attachment", id, "err", err)
	}
}

func (s *Server) RemoveTrackerAttachment(ctx context.Context, req RemoveTrackerAttachmentRequestObject) (RemoveTrackerAttachmentResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return RemoveTrackerAttachment403Response{}, nil
	}
	it, err := s.tracker.RemoveAttachment(ctx, actor, req.Number, uuid.UUID(req.AttachmentId))
	if errors.Is(err, tracker.ErrNotFound) {
		return RemoveTrackerAttachment404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return RemoveTrackerAttachment200JSONResponse(trackerItemOut(it)), nil
}
