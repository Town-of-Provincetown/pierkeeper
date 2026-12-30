package incidents

import (
	"regexp"
	"slices"
	"strings"
)

// noNameOnFile stands for a person whose record has no name. The record gives an email or a phone
// in its place, and the recipient must not get that.
const noNameOnFile = "No name on file"

// recordContact is the email or the phone that a record adds to a name (internal/recordname), or
// gives in place of a name. identities_phone_check keeps each phone in this format.
var recordContact = regexp.MustCompile(`(^| )([^\s@]+@[^\s@]+|\+[1-9][0-9]{7,14})$`)

const (
	// A contact in a text. An email stops before the punctuation of the sentence.
	textContact = `(?:[\p{L}\p{N}_][^\s@]*@[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)+|\+[1-9][0-9]{7,14})`
	// A name that the report does not hold as a name: up to six words that start with a capital
	// letter, with the small words of a family name between them. A full stop ends the name, except
	// after an initial or a usual short form. If not, the name goes on into the next sentence, and the text
	// loses an email that staff typed there.
	nameWord     = `(?:(?:\p{Lu}\.)+|(?:Mr|Mrs|Ms|Dr|St|Capt|Lt|Sgt|Rev|Wm|Bros)\.|[\p{Lu}\p{Lo}][\p{L}\p{M}'’-]*)`
	smallWords   = `(?:(?:da|das|de|del|der|di|do|dos|du|el|la|le|van|von|y|e) )*`
	capitalWords = nameWord + `(?: ` + smallWords + nameWord + `){0,5}(?:,? [JS][Rr]\.?)?`
	// An "@" starts a name only at the start of a word, as in web/src/lib/mentions.ts.
	mentionStart = `(^|[^\p{L}\p{N}_])@`
)

var mentionWithoutName = regexp.MustCompile(mentionStart + textContact)

// nameWithoutContact gives the name of a person from a record, without the contact.
func nameWithoutContact(name string) string {
	if plain := strings.TrimSpace(recordContact.ReplaceAllString(strings.TrimSpace(name), "")); plain != "" {
		return plain
	}
	return noNameOnFile
}

// textWithoutContacts returns a function that takes out the contact directly after an "@" name.
// The text keeps the label from the day that staff wrote it. The name or the email in the record
// can change before the filing, so the label in the snapshot does not always match the text. An
// email or a phone in another place stays, because staff typed it.
func textWithoutContacts(names []string) func(string) string {
	names = slices.Clone(names)
	// The longest name first: "Ann Lee Roy" also starts with "Ann Lee".
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	var known strings.Builder
	for _, n := range names {
		known.WriteString(regexp.QuoteMeta(n) + "|")
	}
	named := regexp.MustCompile(mentionStart + `(` + known.String() + capitalWords + `) +` + textContact)
	return func(text string) string {
		text = named.ReplaceAllString(text, "${1}@${2}")
		return mentionWithoutName.ReplaceAllString(text, "${1}@"+noNameOnFile)
	}
}

// showPlainNames changes the recipient's copy of a filed report. The filed version tells two
// people with one name apart by an email or a phone, and staff do not type that detail. Staff
// approve the report for the other municipality, not the contacts in the records. The filed
// version does not change. A phone or an email that staff enter for a person involved stays.
func showPlainNames(involved []IncidentPerson, timeline []TimelineEntrySnapshot, custody []CustodyTransfer, narrative string) string {
	var names []string
	plainNameOf := func(name string) string {
		plain := nameWithoutContact(name)
		if plain != noNameOnFile {
			names = append(names, plain)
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

	plain := textWithoutContacts(names)
	for i := range timeline {
		timeline[i].Note = plain(timeline[i].Note)
	}
	for i := range custody {
		custody[i].Notes = plain(custody[i].Notes)
	}
	return plain(narrative)
}
