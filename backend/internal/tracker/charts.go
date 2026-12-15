package tracker

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ChartRanges lists the supported time windows for tracker charts.
var ChartRanges = []string{"30d", "90d", "6m", "all"}

// ChartScopes lists the supported priority scopes for launch burnup.
var ChartScopes = []string{"P1", "P1+P2", "all"}

const (
	defaultChartRange      = "90d"
	defaultChartScope      = "P1"
	doneAgingWindowDays    = 14
	paceWindowDays         = 28
	maxAgingItemsPerColumn = 50
)

// ChartsOptions configures the tracker chart filters, date window, and burnup scope.
type ChartsOptions struct {
	Filter
	Range                 *string
	Scope                 *string
	KeepEffectivePriority *bool
}

// ChartTransition is one chronological status and priority snapshot for an item.
type ChartTransition struct {
	At       time.Time
	Status   string
	Priority *string
}

// ChartInputItem holds one item and its transition history for chart calculation.
type ChartInputItem struct {
	Number            int32
	Title             string
	Status            string
	Priority          *string
	Source            string
	GithubIssueNumber *int32
	GithubState       *string
	GithubURL         string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ClosedAt          *time.Time
	Transitions       []ChartTransition
}

// ChartBurnupPoint holds the daily UTC counts for launch burnup.
type ChartBurnupPoint struct {
	Date        string
	Scope       int32
	StagingPlus int32
	Done        int32
}

// ChartBurnupSummary holds current launch totals and the four-week pace forecast.
type ChartBurnupSummary struct {
	Scope            int32
	StagingPlus      int32
	Done             int32
	OnStaging        int32
	RemainingToBuild int32
	RemainingToProd  int32
	ClosedLast28Days int32
	WeeklyPace       float64
	ForecastDate     *string
}

// ChartBurnup holds the daily burnup series and summary tiles.
type ChartBurnup struct {
	Series  []ChartBurnupPoint
	Summary ChartBurnupSummary
}

// ChartAgingItem describes one item waiting in a column.
type ChartAgingItem struct {
	Number            int32
	Title             string
	Status            string
	Priority          *string
	EffectivePriority *string
	AgeDays           int32
	EnteredAt         time.Time
	GithubIssueNumber *int32
	GithubURL         string
}

// ChartColumnAging holds live counts and age statistics for one board column.
type ChartColumnAging struct {
	Column      string
	Count       int32
	MedianDays  int32
	OldestDays  int32
	OldestItems []ChartAgingItem
}

// ChartAging holds column aging for the seven board columns plus done within 14 days.
type ChartAging struct {
	Columns []ChartColumnAging
	Done14d ChartColumnAging
}

// ChartCfdPoint holds daily UTC column counts for the cumulative flow diagram.
type ChartCfdPoint struct {
	Date           string
	Backlog          int32
	Refinement       int32
	RefinementReview int32
	Ready            int32
	InProgress     int32
	StagingReview  int32
	ReadyToPromote int32
	Done           int32
	DoneInRange    int32
}

// ChartsReport holds the launch burnup, column aging, and cumulative flow series.
type ChartsReport struct {
	AsOfDate              string
	GeneratedAt           time.Time
	Range                 string
	Scope                 string
	KeepEffectivePriority bool
	Burnup                ChartBurnup
	ColumnAging           ChartAging
	CumulativeFlow        []ChartCfdPoint
}

