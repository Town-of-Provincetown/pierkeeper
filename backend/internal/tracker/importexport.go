package tracker

// The tracker, export and import (#333): a file copies items from one instance to a different
// instance. A release exports its items from the staging tracker and imports the file into the
// production tracker. The two instances share no database and no credentials.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// The name and the version of the file. An import refuses a different file.
const (
	ExportFormat   = "pierkeeper-tracker"
	ExportVersion  = 1
	MaxImportItems = 2000
	maxKey         = 200
)

// ExportFile is the file of an export, and the input of an import. The JSON names are the names
// of the API (TrackerExportFile).
type ExportFile struct {
	Format     string         `json:"format"`
	Version    int            `json:"version"`
	Instance   ExportInstance `json:"instance"`
	ExportedAt time.Time      `json:"exportedAt"`
	Items      []ExportItem   `json:"items"`
}

// ExportInstance is the instance that made the file: its id and a name for people (the host).
type ExportInstance struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ExportItem is one item of the file. Key is the item in the instance that made it first, for
// example "<instance id>#12" or "github:Town-of-Provincetown/pierkeeper#305". Label says where it comes
// from, for the history. DuplicateOf is the key of the other item.
type ExportItem struct {
	Key                    string          `json:"key"`
	Label                  string          `json:"label,omitempty"`
	Number                 int32           `json:"number"`
	Kind                   string          `json:"kind"`
	Title                  string          `json:"title"`
	WhatItDoes             string          `json:"whatItDoes,omitempty"`
	HowItDoesIt            string          `json:"howItDoesIt,omitempty"`
	WhatHappened           string          `json:"whatHappened,omitempty"`
	WhatShouldHaveHappened string          `json:"whatShouldHaveHappened,omitempty"`
	StepsToRecreate        string          `json:"stepsToRecreate,omitempty"`
	Status                 string          `json:"status"`
	DuplicateOf            string          `json:"duplicateOf,omitempty"`
	Priority               *string         `json:"priority,omitempty"`
	Areas                  []string        `json:"areas"`
	Verified               bool            `json:"verified"`
	PartlyBuilt            bool            `json:"partlyBuilt"`
	MunicipalitySlug       string          `json:"municipalitySlug,omitempty"`
	PageURL                string          `json:"pageUrl,omitempty"`
	ReporterName           string          `json:"reporterName"`
	GithubIssueNumber      *int32          `json:"githubIssueNumber,omitempty"`
	CreatedAt              time.Time       `json:"createdAt"`
	Links                  []ExportLink    `json:"links"`
	Comments               []ExportComment `json:"comments"`
}

// ExportLink is a pull request or a commit of an item.
type ExportLink struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// ExportComment is a comment. Key is the comment in the instance that made it first.
type ExportComment struct {
	Key        string     `json:"key"`
	AuthorName string     `json:"authorName"`
	Body       string     `json:"body"`
	CreatedAt  time.Time  `json:"createdAt"`
	EditedAt   *time.Time `json:"editedAt,omitempty"`
}

// ImportResult gives the numbers in this instance of the items that the import added, updated
// and left as they were.
type ImportResult struct {
	Added, Updated, Unchanged []int32
}

func (s *Service) instance(ctx context.Context, q *gen.Queries) (ExportInstance, error) {
	id, err := q.GetTrackerInstanceID(ctx)
	if err != nil {
		return ExportInstance{}, err
	}
	name := "PierKeeper"
	if u, err := url.Parse(s.baseURL); err == nil && u.Host != "" {
		name = u.Host
	}
	return ExportInstance{ID: id.String(), Name: name}, nil
}

func itemKey(self string, number int32) string { return self + "#" + strconv.Itoa(int(number)) }

func commentKey(self string, id uuid.UUID) string { return self + "/comment/" + id.String() }

// ---------- export ----------

