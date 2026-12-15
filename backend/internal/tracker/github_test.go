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
		{Number: 7, Title: "  Map is blank ", Body: &body, User: GitHubUser{Login: "petergene"}, CreatedAt: at,
			Labels: []GitHubLabel{{Name: "bug"}, {Name: "P1"}, {Name: "maps"}, {Name: "maps"}, {Name: "status: staging review"}, {Name: "enhancement"}}},
		{Number: 3, Title: "", Body: nil, User: GitHubUser{Login: "arel"}, CreatedAt: at},
		{Number: 5, Title: "Long", Body: &long, User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "status: in progress"}}},
		{Number: 11, Title: "Ready to build", User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "status: ready to build"}}},
		{Number: 13, Title: "Ready to promote", User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "status: ready to promote"}}},
		{Number: 15, Title: "Legacy verified", User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "status: in review"}, {Name: "verified"}}},
		{Number: 17, Title: "Refinement review", User: GitHubUser{Login: "arel"}, CreatedAt: at, Labels: []GitHubLabel{{Name: "status: refinement review"}}},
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
	if len(f.Items) != 7 || f.Items[0].Number != 3 || f.Items[1].Number != 5 || f.Items[2].Number != 7 || f.Items[6].Status != "refinement_review" {
		t.Fatalf("items: %+v", f.Items)
	}
	bug := f.Items[2]
	if bug.Key != "github:arelplane/harbormaster#7" || bug.Label != "GitHub issue 7" || bug.Kind != "bug" || bug.Title != "Map is blank" ||
		bug.Status != "staging_review" || bug.Priority == nil || *bug.Priority != "P1" || len(bug.Areas) != 1 || bug.Areas[0] != "maps" ||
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
	if f.Items[4].Status != "ready_to_promote" {
		t.Fatalf("issue 13 status = %q, want ready_to_promote", f.Items[4].Status)
	}
	if f.Items[5].Status != "ready_to_promote" || !f.Items[5].Verified {
		t.Fatalf("issue 15 legacy verified = %+v, want ready_to_promote + verified", f.Items[5])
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
	for _, tc := range []struct {
		name   string
		status string
		want   string
	}{
		{name: "backlog", status: "backlog", want: "status: backlog"},
		{name: "refinement", status: "refinement", want: "status: refinement"},
		{name: "refinement_review", status: "refinement_review", want: "status: refinement review"},
		{name: "ready", status: "ready", want: "status: ready to build"},
		{name: "in_progress", status: "in_progress", want: "status: in progress"},
		{name: "staging_review", status: "staging_review", want: "status: staging review"},
		{name: "ready_to_promote", status: "ready_to_promote", want: "status: ready to promote"},
		{name: "done", status: "done", want: "status: done"},
		{name: "duplicate fallback", status: "duplicate", want: "status: backlog"},
		{name: "will_not_do fallback", status: "will_not_do", want: "status: backlog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			it := Item{
				GetTrackerItemByNumberRow: gen.GetTrackerItemByNumberRow{
					Kind:     "feature",
					Status:   tc.status,
					Priority: &p1,
					Areas:    []string{"platform"},
				},
			}
			got := FormatGitHubIssueLabels(it)
			want := []string{tc.want, "enhancement", "P1", "platform"}
			if !slices.Equal(got, want) {
				t.Fatalf("FormatGitHubIssueLabels(%s) = %v, want %v", tc.status, got, want)
			}
		})
	}
}

