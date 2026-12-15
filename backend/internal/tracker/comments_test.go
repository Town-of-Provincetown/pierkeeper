package tracker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// The emails of the tracker (#303): a feature shows its two parts, a long text is cut with a
// mark, and each email links to the item.
func TestTrackerEmails(t *testing.T) {
	it := Item{GetTrackerItemByNumberRow: gen.GetTrackerItemByNumberRow{
		Number: 12, Kind: "feature", Title: "Export", WhatItDoes: "Exports the list.", HowItDoesIt: strings.Repeat("a", maxEmailText+10),
	}}
	subject, text, html := NewItemEmail("https://pierkeeper.com", "ops@harbor.app", it, "https://pierkeeper.com/unsubscribe?token=t1")
	if subject != "PierKeeper tracker: new feature request 12: Export" {
		t.Fatalf("subject %q", subject)
	}
	for _, s := range []string{"What it does: Exports the list.", "How it does it: aaa", "a …", "https://pierkeeper.com/admin/tracker/12"} {
		if !strings.Contains(text, s) {
			t.Fatalf("the text does not say %q", s)
		}
	}
	if strings.Contains(text, strings.Repeat("a", maxEmailText+1)) {
		t.Fatal("the long text is not cut")
	}
	if !strings.Contains(html, "Open item 12") {
		t.Fatal("the HTML has no button")
	}
	// The footer links to the unsubscribe page of the person who gets the email.
	if !strings.Contains(html, `href="https://pierkeeper.com/unsubscribe?token=t1"`) || !strings.Contains(text, "Unsubscribe: https://pierkeeper.com/unsubscribe?token=t1") {
		t.Fatal("the email has no unsubscribe link")
	}
	subject, text, _ = NewCommentEmail("https://pierkeeper.com", "ann@harbor.app", it, "One.\n\nTwo.", "https://pierkeeper.com/unsubscribe?token=t2")
	if subject != "PierKeeper tracker: new comment on 12: Export" || !strings.Contains(text, "One.\n\nTwo.") || !strings.Contains(text, "token=t2") {
		t.Fatalf("comment email: %q\n%s", subject, text)
	}
}

// The timeline is by time; at the same time an event comes before a comment.
func TestSortTimeline(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	got := []Entry{
		{Type: "comment", At: at.Add(time.Minute), Body: "later"},
		{Type: "comment", At: at, Body: "same time"},
		{Type: "created", At: at},
		{Type: "changed", At: at},
	}
	sortTimeline(got)
	var order []string
	for _, e := range got {
		order = append(order, e.Type+":"+e.Body)
	}
	if strings.Join(order, ",") != "created:,changed:,comment:same time,comment:later" {
		t.Fatalf("order %v", order)
	}
	sameTx := []Entry{
		{Type: "comment", At: at, Body: "note"},
		{Type: "changed", At: at},
		{Type: "github_issue_created", At: at},
		{Type: "imported", At: at},
	}
	sortTimeline(sameTx)
	var sameOrder []string
	for _, e := range sameTx {
		sameOrder = append(sameOrder, e.Type)
	}
	if strings.Join(sameOrder, ",") != "imported,github_issue_created,changed,comment" {
		t.Fatalf("sameTx order %v", sameOrder)
	}
}

// An account with no id has no email setting; with no mailer the tracker sends nothing.
func TestEmailSettingNeedsAnAccount(t *testing.T) {
	s := NewService(nil)
	_, err := s.SetEmails(context.Background(), Actor{Email: "x"}, false)
	var r *Refusal
	if !errors.As(err, &r) || r.Field != "emailsEnabled" {
		t.Fatalf("no account: %v", err)
	}
	s.send(context.Background(), Actor{ID: uuid.New()}, 1, KindNewItems, func(string) (string, string, string) {
		t.Fatal("no mailer: the tracker builds no email")
		return "", "", ""
	})
	// An empty unsubscribe token is refused before the database.
	if _, err := s.Unsubscribe(context.Background(), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty token: %v", err)
	}
}
