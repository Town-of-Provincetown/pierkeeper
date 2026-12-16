package documents_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestCanVerifyEvidenceRoles(t *testing.T) {
	ctx := context.Background()
	tenantA := uuid.New()
	tenantB := uuid.New()
	assignedMooring := uuid.New()
	unassignedMooring := uuid.New()
	vesselID := uuid.New()

	admin := &auth.Identity{IdentityID: uuid.New(), TenantID: tenantA, Role: auth.RoleAdmin}
	nilTenantAdmin := &auth.Identity{IdentityID: uuid.New(), TenantID: uuid.Nil, Role: auth.RoleAdmin}
	wrongTenantAdmin := &auth.Identity{IdentityID: uuid.New(), TenantID: tenantB, Role: auth.RoleAdmin}
	superuser := &auth.Identity{IdentityID: uuid.New(), IsPlatformAdmin: true}
	customer := &auth.Identity{IdentityID: uuid.New(), TenantID: tenantA, Role: auth.RoleUser}
	servicer := &auth.Identity{IdentityID: uuid.New(), TenantID: tenantA, Role: documents.RoleServicer}
	nilTenantServicer := &auth.Identity{IdentityID: servicer.IdentityID, TenantID: uuid.Nil, Role: documents.RoleServicer}

	checker := documents.ServicerAssignmentFunc(func(_ context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
		return tid == tenantA && actor.IdentityID == servicer.IdentityID && mooringID == assignedMooring, nil
	})

	if documents.ValidEvidenceKind("passport") {
		t.Fatal("ValidEvidenceKind should reject invalid kind")
	}
	if documents.ValidSubjectKind("harbor") {
		t.Fatal("ValidSubjectKind should reject invalid subject kind")
	}
	if ok, err := documents.CanVerifyEvidence(ctx, uuid.Nil, admin, documents.EvidenceKindInsurance, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
		t.Fatalf("nil tenant must return false: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, admin, "passport", documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
		t.Fatalf("invalid evidence kind must return false: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, admin, documents.EvidenceKindInsurance, "harbor", vesselID, checker); err != nil || ok {
		t.Fatalf("invalid subject kind must return false: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, admin, documents.EvidenceKindInsurance, documents.SubjectKindVessel, uuid.Nil, checker); err != nil || ok {
		t.Fatalf("nil subjectID must return false: ok=%v err=%v", ok, err)
	}

	allKinds := []documents.EvidenceKind{
		documents.EvidenceKindInsurance,
		documents.EvidenceKindRegistration,
		documents.EvidenceKindResidency,
		documents.EvidenceKindInspectionReport,
	}

	// Town Admin and Superuser can verify all 4 kinds; nil-tenant non-platform roles are refused.
	for _, kind := range allKinds {
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, admin, kind, documents.SubjectKindVessel, vesselID, checker); err != nil || !ok {
			t.Fatalf("admin should verify %s: ok=%v err=%v", kind, ok, err)
		}
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, superuser, kind, documents.SubjectKindMooring, unassignedMooring, checker); err != nil || !ok {
			t.Fatalf("superuser should verify %s: ok=%v err=%v", kind, ok, err)
		}
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, nilTenantAdmin, kind, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
			t.Fatalf("non-platform admin with nil tenant must not verify %s: ok=%v err=%v", kind, ok, err)
		}
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, wrongTenantAdmin, kind, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
			t.Fatalf("wrong-tenant admin must not verify %s: ok=%v err=%v", kind, ok, err)
		}
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, customer, kind, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
			t.Fatalf("customer must not verify %s: ok=%v err=%v", kind, ok, err)
		}
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, nil, kind, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
			t.Fatalf("nil actor must not verify %s: ok=%v err=%v", kind, ok, err)
		}
	}

	// Servicer seam: allowed ONLY on inspection_report for assigned mooring with matching tenant and non-nil checker.
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, servicer, documents.EvidenceKindInspectionReport, documents.SubjectKindMooring, assignedMooring, checker); err != nil || !ok {
		t.Fatalf("assigned servicer should verify inspection_report on assigned mooring: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, nilTenantServicer, documents.EvidenceKindInspectionReport, documents.SubjectKindMooring, assignedMooring, checker); err != nil || ok {
		t.Fatalf("servicer with nil tenant must not verify: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, servicer, documents.EvidenceKindInspectionReport, documents.SubjectKindMooring, assignedMooring, nil); err != nil || ok {
		t.Fatalf("servicer with nil checker must fail closed: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, servicer, documents.EvidenceKindInspectionReport, documents.SubjectKindMooring, unassignedMooring, checker); err != nil || ok {
		t.Fatalf("servicer must be refused on unassigned mooring: ok=%v err=%v", ok, err)
	}
	if ok, err := documents.CanVerifyEvidence(ctx, tenantA, servicer, documents.EvidenceKindInspectionReport, documents.SubjectKindVessel, vesselID, checker); err != nil || ok {
		t.Fatalf("servicer must be refused on non-mooring subject: ok=%v err=%v", ok, err)
	}
	for _, kind := range []documents.EvidenceKind{documents.EvidenceKindInsurance, documents.EvidenceKindRegistration, documents.EvidenceKindResidency} {
		if ok, err := documents.CanVerifyEvidence(ctx, tenantA, servicer, kind, documents.SubjectKindMooring, assignedMooring, checker); err != nil || ok {
			t.Fatalf("servicer must be refused on %s: ok=%v err=%v", kind, ok, err)
		}
	}
}

type evidenceFixture struct {
	ctx        context.Context
	superPool  *pgxpool.Pool
	appPool    *pgxpool.Pool
	store      *db.Store
	docSvc     *documents.Service
	evSvc      *documents.EvidenceService
	tenantA    uuid.UUID
	tenantB    uuid.UUID
	adminA     *auth.Identity
	adminB     *auth.Identity
	superuser  *auth.Identity
	customerA1 *auth.Identity
	customerA2 *auth.Identity
	servicerA  *auth.Identity
	vesselA1        uuid.UUID
	removedVesselA1 uuid.UUID
	vesselB         uuid.UUID
	mooringA1       uuid.UUID
	mooringA2       uuid.UUID
	appA1           uuid.UUID
	permitA1        uuid.UUID
	docA1           uuid.UUID
	docA1TownA      uuid.UUID
	docA1TownB      uuid.UUID
	docA2           uuid.UUID
	docA2TownA      uuid.UUID
	docServ         uuid.UUID
	policyA1        uuid.UUID
	policyA2        uuid.UUID
	policyDoc       uuid.UUID
}

func setupEvidenceFixture(t *testing.T) *evidenceFixture {
	t.Helper()
	ctx := context.Background()
	dsn := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	t.Cleanup(superPool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(appPool.Close)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var tA, tB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('eva', 'Town A') RETURNING id`).Scan(&tA))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('evb', 'Town B') RETURNING id`).Scan(&tB))

	mkUser := func(tid uuid.UUID, email, role string) (uuid.UUID, uuid.UUID) {
		var identID, memberID uuid.UUID
		must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $1, true FROM i) SELECT id FROM i`, email).Scan(&identID))
		must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1, $2, $3, $4) RETURNING id`, tid, identID, email, role).Scan(&memberID))
		return identID, memberID
	}

	adminAIdent, adminAMember := mkUser(tA, "admin-a@x.test", "admin")
	adminBIdent, adminBMember := mkUser(tB, "admin-b@x.test", "admin")
	custA1Ident, custA1Member := mkUser(tA, "cust-a1@x.test", "user")
	custA2Ident, custA2Member := mkUser(tA, "cust-a2@x.test", "user")

	var superIdent, servIdent uuid.UUID
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status, is_platform_admin) VALUES ('active', true) RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'super@x.test', true FROM i) SELECT id FROM i`).Scan(&superIdent))
	must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'servicer@x.test', true FROM i) SELECT id FROM i`).Scan(&servIdent))

	// Vessel types + gl_code + permit_type in Town A and Town B.
	var vtA, vtB, glA, ptA uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Powerboat', 'powerboat', 0, true, true, 'always', 'optional') RETURNING id`, tA).Scan(&vtA))
	must(superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Powerboat', 'powerboat', 0, true, true, 'always', 'optional') RETURNING id`, tB).Scan(&vtB))
	must(superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000-MOOR') RETURNING id`, tA).Scan(&glA))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode, requires_vessel)
		VALUES ($1, 'Mooring', 'mooring', '', 10000, $2, true, 'annual', 'mooring', true) RETURNING id`, tA, glA).Scan(&ptA))

	var vA1, vA1Removed, vB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Powerboat', 'powerboat', 'Sea Fox', 22) RETURNING id`, custA1Ident, tA, vtA).Scan(&vA1))
	_, err = superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tA, vA1)
	must(err)

	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, removed_at)
		VALUES ($1, $2, $3, 'Powerboat', 'powerboat', 'Removed Skiff', 15, now()) RETURNING id`, custA1Ident, tA, vtA).Scan(&vA1Removed))
	_, err = superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tA, vA1Removed)
	must(err)

	// vB belongs to custA1 too, but is registered ONLY in Town B.
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Powerboat', 'powerboat', 'Other Town Boat', 20) RETURNING id`, custA1Ident, tB, vtB).Scan(&vB))
	_, err = superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, tB, vB)
	must(err)

	var mA1, mA2 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-A1') RETURNING id`, tA, custA1Member).Scan(&mA1))
	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'available', 'M-A2') RETURNING id`, tA).Scan(&mA2))

	var appA1, permitA1 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id)
		VALUES ($1, $2, $3, 1, 'submitted', $4) RETURNING id`, tA, custA1Member, ptA, vA1).Scan(&appA1))
	must(superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status, mooring_id)
		VALUES ($1, $2, $3, $4, 'M-001', 'active', $5) RETURNING id`, tA, ptA, appA1, custA1Member, mA1).Scan(&permitA1))

	store := db.NewStore(appPool)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	must(err)
	docSvc := documents.NewService(store, blob)

	upload := func(owner uuid.UUID, tid *uuid.UUID, name string) uuid.UUID {
		d, err := docSvc.Upload(ctx, owner, tid, name, "application/pdf", int64(len("%PDF-1.4 "+name)), "", bytes.NewReader([]byte("%PDF-1.4 "+name)))
		must(err)
		return d.ID
	}

	docA1 := upload(custA1Ident, nil, "cust-a1.pdf")
	docA1TownA := upload(custA1Ident, &tA, "town-a-cust1.pdf")
	docA1TownB := upload(custA1Ident, &tB, "town-b-only.pdf")
	docA2 := upload(custA2Ident, nil, "stranger-a2.pdf")
	docA2TownA := upload(custA2Ident, &tA, "town-a-cust2.pdf")
	docServ := upload(servIdent, nil, "servicer-report.pdf")
	policyDoc := upload(custA1Ident, nil, "coi.pdf")

	var polA1, polA2 uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number, document_id)
		VALUES ($1, 'Customer A1', 'Harbor Mutual', 'POL-1', $2) RETURNING id`, custA1Ident, policyDoc).Scan(&polA1))
	must(superPool.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number)
		VALUES ($1, 'Customer A2', 'Coastal Ins', 'POL-2') RETURNING id`, custA2Ident).Scan(&polA2))

	evSvc := documents.NewEvidenceService(store).SetServicerChecker(
		documents.ServicerAssignmentFunc(func(_ context.Context, tid uuid.UUID, actor *auth.Identity, mooringID uuid.UUID) (bool, error) {
			return tid == tA && actor.IdentityID == servIdent && mooringID == mA1, nil
		}),
	)

	return &evidenceFixture{
		ctx:             ctx,
		superPool:       superPool,
		appPool:         appPool,
		store:           store,
		docSvc:          docSvc,
		evSvc:           evSvc,
		tenantA:         tA,
		tenantB:         tB,
		adminA:          &auth.Identity{IdentityID: adminAIdent, TenantID: tA, MembershipID: adminAMember, Role: auth.RoleAdmin},
		adminB:          &auth.Identity{IdentityID: adminBIdent, TenantID: tB, MembershipID: adminBMember, Role: auth.RoleAdmin},
		superuser:       &auth.Identity{IdentityID: superIdent, IsPlatformAdmin: true},
		customerA1:      &auth.Identity{IdentityID: custA1Ident, TenantID: tA, MembershipID: custA1Member, Role: auth.RoleUser},
		customerA2:      &auth.Identity{IdentityID: custA2Ident, TenantID: tA, MembershipID: custA2Member, Role: auth.RoleUser},
		servicerA:       &auth.Identity{IdentityID: servIdent, TenantID: tA, Role: documents.RoleServicer},
		vesselA1:        vA1,
		removedVesselA1: vA1Removed,
		vesselB:         vB,
		mooringA1:       mA1,
		mooringA2:       mA2,
		appA1:           appA1,
		permitA1:        permitA1,
		docA1:           docA1,
		docA1TownA:      docA1TownA,
		docA1TownB:      docA1TownB,
		docA2:           docA2,
		docA2TownA:      docA2TownA,
		docServ:         docServ,
		policyA1:        polA1,
		policyA2:        polA2,
		policyDoc:       policyDoc,
	}
}

func TestEvidenceServiceAllKindsAndPermissions(t *testing.T) {
	t.Parallel()
	f := setupEvidenceFixture(t)

	// 1. Customer cannot mark checked on creation.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA1,
		Issuer:       "Town Clerk",
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("customer MarkChecked create: want ErrEvidenceCheckForbidden, got %v", err)
	}

	// 2. Customer submissions across residency (person), registration (vessel), insurance (permit/application) default to unverified.
	resEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA1,
		Issuer:       "Town Clerk",
		EffectiveOn:  "2026-01-01",
		ExpiresOn:    "2026-12-31",
		Notes:        "Utility bill",
	})
	if err != nil {
		t.Fatalf("customer create residency: %v", err)
	}
	if resEv.VerificationState != documents.VerificationUnverified || resEv.CheckedAt != nil || resEv.CheckedByIdentityID != nil {
		t.Fatalf("expected unverified state, got %+v", resEv)
	}

	regEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA1,
		Issuer:       "USCG",
		ExpiresOn:    "2027-05-01",
	})
	if err != nil {
		t.Fatalf("customer create registration: %v", err)
	}

	insEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindPermit,
		SubjectID:         f.permitA1,
		InsurancePolicyID: &f.policyA1,
		Issuer:            "Harbor Mutual",
	})
	if err != nil {
		t.Fatalf("customer create insurance: %v", err)
	}

	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindApplication,
		SubjectID:    f.appA1,
		DocumentID:   &f.docA1,
		Issuer:       "RMV",
	}); err != nil {
		t.Fatalf("customer create application evidence: %v", err)
	}

	// Customer cannot verify any evidence row.
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.customerA1, resEv.ID); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("customer MarkEvidenceChecked: want ErrEvidenceCheckForbidden, got %v", err)
	}

	// 3. Town Admin verifies residency, registration, and insurance; Superuser without users row verifies too.
	checkedRes, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, resEv.ID)
	if err != nil {
		t.Fatalf("admin mark residency checked: %v", err)
	}
	if checkedRes.VerificationState != documents.VerificationChecked || checkedRes.CheckedAt == nil ||
		checkedRes.CheckedByUserID == nil || *checkedRes.CheckedByUserID != f.adminA.MembershipID ||
		checkedRes.CheckedByIdentityID == nil || *checkedRes.CheckedByIdentityID != f.adminA.IdentityID {
		t.Fatalf("unexpected checked residency row: %+v", checkedRes)
	}

	checkedReg, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.superuser, regEv.ID)
	if err != nil {
		t.Fatalf("superuser mark registration checked: %v", err)
	}
	if checkedReg.VerificationState != documents.VerificationChecked || checkedReg.CheckedByUserID != nil ||
		checkedReg.CheckedByIdentityID == nil || *checkedReg.CheckedByIdentityID != f.superuser.IdentityID {
		t.Fatalf("unexpected superuser checked row: %+v", checkedReg)
	}

	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, insEv.ID); err != nil {
		t.Fatalf("admin mark insurance checked: %v", err)
	}

	// 4. Mooring Servicer seam (#44): assigned mooring + inspection_report succeeds; unassigned or other kinds refused.
	inspEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docServ,
		Issuer:       "Cape Mooring Service",
		EffectiveOn:  "2026-06-01",
		ExpiresOn:    "2027-06-01",
		Notes:        "Chain and pennant inspected",
		MarkChecked:  true,
	})
	if err != nil {
		t.Fatalf("assigned servicer create checked inspection_report: %v", err)
	}
	if inspEv.VerificationState != documents.VerificationChecked || inspEv.CheckedByUserID != nil ||
		inspEv.CheckedByIdentityID == nil || *inspEv.CheckedByIdentityID != f.servicerA.IdentityID {
		t.Fatalf("unexpected servicer checked row: %+v", inspEv)
	}

	// Servicer on unassigned mooring -> forbidden.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA2,
		DocumentID:   &f.docServ,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("unassigned servicer create: want ErrEvidenceCheckForbidden, got %v", err)
	}

	// Servicer on assigned mooring with non-inspection kind -> forbidden.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInsurance,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docServ,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("servicer insurance on assigned mooring: want ErrEvidenceCheckForbidden, got %v", err)
	}

	// Admin can create checked inspection_report on unassigned mooringA2.
	adminDoc := f.docServ
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA2,
		DocumentID:   &adminDoc,
		MarkChecked:  false,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("admin attaching servicer doc to unowned mooring must require staff/owner ownership, got %v", err)
	}

	// Admin creates doc owned by adminA and attaches checked inspection_report to mooringA2.
	adminUploaded, err := f.docSvc.Upload(f.ctx, f.adminA.IdentityID, &f.tenantA, "admin-insp.pdf", "application/pdf", 18, "", bytes.NewReader([]byte("%PDF-1.4 admininsp")))
	if err != nil {
		t.Fatalf("admin upload: %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA2,
		DocumentID:   &adminUploaded.ID,
		Issuer:       "Harbormaster",
		MarkChecked:  true,
	}); err != nil {
		t.Fatalf("admin create checked inspection_report on mooringA2: %v", err)
	}

	// Validation errors.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("missing sources: want ErrInvalidEvidenceInput, got %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindRegistration,
		SubjectKind:       documents.SubjectKindVessel,
		SubjectID:         f.vesselA1,
		InsurancePolicyID: &f.policyA1,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("policy on registration: want ErrInvalidEvidenceInput, got %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA1,
		EffectiveOn:  "05/01/2026",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("invalid date format: want ErrInvalidEvidenceInput, got %v", err)
	}
}

func TestEvidenceSupersessionAndReadOnlyHistory(t *testing.T) {
	t.Parallel()
	f := setupEvidenceFixture(t)

	// Create checked registration row as Admin.
	first, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA1,
		Issuer:       "MA Env Police",
		EffectiveOn:  "2025-01-01",
		ExpiresOn:    "2026-01-01",
		Notes:        "2025 registration",
		MarkChecked:  true,
	})
	if err != nil {
		t.Fatalf("create first evidence: %v", err)
	}

	// Customer cannot mutate metadata on a checked row directly; must replace it.
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, first.ID, documents.UpdateEvidenceMetadataInput{
		Issuer: "Tampered",
	}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("customer edit checked metadata: want ErrEvidenceCheckForbidden, got %v", err)
	}

	// Admin updates metadata on active row without altering the underlying document row.
	edited, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, first.ID, documents.UpdateEvidenceMetadataInput{
		Issuer:      "MA Environmental Police",
		EffectiveOn: "2025-01-02",
		ExpiresOn:   "2026-01-02",
		Notes:       "Corrected issuer spelling",
	})
	if err != nil {
		t.Fatalf("admin update metadata: %v", err)
	}
	if edited.Issuer != "MA Environmental Police" || edited.Notes != "Corrected issuer spelling" {
		t.Fatalf("metadata update did not persist: %+v", edited)
	}

	// Customer replaces the expired/checked registration with a new upload (stays unverified).
	newDoc, err := f.docSvc.Upload(f.ctx, f.customerA1.IdentityID, nil, "reg-2026.pdf", "application/pdf", 18, "", bytes.NewReader([]byte("%PDF-1.4 reg2026")))
	if err != nil {
		t.Fatalf("upload replacement doc: %v", err)
	}
	second, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.customerA1, first.ID, documents.ReplaceEvidenceInput{
		DocumentID:  &newDoc.ID,
		Issuer:      "MA Environmental Police",
		EffectiveOn: "2026-01-01",
		ExpiresOn:   "2027-01-01",
		Notes:       "2026 renewal",
		MarkChecked: false,
	})
	if err != nil {
		t.Fatalf("customer replace evidence: %v", err)
	}
	if second.VerificationState != documents.VerificationUnverified || second.DocumentID == nil || *second.DocumentID != newDoc.ID {
		t.Fatalf("unexpected replacement row: %+v", second)
	}

	// Active list shows only the new row; history list shows both with superseded link.
	active, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.adminA, documents.SubjectKindVessel, f.vesselA1, nil, false)
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	if len(active) != 1 || active[0].ID != second.ID {
		t.Fatalf("expected only active replacement row, got %+v", active)
	}

	all, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.adminA, documents.SubjectKindVessel, f.vesselA1, nil, true)
	if err != nil {
		t.Fatalf("list history: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 rows in history, got %d", len(all))
	}
	priorRead, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, f.adminA, first.ID)
	if err != nil {
		t.Fatalf("get superseded row: %v", err)
	}
	if priorRead.SupersededAt == nil || priorRead.SupersededByID == nil || *priorRead.SupersededByID != second.ID {
		t.Fatalf("prior row missing supersession pointers: %+v", priorRead)
	}

	// Superseded row is strictly read-only: refuse re-supersession, check, and metadata update.
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, first.ID, documents.ReplaceEvidenceInput{
		DocumentID:  &newDoc.ID,
		MarkChecked: true,
	}); !errors.Is(err, documents.ErrEvidenceSuperseded) {
		t.Fatalf("re-supersede: want ErrEvidenceSuperseded, got %v", err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, first.ID); !errors.Is(err, documents.ErrEvidenceSuperseded) {
		t.Fatalf("check superseded: want ErrEvidenceSuperseded, got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, first.ID, documents.UpdateEvidenceMetadataInput{
		Issuer: "Should Fail",
	}); !errors.Is(err, documents.ErrEvidenceSuperseded) {
		t.Fatalf("edit superseded: want ErrEvidenceSuperseded, got %v", err)
	}

	// Original documents row remains untouched.
	origMeta, err := f.docSvc.Meta(f.ctx, f.docA1)
	if err != nil || origMeta.OriginalFilename != "cust-a1.pdf" {
		t.Fatalf("original document mutated or missing: meta=%+v err=%v", origMeta, err)
	}
}

func TestEvidenceCrossTenantAndBinaryAuth(t *testing.T) {
	t.Parallel()
	f := setupEvidenceFixture(t)

	// 1. Customer cannot attach stranger's document or someone else's subject.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA2,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("attach stranger doc: want ErrNotOwner, got %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA2, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA2,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("attach to stranger vessel: want ErrNotOwner, got %v", err)
	}

	// 2. Town A Admin cannot attach Town B-scoped document or Town B-only vessel.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA1TownB,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("cross-town scoped document: want ErrNotOwner, got %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselB,
		DocumentID:   &f.docA1,
	}); !errors.Is(err, documents.ErrSubjectNotFound) {
		t.Fatalf("unused cross-town vessel: want ErrSubjectNotFound, got %v", err)
	}

	// 3. Authorized evidence records make DocumentReferencedInTenant true ONLY in the owning tenant.
	servEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docServ,
		MarkChecked:  true,
	})
	if err != nil {
		t.Fatalf("create servicer inspection: %v", err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantA, f.docServ); err != nil || !ok {
		t.Fatalf("expected docServ referenced in tenantA: ok=%v err=%v", ok, err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantB, f.docServ); err != nil || ok {
		t.Fatalf("cross-tenant leak in ReferencedInTenant(tenantB, docServ): ok=%v err=%v", ok, err)
	}

	// Cross-tenant admin cannot read or list tenantA's evidence record.
	if _, err := f.evSvc.GetEvidence(f.ctx, f.tenantB, f.adminB, servEv.ID); !errors.Is(err, documents.ErrEvidenceNotFound) {
		t.Fatalf("cross-tenant GetEvidence: want ErrEvidenceNotFound, got %v", err)
	}
	if _, err := f.evSvc.ListEvidence(f.ctx, f.tenantB, f.adminB, documents.SubjectKindMooring, f.mooringA1, nil, true); !errors.Is(err, documents.ErrSubjectNotFound) {
		t.Fatalf("cross-tenant ListEvidence: want ErrSubjectNotFound, got %v", err)
	}

	// 4. Even if a raw SQL insert forges an evidence_records row pointing to stranger docA2 under adminA,
	// DocumentReferencedInTenant refuses to expose docA2 bytes.
	if _, err := f.superPool.Exec(f.ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, submitted_by_identity_id)
		VALUES ($1, 'residency', 'person', $2, $3, $4)`,
		f.tenantA, f.customerA1.MembershipID, f.docA2, f.adminA.IdentityID); err != nil {
		t.Fatalf("insert forged evidence row: %v", err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantA, f.docA2); err != nil || ok {
		t.Fatalf("forged evidence row leaked stranger docA2 via ReferencedInTenant: ok=%v err=%v", ok, err)
	}
}

