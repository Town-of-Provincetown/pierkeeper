package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestValidateTablePreferenceInput(t *testing.T) {
	t.Parallel()
	spec := platformTablePreferenceSpecs["platform-user-accounts"]

	validFilters := map[string]TableSavedView_Filters_AdditionalProperties{}
	var fFilter, fQuery TableSavedView_Filters_AdditionalProperties
	_ = fFilter.FromTableSavedViewFilters0("locked")
	_ = fQuery.FromTableSavedViewFilters0("lee")
	validFilters["filter"] = fFilter
	validFilters["q"] = fQuery

	viewLocked := "locked"
	validInput := TablePreferenceInput{
		SchemaVersion: 1,
		Columns: TableColumnPreferences{
			Order:  []string{"name", "email", "status", "createdAt", "phone", "authorities", "role", "programRole"},
			Hidden: []string{"phone", "authorities"},
		},
		Density:    Compact,
		ActiveView: &viewLocked,
		SavedViews: &[]TableSavedView{
			{Id: "locked-lee", Label: "Locked Lee", Filters: validFilters},
		},
	}
	stored, errField, errMsg := validateTablePreferenceInput(spec, validInput)
	if errField != "" {
		t.Fatalf("valid input failed: field=%s msg=%s", errField, errMsg)
	}
	if stored.Density != Compact || stored.ActiveView == nil || *stored.ActiveView != "locked" {
		t.Fatalf("unexpected stored payload: %+v", stored)
	}

	// Boolean filter value is also accepted on an allowlisted filter key.
	boolFilters := map[string]TableSavedView_Filters_AdditionalProperties{}
	var fBool TableSavedView_Filters_AdditionalProperties
	_ = fBool.FromTableSavedViewFilters1(true)
	boolFilters["filter"] = fBool
	withBool := validInput
	withBool.SavedViews = &[]TableSavedView{{Id: "bool-view", Label: "Bool", Filters: boolFilters}}
	if _, f, m := validateTablePreferenceInput(spec, withBool); f != "" {
		t.Fatalf("boolean filter failed: field=%s msg=%s", f, m)
	}

	makeBadFilter := func(raw string) map[string]TableSavedView_Filters_AdditionalProperties {
		var prop TableSavedView_Filters_AdditionalProperties
		_ = prop.UnmarshalJSON([]byte(raw))
		return map[string]TableSavedView_Filters_AdditionalProperties{"q": prop}
	}

	unknownView := "bogus"
	tooManyViews := make([]TableSavedView, 21)
	for i := range tooManyViews {
		tooManyViews[i] = TableSavedView{Id: "v-" + string(rune('a'+i)), Label: "View", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}}
	}
	tooManyCols := make([]string, 65)
	for i := range tooManyCols {
		tooManyCols[i] = "name"
	}

	cases := []struct {
		name      string
		mutate    func(*TablePreferenceInput)
		wantField string
	}{
		{"schemaVersion 0", func(in *TablePreferenceInput) { in.SchemaVersion = 0 }, "schemaVersion"},
		{"schemaVersion 2", func(in *TablePreferenceInput) { in.SchemaVersion = 2 }, "schemaVersion"},
		{"empty order", func(in *TablePreferenceInput) { in.Columns.Order = []string{} }, "columns"},
		{"order over 64", func(in *TablePreferenceInput) { in.Columns.Order = tooManyCols }, "columns"},
		{"duplicate order", func(in *TablePreferenceInput) { in.Columns.Order = []string{"name", "email", "email"} }, "columns"},
		{"unknown order column", func(in *TablePreferenceInput) { in.Columns.Order = []string{"name", "secret"} }, "columns"},
		{"locked column moved", func(in *TablePreferenceInput) { in.Columns.Order = []string{"email", "name"} }, "columns"},
		{"locked column hidden", func(in *TablePreferenceInput) { in.Columns.Hidden = []string{"name"} }, "columns"},
		{"duplicate hidden", func(in *TablePreferenceInput) { in.Columns.Hidden = []string{"email", "email"} }, "columns"},
		{"unknown hidden column", func(in *TablePreferenceInput) { in.Columns.Hidden = []string{"unknown"} }, "columns"},
		{"bad density", func(in *TablePreferenceInput) { in.Density = "dense" }, "density"},
		{"unknown activeView", func(in *TablePreferenceInput) { in.ActiveView = &unknownView }, "activeView"},
		{"too many savedViews", func(in *TablePreferenceInput) { in.SavedViews = &tooManyViews }, "savedViews"},
		{"bad savedView id", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "Bad Id!", Label: "Ok", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}}}
		}, "savedViews"},
		{"duplicate savedView id", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{
				{Id: "dup", Label: "One", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}},
				{Id: "dup", Label: "Two", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}},
			}
		}, "savedViews"},
		{"empty savedView label", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "   ", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}}}
		}, "savedViews"},
		{"html savedView label", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "<b>Bad</b>", Filters: map[string]TableSavedView_Filters_AdditionalProperties{}}}
		}, "savedViews"},
		{"long savedView label", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: strings.Repeat("a", 41), Filters: map[string]TableSavedView_Filters_AdditionalProperties{}}}
		}, "savedViews"},
		{"unknown filter key", func(in *TablePreferenceInput) {
			var p TableSavedView_Filters_AdditionalProperties
			_ = p.FromTableSavedViewFilters0("x")
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: map[string]TableSavedView_Filters_AdditionalProperties{"tenantId": p}}}
		}, "savedViews"},
		{"numeric filter value", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter("123")}}
		}, "savedViews"},
		{"null filter value", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter("null")}}
		}, "savedViews"},
		{"filter value over 80 chars", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter(`"` + strings.Repeat("a", 81) + `"`)}}
		}, "savedViews"},
		{"filter value HTML", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter(`"<script>alert(1)</script>"`)}}
		}, "savedViews"},
		{"filter value URL", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter(`"https://evil.example/x"`)}}
		}, "savedViews"},
		{"filter value UUID", func(in *TablePreferenceInput) {
			in.SavedViews = &[]TableSavedView{{Id: "ok", Label: "Ok", Filters: makeBadFilter(`"11111111-1111-1111-1111-111111111111"`)}}
		}, "savedViews"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validInput
			tc.mutate(&cp)
			_, gotField, _ := validateTablePreferenceInput(spec, cp)
			if gotField != tc.wantField {
				t.Fatalf("got field=%q, want %q", gotField, tc.wantField)
			}
		})
	}
}

