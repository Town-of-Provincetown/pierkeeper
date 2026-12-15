package vessels_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// setup migrates a fresh DB, seeds one tenant + two global identities (each with a membership),
// seeds the default vessel types, and returns the app-pool store + the ids. Vessels/insurance are
// global (identity-owned), so the acting key the service takes is the IDENTITY id.
func setup(t *testing.T) (context.Context, *db.Store, *pgxpool.Pool, uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	t.Cleanup(superPool.Close)

	var tid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('vessels-svc','Vessels Svc') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	identityA := seedIdentityMember(ctx, t, superPool, tid, "a@svc.test")
	identityB := seedIdentityMember(ctx, t, superPool, tid, "b@svc.test")

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	svc := vessels.NewService(store)
	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	return ctx, store, superPool, tid, identityA, identityB
}

// seedIdentityMember inserts a global identity + a membership at tid, returning the identity id.
func seedIdentityMember(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID, email string) uuid.UUID {
	t.Helper()
	var identityID uuid.UUID
	if err := pool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,$1,true FROM i) SELECT id FROM i`, email).Scan(&identityID); err != nil {
		t.Fatalf("seed identity %s: %v", email, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,$3,'user')`, tid, identityID, email); err != nil {
		t.Fatalf("seed membership %s: %v", email, err)
	}
	return identityID
}

// typeIDBySlug resolves a seeded vessel type's id by slug (RLS-scoped).
func typeIDBySlug(ctx context.Context, t *testing.T, store *db.Store, tid uuid.UUID, slug string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	found := false
	if err := store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListVesselTypes(ctx)
		if e != nil {
			return e
		}
		for _, r := range rows {
			if r.Slug == slug {
				id, found = r.ID, true
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("resolve type %q: %v", slug, err)
	}
	if !found {
		t.Fatalf("no vessel type with slug %q", slug)
	}
	return id
}

func TestService_VesselCRUDAndInsurance(t *testing.T) {
	ctx, store, _, tid, identityA, identityB := setup(t)
	svc := vessels.NewService(store)

	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	powerboat := typeIDBySlug(ctx, t, store, tid, "powerboat")

	// A valid kayak (length 12) for identity A succeeds (origin tenant = tid).
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: kayak, Name: "Yellow Yak", LengthFt: 12,
	}); err != nil {
		t.Fatalf("create kayak: %v", err)
	}

	// Length 0 → ErrBadRequest.
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: kayak, LengthFt: 0,
	}); !errors.Is(err, vessels.ErrBadRequest) {
		t.Fatalf("length 0: want ErrBadRequest, got %v", err)
	}

	// A commercial powerboat with no insurance → ErrInsuranceRequired.
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: powerboat, LengthFt: 30, Commercial: true,
		FieldValues: map[string]any{"registration_number": "MA1234", "commercial_use": "charter"},
	}); !errors.Is(err, vessels.ErrInsuranceRequired) {
		t.Fatalf("commercial powerboat no insurance: want ErrInsuranceRequired, got %v", err)
	}

	// Create an insurance policy for A, then link it → succeeds.
	polA, err := svc.CreatePolicy(ctx, identityA, vessels.Policy{InsuredName: "Captain A"})
	if err != nil {
		t.Fatalf("create policy A: %v", err)
	}
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: powerboat, LengthFt: 30, Commercial: true, InsurancePolicyID: &polA,
		FieldValues: map[string]any{"registration_number": "MA1234", "commercial_use": "charter"},
	}); err != nil {
		t.Fatalf("commercial powerboat with insurance: %v", err)
	}

	// Identity B linking A's policy → ErrInvalidInsurance (policies are identity-owned).
	if _, err := svc.Create(ctx, identityB, tid, vessels.VesselWrite{
		VesselTypeID: powerboat, LengthFt: 25, Commercial: true, InsurancePolicyID: &polA,
		FieldValues: map[string]any{"registration_number": "MA9999", "commercial_use": "fishing"},
	}); !errors.Is(err, vessels.ErrInvalidInsurance) {
		t.Fatalf("B links A's policy: want ErrInvalidInsurance, got %v", err)
	}

	// ListMine: A has 2 vessels, B has 0 (holder scope by identity, global — no tenant arg).
	aVessels, err := svc.ListMine(ctx, identityA)
	if err != nil {
		t.Fatalf("list A: %v", err)
	}
	if len(aVessels) != 2 {
		t.Fatalf("identity A vessels: want 2, got %d", len(aVessels))
	}
	bVessels, err := svc.ListMine(ctx, identityB)
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	if len(bVessels) != 0 {
		t.Fatalf("identity B vessels: want 0, got %d", len(bVessels))
	}

	// An unknown vessel type → ErrVesselTypeUnknown.
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: uuid.New(), LengthFt: 10,
	}); !errors.Is(err, vessels.ErrVesselTypeUnknown) {
		t.Fatalf("unknown type: want ErrVesselTypeUnknown, got %v", err)
	}

	// Get enforces ownership: identity B fetching A's vessel → ErrNotOwner.
	if _, err := svc.Get(ctx, identityB, aVessels[0].ID); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatalf("B gets A's vessel: want ErrNotOwner, got %v", err)
	}
}