func TestEvidenceRegressionsAndEdgeCoverage(t *testing.T) {
	t.Parallel()
	f := setupEvidenceFixture(t)

	// --- Regression 1: Inverted date ranges rejected in Create, Update (full & partial), and Replace ---
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA1,
		EffectiveOn:  "2026-06-02",
		ExpiresOn:    "2026-06-01",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("CreateEvidence inverted dates: want ErrInvalidEvidenceInput, got %v", err)
	}

	// Equal effective_on == expires_on is valid.
	ev, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &f.docA1,
		Issuer:       "USCG",
		EffectiveOn:  "2026-01-10",
		ExpiresOn:    "2026-06-10",
		Notes:        "initial",
	})
	if err != nil {
		t.Fatalf("CreateEvidence valid range: %v", err)
	}

	// UpdateEvidenceMetadata: full inverted dates.
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		EffectiveOn: "2026-07-02",
		ExpiresOn:   "2026-07-01",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata full inverted dates: want ErrInvalidEvidenceInput, got %v", err)
	}
	// UpdateEvidenceMetadata: partial EffectiveOn raised past existing ExpiresOn (2026-06-10).
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		EffectiveOn: "2026-07-01",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata partial effectiveOn > existing expiresOn: want ErrInvalidEvidenceInput, got %v", err)
	}
	// UpdateEvidenceMetadata: partial ExpiresOn lowered below existing EffectiveOn (2026-01-10).
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		ExpiresOn: "2025-12-31",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata partial expiresOn < existing effectiveOn: want ErrInvalidEvidenceInput, got %v", err)
	}
	// UpdateEvidenceMetadata: customer updates metadata on own unverified row preserving existing dates, and ClearExpiresOn works.
	updatedUnverified, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		Issuer: "USCG Updated",
		Notes:  "kept dates",
	})
	if err != nil {
		t.Fatalf("UpdateEvidenceMetadata preserve dates: %v", err)
	}
	if updatedUnverified.EffectiveOn == nil || *updatedUnverified.EffectiveOn != "2026-01-10" ||
		updatedUnverified.ExpiresOn == nil || *updatedUnverified.ExpiresOn != "2026-06-10" {
		t.Fatalf("expected dates preserved, got %+v", updatedUnverified)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		EffectiveOn:      "2026-01-01",
		ClearEffectiveOn: true,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("set and clear effectiveOn: want ErrInvalidEvidenceInput, got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		ExpiresOn:      "2026-01-01",
		ClearExpiresOn: true,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("set and clear expiresOn: want ErrInvalidEvidenceInput, got %v", err)
	}
	cleared, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.UpdateEvidenceMetadataInput{
		ClearEffectiveOn: true,
		ClearExpiresOn:   true,
	})
	if err != nil {
		t.Fatalf("clear dates: %v", err)
	}
	if cleared.EffectiveOn != nil || cleared.ExpiresOn != nil {
		t.Fatalf("expected nil cleared dates, got %+v", cleared)
	}

	// ReplaceEvidence inverted dates rejected.
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{
		DocumentID:  &f.docA1,
		EffectiveOn: "2026-09-02",
		ExpiresOn:   "2026-09-01",
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence inverted dates: want ErrInvalidEvidenceInput, got %v", err)
	}

	// --- Regression 2: Town-scoped customer document (doc.TenantID == tenantA) cannot cross customers ---
	// Servicer cannot attach custA2's town-scoped document onto custA1's assigned mooring.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docA2TownA,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("servicer attach custA2 town-scoped doc: want ErrNotOwner, got %v", err)
	}
	// Admin cannot attach custA2's town-scoped document onto custA1's person, vessel, or unowned mooring.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA2TownA,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("admin attach custA2 town-scoped doc to custA1 person: want ErrNotOwner, got %v", err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA2,
		DocumentID:   &f.docA2TownA,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("admin attach custA2 town-scoped doc to unowned mooring: want ErrNotOwner, got %v", err)
	}
	// Admin CAN attach custA1's own town-scoped document to custA1's person, and DocumentReferencedInTenant authorizes it in tenantA only.
	legitTownEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA1TownA,
		MarkChecked:  true,
	})
	if err != nil {
		t.Fatalf("admin attach custA1 town-scoped doc to custA1: %v", err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantA, f.docA1TownA); err != nil || !ok {
		t.Fatalf("expected custA1 town-scoped doc referenced in tenantA: ok=%v err=%v", ok, err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantB, f.docA1TownA); err != nil || ok {
		t.Fatalf("custA1 town-scoped doc leaked to tenantB: ok=%v err=%v", ok, err)
	}
	// Even if a raw SQL insert references custA2's town-scoped doc under custA1 + adminA, DocumentReferencedInTenant refuses it.
	if _, err := f.superPool.Exec(f.ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, submitted_by_identity_id)
		VALUES ($1, 'residency', 'person', $2, $3, $4)`,
		f.tenantA, f.customerA1.MembershipID, f.docA2TownA, f.adminA.IdentityID); err != nil {
		t.Fatalf("insert forged town-scoped evidence row: %v", err)
	}
	if ok, err := f.docSvc.ReferencedInTenant(f.ctx, f.tenantA, f.docA2TownA); err != nil || ok {
		t.Fatalf("forged town-scoped evidence row leaked custA2 doc via ReferencedInTenant: ok=%v err=%v", ok, err)
	}
	_ = legitTownEv

	// --- Regression 3: Non-platform actors with TenantID == uuid.Nil or wrong TenantID are rejected ---
	nilTenantAdmin := &auth.Identity{
		IdentityID:   f.adminA.IdentityID,
		MembershipID: f.adminA.MembershipID,
		Role:         auth.RoleAdmin,
		TenantID:     uuid.Nil,
	}
	nilTenantServicer := &auth.Identity{
		IdentityID: f.servicerA.IdentityID,
		Role:       documents.RoleServicer,
		TenantID:   uuid.Nil,
	}
	wrongTenantCustomer := &auth.Identity{
		IdentityID: f.customerA1.IdentityID,
		MembershipID: uuid.New(),
		Role:       auth.RoleUser,
		TenantID:   f.tenantB,
	}
	for _, actor := range []*auth.Identity{nilTenantAdmin, nilTenantServicer} {
		if ok, err := f.evSvc.CanVerify(f.ctx, f.tenantA, actor, documents.EvidenceKindInspectionReport, documents.SubjectKindMooring, f.mooringA1); err != nil || ok {
			t.Fatalf("nil-tenant non-platform actor must not verify: ok=%v err=%v", ok, err)
		}
		if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, actor, documents.CreateEvidenceInput{
			EvidenceKind: documents.EvidenceKindInspectionReport,
			SubjectKind:  documents.SubjectKindMooring,
			SubjectID:    f.mooringA1,
			DocumentID:   &f.docServ,
			MarkChecked:  true,
		}); err == nil {
			t.Fatalf("nil-tenant non-platform actor CreateEvidence should fail")
		}
		if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, actor, ev.ID); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
			t.Fatalf("nil-tenant non-platform actor MarkEvidenceChecked: want ErrEvidenceCheckForbidden, got %v", err)
		}
		if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, actor, ev.ID, documents.UpdateEvidenceMetadataInput{Issuer: "x"}); err == nil {
			t.Fatalf("nil-tenant non-platform actor UpdateEvidenceMetadata should fail")
		}
		if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, actor, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docServ, MarkChecked: true}); err == nil {
			t.Fatalf("nil-tenant non-platform actor ReplaceEvidence should fail")
		}
		if _, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, actor, ev.ID); err == nil {
			t.Fatalf("nil-tenant non-platform actor GetEvidence should fail")
		}
		if _, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, actor, documents.SubjectKindMooring, f.mooringA1, nil, false); err == nil {
			t.Fatalf("nil-tenant non-platform actor ListEvidence should fail")
		}
	}
	if _, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, wrongTenantCustomer, ev.ID); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("wrong-tenant customer GetEvidence: want ErrNotOwner, got %v", err)
	}

	// --- Gate 1 Coverage: Input validation, errors, servicer flows, subject/read branches ---
	nilID := uuid.Nil
	missingID := uuid.New()
	badKind := documents.EvidenceKind("passport")
	badSubject := documents.SubjectKind("harbor")

	// CreateEvidence validation & error paths.
	createErrCases := []struct {
		name string
		tid  uuid.UUID
		act  *auth.Identity
		in   documents.CreateEvidenceInput
		want error
	}{
		{"nil tenant", uuid.Nil, f.adminA, documents.CreateEvidenceInput{}, documents.ErrInvalidEvidenceInput},
		{"nil actor", f.tenantA, nil, documents.CreateEvidenceInput{}, documents.ErrEvidenceCheckForbidden},
		{"bad kind", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: badKind}, documents.ErrInvalidEvidenceInput},
		{"bad subject", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: badSubject}, documents.ErrInvalidEvidenceInput},
		{"nil subject id", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson}, documents.ErrInvalidEvidenceInput},
		{"nil uuid doc", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, DocumentID: &nilID}, documents.ErrInvalidEvidenceInput},
		{"nil uuid policy", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInsurance, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, InsurancePolicyID: &nilID}, documents.ErrInvalidEvidenceInput},
		{"bad expiresOn", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, DocumentID: &f.docA1, ExpiresOn: "bad"}, documents.ErrInvalidEvidenceInput},
		{"missing doc", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, DocumentID: &missingID}, documents.ErrNotFound},
		{"missing policy", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInsurance, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, InsurancePolicyID: &missingID}, documents.ErrNotFound},
		{"customer foreign policy", f.tenantA, f.customerA1, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInsurance, SubjectKind: documents.SubjectKindVessel, SubjectID: f.vesselA1, InsurancePolicyID: &f.policyA2}, documents.ErrNotOwner},
		{"admin foreign policy", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInsurance, SubjectKind: documents.SubjectKindVessel, SubjectID: f.vesselA1, InsurancePolicyID: &f.policyA2}, documents.ErrNotOwner},
		{"admin policy on unowned mooring", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInsurance, SubjectKind: documents.SubjectKindMooring, SubjectID: f.mooringA2, InsurancePolicyID: &f.policyA1}, documents.ErrNotOwner},
		{"missing person", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson, SubjectID: missingID, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"missing vessel", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindRegistration, SubjectKind: documents.SubjectKindVessel, SubjectID: missingID, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"missing mooring", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInspectionReport, SubjectKind: documents.SubjectKindMooring, SubjectID: missingID, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"missing application", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindApplication, SubjectID: missingID, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"missing permit", f.tenantA, f.adminA, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPermit, SubjectID: missingID, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"customer removed vessel", f.tenantA, f.customerA1, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindRegistration, SubjectKind: documents.SubjectKindVessel, SubjectID: f.removedVesselA1, DocumentID: &f.docA1}, documents.ErrSubjectNotFound},
		{"customer unowned mooring", f.tenantA, f.customerA1, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindInspectionReport, SubjectKind: documents.SubjectKindMooring, SubjectID: f.mooringA2, DocumentID: &f.docA1}, documents.ErrNotOwner},
		{"customer stranger person", f.tenantA, f.customerA2, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPerson, SubjectID: f.customerA1.MembershipID, DocumentID: &f.docA2}, documents.ErrNotOwner},
		{"customer stranger app", f.tenantA, f.customerA2, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindApplication, SubjectID: f.appA1, DocumentID: &f.docA2}, documents.ErrNotOwner},
		{"customer stranger permit", f.tenantA, f.customerA2, documents.CreateEvidenceInput{EvidenceKind: documents.EvidenceKindResidency, SubjectKind: documents.SubjectKindPermit, SubjectID: f.permitA1, DocumentID: &f.docA2}, documents.ErrNotOwner},
	}
	for _, tc := range createErrCases {
		if _, err := f.evSvc.CreateEvidence(f.ctx, tc.tid, tc.act, tc.in); !errors.Is(err, tc.want) {
			t.Fatalf("CreateEvidence %s: want %v, got %v", tc.name, tc.want, err)
		}
	}
	// Admin CAN attach evidence to a removed vessel used at this town.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.removedVesselA1,
		DocumentID:   &f.docA1,
		MarkChecked:  true,
	}); err != nil {
		t.Fatalf("admin evidence on removed used vessel: %v", err)
	}

	// MarkEvidenceChecked validation & servicer check of unverified inspection_report.
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, uuid.Nil, f.adminA, ev.ID); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("MarkEvidenceChecked nil tenant: got %v", err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, nil, ev.ID); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("MarkEvidenceChecked nil actor: got %v", err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, missingID); !errors.Is(err, documents.ErrEvidenceNotFound) {
		t.Fatalf("MarkEvidenceChecked missing: got %v", err)
	}

	unverifiedInsp, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docA1,
	})
	if err != nil {
		t.Fatalf("customer unverified mooring inspection: %v", err)
	}
	// Servicer updates metadata and then marks assigned mooring inspection_report checked.
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.servicerA, unverifiedInsp.ID, documents.UpdateEvidenceMetadataInput{
		Issuer: "Servicer Co",
		Notes:  "Checked chain",
	}); err != nil {
		t.Fatalf("servicer update metadata on assigned mooring inspection: %v", err)
	}
	if checkedByServicer, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.servicerA, unverifiedInsp.ID); err != nil || checkedByServicer.VerificationState != documents.VerificationChecked {
		t.Fatalf("servicer MarkEvidenceChecked assigned mooring: rec=%+v err=%v", checkedByServicer, err)
	}
	// Servicer replaces assigned mooring inspection_report with MarkChecked: true.
	if replacedByServicer, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.servicerA, unverifiedInsp.ID, documents.ReplaceEvidenceInput{
		DocumentID:  &f.docServ,
		Issuer:      "Servicer Co",
		MarkChecked: true,
	}); err != nil || replacedByServicer.VerificationState != documents.VerificationChecked {
		t.Fatalf("servicer ReplaceEvidence assigned mooring: rec=%+v err=%v", replacedByServicer, err)
	} else {
		unverifiedInsp = replacedByServicer
	}

	// UpdateEvidenceMetadata validation & error paths.
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, uuid.Nil, f.adminA, ev.ID, documents.UpdateEvidenceMetadataInput{}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata nil tenant: got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, nil, ev.ID, documents.UpdateEvidenceMetadataInput{}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("UpdateEvidenceMetadata nil actor: got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, ev.ID, documents.UpdateEvidenceMetadataInput{EffectiveOn: "bad"}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata bad effectiveOn: got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, ev.ID, documents.UpdateEvidenceMetadataInput{ExpiresOn: "bad"}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("UpdateEvidenceMetadata bad expiresOn: got %v", err)
	}
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, missingID, documents.UpdateEvidenceMetadataInput{}); !errors.Is(err, documents.ErrEvidenceNotFound) {
		t.Fatalf("UpdateEvidenceMetadata missing: got %v", err)
	}

	// ReplaceEvidence validation & error paths.
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, uuid.Nil, f.adminA, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence nil tenant: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, nil, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("ReplaceEvidence nil actor: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1, EffectiveOn: "bad"}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence bad effectiveOn: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1, ExpiresOn: "bad"}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence bad expiresOn: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, missingID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1}); !errors.Is(err, documents.ErrEvidenceNotFound) {
		t.Fatalf("ReplaceEvidence missing: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence missing sources: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{InsurancePolicyID: &f.policyA1}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ReplaceEvidence policy on registration: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.customerA2, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA2}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("ReplaceEvidence stranger: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.customerA1, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &f.docA1, MarkChecked: true}); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("ReplaceEvidence customer MarkChecked: got %v", err)
	}
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, ev.ID, documents.ReplaceEvidenceInput{DocumentID: &missingID}); !errors.Is(err, documents.ErrNotFound) {
		t.Fatalf("ReplaceEvidence missing doc: got %v", err)
	}

	// GetEvidence & ListEvidence error and filtering paths.
	if _, err := f.evSvc.GetEvidence(f.ctx, uuid.Nil, f.adminA, ev.ID); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("GetEvidence nil tenant: got %v", err)
	}
	if _, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, nil, ev.ID); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("GetEvidence nil actor: got %v", err)
	}
	if _, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, f.customerA2, ev.ID); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("GetEvidence stranger: got %v", err)
	}
	if got, err := f.evSvc.GetEvidence(f.ctx, f.tenantA, f.customerA1, ev.ID); err != nil || got.ID != ev.ID {
		t.Fatalf("GetEvidence owner: got=%+v err=%v", got, err)
	}

	if _, err := f.evSvc.ListEvidence(f.ctx, uuid.Nil, f.adminA, documents.SubjectKindVessel, f.vesselA1, nil, false); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ListEvidence nil tenant: got %v", err)
	}
	if _, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, nil, documents.SubjectKindVessel, f.vesselA1, nil, false); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("ListEvidence nil actor: got %v", err)
	}
	if _, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.adminA, documents.SubjectKindVessel, f.vesselA1, &badKind, false); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("ListEvidence bad kindFilter: got %v", err)
	}
	regKind := documents.EvidenceKindRegistration
	regList, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.customerA1, documents.SubjectKindVessel, f.vesselA1, &regKind, false)
	if err != nil || len(regList) == 0 {
		t.Fatalf("ListEvidence owner kindFilter: len=%d err=%v", len(regList), err)
	}

	// Servicer listing mooringA1 with kindFilter=nil narrows to inspection_report only (hides insurance/registration);
	// requesting non-inspection kind returns ErrEvidenceCheckForbidden.
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindMooring,
		SubjectID:         f.mooringA1,
		InsurancePolicyID: &f.policyA1,
		MarkChecked:       true,
	}); err != nil {
		t.Fatalf("admin add insurance to mooringA1: %v", err)
	}
	servList, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.servicerA, documents.SubjectKindMooring, f.mooringA1, nil, false)
	if err != nil || len(servList) == 0 {
		t.Fatalf("servicer ListEvidence assigned mooring: len=%d err=%v", len(servList), err)
	}
	for _, item := range servList {
		if item.EvidenceKind != documents.EvidenceKindInspectionReport {
			t.Fatalf("servicer ListEvidence leaked non-inspection kind %s", item.EvidenceKind)
		}
	}
	insKind := documents.EvidenceKindInsurance
	if _, err := f.evSvc.ListEvidence(f.ctx, f.tenantA, f.servicerA, documents.SubjectKindMooring, f.mooringA1, &insKind, false); !errors.Is(err, documents.ErrEvidenceCheckForbidden) {
		t.Fatalf("servicer ListEvidence insurance kind: got %v", err)
	}

	// Checker error propagation.
	errBoom := errors.New("checker failed")
	errSvc := documents.NewEvidenceService(f.store).SetServicerChecker(
		documents.ServicerAssignmentFunc(func(context.Context, uuid.UUID, *auth.Identity, uuid.UUID) (bool, error) {
			return false, errBoom
		}),
	)
	if _, err := errSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docServ,
	}); !errors.Is(err, errBoom) {
		t.Fatalf("checker error propagation: want errBoom, got %v", err)
	}
	if _, err := errSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.servicerA, unverifiedInsp.ID); !errors.Is(err, errBoom) {
		t.Fatalf("MarkEvidenceChecked checker error propagation: want errBoom, got %v", err)
	}
}

func TestEvidenceAtomicFinalizationAuditAndFeed(t *testing.T) {
	t.Parallel()
	f := setupEvidenceFixture(t)

	uploadFresh := func(owner uuid.UUID, tid *uuid.UUID, name string) uuid.UUID {
		t.Helper()
		d, err := f.docSvc.Upload(f.ctx, owner, tid, name, "application/pdf", int64(len("%PDF-1.4 "+name)), "", bytes.NewReader([]byte("%PDF-1.4 "+name)))
		if err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
		return d.ID
	}

	// 1. Unverified submission leaves finalized_at NULL so the owner can soft-delete it,
	//    and writes an activity_feed row without an admin_audit_log entry for a Customer.
	docUnverified := uploadFresh(f.customerA1.IdentityID, nil, "unverified-res.pdf")
	unvEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &docUnverified,
		Issuer:       "Town Clerk",
		Notes:        "Initial bill",
	})
	if err != nil {
		t.Fatalf("customer unverified create: %v", err)
	}
	meta, err := f.docSvc.Meta(f.ctx, docUnverified)
	if err != nil || meta.FinalizedAt != nil {
		t.Fatalf("unverified doc must remain unfinalized: meta=%+v err=%v", meta, err)
	}
	var custAuditCount int
	if err := f.superPool.QueryRow(f.ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id = $1 AND detail->>'evidenceId' = $2`, f.tenantA, unvEv.ID.String()).Scan(&custAuditCount); err != nil {
		t.Fatal(err)
	}
	if custAuditCount != 0 {
		t.Fatalf("customer create must not write admin_audit_log, got %d", custAuditCount)
	}
	var custFeedCount int
	if err := f.superPool.QueryRow(f.ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'evidence.added' AND detail->>'evidenceId' = $2`, f.tenantA, unvEv.ID.String()).Scan(&custFeedCount); err != nil {
		t.Fatal(err)
	}
	if custFeedCount != 1 {
		t.Fatalf("customer create must write 1 evidence.added feed row, got %d", custFeedCount)
	}

	// Soft-deleting the unverified doc succeeds; MarkEvidenceChecked must then refuse with ErrEvidenceSourceUnavailable.
	if err := f.docSvc.Delete(f.ctx, docUnverified, f.customerA1.IdentityID); err != nil {
		t.Fatalf("owner delete unverified doc: %v", err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, unvEv.ID); !errors.Is(err, documents.ErrEvidenceSourceUnavailable) {
		t.Fatalf("MarkEvidenceChecked on soft-deleted doc: want ErrEvidenceSourceUnavailable, got %v", err)
	} else {
		var fe *documents.FieldError
		if !errors.As(err, &fe) || fe.Field != "documentId" {
			t.Fatalf("expected FieldError(documentId), got %v", err)
		}
	}

	// Corrupt/empty storage_key or size_bytes <= 0 is refused on MarkEvidenceChecked.
	docCorrupt := uploadFresh(f.customerA1.IdentityID, nil, "corrupt.pdf")
	corruptEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &docCorrupt,
	})
	if err != nil {
		t.Fatalf("create corruptEv: %v", err)
	}
	if _, err := f.superPool.Exec(f.ctx, `UPDATE documents SET size_bytes = 0 WHERE id = $1`, docCorrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, corruptEv.ID); !errors.Is(err, documents.ErrEvidenceSourceUnavailable) {
		t.Fatalf("MarkEvidenceChecked on zero-byte doc: want ErrEvidenceSourceUnavailable, got %v", err)
	}

	// Soft-deleted insurance policy is refused on MarkEvidenceChecked.
	var tempPol uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number) VALUES ($1, 'Temp', 'Mutual', 'TEMP-1') RETURNING id`, f.customerA1.IdentityID).Scan(&tempPol); err != nil {
		t.Fatal(err)
	}
	polEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindVessel,
		SubjectID:         f.vesselA1,
		InsurancePolicyID: &tempPol,
	})
	if err != nil {
		t.Fatalf("create polEv: %v", err)
	}
	if _, err := f.superPool.Exec(f.ctx, `UPDATE insurance_policies SET removed_at = now() WHERE id = $1`, tempPol); err != nil {
		t.Fatal(err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, polEv.ID); !errors.Is(err, documents.ErrEvidenceSourceUnavailable) {
		t.Fatalf("MarkEvidenceChecked on soft-deleted policy: want ErrEvidenceSourceUnavailable, got %v", err)
	} else {
		var fe *documents.FieldError
		if !errors.As(err, &fe) || fe.Field != "insurancePolicyId" {
			t.Fatalf("expected FieldError(insurancePolicyId), got %v", err)
		}
	}

	// 2. Admin can check an unverified inspection_report uploaded by servicerA (docServ owned by servicerA),
	//    atomically finalizing docServ so servicerA can no longer delete it.
	docServFresh := uploadFresh(f.servicerA.IdentityID, nil, "servicer-unverified.pdf")
	servUnv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.servicerA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &docServFresh,
		Issuer:       "Cape Diver",
		MarkChecked:  false,
	})
	if err != nil {
		t.Fatalf("servicer unverified create: %v", err)
	}
	checkedServ, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, servUnv.ID)
	if err != nil {
		t.Fatalf("admin MarkEvidenceChecked on servicer submission: %v", err)
	}
	if checkedServ.VerificationState != documents.VerificationChecked || checkedServ.CheckedByName == "" || checkedServ.SubmittedByName == "" {
		t.Fatalf("expected checked state + actor names, got %+v", checkedServ)
	}
	if err := f.docSvc.Delete(f.ctx, docServFresh, f.servicerA.IdentityID); !errors.Is(err, documents.ErrFinalized) {
		t.Fatalf("deleting checked servicer doc: want ErrFinalized, got %v", err)
	}

	// 3. CreateEvidence(MarkChecked: true) with policyA1 atomically finalizes policyDoc.
	polChecked, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindVessel,
		SubjectID:         f.vesselA1,
		InsurancePolicyID: &f.policyA1,
		Issuer:            "Harbor Mutual",
		EffectiveOn:       "2026-01-01",
		ExpiresOn:         "2027-01-01",
		Notes:             "Verified COI",
		MarkChecked:       true,
	})
	if err != nil {
		t.Fatalf("admin checked policy evidence: %v", err)
	}
	if polChecked.PolicyDocumentID == nil || *polChecked.PolicyDocumentID != f.policyDoc {
		t.Fatalf("expected PolicyDocumentID=%s, got %+v", f.policyDoc, polChecked.PolicyDocumentID)
	}
	if err := f.docSvc.Delete(f.ctx, f.policyDoc, f.customerA1.IdentityID); !errors.Is(err, documents.ErrFinalized) {
		t.Fatalf("deleting finalized policy certificate: want ErrFinalized, got %v", err)
	}

	// 4. PreserveIssuer and PreserveNotes keep existing values during partial metadata updates.
	partialUpd, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, polChecked.ID, documents.UpdateEvidenceMetadataInput{
		PreserveIssuer: true,
		PreserveNotes:  true,
		ExpiresOn:      "2027-06-01",
	})
	if err != nil {
		t.Fatalf("partial UpdateEvidenceMetadata: %v", err)
	}
	if partialUpd.Issuer != "Harbor Mutual" || partialUpd.Notes != "Verified COI" || partialUpd.ExpiresOn == nil || *partialUpd.ExpiresOn != "2027-06-01" {
		t.Fatalf("partial update did not preserve issuer/notes: %+v", partialUpd)
	}

	// 5. ReplaceEvidence(MarkChecked: true) finalizes replacement doc, and a failed replace
	//    against an already-superseded row rolls back without finalizing the candidate doc.
	docRepl1 := uploadFresh(f.customerA1.IdentityID, nil, "repl-1.pdf")
	repl1, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, polChecked.ID, documents.ReplaceEvidenceInput{
		DocumentID:        &docRepl1,
		InsurancePolicyID: &f.policyA1,
		Issuer:            "Harbor Mutual Renewed",
		MarkChecked:       true,
	})
	if err != nil {
		t.Fatalf("ReplaceEvidence: %v", err)
	}
	if err := f.docSvc.Delete(f.ctx, docRepl1, f.customerA1.IdentityID); !errors.Is(err, documents.ErrFinalized) {
		t.Fatalf("deleting finalized replacement doc: want ErrFinalized, got %v", err)
	}
	docReplRolledBack := uploadFresh(f.customerA1.IdentityID, nil, "repl-rollback.pdf")
	if _, err := f.evSvc.ReplaceEvidence(f.ctx, f.tenantA, f.adminA, polChecked.ID, documents.ReplaceEvidenceInput{
		DocumentID:  &docReplRolledBack,
		MarkChecked: true,
	}); !errors.Is(err, documents.ErrEvidenceSuperseded) {
		t.Fatalf("replace superseded row: want ErrEvidenceSuperseded, got %v", err)
	}
	rbMeta, err := f.docSvc.Meta(f.ctx, docReplRolledBack)
	if err != nil || rbMeta.FinalizedAt != nil {
		t.Fatalf("failed replace must not finalize doc: meta=%+v err=%v", rbMeta, err)
	}

	// 6. Superuser without a users row creates checked evidence, records actor_user_id IS NULL
	//    and actor_identity_id = superIdent in admin_audit_log and activity_feed.
	docSuper := uploadFresh(f.customerA1.IdentityID, nil, "super-checked.pdf")
	superEv, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.superuser, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindRegistration,
		SubjectKind:  documents.SubjectKindVessel,
		SubjectID:    f.vesselA1,
		DocumentID:   &docSuper,
		Issuer:       "USCG",
		MarkChecked:  true,
	})
	if err != nil {
		t.Fatalf("superuser checked create: %v", err)
	}
	if superEv.CheckedByUserID != nil || superEv.CheckedByIdentityID == nil || *superEv.CheckedByIdentityID != f.superuser.IdentityID {
		t.Fatalf("unexpected superuser attribution: %+v", superEv)
	}
	var auditActorUserNull bool
	var auditActorIdent uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `SELECT actor_user_id IS NULL, actor_identity_id FROM admin_audit_log WHERE tenant_id = $1 AND action = 'evidence.create' AND detail->>'evidenceId' = $2`, f.tenantA, superEv.ID.String()).Scan(&auditActorUserNull, &auditActorIdent); err != nil {
		t.Fatalf("query superuser audit row: %v", err)
	}
	if !auditActorUserNull || auditActorIdent != f.superuser.IdentityID {
		t.Fatalf("superuser audit attribution mismatch: userNull=%v ident=%s", auditActorUserNull, auditActorIdent)
	}
	var feedActorUserNull bool
	var feedActorIdent uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `SELECT actor_user_id IS NULL, actor_identity_id FROM activity_feed WHERE tenant_id = $1 AND kind = 'evidence.added' AND detail->>'evidenceId' = $2`, f.tenantA, superEv.ID.String()).Scan(&feedActorUserNull, &feedActorIdent); err != nil {
		t.Fatalf("query superuser feed row: %v", err)
	}
	if !feedActorUserNull || feedActorIdent != f.superuser.IdentityID {
		t.Fatalf("superuser feed attribution mismatch: userNull=%v ident=%s", feedActorUserNull, feedActorIdent)
	}

	// 7. Combined deduplication across ListForAdminVessel, ListForAdminUser, and ListMyEvidence.
	vesselItems, err := f.docSvc.ListForAdminVessel(f.ctx, f.tenantA, f.vesselA1, false)
	if err != nil {
		t.Fatalf("ListForAdminVessel: %v", err)
	}
	foundSuper := false
	foundRepl := false
	for _, it := range vesselItems {
		if it.ID == docSuper {
			foundSuper = true
			if it.VerificationState != documents.VerificationChecked || len(it.Evidence) != 1 || it.Evidence[0].ID != superEv.ID {
				t.Fatalf("docSuper combined item mismatch: %+v", it)
			}
		}
		if it.ID == docRepl1 {
			foundRepl = true
			if it.VerificationState != documents.VerificationChecked || len(it.Evidence) != 1 || it.Evidence[0].ID != repl1.ID {
				t.Fatalf("docRepl1 combined item mismatch: %+v", it)
			}
		}
	}
	if !foundSuper || !foundRepl {
		t.Fatalf("missing expected items in ListForAdminVessel: foundSuper=%v foundRepl=%v items=%+v", foundSuper, foundRepl, vesselItems)
	}

	// 8. FieldError validation checks.
	longIssuer := string(bytes.Repeat([]byte("A"), 201))
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindResidency,
		SubjectKind:  documents.SubjectKindPerson,
		SubjectID:    f.customerA1.MembershipID,
		DocumentID:   &f.docA1,
		Issuer:       longIssuer,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("overlong issuer: got %v", err)
	} else {
		var fe *documents.FieldError
		if !errors.As(err, &fe) || fe.Field != "issuer" {
			t.Fatalf("expected FieldError(issuer), got %v", err)
		}
	}
	longNotes := string(bytes.Repeat([]byte("N"), 2001))
	if _, err := f.evSvc.UpdateEvidenceMetadata(f.ctx, f.tenantA, f.adminA, superEv.ID, documents.UpdateEvidenceMetadataInput{
		PreserveIssuer: true,
		Notes:          longNotes,
	}); !errors.Is(err, documents.ErrInvalidEvidenceInput) {
		t.Fatalf("overlong notes: got %v", err)
	} else {
		var fe *documents.FieldError
		if !errors.As(err, &fe) || fe.Field != "notes" {
			t.Fatalf("expected FieldError(notes), got %v", err)
		}
	}

	// 9. Impersonation ownership alignment (servicer & check) + wrong-owner policy certificate fail-closed.
	impServicer := &auth.Identity{
		IdentityID: f.servicerA.IdentityID,
		TenantID:   f.tenantA,
		Role:       documents.RoleServicer,
		Impersonator: &auth.Impersonator{
			IdentityID: f.superuser.IdentityID,
			Email:      "super@x.test",
		},
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, impServicer, documents.CreateEvidenceInput{
		EvidenceKind: documents.EvidenceKindInspectionReport,
		SubjectKind:  documents.SubjectKindMooring,
		SubjectID:    f.mooringA1,
		DocumentID:   &f.docServ,
		MarkChecked:  true,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("impersonated servicer attaching target servicer private doc: want ErrNotOwner, got %v", err)
	}

	// Policy pointing to a document owned by someone else must fail closed with ErrNotOwner on Create and Check.
	var wrongOwnerDocPol uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number, document_id)
		VALUES ($1, 'Customer A1', 'Bad Cert Ins', 'BAD-1', $2) RETURNING id`, f.customerA1.IdentityID, f.docA2).Scan(&wrongOwnerDocPol); err != nil {
		t.Fatal(err)
	}
	if _, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.adminA, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindVessel,
		SubjectID:         f.vesselA1,
		InsurancePolicyID: &wrongOwnerDocPol,
		MarkChecked:       true,
	}); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("create with wrong-owner policy cert: want ErrNotOwner, got %v", err)
	}

	var swapWrongOwnerPol uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number)
		VALUES ($1, 'Customer A1', 'Swap Bad Ins', 'SB-1') RETURNING id`, f.customerA1.IdentityID).Scan(&swapWrongOwnerPol); err != nil {
		t.Fatal(err)
	}
	evSwapWrong, err := f.evSvc.CreateEvidence(f.ctx, f.tenantA, f.customerA1, documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKindInsurance,
		SubjectKind:       documents.SubjectKindVessel,
		SubjectID:         f.vesselA1,
		InsurancePolicyID: &swapWrongOwnerPol,
	})
	if err != nil {
		t.Fatalf("create unverified swapWrongOwnerPol: %v", err)
	}
	if _, err := f.superPool.Exec(f.ctx, `UPDATE insurance_policies SET document_id = $1 WHERE id = $2`, f.docA2, swapWrongOwnerPol); err != nil {
		t.Fatal(err)
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, f.adminA, evSwapWrong.ID); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("check with wrong-owner policy cert: want ErrNotOwner, got %v", err)
	}

	// Forged row with impersonated admin's target doc cannot be verified via actor.IdentityID match.
	docAdminPrivate := uploadFresh(f.adminA.IdentityID, nil, "admin-private.pdf")
	var forgedImpEvID uuid.UUID
	if err := f.superPool.QueryRow(f.ctx, `
		INSERT INTO evidence_records (tenant_id, evidence_kind, subject_kind, subject_id, document_id, submitted_by_identity_id)
		VALUES ($1, 'residency', 'person', $2, $3, $4) RETURNING id`,
		f.tenantA, f.customerA1.MembershipID, docAdminPrivate, f.superuser.IdentityID).Scan(&forgedImpEvID); err != nil {
		t.Fatal(err)
	}
	impAdmin := &auth.Identity{
		IdentityID:   f.adminA.IdentityID,
		MembershipID: f.adminA.MembershipID,
		TenantID:     f.tenantA,
		Role:         auth.RoleAdmin,
		Impersonator: &auth.Impersonator{
			IdentityID: f.superuser.IdentityID,
			Email:      "super@x.test",
		},
	}
	if _, err := f.evSvc.MarkEvidenceChecked(f.ctx, f.tenantA, impAdmin, forgedImpEvID); !errors.Is(err, documents.ErrNotOwner) {
		t.Fatalf("impersonated admin checking target admin private doc: want ErrNotOwner, got %v", err)
	}
}

