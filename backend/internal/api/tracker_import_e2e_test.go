package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

type trackerExportJSON struct {
	Format     string            `json:"format"`
	Version    int               `json:"version"`
	Instance   map[string]string `json:"instance"`
	ExportedAt string            `json:"exportedAt"`
	Items      []map[string]any  `json:"items"`
}

type trackerImportJSON struct{ Added, Updated, Unchanged []int }

// TestTrackerImportE2E drives the export and the import of the tracker over HTTP (#333): the
// export holds the items of the filter with their links and comments, and an item that
// duplicates a different item brings that item; an import into the same instance changes
// nothing; an import into a different instance adds the items with new numbers and an
// "imported" history entry; a second import updates the item and adds only the new comments;
// a file that is not correct changes nothing; only a super user exports or imports; each
// export and import writes an audit row.
func TestTrackerImportE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}

	// A town admin can do neither.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := boss.get("/api/v1/admin/tracker/export"); r.StatusCode != 403 {
		t.Fatalf("town admin export: %d, want 403", r.StatusCode)
	}
	if r := boss.post("/api/v1/admin/tracker/import", obj("format", "pierkeeper-tracker")); r.StatusCode != 403 {
		t.Fatalf("town admin import: %d, want 403", r.StatusCode)
	}

	// Three items: a feature with a municipality, a link and a comment; a bug; a duplicate of the bug.
	var a, b, c trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "feature", "title", "Export permits",
		"whatItDoes", "A CSV of the permits.", "priority", "P1", "areas", []string{"permits"}, "municipalityId", e.tenantID)), 201, &a)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Map is blank", "whatHappened", "Grey box.")), 201, &b)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "bug", "title", "Blank map", "whatHappened", "Nothing shows.")), 201, &c)
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d", c.Number), obj("kind", "bug", "title", "Blank map",
		"whatHappened", "Nothing shows.", "status", "duplicate", "duplicateOf", b.Number, "areas", []string{}, "verified", false, "partlyBuilt", false)), 200, &c)
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/links", a.Number), obj("url", "https://github.com/arelplane/harbormaster/pull/12")), 200, &a)
	var tl []trackerEntryJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/comments", a.Number), obj("body", "Arel wants a PDF too.")), 201, &tl)

	// The export of the duplicates brings the item that the duplicate points at.
	var file trackerExportJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/export?status=duplicate"), 200, &file)
	if len(file.Items) != 2 || int(file.Items[0]["number"].(float64)) != b.Number || int(file.Items[1]["number"].(float64)) != c.Number {
		t.Fatalf("export of the duplicates: %+v", file.Items)
	}
	// The filters of the list also limit the export.
	file = trackerExportJSON{}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/export?kind=feature&priority=P1&area=permits&status=open"), 200, &file)
	if len(file.Items) != 1 || int(file.Items[0]["number"].(float64)) != a.Number {
		t.Fatalf("export with filters: %+v", file.Items)
	}
	file = trackerExportJSON{}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/export?kind=bug&area=permits"), 200, &file)
	if len(file.Items) != 0 {
		t.Fatalf("export of bugs in permits: %+v", file.Items)
	}
	if r := ops.get("/api/v1/admin/tracker/export?status=nonsense"); r.StatusCode != 400 {
		t.Fatalf("export with a bad filter: %d, want 400", r.StatusCode)
	}

	// The export of every item.
	resp := ops.get("/api/v1/admin/tracker/export")
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("export: %d %s", resp.StatusCode, raw)
	}
	file = trackerExportJSON{} // a fresh value: Unmarshal merges into the maps of the first export
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	self := file.Instance["id"]
	if file.Format != "pierkeeper-tracker" || file.Version != 1 || self == "" || len(file.Items) != 3 {
		t.Fatalf("export: %s", raw)
	}
	first := file.Items[0]
	if first["key"] != fmt.Sprintf("%s#%d", self, a.Number) || first["municipalitySlug"] != "ptown" || first["priority"] != "P1" ||
		len(first["links"].([]any)) != 1 || len(first["comments"].([]any)) != 1 || !strings.Contains(first["label"].(string), fmt.Sprintf("item %d", a.Number)) {
		t.Fatalf("the exported feature: %+v", first)
	}
	if file.Items[2]["duplicateOf"] != fmt.Sprintf("%s#%d", self, b.Number) {
		t.Fatalf("the exported duplicate: %+v", file.Items[2])
	}

	// An import into the instance that made the file changes nothing.
	var res trackerImportJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", file), 200, &res)
	if len(res.Added) != 0 || len(res.Updated) != 0 || len(res.Unchanged) != 3 {
		t.Fatalf("import into the same instance: %+v", res)
	}

	// A different instance (the production tracker): the items come in with new numbers.
	if _, err := e.superPool.Exec(ctx, `UPDATE tracker_instance SET id = gen_random_uuid()`); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", file), 200, &res)
	if len(res.Added) != 3 || len(res.Updated) != 0 {
		t.Fatalf("import into a different instance: %+v", res)
	}
	newA, newB, newC := res.Added[0], res.Added[1], res.Added[2]
	if newA <= c.Number {
		t.Fatalf("the new items reuse the numbers: %v", res.Added)
	}
	var got trackerItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", newA)), 200, &got)
	if got.Title != "Export permits" || got.Source != "import" || got.ReporterName != "ops@harbor.app" || got.Municipality == nil ||
		got.Municipality.Slug != "ptown" || len(got.Links) != 1 || got.Priority == nil || *got.Priority != "P1" {
		t.Fatalf("the imported feature: %+v", got)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", newA)), 200, &tl)
	if len(tl) < 2 || tl[0].Type != "imported" || !strings.Contains(tl[0].Changes[0].To, fmt.Sprintf("item %d", a.Number)) {
		t.Fatalf("the history of the imported feature: %+v", tl)
	}
	comments := 0
	for _, en := range tl {
		if en.Type == "comment" {
			comments++
			if en.ActorName != "ops@harbor.app" || *en.Body != "Arel wants a PDF too." || en.Mine {
				t.Fatalf("the imported comment: %+v", en)
			}
		}
	}
	if comments != 1 {
		t.Fatalf("imported comments: %d, want 1", comments)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", newC)), 200, &got)
	if got.Status != "duplicate" || got.DuplicateOf == nil || *got.DuplicateOf != newB || got.ClosedAt == nil {
		t.Fatalf("the imported duplicate: %+v", got)
	}

	// A second import of a changed file updates the item and adds only the new comment.
	file.Items[0]["title"] = "Export the permits"
	file.Items[0]["status"] = "staging_review"
	file.Items[0]["comments"] = append(file.Items[0]["comments"].([]any), map[string]any{
		"key": self + "/comment/00000000-0000-0000-0000-000000000001", "authorName": "arel@harbor.app",
		"body": "Built.", "createdAt": "2026-12-07T10:00:00Z"})
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", file), 200, &res)
	if fmt.Sprint(res.Updated) != fmt.Sprint([]int{newA}) || len(res.Added) != 0 || len(res.Unchanged) != 2 {
		t.Fatalf("second import: %+v", res)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", newA)), 200, &tl)
	comments = 0
	changed := false
	for _, en := range tl {
		if en.Type == "comment" {
			comments++
		}
		if en.Type == "changed" {
			changed = true
		}
	}
	if comments != 2 || !changed {
		t.Fatalf("after the second import: %d comments (want 2), a change %v", comments, changed)
	}

	// A file that is not correct changes nothing, and the refusal names the file.
	var refused struct{ Message, Field string }
	bad := file
	bad.Format = "something"
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", bad), 400, &refused)
	if refused.Field != "file" {
		t.Fatalf("a wrong format: %+v", refused)
	}
	bad = file
	bad.Items = append([]map[string]any{}, file.Items...)
	broken := map[string]any{}
	for k, v := range file.Items[1] {
		broken[k] = v
	}
	broken["title"] = "Changed, but the next item is wrong"
	bad.Items[1] = broken
	odd := map[string]any{}
	for k, v := range file.Items[0] {
		odd[k] = v
	}
	odd["key"] = "github:arelplane/harbormaster#999"
	odd["kind"] = "idea"
	bad.Items = append(bad.Items, odd)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", bad), 400, &refused)
	if refused.Field != "file" || !strings.Contains(refused.Message, "bug or feature") {
		t.Fatalf("a wrong item: %+v", refused)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", newB)), 200, &got)
	if got.Title != "Map is blank" {
		t.Fatal("a refused import changed an item")
	}
	empty := file
	empty.Items = nil
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", empty), 400, &refused)
	twice := file
	twice.Items = append([]map[string]any{}, file.Items[0], file.Items[0])
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", twice), 400, &refused)
	if !strings.Contains(refused.Message, "two times") {
		t.Fatalf("an item two times: %+v", refused)
	}

	// An agent with a tracker API key exports and imports the same way. The key names the
	// import in the audit log, and a second import of the same file changes nothing.
	var key struct{ Token string }
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Release")), 201, &key)
	agent := e.anon(t, "")
	agent.csrf = ""
	if r := agent.get("/api/v1/tracker/export"); r.StatusCode != 401 {
		t.Fatalf("agent export with no key: %d, want 401", r.StatusCode)
	}
	agent.header("Authorization", "Bearer "+key.Token)
	var agentFile trackerExportJSON
	decodeStatus(t, agent.get("/api/v1/tracker/export?status=duplicate"), 200, &agentFile)
	var opsFile trackerExportJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/export?status=duplicate"), 200, &opsFile)
	if len(agentFile.Items) < 2 || len(agentFile.Items) != len(opsFile.Items) {
		t.Fatalf("agent export of the duplicates: %d items, the console exports %d", len(agentFile.Items), len(opsFile.Items))
	}
	if r := agent.get("/api/v1/tracker/export?status=nonsense"); r.StatusCode != 400 {
		t.Fatalf("agent export with a bad filter: %d, want 400", r.StatusCode)
	}
	decodeStatus(t, agent.post("/api/v1/tracker/import", file), 200, &res)
	if len(res.Added) != 0 || len(res.Updated) != 0 || len(res.Unchanged) != len(file.Items) {
		t.Fatalf("agent import of the same file: %+v", res)
	}
	decodeStatus(t, agent.post("/api/v1/tracker/import", empty), 400, &refused)
	if refused.Field != "file" {
		t.Fatalf("agent import of an empty file: %+v", refused)
	}
	var byKey int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log
		WHERE action = 'tracker.import' AND detail ? 'apiKey'`).Scan(&byKey); err != nil || byKey != 1 {
		t.Fatalf("audit rows of the agent import: %d (%v), want 1", byKey, err)
	}

	// The audit log has the exports and the imports.
	var exports, imports int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action = 'tracker.export'),
		count(*) FILTER (WHERE action = 'tracker.import') FROM platform_audit_log`).Scan(&exports, &imports); err != nil {
		t.Fatal(err)
	}
	if exports != 6 || imports != 4 {
		t.Fatalf("audit: %d exports (want 6), %d imports (want 4)", exports, imports)
	}
}

// TestTrackerGitHubImportE2E imports a file built with tracker.FromGitHub (#334): each
// open issue becomes an item with its column, priority, areas and comments, and keeps its
// GitHub issue number; the agent list shows that number; a second import makes no copy.
func TestTrackerGitHubImportE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	at := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	body := "Agents use a key."
	file := tracker.FromGitHub("arelplane/harbormaster", []tracker.GitHubIssue{
		{Project: tracker.ProjectStatus{Status: "in_progress"}, Number: 305, Title: "Tracker API key for agents", Body: &body, User: tracker.GitHubUser{Login: "petergene"}, CreatedAt: at,
			Labels: []tracker.GitHubLabel{{Name: "P1"}, {Name: "platform"}}},
		{Project: tracker.ProjectStatus{Status: "in_review"}, Number: 25, Title: "Feedback button", User: tracker.GitHubUser{Login: "arel"}, CreatedAt: at,
			Labels: []tracker.GitHubLabel{}},
	}, map[int32][]tracker.GitHubComment{
		305: {{ID: 77, Body: "Refined.", User: tracker.GitHubUser{Login: "petergene"}, CreatedAt: at, UpdatedAt: at}},
	}, at)

	var res trackerImportJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", file), 200, &res)
	if len(res.Added) != 2 {
		t.Fatalf("import: %+v", res)
	}
	var key struct{ Token string }
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "importer")), 201, &key)
	agent := e.anon(t, "")
	agent.header("Authorization", "Bearer "+key.Token)
	var list []struct {
		Number            int
		Status            string
		GithubIssueNumber *int
		ReporterName      string
	}
	decodeStatus(t, agent.get("/api/v1/tracker/items?status=all"), 200, &list)
	byIssue := map[int]int{}
	for _, it := range list {
		if it.GithubIssueNumber != nil {
			byIssue[*it.GithubIssueNumber] = it.Number
		}
	}
	if len(byIssue) != 2 {
		t.Fatalf("the agent list: %+v", list)
	}
	var got struct {
		Item     trackerItemJSON
		Timeline []trackerEntryJSON
	}
	decodeStatus(t, agent.get(fmt.Sprintf("/api/v1/tracker/items/%d", byIssue[305])), 200, &got)
	if got.Item.Status != "in_progress" || got.Item.Priority == nil || *got.Item.Priority != "P1" || got.Item.ReporterName != "petergene" ||
		got.Item.WhatItDoes != "Agents use a key." || len(got.Item.Areas) != 1 || got.Item.Areas[0] != "platform" {
		t.Fatalf("issue 305: %+v", got.Item)
	}
	if len(got.Timeline) != 2 || got.Timeline[0].Type != "imported" || got.Timeline[0].Changes[0].To != "GitHub issue 305" ||
		got.Timeline[1].ActorName != "petergene" {
		t.Fatalf("the history of issue 305: %+v", got.Timeline)
	}
	decodeStatus(t, agent.get(fmt.Sprintf("/api/v1/tracker/items/%d", byIssue[25])), 200, &got)
	if got.Item.Status != "in_review" || got.Item.WhatItDoes != "(The GitHub issue has no text.)" {
		t.Fatalf("issue 25: %+v", got.Item)
	}

	// A second import makes no copy.
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", file), 200, &res)
	if len(res.Added) != 0 || len(res.Unchanged) != 2 {
		t.Fatalf("second import: %+v", res)
	}
}
