package authorityfacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type stubResolver struct {
	hosts map[string][]net.IPAddr
	err   error
}

func (r *stubResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if r.err != nil {
		return nil, r.err
	}
	if addrs, ok := r.hosts[strings.ToLower(host)]; ok {
		return addrs, nil
	}
	return nil, fmt.Errorf("no test DNS entry for %s", host)
}

func newTestFetcherForServers(hostTargets map[string]string, extraDNS map[string][]net.IPAddr) *SourceFetcher {
	hosts := make(map[string][]net.IPAddr)
	targetAddrByHostPort := make(map[string]string)
	for hostPort, srvAddr := range hostTargets {
		u, err := url.Parse("http://" + hostPort)
		if err == nil {
			h := strings.ToLower(u.Hostname())
			hosts[h] = []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}
			targetAddrByHostPort[strings.ToLower(hostPort)] = srvAddr
			if u.Port() == "" {
				targetAddrByHostPort[h+":80"] = srvAddr
				targetAddrByHostPort[h+":443"] = srvAddr
			}
		}
	}
	for k, v := range extraDNS {
		hosts[strings.ToLower(k)] = v
	}

	return &SourceFetcher{
		resolver: &stubResolver{hosts: hosts},
		timeout:  5 * time.Second,
		testDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			target, ok := targetAddrByHostPort[strings.ToLower(addr)]
			if !ok {
				return nil, fmt.Errorf("unexpected dial to %s", addr)
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, target)
		},
	}
}

func TestNormalizeSourceURLAndSamePageRedirect(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://WWW.Wellfleet-MA.gov/harbor#fees", "https://www.wellfleet-ma.gov/harbor"},
		{"HTTPS://Example.COM:443", "https://example.com/"},
		{"http://Example.COM:80/docs?a=1#top", "http://example.com/docs?a=1"},
		{"https://Example.COM:8443/docs/", "https://example.com:8443/docs/"},
	}
	for _, tc := range cases {
		got, err := NormalizeSourceURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeSourceURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "ftp://example.com/a", "https://user:pass@example.com/a", "file:///etc/passwd"} {
		if _, err := NormalizeSourceURL(bad); err == nil {
			t.Fatalf("NormalizeSourceURL(%q) succeeded, want error", bad)
		}
	}

	mustURL := func(s string) *url.URL {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	sameCases := [][2]string{
		{"http://town.gov/harbor", "https://town.gov/harbor"},
		{"https://town.gov/harbor", "https://town.gov/harbor/"},
		{"http://town.gov", "https://town.gov/"},
		{"http://town.gov:80/harbor", "https://town.gov:443/harbor/"},
	}
	for _, pair := range sameCases {
		if !IsSamePageRedirect(mustURL(pair[0]), mustURL(pair[1])) {
			t.Fatalf("expected same-page redirect for %s -> %s", pair[0], pair[1])
		}
	}
	movedCases := [][2]string{
		{"https://town.gov/harbor", "https://town.gov/new-harbor"},
		{"https://town.gov/harbor", "https://www.town.gov/harbor"},
		{"https://town.gov/harbor", "https://other.gov/harbor"},
		{"https://town.gov/harbor?v=1", "https://town.gov/harbor?v=2"},
	}
	for _, pair := range movedCases {
		if IsSamePageRedirect(mustURL(pair[0]), mustURL(pair[1])) {
			t.Fatalf("expected moved redirect for %s -> %s", pair[0], pair[1])
		}
	}
}

