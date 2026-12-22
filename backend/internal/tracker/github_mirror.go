package tracker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// GitHubSyncResult summarizes a full GitHub mirror sync.
type GitHubSyncResult struct {
	IssuesAdded   int32
	IssuesUpdated int32
	PRsSynced     int32
	SyncedAt      time.Time
}

// DefaultGitHubSyncInterval is the cadence of the scheduled GitHub mirror recovery sync (#409).
const DefaultGitHubSyncInterval = 15 * time.Minute

const defaultGitHubSyncTimeout = 5 * time.Minute

// GitHubRecoveryResult summarizes one scheduled GitHub mirror recovery run (#409).
type GitHubRecoveryResult struct {
	Skipped bool
	Result  GitHubSyncResult
}

// GitHubRecoveryRunner runs scheduled GitHub mirror syncs under a Postgres advisory lock (#409).
type GitHubRecoveryRunner struct {
	svc      *Service
	interval time.Duration
	timeout  time.Duration
	actor    Actor
}

// NewGitHubRecoveryRunner creates a scheduled GitHub recovery runner with a 15-minute cadence.
func NewGitHubRecoveryRunner(svc *Service) *GitHubRecoveryRunner {
	return &GitHubRecoveryRunner{
		svc:      svc,
		interval: DefaultGitHubSyncInterval,
		timeout:  defaultGitHubSyncTimeout,
		actor:    Actor{Email: "system"},
	}
}

// SetInterval overrides the sync cadence (used in tests).
func (r *GitHubRecoveryRunner) SetInterval(d time.Duration) {
	if d > 0 {
		r.interval = d
	}
}

// Run runs a GitHub recovery sync on startup and then every 15 minutes until ctx is canceled.
func (r *GitHubRecoveryRunner) Run(ctx context.Context) {
	run := func() {
		if ctx.Err() != nil {
			return
		}
		runCtx, cancel := context.WithTimeout(ctx, r.timeout)
		defer cancel()
		if _, err := r.RunOnce(runCtx); err != nil {
			slog.ErrorContext(runCtx, "tracker: scheduled github sync error", "err", err)
		}
	}
	run()
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

// RunOnce acquires the Postgres advisory lock and runs SyncGitHub with the system actor.
// When another replica holds the lock or GitHub is unconfigured, it skips without error.
func (r *GitHubRecoveryRunner) RunOnce(ctx context.Context) (GitHubRecoveryResult, error) {
	var out GitHubRecoveryResult
	if r.svc == nil || r.svc.gh == nil {
		out.Skipped = true
		return out, nil
	}

	// Each deploy restarts the server. A recent sync must not use the GitHub limit again.
	if r.svc.publicGitHub() != nil {
		age, synced, err := r.svc.publicSyncAge(ctx)
		if err != nil {
			return out, err
		}
		if synced && age < publicSyncInterval {
			out.Skipped = true
			return out, nil
		}
	}

	conn, err := r.svc.store.Pool().Acquire(ctx)
	if err != nil {
		return out, fmt.Errorf("acquire connection for github sync lock: %w", err)
	}
	defer conn.Release()

	lockQ := gen.New(conn)
	locked, err := lockQ.TryTrackerGitHubSyncLock(ctx)
	if err != nil {
		return out, fmt.Errorf("try github sync lock: %w", err)
	}
	if !locked {
		out.Skipped = true
		return out, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := lockQ.ReleaseTrackerGitHubSyncLock(unlockCtx); err != nil {
			slog.ErrorContext(unlockCtx, "tracker: release github sync lock", "err", err)
		}
	}()

	res, err := r.svc.SyncGitHub(ctx, r.actor)
	if err != nil {
		return out, err
	}
	out.Result = res
	return out, nil
}

// GitHubStatus reports whether the GitHub App and webhook are configured and the last sync.
type GitHubStatus struct {
	Configured        bool
	ReadOnly          bool // reads the public repository without a key
	WebhookConfigured bool
	Repo              string
	LastSyncedAt      *time.Time
	IssuesSynced      int32
	PRsSynced         int32
}

// SetGitHub attaches the GitHub App client used for sync and project status updates.
func (s *Service) SetGitHub(c GitHubClient) {
	s.gh = c
	if c != nil {
		s.githubRepo = c.Repo()
	}
}

// SetGitHubRepo sets the expected "owner/name" repository for webhook filtering when no App client is configured.
func (s *Service) SetGitHubRepo(repo string) {
	s.githubRepo = strings.TrimSpace(repo)
}

func (s *Service) effectiveRepo() string {
	if s.gh != nil && s.gh.Repo() != "" {
		return s.gh.Repo()
	}
	if s.githubRepo != "" {
		return s.githubRepo
	}
	return "Town-of-Provincetown/pierkeeper"
}

// GitHubStatus returns the mirror configuration and last sync metadata.
func (s *Service) GitHubStatus(ctx context.Context, webhookConfigured bool) (GitHubStatus, error) {
	st, err := s.store.Queries().GetTrackerGitHubSyncState(ctx)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return GitHubStatus{}, err
	}
	repo := s.effectiveRepo()
	if st.Repo != "" {
		repo = st.Repo
	}
	out := GitHubStatus{
		Configured:        s.gh != nil,
		ReadOnly:          s.publicGitHub() != nil,
		WebhookConfigured: webhookConfigured,
		Repo:              repo,
		IssuesSynced:      st.IssuesSynced,
		PRsSynced:         st.PrsSynced,
	}
	if st.LastSyncedAt.Valid {
		t := st.LastSyncedAt.Time
		out.LastSyncedAt = &t
	}
	return out, nil
}

