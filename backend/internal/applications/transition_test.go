package applications_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
)

func TestGrantRequiresPermitNumber(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.178, 42.046)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &p, ApplicantEmail: "bo@x.test"}))
	if err != nil {
		t.Fatal(err)
	}
	// The HM grant must carry a permit number (every permit has one — it's also the mooring's name).
	if err := f.svc.Assign(ctx, f.tenant, id, f.adminID, "", "", applications.AssignOpts{}); !errors.Is(err, applications.ErrPermitNumberRequired) {
		t.Fatalf("grant without permit number: want ErrPermitNumberRequired, got %v", err)
	}
	// With a number it succeeds.
	if err := f.svc.Assign(ctx, f.tenant, id, f.adminID, "", "", applications.AssignOpts{PermitNumber: "P-9"}); err != nil {
		t.Fatalf("grant with permit number: %v", err)
	}
}

func TestApproveAssignPointCreatesMooring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	p := pt(-70.178, 42.046)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &p, ApplicantEmail: "bo@x.test"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Approve(ctx, f.tenant, id, admin, "", "looks good"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := f.svc.Assign(ctx, f.tenant, id, admin, "http://harbor.app/ptown", "", applications.AssignOpts{PermitNumber: "P-1"}); err != nil {
		t.Fatalf("assign: %v", err)
	}
	// The granted status email links straight to the holder's permit page (the
	// /permits/{id} CTA), built from the tenant host like resetLink.
	f.mailer.mu.Lock()
	grantMail := f.mailer.last
	f.mailer.mu.Unlock()
	if !strings.Contains(grantMail.HTMLBody, "/permits/") || !strings.Contains(grantMail.TextBody, "/permits/") {
		t.Fatalf("granted email missing permit link CTA:\nHTML=%s\nTEXT=%s", grantMail.HTMLBody, grantMail.TextBody)
	}
	// a new assigned mooring exists near the point, owned by the applicant
	var n int
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE tenant_id=$1 AND status='assigned' AND owner_user_id IS NOT NULL
		AND ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint(-70.178,42.046),4326)::geography, 5)`, f.tenant).Scan(&n)
	if n != 1 {
		t.Fatalf("expected 1 assigned mooring at the point, got %d", n)
	}
	// illegal transition: assign again
	if err := f.svc.Assign(ctx, f.tenant, id, admin, "", "", applications.AssignOpts{}); !errors.Is(err, applications.ErrIllegalTransition) {
		t.Fatalf("expected ErrIllegalTransition, got %v", err)
	}
}

// TestAssignPointDirectlyFromSubmitted exercises the single terminal Approve = grant
// model: no start-review, no separate approve — grant a mooring point application
// straight from `submitted` and it lands at `granted` with a new assigned mooring.
func TestAssignPointDirectlyFromSubmitted(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	p := pt(-70.178, 42.046)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &p, ApplicantEmail: "direct@x.test"}))
	if err != nil {
		t.Fatal(err)
	}
	// Grant directly from submitted (no Approve / Start review hop).
	if err := f.svc.Assign(ctx, f.tenant, id, admin, "", "", applications.AssignOpts{PermitNumber: "P-1"}); err != nil {
		t.Fatalf("assign from submitted: %v", err)
	}
	var status string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM permit_applications WHERE id=$1`, id).Scan(&status)
	if status != "granted" {
		t.Fatalf("expected application granted, got %s", status)
	}
	// a new assigned mooring exists near the point, owned by the applicant
	var nm int
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM moorings WHERE tenant_id=$1 AND status='assigned' AND owner_user_id IS NOT NULL
		AND ST_DWithin(geom::geography, ST_SetSRID(ST_MakePoint(-70.178,42.046),4326)::geography, 5)`, f.tenant).Scan(&nm)
	if nm != 1 {
		t.Fatalf("expected 1 assigned mooring at the point, got %d", nm)
	}
	// a permit instance was created for the holder
	var np int
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE tenant_id=$1 AND status='active' AND application_id=$2`, f.tenant, id).Scan(&np)
	if np != 1 {
		t.Fatalf("expected 1 active permit, got %d", np)
	}
}

func TestAssignClaimExistingAssignsTarget(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	mid := f.mooringID
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindClaimExisting, MooringID: &mid, ApplicantEmail: "a@x.test"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Approve(ctx, f.tenant, id, admin, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Assign(ctx, f.tenant, id, admin, "", "", applications.AssignOpts{PermitNumber: "P-1"}); err != nil {
		t.Fatal(err)
	}
	var status string
	var owner *uuid.UUID
	_ = f.superPool.QueryRow(ctx, `SELECT status, owner_user_id FROM moorings WHERE id=$1`, mid).Scan(&status, &owner)
	if status != "assigned" || owner == nil {
		t.Fatalf("expected target assigned+owned, got status=%s owner=%v", status, owner)
	}
}

func TestRejectClaimExistingReleasesMooring(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	admin := f.adminID
	mid := f.mooringID
	id, _, _ := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindClaimExisting, MooringID: &mid, ApplicantEmail: "a@x.test"}))
	if err := f.svc.Reject(ctx, f.tenant, id, admin, "", "no"); err != nil {
		t.Fatalf("reject: %v", err)
	}
	var status string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id=$1`, mid).Scan(&status)
	if status != "available" {
		t.Fatalf("expected released to available, got %s", status)
	}
}

func TestWithdrawByOwnerOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.178, 42.046)
	id, _, _ := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &p, ApplicantEmail: "owner@x.test"}))
	// find the owner id
	var owner uuid.UUID
	_ = f.superPool.QueryRow(ctx, `SELECT user_id FROM permit_applications WHERE id=$1`, id).Scan(&owner)
	// non-owner cannot withdraw
	if err := f.svc.Withdraw(ctx, f.tenant, id, uuid.New()); !errors.Is(err, applications.ErrNotOwner) {
		t.Fatalf("expected ErrNotOwner, got %v", err)
	}
	// owner can
	if err := f.svc.Withdraw(ctx, f.tenant, id, owner); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
}