func TestService_InsuranceSoftDeleteAndRestore(t *testing.T) {
	ctx, store, superPool, tid, identityA, identityB := setup(t)
	svc := vessels.NewService(store)

	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	powerboat := typeIDBySlug(ctx, t, store, tid, "powerboat")

	polA, err := svc.CreatePolicy(ctx, identityA, vessels.Policy{InsuredName: "Captain A", Provider: "Harbor Mutual"})
	if err != nil {
		t.Fatalf("create policy A: %v", err)
	}
	vesselA, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: kayak, Name: "Linked Yak", LengthFt: 12, InsurancePolicyID: &polA,
	})
	if err != nil {
		t.Fatalf("create linked vessel: %v", err)
	}

	// Soft-delete polA: row stays in DB with removed_at set.
	if err := svc.DeletePolicy(ctx, identityA, polA); err != nil {
		t.Fatalf("DeletePolicy: %v", err)
	}
	var removedAtSet bool
	if err := superPool.QueryRow(ctx, `SELECT removed_at IS NOT NULL FROM insurance_policies WHERE id = $1`, polA).Scan(&removedAtSet); err != nil || !removedAtSet {
		t.Fatalf("insurance_policies.removed_at must be set: %v %v", removedAtSet, err)
	}

	// Active list hides polA; archived list surfaces it only for identityA.
	activeA, err := svc.ListPolicies(ctx, identityA)
	if err != nil || len(activeA) != 0 {
		t.Fatalf("ListPolicies(A) after delete: want 0, got %d (%v)", len(activeA), err)
	}
	archA, err := svc.ListArchivedPolicies(ctx, identityA)
	if err != nil || len(archA) != 1 || archA[0].ID != polA || archA[0].RemovedAt == nil {
		t.Fatalf("ListArchivedPolicies(A): got %+v (%v)", archA, err)
	}
	archB, err := svc.ListArchivedPolicies(ctx, identityB)
	if err != nil || len(archB) != 0 {
		t.Fatalf("ListArchivedPolicies(B): want 0, got %d (%v)", len(archB), err)
	}

	// Cross-user update, delete, restore return ErrNotOwner.
	if err := svc.UpdatePolicy(ctx, identityB, polA, vessels.Policy{InsuredName: "Hijack"}); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatalf("B UpdatePolicy: want ErrNotOwner, got %v", err)
	}
	if err := svc.DeletePolicy(ctx, identityB, polA); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatalf("B DeletePolicy: want ErrNotOwner, got %v", err)
	}
	if _, err := svc.RestorePolicy(ctx, identityB, polA); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatalf("B RestorePolicy: want ErrNotOwner, got %v", err)
	}

	// Owner cannot update or re-delete an archived policy.
	if err := svc.UpdatePolicy(ctx, identityA, polA, vessels.Policy{InsuredName: "Updated"}); !errors.Is(err, vessels.ErrPolicyNotFound) {
		t.Fatalf("UpdatePolicy on archived: want ErrPolicyNotFound, got %v", err)
	}
	if err := svc.DeletePolicy(ctx, identityA, polA); !errors.Is(err, vessels.ErrPolicyNotFound) {
		t.Fatalf("DeletePolicy twice: want ErrPolicyNotFound, got %v", err)
	}

	// Owner cannot link an archived policy when creating or updating a vessel.
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: powerboat, Name: "New Boat", LengthFt: 24, Commercial: true, InsurancePolicyID: &polA,
		FieldValues: map[string]any{"registration_number": "MA1111", "commercial_use": "charter"},
	}); !errors.Is(err, vessels.ErrInvalidInsurance) {
		t.Fatalf("Create vessel with archived policy: want ErrInvalidInsurance, got %v", err)
	}
	if err := svc.Update(ctx, identityA, vesselA, vessels.VesselWrite{
		VesselTypeID: kayak, Name: "Linked Yak", LengthFt: 12, InsurancePolicyID: &polA,
	}); !errors.Is(err, vessels.ErrInvalidInsurance) {
		t.Fatalf("Update vessel with archived policy: want ErrInvalidInsurance, got %v", err)
	}

	// Historical read via PolicyByID still returns the linked policy.
	polRead, err := svc.PolicyByID(ctx, polA)
	if err != nil || polRead == nil || polRead.ID != polA || polRead.RemovedAt == nil {
		t.Fatalf("PolicyByID historical read: got %+v (%v)", polRead, err)
	}

	// Restore returns the policy to active and allows linking again.
	restored, err := svc.RestorePolicy(ctx, identityA, polA)
	if err != nil || restored.ID != polA || restored.RemovedAt != nil {
		t.Fatalf("RestorePolicy(A): got %+v (%v)", restored, err)
	}
	if _, err := svc.RestorePolicy(ctx, identityA, polA); !errors.Is(err, vessels.ErrPolicyNotFound) {
		t.Fatalf("RestorePolicy on active policy: want ErrPolicyNotFound, got %v", err)
	}
	activeA, err = svc.ListPolicies(ctx, identityA)
	if err != nil || len(activeA) != 1 || activeA[0].ID != polA {
		t.Fatalf("ListPolicies(A) after restore: got %+v (%v)", activeA, err)
	}
	archA, err = svc.ListArchivedPolicies(ctx, identityA)
	if err != nil || len(archA) != 0 {
		t.Fatalf("ListArchivedPolicies(A) after restore: want 0, got %d (%v)", len(archA), err)
	}
	if err := svc.Update(ctx, identityA, vesselA, vessels.VesselWrite{
		VesselTypeID: kayak, Name: "Linked Yak", LengthFt: 12, InsurancePolicyID: &polA,
	}); err != nil {
		t.Fatalf("Update vessel after policy restore: %v", err)
	}
}

