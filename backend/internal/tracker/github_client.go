package tracker

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitHubPullRequest is the part of a GitHub pull request that the mirror stores.
type GitHubPullRequest struct {
	Number    int32      `json:"number"`
	Title     string     `json:"title"`
	Body      *string    `json:"body"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	User      GitHubUser `json:"user"`
	HTMLURL   string     `json:"html_url"`
	Head      GitHubRef  `json:"head"`
	Base      GitHubRef  `json:"base"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	MergedAt  *time.Time `json:"merged_at"`
	ClosedAt  *time.Time `json:"closed_at"`
}

// GitHubRef is a branch reference on a pull request.
type GitHubRef struct {
	Ref string `json:"ref"`
}

// GitHubClient talks to one GitHub repository for the tracker mirror (#353, #354).
type GitHubClient interface {
	Repo() string
	ListIssues(ctx context.Context) ([]GitHubIssue, error)
	ListPullRequests(ctx context.Context) ([]GitHubPullRequest, error)
	ListIssueEvents(ctx context.Context, issueNumber int32) ([]GitHubIssueEvent, error)
	ProjectItem(ctx context.Context, id string) (int32, ProjectStatus, error)
	SetProjectStatus(ctx context.Context, issueNumber int32, expected, status string) error
	CreateIssue(ctx context.Context, title, body string, labels []string) (GitHubIssue, error)
	GetIssue(ctx context.Context, issueNumber int32) (GitHubIssue, bool, error)
}

// GitHubAppClient authenticates as a GitHub App installation using an RSA private key.
type GitHubAppClient struct {
	appID          string
	installationID string
	repo           string
	privateKey     *rsa.PrivateKey
	public         bool // send no key (GitHubPublicClient)
	apiBase        string
	httpClient     *http.Client
	now            func() time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewGitHubAppClient builds a GitHub App client for repo ("owner/name").
func NewGitHubAppClient(appID, installationID, privateKeyPEM, repo string) (*GitHubAppClient, error) {
	appID = strings.TrimSpace(appID)
	installationID = strings.TrimSpace(installationID)
	repo = strings.TrimSpace(repo)
	if appID == "" || installationID == "" || strings.TrimSpace(privateKeyPEM) == "" || !strings.Contains(repo, "/") {
		return nil, errors.New("github: app id, installation id, private key and owner/repo are required")
	}
	key, err := parseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	return &GitHubAppClient{
		appID:          appID,
		installationID: installationID,
		repo:           repo,
		privateKey:     key,
		apiBase:        "https://api.github.com",
		httpClient:     &http.Client{Timeout: 30 * time.Second},
		now:            time.Now,
	}, nil
}

// SetAPIBase overrides the GitHub API base URL (used in tests).
func (c *GitHubAppClient) SetAPIBase(base string) {
	c.apiBase = strings.TrimRight(base, "/")
}

// Repo returns "owner/name".
func (c *GitHubAppClient) Repo() string { return c.repo }

func parseRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	// Railway variables often store multiline PEM keys with literal \n sequences.
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")
	block, _ := pem.Decode([]byte(normalized))
	if block == nil {
		return nil, errors.New("github: private key is not a valid PEM block")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("github: parse private key: %w", err)
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("github: private key must be an RSA key")
	}
	return rsaKey, nil
}

func (c *GitHubAppClient) signAppJWT() (string, error) {
	now := c.now().UTC()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": c.appID,
	})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("github: sign jwt: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (c *GitHubAppClient) installationToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.token != "" && c.now().Add(2*time.Minute).Before(c.expiresAt) {
		tok := c.token
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	jwtTok, err := c.signAppJWT()
	if err != nil {
		return "", err
	}
	endpoint := c.apiBase + "/app/installations/" + url.PathEscape(c.installationID) + "/access_tokens"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwtTok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "PierKeeper-Tracker")

	resp, err := c.httpClient.Do(req) // #nosec G704 -- URL uses configured apiBase and escaped installation id
	if err != nil {
		return "", fmt.Errorf("github: installation token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("github: installation token failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("github: decode installation token: %w", err)
	}
	if out.Token == "" {
		return "", errors.New("github: empty installation token")
	}

	c.mu.Lock()
	c.token = out.Token
	c.expiresAt = out.ExpiresAt
	c.mu.Unlock()
	return out.Token, nil
}

func (c *GitHubAppClient) doJSON(ctx context.Context, method, fullURL string, reqBody any, dst any) (int, http.Header, error) {
	if !strings.HasPrefix(fullURL, c.apiBase+"/") {
		return 0, nil, fmt.Errorf("github: unexpected URL %q", fullURL)
	}
	var tok string
	if !c.public {
		var err error
		if tok, err = c.installationToken(ctx); err != nil {
			return 0, nil, err
		}
	}
	var r io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, r)
	if err != nil {
		return 0, nil, err
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "PierKeeper-Tracker")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req) // #nosec G704 -- URL prefix verified against c.apiBase above
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, resp.Header, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, resp.Header, fmt.Errorf("github: %s %s returned %d: %s", method, fullURL, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if dst != nil && len(body) > 0 {
		if err := json.Unmarshal(body, dst); err != nil {
			return resp.StatusCode, resp.Header, err
		}
	}
	return resp.StatusCode, resp.Header, nil
}

// ListIssues returns every issue with its project status.
func (c *GitHubAppClient) ListIssues(ctx context.Context) ([]GitHubIssue, error) {
	all, err := c.listRepoIssues(ctx)
	if err != nil {
		return nil, err
	}
	project, err := c.readProject(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		all[i].Project = project.items[all[i].Number].status()
	}
	return all, nil
}

