package tracker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// errGitHubReadOnly stops every write from a site that reads GitHub without a key.
var errGitHubReadOnly = errors.New("github: this site only reads GitHub")

const gitHubReadOnlyMessage = "This site only reads GitHub. Make this change in GitHub."

// GitHub allows 60 requests in one hour without a key. A full sync uses about 13.
const (
	publicSyncCooldown = 15 * time.Minute // between two syncs of any type
	publicSyncInterval = 55 * time.Minute // between two scheduled syncs
)

// GitHubPublicClient reads a public repository without a key. The development site uses it,
// because each visitor there is a super user. It sends no write and never reads the project,
// which is not public. Closed issues show Done and open issues show Backlog.
type GitHubPublicClient struct {
	api  *GitHubAppClient
	sync sync.Mutex // one full sync at a time
}

// NewGitHubPublicClient builds a client without a key for repo ("owner/name").
func NewGitHubPublicClient(repo string) (*GitHubPublicClient, error) {
	repo = strings.TrimSpace(repo)
	if !strings.Contains(repo, "/") {
		return nil, errors.New("github: owner/repo is required")
	}
	return &GitHubPublicClient{api: &GitHubAppClient{
		repo: repo, public: true, apiBase: "https://api.github.com",
		httpClient: &http.Client{Timeout: 30 * time.Second}, now: time.Now,
	}}, nil
}

// SetAPIBase overrides the GitHub API base URL (used in tests).
func (c *GitHubPublicClient) SetAPIBase(base string) { c.api.SetAPIBase(base) }

// Repo returns "owner/name".
func (c *GitHubPublicClient) Repo() string { return c.api.Repo() }

func publicStatus(is GitHubIssue) ProjectStatus {
	if !strings.EqualFold(is.State, "closed") {
		return ProjectStatus{Status: "backlog"}
	}
	st := ProjectStatus{Status: "done"}
	if is.ClosedAt != nil {
		st.At = *is.ClosedAt
	}
	return st
}

// ListIssues returns every issue. The open or closed state gives the status.
func (c *GitHubPublicClient) ListIssues(ctx context.Context) ([]GitHubIssue, error) {
	all, err := c.api.listRepoIssues(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i].Project = publicStatus(all[i])
	}
	return all, nil
}

// ListPullRequests returns every pull request.
func (c *GitHubPublicClient) ListPullRequests(ctx context.Context) ([]GitHubPullRequest, error) {
	return c.api.ListPullRequests(ctx)
}

// ListIssueEvents returns nothing: one request for each issue is more than GitHub allows.
func (c *GitHubPublicClient) ListIssueEvents(context.Context, int32) ([]GitHubIssueEvent, error) {
	return nil, nil
}

// GetIssue reads one issue.
func (c *GitHubPublicClient) GetIssue(ctx context.Context, number int32) (GitHubIssue, bool, error) {
	is, found, err := c.api.getRepoIssue(ctx, number)
	if err != nil || !found {
		return GitHubIssue{}, false, err
	}
	is.Project = publicStatus(is)
	return is, true, nil
}

// ProjectItem is not available, because the project is not public.
func (c *GitHubPublicClient) ProjectItem(context.Context, string) (int32, ProjectStatus, error) {
	return 0, ProjectStatus{}, errGitHubReadOnly
}

// SetProjectStatus refuses the write.
func (c *GitHubPublicClient) SetProjectStatus(context.Context, int32, string, string) error {
	return errGitHubReadOnly
}

// CreateIssue refuses the write.
func (c *GitHubPublicClient) CreateIssue(context.Context, string, string, []string) (GitHubIssue, error) {
	return GitHubIssue{}, errGitHubReadOnly
}

func (s *Service) publicGitHub() *GitHubPublicClient {
	c, _ := s.gh.(*GitHubPublicClient)
	return c
}

// publicSyncAge returns the time since the last sync, or false when no sync ran.
func (s *Service) publicSyncAge(ctx context.Context) (time.Duration, bool, error) {
	st, err := s.GitHubStatus(ctx, false)
	if err != nil || st.LastSyncedAt == nil {
		return 0, false, err
	}
	return time.Since(*st.LastSyncedAt), true, nil
}

// startPublicSync keeps the syncs below the GitHub limit. The caller must call the result.
func (s *Service) startPublicSync(ctx context.Context, c *GitHubPublicClient) (func(), error) {
	if !c.sync.TryLock() {
		return nil, &Refusal{Status: http.StatusServiceUnavailable, Message: "A GitHub sync is in progress. Wait for it to finish."}
	}
	age, synced, err := s.publicSyncAge(ctx)
	if err == nil && synced && age < publicSyncCooldown {
		wait := int((publicSyncCooldown-age)/time.Minute) + 1
		err = &Refusal{Status: http.StatusServiceUnavailable, Message: fmt.Sprintf("GitHub limits how often this site can sync. Try again in %d min.", wait)}
	}
	if err != nil {
		c.sync.Unlock()
		return nil, err
	}
	return c.sync.Unlock, nil
}
