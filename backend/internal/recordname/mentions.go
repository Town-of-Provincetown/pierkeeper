package recordname

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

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
		if err := q.LockMentionedPerson(ctx, m.ID); err != nil {
			return err
		}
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

// InTexts gives the people and vessels that the "@" names in these staff texts mean, each one
// once. It reads a text as web/src/lib/mentions.ts does: a name starts at the start of a word
// and ends at the end of one, and the longest name wins. A name that two records have is left
// out, because the text does not tell which one it means.
func InTexts(ctx context.Context, q *gen.Queries, texts ...string) ([]Mention, error) {
	var after []string
	for _, t := range texts {
		after = append(after, afterAts(t)...)
	}
	if len(after) == 0 {
		return nil, nil
	}
	found, err := FindMentions(ctx, q, after)
	if err != nil {
		return nil, err
	}
	return pickMentions(after, found), nil
}

// afterAts returns the text after each "@" that can start a name, up to the end of its line.
func afterAts(text string) []string {
	var out []string
	prev := ' '
	for i, r := range text {
		if r == '@' && !isWord(prev) {
			line, _, _ := strings.Cut(text[i+1:], "\n")
			if strings.TrimSpace(line) != "" {
				out = append(out, line)
			}
		}
		prev = r
	}
	return out
}

func pickMentions(after []string, found []Mention) []Mention {
	var out []Mention
	seen := map[uuid.UUID]bool{}
	for _, text := range after {
		var best Mention
		shared := false
		for _, m := range found {
			rest, ok := strings.CutPrefix(text, m.Name)
			if next, _ := utf8.DecodeRuneInString(rest); !ok || (rest != "" && isWord(next)) {
				continue
			}
			switch {
			case len(m.Name) > len(best.Name):
				best, shared = m, false
			case m.Name == best.Name && m.ID != best.ID:
				shared = true
			}
		}
		if best.Name != "" && !shared && !seen[best.ID] {
			seen[best.ID] = true
			out = append(out, best)
		}
	}
	return out
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
