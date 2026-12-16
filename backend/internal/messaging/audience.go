// Package messaging sends a message from the municipality to a group of its customers (a
// "broadcast"): a storm warning to every boat owner, a reminder to everyone who owes money, a
// note to one person. The harbormaster picks the people with an Audience and the ways to
// reach them with channels (email, in-app, text). Each recipient gets one delivery per
// channel, sent in the background; the record of who got what is kept.
package messaging

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Audience chooses who receives a message. Either select directory records with RecordKind
// and SelectedIDs, choose Everyone, or combine filters and UserIDs. Do not combine selected
// records with Everyone, filters, or UserIDs.
type Audience struct {
	Everyone bool `json:"everyone,omitempty"`
	// PermitTypeIDs narrows the permit filters to these types (empty = any type).
	PermitTypeIDs []uuid.UUID `json:"permitTypeIds,omitempty"`
	// HolderStatuses: holds a permit with one of these statuses (active, expired, revoked).
	HolderStatuses []string `json:"holderStatuses,omitempty"`
	// ApplicantStatuses: has an application with one of these statuses (e.g. waitlisted).
	// With HolderStatuses too, a person matches either one.
	ApplicantStatuses []string `json:"applicantStatuses,omitempty"`
	OwesMoney         bool     `json:"owesMoney,omitempty"`
	HasVessel         bool     `json:"hasVessel,omitempty"`
	// Roles: admin, user (empty = both).
	Roles   []string    `json:"roles,omitempty"`
	UserIDs []uuid.UUID `json:"userIds,omitempty"`
	// RecordKind names the admin directory that SelectedIDs come from.
	RecordKind string `json:"recordKind,omitempty"`
	// SelectedIDs lists selected directory record IDs for RecordKind.
	SelectedIDs []uuid.UUID `json:"selectedIds,omitempty"`
}

// Directory record kinds supported by selected-record audience resolution.
const (
	RecordKindPeople    = "people"
	RecordKindPermits   = "permits"
	RecordKindWaitlists = "waitlists"
	RecordKindInventory = "inventory"
	RecordKindVessels   = "vessels"
	RecordKindMoorings  = "moorings"
	RecordKindAreas     = "areas"

	// MaxSelectedRecordIDs limits one directory selection batch.
	MaxSelectedRecordIDs = 2000
)

var (
	holderStatuses    = []string{"active", "expired", "revoked"}
	applicantStatuses = []string{"submitted", "under_review", "awaiting_applicant", "approved", "proposed", "waitlisted", "offered", "granted", "rejected", "withdrawn"}
	roles             = []string{"admin", "user"}
	recordKinds       = []string{
		RecordKindPeople,
		RecordKindPermits,
		RecordKindWaitlists,
		RecordKindInventory,
		RecordKindVessels,
		RecordKindMoorings,
		RecordKindAreas,
	}
)

// ErrNoAudience: nobody was chosen.
var ErrNoAudience = errors.New("choose who receives the message")

// AudienceError names the filter that is wrong.
type AudienceError struct{ Field, Message string }

func (e *AudienceError) Error() string { return e.Message }

func (a Audience) hasFilters() bool {
	return len(a.PermitTypeIDs) > 0 || len(a.HolderStatuses) > 0 || len(a.ApplicantStatuses) > 0 ||
		a.OwesMoney || a.HasVessel || len(a.Roles) > 0
}

// HasRecordSelection reports whether the audience targets selected directory records.
func (a Audience) HasRecordSelection() bool {
	return a.RecordKind != "" && len(a.SelectedIDs) > 0
}

