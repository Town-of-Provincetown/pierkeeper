package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// LogEntryUpdate is the current form of a staff log entry, for its one feed row.
type LogEntryUpdate struct {
	FromID, ToID uuid.UUID // the version the row shows now, and the version to show
	OccurredAt   time.Time
	SummaryTail  string // the sentence after the name of the person who wrote the entry
	Subjects     []SubjectTag
	Detail       map[string]any
}

// UpdateLogEntry changes the feed row of a staff log entry in the caller's transaction. An
// entry has one row, always in its current form. Like Record, it never fails the action.
func UpdateLogEntry(ctx context.Context, q *gen.Queries, tid uuid.UUID, u LogEntryUpdate) error {
	return Guard(ctx, q, "log_entry.created", func() error {
		detail, err := json.Marshal(u.Detail)
		if err != nil {
			return fmt.Errorf("feed: detail of a log entry: %w", err)
		}
		id, err := q.UpdateLogEntryActivity(ctx, gen.UpdateLogEntryActivityParams{
			FromEntryID: u.FromID, ToEntryID: u.ToID,
			OccurredAt:  pgtype.Timestamptz{Time: u.OccurredAt, Valid: true},
			SummaryTail: validText(u.SummaryTail), Detail: detail,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("feed: log entry %s has no row", u.FromID)
		}
		if err != nil {
			return fmt.Errorf("feed: update the row of a log entry: %w", err)
		}
		if err := q.DeleteActivitySubjectTags(ctx, id); err != nil {
			return fmt.Errorf("feed: clear the subject tags of a log entry: %w", err)
		}
		return WriteSubjectTags(ctx, q, tid, id, u.Subjects)
	})
}

// TouchLogEntries sends the rows of these entries to every open Logbook again. Use it when the
// files or the incidents of an entry change.
func TouchLogEntries(ctx context.Context, q *gen.Queries, entryIDs []uuid.UUID) error {
	if len(entryIDs) == 0 {
		return nil
	}
	return Guard(ctx, q, "log_entry.created", func() error { return q.TouchLogEntryActivity(ctx, entryIDs) })
}
