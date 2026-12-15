package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// captureMailer records the most recent email (for token links) plus the full history (so
// tests can assert transactional mail to a given recipient).
type captureMailer struct {
	mu     sync.Mutex
	last   auth.Email
	sent   []auth.Email
	failTo map[string]error
	onSend func(auth.Email)
	// wait, when set, waits for the email work that runs after a commit (the vessel
	// conversation emails) before a read, so a test sees every email the request started.
	wait func()
}

func (m *captureMailer) setFailTo(addr string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failTo == nil {
		m.failTo = map[string]error{}
	}
	if err == nil {
		delete(m.failTo, addr)
		return
	}
	m.failTo[addr] = err
}

func (m *captureMailer) setOnSend(fn func(auth.Email)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSend = fn
}

func (m *captureMailer) settle() {
	if m.wait != nil {
		m.wait()
	}
}

func (m *captureMailer) Send(_ context.Context, e auth.Email) (string, error) {
	m.mu.Lock()
	if err := m.failTo[e.To]; err != nil {
		m.mu.Unlock()
		return "", err
	}
	onSend := m.onSend
	m.last = e
	m.sent = append(m.sent, e)
	m.mu.Unlock()
	if onSend != nil {
		onSend(e)
	}
	return "", nil
}

// to returns every captured email addressed to a recipient (in send order).
func (m *captureMailer) to(addr string) []auth.Email {
	m.settle()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.Email
	for _, e := range m.sent {
		if e.To == addr {
			out = append(out, e)
		}
	}
	return out
}
func (m *captureMailer) token() string {
	m.settle()
	m.mu.Lock()
	defer m.mu.Unlock()
	body := m.last.TextBody
	_, after, ok := strings.Cut(body, "token=")
	if !ok {
		return ""
	}
	rest := after
	if j := strings.IndexAny(rest, " \n\t"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

type env struct {
	server   *api.Server
	addr     string
	mailer   *captureMailer
	authsvc  *auth.Service
	store    *db.Store
	tenantA  uuid.UUID    // slug ptown
	handler  http.Handler // the router, for tests that walk its routes
	superDSN string       // superuser DSN for direct row setup/asserts (bypasses RLS)
}

func setupAPI(t *testing.T, configure ...func(*api.Server)) *env {
	t.Helper()
	return setupAPIOn(t, "", configure...)
}

// setupAPIOn is setupAPI with a configured PLATFORM_HOST. With "", the link base is the
// request base.
//
// It makes the test parallel. A test has its own database and its own server, and it waits on
// the database most of the time, so the tests of this package run together. A test that
// changes state of the whole process (the output of the log package, slog.SetDefault, the
// environment) must not run with others: it must not call this function or setupMapAPI. See
// setupMapAPISerial.
func setupAPIOn(t *testing.T, platformHost string, configure ...func(*api.Server)) *env {
	t.Helper()
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var tenantA uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO tenants (slug,name) VALUES ('glou','Gloucester')`,
		// The super-admin is now a global identity with is_platform_admin=true (folds the old
		// platform_admins row). No password yet — claimed via the apex set-password flow.
		`WITH i AS (INSERT INTO identities (is_platform_admin,status) VALUES (true,'active') RETURNING id)
		 INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'ops@harbor.app',true FROM i`,
		// Built-in Mooring permit type for these post-migration test tenants (the migration
		// seeds it only for tenants present at migrate time; mirrors platform.Create). The GL
		// code is a registry entry first (0061), referenced by id.
		`INSERT INTO gl_codes (tenant_id, code, description)
		 SELECT id, '4000-MOORING', 'Mooring fees' FROM tenants
		 ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO NOTHING`,
		`INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 SELECT t.id, 'Mooring permit', 'mooring-permit', '', 0, g.id, true, 'seasonal', 'mooring'
		 FROM tenants t JOIN gl_codes g ON g.tenant_id = t.id AND g.code = '4000-MOORING'`,
	} {
		if _, err := superPool.Exec(ctx, stmt); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	sqlDB, err := sql.Open("pgx", testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store := db.NewStore(appPool)
	mailer := &captureMailer{}
	link := func(base, path, raw string) string { return base + path + "?token=" + raw }
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, mailer, link, func(slug string) string { return "http://harbor.app/" + slug })
	authsvc.SetSessionInvalidator(func(id uuid.UUID) error {
		return auth.InvalidateSessions(context.Background(), sessions, id.String())
	})
	authsvc.SetTwoFactorKey(bytes.Repeat([]byte{9}, 32), "PierKeeper (Test)")
	// Passkeys (#633) as on a Railway deployment: RP ID harbor.app, origin https://harbor.app.
	if err := authsvc.SetPasskeys("harbor.app", true, "PierKeeper (Test)"); err != nil {
		t.Fatal(err)
	}
	server := api.NewServer(store, authsvc, sessions, spatial.NewService(store), applications.NewService(store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store)), platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store)), permits.NewService(store), billing.NewService(store), vessels.NewService(store), profile.NewService(store), testIngestService(t, store), testDocumentsService(t, store), finance.NewService(store, finance.NewFakeProvider()), "test-webhook-secret", "stripe-test-secret")
	api.SuperUsersSignInStrong(server)
	for _, apply := range configure {
		apply(server)
	}
	resolver := tenancy.NewPathResolver(api.NewLookup(store), 0)
	handler := api.NewRouter(server, resolver, sessions, store, nil, "", platformHost)

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return &env{server: server, addr: ts.Listener.Addr().String(), mailer: mailer, authsvc: authsvc, store: store, tenantA: tenantA, superDSN: superDSN, handler: handler}
}

// client routes all requests to the test server while preserving the URL's Host,
// giving real per-host cookie isolation.
type client struct {
	t    *testing.T
	base string
	http *http.Client
	csrf string
	hdr  map[string]string // extra headers on every request (a guest's X-Purchase-Token)
}

// header sets a header on every later request; an empty value removes it.
func (c *client) header(k, v string) {
	if c.hdr == nil {
		c.hdr = map[string]string{}
	}
	if v == "" {
		delete(c.hdr, k)
		return
	}
	c.hdr[k] = v
}

func (c *client) extra(req *http.Request) {
	for k, v := range c.hdr {
		req.Header.Set(k, v)
	}
}

// client routes all requests to the test server. `town` is a municipality's slug ("" for the
// platform root); every request goes to ONE host, http://harbor.app/<town>, as in production.
// Each client has its own cookie jar, so two clients are two browsers.
func (e *env) client(t *testing.T, town string) *client {
	jar, _ := cookiejar.New(nil)
	addr := e.addr
	hc := &http.Client{
		Jar: jar,
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		}},
	}
	base := "http://harbor.app"
	if town != "" {
		base += "/" + town
	}
	return &client{t: t, base: base, http: hc}
}

func (c *client) get(path string) *http.Response {
	req, _ := http.NewRequest(http.MethodGet, c.base+path, nil)
	c.extra(req)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func (c *client) post(path string, body any) *http.Response {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(http.MethodPost, c.base+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	c.extra(req)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func (c *client) ensureCSRF() {
	resp := c.get("/api/v1/auth/csrf")
	defer resp.Body.Close()
	var b struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&b)
	c.csrf = b.Token
}

func obj(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestAuthLoginLimitsAcrossHosts(t *testing.T) {
	e := setupAPI(t)
	c := e.client(t, "ptown")
	c.ensureCSRF()
	const email = "host-limit@example.test"
	r := c.post("/api/v1/auth/register", obj("email", email, "password", "validpassword12"))
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	for attempt := range 6 {
		host := "ptown"
		if attempt%2 == 0 {
			host = ""
		}
		// A fresh cookie or a different municipal host cannot reset the identity's limit.
		client := e.client(t, host)
		client.ensureCSRF()
		password := "wrong"
		if attempt == 5 {
			password = "validpassword12"
		}
		r = client.post("/api/v1/auth/login", obj("email", email, "password", password))
		r.Body.Close()
		if r.StatusCode != 401 {
			t.Fatalf("attempt %d at %s: %d", attempt+1, host, r.StatusCode)
		}
		me := client.get("/api/v1/auth/me")
		me.Body.Close()
		if me.StatusCode != 401 {
			t.Fatalf("denied attempt authenticated the client: %d", me.StatusCode)
		}
	}
}

// A lock is recorded only in the Logbook of a municipality where the person belongs
// (201 CMR 17.04(4), #10). At a municipality the person does not belong to, nothing is
// written: it would tell that town's staff that the email has an account somewhere else. At
// the root (no town in the path), the lock goes to each town where the person is a member, and
// the compliance monitoring counts it.
// addTownRecord gives an existing account a record in a second town, the way a first application
// or purchase there does. Sign-up cannot do it: it never reuses an existing account.
func addTownRecord(t *testing.T, pool *pgxpool.Pool, email, slug string) {
	t.Helper()
	tag, err := pool.Exec(context.Background(),
		`INSERT INTO users (tenant_id, identity_id, email, role)
		 SELECT t.id, ie.identity_id, ie.email, 'user' FROM tenants t, identity_emails ie WHERE t.slug = $2 AND ie.email = $1`,
		email, slug)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("add a record for %s in %s: %v (%d rows)", email, slug, err, tag.RowsAffected())
	}
}

func TestLockoutRecordedOnlyWhereThePersonBelongs(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	lockRows := func() map[string]int {
		t.Helper()
		return feedRowsBySlug(t, pool, "person.locked_out")
	}
	lockAt := func(host, email string) {
		t.Helper()
		for attempt := 1; attempt <= 5; attempt++ {
			c := e.client(t, host)
			c.ensureCSRF()
			r := c.post("/api/v1/auth/login", obj("email", email, "password", "wrong"))
			r.Body.Close()
			if r.StatusCode != 401 {
				t.Fatalf("%s attempt %d: %d", host, attempt, r.StatusCode)
			}
		}
	}
	register := func(host, email string) {
		t.Helper()
		c := e.client(t, host)
		c.ensureCSRF()
		r := c.post("/api/v1/auth/register", obj("email", email, "password", "validpassword12"))
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("register %s at %s: %d", email, host, r.StatusCode)
		}
		// Sign-up makes no town record. A first application or purchase makes it.
		addTownRecord(t, pool, email, host)
	}
	// monthLocks is the lock count of the compliance monitoring for each town, and the
	// platform total, which counts each lock once.
	window := func() (time.Time, time.Time) { now := time.Now(); return now.Add(-time.Hour), now.Add(time.Hour) }
	monthLocks := func() (map[string]int32, int) {
		t.Helper()
		from, to := window()
		per := map[string]int32{}
		for _, slug := range []string{"ptown", "glou"} {
			var tid uuid.UUID
			if err := pool.QueryRow(ctx, `SELECT id FROM tenants WHERE slug = $1`, slug).Scan(&tid); err != nil {
				t.Fatal(err)
			}
			err := e.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
				c, err := q.MonitoringMonthCounts(ctx, gen.MonitoringMonthCountsParams{
					FromAt: pgtype.Timestamptz{Time: from, Valid: true},
					ToAt:   pgtype.Timestamptz{Time: to, Valid: true},
				})
				per[slug] = c.Locks
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		total, err := compliance.NewService(e.store, nil, nil, "").PlatformLocks(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		return per, total
	}

	register("ptown", "other-town-lock@example.test")
	lockAt("glou", "other-town-lock@example.test")
	if got := lockRows(); len(got) != 0 {
		t.Fatalf("a lock away from the person's municipality was recorded: %v", got)
	}

	register("ptown", "home-lock@example.test")
	lockAt("ptown", "home-lock@example.test")
	if got := lockRows(); len(got) != 1 || got["ptown"] != 1 {
		t.Fatalf("lock rows: %v, want one at ptown", got)
	}

	// At the root, the lock goes to each town where the person is a member.
	before, beforeTotal := monthLocks()
	register("ptown", "root-lock@example.test")
	addTownRecord(t, pool, "root-lock@example.test", "glou")
	lockAt("", "root-lock@example.test")
	if got := lockRows(); len(got) != 2 || got["ptown"] != 2 || got["glou"] != 1 {
		t.Fatalf("lock rows after a lock at the root: %v, want ptown 2 and glou 1", got)
	}
	// Each town counts the lock, and the platform total counts it once.
	after, afterTotal := monthLocks()
	if after["ptown"] != before["ptown"]+1 || after["glou"] != before["glou"]+1 {
		t.Fatalf("town lock counts: before %v, after %v; want one more in each town", before, after)
	}
	if afterTotal != beforeTotal+1 {
		t.Fatalf("platform lock total: %d, want %d", afterTotal, beforeTotal+1)
	}

	// A platform admin with no membership: a lock at the root writes no town feed.
	if _, err := pool.Exec(ctx, `UPDATE identities SET password_hash = $1 WHERE id = (SELECT identity_id FROM identity_emails WHERE email = 'ops@harbor.app')`, mustHash(t, "validpassword12")); err != nil {
		t.Fatal(err)
	}
	lockAt("", "ops@harbor.app")
	if got := lockRows(); got["ptown"] != 2 || got["glou"] != 1 {
		t.Fatalf("a lock of a platform admin with no membership was recorded: %v", got)
	}
}

// A sign-in at the root (no town in the path) goes to the Logbook of each town where the
// person is a member. A platform admin with no membership writes no town feed.
func TestRootSignInRecordedInEachMemberTown(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	const email = "two-towns@example.test"
	{
		c := e.client(t, "ptown")
		c.ensureCSRF()
		r := c.post("/api/v1/auth/register", obj("email", email, "password", "validpassword12"))
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("register at ptown: %d", r.StatusCode)
		}
	}
	addTownRecord(t, pool, email, "ptown")
	addTownRecord(t, pool, email, "glou")
	before := feedRowsBySlug(t, pool, "person.signed_in")

	c := e.client(t, "")
	c.ensureCSRF()
	r := c.post("/api/v1/auth/login", obj("email", email, "password", "validpassword12"))
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("root sign-in: %d", r.StatusCode)
	}
	got := feedRowsBySlug(t, pool, "person.signed_in")
	if got["ptown"] != before["ptown"]+1 || got["glou"] != before["glou"]+1 {
		t.Fatalf("sign-in rows: before %v, after %v; want one more in each town", before, got)
	}
	var subject *uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT f.subject_user_id FROM activity_feed f JOIN tenants t ON t.id = f.tenant_id
		WHERE f.kind = 'person.signed_in' AND t.slug = 'glou' ORDER BY f.occurred_at DESC LIMIT 1`).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	if subject == nil {
		t.Fatal("the root sign-in row names no member of glou")
	}

	// A platform admin with no membership: nothing in any town feed.
	if _, err := pool.Exec(ctx, `UPDATE identities SET password_hash = $1 WHERE id = (SELECT identity_id FROM identity_emails WHERE email = 'ops@harbor.app')`, mustHash(t, "validpassword12")); err != nil {
		t.Fatal(err)
	}
	c = e.client(t, "")
	c.ensureCSRF()
	r = c.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "validpassword12"))
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("platform admin root sign-in: %d", r.StatusCode)
	}
	if again := feedRowsBySlug(t, pool, "person.signed_in"); again["ptown"] != got["ptown"] || again["glou"] != got["glou"] {
		t.Fatalf("a platform admin with no membership was recorded: %v", again)
	}
}

