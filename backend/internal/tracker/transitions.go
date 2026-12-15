package tracker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

func closedGitHubStatus(reason *string) string {
	if reason == nil {
		return "done"
	}
	switch strings.ToLower(strings.TrimSpace(*reason)) {
	case "not_planned":
		return "will_not_do"
	case "duplicate":
		return "duplicate"
	default:
		return "done"
	}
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
	issueClosed := strings.EqualFold(strings.TrimSpace(is.State), "closed")

	var relevant []GitHubIssueEvent
	for _, ev := range events {
		switch ev.Event {
		case "labeled", "unlabeled", "closed", "reopened":
			if ev.CreatedAt.IsZero() {
				continue
			}
			relevant = append(relevant, ev)
		}
	}
	slices.SortStableFunc(relevant, func(a, b GitHubIssueEvent) int {
		if c := a.CreatedAt.UTC().Compare(b.CreatedAt.UTC()); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	if len(relevant) == 0 {
		_, openStatus, hasStatus, prio, _, _ := parseGitHubIssueLabels(is.Labels)
		if !hasStatus {
			openStatus = "backlog"
		}
		if !issueClosed {
			return []ReconstructedTransition{{
				At:        createdAt,
				Status:    openStatus,
				Priority:  prio,
				OriginKey: createdKey,
			}}
		}
		closedSt := closedGitHubStatus(is.StateReason)
		if is.ClosedAt != nil && !is.ClosedAt.IsZero() && is.ClosedAt.UTC().After(createdAt) {
			return []ReconstructedTransition{
				{
					At:        createdAt,
					Status:    openStatus,
					Priority:  prio,
					OriginKey: createdKey,
				},
				{
					At:        is.ClosedAt.UTC(),
					Status:    closedSt,
					Priority:  prio,
					OriginKey: fmt.Sprintf("github:%s#%d:closed", repo, is.Number),
				},
			}
		}
		return []ReconstructedTransition{{
			At:        createdAt,
			Status:    closedSt,
			Priority:  prio,
			OriginKey: createdKey,
		}}
	}

	// If the final close event omitted state_reason, use the issue's current state_reason.
	lastFinalCloseIdx := -1
	for i, ev := range relevant {
		switch ev.Event {
		case "closed":
			lastFinalCloseIdx = i
		case "reopened":
			lastFinalCloseIdx = -1
		}
	}

	var activeLabels []GitHubLabel
	var isClosed bool
	var closedStatus string

	applyEvent := func(idx int, ev GitHubIssueEvent) {
		switch ev.Event {
		case "labeled":
			if ev.Label == nil {
				return
			}
			name := strings.TrimSpace(ev.Label.Name)
			if name == "" {
				return
			}
			activeLabels = slices.DeleteFunc(activeLabels, func(l GitHubLabel) bool { return l.Name == name })
			activeLabels = append(activeLabels, GitHubLabel{Name: name})
		case "unlabeled":
			if ev.Label == nil {
				return
			}
			name := strings.TrimSpace(ev.Label.Name)
			if name == "" {
				return
			}
			before := len(activeLabels)
			activeLabels = slices.DeleteFunc(activeLabels, func(l GitHubLabel) bool { return l.Name == name })
			// When a repository renames a status: label, remove any active label for that column.
			if len(activeLabels) == before {
				if col := githubColumns[name]; col != "" {
					activeLabels = slices.DeleteFunc(activeLabels, func(l GitHubLabel) bool {
						return githubColumns[l.Name] == col
					})
				}
			}
		case "closed":
			isClosed = true
			reason := ev.StateReason
			if (reason == nil || strings.TrimSpace(*reason) == "") && idx == lastFinalCloseIdx && issueClosed {
				reason = is.StateReason
			}
			closedStatus = closedGitHubStatus(reason)
		case "reopened":
			isClosed = false
			closedStatus = ""
		}
	}

	snapshot := func() (string, *string) {
		_, st, hasSt, prio, _, _ := parseGitHubIssueLabels(activeLabels)
		if !hasSt {
			st = "backlog"
		}
		if isClosed {
			st = closedStatus
		}
		return st, prio
	}

	pos := 0
	for pos < len(relevant) && !relevant[pos].CreatedAt.UTC().After(createdAt) {
		applyEvent(pos, relevant[pos])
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
			applyEvent(pos, relevant[pos])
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

	if issueClosed && !isClosed {
		closeAt := is.UpdatedAt.UTC()
		if is.ClosedAt != nil && !is.ClosedAt.IsZero() {
			closeAt = is.ClosedAt.UTC()
		}
		if closeAt.Before(createdAt) {
			closeAt = createdAt
		}
		closedSt := closedGitHubStatus(is.StateReason)
		if closedSt != curStatus {
			out = append(out, ReconstructedTransition{
				At:        closeAt,
				Status:    closedSt,
				Priority:  curPrio,
				OriginKey: fmt.Sprintf("github:%s#%d:closed", repo, is.Number),
			})
		}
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
		if item.Source == "github" && item.GithubState != nil && *item.GithubState == "closed" && !Closed(baselineStatus) {
			baselineStatus = "done"
		}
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