// listRepoIssues returns every issue (open and closed) in the repository, omitting pull requests.
func (c *GitHubAppClient) listRepoIssues(ctx context.Context) ([]GitHubIssue, error) {
	var all []GitHubIssue
	nextURL := fmt.Sprintf("%s/repos/%s/issues?state=all&per_page=100", c.apiBase, c.repo)
	for page := 0; nextURL != "" && page < 50; page++ {
		var batch []GitHubIssue
		_, hdr, err := c.doJSON(ctx, http.MethodGet, nextURL, nil, &batch)
		if err != nil {
			return nil, err
		}
		for _, it := range batch {
			if it.PullRequest != nil {
				continue
			}
			all = append(all, it)
		}
		nextURL = nextLink(hdr.Get("Link"))
	}
	return all, nil
}

// ListPullRequests returns every pull request (open, closed and merged) in the repository.
func (c *GitHubAppClient) ListPullRequests(ctx context.Context) ([]GitHubPullRequest, error) {
	var all []GitHubPullRequest
	nextURL := fmt.Sprintf("%s/repos/%s/pulls?state=all&per_page=100", c.apiBase, c.repo)
	for page := 0; nextURL != "" && page < 50; page++ {
		var batch []GitHubPullRequest
		_, hdr, err := c.doJSON(ctx, http.MethodGet, nextURL, nil, &batch)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		nextURL = nextLink(hdr.Get("Link"))
	}
	return all, nil
}

// ListIssueEvents returns label and state events (labeled, unlabeled, closed, reopened) for an issue.
func (c *GitHubAppClient) ListIssueEvents(ctx context.Context, issueNumber int32) ([]GitHubIssueEvent, error) {
	var all []GitHubIssueEvent
	nextURL := fmt.Sprintf("%s/repos/%s/issues/%d/events?per_page=100", c.apiBase, c.repo, issueNumber)
	for page := 0; nextURL != "" && page < 50; page++ {
		var batch []GitHubIssueEvent
		_, hdr, err := c.doJSON(ctx, http.MethodGet, nextURL, nil, &batch)
		if err != nil {
			return nil, err
		}
		for _, ev := range batch {
			switch ev.Event {
			case "labeled", "unlabeled", "closed", "reopened":
				all = append(all, ev)
			}
		}
		nextURL = nextLink(hdr.Get("Link"))
	}
	return all, nil
}

// CreateIssue creates a new issue in the repository with title, body and labels.
func (c *GitHubAppClient) CreateIssue(ctx context.Context, title, body string, labels []string) (GitHubIssue, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/issues", c.apiBase, c.repo)
	payload := map[string]any{
		"title": title,
		"body":  body,
	}
	if len(labels) > 0 {
		payload["labels"] = labels
	}
	var out GitHubIssue
	if _, _, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, &out); err != nil {
		return GitHubIssue{}, err
	}
	return out, nil
}

// GetIssue fetches one issue by number with its project status.
func (c *GitHubAppClient) GetIssue(ctx context.Context, issueNumber int32) (GitHubIssue, bool, error) {
	out, found, err := c.getRepoIssue(ctx, issueNumber)
	if err != nil || !found {
		return GitHubIssue{}, false, err
	}
	project, err := c.readProject(ctx)
	if err != nil {
		return GitHubIssue{}, false, err
	}
	out.Project = project.items[issueNumber].status()
	return out, true, nil
}

// getRepoIssue returns (zero, false, nil) on 404 or when the number belongs to a pull request.
func (c *GitHubAppClient) getRepoIssue(ctx context.Context, issueNumber int32) (GitHubIssue, bool, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/issues/%d", c.apiBase, c.repo, issueNumber)
	var out GitHubIssue
	status, _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &out)
	if status == http.StatusNotFound {
		return GitHubIssue{}, false, nil
	}
	if err != nil {
		return GitHubIssue{}, false, err
	}
	if out.PullRequest != nil {
		return GitHubIssue{}, false, nil
	}
	return out, true, nil
}

var linkNextRe = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextLink(header string) string {
	m := linkNextRe.FindStringSubmatch(header)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// VerifyGitHubSignature verifies the X-Hub-Signature-256 header against secret and body.
func VerifyGitHubSignature(secret string, body []byte, sigHeader string) bool {
	if secret == "" {
		return false
	}
	hexSig, ok := strings.CutPrefix(strings.TrimSpace(sigHeader), "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

var (
	closingIssueRe = regexp.MustCompile(`(?i)\b(?:close|closes|closed|fix|fixes|fixed|resolve|resolves|resolved)\s+(?:#([0-9]+)|https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/issues/([0-9]+))`)
	hashIssueRe    = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/])#([0-9]+)\b`)
)

// ExtractLinkedIssues finds referenced GitHub issue numbers on a pull request.
func ExtractLinkedIssues(repo string, prNumber int32, title, body, headRef, baseRef string) []int32 {
	seen := map[int32]bool{}
	add := func(s string) {
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil || n <= 0 || int32(n) == prNumber {
			return
		}
		seen[int32(n)] = true
	}

	for _, text := range []string{title, body} {
		for _, m := range closingIssueRe.FindAllStringSubmatch(text, -1) {
			if m[1] != "" {
				add(m[1])
			} else if m[3] != "" && (repo == "" || strings.EqualFold(m[2], repo)) {
				add(m[3])
			}
		}
	}
	for _, m := range hashIssueRe.FindAllStringSubmatch(title, -1) {
		add(m[1])
	}
	if headRef == "staging" && baseRef == "master" {
		for _, m := range hashIssueRe.FindAllStringSubmatch(body, -1) {
			add(m[1])
		}
	}

	if len(seen) == 0 {
		return []int32{}
	}
	out := make([]int32, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}
