package csv_test

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/errorreport"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type apiErr struct {
	Message string  `json:"message"`
	Field   *string `json:"field"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) apiErr {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("expected application/json error content-type, got %q", ct)
	}
	var out apiErr
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode error JSON (%q): %v", rec.Body.String(), err)
	}
	if out.Message == "" {
		t.Fatal("expected non-empty ErrorResponse.message")
	}
	return out
}

func TestParseRequestAndSanitizers(t *testing.T) {
	// Empty body is valid default request.
	req, err := csv.ParseRequest(httptest.NewRequest(http.MethodPost, "/export", nil))
	if err != nil {
		t.Fatalf("ParseRequest(nil body): %v", err)
	}
	if len(req.SelectedIDs) != 0 || len(req.Columns) != 0 || req.Filters != nil {
		t.Fatalf("unexpected default request: %+v", req)
	}

	// Duplicate SelectedIDs are deduplicated preserving order.
	id1 := uuid.New()
	id2 := uuid.New()
	body := fmt.Sprintf(`{"selectedIds":[%q,%q,%q],"filters":{"q":"  dock  ","view":" active ","sortBy":" name ","sortDir":"DESC"},"columns":["email","name"]}`, id1, id2, id1)
	req, err = csv.ParseRequest(httptest.NewRequest(http.MethodPost, "/export", strings.NewReader(body)))
	if err != nil {
		t.Fatalf("ParseRequest(valid): %v", err)
	}
	if len(req.SelectedIDs) != 2 || req.SelectedIDs[0] != id1 || req.SelectedIDs[1] != id2 {
		t.Fatalf("unexpected deduplicated IDs: %v", req.SelectedIDs)
	}
	if req.Filters == nil || req.Filters.SortDir != "desc" || req.Filters.View != "active" || req.Filters.SortBy != "name" {
		t.Fatalf("unexpected normalized filters: %+v", req.Filters)
	}

	// Invalid cases.
	badBodies := []struct {
		name  string
		body  string
		field string
	}{
		{name: "malformed_json", body: `{bad`, field: ""},
		{name: "null_json", body: `null`, field: ""},
		{name: "array_json", body: `[]`, field: ""},
		{name: "unknown_field", body: `{"column":["name"]}`, field: ""},
		{name: "trailing_json", body: `{}{}`, field: ""},
		{name: "nil_uuid", body: fmt.Sprintf(`{"selectedIds":[%q]}`, uuid.Nil), field: "selectedIds"},
		{name: "bad_sort_dir", body: `{"filters":{"sortDir":"sideways"}}`, field: "filters.sortDir"},
		{name: "long_q", body: fmt.Sprintf(`{"filters":{"q":%q}}`, strings.Repeat("a", 501)), field: "filters.q"},
		{name: "long_view", body: fmt.Sprintf(`{"filters":{"view":%q}}`, strings.Repeat("a", 101)), field: "filters.view"},
		{name: "long_sort_by", body: fmt.Sprintf(`{"filters":{"sortBy":%q}}`, strings.Repeat("a", 101)), field: "filters.sortBy"},
		{name: "oversized_body", body: strings.Repeat(" ", csv.MaxRequestBodyBytes+5), field: "selectedIds"},
	}
	for _, tc := range badBodies {
		t.Run(tc.name, func(t *testing.T) {
			_, err := csv.ParseRequest(httptest.NewRequest(http.MethodPost, "/export", strings.NewReader(tc.body)))
			var ve *csv.ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected *ValidationError, got %v", err)
			}
			if ve.Field != tc.field {
				t.Fatalf("Field = %q, want %q", ve.Field, tc.field)
			}
		})
	}

	// Filename sanitization.
	if got := csv.SanitizeFilename(`../../evil\sub\people"` + "\r\n;"); got != "people.csv" {
		t.Fatalf("SanitizeFilename = %q, want people.csv", got)
	}
	if got := csv.SanitizeFilename("  "); got != "export.csv" {
		t.Fatalf("SanitizeFilename(blank) = %q, want export.csv", got)
	}
	if got := csv.SanitizeFilename("Permits-2026.CSV"); got != "Permits-2026.CSV" {
		t.Fatalf("SanitizeFilename(CSV) = %q, want Permits-2026.CSV", got)
	}

	// Error sanitization: snake_case keys, multi-word unquoted values, quoted escaped values, emails, phones.
	rawErr := "scan row (name=\"Alice Smith\", email=alice@example.com, phone=508-555-0199):\n\tquery=\"Bob\" failed for bob@harbor.test " + strings.Repeat("z", 300)
	sanitized := csv.SanitizeErrorString(rawErr)
	for _, secret := range []string{"Alice Smith", "alice@example.com", "508-555-0199", "Bob", "bob@harbor.test", "\n", "\t"} {
		if strings.Contains(sanitized, secret) {
			t.Fatalf("SanitizeErrorString leaked %q in %q", secret, sanitized)
		}
	}
	if !strings.HasSuffix(sanitized, "...") {
		t.Fatalf("expected truncated error suffix '...', got %q", sanitized)
	}

	piiCases := []struct {
		name      string
		in        string
		forbidden []string
		preserve  string
	}{
		{
			name:      "snake_case_display_name_quoted",
			in:        `pq: scan failed at display_name="Dana Skipper" failed`,
			forbidden: []string{"Dana", "Skipper"},
			preserve:  "pq: scan failed",
		},
		{
			name:      "snake_case_holder_name_quoted",
			in:        `export aborted: holder_name="Dana Skipper" failed`,
			forbidden: []string{"Dana", "Skipper"},
			preserve:  "export aborted",
		},
		{
			name:      "snake_case_first_name_and_unquoted_multiword",
			in:        `first_name="Dana" name=Dana Skipper failed`,
			forbidden: []string{"Dana", "Skipper"},
			preserve:  "first_name=[redacted]",
		},
		{
			name:      "unquoted_snake_case_before_colon",
			in:        `display_name=Dana Skipper: connection reset`,
			forbidden: []string{"Dana", "Skipper"},
			preserve:  ": connection reset",
		},
		{
			name:      "unquoted_multiword_before_next_key",
			in:        `holder_name=Dana Skipper q=search term, code=23514`,
			forbidden: []string{"Dana", "Skipper", "search", "term"},
			preserve:  "code=23514",
		},
	}
	for _, tc := range piiCases {
		t.Run(tc.name, func(t *testing.T) {
			got := csv.SanitizeErrorString(tc.in)
			for _, f := range tc.forbidden {
				if strings.Contains(got, f) {
					t.Fatalf("SanitizeErrorString(%q) = %q, leaked %q", tc.in, got, f)
				}
			}
			if tc.preserve != "" && !strings.Contains(got, tc.preserve) {
				t.Fatalf("SanitizeErrorString(%q) = %q, expected %q preserved", tc.in, got, tc.preserve)
			}
		})
	}
}

