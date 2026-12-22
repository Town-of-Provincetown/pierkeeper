package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

func trackerSourceItemsOut(in []gen.ListTrackerSourceItemsForGitHubIssueRow) []TrackerSourceItem {
	out := make([]TrackerSourceItem, 0, len(in))
	for _, s := range in {
		out = append(out, TrackerSourceItem{
			Number:       s.Number,
			Kind:         TrackerKind(s.Kind),
			Title:        s.Title,
			Status:       TrackerStatus(s.Status),
			Source:       TrackerSource(s.Source),
			ReporterName: s.ReporterName,
			CreatedAt:    s.CreatedAt.Time,
		})
	}
	return out
}

func trackerLinkedGitHubIssuesOut(in []tracker.LinkedGitHubIssue) []TrackerLinkedGitHubIssue {
	out := make([]TrackerLinkedGitHubIssue, 0, len(in))
	for _, gi := range in {
		assignees := gi.Assignees
		if assignees == nil {
			assignees = []string{}
		}
		item := TrackerLinkedGitHubIssue{
			GithubIssueNumber: gi.GithubIssueNumber,
			Url:               gi.URL,
			InMirror:          gi.InMirror,
			TrackerNumber:     gi.TrackerNumber,
			Title:             gi.Title,
			Priority:          trackerPriority(gi.Priority),
			Assignees:         assignees,
			PullRequests:      trackerPullRequestsOut(gi.PullRequests),
			CreatedAt:         gi.CreatedAt,
			UpdatedAt:         gi.UpdatedAt,
		}
		if gi.Status != nil {
			st := TrackerStatus(*gi.Status)
			item.Status = &st
		}
		if gi.GithubState != nil {
			gs := TrackerGitHubState(*gi.GithubState)
			item.GithubState = &gs
		}
		out = append(out, item)
	}
	return out
}

func trackerPullRequestsOut(in []gen.TrackerGithubPullRequest) []TrackerGitHubPullRequest {
	out := make([]TrackerGitHubPullRequest, 0, len(in))
	for _, pr := range in {
		linked := pr.LinkedIssueNumbers
		if linked == nil {
			linked = []int32{}
		}
		out = append(out, TrackerGitHubPullRequest{
			Number:             pr.Number,
			Title:              pr.Title,
			State:              TrackerGitHubPullRequestState(pr.State),
			Draft:              pr.Draft,
			HeadRef:            pr.HeadRef,
			BaseRef:            pr.BaseRef,
			AuthorLogin:        pr.AuthorLogin,
			Url:                pr.Url,
			LinkedIssueNumbers: linked,
			CreatedAt:          pr.CreatedAt.Time,
			UpdatedAt:          pr.UpdatedAt.Time,
			MergedAt:           tsPtr(pr.MergedAt),
			ClosedAt:           tsPtr(pr.ClosedAt),
		})
	}
	return out
}

func trackerRefusalStatus(err error) (int, ErrorResponse, bool) {
	var r *tracker.Refusal
	if !errors.As(err, &r) {
		return 0, ErrorResponse{}, false
	}
	e := ErrorResponse{Message: r.Message}
	if r.Field != "" {
		e.Field = &r.Field
	}
	status := r.Status
	if status == 0 {
		status = http.StatusBadRequest
	}
	return status, e, true
}

func (s *Server) GetTrackerGithubStatus(ctx context.Context, _ GetTrackerGithubStatusRequestObject) (GetTrackerGithubStatusResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return GetTrackerGithubStatus403Response{}, nil
	}
	st, err := s.tracker.GitHubStatus(ctx, s.githubWebhookSecret != "")
	if err != nil {
		return nil, err
	}
	return GetTrackerGithubStatus200JSONResponse{
		Configured:        st.Configured,
		ReadOnly:          st.ReadOnly,
		WebhookConfigured: st.WebhookConfigured,
		Repo:              st.Repo,
		LastSyncedAt:      st.LastSyncedAt,
		IssuesSynced:      st.IssuesSynced,
		PrsSynced:         st.PRsSynced,
	}, nil
}