// ListGitHubPullRequests returns mirrored pull requests filtered by state and base branch.
func (s *Service) ListGitHubPullRequests(ctx context.Context, state, baseRef *string) ([]gen.TrackerGithubPullRequest, error) {
	p := gen.ListTrackerGitHubPullRequestsParams{}
	if v := trimmed(state); v != nil {
		switch *v {
		case "open", "merged", "closed":
			p.State = v
		case "all":
		default:
			return nil, bad("state", "Choose open, merged, closed or all.")
		}
	} else {
		open := "open"
		p.State = &open
	}
	if v := trimmed(baseRef); v != nil {
		p.BaseRef = v
	}
	return s.store.Queries().ListTrackerGitHubPullRequests(ctx, p)
}

// SyncGitHub loads every issue and pull request from GitHub into the tracker.
func (s *Service) SyncGitHub(ctx context.Context, a Actor) (GitHubSyncResult, error) {
	if s.gh == nil {
		return GitHubSyncResult{}, &Refusal{Status: http.StatusServiceUnavailable, Message: "GitHub is not configured on this server."}
	}
	listMessage := "Could not load GitHub issues and project 3. Check the app’s Issues and Projects access, then sync again."
	if c := s.publicGitHub(); c != nil {
		done, err := s.startPublicSync(ctx, c)
		if err != nil {
			return GitHubSyncResult{}, err
		}
		defer done()
		listMessage = "Could not load GitHub issues. GitHub limits how often this site can read. Try again in one hour."
	}
	// Compare the start with card moves using the same database clock as updated_at.
	started, err := s.store.Queries().ActivityClock(ctx)
	if err != nil {
		return GitHubSyncResult{}, err
	}
	issues, err := s.gh.ListIssues(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "tracker: github list issues and project statuses", "err", err)
		return GitHubSyncResult{}, &Refusal{Status: http.StatusBadGateway, Message: listMessage}
	}
	prs, err := s.gh.ListPullRequests(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "tracker: github list pull requests", "err", err)
		return GitHubSyncResult{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not be reached. Please try again."}
	}

	// Lock issues and pull requests in ascending number order across overlapping syncs.
	issues = slices.Clone(issues)
	slices.SortFunc(issues, func(a, b GitHubIssue) int {
		return cmp.Compare(a.Number, b.Number)
	})
	prs = slices.Clone(prs)
	slices.SortFunc(prs, func(a, b GitHubPullRequest) int {
		return cmp.Compare(a.Number, b.Number)
	})

	eventsByIssue := make([][]GitHubIssueEvent, len(issues))
	if len(issues) > 0 {
		if err := s.fetchAllIssueEvents(ctx, issues, eventsByIssue); err != nil {
			slog.ErrorContext(ctx, "tracker: github list issue events", "err", err)
			return GitHubSyncResult{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not be reached. Please try again."}
		}
	}

	repo := s.effectiveRepo()
	now := time.Now().UTC()
	var res GitHubSyncResult
	res.SyncedAt = now

	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		for i, is := range issues {
			row, added, skipped, err := s.upsertGitHubIssue(ctx, q, repo, is, issueRead{syncStarted: started.Time})
			if err != nil {
				return err
			}
			if skipped {
				continue
			}
			if err := backfillGitHubTransitions(ctx, q, repo, row.ID, is, eventsByIssue[i]); err != nil {
				return err
			}
			if added {
				res.IssuesAdded++
			} else {
				res.IssuesUpdated++
			}
		}
		for _, pr := range prs {
			if err := s.upsertGitHubPR(ctx, q, repo, pr); err != nil {
				return err
			}
			res.PRsSynced++
		}
		if _, err := q.UpdateTrackerGitHubSyncState(ctx, gen.UpdateTrackerGitHubSyncStateParams{
			Repo:         repo,
			LastSyncedAt: pgtype.Timestamptz{Time: now, Valid: true},
			IssuesSynced: int32(len(issues)),
			PrsSynced:    int32(len(prs)),
		}); err != nil {
			return err
		}
		return audit(ctx, q, a, "tracker.github.sync", map[string]any{
			"repo": repo, "added": res.IssuesAdded, "updated": res.IssuesUpdated, "prs": res.PRsSynced,
		})
	})
	return res, err
}

