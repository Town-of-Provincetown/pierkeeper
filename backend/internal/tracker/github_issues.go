package tracker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// LinkedGitHubIssue is a GitHub issue created from or linked to a tracker idea/feedback item (#354),
// enriched with live progress from the GitHub mirror.
type LinkedGitHubIssue struct {
	GithubIssueNumber int32
	URL               string
	InMirror          bool
	TrackerNumber     *int32
	Title             *string
	Status            *string
	GithubState       *string
	Priority          *string
	Assignees         []string
	PullRequests      []gen.TrackerGithubPullRequest
	CreatedAt         time.Time
	UpdatedAt         *time.Time
}

// FormatGitHubIssueBody writes the item in the short form used by GitHub Issues. The repository
// is public, so the body never names the person who filed the item. The tracker number leads a
// super user back to the sender.
func FormatGitHubIssueBody(it Item) string {
	r := it.GetTrackerItemByNumberRow
	var b strings.Builder
	if r.Kind == "bug" {
		b.WriteString("## What happened\n\n")
		b.WriteString(r.WhatHappened)
		if r.WhatShouldHaveHappened != "" {
			b.WriteString("\n\n## What should have happened\n\n")
			b.WriteString(r.WhatShouldHaveHappened)
		}
		if r.StepsToRecreate != "" {
			b.WriteString("\n\n## Steps to recreate\n\n")
			b.WriteString(r.StepsToRecreate)
		}
	} else {
		b.WriteString("## What it does\n\n")
		b.WriteString(r.WhatItDoes)
		if r.HowItDoesIt != "" {
			b.WriteString("\n\n## How it does it\n\n")
			b.WriteString(r.HowItDoesIt)
		}
	}

	var meta []string
	meta = append(meta, fmt.Sprintf("Tracker item #%d", r.Number))
	if r.MunicipalityName != nil && *r.MunicipalityName != "" {
		meta = append(meta, "Municipality: "+*r.MunicipalityName)
	}
	if r.PageUrl != "" {
		meta = append(meta, "Page: "+r.PageUrl)
	}
	b.WriteString("\n\n---\n\n")
	b.WriteString(strings.Join(meta, " · "))
	return b.String()
}

// FormatGitHubIssueLabels chooses the GitHub labels for a new issue created from an item.
func FormatGitHubIssueLabels(it Item) []string {
	r := it.GetTrackerItemByNumberRow
	var labels []string
	if r.Kind == "bug" {
		labels = append(labels, "bug")
	} else {
		labels = append(labels, "enhancement")
	}
	if r.Priority != nil && *r.Priority != "" {
		labels = append(labels, *r.Priority)
	}
	labels = append(labels, r.Areas...)
	return labels
}

func (s *Service) githubIssueURL(issueNumber int32) string {
	return fmt.Sprintf("https://github.com/%s/issues/%d", s.effectiveRepo(), issueNumber)
}

func (s *Service) readGitHubIssues(ctx context.Context, q *gen.Queries, itemID uuid.UUID) ([]LinkedGitHubIssue, error) {
	rows, err := q.ListTrackerItemGitHubIssues(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return []LinkedGitHubIssue{}, nil
	}
	nums := make([]int32, 0, len(rows))
	for _, r := range rows {
		nums = append(nums, r.GithubIssueNumber)
	}
	prs, err := q.ListTrackerGitHubPullRequestsForIssues(ctx, nums)
	if err != nil {
		return nil, err
	}
	byIssue := map[int32][]gen.TrackerGithubPullRequest{}
	for _, pr := range prs {
		for _, n := range pr.LinkedIssueNumbers {
			byIssue[n] = append(byIssue[n], pr)
		}
	}
	out := make([]LinkedGitHubIssue, 0, len(rows))
	for _, r := range rows {
		url := s.githubIssueURL(r.GithubIssueNumber)
		if r.MirrorGithubUrl != nil && *r.MirrorGithubUrl != "" {
			url = *r.MirrorGithubUrl
		}
		assignees := r.MirrorGithubAssignees
		if assignees == nil {
			assignees = []string{}
		}
		linkedPRs := byIssue[r.GithubIssueNumber]
		if linkedPRs == nil {
			linkedPRs = []gen.TrackerGithubPullRequest{}
		}
		li := LinkedGitHubIssue{
			GithubIssueNumber: r.GithubIssueNumber,
			URL:               url,
			InMirror:          r.MirrorNumber != nil,
			TrackerNumber:     r.MirrorNumber,
			Title:             r.MirrorTitle,
			Status:            r.MirrorStatus,
			GithubState:       r.MirrorGithubState,
			Priority:          r.MirrorPriority,
			Assignees:         assignees,
			PullRequests:      linkedPRs,
			CreatedAt:         r.CreatedAt.Time,
		}
		if r.MirrorUpdatedAt.Valid {
			t := r.MirrorUpdatedAt.Time
			li.UpdatedAt = &t
		}
		out = append(out, li)
	}
	return out, nil
}

