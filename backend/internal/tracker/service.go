// Package tracker is the tracker of the platform console (#301): the bugs and the feature
// requests about PierKeeper itself. Only an active super user reads or writes it. The data is
// platform data: no municipality owns it, so the service uses store.Queries() and
// store.WithTx, never WithTenantTx. Every change writes a row in platform_audit_log.
package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// ErrNotFound: no item (or no link on the item) with that number or id.
var ErrNotFound = errors.New("tracker: not found")

// Refusal is a request that the rules refuse (400). Message is safe to show. Field names the
// input.
type Refusal struct {
	Status  int
	Message string
	Field   string
}

func (r *Refusal) Error() string { return r.Message }

func bad(field, msg string) error {
	return &Refusal{Status: http.StatusBadRequest, Field: field, Message: msg}
}

// Actor is the super user who makes a change (recorded in platform_audit_log).
type Actor struct {
	ID    uuid.UUID
	Email string
	// KeyID is the API key that an agent used (#305), else uuid.Nil. ID is then uuid.Nil and
	// Email is the name that the history shows.
	KeyID uuid.UUID
}

// The values of each list, in the order that the pages show them. The database checks the
// same lists (migration 0118).
var (
	Kinds      = []string{"bug", "feature"}
	Statuses   = []string{"backlog", "refinement", "refinement_review", "ready", "in_progress", "staging_review", "ready_to_promote", "done", "will_not_do", "duplicate"}
	Priorities = []string{"P1", "P2", "P3"}
	Areas      = []string{"security", "data", "billing", "permits", "maps", "messaging", "vessels", "inventory", "accounts", "mobile", "platform"}
)

// The limits of the text fields.
const (
	MaxTitle      = 200
	MaxText       = 20000
	MaxGitHubBody = 65536
	MaxURL        = 2000
)

// Closed tells if an item with this status is closed.
func Closed(status string) bool {
	return status == "done" || status == "will_not_do" || status == "duplicate"
}

// Fields are the parts of an item that a super user writes when they file it.
type Fields struct {
	Kind                   string
	Title                  string
	WhatItDoes             string
	HowItDoesIt            string
	WhatHappened           string
	WhatShouldHaveHappened string
	StepsToRecreate        string
	Priority               *string
	Areas                  []string
	TenantID               *uuid.UUID
	PageURL                string
}

// Update is a save of the detail page: the fields, the status and the two labels.
type Update struct {
	Fields
	Status      string
	DuplicateOf *int32
	Verified    bool
	PartlyBuilt bool
	// statusOnly (SetStatus, #305): keep the fields, the priority, the areas and partly built
	// of the locked row. keepVerified also keeps its verified mark.
	statusOnly, keepVerified bool
}

// Filter narrows the list. Each value is optional. Status is a status, "open" or "closed".
// Source is "all", "github" or "other".
type Filter struct {
	Kind, Status, Priority, Area, Source, Q *string
}

// ListItem is one item in the tracker list with any mirrored GitHub pull requests.
type ListItem struct {
	gen.ListTrackerItemsRow
	PullRequests []gen.TrackerGithubPullRequest
}

// Item is one item with its links, its files (#304), its GitHub pull requests (#353),
// any GitHub issues created from or linked to it (#354), and any local tracker items that
// link to this mirrored GitHub issue (#441).
type Item struct {
	gen.GetTrackerItemByNumberRow
	Links        []gen.TrackerItemLink
	Attachments  []gen.TrackerAttachment
	PullRequests []gen.TrackerGithubPullRequest
	GitHubIssues []LinkedGitHubIssue
	SourceItems  []gen.ListTrackerSourceItemsForGitHubIssueRow
}

// Service is the tracker.
type Service struct {
	store           *db.Store
	mailer          auth.Mailer   // nil: no tracker emails (a test server)
	baseURL         string        // the platform root, for the links in the emails
	blob            storage.Store // nil: no files (a test server built without a bucket)
	feedbackPerHour int           // 0 is FeedbackPerHour (feedback.go)
	gh              GitHubClient  // nil: GitHub sync and label moves are off
	githubRepo      string
}

func NewService(store *db.Store) *Service { return &Service{store: store} }

// ---------- reading ----------