// MoveColumn updates the GitHub project first and never changes issue state.
func (s *Service) MoveColumn(ctx context.Context, a Actor, number int32, column string) (Item, error) {
	column = strings.TrimSpace(column)
	if !slices.Contains(BoardColumns, column) {
		return Item{}, bad("status", "Choose one of the five project statuses.")
	}
	cur, err := s.store.Queries().GetTrackerItemByNumber(ctx, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	} else if err != nil {
		return Item{}, err
	}
	if cur.Source == "github" && cur.Status != column {
		if cur.GithubIssueNumber == nil {
			return Item{}, bad("status", "Sync GitHub before moving an issue without a number.")
		}
		if s.gh == nil {
			return Item{}, &Refusal{Status: http.StatusServiceUnavailable, Message: "GitHub is not configured on this server."}
		}
		if s.publicGitHub() != nil {
			return Item{}, &Refusal{Status: http.StatusServiceUnavailable, Message: gitHubReadOnlyMessage}
		}
		if err := s.gh.SetProjectStatus(ctx, *cur.GithubIssueNumber, cur.Status, column); err != nil {
			slog.ErrorContext(ctx, "tracker: github project status", "issue", *cur.GithubIssueNumber, "err", err)
			return Item{}, &Refusal{Status: http.StatusBadGateway, Message: "GitHub could not confirm this status. Sync project 3 and check the app’s Projects write access."}
		}
	}
	var out Item
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		locked, err := q.LockTrackerItemByNumber(ctx, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if locked.Source == "github" && locked.Status != cur.Status && locked.Status != column {
			return &Refusal{Status: http.StatusBadGateway, Message: "The project changed during this move. Sync GitHub to see the current status."}
		}
		if locked.Status != column {
			updated, err := q.UpdateTrackerItemColumn(ctx, gen.UpdateTrackerItemColumnParams{ID: locked.ID, Status: column})
			if err != nil {
				return err
			}
			changes := map[string]any{"status": map[string]any{"from": locked.Status, "to": column}}
			if err := audit(ctx, q, a, "tracker.item.update", map[string]any{
				"item": locked.ID, "number": locked.Number,
				"changes": changes,
			}); err != nil {
				return err
			}
			if err := event(ctx, q, a, locked.ID, "changed", []Change{{Field: "status", From: locked.Status, To: column}}); err != nil {
				return err
			}
			if err := recordLiveTransition(ctx, q, locked, updated.UpdatedAt, column, locked.Priority); err != nil {
				return err
			}
		}
		out, err = s.read(ctx, q, number)
		return err
	})
	return out, err
}

// HandleGitHubIssueWebhook processes a verified GitHub "issues" webhook delivery.
func (s *Service) HandleGitHubIssueWebhook(ctx context.Context, repoFullName, action string, is GitHubIssue) error {
	expected := s.effectiveRepo()
	if repoFullName != "" && !strings.EqualFold(repoFullName, expected) {
		return nil
	}
	if is.Number <= 0 || is.PullRequest != nil {
		return nil
	}
	ghActor := Actor{Email: "GitHub"}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		if action == "deleted" {
			cur, err := q.LockTrackerItemByGithubIssue(ctx, &is.Number)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
			row, err := q.CloseDeletedGitHubTrackerItem(ctx, &is.Number)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			} else if err != nil {
				return err
			}
			latest, err := q.GetLatestTrackerItemTransition(ctx, cur.ID)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !Closed(latest.Status)) {
				if err := recordLiveTransition(ctx, q, cur, row.UpdatedAt, "will_not_do", cur.Priority); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			return audit(ctx, q, ghActor, "tracker.github.webhook", map[string]any{
				"event": "issues", "action": action, "issue": is.Number, "number": row.Number,
			})
		}
		_, added, skipped, err := s.upsertGitHubIssue(ctx, q, expected, is, issueRead{webhook: true})
		if err != nil {
			return err
		}
		detail := map[string]any{
			"event": "issues", "action": action, "issue": is.Number, "added": added,
		}
		if skipped {
			detail["skipped"] = true
		}
		return audit(ctx, q, ghActor, "tracker.github.webhook", detail)
	})
}

