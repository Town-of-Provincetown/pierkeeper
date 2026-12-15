// Package inbox is the read model of every conversation a person has with a municipality:
// the application threads (0037), the vessel threads (0086) and the in-app announcements
// (0078). It stores nothing. One SQL query per side (the member, the admin) merges the kinds;
// this package checks the filters, reads one page and says each row in words.
package inbox

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// The kinds of conversation.
const (
	KindApplication  = "application"
	KindVessel       = "vessel"
	KindOffice       = "office"
	KindAnnouncement = "announcement"
)

// Who wrote the last message, from the reader's side.
const (
	FromStaff    = "staff"
	FromResident = "resident"
	FromSystem   = "system"
)

const (
	DefaultLimit = 50
	MaxLimit     = 200
	MaxQuery     = 100
	MaxSnippet   = 140
	// CountCap bounds the unread count (a badge never needs more): the count queries read at
	// most CountCap+1 rows, and a count above it is reported as CountCap with capped=true.
	CountCap = 1000
)

// Conversation is one row of the inbox.
type Conversation struct {
	Kind              string
	ID                uuid.UUID // the application id, the vessel id, or the broadcast id
	Title             string
	LastAt            time.Time
	LastSnippet       string
	LastFromRole      string // staff | resident | system
	LastFromName      string
	Unread            bool
	NeedsReply        bool
	Link              string
	VesselID          *uuid.UUID
	VesselName        string
	ApplicationID     *uuid.UUID
	PermitNumber      string
	CounterpartUserID *uuid.UUID // admin view: the resident
	CounterpartName   string
}

// Page is one page of conversations. NextBefore is set when more remain.
type Page struct {
	Items      []Conversation
	NextBefore string
}

// Filter narrows the inbox. Person is admin only; Application is member only.
type Filter struct {
	Kind        string
	Vessel      *uuid.UUID
	Application *uuid.UUID
	Person      *uuid.UUID
	UnreadOnly  bool
	Q           string
	Before      string
	Limit       *int
}

// Error is a filter the server refuses. Field names the query parameter.
type Error struct {
	Field   string
	Message string
}

func (e *Error) Error() string { return e.Message }

// AsError returns the filter refusal in err, if there is one.
func AsError(err error) (*Error, bool) {
	var fe *Error
	ok := errors.As(err, &fe)
	return fe, ok
}

func refuse(field, msg string) error { return &Error{Field: field, Message: msg} }

// Service reads the inbox.
type Service struct{ store *db.Store }

func NewService(store *db.Store) *Service { return &Service{store: store} }

// cursor is the position after the last row of a page, in the sort order.
type cursor struct {
	Unread bool
	At     time.Time
	ID     uuid.UUID
}

