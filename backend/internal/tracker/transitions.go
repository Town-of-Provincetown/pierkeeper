package tracker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ReconstructedTransition is one chronological status and priority snapshot built from GitHub.
type ReconstructedTransition struct {
	At        time.Time
	Status    string
	Priority  *string
	OriginKey string
}

// Dropped issues leave the charts. Closing an issue never means it merged.
func chartStatus(status, state string, reason *string) string {
	if state == "closed" && reason != nil {
		switch *reason {
		case "not_planned":
			return "will_not_do"
		case "duplicate":
			return "duplicate"
		}
	}
	return status
}

func githubTransitionCreatedKey(repo string, issueNumber int32) string {
	return fmt.Sprintf("github:%s#%d:created", repo, issueNumber)
}

func githubTransitionBatchKey(repo string, issueNumber int32, batch []GitHubIssueEvent, at time.Time, batchIdx int) string {
	for i := len(batch) - 1; i >= 0; i-- {
		if batch[i].ID > 0 {
			return fmt.Sprintf("github:%s#%d:event:%d", repo, issueNumber, batch[i].ID)
		}
	}
	return fmt.Sprintf("github:%s#%d:at:%d:%d", repo, issueNumber, at.UnixNano(), batchIdx)
}

// ReconstructGitHubTransitions builds idempotent chronological transitions for one GitHub issue.
func ReconstructGitHubTransitions(repo string, is GitHubIssue, events []GitHubIssueEvent) []ReconstructedTransition {
	createdAt := is.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	createdKey := githubTransitionCreatedKey(repo, is.Number)
	// The issue timeline has priority and closure events but no project history.
	// Preserve existing snapshots. Place the current field value at its GitHub timestamp.
	var relevant []GitHubIssueEvent
	for _, ev := range events {
		if ev.CreatedAt.IsZero() {
			continue
		}
		switch ev.Event {
		case "labeled", "unlabeled":
			if ev.Label == nil || !slices.Contains(Priorities, ev.Label.Name) {
				continue
			}
		case "closed", "reopened":
		default:
			continue
		}
		relevant = append(relevant, ev)
	}
	if slices.Contains(BoardColumns, is.Project.Status) {
		at := is.Project.At
		if at.IsZero() {
			at = createdAt
		}
		relevant = append(relevant, GitHubIssueEvent{Event: "project", CreatedAt: at})
	}
	if is.State == "closed" && is.ClosedAt != nil {
		relevant = append(relevant, GitHubIssueEvent{Event: "closed", CreatedAt: *is.ClosedAt, StateReason: is.StateReason})
	}
	slices.SortStableFunc(relevant, func(a, b GitHubIssueEvent) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	status, state := "backlog", "open"
	var reason, prio *string
	_, prio, _, _ = parseGitHubIssueLabels(is.Labels)
	for _, ev := range relevant {
		if ev.Label != nil && ev.Event == "labeled" {
			prio = nil
			break
		}
	}
	applyEvent := func(ev GitHubIssueEvent) {
		switch ev.Event {
		case "labeled":
			p := ev.Label.Name
			prio = &p
		case "unlabeled":
			if deref(prio) == ev.Label.Name {
				prio = nil
			}
		case "project":
			status = is.Project.Status
		case "closed":
			state = "closed"
			reason = ev.StateReason
			if reason == nil && is.State == "closed" {
				reason = is.StateReason
			}
		case "reopened":
			state = "open"
			reason = nil
		}
	}
	snapshot := func() (string, *string) { return chartStatus(status, state, reason), prio }
	pos := 0
	for pos < len(relevant) && !relevant[pos].CreatedAt.UTC().After(createdAt) {
		applyEvent(relevant[pos])
		pos++
	}

	curStatus, curPrio := snapshot()
	out := []ReconstructedTransition{{
		At:        createdAt,
		Status:    curStatus,
		Priority:  curPrio,
		OriginKey: createdKey,
	}}

	batchIdx := 0
	for pos < len(relevant) {
		batchAt := relevant[pos].CreatedAt.UTC()
		start := pos
		for pos < len(relevant) && relevant[pos].CreatedAt.UTC().Equal(batchAt) {
			applyEvent(relevant[pos])
			pos++
		}
		nextStatus, nextPrio := snapshot()
		if nextStatus != curStatus || deref(nextPrio) != deref(curPrio) {
			out = append(out, ReconstructedTransition{
				At:        batchAt,
				Status:    nextStatus,
				Priority:  nextPrio,
				OriginKey: githubTransitionBatchKey(repo, is.Number, relevant[start:pos], batchAt, batchIdx),
			})
			curStatus = nextStatus
			curPrio = nextPrio
		}
		batchIdx++
	}

	return out
}

func backfillGitHubTransitions(ctx context.Context, q *gen.Queries, repo string, itemID uuid.UUID, is GitHubIssue, events []GitHubIssueEvent) error {
	steps := ReconstructGitHubTransitions(repo, is, events)
	if len(steps) == 0 {
		return nil
	}
	existing, err := q.ListTrackerItemTransitions(ctx, itemID)
	if err != nil {
		return err
	}
	hasKey := make(map[string]bool, len(existing))
	claimed := make([]bool, len(existing))
	for _, row := range existing {
		if row.OriginKey != nil {
			hasKey[*row.OriginKey] = true
		}
	}
	for _, step := range steps {
		if hasKey[step.OriginKey] {
			continue
		}
		if idx := matchUnkeyedTransition(existing, claimed, step); idx >= 0 {
			claimed[idx] = true
			hasKey[step.OriginKey] = true
			if err := q.AdoptTrackerItemTransitionOriginKey(ctx, gen.AdoptTrackerItemTransitionOriginKeyParams{
				ID:        existing[idx].ID,
				OriginKey: step.OriginKey,
				At:        pgtype.Timestamptz{Time: step.At, Valid: true},
			}); err != nil {
				return err
			}
			continue
		}
		key := step.OriginKey
		if err := q.InsertTrackerItemTransition(ctx, gen.InsertTrackerItemTransitionParams{
			ItemID:    itemID,
			Status:    step.Status,
			At:        pgtype.Timestamptz{Time: step.At, Valid: true},
			Priority:  step.Priority,
			OriginKey: &key,
		}); err != nil {
			return err
		}
		hasKey[step.OriginKey] = true
	}
	return nil
}

func matchUnkeyedTransition(existing []gen.TrackerItemTransition, claimed []bool, step ReconstructedTransition) int {
	for i, row := range existing {
		if claimed[i] || row.OriginKey != nil {
			continue
		}
		if row.Status != step.Status || deref(row.Priority) != deref(step.Priority) {
			continue
		}
		diff := row.At.Time.Sub(step.At)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 5*time.Second {
			return i
		}
	}
	return -1
}

func recordInitialTransition(ctx context.Context, q *gen.Queries, itemID uuid.UUID, at pgtype.Timestamptz, status string, priority *string) error {
	return q.InsertTrackerItemTransition(ctx, gen.InsertTrackerItemTransitionParams{
		ItemID:   itemID,
		At:       at,
		Status:   status,
		Priority: priority,
	})
}

func recordLiveTransition(ctx context.Context, q *gen.Queries, item gen.TrackerItem, at pgtype.Timestamptz, nextStatus string, nextPriority *string) error {
	latest, err := q.GetLatestTrackerItemTransition(ctx, item.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		baselineStatus := item.Status
		if err := q.InsertTrackerItemTransition(ctx, gen.InsertTrackerItemTransitionParams{
			ItemID:   item.ID,
			At:       item.CreatedAt,
			Status:   baselineStatus,
			Priority: item.Priority,
		}); err != nil {
			return err
		}
		if baselineStatus == nextStatus && deref(item.Priority) == deref(nextPriority) {
			return nil
		}
		return q.InsertTrackerItemTransition(ctx, gen.InsertTrackerItemTransitionParams{
			ItemID:   item.ID,
			At:       at,
			Status:   nextStatus,
			Priority: nextPriority,
		})
	} else if err != nil {
		return err
	}
	if latest.Status == nextStatus && deref(latest.Priority) == deref(nextPriority) {
		return nil
	}
	return q.InsertTrackerItemTransition(ctx, gen.InsertTrackerItemTransitionParams{
		ItemID:   item.ID,
		At:       at,
		Status:   nextStatus,
		Priority: nextPriority,
	})
}