// Charts loads filtered tracker items and transitions, then computes the chart series.
func (s *Service) Charts(ctx context.Context, opts ChartsOptions) (ChartsReport, error) {
	p, rangeVal, scopeVal, keepEff, err := parseChartsOptions(opts)
	if err != nil {
		return ChartsReport{}, err
	}
	rows, err := s.store.Queries().ListTrackerItemsForCharts(ctx, gen.ListTrackerItemsForChartsParams{
		Kind:        p.Kind,
		Status:      p.Status,
		Open:        p.Open,
		Area:        p.Area,
		SourceGroup: p.SourceGroup,
		Q:           p.Q,
	})
	if err != nil {
		return ChartsReport{}, err
	}

	byItem := map[uuid.UUID][]ChartTransition{}
	if len(rows) > 0 {
		ids := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		trRows, err := s.store.Queries().ListTrackerItemTransitionsForItems(ctx, ids)
		if err != nil {
			return ChartsReport{}, err
		}
		for _, tr := range trRows {
			byItem[tr.ItemID] = append(byItem[tr.ItemID], ChartTransition{
				At:       tr.At.Time.UTC(),
				Status:   tr.Status,
				Priority: tr.Priority,
			})
		}
	}

	inputs := make([]ChartInputItem, 0, len(rows))
	for _, r := range rows {
		var closedAt *time.Time
		if r.ClosedAt.Valid {
			t := r.ClosedAt.Time.UTC()
			closedAt = &t
		}
		inputs = append(inputs, ChartInputItem{
			Number:            r.Number,
			Title:             r.Title,
			Status:            r.Status,
			Priority:          r.Priority,
			Source:            r.Source,
			GithubIssueNumber: r.GithubIssueNumber,
			GithubState:       r.GithubState,
			GithubURL:         r.GithubUrl,
			CreatedAt:         r.CreatedAt.Time.UTC(),
			UpdatedAt:         r.UpdatedAt.Time.UTC(),
			ClosedAt:          closedAt,
			Transitions:       byItem[r.ID],
		})
	}
	return buildChartsWithParsed(inputs, p.Priority, rangeVal, scopeVal, keepEff, time.Now().UTC()), nil
}

// BuildCharts computes launch burnup, column aging, and cumulative flow from item histories.
func BuildCharts(items []ChartInputItem, opts ChartsOptions, now time.Time) (ChartsReport, error) {
	p, rangeVal, scopeVal, keepEff, err := parseChartsOptions(opts)
	if err != nil {
		return ChartsReport{}, err
	}
	return buildChartsWithParsed(items, p.Priority, rangeVal, scopeVal, keepEff, now), nil
}

func parseChartsOptions(opts ChartsOptions) (gen.ListTrackerItemsParams, string, string, bool, error) {
	p, err := parseFilter(opts.Filter)
	if err != nil {
		return p, "", "", false, err
	}
	rangeVal := defaultChartRange
	if v := trimmed(opts.Range); v != nil {
		if !slices.Contains(ChartRanges, *v) {
			return p, "", "", false, bad("range", "Choose 30d, 90d, 6m or all.")
		}
		rangeVal = *v
	}
	scopeVal := defaultChartScope
	if v := trimmed(opts.Scope); v != nil {
		if !slices.Contains(ChartScopes, *v) {
			return p, "", "", false, bad("scope", "Choose P1, P1+P2 or all.")
		}
		scopeVal = *v
	}
	keepEff := true
	if opts.KeepEffectivePriority != nil {
		keepEff = *opts.KeepEffectivePriority
	}
	return p, rangeVal, scopeVal, keepEff, nil
}

type preparedChartItem struct {
	raw             ChartInputItem
	createdAt       time.Time
	transitions     []ChartTransition
	currentStatus   string
	currentPriority *string
	effectivePrio   *string
	enteredAt       time.Time
	enteredDay      time.Time
	ageDays         int32
	matchesPriority bool
}

func prepareChartItems(items []ChartInputItem, priorityFilter *string, keepEffective bool, today, todayEnd time.Time) []preparedChartItem {
	out := make([]preparedChartItem, 0, len(items))
	for _, it := range items {
		createdAt := it.CreatedAt.UTC()
		if !createdAt.Before(todayEnd) {
			continue
		}
		tr := normalizeChartTransitions(it, createdAt)
		curStatus, curPrio, effPrio, enteredAt := evaluateUntil(tr, todayEnd, keepEffective)
		enteredDay := utcDay(enteredAt)
		ageDays := int32(0)
		if today.After(enteredDay) {
			ageDays = int32(today.Sub(enteredDay) / (24 * time.Hour))
		}
		matchesPrio := priorityFilter == nil || (effPrio != nil && *effPrio == *priorityFilter)
		out = append(out, preparedChartItem{
			raw:             it,
			createdAt:       createdAt,
			transitions:     tr,
			currentStatus:   curStatus,
			currentPriority: curPrio,
			effectivePrio:   effPrio,
			enteredAt:       enteredAt,
			enteredDay:      enteredDay,
			ageDays:         ageDays,
			matchesPriority: matchesPrio,
		})
	}
	return out
}