// List gives the items that match the filter, last changed first.
func (s *Service) List(ctx context.Context, f Filter) ([]ListItem, error) {
	p, err := parseFilter(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Queries().ListTrackerItems(ctx, p)
	if err != nil {
		return nil, err
	}
	var issueNums []int32
	for _, r := range rows {
		if r.GithubIssueNumber != nil {
			issueNums = append(issueNums, *r.GithubIssueNumber)
		}
	}
	byIssue := map[int32][]gen.TrackerGithubPullRequest{}
	if len(issueNums) > 0 {
		prs, err := s.store.Queries().ListTrackerGitHubPullRequestsForIssues(ctx, issueNums)
		if err != nil {
			return nil, err
		}
		for _, pr := range prs {
			for _, num := range pr.LinkedIssueNumbers {
				byIssue[num] = append(byIssue[num], pr)
			}
		}
	}
	out := make([]ListItem, 0, len(rows))
	for _, r := range rows {
		var prs []gen.TrackerGithubPullRequest
		if r.GithubIssueNumber != nil {
			prs = byIssue[*r.GithubIssueNumber]
		}
		if prs == nil {
			prs = []gen.TrackerGithubPullRequest{}
		}
		out = append(out, ListItem{ListTrackerItemsRow: r, PullRequests: prs})
	}
	return out, nil
}

func parseFilter(f Filter) (gen.ListTrackerItemsParams, error) {
	p := gen.ListTrackerItemsParams{}
	if v := trimmed(f.Kind); v != nil {
		if !slices.Contains(Kinds, *v) {
			return p, bad("kind", "Choose bug or feature.")
		}
		p.Kind = v
	}
	if v := trimmed(f.Status); v != nil {
		switch {
		case *v == "open" || *v == "closed":
			open := *v == "open"
			p.Open = &open
		case slices.Contains(Statuses, *v):
			p.Status = v
		default:
			return p, bad("status", "Choose a status, open or closed.")
		}
	}
	if v := trimmed(f.Priority); v != nil {
		if !slices.Contains(Priorities, *v) {
			return p, bad("priority", "Choose P1, P2 or P3.")
		}
		p.Priority = v
	}
	if v := trimmed(f.Area); v != nil {
		if !slices.Contains(Areas, *v) {
			return p, bad("area", "Choose one of the areas.")
		}
		p.Area = v
	}
	if v := trimmed(f.Source); v != nil {
		switch *v {
		case "all":
		case "github", "other":
			p.SourceGroup = v
		default:
			return p, bad("source", "Choose all, github or other.")
		}
	}
	if v := trimmed(f.Q); v != nil {
		q := strings.TrimPrefix(*v, "#")
		if len(q) > MaxTitle {
			return p, bad("q", fmt.Sprintf("Search with at most %d characters.", MaxTitle))
		}
		q = likeEscaper.Replace(q)
		p.Q = &q
	}
	return p, nil
}

// likeEscaper makes % and _ match themselves in an ILIKE (the query uses ESCAPE '\').
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Get gives one item and its links.
func (s *Service) Get(ctx context.Context, number int32) (Item, error) {
	return s.read(ctx, s.store.Queries(), number)
}

func (s *Service) read(ctx context.Context, q *gen.Queries, number int32) (Item, error) {
	row, err := q.GetTrackerItemByNumber(ctx, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	} else if err != nil {
		return Item{}, err
	}
	links, err := q.ListTrackerItemLinks(ctx, row.ID)
	if err != nil {
		return Item{}, err
	}
	files, err := q.ListTrackerAttachments(ctx, row.ID)
	if err != nil {
		return Item{}, err
	}
	prs := []gen.TrackerGithubPullRequest{}
	if row.GithubIssueNumber != nil {
		found, err := q.ListTrackerGitHubPullRequestsForIssues(ctx, []int32{*row.GithubIssueNumber})
		if err != nil {
			return Item{}, err
		}
		if len(found) > 0 {
			prs = found
		}
	}
	ghIssues, err := s.readGitHubIssues(ctx, q, row.ID)
	if err != nil {
		return Item{}, err
	}
	sourceItems := []gen.ListTrackerSourceItemsForGitHubIssueRow{}
	if row.Source == "github" && row.GithubIssueNumber != nil {
		found, err := q.ListTrackerSourceItemsForGitHubIssue(ctx, *row.GithubIssueNumber)
		if err != nil {
			return Item{}, err
		}
		if len(found) > 0 {
			sourceItems = found
		}
	}
	return Item{
		GetTrackerItemByNumberRow: row,
		Links:                     links,
		Attachments:               files,
		PullRequests:              prs,
		GitHubIssues:              ghIssues,
		SourceItems:               sourceItems,
	}, nil
}

// ---------- writing ----------

// Create files a new item in the backlog.
func (s *Service) Create(ctx context.Context, a Actor, f Fields) (Item, error) {
	if err := s.clean(ctx, &f); err != nil {
		return Item{}, err
	}
	var out Item
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.InsertTrackerItem(ctx, gen.InsertTrackerItemParams{
			Kind: f.Kind, Title: f.Title, WhatItDoes: f.WhatItDoes, HowItDoesIt: f.HowItDoesIt,
			WhatHappened: f.WhatHappened, WhatShouldHaveHappened: f.WhatShouldHaveHappened,
			StepsToRecreate: f.StepsToRecreate, Priority: f.Priority, Areas: f.Areas,
			TenantID: pgID(f.TenantID), PageUrl: f.PageURL,
			ReporterIdentityID: pgID(nonNil(a.ID)), ReporterName: a.Email,
		})
		if err != nil {
			return err
		}
		if err := audit(ctx, q, a, "tracker.item.create", map[string]any{
			"item": row.ID, "number": row.Number, "kind": row.Kind, "title": row.Title,
			"status": row.Status, "priority": row.Priority, "areas": row.Areas,
		}); err != nil {
			return err
		}
		if err := event(ctx, q, a, row.ID, "created", nil); err != nil {
			return err
		}
		if err := recordInitialTransition(ctx, q, row.ID, row.CreatedAt, row.Status, row.Priority); err != nil {
			return err
		}
		out, err = s.read(ctx, q, row.Number)
		return err
	})
	if err != nil {
		return out, err
	}
	s.emailNewItem(ctx, a, out)
	return out, nil
}

