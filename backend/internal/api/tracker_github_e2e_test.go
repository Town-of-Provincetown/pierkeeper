package api_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
)

type fakeGitHubClient struct {
	mu            sync.Mutex
	repo          string
	issues        []tracker.GitHubIssue
	prs           []tracker.GitHubPullRequest
	events        map[int32][]tracker.GitHubIssueEvent
	listIssuesErr error
	listPRsErr    error
	listEventsErr error
	createErr     error
	getErr        error
	nextIssueNum  int32
	createdBodies []string
	createdLabels [][]string
	labelErr      error
	labelOps      []string
	stateOps      []string
	stateErr      error
	onCreate      func(tracker.GitHubIssue)
	onReplace     func(issueNumber int32, oldLabel, newLabel string)
}

func (f *fakeGitHubClient) Repo() string { return f.repo }
func (f *fakeGitHubClient) ListIssues(_ context.Context) ([]tracker.GitHubIssue, error) {
	if f.listIssuesErr != nil {
		return nil, f.listIssuesErr
	}
	return f.issues, nil
}
func (f *fakeGitHubClient) ListPullRequests(_ context.Context) ([]tracker.GitHubPullRequest, error) {
	if f.listPRsErr != nil {
		return nil, f.listPRsErr
	}
	return f.prs, nil
}
func (f *fakeGitHubClient) ListIssueEvents(_ context.Context, issueNumber int32) ([]tracker.GitHubIssueEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listEventsErr != nil {
		return nil, f.listEventsErr
	}
	return slices.Clone(f.events[issueNumber]), nil
}
func (f *fakeGitHubClient) ReplaceStatusLabel(_ context.Context, issueNumber int32, oldLabel, newLabel string) error {
	f.labelOps = append(f.labelOps, fmt.Sprintf("%d:%s->%s", issueNumber, oldLabel, newLabel))
	if f.labelErr != nil {
		return f.labelErr
	}
	if f.onReplace != nil {
		f.onReplace(issueNumber, oldLabel, newLabel)
	}
	return nil
}
func (f *fakeGitHubClient) SetIssueClosed(_ context.Context, issueNumber int32, closed bool) error {
	f.stateOps = append(f.stateOps, fmt.Sprintf("%d:closed=%v", issueNumber, closed))
	return f.stateErr
}
func (f *fakeGitHubClient) CreateIssue(_ context.Context, title, body string, labels []string) (tracker.GitHubIssue, error) {
	if f.createErr != nil {
		return tracker.GitHubIssue{}, f.createErr
	}
	if f.nextIssueNum == 0 {
		f.nextIssueNum = 500
	}
	n := f.nextIssueNum
	f.nextIssueNum++
	f.createdBodies = append(f.createdBodies, body)
	f.createdLabels = append(f.createdLabels, labels)
	var ghLabels []tracker.GitHubLabel
	for _, l := range labels {
		ghLabels = append(ghLabels, tracker.GitHubLabel{Name: l})
	}
	now := time.Now().UTC()
	bodyCopy := body
	created := tracker.GitHubIssue{
		Number:    n,
		Title:     title,
		Body:      &bodyCopy,
		State:     "open",
		User:      tracker.GitHubUser{Login: "pierkeeper-app"},
		Labels:    ghLabels,
		HTMLURL:   fmt.Sprintf("https://github.com/%s/issues/%d", f.repo, n),
		CreatedAt: now,
		UpdatedAt: now,
	}
	f.issues = append(f.issues, created)
	if f.onCreate != nil {
		f.onCreate(created)
	}
	return created, nil
}
func (f *fakeGitHubClient) GetIssue(_ context.Context, issueNumber int32) (tracker.GitHubIssue, bool, error) {
	if f.getErr != nil {
		return tracker.GitHubIssue{}, false, f.getErr
	}
	for _, it := range f.issues {
		if it.Number == issueNumber {
			return it, true, nil
		}
	}
	return tracker.GitHubIssue{}, false, nil
}

func signGitHubPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestTrackerGitHubMirrorE2E(t *testing.T) {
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

	// Unconfigured webhook returns 503.
	if resp, err := http.Post("http://"+e.addr+"/api/v1/webhooks/github", "application/json", bytes.NewReader([]byte(`{}`))); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 503 {
			t.Fatalf("unconfigured webhook: %d, want 503", resp.StatusCode)
		}
	}

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("town admin login: %d", r.StatusCode)
	}

	// Town admin cannot reach GitHub mirror routes.
	if r := boss.get("/api/v1/admin/tracker/github/status"); r.StatusCode != 403 {
		t.Fatalf("town admin status: %d, want 403", r.StatusCode)
	}
	if r := boss.post("/api/v1/admin/tracker/github/sync", obj()); r.StatusCode != 403 {
		t.Fatalf("town admin sync: %d, want 403", r.StatusCode)
	}

	// Before configuration, sync returns 503.
	if r := ops.post("/api/v1/admin/tracker/github/sync", obj()); r.StatusCode != 503 {
		t.Fatalf("unconfigured sync: %d, want 503", r.StatusCode)
	}

	// Seed a local idea and a prior #334 imported issue (#353 must upgrade #334 without duplicates).
	var localIdea trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj("kind", "feature", "title", "Local idea", "whatItDoes", "Ideas stay local.")), 201, &localIdea)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/import", obj(
		"format", "pierkeeper-tracker", "version", 1,
		"instance", obj("id", "github:arelplane/harbormaster", "name", "GitHub"),
		"exportedAt", "2026-12-01T00:00:00Z",
		"items", []any{obj(
			"key", "github:arelplane/harbormaster#353", "number", 353, "kind", "feature", "title", "Old title",
			"whatItDoes", "Old body", "status", "backlog", "areas", []string{"platform"}, "verified", false,
			"partlyBuilt", false, "reporterName", "petergene", "githubIssueNumber", 353, "createdAt", "2026-12-01T00:00:00Z",
			"links", []any{}, "comments", []any{},
		)},
	)), 200, &map[string]any{})

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	fakeGH := &fakeGitHubClient{
		repo: "arelplane/harbormaster",
		issues: []tracker.GitHubIssue{
			{
				Number: 353, Title: "Tracker mirror", State: "open",
				User:      tracker.GitHubUser{Login: "petergene"},
				Assignees: []tracker.GitHubUser{{Login: "petergene"}},
				Labels:    []tracker.GitHubLabel{{Name: "P1"}, {Name: "platform"}, {Name: "status: ready to build"}},
				HTMLURL:   "https://github.com/arelplane/harbormaster/issues/353",
				CreatedAt: now, UpdatedAt: now,
			},
			{
				Number: 340, Title: "Closed fix", State: "closed",
				User:      tracker.GitHubUser{Login: "arel"},
				Labels:    []tracker.GitHubLabel{{Name: "bug"}, {Name: "status: done"}},
				HTMLURL:   "https://github.com/arelplane/harbormaster/issues/340",
				CreatedAt: now, UpdatedAt: now, ClosedAt: &now,
			},
		},
		prs: []tracker.GitHubPullRequest{
			{
				Number: 410, Title: "Implement #353", State: "open",
				User:    tracker.GitHubUser{Login: "petergene"},
				HTMLURL: "https://github.com/arelplane/harbormaster/pull/410",
				Head:    tracker.GitHubRef{Ref: "feat/353"}, Base: tracker.GitHubRef{Ref: "staging"},
				CreatedAt: now, UpdatedAt: now,
			},
			{
				Number: 411, Title: "Release to master", State: "open",
				Body:    strPtr("Includes #353 and #340."),
				User:    tracker.GitHubUser{Login: "arel"},
				HTMLURL: "https://github.com/arelplane/harbormaster/pull/411",
				Head:    tracker.GitHubRef{Ref: "staging"}, Base: tracker.GitHubRef{Ref: "master"},
				CreatedAt: now, UpdatedAt: now,
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	e.srv.SetGitHubWebhookSecret("gh-webhook-secret")

	// Status reports configured before first sync, then sync loads issues & PRs.
	var statusBefore struct {
		Configured        bool    `json:"configured"`
		WebhookConfigured bool    `json:"webhookConfigured"`
		Repo              string  `json:"repo"`
		LastSyncedAt      *string `json:"lastSyncedAt"`
		IssuesSynced      int     `json:"issuesSynced"`
		PRsSynced         int     `json:"prsSynced"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/github/status"), 200, &statusBefore)
	if !statusBefore.Configured || !statusBefore.WebhookConfigured || statusBefore.Repo != "arelplane/harbormaster" || statusBefore.LastSyncedAt != nil {
		t.Fatalf("statusBefore = %+v", statusBefore)
	}

	// Sync returns 502 when GitHub fails to list issues or PRs.
	fakeGH.listIssuesErr = errors.New("github issues down")
	if r := ops.post("/api/v1/admin/tracker/github/sync", obj()); r.StatusCode != 502 {
		t.Fatalf("sync on listIssuesErr: %d, want 502", r.StatusCode)
	}
	fakeGH.listIssuesErr = nil
	fakeGH.listPRsErr = errors.New("github prs down")
	if r := ops.post("/api/v1/admin/tracker/github/sync", obj()); r.StatusCode != 502 {
		t.Fatalf("sync on listPRsErr: %d, want 502", r.StatusCode)
	}
	fakeGH.listPRsErr = nil

	var syncRes struct {
		IssuesAdded, IssuesUpdated, PRsSynced int
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &syncRes)
	if syncRes.IssuesAdded != 1 || syncRes.IssuesUpdated != 1 || syncRes.PRsSynced != 2 {
		t.Fatalf("syncRes = %+v, want added=1 updated=1 prs=2", syncRes)
	}
	var statusAfter struct {
		LastSyncedAt *string `json:"lastSyncedAt"`
		IssuesSynced int     `json:"issuesSynced"`
		PRsSynced    int     `json:"prsSynced"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/github/status"), 200, &statusAfter)
	if statusAfter.LastSyncedAt == nil || statusAfter.IssuesSynced != 2 || statusAfter.PRsSynced != 2 {
		t.Fatalf("statusAfter = %+v", statusAfter)
	}

	// Source filtering: open by default, github vs other.
	type summaryOut struct {
		Number            int      `json:"number"`
		Title             string   `json:"title"`
		Source            string   `json:"source"`
		Status            string   `json:"status"`
		GithubIssueNumber *int     `json:"githubIssueNumber"`
		GithubState       *string  `json:"githubState"`
		Assignees         []string `json:"assignees"`
		PullRequests      []struct {
			Number  int    `json:"number"`
			BaseRef string `json:"baseRef"`
			State   string `json:"state"`
		} `json:"pullRequests"`
	}
	var openGH []summaryOut
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?status=open&source=github"), 200, &openGH)
	if len(openGH) != 1 || *openGH[0].GithubIssueNumber != 353 || len(openGH[0].PullRequests) != 2 || len(openGH[0].Assignees) != 1 {
		t.Fatalf("open github items = %+v", openGH)
	}
	var otherItems []summaryOut
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=other"), 200, &otherItems)
	if len(otherItems) != 1 || otherItems[0].Number != localIdea.Number {
		t.Fatalf("other items = %+v", otherItems)
	}
	var closedItems []summaryOut
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?status=closed"), 200, &closedItems)
	if len(closedItems) != 1 || *closedItems[0].GithubIssueNumber != 340 {
		t.Fatalf("closed items = %+v", closedItems)
	}

	// Open PRs grouped/filtered by target branch.
	var masterPRs []struct {
		Number  int    `json:"number"`
		HeadRef string `json:"headRef"`
		BaseRef string `json:"baseRef"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/github/pull-requests?state=open&base=master"), 200, &masterPRs)
	if len(masterPRs) != 1 || masterPRs[0].Number != 411 || masterPRs[0].HeadRef != "staging" {
		t.Fatalf("master PRs = %+v", masterPRs)
	}

	// Moving a GitHub item's column updates the GitHub label; GitHub failure leaves DB untouched.
	ghTrackerNum := openGH[0].Number
	fakeGH.labelErr = errors.New("github unavailable")
	if r := ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "in_progress")); r.StatusCode != 502 {
		t.Fatalf("column move on github failure: %d, want 502", r.StatusCode)
	}
	var checkAfterFail summaryOut
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum)), 200, &checkAfterFail)
	if checkAfterFail.Status != "ready" {
		t.Fatalf("status mutated despite GitHub failure: %q", checkAfterFail.Status)
	}

	fakeGH.labelErr = nil
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "in_progress")), 200, &checkAfterFail)
	if checkAfterFail.Status != "in_progress" {
		t.Fatalf("status after move = %q, want in_progress", checkAfterFail.Status)
	}
	if len(fakeGH.labelOps) < 2 || fakeGH.labelOps[len(fakeGH.labelOps)-1] != "353:status: ready to build->status: in progress" {
		t.Fatalf("labelOps = %v", fakeGH.labelOps)
	}
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "ready_to_promote")), 200, &checkAfterFail)
	if checkAfterFail.Status != "ready_to_promote" {
		t.Fatalf("status after ready_to_promote move = %q, want ready_to_promote", checkAfterFail.Status)
	}
	if fakeGH.labelOps[len(fakeGH.labelOps)-1] != "353:status: in progress->status: ready to promote" {
		t.Fatalf("labelOps after ready_to_promote = %v", fakeGH.labelOps)
	}

	// A move to done closes the GitHub issue as completed. A move out of done opens it again.
	// A move between other columns does not touch the state of the issue.
	if len(fakeGH.stateOps) != 0 {
		t.Fatalf("stateOps before done = %v, want none", fakeGH.stateOps)
	}
	var ghItem struct {
		Status      string `json:"status"`
		GithubState string `json:"githubState"`
	}
	fakeGH.stateErr = errors.New("github unavailable")
	if r := ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "done")); r.StatusCode != 502 {
		t.Fatalf("move to done when GitHub cannot close: %d, want 502", r.StatusCode)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum)), 200, &ghItem)
	if ghItem.Status != "ready_to_promote" || ghItem.GithubState != "open" {
		t.Fatalf("item after a failed close = %+v, want ready_to_promote and open", ghItem)
	}
	fakeGH.stateErr = nil
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "done")), 200, &ghItem)
	if ghItem.Status != "done" || ghItem.GithubState != "closed" {
		t.Fatalf("item after move to done = %+v, want done and closed", ghItem)
	}
	if got := fakeGH.stateOps[len(fakeGH.stateOps)-1]; got != "353:closed=true" {
		t.Fatalf("stateOps after done = %v", fakeGH.stateOps)
	}
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "ready_to_promote")), 200, &ghItem)
	if ghItem.Status != "ready_to_promote" || ghItem.GithubState != "open" {
		t.Fatalf("item after move out of done = %+v, want ready_to_promote and open", ghItem)
	}
	if got := fakeGH.stateOps[len(fakeGH.stateOps)-1]; got != "353:closed=false" || len(fakeGH.stateOps) != 3 {
		t.Fatalf("stateOps after move out of done = %v", fakeGH.stateOps)
	}

	// Body edits are refused on GitHub items.
	if r := ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum), obj(
		"kind", "feature", "title", "Edited locally", "whatItDoes", "nope", "status", "ready",
		"areas", []string{}, "verified", false, "partlyBuilt", false,
	)); r.StatusCode != 400 {
		t.Fatalf("body edit on github item: %d, want 400", r.StatusCode)
	}

	// Webhook verifies signature and updates issues + PRs.
	postHook := func(event string, body []byte, sig string) int {
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", event)
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := postHook("ping", []byte(`{}`), "sha256=deadbeef"); code != 401 {
		t.Fatalf("bad webhook signature: %d, want 401", code)
	}
	hookUpdatedAt := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	issueHook := []byte(fmt.Sprintf(`{"action":"labeled","repository":{"full_name":"arelplane/harbormaster"},"issue":{"number":353,"title":"Tracker mirror","state":"open","user":{"login":"petergene"},"assignees":[{"login":"petergene"},{"login":"arel"}],"labels":[{"name":"P1"},{"name":"platform"},{"name":"status: staging review"}],"html_url":"https://github.com/arelplane/harbormaster/issues/353","created_at":"2026-12-07T12:00:00Z","updated_at":%q}}`, hookUpdatedAt))
	if code := postHook("issues", issueHook, signGitHubPayload("gh-webhook-secret", issueHook)); code != 200 {
		t.Fatalf("issues webhook: %d, want 200", code)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum)), 200, &checkAfterFail)
	if checkAfterFail.Status != "staging_review" || len(checkAfterFail.Assignees) != 2 {
		t.Fatalf("after webhook: %+v", checkAfterFail)
	}
	promoteHookUpdatedAt := time.Now().UTC().Add(2 * time.Minute).Format(time.RFC3339)
	promoteHook := []byte(fmt.Sprintf(`{"action":"labeled","repository":{"full_name":"arelplane/harbormaster"},"issue":{"number":353,"title":"Tracker mirror","state":"open","user":{"login":"petergene"},"assignees":[{"login":"petergene"},{"login":"arel"}],"labels":[{"name":"P1"},{"name":"platform"},{"name":"status: ready to promote"}],"html_url":"https://github.com/arelplane/harbormaster/issues/353","created_at":"2026-12-07T12:00:00Z","updated_at":%q}}`, promoteHookUpdatedAt))
	if code := postHook("issues", promoteHook, signGitHubPayload("gh-webhook-secret", promoteHook)); code != 200 {
		t.Fatalf("promote webhook: %d, want 200", code)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum)), 200, &checkAfterFail)
	if checkAfterFail.Status != "ready_to_promote" {
		t.Fatalf("after ready_to_promote webhook: %+v", checkAfterFail)
	}

	prHook := []byte(`{"action":"closed","repository":{"full_name":"arelplane/harbormaster"},"pull_request":{"number":410,"title":"Implement #353","state":"closed","draft":false,"user":{"login":"petergene"},"html_url":"https://github.com/arelplane/harbormaster/pull/410","head":{"ref":"feat/353"},"base":{"ref":"staging"},"created_at":"2026-12-07T12:00:00Z","updated_at":"2026-12-07T13:10:00Z","merged_at":"2026-12-07T13:10:00Z","closed_at":"2026-12-07T13:10:00Z"}}`)
	if code := postHook("pull_request", prHook, signGitHubPayload("gh-webhook-secret", prHook)); code != 200 {
		t.Fatalf("pr webhook: %d, want 200", code)
	}
	var stillOpenPRs []struct{ Number int }
	decodeStatus(t, ops.get("/api/v1/admin/tracker/github/pull-requests?state=open"), 200, &stillOpenPRs)
	if len(stillOpenPRs) != 1 || stillOpenPRs[0].Number != 411 {
		t.Fatalf("open PRs after merge = %+v, want only #411", stillOpenPRs)
	}

	// PR listing with state=all and invalid state=bogus; source=all and invalid source=bogus.
	var allPRs []struct{ Number int }
	decodeStatus(t, ops.get("/api/v1/admin/tracker/github/pull-requests?state=all"), 200, &allPRs)
	if len(allPRs) != 2 {
		t.Fatalf("all PRs = %+v, want 2", allPRs)
	}
	if r := ops.get("/api/v1/admin/tracker/github/pull-requests?state=bogus"); r.StatusCode != 400 {
		t.Fatalf("invalid PR state: %d, want 400", r.StatusCode)
	}
	var allItems []summaryOut
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=all"), 200, &allItems)
	if len(allItems) != 3 {
		t.Fatalf("all items = %d, want 3", len(allItems))
	}
	if r := ops.get("/api/v1/admin/tracker/items?source=bogus"); r.StatusCode != 400 {
		t.Fatalf("invalid source filter: %d, want 400", r.StatusCode)
	}

	// Column move error cases, local idea column move, and agent API integration.
	if r := ops.put("/api/v1/admin/tracker/items/99999/column", obj("status", "ready")); r.StatusCode != 404 {
		t.Fatalf("missing item column move: %d, want 404", r.StatusCode)
	}
	if r := ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "will_not_do")); r.StatusCode != 400 {
		t.Fatalf("non-board column move: %d, want 400", r.StatusCode)
	}
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", localIdea.Number), obj("status", "ready")), 200, &checkAfterFail)
	if checkAfterFail.Status != "ready" {
		t.Fatalf("local idea column = %q, want ready", checkAfterFail.Status)
	}

	// Agent API: create a key, filter by source=github, and move GitHub item status through SetStatus.
	var createdKey struct {
		Token string `json:"token"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Codex")), 201, &createdKey)
	agentReq := func(method, path string, body []byte) *http.Response {
		var rdr *bytes.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, "http://"+e.addr+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+createdKey.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	var agentGH []summaryOut
	decodeStatus(t, agentReq(http.MethodGet, "/api/v1/tracker/items?source=github", nil), 200, &agentGH)
	if len(agentGH) != 1 || agentGH[0].Number != ghTrackerNum {
		t.Fatalf("agent source=github = %+v", agentGH)
	}
	decodeStatus(t, agentReq(http.MethodPut, fmt.Sprintf("/api/v1/tracker/items/%d/status", ghTrackerNum), []byte(`{"status":"done"}`)), 200, &checkAfterFail)
	if checkAfterFail.Status != "done" {
		t.Fatalf("agent SetStatus on github item = %q, want done", checkAfterFail.Status)
	}

	// 503 when GitHub client is unset on a GitHub item column move.
	e.tracker.SetGitHub(nil)
	if r := ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", ghTrackerNum), obj("status", "ready")); r.StatusCode != 503 {
		t.Fatalf("unconfigured github column move: %d, want 503", r.StatusCode)
	}

	// Remaining webhook branches: ping, unknown event, malformed JSON, other repo ignored, deleted issue.
	pingBody := []byte(`{"zen":"keep it short"}`)
	if code := postHook("ping", pingBody, signGitHubPayload("gh-webhook-secret", pingBody)); code != 200 {
		t.Fatalf("ping webhook: %d, want 200", code)
	}
	if code := postHook("push", pingBody, signGitHubPayload("gh-webhook-secret", pingBody)); code != 200 {
		t.Fatalf("unknown event webhook: %d, want 200", code)
	}
	badJSON := []byte(`{not-json`)
	if code := postHook("issues", badJSON, signGitHubPayload("gh-webhook-secret", badJSON)); code != 200 {
		t.Fatalf("malformed signed issues webhook: %d, want 200", code)
	}
	otherRepo := []byte(`{"action":"opened","repository":{"full_name":"other/repo"},"issue":{"number":999,"title":"Ignored","state":"open"}}`)
	if code := postHook("issues", otherRepo, signGitHubPayload("gh-webhook-secret", otherRepo)); code != 200 {
		t.Fatalf("other repo webhook: %d, want 200", code)
	}
	delHook := []byte(`{"action":"deleted","repository":{"full_name":"arelplane/harbormaster"},"issue":{"number":353,"title":"Tracker mirror","state":"open"}}`)
	if code := postHook("issues", delHook, signGitHubPayload("gh-webhook-secret", delHook)); code != 200 {
		t.Fatalf("deleted issues webhook: %d, want 200", code)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", ghTrackerNum)), 200, &checkAfterFail)
	if checkAfterFail.GithubState == nil || *checkAfterFail.GithubState != "closed" {
		t.Fatalf("after deleted webhook githubState = %v, want closed", checkAfterFail.GithubState)
	}
}

func TestTrackerCreateAndLinkGitHubIssuesE2E(t *testing.T) {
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

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// File a feature idea and a bug.
	var idea, bug trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Waitlist alerts",
		"whatItDoes", "Emails people when a spot opens.",
		"howItDoesIt", "A button on the waitlist.",
		"priority", "P1", "areas", []string{"permits", "messaging"},
	)), 201, &idea)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "bug", "title", "Map blank",
		"whatHappened", "Gray box.", "whatShouldHaveHappened", "Moorings show.", "stepsToRecreate", "Open map.",
		"areas", []string{"maps"},
	)), 201, &bug)

	// Town admin is forbidden on all #354 routes.
	if r := boss.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()); r.StatusCode != 403 {
		t.Fatalf("town admin create github issue: %d, want 403", r.StatusCode)
	}
	if r := boss.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 10)); r.StatusCode != 403 {
		t.Fatalf("town admin link github issue: %d, want 403", r.StatusCode)
	}
	if r := boss.del(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/10", idea.Number)); r.StatusCode != 403 {
		t.Fatalf("town admin unlink github issue: %d, want 403", r.StatusCode)
	}

	// Unconfigured GitHub returns 503 on create and 400 when linking unmirrored issue.
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()); r.StatusCode != 503 {
		t.Fatalf("unconfigured create github issue: %d, want 503", r.StatusCode)
	}
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 600)); r.StatusCode != 400 {
		t.Fatalf("unconfigured unmirrored link: %d, want 400", r.StatusCode)
	}

	now := time.Now().UTC()
	fakeGH := &fakeGitHubClient{
		repo:         "arelplane/harbormaster",
		nextIssueNum: 510,
		issues: []tracker.GitHubIssue{
			{
				Number: 600, Title: "Existing issue 600", State: "open",
				User: tracker.GitHubUser{Login: "arel"}, Assignees: []tracker.GitHubUser{{Login: "petergene"}},
				Labels: []tracker.GitHubLabel{{Name: "P2"}, {Name: "status: in progress"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/600", CreatedAt: now, UpdatedAt: now,
			},
		},
		prs: []tracker.GitHubPullRequest{
			{
				Number: 700, Title: "Fix #600", State: "open",
				User: tracker.GitHubUser{Login: "petergene"}, HTMLURL: "https://github.com/arelplane/harbormaster/pull/700",
				Head: tracker.GitHubRef{Ref: "fix-600"}, Base: tracker.GitHubRef{Ref: "staging"}, CreatedAt: now, UpdatedAt: now,
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	type itemWithGHIssues struct {
		Number       int    `json:"number"`
		Status       string `json:"status"`
		DuplicateOf  *int   `json:"duplicateOf"`
		GithubIssues []struct {
			GithubIssueNumber int     `json:"githubIssueNumber"`
			Url               string  `json:"url"`
			InMirror          bool    `json:"inMirror"`
			TrackerNumber     *int    `json:"trackerNumber"`
			Title             *string `json:"title"`
			Status            *string `json:"status"`
			GithubState       *string `json:"githubState"`
			PullRequests      []struct {
				Number int `json:"number"`
			} `json:"pullRequests"`
		} `json:"githubIssues"`
	}

	// Create GitHub issues from the idea (multiple allowed) and from the bug; 502 on GitHub failure.
	fakeGH.createErr = errors.New("github down")
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()); r.StatusCode != 502 {
		t.Fatalf("create on github error: %d, want 502", r.StatusCode)
	}
	fakeGH.createErr = nil

	var out itemWithGHIssues
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()), 201, &out)
	if len(out.GithubIssues) != 1 || out.GithubIssues[0].GithubIssueNumber != 510 || !out.GithubIssues[0].InMirror || *out.GithubIssues[0].Status != "backlog" {
		t.Fatalf("after create #1 = %+v", out.GithubIssues)
	}
	if out.Status != "duplicate" || out.DuplicateOf == nil || *out.DuplicateOf != *out.GithubIssues[0].TrackerNumber {
		t.Fatalf("idea after create #1 = (status=%q, duplicateOf=%v), want duplicate of %v", out.Status, out.DuplicateOf, out.GithubIssues[0].TrackerNumber)
	}
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", bug.Number), obj()), 201, &out)
	if len(out.GithubIssues) != 1 || out.GithubIssues[0].GithubIssueNumber != 511 {
		t.Fatalf("after bug create = %+v", out.GithubIssues)
	}

	// Link an existing GitHub issue (#600, with PR #700) to the same idea; idempotent on repeat.
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 600)), 200, &out)
	if len(out.GithubIssues) != 2 || len(out.GithubIssues[1].PullRequests) != 1 || out.GithubIssues[1].PullRequests[0].Number != 700 {
		t.Fatalf("after link #600 = %+v", out.GithubIssues)
	}
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 600)), 200, &out)
	if len(out.GithubIssues) != 2 {
		t.Fatalf("repeat link duplicated: %+v", out.GithubIssues)
	}

	// Search by GitHub issue number (#383): matches mirrored GitHub item #510 and linked idea, even when titles omit "510".
	mirror510 := *out.GithubIssues[0].TrackerNumber
	for _, query := range []string{"?q=510", "?q=%23510"} {
		var found []trackerItemJSON
		decodeStatus(t, ops.get("/api/v1/admin/tracker/items"+query), 200, &found)
		if len(found) != 2 || !((found[0].Number == mirror510 && found[1].Number == idea.Number) || (found[0].Number == idea.Number && found[1].Number == mirror510)) {
			t.Fatalf("search %s = %+v, want tracker #%d and #%d", query, found, mirror510, idea.Number)
		}
	}
	var ghOnly []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=github&q=510"), 200, &ghOnly)
	if len(ghOnly) != 1 || ghOnly[0].Number != mirror510 {
		t.Fatalf("search source=github&q=510 = %+v, want only #%d", ghOnly, mirror510)
	}
	var byTrackerNum []trackerItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items?q=%d", idea.Number)), 200, &byTrackerNum)
	if len(byTrackerNum) != 2 || !((byTrackerNum[0].Number == mirror510 && byTrackerNum[1].Number == idea.Number) || (byTrackerNum[0].Number == idea.Number && byTrackerNum[1].Number == mirror510)) {
		t.Fatalf("search by tracker number = %+v, want #%d and mirrored #%d (whose github_body names Tracker item #%d)", byTrackerNum, idea.Number, mirror510, idea.Number)
	}
	var localByTrackerNum []trackerItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items?source=other&q=%d", idea.Number)), 200, &localByTrackerNum)
	if len(localByTrackerNum) != 1 || localByTrackerNum[0].Number != idea.Number {
		t.Fatalf("search local by tracker number = %+v, want #%d", localByTrackerNum, idea.Number)
	}
	var none []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=999999"), 200, &none)
	if len(none) != 0 {
		t.Fatalf("search unknown number = %+v, want empty", none)
	}

	// Link an unmirrored issue looked up via GetIssue (400 when missing on GitHub; 502 on error).
	fakeGH.issues = append(fakeGH.issues, tracker.GitHubIssue{
		Number: 601, Title: "Looked up 601", State: "open", User: tracker.GitHubUser{Login: "arel"},
		HTMLURL: "https://github.com/arelplane/harbormaster/issues/601", CreatedAt: now, UpdatedAt: now,
	})
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 601)), 200, &out)
	if len(out.GithubIssues) != 3 || !out.GithubIssues[2].InMirror {
		t.Fatalf("after unmirrored lookup #601 = %+v", out.GithubIssues)
	}
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 9999)); r.StatusCode != 400 {
		t.Fatalf("missing github issue link: %d, want 400", r.StatusCode)
	}
	fakeGH.getErr = errors.New("github error")
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 602)); r.StatusCode != 502 {
		t.Fatalf("lookup error: %d, want 502", r.StatusCode)
	}
	fakeGH.getErr = nil

	// Cannot create/link from a GitHub mirror item itself, and 404 on unknown item.
	mirrorNum := *out.GithubIssues[0].TrackerNumber
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", mirrorNum), obj()); r.StatusCode != 400 {
		t.Fatalf("create from github mirror item: %d, want 400", r.StatusCode)
	}
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", mirrorNum), obj("githubIssueNumber", 600)); r.StatusCode != 400 {
		t.Fatalf("link from github mirror item: %d, want 400", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/tracker/items/99999/github-issues/create", obj()); r.StatusCode != 404 {
		t.Fatalf("create on missing item: %d, want 404", r.StatusCode)
	}

	// Unlink issue #601 and verify timeline records created, linked, unlinked.
	decodeStatus(t, ops.del(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/601", idea.Number)), 200, &out)
	if len(out.GithubIssues) != 2 {
		t.Fatalf("after unlink = %+v", out.GithubIssues)
	}
	if r := ops.del(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/601", idea.Number)); r.StatusCode != 404 {
		t.Fatalf("repeat unlink: %d, want 404", r.StatusCode)
	}
	var tl []trackerEntryJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", idea.Number)), 200, &tl)
	var kinds []string
	for _, ev := range tl {
		kinds = append(kinds, ev.Type)
	}
	wantKinds := "created,github_issue_created,changed,github_issue_linked,github_issue_linked,github_issue_unlinked"
	if got := fmt.Sprintf("%s", strings.Join(kinds, ",")); got != wantKinds {
		t.Fatalf("timeline kinds = %q, want %q", got, wantKinds)
	}
}

func strPtr(s string) *string { return &s }

func TestTrackerGitHubUpsertRaceE2E(t *testing.T) {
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

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	const webhookSecret = "gh-race-webhook-secret"
	fakeGH := &fakeGitHubClient{
		repo:         "arelplane/harbormaster",
		nextIssueNum: 520,
	}
	e.tracker.SetGitHub(fakeGH)
	e.srv.SetGitHubWebhookSecret(webhookSecret)

	sendWebhook := func(event string, body []byte) (int, error) {
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-Hub-Signature-256", signGitHubPayload(webhookSecret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		resp.Body.Close()
		return resp.StatusCode, nil
	}

	openedPayload := func(issueNum int32, title string) []byte {
		b, err := json.Marshal(map[string]any{
			"action":     "opened",
			"repository": map[string]any{"full_name": "arelplane/harbormaster"},
			"issue": map[string]any{
				"number":     issueNum,
				"title":      title,
				"state":      "open",
				"user":       map[string]any{"login": "pierkeeper-app"},
				"labels":     []map[string]any{{"name": "enhancement"}, {"name": "status: backlog"}},
				"html_url":   fmt.Sprintf("https://github.com/arelplane/harbormaster/issues/%d", issueNum),
				"created_at": "2026-12-07T12:00:00Z",
				"updated_at": "2026-12-07T12:00:00Z",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	type itemWithGHIssues struct {
		Number       int    `json:"number"`
		Status       string `json:"status"`
		DuplicateOf  *int   `json:"duplicateOf"`
		GithubIssues []struct {
			GithubIssueNumber int   `json:"githubIssueNumber"`
			InMirror          bool  `json:"inMirror"`
			TrackerNumber     *int  `json:"trackerNumber"`
		} `json:"githubIssues"`
	}

	// 1. Webhook commits the mirror row before CreateGitHubIssue saves.
	var idea1 trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Webhook before create saves",
		"whatItDoes", "Links the new GitHub issue even when the webhook commits first.",
	)), 201, &idea1)

	var hookErr error
	var hookCode int
	fakeGH.onCreate = func(created tracker.GitHubIssue) {
		hookCode, hookErr = sendWebhook("issues", openedPayload(created.Number, created.Title))
	}
	var out1 itemWithGHIssues
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea1.Number), obj()), 201, &out1)
	if hookErr != nil || hookCode != 200 {
		t.Fatalf("onCreate webhook: code=%d err=%v, want 200 nil", hookCode, hookErr)
	}
	if len(out1.GithubIssues) != 1 || out1.GithubIssues[0].GithubIssueNumber != 520 || !out1.GithubIssues[0].InMirror || out1.GithubIssues[0].TrackerNumber == nil {
		t.Fatalf("after webhook-first create = %+v", out1.GithubIssues)
	}
	if len(fakeGH.createdBodies) != 1 {
		t.Fatalf("createdBodies = %d, want 1", len(fakeGH.createdBodies))
	}
	var count520 int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM tracker_items WHERE github_issue_number = 520`).Scan(&count520); err != nil {
		t.Fatal(err)
	}
	if count520 != 1 {
		t.Fatalf("tracker_items count for #520 = %d, want 1", count520)
	}

	// Helper to gate two concurrent INSERT INTO tracker_items transactions for a target GitHub issue.
	runInsertGate := func(issueNum int32, lockKey int32, fn1 func() (int, []byte, error), fn2 func() (int, []byte, error)) (int, []byte, int, []byte) {
		t.Helper()
		gate, err := e.superPool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire gate connection: %v", err)
		}
		defer gate.Release()
		if _, err := gate.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
			t.Fatalf("lock gate: %v", err)
		}
		gateHeld := true
		defer func() {
			if gateHeld {
				_, _ = gate.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockKey)
			}
		}()

		if _, err := e.superPool.Exec(ctx, `
			CREATE OR REPLACE FUNCTION test_gate_tracker_github_insert() RETURNS trigger
			LANGUAGE plpgsql AS $fn$
			BEGIN
			  IF NEW.github_issue_number = TG_ARGV[0]::integer THEN
			    PERFORM pg_advisory_xact_lock(TG_ARGV[1]::bigint);
			  END IF;
			  RETURN NEW;
			END;
			$fn$`); err != nil {
			t.Fatalf("create insert gate function: %v", err)
		}
		if _, err := e.superPool.Exec(ctx, fmt.Sprintf(
			`CREATE TRIGGER aaa_test_gate_tracker_github_insert BEFORE INSERT ON tracker_items
			 FOR EACH ROW EXECUTE FUNCTION test_gate_tracker_github_insert('%d','%d')`, issueNum, lockKey)); err != nil {
			t.Fatalf("create insert gate trigger: %v", err)
		}
		defer func() {
			_, _ = e.superPool.Exec(context.Background(), `DROP TRIGGER IF EXISTS aaa_test_gate_tracker_github_insert ON tracker_items`)
			_, _ = e.superPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_gate_tracker_github_insert()`)
		}()

		type result struct {
			code int
			body []byte
			err  error
		}
		ch1 := make(chan result, 1)
		ch2 := make(chan result, 1)
		go func() {
			code, body, err := fn1()
			ch1 <- result{code: code, body: body, err: err}
		}()

		waitForInsertLocks := func(want int) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for {
				var waiting int
				if err := e.superPool.QueryRow(ctx, `
					SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database()
					  AND wait_event_type = 'Lock'
					  AND position('INSERT INTO tracker_items' in query) > 0`).Scan(&waiting); err != nil {
					t.Fatalf("inspect insert locks: %v", err)
				}
				if waiting >= want {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("timed out waiting for %d insert locks (saw %d)", want, waiting)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}

		waitForInsertLocks(1)
		go func() {
			code, body, err := fn2()
			ch2 <- result{code: code, body: body, err: err}
		}()
		waitForInsertLocks(2)

		var unlocked bool
		if err := gate.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&unlocked); err != nil || !unlocked {
			t.Fatalf("unlock gate: unlocked=%v err=%v", unlocked, err)
		}
		gateHeld = false

		var r1, r2 result
		select {
		case r1 = <-ch1:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for first concurrent request")
		}
		select {
		case r2 = <-ch2:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for second concurrent request")
		}
		if r1.err != nil {
			t.Fatalf("first concurrent request error: %v", r1.err)
		}
		if r2.err != nil {
			t.Fatalf("second concurrent request error: %v", r2.err)
		}
		return r1.code, r1.body, r2.code, r2.body
	}

	// 2. Simultaneous CreateGitHubIssue and "opened" webhook insert race on issue #521.
	var idea2 trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Concurrent webhook and create",
		"whatItDoes", "Both enter insert at the same time without failing.",
	)), 201, &idea2)

	fakeGH.onCreate = nil
	fakeGH.nextIssueNum = 521
	code1, _, code2, body2 := runInsertGate(
		521,
		400001,
		func() (int, []byte, error) {
			c, err := sendWebhook("issues", openedPayload(521, "Concurrent webhook and create"))
			return c, nil, err
		},
		func() (int, []byte, error) {
			r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea2.Number), obj())
			defer r.Body.Close()
			b, err := io.ReadAll(r.Body)
			return r.StatusCode, b, err
		},
	)
	if code1 != 200 {
		t.Fatalf("concurrent webhook status = %d, want 200", code1)
	}
	if code2 != 201 {
		t.Fatalf("concurrent create status = %d, want 201 (body: %s)", code2, string(body2))
	}
	var out2 itemWithGHIssues
	if err := json.Unmarshal(body2, &out2); err != nil {
		t.Fatal(err)
	}
	if len(out2.GithubIssues) != 1 || out2.GithubIssues[0].GithubIssueNumber != 521 || !out2.GithubIssues[0].InMirror {
		t.Fatalf("after concurrent create = %+v", out2.GithubIssues)
	}
	var count521, importedEvents521 int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM tracker_items WHERE github_issue_number = 521`).Scan(&count521); err != nil {
		t.Fatal(err)
	}
	if count521 != 1 {
		t.Fatalf("tracker_items count for #521 = %d, want 1", count521)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM tracker_item_events ev
		JOIN tracker_items it ON it.id = ev.item_id
		WHERE it.github_issue_number = 521 AND ev.kind = 'imported'`).Scan(&importedEvents521); err != nil {
		t.Fatal(err)
	}
	if importedEvents521 != 1 {
		t.Fatalf("imported events for #521 = %d, want 1", importedEvents521)
	}

	// 3. Simultaneous SyncGitHub and "opened" webhook insert race on issue #522.
	now := time.Now().UTC()
	fakeGH.issues = append(fakeGH.issues, tracker.GitHubIssue{
		Number: 522, Title: "Concurrent sync and webhook", State: "open",
		User: tracker.GitHubUser{Login: "petergene"},
		Labels: []tracker.GitHubLabel{{Name: "status: backlog"}},
		HTMLURL: "https://github.com/arelplane/harbormaster/issues/522",
		CreatedAt: now, UpdatedAt: now,
	})
	syncHookCode, _, syncCode, syncBody := runInsertGate(
		522,
		400002,
		func() (int, []byte, error) {
			c, err := sendWebhook("issues", openedPayload(522, "Concurrent sync and webhook"))
			return c, nil, err
		},
		func() (int, []byte, error) {
			r := ops.post("/api/v1/admin/tracker/github/sync", obj())
			defer r.Body.Close()
			b, err := io.ReadAll(r.Body)
			return r.StatusCode, b, err
		},
	)
	if syncHookCode != 200 {
		t.Fatalf("sync race webhook status = %d, want 200", syncHookCode)
	}
	if syncCode != 200 {
		t.Fatalf("sync race status = %d, want 200 (body: %s)", syncCode, string(syncBody))
	}
	var syncRes struct {
		IssuesAdded   int `json:"issuesAdded"`
		IssuesUpdated int `json:"issuesUpdated"`
	}
	if err := json.Unmarshal(syncBody, &syncRes); err != nil {
		t.Fatal(err)
	}
	if syncRes.IssuesAdded+syncRes.IssuesUpdated != len(fakeGH.issues) {
		t.Fatalf("syncRes = %+v, want added+updated=%d", syncRes, len(fakeGH.issues))
	}
	var count522 int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM tracker_items WHERE github_issue_number = 522`).Scan(&count522); err != nil {
		t.Fatal(err)
	}
	if count522 != 1 {
		t.Fatalf("tracker_items count for #522 = %d, want 1", count522)
	}

	// 4. origin_key-matched row missing github_issue_number gets upgraded with github_issue_number.
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO tracker_items (kind, title, status, reporter_name, source, origin_key)
		VALUES ('feature', 'Origin only 523', 'backlog', 'petergene', 'import', 'github:arelplane/harbormaster#523')`); err != nil {
		t.Fatal(err)
	}
	code523, err := sendWebhook("issues", openedPayload(523, "Origin only 523"))
	if err != nil || code523 != 200 {
		t.Fatalf("origin upgrade webhook: code=%d err=%v, want 200 nil", code523, err)
	}
	var src523 string
	var ghNum523 *int32
	if err := e.superPool.QueryRow(ctx, `
		SELECT source, github_issue_number FROM tracker_items
		WHERE origin_key = 'github:arelplane/harbormaster#523'`).Scan(&src523, &ghNum523); err != nil {
		t.Fatal(err)
	}
	if src523 != "github" || ghNum523 == nil || *ghNum523 != 523 {
		t.Fatalf("upgraded origin row = (source=%q, github_issue_number=%v), want (github, 523)", src523, ghNum523)
	}
}

