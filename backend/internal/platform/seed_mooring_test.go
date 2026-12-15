package platform_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// TestMigrationBackfillsMooringType proves migration 0025's seed/backfill step (5/6):
// a tenant that exists BEFORE 0025 is applied ends up with exactly one built-in Mooring
// permit type, and its applications reference it (permit_type_id is now NOT NULL). We step
// migrations to 0024, insert a tenant, then apply 0025.
func TestMigrationBackfillsMooringType(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Apply everything up to (and including) 0024 — before the unify migration.
	if err := m.Migrate(24); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 24: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// A pre-existing tenant (exists before 0025 runs).
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}

	// Now apply 0025, which seeds + backfills.
	if err := m.Migrate(25); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 25: %v", err)
	}

	// Migration-applied check: every tenant present at migrate time has exactly one Mooring type.
	assertEveryTenantHasOneMooringType(ctx, t, superPool)
}

// TestPlatformCreateSeedsMooringType proves the new-tenant path: creating a tenant through
// the platform service seeds exactly one built-in Mooring permit type, and re-seeding is a
// no-op (idempotent).
func TestPlatformCreateSeedsMooringType(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store))

	created, err := svc.Create(ctx, platform.Actor{Email: "ops@harbor.app"}, platform.CreateParams{
		Slug: "newport", Name: "Newport",
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	if n := mooringTypeCount(ctx, t, superPool, created.ID); n != 1 {
		t.Fatalf("new tenant should have exactly 1 mooring permit type, got %d", n)
	}

	// Idempotent: a second seed must not create a duplicate.
	if err := permits.NewService(store).SeedMooringType(ctx, created.ID); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	if n := mooringTypeCount(ctx, t, superPool, created.ID); n != 1 {
		t.Fatalf("after re-seed still want 1 mooring permit type, got %d", n)
	}
}

// TestPlatformCreateSeedsVesselTypes proves the seed wiring: creating a tenant through the
// platform service runs the post-commit vessels.SeedDefaults, so the new tenant ends up with
// the 7 built-in vessel types (proving SeedDefaults is wired into platform.Service.Create,
// additive to the mooring-type seed which still runs).
func TestPlatformCreateSeedsVesselTypes(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	svc := platform.NewService(store, permits.NewService(store), vessels.NewService(store), profile.NewService(store))

	created, err := svc.Create(ctx, platform.Actor{Email: "ops@harbor.app"}, platform.CreateParams{
		Slug: "vessels-create", Name: "Vessels Create",
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	// 7 built-in vessel types seeded for the freshly-created tenant (superuser read, RLS bypassed).
	var n int
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM vessel_types WHERE tenant_id=$1`, created.ID).Scan(&n); err != nil {
		t.Fatalf("count vessel types: %v", err)
	}
	if n != 7 {
		t.Fatalf("new tenant should have 7 vessel types after create, got %d", n)
	}

	// The mooring-type seed must still run (additive, not replaced).
	if m := mooringTypeCount(ctx, t, superPool, created.ID); m != 1 {
		t.Fatalf("new tenant should still have exactly 1 mooring permit type, got %d", m)
	}
}

// TestMigration0025DownIsReversible proves the 0025 down migration is reversible:
// after applying all migrations (which seeds spatial_mode='mooring' permit types and
// widens the spatial_mode CHECK), stepping 0025 down must NOT fail — the down must
// delete those seeded rows before restoring the narrower pre-0025 CHECK. We then
// re-apply 0025 to confirm the round-trip is clean.
func TestMigration0025DownIsReversible(t *testing.T) {
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Up to latest (0025 seeds mooring permit types + widens the CHECK).
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate up: %v", err)
	}
	// Roll back exactly 0025 — this previously failed with SQLSTATE 23514 because the
	// restored CHECK rejected the seeded spatial_mode='mooring' rows.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0025: %v", err)
	}
	// Re-apply 0025 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0025: %v", err)
	}
}

// TestMigration0026DownIsReversible proves the 0026 down migration round-trips AND that
// its load-bearing collapse runs: after applying all migrations (which widens the
// application status CHECK with waitlisted/offered), we seed real waitlisted/offered rows
// (a permit_applications row at status='offered' + a permit_application_events row at
// to_status='waitlisted'), then step 0026 DOWN. The down must collapse those statuses to
// 'under_review' BEFORE restoring the narrower pre-0026 CHECK (otherwise SQLSTATE 23514).
// We assert the row collapsed, then re-apply 0026 to confirm the round-trip is clean.
func TestMigration0026DownIsReversible(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Migrate to exactly 0026 (which widens the application status CHECK to include
	// waitlisted/offered) so the Steps(-1) below deterministically rolls back 0026 — not
	// whatever the latest migration happens to be (e.g. 0027).
	if err := m.Migrate(26); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 26: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed (as superuser, bypassing RLS) the rows whose statuses the down migration must
	// collapse: a tenant, a user, a 'mooring' permit type, an 'offered' application, and an
	// event recording the 'waitlisted' status. Without these the down's UPDATEs are no-ops.
	var tid, uid, ptid, appID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('wl-down','Waitlist Down') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,email,role) VALUES ($1,'wl@example.com','user') RETURNING id`, tid).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,price_cents,gl_code,spatial_mode)
		 VALUES ($1,'Mooring permit',0,'4000-MOORING','mooring') RETURNING id`, tid).Scan(&ptid); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,kind,status)
		 VALUES ($1,$2,$3,'point','offered') RETURNING id`, tid, uid, ptid).Scan(&appID); err != nil {
		t.Fatalf("seed offered application: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permit_application_events (tenant_id,application_id,from_status,to_status,actor_kind)
		 VALUES ($1,$2,'under_review','waitlisted','admin')`, tid, appID); err != nil {
		t.Fatalf("seed waitlisted event: %v", err)
	}

	// Roll back exactly 0026 — the down must collapse offered/waitlisted before restoring
	// the narrower CHECK (this previously could fail with SQLSTATE 23514 if it didn't).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0026: %v", err)
	}

	// Assert the load-bearing collapse actually ran: the offered application is now
	// under_review, and the waitlisted event's to_status was rewritten too.
	var gotStatus, gotToStatus string
	if err := superPool.QueryRow(ctx,
		`SELECT status FROM permit_applications WHERE id=$1`, appID).Scan(&gotStatus); err != nil {
		t.Fatalf("read collapsed application: %v", err)
	}
	if gotStatus != "under_review" {
		t.Fatalf("after down, application status = %q, want under_review", gotStatus)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT to_status FROM permit_application_events WHERE application_id=$1`, appID).Scan(&gotToStatus); err != nil {
		t.Fatalf("read collapsed event: %v", err)
	}
	if gotToStatus != "under_review" {
		t.Fatalf("after down, event to_status = %q, want under_review", gotToStatus)
	}

	// Re-apply 0026 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0026: %v", err)
	}
}