// Export gives the file of the items that match the filter (the list page), with their links
// and comments. An item that duplicates a different item brings that item too, so the import
// can close it as a duplicate.
func (s *Service) Export(ctx context.Context, a Actor, f Filter) (ExportFile, error) {
	rows, err := s.List(ctx, f)
	if err != nil {
		return ExportFile{}, err
	}
	var out ExportFile
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		self, err := s.instance(ctx, q)
		if err != nil {
			return err
		}
		out = ExportFile{Format: ExportFormat, Version: ExportVersion, Instance: self, ExportedAt: time.Now().UTC()}
		todo := make([]int32, 0, len(rows))
		for _, r := range rows {
			todo = append(todo, r.Number)
		}
		seen := map[int32]bool{}
		for len(todo) > 0 {
			n := todo[0]
			todo = todo[1:]
			if seen[n] {
				continue
			}
			seen[n] = true
			it, err := s.read(ctx, q, n)
			if err != nil {
				return err
			}
			if it.DuplicateOfNumber != nil && !seen[*it.DuplicateOfNumber] {
				todo = append(todo, *it.DuplicateOfNumber)
			}
			comments, err := q.ListTrackerComments(ctx, it.ID)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, exportItem(self, it, comments))
		}
		slices.SortFunc(out.Items, func(x, y ExportItem) int { return int(x.Number - y.Number) })
		numbers := make([]int32, 0, len(out.Items))
		for _, it := range out.Items {
			numbers = append(numbers, it.Number)
		}
		return audit(ctx, q, a, "tracker.export", map[string]any{"count": len(numbers), "numbers": numbers})
	})
	return out, err
}

func exportItem(self ExportInstance, it Item, comments []gen.TrackerComment) ExportItem {
	r := it.GetTrackerItemByNumberRow
	key := itemKey(self.ID, r.Number)
	if r.OriginKey != nil {
		key = *r.OriginKey
	}
	label := fmt.Sprintf("%s item %d", self.Name, r.Number)
	if r.GithubIssueNumber != nil {
		label += fmt.Sprintf(" (GitHub issue %d)", *r.GithubIssueNumber)
	}
	out := ExportItem{
		Key: key, Label: label, Number: r.Number, Kind: r.Kind, Title: r.Title, WhatItDoes: r.WhatItDoes,
		HowItDoesIt: r.HowItDoesIt, WhatHappened: r.WhatHappened, WhatShouldHaveHappened: r.WhatShouldHaveHappened,
		StepsToRecreate: r.StepsToRecreate, Status: r.Status, Priority: r.Priority, Areas: r.Areas,
		Verified: r.Verified, PartlyBuilt: r.PartlyBuilt, PageURL: r.PageUrl, ReporterName: r.ReporterName,
		GithubIssueNumber: r.GithubIssueNumber, CreatedAt: r.CreatedAt.Time.UTC(),
		Links: []ExportLink{}, Comments: []ExportComment{},
	}
	if r.MunicipalitySlug != nil {
		out.MunicipalitySlug = *r.MunicipalitySlug
	}
	if r.DuplicateOfNumber != nil {
		out.DuplicateOf = itemKey(self.ID, *r.DuplicateOfNumber)
		if r.DuplicateOfOriginKey != nil {
			out.DuplicateOf = *r.DuplicateOfOriginKey
		}
	}
	for _, l := range it.Links {
		out.Links = append(out.Links, ExportLink{Kind: l.Kind, URL: l.Url})
	}
	for _, c := range comments {
		ck := commentKey(self.ID, c.ID)
		if c.OriginKey != nil {
			ck = *c.OriginKey
		}
		ec := ExportComment{Key: ck, AuthorName: c.AuthorName, Body: c.Body, CreatedAt: c.CreatedAt.Time.UTC()}
		if c.EditedAt.Valid {
			t := c.EditedAt.Time.UTC()
			ec.EditedAt = &t
		}
		out.Comments = append(out.Comments, ec)
	}
	return out
}

// ---------- import ----------

func fileBad(msg string) error { return bad("file", msg) }

func itemBad(it ExportItem, msg string) error {
	name := it.Label
	if name == "" {
		name = it.Key
	}
	return fileBad(fmt.Sprintf("Item %q (%s): %s", it.Title, name, msg))
}