func TestExtractHTMLVisibleTextAndHashing(t *testing.T) {
	htmlA := []byte(`<!doctype html>
<html>
<head><title>Ignored Head Title</title><meta name="x" content="1"><style>.a{color:red}</style></head>
<body>
  <!-- comment ignored -->
  <script>console.log("dynamic-nonce-123");</script>
  <style>.b{display:none}</style>
  <noscript>Enable JS</noscript>
  <template><div>Hidden template</div></template>
  <svg><text>SVG text</text></svg>
  <main>
    <h1>Harbor   Fees</h1>
    <p>Mooring fee is $10/ft.</p>
  </main>
</body>
</html>`)
	htmlSameVisible := []byte(`<html><head><title>Changed Head</title></head><body>
<script>var build = "999";</script>
<main><h1>Harbor Fees</h1><p>Mooring   fee   is   $10/ft.</p></main>
</body></html>`)
	htmlChangedVisible := []byte(`<html><body><main><h1>Harbor Fees</h1><p>Mooring fee is $12/ft.</p></main></body></html>`)

	hashA, fmtA, _, err := HashSourceContent("text/html; charset=utf-8", nil, htmlA)
	if err != nil || fmtA != SourceFormatHTML {
		t.Fatalf("HashSourceContent(A) = (%q, %q, %v)", hashA, fmtA, err)
	}
	hashSame, fmtSame, _, err := HashSourceContent("text/html", nil, htmlSameVisible)
	if err != nil || fmtSame != SourceFormatHTML || hashSame != hashA {
		t.Fatalf("noise-only HTML changed hash: got %q want %q (%v)", hashSame, hashA, err)
	}
	hashChanged, _, _, err := HashSourceContent("text/html", nil, htmlChangedVisible)
	if err != nil || hashChanged == hashA {
		t.Fatalf("changed visible HTML did not change hash (%v)", err)
	}

	pdfA := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	pdfB := []byte("%PDF-1.4\n1 0 obj\n<< /Changed true >>\nendobj\n")
	pdfHashA, pdfFmt, _, err := HashSourceContent("application/pdf", nil, pdfA)
	if err != nil || pdfFmt != SourceFormatPDF {
		t.Fatalf("HashSourceContent(pdfA) = (%q, %q, %v)", pdfHashA, pdfFmt, err)
	}
	pdfHashB, _, _, err := HashSourceContent("application/pdf", nil, pdfB)
	if err != nil || pdfHashB == pdfHashA {
		t.Fatalf("changed PDF bytes did not change hash")
	}
}

func TestSSRFBlockingAndBodyLimit(t *testing.T) {
	ctx := context.Background()
	defaultFetcher := NewSourceFetcher()

	for _, pubIP := range []string{"93.184.216.34", "1.1.1.1", "8.8.8.8", "2606:2800:220:1:248:1893:25c8:1946"} {
		if IsBlockedIP(net.ParseIP(pubIP)) {
			t.Fatalf("IsBlockedIP(%s) = true, want false", pubIP)
		}
	}

	blockedURLs := []string{
		"http://127.0.0.1:8080/x",
		"http://[::1]:8080/x",
		"http://localhost/x",
		"http://sub.localhost/x",
		"http://10.0.0.1/x",
		"http://172.16.0.1/x",
		"http://192.168.1.1/x",
		"http://169.254.169.254/latest/meta-data/",
		"http://[fe80::1]/x",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://100.64.0.1/x",
		"http://224.0.0.1/x",
		"http://0.0.0.0/x",
		"http://[::ffff:127.0.0.1]/x",
		"http://[::ffff:169.254.169.254]/x",
		"http://[::ffff:10.0.0.1]/x",
		"ftp://example.com/file",
		"file:///etc/passwd",
		"https://user:pass@example.com/",
	}
	for _, raw := range blockedURLs {
		res := defaultFetcher.Fetch(ctx, raw, "", "")
		if res.Err == nil || !errors.Is(res.Err, errSSRFBlocked) {
			t.Fatalf("Fetch(%q): got err=%v, want errSSRFBlocked", raw, res.Err)
		}
	}

	// Split-DNS response containing one public IP and one loopback IP must be blocked before dialing.
	splitFetcher := &SourceFetcher{
		resolver: &stubResolver{hosts: map[string][]net.IPAddr{
			"split.example": {
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("127.0.0.1")},
			},
		}},
		timeout: 5 * time.Second,
	}
	if res := splitFetcher.Fetch(ctx, "http://split.example/harbor", "", ""); !errors.Is(res.Err, errSSRFBlocked) {
		t.Fatalf("split DNS: got %v, want errSSRFBlocked", res.Err)
	}

	// Redirect SSRF, redirect hop cap, User-Agent, and 10 MB body limit against real httptest.Server.
	var redirectTarget string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != SourceCheckUserAgent {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/redirect-ssrf":
			http.Redirect(w, r, redirectTarget, http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/too-big":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(bytes.Repeat([]byte("a"), maxSourceBodyBytes+1))
		case "/exact-limit":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(bytes.Repeat([]byte("a"), maxSourceBodyBytes))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<p>ok</p>"))
		}
	}))
	defer srv.Close()

	srvHostPort := strings.TrimPrefix(srv.URL, "http://")
	port := strings.Split(srvHostPort, ":")[1]
	fetcher := newTestFetcherForServers(
		map[string]string{"town.example:" + port: srvHostPort},
		map[string][]net.IPAddr{"evil.example": {{IP: net.ParseIP("10.0.0.1")}}},
	)

	for _, target := range []string{
		"http://127.0.0.1:" + port + "/",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::ffff:169.254.169.254]/",
		"http://[fd00:ec2::254]/",
		"http://100.64.0.1/",
		"http://evil.example/harbor",
		"file:///etc/passwd",
	} {
		redirectTarget = target
		res := fetcher.Fetch(ctx, "http://town.example:"+port+"/redirect-ssrf", "", "")
		if res.Err == nil || !errors.Is(res.Err, errSSRFBlocked) {
			t.Fatalf("redirect to %q: got err=%v, want errSSRFBlocked", target, res.Err)
		}
	}

	// Exceeding max 5 redirect hops fails.
	if res := fetcher.Fetch(ctx, "http://town.example:"+port+"/loop", "", ""); !errors.Is(res.Err, errTooManyRedirects) {
		t.Fatalf("redirect loop: got %v, want errTooManyRedirects", res.Err)
	}

	// Body > 10 MB fails; exact 10 MB succeeds.
	if res := fetcher.Fetch(ctx, "http://town.example:"+port+"/too-big", "", ""); !errors.Is(res.Err, errBodyTooLarge) {
		t.Fatalf("too-big: got %v, want errBodyTooLarge", res.Err)
	}
	if res := fetcher.Fetch(ctx, "http://town.example:"+port+"/exact-limit", "", ""); res.Err != nil || res.Status != 200 {
		t.Fatalf("exact-limit: got status=%d err=%v", res.Status, res.Err)
	}
}