func (s *Server) SyncTrackerGithub(ctx context.Context, _ SyncTrackerGithubRequestObject) (SyncTrackerGithubResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return SyncTrackerGithub403Response{}, nil
	}
	res, err := s.tracker.SyncGitHub(ctx, actor)
	if status, e, ok := trackerRefusalStatus(err); ok {
		switch status {
		case http.StatusServiceUnavailable:
			return SyncTrackerGithub503JSONResponse(e), nil
		default:
			return SyncTrackerGithub502JSONResponse(e), nil
		}
	} else if err != nil {
		return nil, err
	}
	return SyncTrackerGithub200JSONResponse{
		IssuesAdded:   res.IssuesAdded,
		IssuesUpdated: res.IssuesUpdated,
		PrsSynced:     res.PRsSynced,
		SyncedAt:      res.SyncedAt,
	}, nil
}

func (s *Server) ListTrackerGithubPullRequests(ctx context.Context, req ListTrackerGithubPullRequestsRequestObject) (ListTrackerGithubPullRequestsResponseObject, error) {
	if _, ok := s.trackerActor(ctx); !ok {
		return ListTrackerGithubPullRequests403Response{}, nil
	}
	prs, err := s.tracker.ListGitHubPullRequests(ctx, statusParam(req.Params.State), req.Params.Base)
	if e, ok := trackerRefusal(err); ok {
		return ListTrackerGithubPullRequests400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return ListTrackerGithubPullRequests200JSONResponse(trackerPullRequestsOut(prs)), nil
}

func (s *Server) MoveTrackerItemColumn(ctx context.Context, req MoveTrackerItemColumnRequestObject) (MoveTrackerItemColumnResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return MoveTrackerItemColumn403Response{}, nil
	}
	if req.Body == nil {
		return MoveTrackerItemColumn400JSONResponse{Message: "Choose a column."}, nil
	}
	it, err := s.tracker.MoveColumn(ctx, actor, req.Number, string(req.Body.Status))
	if errors.Is(err, tracker.ErrNotFound) {
		return MoveTrackerItemColumn404Response{}, nil
	}
	if status, e, ok := trackerRefusalStatus(err); ok {
		switch status {
		case http.StatusServiceUnavailable:
			return MoveTrackerItemColumn503JSONResponse(e), nil
		case http.StatusBadGateway:
			return MoveTrackerItemColumn502JSONResponse(e), nil
		default:
			return MoveTrackerItemColumn400JSONResponse(e), nil
		}
	} else if err != nil {
		return nil, err
	}
	return MoveTrackerItemColumn200JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) CreateTrackerItemGithubIssue(ctx context.Context, req CreateTrackerItemGithubIssueRequestObject) (CreateTrackerItemGithubIssueResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return CreateTrackerItemGithubIssue403Response{}, nil
	}
	it, err := s.tracker.CreateGitHubIssue(ctx, actor, req.Number)
	if errors.Is(err, tracker.ErrNotFound) {
		return CreateTrackerItemGithubIssue404Response{}, nil
	}
	if status, e, ok := trackerRefusalStatus(err); ok {
		switch status {
		case http.StatusServiceUnavailable:
			return CreateTrackerItemGithubIssue503JSONResponse(e), nil
		case http.StatusBadGateway:
			return CreateTrackerItemGithubIssue502JSONResponse(e), nil
		default:
			return CreateTrackerItemGithubIssue400JSONResponse(e), nil
		}
	} else if err != nil {
		return nil, err
	}
	return CreateTrackerItemGithubIssue201JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) LinkTrackerItemGithubIssue(ctx context.Context, req LinkTrackerItemGithubIssueRequestObject) (LinkTrackerItemGithubIssueResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return LinkTrackerItemGithubIssue403Response{}, nil
	}
	if req.Body == nil {
		return LinkTrackerItemGithubIssue400JSONResponse{Message: "Enter a GitHub issue number."}, nil
	}
	it, err := s.tracker.LinkGitHubIssue(ctx, actor, req.Number, req.Body.GithubIssueNumber)
	if errors.Is(err, tracker.ErrNotFound) {
		return LinkTrackerItemGithubIssue404Response{}, nil
	}
	if status, e, ok := trackerRefusalStatus(err); ok {
		if status == http.StatusBadGateway {
			return LinkTrackerItemGithubIssue502JSONResponse(e), nil
		}
		return LinkTrackerItemGithubIssue400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	return LinkTrackerItemGithubIssue200JSONResponse(trackerItemOut(it)), nil
}