// HandleGitHubPRWebhook processes a verified GitHub "pull_request" webhook delivery.
func (s *Service) HandleGitHubPRWebhook(ctx context.Context, repoFullName, action string, pr GitHubPullRequest) error {
	expected := s.effectiveRepo()
	if repoFullName != "" && !strings.EqualFold(repoFullName, expected) {
		return nil
	}
	if pr.Number <= 0 {
		return nil
	}
	ghActor := Actor{Email: "GitHub"}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := s.upsertGitHubPR(ctx, q, expected, pr); err != nil {
			return err
		}
		return audit(ctx, q, ghActor, "tracker.github.webhook", map[string]any{
			"event": "pull_request", "action": action, "pr": pr.Number,
		})
	})
}

func normalizeGitHubBody(raw *string) string {
	if raw == nil {
		return ""
	}
	s := strings.ReplaceAll(*raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return cut(strings.Trim(s, "\n"), MaxGitHubBody)
}

func mapGitHubIssueFields(repo string, is GitHubIssue) (kind, title, body, status string, hasStatus bool, priority *string, areas []string, verified bool, state string, assignees []string, url, reporter string, createdAt, updatedAt time.Time, closedAt pgtype.Timestamptz) {
	kind, priority, areas, verified = parseGitHubIssueLabels(is.Labels)
	status = is.Project.Status
	hasStatus = slices.Contains(BoardColumns, status)

	title = cut(strings.TrimSpace(is.Title), MaxTitle)
	if title == "" {
		title = fmt.Sprintf("GitHub issue %d", is.Number)
	}
	body = normalizeGitHubBody(is.Body)
	state = strings.ToLower(strings.TrimSpace(is.State))
	if state != "closed" {
		state = "open"
	}
	assignees = make([]string, 0, len(is.Assignees))
	for _, a := range is.Assignees {
		login := strings.TrimSpace(a.Login)
		if login != "" && !slices.Contains(assignees, login) {
			assignees = append(assignees, login)
		}
	}
	url = strings.TrimSpace(is.HTMLURL)
	if url == "" {
		url = fmt.Sprintf("https://github.com/%s/issues/%d", repo, is.Number)
	}
	reporter = strings.TrimSpace(is.User.Login)
	if reporter == "" {
		reporter = "unknown"
	}
	now := time.Now().UTC()
	createdAt = is.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt = is.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = createdAt
	}
	if state == "closed" {
		ct := updatedAt
		if is.ClosedAt != nil && !is.ClosedAt.IsZero() {
			ct = is.ClosedAt.UTC()
		}
		closedAt = pgtype.Timestamptz{Time: ct, Valid: true}
	}
	return
}

func lockGitHubTrackerItem(ctx context.Context, q *gen.Queries, issueNumber int32, originKey string) (gen.TrackerItem, error) {
	cur, err := q.LockTrackerItemByGithubIssue(ctx, &issueNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		cur, err = q.LockTrackerItemByOriginKey(ctx, &originKey)
	}
	return cur, err
}

type issueRead struct {
	webhook     bool
	syncStarted time.Time
}