// TestService_GlobalNotVisibleWithoutUsage proves the usage-root invariant at the service layer:
// a global vessel is the OWNER's everywhere (ListMine works with no tenant context), but it is
// INVISIBLE to an HM until it is referenced by an application/permit at that tenant — ListForTenant
// / ListForUser return nothing for vessels with no usage link. (The positive usage-link visibility
// + cross-tenant gate is exercised end-to-end in internal/api/admin_vessels_e2e_test.go.)
func TestService_GlobalNotVisibleWithoutUsage(t *testing.T) {
	ctx, store, _, tid, identityA, identityB := setup(t)
	svc := vessels.NewService(store)

	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	if _, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "A's Yak", LengthFt: 12}); err != nil {
		t.Fatalf("create A's vessel: %v", err)
	}
	if _, err := svc.Create(ctx, identityB, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "B's Yak", LengthFt: 13}); err != nil {
		t.Fatalf("create B's vessel: %v", err)
	}

	// Owners see their own vessels globally.
	if vs, err := svc.ListMine(ctx, identityA); err != nil || len(vs) != 1 {
		t.Fatalf("ListMine(A): want 1 vessel, got %d (err %v)", len(vs), err)
	}

	// The HM sees NONE — no application/permit references them at this tenant (the usage root).
	all, err := svc.ListForTenant(ctx, tid)
	if err != nil {
		t.Fatalf("ListForTenant: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("ListForTenant: a vessel with no usage link must be invisible to the HM, got %d", len(all))
	}
	forA, err := svc.ListForUser(ctx, tid, identityA)
	if err != nil {
		t.Fatalf("ListForUser(A): %v", err)
	}
	if len(forA) != 0 {
		t.Fatalf("ListForUser(A): no usage link → invisible, got %d", len(forA))
	}
}

