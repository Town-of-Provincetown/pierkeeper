package tracker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type recoveryFakeGitHub struct {
	mu            sync.Mutex
	repo          string
	issues        []GitHubIssue
	prs           []GitHubPullRequest
	events        map[int32][]GitHubIssueEvent
	listIssuesErr error
	listPRsErr    error
	listEventsErr error
	listCalls     int
	afterList     func() error
}

func (f *recoveryFakeGitHub) Repo() string { return f.repo }

func (f *recoveryFakeGitHub) ListIssues(_ context.Context) ([]GitHubIssue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listIssuesErr != nil {
		return nil, f.listIssuesErr
	}
	return append([]GitHubIssue(nil), f.issues...), nil
}

func (f *recoveryFakeGitHub) ListPullRequests(_ context.Context) ([]GitHubPullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.afterList != nil {
		if err := f.afterList(); err != nil {
			return nil, err
		}
	}
	if f.listPRsErr != nil {
		return nil, f.listPRsErr
	}
	return append([]GitHubPullRequest(nil), f.prs...), nil
}

func (f *recoveryFakeGitHub) ListIssueEvents(_ context.Context, issueNumber int32) ([]GitHubIssueEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listEventsErr != nil {
		return nil, f.listEventsErr
	}
	return append([]GitHubIssueEvent(nil), f.events[issueNumber]...), nil
}

func (f *recoveryFakeGitHub) ProjectItem(context.Context, string) (int32, ProjectStatus, error) {
	return 0, ProjectStatus{}, nil
}
func (f *recoveryFakeGitHub) SetProjectStatus(context.Context, int32, string, string) error {
	return nil
}

func (f *recoveryFakeGitHub) CreateIssue(context.Context, string, string, []string) (GitHubIssue, error) {
	return GitHubIssue{}, errors.New("not implemented")
}

func (f *recoveryFakeGitHub) GetIssue(context.Context, int32) (GitHubIssue, bool, error) {
	return GitHubIssue{}, false, nil
}

func setupRecoveryService(t *testing.T) (*Service, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	t.Cleanup(appPool.Close)
	return NewService(db.NewStore(appPool)), appPool
}