func (s *Service) upsertGitHubIssue(ctx context.Context, q *gen.Queries, repo string, is GitHubIssue, read issueRead) (gen.TrackerItem, bool, bool, error) {
	kind, title, body, status, hasStatus, priority, areas, verified, state, assignees, htmlURL, reporter, createdAt, updatedAt, closedAt := mapGitHubIssueFields(repo, is)
	originKey := GitHubItemKey(repo, is.Number)

	cur, err := lockGitHubTrackerItem(ctx, q, is.Number, originKey)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return gen.TrackerItem{}, false, false, err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		insertStatus := status
		if !hasStatus {
			insertStatus = "backlog"
		}
		row, err := q.InsertGitHubTrackerItem(ctx, gen.InsertGitHubTrackerItemParams{
			Kind:              kind,
			Title:             title,
			Status:            insertStatus,
			Areas:             areas,
			Verified:          verified,
			PartlyBuilt:       false,
			ReporterName:      reporter,
			GithubIssueNumber: &is.Number,
			OriginKey:         &originKey,
			GithubAssignees:   assignees,
			GithubUrl:         htmlURL,
			GithubBody:        body,
			Priority:          priority,
			GithubState:       &state,
			CreatedAt:         pgtype.Timestamptz{Time: createdAt, Valid: true},
			UpdatedAt:         pgtype.Timestamptz{Time: updatedAt, Valid: true},
			ClosedAt:          closedAt,
		})
		if err == nil {
			b, err := json.Marshal([]Change{{Field: "source", To: fmt.Sprintf("GitHub %s#%d", repo, is.Number)}})
			if err != nil {
				return gen.TrackerItem{}, false, false, err
			}
			if err := q.InsertTrackerItemEventAt(ctx, gen.InsertTrackerItemEventAtParams{
				ItemID:    row.ID,
				ActorName: "GitHub",
				Kind:      "imported",
				Changes:   b,
				At:        row.CreatedAt,
			}); err != nil {
				return gen.TrackerItem{}, false, false, err
			}
			if read.webhook {
				if err := recordInitialTransition(ctx, q, row.ID, row.CreatedAt, chartStatus(row.Status, state, is.StateReason), row.Priority); err != nil {
					return gen.TrackerItem{}, false, false, err
				}
			}
			return row, true, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return gen.TrackerItem{}, false, false, err
		}
		// A concurrent webhook or sync inserted this issue first; lock and update it.
		cur, err = lockGitHubTrackerItem(ctx, q, is.Number, originKey)
		if err != nil {
			return gen.TrackerItem{}, false, false, err
		}
	}

	// A move or project webhook can arrive while the full sync downloads issue history.
	// Keep the newer row and its timeline until the next sync reads a fresh snapshot.
	if !read.syncStarted.IsZero() && cur.Source == "github" && cur.UpdatedAt.Time.After(read.syncStarted) && hasStatus && status != cur.Status {
		return cur, false, true, nil
	}
	// Skip webhooks older than the item's last change, except legacy import rows that have not upgraded yet.
	if read.webhook && cur.Source == "github" && cur.UpdatedAt.Valid && updatedAt.Before(cur.UpdatedAt.Time) {
		return cur, false, true, nil
	}
	if !hasStatus {
		status = cur.Status
	}

	updated, err := q.UpdateGitHubTrackerItem(ctx, gen.UpdateGitHubTrackerItemParams{
		ID:                cur.ID,
		Kind:              kind,
		Title:             title,
		Status:            status,
		Areas:             areas,
		Verified:          verified,
		PartlyBuilt:       cur.PartlyBuilt,
		ReporterName:      reporter,
		GithubIssueNumber: &is.Number,
		OriginKey:         &originKey,
		GithubAssignees:   assignees,
		GithubUrl:         htmlURL,
		GithubBody:        body,
		Priority:          priority,
		GithubState:       &state,
		UpdatedAt:         pgtype.Timestamptz{Time: updatedAt, Valid: true},
		ClosedAt:          closedAt,
	})
	if err != nil {
		return gen.TrackerItem{}, false, false, err
	}
	if cur.Status != status {
		if err := event(ctx, q, Actor{Email: "GitHub"}, cur.ID, "changed", []Change{{
			Field: "status", From: cur.Status, To: status,
		}}); err != nil {
			return gen.TrackerItem{}, false, false, err
		}
	}
	if read.webhook || cur.Status != status || deref(cur.Priority) != deref(priority) || deref(cur.GithubState) != state {
		when := updatedAt
		if cur.Status != status && !is.Project.At.IsZero() {
			when = is.Project.At
		}
		if when.Before(cur.UpdatedAt.Time) {
			when = time.Now().UTC()
		}
		next := chartStatus(status, state, is.StateReason)
		if state == "closed" && is.StateReason == nil && deref(cur.GithubState) == "closed" {
			latest, err := q.GetLatestTrackerItemTransition(ctx, cur.ID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return gen.TrackerItem{}, false, false, err
			}
			if latest.Status == "will_not_do" || latest.Status == "duplicate" {
				next = latest.Status
			}
		}
		if err := recordLiveTransition(ctx, q, cur, pgtype.Timestamptz{Time: when, Valid: true}, next, priority); err != nil {
			return gen.TrackerItem{}, false, false, err
		}
	}
	return updated, false, false, nil
}

