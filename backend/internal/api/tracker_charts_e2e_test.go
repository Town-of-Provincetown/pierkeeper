package api_test

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

type trackerChartsJSON struct {
	AsOfDate              string `json:"asOfDate"`
	GeneratedAt           string `json:"generatedAt"`
	Range                 string `json:"range"`
	Scope                 string `json:"scope"`
	KeepEffectivePriority bool   `json:"keepEffectivePriority"`
	Burnup                struct {
		Series []struct {
			Date        string `json:"date"`
			Scope       int    `json:"scope"`
			StagingPlus int    `json:"stagingPlus"`
			Done        int    `json:"done"`
		} `json:"series"`
		Summary struct {
			Scope            int     `json:"scope"`
			StagingPlus      int     `json:"stagingPlus"`
			Done             int     `json:"done"`
			OnStaging        int     `json:"onStaging"`
			RemainingToBuild int     `json:"remainingToBuild"`
			RemainingToProd  int     `json:"remainingToProd"`
			ClosedLast28Days int     `json:"closedLast28Days"`
			WeeklyPace       float64 `json:"weeklyPace"`
			ForecastDate     *string `json:"forecastDate"`
		} `json:"summary"`
	} `json:"burnup"`
	ColumnAging struct {
		Columns []struct {
			Column      string `json:"column"`
			Count       int    `json:"count"`
			MedianDays  int    `json:"medianDays"`
			OldestDays  int    `json:"oldestDays"`
			OldestItems []struct {
				Number            int     `json:"number"`
				Title             string  `json:"title"`
				Status            string  `json:"status"`
				Priority          *string `json:"priority"`
				EffectivePriority *string `json:"effectivePriority"`
				AgeDays           int     `json:"ageDays"`
				EnteredAt         string  `json:"enteredAt"`
				GithubIssueNumber *int    `json:"githubIssueNumber"`
				GithubUrl         *string `json:"githubUrl"`
			} `json:"oldestItems"`
		} `json:"columns"`
		Done14d struct {
			Column      string `json:"column"`
			Count       int    `json:"count"`
			MedianDays  int    `json:"medianDays"`
			OldestDays  int    `json:"oldestDays"`
			OldestItems []struct {
				Number int `json:"number"`
			} `json:"oldestItems"`
		} `json:"done14d"`
	} `json:"columnAging"`
	CumulativeFlow []struct {
		Date           string `json:"date"`
		Backlog          int    `json:"backlog"`
		Refinement       int    `json:"refinement"`
		RefinementReview int    `json:"refinementReview"`
		Ready            int    `json:"ready"`
		InProgress     int    `json:"inProgress"`
		StagingReview  int    `json:"stagingReview"`
		ReadyToPromote int    `json:"readyToPromote"`
		Done           int    `json:"done"`
		DoneInRange    int    `json:"doneInRange"`
	} `json:"cumulativeFlow"`
}

func TestTrackerChartsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated -> 401; town admin -> 403.
	anon := e.anon(t, "")
	if r := anon.get("/api/v1/admin/tracker/charts"); r.StatusCode != 401 {
		t.Fatalf("anonymous charts: %d, want 401", r.StatusCode)
	}
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("town admin login: %d", r.StatusCode)
	}
	if r := boss.get("/api/v1/admin/tracker/charts"); r.StatusCode != 403 {
		t.Fatalf("town admin charts: %d, want 403", r.StatusCode)
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	// Invalid query parameters return 400.
	for _, tc := range []struct {
		query string
		field string
	}{
		{"?range=7d", "range"},
		{"?scope=P3", "scope"},
		{"?kind=task", "kind"},
		{"?status=bogus", "status"},
		{"?priority=P9", "priority"},
		{"?area=bogus", "area"},
		{"?source=pulls", "source"},
	} {
		var bad struct {
			Message string `json:"message"`
			Field   string `json:"field"`
		}
		decodeStatus(t, ops.get("/api/v1/admin/tracker/charts"+tc.query), 400, &bad)
		if bad.Field != tc.field || bad.Message == "" {
			t.Fatalf("invalid %s = %+v, want field %q", tc.query, bad, tc.field)
		}
	}
	if r := ops.get("/api/v1/admin/tracker/charts?keepEffectivePriority=maybe"); r.StatusCode != 400 {
		t.Fatalf("invalid boolean keepEffectivePriority: %d, want 400", r.StatusCode)
	}

	// Empty database returns clean empty report.
	var emptyCharts trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?range=all"), 200, &emptyCharts)
	if len(emptyCharts.Burnup.Series) != 1 || emptyCharts.Burnup.Summary.Scope != 0 || len(emptyCharts.ColumnAging.Columns) != 8 {
		t.Fatalf("empty charts = %+v", emptyCharts)
	}

	// Anchor historical timestamps in UTC relative to today UTC.
	nowUTC := time.Now().UTC()
	todayUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 12, 0, 0, 0, time.UTC)
	day := func(offset int) time.Time { return todayUTC.AddDate(0, 0, offset) }
	ptrTime := func(tm time.Time) *time.Time { return &tm }
	ptrStr := func(s string) *string { return &s }

	fakeGH := &fakeGitHubClient{
		repo: "arelplane/harbormaster",
		issues: []tracker.GitHubIssue{
			// #701: P1 bug shipped 3 days ago; P1 label removed on move to staging_review 5 days ago.
			{
				Number: 701, Title: "Fix mooring swing 100% check", State: "closed", StateReason: ptrStr("completed"),
				User:   tracker.GitHubUser{Login: "arel"},
				Labels: []tracker.GitHubLabel{{Name: "bug"}, {Name: "maps"}, {Name: "status: done"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/701", CreatedAt: day(-10), UpdatedAt: day(-3), ClosedAt: ptrTime(day(-3)),
			},
			// #702: P1 feature done 20 days ago (in done column, outside done14d).
			{
				Number: 702, Title: "Old shipped P1", State: "closed", StateReason: ptrStr("completed"),
				User:   tracker.GitHubUser{Login: "pete"},
				Labels: []tracker.GitHubLabel{{Name: "enhancement"}, {Name: "platform"}, {Name: "status: done"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/702", CreatedAt: day(-40), UpdatedAt: day(-20), ClosedAt: ptrTime(day(-20)),
			},
			// #703: P1 bug currently in staging_review for 5 days (P1 label removed at staging_review).
			{
				Number: 703, Title: "Stale staging review item", State: "open",
				User:   tracker.GitHubUser{Login: "pete"},
				Labels: []tracker.GitHubLabel{{Name: "bug"}, {Name: "permits"}, {Name: "status: staging review"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/703", CreatedAt: day(-12), UpdatedAt: day(-5),
			},
			// #704: P1 feature closed as will_not_do 4 days ago (must drop from burnup scope on close day).
			{
				Number: 704, Title: "Dropped P1 scope", State: "closed", StateReason: ptrStr("not_planned"),
				User:   tracker.GitHubUser{Login: "arel"},
				Labels: []tracker.GitHubLabel{{Name: "enhancement"}, {Name: "P1"}, {Name: "platform"}, {Name: "status: backlog"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/704", CreatedAt: day(-12), UpdatedAt: day(-4), ClosedAt: ptrTime(day(-4)),
			},
			// #705: P2 feature closed as duplicate 2 days ago.
			{
				Number: 705, Title: "Duplicate P2 item", State: "closed", StateReason: ptrStr("duplicate"),
				User:   tracker.GitHubUser{Login: "pete"},
				Labels: []tracker.GitHubLabel{{Name: "enhancement"}, {Name: "P2"}, {Name: "billing"}, {Name: "status: ready to build"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/705", CreatedAt: day(-8), UpdatedAt: day(-2), ClosedAt: ptrTime(day(-2)),
			},
		},
		events: map[int32][]tracker.GitHubIssueEvent{
			701: {
				{ID: 1, Event: "labeled", CreatedAt: day(-10), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 2, Event: "labeled", CreatedAt: day(-10), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 3, Event: "unlabeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 4, Event: "unlabeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 5, Event: "labeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "status: staging review"}},
				{ID: 6, Event: "unlabeled", CreatedAt: day(-3), Label: &tracker.GitHubLabel{Name: "status: staging review"}},
				{ID: 7, Event: "labeled", CreatedAt: day(-3), Label: &tracker.GitHubLabel{Name: "status: done"}},
				{ID: 8, Event: "closed", CreatedAt: day(-3), StateReason: ptrStr("completed")},
			},
			702: {
				{ID: 11, Event: "labeled", CreatedAt: day(-40), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 12, Event: "labeled", CreatedAt: day(-40), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 13, Event: "unlabeled", CreatedAt: day(-20), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 14, Event: "unlabeled", CreatedAt: day(-20), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 15, Event: "labeled", CreatedAt: day(-20), Label: &tracker.GitHubLabel{Name: "status: done"}},
				{ID: 16, Event: "closed", CreatedAt: day(-20), StateReason: ptrStr("completed")},
			},
			703: {
				{ID: 21, Event: "labeled", CreatedAt: day(-12), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 22, Event: "labeled", CreatedAt: day(-12), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 23, Event: "unlabeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 24, Event: "unlabeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 25, Event: "labeled", CreatedAt: day(-5), Label: &tracker.GitHubLabel{Name: "status: staging review"}},
			},
			704: {
				{ID: 31, Event: "labeled", CreatedAt: day(-12), Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 32, Event: "labeled", CreatedAt: day(-12), Label: &tracker.GitHubLabel{Name: "status: backlog"}},
				{ID: 33, Event: "closed", CreatedAt: day(-4), StateReason: ptrStr("not_planned")},
			},
			705: {
				{ID: 41, Event: "labeled", CreatedAt: day(-8), Label: &tracker.GitHubLabel{Name: "P2"}},
				{ID: 42, Event: "labeled", CreatedAt: day(-8), Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 43, Event: "closed", CreatedAt: day(-2), StateReason: ptrStr("duplicate")},
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	// Also file a local P2 console item and move it to ready_to_promote.
	var localItem trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Local P2 item", "whatItDoes", "Adds local chart control.",
		"priority", "P2", "areas", []string{"maps"},
	)), 201, &localItem)
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", localItem.Number), obj("status", "ready_to_promote")), 200, &localItem)

	// 1) Default charts (range=90d, scope=P1, keepEffectivePriority=true).
	var def trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts"), 200, &def)
	if def.Range != "90d" || def.Scope != "P1" || !def.KeepEffectivePriority {
		t.Fatalf("default meta = %+v", def)
	}
	if len(def.Burnup.Series) != 90 || len(def.CumulativeFlow) != 90 {
		t.Fatalf("90d lengths = (%d, %d), want 90", len(def.Burnup.Series), len(def.CumulativeFlow))
	}
	// P1 scope today: #701 (done), #702 (done), #703 (staging_review) = 3 (#704 dropped on close).
	if def.Burnup.Summary.Scope != 3 || def.Burnup.Summary.StagingPlus != 3 || def.Burnup.Summary.Done != 2 ||
		def.Burnup.Summary.OnStaging != 1 || def.Burnup.Summary.RemainingToBuild != 0 || def.Burnup.Summary.RemainingToProd != 1 ||
		def.Burnup.Summary.ClosedLast28Days != 2 || def.Burnup.Summary.WeeklyPace != 0.5 {
		t.Fatalf("default P1 summary = %+v", def.Burnup.Summary)
	}
	// Verify #704 drop in burnup series: day(-5) had 4 P1s (#701..#704), day(-4) dropped to 3.
	burnByDate := map[string]struct{ Scope, StagingPlus, Done int }{}
	for _, pt := range def.Burnup.Series {
		burnByDate[pt.Date] = struct{ Scope, StagingPlus, Done int }{pt.Scope, pt.StagingPlus, pt.Done}
	}
	if b5, b4 := burnByDate[day(-5).Format("2006-01-02")], burnByDate[day(-4).Format("2006-01-02")]; b5.Scope != 4 || b4.Scope != 3 {
		t.Fatalf("will_not_do scope drop = day-5:%+v day-4:%+v", b5, b4)
	}

	// Column aging checks: 8 columns plus done14d.
	if len(def.ColumnAging.Columns) != 8 {
		t.Fatalf("columns len = %d, want 8", len(def.ColumnAging.Columns))
	}
	colByName := map[string]int{}
	for i, c := range def.ColumnAging.Columns {
		colByName[c.Column] = i
	}
	stg := def.ColumnAging.Columns[colByName["staging_review"]]
	if stg.Count != 1 || stg.OldestDays != 5 || len(stg.OldestItems) != 1 ||
		stg.OldestItems[0].EffectivePriority == nil || *stg.OldestItems[0].EffectivePriority != "P1" ||
		stg.OldestItems[0].GithubIssueNumber == nil || *stg.OldestItems[0].GithubIssueNumber != 703 {
		t.Fatalf("staging_review aging = %+v", stg)
	}
	pro := def.ColumnAging.Columns[colByName["ready_to_promote"]]
	if pro.Count != 1 || pro.OldestItems[0].Number != localItem.Number {
		t.Fatalf("ready_to_promote aging = %+v", pro)
	}
	doneCol := def.ColumnAging.Columns[colByName["done"]]
	if doneCol.Count != 2 || def.ColumnAging.Done14d.Count != 1 || def.ColumnAging.Done14d.OldestDays != 3 {
		t.Fatalf("done=%+v done14d=%+v", doneCol, def.ColumnAging.Done14d)
	}

	// 2) keepEffectivePriority=false drops #701, #702, #703 from P1 burnup because P1 label was stripped.
	var noEff trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?keepEffectivePriority=false&scope=P1"), 200, &noEff)
	if noEff.KeepEffectivePriority || noEff.Burnup.Summary.Scope != 0 || noEff.Burnup.Summary.Done != 0 {
		t.Fatalf("keepEffectivePriority=false summary = %+v", noEff.Burnup.Summary)
	}

	// 3) Range checks: 30d, 6m, all.
	var r30, r6m, rAll trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?range=30d"), 200, &r30)
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?range=6m"), 200, &r6m)
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?range=all"), 200, &rAll)
	if len(r30.Burnup.Series) != 30 || len(r6m.Burnup.Series) != 180 || len(rAll.Burnup.Series) != 41 {
		t.Fatalf("range lengths = 30d:%d 6m:%d all:%d", len(r30.Burnup.Series), len(r6m.Burnup.Series), len(rAll.Burnup.Series))
	}

	// 4) Scope P1+P2 and all.
	var p1p2, allScope trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?scope="+url.QueryEscape("P1+P2")), 200, &p1p2)
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?scope=all"), 200, &allScope)
	if p1p2.Scope != "P1+P2" || p1p2.Burnup.Summary.Scope != 4 || allScope.Burnup.Summary.Scope != 4 {
		t.Fatalf("p1p2=%+v all=%+v", p1p2.Burnup.Summary, allScope.Burnup.Summary)
	}

	// 5) Tracker filters: source, kind, status, priority, area, q.
	var srcOther, srcGH, kindBug, areaMaps, statusOpen, prioP1, qSearch trackerChartsJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?source=other&scope=all"), 200, &srcOther)
	if srcOther.Burnup.Summary.Scope != 1 || srcOther.ColumnAging.Columns[colByName["ready_to_promote"]].Count != 1 {
		t.Fatalf("source=other = %+v", srcOther)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?source=github&scope=all"), 200, &srcGH)
	if srcGH.Burnup.Summary.Scope != 3 || srcGH.ColumnAging.Columns[colByName["ready_to_promote"]].Count != 0 {
		t.Fatalf("source=github = %+v", srcGH)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?kind=bug&scope=all"), 200, &kindBug)
	if kindBug.Burnup.Summary.Scope != 2 || kindBug.Burnup.Summary.Done != 1 {
		t.Fatalf("kind=bug = %+v", kindBug.Burnup.Summary)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?area=maps&scope=all"), 200, &areaMaps)
	if areaMaps.Burnup.Summary.Scope != 2 {
		t.Fatalf("area=maps = %+v", areaMaps.Burnup.Summary)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?status=open&scope=all"), 200, &statusOpen)
	if statusOpen.Burnup.Summary.Scope != 2 || statusOpen.Burnup.Summary.Done != 0 {
		t.Fatalf("status=open = %+v", statusOpen.Burnup.Summary)
	}
	// priority=P1 with keepEffectivePriority=true keeps #703 in staging_review despite stripped label!
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?priority=P1"), 200, &prioP1)
	if prioP1.ColumnAging.Columns[colByName["staging_review"]].Count != 1 || prioP1.ColumnAging.Columns[colByName["ready_to_promote"]].Count != 0 {
		t.Fatalf("priority=P1 aging = %+v", prioP1.ColumnAging)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/charts?q="+url.QueryEscape("100%")+"&scope=all"), 200, &qSearch)
	if qSearch.Burnup.Summary.Scope != 1 || qSearch.Burnup.Summary.Done != 1 {
		t.Fatalf("q=100%% = %+v", qSearch.Burnup.Summary)
	}
}
