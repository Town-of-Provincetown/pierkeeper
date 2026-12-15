package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type trackerKeyJSON struct {
	Id, Name, Scope, Hint, CreatedByName string
	LastUsedAt, RevokedAt                *string
	RevokedByName                        *string
}

// TestTrackerAPIKeysE2E drives part 4 of the tracker over HTTP (#305): a super user creates an
// API key and sees it one time; an agent with the key lists the items top first, reads an item
// with its timeline, adds a comment and changes the status; the key gives no other access, not
// in a town, not without a key, not with a session; each change writes an audit row with the key;
// a revoked key stops at once; a key stops when its super user is no longer a super user.
func TestTrackerAPIKeysE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"ops@harbor.app", "ann@harbor.app"} {
		if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
			VALUES ($2,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,$1,true,now() FROM i`, email, hash); err != nil {
			t.Fatal(err)
		}
	}
	login := func(email string) *client {
		c := e.anon(t, "")
		if r := c.post("/api/v1/auth/login", obj("email", email, "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("%s login: %d", email, r.StatusCode)
		}
		return c
	}
	ops, ann := login("ops@harbor.app"), login("ann@harbor.app")

	// A town admin reaches none of the key routes.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	for name, code := range map[string]int{
		"list":   boss.get("/api/v1/admin/tracker/api-keys").StatusCode,
		"create": boss.post("/api/v1/admin/tracker/api-keys", obj("name", "x")).StatusCode,
		"revoke": boss.post("/api/v1/admin/tracker/api-keys/00000000-0000-0000-0000-000000000000/revoke", nil).StatusCode,
	} {
		if code != 403 {
			t.Fatalf("town admin %s: %d, want 403", name, code)
		}
	}

	// The name and scope are validated.
	var refused struct{ Message, Field string }
	for _, name := range []string{"  ", strings.Repeat("n", 81)} {
		decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", name)), 400, &refused)
		if refused.Field != "name" {
			t.Fatalf("name %q: field %q, want name", name, refused.Field)
		}
	}
	for _, badScope := range []string{"", "admin", "TRACKER"} {
		decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Bad scope", "scope", badScope)), 400, &refused)
		if refused.Field != "scope" {
			t.Fatalf("scope %q: field %q, want scope", badScope, refused.Field)
		}
	}

	// Ops creates a key with omitted scope (defaults to tracker). The answer holds the key; the list shows only its hint.
	var created struct {
		Key   trackerKeyJSON
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", " Builder agent ")), 201, &created)
	token := created.Token
	if !strings.HasPrefix(token, "pkt_") || len(token) < 40 || created.Key.Name != "Builder agent" ||
		created.Key.Scope != "tracker" || created.Key.Hint != token[len(token)-4:] ||
		created.Key.CreatedByName != "ops@harbor.app" || created.Key.LastUsedAt != nil {
		t.Fatalf("created key: %+v (token %q)", created.Key, token)
	}
	var stored string
	if err := e.superPool.QueryRow(ctx, `SELECT token_hash FROM tracker_api_keys WHERE id = $1`, created.Key.Id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored != auth.HashToken(token) {
		t.Fatal("the database must keep only the hash of the key")
	}

	// Items to work with: two P2 items, a P1 item and an item with no priority.
	file := func(title, priority string) int {
		body := obj("kind", "feature", "title", title, "whatItDoes", "Text of "+title)
		if priority != "" {
			body["priority"] = priority
		}
		var it trackerItemJSON
		decodeStatus(t, ops.post("/api/v1/admin/tracker/items", body), 201, &it)
		return it.Number
	}
	p2a, p2b, p1, none := file("Second P2", "P2"), file("Third P2", "P2"), file("First P1", "P1"), file("No priority", "")

	agent := e.anon(t, "")
	agent.csrf = "" // an agent has no session and no CSRF token
	// No key, a wrong key and a session without a key: 401.
	if r := agent.get("/api/v1/tracker/items"); r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("no key: %d, want 401 with WWW-Authenticate", r.StatusCode)
	}
	for _, wrong := range []string{"Bearer pkt_wrong", "Bearer " + strings.TrimPrefix(token, "pkt_"), "Basic " + token} {
		agent.header("Authorization", wrong)
		if r := agent.get("/api/v1/tracker/items"); r.StatusCode != 401 {
			t.Fatalf("wrong key %q: %d, want 401", wrong, r.StatusCode)
		}
	}
	if r := ops.get("/api/v1/tracker/items"); r.StatusCode != 401 {
		t.Fatalf("a super user session without a key: %d, want 401", r.StatusCode)
	}
	agent.header("Authorization", "Bearer "+token)

	// The list is top first: P1, then P2 by number, then no priority.
	var list []struct {
		Number   int
		Priority *string
		Status   string
	}
	decodeStatus(t, agent.get("/api/v1/tracker/items?status=backlog"), 200, &list)
	var order []int
	for _, it := range list {
		order = append(order, it.Number)
	}
	if want := []int{p1, p2a, p2b, none}; fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("agent list order %v, want %v", order, want)
	}
	decodeStatus(t, agent.get("/api/v1/tracker/items?priority=P2"), 200, &list)
	if len(list) != 2 {
		t.Fatalf("priority filter: %d items, want 2", len(list))
	}
	decodeStatus(t, agent.get("/api/v1/tracker/items?kind=feature&area=maps"), 200, &list)
	if len(list) != 0 {
		t.Fatalf("kind and area filter: %d items, want 0", len(list))
	}
	if r := agent.get("/api/v1/tracker/items?status=nonsense"); r.StatusCode != 400 {
		t.Fatalf("unknown status: %d, want 400", r.StatusCode)
	}

	// The key does not work in a town, and it opens no other route.
	inTown := e.anon(t, "ptown")
	inTown.header("Authorization", "Bearer "+token)
	if r := inTown.get("/api/v1/tracker/items"); r.StatusCode != 404 {
		t.Fatalf("key in a town: %d, want 404", r.StatusCode)
	}
	for name, code := range map[string]int{
		"console list":   agent.get("/api/v1/admin/tracker/items").StatusCode,
		"console create": agent.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "x", "whatHappened", "y")).StatusCode,
		"keys":           agent.get("/api/v1/admin/tracker/api-keys").StatusCode,
		"me":             agent.get("/api/v1/admin/tenants").StatusCode,
	} {
		if code != 401 && code != 403 {
			t.Fatalf("key on %s: %d, want 401 or 403", name, code)
		}
	}

	// Read one item, with its timeline.
	var got struct {
		Item     trackerItemJSON
		Timeline []trackerEntryJSON
	}
	decodeStatus(t, agent.get(fmt.Sprintf("/api/v1/tracker/items/%d", p1)), 200, &got)
	if got.Item.Title != "First P1" || len(got.Timeline) != 1 || got.Timeline[0].Type != "created" {
		t.Fatalf("agent read: %+v", got)
	}
	if r := agent.get("/api/v1/tracker/items/9999"); r.StatusCode != 404 {
		t.Fatalf("no item: %d, want 404", r.StatusCode)
	}

	// A comment from the key shows the name of the key, and the super users get the email.
	var tl []trackerEntryJSON
	decodeStatus(t, agent.post(fmt.Sprintf("/api/v1/tracker/items/%d/comments", p1), obj("body", "Refined against staging.")), 201, &tl)
	last := tl[len(tl)-1]
	if last.Type != "comment" || last.ActorName != "Builder agent (API key)" || last.Mine {
		t.Fatalf("agent comment: %+v", last)
	}
	for _, who := range []string{"ops@harbor.app", "ann@harbor.app"} {
		found := false
		for _, m := range e.mail.to(who) {
			if strings.Contains(m.Subject, "new comment on") && strings.Contains(m.TextBody, "Builder agent (API key) added a comment") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s got no email about the comment of the key", who)
		}
	}

	if r := agent.post("/api/v1/tracker/items/9999/comments", obj("body", "x")); r.StatusCode != 404 {
		t.Fatalf("comment on no item: %d, want 404", r.StatusCode)
	}
	decodeStatus(t, agent.post(fmt.Sprintf("/api/v1/tracker/items/%d/comments", p1), obj("body", " ")), 400, &refused)
	if refused.Field != "body" {
		t.Fatalf("empty comment: field %q", refused.Field)
	}
	if r := agent.put("/api/v1/tracker/items/9999/status", obj("status", "ready")); r.StatusCode != 404 {
		t.Fatalf("status of no item: %d, want 404", r.StatusCode)
	}

	// Change the status: the other fields stay. verified is optional.
	var moved trackerItemJSON
	decodeStatus(t, agent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p1), obj("status", "refinement_review")), 200, &moved)
	if moved.Status != "refinement_review" || moved.Priority == nil || *moved.Priority != "P1" {
		t.Fatalf("after refinement_review: %+v", moved)
	}
	decodeStatus(t, agent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p1), obj("status", "staging_review")), 200, &moved)
	if moved.Status != "staging_review" || moved.Priority == nil || *moved.Priority != "P1" || moved.WhatItDoes != "Text of First P1" || moved.Verified {
		t.Fatalf("after the move: %+v", moved)
	}
	decodeStatus(t, agent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p1), obj("status", "ready_to_promote", "verified", true)), 200, &moved)
	if !moved.Verified || moved.Status != "ready_to_promote" {
		t.Fatalf("after ready_to_promote: %+v", moved)
	}
	decodeStatus(t, agent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p2b), obj("status", "duplicate")), 400, &refused)
	if refused.Field != "duplicateOf" {
		t.Fatalf("duplicate without the other item: field %q", refused.Field)
	}
	decodeStatus(t, agent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p2b), obj("status", "duplicate", "duplicateOf", p2a)), 200, &moved)
	if moved.Status != "duplicate" || moved.DuplicateOf == nil || *moved.DuplicateOf != p2a || moved.ClosedAt == nil {
		t.Fatalf("after duplicate: %+v", moved)
	}
	decodeStatus(t, agent.get(fmt.Sprintf("/api/v1/tracker/items/%d", p1)), 200, &got)
	var changed *trackerEntryJSON
	for i := range got.Timeline {
		if got.Timeline[i].Type == "changed" {
			changed = &got.Timeline[i]
			break
		}
	}
	if changed == nil || changed.ActorName != "Builder agent (API key)" || changed.Changes[0].Field != "status" {
		t.Fatalf("the history of the move: %+v", got.Timeline)
	}

	// Each change writes an audit row with the key.
	var n int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log
		WHERE detail->>'apiKey' = $1 AND actor_email = 'Builder agent (API key)'
		  AND action IN ('tracker.comment.create', 'tracker.item.update')`, created.Key.Id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("audit rows of the key: %d, want 5 (a comment and four moves)", n)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'tracker.apikey.create'
		AND actor_email = 'ops@harbor.app' AND detail->>'key' = $1 AND detail->>'scope' = 'tracker'`, created.Key.Id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit row of the new key: %d (%v)", n, err)
	}

	// status=all lists the closed items too; the default lists only the open items.
	decodeStatus(t, agent.get("/api/v1/tracker/items"), 200, &list)
	if len(list) != 3 {
		t.Fatalf("open items: %d, want 3", len(list))
	}
	decodeStatus(t, agent.get("/api/v1/tracker/items?status=all"), 200, &list)
	if len(list) != 4 {
		t.Fatalf("all items: %d, want 4", len(list))
	}

	// The list shows the last use.
	var keys []trackerKeyJSON
	decodeStatus(t, ann.get("/api/v1/admin/tracker/api-keys"), 200, &keys)
	if len(keys) != 1 || keys[0].LastUsedAt == nil || keys[0].RevokedAt != nil {
		t.Fatalf("key list: %+v", keys)
	}

	// Ann revokes the key: it stops at once. A second revoke keeps the first.
	var revoked trackerKeyJSON
	decodeStatus(t, ann.post("/api/v1/admin/tracker/api-keys/"+created.Key.Id+"/revoke", nil), 200, &revoked)
	if revoked.RevokedAt == nil || revoked.RevokedByName == nil || *revoked.RevokedByName != "ann@harbor.app" {
		t.Fatalf("revoked: %+v", revoked)
	}
	if r := agent.get("/api/v1/tracker/items"); r.StatusCode != 401 {
		t.Fatalf("revoked key: %d, want 401", r.StatusCode)
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys/"+created.Key.Id+"/revoke", nil), 200, &revoked)
	if *revoked.RevokedByName != "ann@harbor.app" {
		t.Fatalf("a second revoke changed the first: %+v", revoked)
	}
	if r := ops.post("/api/v1/admin/tracker/api-keys/00000000-0000-0000-0000-000000000000/revoke", nil); r.StatusCode != 404 {
		t.Fatalf("revoke no key: %d, want 404", r.StatusCode)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'tracker.apikey.revoke'
		AND detail->>'key' = $1 AND detail->>'scope' = 'tracker'`, created.Key.Id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows of the revoke: %d (%v), want 1", n, err)
	}

	// A research key is created with scope=research, audited with scope, and refused on all /api/v1/tracker/*
	// routes with 403 naming both scopes without updating last_used_at.
	var researchCreated struct {
		Key   trackerKeyJSON
		Token string
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Researcher", "scope", "research")), 201, &researchCreated)
	if researchCreated.Key.Scope != "research" || researchCreated.Key.LastUsedAt != nil {
		t.Fatalf("created research key: %+v", researchCreated.Key)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'tracker.apikey.create'
		AND actor_email = 'ops@harbor.app' AND detail->>'key' = $1 AND detail->>'scope' = 'research'`, researchCreated.Key.Id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit row of the research key: %d (%v)", n, err)
	}

	researchAgent := e.anon(t, "")
	researchAgent.csrf = ""
	researchAgent.header("Authorization", "Bearer "+researchCreated.Token)
	for name, res := range map[string]*http.Response{
		"list":    researchAgent.get("/api/v1/tracker/items"),
		"get":     researchAgent.get(fmt.Sprintf("/api/v1/tracker/items/%d", p1)),
		"comment": researchAgent.post(fmt.Sprintf("/api/v1/tracker/items/%d/comments", p1), obj("body", "nope")),
		"status":  researchAgent.put(fmt.Sprintf("/api/v1/tracker/items/%d/status", p1), obj("status", "ready")),
		"export":  researchAgent.get("/api/v1/tracker/export"),
		"import":  researchAgent.post("/api/v1/tracker/import", obj("format", "pierkeeper-tracker", "version", 1, "items", []any{})),
	} {
		decodeStatus(t, res, 403, &refused)
		if !strings.Contains(refused.Message, "research") || !strings.Contains(refused.Message, "tracker") {
			t.Fatalf("research key on tracker %s: 403 message %q must name both research and tracker", name, refused.Message)
		}
	}
	var lastUsedIsNull bool
	if err := e.superPool.QueryRow(ctx, `SELECT last_used_at IS NULL FROM tracker_api_keys WHERE id = $1`, researchCreated.Key.Id).Scan(&lastUsedIsNull); err != nil || !lastUsedIsNull {
		t.Fatalf("research key last_used_at changed after 403: null=%v err=%v", lastUsedIsNull, err)
	}
	keys = nil
	decodeStatus(t, ops.get("/api/v1/admin/tracker/api-keys"), 200, &keys)
	for _, k := range keys {
		if k.Id == researchCreated.Key.Id && k.LastUsedAt != nil {
			t.Fatalf("research key list LastUsedAt = %v, want nil", *k.LastUsedAt)
		}
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys/"+researchCreated.Key.Id+"/revoke", nil), 200, &revoked)
	if revoked.Scope != "research" {
		t.Fatalf("revoked research key scope = %q, want research", revoked.Scope)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'tracker.apikey.revoke'
		AND detail->>'key' = $1 AND detail->>'scope' = 'research'`, researchCreated.Key.Id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit row of the research revoke: %d (%v)", n, err)
	}
	// Key management writes no municipal activity_feed rows.
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind LIKE 'tracker.%'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("activity_feed rows for tracker keys: %d (%v), want 0", n, err)
	}

	// A key stops when the super user who made it is no longer a super user.
	decodeStatus(t, ann.post("/api/v1/admin/tracker/api-keys", obj("name", "Verifier")), 201, &created)
	agent.header("Authorization", "Bearer "+created.Token)
	if r := agent.get("/api/v1/tracker/items"); r.StatusCode != 200 {
		t.Fatalf("Ann's key: %d, want 200", r.StatusCode)
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET is_platform_admin = false WHERE id = (SELECT identity_id FROM identity_emails WHERE email = 'ann@harbor.app')`); err != nil {
		t.Fatal(err)
	}
	if r := agent.get("/api/v1/tracker/items"); r.StatusCode != 401 {
		t.Fatalf("key of a former super user: %d, want 401", r.StatusCode)
	}
}