func TestReconstructGitHubTransitions(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	str := func(s string) *string { return &s }

	t.Run("empty events preserves labels and closed state reason", func(t *testing.T) {
		openIssue := GitHubIssue{
			Number:    10,
			State:     "open",
			Labels:    []GitHubLabel{{Name: "P1"}, {Name: "status: ready to build"}},
			CreatedAt: t0,
		}
		got := ReconstructGitHubTransitions("arelplane/harbormaster", openIssue, nil)
		if len(got) != 1 || got[0].Status != "ready" || got[0].Priority == nil || *got[0].Priority != "P1" ||
			got[0].OriginKey != "github:arelplane/harbormaster#10:created" || !got[0].At.Equal(t0) {
			t.Fatalf("open empty events = %+v", got)
		}

		closedAt := t0.Add(48 * time.Hour)
		closedIssue := GitHubIssue{
			Number:      11,
			State:       "closed",
			StateReason: str("not_planned"),
			Labels:      []GitHubLabel{{Name: "P2"}, {Name: "status: refinement"}},
			CreatedAt:   t0,
			ClosedAt:    &closedAt,
		}
		gotClosed := ReconstructGitHubTransitions("arelplane/harbormaster", closedIssue, nil)
		if len(gotClosed) != 2 {
			t.Fatalf("closed empty events len = %d, want 2: %+v", len(gotClosed), gotClosed)
		}
		if gotClosed[0].Status != "refinement" || *gotClosed[0].Priority != "P2" || !gotClosed[0].At.Equal(t0) {
			t.Fatalf("closed step 0 = %+v", gotClosed[0])
		}
		if gotClosed[1].Status != "will_not_do" || *gotClosed[1].Priority != "P2" || !gotClosed[1].At.Equal(closedAt) ||
			gotClosed[1].OriginKey != "github:arelplane/harbormaster#11:closed" {
			t.Fatalf("closed step 1 = %+v", gotClosed[1])
		}

		dupSameTime := GitHubIssue{
			Number:      12,
			State:       "closed",
			StateReason: str("duplicate"),
			CreatedAt:   t0,
		}
		gotDup := ReconstructGitHubTransitions("arelplane/harbormaster", dupSameTime, nil)
		if len(gotDup) != 1 || gotDup[0].Status != "duplicate" || gotDup[0].OriginKey != "github:arelplane/harbormaster#12:created" {
			t.Fatalf("duplicate same time = %+v", gotDup)
		}
	})

	t.Run("full lifecycle with same-second swaps, renamed labels, priority clearing, close and reopen", func(t *testing.T) {
		t1 := t0.Add(2 * time.Second)
		t2 := t0.Add(24 * time.Hour)
		t3 := t0.Add(48 * time.Hour)
		t4 := t0.Add(72 * time.Hour)
		t5 := t0.Add(96 * time.Hour)
		t6 := t0.Add(120 * time.Hour)
		t7 := t0.Add(144 * time.Hour)

		is := GitHubIssue{
			Number:      353,
			State:       "closed",
			StateReason: str("completed"),
			CreatedAt:   t0,
			UpdatedAt:   t7,
			ClosedAt:    &t7,
		}
		// Deliberately pass events out of order to verify chronological sorting.
		events := []GitHubIssueEvent{
			{ID: 8, Event: "closed", CreatedAt: t7}, // nil StateReason falls back to issue StateReason
			{ID: 7, Event: "reopened", CreatedAt: t6},
			{ID: 6, Event: "closed", CreatedAt: t5, StateReason: str("not_planned")},
			// Renamed label: "status: in review" was labeled earlier, and "status: staging review" is unlabeled here.
			{ID: 5, Event: "unlabeled", CreatedAt: t4, Label: &GitHubLabel{Name: "status: staging review"}},
			{ID: 4, Event: "labeled", CreatedAt: t4, Label: &GitHubLabel{Name: "status: ready to promote"}},
			// Staging review strips P1 in the same second.
			{ID: 3, Event: "labeled", CreatedAt: t3, Label: &GitHubLabel{Name: "status: in review"}},
			{ID: 2, Event: "unlabeled", CreatedAt: t3, Label: &GitHubLabel{Name: "P1"}},
			{ID: 1, Event: "unlabeled", CreatedAt: t3, Label: &GitHubLabel{Name: "status: ready"}},
			// Same-second swap with labeled before unlabeled (as GitHub often emits).
			{ID: 12, Event: "unlabeled", CreatedAt: t2, Label: &GitHubLabel{Name: "status: backlog"}},
			{ID: 11, Event: "labeled", CreatedAt: t2, Label: &GitHubLabel{Name: "status: ready"}},
			{ID: 10, Event: "assigned", CreatedAt: t2},
			{ID: 9, Event: "labeled", CreatedAt: t1, Label: &GitHubLabel{Name: "P1"}},
			{ID: 100, Event: "labeled", CreatedAt: t0, Label: &GitHubLabel{Name: "status: backlog"}},
		}

		got := ReconstructGitHubTransitions("arelplane/harbormaster", is, events)
		type step struct {
			at       time.Time
			status   string
			priority string
			key      string
		}
		var actual []step
		for _, g := range got {
			actual = append(actual, step{at: g.At, status: g.Status, priority: deref(g.Priority), key: g.OriginKey})
		}
		want := []step{
			{t0, "backlog", "", "github:arelplane/harbormaster#353:created"},
			{t1, "backlog", "P1", "github:arelplane/harbormaster#353:event:9"},
			{t2, "ready", "P1", "github:arelplane/harbormaster#353:event:12"},
			{t3, "staging_review", "", "github:arelplane/harbormaster#353:event:3"},
			{t4, "ready_to_promote", "", "github:arelplane/harbormaster#353:event:5"},
			{t5, "will_not_do", "", "github:arelplane/harbormaster#353:event:6"},
			{t6, "ready_to_promote", "", "github:arelplane/harbormaster#353:event:7"},
			{t7, "done", "", "github:arelplane/harbormaster#353:event:8"},
		}
		if len(actual) != len(want) {
			t.Fatalf("reconstructed %d transitions:\n got: %+v\nwant: %+v", len(actual), actual, want)
		}
		for i := range want {
			if actual[i] != want[i] {
				t.Fatalf("step %d = %+v, want %+v", i, actual[i], want[i])
			}
		}

		// Repeat call produces identical deterministic results.
		gotAgain := ReconstructGitHubTransitions("arelplane/harbormaster", is, events)
		if !slices.EqualFunc(got, gotAgain, func(a, b ReconstructedTransition) bool {
			return a.At.Equal(b.At) && a.Status == b.Status && deref(a.Priority) == deref(b.Priority) && a.OriginKey == b.OriginKey
		}) {
			t.Fatal("ReconstructGitHubTransitions is not deterministic")
		}
	})

	t.Run("zero event IDs and missing close event still produce unique keys", func(t *testing.T) {
		t1 := t0.Add(time.Hour)
		t2 := t0.Add(2 * time.Hour)
		is := GitHubIssue{
			Number:      77,
			State:       "closed",
			StateReason: str("duplicate"),
			CreatedAt:   t0,
			UpdatedAt:   t2,
			ClosedAt:    &t2,
		}
		events := []GitHubIssueEvent{
			{Event: "labeled", CreatedAt: t1, Label: &GitHubLabel{Name: "P2"}},
		}
		got := ReconstructGitHubTransitions("arelplane/harbormaster", is, events)
		if len(got) != 3 {
			t.Fatalf("len = %d, want 3: %+v", len(got), got)
		}
		if got[0].Status != "backlog" || got[1].Priority == nil || *got[1].Priority != "P2" || got[2].Status != "duplicate" {
			t.Fatalf("got = %+v", got)
		}
		if got[0].OriginKey == got[1].OriginKey || got[1].OriginKey == got[2].OriginKey {
			t.Fatalf("duplicate origin keys: %+v", got)
		}
	})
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