func TestGitHubRecoveryRunnerLockAndErrorPreservation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, appPool := setupRecoveryService(t)

	runner := NewGitHubRecoveryRunner(svc)
	if runner.interval != DefaultGitHubSyncInterval || DefaultGitHubSyncInterval != 15*time.Minute {
		t.Fatalf("default interval = %v, want 15m", runner.interval)
	}

	// 1. Unconfigured GitHub client skips cleanly without error or updating lastSyncedAt.
	res, err := runner.RunOnce(ctx)
	if err != nil || !res.Skipped {
		t.Fatalf("unconfigured RunOnce = (%+v, %v), want skipped nil", res, err)
	}
	st, err := svc.GitHubStatus(ctx, false)
	if err != nil || st.LastSyncedAt != nil {
		t.Fatalf("status when unconfigured = (%+v, %v), want nil LastSyncedAt", st, err)
	}

	now := time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)
	body := "Mirror body before failure."
	fakeGH := &recoveryFakeGitHub{
		repo: "arelplane/harbormaster",
		issues: []GitHubIssue{
			{
				Number:  101,
				Title:   "Initial mirrored issue",
				Body:    &body,
				State:   "open",
				User:    GitHubUser{Login: "petergene"},
				Project: ProjectStatus{Status: "ready"}, Labels: []GitHubLabel{{Name: "bug"}, {Name: "P2"}},
				HTMLURL:   "https://github.com/arelplane/harbormaster/issues/101",
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		prs: []GitHubPullRequest{
			{
				Number:    201,
				Title:     "Fix #101",
				State:     "open",
				User:      GitHubUser{Login: "petergene"},
				HTMLURL:   "https://github.com/arelplane/harbormaster/pull/201",
				Head:      GitHubRef{Ref: "agy/101"},
				Base:      GitHubRef{Ref: "staging"},
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	}
	svc.SetGitHub(fakeGH)

	// 2. Advisory lock skips when held by another connection.
	lockConn, err := appPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var gotLock bool
	if err := lockConn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('tracker_github_sync', 0))`).Scan(&gotLock); err != nil || !gotLock {
		t.Fatalf("acquire external advisory lock: got=%v err=%v", gotLock, err)
	}

	res, err = runner.RunOnce(ctx)
	if err != nil || !res.Skipped {
		t.Fatalf("expected skipped when lock held: res=%+v err=%v", res, err)
	}
	if fakeGH.listCalls != 0 {
		t.Fatalf("ListIssues called %d times while lock held, want 0", fakeGH.listCalls)
	}

	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended('tracker_github_sync', 0))`); err != nil {
		t.Fatal(err)
	}
	lockConn.Release()

	// 3. Once lock is free, RunOnce syncs, updates lastSyncedAt, records system audit, and releases lock.
	res, err = runner.RunOnce(ctx)
	if err != nil || res.Skipped {
		t.Fatalf("RunOnce after unlock = (%+v, %v)", res, err)
	}
	if res.Result.IssuesAdded != 1 || res.Result.PRsSynced != 1 {
		t.Fatalf("sync result = %+v, want 1 issue added and 1 PR synced", res.Result)
	}

	// Verify lock was released by acquiring it from another connection.
	verifyConn, err := appPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var reacquired bool
	if err := verifyConn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('tracker_github_sync', 0))`).Scan(&reacquired); err != nil || !reacquired {
		t.Fatalf("expected advisory lock released after RunOnce: reacquired=%v err=%v", reacquired, err)
	}
	if _, err := verifyConn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended('tracker_github_sync', 0))`); err != nil {
		t.Fatal(err)
	}
	verifyConn.Release()

	var auditActor string
	if err := appPool.QueryRow(ctx, `SELECT actor_email FROM platform_audit_log WHERE action = 'tracker.github.sync' ORDER BY created_at DESC LIMIT 1`).Scan(&auditActor); err != nil {
		t.Fatalf("query audit log: %v", err)
	}
	if auditActor != "system" {
		t.Fatalf("audit actor_email = %q, want system", auditActor)
	}

	stAfterFirst, err := svc.GitHubStatus(ctx, true)
	if err != nil || stAfterFirst.LastSyncedAt == nil || stAfterFirst.IssuesSynced != 1 || stAfterFirst.PRsSynced != 1 {
		t.Fatalf("status after first sync = (%+v, %v)", stAfterFirst, err)
	}
	firstSyncedAt := *stAfterFirst.LastSyncedAt

	// 4. GitHub errors preserve existing mirror items, PRs, and lastSyncedAt.
	for _, tc := range []struct {
		name  string
		setup func()
		reset func()
	}{
		{
			name:  "list issues error",
			setup: func() { fakeGH.listIssuesErr = errors.New("github issues unreachable") },
			reset: func() { fakeGH.listIssuesErr = nil },
		},
		{
			name:  "list prs error",
			setup: func() { fakeGH.listPRsErr = errors.New("github prs unreachable") },
			reset: func() { fakeGH.listPRsErr = nil },
		},
		{
			name:  "list issue events error",
			setup: func() { fakeGH.listEventsErr = errors.New("github events unreachable") },
			reset: func() { fakeGH.listEventsErr = nil },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			defer tc.reset()

			if _, err := runner.RunOnce(ctx); err == nil {
				t.Fatalf("expected error on %s", tc.name)
			}

			stErr, err := svc.GitHubStatus(ctx, true)
			if err != nil {
				t.Fatalf("GitHubStatus: %v", err)
			}
			if stErr.LastSyncedAt == nil || !stErr.LastSyncedAt.Equal(firstSyncedAt) {
				t.Fatalf("LastSyncedAt changed on error: got %v, want %v", stErr.LastSyncedAt, firstSyncedAt)
			}
			if stErr.IssuesSynced != 1 || stErr.PRsSynced != 1 {
				t.Fatalf("counts changed on error: %+v", stErr)
			}

			items, err := svc.List(ctx, Filter{})
			if err != nil || len(items) != 1 || items[0].Title != "Initial mirrored issue" {
				t.Fatalf("mirrored items after error = (%+v, %v)", items, err)
			}
			prs, err := svc.ListGitHubPullRequests(ctx, nil, nil)
			if err != nil || len(prs) != 1 || prs[0].Number != 201 {
				t.Fatalf("mirrored PRs after error = (%+v, %v)", prs, err)
			}
		})
	}
}

