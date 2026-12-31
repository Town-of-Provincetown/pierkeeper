package recordname

import (
	"testing"

	"github.com/google/uuid"
)

func TestPickMentions(t *testing.T) {
	one, two, three := uuid.New(), uuid.New(), uuid.New()
	found := []Mention{
		{"Sea", "vessel", one}, {"Sea Breeze", "vessel", two},
		{"Dawn", "vessel", one}, {"Dawn", "vessel", three},
	}
	for text, want := range map[string][]uuid.UUID{
		"@Sea Breeze, then @Sea Breeze again": {two},
		"(@Sea) and\n@Sea Breeze":             {one, two},
		"@Seal":                               nil,
		"jo@Sea":                              nil,
		"@Dawn":                               nil, // two vessels have the name
		"@Sea\nBreeze @":                      {one},
	} {
		got := pickMentions(afterAts(text), found)
		if len(got) != len(want) {
			t.Errorf("%q = %v, want %v", text, got, want)
			continue
		}
		for i := range want {
			if got[i].ID != want[i] {
				t.Errorf("%q = %v, want %v", text, got, want)
			}
		}
	}
}
