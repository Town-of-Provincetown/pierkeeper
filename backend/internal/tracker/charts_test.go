package tracker

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func pStr(s string) *string { return &s }

func pBool(b bool) *bool { return &b }

func TestBuildChartsValidation(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	longQ := strings.Repeat("x", MaxTitle+1)
	for _, tc := range []struct {
		name  string
		opts  ChartsOptions
		field string
	}{
		{"range", ChartsOptions{Range: pStr("14d")}, "range"},
		{"scope", ChartsOptions{Scope: pStr("P3")}, "scope"},
		{"kind", ChartsOptions{Filter: Filter{Kind: pStr("task")}}, "kind"},
		{"status", ChartsOptions{Filter: Filter{Status: pStr("gone")}}, "status"},
		{"priority", ChartsOptions{Filter: Filter{Priority: pStr("P9")}}, "priority"},
		{"area", ChartsOptions{Filter: Filter{Area: pStr("unknown")}}, "area"},
		{"source", ChartsOptions{Filter: Filter{Source: pStr("pulls")}}, "source"},
		{"q_too_long", ChartsOptions{Filter: Filter{Q: &longQ}}, "q"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildCharts(nil, tc.opts, now)
			var ref *Refusal
			if !errors.As(err, &ref) || ref.Field != tc.field {
				t.Fatalf("err = %v, want refusal on field %q", err, tc.field)
			}
		})
	}
}

func TestBuildChartsEmptyAndRanges(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		rangeVal string
		wantDays int
		wantFrom string
	}{
		{"30d", 30, "2026-11-09"},
		{"90d", 90, "2026-09-10"},
		{"6m", 180, "2026-06-12"},
		{"all", 1, "2026-12-08"},
	} {
		t.Run(tc.rangeVal, func(t *testing.T) {
			rep, err := BuildCharts(nil, ChartsOptions{Range: pStr(tc.rangeVal)}, now)
			if err != nil {
				t.Fatalf("BuildCharts(%s): %v", tc.rangeVal, err)
			}
			if rep.AsOfDate != "2026-12-08" || rep.Range != tc.rangeVal || rep.Scope != "P1" || !rep.KeepEffectivePriority {
				t.Fatalf("meta = %+v", rep)
			}
			if len(rep.Burnup.Series) != tc.wantDays || len(rep.CumulativeFlow) != tc.wantDays {
				t.Fatalf("series lengths = (%d, %d), want %d", len(rep.Burnup.Series), len(rep.CumulativeFlow), tc.wantDays)
			}
			if rep.Burnup.Series[0].Date != tc.wantFrom || rep.Burnup.Series[tc.wantDays-1].Date != "2026-12-08" {
				t.Fatalf("bounds = (%s, %s), want (%s, 2026-12-08)", rep.Burnup.Series[0].Date, rep.Burnup.Series[tc.wantDays-1].Date, tc.wantFrom)
			}
			if len(rep.ColumnAging.Columns) != 5 || rep.ColumnAging.Done14d.Count != 0 || rep.ColumnAging.Columns[0].OldestItems == nil {
				t.Fatalf("aging = %+v", rep.ColumnAging)
			}
			if rep.Burnup.Summary.WeeklyPace != 0 || rep.Burnup.Summary.ForecastDate != nil {
				t.Fatalf("summary = %+v", rep.Burnup.Summary)
			}
		})
	}
}

