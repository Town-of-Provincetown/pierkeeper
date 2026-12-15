package tracker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// FromGitHub (#334): an open issue becomes an item with its column, priority, areas, kind,
// verified mark, text, author and comments; a pull request is left out; a long text is cut
// with a note; an empty text gets a note.
func TestFromGitHub(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	body := "The map is blank."
	long := strings.Repeat("x", MaxText+10)
	pr := map[string]any{"url": "x"}
	issues := []GitHubIssue{
		{Number: 9, Title: "A pull request", PullRequest: &pr},
		{Project: ProjectStatus{Status: "in_review"}, Number: 7, Title: "  Map is blank ", Body: &body, User: GitHubUser{Login: "petergene"}, CreatedAt: at,
			Labels: []GitHubLabel{{Name: "bug"}, {Name: "P1"}, {Name: "maps"}, {Name: "maps"}, {Name: "enhancement"}}},
		{Number: 3, Title: "", Body: nil, User: GitHubUser{Login: "arel"}, CreatedAt: at},
		{Project: ProjectStatus{Status: "in_progress"}, Number: 5, Title: "Long", Body: &long, User: GitHubUser{Login: "arel"}, CreatedAt: at},
		{Project: ProjectStatus{Status: "ready"}, Number: 11, Title: "Ready", User: GitHubUser{Login: "arel"}, CreatedAt: at},
		{Project: ProjectStatus{Status: "in_review"}, Number: 13, Title: "In review", User: GitHubUser{Login: "arel"}, CreatedAt: at},
		{Project: ProjectStatus{Status: "in_review"}, Number: 15, Title: "Legacy verified", User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "verified"}}},
		{Project: ProjectStatus{Status: "backlog"}, Number: 17, Title: "Backlog", User: GitHubUser{Login: "arel"}, CreatedAt: at},
	}
	comments := map[int32][]GitHubComment{
		7: {
			{ID: 11, Body: "I see it too.", User: GitHubUser{Login: "arel"}, CreatedAt: at, UpdatedAt: at},
			{ID: 12, Body: "  ", User: GitHubUser{Login: "arel"}, CreatedAt: at, UpdatedAt: at},
			{ID: 13, Body: "Fixed.", User: GitHubUser{Login: "petergene"}, CreatedAt: at, UpdatedAt: at.Add(time.Hour)},
		},
	}
	f := FromGitHub("arelplane/harbormaster", issues, comments, at)
	if f.Format != ExportFormat || f.Version != ExportVersion || f.Instance.ID != "github:arelplane/harbormaster" {
		t.Fatalf("file: %+v", f)
	}
	if len(f.Items) != 7 || f.Items[0].Number != 3 || f.Items[1].Number != 5 || f.Items[2].Number != 7 || f.Items[6].Status != "backlog" {
		t.Fatalf("items: %+v", f.Items)
	}
	bug := f.Items[2]
	if bug.Key != "github:arelplane/harbormaster#7" || bug.Label != "GitHub issue 7" || bug.Kind != "bug" || bug.Title != "Map is blank" ||
		bug.Status != "in_review" || bug.Priority == nil || *bug.Priority != "P1" || len(bug.Areas) != 1 || bug.Areas[0] != "maps" ||
		bug.Verified || bug.WhatHappened != "The map is blank." || bug.WhatItDoes != "" || bug.ReporterName != "petergene" ||
		bug.GithubIssueNumber == nil || *bug.GithubIssueNumber != 7 || !bug.CreatedAt.Equal(at) {
		t.Fatalf("the bug: %+v", bug)
	}
	if len(bug.Comments) != 2 || bug.Comments[0].Key != "github:arelplane/harbormaster/comment/11" || bug.Comments[0].EditedAt != nil ||
		bug.Comments[1].AuthorName != "petergene" || bug.Comments[1].EditedAt == nil {
		t.Fatalf("the comments: %+v", bug.Comments)
	}
	empty := f.Items[0]
	if empty.Kind != "feature" || empty.Status != "backlog" || empty.Title != "GitHub issue 3" || empty.WhatItDoes != "(The GitHub issue has no text.)" || empty.Priority != nil {
		t.Fatalf("the issue with no text: %+v", empty)
	}
	cutItem := f.Items[1]
	if cutItem.Status != "in_progress" || len([]rune(cutItem.WhatItDoes)) != MaxText || !strings.HasSuffix(cutItem.WhatItDoes, "(The text is longer on GitHub.)") {
		t.Fatalf("the long issue: %d characters, status %s", len([]rune(cutItem.WhatItDoes)), cutItem.Status)
	}
	if f.Items[3].Status != "ready" {
		t.Fatalf("issue 11 status = %q, want ready", f.Items[3].Status)
	}
	if f.Items[4].Status != "in_review" {
		t.Fatalf("issue 13 status = %q, want in_review", f.Items[4].Status)
	}
	if f.Items[5].Status != "in_review" || !f.Items[5].Verified {
		t.Fatalf("issue 15 legacy verified = %+v, want in_review + verified", f.Items[5])
	}
}