func TestService_ListPhotosPagination(t *testing.T) {
	ctx, store, pool, tid, owner, _ := setup(t)
	svc := vessels.NewService(store)
	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	vid, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Paged Boat", LengthFt: 16})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, owner, vid, 99)

	// Seed 55 owner photos and 5 tenant harbormaster photos (3 shared, 2 private).
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos(id,vessel_id,source,storage_key,thumb_storage_key,content_type,size_bytes,width,height,shared_with_owner,created_at)
		SELECT gen_random_uuid(),$1,'owner','o-'||g,'o-'||g||'.t','image/jpeg',1,1,1,true, now() - (g || ' minutes')::interval FROM generate_series(1,55) g`, vid); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos(id,vessel_id,source,tenant_id,storage_key,thumb_storage_key,content_type,size_bytes,width,height,shared_with_owner,created_at)
		SELECT gen_random_uuid(),$1,'harbormaster',$2,'h-'||g,'h-'||g||'.t','image/jpeg',1,1,1,g <= 3, now() + (g || ' minutes')::interval FROM generate_series(1,5) g`, vid, tid); err != nil {
		t.Fatal(err)
	}
	// Another tenant's shared photo must never leak into tid's admin page.
	var tid2 uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants(slug,name) VALUES('page-other','Page Other') RETURNING id`).Scan(&tid2); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vessel_photos(id,vessel_id,source,tenant_id,storage_key,thumb_storage_key,content_type,size_bytes,width,height,shared_with_owner)
		VALUES(gen_random_uuid(),$1,'harbormaster',$2,'other-1','other-1.t','image/jpeg',1,1,1,true)`, vid, tid2); err != nil {
		t.Fatal(err)
	}

	// Unpaged owner call returns all 59 visible (55 owner + 3 shared tid + 1 shared tid2).
	allOwner, err := svc.ListPhotos(ctx, owner, vid)
	if err != nil || len(allOwner) != 59 {
		t.Fatalf("unpaged owner len=%d err=%v", len(allOwner), err)
	}

	// Paged owner call (limit=50, offset=0 -> 50, total=59, hasMore=true).
	lim50, off0, off50 := 50, 0, 50
	p1, err := svc.ListPhotosPage(ctx, owner, vid, vessels.PhotoPageQuery{Limit: &lim50, Offset: &off0})
	if err != nil || len(p1.Photos) != 50 || p1.Total != 59 || !p1.HasMore {
		t.Fatalf("owner p1: len=%d total=%d more=%v err=%v", len(p1.Photos), p1.Total, p1.HasMore, err)
	}
	p2, err := svc.ListPhotosPage(ctx, owner, vid, vessels.PhotoPageQuery{Limit: &lim50, Offset: &off50})
	if err != nil || len(p2.Photos) != 9 || p2.Total != 59 || p2.HasMore {
		t.Fatalf("owner p2: len=%d total=%d more=%v err=%v", len(p2.Photos), p2.Total, p2.HasMore, err)
	}

	// Paged tenant call (55 owner + 5 tid = 60, excludes tid2).
	lim40, off40 := 40, 40
	tp1, err := svc.ListPhotosPageForTenant(ctx, tid, vid, vessels.PhotoPageQuery{Limit: &lim40, Offset: &off0})
	if err != nil || len(tp1.Photos) != 40 || tp1.Total != 60 || !tp1.HasMore {
		t.Fatalf("tenant p1: len=%d total=%d more=%v err=%v", len(tp1.Photos), tp1.Total, tp1.HasMore, err)
	}
	tp2, err := svc.ListPhotosPageForTenant(ctx, tid, vid, vessels.PhotoPageQuery{Limit: &lim40, Offset: &off40})
	if err != nil || len(tp2.Photos) != 20 || tp2.Total != 60 || tp2.HasMore {
		t.Fatalf("tenant p2: len=%d total=%d more=%v err=%v", len(tp2.Photos), tp2.Total, tp2.HasMore, err)
	}

	// Invalid limit/offset returns *PhotoPageError.
	bad := 0
	if _, err := svc.ListPhotosPage(ctx, owner, vid, vessels.PhotoPageQuery{Limit: &bad}); err == nil {
		t.Fatal("expected limit=0 error")
	}
	neg := -1
	if _, err := svc.ListPhotosPageForTenant(ctx, tid, vid, vessels.PhotoPageQuery{Offset: &neg}); err == nil {
		t.Fatal("expected offset=-1 error")
	}
}