// formatCursor gives the opaque `before` value of a row. Pure.
func formatCursor(c cursor) string {
	u := "0"
	if c.Unread {
		u = "1"
	}
	raw := u + "|" + c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

// parseCursor reads a value from formatCursor. Pure.
func parseCursor(s string) (cursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return cursor{}, err
	}
	parts := strings.Split(string(b), "|")
	if len(parts) != 3 || (parts[0] != "0" && parts[0] != "1") {
		return cursor{}, errors.New("bad cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return cursor{}, err
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return cursor{}, err
	}
	return cursor{Unread: parts[0] == "1", At: at, ID: id}, nil
}

// before reports whether a sorts before b in the inbox order: unread first, then the newest,
// then the larger id. Pure; the SQL ORDER BY is the same rule.
func before(a, b cursor) bool {
	if a.Unread != b.Unread {
		return a.Unread
	}
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	return strings.Compare(a.ID.String(), b.ID.String()) > 0
}

// likeEscaper makes the search text literal in ILIKE.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// args are the checked filter values in query form.
type args struct {
	kind   *string
	q      *string
	cur    *cursor
	limit  int
	vessel pgtype.UUID
	app    pgtype.UUID
	person pgtype.UUID
}

func (f Filter) check(admin bool) (args, error) {
	var a args
	switch f.Kind {
	case "":
	case KindApplication, KindVessel, KindOffice:
		k := f.Kind
		a.kind = &k
	case KindAnnouncement:
		if admin {
			return a, refuse("kind", "Use application, vessel, or office. Announcements are under Sent to groups.")
		}
		k := f.Kind
		a.kind = &k
	default:
		return a, refuse("kind", fmt.Sprintf("%q is not a kind of conversation.", f.Kind))
	}
	q := strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(q) > MaxQuery {
		return a, refuse("q", fmt.Sprintf("Search for at most %d characters.", MaxQuery))
	}
	if q != "" {
		esc := likeEscaper.Replace(q)
		a.q = &esc
	}
	if f.Before != "" {
		c, err := parseCursor(f.Before)
		if err != nil {
			return a, refuse("before", "The page cursor is not valid. Start from the first page.")
		}
		a.cur = &c
	}
	a.limit = DefaultLimit
	if f.Limit != nil {
		if *f.Limit < 1 || *f.Limit > MaxLimit {
			return a, refuse("limit", fmt.Sprintf("Use a page size from 1 to %d.", MaxLimit))
		}
		a.limit = *f.Limit
	}
	a.vessel, a.app, a.person = pgID(f.Vessel), pgID(f.Application), pgID(f.Person)
	return a, nil
}

func pgID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func (a args) cursorArgs() (pgtype.Timestamptz, *bool, pgtype.UUID) {
	if a.cur == nil {
		return pgtype.Timestamptz{}, nil, pgtype.UUID{}
	}
	u := a.cur.Unread
	return pgtype.Timestamptz{Time: a.cur.At, Valid: true}, &u, pgtype.UUID{Bytes: a.cur.ID, Valid: true}
}

// ForMember reads a page of the member's own inbox at this municipality.
func (s *Service) ForMember(ctx context.Context, tid, userID uuid.UUID, f Filter) (Page, error) {
	a, err := f.check(false)
	if err != nil {
		return Page{}, err
	}
	var rows []gen.ListInboxForMemberRow
	bAt, bUnread, bID := a.cursorArgs()
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		rows, e = q.ListInboxForMember(ctx, gen.ListInboxForMemberParams{
			UserID: userID, Kind: a.kind, VesselID: a.vessel, ApplicationID: a.app,
			UnreadOnly: f.UnreadOnly, Q: a.q, BeforeAt: bAt, BeforeUnread: bUnread, BeforeID: bID,
			RowLimit: int32(a.limit + 1),
		})
		return e
	})
	if err != nil {
		return Page{}, err
	}
	out := make([]Conversation, 0, len(rows))
	for _, r := range rows {
		out = append(out, memberRow(r))
	}
	return page(out, a.limit), nil
}

// ForAdmin reads a page of every resident conversation here. adminID is the admin's
// membership (nil for a platform super-admin with none: then nothing is unread).
func (s *Service) ForAdmin(ctx context.Context, tid uuid.UUID, adminID *uuid.UUID, f Filter) (Page, error) {
	a, err := f.check(true)
	if err != nil {
		return Page{}, err
	}
	var rows []gen.ListInboxForAdminRow
	bAt, bUnread, bID := a.cursorArgs()
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		rows, e = q.ListInboxForAdmin(ctx, gen.ListInboxForAdminParams{
			AdminID: pgID(adminID), Kind: a.kind, PersonID: a.person, VesselID: a.vessel,
			UnreadOnly: f.UnreadOnly, Q: a.q, BeforeAt: bAt, BeforeUnread: bUnread, BeforeID: bID,
			RowLimit: int32(a.limit + 1),
		})
		return e
	})
	if err != nil {
		return Page{}, err
	}
	out := make([]Conversation, 0, len(rows))
	for _, r := range rows {
		out = append(out, adminRow(r))
	}
	return page(out, a.limit), nil
}

// Count is an unread count: at most CountCap; Capped says there are more.
type Count struct {
	Unread int
	Capped bool
}

// capCount turns a count read up to CountCap+1 rows into a Count. Pure.
func capCount(n int) Count {
	if n > CountCap {
		return Count{Unread: CountCap, Capped: true}
	}
	return Count{Unread: n}
}

// UnreadForMember counts the member's unread conversations (a dedicated count query: no
// body, search or sort).
func (s *Service) UnreadForMember(ctx context.Context, tid, userID uuid.UUID) (Count, error) {
	var n int32
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		n, e = q.CountUnreadInboxForMember(ctx, userID)
		return e
	})
	return capCount(int(n)), err
}

// UnreadForAdmin counts the conversations unread for this admin (0 with no membership).
func (s *Service) UnreadForAdmin(ctx context.Context, tid uuid.UUID, adminID *uuid.UUID) (Count, error) {
	if adminID == nil {
		return Count{}, nil
	}
	var n int32
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		n, e = q.CountUnreadInboxForAdmin(ctx, *adminID)
		return e
	})
	return capCount(int(n)), err
}

// page cuts the extra row (read to know more remain) and sets the cursor.
func page(items []Conversation, limit int) Page {
	var p Page
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		p.NextBefore = formatCursor(cursor{Unread: last.Unread, At: last.LastAt, ID: last.ID})
	}
	p.Items = items
	return p
}

