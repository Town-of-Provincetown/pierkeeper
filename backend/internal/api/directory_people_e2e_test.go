package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func TestPeopleDirectoryHelpersAndPreDBGuards(t *testing.T) {
	t.Parallel()

	if got := formatMailingAddress(nil); got != nil {
		t.Fatalf("expected nil for empty bytes, got %v", *got)
	}
	if got := formatMailingAddress([]byte(`{"street":"  ","city":""}`)); got != nil {
		t.Fatalf("expected nil for blank address fields, got %v", *got)
	}
	gotAddr := formatMailingAddress([]byte(`{"street":"12 Wharf Rd","street2":"Apt 2","city":"Provincetown","state":"MA","zip":"02657"}`))
	if gotAddr == nil || *gotAddr != "12 Wharf Rd, Apt 2, Provincetown, MA, 02657" {
		t.Fatalf("unexpected formatted mailing address: %v", gotAddr)
	}

	if got := peoplePhoneSearchDigits("508-555-0142"); got != "5085550142" {
		t.Fatalf("peoplePhoneSearchDigits = %q", got)
	}
	if got := peoplePhoneSearchDigits("alice-2026"); got != "" {
		t.Fatalf("expected empty phone digits for text query, got %q", got)
	}
	if got := peoplePhoneSearchDigits("12"); got != "" {
		t.Fatalf("expected empty phone digits for <3 digits, got %q", got)
	}

	srv := &Server{}
	ptown := &tenancy.Tenant{ID: uuid.New(), Slug: "ptown", Name: "Provincetown"}

	resp401, err := srv.ListPeopleDirectory(tenancy.WithTenant(context.Background(), ptown), ListPeopleDirectoryRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp401.(ListPeopleDirectory401Response); !ok {
		t.Fatalf("expected 401, got %T", resp401)
	}

	nonAdminCtx := auth.WithIdentity(tenancy.WithTenant(context.Background(), ptown), &auth.Identity{
		IdentityID: uuid.New(),
		TenantID:   ptown.ID,
		Role:       auth.RoleUser,
	})
	resp403, err := srv.ListPeopleDirectory(nonAdminCtx, ListPeopleDirectoryRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp403.(ListPeopleDirectory403Response); !ok {
		t.Fatalf("expected 403, got %T", resp403)
	}

	adminCtx := auth.WithIdentity(tenancy.WithTenant(context.Background(), ptown), &auth.Identity{
		IdentityID: uuid.New(),
		TenantID:   ptown.ID,
		Role:       auth.RoleAdmin,
	})
	badView := DirectoryViewParam("bogus")
	resp400, err := srv.ListPeopleDirectory(adminCtx, ListPeopleDirectoryRequestObject{
		Params: ListPeopleDirectoryParams{View: &badView},
	})
	if err != nil {
		t.Fatal(err)
	}
	badResp, ok := resp400.(ListPeopleDirectory400JSONResponse)
	if !ok || badResp.Field == nil || *badResp.Field != "view" {
		t.Fatalf("expected 400 field=view, got %#v", resp400)
	}
}

func TestPeopleDirectoryE2E(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	var ptownID, wellfleetID uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&ptownID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('wellfleet', 'Wellfleet') RETURNING id`).Scan(&wellfleetID); err != nil {
		t.Fatal(err)
	}

	var glPtown, glWellfleet uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOORING') RETURNING id`, ptownID).Scan(&glPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOORING') RETURNING id`, wellfleetID).Scan(&glWellfleet); err != nil {
		t.Fatal(err)
	}

	var ptMooringPtown, ptWaitPtown, ptMooringWellfleet uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Mooring permit', 'mooring-permit', '', 15000, $2, true, 'seasonal', 'mooring', true)
		RETURNING id`, ptownID, glPtown).Scan(&ptMooringPtown); err != nil {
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
		VALUES ($1, 'Wellfleet mooring', 'wf-mooring', '', 10000, $2, true, 'seasonal', 'mooring', false)
		RETURNING id`, wellfleetID, glWellfleet).Scan(&ptMooringWellfleet); err != nil {
		t.Fatal(err)
	}

	var vtPtown, vtWellfleet uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true)
		RETURNING id`, ptownID).Scan(&vtPtown); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		VALUES ($1, 'Skiff', 'skiff', 1, true, true)
		RETURNING id`, wellfleetID).Scan(&vtWellfleet); err != nil {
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

	// Core accounts
	_ = seedIdentityWithPassword(t, superPool, "super@harbor.app", "Super User", true)
	adminIdent := seedIdentityWithPassword(t, superPool, "admin@ptown.test", "Admin Alpha", false)
	residentIdent := seedIdentityWithPassword(t, superPool, "resident@ptown.test", "Resident Regular", false)
	wellfleetAdminIdent := seedIdentityWithPassword(t, superPool, "admin@wellfleet.test", "Wellfleet Admin", false)
	wellfleetOnlyIdent := seedIdentityWithPassword(t, superPool, "only@wellfleet.test", "Wellfleet Only Person", false)

	var adminMember, residentMember, wellfleetOnlyMember uuid.UUID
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
		VALUES ($1, $2, 'admin@wellfleet.test', 'admin', 'active')`, wellfleetID, wellfleetAdminIdent); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'only@wellfleet.test', 'user', 'active')
		RETURNING id`, wellfleetID, wellfleetOnlyIdent).Scan(&wellfleetOnlyMember); err != nil {
		t.Fatal(err)
	}

	// Wellfleet-only charge & permit (must NEVER leak into ptown counts or items)
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, 'WF-900', 'active')`, wellfleetID, ptMooringWellfleet, wellfleetOnlyMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', 'Wellfleet mooring fee', 99900, '4000-MOORING', 'owed')`, wellfleetID, wellfleetOnlyMember); err != nil {
		t.Fatal(err)
	}

	// Special people in Provincetown:
	// 1) Maria Costa: active permit P-114 + owed balance $250.00 + mailing address + 2 non-removed vessels (1 ptown, 1 wellfleet) + 1 removed vessel + 2FA passkey
	mariaIdent := seedIdentityWithPassword(t, superPool, "maria.costa@ptown.test", "Maria Costa", false)
	if _, err := superPool.Exec(ctx, `
		UPDATE identities
		SET phone = '+15085550142',
		    profile_values = '{"full_name":"Maria E. Costa","mailing_address":{"street":"12 Wharf Rd","street2":"Unit 2","city":"Provincetown","state":"MA","zip":"02657"}}'::jsonb
		WHERE id = $1`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO identity_factors (identity_id, kind, label, credential_id, public_key, sign_count, transports, backup_eligible, backup_state)
		VALUES ($1, 'passkey', 'Laptop', '\x010203', '\x040506', 1, '{}', false, false)`, mariaIdent); err != nil {
		t.Fatal(err)
	}
	var mariaMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'maria.costa@ptown.test', 'user', 'active', '2024-03-10T12:00:00Z')
		RETURNING id`, ptownID, mariaIdent).Scan(&mariaMember); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, mooring_id)
		VALUES ($1, $2, $3, 'P-114', 'active', $4)`, ptownID, ptMooringPtown, mariaMember, mooringPtownID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		VALUES ($1, $2, 'permit_fee', 'Mooring renewal', 25000, '4000-MOORING', 'owed')`, ptownID, mariaMember); err != nil {
		t.Fatal(err)
	}
	// Global vessels for Maria: 1 active in ptown, 1 active in wellfleet (foreign vessel name must NOT leak), 1 removed in ptown.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values)
		VALUES
			($1, $2, $3, 'Sailboat', 'sailboat', 'Sea Breeze', 28, false, '{}'::jsonb),
			($1, $4, $5, 'Skiff', 'skiff', 'Secret Foreign Boat', 16, false, '{}'::jsonb)`,
		mariaIdent, ptownID, vtPtown, wellfleetID, vtWellfleet); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values, removed_at)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Retired Hull', 22, false, '{}'::jsonb, now())`,
		mariaIdent, ptownID, vtPtown); err != nil {
		t.Fatal(err)
	}

	// 2) Phone-only no-account person with offered waitlist + paid charge ($0.00 balance, hasBillingHistory=true)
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

	// 3) Deactivated staff member with SQL-wildcard name to test ILIKE escaping and account=deactivated/staff
	deactIdent := seedIdentityWithPassword(t, superPool, "former_staff%1@ptown.test", "Dana_50% Former", false)
	var deactMember uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status, created_at)
		VALUES ($1, $2, 'former_staff%1@ptown.test', 'admin', 'deactivated', '2023-02-01T00:00:00Z')
		RETURNING id`, ptownID, deactIdent).Scan(&deactMember); err != nil {
		t.Fatal(err)
	}

	// 4) Seed 26 synthetic people (total in ptown = 2 + 3 + 26 = 31 > 25)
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
		// Give first 3 bulk boaters waitlisted applications
		if i < 3 {
			if _, err := superPool.Exec(ctx, `
				INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, waitlisted_at, created_at)
				VALUES ($1, $2, $3, $4, 'waitlisted', now(), '2026-05-01T12:00:00Z')`,
				ptownID, mID, ptWaitPtown, 100+i); err != nil {
				t.Fatal(err)
			}
		}
	}
	const totalPtown = 31 // adminMember, residentMember, mariaMember, phoneOnlyMember, deactMember + 26 bulk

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

	store := db.NewStore(appPool)
	sessions := auth.NewSessionManager(sqlDB, false)
	authsvc := auth.NewService(store, auth.LogMailer{}, func(base, path, raw string) string {
		return base + path + "?token=" + raw
	}, func(slug string) string { return "http://harbor.app/" + slug })
	vesselsvc := vessels.NewService(store)
	profilesvc := profile.NewService(store)
	spatialsvc := spatial.NewService(store)
	appsvc := applications.NewService(store, auth.LogMailer{}, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store))
	financesvc := finance.NewService(store, finance.NewFakeProvider())

	server := NewServer(
		store, authsvc, sessions, spatialsvc, appsvc,
		platform.NewService(store, permits.NewService(store), vesselsvc, profilesvc),
		permits.NewService(store), billing.NewService(store), vesselsvc, profilesvc,
		ingest.NewService(store, nil), documents.NewService(store, nil), financesvc, "", "",
	)
	SuperUsersSignInStrong(server)
	resolver := tenancy.NewPathResolver(NewLookup(store), 0)
	handler := NewRouter(server, resolver, sessions, store, nil, "", "")

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()

	// 1. Auth gates: 401 anon, 403 non-admin resident, 403 cross-tenant admin, 403 apex superuser.
	anon := newPrefTestClient(t, addr, "ptown")
	r := anon.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anon status = %d, want 401", r.StatusCode)
	}

	residentClient := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, residentClient, "resident@ptown.test")
	r = residentClient.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("resident status = %d, want 403", r.StatusCode)
	}

	wellfleetClient := newPrefTestClient(t, addr, "wellfleet")
	loginPrefClient(t, wellfleetClient, "admin@wellfleet.test")
	wellfleetClient.base = "http://" + addr + "/ptown"
	r = wellfleetClient.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-tenant admin status = %d, want 403", r.StatusCode)
	}

	superApex := newPrefTestClient(t, addr, "")
	loginPrefClient(t, superApex, "super@harbor.app")
	r = superApex.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("super apex status = %d, want 403", r.StatusCode)
	}

	// 2. Town admin & standing superuser access in ptown.
	adminTown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, adminTown, "admin@ptown.test")

	superPtown := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, superPtown, "super@harbor.app")
	r = superPtown.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("super ptown status = %d, want 200", r.StatusCode)
	}

	// 3. Invalid parameter rejection (400 ErrorResponse { field, message }).
	for _, tc := range []struct{ query, wantField string }{
		{"page=0", "page"},
		{"page=abc", "page"},
		{"pageSize=101", "pageSize"},
		{"view=secret", "view"},
		{"sort=password_hash", "sort"},
		{"dir=sideways", "dir"},
		{"holds=bogus", "holds"},
		{"account=bogus", "account"},
		{"kind=alien", "kind"},
		{"residency=alien", "residency"},
		{"q=" + strings.Repeat("a", 201), "q"},
	} {
		r = adminTown.do(http.MethodGet, "/api/v1/admin/people/directory?"+tc.query, nil)
		var errResp ErrorResponse
		_ = json.NewDecoder(r.Body).Decode(&errResp)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest || errResp.Field == nil || *errResp.Field != tc.wantField {
			t.Fatalf("invalid %s: status=%d err=%+v", tc.query, r.StatusCode, errResp)
		}
	}

	// 4. Multi-page results + viewCounts + Wellfleet isolation check.
	decodeDir := func(path string) PeopleDirectoryPage {
		t.Helper()
		resp := adminTown.do(http.MethodGet, path, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", path, resp.StatusCode)
		}
		var out PeopleDirectoryPage
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	p1 := decodeDir("/api/v1/admin/people/directory?page=1&pageSize=25")
	if len(p1.Items) != 25 || p1.Meta.Total != totalPtown || p1.Meta.From != 1 || p1.Meta.To != 25 {
		t.Fatalf("page 1 meta=%+v len=%d", p1.Meta, len(p1.Items))
	}
	wantViewCounts := map[string]int{
		"all":           totalPtown,
		"holders":       1,
		"waiting":       4,
		"balance_due":   1,
		"no_account":    1,
		"organizations": 0,
	}
	for k, want := range wantViewCounts {
		if p1.Meta.ViewCounts[k] != want {
			t.Fatalf("viewCounts[%q] = %d, want %d (all=%+v)", k, p1.Meta.ViewCounts[k], want, p1.Meta.ViewCounts)
		}
	}

	p2 := decodeDir("/api/v1/admin/people/directory?page=2&pageSize=25")
	if len(p2.Items) != totalPtown-25 || p2.Meta.From != 26 || p2.Meta.To != totalPtown {
		t.Fatalf("page 2 meta=%+v len=%d", p2.Meta, len(p2.Items))
	}
	p1IDs := make(map[uuid.UUID]bool, len(p1.Items))
	for _, it := range p1.Items {
		p1IDs[it.Id] = true
		if it.Id == wellfleetOnlyMember {
			t.Fatalf("wellfleet user leaked into ptown directory")
		}
	}
	for _, it := range p2.Items {
		if p1IDs[it.Id] {
			t.Fatalf("duplicate user across pages: %s", it.Id)
		}
		if it.Id == wellfleetOnlyMember {
			t.Fatalf("wellfleet user leaked into ptown page 2")
		}
	}

	// 5. Field-level accuracy for Maria, PhoneOnly, and Regular resident.
	mariaPage := decodeDir("/api/v1/admin/people/directory?q=508-555-0142")
	if len(mariaPage.Items) != 1 || mariaPage.Items[0].Id != mariaMember {
		t.Fatalf("phone search expected Maria, got %+v", mariaPage.Items)
	}
	maria := mariaPage.Items[0]
	if maria.VesselCount != 2 {
		t.Fatalf("Maria VesselCount = %d, want 2 (1 ptown + 1 wellfleet active, excluding removed)", maria.VesselCount)
	}
	if maria.BalanceCents != 25000 || !maria.HasBillingHistory {
		t.Fatalf("Maria balance=%d history=%v", maria.BalanceCents, maria.HasBillingHistory)
	}
	if maria.MailingAddress == nil || *maria.MailingAddress != "12 Wharf Rd, Unit 2, Provincetown, MA, 02657" {
		t.Fatalf("Maria mailingAddress = %v", maria.MailingAddress)
	}
	if maria.Residency != nil || maria.PreferredContact != nil {
		t.Fatalf("expected nil Schema pending fields, got residency=%v preferredContact=%v", maria.Residency, maria.PreferredContact)
	}
	if len(maria.Holds) != 1 || maria.Holds[0].Kind != PeopleDirectoryHoldKindPermit || maria.Holds[0].Label != "P-114" || maria.Holds[0].Href != "/console/permits/P-114" {
		t.Fatalf("Maria holds = %+v", maria.Holds)
	}
	if maria.Holds[0].MooringId == nil || *maria.Holds[0].MooringId != mooringPtownID {
		t.Fatalf("Maria hold mooringId = %v, want %v", maria.Holds[0].MooringId, mooringPtownID)
	}
	if !slices.Contains(maria.TwoFactorKinds, FactorKind("passkey")) {
		t.Fatalf("Maria twoFactorKinds = %+v", maria.TwoFactorKinds)
	}

	// Search by profile_values->>'full_name' ("Maria E. Costa") also finds Maria.
	byProfileName := decodeDir("/api/v1/admin/people/directory?q=Maria+E.+Costa")
	if len(byProfileName.Items) != 1 || byProfileName.Items[0].Id != mariaMember {
		t.Fatalf("profile full_name search failed: %+v", byProfileName.Items)
	}

	// PhoneOnly: no_account view, offered hold, paid charge ($0.00 distinct from —).
	noAcct := decodeDir("/api/v1/admin/people/directory?view=no_account")
	if len(noAcct.Items) != 1 || noAcct.Items[0].Id != phoneOnlyMember {
		t.Fatalf("no_account view = %+v", noAcct.Items)
	}
	po := noAcct.Items[0]
	if po.HasAccount || po.BalanceCents != 0 || !po.HasBillingHistory {
		t.Fatalf("phoneOnly account/balance mismatch: %+v", po)
	}
	if len(po.Holds) != 1 || po.Holds[0].Kind != PeopleDirectoryHoldKindOffered || po.Holds[0].Label != "2026-0042" {
		t.Fatalf("phoneOnly holds = %+v", po.Holds)
	}

	// Regular resident: no charges -> hasBillingHistory=false (renders —, not $0.00).
	regPage := decodeDir("/api/v1/admin/people/directory?q=resident@ptown.test")
	if len(regPage.Items) != 1 || regPage.Items[0].BalanceCents != 0 || regPage.Items[0].HasBillingHistory || regPage.Items[0].MailingAddress != nil {
		t.Fatalf("resident billing/address mismatch: %+v", regPage.Items)
	}

	// 6. Combined view + search + filters + viewCounts consistency + wildcard escaping.
	wild := decodeDir("/api/v1/admin/people/directory?q=" + strings.ReplaceAll("50%", "%", "%25") + "&account=deactivated")
	if len(wild.Items) != 1 || wild.Items[0].Id != deactMember || wild.Meta.Total != 1 || wild.Meta.ViewCounts["all"] != 1 {
		t.Fatalf("wildcard + account=deactivated = %+v", wild)
	}

	staffPage := decodeDir("/api/v1/admin/people/directory?account=staff")
	if staffPage.Meta.Total != 2 { // adminMember + deactMember
		t.Fatalf("account=staff total=%d, want 2", staffPage.Meta.Total)
	}

	combo := decodeDir("/api/v1/admin/people/directory?view=waiting&holds=waitlisted&account=active&q=Z-Boater")
	if combo.Meta.Total != 3 || combo.Meta.ViewCounts["waiting"] != 3 || combo.Meta.ViewCounts["holders"] != 0 {
		t.Fatalf("combo meta = %+v", combo.Meta)
	}

	// Empty-safe Schema pending tabs and filters.
	orgs := decodeDir("/api/v1/admin/people/directory?view=organizations")
	if len(orgs.Items) != 0 || orgs.Meta.Total != 0 {
		t.Fatalf("organizations view = %+v", orgs)
	}
	orgKind := decodeDir("/api/v1/admin/people/directory?kind=organization")
	if len(orgKind.Items) != 0 || orgKind.Meta.Total != 0 {
		t.Fatalf("kind=organization = %+v", orgKind)
	}
	resFilter := decodeDir("/api/v1/admin/people/directory?residency=resident")
	if len(resFilter.Items) != 0 || resFilter.Meta.Total != 0 {
		t.Fatalf("residency=resident = %+v", resFilter)
	}

	// 7. Deterministic sorting by balance, vessels, and customerSince.
	byBalance := decodeDir("/api/v1/admin/people/directory?sort=balance&dir=desc&pageSize=5")
	if byBalance.Items[0].Id != mariaMember {
		t.Fatalf("sort=balance desc first=%s, want Maria (%s)", byBalance.Items[0].Id, mariaMember)
	}
	byVessels := decodeDir("/api/v1/admin/people/directory?sort=vessels&dir=desc&pageSize=5")
	if byVessels.Items[0].Id != mariaMember {
		t.Fatalf("sort=vessels desc first=%s, want Maria (%s)", byVessels.Items[0].Id, mariaMember)
	}
	byOldest := decodeDir("/api/v1/admin/people/directory?sort=customerSince&dir=asc&pageSize=5")
	if byOldest.Items[0].Id != deactMember {
		t.Fatalf("sort=customerSince asc first=%s, want Dana (%s)", byOldest.Items[0].Id, deactMember)
	}

	// 8. Verify Wellfleet admin sees only Wellfleet people (RLS backstop).
	wfResp := adminTown
	_ = wfResp
	wellfleetSameOrigin := newPrefTestClient(t, addr, "wellfleet")
	loginPrefClient(t, wellfleetSameOrigin, "admin@wellfleet.test")
	r = wellfleetSameOrigin.do(http.MethodGet, "/api/v1/admin/people/directory", nil)
	var wfPage PeopleDirectoryPage
	if err := json.NewDecoder(r.Body).Decode(&wfPage); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if wfPage.Meta.Total != 2 {
		t.Fatalf("wellfleet total=%d, want 2", wfPage.Meta.Total)
	}

	// 9. Canonical "people" table preferences work end-to-end (including all FilterKeys).
	r = adminTown.do(http.MethodPut, "/api/v1/admin/table-preferences/people", map[string]any{
		"schemaVersion": 1,
		"columns": map[string]any{
			"order":  []string{"name", "balance", "holds", "residency", "contact", "vessels", "account", "twoFactor", "customerSince", "mailingAddress", "preferredContact", "actions"},
			"hidden": []string{"customerSince", "mailingAddress", "preferredContact"},
		},
		"density":    "compact",
		"activeView": "holders",
		"savedViews": []map[string]any{
			{
				"id":    "waiting-individuals",
				"label": "Waiting individuals",
				"filters": map[string]any{
					"view":      "waiting",
					"holds":     "waitlisted",
					"account":   "active",
					"kind":      "individual",
					"residency": "unknown",
				},
			},
		},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PUT /admin/table-preferences/people status=%d", r.StatusCode)
	}

	// 10. Existing unpaged picker endpoint GET /api/v1/admin/users stays intact and returns >25 rows.
	r = adminTown.do(http.MethodGet, "/api/v1/admin/users", nil)
	var unpaged []AdminUser
	if err := json.NewDecoder(r.Body).Decode(&unpaged); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK || len(unpaged) != totalPtown {
		t.Fatalf("GET /admin/users status=%d len=%d, want %d", r.StatusCode, len(unpaged), totalPtown)
	}
}
