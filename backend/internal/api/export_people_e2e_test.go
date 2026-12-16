package api

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

func TestExportPeopleDirectoryHelpers(t *testing.T) {
	t.Parallel()

	wantKeys := []string{
		"name",
		"residency",
		"contact",
		"holds",
		"vessels",
		"balance",
		"account",
		"twoFactor",
		"customerSince",
		"mailingAddress",
		"preferredContact",
	}
	if got := peopleExportColumns.Keys(); !slices.Equal(got, wantKeys) {
		t.Fatalf("peopleExportColumns keys = %v, want %v", got, wantKeys)
	}
	if _, err := peopleExportColumns.Resolve([]string{"actions"}); err == nil {
		t.Fatal("expected actions column to be rejected")
	}

	strPtr := func(s string) *string { return &s }
	if got := formatPeopleExportName(gen.ExportPeopleDirectoryRow{DisplayName: strPtr("  Maria Costa  "), Email: "m@test", Phone: "+15085550142"}); got != "Maria Costa" {
		t.Fatalf("name with display name = %q", got)
	}
	if got := formatPeopleExportName(gen.ExportPeopleDirectoryRow{DisplayName: strPtr("   "), Email: "m@test", Phone: "+15085550142"}); got != "m@test" {
		t.Fatalf("name email fallback = %q", got)
	}
	if got := formatPeopleExportName(gen.ExportPeopleDirectoryRow{Phone: "+15085550142"}); got != "(508) 555-0142" {
		t.Fatalf("name phone fallback = %q", got)
	}
	if got := formatPeopleExportName(gen.ExportPeopleDirectoryRow{}); got != "Unnamed" {
		t.Fatalf("name empty fallback = %q", got)
	}

	if got := formatPeopleExportContact(gen.ExportPeopleDirectoryRow{Email: "m@test", Phone: "+15085550142"}); got != "m@test · (508) 555-0142" {
		t.Fatalf("contact email+phone = %q", got)
	}
	if got := formatPeopleExportContact(gen.ExportPeopleDirectoryRow{Email: "m@test"}); got != "m@test" {
		t.Fatalf("contact email only = %q", got)
	}
	if got := formatPeopleExportContact(gen.ExportPeopleDirectoryRow{Phone: "+15085550999"}); got != "(508) 555-0999" {
		t.Fatalf("contact phone only = %q", got)
	}
	if got := formatPeopleExportContact(gen.ExportPeopleDirectoryRow{}); got != "" {
		t.Fatalf("contact empty = %q", got)
	}

	if got := formatPeopleExportPermitHold("P-114", "Mooring permit"); got != "P-114 (Mooring permit)" {
		t.Fatalf("permit hold = %q", got)
	}
	if got := formatPeopleExportPermitHold("", "Dinghy rack"); got != "Pending # (Dinghy rack)" {
		t.Fatalf("pending permit hold = %q", got)
	}
	if got := formatPeopleExportPermitHold("P-114", ""); got != "P-114" {
		t.Fatalf("permit hold no type = %q", got)
	}

	ts := pgtype.Timestamptz{Time: time.Date(2026, time.April, 1, 10, 0, 0, 0, time.UTC), Valid: true}
	if got := formatPeopleExportWaitlistHold(ts, 42, "Mooring permit", "offered"); got != "2026-0042 (Mooring permit, offered)" {
		t.Fatalf("waitlist hold = %q", got)
	}
	if got := formatPeopleExportWaitlistHold(ts, 7, "", "waitlisted"); got != "2026-0007 (waitlisted)" {
		t.Fatalf("waitlist hold no type = %q", got)
	}

	if got := formatPeopleExportBalance(15000, true); got != "$150.00" {
		t.Fatalf("positive balance = %q", got)
	}
	if got := formatPeopleExportBalance(0, true); got != "$0.00" {
		t.Fatalf("zero balance with history = %q", got)
	}
	if got := formatPeopleExportBalance(0, false); got != "" {
		t.Fatalf("zero balance without history = %q", got)
	}

	verified := pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}
	if got := formatPeopleExportAccount(gen.ExportPeopleDirectoryRow{Status: "active", HasAccount: true, Email: "a@test", EmailVerifiedAt: verified, Role: "user"}); got != "Active" {
		t.Fatalf("account active verified = %q", got)
	}
	if got := formatPeopleExportAccount(gen.ExportPeopleDirectoryRow{Status: "active", HasAccount: true, Email: "a@test", Role: "user"}); got != "Active · Unverified" {
		t.Fatalf("account active unverified = %q", got)
	}
	if got := formatPeopleExportAccount(gen.ExportPeopleDirectoryRow{Status: "active", HasAccount: false, Role: "user"}); got != "Active · No sign-in yet" {
		t.Fatalf("account active no account = %q", got)
	}
	if got := formatPeopleExportAccount(gen.ExportPeopleDirectoryRow{Status: "deactivated", HasAccount: true, Email: "a@test", EmailVerifiedAt: verified, Role: "admin"}); got != "Blocked · Staff" {
		t.Fatalf("account blocked staff = %q", got)
	}

	if got := formatPeopleExportTwoFactor(nil); got != "No two-factor" {
		t.Fatalf("twoFactor empty = %q", got)
	}
	if got := formatPeopleExportTwoFactor([]string{"email", "passkey", "totp"}); got != "Two-factor: Email codes, Passkey, Authenticator app" {
		t.Fatalf("twoFactor all = %q", got)
	}

	if got := formatPeopleExportCustomerSince(pgtype.Timestamptz{}); got != "" {
		t.Fatalf("customerSince invalid = %q", got)
	}
	if got := formatPeopleExportCustomerSince(ts); got != "Apr 1, 2026" {
		t.Fatalf("customerSince valid = %q", got)
	}

	if got := formatPeopleExportMailingAddress(nil); got != "" {
		t.Fatalf("mailingAddress nil = %q", got)
	}
	if got := formatPeopleExportMailingAddress([]byte(`{"street":"12 Wharf Rd","city":"Provincetown","state":"MA","zip":"02657"}`)); got != "12 Wharf Rd, Provincetown, MA, 02657" {
		t.Fatalf("mailingAddress formatted = %q", got)
	}

	// Filter defaults and sort direction inheritance.
	qDef, err := parsePeopleExportFilters(csv.Request{})
	if err != nil {
		t.Fatalf("default filters: %v", err)
	}
	if qDef.view != "all" || qDef.sortBy != "name" || qDef.sortDir != "asc" {
		t.Fatalf("unexpected defaults: %+v", qDef)
	}

	qBal, err := parsePeopleExportFilters(csv.Request{Filters: &csv.Filter{SortBy: "balance"}})
	if err != nil {
		t.Fatalf("balance sort filter: %v", err)
	}
	if qBal.sortBy != "balance" || qBal.sortDir != "desc" {
		t.Fatalf("expected balance default desc, got %+v", qBal)
	}

	qNilCrit, err := parsePeopleExportFilters(csv.Request{Filters: &csv.Filter{
		Criteria: map[string]any{"holds": nil, "account": "   ", "kind": "individual"},
	}})
	if err != nil {
		t.Fatalf("nil/blank criteria: %v", err)
	}
	if qNilCrit.holds != "" || qNilCrit.account != "" || qNilCrit.kind != "individual" {
		t.Fatalf("unexpected parsed criteria: %+v", qNilCrit)
	}

	badFilterCases := []struct {
		name      string
		filters   *csv.Filter
		wantField string
	}{
		{"bad view", &csv.Filter{View: "secret"}, "filters.view"},
		{"bad sort", &csv.Filter{SortBy: "password_hash"}, "filters.sortBy"},
		{"unknown criteria key", &csv.Filter{Criteria: map[string]any{"secret": "1"}}, "filters.criteria.secret"},
		{"non-string criteria", &csv.Filter{Criteria: map[string]any{"holds": 42}}, "filters.criteria.holds"},
		{"bad holds", &csv.Filter{Criteria: map[string]any{"holds": "bogus"}}, "filters.criteria.holds"},
		{"bad account", &csv.Filter{Criteria: map[string]any{"account": "bogus"}}, "filters.criteria.account"},
		{"bad kind", &csv.Filter{Criteria: map[string]any{"kind": "alien"}}, "filters.criteria.kind"},
		{"bad residency", &csv.Filter{Criteria: map[string]any{"residency": "alien"}}, "filters.criteria.residency"},
	}
	for _, tc := range badFilterCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parsePeopleExportFilters(csv.Request{Filters: tc.filters})
			ve, ok := err.(*csv.ValidationError)
			if !ok || ve.Field != tc.wantField {
				t.Fatalf("got err=%#v, want ValidationError field=%q", err, tc.wantField)
			}
		})
	}

	// Missing tenant context returns 404 before any DB work.
	srv := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/people/directory/export", bytes.NewReader([]byte(`{}`)))
	rec := httptest.NewRecorder()
	srv.handleExportPeopleDirectoryCSV(rec, req)
	if rec.Code != http.StatusInternalServerError {
		// Store is nil, so csv.Serve catches misconfiguration before Authorize; test with non-nil store in E2E.
		t.Fatalf("nil store status = %d, want 500", rec.Code)
	}
}

