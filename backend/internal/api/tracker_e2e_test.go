package api_test

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type trackerItemJSON struct {
	Id, Kind, Title, Status, ReporterName, Source, PageUrl string
	Sender                                                 *struct{ Name, Email, Role string }
	WhatItDoes, WhatHappened                               string
	Number                                                 int
	Priority                                               *string
	Areas                                                  []string
	Verified, PartlyBuilt                                  bool
	DuplicateOf                                            *int
	ClosedAt                                               *string
	Municipality                                           *struct{ Id, Slug, Name string }
	Links                                                  []struct{ Id, Kind, Url string }
}

// TestTrackerE2E drives the tracker of the platform console over HTTP (#301): only a super
// user reaches it; a super user files items, lists them with filters and a search, changes the
// status, priority and areas, closes an item as a duplicate, links pull requests and commits;
// the rules refuse with the field; every change writes a platform audit row.
func TestTrackerE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}

	// Nobody signed in: 401. A town admin: 403 (the tracker is for super users only).
	anon := e.anon(t, "")
	if r := anon.get("/api/v1/admin/tracker/items"); r.StatusCode != 401 {
		t.Fatalf("anonymous list: %d, want 401", r.StatusCode)
	}
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	for _, r := range []struct {
		name string
		code int
	}{
		{"list", boss.get("/api/v1/admin/tracker/items").StatusCode},
		{"create", boss.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "x", "whatHappened", "y")).StatusCode},
		{"get", boss.get("/api/v1/admin/tracker/items/1").StatusCode},
		{"update", boss.put("/api/v1/admin/tracker/items/1", obj("kind", "bug", "title", "x", "status", "ready", "areas", []string{}, "verified", false, "partlyBuilt", false)).StatusCode},
		{"link", boss.post("/api/v1/admin/tracker/items/1/links", obj("url", "https://github.com/a/b/pull/1")).StatusCode},
	} {
		if r.code != 403 {
			t.Fatalf("town admin %s: %d, want 403", r.name, r.code)
		}
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super user login: %d", r.StatusCode)
	}

	// The rules refuse with the field.
	for _, c := range []struct {
		body  map[string]any
		field string
	}{
		{obj("kind", "idea", "title", "x"), "kind"},
		{obj("kind", "feature", "title", "   ", "whatItDoes", "y"), "title"},
		{obj("kind", "feature", "title", "No text"), "whatItDoes"},
		{obj("kind", "bug", "title", "No text"), "whatHappened"},
		{obj("kind", "bug", "title", "x", "whatHappened", "y", "areas", []string{"boats"}), "areas"},
		{obj("kind", "bug", "title", "x", "whatHappened", "y", "priority", "P9"), "priority"},
		{obj("kind", "bug", "title", "x", "whatHappened", "y", "pageUrl", "javascript:alert(1)"), "pageUrl"},
		{obj("kind", "bug", "title", "x", "whatHappened", "y", "municipalityId", "00000000-0000-0000-0000-000000000001"), "municipalityId"},
	} {
		r := ops.post("/api/v1/admin/tracker/items", c.body)
		var bad struct{ Message, Field string }
		decodeStatus(t, r, 400, &bad)
		if bad.Field != c.field || bad.Message == "" {
			t.Fatalf("refusal for %v: %+v, want field %s", c.body, bad, c.field)
		}
	}

	// File a feature and a bug. The numbers follow each other; the item starts in the backlog.
	var feature, bug trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "  Export the permits  ", "whatItDoes", "A harbormaster exports 100% of the permits.",
		"howItDoesIt", "A button on the permits page.", "priority", "P2", "areas", []string{"platform", "permits", "permits"},
		"municipalityId", e.tenantID.String(), "pageUrl", "https://pierkeeper.com/ptown/admin/permits")), 201, &feature)
	if feature.Title != "Export the permits" || feature.Status != "backlog" || feature.Kind != "feature" ||
		feature.ReporterName != "ops@harbor.app" || feature.Source != "console" || feature.Priority == nil || *feature.Priority != "P2" {
		t.Fatalf("feature: %+v", feature)
	}
	if len(feature.Areas) != 2 || feature.Areas[0] != "permits" || feature.Areas[1] != "platform" {
		t.Fatalf("areas: %v, want [permits platform] (the order of the list, each once)", feature.Areas)
	}
	if feature.Municipality == nil || feature.Municipality.Slug != "ptown" {
		t.Fatalf("municipality: %+v", feature.Municipality)
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "bug", "title", "The map is blank", "whatHappened", "The map shows nothing.",
		"whatShouldHaveHappened", "The moorings show.", "stepsToRecreate", "Open the map.", "areas", []string{"maps"})), 201, &bug)
	if bug.Number != feature.Number+1 || bug.Priority != nil {
		t.Fatalf("bug: number %d after %d, priority %v", bug.Number, feature.Number, bug.Priority)
	}

	// The list: filters and the search (title, text, number; % matches only itself).
	list := func(query string) []trackerItemJSON {
		t.Helper()
		var rows []trackerItemJSON
		decodeStatus(t, ops.get("/api/v1/admin/tracker/items"+query), 200, &rows)
		return rows
	}
	if rows := list(""); len(rows) != 2 || rows[0].Number != bug.Number {
		t.Fatalf("list: %+v, want the bug first (last changed first)", rows)
	}
	for query, want := range map[string]int{
		"?kind=bug": 1, "?kind=feature": 1, "?status=open": 2, "?status=closed": 0, "?status=backlog": 2,
		"?priority=P2": 1, "?area=maps": 1, "?area=security": 0,
		"?q=" + url.QueryEscape("blank"): 1, "?q=" + url.QueryEscape("button on"): 1,
		"?q=" + url.QueryEscape("100%"): 1, "?q=" + url.QueryEscape("%"): 1, "?q=" + url.QueryEscape("_"): 0,
		"?q=" + url.QueryEscape(fmt.Sprintf("#%d", bug.Number)): 1,
	} {
		if rows := list(query); len(rows) != want {
			t.Fatalf("list %s: %d rows, want %d", query, len(rows), want)
		}
	}
	if r := ops.get("/api/v1/admin/tracker/items?status=gone"); r.StatusCode != 400 {
		t.Fatalf("unknown status filter: %d, want 400", r.StatusCode)
	}

	// Read one; an unknown number is 404.
	var got trackerItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", bug.Number)), 200, &got)
	if got.WhatHappened != "The map shows nothing." || len(got.Links) != 0 {
		t.Fatalf("get: %+v", got)
	}
	if r := ops.get("/api/v1/admin/tracker/items/999999"); r.StatusCode != 404 {
		t.Fatalf("unknown item: %d, want 404", r.StatusCode)
	}

	// Change the status, priority, areas and labels.
	update := func(kv ...any) map[string]any {
		body := obj("kind", "bug", "title", "The map is blank", "whatHappened", "The map shows nothing.",
			"status", "backlog", "areas", []string{"maps"}, "verified", false, "partlyBuilt", false)
		for k, v := range obj(kv...) {
			body[k] = v
		}
		return body
	}
	path := fmt.Sprintf("/api/v1/admin/tracker/items/%d", bug.Number)
	decodeStatus(t, ops.put(path, update("status", "in_progress", "priority", "P1", "areas", []string{"maps", "mobile"}, "verified", true, "partlyBuilt", true)), 200, &got)
	if got.Status != "in_progress" || got.Priority == nil || *got.Priority != "P1" || len(got.Areas) != 2 || !got.Verified || !got.PartlyBuilt || got.ClosedAt != nil {
		t.Fatalf("update: %+v", got)
	}

	// A duplicate needs another item that exists.
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{update("status", "duplicate"), 400},
		{update("status", "duplicate", "duplicateOf", bug.Number), 400},
		{update("status", "duplicate", "duplicateOf", 999999), 400},
		{update("status", "closed"), 400},
	} {
		if r := ops.put(path, c.body); r.StatusCode != c.code {
			t.Fatalf("update %v: %d, want %d", c.body, r.StatusCode, c.code)
		}
	}
	decodeStatus(t, ops.put(path, update("status", "duplicate", "duplicateOf", feature.Number)), 200, &got)
	if got.Status != "duplicate" || got.DuplicateOf == nil || *got.DuplicateOf != feature.Number || got.ClosedAt == nil {
		t.Fatalf("duplicate: %+v", got)
	}
	if rows := list("?status=closed"); len(rows) != 1 || rows[0].Number != bug.Number {
		t.Fatalf("closed list: %+v", rows)
	}
	// Open again: the duplicate link and the closed time clear. (A fresh value: the JSON leaves
	// out an empty duplicateOf and closedAt.)
	got = trackerItemJSON{}
	decodeStatus(t, ops.put(path, update("status", "ready", "duplicateOf", feature.Number)), 200, &got)
	if got.Status != "ready" || got.DuplicateOf != nil || got.ClosedAt != nil {
		t.Fatalf("open again: %+v", got)
	}
	if r := ops.put("/api/v1/admin/tracker/items/999999", update()); r.StatusCode != 404 {
		t.Fatalf("update unknown item: %d, want 404", r.StatusCode)
	}

	// Links: a pull request and a commit. The address is cleaned; a second add keeps one link.
	links := path + "/links"
	decodeStatus(t, ops.post(links, obj("url", "https://github.com/arelplane/harbormaster/pull/301/files?w=1")), 200, &got)
	decodeStatus(t, ops.post(links, obj("url", "https://github.com/arelplane/harbormaster/pull/301")), 200, &got)
	decodeStatus(t, ops.post(links, obj("url", "https://github.com/arelplane/harbormaster/commit/DE3D624D")), 200, &got)
	if len(got.Links) != 2 || got.Links[0].Kind != "pull_request" || got.Links[0].Url != "https://github.com/arelplane/harbormaster/pull/301" ||
		got.Links[1].Kind != "commit" || got.Links[1].Url != "https://github.com/arelplane/harbormaster/commit/de3d624d" {
		t.Fatalf("links: %+v", got.Links)
	}
	var bad struct{ Field string }
	decodeStatus(t, ops.post(links, obj("url", "https://example.com/pull/1")), 400, &bad)
	if bad.Field != "url" {
		t.Fatalf("bad link field: %q", bad.Field)
	}
	if r := ops.post("/api/v1/admin/tracker/items/999999/links", obj("url", "https://github.com/a/b/pull/1")); r.StatusCode != 404 {
		t.Fatalf("link on unknown item: %d, want 404", r.StatusCode)
	}
	decodeStatus(t, ops.del(links+"/"+got.Links[0].Id), 200, &got)
	if len(got.Links) != 1 || got.Links[0].Kind != "commit" {
		t.Fatalf("after remove: %+v", got.Links)
	}
	if r := ops.del(links + "/00000000-0000-0000-0000-000000000001"); r.StatusCode != 404 {
		t.Fatalf("remove unknown link: %d, want 404", r.StatusCode)
	}
	if r := boss.del(links + "/" + got.Links[0].Id); r.StatusCode != 403 {
		t.Fatalf("town admin removes a link: %d, want 403", r.StatusCode)
	}

	// A save that changes nothing writes no audit row.
	decodeStatus(t, ops.put(path, update("status", "ready")), 200, &got)

	// Every change wrote a platform audit row, by the super user.
	counts := map[string]int{}
	rows, err := e.superPool.Query(ctx, `SELECT action, actor_email FROM platform_audit_log WHERE action LIKE 'tracker.%'`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var action, actor string
		if err := rows.Scan(&action, &actor); err != nil {
			t.Fatal(err)
		}
		if actor != "ops@harbor.app" {
			t.Fatalf("audit actor %q", actor)
		}
		counts[action]++
	}
	rows.Close()
	want := map[string]int{"tracker.item.create": 2, "tracker.item.update": 3, "tracker.item.link.add": 2, "tracker.item.link.remove": 1}
	if fmt.Sprint(counts) != fmt.Sprint(want) {
		t.Fatalf("audit rows: %v, want %v", counts, want)
	}
	var changes string
	if err := e.superPool.QueryRow(ctx, `SELECT detail->'changes'->'status'->>'to' FROM platform_audit_log
		WHERE action = 'tracker.item.update' ORDER BY created_at, id LIMIT 1`).Scan(&changes); err != nil || changes != "in_progress" {
		t.Fatalf("the first update's audit names the new status: %q (%v)", changes, err)
	}
}
