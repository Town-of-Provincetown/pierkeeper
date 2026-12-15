package tracker

// The tracker, part 2 (#303): the comments of an item, the history of its changes, and the
// emails to the other super users when someone files an item or adds a comment.

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// SetMail lets the tracker send its emails. baseURL is the platform root (no trailing slash).
// Without a mailer the tracker sends no email.
func (s *Service) SetMail(m auth.Mailer, baseURL string) {
	s.mailer = m
	s.baseURL = strings.TrimRight(baseURL, "/")
}

// Change is one field of a change in the history, with its value before and after as text.
// An empty value is no value.
type Change struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Entry is one entry of the timeline of an item: a comment, or an event of its history.
type Entry struct {
	ID        uuid.UUID
	Type      string // comment, created, changed, link_added, link_removed
	At        time.Time
	ActorName string
	Body      string     // a comment
	EditedAt  *time.Time // a comment that was edited
	Mine      bool       // a comment of the viewer
	Changes   []Change
}

// ---------- history ----------

// event writes one row of the history of an item.
func event(ctx context.Context, q *gen.Queries, a Actor, itemID uuid.UUID, kind string, changes []Change) error {
	if changes == nil {
		changes = []Change{}
	}
	b, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	return q.InsertTrackerItemEvent(ctx, gen.InsertTrackerItemEventParams{
		ItemID: itemID, ActorIdentityID: pgID(nonNil(a.ID)), ActorName: a.Email, Kind: kind, Changes: b,
	})
}

// history gives the changes of an update as text, in the order of the fields on the page. A
// duplicate shows the number of the other item, and a municipality shows its name.
func history(ctx context.Context, q *gen.Queries, cur gen.TrackerItem, next gen.UpdateTrackerItemParams) ([]Change, error) {
	var out []Change
	add := func(field, from, to string) {
		if from != to {
			out = append(out, Change{Field: field, From: from, To: to})
		}
	}
	add("kind", cur.Kind, next.Kind)
	add("status", cur.Status, next.Status)
	if cur.DuplicateOfID != next.DuplicateOfID {
		from, err := itemNumber(ctx, q, idOf(cur.DuplicateOfID))
		if err != nil {
			return nil, err
		}
		to, err := itemNumber(ctx, q, idOf(next.DuplicateOfID))
		if err != nil {
			return nil, err
		}
		add("duplicateOf", from, to)
	}
	add("priority", deref(cur.Priority), deref(next.Priority))
	add("areas", strings.Join(cur.Areas, ", "), strings.Join(next.Areas, ", "))
	add("verified", strconv.FormatBool(cur.Verified), strconv.FormatBool(next.Verified))
	add("partlyBuilt", strconv.FormatBool(cur.PartlyBuilt), strconv.FormatBool(next.PartlyBuilt))
	add("title", cur.Title, next.Title)
	add("whatItDoes", cur.WhatItDoes, next.WhatItDoes)
	add("howItDoesIt", cur.HowItDoesIt, next.HowItDoesIt)
	add("whatHappened", cur.WhatHappened, next.WhatHappened)
	add("whatShouldHaveHappened", cur.WhatShouldHaveHappened, next.WhatShouldHaveHappened)
	add("stepsToRecreate", cur.StepsToRecreate, next.StepsToRecreate)
	if cur.TenantID != next.TenantID {
		from, err := tenantName(ctx, q, idOf(cur.TenantID))
		if err != nil {
			return nil, err
		}
		to, err := tenantName(ctx, q, idOf(next.TenantID))
		if err != nil {
			return nil, err
		}
		add("municipality", from, to)
	}
	add("pageUrl", cur.PageUrl, next.PageUrl)
	return out, nil
}