// applicationReference is "2026-0004" (the same form as applications.applicationReference).
func applicationReference(createdAt time.Time, n int32) string {
	return fmt.Sprintf("%d-%04d", createdAt.Year(), n)
}

// applicationTitle is "Mooring permit · 2026-0004", or the permit number once granted. Pure.
func applicationTitle(typeName, permitNumber string, createdAt time.Time, n int32) string {
	t := strings.TrimSpace(typeName)
	if t == "" {
		t = "Permit"
	}
	if permitNumber != "" {
		return t + " · " + permitNumber
	}
	return t + " · " + applicationReference(createdAt, n)
}

// snippet is the last message in one line, at most MaxSnippet characters; a message with
// only photos says so. Pure.
func snippet(body string, photos int) string {
	s := feed.Excerpt(body, MaxSnippet-1) // the "…" makes MaxSnippet
	if s != "" {
		return s
	}
	switch {
	case photos == 1:
		return "1 photo"
	case photos > 1:
		return strconv.Itoa(photos) + " photos"
	}
	return ""
}

// fromRole maps an author role of either thread table to staff | resident | system. Pure.
func fromRole(role string) string {
	switch role {
	case "hm", "staff":
		return FromStaff
	case "applicant", "owner", "person":
		return FromResident
	}
	return FromSystem
}

// fromName names the last writer; the harbormaster and the system get a plain name when the
// row has none. Pure.
func fromName(role, name string) string {
	if strings.TrimSpace(name) != "" && role != FromSystem {
		return name
	}
	switch role {
	case FromStaff:
		return "The harbormaster"
	case FromSystem:
		return "PierKeeper"
	}
	return feed.Or(name, "The resident")
}

func uuidPtr(p pgtype.UUID) *uuid.UUID {
	if !p.Valid {
		return nil
	}
	u := uuid.UUID(p.Bytes)
	return &u
}

func memberRow(r gen.ListInboxForMemberRow) Conversation {
	role := fromRole(r.LastRole)
	name := fromName(role, r.LastName)
	if role == FromStaff {
		// A resident never reads a staff member's email address: the display name only.
		name = feed.PublicStaffName(r.LastName)
	}
	c := Conversation{
		Kind: r.Kind, ID: r.ID, LastAt: r.LastAt.Time, LastSnippet: snippet(r.LastBody, int(r.LastPhotos)),
		LastFromRole: role, LastFromName: name, Unread: r.Unread, NeedsReply: r.NeedsReply,
		VesselID: uuidPtr(r.VesselID), VesselName: r.VesselName,
	}
	switch r.Kind {
	case KindApplication:
		id := r.ID
		c.ApplicationID, c.PermitNumber = &id, r.PermitNumber
		c.Title = applicationTitle(r.TypeName, r.PermitNumber, r.StartedAt.Time, r.ApplicationNumber)
		c.Link = "/permits/" + r.ID.String()
	case KindVessel:
		c.Title = r.VesselName
		c.Link = "/account/vessels/" + r.ID.String()
	case KindOffice:
		c.Title = "Harbormaster Office"
		c.Link = "/account/messages/office"
	default:
		c.Title = r.Subject
		c.Link = "/account/messages/" + r.ID.String()
	}
	return c
}

func adminRow(r gen.ListInboxForAdminRow) Conversation {
	role := fromRole(r.LastRole)
	unread := r.Unread != nil && *r.Unread
	cp := r.CounterpartUserID
	c := Conversation{
		Kind: r.Kind, ID: r.ID, LastAt: r.LastAt.Time, LastSnippet: snippet(r.LastBody, int(r.LastPhotos)),
		LastFromRole: role, LastFromName: fromName(role, r.LastName), Unread: unread, NeedsReply: unread,
		VesselID: uuidPtr(r.VesselID), VesselName: r.VesselName,
		CounterpartUserID: &cp, CounterpartName: r.CounterpartName,
	}
	switch r.Kind {
	case KindApplication:
		id := r.ID
		c.ApplicationID, c.PermitNumber = &id, r.PermitNumber
		c.Title = applicationTitle(r.TypeName, r.PermitNumber, r.StartedAt.Time, r.ApplicationNumber)
		c.Link = "/admin/permits/" + r.ID.String()
	case KindOffice:
		c.Title = "Harbormaster Office"
		c.Link = "/console/messages/people/" + r.CounterpartUserID.String()
	default:
		c.Title = r.VesselName
		c.Link = "/admin/vessels/" + r.ID.String()
	}
	return c
}