// Import adds the items of a file, or updates the items that an earlier import added. It
// keeps the comments that an item has and adds only the new comments. It changes nothing when
// one item of the file is not correct. It sends no email.
func (s *Service) Import(ctx context.Context, a Actor, file ExportFile) (ImportResult, error) {
	res := ImportResult{Added: []int32{}, Updated: []int32{}, Unchanged: []int32{}}
	if file.Format != ExportFormat || file.Version != ExportVersion {
		return res, fileBad("Choose a file that the Export button of a PierKeeper tracker made.")
	}
	if len(file.Items) == 0 {
		return res, fileBad("The file has no items.")
	}
	if len(file.Items) > MaxImportItems {
		return res, fileBad(fmt.Sprintf("Import at most %d items in one file.", MaxImportItems))
	}
	keys := map[string]bool{}
	for _, it := range file.Items {
		if it.Key == "" || len(it.Key) > maxKey {
			return res, itemBad(it, "The item has no key.")
		}
		if keys[it.Key] {
			return res, itemBad(it, "The file has this item two times.")
		}
		keys[it.Key] = true
	}
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		self, err := s.instance(ctx, q)
		if err != nil {
			return err
		}
		done := map[string]uuid.UUID{} // the key of a file item -> the item here
		pending := file.Items
		for len(pending) > 0 {
			var later []ExportItem
			for _, it := range pending {
				dup := pgtype.UUID{}
				if it.Status == "duplicate" {
					id, ok, err := s.resolveKey(ctx, q, self.ID, it.DuplicateOf, done)
					if err != nil {
						return err
					}
					if !ok {
						if keys[it.DuplicateOf] {
							later = append(later, it) // the other item comes later in this file
							continue
						}
						return itemBad(it, "It duplicates an item that is not in the file or in this tracker.")
					}
					dup = pgtype.UUID{Bytes: id, Valid: true}
				}
				id, kind, number, err := s.importItem(ctx, q, a, self.ID, it, dup)
				if err != nil {
					return err
				}
				done[it.Key] = id
				switch kind {
				case "added":
					res.Added = append(res.Added, number)
				case "updated":
					res.Updated = append(res.Updated, number)
				default:
					res.Unchanged = append(res.Unchanged, number)
				}
			}
			if len(later) == len(pending) {
				return itemBad(later[0], "The items of the file duplicate each other in a circle.")
			}
			pending = later
		}
		return audit(ctx, q, a, "tracker.import", map[string]any{
			"from": file.Instance.Name, "fromId": file.Instance.ID,
			"added": res.Added, "updated": res.Updated, "unchanged": res.Unchanged,
		})
	})
	if err != nil {
		return ImportResult{Added: []int32{}, Updated: []int32{}, Unchanged: []int32{}}, err
	}
	return res, nil
}

// resolveKey finds the item here for a key: an item that this instance made, an item done
// earlier in this import, or an item that an earlier import added.
func (s *Service) resolveKey(ctx context.Context, q *gen.Queries, self, key string, done map[string]uuid.UUID) (uuid.UUID, bool, error) {
	if id, ok := done[key]; ok {
		return id, true, nil
	}
	cur, ok, err := findByKey(ctx, q, self, key, nil)
	return cur.ID, ok, err
}

