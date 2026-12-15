package applications_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
)

// countMooringsWithStatus returns the number of active moorings in the tenant with the given status.
func countMooringsWithStatus(t *testing.T, f *fixture, status string) int {
	t.Helper()
	var n int
	if e := f.superPool.QueryRow(context.Background(),
		`SELECT count(*) FROM moorings WHERE tenant_id=$1 AND status=$2 AND removed_at IS NULL`, f.tenant, status).Scan(&n); e != nil {
		t.Fatalf("count moorings (%s): %v", status, e)
	}
	return n
}

func appMooringID(t *testing.T, f *fixture, appID uuid.UUID) *string {
	t.Helper()
	var mid *string
	if e := f.superPool.QueryRow(context.Background(),
		`SELECT mooring_id::text FROM permit_applications WHERE id=$1`, appID).Scan(&mid); e != nil {
		t.Fatalf("read application mooring_id: %v", e)
	}
	return mid
}

// TestSubmitPointReservesAppliedForMooring proves a non-waitlist `point` application creates an
// applied_for mooring at the requested point AT SUBMIT, sized by the vessel's swing radius, and
// links the application to it.
func TestSubmitPointReservesAppliedForMooring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.1775, 42.0455) // inside the field
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "reserve@x.test",
	}))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	// An applied_for mooring now exists at the requested point with a reserved radius, linked
	// to the application.
	mid := appMooringID(t, f, id)
	if mid == nil {
		t.Fatalf("application should link the applied_for mooring")
	}
	var status string
	var radius *float64
	if e := f.superPool.QueryRow(ctx,
		`SELECT status, reserved_radius_m FROM moorings WHERE id=$1
		   AND ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint(-70.1775,42.0455),4326)::geography, 1)`,
		*mid).Scan(&status, &radius); e != nil {
		t.Fatalf("read applied_for mooring at the point: %v", e)
	}
	if status != "applied_for" {
		t.Fatalf("mooring status = %q, want applied_for", status)
	}
	if radius == nil || *radius <= 0 {
		t.Fatalf("applied_for mooring should have a swing radius, got %v", radius)
	}
}

// TestSecondPointAppConflictsRejectedAtSubmit proves a SECOND point application whose swing
// circle overlaps the first application's applied_for mooring is rejected at SUBMIT (the
// too_close conflict is now visible immediately, not only at grant).
func TestSecondPointAppConflictsRejectedAtSubmit(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.1775, 42.0455)
	if _, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "first@x.test",
	})); err != nil {
		t.Fatalf("first submit: %v", err)
	}
	// A second application at the SAME point conflicts with the first's applied_for mooring.
	same := pt(-70.1775, 42.0455)
	_, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &same, ApplicantEmail: "second@x.test",
	}))
	var inv applications.ErrInvalidPlacement
	if !isInvalidPlacementErr(err, &inv) {
		t.Fatalf("second app at conflicting point: want ErrInvalidPlacement, got %v", err)
	}
	if !hasReason(inv.Reasons, "too_close_to_mooring") {
		t.Fatalf("expected too_close_to_mooring, got %v", inv.Reasons)
	}
}