func TestBuildChartsBurnupPriorityRetentionAndScopeDrops(t *testing.T) {
	now := time.Date(2026, 12, 8, 18, 0, 0, 0, time.UTC)
	d := func(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC) }

	// Item 1: P1 -> in_review (priority cleared) -> done on Dec 7.
	item1 := ChartInputItem{
		Number: 1, Title: "P1 shipped", Status: "done", Source: "github", CreatedAt: d(1), UpdatedAt: d(7),
		Transitions: []ChartTransition{
			{At: d(1), Status: "backlog", Priority: pStr("P1")},
			{At: d(3), Status: "in_progress", Priority: pStr("P1")},
			{At: d(5), Status: "in_review", Priority: nil},
			{At: d(7), Status: "done", Priority: nil},
		},
	}
	// Item 2: P1 closed as will_not_do on Dec 4 (leaves scope on Dec 4).
	item2 := ChartInputItem{
		Number: 2, Title: "P1 dropped", Status: "will_not_do", Priority: pStr("P1"), Source: "github", CreatedAt: d(1), UpdatedAt: d(4),
		Transitions: []ChartTransition{
			{At: d(1), Status: "backlog", Priority: pStr("P1")},
			{At: d(4), Status: "will_not_do", Priority: pStr("P1")},
		},
	}
	// Item 3: P2 closed as duplicate on Dec 6, then reopened on Dec 8.
	item3 := ChartInputItem{
		Number: 3, Title: "P2 reopened", Status: "in_progress", Priority: pStr("P2"), Source: "console", CreatedAt: d(2), UpdatedAt: d(8),
		Transitions: []ChartTransition{
			{At: d(2), Status: "backlog", Priority: pStr("P2")},
			{At: d(6), Status: "duplicate", Priority: pStr("P2")},
			{At: d(8), Status: "in_progress", Priority: pStr("P2")},
		},
	}
	// Item 4: P1 in in_review (priority cleared).
	item4 := ChartInputItem{
		Number: 4, Title: "P1 on staging", Status: "in_review", Source: "github", CreatedAt: d(1), UpdatedAt: d(6),
		Transitions: []ChartTransition{
			{At: d(1), Status: "backlog", Priority: pStr("P1")},
			{At: d(4), Status: "in_review", Priority: nil},
			{At: d(6), Status: "in_review", Priority: nil},
		},
	}

	items := []ChartInputItem{item1, item2, item3, item4}

	// Default keepEffectivePriority=true, scope=P1, range=all -> starts Dec 1 (8 days: Dec 1..8).
	repP1, err := BuildCharts(items, ChartsOptions{Range: pStr("all"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(repP1.Burnup.Series) != 8 {
		t.Fatalf("P1 all len = %d, want 8", len(repP1.Burnup.Series))
	}
	byDate := map[string]ChartBurnupPoint{}
	for _, pt := range repP1.Burnup.Series {
		byDate[pt.Date] = pt
	}
	// Dec 1: items 1, 2, 4 in P1 scope (3).
	if got := byDate["2026-12-01"]; got.Scope != 3 || got.ReviewPlus != 0 || got.Done != 0 {
		t.Fatalf("Dec 1 = %+v", got)
	}
	// Dec 4: item 2 closed will_not_do -> leaves scope (2); item 4 enters in_review (reviewPlus=1).
	if got := byDate["2026-12-04"]; got.Scope != 2 || got.ReviewPlus != 1 || got.Done != 0 {
		t.Fatalf("Dec 4 = %+v", got)
	}
	// Dec 5: item 1 enters in_review (reviewPlus=2), retains P1!
	if got := byDate["2026-12-05"]; got.Scope != 2 || got.ReviewPlus != 2 || got.Done != 0 {
		t.Fatalf("Dec 5 = %+v", got)
	}
	// Dec 7: item 1 done (done=1, reviewPlus=2, scope=2).
	if got := byDate["2026-12-07"]; got.Scope != 2 || got.ReviewPlus != 2 || got.Done != 1 {
		t.Fatalf("Dec 7 = %+v", got)
	}
	sum := repP1.Burnup.Summary
	if sum.Scope != 2 || sum.ReviewPlus != 2 || sum.Done != 1 || sum.InReview != 1 ||
		sum.RemainingToBuild != 0 || sum.RemainingToMerge != 1 || sum.DoneLast28Days != 1 || sum.WeeklyPace != 0.25 {
		t.Fatalf("P1 summary = %+v", sum)
	}
	if sum.ForecastDate == nil || *sum.ForecastDate != "2027-01-05" {
		t.Fatalf("ForecastDate = %v, want 2027-01-05 (28 days at 0.25/wk)", sum.ForecastDate)
	}

	// keepEffectivePriority=false drops items 1 and 4 from P1 once priority clears.
	repRaw, err := BuildCharts(items, ChartsOptions{
		Range: pStr("all"), Scope: pStr("P1"), KeepEffectivePriority: pBool(false),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if repRaw.KeepEffectivePriority || repRaw.Burnup.Summary.Scope != 0 || repRaw.Burnup.Summary.Done != 0 {
		t.Fatalf("raw P1 summary = %+v, want all zeros", repRaw.Burnup.Summary)
	}

	// scope=P1+P2 includes item 3 on Dec 2..5, drops on Dec 6 duplicate, returns on Dec 8 reopen.
	repP1P2, err := BuildCharts(items, ChartsOptions{Range: pStr("all"), Scope: pStr("P1+P2")}, now)
	if err != nil {
		t.Fatal(err)
	}
	byDateP1P2 := map[string]ChartBurnupPoint{}
	for _, pt := range repP1P2.Burnup.Series {
		byDateP1P2[pt.Date] = pt
	}
	if byDateP1P2["2026-12-05"].Scope != 3 || byDateP1P2["2026-12-06"].Scope != 2 || byDateP1P2["2026-12-08"].Scope != 3 {
		t.Fatalf("P1+P2 duplicate/reopen scope = Dec5:%d Dec6:%d Dec8:%d",
			byDateP1P2["2026-12-05"].Scope, byDateP1P2["2026-12-06"].Scope, byDateP1P2["2026-12-08"].Scope)
	}

	// scope=all with no priority filter includes all open/done items regardless of priority.
	repAll, err := BuildCharts(items, ChartsOptions{Range: pStr("all"), Scope: pStr("all")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if repAll.Burnup.Summary.Scope != 3 || repAll.Burnup.Summary.Done != 1 {
		t.Fatalf("all scope summary = %+v", repAll.Burnup.Summary)
	}

	// scope=all with explicit priority=P2 filter locks burnup to P2.
	repP2Only, err := BuildCharts(items, ChartsOptions{
		Range: pStr("all"), Scope: pStr("all"), Filter: Filter{Priority: pStr("P2")},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	// Item 3 created Dec 2, so range=all with priority=P2 starts on Dec 2 (7 days).
	if len(repP2Only.Burnup.Series) != 7 || repP2Only.Burnup.Summary.Scope != 1 || repP2Only.ColumnAging.Columns[2].Column != "in_progress" || repP2Only.ColumnAging.Columns[2].Count != 1 {
		t.Fatalf("P2 filter = %+v", repP2Only)
	}

	// Fast pace (20/week with 1 left) clamps forecast to at least 1 day ahead.
	var fastItems []ChartInputItem
	for i := range 80 {
		fastItems = append(fastItems, ChartInputItem{
			Number: int32(200 + i), Title: "Done", Status: "done", Source: "github", CreatedAt: d(1), UpdatedAt: d(5),
			Transitions: []ChartTransition{
				{At: d(1), Status: "backlog", Priority: pStr("P1")},
				{At: d(2), Status: "ready", Priority: pStr("P1")},
				{At: d(5), Status: "done", Priority: nil},
			},
		})
	}
	fastItems = append(fastItems, ChartInputItem{
		Number: 299, Title: "Left", Status: "backlog", Priority: pStr("P1"), Source: "github", CreatedAt: d(1),
		Transitions: []ChartTransition{{At: d(1), Status: "backlog", Priority: pStr("P1")}},
	})
	repFast, err := BuildCharts(fastItems, ChartsOptions{Range: pStr("all"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if repFast.Burnup.Summary.ForecastDate == nil || *repFast.Burnup.Summary.ForecastDate != "2026-12-09" {
		t.Fatalf("fast ForecastDate = %v, want 2026-12-09", repFast.Burnup.Summary.ForecastDate)
	}

	// Item with historical P1 then changed to P2 when filtered by priority=P1 & range=all.
	histP1 := []ChartInputItem{
		{
			Number: 300, Title: "Was P1", Status: "backlog", Priority: pStr("P2"), Source: "console", CreatedAt: d(3),
			Transitions: []ChartTransition{
				{At: d(2), Status: "backlog", Priority: pStr("P1")},
				{At: d(6), Status: "backlog", Priority: pStr("P2")},
			},
		},
	}
	repHist, err := BuildCharts(histP1, ChartsOptions{
		Range: pStr("all"), Filter: Filter{Priority: pStr("P1")},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if repHist.Burnup.Series[0].Date != "2026-12-02" || repHist.Burnup.Summary.Scope != 0 {
		t.Fatalf("histP1 = %+v", repHist.Burnup)
	}
}

func TestBuildChartsUTCBoundariesAndTimezoneNormalization(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	est := time.FixedZone("EST", -5*3600)
	// 2026-12-07 20:00 EST == 2026-12-08 01:00 UTC (must count on Dec 8, NOT Dec 7).
	crossMidnight := time.Date(2026, 12, 7, 20, 0, 0, 0, est)
	// Exact midnight 2026-12-08T00:00:00Z belongs to Dec 8, NOT Dec 7.
	exactMidnight := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	// 2026-12-07T23:59:59Z belongs to Dec 7.
	beforeMidnight := time.Date(2026, 12, 7, 23, 59, 59, 0, time.UTC)

	items := []ChartInputItem{
		{
			Number: 10, Title: "Cross midnight", Status: "done", Source: "github",
			CreatedAt: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), UpdatedAt: crossMidnight,
			Transitions: []ChartTransition{
				{At: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), Status: "backlog", Priority: pStr("P1")},
				{At: beforeMidnight, Status: "in_review", Priority: nil},
				{At: crossMidnight, Status: "done", Priority: nil},
			},
		},
		{
			Number: 11, Title: "Exact midnight", Status: "in_progress", Source: "console",
			CreatedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), UpdatedAt: exactMidnight,
			Transitions: []ChartTransition{
				{At: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC), Status: "backlog", Priority: pStr("P1")},
				{At: exactMidnight, Status: "in_progress", Priority: pStr("P1")},
				{At: time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC), Status: "done", Priority: nil},
			},
		},
		{
			Number: 12, Title: "Future item skipped", Status: "backlog", Source: "console",
			CreatedAt: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		},
	}

	rep, err := BuildCharts(items, ChartsOptions{Range: pStr("all"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	byDate := map[string]ChartCfdPoint{}
	for _, pt := range rep.CumulativeFlow {
		byDate[pt.Date] = pt
	}
	if got := byDate["2026-12-07"]; got.InReview != 1 || got.Done != 0 || got.Backlog != 1 || got.InProgress != 0 {
		t.Fatalf("Dec 7 CFD = %+v", got)
	}
	if got := byDate["2026-12-08"]; got.InReview != 0 || got.Done != 1 || got.Backlog != 0 || got.InProgress != 1 {
		t.Fatalf("Dec 8 CFD = %+v", got)
	}
}

func TestBuildChartsAgingMediansDone14dAndCap(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	day := func(offset int) time.Time {
		return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
	}

	var items []ChartInputItem
	// Even count in in_review: ages 5, 2, 2, 0 -> median (2+2+1)/2 = 2; wait test 5, 3, 2, 0 -> (2+3+1)/2 = 3.
	for i, age := range []int{-5, -3, -2, 0} {
		items = append(items, ChartInputItem{
			Number: int32(20 + i), Title: fmt.Sprintf("Stg %d", i), Status: "in_review", Source: "github",
			CreatedAt: day(-10), UpdatedAt: day(age),
			Transitions: []ChartTransition{
				{At: day(-10), Status: "backlog", Priority: pStr("P1")},
				{At: day(age), Status: "in_review", Priority: nil},
				// Priority change without status change must NOT reset enteredAt.
				{At: day(0), Status: "in_review", Priority: nil},
			},
		})
	}
	// Odd count in ready: ages 6, 4, 1 -> median 4, oldest 6.
	for i, age := range []int{-1, -6, -4} {
		items = append(items, ChartInputItem{
			Number: int32(30 + i), Title: fmt.Sprintf("Ready %d", i), Status: "ready", Source: "console",
			CreatedAt: day(-10), UpdatedAt: day(age),
			Transitions: []ChartTransition{
				{At: day(-10), Status: "backlog", Priority: pStr("P2")},
				{At: day(age), Status: "ready", Priority: pStr("P2")},
			},
		})
	}
	// Done items: -14d (included in done14d), -15d with today's UpdatedAt (excluded from done14d), -29d (for baseDone).
	items = append(items,
		ChartInputItem{
			Number: 40, Title: "Done 14d", Status: "done", Source: "github",
			CreatedAt: day(-20), UpdatedAt: day(-14),
			Transitions: []ChartTransition{
				{At: day(-20), Status: "backlog", Priority: pStr("P1")},
				{At: day(-14), Status: "done", Priority: nil},
			},
		},
		ChartInputItem{
			Number: 41, Title: "Done 15d commented", Status: "done", Source: "github",
			CreatedAt: day(-25), UpdatedAt: day(0),
			Transitions: []ChartTransition{
				{At: day(-25), Status: "backlog", Priority: pStr("P1")},
				{At: day(-15), Status: "done", Priority: nil},
			},
		},
		ChartInputItem{
			Number: 42, Title: "Done 35d", Status: "done", Source: "github",
			CreatedAt: day(-40), UpdatedAt: day(-35),
			Transitions: []ChartTransition{
				{At: day(-40), Status: "backlog", Priority: pStr("P1")},
				{At: day(-35), Status: "done", Priority: nil},
			},
		},
	)
	// >50 items in backlog to test maxAgingItemsPerColumn cap (50) + tie-breaking by Number ASC.
	for i := range 55 {
		items = append(items, ChartInputItem{
			Number: int32(100 + i), Title: fmt.Sprintf("Backlog %d", i), Status: "backlog", Source: "console",
			CreatedAt: day(-1), UpdatedAt: day(-1),
			Transitions: []ChartTransition{{At: day(-1), Status: "backlog", Priority: pStr("P3")}},
		})
	}

	rep, err := BuildCharts(items, ChartsOptions{Range: pStr("30d"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	colByName := map[string]ChartColumnAging{}
	for _, c := range rep.ColumnAging.Columns {
		colByName[c.Column] = c
	}
	stg := colByName["in_review"]
	if stg.Count != 4 || stg.MedianDays != 3 || stg.OldestDays != 5 || len(stg.OldestItems) != 4 || stg.OldestItems[0].Number != 20 {
		t.Fatalf("in_review = %+v", stg)
	}
	if stg.OldestItems[0].EffectivePriority == nil || *stg.OldestItems[0].EffectivePriority != "P1" || stg.OldestItems[0].Priority != nil {
		t.Fatalf("effective priority on aging item = %+v", stg.OldestItems[0])
	}
	ready := colByName["ready"]
	if ready.Count != 3 || ready.MedianDays != 4 || ready.OldestDays != 6 || ready.OldestItems[0].Number != 31 {
		t.Fatalf("ready = %+v", ready)
	}
	backlog := colByName["backlog"]
	if backlog.Count != 55 || len(backlog.OldestItems) != maxAgingItemsPerColumn || backlog.OldestItems[0].Number != 100 {
		t.Fatalf("backlog = count:%d oldestLen:%d first:%+v", backlog.Count, len(backlog.OldestItems), backlog.OldestItems[0])
	}
	doneAll := colByName["done"]
	if doneAll.Count != 3 || rep.ColumnAging.Done14d.Count != 1 || rep.ColumnAging.Done14d.OldestItems[0].Number != 40 {
		t.Fatalf("done=%+v done14d=%+v", doneAll, rep.ColumnAging.Done14d)
	}
	// CFD doneInRange subtracts baseDone (item 42 was done before 30d start).
	lastCfd := rep.CumulativeFlow[len(rep.CumulativeFlow)-1]
	if rep.CumulativeFlow[0].Done != 1 || rep.CumulativeFlow[0].DoneInRange != 0 || lastCfd.Done != 3 || lastCfd.DoneInRange != 2 {
		t.Fatalf("CFD done/doneInRange = first:%+v last:%+v", rep.CumulativeFlow[0], lastCfd)
	}
	// Complete burnup when scope == done (item 40,41,42 done) vs staging items (0 remainingToMerge? No, staging items remain).
	// Test ForecastDate == nil when all items are done.
	doneOnly, err := BuildCharts(items[7:10], ChartsOptions{Range: pStr("30d"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if doneOnly.Burnup.Summary.RemainingToMerge != 0 || doneOnly.Burnup.Summary.ForecastDate != nil {
		t.Fatalf("complete burnup summary = %+v", doneOnly.Burnup.Summary)
	}
}

func TestBuildChartsTransitionlessFallback(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	d := func(offset int) time.Time {
		return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
	}
	closedAt := d(-2)
	ghClosed := "closed"
	items := []ChartInputItem{
		// Open item moved without transition rows.
		{Number: 1, Title: "Open moved", Status: "in_progress", Priority: pStr("P1"), Source: "console", CreatedAt: d(-5), UpdatedAt: d(-1)},
		// Closing an issue does not mark its project work Done.
		{Number: 2, Title: "GH closed", Status: "in_review", Priority: pStr("P1"), Source: "github", GithubState: &ghClosed, CreatedAt: d(-6), UpdatedAt: d(-1), ClosedAt: &closedAt},
		// Closed same day without transition rows.
		{Number: 3, Title: "Same day close", Status: "done", Priority: pStr("P1"), Source: "console", CreatedAt: d(0), UpdatedAt: d(0)},
		// Backlog item without transition rows.
		{Number: 4, Title: "Backlog", Status: "backlog", Priority: pStr("P1"), Source: "console", CreatedAt: d(-3), UpdatedAt: d(-3)},
	}
	rep, err := BuildCharts(items, ChartsOptions{Range: pStr("all"), Scope: pStr("P1")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Burnup.Summary.Scope != 4 || rep.Burnup.Summary.Done != 1 {
		t.Fatalf("fallback summary = %+v", rep.Burnup.Summary)
	}
	colByName := map[string]ChartColumnAging{}
	for _, c := range rep.ColumnAging.Columns {
		colByName[c.Column] = c
	}
	if colByName["in_progress"].OldestDays != 1 || colByName["done"].Count != 1 || colByName["in_review"].Count != 1 || colByName["backlog"].OldestDays != 3 {
		t.Fatalf("fallback aging = %+v", colByName)
	}
}