func normalizeChartTransitions(it ChartInputItem, createdAt time.Time) []ChartTransition {
	if len(it.Transitions) > 0 {
		tr := make([]ChartTransition, len(it.Transitions))
		for i, row := range it.Transitions {
			tr[i] = ChartTransition{
				At:       row.At.UTC(),
				Status:   row.Status,
				Priority: row.Priority,
			}
		}
		slices.SortStableFunc(tr, func(a, b ChartTransition) int {
			return a.At.Compare(b.At)
		})
		return tr
	}
	curStatus := it.Status
	if it.Source == "github" && it.GithubState != nil && *it.GithubState == "closed" && !Closed(curStatus) {
		curStatus = "done"
	}
	if Closed(curStatus) {
		closeAt := it.UpdatedAt.UTC()
		if it.ClosedAt != nil && !it.ClosedAt.IsZero() {
			closeAt = it.ClosedAt.UTC()
		}
		if closeAt.After(createdAt) {
			return []ChartTransition{
				{At: createdAt, Status: "backlog", Priority: it.Priority},
				{At: closeAt, Status: curStatus, Priority: it.Priority},
			}
		}
		return []ChartTransition{{At: createdAt, Status: curStatus, Priority: it.Priority}}
	}
	updatedAt := it.UpdatedAt.UTC()
	if curStatus != "backlog" && updatedAt.After(createdAt) {
		return []ChartTransition{
			{At: createdAt, Status: "backlog", Priority: it.Priority},
			{At: updatedAt, Status: curStatus, Priority: it.Priority},
		}
	}
	return []ChartTransition{{At: createdAt, Status: curStatus, Priority: it.Priority}}
}

func evaluateUntil(tr []ChartTransition, end time.Time, keepEffective bool) (status string, curPrio, effPrio *string, enteredAt time.Time) {
	status = tr[0].Status
	curPrio = tr[0].Priority
	effPrio = tr[0].Priority
	enteredAt = tr[0].At
	for _, step := range tr {
		if !step.At.Before(end) {
			break
		}
		if step.Status != status {
			enteredAt = step.At
		}
		status = step.Status
		curPrio = step.Priority
		if step.Priority != nil {
			effPrio = step.Priority
		}
	}
	if !keepEffective {
		effPrio = curPrio
	}
	return status, curPrio, effPrio, enteredAt
}

type itemSweepCursor struct {
	idx         int
	active      bool
	status      string
	curPriority *string
	effPriority *string
}

func (c *itemSweepCursor) advance(item preparedChartItem, dayEnd time.Time, keepEffective bool) (string, *string, bool) {
	if !item.createdAt.Before(dayEnd) {
		return "", nil, false
	}
	if !c.active {
		c.active = true
		c.status = item.transitions[0].Status
		c.curPriority = item.transitions[0].Priority
		c.effPriority = item.transitions[0].Priority
	}
	for c.idx < len(item.transitions) && item.transitions[c.idx].At.Before(dayEnd) {
		step := item.transitions[c.idx]
		c.status = step.Status
		c.curPriority = step.Priority
		if step.Priority != nil {
			c.effPriority = step.Priority
		}
		c.idx++
	}
	eff := c.curPriority
	if keepEffective {
		eff = c.effPriority
	}
	return c.status, eff, true
}

