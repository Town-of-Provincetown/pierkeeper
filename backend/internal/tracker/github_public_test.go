package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type publicGitHubServer struct {
	*httptest.Server
	requests, unsafe atomic.Int32
	fail             atomic.Bool
}

func newPublicGitHubServer(t *testing.T) (*GitHubPublicClient, *publicGitHubServer) {
	t.Helper()
	ps := &publicGitHubServer{}
	ps.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			ps.unsafe.Add(1)
		}
		if ps.fail.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		open := map[string]any{"number": 10, "title": "Open issue", "state": "open", "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z"}
		closed := map[string]any{"number": 12, "title": "Closed issue", "state": "closed", "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-03T00:00:00Z", "closed_at": "2026-12-02T00:00:00Z"}
		pull := map[string]any{"number": 21, "title": "Fix #10", "state": "open", "pull_request": map[string]any{"url": "x"}}
		var out any
		switch r.URL.Path {
		case "/repos/town/repo/issues":
			out = []any{open, pull, closed}
		case "/repos/town/repo/pulls":
			out = []any{pull}
		case "/repos/town/repo/issues/12":
			out = closed
		case "/repos/town/repo/issues/21":
			out = pull
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(ps.Close)
	c, err := NewGitHubPublicClient("town/repo")
	if err != nil {
		t.Fatal(err)
	}
	c.SetAPIBase(ps.URL)
	return c, ps
}

func TestGitHubPublicClientReadsWithoutAKeyAndNeverWrites(t *testing.T) {
	ctx := context.Background()
	if _, err := NewGitHubPublicClient("repo"); err == nil {
		t.Fatal("accepted a repository without an owner")
	}
	c, srv := newPublicGitHubServer(t)
	issues, err := c.ListIssues(ctx)
	if err != nil || len(issues) != 2 {
		t.Fatalf("issues = %+v, %v", issues, err)
	}
	if issues[0].Project.Status != "backlog" || issues[1].Project.Status != "done" || !issues[1].Project.At.Equal(*issues[1].ClosedAt) {
		t.Fatalf("statuses = %+v, %+v", issues[0].Project, issues[1].Project)
	}
	if prs, err := c.ListPullRequests(ctx); err != nil || len(prs) != 1 || c.Repo() != "town/repo" {
		t.Fatalf("pull requests = %+v, %v", prs, err)
	}
	if is, found, err := c.GetIssue(ctx, 12); err != nil || !found || is.Project.Status != "done" {
		t.Fatalf("issue 12 = %+v, %v, %v", is, found, err)
	}
	for _, n := range []int32{21, 99} {
		if _, found, err := c.GetIssue(ctx, n); err != nil || found {
			t.Fatalf("issue %d: found %v, %v", n, found, err)
		}
	}
	before := srv.requests.Load()
	if evs, err := c.ListIssueEvents(ctx, 10); err != nil || evs != nil {
		t.Fatalf("events = %v, %v", evs, err)
	}
	_, _, projectErr := c.ProjectItem(ctx, "x")
	_, createErr := c.CreateIssue(ctx, "x", "x", nil)
	for _, err := range []error{projectErr, createErr, c.SetProjectStatus(ctx, 10, "", "done")} {
		if !errors.Is(err, errGitHubReadOnly) {
			t.Fatalf("write or project read = %v", err)
		}
	}
	if srv.requests.Load() != before || srv.unsafe.Load() != 0 {
		t.Fatalf("sent %d more requests, %d with a key or a write", srv.requests.Load()-before, srv.unsafe.Load())
	}
	srv.fail.Store(true)
	if _, err := c.ListIssues(ctx); err == nil {
		t.Fatal("accepted a refused list")
	}
	if _, _, err := c.GetIssue(ctx, 12); err == nil {
		t.Fatal("accepted a refused issue")
	}
}

func refusalText(t *testing.T, err error) string {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("error = %v, want a refusal", err)
	}
	return r.Message
}

func TestPublicGitHubSyncLimitsAndRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, pool := setupRecoveryService(t)
	c, srv := newPublicGitHubServer(t)
	svc.SetGitHub(c)
	actor := Actor{Email: "admin@example.test"}

	srv.fail.Store(true)
	_, err := svc.SyncGitHub(ctx, actor)
	if msg := refusalText(t, err); !strings.Contains(msg, "one hour") || strings.Contains(msg, "project 3") {
		t.Fatalf("limit message = %q", msg)
	}
	srv.fail.Store(false)

	runner := NewGitHubRecoveryRunner(svc)
	if res, err := runner.RunOnce(ctx); err != nil || res.Skipped || res.Result.IssuesAdded != 2 || res.Result.PRsSynced != 1 {
		t.Fatalf("first run = %+v, %v", res, err)
	}
	st, err := svc.GitHubStatus(ctx, false)
	if err != nil || !st.Configured || !st.ReadOnly {
		t.Fatalf("status = %+v, %v", st, err)
	}

	// A restart or a click soon after a sync sends nothing to GitHub.
	before := srv.requests.Load()
	if res, err := runner.RunOnce(ctx); err != nil || !res.Skipped {
		t.Fatalf("second run = %+v, %v", res, err)
	}
	_, err = svc.SyncGitHub(ctx, actor)
	if msg := refusalText(t, err); !strings.Contains(msg, "Try again in 15 min.") {
		t.Fatalf("cooldown message = %q", msg)
	}
	c.sync.Lock()
	_, err = svc.SyncGitHub(ctx, actor)
	c.sync.Unlock()
	if msg := refusalText(t, err); !strings.Contains(msg, "in progress") {
		t.Fatalf("overlap message = %q", msg)
	}
	if srv.requests.Load() != before {
		t.Fatal("a refused sync called GitHub")
	}

	issue := int32(10)
	it, err := svc.store.Queries().GetTrackerItemByGithubIssue(ctx, &issue)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.MoveColumn(ctx, actor, it.Number, "ready")
	if msg := refusalText(t, err); msg != gitHubReadOnlyMessage {
		t.Fatalf("move message = %q", msg)
	}

	// After the cooldown a click syncs again and adds no duplicate.
	if _, err := pool.Exec(ctx, `UPDATE tracker_github_sync_state SET last_synced_at = $1`, time.Now().Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if res, err := svc.SyncGitHub(ctx, actor); err != nil || res.IssuesAdded != 0 || res.IssuesUpdated != 2 {
		t.Fatalf("later sync = %+v, %v", res, err)
	}
	if srv.unsafe.Load() != 0 {
		t.Fatal("the site sent a key or a write")
	}
}
