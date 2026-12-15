package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
)

// TestExpirationSweepE2E exercises slice 3a: the daily permit-expiration sweep drives mooring
// statuses through grace → expired, hands a freed mooring to the next waitlisted applicant
// (offered_mooring_id), and grant-on-accept / re-offer-on-decline at that exact spot. The world
// is built through the real API (harbor + field + apply → approve → grant); the sweep is then
// driven against the applications.Service with an INJECTED `today` so we can simulate time
// passing without waiting. A separate sub-test covers the manual run endpoint.
func TestExpirationSweepE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	poly := map[string]any{"type": "Polygon", "coordinates": [][][]float64{{{-70.19, 42.04}, {-70.17, 42.04}, {-70.17, 42.06}, {-70.19, 42.06}, {-70.19, 42.04}}}}
	point := func(lng, lat float64) map[string]any {
		return map[string]any{"type": "Point", "coordinates": []float64{lng, lat}}
	}

	// A service handle to drive ProcessExpirations with an injected `today`. mail is unused
	// (best-effort sends are no-ops against the LogMailer-equivalent; we assert on DB state).
	svc := applications.NewService(e.store, e.mail, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(e.store))

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/harbors", obj("name", "Main Harbor", "geom", poly)); r.StatusCode != 200 {
		t.Fatalf("create harbor: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/mooring-fields", obj("name", "Field A", "geom", fieldPoly)); r.StatusCode != 200 {
		t.Fatalf("create mooring field: %d", r.StatusCode)
	}

	// Make the built-in Mooring type RENEWABLE with a 14-day grace. Capacity stays unlimited and
	// waitlist_mode 'none' so every normal apply takes the clean submitted → approve → grant
	// path; the waitlist subtests put a SECOND applicant on the waitlist explicitly via the HM
	// Waitlist action (resetting waitlist_mode back to 'none' afterward so later subtests' first
	// applies aren't auto-waitlisted by the side effect).
	if _, err := e.superPool.Exec(ctx,
		`UPDATE permit_types SET renewable=true, renewal_grace_days=14,
		   waitlist_mode='none', capacity_mode='unlimited'
		 WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID); err != nil {
		t.Fatalf("make mooring type renewable: %v", err)
	}
	// resetMooringWaitlistMode puts the mooring type's waitlist policy back to 'none' (the HM
	// Waitlist action flips it to 'always' as a side effect).
	resetMooringWaitlistMode := func() {
		if _, err := e.superPool.Exec(ctx,
			`UPDATE permit_types SET waitlist_mode='none' WHERE tenant_id=$1 AND spatial_mode='mooring'`, e.tenantID); err != nil {
			t.Fatalf("reset mooring waitlist mode: %v", err)
		}
	}

	dbStatus := func(appID string) string {
		var s string
		if err := e.superPool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id=$1`, appID).Scan(&s); err != nil {
			t.Fatalf("app status %s: %v", appID, err)
		}
		return s
	}
	mooringStatus := func(mid string) string {
		var s string
		if err := e.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id=$1`, mid).Scan(&s); err != nil {
			t.Fatalf("mooring status %s: %v", mid, err)
		}
		return s
	}
	permitStatusFor := func(appID string) string {
		var s string
		if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE application_id=$1`, appID).Scan(&s); err != nil {
			t.Fatalf("permit status for app %s: %v", appID, err)
		}
		return s
	}
	mooringFor := func(appID string) string {
		var mid string
		if err := e.superPool.QueryRow(ctx, `SELECT mooring_id::text FROM permit_applications WHERE id=$1`, appID).Scan(&mid); err != nil {
			t.Fatalf("mooring_id for app %s: %v", appID, err)
		}
		return mid
	}
	// setPeriodEnd forces a granted permit's period_end (the seam for injecting "time passing").
	setPeriodEnd := func(appID string, d time.Time) {
		if _, err := e.superPool.Exec(ctx, `UPDATE permits SET period_end=$2 WHERE application_id=$1`, appID, d); err != nil {
			t.Fatalf("set period_end for app %s: %v", appID, err)
		}
	}

	// grantPoint applies (anonymous), approves, and grants a point mooring at the given coords.
	grantPoint := func(c *client, email string, lng, lat float64, permit string) string {
		var res struct{ Id, Status string }
		decode(t, c.post("/api/v1/applications", obj(
			"kind", "point", "point", point(lng, lat), "phone", "555-0100", "profile", reqProfile(),
			"vessel", obj("name", "Sea Breeze", "type", "sailboat", "loaFt", 28.0),
			"applicant", obj("email", email, "displayName", "Bo"),
		)), &res)
		if res.Id == "" || res.Status != "submitted" {
			t.Fatalf("grantPoint apply: %+v", res)
		}
		if r := admin.post("/api/v1/admin/applications/"+res.Id+"/approve", obj("note", "ok")); r.StatusCode != 204 {
			t.Fatalf("approve %s: %d", res.Id, r.StatusCode)
		}
		if r := admin.post("/api/v1/admin/applications/"+res.Id+"/grant", obj("permitNumber", permit)); r.StatusCode != 204 {
			t.Fatalf("grant %s: %d", res.Id, r.StatusCode)
		}
		return res.Id
	}

	// waitlistMooringApp registers a user, submits a point mooring application, and puts it on
	// the waitlist via the HM Waitlist action (resetting the type's waitlist_mode afterward).
	// Returns the user client + application id (now status 'waitlisted').
	waitlistMooringApp := func(email string, lng, lat float64) (*client, string) {
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		completeProfile(t, c)
		var res struct{ Id, Status string }
		decode(t, c.post("/api/v1/applications", obj(
			"kind", "point", "point", point(lng, lat), "phone", "555-0200",
			"vessel", obj("name", "Wave Rider", "type", "powerboat", "loaFt", 24.0),
		)), &res)
		if res.Id == "" || res.Status != "submitted" {
			t.Fatalf("%s apply: %+v", email, res)
		}
		if r := admin.post("/api/v1/admin/applications/"+res.Id+"/waitlist", obj("note", "queue")); r.StatusCode != 204 {
			t.Fatalf("waitlist %s: %d", email, r.StatusCode)
		}
		resetMooringWaitlistMode()
		if got := dbStatus(res.Id); got != "waitlisted" {
			t.Fatalf("%s should be waitlisted, got %q", email, got)
		}
		return c, res.Id
	}

	today := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)

	// --- grace → expired_reserved; renewal → assigned. ---
	t.Run("grace_then_renew", func(t *testing.T) {
		appID := grantPoint(e.anon(t, ptown), "grace@x.test", -70.178, 42.046, "G-1")
		mid := mooringFor(appID)
		if got := mooringStatus(mid); got != "assigned" {
			t.Fatalf("granted mooring status=%q, want assigned", got)
		}

		// period_end was 5 days ago → in grace (grace=14d). Sweep reserves the mooring.
		setPeriodEnd(appID, today.AddDate(0, 0, -5))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (grace): %v", err)
		}
		if got := mooringStatus(mid); got != "expired_reserved" {
			t.Fatalf("in-grace mooring status=%q, want expired_reserved", got)
		}
		if got := permitStatusFor(appID); got != "active" {
			t.Fatalf("in-grace permit status=%q, want active (still in grace)", got)
		}
		// Idempotent: a second sweep on the same day doesn't change anything.
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (grace, repeat): %v", err)
		}
		if got := mooringStatus(mid); got != "expired_reserved" {
			t.Fatalf("idempotent grace mooring status=%q, want expired_reserved", got)
		}

		// Renew: period_end moves into the future (today ≤ period_end) → mooring back to assigned.
		setPeriodEnd(appID, today.AddDate(0, 0, 30))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (renewed): %v", err)
		}
		if got := mooringStatus(mid); got != "assigned" {
			t.Fatalf("renewed mooring status=%q, want assigned", got)
		}
		if got := permitStatusFor(appID); got != "active" {
			t.Fatalf("renewed permit status=%q, want active", got)
		}
	})

	// --- lapsed + no waitlist → permit expired + mooring expired (hidden from public /map). ---
	t.Run("lapsed_no_waitlist", func(t *testing.T) {
		appID := grantPoint(e.anon(t, ptown), "lapse@x.test", -70.179, 42.047, "L-1")
		mid := mooringFor(appID)

		// period_end + grace both in the past → lapsed. No waitlisted applicant exists.
		setPeriodEnd(appID, today.AddDate(0, 0, -30))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (lapsed): %v", err)
		}
		if got := permitStatusFor(appID); got != "expired" {
			t.Fatalf("lapsed permit status=%q, want expired", got)
		}
		if got := mooringStatus(mid); got != "expired" {
			t.Fatalf("lapsed mooring status=%q, want expired (hidden)", got)
		}

		// Visible on the public /map (#159: expired moorings stay visible to visitors).
		if !e.publicMapHasMooring(t, ptown, mid) {
			t.Fatalf("expired mooring %s should remain visible on the public /map", mid)
		}

		// Idempotent: re-running doesn't re-expire (permit already expired → guarded no-op).
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (lapsed, repeat): %v", err)
		}
		if got := permitStatusFor(appID); got != "expired" {
			t.Fatalf("idempotent lapsed permit status=%q, want expired", got)
		}
		if got := mooringStatus(mid); got != "expired" {
			t.Fatalf("idempotent lapsed mooring status=%q, want expired", got)
		}
	})

	// --- lapsed + waitlist → exact-spot offer → accept grants at that mooring (pending #). ---
	t.Run("lapsed_offer_accept", func(t *testing.T) {
		holder := grantPoint(e.anon(t, ptown), "holder@x.test", -70.180, 42.050, "H-1")
		mid := mooringFor(holder)

		// A second applicant is put on the waitlist by the HM.
		waiter, waiterID := waitlistMooringApp("waiter@x.test", -70.181, 42.051)
		wres := struct{ Id string }{Id: waiterID}

		// Lapse the holder's permit. The sweep expires it and hands the EXACT freed mooring to
		// the waiter (offered + offered_mooring_id = mid; mooring → applied_for).
		setPeriodEnd(holder, today.AddDate(0, 0, -30))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (lapsed+waitlist): %v", err)
		}
		if got := permitStatusFor(holder); got != "expired" {
			t.Fatalf("lapsed holder permit status=%q, want expired", got)
		}
		if got := dbStatus(wres.Id); got != "offered" {
			t.Fatalf("waiter status=%q, want offered", got)
		}
		var offeredMooring string
		if err := e.superPool.QueryRow(ctx, `SELECT offered_mooring_id::text FROM permit_applications WHERE id=$1`, wres.Id).Scan(&offeredMooring); err != nil {
			t.Fatalf("offered_mooring_id: %v", err)
		}
		if offeredMooring != mid {
			t.Fatalf("offered_mooring_id=%q, want the freed mooring %q", offeredMooring, mid)
		}
		if got := mooringStatus(mid); got != "applied_for" {
			t.Fatalf("freed mooring status=%q, want applied_for (reserved for the offer)", got)
		}
		// Idempotent: a second sweep doesn't double-offer (waiter already offered, not waitlisted).
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (repeat): %v", err)
		}
		if got := dbStatus(wres.Id); got != "offered" {
			t.Fatalf("idempotent waiter status=%q, want offered", got)
		}

		// Accept → granted DIRECTLY at the freed mooring with an EMPTY (pending) permit number.
		if r := waiter.post("/api/v1/applications/"+wres.Id+"/accept-offer", nil); r.StatusCode != 204 {
			t.Fatalf("accept-offer: %d", r.StatusCode)
		}
		if got := dbStatus(wres.Id); got != "granted" {
			t.Fatalf("accepted waiter status=%q, want granted", got)
		}
		if got := mooringStatus(mid); got != "assigned" {
			t.Fatalf("accepted mooring status=%q, want assigned", got)
		}
		// The accepting application now points at the inherited mooring, offer pointer cleared.
		if got := mooringFor(wres.Id); got != mid {
			t.Fatalf("accepted app mooring_id=%q, want inherited %q", got, mid)
		}
		var stillOffered *string
		if err := e.superPool.QueryRow(ctx, `SELECT offered_mooring_id::text FROM permit_applications WHERE id=$1`, wres.Id).Scan(&stillOffered); err != nil {
			t.Fatalf("offered_mooring_id after accept: %v", err)
		}
		if stillOffered != nil {
			t.Fatalf("offered_mooring_id should be cleared after accept, got %v", *stillOffered)
		}
		// The granted permit landed with an empty (pending) number + counts in the pending badge.
		var permitNum string
		if err := e.superPool.QueryRow(ctx, `SELECT permit_number FROM permits WHERE application_id=$1`, wres.Id).Scan(&permitNum); err != nil {
			t.Fatalf("permit number for accepted waiter: %v", err)
		}
		if permitNum != "" {
			t.Fatalf("accepted permit number=%q, want empty (pending)", permitNum)
		}
	})

	// --- lapsed + waitlist → decline (stay) re-offers the SAME mooring to the next in line. ---
	t.Run("lapsed_offer_decline_reoffers", func(t *testing.T) {
		holder := grantPoint(e.anon(t, ptown), "holder2@x.test", -70.182, 42.050, "H-2")
		mid := mooringFor(holder)

		// Two waiters queue (FIFO): w1 then w2.
		w1, w1ID := waitlistMooringApp("w1@x.test", -70.1805, 42.0505)
		_, w2ID := waitlistMooringApp("w2@x.test", -70.1815, 42.0515)

		// Lapse → exact-spot offer to w1 (FIFO).
		setPeriodEnd(holder, today.AddDate(0, 0, -30))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if got := dbStatus(w1ID); got != "offered" {
			t.Fatalf("w1 status=%q, want offered", got)
		}

		// w1 declines (stay): the SAME freed mooring is re-offered to w2; w1 returns to waitlisted.
		if r := w1.post("/api/v1/applications/"+w1ID+"/decline-offer", obj("stay", true)); r.StatusCode != 204 {
			t.Fatalf("decline-offer: %d", r.StatusCode)
		}
		if got := dbStatus(w1ID); got != "waitlisted" {
			t.Fatalf("w1 after decline-stay status=%q, want waitlisted", got)
		}
		if got := dbStatus(w2ID); got != "offered" {
			t.Fatalf("w2 status=%q, want offered (re-offered the same freed mooring)", got)
		}
		var w2Offered string
		if err := e.superPool.QueryRow(ctx, `SELECT offered_mooring_id::text FROM permit_applications WHERE id=$1`, w2ID).Scan(&w2Offered); err != nil {
			t.Fatalf("w2 offered_mooring_id: %v", err)
		}
		if w2Offered != mid {
			t.Fatalf("w2 offered_mooring_id=%q, want the same freed mooring %q", w2Offered, mid)
		}
		// w1's offer pointer is cleared.
		var w1Offered *string
		if err := e.superPool.QueryRow(ctx, `SELECT offered_mooring_id::text FROM permit_applications WHERE id=$1`, w1ID).Scan(&w1Offered); err != nil {
			t.Fatalf("w1 offered_mooring_id: %v", err)
		}
		if w1Offered != nil {
			t.Fatalf("w1 offered_mooring_id should be cleared, got %v", *w1Offered)
		}
		if got := mooringStatus(mid); got != "applied_for" {
			t.Fatalf("re-offered mooring status=%q, want applied_for", got)
		}
	})

	// --- non-mooring (none) lapsed + waitlist → offerTopWaitlisted fires (no mooring change). ---
	t.Run("lapsed_none_offers_top_waitlisted", func(t *testing.T) {
		var pt struct {
			ID     string `json:"id"`
			Fields []struct {
				ID string `json:"id"`
			} `json:"fields"`
		}
		decode(t, admin.post("/api/v1/admin/permit-types", obj(
			"name", "Sticker EXP", "priceCents", 0, "glCodeId", glCodeID(t, admin, "9100-EXP"), "active", true,
			"billingPeriod", "annual", "spatialMode", "none",
			"waitlistMode", "when_full", "capacityMode", "fixed", "capacity", 1,
			"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
		)), &pt)
		if pt.ID == "" {
			t.Fatalf("create none type: %+v", pt)
		}

		applyNone := func(c *client) string {
			var res struct{ Id string }
			decode(t, c.post("/api/v1/applications", obj("permitTypeId", pt.ID, "fieldValues", obj(pt.Fields[0].ID, "hi"))), &res)
			if res.Id == "" {
				t.Fatalf("none apply empty id")
			}
			return res.Id
		}

		u1 := e.client(t, ptown)
		u1.ensureCSRF()
		if r := u1.post("/api/v1/auth/register", obj("email", "none1@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register none1: %d", r.StatusCode)
		}
		completeProfile(t, u1)
		id1 := applyNone(u1)
		if r := admin.post("/api/v1/admin/applications/"+id1+"/approve", obj("note", "ok")); r.StatusCode != 204 {
			t.Fatalf("approve none1: %d", r.StatusCode)
		}
		if r := admin.post("/api/v1/admin/applications/"+id1+"/grant", obj("permitNumber", "EXP-1")); r.StatusCode != 204 {
			t.Fatalf("grant none1: %d", r.StatusCode)
		}

		// A second none-applicant waitlists (type at capacity 1, waitlist always).
		u2 := e.client(t, ptown)
		u2.ensureCSRF()
		if r := u2.post("/api/v1/auth/register", obj("email", "none2@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register none2: %d", r.StatusCode)
		}
		completeProfile(t, u2)
		id2 := applyNone(u2)
		if got := dbStatus(id2); got != "waitlisted" {
			t.Fatalf("none2 status=%q, want waitlisted", got)
		}

		// Lapse u1's permit → sweep expires it and offers the freed capacity to u2 (top waitlisted).
		setPeriodEnd(id1, today.AddDate(0, 0, -1))
		if _, err := svc.ProcessExpirations(ctx, e.tenantID, today); err != nil {
			t.Fatalf("sweep (none lapsed): %v", err)
		}
		if got := permitStatusFor(id1); got != "expired" {
			t.Fatalf("none1 permit status=%q, want expired", got)
		}
		if got := dbStatus(id2); got != "offered" {
			t.Fatalf("none2 status=%q, want offered", got)
		}
	})
}