func TestPerDomainRateLimiter(t *testing.T) {
	ctx := context.Background()
	lim := newDomainLimiter(150 * time.Millisecond)

	start := time.Now()
	if err := lim.wait(ctx, "www.town.example"); err != nil {
		t.Fatal(err)
	}
	if err := lim.wait(ctx, "town.example"); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed < 130*time.Millisecond {
		t.Fatalf("second request to same domain waited only %v, want >= 130ms", elapsed)
	}

	// Different domain should not wait for town.example's cooldown.
	startOther := time.Now()
	if err := lim.wait(ctx, "other.example"); err != nil {
		t.Fatal(err)
	}
	if time.Since(startOther) > 50*time.Millisecond {
		t.Fatalf("different domain unexpectedly waited %v", time.Since(startOther))
	}
}

func TestSourceCheckerLifecycleAndQueueOrdering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	const poly = `ST_Multi(ST_GeomFromText('POLYGON((-70.1 41.9,-70.0 41.9,-70.0 42.0,-70.1 42.0,-70.1 41.9))', 4326))`
	if _, err := superPool.Exec(ctx, `
		INSERT INTO towns (geoid, name, state, suggested_slug, coastal, hidden, geom, display_geom) VALUES
		('2500174385', 'Wellfleet', 'MA', 'wellfleet-ma', true, false, `+poly+`, `+poly+`),
		('2500112995', 'Chatham', 'MA', 'chatham-ma', true, false, `+poly+`, `+poly+`),
		('2502782000', 'Worcester', 'MA', 'worcester-ma', false, false, `+poly+`, `+poly+`)
	`); err != nil {
		t.Fatal(err)
	}

	var keyID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO tracker_api_keys (name, scope, token_hash, hint, created_by_name)
		VALUES ('Research bot', 'research', $1, '9999', 'ops@harbor.app')
		RETURNING id`, strings.Repeat("f", 64)).Scan(&keyID); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := NewService(store)

	// Configurable mock HTTP server serving HTML, PDF, redirects, 304, and failures.
	var mu sync.Mutex
	htmlBody := `<html><head><title>V1</title></head><body><script>var s=1;</script><p>Mooring fee $100</p></body></html>`
	htmlETag := `"html-v1"`
	htmlLastMod := "Mon, 01 Dec 2026 00:00:00 GMT"
	return304 := false
	pdfBytes := []byte("%PDF-1.4\nv1\n")
	redirectMode := "same-page" // "same-page" | "moved"
	failMode := false
	var sawCondHeaders bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/harbor":
			if return304 && r.Header.Get("If-None-Match") == htmlETag && r.Header.Get("If-Modified-Since") == htmlLastMod {
				sawCondHeaders = true
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("ETag", htmlETag)
			w.Header().Set("Last-Modified", htmlLastMod)
			_, _ = w.Write([]byte(htmlBody))
		case "/fees.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(pdfBytes)
		case "/redir":
			if redirectMode == "same-page" {
				http.Redirect(w, r, "/redir/", http.StatusMovedPermanently)
			} else {
				http.Redirect(w, r, "/new-page", http.StatusFound)
			}
		case "/redir/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body><p>Same page</p></body></html>"))
		case "/new-page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body><p>Moved page</p></body></html>"))
		case "/flaky":
			if failMode {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body><p>Recovered</p></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvHostPort := strings.TrimPrefix(srv.URL, "http://")
	port := strings.Split(srvHostPort, ":")[1]
	baseHost := "town.example:" + port

	// Seed approved facts across Wellfleet, Chatham, and Worcester (with case/fragment variations on /harbor).
	var wellfleetHarborFactID, chathamHarborFactID, worcesterPDFFactID, worcesterRedirFactID, chathamFlakyFactID uuid.UUID
	insertApproved := func(geoid, fieldKey, val, srcURL string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO authority_facts (
				town_geoid, field_key, value, qualifiers, qualifier_key,
				source_url, source_kind, quote, state
			) VALUES ($1, $2, $3::jsonb, '{}'::jsonb, '', $4, 'official', 'Quote', 'approved')
			RETURNING id`, geoid, fieldKey, val, srcURL).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wellfleetHarborFactID = insertApproved("2500174385", "office.hours", `"8am-4pm"`, "http://"+baseHost+"/harbor")
	chathamHarborFactID = insertApproved("2500112995", "office.hours", `"9am-5pm"`, "HTTP://TOWN.EXAMPLE:"+port+"/harbor#top")
	worcesterPDFFactID = insertApproved("2502782000", "links.forms", `"http://`+baseHost+`/fees.pdf"`, "http://"+baseHost+"/fees.pdf")
	worcesterRedirFactID = insertApproved("2502782000", "office.harbor_page", `"http://`+baseHost+`/redir"`, "http://"+baseHost+"/redir")
	chathamFlakyFactID = insertApproved("2500112995", "moorings.how_to_get", `"Apply"`, "http://"+baseHost+"/flaky")
	_ = worcesterRedirFactID

	checker := NewSourceChecker(store)
	if checker.limiter.delay != DefaultRateDelay || DefaultRateDelay != 3*time.Second {
		t.Fatalf("default rate delay = %v, want 3s", checker.limiter.delay)
	}
	checker.SetRateDelay(0)
	checker.SetFetcher(newTestFetcherForServers(map[string]string{baseHost: srvHostPort}, nil))

	// 1. Advisory lock skips when held by another connection.
	lockConn, err := appPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var gotLock bool
	if err := lockConn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('authority_source_checker', 0))`).Scan(&gotLock); err != nil || !gotLock {
		t.Fatalf("acquire external advisory lock: %v %v", gotLock, err)
	}
	sum, err := checker.RunOnce(ctx)
	if err != nil || !sum.Skipped {
		t.Fatalf("expected skipped when lock held: sum=%+v err=%v", sum, err)
	}
	if _, err := lockConn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended('authority_source_checker', 0))`); err != nil {
		t.Fatal(err)
	}
	lockConn.Release()

	// 2. First check (baseline): records baseline hashes, confirms all approved facts, sets NO Source changed.
	sum, err = checker.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce baseline: %v", err)
	}
	if sum.Checked != 4 || sum.Unchanged != 4 || sum.Changed != 0 || sum.Errors != 0 {
		t.Fatalf("baseline summary = %+v, want Checked=4 Unchanged=4", sum)
	}
	for _, fid := range []uuid.UUID{wellfleetHarborFactID, chathamHarborFactID, worcesterPDFFactID, chathamFlakyFactID} {
		var confirmed bool
		if err := superPool.QueryRow(ctx, `SELECT last_confirmed_at IS NOT NULL FROM authority_facts WHERE id = $1`, fid).Scan(&confirmed); err != nil || !confirmed {
			t.Fatalf("fact %s not confirmed on baseline (%v)", fid, err)
		}
	}
	var changedCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM authority_research_state WHERE source_changed_at IS NOT NULL`).Scan(&changedCount); err != nil || changedCount != 0 {
		t.Fatalf("changedCount = %d (%v), want 0", changedCount, err)
	}

	// Re-running within 23h does nothing.
	sum, err = checker.RunOnce(ctx)
	if err != nil || sum.Checked != 0 {
		t.Fatalf("immediate re-run checked %d (%v), want 0", sum.Checked, err)
	}

	// Advance last_checked_at by 24h and verify:
	// - /harbor returns 304 Not Modified (with If-None-Match & If-Modified-Since)
	// - /redir same-page redirect (/redir -> /redir/) stays unchanged
	// - /flaky fails (day 1) -> error_count = 1, NOT Source changed.
	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours'`); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE authority_facts SET last_confirmed_at = now() - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	return304 = true
	failMode = true
	mu.Unlock()

	sum, err = checker.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce day 2: %v", err)
	}
	if !sawCondHeaders || sum.Unchanged != 3 || sum.Errors != 1 || sum.Changed != 0 {
		t.Fatalf("day 2 summary = %+v sawCondHeaders=%v", sum, sawCondHeaders)
	}
	var errCnt int
	if err := superPool.QueryRow(ctx, `SELECT error_count FROM authority_sources WHERE url = $1`, "http://"+baseHost+"/flaky").Scan(&errCnt); err != nil || errCnt != 1 {
		t.Fatalf("flaky error_count = %d (%v), want 1", errCnt, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM authority_research_state WHERE source_changed_at IS NOT NULL`).Scan(&changedCount); err != nil || changedCount != 0 {
		t.Fatalf("1 failure must not queue Authority: changedCount=%d", changedCount)
	}
	// Verify both Wellfleet and Chatham /harbor facts got refreshed last_confirmed_at via 304.
	for _, fid := range []uuid.UUID{wellfleetHarborFactID, chathamHarborFactID} {
		var recent bool
		if err := superPool.QueryRow(ctx, `SELECT last_confirmed_at > now() - interval '1 minute' FROM authority_facts WHERE id = $1`, fid).Scan(&recent); err != nil || !recent {
			t.Fatalf("fact %s not re-confirmed on 304 (%v)", fid, err)
		}
	}

	// Noise-only HTML change (<script>/<style>/<head>/whitespace) keeps hash unchanged.
	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours' WHERE url = $1`, "http://"+baseHost+"/harbor"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	return304 = false
	htmlBody = `<html><head><title>V2</title></head><body><script>var s=999;</script><style>.x{color:blue}</style><p>Mooring   fee  $100</p></body></html>`
	mu.Unlock()
	sum, err = checker.RunOnce(ctx)
	if err != nil || sum.Checked != 1 || sum.Unchanged != 1 || sum.Changed != 0 {
		t.Fatalf("noise-only HTML check = %+v (%v)", sum, err)
	}

	// Same-day direct error call does NOT increment error_count (23h dedup).
	q := db.NewStore(appPool).Queries()
	status503 := int32(503)
	errMsg := "HTTP 503"
	srcRow, err := q.RecordAuthoritySourceError(ctx, gen.RecordAuthoritySourceErrorParams{Url: "http://" + baseHost + "/flaky", LastStatus: &status503, LastError: &errMsg})
	if err != nil || srcRow.ErrorCount != 1 {
		t.Fatalf("same-day error dedup: count=%d err=%v, want 1", srcRow.ErrorCount, err)
	}

	// Day 2 & Day 3 errors on /flaky -> error_count=2 does NOT queue; error_count=3 DOES mark Chatham "Source changed"!
	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours' WHERE url = $1`, "http://"+baseHost+"/flaky"); err != nil {
		t.Fatal(err)
	}
	if _, err := checker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM authority_research_state WHERE town_geoid = '2500112995' AND source_changed_at IS NOT NULL`).Scan(&changedCount); err != nil || changedCount != 0 {
		t.Fatalf("2 failures must not queue Chatham: %d", changedCount)
	}

	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours' WHERE url = $1`, "http://"+baseHost+"/flaky"); err != nil {
		t.Fatal(err)
	}
	if _, err := checker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM authority_research_state WHERE town_geoid = '2500112995' AND source_changed_at IS NOT NULL`).Scan(&changedCount); err != nil || changedCount != 1 {
		t.Fatalf("3 failures must mark Chatham Source changed: %d", changedCount)
	}

	// Recovery on /flaky resets error_count = 0.
	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours' WHERE url = $1`, "http://"+baseHost+"/flaky"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	failMode = false
	mu.Unlock()
	if _, err := checker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT error_count FROM authority_sources WHERE url = $1`, "http://"+baseHost+"/flaky").Scan(&errCnt); err != nil || errCnt != 0 {
		t.Fatalf("recovered error_count = %d (%v), want 0", errCnt, err)
	}

	// Clear research state, then test PDF byte change & redirect to different path on Worcester (inland town),
	// and verify Worcester jumps to #1 in the research queue ahead of coastal MA towns!
	if _, err := superPool.Exec(ctx, `DELETE FROM authority_research_state`); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE authority_sources SET last_checked_at = now() - interval '24 hours' WHERE url IN ($1, $2)`,
		"http://"+baseHost+"/fees.pdf", "http://"+baseHost+"/redir"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	pdfBytes = []byte("%PDF-1.4\nv2\n")
	redirectMode = "moved"
	mu.Unlock()
	sum, err = checker.RunOnce(ctx)
	if err != nil || sum.Changed != 2 {
		t.Fatalf("PDF + moved redirect summary = %+v (%v), want Changed=2", sum, err)
	}

	queue, err := svc.ListResearchQueue(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if queue[0].Slug != "worcester-ma" || !queue[0].SourceChanged {
		t.Fatalf("expected worcester-ma first with SourceChanged=true, got %+v", queue[0])
	}

	// Submit research for Worcester -> clears source_changed_at and research_requested_at.
	if _, err := svc.SubmitResearch(ctx, Actor{Name: "Research bot", KeyID: keyID}, "worcester-ma", ResearchSubmissionInput{
		Notes: "Refreshed after source change.",
	}); err != nil {
		t.Fatalf("SubmitResearch: %v", err)
	}
	var stateRowCount int
	if err := superPool.QueryRow(ctx, `
		SELECT count(*) FROM authority_research_state
		WHERE town_geoid = '2502782000' AND (source_changed_at IS NOT NULL OR research_requested_at IS NOT NULL)`).Scan(&stateRowCount); err != nil || stateRowCount != 0 {
		t.Fatalf("SubmitResearch did not clear authority_research_state: count=%d err=%v", stateRowCount, err)
	}

	// Verify >30 days ago ordering: make Wellfleet researched 35 days ago, Chatham researched 5 days ago -> Wellfleet precedes Chatham.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO authority_research_submissions (town_geoid, api_key_id, actor_name, submitted_at) VALUES
		('2500174385', $1, 'bot', now() - interval '35 days'),
		('2500112995', $1, 'bot', now() - interval '5 days')`, keyID); err != nil {
		t.Fatal(err)
	}
	queue, err = svc.ListResearchQueue(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if queue[0].Slug != "wellfleet-ma" || queue[1].Slug != "chatham-ma" || queue[2].Slug != "worcester-ma" {
		t.Fatalf("unexpected >30d queue order: %+v", queue)
	}
}
