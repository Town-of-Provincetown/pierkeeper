package feed

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Read limits.
const (
	DefaultLimit = 50  // one page when the caller gives no limit
	MaxLimit     = 200 // the largest page a caller may ask for
	SinceLimit   = 500 // one page of the live window
	MaxQuery     = 100 // the longest text search, in characters
)

// Orders of a page (not used in the live window, which is always by recorded_at, id).
const (
	OrderNewest = "newest"
	OrderOldest = "oldest"
)

// Filter is one read of the feed. A nil or empty field is not applied.
type Filter struct {
	Since        *time.Time // the live window: rows recorded at or after this time
	SinceKey     string     // continue a full live page: "<RFC3339Nano recorded_at>|<id>"
	Before       *int64     // the next page cursor (NextBefore of the page before)
	From, To     *time.Time // occurred_at bounds, inclusive
	Person       *uuid.UUID // the actor OR the subject
	Vessel       *uuid.UUID
	Mooring      *uuid.UUID // direct mooring rows, mooring tags, and tenure-bounded inherited holder events
	Permit       *uuid.UUID
	Categories   []string
	Q            string
	IncludeMinor bool
	Order        string // newest (default) | oldest
	Limit        *int   // 1 to MaxLimit; nil = DefaultLimit
}

// Page is one read of the feed.
type Page struct {
	Items            []gen.ActivityFeed
	Subjects         map[int64][]SubjectTag // subject tags keyed by activity_feed.id
	LatestRecordedAt time.Time              // the database time of the read: the next poll starts 5 minutes before it
	NextBefore       *int64                 // more rows remain: pass it as Before
	NextSinceKey     string                 // the live page is full: pass it as SinceKey
}

// Error is a filter the server refuses. Field names the query parameter.
type Error struct {
	Field   string
	Message string
}

func (e *Error) Error() string { return e.Message }

func refuse(field, msg string) error { return &Error{Field: field, Message: msg} }

// AsError returns the filter refusal in err, if there is one.
func AsError(err error) (*Error, bool) {
	var fe *Error
	ok := errors.As(err, &fe)
	return fe, ok
}

// FormatSinceKey gives the continuation key of a live page: the last row's recorded_at and id.
func FormatSinceKey(at time.Time, id int64) string {
	return at.UTC().Format(time.RFC3339Nano) + "|" + strconv.FormatInt(id, 10)
}

// ParseSinceKey reads a key from FormatSinceKey.
func ParseSinceKey(key string) (time.Time, int64, error) {
	at, id, ok := strings.Cut(key, "|")
	if !ok {
		return time.Time{}, 0, errors.New("no separator")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, 0, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return time.Time{}, 0, err
	}
	return t, n, nil
}

// SplitCategories reads a comma list. Empty items are dropped.
func SplitCategories(s string) []string {
	var out []string
	for c := range strings.SplitSeq(s, ",") {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// filterArgs are the checked filter values in query form.
type filterArgs struct {
	from, to                        pgtype.Timestamptz
	person, vessel, mooring, permit pgtype.UUID
	categories                      []string
	q                               *string
}

// check validates the filters that every read shares.
func (f Filter) check() (filterArgs, error) {
	var a filterArgs
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		return a, refuse("from", "Choose a start time on or before the end time.")
	}
	if f.From != nil {
		a.from = pgtype.Timestamptz{Time: *f.From, Valid: true}
	}
	if f.To != nil {
		a.to = pgtype.Timestamptz{Time: *f.To, Valid: true}
	}
	a.person, a.vessel, a.mooring, a.permit = pgID(f.Person), pgID(f.Vessel), pgID(f.Mooring), pgID(f.Permit)
	known := map[string]bool{}
	for _, c := range Categories {
		known[c] = true
	}
	for _, c := range f.Categories {
		if !known[c] {
			return a, refuse("categories", fmt.Sprintf("%q is not a category. Use one of: %s.", c, strings.Join(Categories, ", ")))
		}
	}
	if len(f.Categories) > 0 {
		a.categories = f.Categories
	}
	q := strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(q) > MaxQuery {
		return a, refuse("q", fmt.Sprintf("Search for at most %d characters.", MaxQuery))
	}
	if q != "" {
		esc := likeEscaper.Replace(q)
		a.q = &esc
	}
	return a, nil
}

// likeEscaper makes the search text literal in ILIKE (the default escape is a backslash).
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (s *Service) readActivity(ctx context.Context, tid uuid.UUID, read func(*gen.Queries) error) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if err := refreshCorrectedEntries(ctx, q); err != nil {
			return err
		}
		return read(q)
	})
}