func TestTrackerGitHubMoveAndWebhookOrderingE2E(t *testing.T) {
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

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	const webhookSecret = "gh-order-webhook-secret"
	t0 := time.Now().UTC().Add(-10 * time.Minute)
	fakeGH := &fakeGitHubClient{
		repo: "arelplane/harbormaster",
		issues: []tracker.GitHubIssue{
			{
				Number: 701, Title: "Move during in-order webhooks", State: "open",
				User:   tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "status: ready to build"}, {Name: "platform"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/701",
				CreatedAt: t0, UpdatedAt: t0,
			},
			{
				Number: 702, Title: "Move during reverse webhooks", State: "open",
				User:   tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "status: ready to build"}, {Name: "platform"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/702",
				CreatedAt: t0, UpdatedAt: t0,
			},
			{
				Number: 703, Title: "Move with post-commit in-order webhooks", State: "open",
				User:   tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "status: ready to build"}, {Name: "platform"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/703",
				CreatedAt: t0, UpdatedAt: t0,
			},
			{
				Number: 704, Title: "Move with post-commit reverse webhooks", State: "open",
				User:   tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "status: ready to build"}, {Name: "platform"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/704",
				CreatedAt: t0, UpdatedAt: t0,
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	e.srv.SetGitHubWebhookSecret(webhookSecret)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	sendIssueHook := func(action string, issueNum int32, title string, labels []string, updatedAt time.Time) {
		t.Helper()
		lbls := make([]map[string]string, 0, len(labels))
		for _, l := range labels {
			lbls = append(lbls, map[string]string{"name": l})
		}
		body, err := json.Marshal(map[string]any{
			"action":     action,
			"repository": map[string]any{"full_name": "arelplane/harbormaster"},
			"issue": map[string]any{
				"number":     issueNum,
				"title":      title,
				"state":      "open",
				"user":       map[string]any{"login": "petergene"},
				"labels":     lbls,
				"html_url":   fmt.Sprintf("https://github.com/arelplane/harbormaster/issues/%d", issueNum),
				"created_at": t0.Format(time.RFC3339),
				"updated_at": updatedAt.UTC().Format(time.RFC3339),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		req.Header.Set("X-Hub-Signature-256", signGitHubPayload(webhookSecret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("webhook %s #%d: status=%d, want 200", action, issueNum, resp.StatusCode)
		}
	}

	type ghMirrorItemJSON struct {
		Number            int    `json:"number"`
		Title             string `json:"title"`
		Status            string `json:"status"`
		GithubIssueNumber *int   `json:"githubIssueNumber"`
	}
	var mirrored []ghMirrorItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=github"), 200, &mirrored)
	numByGH := map[int]int{}
	for _, it := range mirrored {
		if it.GithubIssueNumber != nil {
			numByGH[*it.GithubIssueNumber] = it.Number
		}
	}

	assertSingleReadyToInProgress := func(ghNum int32) {
		t.Helper()
		trNum := numByGH[int(ghNum)]
		var got ghMirrorItemJSON
		decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", trNum)), 200, &got)
		if got.Status != "in_progress" {
			t.Fatalf("issue #%d status = %q, want in_progress", ghNum, got.Status)
		}
		var tl []trackerEntryJSON
		decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", trNum)), 200, &tl)
		var moves []string
		for _, ev := range tl {
			for _, ch := range ev.Changes {
				if ch.Field == "status" {
					moves = append(moves, ch.From+"->"+ch.To)
				}
			}
		}
		if len(moves) != 1 || moves[0] != "ready->in_progress" {
			t.Fatalf("issue #%d status moves = %v, want [ready->in_progress]", ghNum, moves)
		}
	}

	// 1a. In-order webhooks arriving during MoveColumn (unlabeled then labeled).
	fakeGH.onReplace = func(issueNumber int32, _, _ string) {
		if issueNumber == 701 {
			t1 := t0.Add(time.Minute)
			sendIssueHook("unlabeled", 701, "Move during in-order webhooks", []string{"platform"}, t1)
			sendIssueHook("labeled", 701, "Move during in-order webhooks", []string{"platform", "status: in progress"}, t1)
		}
		if issueNumber == 702 {
			t1 := t0.Add(time.Minute)
			sendIssueHook("labeled", 702, "Move during reverse webhooks", []string{"platform", "status: in progress"}, t1)
			sendIssueHook("unlabeled", 702, "Move during reverse webhooks", []string{"platform"}, t1)
		}
	}
	var moved trackerItemJSON
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", numByGH[701]), obj("status", "in_progress")), 200, &moved)
	assertSingleReadyToInProgress(701)

	// 1b. Reverse-order webhooks arriving during MoveColumn (labeled then unlabeled).
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", numByGH[702]), obj("status", "in_progress")), 200, &moved)
	assertSingleReadyToInProgress(702)

	// 1c. In-order webhooks arriving after MoveColumn commits.
	fakeGH.onReplace = nil
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", numByGH[703]), obj("status", "in_progress")), 200, &moved)
	afterMove := time.Now().UTC().Add(10 * time.Second)
	sendIssueHook("unlabeled", 703, "Move with post-commit in-order webhooks", []string{"platform"}, afterMove)
	sendIssueHook("labeled", 703, "Move with post-commit in-order webhooks", []string{"platform", "status: in progress"}, afterMove.Add(time.Second))
	assertSingleReadyToInProgress(703)

	// 1d. Reverse-order webhooks arriving after MoveColumn commits.
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", numByGH[704]), obj("status", "in_progress")), 200, &moved)
	afterMove2 := time.Now().UTC().Add(10 * time.Second)
	sendIssueHook("labeled", 704, "Move with post-commit reverse webhooks", []string{"platform", "status: in progress"}, afterMove2)
	sendIssueHook("unlabeled", 704, "Move with post-commit reverse webhooks", []string{"platform"}, afterMove2)
	assertSingleReadyToInProgress(704)

	// 2. Brand-new issue webhook with no status: label inserts in backlog.
	tNew := time.Now().UTC().Add(20 * time.Second)
	sendIssueHook("opened", 705, "New issue without status label", []string{"platform"}, tNew)
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=github"), 200, &mirrored)
	var tr705 int
	for _, it := range mirrored {
		if it.GithubIssueNumber != nil && *it.GithubIssueNumber == 705 {
			tr705 = it.Number
			if it.Status != "backlog" {
				t.Fatalf("new unlabeled issue #705 status = %q, want backlog", it.Status)
			}
		}
	}
	if tr705 == 0 {
		t.Fatal("issue #705 was not inserted")
	}

	// 3. Existing GitHub item webhook with no status: label keeps its current column and writes no status-change event.
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", tr705), obj("status", "ready")), 200, &moved)
	tEdit := time.Now().UTC().Add(30 * time.Second)
	sendIssueHook("edited", 705, "Edited title without status label", []string{"platform"}, tEdit)
	var got705 ghMirrorItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", tr705)), 200, &got705)
	if got705.Status != "ready" || got705.Title != "Edited title without status label" {
		t.Fatalf("after unlabeled webhook #705 = (status=%q, title=%q), want (ready, Edited title without status label)", got705.Status, got705.Title)
	}
	var tl705 []trackerEntryJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", tr705)), 200, &tl705)
	var statusMoves705 int
	for _, ev := range tl705 {
		for _, ch := range ev.Changes {
			if ch.Field == "status" {
				statusMoves705++
			}
		}
	}
	if statusMoves705 != 1 {
		t.Fatalf("#705 status move count = %d, want 1 (unlabeled webhook must not add status event)", statusMoves705)
	}

	// 4. Stale webhook (updated_at older than cur.UpdatedAt) leaves column, title, updated_at, and timeline unchanged.
	var beforeUpdatedAt time.Time
	if err := e.superPool.QueryRow(ctx, `SELECT updated_at FROM tracker_items WHERE number = $1`, tr705).Scan(&beforeUpdatedAt); err != nil {
		t.Fatal(err)
	}
	sendIssueHook("labeled", 705, "Stale older title", []string{"status: backlog"}, tEdit.Add(-5*time.Second))
	var afterStale ghMirrorItemJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", tr705)), 200, &afterStale)
	if afterStale.Status != "ready" || afterStale.Title != "Edited title without status label" {
		t.Fatalf("after stale webhook #705 = (status=%q, title=%q), want unchanged (ready, Edited title without status label)", afterStale.Status, afterStale.Title)
	}
	var afterUpdatedAt time.Time
	if err := e.superPool.QueryRow(ctx, `SELECT updated_at FROM tracker_items WHERE number = $1`, tr705).Scan(&afterUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if !afterUpdatedAt.Equal(beforeUpdatedAt) {
		t.Fatalf("updated_at changed after stale webhook: got %v, want %v", afterUpdatedAt, beforeUpdatedAt)
	}
	var tlAfterStale []trackerEntryJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", tr705)), 200, &tlAfterStale)
	if len(tlAfterStale) != len(tl705) {
		t.Fatalf("timeline length changed after stale webhook: got %d, want %d", len(tlAfterStale), len(tl705))
	}
}

func TestTrackerGitHubBodyAndSourceItemsE2E(t *testing.T) {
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

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	type sourceItemJSON struct {
		Number       int    `json:"number"`
		Kind         string `json:"kind"`
		Title        string `json:"title"`
		Status       string `json:"status"`
		Source       string `json:"source"`
		ReporterName string `json:"reporterName"`
	}
	type detailJSON struct {
		Number            int              `json:"number"`
		Source            string           `json:"source"`
		GithubIssueNumber *int             `json:"githubIssueNumber"`
		GithubBody        string           `json:"githubBody"`
		SourceItems       []sourceItemJSON `json:"sourceItems"`
		GithubIssues      []struct {
			GithubIssueNumber int  `json:"githubIssueNumber"`
			TrackerNumber     *int `json:"trackerNumber"`
		} `json:"githubIssues"`
	}

	// Local item starts with empty githubBody and empty sourceItems.
	var idea1, idea2 detailJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Local request one", "whatItDoes", "Needs read-only body.",
	)), 201, &idea1)
	if idea1.GithubBody != "" || len(idea1.SourceItems) != 0 {
		t.Fatalf("local item defaults = %+v", idea1)
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "bug", "title", "Local request two", "whatHappened", "Missing context card.",
	)), 201, &idea2)

	const webhookSecret = "gh-body-secret"
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	mdBody := "## What it does\r\n\r\nShows **100% safe** markdown_preview.\r\n\r\n- [x] Synced body"
	oversized := strings.Repeat("Z", tracker.MaxGitHubBody+40)
	fakeGH := &fakeGitHubClient{
		repo:         "arelplane/harbormaster",
		nextIssueNum: 900,
		issues: []tracker.GitHubIssue{
			{
				Number: 801, Title: "Mirrored with markdown", Body: &mdBody, State: "open",
				User: tracker.GitHubUser{Login: "petergene"}, Labels: []tracker.GitHubLabel{{Name: "status: ready to build"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/801", CreatedAt: now, UpdatedAt: now,
			},
			{
				Number: 802, Title: "Mirrored empty body", Body: nil, State: "open",
				User: tracker.GitHubUser{Login: "arel"}, Labels: []tracker.GitHubLabel{{Name: "status: backlog"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/802", CreatedAt: now, UpdatedAt: now,
			},
			{
				Number: 803, Title: "Mirrored long body", Body: &oversized, State: "open",
				User: tracker.GitHubUser{Login: "arel"}, Labels: []tracker.GitHubLabel{{Name: "status: backlog"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/803", CreatedAt: now, UpdatedAt: now,
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	e.srv.SetGitHubWebhookSecret(webhookSecret)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	// Lookup tracker numbers for mirrored #801, #802, #803.
	var synced []struct {
		Number            int  `json:"number"`
		GithubIssueNumber *int `json:"githubIssueNumber"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?source=github"), 200, &synced)
	byGH := map[int]int{}
	for _, it := range synced {
		if it.GithubIssueNumber != nil {
			byGH[*it.GithubIssueNumber] = it.Number
		}
	}

	var got801, got802, got803 detailJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", byGH[801])), 200, &got801)
	if got801.GithubBody != "## What it does\n\nShows **100% safe** markdown_preview.\n\n- [x] Synced body" {
		t.Fatalf("got801.GithubBody = %q", got801.GithubBody)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", byGH[802])), 200, &got802)
	if got802.GithubBody != "" {
		t.Fatalf("got802.GithubBody = %q, want empty", got802.GithubBody)
	}
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", byGH[803])), 200, &got803)
	if len([]rune(got803.GithubBody)) != tracker.MaxGitHubBody || !strings.HasSuffix(got803.GithubBody, "(The text is longer on GitHub.)") {
		t.Fatalf("got803.GithubBody runes = %d", len([]rune(got803.GithubBody)))
	}

	// Search matches text in github_body (including literal % and _).
	for _, query := range []string{"?q=100%25+safe", "?q=markdown_preview"} {
		var found []struct {
			Number int `json:"number"`
		}
		decodeStatus(t, ops.get("/api/v1/admin/tracker/items"+query), 200, &found)
		if len(found) != 1 || found[0].Number != byGH[801] {
			t.Fatalf("search %s = %+v, want only #%d", query, found, byGH[801])
		}
	}
	var noMatch []struct {
		Number int `json:"number"`
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=markdownXpreview"), 200, &noMatch)
	if len(noMatch) != 0 {
		t.Fatalf("escaped underscore matched unexpectedly: %+v", noMatch)
	}

	// issues webhook updates github_body and clears it when body becomes null.
	sendHook := func(issueNum int32, body *string, at time.Time) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"action":     "edited",
			"repository": map[string]any{"full_name": "arelplane/harbormaster"},
			"issue": map[string]any{
				"number":     issueNum,
				"title":      "Mirrored with markdown",
				"body":       body,
				"state":      "open",
				"user":       map[string]any{"login": "petergene"},
				"labels":     []map[string]string{{"name": "status: ready to build"}},
				"html_url":   fmt.Sprintf("https://github.com/arelplane/harbormaster/issues/%d", issueNum),
				"created_at": now.Format(time.RFC3339),
				"updated_at": at.UTC().Format(time.RFC3339),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		req.Header.Set("X-Hub-Signature-256", signGitHubPayload(webhookSecret, payload))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("webhook status=%d, want 200", resp.StatusCode)
		}
	}
	updatedBody := "Updated via webhook keyword needle."
	sendHook(801, &updatedBody, now.Add(time.Minute))
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", byGH[801])), 200, &got801)
	if got801.GithubBody != updatedBody {
		t.Fatalf("after webhook update = %q, want %q", got801.GithubBody, updatedBody)
	}
	var hookFound []struct{ Number int }
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=needle"), 200, &hookFound)
	if len(hookFound) != 1 || hookFound[0].Number != byGH[801] {
		t.Fatalf("search for webhook body = %+v", hookFound)
	}
	sendHook(801, nil, now.Add(2*time.Minute))
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", byGH[801])), 200, &got801)
	if got801.GithubBody != "" {
		t.Fatalf("after null webhook body = %q, want empty", got801.GithubBody)
	}

	// CreateGitHubIssue saves github_body on the new mirror row and populates sourceItems.
	var createdOut detailJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea1.Number), obj()), 201, &createdOut)
	mirror900 := *createdOut.GithubIssues[0].TrackerNumber
	var got900 detailJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", mirror900)), 200, &got900)
	if !strings.Contains(got900.GithubBody, "Needs read-only body.") {
		t.Fatalf("created mirror githubBody = %q", got900.GithubBody)
	}
	if len(got900.SourceItems) != 1 || got900.SourceItems[0].Number != idea1.Number || got900.SourceItems[0].ReporterName != "ops@harbor.app" {
		t.Fatalf("created mirror sourceItems = %+v", got900.SourceItems)
	}

	// Link an unmirrored GitHub issue (#804) from two local items -> stores githubBody and lists both sourceItems ordered by number.
	unmirroredBody := "Looked up body from GitHub."
	fakeGH.issues = append(fakeGH.issues, tracker.GitHubIssue{
		Number: 804, Title: "Unmirrored issue 804", Body: &unmirroredBody, State: "open",
		User: tracker.GitHubUser{Login: "petergene"}, HTMLURL: "https://github.com/arelplane/harbormaster/issues/804",
		CreatedAt: now, UpdatedAt: now,
	})
	var linkOut detailJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea2.Number), obj("githubIssueNumber", 804)), 200, &linkOut)
	mirror804 := *linkOut.GithubIssues[0].TrackerNumber
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea1.Number), obj("githubIssueNumber", 804)), 200, &linkOut)

	var got804 detailJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d", mirror804)), 200, &got804)
	if got804.GithubBody != unmirroredBody {
		t.Fatalf("linked unmirrored githubBody = %q, want %q", got804.GithubBody, unmirroredBody)
	}
	if len(got804.SourceItems) != 2 || got804.SourceItems[0].Number != idea1.Number || got804.SourceItems[1].Number != idea2.Number {
		t.Fatalf("linked mirror sourceItems = %+v, want [%d, %d]", got804.SourceItems, idea1.Number, idea2.Number)
	}

	// Unlinking removes the entry from sourceItems; Agent API sees both githubBody and sourceItems.
	decodeStatus(t, ops.del(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/804", idea1.Number)), 200, &linkOut)
	var keyResp struct {
		Token string `json:"token"`
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/api-keys", obj("name", "Agent")), 201, &keyResp)
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/api/v1/tracker/items/%d", e.addr, mirror804), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+keyResp.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var agentOut struct {
		Item detailJSON `json:"item"`
	}
	decodeStatus(t, resp, 200, &agentOut)
	if agentOut.Item.GithubBody != unmirroredBody || len(agentOut.Item.SourceItems) != 1 || agentOut.Item.SourceItems[0].Number != idea2.Number {
		t.Fatalf("agent item = %+v", agentOut.Item)
	}
}

func TestTrackerCreateGitHubIssueClosesLocalDuplicateE2E(t *testing.T) {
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

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	const webhookSecret = "gh-duplicate-webhook-secret"
	now := time.Now().UTC()
	fakeGH := &fakeGitHubClient{
		repo:         "arelplane/harbormaster",
		nextIssueNum: 530,
		issues: []tracker.GitHubIssue{
			{
				Number: 650, Title: "Existing issue 650", State: "open",
				User: tracker.GitHubUser{Login: "arel"},
				Labels: []tracker.GitHubLabel{{Name: "status: backlog"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/650", CreatedAt: now, UpdatedAt: now,
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	e.srv.SetGitHubWebhookSecret(webhookSecret)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	type itemDetailJSON struct {
		trackerItemJSON
		Attachments []trackerFileJSON
		GithubIssues []struct {
			GithubIssueNumber int     `json:"githubIssueNumber"`
			Url               string  `json:"url"`
			InMirror          bool    `json:"inMirror"`
			TrackerNumber     *int    `json:"trackerNumber"`
			Status            *string `json:"status"`
		} `json:"githubIssues"`
	}

	// File a local item, move it to refinement, and add a comment and a file.
	var idea itemDetailJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Remember tracker filters",
		"whatItDoes", "Saves the filters in the tracker.",
		"priority", "P2", "areas", []string{"platform"},
	)), 201, &idea)
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", idea.Number), obj("status", "refinement")), 200, &idea)
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/comments", idea.Number), obj("body", "Important for super users.")), 201, &[]trackerEntryJSON{})
	decodeStatus(t, uploadTo(ops, fmt.Sprintf("/api/v1/admin/tracker/items/%d/attachments", idea.Number), "text/plain", "notes.txt", []byte("Details\n"), nil), 201, &idea)
	if len(idea.Attachments) != 1 {
		t.Fatalf("attachments before create = %+v, want 1", idea.Attachments)
	}

	// Create a GitHub issue from the local item.
	var afterCreate itemDetailJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()), 201, &afterCreate)
	wantLabels := []string{"status: refinement", "enhancement", "P2", "platform"}
	if len(fakeGH.createdLabels) != 1 || !slices.Equal(fakeGH.createdLabels[0], wantLabels) {
		t.Fatalf("created labels = %v, want %v", fakeGH.createdLabels, wantLabels)
	}
	if len(afterCreate.GithubIssues) != 1 || afterCreate.GithubIssues[0].GithubIssueNumber != 530 ||
		!afterCreate.GithubIssues[0].InMirror || afterCreate.GithubIssues[0].TrackerNumber == nil {
		t.Fatalf("githubIssues after create = %+v", afterCreate.GithubIssues)
	}
	mirrorNum := *afterCreate.GithubIssues[0].TrackerNumber
	if afterCreate.Status != "duplicate" || afterCreate.DuplicateOf == nil || *afterCreate.DuplicateOf != mirrorNum || afterCreate.ClosedAt == nil {
		t.Fatalf("local item after create = (status=%q, duplicateOf=%v, closedAt=%v), want (duplicate, %d, non-nil)",
			afterCreate.Status, afterCreate.DuplicateOf, afterCreate.ClosedAt, mirrorNum)
	}
	if len(afterCreate.Attachments) != 1 || afterCreate.Attachments[0].Filename != "notes.txt" {
		t.Fatalf("attachments after create = %+v, want notes.txt preserved", afterCreate.Attachments)
	}

	// The open list shows only the GitHub mirror item; the closed list shows the local item.
	var openItems, closedItems []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?status=open"), 200, &openItems)
	sawMirror, sawLocalInOpen := false, false
	for _, it := range openItems {
		if it.Number == idea.Number {
			sawLocalInOpen = true
		}
		if it.Number == mirrorNum {
			sawMirror = true
			if it.Status != "refinement" || it.Source != "github" {
				t.Fatalf("mirror item in open list = (status=%q, source=%q), want (refinement, github)", it.Status, it.Source)
			}
		}
	}
	if sawLocalInOpen || !sawMirror {
		t.Fatalf("open list sawLocal=%v sawMirror=%v, want false true", sawLocalInOpen, sawMirror)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?status=closed"), 200, &closedItems)
	sawLocalInClosed := false
	for _, it := range closedItems {
		if it.Number == idea.Number && it.Status == "duplicate" {
			sawLocalInClosed = true
		}
	}
	if !sawLocalInClosed {
		t.Fatalf("closed list missing duplicate item #%d: %+v", idea.Number, closedItems)
	}

	// The timeline keeps the comment and records github_issue_created before the duplicate status change.
	var tl []trackerEntryJSON
	decodeStatus(t, ops.get(fmt.Sprintf("/api/v1/admin/tracker/items/%d/timeline", idea.Number)), 200, &tl)
	var kinds []string
	hasComment, hasDupChange := false, false
	for _, ev := range tl {
		kinds = append(kinds, ev.Type)
		if ev.Type == "comment" && ev.Body != nil && *ev.Body == "Important for super users." {
			hasComment = true
		}
		if ev.Type == "changed" && len(ev.Changes) == 2 &&
			ev.Changes[0].Field == "status" && ev.Changes[0].From == "refinement" && ev.Changes[0].To == "duplicate" &&
			ev.Changes[1].Field == "duplicateOf" && ev.Changes[1].From == "" && ev.Changes[1].To == strconv.Itoa(mirrorNum) {
			hasDupChange = true
		}
	}
	wantTL := "created,changed,comment,file_added,github_issue_created,changed"
	if strings.Join(kinds, ",") != wantTL || !hasComment || !hasDupChange {
		t.Fatalf("timeline kinds=%q (want %q) hasComment=%v hasDupChange=%v tl=%+v",
			strings.Join(kinds, ","), wantTL, hasComment, hasDupChange, tl)
	}

	// The platform audit log records both the GitHub issue creation and the duplicate update.
	var createAudits int
	if err := e.superPool.QueryRow(ctx, `
		SELECT count(*) FROM platform_audit_log
		WHERE action = 'tracker.item.github_issue.create' AND (detail->>'number')::int = $1`, idea.Number).Scan(&createAudits); err != nil {
		t.Fatal(err)
	}
	if createAudits != 1 {
		t.Fatalf("create audit count = %d, want 1", createAudits)
	}
	var mirrorID, dupTo, statusTo string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM tracker_items WHERE number = $1`, mirrorNum).Scan(&mirrorID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `
		SELECT detail->'changes'->'status'->>'to', detail->'changes'->'duplicateOf'->>'to'
		FROM platform_audit_log
		WHERE action = 'tracker.item.update' AND (detail->>'number')::int = $1
		ORDER BY created_at DESC, id DESC LIMIT 1`, idea.Number).Scan(&statusTo, &dupTo); err != nil {
		t.Fatal(err)
	}
	if statusTo != "duplicate" || dupTo != mirrorID {
		t.Fatalf("update audit = (statusTo=%q, dupTo=%q), want (duplicate, %q)", statusTo, dupTo, mirrorID)
	}

	// Linking another GitHub issue still works on the closed local item.
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", idea.Number), obj("githubIssueNumber", 650)), 200, &afterCreate)
	if len(afterCreate.GithubIssues) != 2 {
		t.Fatalf("githubIssues after link #650 = %+v, want 2", afterCreate.GithubIssues)
	}

	// Creating a second GitHub issue from the closed item falls back to status: backlog and keeps duplicateOf unchanged.
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea.Number), obj()), 201, &afterCreate)
	wantSecondLabels := []string{"status: backlog", "enhancement", "P2", "platform"}
	if len(fakeGH.createdLabels) != 2 || !slices.Equal(fakeGH.createdLabels[1], wantSecondLabels) {
		t.Fatalf("second created labels = %v, want %v", fakeGH.createdLabels, wantSecondLabels)
	}
	if afterCreate.Status != "duplicate" || afterCreate.DuplicateOf == nil || *afterCreate.DuplicateOf != mirrorNum {
		t.Fatalf("duplicateOf changed on second create: status=%q duplicateOf=%v, want duplicate #%d",
			afterCreate.Status, afterCreate.DuplicateOf, mirrorNum)
	}
	if len(afterCreate.GithubIssues) != 3 {
		t.Fatalf("githubIssues after second create = %+v, want 3", afterCreate.GithubIssues)
	}

	// Webhook-first path: an opened webhook commits the mirror row before CreateGitHubIssue saves.
	var idea2 itemDetailJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "bug", "title", "Webhook commits mirror first", "whatHappened", "Two open items appeared.",
	)), 201, &idea2)
	var hookErr error
	var hookCode int
	fakeGH.onCreate = func(created tracker.GitHubIssue) {
		body, err := json.Marshal(map[string]any{
			"action":     "opened",
			"repository": map[string]any{"full_name": "arelplane/harbormaster"},
			"issue": map[string]any{
				"number":     created.Number,
				"title":      created.Title,
				"state":      "open",
				"user":       map[string]any{"login": "pierkeeper-app"},
				"labels":     []map[string]any{{"name": "bug"}, {"name": "status: backlog"}},
				"html_url":   created.HTMLURL,
				"created_at": created.CreatedAt.Format(time.RFC3339),
				"updated_at": created.UpdatedAt.Format(time.RFC3339),
			},
		})
		if err != nil {
			hookErr = err
			return
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(body))
		if err != nil {
			hookErr = err
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		req.Header.Set("X-Hub-Signature-256", signGitHubPayload(webhookSecret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			hookErr = err
			return
		}
		resp.Body.Close()
		hookCode = resp.StatusCode
	}
	var afterWebhookCreate itemDetailJSON
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", idea2.Number), obj()), 201, &afterWebhookCreate)
	if hookErr != nil || hookCode != 200 {
		t.Fatalf("webhook onCreate: code=%d err=%v, want 200 nil", hookCode, hookErr)
	}
	if len(afterWebhookCreate.GithubIssues) != 1 || afterWebhookCreate.GithubIssues[0].TrackerNumber == nil {
		t.Fatalf("webhook-first githubIssues = %+v", afterWebhookCreate.GithubIssues)
	}
	mirror2 := *afterWebhookCreate.GithubIssues[0].TrackerNumber
	if afterWebhookCreate.Status != "duplicate" || afterWebhookCreate.DuplicateOf == nil || *afterWebhookCreate.DuplicateOf != mirror2 {
		t.Fatalf("idea2 after webhook-first create = (status=%q, duplicateOf=%v), want (duplicate, %d)",
			afterWebhookCreate.Status, afterWebhookCreate.DuplicateOf, mirror2)
	}
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?status=open"), 200, &openItems)
	sawMirror2, sawIdea2Open := false, false
	for _, it := range openItems {
		if it.Number == idea2.Number {
			sawIdea2Open = true
		}
		if it.Number == mirror2 {
			sawMirror2 = true
		}
	}
	if sawIdea2Open || !sawMirror2 {
		t.Fatalf("open list after webhook-first create: sawIdea2Open=%v sawMirror2=%v, want false true", sawIdea2Open, sawMirror2)
	}
}

func TestTrackerTransitionsE2E(t *testing.T) {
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
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super login: %d", r.StatusCode)
	}

	type transitionRow struct {
		status    string
		priority  string
		originKey string
		at        time.Time
	}
	readTransitions := func(trackerNum int) []transitionRow {
		t.Helper()
		var itemID uuid.UUID
		if err := e.superPool.QueryRow(ctx, `SELECT id FROM tracker_items WHERE number = $1`, trackerNum).Scan(&itemID); err != nil {
			t.Fatalf("lookup item %d: %v", trackerNum, err)
		}
		rows, err := e.store.Queries().ListTrackerItemTransitions(ctx, itemID)
		if err != nil {
			t.Fatalf("ListTrackerItemTransitions(%d): %v", trackerNum, err)
		}
		out := make([]transitionRow, 0, len(rows))
		for _, r := range rows {
			var prio, key string
			if r.Priority != nil {
				prio = *r.Priority
			}
			if r.OriginKey != nil {
				key = *r.OriginKey
			}
			out = append(out, transitionRow{status: r.Status, priority: prio, originKey: key, at: r.At.Time.UTC()})
		}
		return out
	}

	// 1. Live mutations on console items: Create, Update (no-op vs priority/status change), MoveColumn, CreateGitHubIssue.
	var local trackerItemJSON
	decodeStatus(t, ops.post("/api/v1/admin/tracker/items", obj(
		"kind", "feature", "title", "Live transitions", "whatItDoes", "Track live moves.", "priority", "P1",
	)), 201, &local)
	// Title-only edit must not record a transition.
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d", local.Number), obj(
		"kind", "feature", "title", "Live transitions renamed", "whatItDoes", "Track live moves.",
		"status", "backlog", "priority", "P1", "areas", []string{}, "verified", false, "partlyBuilt", false,
	)), 200, &local)
	// Change priority + status.
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d", local.Number), obj(
		"kind", "feature", "title", "Live transitions renamed", "whatItDoes", "Track live moves.",
		"status", "ready", "priority", "P2", "areas", []string{}, "verified", false, "partlyBuilt", false,
	)), 200, &local)
	// MoveColumn and clear priority.
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", local.Number), obj("status", "staging_review")), 200, &local)
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d", local.Number), obj(
		"kind", "feature", "title", "Live transitions renamed", "whatItDoes", "Track live moves.",
		"status", "staging_review", "areas", []string{}, "verified", false, "partlyBuilt", false,
	)), 200, &local)

	gotLocal := readTransitions(local.Number)
	wantLocal := [][2]string{{"backlog", "P1"}, {"ready", "P2"}, {"staging_review", "P2"}, {"staging_review", ""}}
	if len(gotLocal) != len(wantLocal) {
		t.Fatalf("local transitions = %+v, want %v", gotLocal, wantLocal)
	}
	for i, w := range wantLocal {
		if gotLocal[i].status != w[0] || gotLocal[i].priority != w[1] {
			t.Fatalf("local transition %d = %+v, want %v", i, gotLocal[i], w)
		}
	}

	// 2. Feedback item records initial transition, and pre-0133 baseline backfills on first mutation.
	if r := ops.post("/api/v1/feedback", obj(
		"kind", "idea", "message", "Feedback transition check", "pageUrl", "https://pierkeeper.com/console/tracker",
	)); r.StatusCode != 204 {
		t.Fatalf("feedback: %d, want 204", r.StatusCode)
	}
	var fbList []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=Feedback+transition+check"), 200, &fbList)
	if len(fbList) != 1 {
		t.Fatalf("feedback search = %+v", fbList)
	}
	if gotFB := readTransitions(fbList[0].Number); len(gotFB) != 1 || gotFB[0].status != "backlog" || gotFB[0].priority != "" {
		t.Fatalf("feedback transitions = %+v", gotFB)
	}

	var preNum int
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO tracker_items (kind, title, status, priority, reporter_name, created_at)
		VALUES ('bug', 'Pre-migration item', 'refinement', 'P2', 'ops@harbor.app', '2026-12-01T00:00:00Z')
		RETURNING number`).Scan(&preNum); err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", preNum), obj("status", "ready")), 200, &local)
	gotPre := readTransitions(preNum)
	if len(gotPre) != 2 || gotPre[0].status != "refinement" || gotPre[0].priority != "P2" ||
		!gotPre[0].at.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) ||
		gotPre[1].status != "ready" || gotPre[1].priority != "P2" {
		t.Fatalf("pre-migration baseline+move transitions = %+v", gotPre)
	}

	// 3. Import records initial transition and updates on status/priority change, skipping unchanged re-import.
	importFile := func(status, priority string) {
		t.Helper()
		itemObj := obj(
			"key", "other:1#55", "number", 55, "kind", "feature", "title", "Imported feature",
			"whatItDoes", "Import transition check.", "status", status, "areas", []string{"platform"},
			"verified", false, "partlyBuilt", false, "reporterName", "arel",
			"createdAt", "2026-12-02T00:00:00Z", "links", []any{}, "comments", []any{},
		)
		if priority != "" {
			itemObj["priority"] = priority
		}
		decodeStatus(t, ops.post("/api/v1/admin/tracker/import", obj(
			"format", "pierkeeper-tracker", "version", 1,
			"instance", obj("id", "other:1", "name", "Other"),
			"exportedAt", "2026-12-03T00:00:00Z",
			"items", []any{itemObj},
		)), 200, &map[string]any{})
	}
	importFile("backlog", "P3")
	importFile("in_progress", "P1")
	importFile("in_progress", "P1")
	var impList []trackerItemJSON
	decodeStatus(t, ops.get("/api/v1/admin/tracker/items?q=Imported+feature"), 200, &impList)
	if len(impList) != 1 {
		t.Fatalf("imported search = %+v", impList)
	}
	gotImp := readTransitions(impList[0].Number)
	if len(gotImp) != 2 || gotImp[0].status != "backlog" || gotImp[0].priority != "P3" ||
		gotImp[1].status != "in_progress" || gotImp[1].priority != "P1" {
		t.Fatalf("imported transitions = %+v", gotImp)
	}

	// 4. GitHub historical backfill, priority removal at staging_review, closed/reopened, and repeat sync idempotency.
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t0.Add(2 * time.Hour)
	t3 := t0.Add(3 * time.Hour)
	t4 := t0.Add(4 * time.Hour)
	t5 := t0.Add(5 * time.Hour)

	fakeGH := &fakeGitHubClient{
		repo:         "arelplane/harbormaster",
		nextIssueNum: 950,
		issues: []tracker.GitHubIssue{
			{
				Number: 910, Title: "History issue", State: "closed", StateReason: strPtr("completed"),
				User: tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "status: ready to promote"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/910",
				CreatedAt: t0, UpdatedAt: t5, ClosedAt: &t5,
			},
			{
				Number: 911, Title: "Not planned then reopened then duplicate", State: "closed", StateReason: strPtr("duplicate"),
				User: tracker.GitHubUser{Login: "arel"},
				Labels: []tracker.GitHubLabel{{Name: "P2"}, {Name: "status: ready to build"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/911",
				CreatedAt: t0, UpdatedAt: t4, ClosedAt: &t4,
			},
			{
				Number: 912, Title: "Unmirrored linked issue", State: "open",
				User: tracker.GitHubUser{Login: "petergene"},
				Labels: []tracker.GitHubLabel{{Name: "P1"}, {Name: "status: in progress"}},
				HTMLURL: "https://github.com/arelplane/harbormaster/issues/912",
				CreatedAt: t0, UpdatedAt: t2,
			},
		},
		events: map[int32][]tracker.GitHubIssueEvent{
			910: {
				{ID: 1, Event: "labeled", CreatedAt: t1, Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 2, Event: "labeled", CreatedAt: t1, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 3, Event: "unlabeled", CreatedAt: t2, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 4, Event: "labeled", CreatedAt: t2, Label: &tracker.GitHubLabel{Name: "status: in progress"}},
				{ID: 5, Event: "labeled", CreatedAt: t3, Label: &tracker.GitHubLabel{Name: "status: staging review"}},
				{ID: 6, Event: "unlabeled", CreatedAt: t3, Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 7, Event: "unlabeled", CreatedAt: t3, Label: &tracker.GitHubLabel{Name: "status: in progress"}},
				{ID: 8, Event: "unlabeled", CreatedAt: t4, Label: &tracker.GitHubLabel{Name: "status: staging review"}},
				{ID: 9, Event: "labeled", CreatedAt: t4, Label: &tracker.GitHubLabel{Name: "status: ready to promote"}},
				{ID: 10, Event: "closed", CreatedAt: t5, StateReason: strPtr("completed")},
			},
			911: {
				{ID: 11, Event: "labeled", CreatedAt: t0, Label: &tracker.GitHubLabel{Name: "P2"}},
				{ID: 12, Event: "closed", CreatedAt: t1, StateReason: strPtr("not_planned")},
				{ID: 13, Event: "reopened", CreatedAt: t2},
				{ID: 14, Event: "labeled", CreatedAt: t3, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 15, Event: "closed", CreatedAt: t4, StateReason: strPtr("duplicate")},
			},
			912: {
				{ID: 21, Event: "labeled", CreatedAt: t0, Label: &tracker.GitHubLabel{Name: "P1"}},
				{ID: 22, Event: "labeled", CreatedAt: t1, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 23, Event: "unlabeled", CreatedAt: t2, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
				{ID: 24, Event: "labeled", CreatedAt: t2, Label: &tracker.GitHubLabel{Name: "status: in progress"}},
			},
		},
	}
	e.tracker.SetGitHub(fakeGH)
	const webhookSecret = "gh-transitions-secret"
	e.srv.SetGitHubWebhookSecret(webhookSecret)

	// LinkGitHubIssue fails 502 if ListIssueEvents fails, and otherwise backfills #912.
	fakeGH.listEventsErr = errors.New("events down")
	if r := ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", fbList[0].Number), obj("githubIssueNumber", 912)); r.StatusCode != 502 {
		t.Fatalf("link on listEventsErr: %d, want 502", r.StatusCode)
	}
	if r := ops.post("/api/v1/admin/tracker/github/sync", obj()); r.StatusCode != 502 {
		t.Fatalf("sync on listEventsErr: %d, want 502", r.StatusCode)
	}
	fakeGH.listEventsErr = nil

	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues", fbList[0].Number), obj("githubIssueNumber", 912)), 200, &map[string]any{})
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})
	// Repeat sync must be idempotent and add zero duplicate transition rows.
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})

	lookupGH := func(ghNum int32) int {
		t.Helper()
		var n int
		if err := e.superPool.QueryRow(ctx, `SELECT number FROM tracker_items WHERE github_issue_number = $1`, ghNum).Scan(&n); err != nil {
			t.Fatalf("lookup github #%d: %v", ghNum, err)
		}
		return n
	}

	got910 := readTransitions(lookupGH(910))
	want910 := []struct {
		status, prio, key string
	}{
		{"backlog", "", "github:arelplane/harbormaster#910:created"},
		{"ready", "P1", "github:arelplane/harbormaster#910:event:2"},
		{"in_progress", "P1", "github:arelplane/harbormaster#910:event:4"},
		{"staging_review", "", "github:arelplane/harbormaster#910:event:7"},
		{"ready_to_promote", "", "github:arelplane/harbormaster#910:event:9"},
		{"done", "", "github:arelplane/harbormaster#910:event:10"},
	}
	if len(got910) != len(want910) {
		t.Fatalf("#910 transitions = %+v, want %+v", got910, want910)
	}
	for i, w := range want910 {
		if got910[i].status != w.status || got910[i].priority != w.prio || got910[i].originKey != w.key {
			t.Fatalf("#910 step %d = %+v, want %+v", i, got910[i], w)
		}
	}

	got911 := readTransitions(lookupGH(911))
	want911 := []struct {
		status, prio, key string
	}{
		{"backlog", "P2", "github:arelplane/harbormaster#911:created"},
		{"will_not_do", "P2", "github:arelplane/harbormaster#911:event:12"},
		{"backlog", "P2", "github:arelplane/harbormaster#911:event:13"},
		{"ready", "P2", "github:arelplane/harbormaster#911:event:14"},
		{"duplicate", "P2", "github:arelplane/harbormaster#911:event:15"},
	}
	if len(got911) != len(want911) {
		t.Fatalf("#911 transitions = %+v, want %+v", got911, want911)
	}
	for i, w := range want911 {
		if got911[i].status != w.status || got911[i].priority != w.prio || got911[i].originKey != w.key {
			t.Fatalf("#911 step %d = %+v, want %+v", i, got911[i], w)
		}
	}

	got912 := readTransitions(lookupGH(912))
	if len(got912) != 3 || got912[0].status != "backlog" || got912[1].status != "ready" || got912[2].status != "in_progress" {
		t.Fatalf("#912 linked transitions = %+v", got912)
	}

	// 5. CreateGitHubIssue closes local item as duplicate transition and records initial mirror transition.
	decodeStatus(t, ops.post(fmt.Sprintf("/api/v1/admin/tracker/items/%d/github-issues/create", preNum), obj()), 201, &map[string]any{})
	gotPreAfterCreate := readTransitions(preNum)
	if len(gotPreAfterCreate) != 3 || gotPreAfterCreate[2].status != "duplicate" {
		t.Fatalf("preNum transitions after CreateGitHubIssue = %+v", gotPreAfterCreate)
	}
	got950 := readTransitions(lookupGH(950))
	if len(got950) != 1 || got950[0].status != "ready" || got950[0].priority != "P2" {
		t.Fatalf("#950 created mirror transitions = %+v", got950)
	}

	// 6. Live GitHub webhooks: opened, priority labeled, staging_review label clearing, closed not_planned, reopened, deleted.
	sendHook := func(action string, issueNum int32, state string, reason *string, labels []string, at time.Time, closedAt *time.Time) {
		t.Helper()
		lbls := make([]map[string]string, 0, len(labels))
		for _, l := range labels {
			lbls = append(lbls, map[string]string{"name": l})
		}
		issuePayload := map[string]any{
			"number":     issueNum,
			"title":      "Webhook lifecycle",
			"state":      state,
			"user":       map[string]any{"login": "petergene"},
			"labels":     lbls,
			"html_url":   fmt.Sprintf("https://github.com/arelplane/harbormaster/issues/%d", issueNum),
			"created_at": t0.Format(time.RFC3339),
			"updated_at": at.UTC().Format(time.RFC3339),
		}
		if reason != nil {
			issuePayload["state_reason"] = *reason
		}
		if closedAt != nil {
			issuePayload["closed_at"] = closedAt.UTC().Format(time.RFC3339)
		}
		body, err := json.Marshal(map[string]any{
			"action":     action,
			"repository": map[string]any{"full_name": "arelplane/harbormaster"},
			"issue":      issuePayload,
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/v1/webhooks/github", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		req.Header.Set("X-Hub-Signature-256", signGitHubPayload(webhookSecret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("webhook %s #%d: %d, want 200", action, issueNum, resp.StatusCode)
		}
	}

	sendHook("opened", 960, "open", nil, []string{"status: backlog"}, t0, nil)
	sendHook("labeled", 960, "open", nil, []string{"status: backlog", "P1"}, t1, nil)
	sendHook("labeled", 960, "open", nil, []string{"status: staging review"}, t2, nil)
	sendHook("closed", 960, "closed", strPtr("not_planned"), []string{"status: staging review"}, t3, &t3)
	// A subsequent label edit without state_reason on the already-closed issue keeps will_not_do.
	sendHook("labeled", 960, "closed", nil, []string{"status: staging review", "platform"}, t4, &t3)
	sendHook("reopened", 960, "open", nil, []string{"status: staging review", "platform"}, t5, nil)

	got960 := readTransitions(lookupGH(960))
	want960 := [][2]string{
		{"backlog", ""},
		{"backlog", "P1"},
		{"staging_review", ""},
		{"will_not_do", ""},
		{"staging_review", ""},
	}
	if len(got960) != len(want960) {
		t.Fatalf("#960 webhook transitions = %+v, want %v", got960, want960)
	}
	for i, w := range want960 {
		if got960[i].status != w[0] || got960[i].priority != w[1] {
			t.Fatalf("#960 step %d = %+v, want %v", i, got960[i], w)
		}
	}

	// Deleted webhook records will_not_do on an open issue.
	sendHook("deleted", 960, "open", nil, nil, t5.Add(time.Minute), nil)
	got960Deleted := readTransitions(lookupGH(960))
	if len(got960Deleted) != 6 || got960Deleted[5].status != "will_not_do" {
		t.Fatalf("#960 after deleted = %+v", got960Deleted)
	}

	// 7. Live MoveColumn on a GitHub item converges with subsequent SyncGitHub without duplicating rows.
	now := time.Now().UTC().Truncate(time.Second)
	fakeGH.issues = append(fakeGH.issues, tracker.GitHubIssue{
		Number: 970, Title: "Move then sync", State: "open",
		User: tracker.GitHubUser{Login: "petergene"},
		Labels: []tracker.GitHubLabel{{Name: "P1"}, {Name: "status: ready to build"}},
		HTMLURL: "https://github.com/arelplane/harbormaster/issues/970",
		CreatedAt: t0, UpdatedAt: t0,
	})
	fakeGH.events[970] = []tracker.GitHubIssueEvent{
		{ID: 31, Event: "labeled", CreatedAt: t0, Label: &tracker.GitHubLabel{Name: "P1"}},
		{ID: 32, Event: "labeled", CreatedAt: t0, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
	}
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})
	tr970 := lookupGH(970)
	decodeStatus(t, ops.put(fmt.Sprintf("/api/v1/admin/tracker/items/%d/column", tr970), obj("status", "in_progress")), 200, &map[string]any{})

	fakeGH.events[970] = append(fakeGH.events[970],
		tracker.GitHubIssueEvent{ID: 33, Event: "unlabeled", CreatedAt: now, Label: &tracker.GitHubLabel{Name: "status: ready to build"}},
		tracker.GitHubIssueEvent{ID: 34, Event: "labeled", CreatedAt: now, Label: &tracker.GitHubLabel{Name: "status: in progress"}},
	)
	decodeStatus(t, ops.post("/api/v1/admin/tracker/github/sync", obj()), 200, &map[string]any{})
	got970 := readTransitions(tr970)
	if len(got970) != 2 || got970[0].status != "ready" || got970[1].status != "in_progress" ||
		got970[1].originKey != "github:arelplane/harbormaster#970:event:34" {
		t.Fatalf("#970 move+sync transitions = %+v, want 2 adopted rows", got970)
	}
}