// CreateGitHubIssue creates a GitHub issue from an idea or feedback item and links it (#354).
func (s *Service) CreateGitHubIssue(ctx context.Context, a Actor, number int32) (Item, error) {
	it, err := s.Get(ctx, number)
	if err != nil {
		return Item{}, err
	}
	if it.Source == "github" {
		return Item{}, bad("status", "This item is already a GitHub issue.")
	}
	if s.gh == nil {
		return Item{}, &Refusal{Status: http.StatusServiceUnavailable, Message: "GitHub is not configured on this server."}
	}
	if s.publicGitHub() != nil {
		return Item{}, &Refusal{Status: http.StatusServiceUnavailable, Message: gitHubReadOnlyMessage}
	}

	formattedBody := FormatGitHubIssueBody(it)
	created, err := s.gh.CreateIssue(ctx, it.Title, formattedBody, FormatGitHubIssueLabels(it))
	if err != nil {
		slog.ErrorContext(ctx, "tracker: create github issue", "item", number, "err", err)
		return Item{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not create the issue. Please try again."}
	}
	status := it.Status
	if !slices.Contains(BoardColumns, status) {
		status = "backlog"
	}
	projectErr := s.gh.SetProjectStatus(ctx, created.Number, "", status)
	if projectErr == nil {
		created.Project = ProjectStatus{Status: status, At: created.CreatedAt}
	}
	if created.Body == nil && formattedBody != "" {
		created.Body = &formattedBody
	}
	repo := s.effectiveRepo()
	issueURL := strings.TrimSpace(created.HTMLURL)
	if issueURL == "" {
		issueURL = s.githubIssueURL(created.Number)
	}

	var out Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		locked, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		mirrorRow, _, _, err := s.upsertGitHubIssue(ctx, q, repo, created, issueRead{})
		if err != nil {
			return err
		}
		if err := backfillGitHubTransitions(ctx, q, repo, mirrorRow.ID, created, nil); err != nil {
			return err
		}
		if _, err := q.InsertTrackerItemGitHubIssue(ctx, gen.InsertTrackerItemGitHubIssueParams{
			ItemID:            locked.ID,
			GithubIssueNumber: created.Number,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := audit(ctx, q, a, "tracker.item.github_issue.create", map[string]any{
			"item": locked.ID, "number": locked.Number, "githubIssue": created.Number, "url": issueURL,
		}); err != nil {
			return err
		}
		if err := event(ctx, q, a, locked.ID, "github_issue_created", []Change{{
			Field: "githubIssue", To: issueURL,
		}}); err != nil {
			return err
		}
		if projectErr == nil && !Closed(locked.Status) {
			mirror, err := q.GetTrackerItemByGithubIssue(ctx, &created.Number)
			if err != nil {
				return err
			}
			if mirror.ID != locked.ID {
				if err := closeAsDuplicate(ctx, q, a, locked, mirror); err != nil {
					return err
				}
			}
		} else if err := q.TouchTrackerItem(ctx, locked.ID); err != nil {
			return err
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	if err == nil && projectErr != nil {
		slog.ErrorContext(ctx, "tracker: attach created issue to project", "issue", created.Number, "err", projectErr)
		return Item{}, &Refusal{Status: http.StatusBadGateway, Field: "projectStatus", Message: fmt.Sprintf("Created and linked GitHub issue #%d. Set its status in project 3, then sync. Do not create another issue.", created.Number)}
	}
	return out, err
}

// closeAsDuplicate marks an open local item as a duplicate of its new GitHub mirror item.
func closeAsDuplicate(ctx context.Context, q *gen.Queries, a Actor, locked, mirror gen.TrackerItem) error {
	next := gen.UpdateTrackerItemParams{
		ID:                     locked.ID,
		Kind:                   locked.Kind,
		Title:                  locked.Title,
		WhatItDoes:             locked.WhatItDoes,
		HowItDoesIt:            locked.HowItDoesIt,
		WhatHappened:           locked.WhatHappened,
		WhatShouldHaveHappened: locked.WhatShouldHaveHappened,
		StepsToRecreate:        locked.StepsToRecreate,
		Status:                 "duplicate",
		DuplicateOfID:          pgtype.UUID{Bytes: mirror.ID, Valid: true},
		Priority:               locked.Priority,
		Areas:                  locked.Areas,
		Verified:               locked.Verified,
		PartlyBuilt:            locked.PartlyBuilt,
		TenantID:               locked.TenantID,
		PageUrl:                locked.PageUrl,
	}
	updated, err := q.UpdateTrackerItem(ctx, next)
	if err != nil {
		return err
	}
	if err := recordLiveTransition(ctx, q, locked, updated.UpdatedAt, next.Status, next.Priority); err != nil {
		return err
	}
	if err := audit(ctx, q, a, "tracker.item.update", map[string]any{
		"item": locked.ID, "number": locked.Number, "changes": diff(locked, next),
	}); err != nil {
		return err
	}
	return event(ctx, q, a, locked.ID, "changed", []Change{
		{Field: "status", From: locked.Status, To: "duplicate"},
		{Field: "duplicateOf", From: "", To: strconv.Itoa(int(mirror.Number))},
	})
}

// LinkGitHubIssue links an existing GitHub issue by number to an idea or feedback item (#354).
func (s *Service) LinkGitHubIssue(ctx context.Context, a Actor, number, issueNumber int32) (Item, error) {
	if issueNumber < 1 {
		return Item{}, bad("githubIssueNumber", "Enter a GitHub issue number.")
	}
	it, err := s.Get(ctx, number)
	if err != nil {
		return Item{}, err
	}
	if it.Source == "github" {
		return Item{}, bad("githubIssueNumber", "GitHub issues cannot link other GitHub issues here.")
	}

	var fetched *GitHubIssue
	var fetchedEvents []GitHubIssueEvent
	_, err = s.store.Queries().GetTrackerItemByGithubIssue(ctx, &issueNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		if s.gh == nil {
			return Item{}, bad("githubIssueNumber", fmt.Sprintf("GitHub issue #%d is not in the tracker mirror.", issueNumber))
		}
		ghIssue, found, err := s.gh.GetIssue(ctx, issueNumber)
		if err != nil {
			slog.ErrorContext(ctx, "tracker: lookup github issue", "issue", issueNumber, "err", err)
			return Item{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not look up that issue. Please try again."}
		}
		if !found {
			return Item{}, bad("githubIssueNumber", fmt.Sprintf("There is no GitHub issue #%d.", issueNumber))
		}
		evs, err := s.gh.ListIssueEvents(ctx, issueNumber)
		if err != nil {
			slog.ErrorContext(ctx, "tracker: lookup github issue events", "issue", issueNumber, "err", err)
			return Item{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not look up that issue. Please try again."}
		}
		fetched = &ghIssue
		fetchedEvents = evs
	} else if err != nil {
		return Item{}, err
	}

	repo := s.effectiveRepo()
	issueURL := s.githubIssueURL(issueNumber)
	if fetched != nil && strings.TrimSpace(fetched.HTMLURL) != "" {
		issueURL = strings.TrimSpace(fetched.HTMLURL)
	}

	var out Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		locked, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if fetched != nil {
			mirrorRow, _, _, err := s.upsertGitHubIssue(ctx, q, repo, *fetched, issueRead{})
			if err != nil {
				return err
			}
			if err := backfillGitHubTransitions(ctx, q, repo, mirrorRow.ID, *fetched, fetchedEvents); err != nil {
				return err
			}
		}
		_, err = q.InsertTrackerItemGitHubIssue(ctx, gen.InsertTrackerItemGitHubIssueParams{
			ItemID:            locked.ID,
			GithubIssueNumber: issueNumber,
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows): // already linked: nothing to write
		case err != nil:
			return err
		default:
			if err := q.TouchTrackerItem(ctx, locked.ID); err != nil {
				return err
			}
			if err := audit(ctx, q, a, "tracker.item.github_issue.link", map[string]any{
				"item": locked.ID, "number": locked.Number, "githubIssue": issueNumber, "url": issueURL,
			}); err != nil {
				return err
			}
			if err := event(ctx, q, a, locked.ID, "github_issue_linked", []Change{{
				Field: "githubIssue", To: issueURL,
			}}); err != nil {
				return err
			}
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}

// UnlinkGitHubIssue removes a linked GitHub issue from a tracker item (#354).
func (s *Service) UnlinkGitHubIssue(ctx context.Context, a Actor, number, issueNumber int32) (Item, error) {
	if issueNumber < 1 {
		return Item{}, ErrNotFound
	}
	var out Item
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		locked, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err := q.DeleteTrackerItemGitHubIssue(ctx, gen.DeleteTrackerItemGitHubIssueParams{
			ItemID:            locked.ID,
			GithubIssueNumber: issueNumber,
		}); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		issueURL := s.githubIssueURL(issueNumber)
		if err := q.TouchTrackerItem(ctx, locked.ID); err != nil {
			return err
		}
		if err := audit(ctx, q, a, "tracker.item.github_issue.unlink", map[string]any{
			"item": locked.ID, "number": locked.Number, "githubIssue": issueNumber, "url": issueURL,
		}); err != nil {
			return err
		}
		if err := event(ctx, q, a, locked.ID, "github_issue_unlinked", []Change{{
			Field: "githubIssue", From: issueURL,
		}}); err != nil {
			return err
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}