func TestGitHubRecoveryRunnerRunLogsErrorsAndAdvancesLastSyncedAt(t *testing.T) {
	ctx := context.Background()
	svc, _ := setupRecoveryService(t)

	now := time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
	fakeGH := &recoveryFakeGitHub{
		repo: "arelplane/harbormaster",
		issues: []GitHubIssue{
			{
				Number:  301,
				Title:   "Before recovery update",
				State:   "open",
				User:    GitHubUser{Login: "petergene"},
				Project: ProjectStatus{Status: "backlog"}, Labels: []GitHubLabel{{Name: "enhancement"}},
				HTMLURL:   "https://github.com/arelplane/harbormaster/issues/301",
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
	}
	svc.SetGitHub(fakeGH)

	var logBuf bytes.Buffer
	var logMu sync.Mutex
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&syncWriter{mu: &logMu, buf: &logBuf}, nil)))
	defer slog.SetDefault(prevLogger)

	runner := NewGitHubRecoveryRunner(svc)
	runner.SetInterval(15 * time.Millisecond)

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runner.Run(runCtx)
	}()

	// Wait for initial sync to populate lastSyncedAt.
	var firstSyncedAt time.Time
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := svc.GitHubStatus(ctx, true)
		if err == nil && st.LastSyncedAt != nil {
			firstSyncedAt = *st.LastSyncedAt
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if firstSyncedAt.IsZero() {
		cancel()
		<-done
		t.Fatal("initial scheduled sync did not set LastSyncedAt")
	}

	// Inject an error on the next tick and confirm slog.ErrorContext logs it while preserving lastSyncedAt.
	fakeGH.mu.Lock()
	fakeGH.listIssuesErr = errors.New("temporary github outage")
	fakeGH.mu.Unlock()

	deadline = time.Now().Add(5 * time.Second)
	loggedErr := false
	for time.Now().Before(deadline) {
		logMu.Lock()
		logged := logBuf.String()
		logMu.Unlock()
		if strings.Contains(logged, "tracker: scheduled github sync error") {
			loggedErr = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !loggedErr {
		cancel()
		<-done
		t.Fatal("expected slog.ErrorContext output for scheduled github sync error")
	}

	stDuringErr, err := svc.GitHubStatus(ctx, true)
	if err != nil || stDuringErr.LastSyncedAt == nil || !stDuringErr.LastSyncedAt.Equal(firstSyncedAt) {
		cancel()
		<-done
		t.Fatalf("LastSyncedAt during error = (%+v, %v), want %v", stDuringErr, err, firstSyncedAt)
	}

	// Recover GitHub with an updated issue title and verify lastSyncedAt advances on a subsequent tick.
	fakeGH.mu.Lock()
	fakeGH.listIssuesErr = nil
	fakeGH.issues[0].Title = "Recovered after missed webhook"
	fakeGH.issues[0].UpdatedAt = now.Add(5 * time.Minute)
	fakeGH.mu.Unlock()

	var secondSyncedAt time.Time
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := svc.GitHubStatus(ctx, true)
		if err == nil && st.LastSyncedAt != nil && st.LastSyncedAt.After(firstSyncedAt) {
			secondSyncedAt = *st.LastSyncedAt
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	if secondSyncedAt.IsZero() {
		t.Fatalf("LastSyncedAt did not advance after recovery (first=%v)", firstSyncedAt)
	}
	items, err := svc.List(ctx, Filter{})
	if err != nil || len(items) != 1 || items[0].Title != "Recovered after missed webhook" {
		t.Fatalf("recovered items = (%+v, %v)", items, err)
	}
}

type syncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestGitHubSyncKeepsMoveDuringDownload(t *testing.T) {
	ctx := context.Background()
	svc, _ := setupRecoveryService(t)
	now := time.Now().UTC().Add(-time.Hour)
	gh := &recoveryFakeGitHub{repo: "owner/repo", issues: []GitHubIssue{{
		Number: 33, Title: "Concurrent move", State: "open", User: GitHubUser{Login: "reporter"},
		Project: ProjectStatus{Status: "ready", At: now}, CreatedAt: now, UpdatedAt: now,
	}}}
	svc.SetGitHub(gh)
	actor := Actor{Email: "system"}
	if _, err := svc.SyncGitHub(ctx, actor); err != nil {
		t.Fatal(err)
	}
	items, err := svc.List(ctx, Filter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("items: %v, %v", len(items), err)
	}
	number := items[0].Number
	// The project snapshot is already in memory when a person moves the card.
	gh.afterList = func() error {
		_, err := svc.MoveColumn(ctx, actor, number, "in_progress")
		return err
	}
	if _, err := svc.SyncGitHub(ctx, actor); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, number)
	if err != nil || got.Status != "in_progress" {
		t.Fatalf("stale sync overwrote move: %s, %v", got.Status, err)
	}
}
