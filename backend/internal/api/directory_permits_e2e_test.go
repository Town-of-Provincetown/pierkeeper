package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPermitsDirectoryPreDBGuards(t *testing.T) {
	t.Parallel()
	s := &Server{}

	// 401 when unauthenticated.
	res, err := s.ListPermitsDirectory(context.Background(), ListPermitsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("unauthed ListPermitsDirectory err: %v", err)
	}
	if _, ok := res.(ListPermitsDirectory401Response); !ok {
		t.Fatalf("unauthed response = %T, want 401", res)
	}

	// 403 for non-admin user before DB access.
	tid := uuid.New()
	custCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	custCtx = auth.WithIdentity(custCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "user",
	})
	res, err = s.ListPermitsDirectory(custCtx, ListPermitsDirectoryRequestObject{})
	if err != nil {
		t.Fatalf("customer ListPermitsDirectory err: %v", err)
	}
	if _, ok := res.(ListPermitsDirectory403Response); !ok {
		t.Fatalf("customer response = %T, want 403", res)
	}

	// 400 validation errors with exact field before DB access.
	adminCtx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: tid, Slug: "ptown"})
	adminCtx = auth.WithIdentity(adminCtx, &auth.Identity{
		IdentityID:   uuid.New(),
		MembershipID: uuid.New(),
		TenantID:     tid,
		Role:         "admin",
	})

	badView := "unknown_view"
	badSort := "secret"
	badStage := "made_up_stage"
	badType := "not-a-uuid"
	badYear := "twenty26"
	outOfRangeYear := "1899"

	for _, tc := range []struct {
		name  string
		req   ListPermitsDirectoryRequestObject
		field string
	}{
		{"view", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{View: &badView}}, "view"},
		{"sort", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{Sort: &badSort}}, "sort"},
		{"stage", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{Stage: &badStage}}, "stage"},
		{"type", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{Type: &badType}}, "type"},
		{"year_nan", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{Year: &badYear}}, "year"},
		{"year_range", ListPermitsDirectoryRequestObject{Params: ListPermitsDirectoryParams{Year: &outOfRangeYear}}, "year"},
	} {
		out, err := s.ListPermitsDirectory(adminCtx, tc.req)
		if err != nil {
			t.Fatalf("%s err: %v", tc.name, err)
		}
		badResp, ok := out.(ListPermitsDirectory400JSONResponse)
		if !ok {
			t.Fatalf("%s response = %T, want 400", tc.name, out)
		}
		if badResp.Field == nil || *badResp.Field != tc.field {
			t.Fatalf("%s error field = %v, want %q", tc.name, badResp.Field, tc.field)
		}
	}
}