func findByKey(ctx context.Context, q *gen.Queries, self, key string, github *int32) (gen.TrackerItem, bool, error) {
	var cur gen.TrackerItem
	var err error
	if n, ok := strings.CutPrefix(key, self+"#"); ok {
		num, perr := strconv.ParseInt(n, 10, 32)
		if perr != nil {
			return cur, false, nil
		}
		cur, err = q.LockTrackerItemByNumber(ctx, int32(num))
	} else {
		cur, err = q.LockTrackerItemByOriginKey(ctx, &key)
		if errors.Is(err, pgx.ErrNoRows) && github != nil {
			cur, err = q.LockTrackerItemByGithubIssue(ctx, github)
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return cur, false, nil
	}
	return cur, err == nil, err
}

// importItem adds or updates one item, then its links and its comments.
func (s *Service) importItem(ctx context.Context, q *gen.Queries, a Actor, self string, it ExportItem, dup pgtype.UUID) (uuid.UUID, string, int32, error) {
	f := Fields{
		Kind: it.Kind, Title: it.Title, WhatItDoes: it.WhatItDoes, HowItDoesIt: it.HowItDoesIt,
		WhatHappened: it.WhatHappened, WhatShouldHaveHappened: it.WhatShouldHaveHappened,
		StepsToRecreate: it.StepsToRecreate, Priority: it.Priority, Areas: it.Areas, PageURL: it.PageURL,
	}
	if f.Areas == nil {
		f.Areas = []string{}
	}
	if it.MunicipalitySlug != "" { // a municipality that this instance does not have is left out
		id, err := q.GetTrackerTenantIDBySlug(ctx, it.MunicipalitySlug)
		if err == nil {
			f.TenantID = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, "", 0, err
		}
	}
	if err := s.clean(ctx, &f); err != nil {
		var r *Refusal
		if errors.As(err, &r) {
			return uuid.Nil, "", 0, itemBad(it, r.Message)
		}
		return uuid.Nil, "", 0, err
	}
	// Translate older exports without treating refinement as approval.
	switch it.Status {
	case "refinement", "refinement_review":
		it.Status = "backlog"
	case "staging_review", "ready_to_promote":
		it.Status = "in_review"
	}
	if !slices.Contains(Statuses, it.Status) {
		return uuid.Nil, "", 0, itemBad(it, "Its status is not one of the statuses.")
	}
	reporter := strings.TrimSpace(it.ReporterName)
	if reporter == "" {
		reporter = "unknown"
	}
	var origin *string
	if !strings.HasPrefix(it.Key, self+"#") {
		origin = &it.Key
	}

	cur, found, err := findByKey(ctx, q, self, it.Key, it.GithubIssueNumber)
	if err != nil {
		return uuid.Nil, "", 0, err
	}
	if !found && origin == nil {
		return uuid.Nil, "", 0, itemBad(it, "It came from this tracker, but this tracker does not have it.")
	}
	result := "unchanged"
	if found {
		next := gen.UpdateTrackerItemParams{
			ID: cur.ID, Kind: f.Kind, Title: f.Title, WhatItDoes: f.WhatItDoes, HowItDoesIt: f.HowItDoesIt,
			WhatHappened: f.WhatHappened, WhatShouldHaveHappened: f.WhatShouldHaveHappened,
			StepsToRecreate: f.StepsToRecreate, Status: it.Status, DuplicateOfID: dup, Priority: f.Priority,
			Areas: f.Areas, Verified: it.Verified, PartlyBuilt: it.PartlyBuilt, TenantID: pgID(f.TenantID),
			PageUrl: f.PageURL,
		}
		if len(diff(cur, next)) > 0 {
			updated, err := q.UpdateTrackerItem(ctx, next)
			if err != nil {
				return uuid.Nil, "", 0, err
			}
			hist, err := history(ctx, q, cur, next)
			if err != nil {
				return uuid.Nil, "", 0, err
			}
			if err := event(ctx, q, a, cur.ID, "changed", hist); err != nil {
				return uuid.Nil, "", 0, err
			}
			if err := recordLiveTransition(ctx, q, cur, updated.UpdatedAt, next.Status, next.Priority); err != nil {
				return uuid.Nil, "", 0, err
			}
			result = "updated"
		}
		if err := q.SetTrackerItemOrigin(ctx, gen.SetTrackerItemOriginParams{ID: cur.ID, OriginKey: origin, GithubIssueNumber: it.GithubIssueNumber}); err != nil {
			return uuid.Nil, "", 0, err
		}
	} else {
		created := it.CreatedAt
		if created.IsZero() || created.After(time.Now()) {
			created = time.Now()
		}
		row, err := q.InsertImportedTrackerItem(ctx, gen.InsertImportedTrackerItemParams{
			Kind: f.Kind, Title: f.Title, WhatItDoes: f.WhatItDoes, HowItDoesIt: f.HowItDoesIt,
			WhatHappened: f.WhatHappened, WhatShouldHaveHappened: f.WhatShouldHaveHappened,
			StepsToRecreate: f.StepsToRecreate, Status: it.Status, DuplicateOfID: dup, Priority: f.Priority,
			Areas: f.Areas, Verified: it.Verified, PartlyBuilt: it.PartlyBuilt, TenantID: pgID(f.TenantID),
			PageUrl: f.PageURL, ReporterName: reporter, GithubIssueNumber: it.GithubIssueNumber,
			OriginKey: origin, CreatedAt: pgtype.Timestamptz{Time: created, Valid: true},
		})
		if err != nil {
			return uuid.Nil, "", 0, err
		}
		label := it.Label
		if label == "" {
			label = it.Key
		}
		b, err := json.Marshal([]Change{{Field: "source", To: label}})
		if err != nil {
			return uuid.Nil, "", 0, err
		}
		if err := q.InsertTrackerItemEventAt(ctx, gen.InsertTrackerItemEventAtParams{
			ItemID: row.ID, ActorIdentityID: pgID(nonNil(a.ID)), ActorName: a.Email, Kind: "imported", Changes: b, At: row.CreatedAt,
		}); err != nil {
			return uuid.Nil, "", 0, err
		}
		if err := recordInitialTransition(ctx, q, row.ID, row.CreatedAt, row.Status, row.Priority); err != nil {
			return uuid.Nil, "", 0, err
		}
		cur = row
		result = "added"
	}

	for _, l := range it.Links {
		kind, clean, err := ParseLink(l.URL)
		if err != nil {
			return uuid.Nil, "", 0, itemBad(it, fmt.Sprintf("The link %q is not a pull request or a commit on github.com.", l.URL))
		}
		_, err = q.InsertTrackerItemLink(ctx, gen.InsertTrackerItemLinkParams{ItemID: cur.ID, Kind: kind, Url: clean})
		if errors.Is(err, pgx.ErrNoRows) {
			continue // the item has the link already
		} else if err != nil {
			return uuid.Nil, "", 0, err
		}
		if result == "added" {
			continue // a new item gets its links with it, with no history entry for each
		}
		if err := event(ctx, q, a, cur.ID, "link_added", []Change{{Field: "link", To: clean}}); err != nil {
			return uuid.Nil, "", 0, err
		}
		if result == "unchanged" {
			result = "updated"
		}
	}

	for _, c := range it.Comments {
		added, err := importComment(ctx, q, self, cur.ID, it, c)
		if err != nil {
			return uuid.Nil, "", 0, err
		}
		if added && result == "unchanged" {
			result = "updated"
		}
	}
	if result == "updated" {
		if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
			return uuid.Nil, "", 0, err
		}
	}
	return cur.ID, result, cur.Number, nil
}