type prefTestClient struct {
	t    *testing.T
	base string
	http *http.Client
	csrf string
}

func newPrefTestClient(t *testing.T, addr, slug string) *prefTestClient {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	base := "http://" + addr
	if slug != "" {
		base += "/" + slug
	}
	return &prefTestClient{t: t, base: base, http: &http.Client{Jar: jar}}
}

func (c *prefTestClient) do(method, path string, body any) *http.Response {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Host = "harbor.app"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp
}

func (c *prefTestClient) ensureCSRF() {
	c.t.Helper()
	resp := c.do(http.MethodGet, "/api/v1/auth/csrf", nil)
	defer resp.Body.Close()
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		c.t.Fatal(err)
	}
	c.csrf = out.Token
}

func setupTablePrefsEnv(t *testing.T) (addr string, superDSN string, server *Server, store *db.Store, ptownID, glouID uuid.UUID) {
	t.Helper()
	t.Parallel()
	ctx := context.Background()
	superDSN = testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&ptownID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&glouID); err != nil {
		t.Fatal(err)
	}

	appDSN := testutil.AppDSN(t, superDSN)
	appPool, err := pgxpool.New(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	sqlDB, err := sql.Open("pgx", appDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	store = db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string {
		return base + path + "?token=" + raw
	}, func(slug string) string { return "http://harbor.app/" + slug })

	server = NewServer(store, authsvc, sessions, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, "", "")
	SuperUsersSignInStrong(server)
	resolver := tenancy.NewPathResolver(NewLookup(store), 0)
	handler := NewRouter(server, resolver, sessions, store, nil, "", "")
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().String(), superDSN, server, store, ptownID, glouID
}

