package incidents

import (
	"regexp"
	"strings"
)

// noNameOnFile stands for a person whose record has no name. The record gives an email or a phone
// in its place, and the recipient must not get that.
const noNameOnFile = "No name on file"

// recordContact is the email or the phone that a record adds to a name (internal/recordname), or
// gives in place of a name. identities_phone_check keeps each phone in this format.
var recordContact = regexp.MustCompile(`(^| )([^\s@]+@[^\s@]+|\+[1-9][0-9]{7,14})$`)

// nameWithoutContact gives the name of a person from a record, without the contact.
func nameWithoutContact(name string) string {
	if plain := strings.TrimSpace(recordContact.ReplaceAllString(strings.TrimSpace(name), "")); plain != "" {
		return plain
	}
	return noNameOnFile
}

// showPlainNames changes the recipient's copy of a filed report. The filed version tells two
// people with one name apart by an email or a phone, and staff do not type that detail. Staff
// approve the report for the other municipality, not the contacts in the records. The filed version does not
// change. A phone or an email that staff enter for a person involved stays.
func showPlainNames(involved []IncidentPerson, timeline []TimelineEntrySnapshot, custody []CustodyTransfer, narrative string) string {
	// An "@" name in a text holds the same detail.
	var names []string
	plainNameOf := func(name string) string {
		plain := nameWithoutContact(name)
		if plain != name {
			names = append(names, "@"+name, "@"+plain)
		}
		return plain
	}
	for i := range involved {
		// Staff type the name of a person with no record, so that name stays.
		if involved[i].UserID != nil {
			involved[i].Name = plainNameOf(involved[i].Name)
		}
	}
	for i := range timeline {
		for j := range timeline[i].Subjects {
			s := &timeline[i].Subjects[j]
			switch {
			case s.Kind == "person":
				s.Label = plainNameOf(s.Label)
				s.Name = s.Label
			case s.Name != "":
				// The label of a vessel can hold the name of its owner.
				s.Label = s.Name
			}
		}
	}

	plain := strings.NewReplacer(names...)
	for i := range timeline {
		timeline[i].Note = plain.Replace(timeline[i].Note)
	}
	for i := range custody {
		custody[i].Notes = plain.Replace(custody[i].Notes)
	}
	return plain.Replace(narrative)
}