// TestGrantFlipsAppliedForMooringInPlace proves granting a point application flips the SAME
// applied_for mooring to assigned (no second mooring row, same id), passing the self-exclusion
// so the grant re-validation does not conflict against its own placeholder. When the HM moves
// the point at grant the placeholder's geom follows.
func TestGrantFlipsAppliedForMooringInPlace(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	p := pt(-70.1775, 42.0455)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "grantme@x.test",
	}))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	midBefore := appMooringID(t, f, id)
	if midBefore == nil {
		t.Fatalf("expected an applied_for mooring linked at submit")
	}
	if got := countMooringsWithStatus(t, f, "applied_for"); got != 1 {
		t.Fatalf("expected 1 applied_for mooring after submit, got %d", got)
	}

	// Grant moving the point slightly (HM dragged the pin) — still inside the field, and the
	// self-exclusion lets the re-validation pass against its own placeholder.
	moved := pt(-70.1776, 42.0456)
	if e := f.svc.Assign(ctx, f.tenant, id, admin, "", "", applications.AssignOpts{Point: &moved, PermitNumber: "AF-1"}); e != nil {
		t.Fatalf("grant: %v", e)
	}
	midAfter := appMooringID(t, f, id)
	if midAfter == nil || *midAfter != *midBefore {
		t.Fatalf("grant must reuse the SAME mooring: before=%v after=%v", midBefore, midAfter)
	}
	// Exactly ONE mooring for this application, now assigned, owned, at the moved point, with
	// its label set to the assigned permit number (the mooring's name on the map).
	var n int
	if e := f.superPool.QueryRow(ctx,
		`SELECT count(*) FROM moorings WHERE id=$1 AND status='assigned' AND owner_user_id IS NOT NULL
		   AND permit_number='AF-1' AND label='AF-1'
		   AND ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint(-70.1776,42.0456),4326)::geography, 1)`,
		*midAfter).Scan(&n); e != nil {
		t.Fatalf("read assigned mooring: %v", e)
	}
	if n != 1 {
		t.Fatalf("expected the SAME mooring assigned at the moved point, got %d", n)
	}
	if got := countMooringsWithStatus(t, f, "applied_for"); got != 0 {
		t.Fatalf("no applied_for moorings should remain after grant, got %d", got)
	}
	// No second mooring was created for the granted point app (the seeded available mooring +
	// the one placeholder-turned-assigned = 2 total).
	var total int
	if e := f.superPool.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE tenant_id=$1`, f.tenant).Scan(&total); e != nil {
		t.Fatalf("count all moorings: %v", e)
	}
	if total != 2 {
		t.Fatalf("expected 2 total moorings (seeded available + the granted one), got %d", total)
	}
}

// TestRejectDeletesAppliedForMooring proves rejecting a point application soft-deletes its
// applied_for placeholder (sets removed_at while preserving the row), while rejecting a
// claim_existing releases its target back to available (unchanged behavior).
func TestRejectDeletesAppliedForMooring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID

	// point: reject soft-deletes the placeholder.
	p := pt(-70.1775, 42.0455)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "rejectpt@x.test",
	}))
	if err != nil {
		t.Fatalf("submit point: %v", err)
	}
	mid := appMooringID(t, f, id)
	if mid == nil {
		t.Fatalf("expected linked applied_for mooring")
	}
	if e := f.svc.Reject(ctx, f.tenant, id, admin, "", "no"); e != nil {
		t.Fatalf("reject point: %v", e)
	}
	var removedSet bool
	if e := f.superPool.QueryRow(ctx, `SELECT removed_at IS NOT NULL FROM moorings WHERE id=$1`, *mid).Scan(&removedSet); e != nil {
		t.Fatalf("check mooring soft-delete: %v", e)
	}
	if !removedSet {
		t.Fatalf("rejecting a point app must soft-delete (set removed_at on) its applied_for placeholder mooring")
	}
	if got := countMooringsWithStatus(t, f, "applied_for"); got != 0 {
		t.Fatalf("expected 0 active applied_for moorings after reject, got %d", got)
	}

	// claim_existing: reject releases the target back to available (unchanged).
	cmid := f.mooringID
	cid, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindClaimExisting, MooringID: &cmid, ApplicantEmail: "rejectclaim@x.test",
	}))
	if err != nil {
		t.Fatalf("submit claim: %v", err)
	}
	if e := f.svc.Reject(ctx, f.tenant, cid, admin, "", "no"); e != nil {
		t.Fatalf("reject claim: %v", e)
	}
	var status string
	if e := f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id=$1`, cmid).Scan(&status); e != nil {
		t.Fatalf("read claim target: %v", e)
	}
	if status != "available" {
		t.Fatalf("claim_existing reject must RELEASE the target to available, got %q", status)
	}
}