const maxEventFetchWorkers = 8

func (s *Service) fetchAllIssueEvents(ctx context.Context, issues []GitHubIssue, out [][]GitHubIssueEvent) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var idx atomic.Int64
	var errOnce sync.Once
	var firstErr error
	workers := min(maxEventFetchWorkers, len(issues))
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				i := int(idx.Add(1) - 1)
				if i >= len(issues) || ctx.Err() != nil {
					return
				}
				evs, err := s.gh.ListIssueEvents(ctx, issues[i].Number)
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("issue #%d: %w", issues[i].Number, err)
						cancel()
					})
					return
				}
				out[i] = evs
			}
		}()
	}
	wg.Wait()
	return firstErr
}

func (s *Service) upsertGitHubPR(ctx context.Context, q *gen.Queries, repo string, pr GitHubPullRequest) error {
	state := strings.ToLower(strings.TrimSpace(pr.State))
	if pr.MergedAt != nil && !pr.MergedAt.IsZero() {
		state = "merged"
	} else if state != "closed" {
		state = "open"
	}
	body := ""
	if pr.Body != nil {
		body = *pr.Body
	}
	title := strings.TrimSpace(pr.Title)
	if title == "" {
		title = fmt.Sprintf("Pull request #%d", pr.Number)
	}
	htmlURL := strings.TrimSpace(pr.HTMLURL)
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("https://github.com/%s/pull/%d", repo, pr.Number)
	}
	now := time.Now().UTC()
	createdAt := pr.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := pr.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = createdAt
	}
	var mergedAt, closedAt pgtype.Timestamptz
	if pr.MergedAt != nil && !pr.MergedAt.IsZero() {
		mergedAt = pgtype.Timestamptz{Time: pr.MergedAt.UTC(), Valid: true}
	}
	if pr.ClosedAt != nil && !pr.ClosedAt.IsZero() {
		closedAt = pgtype.Timestamptz{Time: pr.ClosedAt.UTC(), Valid: true}
	}
	linked := ExtractLinkedIssues(repo, pr.Number, title, body, pr.Head.Ref, pr.Base.Ref)
	_, err := q.UpsertTrackerGitHubPullRequest(ctx, gen.UpsertTrackerGitHubPullRequestParams{
		Number:             pr.Number,
		Title:              title,
		State:              state,
		Draft:              pr.Draft,
		HeadRef:            pr.Head.Ref,
		BaseRef:            pr.Base.Ref,
		AuthorLogin:        strings.TrimSpace(pr.User.Login),
		Url:                htmlURL,
		LinkedIssueNumbers: linked,
		CreatedAt:          pgtype.Timestamptz{Time: createdAt, Valid: true},
		UpdatedAt:          pgtype.Timestamptz{Time: updatedAt, Valid: true},
		MergedAt:           mergedAt,
		ClosedAt:           closedAt,
	})
	return err
}

// HandleProjectWebhook updates the cached status only. No write is sent back to GitHub.
func (s *Service) HandleProjectWebhook(ctx context.Context, id string) error {
	if s.gh == nil {
		return nil
	}
	number, project, err := s.gh.ProjectItem(ctx, id)
	if err != nil || number <= 0 || !slices.Contains(BoardColumns, project.Status) {
		return err
	}
	actor := Actor{Email: "GitHub"}
	return s.store.WithTx(ctx, func(q *gen.Queries) error {
		cur, err := q.LockTrackerItemByGithubIssue(ctx, &number)
		// The next full sync imports issues missing from the mirror.
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cur.Source != "github" || cur.Status == project.Status {
			return nil
		}
		row, err := q.UpdateTrackerItemColumn(ctx, gen.UpdateTrackerItemColumnParams{ID: cur.ID, Status: project.Status})
		if err != nil {
			return err
		}
		if err := recordLiveTransition(ctx, q, cur, row.UpdatedAt, project.Status, cur.Priority); err != nil {
			return err
		}
		if err := event(ctx, q, actor, cur.ID, "changed", []Change{{Field: "status", From: cur.Status, To: project.Status}}); err != nil {
			return err
		}
		return audit(ctx, q, actor, "tracker.github.webhook", map[string]any{"event": "projects_v2_item", "issue": number, "status": project.Status})
	})
}