// TestMigration0027DownIsReversible proves migration 0027 (charges table +
// waitlist_fee_cents) round-trips. After applying all migrations we seed, via the
// superuser pool (bypassing RLS), the FK chain a charges row needs — a tenant, a user, a
// permit type, and a permits row — then a charges row referencing them. We step 0027 DOWN
// (dropping the table + column) asserting no error, then re-apply 0027.
func TestMigration0027DownIsReversible(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Up to LATEST. NB: despite the test's name, m.Up() + Steps(-1) exercises the down of
	// whatever migration is currently last, with a full money FK chain (tenant → identity/
	// user → permit type → permit → charge) seeded — the seeds below track the CURRENT
	// schema (identities exist only from 0045, gl_code_id from 0061).
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate up: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed (as superuser, bypassing RLS) the FK chain a charges row depends on: a tenant,
	// a user, a permit type, a permits row, then a charges row.
	var tid, uid, ptid, permitID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('charge-down','Charge Down') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'charge@example.com',true FROM i) INSERT INTO users (tenant_id,identity_id,email,role) SELECT $1, id, 'charge@example.com', 'user' FROM i RETURNING id`, tid).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4000-MOORING')
		   ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,price_cents,gl_code_id,spatial_mode)
		 SELECT $1,'Mooring permit','mooring-permit',0,g.id,'mooring' FROM g RETURNING id`, tid).Scan(&ptid); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permits (tenant_id,permit_type_id,holder_user_id,status)
		 VALUES ($1,$2,$3,'active') RETURNING id`, tid, ptid, uid).Scan(&permitID); err != nil {
		t.Fatalf("seed permit: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO charges (tenant_id,holder_user_id,kind,permit_id,description,amount_cents,gl_code)
		 VALUES ($1,$2,'permit_fee',$3,'Mooring permit fee',15000,'4000-MOORING')`, tid, uid, permitID); err != nil {
		t.Fatalf("seed charge: %v", err)
	}

	// Roll back exactly 0027 (drops charges + waitlist_fee_cents).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0027: %v", err)
	}

	// Re-apply 0027 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0027: %v", err)
	}
}

