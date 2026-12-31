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
	ID              uuid.UUID
	OccurredAt      time.Time
	EntryType, Note string
	EvidenceCount   int
	Subjects        []SubjectTag
}

// SummaryTail is the sentence of an entry's feed row, without the name of the person.
func (e LogEntryUpdate) SummaryTail() string {
	tail := "added a log entry"
	if e.EntryType != "observation" {
		tail = "logged a harbor " + e.EntryType
	}
	if e.Note != "" {
		return tail + ": " + Excerpt(e.Note, 90)
	}
	if e.EvidenceCount > 0 {
		return tail + " with evidence"
	}
	return tail
}

func (e LogEntryUpdate) Detail() map[string]any {
	return map[string]any{
		"entryId":       e.ID.String(),
		"entryType":     e.EntryType,
		"evidenceCount": e.EvidenceCount,
	}
}

// UpdateLogEntry changes the feed row of a staff log entry in the caller's transaction. An
// entry has one row, always in its current form. Like Record, it never fails the action.
func UpdateLogEntry(ctx context.Context, q *gen.Queries, tid uuid.UUID, u LogEntryUpdate) error {
	return Guard(ctx, q, "log_entry.created", func() error {
		return u.apply(ctx, q, tid)
	})
}

func (u LogEntryUpdate) apply(ctx context.Context, q *gen.Queries, tid uuid.UUID) error {
	detail, err := json.Marshal(u.Detail())
	if err != nil {
		return fmt.Errorf("feed: detail of a log entry: %w", err)
	}
	id, err := q.UpdateLogEntryActivity(ctx, gen.UpdateLogEntryActivityParams{
		ToEntryID:   u.ID,
		OccurredAt:  pgtype.Timestamptz{Time: u.OccurredAt, Valid: true},
		SummaryTail: validText(u.SummaryTail()), Detail: detail,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("feed: log entry %s has no row", u.ID)
	}
	if err != nil {
		return fmt.Errorf("feed: update the row of a log entry: %w", err)
	}
	if err := q.DeleteActivitySubjectTags(ctx, id); err != nil {
		return fmt.Errorf("feed: clear the subject tags of a log entry: %w", err)
	}
	return WriteSubjectTags(ctx, q, tid, id, u.Subjects)
}

func refreshCorrectedEntries(ctx context.Context, q *gen.Queries) error {
	rows, err := q.ListPendingLogEntryCorrections(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	links, err := q.ListLogEntrySubjectsByEntryIDs(ctx, ids)
	if err != nil {
		return err
	}
	tags := make(map[uuid.UUID][]SubjectTag)
	for _, link := range links {
		tags[link.LogEntryID] = append(tags[link.LogEntryID], SubjectTag{Kind: SubjectKind(link.SubjectKind), ID: link.SubjectID})
	}
	for _, row := range rows {
		update := LogEntryUpdate{
			ID: row.ID, OccurredAt: row.OccurredAt.Time, EntryType: row.EntryType, Note: row.Note,
			EvidenceCount: int(row.EvidenceCount), Subjects: tags[row.ID],
		}
		if err := update.apply(ctx, q, row.TenantID); err != nil {
			return err
		}
	}
	return nil
}

// TouchLogEntries sends the rows of these entries to every open Logbook again. Use it when the
// files or the incidents of an entry change.
func TouchLogEntries(ctx context.Context, q *gen.Queries, entryIDs []uuid.UUID) error {
	if len(entryIDs) == 0 {
		return nil
	}
	return Guard(ctx, q, "log_entry.created", func() error { return q.TouchLogEntryActivity(ctx, entryIDs) })
}