func seedIdentityWithPassword(t *testing.T, pool *pgxpool.Pool, email, displayName string, isPlatform bool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	hash, err := auth.Hash("supersecret12")
	if err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (display_name, password_hash, is_platform_admin, status)
			VALUES ($1, $2, $3, 'active')
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, $4, true, now() FROM i
		)
		SELECT id FROM i`,
		displayName, hash, isPlatform, email,
	).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func loginPrefClient(t *testing.T, c *prefTestClient, email string) {
	t.Helper()
	c.ensureCSRF()
	r := c.do(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    email,
		"password": "supersecret12",
	})
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("login %s: status=%d", email, r.StatusCode)
	}
}

func TestTablePreferencesPlatformAndAuthE2E(t *testing.T) {
	addr, superDSN, _, _, ptownID, _ := setupTablePrefsEnv(t)
	ctx := context.Background()
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	superA := seedIdentityWithPassword(t, superPool, "supera@harbor.app", "Super A", true)
	_ = seedIdentityWithPassword(t, superPool, "superb@harbor.app", "Super B", true)
	townAdminIdent := seedIdentityWithPassword(t, superPool, "admin@ptown.test", "Town Admin", false)
	residentIdent := seedIdentityWithPassword(t, superPool, "user@ptown.test", "Plain User", false)

	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'admin@ptown.test', 'admin', 'active')`, ptownID, townAdminIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'user@ptown.test', 'user', 'active')`, ptownID, residentIdent); err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated requests get 401.
	anon := newPrefTestClient(t, addr, "")
	anon.ensureCSRF()
	for _, tc := range []struct{ method, path string; body any }{
		{http.MethodGet, "/api/v1/admin/table-preferences", nil},
		{http.MethodPut, "/api/v1/admin/table-preferences/platform-user-accounts", map[string]any{"schemaVersion": 1}},
		{http.MethodDelete, "/api/v1/admin/table-preferences/platform-user-accounts", nil},
	} {
		r := anon.do(tc.method, tc.path, tc.body)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon %s %s = %d, want 401", tc.method, tc.path, r.StatusCode)
		}
	}

	// 2. Plain resident gets 403; town admin at apex gets 403.
	resTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, resTown, "user@ptown.test")
	r := resTown.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("resident GET = %d, want 403", r.StatusCode)
	}

	adminApex := newPrefTestClient(t, addr, "")
	loginPrefClient(t, adminApex, "admin@ptown.test")
	r = adminApex.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("town admin at apex GET = %d, want 403", r.StatusCode)
	}

	// 3. Cross-realm rejection: platform key in tenant host returns 400 field="listKey".
	adminTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, adminTown, "admin@ptown.test")
	r = adminTown.do(http.MethodPut, "/api/v1/admin/table-preferences/platform-user-accounts", map[string]any{
		"schemaVersion": 1,
		"columns":       map[string]any{"order": []string{"name"}, "hidden": []string{}},
		"density":       "compact",
	})
	var errResp ErrorResponse
	if err := json.NewDecoder(r.Body).Decode(&errResp); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || errResp.Field == nil || *errResp.Field != "listKey" {
		t.Fatalf("cross-realm PUT: status=%d err=%+v", r.StatusCode, errResp)
	}
	r = adminTown.do(http.MethodDelete, "/api/v1/admin/table-preferences/platform-user-accounts", nil)
	var delErrResp ErrorResponse
	if err := json.NewDecoder(r.Body).Decode(&delErrResp); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || delErrResp.Field == nil || *delErrResp.Field != "listKey" {
		t.Fatalf("cross-realm DELETE: status=%d err=%+v", r.StatusCode, delErrResp)
	}

	// 4. Platform Superuser A lifecycle: empty -> save -> get -> version>=1 skip -> isolation -> reset -> idempotent delete.
	cA := newPrefTestClient(t, addr, "")
	loginPrefClient(t, cA, "supera@harbor.app")

	r = cA.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	var list TablePreferencesList
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(list.Items) != 0 {
		t.Fatalf("initial GET: status=%d items=%+v", r.StatusCode, list.Items)
	}

	saveBody := map[string]any{
		"schemaVersion": 1,
		"columns": map[string]any{
			"order":  []string{"name", "status", "email", "phone", "authorities", "role", "programRole", "createdAt"},
			"hidden": []string{"phone", "authorities"},
		},
		"density":    "compact",
		"activeView": "locked",
		"savedViews": []map[string]any{
			{"id": "locked-lee", "label": "Locked Lee", "filters": map[string]any{"filter": "locked", "q": "lee"}},
		},
	}
	r = cA.do(http.MethodPut, "/api/v1/admin/table-preferences/platform-user-accounts", saveBody)
	var saved TablePreferenceRecord
	if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || saved.ListKey != "platform-user-accounts" || saved.Density != Compact {
		t.Fatalf("PUT failed: status=%d saved=%+v", r.StatusCode, saved)
	}

	// Invalid inputs return 400 with field and do not overwrite saved preferences.
	r = cA.do(http.MethodPut, "/api/v1/admin/table-preferences/platform-user-accounts", map[string]any{
		"schemaVersion": 2,
		"columns":       map[string]any{"order": []string{"name"}, "hidden": []string{}},
		"density":       "comfortable",
	})
	var vErr ErrorResponse
	_ = json.NewDecoder(r.Body).Decode(&vErr)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || vErr.Field == nil || *vErr.Field != "schemaVersion" {
		t.Fatalf("bad schemaVersion: status=%d err=%+v", r.StatusCode, vErr)
	}

	// Unknown listKey on DELETE returns 400 with field="listKey".
	r = cA.do(http.MethodDelete, "/api/v1/admin/table-preferences/unknown-list", nil)
	var unknownDelErr ErrorResponse
	_ = json.NewDecoder(r.Body).Decode(&unknownDelErr)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || unknownDelErr.Field == nil || *unknownDelErr.Field != "listKey" {
		t.Fatalf("unknown DELETE listKey: status=%d err=%+v", r.StatusCode, unknownDelErr)
	}

	// Oversized payload (> 16384 bytes) returns 400 without failing with 500.
	hugeOrder := make([]string, 300)
	for i := range hugeOrder {
		hugeOrder[i] = strings.Repeat("x", 60)
	}
	r = cA.do(http.MethodPut, "/api/v1/admin/table-preferences/platform-user-accounts", map[string]any{
		"schemaVersion": 1,
		"columns":       map[string]any{"order": hugeOrder, "hidden": []string{}},
		"density":       "comfortable",
	})
	var hugeErr ErrorResponse
	_ = json.NewDecoder(r.Body).Decode(&hugeErr)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || hugeErr.Field == nil {
		t.Fatalf("oversized payload: status=%d err=%+v", r.StatusCode, hugeErr)
	}

	// Insert a future v2 row directly in DB; GET must skip it cleanly.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_table_preferences (identity_id, list_key, schema_version, preferences)
		VALUES ($1, 'future-list', 2, '{"density":"compact"}'::jsonb)`, superA); err != nil {
		t.Fatal(err)
	}

	r = cA.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(list.Items) != 1 || list.Items[0].ListKey != "platform-user-accounts" {
		t.Fatalf("GET after save + v2 row: status=%d list=%+v", r.StatusCode, list)
	}

	// Superuser B does not see Superuser A's preferences.
	cB := newPrefTestClient(t, addr, "")
	loginPrefClient(t, cB, "superb@harbor.app")
	r = cB.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	if err := json.NewDecoder(r.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(list.Items) != 0 {
		t.Fatalf("Superuser B saw leaked items: %+v", list.Items)
	}

	// Reset deletes only Superuser A's platform row; repeat DELETE is idempotent 204.
	r = cA.do(http.MethodDelete, "/api/v1/admin/table-preferences/platform-user-accounts", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", r.StatusCode)
	}
	r = cA.do(http.MethodDelete, "/api/v1/admin/table-preferences/platform-user-accounts", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("repeat DELETE = %d, want 204", r.StatusCode)
	}

	r = cA.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	_ = json.NewDecoder(r.Body).Decode(&list)
	r.Body.Close()
	if len(list.Items) != 0 {
		t.Fatalf("items remain after DELETE: %+v", list.Items)
	}

	// Verify platform_audit_log recorded exactly 1 update + 1 reset for superA.
	var updatedCount, resetCount int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE actor_admin_id=$1 AND action='person.table_preferences_updated'`, superA).Scan(&updatedCount); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE actor_admin_id=$1 AND action='person.table_preferences_reset'`, superA).Scan(&resetCount); err != nil {
		t.Fatal(err)
	}
	if updatedCount != 1 || resetCount != 1 {
		t.Fatalf("platform audit counts: updated=%d reset=%d, want 1/1", updatedCount, resetCount)
	}
}