// Normalize checks the audience and fills the defaults: a permit type with no status means
// the holders of an ACTIVE permit. Selected records are mutually exclusive with Everyone,
// filters, and UserIDs. For legacy audiences, Everyone clears the other filters.
func (a Audience) Normalize() (Audience, error) {
	check := func(field string, got, allowed []string) error {
		for _, v := range got {
			if !slices.Contains(allowed, v) {
				return &AudienceError{Field: field, Message: fmt.Sprintf("%q is not a known value.", v)}
			}
		}
		return nil
	}
	if err := check("holderStatuses", a.HolderStatuses, holderStatuses); err != nil {
		return a, err
	}
	if err := check("applicantStatuses", a.ApplicantStatuses, applicantStatuses); err != nil {
		return a, err
	}
	if err := check("roles", a.Roles, roles); err != nil {
		return a, err
	}
	// Validate selected-record fields before Everyone so a mixed payload can never
	// widen silently into an everyone broadcast.
	if a.RecordKind != "" || len(a.SelectedIDs) > 0 {
		if a.RecordKind == "" {
			return a, &AudienceError{Field: "recordKind", Message: "Choose which directory the selected records come from."}
		}
		if !slices.Contains(recordKinds, a.RecordKind) {
			return a, &AudienceError{Field: "recordKind", Message: fmt.Sprintf("%q is not a known record directory.", a.RecordKind)}
		}
		if len(a.SelectedIDs) == 0 {
			return a, &AudienceError{Field: "selectedIds", Message: "Select at least one record."}
		}
		if a.Everyone || a.hasFilters() || len(a.UserIDs) > 0 {
			return a, &AudienceError{Field: "audience", Message: "Do not combine selected records with everyone, filters, or hand-picked people."}
		}
		if len(a.SelectedIDs) > MaxSelectedRecordIDs {
			return a, &AudienceError{Field: "selectedIds", Message: fmt.Sprintf("Select %d records or fewer at one time.", MaxSelectedRecordIDs)}
		}
		seen := make(map[uuid.UUID]struct{}, len(a.SelectedIDs))
		dedup := make([]uuid.UUID, 0, len(a.SelectedIDs))
		for _, id := range a.SelectedIDs {
			if id == uuid.Nil {
				return a, &AudienceError{Field: "selectedIds", Message: "Selected record IDs must not be empty."}
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			dedup = append(dedup, id)
		}
		return Audience{RecordKind: a.RecordKind, SelectedIDs: dedup}, nil
	}
	if a.Everyone {
		return Audience{Everyone: true}, nil
	}
	if len(a.PermitTypeIDs) > 0 && len(a.HolderStatuses) == 0 && len(a.ApplicantStatuses) == 0 {
		a.HolderStatuses = []string{"active"}
	}
	if !a.hasFilters() && len(a.UserIDs) == 0 {
		return a, ErrNoAudience
	}
	return a, nil
}

// params turns a normalized legacy audience into the ResolveAudience query arguments.
func (a Audience) params() gen.ResolveAudienceParams {
	nilIfEmpty := func(s []string) []string {
		if len(s) == 0 {
			return nil
		}
		return s
	}
	p := gen.ResolveAudienceParams{
		UseFilters: a.Everyone || a.hasFilters(),
		Roles:      nilIfEmpty(a.Roles),
		OwesMoney:  a.OwesMoney,
		HasVessel:  a.HasVessel,
		UserIds:    a.UserIDs,
	}
	if p.UserIds == nil {
		p.UserIds = []uuid.UUID{}
	}
	if len(a.HolderStatuses) > 0 || len(a.ApplicantStatuses) > 0 {
		p.PermitFilter = true
		p.HolderStatuses = nilIfEmpty(a.HolderStatuses)
		p.ApplicantStatuses = nilIfEmpty(a.ApplicantStatuses)
		if len(a.PermitTypeIDs) > 0 {
			p.PermitTypeIds = a.PermitTypeIDs
		}
	}
	return p
}

var statusWords = map[string]string{
	"active": "active", "expired": "expired", "revoked": "revoked",
	"submitted": "submitted", "under_review": "in review", "awaiting_applicant": "waiting on the applicant",
	"approved": "approved", "proposed": "proposed", "waitlisted": "waitlisted", "offered": "offered a spot",
	"granted": "granted", "rejected": "rejected", "withdrawn": "withdrawn",
}

func words(vals []string) string {
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if w, ok := statusWords[v]; ok {
			out = append(out, w)
		} else {
			out = append(out, v)
		}
	}
	return orList(out)
}

