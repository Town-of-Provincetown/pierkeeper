package tracker

// GitHub issue types and FromGitHub conversion helpers (#334). The GitHub mirror (#353)
// syncs issues directly, so these types and conversion helpers remain for mirror and import compatibility.

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// GitHubIssue is the part of a GitHub issue that the import and the mirror read (the REST API).
type GitHubIssue struct {
	Project     ProjectStatus   `json:"-"`
	Number      int32           `json:"number"`
	Title       string          `json:"title"`
	Body        *string         `json:"body"`
	State       string          `json:"state"`
	StateReason *string         `json:"state_reason,omitempty"`
	User        GitHubUser      `json:"user"`
	Assignees   []GitHubUser    `json:"assignees"`
	Labels      []GitHubLabel   `json:"labels"`
	HTMLURL     string          `json:"html_url"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	ClosedAt    *time.Time      `json:"closed_at"`
	PullRequest *map[string]any `json:"pull_request,omitempty"`
}

// GitHubIssueEvent is one label or state event of a GitHub issue.
type GitHubIssueEvent struct {
	ID          int64        `json:"id"`
	Event       string       `json:"event"`
	CreatedAt   time.Time    `json:"created_at"`
	Label       *GitHubLabel `json:"label,omitempty"`
	StateReason *string      `json:"state_reason,omitempty"`
}

// GitHubUser is the author of an issue or a comment.
type GitHubUser struct {
	Login string `json:"login"`
}

// GitHubLabel is one label of an issue.
type GitHubLabel struct {
	Name string `json:"name"`
}

// GitHubComment is one comment of an issue.
type GitHubComment struct {
	ID        int64      `json:"id"`
	Body      string     `json:"body"`
	User      GitHubUser `json:"user"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// GitHub labels describe the issue. Only the project sets the workflow status.
func parseGitHubIssueLabels(labels []GitHubLabel) (kind string, priority *string, areas []string, verified bool) {
	kind = "feature"
	areas = []string{}
	for _, l := range labels {
		name := strings.TrimSpace(l.Name)
		switch {
		case name == "bug":
			kind = "bug"
		case name == "verified":
			verified = true
		case slices.Contains(Priorities, name):
			p := name
			priority = &p
		case slices.Contains(Areas, name) && !slices.Contains(areas, name):
			areas = append(areas, name)
		}
	}
	orderedAreas := make([]string, 0, len(areas))
	for _, a := range Areas {
		if slices.Contains(areas, a) {
			orderedAreas = append(orderedAreas, a)
		}
	}
	areas = orderedAreas
	return
}

// GitHubItemKey is the key of the item of a GitHub issue in an import file.
func GitHubItemKey(repo string, number int32) string {
	return fmt.Sprintf("github:%s#%d", repo, number)
}

// FromGitHub makes an import file from the open issues of repo ("owner/name") and their
// comments (by issue number). Use the project status when available.
func FromGitHub(repo string, issues []GitHubIssue, comments map[int32][]GitHubComment, now time.Time) ExportFile {
	out := ExportFile{
		Format: ExportFormat, Version: ExportVersion, ExportedAt: now.UTC(),
		Instance: ExportInstance{ID: "github:" + repo, Name: "GitHub " + repo},
	}
	for _, is := range issues {
		if is.PullRequest != nil {
			continue
		}
		kind, priority, areas, verified := parseGitHubIssueLabels(is.Labels)
		status := is.Project.Status
		if !slices.Contains(BoardColumns, status) {
			status = "backlog"
		}
		it := ExportItem{
			Key:   GitHubItemKey(repo, is.Number),
			Label: fmt.Sprintf("GitHub issue %d", is.Number), Number: is.Number,
			Kind: kind, Title: cut(strings.TrimSpace(is.Title), MaxTitle), Status: status,
			Priority: priority, Areas: areas, Verified: verified,
			ReporterName: is.User.Login, CreatedAt: is.CreatedAt.UTC(),
			Links: []ExportLink{}, Comments: []ExportComment{},
		}
		n := is.Number
		it.GithubIssueNumber = &n
		if it.Title == "" {
			it.Title = fmt.Sprintf("GitHub issue %d", is.Number)
		}
		body := ""
		if is.Body != nil {
			body = strings.TrimSpace(*is.Body)
		}
		if body == "" {
			body = "(The GitHub issue has no text.)"
		}
		body = cut(body, MaxText)
		if it.Kind == "bug" {
			it.WhatHappened = body
		} else {
			it.WhatItDoes = body
		}
		for _, c := range comments[is.Number] {
			text := strings.TrimSpace(c.Body)
			if text == "" {
				continue
			}
			ec := ExportComment{
				Key:        fmt.Sprintf("github:%s/comment/%d", repo, c.ID),
				AuthorName: c.User.Login, Body: cut(text, MaxText), CreatedAt: c.CreatedAt.UTC(),
			}
			if c.UpdatedAt.After(c.CreatedAt) {
				t := c.UpdatedAt.UTC()
				ec.EditedAt = &t
			}
			it.Comments = append(it.Comments, ec)
		}
		out.Items = append(out.Items, it)
	}
	slices.SortFunc(out.Items, func(a, b ExportItem) int { return int(a.Number - b.Number) })
	return out
}

// cut keeps at most max characters. A cut text ends with a note.
func cut(v string, max int) string {
	r := []rune(v)
	if len(r) <= max {
		return v
	}
	const note = "\n\n(The text is longer on GitHub.)"
	return string(r[:max-len([]rune(note))]) + note
}