func TestExportPeopleDirectoryE2E(t *testing.T) {
	addr, superDSN, server, _, ptownID, glouID := setupTablePrefsEnv(t)
	ctx := context.Background()
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	// Verify direct handler call without tenant context returns 404.
	noTenantRec := httptest.NewRecorder()
	server.handleExportPeopleDirectoryCSV(
		noTenantRec,
		httptest.NewRequest(http.MethodPost, "/api/v1/admin/people/directory/export", bytes.NewReader([]byte(`{}`))),
	)
	if noTenantRec.Code != http.StatusNotFound {
		t.Fatalf("missing tenant status = %d, want 404", noTenantRec.Code)
	}

	// Seed GL codes, permit types, vessel types, and moorings in Provincetown and Gloucester.
	var glPtown, glGlou uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOORING') RETURNING id`, ptownID).Scan(&glPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOORING') RETURNING id`, glouID).Scan(&glGlou); err != nil {
		t.Fatal(err)
	}

	var ptMooringPtown, ptDinghyPtown, ptWaitPtown, ptMooringGlou uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Mooring permit', 'mooring-permit', '', 15000, $2, true, 'seasonal', 'mooring', true)
		RETURNING id`, ptownID, glPtown).Scan(&ptMooringPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Dinghy rack', 'dinghy-rack', '', 7500, $2, true, 'seasonal', 'none', false)
		RETURNING id`, ptownID, glPtown).Scan(&ptDinghyPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Town slip waitlist', 'slip-waitlist', '', 5000, $2, true, 'seasonal', 'none', false)
		RETURNING id`, ptownID, glPtown).Scan(&ptWaitPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Gloucester mooring', 'gl-mooring', '', 10000, $2, true, 'seasonal', 'mooring', false)
		RETURNING id`, glouID, glGlou).Scan(&ptMooringGlou); err != nil {
		t.Fatal(err)
	}

	var vtPtown, vtGlou uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true)
		RETURNING id`, ptownID).Scan(&vtPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		VALUES ($1, 'Skiff', 'skiff', 1, true, true)
		RETURNING id`, glouID).Scan(&vtGlou); err != nil {
		t.Fatal(err)
	}

	var mooringPtownID, offeredMooringPtownID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, reserved_radius_m, status, physical_state, label, permit_number, field_values)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 15, 'assigned', 'unknown', 'M-114', 'P-114', '{}'::jsonb)
		RETURNING id`, ptownID).Scan(&mooringPtownID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, reserved_radius_m, status, physical_state, label, field_values)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326), 15, 'available', 'unknown', 'M-205', '{}'::jsonb)
		RETURNING id`, ptownID).Scan(&offeredMooringPtownID); err != nil {
		t.Fatal(err)
	}

	// Core accounts.
	_ = seedIdentityWithPassword(t, superPool, "super@harbor.app", "Super User", true)
	adminIdent := seedIdentityWithPassword(t, superPool, "admin@ptown.test", "Admin Alpha", false)
	residentIdent := seedIdentityWithPassword(t, superPool, "resident@ptown.test", "Resident Regular", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "admin@glou.test", "Gloucester Admin", false)
	glouOnlyIdent := seedIdentityWithPassword(t, superPool, "only@glou.test", "Gloucester Only Person", false)

	var adminMember, residentMember, glouOnlyMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'admin@ptown.test', 'admin', 'active', '2025-01-05T00:00:00Z')
		RETURNING id`, ptownID, adminIdent).Scan(&adminMember); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'resident@ptown.test', 'user', 'active', '2025-01-06T00:00:00Z')
		RETURNING id`, ptownID, residentIdent).Scan(&residentMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'admin@glou.test', 'admin', 'active')`, glouID, glouAdminIdent); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'only@glou.test', 'user', 'active')
		RETURNING id`, glouID, glouOnlyIdent).Scan(&glouOnlyMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, 'GL-900', 'active')`, glouID, ptMooringGlou, glouOnlyMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', 'Gloucester mooring fee', 99900, '4000-MOORING', 'owed')`, glouID, glouOnlyMember); err != nil {
		t.Fatal(err)
	}

	// 1) Maria Costa: secondary email, private profile field, mailing address, 3 holds (>2, never truncated),
	//    2 global non-removed vessels (1 ptown + 1 glou) + 1 removed vessel, $150.00 ptown owed,
	//    all 3 2FA factor kinds, and a Gloucester town record whose permit & balance must never leak into ptown.
	mariaIdent := seedIdentityWithPassword(t, superPool, "maria.costa@ptown.test", "Maria Costa", false)
	if _, err := superPool.Exec(ctx, `
		UPDATE identities
		SET phone = '+15085550142',
		    profile_values = '{"full_name":"Maria E. Costa","internal_note":"PRIVATE_PROFILE_SECRET_XYZ","mailing_address":{"street":"12 Wharf Rd","street2":"Unit 2","city":"Provincetown","state":"MA","zip":"02657"}}'::jsonb
		WHERE id = $1`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		VALUES ($1, 'maria.alt@example.test', false, now())`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_factors (identity_id, kind, label, credential_id, public_key, sign_count, transports, backup_eligible, backup_state)
		VALUES ($1, 'passkey', 'SecretLaptopLabel123', '\x010203', '\x040506', 1, '{}', false, false)`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_factors (identity_id, kind, label, secret_enc, key_version)
		VALUES ($1, 'totp', 'SecretTotpLabel999', '\x090807', 1)`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_factors (identity_id, kind, label)
		VALUES ($1, 'email', 'SecretEmailFactorLabel')`, mariaIdent); err != nil {
		t.Fatal(err)
	}

	var mariaMember, mariaGlouMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'maria.costa@ptown.test', 'user', 'active', '2024-03-10T12:00:00Z')
		RETURNING id`, ptownID, mariaIdent).Scan(&mariaMember); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'maria.costa@ptown.test', 'user', 'active', '2024-03-11T12:00:00Z')
		RETURNING id`, glouID, mariaIdent).Scan(&mariaGlouMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, mooring_id, created_at)
		VALUES
			($1, $2, $3, 'P-114', 'active', $4, '2026-03-02T12:00:00Z'),
			($1, $5, $3, '', 'active', NULL, '2026-03-01T12:00:00Z')`,
		ptownID, ptMooringPtown, mariaMember, mooringPtownID, ptDinghyPtown); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at, created_at)
		VALUES ($1, $2, $3, 201, 'waitlisted', '2026-03-15T12:00:00Z', '2026-03-15T12:00:00Z')`,
		ptownID, mariaMember, ptWaitPtown); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', 'Mooring renewal', 15000, '4000-MOORING', 'owed')`, ptownID, mariaMember); err != nil {
		t.Fatal(err)
	}
	// Gloucester permit & charge on Maria's Gloucester town record (must never leak into ptown CSV).
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, 'GL-MARIA', 'active')`, glouID, ptMooringGlou, mariaGlouMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', 'Gloucester charge', 77700, '4000-MOORING', 'owed')`, glouID, mariaGlouMember); err != nil {
		t.Fatal(err)
	}
	// Global vessels for Maria: 1 active in ptown, 1 active in glou (count only, name must never leak), 1 removed.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values)
		VALUES
			($1, $2, $3, 'Sailboat', 'sailboat', 'Sea Breeze', 28, false, '{}'::jsonb),
			($1, $4, $5, 'Skiff', 'skiff', 'Secret Foreign Boat', 16, false, '{}'::jsonb)`,
		mariaIdent, ptownID, vtPtown, glouID, vtGlou); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values, removed_at)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Retired Hull', 22, false, '{}'::jsonb, now())`,
		mariaIdent, ptownID, vtPtown); err != nil {
		t.Fatal(err)
	}

	// 2) Email-less phone-only person with display name, offered waitlist, and paid charge ($0.00 balance).
	var phoneOnlyIdent uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identities (display_name, phone, password_hash, status)
		VALUES ('Captain PhoneOnly', '+15085550999', NULL, 'active')
		RETURNING id`).Scan(&phoneOnlyIdent); err != nil {
		t.Fatal(err)
	}
	var phoneOnlyMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, NULL, 'user', 'active', '2025-06-01T12:00:00Z')
		RETURNING id`, ptownID, phoneOnlyIdent).Scan(&phoneOnlyMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, offered_mooring_id, created_at)
		VALUES ($1, $2, $3, 42, 'offered', $4, '2026-04-01T10:00:00Z')`,
		ptownID, phoneOnlyMember, ptMooringPtown, offeredMooringPtownID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'waitlist_fee', 'Waitlist fee', 5000, '4000-MOORING', 'paid')`, ptownID, phoneOnlyMember); err != nil {
		t.Fatal(err)
	}

	// 3) Email-less phone-only person without display name (verifies phone fallback in Name).
	var namelessPhoneIdent uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identities (display_name, phone, password_hash, status)
		VALUES (NULL, '+15085550888', NULL, 'active')
		RETURNING id`).Scan(&namelessPhoneIdent); err != nil {
		t.Fatal(err)
	}
	var namelessPhoneMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, NULL, 'user', 'active', '2025-06-02T12:00:00Z')
		RETURNING id`, ptownID, namelessPhoneIdent).Scan(&namelessPhoneMember); err != nil {
		t.Fatal(err)
	}

	// 4) Unverified customer with formula-trigger cells (=HYPERLINK and +1) for CSV formula neutralization.
	formulaIdent := seedIdentityWithPassword(t, superPool, "formula@ptown.test", `=HYPERLINK("http://evil.test","Click")`, false)
	if _, err := superPool.Exec(ctx, `
		UPDATE identity_emails SET verified_at = NULL WHERE identity_id = $1`, formulaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		UPDATE identities
		SET phone = '+447700900077',
		    profile_values = '{"mailing_address":{"street":"+1 Pier Way","city":"Provincetown","state":"MA","zip":"02657"}}'::jsonb
		WHERE id = $1`, formulaIdent); err != nil {
		t.Fatal(err)
	}
	var formulaMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'formula@ptown.test', 'user', 'active', '2025-07-01T00:00:00Z')
		RETURNING id`, ptownID, formulaIdent).Scan(&formulaMember); err != nil {
		t.Fatal(err)
	}

	// 5) Deactivated staff member with SQL-wildcard characters in name and email.
	deactIdent := seedIdentityWithPassword(t, superPool, "former_staff%1@ptown.test", "Dana_50% Former", false)
	var deactMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'former_staff%1@ptown.test', 'admin', 'deactivated', '2023-02-01T00:00:00Z')
		RETURNING id`, ptownID, deactIdent).Scan(&deactMember); err != nil {
		t.Fatal(err)
	}

	// 6) Seed 26 bulk boaters so total ptown people = 33 (> 25 directory page size).
	const bulkCount = 26
	for i := range bulkCount {
		email := fmt.Sprintf("zboater%02d@ptown.test", i+1)
		name := fmt.Sprintf("Z-Boater %02d", i+1)
		identID := seedIdentityWithPassword(t, superPool, email, name, false)
		var mID uuid.UUID
		if err := superPool.QueryRow(ctx, `
			INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
			VALUES ($1, $2, $3, 'user', 'active', $4)
			RETURNING id`,
			ptownID, identID, email, fmt.Sprintf("2026-01-%02dT12:00:00Z", (i%28)+1)).Scan(&mID); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			if _, err := superPool.Exec(ctx, `
				INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at, created_at)
				VALUES ($1, $2, $3, $4, 'waitlisted', now(), '2026-05-01T12:00:00Z')`,
				ptownID, mID, ptWaitPtown, 100+i); err != nil {
				t.Fatal(err)
			}
		}
	}
	const totalPtown = 33 // admin, resident, maria, phoneOnly, namelessPhone, formula, deact + 26 bulk

	parseCSV := func(raw []byte) [][]string {
		t.Helper()
		if !bytes.HasPrefix(raw, csv.BOM) {
			t.Fatalf("expected UTF-8 BOM prefix, got %x", raw[:min(len(raw), 6)])
		}
		body := raw[len(csv.BOM):]
		if !bytes.HasSuffix(body, []byte("\r\n")) {
			t.Fatalf("expected CRLF ending, got suffix %q", body[max(0, len(body)-10):])
		}
		for i := range body {
			if body[i] == '\n' && (i == 0 || body[i-1] != '\r') {
				t.Fatalf("found bare LF without CR at byte %d", i)
			}
		}
		records, err := stdcsv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		return records
	}

	postExport := func(client *prefTestClient, payload any) (*http.Response, []byte) {
		t.Helper()
		resp := client.do(http.MethodPost, "/api/v1/admin/people/directory/export", payload)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read export response: %v", err)
		}
		return resp, raw
	}

	// 1. Auth and tenancy gates: 401 unauth, 403 non-admin, 403 cross-tenant admin, 403 apex superuser.
	anon := newPrefTestClient(t, addr, "ptown")
	anon.ensureCSRF()
	resp, _ := postExport(anon, map[string]any{})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon export status = %d, want 401", resp.StatusCode)
	}

	residentClient := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, residentClient, "resident@ptown.test")
	resp, _ = postExport(residentClient, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("resident export status = %d, want 403", resp.StatusCode)
	}

	glouCrossClient := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouCrossClient, "admin@glou.test")
	glouCrossClient.base = "http://" + addr + "/ptown"
	resp, _ = postExport(glouCrossClient, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-tenant admin export status = %d, want 403", resp.StatusCode)
	}

	superApex := newPrefTestClient(t, addr, "")
	loginPrefClient(t, superApex, "super@harbor.app")
	resp, _ = postExport(superApex, map[string]any{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("super apex export status = %d, want 403", resp.StatusCode)
	}

	// 2. Superuser inside ptown can export.
	superPtown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superPtown, "super@harbor.app")
	resp, rawSuper := postExport(superPtown, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("super ptown export status = %d, want 200", resp.StatusCode)
	}
	if recs := parseCSV(rawSuper); len(recs) != totalPtown+1 {
		t.Fatalf("super ptown export rows = %d, want %d", len(recs)-1, totalPtown)
	}

	// 3. Town admin unbounded export (>25 rows), headers, BOM, CRLF, and read-only audit/feed check.
	adminTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, adminTown, "admin@ptown.test")

	var auditBefore, feedBefore int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditBefore); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedBefore); err != nil {
		t.Fatal(err)
	}

	resp, rawAll := postExport(adminTown, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin export status = %d, want 200: %s", resp.StatusCode, string(rawAll))
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	_, dispParams, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil || dispParams["filename"] != "ptown-people.csv" {
		t.Fatalf("Content-Disposition = %q (err=%v), want filename ptown-people.csv", resp.Header.Get("Content-Disposition"), err)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", nosniff)
	}

	var auditAfter, feedAfter int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1`, ptownID).Scan(&auditAfter); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1`, ptownID).Scan(&feedAfter); err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore || feedAfter != feedBefore {
		t.Fatalf("read-only export wrote audit/feed rows: audit %d->%d feed %d->%d", auditBefore, auditAfter, feedBefore, feedAfter)
	}

	// Privacy scan on full raw CSV output.
	rawText := string(rawAll)
	for _, forbidden := range []string{
		"$argon2id$",
		"PRIVATE_PROFILE_SECRET_XYZ",
		"mailing_address",
		"Secret Foreign Boat",
		"SecretLaptopLabel123",
		"SecretTotpLabel999",
		"SecretEmailFactorLabel",
		"only@glou.test",
		"GL-900",
		"GL-MARIA",
		"$777.00",
		"$999.00",
	} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("CSV leaked forbidden substring %q", forbidden)
		}
	}

	allRecs := parseCSV(rawAll)
	wantHeaders := []string{
		"Name",
		"Residency",
		"Contact",
		"Holds",
		"Vessels",
		"Balance",
		"Account",
		"Sign-in",
		"Customer since",
		"Mailing address",
		"Preferred contact",
	}
	if !slices.Equal(allRecs[0], wantHeaders) {
		t.Fatalf("headers = %v, want %v", allRecs[0], wantHeaders)
	}
	if len(allRecs)-1 != totalPtown {
		t.Fatalf("exported row count = %d, want %d (>25 unbounded)", len(allRecs)-1, totalPtown)
	}

	rowsByName := make(map[string]map[string]string, len(allRecs)-1)
	for _, rec := range allRecs[1:] {
		m := make(map[string]string, len(wantHeaders))
		for i, h := range wantHeaders {
			m[h] = rec[i]
		}
		rowsByName[m["Name"]] = m
	}

	// Verify Maria Costa cell-by-cell.
	mariaRow, ok := rowsByName["Maria Costa"]
	if !ok {
		t.Fatalf("Maria Costa missing from CSV; names=%v", rowsByName)
	}
	if mariaRow["Residency"] != "" || mariaRow["Preferred contact"] != "" {
		t.Fatalf("Maria schema-pending fields must stay blank: %+v", mariaRow)
	}
	if mariaRow["Contact"] != "maria.costa@ptown.test · (508) 555-0142" {
		t.Fatalf("Maria Contact = %q", mariaRow["Contact"])
	}
	wantMariaHolds := "P-114 (Mooring permit); Pending # (Dinghy rack); 2026-0201 (Town slip waitlist, waitlisted)"
	if mariaRow["Holds"] != wantMariaHolds {
		t.Fatalf("Maria Holds = %q, want %q", mariaRow["Holds"], wantMariaHolds)
	}
	if mariaRow["Vessels"] != "2" {
		t.Fatalf("Maria Vessels = %q, want 2", mariaRow["Vessels"])
	}
	if mariaRow["Balance"] != "$150.00" {
		t.Fatalf("Maria Balance = %q, want $150.00", mariaRow["Balance"])
	}
	if mariaRow["Account"] != "Active" {
		t.Fatalf("Maria Account = %q, want Active", mariaRow["Account"])
	}
	if mariaRow["Sign-in"] != "Two-factor: Email codes, Passkey, Authenticator app" {
		t.Fatalf("Maria Sign-in = %q", mariaRow["Sign-in"])
	}
	if mariaRow["Customer since"] != "Mar 10, 2024" {
		t.Fatalf("Maria Customer since = %q, want Mar 10, 2024", mariaRow["Customer since"])
	}
	if mariaRow["Mailing address"] != "12 Wharf Rd, Unit 2, Provincetown, MA, 02657" {
		t.Fatalf("Maria Mailing address = %q", mariaRow["Mailing address"])
	}

	// Verify email-less phone-only person with display name.
	phoneRow, ok := rowsByName["Captain PhoneOnly"]
	if !ok {
		t.Fatal("Captain PhoneOnly missing from CSV")
	}
	if phoneRow["Contact"] != "(508) 555-0999" {
		t.Fatalf("PhoneOnly Contact = %q", phoneRow["Contact"])
	}
	if phoneRow["Holds"] != "2026-0042 (Mooring permit, offered)" {
		t.Fatalf("PhoneOnly Holds = %q", phoneRow["Holds"])
	}
	if phoneRow["Vessels"] != "0" {
		t.Fatalf("PhoneOnly Vessels = %q, want 0 (never blank)", phoneRow["Vessels"])
	}
	if phoneRow["Balance"] != "$0.00" {
		t.Fatalf("PhoneOnly Balance = %q, want $0.00 (paid history)", phoneRow["Balance"])
	}
	if phoneRow["Account"] != "Active · No sign-in yet" {
		t.Fatalf("PhoneOnly Account = %q", phoneRow["Account"])
	}
	if phoneRow["Sign-in"] != "No two-factor" {
		t.Fatalf("PhoneOnly Sign-in = %q", phoneRow["Sign-in"])
	}

	// Verify email-less phone-only person without display name falls back to formatted phone.
	namelessRow, ok := rowsByName["(508) 555-0888"]
	if !ok {
		t.Fatal("nameless phone-only person missing from CSV")
	}
	if namelessRow["Contact"] != "(508) 555-0888" || namelessRow["Vessels"] != "0" || namelessRow["Balance"] != "" || namelessRow["Account"] != "Active · No sign-in yet" {
		t.Fatalf("nameless phone-only row mismatch: %+v", namelessRow)
	}

	// Verify regular resident has 0 vessels and blank balance (no billing history).
	regRow := rowsByName["Resident Regular"]
	if regRow["Vessels"] != "0" || regRow["Balance"] != "" || regRow["Account"] != "Active" {
		t.Fatalf("regular resident row mismatch: %+v", regRow)
	}

	// Verify deactivated staff member.
	danaRow := rowsByName["Dana_50% Former"]
	if danaRow["Account"] != "Blocked · Staff" || danaRow["Customer since"] != "Feb 1, 2023" {
		t.Fatalf("Dana row mismatch: %+v", danaRow)
	}

	// Verify formula neutralization on =HYPERLINK and +1 mailing address.
	wantFormulaName := `'=HYPERLINK("http://evil.test","Click")`
	formulaRow, ok := rowsByName[wantFormulaName]
	if !ok {
		t.Fatalf("formula-escaped person %q missing from CSV", wantFormulaName)
	}
	if formulaRow["Account"] != "Active · Unverified" {
		t.Fatalf("formula person Account = %q, want Active · Unverified", formulaRow["Account"])
	}
	if formulaRow["Mailing address"] != `'+1 Pier Way, Provincetown, MA, 02657` {
		t.Fatalf("formula person Mailing address = %q", formulaRow["Mailing address"])
	}
	if formulaRow["Contact"] != "formula@ptown.test · +447700900077" {
		t.Fatalf("formula person Contact = %q", formulaRow["Contact"])
	}

	// 4. Custom column order & strict allowlist validation ("actions" and unknown columns rejected).
	resp, rawSub := postExport(adminTown, map[string]any{
		"selectedIds": []string{mariaMember.String()},
		"columns":     []string{"balance", "name", "vessels"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subset columns status = %d", resp.StatusCode)
	}
	subRecs := parseCSV(rawSub)
	if !slices.Equal(subRecs[0], []string{"Balance", "Name", "Vessels"}) {
		t.Fatalf("subset headers = %v", subRecs[0])
	}
	if len(subRecs) != 2 || !slices.Equal(subRecs[1], []string{"$150.00", "Maria Costa", "2"}) {
		t.Fatalf("subset row = %v", subRecs)
	}

	for _, tc := range []struct {
		name      string
		body      map[string]any
		wantField string
	}{
		{"actions column rejected", map[string]any{"columns": []string{"name", "actions"}}, "columns"},
		{"unknown column rejected", map[string]any{"columns": []string{"password_hash"}}, "columns"},
		{"duplicate column rejected", map[string]any{"columns": []string{"name", "name"}}, "columns"},
		{"nil selectedId rejected", map[string]any{"selectedIds": []string{uuid.Nil.String()}}, "selectedIds"},
		{"bad view", map[string]any{"filters": map[string]any{"view": "bogus"}}, "filters.view"},
		{"bad sortBy", map[string]any{"filters": map[string]any{"sortBy": "password_hash"}}, "filters.sortBy"},
		{"bad sortDir", map[string]any{"filters": map[string]any{"sortDir": "sideways"}}, "filters.sortDir"},
		{"unknown criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"secret": "x"}}}, "filters.criteria.secret"},
		{"bad holds criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"holds": "bogus"}}}, "filters.criteria.holds"},
		{"bad account criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"account": "bogus"}}}, "filters.criteria.account"},
		{"bad kind criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"kind": "alien"}}}, "filters.criteria.kind"},
		{"bad residency criteria", map[string]any{"filters": map[string]any{"criteria": map[string]any{"residency": "alien"}}}, "filters.criteria.residency"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b := postExport(adminTown, tc.body)
			var errResp ErrorResponse
			_ = json.Unmarshal(b, &errResp)
			if r.StatusCode != http.StatusBadRequest || errResp.Field == nil || *errResp.Field != tc.wantField {
				t.Fatalf("status=%d err=%+v raw=%s, want 400 field=%q", r.StatusCode, errResp, string(b), tc.wantField)
			}
		})
	}

	// 5. Parity with GET /admin/people/directory across search, views, criteria, and sorting.
	fetchDirectoryNames := func(query string) []string {
		t.Helper()
		r := adminTown.do(http.MethodGet, "/api/v1/admin/people/directory?page=1&pageSize=100"+query, nil)
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET directory %s status=%d", query, r.StatusCode)
		}
		var page PeopleDirectoryPage
		if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
			t.Fatalf("decode directory %s: %v", query, err)
		}
		names := make([]string, len(page.Items))
		for i, it := range page.Items {
			row := gen.ExportPeopleDirectoryRow{
				DisplayName: it.DisplayName,
				Email:       it.Email,
			}
			if it.Phone != nil {
				row.Phone = *it.Phone
			}
			names[i] = csv.SanitizeFormula(formatPeopleExportName(row))
		}
		return names
	}

	fetchExportNames := func(filters map[string]any) []string {
		t.Helper()
		r, b := postExport(adminTown, map[string]any{
			"filters": filters,
			"columns": []string{"name"},
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("POST export filters=%+v status=%d body=%s", filters, r.StatusCode, string(b))
		}
		recs := parseCSV(b)
		names := make([]string, len(recs)-1)
		for i, rec := range recs[1:] {
			names[i] = rec[0]
		}
		return names
	}

	parityCases := []struct {
		name      string
		getQuery  string
		postFilt  map[string]any
		wantCount int
	}{
		{"all default sort", "", map[string]any{}, totalPtown},
		{"holders view", "&view=holders", map[string]any{"view": "holders"}, 1},
		{"waiting view", "&view=waiting", map[string]any{"view": "waiting"}, 5},
		{"balance_due view", "&view=balance_due", map[string]any{"view": "balance_due"}, 1},
		{"no_account view", "&view=no_account", map[string]any{"view": "no_account"}, 2},
		{"organizations view header only", "&view=organizations", map[string]any{"view": "organizations"}, 0},
		{"kind organization header only", "&kind=organization", map[string]any{"criteria": map[string]any{"kind": "organization"}}, 0},
		{"residency resident header only", "&residency=resident", map[string]any{"criteria": map[string]any{"residency": "resident"}}, 0},
		{"phone digits search", "&q=508-555-0142", map[string]any{"q": "508-555-0142"}, 1},
		{"secondary email search", "&q=maria.alt@example.test", map[string]any{"q": "maria.alt@example.test"}, 1},
		{"profile full_name search", "&q=Maria+E.+Costa", map[string]any{"q": "Maria E. Costa"}, 1},
		{"wildcard + deactivated", "&q=50%25&account=deactivated", map[string]any{"q": "50%", "criteria": map[string]any{"account": "deactivated"}}, 1},
		{"account staff", "&account=staff", map[string]any{"criteria": map[string]any{"account": "staff"}}, 2},
		{"combo waiting + waitlisted + active + Z-Boater", "&view=waiting&holds=waitlisted&account=active&q=Z-Boater", map[string]any{"view": "waiting", "q": "Z-Boater", "criteria": map[string]any{"holds": "waitlisted", "account": "active"}}, 3},
		{"sort balance default desc", "&sort=balance", map[string]any{"sortBy": "balance"}, totalPtown},
		{"sort vessels default desc", "&sort=vessels", map[string]any{"sortBy": "vessels"}, totalPtown},
		{"sort customerSince asc", "&sort=customerSince&dir=asc", map[string]any{"sortBy": "customerSince", "sortDir": "asc"}, totalPtown},
		{"sort name desc", "&sort=name&dir=desc", map[string]any{"sortBy": "name", "sortDir": "desc"}, totalPtown},
	}
	for _, tc := range parityCases {
		t.Run("parity/"+tc.name, func(t *testing.T) {
			want := fetchDirectoryNames(tc.getQuery)
			got := fetchExportNames(tc.postFilt)
			if len(got) != tc.wantCount {
				t.Fatalf("count = %d, want %d (got=%v)", len(got), tc.wantCount, got)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("export names mismatch with GET directory:\n got: %v\nwant: %v", got, want)
			}
		})
	}

	// 6. Exact selectedIds bypasses view/q/criteria and enforces RLS against foreign IDs.
	resp, rawSel := postExport(adminTown, map[string]any{
		"selectedIds": []string{
			mariaMember.String(),
			phoneOnlyMember.String(),
			deactMember.String(),
			glouOnlyMember.String(),  // Foreign town ID must be silently excluded by RLS.
			mariaGlouMember.String(), // Maria's foreign town user ID must also be excluded by RLS.
			mariaMember.String(),     // Duplicate ID must emit only once.
		},
		"filters": map[string]any{
			"view":     "holders",
			"q":        "no-such-person",
			"criteria": map[string]any{"account": "active"},
		},
		"columns": []string{"name"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("selectedIds export status = %d", resp.StatusCode)
	}
	selRecs := parseCSV(rawSel)
	wantSelected := []string{"Captain PhoneOnly", "Dana_50% Former", "Maria Costa"}
	gotSelected := make([]string, len(selRecs)-1)
	for i, rec := range selRecs[1:] {
		gotSelected[i] = rec[0]
	}
	if !slices.Equal(gotSelected, wantSelected) {
		t.Fatalf("selectedIds exported = %v, want %v", gotSelected, wantSelected)
	}

	// Foreign-only selectedIds returns header-only CSV (zero rows).
	resp, rawForeignOnly := postExport(adminTown, map[string]any{
		"selectedIds": []string{glouOnlyMember.String()},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("foreign-only selectedIds status = %d", resp.StatusCode)
	}
	if recs := parseCSV(rawForeignOnly); len(recs) != 1 {
		t.Fatalf("foreign-only selectedIds rows = %d, want 0", len(recs)-1)
	}

	// Gloucester admin exports only Gloucester records with glou-people.csv filename.
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "admin@glou.test")
	resp, rawGlou := postExport(glouAdmin, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("glou admin export status = %d", resp.StatusCode)
	}
	_, glouDisp, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil || glouDisp["filename"] != "glou-people.csv" {
		t.Fatalf("glou Content-Disposition = %q", resp.Header.Get("Content-Disposition"))
	}
	glouRecs := parseCSV(rawGlou)
	if len(glouRecs)-1 != 3 { // glouAdmin, glouOnlyMember, mariaGlouMember
		t.Fatalf("glou export rows = %d, want 3", len(glouRecs)-1)
	}
	if strings.Contains(string(rawGlou), "Captain PhoneOnly") || strings.Contains(string(rawGlou), "P-114") {
		t.Fatal("ptown data leaked into Gloucester export")
	}
}
