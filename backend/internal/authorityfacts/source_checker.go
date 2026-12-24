package authorityfacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/net/html"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

const (
	// SourceCheckUserAgent identifies the daily research source freshness checker.
	SourceCheckUserAgent = "PierKeeper-SourceCheck/1.0 (+https://pierkeeper.com)"

	// DefaultRateDelay enforces at least 3 seconds between requests to one domain.
	DefaultRateDelay = 3 * time.Second

	// DefaultCheckInterval is the cadence of the daily background worker.
	DefaultCheckInterval = 24 * time.Hour

	// sourceCheckFreshWindow prevents duplicate checks or error increments on restarts.
	sourceCheckFreshWindow = 23 * time.Hour

	sourceCheckTimeout   = 20 * time.Second
	maxSourceBodyBytes   = 10 << 20 // 10 MB
	maxSourceRedirects   = 5
	maxStoredSourceError = 500

	SourceFormatHTML = "html"
	SourceFormatPDF  = "pdf"
)

var (
	errSSRFBlocked      = errors.New("authorityfacts: blocked non-public IP or scheme")
	errTooManyRedirects = errors.New("authorityfacts: too many redirects")
	errBodyTooLarge     = errors.New("authorityfacts: response body exceeds 10 MB limit")
)

var blockedCIDRs = mustParseCIDRs(
	"0.0.0.0/8",          // "this" network
	"10.0.0.0/8",         // RFC 1918
	"100.64.0.0/10",      // CGNAT (RFC 6598)
	"127.0.0.0/8",        // loopback
	"169.254.0.0/16",     // link-local & cloud metadata (169.254.169.254)
	"172.16.0.0/12",      // RFC 1918
	"192.0.0.0/24",       // IETF protocol assignments
	"192.0.2.0/24",       // TEST-NET-1
	"192.168.0.0/16",     // RFC 1918
	"198.18.0.0/15",      // benchmarking
	"198.51.100.0/24",    // TEST-NET-2
	"203.0.113.0/24",     // TEST-NET-3
	"224.0.0.0/4",        // multicast
	"240.0.0.0/4",        // reserved / broadcast
	"::/128",             // unspecified
	"::1/128",            // loopback
	"64:ff9b::/96",       // NAT64
	"64:ff9b:1::/48",     // NAT64 local-use
	"100::/64",           // discard-only
	"2001:db8::/32",      // documentation
	"fc00::/7",           // unique local (includes fd00:ec2::254 IMDSv2)
	"fe80::/10",          // link-local
	"ff00::/8",           // multicast
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, s := range cidrs {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// IsBlockedIP reports whether ip is nil or falls inside any non-public range
// (loopback, private, link-local, cloud metadata, CGNAT, multicast, unspecified,
// reserved, or IPv4-mapped IPv6 pointing to a blocked IPv4 address).
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, n := range blockedCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// NormalizeSourceURL normalizes an http/https source URL by lowercasing scheme and host,
// stripping default ports (:80 / :443), removing fragments, and setting empty paths to "/".
func NormalizeSourceURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.User != nil {
		return "", errors.New("userinfo not allowed in source URL")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", errors.New("missing host")
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	u.Scheme = scheme
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Fragment = ""
	u.RawFragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

// IsSamePageRedirect reports whether finalURL stays on the same host, path (ignoring a
// trailing slash), and query string as initialURL, allowing http <-> https upgrades and
// trailing-slash normalization.
func IsSamePageRedirect(initialURL, finalURL *url.URL) bool {
	if initialURL == nil || finalURL == nil {
		return false
	}
	return canonicalHostPort(initialURL) == canonicalHostPort(finalURL) &&
		canonicalPath(initialURL) == canonicalPath(finalURL) &&
		initialURL.RawQuery == finalURL.RawQuery
}

func canonicalHostPort(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	return host
}

func canonicalPath(u *url.URL) string {
	p := u.Path
	if p == "" || p == "/" {
		return "/"
	}
	trimmed := strings.TrimSuffix(p, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

var blockBoundaryTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"br": true, "caption": true, "dd": true, "div": true, "dl": true,
	"dt": true, "figcaption": true, "figure": true, "footer": true,
	"form": true, "h1": true, "h2": true, "h3": true, "h4": true,
	"h5": true, "h6": true, "header": true, "hr": true, "li": true,
	"main": true, "nav": true, "option": true, "p": true, "pre": true,
	"section": true, "table": true, "td": true, "th": true, "tr": true,
	"ul": true, "ol": true,
}

var ignoredContentTags = map[string]bool{
	"head":     true,
	"script":   true,
	"style":    true,
	"noscript": true,
	"template": true,
	"svg":      true,
}

// ExtractHTMLVisibleText parses HTML and returns whitespace-normalized visible text,
// excluding <head>, <script>, <style>, <noscript>, <template>, and <svg>.
func ExtractHTMLVisibleText(raw []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
		case html.ElementNode:
			tag := strings.ToLower(n.Data)
			if ignoredContentTags[tag] {
				return
			}
			isBlock := blockBoundaryTags[tag]
			if isBlock {
				b.WriteByte(' ')
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			if isBlock {
				b.WriteByte(' ')
			}
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	walk(doc)
	return strings.Join(strings.Fields(b.String()), " "), nil
}

// HashSourceContent computes the SHA-256 hex digest and detected format ("html", "pdf", or "")
// for a fetched response body.
func HashSourceContent(contentType string, finalURL *url.URL, body []byte) (hashHex, format, cleanCT string, err error) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	isPDF := ct == "application/pdf" ||
		((ct == "" || ct == "application/octet-stream") &&
			((finalURL != nil && strings.HasSuffix(strings.ToLower(finalURL.Path), ".pdf")) ||
				bytes.HasPrefix(body, []byte("%PDF-"))))
	if isPDF {
		sum := sha256.Sum256(body)
		return hex.EncodeToString(sum[:]), SourceFormatPDF, ct, nil
	}
	if ct == "" || ct == "text/html" || ct == "application/xhtml+xml" || strings.HasPrefix(ct, "text/") {
		visible, err := ExtractHTMLVisibleText(body)
		if err != nil {
			return "", "", ct, err
		}
		sum := sha256.Sum256([]byte(visible))
		return hex.EncodeToString(sum[:]), SourceFormatHTML, ct, nil
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), "", ct, nil
}

type ipResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// FetchResult holds the outcome of fetching one source URL.
type FetchResult struct {
	FinalURL     string
	Status       int
	NotModified  bool
	Moved        bool
	ETag         string
	LastModified string
	ContentType  string
	Format       string
	Hash         string
	Err          error
}

// SourceFetcher performs SSRF-safe HTTP/HTTPS conditional GET requests for research sources.
type SourceFetcher struct {
	resolver ipResolver
	timeout  time.Duration
	// testDial is nil in production; unit tests may override TCP connection after IP validation.
	testDial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewSourceFetcher creates an SSRF-hardened SourceFetcher with a 20-second timeout.
func NewSourceFetcher() *SourceFetcher {
	return &SourceFetcher{
		resolver: net.DefaultResolver,
		timeout:  sourceCheckTimeout,
	}
}

func (f *SourceFetcher) lookupPublicIPs(ctx context.Context, host string) ([]net.IP, error) {
	cleanHost := strings.TrimSuffix(strings.TrimSpace(host), ".")
	if cleanHost == "" {
		return nil, fmt.Errorf("%w: empty host", errSSRFBlocked)
	}
	if ip := net.ParseIP(cleanHost); ip != nil {
		if IsBlockedIP(ip) {
			return nil, fmt.Errorf("%w: %s", errSSRFBlocked, cleanHost)
		}
		return []net.IP{ip}, nil
	}
	if strings.EqualFold(cleanHost, "localhost") || strings.HasSuffix(strings.ToLower(cleanHost), ".localhost") {
		return nil, fmt.Errorf("%w: %s", errSSRFBlocked, cleanHost)
	}
	addrs, err := f.resolver.LookupIPAddr(ctx, cleanHost)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %s", cleanHost)
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if a.Zone != "" || IsBlockedIP(a.IP) {
			return nil, fmt.Errorf("%w: %s resolved to %s", errSSRFBlocked, cleanHost, a.IP.String())
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

func (f *SourceFetcher) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := f.lookupPublicIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	if f.testDial != nil {
		return f.testDial(ctx, network, addr)
	}
	dialer := &net.Dialer{
		Timeout:   f.timeout,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ipStr, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(ipStr)
			if IsBlockedIP(ip) {
				return fmt.Errorf("%w: connect target %s", errSSRFBlocked, ipStr)
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// Fetch retrieves rawURL using conditional headers (If-None-Match / If-Modified-Since),
// blocking non-http(s) schemes and non-public IPs on connect and across redirects (max 5 hops),
// and rejecting responses larger than 10 MB.
func (f *SourceFetcher) Fetch(ctx context.Context, rawURL, etag, lastModified string) FetchResult {
	res, body := f.get(ctx, rawURL, etag, lastModified)
	if res.Err != nil || res.NotModified {
		return res
	}
	finalURL, err := url.Parse(res.FinalURL)
	if err != nil {
		res.Err = err
		return res
	}
	res.Hash, res.Format, res.ContentType, res.Err = HashSourceContent(res.ContentType, finalURL, body)
	return res
}

// Get reads a public https file with the same protection as Fetch and returns its content.
func (f *SourceFetcher) Get(ctx context.Context, rawURL string) ([]byte, error) {
	res, body := f.get(ctx, rawURL, "", "")
	if res.Err != nil {
		return nil, res.Err
	}
	if !strings.HasPrefix(res.FinalURL, "https://") {
		return nil, errors.New("the address must use https")
	}
	return body, nil
}

func (f *SourceFetcher) get(ctx context.Context, rawURL, etag, lastModified string) (FetchResult, []byte) {
	initialURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return FetchResult{Err: err}, nil
	}
	scheme := strings.ToLower(initialURL.Scheme)
	if (scheme != "http" && scheme != "https") || initialURL.User != nil || initialURL.Hostname() == "" {
		return FetchResult{Err: fmt.Errorf("%w: invalid source URL", errSSRFBlocked)}, nil
	}
	if _, err := f.lookupPublicIPs(ctx, initialURL.Hostname()); err != nil {
		return FetchResult{Err: err}, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, initialURL.String(), nil)
	if err != nil {
		return FetchResult{Err: err}, nil
	}
	req.Header.Set("User-Agent", SourceCheckUserAgent)
	if strings.TrimSpace(etag) != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if strings.TrimSpace(lastModified) != "" {
		req.Header.Set("If-Modified-Since", lastModified)
	}

	transport := &http.Transport{
		DialContext:           f.dialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   f.timeout,
		CheckRedirect: func(nextReq *http.Request, via []*http.Request) error {
			if len(via) > maxSourceRedirects {
				return errTooManyRedirects
			}
			s := strings.ToLower(nextReq.URL.Scheme)
			if (s != "http" && s != "https") || nextReq.URL.User != nil {
				return fmt.Errorf("%w: redirect scheme %q", errSSRFBlocked, nextReq.URL.Scheme)
			}
			if _, err := f.lookupPublicIPs(nextReq.Context(), nextReq.URL.Hostname()); err != nil {
				return err
			}
			nextReq.Header.Set("User-Agent", SourceCheckUserAgent)
			return nil
		},
	}

	// #nosec G704 -- SSRF-hardened DialContext, Control, and CheckRedirect verify public IPs and http/https schemes.
	resp, err := client.Do(req)
	if err != nil {
		return FetchResult{Err: err}, nil
	}
	defer resp.Body.Close()

	finalURL := resp.Request.URL
	moved := !IsSamePageRedirect(initialURL, finalURL)
	res := FetchResult{
		FinalURL:     finalURL.String(),
		Status:       resp.StatusCode,
		Moved:        moved,
		ETag:         strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
	}

	if resp.StatusCode == http.StatusNotModified {
		res.NotModified = true
		return res, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Err = fmt.Errorf("HTTP %d", resp.StatusCode)
		return res, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSourceBodyBytes+1))
	if err != nil {
		res.Err = err
		return res, nil
	}
	if len(body) > maxSourceBodyBytes {
		res.Err = errBodyTooLarge
		return res, nil
	}

	res.ContentType = resp.Header.Get("Content-Type")
	return res, body
}

type domainLimiter struct {
	mu      sync.Mutex
	delay   time.Duration
	now     func() time.Time
	lastReq map[string]time.Time
}

func newDomainLimiter(delay time.Duration) *domainLimiter {
	return &domainLimiter{
		delay:   delay,
		now:     time.Now,
		lastReq: make(map[string]time.Time),
	}
}

func (l *domainLimiter) wait(ctx context.Context, host string) error {
	if l.delay <= 0 {
		return nil
	}
	key := strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(host, ".")), "www.")
	l.mu.Lock()
	now := l.now()
	var waitDur time.Duration
	if last, ok := l.lastReq[key]; ok {
		if rem := last.Add(l.delay).Sub(now); rem > 0 {
			waitDur = rem
			l.lastReq[key] = last.Add(l.delay)
		} else {
			l.lastReq[key] = now
		}
	} else {
		l.lastReq[key] = now
	}
	l.mu.Unlock()

	if waitDur <= 0 {
		return nil
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// SourceCheckSummary summarizes one RunOnce pass across due source URLs.
type SourceCheckSummary struct {
	Skipped   bool
	Checked   int
	Unchanged int
	Changed   int
	Errors    int
}

// SourceChecker runs daily freshness checks for approved fact source URLs.
type SourceChecker struct {
	store    *db.Store
	fetcher  *SourceFetcher
	limiter  *domainLimiter
	interval time.Duration
}

// NewSourceChecker creates a SourceChecker with the default 3s per-domain rate limit and 24h cadence.
func NewSourceChecker(store *db.Store) *SourceChecker {
	return &SourceChecker{
		store:    store,
		fetcher:  NewSourceFetcher(),
		limiter:  newDomainLimiter(DefaultRateDelay),
		interval: DefaultCheckInterval,
	}
}

// SetRateDelay overrides the per-domain minimum delay (used in unit tests).
func (c *SourceChecker) SetRateDelay(d time.Duration) {
	c.limiter = newDomainLimiter(d)
}

// SetFetcher overrides the HTTP fetcher (used in unit tests).
func (c *SourceChecker) SetFetcher(f *SourceFetcher) {
	if f != nil {
		c.fetcher = f
	}
}

// Run runs source checks once on startup and then every 24 hours until ctx is canceled.
func (c *SourceChecker) Run(ctx context.Context) {
	run := func() {
		if _, err := c.RunOnce(ctx); err != nil {
			slog.ErrorContext(ctx, "authorityfacts: daily source check error", "err", err)
		}
	}
	run()
	ticker := time.NewTicker(c.interval)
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

type sourceTarget struct {
	normURL    string
	host       string
	rawURLs    []string
	townGeoids []string
}

// RunOnce acquires the Postgres advisory lock, checks every due URL referenced by >= 1 approved fact
// without holding any DB transaction across HTTP calls, and records results.
func (c *SourceChecker) RunOnce(ctx context.Context) (SourceCheckSummary, error) {
	var summary SourceCheckSummary

	conn, err := c.store.Pool().Acquire(ctx)
	if err != nil {
		return summary, fmt.Errorf("acquire connection for source check lock: %w", err)
	}
	defer conn.Release()

	lockQ := gen.New(conn)
	locked, err := lockQ.TryAuthoritySourceCheckLock(ctx)
	if err != nil {
		return summary, fmt.Errorf("try source check lock: %w", err)
	}
	if !locked {
		summary.Skipped = true
		return summary, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := lockQ.ReleaseAuthoritySourceCheckLock(unlockCtx); err != nil {
			slog.ErrorContext(unlockCtx, "authorityfacts: release source check lock", "err", err)
		}
	}()

	rows, err := c.store.Queries().ListApprovedFactSources(ctx)
	if err != nil {
		return summary, fmt.Errorf("list approved fact sources: %w", err)
	}
	if len(rows) == 0 {
		return summary, nil
	}

	targetsByNorm := make(map[string]*sourceTarget)
	rawSeenByNorm := make(map[string]map[string]bool)
	townSeenByNorm := make(map[string]map[string]bool)

	for _, r := range rows {
		norm, err := NormalizeSourceURL(r.SourceUrl)
		if err != nil {
			slog.WarnContext(ctx, "authorityfacts: invalid approved source url", "url", r.SourceUrl, "err", err)
			continue
		}
		t, ok := targetsByNorm[norm]
		if !ok {
			parsed, _ := url.Parse(norm)
			host := ""
			if parsed != nil {
				host = parsed.Hostname()
			}
			t = &sourceTarget{normURL: norm, host: host}
			targetsByNorm[norm] = t
			rawSeenByNorm[norm] = make(map[string]bool)
			townSeenByNorm[norm] = make(map[string]bool)
		}
		if !rawSeenByNorm[norm][r.SourceUrl] {
			rawSeenByNorm[norm][r.SourceUrl] = true
			t.rawURLs = append(t.rawURLs, r.SourceUrl)
		}
		if !townSeenByNorm[norm][r.TownGeoid] {
			townSeenByNorm[norm][r.TownGeoid] = true
			t.townGeoids = append(t.townGeoids, r.TownGeoid)
		}
	}
	if len(targetsByNorm) == 0 {
		return summary, nil
	}

	normURLs := make([]string, 0, len(targetsByNorm))
	for u := range targetsByNorm {
		normURLs = append(normURLs, u)
	}
	sort.Strings(normURLs)

	existingRows, err := c.store.Queries().ListAuthoritySourcesByURLs(ctx, normURLs)
	if err != nil {
		return summary, fmt.Errorf("list authority sources: %w", err)
	}
	existingByURL := make(map[string]gen.AuthoritySource, len(existingRows))
	for _, s := range existingRows {
		existingByURL[s.Url] = s
	}

	cutoff := time.Now().UTC().Add(-sourceCheckFreshWindow)
	for _, norm := range normURLs {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		prev, hasPrev := existingByURL[norm]
		if hasPrev && prev.LastCheckedAt.Valid && prev.LastCheckedAt.Time.After(cutoff) {
			continue
		}

		target := targetsByNorm[norm]
		if err := c.limiter.wait(ctx, target.host); err != nil {
			return summary, err
		}

		var prevETag, prevLastMod string
		if hasPrev && prev.Etag != nil {
			prevETag = *prev.Etag
		}
		if hasPrev && prev.LastModified != nil {
			prevLastMod = *prev.LastModified
		}

		res := c.fetcher.Fetch(ctx, norm, prevETag, prevLastMod)
		summary.Checked++

		if err := c.recordResult(ctx, target, hasPrev, prev, res, &summary); err != nil {
			slog.ErrorContext(ctx, "authorityfacts: record source check", "url", norm, "err", err)
		}
	}

	return summary, nil
}

func (c *SourceChecker) recordResult(ctx context.Context, target *sourceTarget, hasPrev bool, prev gen.AuthoritySource, res FetchResult, summary *SourceCheckSummary) error {
	if res.Err != nil {
		slog.WarnContext(ctx, "authorityfacts: source check failed", "url", target.normURL, "status", res.Status, "err", res.Err)
		summary.Errors++
		var statusPtr *int32
		if res.Status > 0 {
			st := int32(res.Status) // #nosec G115 -- HTTP status code
			statusPtr = &st
		}
		errText := truncSourceErr(res.Err)
		return c.store.WithTx(ctx, func(q *gen.Queries) error {
			src, err := q.RecordAuthoritySourceError(ctx, gen.RecordAuthoritySourceErrorParams{
				Url:        target.normURL,
				LastStatus: statusPtr,
				LastError:  &errText,
			})
			if err != nil {
				return err
			}
			if src.ErrorCount >= 3 {
				reason := fmt.Sprintf("Source check failed %d times: %s", src.ErrorCount, errText)
				return q.MarkAuthoritiesSourceChanged(ctx, gen.MarkAuthoritiesSourceChangedParams{
					TownGeoids: target.townGeoids,
					Reason:     reason,
				})
			}
			return nil
		})
	}

	status := int32(res.Status) // #nosec G115 -- HTTP status code
	etagPtr := nilIfEmpty(res.ETag)
	lastModPtr := nilIfEmpty(res.LastModified)

	// Redirect to a different host, path, or query marks every affected Authority "Source changed".
	if res.Moved {
		summary.Changed++
		var hashPtr *string
		if res.Hash != "" {
			hashPtr = &res.Hash
		} else if hasPrev {
			hashPtr = prev.ContentHash
		}
		ct := res.ContentType
		if ct == "" && hasPrev {
			ct = prev.ContentType
		}
		fmtVal := res.Format
		if fmtVal == "" && hasPrev {
			fmtVal = prev.Format
		}
		return c.store.WithTx(ctx, func(q *gen.Queries) error {
			if _, err := q.RecordAuthoritySourceChanged(ctx, gen.RecordAuthoritySourceChangedParams{
				Url:          target.normURL,
				Etag:         etagPtr,
				LastModified: lastModPtr,
				ContentHash:  hashPtr,
				ContentType:  ct,
				Format:       fmtVal,
				LastStatus:   &status,
			}); err != nil {
				return err
			}
			reason := fmt.Sprintf("Source redirected to %s", res.FinalURL)
			return q.MarkAuthoritiesSourceChanged(ctx, gen.MarkAuthoritiesSourceChangedParams{
				TownGeoids: target.townGeoids,
				Reason:     reason,
			})
		})
	}

	// 304 Not Modified or matching baseline hash: confirm facts and reset error_count.
	isBaseline := !hasPrev || prev.ContentHash == nil || *prev.ContentHash == ""
	if res.NotModified || isBaseline || res.Hash == *prev.ContentHash {
		summary.Unchanged++
		var hashPtr *string
		if res.Hash != "" {
			hashPtr = &res.Hash
		}
		return c.store.WithTx(ctx, func(q *gen.Queries) error {
			if _, err := q.RecordAuthoritySourceUnchanged(ctx, gen.RecordAuthoritySourceUnchangedParams{
				Url:          target.normURL,
				Etag:         etagPtr,
				LastModified: lastModPtr,
				ContentHash:  hashPtr,
				ContentType:  res.ContentType,
				Format:       res.Format,
				LastStatus:   &status,
			}); err != nil {
				return err
			}
			return q.ConfirmAuthorityFactsBySourceURLs(ctx, target.rawURLs)
		})
	}

	// Content hash changed on the same page.
	summary.Changed++
	hashVal := res.Hash
	return c.store.WithTx(ctx, func(q *gen.Queries) error {
		if _, err := q.RecordAuthoritySourceChanged(ctx, gen.RecordAuthoritySourceChangedParams{
			Url:          target.normURL,
			Etag:         etagPtr,
			LastModified: lastModPtr,
			ContentHash:  &hashVal,
			ContentType:  res.ContentType,
			Format:       res.Format,
			LastStatus:   &status,
		}); err != nil {
			return err
		}
		return q.MarkAuthoritiesSourceChanged(ctx, gen.MarkAuthoritiesSourceChangedParams{
			TownGeoids: target.townGeoids,
			Reason:     "Source content changed",
		})
	})
}

func nilIfEmpty(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func truncSourceErr(err error) string {
	s := strings.ToValidUTF8(err.Error(), "\uFFFD")
	if r := []rune(s); len(r) > maxStoredSourceError {
		return string(r[:maxStoredSourceError])
	}
	return s
}

func pgTimestampOrNil(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	t := ts.Time.UTC()
	return &t
}