func itemNumber(ctx context.Context, q *gen.Queries, id *uuid.UUID) (string, error) {
	if id == nil {
		return "", nil
	}
	n, err := q.GetTrackerItemNumberByID(ctx, *id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return strconv.Itoa(int(n)), err
}

func tenantName(ctx context.Context, q *gen.Queries, id *uuid.UUID) (string, error) {
	if id == nil {
		return "", nil
	}
	n, err := q.GetTrackerTenantName(ctx, *id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return n, err
}

// Timeline gives the comments and the history of an item in one list, oldest first. viewer is
// the super user who asks: Mine marks their own comments.
func (s *Service) Timeline(ctx context.Context, viewer uuid.UUID, number int32) ([]Entry, error) {
	return s.timeline(ctx, s.store.Queries(), viewer, number)
}

func (s *Service) timeline(ctx context.Context, q *gen.Queries, viewer uuid.UUID, number int32) ([]Entry, error) {
	id, err := q.GetTrackerItemIDByNumber(ctx, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	events, err := q.ListTrackerItemEvents(ctx, id)
	if err != nil {
		return nil, err
	}
	comments, err := q.ListTrackerComments(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(events)+len(comments))
	for _, e := range events {
		var changes []Change
		if err := json.Unmarshal(e.Changes, &changes); err != nil {
			return nil, fmt.Errorf("tracker: history %s: %w", e.ID, err)
		}
		if changes == nil {
			changes = []Change{}
		}
		out = append(out, Entry{ID: e.ID, Type: e.Kind, At: e.CreatedAt.Time, ActorName: e.ActorName, Changes: changes})
	}
	for _, c := range comments {
		en := Entry{ID: c.ID, Type: "comment", At: c.CreatedAt.Time, ActorName: c.AuthorName, Body: c.Body, Changes: []Change{},
			Mine: viewer != uuid.Nil && c.AuthorIdentityID.Valid && uuid.UUID(c.AuthorIdentityID.Bytes) == viewer}
		if c.EditedAt.Valid {
			t := c.EditedAt.Time
			en.EditedAt = &t
		}
		out = append(out, en)
	}
	sortTimeline(out)
	return out, nil
}

func timelineRank(kind string) int {
	switch kind {
	case "created", "imported":
		return 0
	case "github_issue_created":
		return 1
	case "comment":
		return 3
	default:
		return 2
	}
}

// sortTimeline orders the entries by time. At the same time, item creation comes first, then
// GitHub issue creation, then other history events, and comments come last.
func sortTimeline(out []Entry) {
	slices.SortStableFunc(out, func(a, b Entry) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return cmp.Compare(timelineRank(a.Type), timelineRank(b.Type))
	})
}

// ---------- comments ----------

func cleanBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", bad("body", "Write the comment.")
	}
	if len([]rune(body)) > MaxText {
		return "", bad("body", fmt.Sprintf("Write a comment of at most %d characters.", MaxText))
	}
	return body, nil
}

// AddComment adds a comment to an item and gives the timeline. Every other super user who did
// not turn the emails off gets an email.
func (s *Service) AddComment(ctx context.Context, a Actor, number int32, body string) ([]Entry, error) {
	body, err := cleanBody(body)
	if err != nil {
		return nil, err
	}
	var out []Entry
	var item Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		c, err := q.InsertTrackerComment(ctx, gen.InsertTrackerCommentParams{
			ItemID: cur.ID, AuthorIdentityID: pgID(nonNil(a.ID)), AuthorName: a.Email, Body: body,
		})
		if err != nil {
			return err
		}
		if err := q.TouchTrackerItem(ctx, cur.ID); err != nil {
			return err
		}
		if err := audit(ctx, q, a, "tracker.comment.create", map[string]any{
			"item": cur.ID, "number": cur.Number, "comment": c.ID, "body": body,
		}); err != nil {
			return err
		}
		if item, err = s.read(ctx, q, number); err != nil {
			return err
		}
		out, err = s.timeline(ctx, q, a.ID, number)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.emailNewComment(ctx, a, item, body)
	return out, nil
}

// EditComment changes the text of a comment. Only its author can edit it. The page shows that
// it was edited. A save with the same text writes nothing.
func (s *Service) EditComment(ctx context.Context, a Actor, number int32, commentID uuid.UUID, body string) ([]Entry, error) {
	body, err := cleanBody(body)
	if err != nil {
		return nil, err
	}
	var out []Entry
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		c, err := q.LockTrackerComment(ctx, gen.LockTrackerCommentParams{ID: commentID, ItemID: cur.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if a.ID == uuid.Nil || !c.AuthorIdentityID.Valid || uuid.UUID(c.AuthorIdentityID.Bytes) != a.ID {
			return &Refusal{Status: http.StatusForbidden, Message: "You can edit only your own comments."}
		}
		if c.Body != body {
			if _, err := q.UpdateTrackerComment(ctx, gen.UpdateTrackerCommentParams{ID: c.ID, Body: body}); err != nil {
				return err
			}
			if err := audit(ctx, q, a, "tracker.comment.edit", map[string]any{
				"item": cur.ID, "number": cur.Number, "comment": c.ID, "from": c.Body, "to": body,
			}); err != nil {
				return err
			}
		}
		out, err = s.timeline(ctx, q, a.ID, number)
		return err
	})
	return out, err
}

// ---------- emails ----------

// The two kinds of tracker email. A super user turns each one on or off.
const (
	KindNewItems    = "new_items"
	KindNewComments = "new_comments"
)