// feedRowsBySlug counts the feed rows of one kind for each town slug.
func feedRowsBySlug(t *testing.T, pool *pgxpool.Pool, kind string) map[string]int {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT t.slug, count(*) FROM activity_feed f JOIN tenants t ON t.id = f.tenant_id
		WHERE f.kind = $1 GROUP BY t.slug`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var slug string
		var n int
		if err := rows.Scan(&slug, &n); err != nil {
			t.Fatal(err)
		}
		got[slug] = n
	}
	return got
}

// mustHash is the argon2id hash of a password.
func mustHash(t *testing.T, password string) string {
	t.Helper()
	h, err := auth.Hash(password)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAuthMatrix(t *testing.T) {
	e := setupAPI(t)
	const ptown = "ptown"
	const glou = "glou"
	const apex = ""

	t.Run("password_minimum_and_reset_token_preserved", func(t *testing.T) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		const email = "password-policy@ptown.test"
		checkPasswordRefusal := func(r *http.Response) {
			t.Helper()
			defer r.Body.Close()
			var body api.ErrorResponse
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if r.StatusCode != 400 || body.Field == nil || *body.Field != "password" || body.Message == "" {
				t.Fatalf("password refusal: %d %+v", r.StatusCode, body)
			}
		}
		for _, password := range []string{"", "123456789", "ééééééééé"} {
			checkPasswordRefusal(c.post("/api/v1/auth/register", obj("email", email, "password", password)))
		}
		// Reusing the email succeeds only if the refusals created no account.
		r := c.post("/api/v1/auth/register", obj("email", email, "password", "1234567890"))
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("register at minimum: %d", r.StatusCode)
		}
		r = c.post("/api/v1/auth/request-password-reset", obj("email", email))
		r.Body.Close()
		if r.StatusCode != 204 {
			t.Fatalf("request reset: %d", r.StatusCode)
		}
		token := e.mailer.token()
		checkPasswordRefusal(c.post("/api/v1/auth/set-password", obj("token", token, "password", "short")))
		// The same token remains valid after the password refusal.
		r = c.post("/api/v1/auth/set-password", obj("token", token, "password", "éééééééééé"))
		r.Body.Close()
		if r.StatusCode != 204 {
			t.Fatalf("reset at minimum with the same token: %d", r.StatusCode)
		}
		c.ensureCSRF() // Reset invalidates the previous session.
		r = c.post("/api/v1/auth/login", obj("email", email, "password", "éééééééééé"))
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("login after reset: %d", r.StatusCode)
		}
	})

	t.Run("register_verify_login_me_logout", func(t *testing.T) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", "a@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
			t.Fatalf("register: %d", r.StatusCode)
		}
		// The verification link is built from the town's base, the request base.
		if mails := e.mailer.to("a@ptown.test"); len(mails) == 0 || !strings.Contains(mails[len(mails)-1].TextBody, "http://harbor.app/ptown/verify-email?token=") {
			t.Fatalf("the verification link is not under the town base: %+v", mails)
		}
		// verify email using the emailed token
		if r := c.post("/api/v1/auth/verify-email", obj("token", e.mailer.token())); r.StatusCode != 204 {
			t.Fatalf("verify: %d", r.StatusCode)
		}
		if r := c.get("/api/v1/auth/me"); r.StatusCode != 200 {
			t.Fatalf("me after register: %d", r.StatusCode)
		}
		if r := c.post("/api/v1/auth/logout", nil); r.StatusCode != 204 {
			t.Fatalf("logout: %d", r.StatusCode)
		}
		// fresh client (no session) -> 401
		if r := e.client(t, ptown).get("/api/v1/auth/me"); r.StatusCode != 401 {
			t.Fatalf("me after logout should be 401, got %d", r.StatusCode)
		}
	})

	t.Run("duplicate_same_tenant_409", func(t *testing.T) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		c.post("/api/v1/auth/register", obj("email", "dup@ptown.test", "password", "supersecret12"))
		if r := c.post("/api/v1/auth/register", obj("email", "dup@ptown.test", "password", "supersecret12")); r.StatusCode != 409 {
			t.Fatalf("expected 409, got %d", r.StatusCode)
		}
	})

	t.Run("claim_unclaimed_then_login", func(t *testing.T) {
		// An action mints an unclaimed account.
		if _, err := e.authsvc.GetOrCreateMembership(context.Background(), e.tenantA, "claim@ptown.test", "Claimy"); err != nil {
			t.Fatal(err)
		}
		c := e.client(t, ptown)
		c.ensureCSRF()
		// request a set-password link, set it, then log in
		c.post("/api/v1/auth/request-password-reset", obj("email", "claim@ptown.test"))
		if r := c.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "claimedpass123")); r.StatusCode != 204 {
			t.Fatalf("set-password: %d", r.StatusCode)
		}
		if r := c.post("/api/v1/auth/login", obj("email", "claim@ptown.test", "password", "claimedpass123")); r.StatusCode != 200 {
			t.Fatalf("login after claim: %d", r.StatusCode)
		}
	})

	t.Run("session_carries_no_role_at_a_host_without_membership", func(t *testing.T) {
		// Unified identity: a session is just the global identity. All towns share one host, so
		// the browser sends the ptown cookie to glou too. At glou the principal is only a
		// ROLE-LESS visitor (no membership there), never an admin. That membership boundary
		// is the security property.
		c := e.client(t, ptown)
		c.ensureCSRF()
		c.post("/api/v1/auth/register", obj("email", "x@ptown.test", "password", "supersecret12"))
		var sessionCookie *http.Cookie
		ptownURL, _ := url.Parse("http://harbor.app/" + ptown)
		for _, ck := range c.http.Jar.Cookies(ptownURL) {
			if ck.Name == "harbor_session" {
				sessionCookie = ck
			}
		}
		if sessionCookie == nil {
			t.Fatal("no session cookie issued")
		}
		// Replayed at glou: authenticated identity, but role-less (no glou membership).
		req, _ := http.NewRequest(http.MethodGet, "http://harbor.app/"+glou+"/api/v1/auth/me", nil)
		req.AddCookie(sessionCookie)
		resp, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("identity is authenticated at glou (role-less), want 200, got %d", resp.StatusCode)
		}
		var me struct {
			Role            string `json:"role"`
			IsPlatformAdmin bool   `json:"isPlatformAdmin"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&me)
		resp.Body.Close()
		if me.Role != "" || me.IsPlatformAdmin {
			t.Fatalf("ptown user must be role-less at glou, got role=%q platformAdmin=%v", me.Role, me.IsPlatformAdmin)
		}
		// And an admin route at glou is forbidden (no admin role there).
		areq, _ := http.NewRequest(http.MethodGet, "http://harbor.app/"+glou+"/api/v1/admin/users", nil)
		areq.AddCookie(sessionCookie)
		aresp, err := c.http.Do(areq)
		if err != nil {
			t.Fatal(err)
		}
		aresp.Body.Close()
		if aresp.StatusCode != 403 {
			t.Fatalf("role-less visitor hitting /admin/users at glou should 403, got %d", aresp.StatusCode)
		}
	})

	t.Run("global_login_at_any_host_plus_platform_claim", func(t *testing.T) {
		// A tenant user's global credential authenticates at the apex too — they land role-less
		// (the chooser would then offer their municipalities).
		ca := e.client(t, apex)
		ca.ensureCSRF()
		if r := ca.post("/api/v1/auth/login", obj("email", "a@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
			t.Fatalf("tenant user login at apex should 200 (global credential), got %d", r.StatusCode)
		}
		// Super-admin claims a password at the apex, then logs in.
		ca.post("/api/v1/auth/request-password-reset", obj("email", "ops@harbor.app"))
		if r := ca.post("/api/v1/auth/set-password", obj("token", e.mailer.token(), "password", "superadminpw12")); r.StatusCode != 204 {
			t.Fatalf("platform set-password: %d", r.StatusCode)
		}
		if r := ca.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("platform login: %d", r.StatusCode)
		}
		mr := ca.get("/api/v1/auth/me")
		if mr.StatusCode != 200 {
			t.Fatalf("platform me: %d", mr.StatusCode)
		}
		var me struct {
			IsPlatformAdmin bool `json:"isPlatformAdmin"`
		}
		_ = json.NewDecoder(mr.Body).Decode(&me)
		mr.Body.Close()
		if !me.IsPlatformAdmin {
			t.Fatal("super-admin me should report isPlatformAdmin=true")
		}
		// The same global super-admin credential also authenticates at a tenant host (role-less
		// there unless they hold a membership) — the credential is global, not realm-bound.
		ct := e.client(t, ptown)
		ct.ensureCSRF()
		if r := ct.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
			t.Fatalf("super-admin login at tenant host should 200 (global credential), got %d", r.StatusCode)
		}
	})

	t.Run("role_enforcement_user_blocked_from_admin", func(t *testing.T) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		c.post("/api/v1/auth/register", obj("email", "plainuser@ptown.test", "password", "supersecret12"))
		if r := c.get("/api/v1/admin/users"); r.StatusCode != 403 {
			t.Fatalf("user hitting /admin/users should 403, got %d", r.StatusCode)
		}
	})

	t.Run("csrf_required_on_unsafe", func(t *testing.T) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		c.csrf = "" // drop the token
		if r := c.post("/api/v1/auth/login", obj("email", "a@ptown.test", "password", "supersecret12")); r.StatusCode != 403 {
			t.Fatalf("missing CSRF should be 403, got %d", r.StatusCode)
		}
	})

	t.Run("identity_token_consumable_at_any_host", func(t *testing.T) {
		// A set-password token is identity-wide: requested at the apex, it is consumable at ANY
		// host (one claim/reset covers every municipality). This is the inverse of the old
		// realm-pinned token rule.
		ca := e.client(t, apex)
		ca.ensureCSRF()
		ca.post("/api/v1/auth/request-password-reset", obj("email", "ops@harbor.app"))
		token := e.mailer.token()
		ct := e.client(t, ptown)
		ct.ensureCSRF()
		if r := ct.post("/api/v1/auth/set-password", obj("token", token, "password", "whatever123456")); r.StatusCode != 204 {
			t.Fatalf("identity token at a tenant host should 204, got %d", r.StatusCode)
		}
	})
}