func TestNormalizeGitHubBody(t *testing.T) {
	if got := normalizeGitHubBody(nil); got != "" {
		t.Fatalf("nil body = %q, want empty", got)
	}
	ws := "  \r\n\t  "
	if got := normalizeGitHubBody(&ws); got != "" {
		t.Fatalf("whitespace body = %q, want empty", got)
	}
	crlf := "\n## What it does\r\n\r\nLine 1\rLine 2\r\n\n"
	if got := normalizeGitHubBody(&crlf); got != "## What it does\n\nLine 1\nLine 2" {
		t.Fatalf("normalized crlf body = %q", got)
	}
	long := strings.Repeat("a", MaxGitHubBody+25)
	gotLong := normalizeGitHubBody(&long)
	if len([]rune(gotLong)) != MaxGitHubBody || !strings.HasSuffix(gotLong, "(The text is longer on GitHub.)") {
		t.Fatalf("long body runes = %d, suffix = %v", len([]rune(gotLong)), strings.HasSuffix(gotLong, "(The text is longer on GitHub.)"))
	}
}

func TestFormatGitHubIssueLabels(t *testing.T) {
	p1 := "P1"
	for _, status := range Statuses {
		it := Item{GetTrackerItemByNumberRow: gen.GetTrackerItemByNumberRow{Kind: "feature", Status: status, Priority: &p1, Areas: []string{"platform"}}}
		if got := FormatGitHubIssueLabels(it); !slices.Equal(got, []string{"enhancement", "P1", "platform"}) {
			t.Fatalf("labels for %s: %v", status, got)
		}
	}
}

func TestReconstructGitHubTransitions(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return start.Add(time.Duration(h) * time.Hour) }
	closed := at(4)
	issue := GitHubIssue{Number: 42, CreatedAt: start, State: "closed", ClosedAt: &closed, Project: ProjectStatus{Status: "in_review", At: at(2)}}
	reason := "not_planned"
	events := []GitHubIssueEvent{
		{ID: 7, Event: "labeled", CreatedAt: at(3), Label: &GitHubLabel{Name: "status: done"}},
		{ID: 3, Event: "unlabeled", CreatedAt: at(2), Label: &GitHubLabel{Name: "P1"}},
		{ID: 2, Event: "labeled", CreatedAt: at(1), Label: &GitHubLabel{Name: "P1"}},
	}
	got := ReconstructGitHubTransitions("town/repo", issue, events)
	if len(got) != 3 || got[0].Status != "backlog" || deref(got[1].Priority) != "P1" || got[2].Status != "in_review" || got[2].Priority != nil || !got[2].At.Equal(at(2)) {
		t.Fatalf("history: %+v", got)
	}
	issue.StateReason = &reason
	got = ReconstructGitHubTransitions("town/repo", issue, events)
	if len(got) != 4 || got[3].Status != "will_not_do" {
		t.Fatalf("withdrawal: %+v", got)
	}
	issue.Project = ProjectStatus{}
	issue.State = "open"
	issue.ClosedAt = nil
	events = append(events, GitHubIssueEvent{Event: "closed", CreatedAt: at(5), StateReason: &reason}, GitHubIssueEvent{Event: "reopened", CreatedAt: at(6)})
	got = ReconstructGitHubTransitions("town/repo", issue, events)
	if len(got) != 5 || got[3].Status != "will_not_do" || got[4].Status != "backlog" || got[3].OriginKey == got[4].OriginKey {
		t.Fatalf("reopen: %+v", got)
	}
	again := ReconstructGitHubTransitions("town/repo", issue, events)
	for i, step := range got {
		if step.OriginKey != again[i].OriginKey {
			t.Fatal("history is not idempotent")
		}
	}
}

func TestTownRepositoryFallback(t *testing.T) {
	s := &Service{}
	if got := s.effectiveRepo(); got != "Town-of-Provincetown/pierkeeper" {
		t.Fatal(got)
	}
	s.SetGitHubRepo("example/fork")
	if got := s.effectiveRepo(); got != "example/fork" {
		t.Fatal(got)
	}
}