// TestWithdrawDeletesAppliedForMooring proves withdrawing a point application soft-deletes its
// applied_for placeholder (sets removed_at while preserving the historical mooring link).
func TestWithdrawDeletesAppliedForMooring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.1775, 42.0455)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "withdrawpt@x.test",
	}))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	var owner uuid.UUID
	_ = f.superPool.QueryRow(ctx, `SELECT user_id FROM permit_applications WHERE id=$1`, id).Scan(&owner)
	mid := appMooringID(t, f, id)
	if mid == nil {
		t.Fatalf("expected linked applied_for mooring")
	}
	if e := f.svc.Withdraw(ctx, f.tenant, id, owner); e != nil {
		t.Fatalf("withdraw: %v", e)
	}
	var removedSet bool
	if e := f.superPool.QueryRow(ctx, `SELECT removed_at IS NOT NULL FROM moorings WHERE id=$1`, *mid).Scan(&removedSet); e != nil {
		t.Fatalf("check mooring soft-delete: %v", e)
	}
	if !removedSet {
		t.Fatalf("withdrawing a point app must soft-delete (set removed_at on) its applied_for placeholder mooring")
	}
	if got := countMooringsWithStatus(t, f, "applied_for"); got != 0 {
		t.Fatalf("expected 0 active applied_for moorings after withdraw, got %d", got)
	}
	// A new point application at the same spot succeeds now that the placeholder is soft-deleted.
	if _, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "reapply@x.test",
	})); err != nil {
		t.Fatalf("re-submit at same point after withdraw: %v", err)
	}
}

// TestWaitlistedPointAppReservesNothing proves a WAITLISTED point application records the point
// but reserves NO mooring at submit (none appears on the map); granting it then creates the
// mooring (the deferred-create path).
func TestWaitlistedPointAppReservesNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	// Make the mooring type waitlist every new application.
	if _, e := f.superPool.Exec(ctx, `UPDATE permit_types SET waitlist_mode='always' WHERE tenant_id=$1`, f.tenant); e != nil {
		t.Fatalf("set waitlist_mode=always: %v", e)
	}
	p := pt(-70.1775, 42.0455)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "wlpt@x.test",
	}))
	if err != nil {
		t.Fatalf("submit waitlisted point: %v", err)
	}
	// Waitlisted: no applied_for mooring exists, and the application is not linked to one.
	if got := countMooringsWithStatus(t, f, "applied_for"); got != 0 {
		t.Fatalf("waitlisted point app must reserve NO mooring, got %d applied_for", got)
	}
	if mid := appMooringID(t, f, id); mid != nil {
		t.Fatalf("waitlisted point app must not link a mooring, got %v", mid)
	}
	var status string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id=$1`, id).Scan(&status)
	if status != "waitlisted" {
		t.Fatalf("expected waitlisted status, got %q", status)
	}
	// Offer → accept → grant: a mooring is created NOW (deferred-create path).
	if e := f.svc.Offer(ctx, f.tenant, id, admin); e != nil {
		t.Fatalf("offer: %v", e)
	}
	var owner uuid.UUID
	_ = f.superPool.QueryRow(ctx, `SELECT user_id FROM permit_applications WHERE id=$1`, id).Scan(&owner)
	if e := f.svc.AcceptOffer(ctx, f.tenant, id, owner, ""); e != nil {
		t.Fatalf("accept offer: %v", e)
	}
	// AcceptOffer for a mooring type goes to approved; the HM then grants.
	if e := f.svc.Assign(ctx, f.tenant, id, admin, "", "", applications.AssignOpts{PermitNumber: "WL-1"}); e != nil {
		t.Fatalf("grant waitlisted point: %v", e)
	}
	var n int
	if e := f.superPool.QueryRow(ctx,
		`SELECT count(*) FROM moorings WHERE tenant_id=$1 AND status='assigned' AND permit_number='WL-1'`, f.tenant).Scan(&n); e != nil {
		t.Fatalf("read granted mooring: %v", e)
	}
	if n != 1 {
		t.Fatalf("granting a waitlisted point app should create exactly 1 mooring, got %d", n)
	}
}

func isInvalidPlacementErr(err error, target *applications.ErrInvalidPlacement) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(applications.ErrInvalidPlacement); ok {
		*target = e
		return true
	}
	return false
}

func hasReason(reasons []string, want string) bool {
	return slices.Contains(reasons, want)
}
