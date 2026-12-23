// Package slug provides slug validation and normalization.
// Rehearsal: this comment shows an ordinary change.
package slug

import (
	"regexp"
	"strings"
)

var re = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// Valid reports whether s is a well-formed slug (lowercase alphanumerics joined by single hyphens).
func Valid(s string) bool { return re.MatchString(s) }

// Slugify normalizes a name to a slug: lowercased, non-alphanumeric runs → "-", trimmed.
// Empty result falls back to "permit".
func Slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "permit"
	}
	return s
}