// EmailSettings are the tracker emails that a super user gets.
type EmailSettings struct {
	NewItems    bool // an email when another super user files an item
	NewComments bool // an email when another super user adds a comment
}

// Emails returns the tracker email settings of the super user.
func (s *Service) Emails(ctx context.Context, id uuid.UUID) (EmailSettings, error) {
	r, err := s.store.Queries().GetTrackerEmailSettings(ctx, id)
	return EmailSettings{NewItems: r.NewItems, NewComments: r.NewComments}, err
}

// SetEmailSettings sets the tracker emails for the account of the actor.
func (s *Service) SetEmailSettings(ctx context.Context, a Actor, want EmailSettings) (EmailSettings, error) {
	if a.ID == uuid.Nil {
		return EmailSettings{}, bad("emailsEnabled", "Only a signed-in super user has email settings.")
	}
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		return setEmailSettings(ctx, q, a, want)
	})
	return want, err
}

func setEmailSettings(ctx context.Context, q *gen.Queries, a Actor, want EmailSettings) error {
	cur, err := q.GetTrackerEmailSettings(ctx, a.ID)
	if err != nil || (cur.NewItems == want.NewItems && cur.NewComments == want.NewComments) {
		return err
	}
	if want.NewItems && want.NewComments {
		err = q.DeleteTrackerEmailOptOut(ctx, a.ID)
	} else {
		err = q.SetTrackerEmailOptOut(ctx, gen.SetTrackerEmailOptOutParams{
			IdentityID: a.ID, NewItemsOff: !want.NewItems, NewCommentsOff: !want.NewComments,
		})
	}
	if err != nil {
		return err
	}
	return audit(ctx, q, a, "tracker.emails.set", map[string]any{
		"identityId": a.ID, "newItems": want.NewItems, "newComments": want.NewComments,
	})
}

// SetEmails turns both kinds of tracker email on or off for the account of the actor.
func (s *Service) SetEmails(ctx context.Context, a Actor, enabled bool) (bool, error) {
	_, err := s.SetEmailSettings(ctx, a, EmailSettings{NewItems: enabled, NewComments: enabled})
	return enabled, err
}

// Unsubscribe turns off the kind of email that the link came in, for the super user who got
// it. It needs no session: the token is the proof. It returns the kind. An unknown or expired
// token is ErrNotFound.
func (s *Service) Unsubscribe(ctx context.Context, token string) (string, error) {
	if token == "" {
		return "", ErrNotFound
	}
	var kind string
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		t, err := q.GetTrackerUnsubscribeToken(ctx, hashUnsubscribeToken(token))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		kind = t.Kind
		cur, err := q.GetTrackerEmailSettings(ctx, t.IdentityID)
		if err != nil {
			return err
		}
		want := EmailSettings{NewItems: cur.NewItems, NewComments: cur.NewComments}
		if kind == KindNewItems {
			want.NewItems = false
		} else {
			want.NewComments = false
		}
		return setEmailSettings(ctx, q, Actor{ID: t.IdentityID, Email: t.Email}, want)
	})
	return kind, err
}

func hashUnsubscribeToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// newUnsubscribeLink stores the hash of a new token for one email and returns the address of
// the page (for the footer) and of the one-click request (for the List-Unsubscribe header).
func (s *Service) newUnsubscribeLink(ctx context.Context, identity uuid.UUID, kind string) (page, oneClick string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err = s.store.Queries().InsertTrackerUnsubscribeToken(ctx, gen.InsertTrackerUnsubscribeTokenParams{
		TokenHash: hashUnsubscribeToken(token), IdentityID: identity, Kind: kind,
	}); err != nil {
		return "", "", err
	}
	q := "?token=" + url.QueryEscape(token)
	return s.baseURL + "/unsubscribe" + q, s.baseURL + "/api/v1/tracker/email-unsubscribe" + q, nil
}

// maxEmailText is the most text of one part that an email shows. The button opens the rest.
const maxEmailText = 3000