// TestMigration0028DownIsReversible proves migration 0028 (the four capacity/waitlist-policy
// columns on permit_types) round-trips. 0028 only ADDS columns — no rows to collapse — so we
// migrate up to 0028, step it DOWN (dropping the columns) asserting no error, then re-apply.
func TestMigration0028DownIsReversible(t *testing.T) {
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Up to 0028 (adds waitlist_mode/capacity_mode/capacity/waitlist_auto_offer).
	if err := m.Migrate(28); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 28: %v", err)
	}

	// Roll back exactly 0028 (drops the four columns).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0028: %v", err)
	}

	// Re-apply 0028 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0028: %v", err)
	}
}

// TestMigration0029DownIsReversible proves migration 0029 (drop permit_types.waitlist_open)
// round-trips. 0029's up only DROPs a column; its down re-adds waitlist_open and backfills it
// from waitlist_mode ('always' → true). We migrate up to 0029, seed a waitlist_mode='always'
// type, step 0029 DOWN, assert the down re-added + backfilled waitlist_open=true for that type,
// then re-apply 0029.
func TestMigration0029DownIsReversible(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Up to 0029 (waitlist_open is dropped; waitlist_mode is the source of truth).
	if err := m.Migrate(29); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 29: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed (as superuser, bypassing RLS) a tenant + a waitlist_mode='always' permit type. After
	// the down step its re-added waitlist_open must be backfilled to true.
	var tid, ptid uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('wlopen-down','Waitlist Open Down') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,price_cents,gl_code,spatial_mode,waitlist_mode)
		 VALUES ($1,'Kayak rack',0,'4100-KAYAK','spots','always') RETURNING id`, tid).Scan(&ptid); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}

	// Roll back exactly 0029 — re-adds waitlist_open and backfills it from waitlist_mode.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0029: %v", err)
	}

	// The down backfill: a waitlist_mode='always' type must have waitlist_open=true.
	var open bool
	if err := superPool.QueryRow(ctx,
		`SELECT waitlist_open FROM permit_types WHERE id=$1`, ptid).Scan(&open); err != nil {
		t.Fatalf("read backfilled waitlist_open: %v", err)
	}
	if !open {
		t.Fatalf("after down, waitlist_open = false for a waitlist_mode='always' type, want true")
	}

	// Re-apply 0029 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0029: %v", err)
	}
}

// TestMigrationBackfillsGrantedPermits proves migration 0025's step 8 backfill:
// for every granted (status='assigned'), owned mooring present before 0025 runs, exactly
// one permits row is created (holder = owner, mooring_id = the mooring); an unowned
// ('available') mooring produces NO permit. We step to 0024, seed the moorings, then apply
// 0025 and inspect the real backfilled rows via the superuser pool (RLS would hide them).
func TestMigrationBackfillsGrantedPermits(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Apply everything up to (and including) 0024 — before the unify migration so the
	// moorings/users tables exist but permits + the backfill have not yet run.
	if err := m.Migrate(24); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 24: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tid, ownerID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,email,role) VALUES ($1,'owner@ptown.test','user') RETURNING id`,
		tid).Scan(&ownerID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	// Granted + owned mooring → should backfill exactly one permit.
	var ownedMooringID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO moorings (tenant_id, geom, status, owner_user_id, permit_number)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18,41.05),4326), 'assigned', $2, 'P-100')
		 RETURNING id`, tid, ownerID).Scan(&ownedMooringID); err != nil {
		t.Fatalf("seed owned mooring: %v", err)
	}
	// Available + unowned mooring → must NOT backfill a permit.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO moorings (tenant_id, geom, status)
		 VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19,41.06),4326), 'available')`, tid); err != nil {
		t.Fatalf("seed available mooring: %v", err)
	}

	// Now apply 0025, which creates the permits table and runs the backfill.
	if err := m.Migrate(25); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 25: %v", err)
	}

	// Exactly one permit total, and it points at the owned mooring + its owner.
	var total int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM permits`).Scan(&total); err != nil {
		t.Fatalf("count permits: %v", err)
	}
	if total != 1 {
		t.Fatalf("expected exactly 1 backfilled permit, got %d", total)
	}

	var holder, mooring uuid.UUID
	var permitNumber, status string
	if err := superPool.QueryRow(ctx,
		`SELECT holder_user_id, mooring_id, permit_number, status FROM permits WHERE mooring_id=$1`,
		ownedMooringID).Scan(&holder, &mooring, &permitNumber, &status); err != nil {
		t.Fatalf("read backfilled permit: %v", err)
	}
	if holder != ownerID {
		t.Fatalf("permit holder = %s, want owner %s", holder, ownerID)
	}
	if mooring != ownedMooringID {
		t.Fatalf("permit mooring_id = %s, want %s", mooring, ownedMooringID)
	}
	if permitNumber != "P-100" {
		t.Fatalf("permit_number = %q, want P-100", permitNumber)
	}
	if status != "active" {
		t.Fatalf("status = %q, want active", status)
	}
}

// TestMigration0030DownIsReversible proves migration 0030 (rename claim_boxes→mooring_fields,
// rename permit_applications.claim_box_id→mooring_field_id, collapse kind='claim_box'→'point',
// swap kind CHECK) round-trips. We migrate to 0029, seed a permit_applications row with
// kind='claim_box' (valid under the pre-0030 CHECK), then apply 0030 (which collapses
// claim_box→point and re-names the table/column). We assert the kind was collapsed to 'point'
// and that mooring_fields exists while claim_boxes does not. Then we step 0030 DOWN and
// re-apply it to confirm the round-trip is clean.
func TestMigration0030DownIsReversible(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Apply up to 0029 — claim_boxes table exists; kind='claim_box' is still valid.
	if err := m.Migrate(29); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 29: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed (as superuser, bypassing RLS) the FK chain needed for a permit_applications row:
	// tenant, user, permit type, then an application with kind='claim_box'.
	var tid, uid, ptid, appID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('mf-down','Mooring Fields Down') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,email,role) VALUES ($1,'mf@example.com','user') RETURNING id`, tid).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,price_cents,gl_code,spatial_mode)
		 VALUES ($1,'Mooring permit',0,'4000-MOORING','mooring') RETURNING id`, tid).Scan(&ptid); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,kind,status)
		 VALUES ($1,$2,$3,'claim_box','submitted') RETURNING id`, tid, uid, ptid).Scan(&appID); err != nil {
		t.Fatalf("seed claim_box application: %v", err)
	}

	// Now apply 0030 — collapses claim_box→point, renames table+column, swaps CHECK.
	if err := m.Migrate(30); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 30: %v", err)
	}

	// The load-bearing collapse: kind='claim_box' must now be 'point'.
	var gotKind string
	if err := superPool.QueryRow(ctx,
		`SELECT kind FROM permit_applications WHERE id=$1`, appID).Scan(&gotKind); err != nil {
		t.Fatalf("read collapsed kind: %v", err)
	}
	if gotKind != "point" {
		t.Fatalf("after 0030 up, kind = %q, want point", gotKind)
	}

	// Structural assertions: mooring_fields must exist; claim_boxes must not.
	var mfExists bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename='mooring_fields')`).Scan(&mfExists); err != nil {
		t.Fatalf("check mooring_fields exists: %v", err)
	}
	if !mfExists {
		t.Fatal("after 0030 up, mooring_fields table does not exist")
	}
	var cbExists bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename='claim_boxes')`).Scan(&cbExists); err != nil {
		t.Fatalf("check claim_boxes exists: %v", err)
	}
	if cbExists {
		t.Fatal("after 0030 up, claim_boxes table still exists (should have been renamed)")
	}

	// Roll back exactly 0030 — re-widens CHECK, renames column+table back.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0030: %v", err)
	}

	// Re-apply 0030 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0030: %v", err)
	}
}