// importComment adds a comment that the item does not have yet. A comment that this instance
// wrote is never added again.
func importComment(ctx context.Context, q *gen.Queries, self string, itemID uuid.UUID, it ExportItem, c ExportComment) (bool, error) {
	if c.Key == "" || len(c.Key) > maxKey {
		return false, itemBad(it, "A comment has no key.")
	}
	body, err := cleanBody(c.Body)
	if err != nil {
		return false, itemBad(it, "A comment has no text, or too much text.")
	}
	if idText, ok := strings.CutPrefix(c.Key, self+"/comment/"); ok {
		id, err := uuid.Parse(idText)
		if err != nil {
			return false, itemBad(it, "A comment has a key that is not correct.")
		}
		exists, err := q.TrackerCommentExists(ctx, id)
		if err != nil || exists {
			return false, err
		}
	}
	author := strings.TrimSpace(c.AuthorName)
	if author == "" {
		author = "unknown"
	}
	created := c.CreatedAt
	if created.IsZero() || created.After(time.Now()) {
		created = time.Now()
	}
	edited := pgtype.Timestamptz{}
	if c.EditedAt != nil {
		edited = pgtype.Timestamptz{Time: *c.EditedAt, Valid: true}
	}
	key := c.Key
	_, err = q.InsertImportedTrackerComment(ctx, gen.InsertImportedTrackerCommentParams{
		ItemID: itemID, AuthorName: author, Body: body, CreatedAt: pgtype.Timestamptz{Time: created, Valid: true},
		EditedAt: edited, OriginKey: &key,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // the item has the comment already
	}
	return err == nil, err
}