func emailText(v string) []string {
	r := []rune(v)
	if len(r) > maxEmailText {
		v = string(r[:maxEmailText]) + " …"
	}
	var out []string
	for _, p := range strings.Split(v, "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

const emailFooter = "You get this email because you are a PierKeeper super user. To stop these emails, use the Unsubscribe link below, or change your email settings in the tracker."

// NewItemEmail is the email about a new item: who filed it, the text, and a link to the item.
// unsubscribe is the address of the unsubscribe page for the person who gets the email.
func NewItemEmail(baseURL string, actor string, it Item, unsubscribe string) (subject, text, htmlBody string) {
	kind := "feature request"
	parts := []struct{ label, v string }{{"What it does", it.WhatItDoes}, {"How it does it", it.HowItDoesIt}}
	if it.Kind == "bug" {
		kind = "bug"
		parts = []struct{ label, v string }{{"What happened", it.WhatHappened},
			{"What should have happened", it.WhatShouldHaveHappened}, {"Steps to recreate it", it.StepsToRecreate}}
	}
	subject = fmt.Sprintf("PierKeeper tracker: new %s %d: %s", kind, it.Number, it.Title)
	body := []string{fmt.Sprintf("%s filed a new %s in the tracker.", actor, kind)}
	for _, p := range parts {
		if strings.TrimSpace(p.v) == "" {
			continue
		}
		paras := emailText(p.v)
		paras[0] = p.label + ": " + paras[0]
		body = append(body, paras...)
	}
	body = append(body, emailFooter)
	htmlBody, text = email.Render(email.Message{
		Brand:       email.DefaultBrand,
		Preheader:   fmt.Sprintf("%s filed %s %d.", actor, kind, it.Number),
		Heading:     fmt.Sprintf("%d: %s", it.Number, it.Title),
		Body:        body,
		Button:      &email.Button{Text: fmt.Sprintf("Open item %d", it.Number), URL: itemURL(baseURL, it.Number)},
		Unsubscribe: unsubscribe,
	})
	return subject, text, htmlBody
}

// NewCommentEmail is the email about a new comment: who wrote it, the text, and a link.
func NewCommentEmail(baseURL string, actor string, it Item, comment, unsubscribe string) (subject, text, htmlBody string) {
	subject = fmt.Sprintf("PierKeeper tracker: new comment on %d: %s", it.Number, it.Title)
	body := append([]string{fmt.Sprintf("%s added a comment to item %d:", actor, it.Number)}, emailText(comment)...)
	body = append(body, emailFooter)
	htmlBody, text = email.Render(email.Message{
		Brand:       email.DefaultBrand,
		Preheader:   fmt.Sprintf("%s commented on item %d.", actor, it.Number),
		Heading:     fmt.Sprintf("%d: %s", it.Number, it.Title),
		Body:        body,
		Button:      &email.Button{Text: fmt.Sprintf("Open item %d", it.Number), URL: itemURL(baseURL, it.Number)},
		Unsubscribe: unsubscribe,
	})
	return subject, text, htmlBody
}

func itemURL(baseURL string, number int32) string {
	return fmt.Sprintf("%s/admin/tracker/%d", baseURL, number)
}

func (s *Service) emailNewItem(ctx context.Context, a Actor, it Item) {
	s.send(ctx, a, it.Number, KindNewItems, func(unsubscribe string) (string, string, string) {
		return NewItemEmail(s.baseURL, a.Email, it, unsubscribe)
	})
}

func (s *Service) emailNewComment(ctx context.Context, a Actor, it Item, body string) {
	s.send(ctx, a, it.Number, KindNewComments, func(unsubscribe string) (string, string, string) {
		return NewCommentEmail(s.baseURL, a.Email, it, body, unsubscribe)
	})
}

// send emails every active super user except the actor and those who turned off this kind of
// email. Each email has its own unsubscribe link, in the footer and in the List-Unsubscribe
// headers (RFC 8058), so the mail program can show its own Unsubscribe button. The change is
// already saved: a failed email is logged and never fails the request.
func (s *Service) send(ctx context.Context, a Actor, number int32, kind string, build func(unsubscribe string) (subject, text, htmlBody string)) {
	if s.mailer == nil {
		return
	}
	q := s.store.Queries()
	to, err := q.ListTrackerEmailRecipients(ctx, gen.ListTrackerEmailRecipientsParams{ActorID: a.ID, Kind: kind})
	if err != nil {
		slog.Error("tracker: email recipients", "item", number, "err", err)
		return
	}
	if err := q.DeleteOldTrackerUnsubscribeTokens(ctx); err != nil {
		slog.Warn("tracker: delete old unsubscribe links", "err", err)
	}
	for _, r := range to {
		page, oneClick, err := s.newUnsubscribeLink(ctx, r.ID, kind)
		if err != nil {
			slog.Warn("tracker: unsubscribe link", "item", number, "identity", r.ID, "err", err)
			continue
		}
		subject, text, htmlBody := build(page)
		msg := auth.Email{To: r.Email, Subject: subject, TextBody: text, HTMLBody: htmlBody, Headers: map[string]string{
			"List-Unsubscribe":      "<" + oneClick + ">",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		}}
		if _, err := s.mailer.Send(ctx, msg); err != nil {
			slog.Warn("tracker: email failed", "item", number, "identity", r.ID, "err", err)
		}
	}
}
