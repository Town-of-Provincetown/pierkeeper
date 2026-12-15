package applications_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

func mooringPhysicalState(t *testing.T, f *fixture, mooringID uuid.UUID) string {
	t.Helper()
	var ps string
	if err := f.superPool.QueryRow(context.Background(),
		`SELECT physical_state FROM moorings WHERE id = $1`, mooringID).Scan(&ps); err != nil {
		t.Fatalf("read physical_state for %s: %v", mooringID, err)
	}
	return ps
}

func countFeedRows(t *testing.T, f *fixture, kind string) int {
	t.Helper()
	var n int
	if err := f.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = $2`, f.tenant, kind).Scan(&n); err != nil {
		t.Fatalf("count activity_feed (%s): %v", kind, err)
	}
	return n
}

func listTenureHistoryForTest(t *testing.T, f *fixture, mooringID uuid.UUID) []gen.ListMooringTenureHistoryRow {
	t.Helper()
	var rows []gen.ListMooringTenureHistoryRow
	err := f.store.WithTenantTx(context.Background(), f.tenant, func(q *gen.Queries) error {
		var e error
		rows, e = q.ListMooringTenureHistory(context.Background(), mooringID)
		return e
	})
	if err != nil {
		t.Fatalf("ListMooringTenureHistory(%s): %v", mooringID, err)
	}
	return rows
}

func seedMemberWithVessel(t *testing.T, f *fixture, email, name, vesselName string, loaFt float64) (userID, identityID, vesselID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if err := f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (display_name, status) VALUES ($1, 'active') RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $2, true FROM i)
		 SELECT id FROM i`, name, email).Scan(&identityID); err != nil {
		t.Fatalf("insert identity %s: %v", email, err)
	}
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, $3, 'user', 'active') RETURNING id`,
		f.tenant, identityID, email).Scan(&userID); err != nil {
		t.Fatalf("insert user %s: %v", email, err)
	}
	var vtID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sloop', $2)
		 ON CONFLICT (tenant_id, slug) WHERE removed_at IS NULL DO UPDATE SET name = EXCLUDED.name RETURNING id`,
		f.tenant, "sloop-"+uuid.NewString()[:6]).Scan(&vtID); err != nil {
		t.Fatalf("insert vessel_type: %v", err)
	}
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		 VALUES ($1, $2, $3, 'Sloop', 'sloop', $4, $5) RETURNING id`,
		identityID, f.tenant, vtID, vesselName, loaFt).Scan(&vesselID); err != nil {
		t.Fatalf("insert vessel %s: %v", vesselName, err)
	}
	return userID, identityID, vesselID
}

// TestMooringTenurePlacementClaimGrantReleasePreservesPhysicalState proves #187 and #214:
//   - Placement checks stay safe when a mooring's physical_state is 'removed'.
//   - Point placeholders remain distinct from installed tackle (physical_state = 'unknown', no tenure).
//   - Claiming, releasing, withdrawing, rejecting, and granting never overwrite physical_state.
//   - Concurrent claims and concurrent grants never double-assign one mooring.
//   - Failed grants roll back completely with zero tenure rows and zero duplicate Logbook events.
func TestMooringTenurePlacementClaimGrantReleasePreservesPhysicalState(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	// Seed moorings with explicit physical_states: set_in_service, out_of_water, and removed.
	var mInService, mRemoved uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1770, 42.0450), 4326), 'available', 'set_in_service', 'S-1') RETURNING id`,
		f.tenant).Scan(&mInService); err != nil {
		t.Fatalf("seed in-service mooring: %v", err)
	}
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1780, 42.0460), 4326), 'available', 'removed', 'R-1') RETURNING id`,
		f.tenant).Scan(&mRemoved); err != nil {
		t.Fatalf("seed removed mooring: %v", err)
	}

	// 1. Placement checks stay safe when physical_state = 'removed' (overlapping point blocked, clear point allowed).
	overlapPt := pt(-70.1780, 42.0460)
	_, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &overlapPt, ApplicantEmail: "overlap@x.test",
	}))
	var inv applications.ErrInvalidPlacement
	if !isInvalidPlacementErr(err, &inv) || !hasReason(inv.Reasons, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring near physical_state='removed' mooring, got %v", err)
	}
	if got := mooringPhysicalState(t, f, mRemoved); got != "removed" {
		t.Fatalf("physical_state changed to %q, want removed", got)
	}

	// 2. Point placeholder stays distinct from installed tackle and creates no tenure until grant.
	clearPt := pt(-70.1765, 42.0445)
	ptAppID, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &clearPt, ApplicantEmail: "pt@x.test",
	}))
	if err != nil {
		t.Fatalf("submit point app: %v", err)
	}
	ptMooringStr := appMooringID(t, f, ptAppID)
	if ptMooringStr == nil {
		t.Fatal("expected placeholder mooring on point submit")
	}
	ptMooringID := uuid.MustParse(*ptMooringStr)
	if got := mooringPhysicalState(t, f, ptMooringID); got != "unknown" {
		t.Fatalf("point placeholder physical_state = %q, want unknown", got)
	}
	if hist := listTenureHistoryForTest(t, f, ptMooringID); len(hist) != 0 {
		t.Fatalf("point placeholder should have 0 tenure rows before grant, got %d", len(hist))
	}

	// 3. Claim -> Withdraw/Release and Reject/Release preserve physical_state ('removed' / 'out_of_water') and write 0 tenure rows.
	u1, id1, v1 := seedMemberWithVessel(t, f, "claim1@x.test", "Claim One", "Boat One", 26)
	claimRemID, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mRemoved,
		AuthedUserID: &u1, AuthedIdentityID: &id1, VesselID: &v1, Phone: "555-0101",
		Profile: map[string]any{"full_name": "Claim One"},
	})
	if err != nil {
		t.Fatalf("claim removed mooring: %v", err)
	}
	if got := mooringPhysicalState(t, f, mRemoved); got != "removed" {
		t.Fatalf("after claim, physical_state = %q, want removed", got)
	}
	if hist := listTenureHistoryForTest(t, f, mRemoved); len(hist) != 0 {
		t.Fatalf("claim before grant must not create tenure rows, got %d", len(hist))
	}
	if err := f.svc.Withdraw(ctx, f.tenant, claimRemID, u1); err != nil {
		t.Fatalf("withdraw claim: %v", err)
	}
	if got := mooringPhysicalState(t, f, mRemoved); got != "removed" {
		t.Fatalf("after withdraw/release, physical_state = %q, want removed", got)
	}
	var mOutOfWater uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1790, 42.0470), 4326), 'available', 'out_of_water', 'OOW-1') RETURNING id`,
		f.tenant).Scan(&mOutOfWater); err != nil {
		t.Fatalf("seed out_of_water mooring: %v", err)
	}
	claimRejID, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mOutOfWater,
		AuthedUserID: &u1, AuthedIdentityID: &id1, VesselID: &v1, Phone: "555-0101",
		Profile: map[string]any{"full_name": "Claim One"},
	})
	if err != nil {
		t.Fatalf("claim out_of_water mooring: %v", err)
	}
	if err := f.svc.Reject(ctx, f.tenant, claimRejID, f.adminID, "", "not eligible"); err != nil {
		t.Fatalf("reject claim: %v", err)
	}
	if got := mooringPhysicalState(t, f, mOutOfWater); got != "out_of_water" {
		t.Fatalf("after reject/release, physical_state = %q, want out_of_water", got)
	}
	var oowStatus string
	if err := f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, mOutOfWater).Scan(&oowStatus); err != nil {
		t.Fatalf("read mOutOfWater status: %v", err)
	}
	if oowStatus != "available" {
		t.Fatalf("after reject/release, mooring status = %q, want available", oowStatus)
	}
	if hist := listTenureHistoryForTest(t, f, mOutOfWater); len(hist) != 0 {
		t.Fatalf("rejected claim must leave 0 tenure rows, got %d", len(hist))
	}

	// 4. Concurrent claims on mInService: exactly 1 succeeds, 1 gets ErrMooringUnavailable, physical_state preserved.
	u2, id2, v2 := seedMemberWithVessel(t, f, "claim2@x.test", "Claim Two", "Boat Two", 28)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	appIDs := make([]uuid.UUID, 2)
	inputs := []applications.SubmitInput{
		{
			Kind: applications.KindClaimExisting, MooringID: &mInService,
			AuthedUserID: &u1, AuthedIdentityID: &id1, VesselID: &v1, Phone: "555-0101",
			Profile: map[string]any{"full_name": "Claim One"},
		},
		{
			Kind: applications.KindClaimExisting, MooringID: &mInService,
			AuthedUserID: &u2, AuthedIdentityID: &id2, VesselID: &v2, Phone: "555-0102",
			Profile: map[string]any{"full_name": "Claim Two"},
		},
	}
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id, _, e := f.svc.Submit(ctx, f.tenant, inputs[idx])
			appIDs[idx], errs[idx] = id, e
		}(i)
	}
	wg.Wait()

	var okCount, unavailCount int
	var winningAppID uuid.UUID
	for i, e := range errs {
		switch {
		case e == nil:
			okCount++
			winningAppID = appIDs[i]
		case errors.Is(e, applications.ErrMooringUnavailable):
			unavailCount++
		default:
			t.Fatalf("concurrent claim %d unexpected err: %v", i, e)
		}
	}
	if okCount != 1 || unavailCount != 1 {
		t.Fatalf("concurrent claims: ok=%d unavail=%d (errs=%v)", okCount, unavailCount, errs)
	}
	if got := mooringPhysicalState(t, f, mInService); got != "set_in_service" {
		t.Fatalf("after concurrent claims, physical_state = %q, want set_in_service", got)
	}

	// 5. Failed grant rolls back completely: 0 tenure rows, 0 duplicate Logbook events, physical_state intact.
	// Seed required profile field so non-conditional grant refuses with ErrProfileIncomplete.
	if _, err := f.superPool.Exec(ctx,
		`INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, options, position, built_in)
		 VALUES ($1, 'full_name', 'Full name', 'text', 'required_to_submit', '[]', 0, true)`,
		f.tenant); err != nil {
		t.Fatalf("seed profile_fields: %v", err)
	}
	if _, err := f.superPool.Exec(ctx,
		`UPDATE identities SET profile_values = '{}'::jsonb WHERE id IN ($1, $2)`, id1, id2); err != nil {
		t.Fatalf("clear profile_values: %v", err)
	}
	// Grant ptAppID first with permit number DUP-1 so we can also test ErrPermitNumberTaken rollback.
	if err := f.svc.Assign(ctx, f.tenant, ptAppID, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "DUP-1", Conditional: true,
	}); err != nil {
		t.Fatalf("grant ptAppID: %v", err)
	}
	if got := mooringPhysicalState(t, f, ptMooringID); got != "unknown" {
		t.Fatalf("granted point placeholder physical_state = %q, want unknown", got)
	}
	if ptHist := listTenureHistoryForTest(t, f, ptMooringID); len(ptHist) != 1 || ptHist[0].SourceKind != "grant" || ptHist[0].EndedRecordedAt.Valid {
		t.Fatalf("expected 1 active grant tenure row for ptMooringID, got %+v", ptHist)
	}
	feedBefore := countFeedRows(t, f, "application.status")
	errProf := f.svc.Assign(ctx, f.tenant, winningAppID, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "FAIL-PROF", Conditional: false,
	})
	if !errors.Is(errProf, applications.ErrProfileIncomplete) {
		t.Fatalf("expected ErrProfileIncomplete on non-conditional grant, got %v", errProf)
	}
	errDup := f.svc.Assign(ctx, f.tenant, winningAppID, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "DUP-1", Conditional: true,
	})
	if !errors.Is(errDup, applications.ErrPermitNumberTaken) {
		t.Fatalf("expected ErrPermitNumberTaken on duplicate permit number, got %v", errDup)
	}
	if hist := listTenureHistoryForTest(t, f, mInService); len(hist) != 0 {
		t.Fatalf("failed grant rolled back must leave 0 tenure rows, got %d", len(hist))
	}
	if feedAfter := countFeedRows(t, f, "application.status"); feedAfter != feedBefore {
		t.Fatalf("failed grant rolled back must write 0 Logbook events (before=%d after=%d)", feedBefore, feedAfter)
	}
	if got := mooringPhysicalState(t, f, mInService); got != "set_in_service" {
		t.Fatalf("failed grant changed physical_state to %q", got)
	}
	var orphanPermits int
	var appStatus, mooringStatus string
	var mooringOwner *uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE application_id = $1`, winningAppID).Scan(&orphanPermits); err != nil {
		t.Fatalf("count orphan permits: %v", err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id = $1`, winningAppID).Scan(&appStatus); err != nil {
		t.Fatalf("read app status: %v", err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT status, owner_user_id FROM moorings WHERE id = $1`, mInService).Scan(&mooringStatus, &mooringOwner); err != nil {
		t.Fatalf("read mooring after rollback: %v", err)
	}
	if orphanPermits != 0 || appStatus != applications.StatusSubmitted || mooringStatus != "applied_for" || mooringOwner != nil {
		t.Fatalf("failed grant left orphan state: permits=%d appStatus=%q mooringStatus=%q owner=%v", orphanPermits, appStatus, mooringStatus, mooringOwner)
	}

	// Now grant winningAppID cleanly -> atomic tenure row created with grant source_kind + vessel_id.
	if err := f.svc.Assign(ctx, f.tenant, winningAppID, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "P-100", Conditional: true,
	}); err != nil {
		t.Fatalf("grant winningAppID: %v", err)
	}
	if got := mooringPhysicalState(t, f, mInService); got != "set_in_service" {
		t.Fatalf("granted mooring physical_state = %q, want set_in_service", got)
	}
	hist := listTenureHistoryForTest(t, f, mInService)
	if len(hist) != 1 {
		t.Fatalf("expected 1 active tenure row after grant, got %d", len(hist))
	}
	if hist[0].SourceKind != "grant" || hist[0].EndedRecordedAt.Valid || !hist[0].PermitID.Valid || !hist[0].ApplicationID.Valid {
		t.Fatalf("unexpected tenure row after grant: %+v", hist[0])
	}

	// 6. Concurrent grant race on two waitlisted claim_existing apps targeting the same free mooring mRemoved.
	if _, err := f.superPool.Exec(ctx, `UPDATE permit_types SET waitlist_mode='always' WHERE tenant_id=$1`, f.tenant); err != nil {
		t.Fatalf("set waitlist_mode=always: %v", err)
	}
	w1, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mRemoved,
		AuthedUserID: &u1, AuthedIdentityID: &id1, VesselID: &v1, Phone: "555-0101",
		Profile: map[string]any{"full_name": "Claim One"},
	})
	if err != nil {
		t.Fatalf("waitlist claim 1: %v", err)
	}
	w2, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mRemoved,
		AuthedUserID: &u2, AuthedIdentityID: &id2, VesselID: &v2, Phone: "555-0102",
		Profile: map[string]any{"full_name": "Claim Two"},
	})
	if err != nil {
		t.Fatalf("waitlist claim 2: %v", err)
	}
	for i, wid := range []uuid.UUID{w1, w2} {
		owner := u1
		if i == 1 {
			owner = u2
		}
		if err := f.svc.Offer(ctx, f.tenant, wid, f.adminID); err != nil {
			t.Fatalf("offer %d: %v", i, err)
		}
		if err := f.svc.AcceptOffer(ctx, f.tenant, wid, owner, ""); err != nil {
			t.Fatalf("accept offer %d: %v", i, err)
		}
	}
	var gWg sync.WaitGroup
	gErrs := make([]error, 2)
	for i, wid := range []uuid.UUID{w1, w2} {
		gWg.Add(1)
		go func(idx int, appID uuid.UUID) {
			defer gWg.Done()
			gErrs[idx] = f.svc.Assign(ctx, f.tenant, appID, f.adminID, "", "", applications.AssignOpts{
				PermitNumber: fmt.Sprintf("REM-%d", idx+1), Conditional: true,
			})
		}(i, wid)
	}
	gWg.Wait()
	var gOK, gConflict int
	for _, ge := range gErrs {
		switch {
		case ge == nil:
			gOK++
		case errors.Is(ge, applications.ErrIllegalTransition):
			gConflict++
		default:
			t.Fatalf("unexpected concurrent grant error: %v", ge)
		}
	}
	if gOK != 1 || gConflict != 1 {
		t.Fatalf("concurrent grants on same mooring: ok=%d conflict=%d (errs=%v)", gOK, gConflict, gErrs)
	}
	if got := mooringPhysicalState(t, f, mRemoved); got != "removed" {
		t.Fatalf("after concurrent grants, physical_state = %q, want removed", got)
	}
	remHist := listTenureHistoryForTest(t, f, mRemoved)
	if len(remHist) != 1 || remHist[0].EndedRecordedAt.Valid {
		t.Fatalf("expected exactly 1 active tenure row on mRemoved, got %+v", remHist)
	}
}

// TestMooringTenureFullLifecycleChainAndIdempotency proves #205 and #214 across:
// grant -> grace -> renewal -> expiration (with idempotent repeat sweep) -> waitlist decline &
// concurrent offer acceptance -> revocation -> counter_issue, verifying historical intervals,
// zero duplicate Logbook events, and preserved moorings.physical_state at every step.
func TestMooringTenureFullLifecycleChainAndIdempotency(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	// Configure mooring permit type as renewable (14d grace, 12mo interval) and seed mooring with set_in_service.
	var permitTypeID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`UPDATE permit_types
		 SET renewable = true, renewal_grace_days = 14,
		     expiration_mode = 'interval', expiration_interval_months = 12
		 WHERE tenant_id = $1 AND spatial_mode = 'mooring'
		 RETURNING id`, f.tenant).Scan(&permitTypeID); err != nil {
		t.Fatalf("configure mooring permit type: %v", err)
	}
	if _, err := f.superPool.Exec(ctx,
		`UPDATE moorings SET physical_state = 'set_in_service' WHERE id = $1`, f.mooringID); err != nil {
		t.Fatalf("set physical_state: %v", err)
	}

	uA, idA, vA := seedMemberWithVessel(t, f, "alice@tenure.test", "Alice Holder", "Alice Boat", 26)
	uB, idB, vB := seedMemberWithVessel(t, f, "bob@tenure.test", "Bob Waiter", "Bob Boat", 24)
	uC, idC, vC := seedMemberWithVessel(t, f, "carol@tenure.test", "Carol Waiter", "Carol Boat", 25)

	// 1. Grant to Alice.
	appA, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &f.mooringID,
		AuthedUserID: &uA, AuthedIdentityID: &idA, VesselID: &vA, Phone: "555-1001",
		Profile: map[string]any{"full_name": "Alice Holder"},
	})
	if err != nil {
		t.Fatalf("submit Alice: %v", err)
	}
	if err := f.svc.Assign(ctx, f.tenant, appA, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "M-101", Conditional: true,
	}); err != nil {
		t.Fatalf("grant Alice: %v", err)
	}
	var permitA uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permits WHERE application_id = $1`, appA).Scan(&permitA); err != nil {
		t.Fatalf("lookup Alice permit: %v", err)
	}

	// 2. Grace phase -> moorings.status = 'expired_reserved', tenure stays OPEN, physical_state untouched.
	// Simulate 1 year passing since grant: initial term ran [today-1y-5d .. today-5d].
	nowDate := time.Now().UTC()
	today := time.Date(nowDate.Year(), nowDate.Month(), nowDate.Day(), 0, 0, 0, 0, time.UTC)
	gracePeriodEnd := today.AddDate(0, 0, -5)
	gracePeriodStart := gracePeriodEnd.AddDate(-1, 0, 0)
	if _, err := f.superPool.Exec(ctx, `UPDATE permits SET period_start = $2, period_end = $3 WHERE id = $1`, permitA, gracePeriodStart, gracePeriodEnd); err != nil {
		t.Fatalf("set Alice term into grace: %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE mooring_tenure_history SET started_at = $2 WHERE permit_id = $1`, permitA, gracePeriodStart); err != nil {
		t.Fatalf("backdate Alice tenure started_at: %v", err)
	}
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, today); err != nil {
		t.Fatalf("sweep (grace): %v", err)
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("grace changed physical_state to %q", got)
	}
	var statusDuringGrace string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, f.mooringID).Scan(&statusDuringGrace)
	if statusDuringGrace != "expired_reserved" {
		t.Fatalf("during grace mooring status = %q, want expired_reserved", statusDuringGrace)
	}
	if hist := listTenureHistoryForTest(t, f, f.mooringID); len(hist) != 1 || hist[0].EndedRecordedAt.Valid {
		t.Fatalf("tenure must stay active during grace window, got %+v", hist)
	}

	// 3. Alice renews during grace -> prior tenure closed ('renewed'), renewal tenure opened ('renewal'),
	// mooring restored to 'assigned', physical_state untouched.
	if err := f.svc.RenewPermit(ctx, f.tenant, uA, permitA, ""); err != nil {
		t.Fatalf("RenewPermit: %v", err)
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("renewal changed physical_state to %q", got)
	}
	var statusAfterRenew string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id = $1`, f.mooringID).Scan(&statusAfterRenew)
	if statusAfterRenew != "assigned" {
		t.Fatalf("after renewal mooring status = %q, want assigned", statusAfterRenew)
	}
	histAfterRenew := listTenureHistoryForTest(t, f, f.mooringID)
	if len(histAfterRenew) != 2 {
		t.Fatalf("expected 2 tenure rows after renewal, got %d", len(histAfterRenew))
	}
	if histAfterRenew[0].SourceKind != "renewal" || histAfterRenew[0].EndedRecordedAt.Valid || !histAfterRenew[0].VesselID.Valid {
		t.Fatalf("active renewal row unexpected: %+v", histAfterRenew[0])
	}
	if histAfterRenew[1].SourceKind != "grant" || histAfterRenew[1].EndReason == nil || *histAfterRenew[1].EndReason != "renewed" || !histAfterRenew[1].EndedRecordedAt.Valid {
		t.Fatalf("closed grant row unexpected: %+v", histAfterRenew[1])
	}

	// 4. Queue Bob and Carol on the waitlist.
	if _, err := f.superPool.Exec(ctx, `UPDATE permit_types SET waitlist_mode = 'always' WHERE id = $1`, permitTypeID); err != nil {
		t.Fatalf("enable waitlist: %v", err)
	}
	ptWait := pt(-70.1775, 42.0455)
	appB, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindPoint, Point: &ptWait,
		AuthedUserID: &uB, AuthedIdentityID: &idB, VesselID: &vB, Phone: "555-1002",
		Profile: map[string]any{"full_name": "Bob Waiter"},
	})
	if err != nil {
		t.Fatalf("submit Bob: %v", err)
	}
	appC, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindPoint, Point: &ptWait,
		AuthedUserID: &uC, AuthedIdentityID: &idC, VesselID: &vC, Phone: "555-1003",
		Profile: map[string]any{"full_name": "Carol Waiter"},
	})
	if err != nil {
		t.Fatalf("submit Carol: %v", err)
	}

	// 5. Expire Alice's renewed permit -> idempotent repeated sweeps create NO duplicate tenure or Logbook events.
	lapsedEnd := today.AddDate(0, 0, -30)
	if _, err := f.superPool.Exec(ctx, `UPDATE permits SET period_end = $2 WHERE id = $1`, permitA, lapsedEnd); err != nil {
		t.Fatalf("lapse Alice permit: %v", err)
	}
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, today); err != nil {
		t.Fatalf("sweep 1 (expire): %v", err)
	}
	expiredFeed1 := countFeedRows(t, f, "permit.expired")
	sweepFeed1 := countFeedRows(t, f, "system.expiry_sweep")
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, today); err != nil {
		t.Fatalf("sweep 2 (idempotent): %v", err)
	}
	if countFeedRows(t, f, "permit.expired") != expiredFeed1 || countFeedRows(t, f, "system.expiry_sweep") != sweepFeed1 {
		t.Fatalf("repeated expiration sweep wrote duplicate Logbook events")
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("expiration changed physical_state to %q", got)
	}

	// 6. Bob declines -> offer passes to Carol -> concurrent AcceptOffer by Carol: only 1 succeeds,
	// tenure recorded with source_kind='offer_accept', physical_state intact.
	if err := f.svc.DeclineOffer(ctx, f.tenant, appB, uB, true); err != nil {
		t.Fatalf("Bob decline offer: %v", err)
	}
	var acceptWg sync.WaitGroup
	acceptErrs := make([]error, 2)
	for i := range 2 {
		acceptWg.Add(1)
		go func(idx int) {
			defer acceptWg.Done()
			acceptErrs[idx] = f.svc.AcceptOffer(ctx, f.tenant, appC, uC, "")
		}(i)
	}
	acceptWg.Wait()
	var accOK, accConflict int
	for _, ae := range acceptErrs {
		switch {
		case ae == nil:
			accOK++
		case errors.Is(ae, applications.ErrIllegalTransition):
			accConflict++
		default:
			t.Fatalf("unexpected concurrent AcceptOffer err: %v", ae)
		}
	}
	if accOK != 1 || accConflict != 1 {
		t.Fatalf("concurrent AcceptOffer: ok=%d conflict=%d (errs=%v)", accOK, accConflict, acceptErrs)
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("offer accept changed physical_state to %q", got)
	}
	var permitC uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permits WHERE application_id = $1`, appC).Scan(&permitC); err != nil {
		t.Fatalf("lookup Carol permit: %v", err)
	}

	// 7. Revoke Carol's permit -> closes Carol's tenure with end_reason='revoked', physical_state intact.
	if err := f.svc.RevokePermit(ctx, f.tenant, permitC, f.adminID); err != nil {
		t.Fatalf("RevokePermit Carol: %v", err)
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("revoke changed physical_state to %q", got)
	}
	err = f.store.WithTenantTx(ctx, f.tenant, func(q *gen.Queries) error {
		_, e := q.GetActiveMooringTenure(ctx, f.mooringID)
		return e
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected no active tenure after revoke, got %v", err)
	}

	// 8. Counter-issue (IssueForCustomer) on a fresh available mooring -> source_kind = 'counter_issue'.
	var mCounter uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1810, 42.0510), 4326), 'available', 'out_of_water', 'C-1') RETURNING id`,
		f.tenant).Scan(&mCounter); err != nil {
		t.Fatalf("seed counter mooring: %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE permit_types SET waitlist_mode = 'none' WHERE id = $1`, permitTypeID); err != nil {
		t.Fatalf("reset waitlist_mode: %v", err)
	}
	issueRes, err := f.svc.IssueForCustomer(ctx, f.tenant, f.adminID, "", applications.IssueInput{
		CustomerUserID: &uB,
		PermitTypeID:   permitTypeID,
		MooringID:      &mCounter,
		VesselID:       &vB,
		PermitNumber:   "CI-2026-1",
		Payment:        "waive",
	})
	if err != nil {
		t.Fatalf("IssueForCustomer: %v", err)
	}
	if got := mooringPhysicalState(t, f, mCounter); got != "out_of_water" {
		t.Fatalf("counter_issue changed physical_state to %q, want out_of_water", got)
	}
	cHist := listTenureHistoryForTest(t, f, mCounter)
	if len(cHist) != 1 || cHist[0].SourceKind != "counter_issue" || cHist[0].PermitID.Bytes != issueRes.PermitID {
		t.Fatalf("counter_issue tenure mismatch: %+v", cHist)
	}

	// 9. Failed transitions & failed handoff leave prior tenure, Logbook, and physical_state intact:
	//    - RenewPermit on revoked permitC -> ErrNotRenewable, 0 new permit.renewed events
	//    - RevokePermit again on revoked permitC -> ErrIllegalTransition, 0 new permit.revoked events
	//    - Failed counter-issue (duplicate PermitNumber) -> ErrPermitNumberTaken, 0 tenure rows, 0 permit.granted events
	//    - Failed offer handoff onto already-occupied mCounter -> ErrIllegalTransition, Bob's tenure & physical_state intact
	renewFeedBefore := countFeedRows(t, f, "permit.renewed")
	if err := f.svc.RenewPermit(ctx, f.tenant, uC, permitC, ""); !errors.Is(err, applications.ErrNotRenewable) {
		t.Fatalf("renew revoked permitC: want ErrNotRenewable, got %v", err)
	}
	if countFeedRows(t, f, "permit.renewed") != renewFeedBefore {
		t.Fatalf("failed renewal wrote duplicate permit.renewed Logbook event")
	}
	revokeFeedBefore := countFeedRows(t, f, "permit.revoked")
	if err := f.svc.RevokePermit(ctx, f.tenant, permitC, f.adminID); !errors.Is(err, applications.ErrIllegalTransition) {
		t.Fatalf("re-revoke permitC: want ErrIllegalTransition, got %v", err)
	}
	if countFeedRows(t, f, "permit.revoked") != revokeFeedBefore {
		t.Fatalf("failed revoke wrote duplicate permit.revoked Logbook event")
	}
	if got := mooringPhysicalState(t, f, f.mooringID); got != "set_in_service" {
		t.Fatalf("failed renew/revoke changed physical_state to %q", got)
	}

	var mCounterFail uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1820, 42.0520), 4326), 'available', 'out_of_water', 'CF-1') RETURNING id`,
		f.tenant).Scan(&mCounterFail); err != nil {
		t.Fatalf("seed mCounterFail: %v", err)
	}
	grantFeedBefore := countFeedRows(t, f, "permit.granted")
	if _, err := f.svc.IssueForCustomer(ctx, f.tenant, f.adminID, "", applications.IssueInput{
		CustomerUserID: &uA,
		PermitTypeID:   permitTypeID,
		MooringID:      &mCounterFail,
		VesselID:       &vA,
		PermitNumber:   "CI-2026-1", // collides with Bob's counter_issue permit
		Payment:        "waive",
	}); !errors.Is(err, applications.ErrPermitNumberTaken) {
		t.Fatalf("duplicate counter_issue permit number: want ErrPermitNumberTaken, got %v", err)
	}
	if hist := listTenureHistoryForTest(t, f, mCounterFail); len(hist) != 0 {
		t.Fatalf("failed counter_issue must leave 0 tenure rows, got %+v", hist)
	}
	if countFeedRows(t, f, "permit.granted") != grantFeedBefore {
		t.Fatalf("failed counter_issue wrote duplicate permit.granted Logbook event")
	}
	if got := mooringPhysicalState(t, f, mCounterFail); got != "out_of_water" {
		t.Fatalf("failed counter_issue changed physical_state to %q", got)
	}

	// Failed offer handoff onto mCounter (already held by Bob): must fail cleanly with ErrIllegalTransition
	// and preserve Bob's active tenure, physical_state='out_of_water', and Logbook counts.
	if _, err := f.superPool.Exec(ctx,
		`UPDATE permit_applications SET status = 'offered', offered_mooring_id = $2 WHERE id = $1`,
		appB, mCounter); err != nil {
		t.Fatalf("stage offered handoff collision on appB: %v", err)
	}
	if err := f.svc.AcceptOffer(ctx, f.tenant, appB, uB, ""); !errors.Is(err, applications.ErrIllegalTransition) {
		t.Fatalf("conflicting offer handoff onto occupied mCounter: want ErrIllegalTransition, got %v", err)
	}
	if countFeedRows(t, f, "permit.granted") != grantFeedBefore {
		t.Fatalf("failed offer handoff wrote permit.granted Logbook event")
	}
	if got := mooringPhysicalState(t, f, mCounter); got != "out_of_water" {
		t.Fatalf("failed offer handoff changed mCounter physical_state to %q", got)
	}
	cHistAfter := listTenureHistoryForTest(t, f, mCounter)
	if len(cHistAfter) != 1 || cHistAfter[0].HolderUserID != uB || cHistAfter[0].EndedRecordedAt.Valid {
		t.Fatalf("failed offer handoff altered Bob's prior active tenure: %+v", cHistAfter)
	}

	// 10. Verify full successive holder history on f.mooringID:
	// [0] Carol (offer_accept -> revoked, vC), [1] Alice renewal (renewal -> expired, vA), [2] Alice initial (grant -> renewed, vA).
	finalHist := listTenureHistoryForTest(t, f, f.mooringID)
	if len(finalHist) != 3 {
		t.Fatalf("expected 3 successive tenure intervals on f.mooringID, got %d: %+v", len(finalHist), finalHist)
	}
	if finalHist[0].HolderUserID != uC || finalHist[0].SourceKind != "offer_accept" ||
		finalHist[0].EndReason == nil || *finalHist[0].EndReason != "revoked" ||
		uuid.UUID(finalHist[0].VesselID.Bytes) != vC {
		t.Fatalf("interval 0 (Carol) mismatch: %+v", finalHist[0])
	}
	if finalHist[1].HolderUserID != uA || finalHist[1].SourceKind != "renewal" ||
		finalHist[1].EndReason == nil || *finalHist[1].EndReason != "expired" ||
		uuid.UUID(finalHist[1].VesselID.Bytes) != vA {
		t.Fatalf("interval 1 (Alice renewal) mismatch: %+v", finalHist[1])
	}
	if finalHist[2].HolderUserID != uA || finalHist[2].SourceKind != "grant" ||
		finalHist[2].EndReason == nil || *finalHist[2].EndReason != "renewed" ||
		uuid.UUID(finalHist[2].VesselID.Bytes) != vA {
		t.Fatalf("interval 2 (Alice grant) mismatch: %+v", finalHist[2])
	}
}

// TestMooringTenureRenewConflictSuperuserAndBackdateClamping covers three edge cases:
//  1. RenewPermit encountering a conflicting active tenure for another permit on the same mooring
//     returns ErrNotRenewable (409) and rolls back cleanly leaving prior state intact.
//  2. Platform superuser acting without a town users row records recorded_by_user_id IS NULL and
//     recorded_by_identity_id set (and ended_by_user_id IS NULL / ended_by_identity_id set on revoke).
//  3. Backdated period_end < started_at clamps ended_at to started_at on CloseActiveMooringTenureForPermit
//     during ProcessExpirations instead of failing mooring_tenure_history_date_order_check.
func TestMooringTenureRenewConflictSuperuserAndBackdateClamping(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	var permitTypeID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`UPDATE permit_types
		 SET renewable = true, renewal_grace_days = 14,
		     expiration_mode = 'interval', expiration_interval_months = 12
		 WHERE tenant_id = $1 AND spatial_mode = 'mooring'
		 RETURNING id`, f.tenant).Scan(&permitTypeID); err != nil {
		t.Fatalf("configure mooring permit type: %v", err)
	}

	// 1. RenewPermit conflict -> ErrNotRenewable (409) + full rollback.
	uA, _, _ := seedMemberWithVessel(t, f, "renewa@edge.test", "Renew A", "Boat A", 25)
	uB, _, _ := seedMemberWithVessel(t, f, "renewb@edge.test", "Renew B", "Boat B", 27)
	var mConflict uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1815, 42.0515), 4326), 'assigned', 'damaged', 'CONF-1') RETURNING id`,
		f.tenant).Scan(&mConflict); err != nil {
		t.Fatalf("seed conflict mooring: %v", err)
	}
	origStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	origEnd := time.Now().UTC().AddDate(0, 0, 10)
	origEnd = time.Date(origEnd.Year(), origEnd.Month(), origEnd.Day(), 0, 0, 0, 0, time.UTC)
	var pA, pB uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		 VALUES ($1, $2, $3, $4, 'CONF-A', 'active', $5, $6) RETURNING id`,
		f.tenant, permitTypeID, uA, mConflict, origStart, origEnd).Scan(&pA); err != nil {
		t.Fatalf("seed permit A: %v", err)
	}
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status, period_start, period_end)
		 VALUES ($1, $2, $3, $4, 'CONF-B', 'active', $5, $6) RETURNING id`,
		f.tenant, permitTypeID, uB, mConflict, origStart, origEnd).Scan(&pB); err != nil {
		t.Fatalf("seed permit B: %v", err)
	}
	// Active tenure belongs to permit B (different permit on the same mooring).
	if _, err := f.superPool.Exec(ctx,
		`INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, permit_id, started_at, source_kind)
		 VALUES ($1, $2, $3, $4, $5, 'grant')`,
		f.tenant, mConflict, uB, pB, origStart); err != nil {
		t.Fatalf("seed active tenure for B: %v", err)
	}

	renewFeedBefore := countFeedRows(t, f, "permit.renewed")
	err := f.svc.RenewPermit(ctx, f.tenant, uA, pA, "")
	if !errors.Is(err, applications.ErrNotRenewable) {
		t.Fatalf("RenewPermit with active tenure conflict: got %v, want ErrNotRenewable", err)
	}
	if countFeedRows(t, f, "permit.renewed") != renewFeedBefore {
		t.Fatalf("failed renewal wrote duplicate permit.renewed feed row")
	}
	var gotNumber string
	var gotEnd time.Time
	if err := f.superPool.QueryRow(ctx, `SELECT permit_number, period_end FROM permits WHERE id = $1`, pA).Scan(&gotNumber, &gotEnd); err != nil {
		t.Fatalf("re-read permit A: %v", err)
	}
	if gotNumber != "CONF-A" || !gotEnd.Equal(origEnd) {
		t.Fatalf("failed renewal modified permit A: number=%q end=%v", gotNumber, gotEnd)
	}
	if got := mooringPhysicalState(t, f, mConflict); got != "damaged" {
		t.Fatalf("failed renewal modified physical_state to %q", got)
	}
	confHist := listTenureHistoryForTest(t, f, mConflict)
	if len(confHist) != 1 || confHist[0].PermitID.Bytes != pB || confHist[0].EndedRecordedAt.Valid {
		t.Fatalf("failed renewal altered B's active tenure: %+v", confHist)
	}

	// 2. Superuser without a users row in this tenant: recorded_by_user_id IS NULL + recorded_by_identity_id set.
	var superIdentID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (display_name, status, is_platform_admin) VALUES ('Platform Super', 'active', true) RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'super@edge.test', true FROM i)
		 SELECT id FROM i`).Scan(&superIdentID); err != nil {
		t.Fatalf("seed superuser identity: %v", err)
	}
	superCtx := feed.WithActorIdentity(ctx, feed.ActorStaff, nil, &superIdentID, "Platform Super")

	var mSuper uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1825, 42.0525), 4326), 'available', 'set_in_service', 'SUP-1') RETURNING id`,
		f.tenant).Scan(&mSuper); err != nil {
		t.Fatalf("seed super mooring: %v", err)
	}
	uS, idS, vS := seedMemberWithVessel(t, f, "holders@edge.test", "Holder S", "Boat S", 30)
	appS, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mSuper,
		AuthedUserID: &uS, AuthedIdentityID: &idS, VesselID: &vS, Phone: "555-2001",
		Profile: map[string]any{"full_name": "Holder S"},
	})
	if err != nil {
		t.Fatalf("submit super app: %v", err)
	}
	if err := f.svc.Assign(superCtx, f.tenant, appS, uuid.Nil, "", "", applications.AssignOpts{
		PermitNumber: "SUP-1", Conditional: true,
	}); err != nil {
		t.Fatalf("grant as superuser without users row: %v", err)
	}
	var permitS uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permits WHERE application_id = $1`, appS).Scan(&permitS); err != nil {
		t.Fatalf("lookup permitS: %v", err)
	}
	if err := f.svc.RevokePermit(superCtx, f.tenant, permitS, uuid.Nil); err != nil {
		t.Fatalf("revoke as superuser without users row: %v", err)
	}
	sHist := listTenureHistoryForTest(t, f, mSuper)
	if len(sHist) != 1 {
		t.Fatalf("expected 1 tenure row on mSuper, got %d", len(sHist))
	}
	if sHist[0].RecordedByUserID.Valid || !sHist[0].RecordedByIdentityID.Valid || uuid.UUID(sHist[0].RecordedByIdentityID.Bytes) != superIdentID {
		t.Fatalf("recorded_by attribution mismatch: user=%v ident=%v (want nil, %s)", sHist[0].RecordedByUserID, sHist[0].RecordedByIdentityID, superIdentID)
	}
	if sHist[0].EndedByUserID.Valid || !sHist[0].EndedByIdentityID.Valid || uuid.UUID(sHist[0].EndedByIdentityID.Bytes) != superIdentID {
		t.Fatalf("ended_by attribution mismatch: user=%v ident=%v (want nil, %s)", sHist[0].EndedByUserID, sHist[0].EndedByIdentityID, superIdentID)
	}

	// 3. Backdated period_end < started_at clamping on CloseActiveMooringTenureForPermit / ExpirePermit.
	var mBackdate uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1835, 42.0535), 4326), 'available', 'out_of_water', 'BD-1') RETURNING id`,
		f.tenant).Scan(&mBackdate); err != nil {
		t.Fatalf("seed backdate mooring: %v", err)
	}
	appBD, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &mBackdate,
		AuthedUserID: &uS, AuthedIdentityID: &idS, VesselID: &vS, Phone: "555-2001",
		Profile: map[string]any{"full_name": "Holder S"},
	})
	if err != nil {
		t.Fatalf("submit backdate app: %v", err)
	}
	if err := f.svc.Assign(ctx, f.tenant, appBD, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "BD-1", Conditional: true,
	}); err != nil {
		t.Fatalf("grant backdate app: %v", err)
	}
	var permitBD uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permits WHERE application_id = $1`, appBD).Scan(&permitBD); err != nil {
		t.Fatalf("lookup permitBD: %v", err)
	}
	// Backdate permits.period_end BEFORE mooring_tenure_history.started_at (without changing started_at).
	nowUTC := time.Now().UTC()
	todayUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	backdatedEnd := todayUTC.AddDate(0, 0, -30)
	if _, err := f.superPool.Exec(ctx, `UPDATE permits SET period_end = $2 WHERE id = $1`, permitBD, backdatedEnd); err != nil {
		t.Fatalf("backdate permitBD period_end: %v", err)
	}
	if _, err := f.svc.ProcessExpirations(ctx, f.tenant, todayUTC); err != nil {
		t.Fatalf("ProcessExpirations with backdated period_end < started_at: %v", err)
	}
	bdHist := listTenureHistoryForTest(t, f, mBackdate)
	if len(bdHist) != 1 || bdHist[0].EndReason == nil || *bdHist[0].EndReason != "expired" || !bdHist[0].EndedAt.Valid || !bdHist[0].StartedAt.Valid {
		t.Fatalf("unexpected clamped tenure row: %+v", bdHist)
	}
	if !bdHist[0].EndedAt.Time.Equal(bdHist[0].StartedAt.Time) {
		t.Fatalf("expected ended_at clamped to started_at (%v), got %v", bdHist[0].StartedAt.Time, bdHist[0].EndedAt.Time)
	}
}

// TestMooringTenureImpersonationAttribution proves that when a platform Superuser impersonates
// a town member (admin or customer) via feed.WithImpersonator, mooring_tenure_history records
// recorded_by_user_id / ended_by_user_id as NULL and records the impersonating Superuser's
// identity ID in recorded_by_identity_id / ended_by_identity_id across grant, renewal, revoke,
// and waitlist offer accept.
func TestMooringTenureImpersonationAttribution(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	var permitTypeID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`UPDATE permit_types
		 SET renewable = true, renewal_grace_days = 14,
		     expiration_mode = 'interval', expiration_interval_months = 12
		 WHERE tenant_id = $1 AND spatial_mode = 'mooring'
		 RETURNING id`, f.tenant).Scan(&permitTypeID); err != nil {
		t.Fatalf("configure mooring permit type: %v", err)
	}

	var impIdentID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (display_name, status, is_platform_admin) VALUES ('Impersonating Super', 'active', true) RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'impsuper@edge.test', true FROM i)
		 SELECT id FROM i`).Scan(&impIdentID); err != nil {
		t.Fatalf("seed impersonating superuser: %v", err)
	}

	var adminIdentID uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, f.adminID).Scan(&adminIdentID); err != nil {
		t.Fatalf("lookup admin identity_id: %v", err)
	}
	adminImpCtx := feed.WithImpersonator(ctx, feed.ActorStaff, &f.adminID, &adminIdentID, "Town Admin", impIdentID, "Impersonating Super")

	// 1. Grant + Renewal + Revoke under impersonation on m1.
	var m1 uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1840, 42.0540), 4326), 'available', 'set_in_service', 'IMP-1') RETURNING id`,
		f.tenant).Scan(&m1); err != nil {
		t.Fatalf("seed m1: %v", err)
	}
	u1, id1, v1 := seedMemberWithVessel(t, f, "holder1@imp.test", "Holder One", "Vessel One", 25)
	app1, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &m1,
		AuthedUserID: &u1, AuthedIdentityID: &id1, VesselID: &v1, Phone: "555-3001",
		Profile: map[string]any{"full_name": "Holder One"},
	})
	if err != nil {
		t.Fatalf("submit app1: %v", err)
	}
	if err := f.svc.Assign(adminImpCtx, f.tenant, app1, f.adminID, "", "", applications.AssignOpts{
		PermitNumber: "IMP-101", Conditional: true,
	}); err != nil {
		t.Fatalf("impersonated grant: %v", err)
	}

	var p1 uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permits WHERE application_id = $1`, app1).Scan(&p1); err != nil {
		t.Fatalf("lookup p1: %v", err)
	}
	// Backdate p1 into renewal window so holder (impersonated by Superuser) can renew.
	nowDate := time.Now().UTC()
	today := time.Date(nowDate.Year(), nowDate.Month(), nowDate.Day(), 0, 0, 0, 0, time.UTC)
	end1 := today.AddDate(0, 0, 5)
	start1 := end1.AddDate(-1, 0, 0)
	if _, err := f.superPool.Exec(ctx, `UPDATE permits SET period_start = $2, period_end = $3 WHERE id = $1`, p1, start1, end1); err != nil {
		t.Fatalf("update p1 dates: %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE mooring_tenure_history SET started_at = $2 WHERE permit_id = $1`, p1, start1); err != nil {
		t.Fatalf("backdate p1 tenure: %v", err)
	}

	holderImpCtx := feed.WithImpersonator(ctx, feed.ActorResident, &u1, &id1, "Holder One", impIdentID, "Impersonating Super")
	if err := f.svc.RenewPermit(holderImpCtx, f.tenant, u1, p1, ""); err != nil {
		t.Fatalf("impersonated renew: %v", err)
	}
	if err := f.svc.RevokePermit(adminImpCtx, f.tenant, p1, f.adminID); err != nil {
		t.Fatalf("impersonated revoke: %v", err)
	}

	hist1 := listTenureHistoryForTest(t, f, m1)
	if len(hist1) != 2 {
		t.Fatalf("expected 2 tenure rows on m1, got %d", len(hist1))
	}
	// [0] renewal -> revoked, [1] grant -> renewed
	for idx, row := range hist1 {
		if row.RecordedByUserID.Valid || !row.RecordedByIdentityID.Valid || uuid.UUID(row.RecordedByIdentityID.Bytes) != impIdentID {
			t.Fatalf("row %d recorded_by mismatch: user=%v ident=%v (want nil, %s)", idx, row.RecordedByUserID, row.RecordedByIdentityID, impIdentID)
		}
		if row.EndedByUserID.Valid || !row.EndedByIdentityID.Valid || uuid.UUID(row.EndedByIdentityID.Bytes) != impIdentID {
			t.Fatalf("row %d ended_by mismatch: user=%v ident=%v (want nil, %s)", idx, row.EndedByUserID, row.EndedByIdentityID, impIdentID)
		}
	}

	// 2. Exact-spot waitlist offer accept under impersonation on m2.
	var m2 uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.1845, 42.0545), 4326), 'available', 'set_in_service', 'IMP-2') RETURNING id`,
		f.tenant).Scan(&m2); err != nil {
		t.Fatalf("seed m2: %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE permit_types SET waitlist_mode = 'always' WHERE id = $1`, permitTypeID); err != nil {
		t.Fatalf("enable waitlist: %v", err)
	}
	u2, id2, v2 := seedMemberWithVessel(t, f, "holder2@imp.test", "Holder Two", "Vessel Two", 26)
	pt2 := pt(-70.1778, 42.0458)
	app2, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind: applications.KindPoint, Point: &pt2,
		AuthedUserID: &u2, AuthedIdentityID: &id2, VesselID: &v2, Phone: "555-3002",
		Profile: map[string]any{"full_name": "Holder Two"},
	})
	if err != nil {
		t.Fatalf("submit app2: %v", err)
	}
	if _, err := f.superPool.Exec(ctx,
		`UPDATE permit_applications SET status = 'offered', offered_mooring_id = $2 WHERE id = $1`,
		app2, m2); err != nil {
		t.Fatalf("stage offer on app2: %v", err)
	}
	holder2ImpCtx := feed.WithImpersonator(ctx, feed.ActorResident, &u2, &id2, "Holder Two", impIdentID, "Impersonating Super")
	if err := f.svc.AcceptOffer(holder2ImpCtx, f.tenant, app2, u2, ""); err != nil {
		t.Fatalf("impersonated AcceptOffer: %v", err)
	}
	hist2 := listTenureHistoryForTest(t, f, m2)
	if len(hist2) != 1 || hist2[0].SourceKind != "offer_accept" {
		t.Fatalf("expected 1 offer_accept tenure row on m2, got %+v", hist2)
	}
	if hist2[0].RecordedByUserID.Valid || !hist2[0].RecordedByIdentityID.Valid || uuid.UUID(hist2[0].RecordedByIdentityID.Bytes) != impIdentID {
		t.Fatalf("offer_accept recorded_by mismatch: user=%v ident=%v (want nil, %s)", hist2[0].RecordedByUserID, hist2[0].RecordedByIdentityID, impIdentID)
	}
}