// Update saves the detail page. A save that changes nothing writes nothing.
func (s *Service) Update(ctx context.Context, a Actor, number int32, u Update) (Item, error) {
	if !u.statusOnly {
		if err := s.clean(ctx, &u.Fields); err != nil {
			return Item{}, err
		}
	}
	if !slices.Contains(Statuses, u.Status) {
		return Item{}, bad("status", "Choose one of the statuses.")
	}
	var out Item
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if cur.Source == "github" && !u.statusOnly {
			return bad("status", "GitHub issues are edited on GitHub. Move the column here, or edit the issue on GitHub.")
		}
		if u.statusOnly {
			u.Fields = Fields{
				Kind: cur.Kind, Title: cur.Title, WhatItDoes: cur.WhatItDoes, HowItDoesIt: cur.HowItDoesIt,
				WhatHappened: cur.WhatHappened, WhatShouldHaveHappened: cur.WhatShouldHaveHappened,
				StepsToRecreate: cur.StepsToRecreate, Priority: cur.Priority, Areas: cur.Areas,
				TenantID: idOf(cur.TenantID), PageURL: cur.PageUrl,
			}
			u.PartlyBuilt = cur.PartlyBuilt
			if u.keepVerified {
				u.Verified = cur.Verified
			}
		}
		dup := pgtype.UUID{}
		if u.Status == "duplicate" {
			if u.DuplicateOf == nil {
				return bad("duplicateOf", "Enter the number of the item that this item duplicates.")
			}
			if *u.DuplicateOf == number {
				return bad("duplicateOf", "An item cannot duplicate itself.")
			}
			id, err := q.GetTrackerItemIDByNumber(ctx, *u.DuplicateOf)
			if errors.Is(err, pgx.ErrNoRows) {
				return bad("duplicateOf", fmt.Sprintf("There is no item %d.", *u.DuplicateOf))
			} else if err != nil {
				return err
			}
			dup = pgtype.UUID{Bytes: id, Valid: true}
		}
		next := gen.UpdateTrackerItemParams{
			ID: cur.ID, Kind: u.Kind, Title: u.Title, WhatItDoes: u.WhatItDoes, HowItDoesIt: u.HowItDoesIt,
			WhatHappened: u.WhatHappened, WhatShouldHaveHappened: u.WhatShouldHaveHappened,
			StepsToRecreate: u.StepsToRecreate, Status: u.Status, DuplicateOfID: dup, Priority: u.Priority,
			Areas: u.Areas, Verified: u.Verified, PartlyBuilt: u.PartlyBuilt, TenantID: pgID(u.TenantID),
			PageUrl: u.PageURL,
		}
		changes := diff(cur, next)
		if len(changes) > 0 {
			updated, err := q.UpdateTrackerItem(ctx, next)
			if err != nil {
				return err
			}
			if err := audit(ctx, q, a, "tracker.item.update", map[string]any{
				"item": cur.ID, "number": cur.Number, "changes": changes,
			}); err != nil {
				return err
			}
			hist, err := history(ctx, q, cur, next)
			if err != nil {
				return err
			}
			if err := event(ctx, q, a, cur.ID, "changed", hist); err != nil {
				return err
			}
			if err := recordLiveTransition(ctx, q, cur, updated.UpdatedAt, next.Status, next.Priority); err != nil {
				return err
			}
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}

// githubLink reads the address of a pull request or a commit on github.com, and gives the kind
// and the address without a query, a fragment or a trailing tab (such as /files).
var githubLink = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/(pull/[0-9]+|commit/[0-9a-fA-F]{7,40})(?:/[^?#]*)?(?:[?#].*)?$`)

// ParseLink gives the kind and the clean address of a GitHub link.
func ParseLink(raw string) (kind, clean string, err error) {
	raw = strings.TrimSpace(raw)
	m := githubLink.FindStringSubmatch(raw)
	if m == nil || len(raw) > MaxURL {
		return "", "", bad("url", "Enter the address of a pull request or a commit on github.com, for example https://github.com/Town-of-Provincetown/pierkeeper/pull/12.")
	}
	kind = "pull_request"
	if strings.HasPrefix(m[3], "commit/") {
		kind = "commit"
	}
	return kind, "https://github.com/" + m[1] + "/" + m[2] + "/" + strings.ToLower(m[3]), nil
}

// AddLink links a pull request or a commit. A link that the item has already is kept once.
func (s *Service) AddLink(ctx context.Context, a Actor, number int32, raw string) (Item, error) {
	kind, clean, err := ParseLink(raw)
	if err != nil {
		return Item{}, err
	}
	var out Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		link, err := q.InsertTrackerItemLink(ctx, gen.InsertTrackerItemLinkParams{ItemID: cur.ID, Kind: kind, Url: clean})
		switch {
		case errors.Is(err, pgx.ErrNoRows): // already linked: nothing to write
		case err != nil:
			return err
		default:
			if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
				return err
			}
			if err := audit(ctx, q, a, "tracker.item.link.add", map[string]any{
				"item": cur.ID, "number": cur.Number, "link": link.ID, "kind": kind, "url": clean,
			}); err != nil {
				return err
			}
			if err := event(ctx, q, a, cur.ID, "link_added", []Change{{Field: "link", To: clean}}); err != nil {
				return err
			}
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}

// RemoveLink removes one link of the item.
func (s *Service) RemoveLink(ctx context.Context, a Actor, number int32, linkID uuid.UUID) (Item, error) {
	var out Item
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		link, err := q.DeleteTrackerItemLink(ctx, gen.DeleteTrackerItemLinkParams{ID: linkID, ItemID: cur.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
			return err
		}
		if err := audit(ctx, q, a, "tracker.item.link.remove", map[string]any{
			"item": cur.ID, "number": cur.Number, "link": link.ID, "kind": link.Kind, "url": link.Url,
		}); err != nil {
			return err
		}
		if err := event(ctx, q, a, cur.ID, "link_removed", []Change{{Field: "link", From: link.Url}}); err != nil {
			return err
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}

// ---------- rules ----------

// clean trims the fields and checks them. The first part of the template is required: what a
// feature does, or what happened in a bug.
func (s *Service) clean(ctx context.Context, f *Fields) error {
	f.Kind = strings.TrimSpace(f.Kind)
	if !slices.Contains(Kinds, f.Kind) {
		return bad("kind", "Choose bug or feature.")
	}
	f.Title = strings.TrimSpace(f.Title)
	if f.Title == "" {
		return bad("title", "Enter a title.")
	}
	if len([]rune(f.Title)) > MaxTitle {
		return bad("title", fmt.Sprintf("Write a title of at most %d characters.", MaxTitle))
	}
	for _, t := range []struct {
		field string
		v     *string
	}{
		{"whatItDoes", &f.WhatItDoes}, {"howItDoesIt", &f.HowItDoesIt}, {"whatHappened", &f.WhatHappened},
		{"whatShouldHaveHappened", &f.WhatShouldHaveHappened}, {"stepsToRecreate", &f.StepsToRecreate},
	} {
		*t.v = strings.TrimSpace(*t.v)
		if len([]rune(*t.v)) > MaxText {
			return bad(t.field, fmt.Sprintf("Write at most %d characters here.", MaxText))
		}
	}
	if f.Kind == "feature" && f.WhatItDoes == "" {
		return bad("whatItDoes", "Write what the feature does.")
	}
	if f.Kind == "bug" && f.WhatHappened == "" {
		return bad("whatHappened", "Write what happened.")
	}
	if f.Priority != nil && !slices.Contains(Priorities, *f.Priority) {
		return bad("priority", "Choose P1, P2 or P3.")
	}
	areas := make([]string, 0, len(f.Areas))
	for _, a := range Areas { // the order of the list, each area once
		if slices.Contains(f.Areas, a) {
			areas = append(areas, a)
		}
	}
	for _, a := range f.Areas {
		if !slices.Contains(Areas, a) {
			return bad("areas", fmt.Sprintf("%q is not an area.", a))
		}
	}
	f.Areas = areas
	f.PageURL = strings.TrimSpace(f.PageURL)
	if f.PageURL != "" {
		u, err := url.Parse(f.PageURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(f.PageURL) > MaxURL {
			return bad("pageUrl", "Enter the full address of the page, starting with https://.")
		}
	}
	if f.TenantID != nil {
		ok, err := s.store.Queries().TrackerTenantExists(ctx, *f.TenantID)
		if err != nil {
			return err
		}
		if !ok {
			return bad("municipalityId", "Choose a municipality from the list.")
		}
	}
	return nil
}

// diff names each field that the update changes, with the value before and after.
func diff(cur gen.TrackerItem, next gen.UpdateTrackerItemParams) map[string]any {
	out := map[string]any{}
	add := func(name string, from, to any) {
		out[name] = map[string]any{"from": from, "to": to}
	}
	str := func(name, from, to string) {
		if from != to {
			add(name, from, to)
		}
	}
	str("kind", cur.Kind, next.Kind)
	str("title", cur.Title, next.Title)
	str("whatItDoes", cur.WhatItDoes, next.WhatItDoes)
	str("howItDoesIt", cur.HowItDoesIt, next.HowItDoesIt)
	str("whatHappened", cur.WhatHappened, next.WhatHappened)
	str("whatShouldHaveHappened", cur.WhatShouldHaveHappened, next.WhatShouldHaveHappened)
	str("stepsToRecreate", cur.StepsToRecreate, next.StepsToRecreate)
	str("status", cur.Status, next.Status)
	str("pageUrl", cur.PageUrl, next.PageUrl)
	if deref(cur.Priority) != deref(next.Priority) {
		add("priority", cur.Priority, next.Priority)
	}
	if !slices.Equal(cur.Areas, next.Areas) {
		add("areas", cur.Areas, next.Areas)
	}
	if cur.Verified != next.Verified {
		add("verified", cur.Verified, next.Verified)
	}
	if cur.PartlyBuilt != next.PartlyBuilt {
		add("partlyBuilt", cur.PartlyBuilt, next.PartlyBuilt)
	}
	if cur.DuplicateOfID != next.DuplicateOfID {
		add("duplicateOf", idOf(cur.DuplicateOfID), idOf(next.DuplicateOfID))
	}
	if cur.TenantID != next.TenantID {
		add("municipality", idOf(cur.TenantID), idOf(next.TenantID))
	}
	return out
}

// ---------- helpers ----------

func audit(ctx context.Context, q *gen.Queries, a Actor, action string, detail map[string]any) error {
	if a.KeyID != uuid.Nil {
		detail["apiKey"] = a.KeyID
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgID(nonNil(a.ID)), ActorEmail: a.Email, Action: action, Detail: b,
	})
}

func trimmed(v *string) *string {
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil
	}
	t := strings.TrimSpace(*v)
	return &t
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func nonNil(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func pgID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func idOf(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}