func orList(v []string) string {
	switch len(v) {
	case 0:
		return ""
	case 1:
		return v[0]
	default:
		return strings.Join(v[:len(v)-1], ", ") + " or " + v[len(v)-1]
	}
}

func selectedRecordSummary(kind string, n int) string {
	singular, plural := "record", "records"
	switch kind {
	case RecordKindPeople:
		singular, plural = "person", "people"
	case RecordKindPermits:
		singular, plural = "permit", "permits"
	case RecordKindWaitlists:
		singular, plural = "waitlist entry", "waitlist entries"
	case RecordKindInventory:
		singular, plural = "inventory unit", "inventory units"
	case RecordKindVessels:
		singular, plural = "vessel", "vessels"
	case RecordKindMoorings:
		singular, plural = "mooring", "moorings"
	case RecordKindAreas:
		singular, plural = "area", "areas"
	}
	if n == 1 {
		return "1 selected " + singular
	}
	return fmt.Sprintf("%d selected %s", n, plural)
}

// Summary says in plain words who an audience reaches, e.g. "Holders of an active Mooring or
// Kayak rack permit · who owe money · plus 2 people picked by hand" or "3 selected vessels".
// typeNames maps a permit type id to its name.
func (a Audience) Summary(typeNames map[uuid.UUID]string) string {
	if a.HasRecordSelection() {
		return selectedRecordSummary(a.RecordKind, len(a.SelectedIDs))
	}
	if a.Everyone {
		return "Everyone"
	}
	var parts []string
	types := "any"
	if len(a.PermitTypeIDs) > 0 {
		names := make([]string, 0, len(a.PermitTypeIDs))
		for _, id := range a.PermitTypeIDs {
			if n := typeNames[id]; n != "" {
				names = append(names, n)
			}
		}
		types = orList(names)
	}
	var who []string
	typed := ""
	if types != "any" {
		typed = types + " "
	}
	if len(a.HolderStatuses) > 0 {
		who = append(who, fmt.Sprintf("holders of %s %spermit", article(words(a.HolderStatuses)), typed))
	}
	if len(a.ApplicantStatuses) > 0 {
		target := "any permit"
		if types != "any" {
			target = article(types) + " permit"
		}
		who = append(who, fmt.Sprintf("applicants for %s (%s)", target, words(a.ApplicantStatuses)))
	}
	if len(who) > 0 {
		parts = append(parts, strings.Join(who, ", or "))
	}
	if a.OwesMoney {
		parts = append(parts, "who owe money")
	}
	if a.HasVessel {
		parts = append(parts, "with a boat")
	}
	if len(a.Roles) == 1 {
		if a.Roles[0] == "admin" {
			parts = append(parts, "staff only")
		} else {
			parts = append(parts, "residents only")
		}
	}
	if len(who) == 0 && len(parts) > 0 {
		parts = append([]string{"people"}, parts...)
	}
	s := strings.Join(parts, " · ")
	if s == "" && len(a.UserIDs) > 0 {
		if len(a.UserIDs) == 1 {
			return "1 person picked by hand"
		}
		return fmt.Sprintf("%d people picked by hand", len(a.UserIDs))
	}
	if s == "" {
		s = "everyone" // e.g. both roles: no filter that narrows anything
	}
	// Uppercase the first rune, not the first byte: a permit type name can start the text.
	if r, size := utf8.DecodeRuneInString(s); size > 0 && r != utf8.RuneError {
		s = string(unicode.ToUpper(r)) + s[size:]
	}
	if n := len(a.UserIDs); n == 1 {
		s += " · plus 1 person picked by hand"
	} else if n > 1 {
		s += fmt.Sprintf(" · plus %d people picked by hand", n)
	}
	return s
}

func article(w string) string {
	if w != "" && strings.ContainsRune("aeiou", rune(w[0])) {
		return "an " + w
	}
	return "a " + w
}
