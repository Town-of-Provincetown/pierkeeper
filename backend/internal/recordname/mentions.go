package recordname

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Mention is an "@" name in a staff text and the person or the vessel that it means.
type Mention struct {
	Name, Kind string
	ID         uuid.UUID
}

var (
	ErrNotFound  = errors.New("recordname: the municipality does not know this record")
	ErrOtherName = errors.New("recordname: the record has another name")
)

// SaveMention keeps which record a name means. The name must be the name or the label that the
// record has now, so a person cannot point a name to a wrong record.
func SaveMention(ctx context.Context, q *gen.Queries, tid uuid.UUID, m Mention) error {
	find := Vessels
	if m.Kind == "person" {
		find = People
	}
	names, err := find(ctx, q, []uuid.UUID{m.ID})
	if err != nil {
		return err
	}
	n, ok := names[m.ID]
	if !ok {
		return ErrNotFound
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" || (m.Name != strings.TrimSpace(n.Label) && m.Name != strings.TrimSpace(n.Name)) {
		return ErrOtherName
	}
	return q.SaveRecordMention(ctx, gen.SaveRecordMentionParams{TenantID: tid, Name: m.Name, SubjectKind: m.Kind, SubjectID: m.ID})
}

// FindMentions gives the linked names that these texts start with. A text is what comes after "@".
func FindMentions(ctx context.Context, q *gen.Queries, texts []string) ([]Mention, error) {
	rows, err := q.FindRecordMentions(ctx, texts)
	if err != nil {
		return nil, err
	}
	out := make([]Mention, 0, len(rows))
	for _, r := range rows {
		out = append(out, Mention{Name: r.Name, Kind: r.SubjectKind, ID: r.SubjectID})
	}
	return out, nil
}