func TestServeAuthValidationAndErrorLoggingWithRealPostGIS(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tenantA, tenantB uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatalf("seed tenant A: %v", err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet','Wellfleet') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatalf("seed tenant B: %v", err)
	}

	var idA1, idA2, idB1 uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (display_name, phone, status)
			VALUES ('=CMD("calc")', '+15085550101', 'active')
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'alice@ptown.test', true FROM i
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, (SELECT id FROM i), 'alice@ptown.test', 'user', 'active')
		RETURNING id`, tenantA).Scan(&idA1); err != nil {
		t.Fatalf("seed user A1: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (display_name, phone, status)
			VALUES ('Dana, "Skipper"', '+15085550102', 'active')
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'dana@ptown.test', true FROM i
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, (SELECT id FROM i), 'dana@ptown.test', 'user', 'active')
		RETURNING id`, tenantA).Scan(&idA2); err != nil {
		t.Fatalf("seed user A2: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (display_name, phone, status)
			VALUES ('Other Town Person', '+15085550199', 'active')
			RETURNING id
		), e AS (
			INSERT INTO identity_emails (identity_id, email, is_primary)
			SELECT id, 'other@wellfleet.test', true FROM i
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, (SELECT id FROM i), 'other@wellfleet.test', 'user', 'active')
		RETURNING id`, tenantB).Scan(&idB1); err != nil {
		t.Fatalf("seed user B1: %v", err)
	}

	// Non-superuser harbor_app pool enforces forced RLS on users.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	cols := csv.MustColumnSet(
		csv.Column[gen.ListTenantUsersRow]{Key: "name", Header: "Name", Value: func(r gen.ListTenantUsersRow) string {
			if r.DisplayName != nil {
				return *r.DisplayName
			}
			return ""
		}},
		csv.Column[gen.ListTenantUsersRow]{Key: "email", Header: "Email", Value: func(r gen.ListTenantUsersRow) string { return r.Email }},
		csv.Column[gen.ListTenantUsersRow]{Key: "phone", Header: "Phone", Value: func(r gen.ListTenantUsersRow) string { return r.Phone }},
	)

	streamUsers := func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ListTenantUsersRow) error) error {
		rows, err := q.ListTenantUsers(ctx, "all")
		if err != nil {
			return err
		}
		var selected map[uuid.UUID]struct{}
		if len(req.SelectedIDs) > 0 {
			selected = make(map[uuid.UUID]struct{}, len(req.SelectedIDs))
			for _, id := range req.SelectedIDs {
				selected[id] = struct{}{}
			}
		}
		qFilter := ""
		if req.Filters != nil {
			qFilter = strings.ToLower(strings.TrimSpace(req.Filters.Q))
		}
		for _, row := range rows {
			if selected != nil {
				if _, ok := selected[row.ID]; !ok {
					continue
				}
			}
			if qFilter != "" && !strings.Contains(strings.ToLower(row.Email), qFilter) {
				continue
			}
			if err := emit(row); err != nil {
				return err
			}
		}
		return nil
	}

	baseCfg := csv.Config[gen.ListTenantUsersRow]{
		Name:     "people",
		Filename: "people-export",
		Store:    store,
		Columns:  cols,
		Stream:   streamUsers,
	}

	tenantInfoA := &tenancy.Tenant{ID: tenantA, Slug: "ptown", Name: "Provincetown"}
	// The audit row of an export names a real identity, so each person here has one.
	seedIdentity := func(name string) (id uuid.UUID) {
		t.Helper()
		if err := superPool.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ($1, 'active') RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	adminIdentity := &auth.Identity{
		IdentityID: seedIdentity("Harbor Master"),
		Email:      "hm@ptown.test",
		TenantID:   tenantA,
		Role:       auth.RoleAdmin,
	}
	customerIdentity := &auth.Identity{
		IdentityID: uuid.New(),
		Email:      "customer@ptown.test",
		TenantID:   tenantA,
		Role:       auth.RoleUser,
	}
	superuserInTown := &auth.Identity{
		IdentityID:      seedIdentity("Platform Person"),
		Email:           "super@pierkeeper.com",
		IsPlatformAdmin: true,
		TenantID:        tenantA,
	}

	// 1. Missing tenant -> 404 JSON.
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/v1/admin/people/export", strings.NewReader(`{}`))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing tenant: want 404, got %d", rec.Code)
	}
	decodeErr(t, rec)

	// 2. Unauthenticated -> 401 JSON.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(tenancy.WithTenant(r.Context(), tenantInfoA))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: want 401, got %d", rec.Code)
	}
	decodeErr(t, rec)

	// 3. Non-admin customer -> 403 JSON.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), customerIdentity))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: want 403, got %d", rec.Code)
	}
	decodeErr(t, rec)

	// 4. Admin missing required permission -> 403 JSON.
	permCfg := baseCfg
	permCfg.RequiredPermissions = []string{auth.PermissionSendMessages}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, permCfg)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing permission: want 403, got %d", rec.Code)
	}

	// 5. Invalid column allowlist -> 400 ErrorResponse with field "columns".
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{"columns":["email","password_hash"]}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown column: want 400, got %d", rec.Code)
	}
	eResp := decodeErr(t, rec)
	if eResp.Field == nil || *eResp.Field != "columns" {
		t.Fatalf("expected field=columns, got %+v", eResp)
	}

	// 6. Cross-tenant RLS isolation: request in Tenant A includes Tenant B's user ID in selectedIds + Tenant A's ID.
	//    Verify only Tenant A's matching user exports, in requested column order, with UTF-8 BOM and formula neutralization.
	payload := fmt.Sprintf(`{"selectedIds":[%q,%q],"columns":["email","name"]}`, idA1, idB1)
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(payload))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("cross-tenant export: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename=people-export.csv` {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", xcto)
	}
	raw := rec.Body.Bytes()
	if !bytes.HasPrefix(raw, csv.BOM) {
		t.Fatal("missing UTF-8 BOM")
	}
	records, err := stdcsv.NewReader(bytes.NewReader(raw[len(csv.BOM):])).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected header + 1 Tenant A row (no Tenant B leak), got %d rows: %#v", len(records), records)
	}
	if records[0][0] != "Email" || records[0][1] != "Name" {
		t.Fatalf("unexpected header order: %#v", records[0])
	}
	if records[1][0] != "alice@ptown.test" || records[1][1] != `"'=CMD(""calc"")"` && records[1][1] != `'=CMD("calc")` {
		t.Fatalf("unexpected row 1: %#v", records[1])
	}
	if strings.Contains(string(raw), "other@wellfleet.test") {
		t.Fatal("cross-tenant data leaked into CSV output")
	}

	// 7. Superuser inside town exports all Tenant A rows (default columns) and still sees zero Tenant B rows.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), superuserInTown))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("superuser export: want 200, got %d", rec.Code)
	}
	records, err = stdcsv.NewReader(bytes.NewReader(rec.Body.Bytes()[len(csv.BOM):])).ReadAll()
	if err != nil {
		t.Fatalf("parse superuser CSV: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected header + 2 Tenant A rows, got %d: %#v", len(records), records)
	}
	if strings.Contains(rec.Body.String(), "other@wellfleet.test") {
		t.Fatal("Tenant B leaked in unfiltered Tenant A export")
	}

	// 8. Empty filtered result still returns 200 CSV with BOM and header row.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{"filters":{"q":"nobody-matches"}}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty export: want 200, got %d", rec.Code)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), csv.BOM) {
		t.Fatal("missing BOM on empty export")
	}
	if got := string(rec.Body.Bytes()[len(csv.BOM):]); got != "Name,Email,Phone\r\n" {
		t.Fatalf("empty CSV body = %q, want header only", got)
	}

	// 9. ValidateFilters refusal returns 400 ErrorResponse with field.
	valCfg := baseCfg
	valCfg.ValidateFilters = func(req csv.Request) error {
		if req.Filters != nil && req.Filters.SortBy == "secret" {
			return &csv.ValidationError{Message: "Choose a valid sort column.", Field: "filters.sortBy"}
		}
		return nil
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{"filters":{"sortBy":"secret"}}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, valCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ValidateFilters: want 400, got %d", rec.Code)
	}
	if e := decodeErr(t, rec); e.Field == nil || *e.Field != "filters.sortBy" {
		t.Fatalf("unexpected error response: %+v", e)
	}

	// 10. Pre-stream DB/stream error returns 500 JSON and logs to slog + Sentry WITHOUT leaking customer PII.
	tr := &sentry.MockTransport{}
	on, err := errorreport.Init(errorreport.Options{
		DSN:         "https://public@example.invalid/1",
		Environment: "test",
		Transport:   tr,
	})
	if err != nil || !on {
		t.Fatalf("errorreport.Init: %v, %v", on, err)
	}
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(errorreport.NewHandler(ctx, slog.NewTextHandler(&logBuf, nil), true)))
	t.Cleanup(func() {
		slog.SetDefault(prevLogger)
		sentry.CurrentHub().BindClient(nil)
	})

	errCfg := baseCfg
	errCfg.Stream = func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ListTenantUsersRow) error) error {
		return errors.New(`query failed for email=alice@ptown.test name="Dana Skipper" phone=508-555-0102`)
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{"filters":{"q":"Dana Secret Search"}}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, errCfg)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("pre-stream error: want 500, got %d", rec.Code)
	}
	decodeErr(t, rec)

	logOut := logBuf.String()
	events := tr.Events()
	if len(events) != 1 {
		t.Fatalf("expected 1 Sentry event, got %d", len(events))
	}
	eventJSON, _ := json.Marshal(events[0])
	for _, pii := range []string{"alice@ptown.test", "Dana Skipper", "508-555-0102", "Dana Secret Search"} {
		if strings.Contains(logOut, pii) {
			t.Fatalf("log leaked PII %q: %s", pii, logOut)
		}
		if strings.Contains(string(eventJSON), pii) {
			t.Fatalf("Sentry event leaked PII %q: %s", pii, string(eventJSON))
		}
	}

	// 11. Client disconnect returns 499 when unstarted and makes NO Sentry issue.
	beforeEvents := len(tr.Events())
	discCfg := baseCfg
	discCfg.Stream = func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ListTenantUsersRow) error) error {
		return syscall.EPIPE
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, discCfg)
	if rec.Code != 499 {
		t.Fatalf("client disconnect: want 499, got %d", rec.Code)
	}
	if len(tr.Events()) != beforeEvents {
		t.Fatalf("client disconnect should not create Sentry issues; got %d new events", len(tr.Events())-beforeEvents)
	}

	// 12. Mid-stream error after rows started logs safely without PII and does not write JSON over CSV.
	midErrCfg := baseCfg
	midErrCfg.Stream = func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ListTenantUsersRow) error) error {
		rows, err := q.ListTenantUsers(ctx, "all")
		if err != nil {
			return err
		}
		if err := emit(rows[0]); err != nil {
			return err
		}
		return errors.New(`mid-stream failure at email=alice@ptown.test name="Dana Skipper"`)
	}
	logBuf.Reset()
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	func() {
		// A broken connection tells the browser that the file is not complete.
		defer func() {
			if got := recover(); got != http.ErrAbortHandler {
				t.Fatalf("mid-stream error must abort the connection, got %v", got)
			}
		}()
		csv.Serve(rec, r, midErrCfg)
	}()
	if rec.Code != http.StatusOK {
		t.Fatalf("mid-stream error after header sent: want 200, got %d", rec.Code)
	}
	if strings.Contains(logBuf.String(), "alice@ptown.test") || strings.Contains(logBuf.String(), "Dana Skipper") {
		t.Fatalf("mid-stream log leaked PII: %s", logBuf.String())
	}

	// 13. Context cancellation by client returns 499 when unstarted and makes no Sentry issue.
	beforeCancelEvents := len(tr.Events())
	cancelCtx, cancel := context.WithCancel(auth.WithIdentity(tenancy.WithTenant(ctx, tenantInfoA), adminIdentity))
	cancel()
	cancelCfg := baseCfg
	cancelCfg.Stream = func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ListTenantUsersRow) error) error {
		return context.Canceled
	}
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`)).WithContext(cancelCtx)
	csv.Serve(rec, r, cancelCfg)
	if rec.Code != 499 {
		t.Fatalf("canceled context: want 499, got %d", rec.Code)
	}
	if len(tr.Events()) != beforeCancelEvents {
		t.Fatalf("canceled context should not create Sentry issues")
	}

	// 14. ValidateFilters internal error returns 500 JSON and logs safely.
	valErrCfg := baseCfg
	valErrCfg.ValidateFilters = func(req csv.Request) error {
		return errors.New("unexpected filter failure for email=alice@ptown.test")
	}
	logBuf.Reset()
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, valErrCfg)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("ValidateFilters internal error: want 500, got %d", rec.Code)
	}
	if strings.Contains(logBuf.String(), "alice@ptown.test") {
		t.Fatalf("ValidateFilters log leaked PII: %s", logBuf.String())
	}

	// 15. Invalid JSON body returns 400 JSON ErrorResponse.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{invalid`))
	r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(r.Context(), tenantInfoA), adminIdentity))
	csv.Serve(rec, r, baseCfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON: want 400, got %d", rec.Code)
	}
	decodeErr(t, rec)

	// 16. Misconfigured Serve returns 500 JSON cleanly.
	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/ptown/api/v1/admin/people/export", strings.NewReader(`{}`))
	csv.Serve(rec, r, csv.Config[gen.ListTenantUsersRow]{Name: "broken"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("misconfigured: want 500, got %d", rec.Code)
	}
}
