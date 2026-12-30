package incidents

import (
	"testing"

	"github.com/google/uuid"
)

func TestNameWithoutContact(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Casey Boater":                "Casey Boater",
		"Casey Boater casey@x.test":   "Casey Boater",
		"Casey Boater +15085550100":   "Casey Boater",
		"casey@x.test":                noNameOnFile,
		"+15085550100":                noNameOnFile,
		"":                            noNameOnFile,
		"Casey Boater 3":              "Casey Boater 3",
		"casey@x.test's deckhand Jo":  "casey@x.test's deckhand Jo",
		" Casey Boater casey@x.test ": "Casey Boater",
	} {
		if got := nameWithoutContact(name); got != want {
			t.Errorf("nameWithoutContact(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestShowPlainNames(t *testing.T) {
	t.Parallel()
	record := uuid.New()
	involved := []IncidentPerson{
		{UserID: &record, Name: "Dana Reed +15085550100", Phone: "508-555-0199"},
		{Name: "Sam, sam@x.test"}, // staff typed this
	}
	timeline := []TimelineEntrySnapshot{{
		Note: "@Casey Boater casey@x.test met @+15085550111. Call office@x.test. @Sea Breeze MS1234 is safe.",
		Subjects: []Subject{
			{Kind: "person", Name: "Casey Boater", Label: "Casey Boater casey@x.test"},
			{Kind: "person", Name: "+15085550111", Label: "+15085550111"},
			{Kind: "person", Label: "old@x.test"}, // filed before a subject had a plain name
			{Kind: "vessel", Name: "Sea Breeze", Label: "Sea Breeze Casey Boater"},
			{Kind: "vessel", Label: "MS1234"}, // a vessel with no name
			{Kind: "mooring", Label: "M-114"},
		},
	}}
	custody := []CustodyTransfer{{Notes: "From @Dana Reed +15085550100"}}

	narrative := showPlainNames(involved, timeline, custody, "@Dana Reed +15085550100 called sam@x.test.")

	if want := "@Dana Reed called sam@x.test."; narrative != want {
		t.Errorf("narrative = %q, want %q", narrative, want)
	}
	if want := "@Casey Boater met @No name on file. Call office@x.test. @Sea Breeze MS1234 is safe."; timeline[0].Note != want {
		t.Errorf("note = %q, want %q", timeline[0].Note, want)
	}
	if want := "From @Dana Reed"; custody[0].Notes != want {
		t.Errorf("custody notes = %q, want %q", custody[0].Notes, want)
	}
	if involved[0].Name != "Dana Reed" || involved[0].Phone != "508-555-0199" || involved[1].Name != "Sam, sam@x.test" {
		t.Errorf("involved = %+v", involved)
	}
	want := []Subject{
		{Kind: "person", Name: "Casey Boater", Label: "Casey Boater"},
		{Kind: "person", Name: noNameOnFile, Label: noNameOnFile},
		{Kind: "person", Name: noNameOnFile, Label: noNameOnFile},
		{Kind: "vessel", Name: "Sea Breeze", Label: "Sea Breeze"},
		{Kind: "vessel", Label: "MS1234"},
		{Kind: "mooring", Label: "M-114"},
	}
	for i, got := range timeline[0].Subjects {
		if got != want[i] {
			t.Errorf("subject %d = %+v, want %+v", i, got, want[i])
		}
	}
}
