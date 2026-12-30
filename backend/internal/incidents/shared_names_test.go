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

func TestTextWithoutContacts(t *testing.T) {
	t.Parallel()
	plain := textWithoutContacts([]string{"Ann Lee", "Ann Lee Roy", "jo", "Zoë 3"})
	for text, want := range map[string]string{
		// The record has another email now.
		"Met @Ann Lee old@x.test, then left.": "Met @Ann Lee, then left.",
		"Met @Ann Lee Roy ann@x.test.":        "Met @Ann Lee Roy.",
		"(@jo jo@x.com) and @jo jo@x.co":      "(@jo) and @jo",
		"@Zoë 3 +15085550100's skiff":         "@Zoë 3's skiff",
		// The record has another name now, or the person is only in this text.
		"@Bo O'Neil-Kim bo@x.test left": "@Bo O'Neil-Kim left",
		"@cy@x.test and @+15085550100":  "@No name on file and @No name on file",
		// Staff typed these.
		"Call @Ann Lee at ann@x.test.":                "Call @Ann Lee at ann@x.test.",
		"@Ann Lee, ann@x.test":                        "@Ann Lee, ann@x.test",
		"Office: dock@x.test or 508-555-0100":         "Office: dock@x.test or 508-555-0100",
		"@Sea Breeze MS1234 owner jo@x.com":           "@Sea Breeze MS1234 owner jo@x.com",
		"Write to jo@Ann Lee ann@x.test, please":      "Write to jo@Ann Lee ann@x.test, please",
		"Met @Ann Lee. Email dock@x.test for access.": "Met @Ann Lee. Email dock@x.test for access.",
		"Met @Ann Lee. Phone +15085550100.":           "Met @Ann Lee. Phone +15085550100.",
		"Met @Ann Lee. Harbormaster Bo Kim bo@x.test": "Met @Ann Lee. Harbormaster Bo Kim bo@x.test",
		"Owner @Ann Lee (ann@x.test) agreed.":         "Owner @Ann Lee (ann@x.test) agreed.",
		"@Ann Lee, Bo Kim bo@x.test":                  "@Ann Lee, Bo Kim bo@x.test",
		"Towed @Sea Breeze MS. Call dock@x.test":      "Towed @Sea Breeze MS. Call dock@x.test",
		// Usual forms of a name that is only in this text.
		"@Maria da Silva m@x.test left":      "@Maria da Silva left",
		"@Ana de la Cruz +15085550100 left":  "@Ana de la Cruz left",
		"@J.R. O’Brien jr@x.test left":       "@J.R. O’Brien left",
		"@Mr. Costa c@x.test left":           "@Mr. Costa left",
		"@Sgt. Ann Jones a@x.test left":      "@Sgt. Ann Jones left",
		"@Smith Bros. Fishing f@x.test left": "@Smith Bros. Fishing left",
		"@Sam Smith JR. sam@x.test left":     "@Sam Smith JR. left",
		"@Sam Smith, Jr. sam@x.test left":    "@Sam Smith, Jr. left",
		"@Zoë Núñez-Ortiz z@x.test left":     "@Zoë Núñez-Ortiz left",
		"@李 小龙 li@x.test left":               "@李 小龙 left",
	} {
		if got := plain(text); got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}