func buildChartsWithParsed(items []ChartInputItem, priorityFilter *string, rangeVal, scopeVal string, keepEffective bool, now time.Time) ChartsReport {
	nowUTC := now.UTC()
	today := utcDay(nowUTC)
	todayEnd := today.AddDate(0, 0, 1)

	prepared := prepareChartItems(items, priorityFilter, keepEffective, today, todayEnd)
	startDay := chartStartDay(prepared, priorityFilter, rangeVal, today)
	numDays := int(today.Sub(startDay)/(24*time.Hour)) + 1

	cursors := make([]itemSweepCursor, len(prepared))
	burnupSeries := make([]ChartBurnupPoint, 0, numDays)
	cfdSeries := make([]ChartCfdPoint, 0, numDays)
	var baseDone int32

	for i := range numDays {
		curDay := startDay.AddDate(0, 0, i)
		curDayEnd := curDay.AddDate(0, 0, 1)
		dateStr := curDay.Format("2006-01-02")

		bp := ChartBurnupPoint{Date: dateStr}
		cfd := ChartCfdPoint{Date: dateStr}

		for j := range prepared {
			st, effPrio, exists := cursors[j].advance(prepared[j], curDayEnd, keepEffective)
			if !exists {
				continue
			}
			if st != "will_not_do" && st != "duplicate" && matchesBurnupScope(effPrio, priorityFilter, scopeVal) {
				bp.Scope++
				switch st {
				case "done":
					bp.Done++
					bp.StagingPlus++
				case "staging_review", "ready_to_promote":
					bp.StagingPlus++
				}
			}
			if prepared[j].matchesPriority {
				switch st {
				case "backlog":
					cfd.Backlog++
				case "refinement":
					cfd.Refinement++
				case "refinement_review":
					cfd.RefinementReview++
				case "ready":
					cfd.Ready++
				case "in_progress":
					cfd.InProgress++
				case "staging_review":
					cfd.StagingReview++
				case "ready_to_promote":
					cfd.ReadyToPromote++
				case "done":
					cfd.Done++
				}
			}
		}

		if i == 0 {
			baseDone = cfd.Done
		}
		if cfd.Done > baseDone {
			cfd.DoneInRange = cfd.Done - baseDone
		}
		burnupSeries = append(burnupSeries, bp)
		cfdSeries = append(cfdSeries, cfd)
	}

	latest := burnupSeries[len(burnupSeries)-1]
	done28Ago := countDoneAt(prepared, today.AddDate(0, 0, -paceWindowDays).AddDate(0, 0, 1), priorityFilter, scopeVal, keepEffective)
	closedLast28 := max(int32(0), latest.Done-done28Ago)
	weeklyPace := float64(closedLast28) / 4.0
	onStaging := max(int32(0), latest.StagingPlus-latest.Done)
	remainingToBuild := max(int32(0), latest.Scope-latest.StagingPlus)
	remainingToProd := max(int32(0), latest.Scope-latest.Done)

	var forecastDate *string
	if weeklyPace > 0 && remainingToProd > 0 {
		daysNeeded := int(math.Round((float64(remainingToProd) / weeklyPace) * 7.0))
		if daysNeeded < 1 {
			daysNeeded = 1
		}
		fd := today.AddDate(0, 0, daysNeeded).Format("2006-01-02")
		forecastDate = &fd
	}

	return ChartsReport{
		AsOfDate:              today.Format("2006-01-02"),
		GeneratedAt:           nowUTC,
		Range:                 rangeVal,
		Scope:                 scopeVal,
		KeepEffectivePriority: keepEffective,
		Burnup: ChartBurnup{
			Series: burnupSeries,
			Summary: ChartBurnupSummary{
				Scope:            latest.Scope,
				StagingPlus:      latest.StagingPlus,
				Done:             latest.Done,
				OnStaging:        onStaging,
				RemainingToBuild: remainingToBuild,
				RemainingToProd:  remainingToProd,
				ClosedLast28Days: closedLast28,
				WeeklyPace:       weeklyPace,
				ForecastDate:     forecastDate,
			},
		},
		ColumnAging:    buildColumnAging(prepared, today),
		CumulativeFlow: cfdSeries,
	}
}

func chartStartDay(items []preparedChartItem, priorityFilter *string, rangeVal string, today time.Time) time.Time {
	switch rangeVal {
	case "30d":
		return today.AddDate(0, 0, -29)
	case "90d":
		return today.AddDate(0, 0, -89)
	case "6m":
		return today.AddDate(0, 0, -179)
	default: // "all"
		start := today
		for _, it := range items {
			if !itemMatchesPriorityEver(it, priorityFilter) {
				continue
			}
			d := utcDay(it.createdAt)
			if t0 := utcDay(it.transitions[0].At); t0.Before(d) {
				d = t0
			}
			if d.Before(start) {
				start = d
			}
		}
		return start
	}
}