func TestPermitsDirectoryE2E(t *testing.T) {
	addr, superDSN, _, _, ptownID, glouID := setupTablePrefsEnv(t)
	ctx := context.Background()

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()

	ptownAdminIdent := seedIdentityWithPassword(t, superPool, "pdir-admin@ptown.test", "Harbor Admin", false)
	ptownUserIdent := seedIdentityWithPassword(t, superPool, "pdir-boater@ptown.test", "Alice Mariner", false)
	glouAdminIdent := seedIdentityWithPassword(t, superPool, "pdir-admin@glou.test", "Glou Admin", false)
	glouUserIdent := seedIdentityWithPassword(t, superPool, "pdir-boater@glou.test", "Glou Boater", false)

	var ptownUserID, glouUserID uuid.UUID
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'admin', 'active'), ($3, $4, 'admin', 'active')`,
		ptownID, ptownAdminIdent, glouID, glouAdminIdent,
	); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		ptownID, ptownUserIdent,
	).Scan(&ptownUserID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`,
		glouID, glouUserIdent,
	).Scan(&glouUserID); err != nil {
		t.Fatal(err)
	}

	var ptownGL, glouGL uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4100', 'Permits') RETURNING id`,
		ptownID,
	).Scan(&ptownGL); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO gl_codes (tenant_id, code, description) VALUES ($1, '4200', 'Permits') RETURNING id`,
		glouID,
	).Scan(&glouGL); err != nil {
		t.Fatal(err)
	}

	var mooringTypeID, rackTypeID, glouTypeID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Mooring permit', 'mooring-permit', 12000, $2, true, 'seasonal', 'mooring') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&mooringTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Kayak rack', 'kayak-rack', 5000, $2, true, 'seasonal', 'none') RETURNING id`,
		ptownID, ptownGL,
	).Scan(&rackTypeID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, active, billing_period, spatial_mode)
		 VALUES ($1, 'Gloucester Mooring', 'glou-mooring', 9000, $2, true, 'seasonal', 'mooring') RETURNING id`,
		glouID, glouGL,
	).Scan(&glouTypeID); err != nil {
		t.Fatal(err)
	}

	var appSeq int
	insertApp := func(tid, userID, typeID uuid.UUID, status string, kind *string, waitlisted bool, fieldJSON, note string) uuid.UUID {
		appSeq++
		var id uuid.UUID
		var wlAt any
		if waitlisted {
			wlAt = time.Now().UTC().Add(-time.Duration(appSeq) * time.Minute)
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, kind, status, waitlisted_at, field_values, note)
			 VALUES ($1, $2, $3, $4, $5, $6, $7::timestamptz, $8::jsonb, $9) RETURNING id`,
			tid, userID, typeID, appSeq, kind, status, wlAt, fieldJSON, note,
		).Scan(&id); err != nil {
			t.Fatalf("insert app #%d (%s): %v", appSeq, status, err)
		}
		return id
	}

	insertPermit := func(tid, holderID, typeID uuid.UUID, appID *uuid.UUID, number, status string, conditional bool, startDay, endDay string) uuid.UUID {
		var id uuid.UUID
		var sPtr, ePtr any
		if startDay != "" {
			sPtr = startDay
		}
		if endDay != "" {
			ePtr = endDay
		}
		if err := superPool.QueryRow(ctx,
			`INSERT INTO permits (tenant_id, application_id, holder_user_id, permit_type_id, permit_number, status, conditional, period_start, period_end)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::date, $9::date) RETURNING id`,
			tid, appID, holderID, typeID, number, status, conditional, sPtr, ePtr,
		).Scan(&id); err != nil {
			t.Fatalf("insert permit %s: %v", number, err)
		}
		return id
	}

	insertCharge := func(tid, holderID uuid.UUID, appID, permitID, paymentID *uuid.UUID, status string, amount int) {
		if _, err := superPool.Exec(ctx,
			`INSERT INTO charges (tenant_id, holder_user_id, application_id, permit_id, payment_id, kind, description, amount_cents, gl_code, status)
			 VALUES ($1, $2, $3, $4, $5, 'permit_fee', 'Permit fee', $6, '4100', $7)`,
			tid, holderID, appID, permitID, paymentID, amount, status,
		); err != nil {
			t.Fatalf("insert charge (%s): %v", status, err)
		}
	}

	today := time.Now().UTC()
	end15 := today.AddDate(0, 0, 15).Format("2006-01-02")
	end60 := today.AddDate(0, 0, 60).Format("2006-01-02")
	mooringKind := "point"

	// 1. Linked application + active paid permit with private field_values/note (must join into ONE row & hide secrets).
	appPaid := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, `{"secretField":"must-not-leak"}`, "private applicant note")
	pmPaid := insertPermit(ptownID, ptownUserID, mooringTypeID, &appPaid, "M-PAID-1", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appPaid, &pmPaid, nil, "paid", 12000)
	var fieldID, mooringID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO mooring_fields (tenant_id, name, geom)
		 VALUES ($1, 'East field', ST_GeomFromText('POLYGON((-70.19 42.04,-70.18 42.04,-70.18 42.05,-70.19 42.05,-70.19 42.04))', 4326)) RETURNING id`, ptownID,
	).Scan(&fieldID); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, label, geom, status)
		 VALUES ($1, 'E-101', ST_SetSRID(ST_MakePoint(-70.185, 42.045), 4326), 'assigned') RETURNING id`, ptownID,
	).Scan(&mooringID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx, `UPDATE permits SET mooring_id = $1 WHERE id = $2`, mooringID, pmPaid); err != nil {
		t.Fatal(err)
	}

	// 2. Linked application + pending permit number + owed balance (needs_action & payment_due & active).
	appPend := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, `{}`, "")
	pmPend := insertPermit(ptownID, ptownUserID, rackTypeID, &appPend, "", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appPend, &pmPend, nil, "owed", 5000)

	// 3. Linked active conditional permit ending within 30 days (active & ending_soon & stage=conditional).
	appEnding := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, `{}`, "")
	_ = insertPermit(ptownID, ptownUserID, mooringTypeID, &appEnding, "M-END-1", "active", true, "2026-01-01", end15)

	// 4. Active permit with failed ACH payment (needs_action & payment_due & stage=payment_failed).
	var failedPayID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO payments (tenant_id, holder_user_id, amount_cents, method, channel, status, ach_failed_at)
		 VALUES ($1, $2, 12000, 'us_bank_account', 'online', 'failed', now()) RETURNING id`,
		ptownID, ptownUserID,
	).Scan(&failedPayID); err != nil {
		t.Fatal(err)
	}
	appAch := insertApp(ptownID, ptownUserID, mooringTypeID, "granted", &mooringKind, false, `{}`, "")
	pmAch := insertPermit(ptownID, ptownUserID, mooringTypeID, &appAch, "M-ACH-1", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appAch, &pmAch, &failedPayID, "owed", 12000)

	// 5. Active permit with refunded charge (active only; NOT payment_due).
	appRef := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, `{}`, "")
	pmRef := insertPermit(ptownID, ptownUserID, rackTypeID, &appRef, "K-REF-1", "active", false, "2026-01-01", end60)
	insertCharge(ptownID, ptownUserID, &appRef, &pmRef, nil, "refunded", 5000)

	// 6. Revoked & expired permits + waitlisted + rejected + withdrawn applications.
	appRev := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, `{}`, "")
	_ = insertPermit(ptownID, ptownUserID, rackTypeID, &appRev, "K-REV-1", "revoked", false, "2025-05-01", "2025-10-01")

	appExp := insertApp(ptownID, ptownUserID, rackTypeID, "granted", nil, false, `{}`, "")
	_ = insertPermit(ptownID, ptownUserID, rackTypeID, &appExp, "K-EXP-1", "expired", false, "2025-05-01", "2025-10-01")

	appWait := insertApp(ptownID, ptownUserID, mooringTypeID, "waitlisted", &mooringKind, true, `{}`, "")
	if _, err := superPool.Exec(ctx, `UPDATE permit_applications SET mooring_field_id = $1 WHERE id = $2`, fieldID, appWait); err != nil {
		t.Fatal(err)
	}
	_ = insertApp(ptownID, ptownUserID, rackTypeID, "rejected", nil, false, `{}`, "")
	_ = insertApp(ptownID, ptownUserID, rackTypeID, "withdrawn", nil, false, `{}`, "")

	// 7. Backfilled permit (application_id IS NULL, no charges -> paymentState == nil).
	pmBackfill := insertPermit(ptownID, ptownUserID, rackTypeID, nil, "K-BACK-1", "active", false, "2024-05-01", end60)

	// 8. 17 more submitted applications -> 28 unified ptown records total (>25 pagination).
	for i := 0; i < 17; i++ {
		_ = insertApp(ptownID, ptownUserID, rackTypeID, "submitted", nil, false, `{}`, "")
	}

	// Cross-municipality fixtures in Gloucester (glou).
	appGlou := insertApp(glouID, glouUserID, glouTypeID, "granted", &mooringKind, false, `{}`, "")
	_ = insertPermit(glouID, glouUserID, glouTypeID, &appGlou, "G-1", "active", false, "2026-01-01", end60)
	_ = insertApp(glouID, glouUserID, glouTypeID, "submitted", &mooringKind, false, `{}`, "")

	ptownAdmin := newPrefTestClient(t, addr, "ptown")
	loginPrefClient(t, ptownAdmin, "pdir-admin@ptown.test")
	glouAdmin := newPrefTestClient(t, addr, "glou")
	loginPrefClient(t, glouAdmin, "pdir-admin@glou.test")

	getDirRaw := func(c *prefTestClient, qs string) (int, []byte, PermitsDirectoryPage) {
		r := c.do(http.MethodGet, "/api/v1/admin/permits/directory"+qs, nil)
		defer r.Body.Close()
		var raw []byte
		var page PermitsDirectoryPage
		if r.StatusCode == http.StatusOK {
			var err error
			if err = json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Fatalf("decode permits directory %q: %v", qs, err)
			}
			raw, _ = json.Marshal(page)
		}
		return r.StatusCode, raw, page
	}

	// 1. view=all checks across >25 pages, joined app+permit identity, filterOptions, and no private payload leak.
	code, raw1, allP1 := getDirRaw(ptownAdmin, "?view=all")
	if code != http.StatusOK {
		t.Fatalf("GET view=all status = %d", code)
	}
	if len(allP1.Items) != 25 || allP1.Meta.Total != 28 || allP1.Meta.From != 1 || allP1.Meta.To != 25 {
		t.Fatalf("page1 = len:%d meta:%+v, want len=25 total=28 from=1 to=25", len(allP1.Items), allP1.Meta)
	}
	wantCounts := map[string]int{
		"needs_action": 19, // 17 submitted + pmPend (pending #) + pmAch (payment failed)
		"payment_due":  2,  // pmPend + pmAch (refunded excluded!)
		"active":       6,  // pmPaid + pmPend + appEnding + pmAch + pmRef + pmBackfill
		"ending_soon":  1,  // appEnding (end15)
		"all":          28,
	}
	for k, want := range wantCounts {
		if allP1.Meta.ViewCounts[k] != want {
			t.Fatalf("viewCounts[%q] = %d, want %d (full=%+v)", k, allP1.Meta.ViewCounts[k], want, allP1.Meta.ViewCounts)
		}
	}

	// Verify privacy: raw JSON must never expose fieldValues, note, or charges.
	rawText := string(raw1)
	for _, forbiddenStr := range []string{"secretField", "must-not-leak", "private applicant note", `"fieldValues"`, `"charges"`} {
		if contains := (len(rawText) > 0 && stringContains(rawText, forbiddenStr)); contains {
			t.Fatalf("directory payload leaked private string %q", forbiddenStr)
		}
	}

	// Verify server filterOptions span ALL 28 records regardless of page window.
	if len(allP1.FilterOptions.PermitTypes) != 2 {
		t.Fatalf("filterOptions.permitTypes = %+v, want 2 ptown types", allP1.FilterOptions.PermitTypes)
	}
	if len(allP1.FilterOptions.Years) < 3 {
		t.Fatalf("filterOptions.years = %+v, want >=3 distinct years (2026, 2025, 2024)", allP1.FilterOptions.Years)
	}

	code, _, allP2 := getDirRaw(ptownAdmin, "?view=all&page=2")
	if code != http.StatusOK || len(allP2.Items) != 3 || allP2.Meta.From != 26 || allP2.Meta.To != 28 {
		t.Fatalf("page2 = code:%d len:%d meta:%+v, want 200/3/26..28", code, len(allP2.Items), allP2.Meta)
	}

	seenKeys := map[string]PermitsDirectoryItem{}
	for _, it := range append(allP1.Items, allP2.Items...) {
		if _, dup := seenKeys[it.Key]; dup {
			t.Fatalf("duplicate key across pages: %s", it.Key)
		}
		if it.HolderEmail != "pdir-boater@ptown.test" {
			t.Fatalf("unexpected holderEmail %q on item %s", it.HolderEmail, it.Key)
		}
		if it.PermitTypeName == "Gloucester Mooring" {
			t.Fatalf("gloucester record leaked into ptown")
		}
		seenKeys[it.Key] = it
	}
	if len(seenKeys) != 28 {
		t.Fatalf("distinct items across pages = %d, want 28", len(seenKeys))
	}

	// Verify joined pair M-PAID-1, backfilled K-BACK-1, waitlisted app, and estimated fee on submitted app.
	paidItem := seenKeys[appPaid.String()]
	if paidItem.StatusKind != PermitsDirectoryItemStatusKindPermit || paidItem.Status != "active" ||
		paidItem.PermitNumber == nil || *paidItem.PermitNumber != "M-PAID-1" ||
		paidItem.PaymentState == nil || *paidItem.PaymentState != "paid" ||
		paidItem.FeeCents == nil || *paidItem.FeeCents != 12000 || paidItem.FeeEstimated {
		t.Fatalf("joined paid item mismatch: %+v", paidItem)
	}

	backfillItem := seenKeys["permit-"+pmBackfill.String()]
	if backfillItem.ApplicationId != nil || backfillItem.PaymentState != nil ||
		backfillItem.PermitNumber == nil || *backfillItem.PermitNumber != "K-BACK-1" ||
		backfillItem.Lane != PermitsDirectoryItemLaneDone {
		t.Fatalf("backfilled permit item mismatch: %+v", backfillItem)
	}

	waitItem := seenKeys[appWait.String()]
	// The chart shows a permit at its mooring, and an application at the field that it asks for.
	if paidItem.MooringId == nil || *paidItem.MooringId != mooringID || paidItem.MooringFieldId != nil {
		t.Fatalf("paid item location = %v / %v, want mooring %v", paidItem.MooringId, paidItem.MooringFieldId, mooringID)
	}
	if waitItem.MooringId != nil || waitItem.MooringFieldId == nil || *waitItem.MooringFieldId != fieldID {
		t.Fatalf("waitlist item location = %v / %v, want field %v", waitItem.MooringId, waitItem.MooringFieldId, fieldID)
	}
	if waitItem.WaitlistPosition == nil || *waitItem.WaitlistPosition != 1 || waitItem.WaitlistSize == nil || *waitItem.WaitlistSize != 1 {
		t.Fatalf("waitlist item rank mismatch: %+v", waitItem)
	}

	// 2. Default view (needs_action) & combined type + stage filters.
	code, _, defView := getDirRaw(ptownAdmin, "")
	if code != http.StatusOK || defView.Meta.View != "needs_action" || defView.Meta.Total != 19 {
		t.Fatalf("default view = code:%d view:%q total:%d, want 200/needs_action/19", code, defView.Meta.View, defView.Meta.Total)
	}

	code, _, failedRes := getDirRaw(ptownAdmin, fmt.Sprintf("?view=all&type=%s&stage=payment_failed", mooringTypeID))
	if code != http.StatusOK || failedRes.Meta.Total != 1 || len(failedRes.Items) != 1 || failedRes.Items[0].Key != appAch.String() {
		t.Fatalf("combined type+stage=payment_failed mismatch: code=%d total=%d items=%+v", code, failedRes.Meta.Total, failedRes.Items)
	}

	code, _, year2024 := getDirRaw(ptownAdmin, "?view=all&year=2024")
	if code != http.StatusOK || year2024.Meta.Total != 1 || year2024.Items[0].Key != "permit-"+pmBackfill.String() {
		t.Fatalf("year=2024 mismatch: code=%d items=%+v", code, year2024.Items)
	}

	// 3. Table preferences validation & persistence for "permits".
	validPref := `{"schemaVersion":1,"columns":{"order":["record","holder","type","stage","payment","term","actions"],"hidden":["vessel"]},"density":"compact","activeView":"needs_action","savedViews":[{"id":"due-now","label":"Due now","filters":{"stage":"payment_required"}}]}`
	prefResp := ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/permits", json.RawMessage(validPref))
	prefResp.Body.Close()
	if prefResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT permits table preference status = %d, want 200", prefResp.StatusCode)
	}
	badPref := `{"schemaVersion":1,"columns":{"order":["record","bogus"],"hidden":[]},"density":"comfortable"}`
	badPrefResp := ptownAdmin.do(http.MethodPut, "/api/v1/admin/table-preferences/permits", json.RawMessage(badPref))
	badPrefResp.Body.Close()
	if badPrefResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("PUT invalid permits column status = %d, want 400", badPrefResp.StatusCode)
	}

	// 4. Cross-municipality isolation: Gloucester admin sees only Gloucester's 2 records.
	code, _, glouRes := getDirRaw(glouAdmin, "?view=all")
	if code != http.StatusOK || glouRes.Meta.Total != 2 || len(glouRes.Items) != 2 {
		t.Fatalf("glou view=all = code:%d total:%d len:%d, want 200/2/2", code, glouRes.Meta.Total, len(glouRes.Items))
	}
}

func stringContains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && func() bool {
		for i := 0; i <= len(haystack)-len(needle); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	}())
}