// List reads one page of the feed: the live window when Since is set, else a page by id.
func (s *Service) List(ctx context.Context, tid uuid.UUID, f Filter) (Page, error) {
	a, err := f.check()
	if err != nil {
		return Page{}, err
	}
	limit := DefaultLimit
	if f.Limit != nil {
		limit = *f.Limit
	}
	if limit < 1 || limit > MaxLimit {
		return Page{}, refuse("limit", fmt.Sprintf("Ask for 1 to %d rows.", MaxLimit))
	}
	order := f.Order
	if order == "" {
		order = OrderNewest
	}
	if order != OrderNewest && order != OrderOldest {
		return Page{}, refuse("order", "Use newest or oldest.")
	}
	var keyAt pgtype.Timestamptz
	var keyID *int64
	if f.Since == nil {
		if f.SinceKey != "" {
			return Page{}, refuse("sinceKey", "Give since with sinceKey.")
		}
	} else {
		if f.Before != nil {
			return Page{}, refuse("before", "Do not give before with since.")
		}
		if f.SinceKey != "" {
			at, id, err := ParseSinceKey(f.SinceKey)
			if err != nil {
				return Page{}, refuse("sinceKey", "This sinceKey is not valid. Use the nextSinceKey of the page before.")
			}
			keyAt, keyID = pgtype.Timestamptz{Time: at, Valid: true}, &id
		}
		limit = SinceLimit
	}

	var p Page
	err = s.readActivity(ctx, tid, func(q *gen.Queries) error {
		clock, err := q.ActivityClock(ctx)
		if err != nil {
			return err
		}
		p.LatestRecordedAt = clock.Time
		// Read one row more than the page, to know whether more remain.
		n := int32(limit + 1)
		var rows []gen.ActivityFeed
		switch {
		case f.Since != nil:
			rows, err = q.ListActivitySince(ctx, gen.ListActivitySinceParams{
				Since: pgtype.Timestamptz{Time: *f.Since, Valid: true}, KeyAt: keyAt, KeyID: keyID,
				FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Categories: a.categories,
				Q: a.q, IncludeMinor: f.IncludeMinor, RowLimit: n,
			})
		case order == OrderOldest:
			// The cursor continues forward: the rows after the last one shown.
			rows, err = q.ListActivityOldest(ctx, gen.ListActivityOldestParams{
				FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Categories: a.categories,
				Q: a.q, IncludeMinor: f.IncludeMinor, AfterID: f.Before, RowLimit: n,
			})
		default:
			rows, err = q.ListActivityNewest(ctx, gen.ListActivityNewestParams{
				FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Categories: a.categories,
				Q: a.q, IncludeMinor: f.IncludeMinor, BeforeID: f.Before, RowLimit: n,
			})
		}
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[limit-1]
			if f.Since != nil {
				p.NextSinceKey = FormatSinceKey(last.RecordedAt.Time, last.ID)
			} else {
				id := last.ID
				p.NextBefore = &id
			}
		}
		p.Items = rows
		if len(rows) > 0 {
			ids := make([]int64, len(rows))
			for i, r := range rows {
				ids[i] = r.ID
			}
			subjects, err := ListSubjectTagsByIDs(ctx, q, ids)
			if err != nil {
				return err
			}
			p.Subjects = subjects
		}
		return nil
	})
	if err != nil {
		return Page{}, fmt.Errorf("feed: list: %w", err)
	}
	return p, nil
}

// Counts returns the number of rows per category under the filters (Categories and the
// paging fields are not used). Every category is present, with 0 when it has no rows.
func (s *Service) Counts(ctx context.Context, tid uuid.UUID, f Filter) (map[string]int64, error) {
	f.Categories = nil
	a, err := f.check()
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(Categories))
	for _, c := range Categories {
		out[c] = 0
	}
	err = s.readActivity(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.CountActivityByCategory(ctx, gen.CountActivityByCategoryParams{
			FromAt: a.from, ToAt: a.to, Person: a.person, Vessel: a.vessel, Mooring: a.mooring, Permit: a.permit, Q: a.q, IncludeMinor: f.IncludeMinor,
		})
		for _, r := range rows {
			out[r.Category] = r.N
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("feed: counts: %w", err)
	}
	return out, nil
}

// VesselsForPerson returns the vessel choices for one person's Logbook: the person's own
// vessels used at this municipality, and the vessels in the person's stories. Each vessel
// appears once. A person of another municipality has no choices.
func (s *Service) VesselsForPerson(ctx context.Context, tid, person uuid.UUID) ([]gen.ListActivityVesselsForPersonRow, error) {
	var rows []gen.ListActivityVesselsForPersonRow
	err := s.readActivity(ctx, tid, func(q *gen.Queries) error {
		var err error
		rows, err = q.ListActivityVesselsForPerson(ctx, person)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("feed: vessels for person: %w", err)
	}
	return rows, nil
}