func itemMatchesPriorityEver(it preparedChartItem, priorityFilter *string) bool {
	if priorityFilter == nil || it.matchesPriority {
		return true
	}
	for _, tr := range it.transitions {
		if tr.Priority != nil && *tr.Priority == *priorityFilter {
			return true
		}
	}
	return false
}

func countDoneAt(items []preparedChartItem, dayEnd time.Time, priorityFilter *string, scopeVal string, keepEffective bool) int32 {
	var done int32
	for _, it := range items {
		if !it.createdAt.Before(dayEnd) {
			continue
		}
		st, _, effPrio, _ := evaluateUntil(it.transitions, dayEnd, keepEffective)
		if st == "done" && matchesBurnupScope(effPrio, priorityFilter, scopeVal) {
			done++
		}
	}
	return done
}

func matchesBurnupScope(effPrio, priorityFilter *string, scopeVal string) bool {
	if priorityFilter != nil {
		return effPrio != nil && *effPrio == *priorityFilter
	}
	switch scopeVal {
	case "P1":
		return effPrio != nil && *effPrio == "P1"
	case "P1+P2":
		return effPrio != nil && (*effPrio == "P1" || *effPrio == "P2")
	default:
		return true
	}
}

func buildColumnAging(items []preparedChartItem, today time.Time) ChartAging {
	byCol := make(map[string][]preparedChartItem, len(BoardColumns))
	cutoff14d := today.AddDate(0, 0, -doneAgingWindowDays)
	var done14dItems []preparedChartItem

	for _, it := range items {
		if !it.matchesPriority {
			continue
		}
		if !slices.Contains(BoardColumns, it.currentStatus) {
			continue
		}
		byCol[it.currentStatus] = append(byCol[it.currentStatus], it)
		if it.currentStatus == "done" && !it.enteredDay.Before(cutoff14d) {
			done14dItems = append(done14dItems, it)
		}
	}

	cols := make([]ChartColumnAging, 0, len(BoardColumns))
	for _, col := range BoardColumns {
		cols = append(cols, summarizeAgingBucket(col, byCol[col]))
	}
	return ChartAging{
		Columns: cols,
		Done14d: summarizeAgingBucket("done", done14dItems),
	}
}

func summarizeAgingBucket(col string, items []preparedChartItem) ChartColumnAging {
	if len(items) == 0 {
		return ChartColumnAging{
			Column:      col,
			OldestItems: []ChartAgingItem{},
		}
	}
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b preparedChartItem) int {
		if c := cmp.Compare(b.ageDays, a.ageDays); c != 0 {
			return c
		}
		return cmp.Compare(a.raw.Number, b.raw.Number)
	})
	count := len(sorted)
	var median int32
	if count%2 == 1 {
		median = sorted[count/2].ageDays
	} else {
		median = (sorted[count/2-1].ageDays + sorted[count/2].ageDays + 1) / 2
	}
	limit := min(count, maxAgingItemsPerColumn)
	oldestItems := make([]ChartAgingItem, 0, limit)
	for _, it := range sorted[:limit] {
		oldestItems = append(oldestItems, ChartAgingItem{
			Number:            it.raw.Number,
			Title:             it.raw.Title,
			Status:            it.currentStatus,
			Priority:          it.currentPriority,
			EffectivePriority: it.effectivePrio,
			AgeDays:           it.ageDays,
			EnteredAt:         it.enteredAt,
			GithubIssueNumber: it.raw.GithubIssueNumber,
			GithubURL:         it.raw.GithubURL,
		})
	}
	return ChartColumnAging{
		Column:      col,
		Count:       int32(count),
		MedianDays:  median,
		OldestDays:  sorted[0].ageDays,
		OldestItems: oldestItems,
	}
}

func utcDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