func TestTablePreferencesTenantIsolationAuditAndFeedE2E(t *testing.T) {
	addr, superDSN, server, _, ptownID, glouID := setupTablePrefsEnv(t)
	manyFilterKeys := make([]string, 15)
	for i := range manyFilterKeys {
		manyFilterKeys[i] = "f" + string(rune('a'+i))
	}
	setTenantTablePrefsForTest(server, map[string]tablePreferenceSpec{
		"test-directory": {
			LockedColumn: "name",
			Columns:      []string{"name", "email", "status"},
			Views:        []string{"all", "active"},
			FilterKeys:   append([]string{"q", "active"}, manyFilterKeys...),
		},
	})
	t.Cleanup(func() { setTenantTablePrefsForTest(server, nil) })

	// Fail test immediately if any feed row is dropped.
	var dropped []string
	prev := feed.OnDrop(func(kind string, err error) {
		dropped = append(dropped, kind+": "+err.Error())
	})
	t.Cleanup(func() { feed.OnDrop(prev) })

	ctx := context.Background()
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	superIdent := seedIdentityWithPassword(t, superPool, "super@harbor.app", "Root Ops", true)
	adminIdent := seedIdentityWithPassword(t, superPool, "admin@town.test", "Town Boss", false)
	var adminPtownMember uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'admin@town.test', 'admin', 'active') RETURNING id`, ptownID, adminIdent).Scan(&adminPtownMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'admin@town.test', 'admin', 'active')`, glouID, adminIdent); err != nil {
		t.Fatal(err)
	}

	// 1. Town admin saves in ptown -> scoped to ptown only, writes admin_audit_log + activity_feed.
	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "admin@town.test")
	r := ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/test-directory", map[string]any{
		"schemaVersion": 1,
		"columns":       map[string]any{"order": []string{"name", "status", "email"}, "hidden": []string{"email"}},
		"density":       "compact",
		"activeView":    "active",
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("ptown admin PUT = %d", r.StatusCode)
	}

	// SavedViews payload passing per-item bounds (20 views, <=80 char values) that exceeds 16384 bytes returns 400.
	oversizedViews := make([]map[string]any, 20)
	longVal := strings.Repeat("v", 80)
	for i := range oversizedViews {
		fMap := map[string]any{}
		for _, fk := range manyFilterKeys {
			fMap[fk] = longVal
		}
		oversizedViews[i] = map[string]any{
			"id":      "view-" + string(rune('a'+i)),
			"label":   "View " + string(rune('A'+i)),
			"filters": fMap,
		}
	}
	r = ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/test-directory", map[string]any{
		"schemaVersion": 1,
		"columns":       map[string]any{"order": []string{"name", "status", "email"}, "hidden": []string{"email"}},
		"density":       "compact",
		"savedViews":    oversizedViews,
	})
	var sizeErr ErrorResponse
	_ = json.NewDecoder(r.Body).Decode(&sizeErr)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || sizeErr.Field == nil || *sizeErr.Field != "savedViews" {
		t.Fatalf("16KB payload guard: status=%d err=%+v", r.StatusCode, sizeErr)
	}

	// Same identity in glou sees empty preferences (cross-tenant isolation).
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "admin@town.test")
	r = glouAdmin.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	var glouList TablePreferencesList
	_ = json.NewDecoder(r.Body).Decode(&glouList)
	r.Body.Close()
	if len(glouList.Items) != 0 {
		t.Fatalf("glou leaked ptown preferences: %+v", glouList.Items)
	}

	// 2. Superuser in ptown WITHOUT a users row can PUT and DELETE with audit & feed recorded cleanly.
	ptownSuper := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownSuper, "super@harbor.app")

	r = ptownSuper.do(http.MethodPut, "/api/v1/admin/table-preferences/test-directory", map[string]any{
		"schemaVersion": 1,
		"columns":       map[string]any{"order": []string{"name", "email", "status"}, "hidden": []string{}},
		"density":       "comfortable",
		"activeView":    "all",
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("ptown super PUT = %d", r.StatusCode)
	}

	r = ptownSuper.do(http.MethodDelete, "/api/v1/admin/table-preferences/test-directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("ptown super DELETE = %d", r.StatusCode)
	}
	// Repeat DELETE writes no duplicate audit/feed row.
	r = ptownSuper.do(http.MethodDelete, "/api/v1/admin/table-preferences/test-directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("ptown super repeat DELETE = %d", r.StatusCode)
	}

	if len(dropped) > 0 {
		t.Fatalf("dropped feed rows: %v", dropped)
	}

	// Verify admin_audit_log & activity_feed for town admin and superuser without users row.
	var adminAudits, superAudits, adminFeed, superFeed int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND actor_identity_id=$2 AND target_user_id=$3 AND action='person.table_preferences_updated'`, ptownID, adminIdent, adminPtownMember).Scan(&adminAudits); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND actor_identity_id=$2 AND target_user_id IS NULL AND action IN ('person.table_preferences_updated','person.table_preferences_reset')`, ptownID, superIdent).Scan(&superAudits); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND actor_user_id=$2 AND actor_kind='staff' AND category='people' AND prominence='major' AND kind='person.table_preferences_updated'`, ptownID, adminPtownMember).Scan(&adminFeed); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND actor_identity_id=$2 AND actor_user_id IS NULL AND actor_kind='staff' AND category='people' AND prominence='major' AND kind IN ('person.table_preferences_updated','person.table_preferences_reset')`, ptownID, superIdent).Scan(&superFeed); err != nil {
		t.Fatal(err)
	}
	if adminAudits != 1 || superAudits != 2 || adminFeed != 1 || superFeed != 2 {
		t.Fatalf("audit/feed counts: adminAudit=%d superAudit=%d adminFeed=%d superFeed=%d, want 1/2/1/2",
			adminAudits, superAudits, adminFeed, superFeed)
	}

	// Confirm ptown town admin's preference survived superuser's reset in the same tenant.
	r = ptownAdmin.do(http.MethodGet, "/api/v1/admin/table-preferences", nil)
	var ptownList TablePreferencesList
	_ = json.NewDecoder(r.Body).Decode(&ptownList)
	r.Body.Close()
	if len(ptownList.Items) != 1 || ptownList.Items[0].Density != Compact {
		t.Fatalf("ptown admin preference affected by superuser delete: %+v", ptownList.Items)
	}
}