func (s *Server) UnlinkTrackerItemGithubIssue(ctx context.Context, req UnlinkTrackerItemGithubIssueRequestObject) (UnlinkTrackerItemGithubIssueResponseObject, error) {
	actor, ok := s.trackerActor(ctx)
	if !ok {
		return UnlinkTrackerItemGithubIssue403Response{}, nil
	}
	it, err := s.tracker.UnlinkGitHubIssue(ctx, actor, req.Number, req.IssueNumber)
	if errors.Is(err, tracker.ErrNotFound) {
		return UnlinkTrackerItemGithubIssue404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return UnlinkTrackerItemGithubIssue200JSONResponse(trackerItemOut(it)), nil
}

// handleGitHubWebhook verifies X-Hub-Signature-256 and updates the tracker mirror on issues and
// pull_request events (#353). Hand-mounted under /api/v1/webhooks/ (CSRF-exempt and host-exempt).
func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	if s.githubWebhookSecret == "" || s.tracker == nil {
		http.Error(w, "github webhook not configured", http.StatusServiceUnavailable)
		return
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
	if err != nil {
		http.Error(w, "bad payload", http.StatusBadRequest)
		return
	}
	if !tracker.VerifyGitHubSignature(s.githubWebhookSecret, payload, r.Header.Get("X-Hub-Signature-256")) {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	switch r.Header.Get("X-GitHub-Event") {
	case "ping":
		w.WriteHeader(http.StatusOK)
	case "projects_v2_item":
		var ev struct {
			Action string `json:"action"`
			Item   struct {
				ID          string `json:"node_id"`
				ContentType string `json:"content_type"`
			} `json:"projects_v2_item"`
		}
		if err := json.Unmarshal(payload, &ev); err == nil && (ev.Action == "edited" || ev.Action == "created" || ev.Action == "restored") && ev.Item.ID != "" && ev.Item.ContentType == "Issue" {
			if err := s.tracker.HandleProjectWebhook(r.Context(), ev.Item.ID); err != nil {
				slog.ErrorContext(r.Context(), "github webhook: project item", "err", err)
				http.Error(w, "record failed", http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	case "issues":
		var ev struct {
			Action     string              `json:"action"`
			Issue      tracker.GitHubIssue `json:"issue"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(payload, &ev); err != nil || ev.Issue.Number <= 0 {
			w.WriteHeader(http.StatusOK)
			return
		}
		if err := s.tracker.HandleGitHubIssueWebhook(r.Context(), ev.Repository.FullName, ev.Action, ev.Issue); err != nil {
			slog.ErrorContext(r.Context(), "github webhook: issues", "issue", ev.Issue.Number, "err", err)
			http.Error(w, "record failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	case "pull_request":
		var ev struct {
			Action      string                    `json:"action"`
			PullRequest tracker.GitHubPullRequest `json:"pull_request"`
			Repository  struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(payload, &ev); err != nil || ev.PullRequest.Number <= 0 {
			w.WriteHeader(http.StatusOK)
			return
		}
		if err := s.tracker.HandleGitHubPRWebhook(r.Context(), ev.Repository.FullName, ev.Action, ev.PullRequest); err != nil {
			slog.ErrorContext(r.Context(), "github webhook: pull_request", "pr", ev.PullRequest.Number, "err", err)
			http.Error(w, "record failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusOK)
	}
}