// TestRunExpirationSweepEndpointE2E covers the manual run-now endpoint: admin-only, returns a
// processed count, and actually expires a lapsed permit.
func TestRunExpirationSweepEndpointE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// A non-mooring type so we don't need harbor geometry; grant one permit then lapse it.
	var pt struct {
		ID     string `json:"id"`
		Fields []struct {
			ID string `json:"id"`
		} `json:"fields"`
	}
	decode(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Sweep Now", "priceCents", 0, "glCodeId", glCodeID(t, admin, "9200-SW"), "active", true,
		"billingPeriod", "annual", "spatialMode", "none", "waitlistMode", "none",
		"capacityMode", "unlimited",
		"fields", []any{obj("label", "Notes", "type", "text", "requirement", "required_to_submit")},
	)), &pt)
	if pt.ID == "" {
		t.Fatalf("create type: %+v", pt)
	}

	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "sweepnow@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	completeProfile(t, user)

	var res struct{ Id string }
	decode(t, user.post("/api/v1/applications", obj("permitTypeId", pt.ID, "fieldValues", obj(pt.Fields[0].ID, "hi"))), &res)
	if res.Id == "" {
		t.Fatalf("apply empty id")
	}
	if r := admin.post("/api/v1/admin/applications/"+res.Id+"/approve", obj("note", "ok")); r.StatusCode != 204 {
		t.Fatalf("approve: %d", r.StatusCode)
	}
	if r := admin.post("/api/v1/admin/applications/"+res.Id+"/grant", obj("permitNumber", "SW-1")); r.StatusCode != 204 {
		t.Fatalf("grant: %d", r.StatusCode)
	}
	// Lapse the permit (period_end in the past, type not renewable → no grace).
	if _, err := e.superPool.Exec(ctx, `UPDATE permits SET period_end=$2 WHERE application_id=$1`, res.Id, time.Now().UTC().AddDate(0, 0, -2)); err != nil {
		t.Fatalf("lapse permit: %v", err)
	}

	// Non-admin → 403.
	if r := user.post("/api/v1/admin/permits/run-expiration-sweep", nil); r.StatusCode != 403 {
		t.Fatalf("non-admin sweep expected 403, got %d", r.StatusCode)
	}

	// Admin → 200 with a processed count ≥ 1, and the lapsed permit is now expired.
	var out struct {
		Processed int `json:"processed"`
	}
	decode(t, admin.post("/api/v1/admin/permits/run-expiration-sweep", nil), &out)
	if out.Processed < 1 {
		t.Fatalf("processed=%d, want >=1", out.Processed)
	}
	var st string
	if err := e.superPool.QueryRow(ctx, `SELECT status FROM permits WHERE application_id=$1`, res.Id).Scan(&st); err != nil {
		t.Fatalf("permit status: %v", err)
	}
	if st != "expired" {
		t.Fatalf("permit status after manual sweep=%q, want expired", st)
	}
}