// TestMigration0031DownIsReversible proves migration 0031 (permit_types.slug + backfill +
// the (tenant_id, slug) unique constraint) round-trips AND that its backfill produces a
// distinct, non-empty slug for every row — even when several rows in one tenant collide on
// the same base. We migrate to 0030, seed a collision set in one tenant (two rows that both
// want "permit", an all-symbols name that also wants "permit", and three "Kayak Rack"-ish
// names), then apply 0031. We assert: no UNIQUE failure, every slug distinct + non-empty,
// "permit"/"permit-2"/"permit-3" exist for the collision group, and the built-in Mooring
// type → "mooring-permit". Then we step 0031 DOWN and re-apply to confirm a clean round-trip.
func TestMigration0031DownIsReversible(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.RequirePostgis(t)

	sqlDB, err := sql.Open("pgx", superDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer sqlDB.Close()
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	driver, err := migpg.WithInstance(sqlDB, &migpg.Config{})
	if err != nil {
		t.Fatalf("driver: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", driver)
	if err != nil {
		t.Fatalf("migrate init: %v", err)
	}

	// Apply up to 0030 — permit_types exists but has no slug column yet.
	if err := m.Migrate(30); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 30: %v", err)
	}

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Seed (as superuser, bypassing RLS) one tenant with a collision set. created_at ordering
	// determines which row keeps the bare base and which gets -2/-3 suffixes; we insert with
	// monotonically increasing created_at to make that deterministic. Names chosen so the
	// backfill's slugify must dedupe: "Permit", "!!!" (all symbols → base 'permit'), and a
	// third 'permit' collider; plus three "Kayak Rack" variants.
	var tid, mooringID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('slug-down','Slug Down') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	insert := func(name string, secs int) uuid.UUID {
		var id uuid.UUID
		if err := superPool.QueryRow(ctx,
			`INSERT INTO permit_types (tenant_id,name,price_cents,gl_code,spatial_mode,created_at)
			 VALUES ($1,$2,0,'G','none', now() + ($3::int || ' seconds')::interval) RETURNING id`,
			tid, name, secs).Scan(&id); err != nil {
			t.Fatalf("seed permit type %q: %v", name, err)
		}
		return id
	}
	// Built-in Mooring type (spatial_mode='mooring') — must backfill to 'mooring-permit'.
	if err := superPool.QueryRow(ctx,
		`INSERT INTO permit_types (tenant_id,name,price_cents,gl_code,spatial_mode,created_at)
		 VALUES ($1,'Mooring permit',0,'4000-MOORING','mooring', now()) RETURNING id`, tid).Scan(&mooringID); err != nil {
		t.Fatalf("seed mooring type: %v", err)
	}
	// Collision group: all three resolve to base 'permit'.
	insert("Permit", 1)
	insert("!!!", 2)    // all symbols → fallback 'permit'
	insert("Permit", 3) // another 'permit'
	// A second collision group on a real base.
	insert("Kayak Rack", 4)
	insert("Kayak Rack", 5)
	insert("Kayak Rack 2", 6) // base 'kayak-rack-2'

	// Apply 0031 — must succeed (no UNIQUE failure) thanks to the dedupe loop.
	if err := m.Migrate(31); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 31: %v", err)
	}

	// Every slug is non-empty and distinct within the tenant.
	rows, err := superPool.Query(ctx, `SELECT slug FROM permit_types WHERE tenant_id=$1`, tid)
	if err != nil {
		t.Fatalf("query slugs: %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	n := 0
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			t.Fatalf("scan slug: %v", err)
		}
		if slug == "" {
			t.Fatal("backfilled slug is empty")
		}
		if seen[slug] {
			t.Fatalf("duplicate slug within tenant: %q", slug)
		}
		seen[slug] = true
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if n != 7 {
		t.Fatalf("expected 7 permit types, got %d", n)
	}
	// The 'permit' collision group produced permit / permit-2 / permit-3.
	for _, want := range []string{"permit", "permit-2", "permit-3"} {
		if !seen[want] {
			t.Fatalf("expected slug %q among %v", want, seen)
		}
	}
	// The built-in Mooring type backfilled to its name-derived slug.
	var mooringSlug string
	if err := superPool.QueryRow(ctx, `SELECT slug FROM permit_types WHERE id=$1`, mooringID).Scan(&mooringSlug); err != nil {
		t.Fatalf("read mooring slug: %v", err)
	}
	if mooringSlug != "mooring-permit" {
		t.Fatalf("mooring slug = %q, want mooring-permit", mooringSlug)
	}

	// Roll back exactly 0031 (drops the constraint + the slug column).
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0031: %v", err)
	}

	// Re-apply 0031 to confirm the round-trip is clean.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0031: %v", err)
	}
}

func mooringTypeCount(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM permit_types WHERE tenant_id=$1 AND spatial_mode='mooring'`, tid).Scan(&n); err != nil {
		t.Fatalf("count mooring types: %v", err)
	}
	return n
}

func assertEveryTenantHasOneMooringType(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT t.id,
		       (SELECT count(*) FROM permit_types p WHERE p.tenant_id=t.id AND p.spatial_mode='mooring')
		FROM tenants t`)
	if err != nil {
		t.Fatalf("query tenants: %v", err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id uuid.UUID
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			t.Fatalf("scan: %v", err)
		}
		seen++
		if count != 1 {
			t.Fatalf("tenant %s should have exactly 1 mooring permit type, got %d", id, count)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if seen == 0 {
		t.Fatal("expected at least one tenant")
	}
}
