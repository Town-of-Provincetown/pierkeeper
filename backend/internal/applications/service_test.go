package applications_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type capMailer struct {
	mu   sync.Mutex
	last auth.Email
	all  []auth.Email
	n    int
}

func (m *capMailer) Send(_ context.Context, e auth.Email) (string, error) {
	m.mu.Lock()
	m.n++
	m.last = e
	m.all = append(m.all, e)
	id := fmt.Sprintf("pmid-%d", m.n) // a stable synthetic provider MessageID for tracking-record tests
	m.mu.Unlock()
	return id, nil
}

type fixture struct {
	store        *db.Store
	svc          *applications.Service
	mailer       *capMailer
	tenant       uuid.UUID
	mooringID    uuid.UUID // an available mooring
	mooringField uuid.UUID
	adminID      uuid.UUID // a real admin user (event-actor FK)
	superPool    *pgxpool.Pool
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var tid, mid, cb uuid.UUID
	must := func(e error) {
		if e != nil {
			t.Fatal(e)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('app','App') RETURNING id`).Scan(&tid))
	// Mooring applications reference the tenant's built-in Mooring permit type (the migration
	// seeds it for tenants that exist at migrate time; this fixture's tenant is inserted after,
	// so seed it explicitly — mirrors what platform.Create does for new tenants).
	_, e := pool.Exec(ctx, `WITH g AS (
		  INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4000-MOORING')
		  ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		)
		INSERT INTO permit_types (tenant_id, name, slug, description, price_cents, gl_code_id, active, billing_period, spatial_mode)
		SELECT $1, 'Mooring permit', 'mooring-permit', '', 0, g.id, true, 'seasonal', 'mooring' FROM g`, tid)
	must(e)
	must(pool.QueryRow(ctx, fmt.Sprintf(`INSERT INTO harbor_settings (tenant_id) VALUES ('%s') RETURNING tenant_id`, tid)).Scan(new(uuid.UUID)))
	_, e = pool.Exec(ctx, fmt.Sprintf(`INSERT INTO harbors (tenant_id, name, geom) VALUES ('%s', 'Main', ST_Multi(ST_GeomFromText('POLYGON((-70.190 42.040,-70.170 42.040,-70.170 42.060,-70.190 42.060,-70.190 42.040))',4326)))`, tid))
	must(e)
	_, e = pool.Exec(ctx, fmt.Sprintf(`INSERT INTO restricted_areas (tenant_id, geom) VALUES ('%s', ST_GeomFromText('POLYGON((-70.186 42.052,-70.184 42.052,-70.184 42.054,-70.186 42.054,-70.186 42.052))',4326))`, tid))
	must(e)
	must(pool.QueryRow(ctx, fmt.Sprintf(`INSERT INTO moorings (tenant_id, geom, status) VALUES ('%s', ST_GeomFromText('POINT(-70.180 42.050)',4326),'available') RETURNING id`, tid)).Scan(&mid))
	must(pool.QueryRow(ctx, fmt.Sprintf(`INSERT INTO mooring_fields (tenant_id, name, geom) VALUES ('%s','Field', ST_GeomFromText('POLYGON((-70.179 42.044,-70.176 42.044,-70.176 42.047,-70.179 42.047,-70.179 42.044))',4326)) RETURNING id`, tid)).Scan(&cb))
	var adminID uuid.UUID
	must(pool.QueryRow(ctx, fmt.Sprintf(`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'admin@app.test', true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role,status) SELECT '%s', id, 'admin@app.test','admin','active' FROM i RETURNING id`, tid)).Scan(&adminID))

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	must(err)
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)
	mailer := &capMailer{}
	svc := applications.NewService(store, mailer, func(slug string) string { return "http://harbor.app/" + slug }, billing.NewService(store))
	return &fixture{store: store, svc: svc, mailer: mailer, tenant: tid, mooringID: mid, mooringField: cb, adminID: adminID, superPool: pool}
}

func pt(lng, lat float64) string {
	return fmt.Sprintf(`{"type":"Point","coordinates":[%f,%f]}`, lng, lat)
}

// withIntake fills the required applicant/vessel intake fields (Slice 1) with test
// defaults so existing lifecycle tests don't all have to spell them out.
func withIntake(in applications.SubmitInput) applications.SubmitInput {
	if in.ApplicantName == "" {
		in.ApplicantName = "Test Applicant"
	}
	in.Phone = "555-0100"
	in.VesselName = "Sea Breeze"
	in.VesselType = "sailboat"
	loa := 28.0
	in.VesselLoaFt = &loa
	return in
}

func TestSubmitPointSeamless(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.178, 42.046)
	id, created, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "bo@x.test", ApplicantName: "Bo", Base: "http://harbor.app/ptown",
	}))
	if err != nil || id == uuid.Nil {
		t.Fatalf("submit: %v", err)
	}
	if !created {
		t.Fatal("expected a new unclaimed account")
	}
	// applicant confirmation + admin notification(s) are sent on submit.
	if f.mailer.n < 1 {
		t.Fatalf("expected at least the applicant confirmation email, got %d", f.mailer.n)
	}
}

func TestSubmitPointInvalidPlacement(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p := pt(-70.185, 42.053) // inside the restricted area
	_, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &p, ApplicantEmail: "a@x.test"}))
	var inv applications.ErrInvalidPlacement
	if !errors.As(err, &inv) || len(inv.Reasons) == 0 {
		t.Fatalf("expected ErrInvalidPlacement, got %v", err)
	}
}

func TestSubmitClaimExistingThenDoubleClaim(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	mid := f.mooringID
	_, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindClaimExisting, MooringID: &mid, ApplicantEmail: "a@x.test"}))
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	// mooring should now be applied_for
	var status string
	_ = f.superPool.QueryRow(ctx, `SELECT status FROM moorings WHERE id=$1`, mid).Scan(&status)
	if status != "applied_for" {
		t.Fatalf("expected applied_for, got %s", status)
	}
	// a second claim is rejected
	_, _, err = f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindClaimExisting, MooringID: &mid, ApplicantEmail: "b@x.test"}))
	if !errors.Is(err, applications.ErrMooringUnavailable) {
		t.Fatalf("expected ErrMooringUnavailable, got %v", err)
	}
}

// A point inside a mooring field is just a valid 'point' submission now (the dedicated
// in-zone apply kind was collapsed into 'point' in migration 0030; field-based placement is A2).
func TestSubmitPointInField(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	inField := pt(-70.1775, 42.0455) // inside the (old box) field + harbor boundary
	if _, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &inField, ApplicantEmail: "a@x.test"})); err != nil {
		t.Fatalf("point in field: %v", err)
	}
	outside := pt(-70.200, 42.030) // outside the harbor boundary
	_, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{Kind: applications.KindPoint, Point: &outside, ApplicantEmail: "b@x.test"}))
	if err == nil {
		t.Fatal("expected rejection for point outside the harbor boundary")
	}
}

func TestSubmitSavedVesselExcessiveLoaReturnsVesselIdField(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var idID, vtID, vID uuid.UUID
	if err := f.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'big@x.test', true FROM i) SELECT id FROM i`).Scan(&idID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Ship', 'ship') RETURNING id`, f.tenant).Scan(&vtID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, name, length_ft) VALUES ($1, $2, $3, 'Too Big', 1200) RETURNING id`, idID, f.tenant, vtID).Scan(&vID); err != nil {
		t.Fatal(err)
	}
	p := pt(-70.1775, 42.0455)
	_, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &p,
		ApplicantEmail:   "big@x.test",
		ApplicantName:    "Big Owner",
		Phone:            "555-0100",
		AuthedIdentityID: &idID,
		VesselID:         &vID,
	})
	var verr *applications.ValidationError
	if !errors.As(err, &verr) || verr.Field != "vesselId" {
		t.Fatalf("expected ValidationError{Field: vesselId}, got (%T, %v)", err, err)
	}
}