// TestAuthChooser exercises the root municipality chooser: the identity's memberships and
// the public directory of municipalities. Each entry names the town by its slug (/<slug>).
func TestAuthChooser(t *testing.T) {
	e := setupAPI(t)

	// A boater registers at ptown. This makes a global identity only. A first application or
	// purchase makes the ptown record (role user); here a direct insert stands in for it.
	c := e.client(t, "ptown")
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/register", obj("email", "chooser@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	e.giveRecord(t, "chooser@ptown.test")

	t.Run("memberships_lists_the_identitys_municipalities", func(t *testing.T) {
		r := c.get("/api/v1/auth/memberships")
		if r.StatusCode != 200 {
			t.Fatalf("memberships: %d", r.StatusCode)
		}
		var ml struct {
			Identity struct {
				Email string `json:"email"`
			} `json:"identity"`
			Municipalities []struct {
				Slug        string `json:"slug"`
				Role        string `json:"role"`
				Host        string `json:"host"`
				HasActivity *bool  `json:"hasActivity"`
			} `json:"municipalities"`
			IsPlatformAdmin bool `json:"isPlatformAdmin"`
		}
		decode(t, r, &ml)
		if ml.Identity.Email != "chooser@ptown.test" || ml.IsPlatformAdmin {
			t.Fatalf("unexpected identity header: %+v", ml)
		}
		if len(ml.Municipalities) != 1 || ml.Municipalities[0].Slug != "ptown" || ml.Municipalities[0].Role != "user" {
			t.Fatalf("expected one ptown(user) membership, got %+v", ml.Municipalities)
		}
		if ml.Municipalities[0].Host != "" {
			t.Fatalf("membership must not carry a host, got %q", ml.Municipalities[0].Host)
		}
		if ml.Municipalities[0].HasActivity == nil || *ml.Municipalities[0].HasActivity {
			t.Fatalf("a new member has no permit and no application: hasActivity must be false, got %v", ml.Municipalities[0].HasActivity)
		}
	})

	// An application (of any status) in the town makes hasActivity true.
	t.Run("memberships_has_activity_after_an_application", func(t *testing.T) {
		ctx := context.Background()
		pool, err := pgxpool.New(ctx, e.superDSN)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		if _, err := pool.Exec(ctx,
			`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
			 SELECT u.tenant_id, u.id, pt.id, 1, 'withdrawn'
			 FROM users u JOIN permit_types pt ON pt.tenant_id = u.tenant_id AND pt.slug = 'mooring-permit'
			 WHERE u.email = 'chooser@ptown.test' AND u.tenant_id = $1`, e.tenantA); err != nil {
			t.Fatalf("seed application: %v", err)
		}
		r := c.get("/api/v1/auth/memberships")
		if r.StatusCode != 200 {
			t.Fatalf("memberships: %d", r.StatusCode)
		}
		var ml struct {
			Municipalities []struct {
				Slug        string `json:"slug"`
				HasActivity bool   `json:"hasActivity"`
			} `json:"municipalities"`
		}
		decode(t, r, &ml)
		if len(ml.Municipalities) != 1 || !ml.Municipalities[0].HasActivity {
			t.Fatalf("expected ptown with hasActivity true, got %+v", ml.Municipalities)
		}
	})

	t.Run("known_municipalities_removed", func(t *testing.T) {
		r := e.client(t, "").get("/api/v1/auth/known-municipalities")
		if r.StatusCode != 404 {
			t.Fatalf("expected 404 for removed known-municipalities, got %d", r.StatusCode)
		}
	})
}

