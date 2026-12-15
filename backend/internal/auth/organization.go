package auth

import (
	"fmt"
	"strings"
	"unicode"
)

// NormalizeOrganizationName trims outer spaces, collapses inner whitespace runs
// to a single ASCII space, converts text to lowercase, and strips trailing punctuation.
func NormalizeOrganizationName(raw string) string {
	fields := strings.FieldsFunc(raw, unicode.IsSpace)
	if len(fields) == 0 {
		return ""
	}
	collapsed := strings.ToLower(strings.Join(fields, " "))
	runes := []rune(collapsed)
	for len(runes) > 0 && (unicode.IsPunct(runes[len(runes)-1]) || unicode.IsSpace(runes[len(runes)-1])) {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

// NormalizeOrganizationState trims and uppercases a two-letter postal or jurisdiction code.
// An empty string stays empty when the jurisdiction is unknown.
func NormalizeOrganizationState(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return "", fmt.Errorf("state must be a two-letter code")
	}
	return s, nil
}

// IsKnownEntityKind reports whether kind matches an allowed organization entity kind.
func IsKnownEntityKind(kind string) bool {
	switch kind {
	case "corporation", "llc", "nonprofit", "trust", "municipal", "other":
		return true
	default:
		return false
	}
}

// OrganizationSearchPattern normalizes raw for normalized_name LIKE ... ESCAPE '\' queries.
// Returns an empty string when raw normalizes to empty.
func OrganizationSearchPattern(raw string) string {
	norm := NormalizeOrganizationName(raw)
	if norm == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(norm) + "%"
}