// An emailed link never trusts the request's Host header. A request on a forged host (a
// development host, so the canonical-host redirect lets it through) still gets a link on the
// configured platform host.
func TestEmailedLinksIgnoreAForgedHost(t *testing.T) {
	e := setupAPIOn(t, "harbor.app")
	c := e.client(t, "")
	c.base = "http://evil.localhost"
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/request-password-reset", obj("email", "ops@harbor.app")); r.StatusCode != 204 {
		t.Fatalf("reset: %d", r.StatusCode)
	}
	mails := e.mailer.to("ops@harbor.app")
	if len(mails) == 0 {
		t.Fatal("no reset email")
	}
	body := mails[len(mails)-1].TextBody
	if !strings.Contains(body, "https://harbor.app/set-password?token=") || strings.Contains(body, "evil.localhost") {
		t.Fatalf("the reset link must use the configured platform host: %s", body)
	}
}

// A reset requested in a town carries the town's brand. At the root it has the default brand.
func TestResetEmailBrandFollowsTheTown(t *testing.T) {
	e := setupAPI(t)
	reg := e.client(t, "ptown")
	reg.ensureCSRF()
	if r := reg.post("/api/v1/auth/register", obj("email", "brand@ptown.test", "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	last := func() string {
		mails := e.mailer.to("brand@ptown.test")
		return mails[len(mails)-1].TextBody
	}
	town := e.client(t, "ptown")
	town.ensureCSRF()
	if r := town.post("/api/v1/auth/request-password-reset", obj("email", "brand@ptown.test")); r.StatusCode != 204 {
		t.Fatalf("town reset: %d", r.StatusCode)
	}
	if body := last(); !strings.Contains(body, "Provincetown") || !strings.Contains(body, "http://harbor.app/ptown/set-password?token=") {
		t.Fatalf("a town reset carries the town brand and base: %s", body)
	}
	root := e.client(t, "")
	root.ensureCSRF()
	if r := root.post("/api/v1/auth/request-password-reset", obj("email", "brand@ptown.test")); r.StatusCode != 204 {
		t.Fatalf("root reset: %d", r.StatusCode)
	}
	if body := last(); strings.Contains(body, "Provincetown") || !strings.Contains(body, email.DefaultBrand.Name) {
		t.Fatalf("a root reset carries the default brand: %s", body)
	}
}

// giveRecord gives an account a record in a town, the way a first application or purchase does.
// Sign-up makes an account only, so a test that needs the record calls this after sign-up.
func giveRecord(t *testing.T, pool *pgxpool.Pool, tenantID uuid.UUID, email string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO users (tenant_id, identity_id, email, role)
		 SELECT $1, ie.identity_id, ie.email, 'user' FROM identity_emails ie WHERE ie.email = $2
		   AND NOT EXISTS (SELECT 1 FROM users u WHERE u.tenant_id = $1 AND u.identity_id = ie.identity_id)`,
		tenantID, email); err != nil {
		t.Fatalf("give %s a record: %v", email, err)
	}
}

func (e *env) giveRecord(t *testing.T, email string) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	giveRecord(t, pool, e.tenantA, email)
}
func (e *mapEnv) giveRecord(t *testing.T, email string) {
	giveRecord(t, e.superPool, e.tenantID, email)
}
