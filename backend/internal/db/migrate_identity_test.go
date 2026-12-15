package db_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migpg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/Town-of-Provincetown/pierkeeper/backend/migrations"
)

// TestMigration0045Identities proves migration 0045: the additive identities table is created,
// the email-collapse backfill merges users + platform_admins sharing a lowercased email into one
// identity (most-recent-by-created_at wins the credential/display_name/verification; any
// platform_admin flips is_platform_admin; profile_values merged most-recent-wins per key), and the
// down (drop) is shape-reversible with a clean up -> down -> up round-trip.
//
// Because db.RunMigrations runs the 0045 backfill on an EMPTY DB, the collapse is driven directly:
// migrate to 0044, seed raw rows with controlled created_at values, then step up to 0045 alone.
func TestMigration0045Identities(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0044 — before 0045, the identities table must not exist.
	if err := m.Migrate(44); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 44: %v", err)
	}
	if tableExists(ctx, t, superPool, "identities") {
		t.Fatalf("before 0045, identities table already exists")
	}

	// Controlled timestamps: T0 (platform_admin) < T1 (tenant A user) < T2 (tenant B user).
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2022, 9, 30, 8, 0, 0, 0, time.UTC)

	// Tenants: A is older, B is newer (created_at order is irrelevant to the collapse, but keeps
	// the fixtures faithful to the task spec).
	var tenantA, tenantB string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('ident-a','Alpha',$1) RETURNING id`,
		t1).Scan(&tenantA); err != nil {
		t.Fatalf("insert tenant A: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('ident-b','Bravo',$1) RETURNING id`,
		t2).Scan(&tenantB); err != nil {
		t.Fatalf("insert tenant B: %v", err)
	}

	// users: same email across two tenants; B is most recent.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, created_at)
		 VALUES ($1,'sam@x.io','user','HASH_OLD','Sam Old','active','{"phone":"111","full_name":"Sam"}',$2)`,
		tenantA, t1); err != nil {
		t.Fatalf("insert user A: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, created_at)
		 VALUES ($1,'sam@x.io','user','HASH_NEW','Sam New','active','{"phone":"222"}',$2)`,
		tenantB, t2); err != nil {
		t.Fatalf("insert user B: %v", err)
	}

	// platform_admins: same email, oldest source — folds is_platform_admin true.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO platform_admins (email, password_hash, display_name, status, created_at)
		 VALUES ('sam@x.io','HASH_PA','Sam PA','active',$1)`,
		t0); err != nil {
		t.Fatalf("insert platform_admin: %v", err)
	}

	// platform_admins: an email with NO matching users row — exercises the platform-admin-only
	// UNION leg (and its COALESCE('{}') profile path, since platform_admins carry no profile_values).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO platform_admins (email, password_hash, display_name, status, created_at)
		 VALUES ('super@x.io','HASH_SUPER','Super Only','active',$1)`,
		t0); err != nil {
		t.Fatalf("insert platform-admin-only: %v", err)
	}

	// Step up to 0045 — runs the backfill against the seeded rows.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0045: %v", err)
	}
	if !tableExists(ctx, t, superPool, "identities") {
		t.Fatalf("after 0045 up, identities table does not exist")
	}

	// Exactly one identity for the shared email, with the collapsed values.
	var (
		count           int
		passwordHash    string
		displayName     string
		isPlatformAdmin bool
		status          string
		phone           string
		fullName        string
	)
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM identities WHERE email='sam@x.io'`).Scan(&count); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 identity for sam@x.io, got %d", count)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT password_hash, display_name, is_platform_admin, status,
		        profile_values->>'phone', profile_values->>'full_name'
		   FROM identities WHERE email='sam@x.io'`).Scan(
		&passwordHash, &displayName, &isPlatformAdmin, &status, &phone, &fullName); err != nil {
		t.Fatalf("read identity: %v", err)
	}
	if passwordHash != "HASH_NEW" {
		t.Fatalf("password_hash: want HASH_NEW (most-recent source), got %q", passwordHash)
	}
	if displayName != "Sam New" {
		t.Fatalf("display_name: want 'Sam New', got %q", displayName)
	}
	if !isPlatformAdmin {
		t.Fatalf("is_platform_admin: want true (a platform_admin shares the email), got false")
	}
	if status != "active" {
		t.Fatalf("status: want 'active', got %q", status)
	}
	if phone != "222" {
		t.Fatalf("profile_values.phone: want '222' (newer wins the conflicting key), got %q", phone)
	}
	if fullName != "Sam" {
		t.Fatalf("profile_values.full_name: want 'Sam' (only A had it -> preserved), got %q", fullName)
	}

	// Platform-admin-only email: no matching users row. Proves the platform-admin-only UNION leg
	// + the COALESCE('{}') profile path (a platform_admin has no profile_values).
	var (
		paCount        int
		paHash         string
		paIsAdmin      bool
		paProfileValue string
	)
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM identities WHERE email='super@x.io'`).Scan(&paCount); err != nil {
		t.Fatalf("count platform-admin-only identity: %v", err)
	}
	if paCount != 1 {
		t.Fatalf("expected exactly 1 identity for super@x.io, got %d", paCount)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT password_hash, is_platform_admin, profile_values::text
		   FROM identities WHERE email='super@x.io'`).Scan(
		&paHash, &paIsAdmin, &paProfileValue); err != nil {
		t.Fatalf("read platform-admin-only identity: %v", err)
	}
	if paHash != "HASH_SUPER" {
		t.Fatalf("password_hash: want HASH_SUPER (the platform_admin's hash), got %q", paHash)
	}
	if !paIsAdmin {
		t.Fatalf("is_platform_admin: want true for a platform-admin-only email, got false")
	}
	if paProfileValue != "{}" {
		t.Fatalf("profile_values: want '{}' (COALESCE empty for a platform_admin), got %q", paProfileValue)
	}

	// Structural up -> down -> up reversibility for 0045.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0045: %v", err)
	}
	if tableExists(ctx, t, superPool, "identities") {
		t.Fatalf("after 0045 down, identities table still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0045: %v", err)
	}
	if !tableExists(ctx, t, superPool, "identities") {
		t.Fatalf("after re-applying 0045, identities table does not exist")
	}

	// Idempotency: the backfill is deterministic across the round-trip — the shared email still
	// collapses to exactly one row with the most-recent credential.
	var (
		reCount int
		reHash  string
	)
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM identities WHERE email='sam@x.io'`).Scan(&reCount); err != nil {
		t.Fatalf("re-count identities after round-trip: %v", err)
	}
	if reCount != 1 {
		t.Fatalf("after round-trip: expected exactly 1 identity for sam@x.io, got %d", reCount)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT password_hash FROM identities WHERE email='sam@x.io'`).Scan(&reHash); err != nil {
		t.Fatalf("re-read identity after round-trip: %v", err)
	}
	if reHash != "HASH_NEW" {
		t.Fatalf("after round-trip: password_hash want HASH_NEW (deterministic backfill), got %q", reHash)
	}
}

// TestMigration0046UsersMembership proves migration 0046: users gains a NULLABLE identity_id
// linking each membership to its global identity, the backfill matches on lowercased email
// (so two memberships for the same person across tenants share one identity), and the down
// (drop column) is shape-reversible with a clean up -> down -> up round-trip.
//
// identity_id is kept nullable in this additive phase (existing CreateUserAccount/GetOrCreateUser
// INSERTs omit it, so NOT NULL would break user creation at runtime). The NOT NULL +
// UNIQUE(tenant_id, identity_id) enforcement is deferred to a later migration (0050, the auth
// rework), once CreateUser supplies identity_id — so this test no longer asserts them.
func TestMigration0046UsersMembership(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0044, then seed raw rows, then step to 0045 so the identities backfill runs against
	// the seeded users. (Like TestMigration0045, the backfill must see real rows, not an empty DB.)
	if err := m.Migrate(44); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 44: %v", err)
	}

	// Controlled timestamps (deterministic fixtures; ordering is irrelevant here but kept faithful).
	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2022, 9, 30, 8, 0, 0, 0, time.UTC)

	var tenantA, tenantB string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('mem-a','Alpha',$1) RETURNING id`,
		t1).Scan(&tenantA); err != nil {
		t.Fatalf("insert tenant A: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('mem-b','Bravo',$1) RETURNING id`,
		t2).Scan(&tenantB); err != nil {
		t.Fatalf("insert tenant B: %v", err)
	}

	// Two users sharing an email across the two tenants (one membership each).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, created_at)
		 VALUES ($1,'sam@x.io','user','HASH_A','Sam A','active','{}',$2)`,
		tenantA, t1); err != nil {
		t.Fatalf("insert user A: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, created_at)
		 VALUES ($1,'sam@x.io','user','HASH_B','Sam B','active','{}',$2)`,
		tenantB, t2); err != nil {
		t.Fatalf("insert user B: %v", err)
	}
	// A third user with a distinct email (its own identity).
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, created_at)
		 VALUES ($1,'dana@x.io','user','HASH_D','Dana','active','{}',$2)`,
		tenantA, t1); err != nil {
		t.Fatalf("insert user C: %v", err)
	}

	// Step up to 0045 (identities exist) — before 0046, users has no identity_id column.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0045: %v", err)
	}
	if columnExists(ctx, t, superPool, "users", "identity_id") {
		t.Fatalf("before 0046, users.identity_id already exists")
	}

	// Step up to 0046 — adds + backfills identity_id (NOT NULL/UNIQUE deferred to 0050).
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0046: %v", err)
	}
	if !columnExists(ctx, t, superPool, "users", "identity_id") {
		t.Fatalf("after 0046 up, users.identity_id does not exist")
	}

	// The column is kept NULLABLE in this additive phase (NOT NULL is deferred to a later migration).
	var isNullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns
		   WHERE table_name='users' AND column_name='identity_id'`).Scan(&isNullable); err != nil {
		t.Fatalf("read identity_id is_nullable: %v", err)
	}
	if isNullable != "YES" {
		t.Fatalf("expected users.identity_id to be nullable in 0046 (NOT NULL deferred), got is_nullable=%q", isNullable)
	}

	// Every existing users row was backfilled to its email's identity (no NULLs among the seeded rows).
	var nullCount int
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM users WHERE identity_id IS NULL`).Scan(&nullCount); err != nil {
		t.Fatalf("count null identity_id: %v", err)
	}
	if nullCount != 0 {
		t.Fatalf("expected 0 users with NULL identity_id after backfill, got %d", nullCount)
	}
	var mismatch int
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM users u JOIN identities i ON i.email = lower(u.email)
		   WHERE u.identity_id <> i.id`).Scan(&mismatch); err != nil {
		t.Fatalf("count identity_id mismatches: %v", err)
	}
	if mismatch != 0 {
		t.Fatalf("expected every users.identity_id to match its email's identity, got %d mismatches", mismatch)
	}

	// The two same-email users (different tenants) point at the SAME identity_id.
	var identA, identB string
	if err := superPool.QueryRow(ctx,
		`SELECT identity_id FROM users WHERE tenant_id=$1 AND email='sam@x.io'`, tenantA).Scan(&identA); err != nil {
		t.Fatalf("read user A identity_id: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`SELECT identity_id FROM users WHERE tenant_id=$1 AND email='sam@x.io'`, tenantB).Scan(&identB); err != nil {
		t.Fatalf("read user B identity_id: %v", err)
	}
	if identA != identB {
		t.Fatalf("same-email users across tenants must share one identity_id, got %q vs %q", identA, identB)
	}

	// Structural up -> down -> up reversibility for 0046.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0046: %v", err)
	}
	if columnExists(ctx, t, superPool, "users", "identity_id") {
		t.Fatalf("after 0046 down, users.identity_id still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0046: %v", err)
	}
	if !columnExists(ctx, t, superPool, "users", "identity_id") {
		t.Fatalf("after re-applying 0046, users.identity_id does not exist")
	}
	// Re-backfill is deterministic across the round-trip: still no NULLs.
	if err := superPool.QueryRow(ctx,
		`SELECT count(*) FROM users WHERE identity_id IS NULL`).Scan(&nullCount); err != nil {
		t.Fatalf("re-count null identity_id: %v", err)
	}
	if nullCount != 0 {
		t.Fatalf("after round-trip: expected 0 users with NULL identity_id, got %d", nullCount)
	}
}

// TestMigration0047VesselsAdditive proves migration 0047: vessels gains a NULLABLE identity_id
// (the global owner) plus denormalized vessel_type_name/vessel_type_slug, all backfilled. The
// phase is STRICTLY ADDITIVE — tenant_id and user_id stay in place (RLS untouched); the
// destructive drops are deferred to migration 0052 (Phase C). The down (drop the 3 added
// columns) is shape-reversible with a clean up -> down -> up round-trip.
func TestMigration0047VesselsAdditive(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0046 — identities + users.identity_id exist; vessels has no identity_id yet.
	if err := m.Migrate(46); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 46: %v", err)
	}
	if columnExists(ctx, t, superPool, "vessels", "identity_id") {
		t.Fatalf("before 0047, vessels.identity_id already exists")
	}

	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)

	// Seed a tenant, an identity, a user membership (set identity_id — 0046 made it nullable but
	// the vessel backfill reads through it), a vessel_type (name + slug), and a vessel.
	var tenant string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('ves-a','Alpha',$1) RETURNING id`,
		t1).Scan(&tenant); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	var identityID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (email, password_hash, display_name, is_platform_admin, status, profile_values, created_at)
		 VALUES ('ada@x.io','HASH','Ada',false,'active','{}',$1) RETURNING id`,
		t1).Scan(&identityID); err != nil {
		t.Fatalf("insert identity: %v", err)
	}

	var userID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, identity_id, created_at)
		 VALUES ($1,'ada@x.io','user','HASH','Ada','active','{}',$2,$3) RETURNING id`,
		tenant, identityID, t1).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	var vesselTypeID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		 VALUES ($1,'Kayak','kayak',0,true,true) RETURNING id`,
		tenant).Scan(&vesselTypeID); err != nil {
		t.Fatalf("insert vessel_type: %v", err)
	}

	var vesselID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO vessels (tenant_id, user_id, vessel_type_id, name, length_ft, commercial, field_values)
		 VALUES ($1,$2,$3,'Sea Otter',12.5,false,'{}') RETURNING id`,
		tenant, userID, vesselTypeID).Scan(&vesselID); err != nil {
		t.Fatalf("insert vessel: %v", err)
	}

	// Step up to 0047 — adds + backfills the 3 columns.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0047: %v", err)
	}
	for _, col := range []string{"identity_id", "vessel_type_name", "vessel_type_slug"} {
		if !columnExists(ctx, t, superPool, "vessels", col) {
			t.Fatalf("after 0047 up, vessels.%s does not exist", col)
		}
	}

	// identity_id backfilled to the owning membership's identity.
	var gotIdentity, gotTypeName, gotTypeSlug string
	if err := superPool.QueryRow(ctx,
		`SELECT identity_id, vessel_type_name, vessel_type_slug FROM vessels WHERE id=$1`, vesselID).Scan(
		&gotIdentity, &gotTypeName, &gotTypeSlug); err != nil {
		t.Fatalf("read vessel after backfill: %v", err)
	}
	if gotIdentity != identityID {
		t.Fatalf("vessel identity_id: want %q (owner's identity), got %q", identityID, gotIdentity)
	}
	if gotTypeName != "Kayak" {
		t.Fatalf("vessel vessel_type_name: want 'Kayak', got %q", gotTypeName)
	}
	if gotTypeSlug != "kayak" {
		t.Fatalf("vessel vessel_type_slug: want 'kayak', got %q", gotTypeSlug)
	}

	// ADDITIVE phase: tenant_id and user_id STILL EXIST (not dropped here — deferred to 0052).
	if !columnExists(ctx, t, superPool, "vessels", "tenant_id") {
		t.Fatalf("after 0047, vessels.tenant_id must still exist (drop deferred to 0052)")
	}
	if !columnExists(ctx, t, superPool, "vessels", "user_id") {
		t.Fatalf("after 0047, vessels.user_id must still exist (drop deferred to 0052)")
	}

	// Structural up -> down -> up reversibility for 0047.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0047: %v", err)
	}
	for _, col := range []string{"identity_id", "vessel_type_name", "vessel_type_slug"} {
		if columnExists(ctx, t, superPool, "vessels", col) {
			t.Fatalf("after 0047 down, vessels.%s still exists", col)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0047: %v", err)
	}
	for _, col := range []string{"identity_id", "vessel_type_name", "vessel_type_slug"} {
		if !columnExists(ctx, t, superPool, "vessels", col) {
			t.Fatalf("after re-applying 0047, vessels.%s does not exist", col)
		}
	}
}

// TestMigration0048InsuranceAdditive proves migration 0048: insurance_policies gains a NULLABLE
// identity_id (the global owner) backfilled from the owning membership's identity. The phase is
// STRICTLY ADDITIVE — tenant_id and user_id stay in place (RLS untouched); the destructive drops
// are deferred to migration 0052 (Phase C, alongside the insurance code rework). No denormalized
// columns are needed (insurance has no per-tenant catalog). The down (drop the added column) is
// shape-reversible with a clean up -> down -> up round-trip.
func TestMigration0048InsuranceAdditive(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0047 — identities + users.identity_id exist; insurance_policies has no identity_id yet.
	if err := m.Migrate(47); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 47: %v", err)
	}
	if columnExists(ctx, t, superPool, "insurance_policies", "identity_id") {
		t.Fatalf("before 0048, insurance_policies.identity_id already exists")
	}

	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)

	// Seed a tenant, an identity, a user membership (set identity_id — the insurance backfill reads
	// through it), and an insurance_policy owned by that user (insured_name is NOT NULL — 0032).
	var tenant string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('ins-a','Alpha',$1) RETURNING id`,
		t1).Scan(&tenant); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	var identityID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (email, password_hash, display_name, is_platform_admin, status, profile_values, created_at)
		 VALUES ('ada@x.io','HASH','Ada',false,'active','{}',$1) RETURNING id`,
		t1).Scan(&identityID); err != nil {
		t.Fatalf("insert identity: %v", err)
	}

	var userID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, email, role, password_hash, display_name, status, profile_values, identity_id, created_at)
		 VALUES ($1,'ada@x.io','user','HASH','Ada','active','{}',$2,$3) RETURNING id`,
		tenant, identityID, t1).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	var policyID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO insurance_policies (tenant_id, user_id, insured_name, provider, policy_number)
		 VALUES ($1,$2,'Ada Fleet','Acme','PN-1') RETURNING id`,
		tenant, userID).Scan(&policyID); err != nil {
		t.Fatalf("insert insurance_policy: %v", err)
	}

	// Step up to 0048 — adds + backfills identity_id.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0048: %v", err)
	}
	if !columnExists(ctx, t, superPool, "insurance_policies", "identity_id") {
		t.Fatalf("after 0048 up, insurance_policies.identity_id does not exist")
	}

	// identity_id backfilled to the owning membership's identity.
	var gotIdentity string
	if err := superPool.QueryRow(ctx,
		`SELECT identity_id FROM insurance_policies WHERE id=$1`, policyID).Scan(&gotIdentity); err != nil {
		t.Fatalf("read insurance_policy after backfill: %v", err)
	}
	if gotIdentity != identityID {
		t.Fatalf("insurance_policy identity_id: want %q (owner's identity), got %q", identityID, gotIdentity)
	}

	// ADDITIVE phase: tenant_id and user_id STILL EXIST (not dropped here — deferred to 0052).
	if !columnExists(ctx, t, superPool, "insurance_policies", "tenant_id") {
		t.Fatalf("after 0048, insurance_policies.tenant_id must still exist (drop deferred to 0052)")
	}
	if !columnExists(ctx, t, superPool, "insurance_policies", "user_id") {
		t.Fatalf("after 0048, insurance_policies.user_id must still exist (drop deferred to 0052)")
	}

	// Structural up -> down -> up reversibility for 0048.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0048: %v", err)
	}
	if columnExists(ctx, t, superPool, "insurance_policies", "identity_id") {
		t.Fatalf("after 0048 down, insurance_policies.identity_id still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0048: %v", err)
	}
	if !columnExists(ctx, t, superPool, "insurance_policies", "identity_id") {
		t.Fatalf("after re-applying 0048, insurance_policies.identity_id does not exist")
	}

	// Re-backfill is deterministic across the round-trip.
	if err := superPool.QueryRow(ctx,
		`SELECT identity_id FROM insurance_policies WHERE id=$1`, policyID).Scan(&gotIdentity); err != nil {
		t.Fatalf("re-read insurance_policy after round-trip: %v", err)
	}
	if gotIdentity != identityID {
		t.Fatalf("after round-trip: insurance_policy identity_id want %q, got %q", identityID, gotIdentity)
	}
}

// TestMigration0049IdentityTokens proves migration 0049: the two non-RLS token tables
// (auth_handoff_tokens, identity_auth_tokens) are created with their FKs to identities, and the
// down (drop both) is shape-reversible with a clean up -> down -> up round-trip. Both tables are
// cross-tenant by nature (a handoff crosses hosts; a claim link covers every municipality), so
// neither carries RLS — this test only asserts structural creation/drop.
func TestMigration0049IdentityTokens(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0048 — identities exists; the token tables do not yet.
	if err := m.Migrate(48); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 48: %v", err)
	}
	for _, tbl := range []string{"auth_handoff_tokens", "identity_auth_tokens"} {
		if tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("before 0049, %s already exists", tbl)
		}
	}

	// Step up to 0049 — creates both tables.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0049: %v", err)
	}
	for _, tbl := range []string{"auth_handoff_tokens", "identity_auth_tokens"} {
		if !tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after 0049 up, %s does not exist", tbl)
		}
	}

	// Sanity: an identity-keyed token round-trips through both tables (FKs resolve, CHECK passes).
	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)
	var tenant, identityID string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('tok-a','Alpha',$1) RETURNING id`,
		t1).Scan(&tenant); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (email, password_hash, display_name, status, profile_values, created_at)
		 VALUES ('ada@x.io','HASH','Ada','active','{}',$1) RETURNING id`,
		t1).Scan(&identityID); err != nil {
		t.Fatalf("insert identity: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO auth_handoff_tokens (token_hash, identity_id, tenant_id, expires_at)
		 VALUES ('HH', $1, $2, now() + interval '1 minute')`, identityID, tenant); err != nil {
		t.Fatalf("insert handoff token: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at)
		 VALUES ($1, 'set_password', 'IT', now() + interval '1 hour')`, identityID); err != nil {
		t.Fatalf("insert identity auth token: %v", err)
	}
	// The CHECK rejects an unknown kind.
	if _, err := superPool.Exec(ctx,
		`INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at)
		 VALUES ($1, 'bogus', 'IT2', now() + interval '1 hour')`, identityID); err == nil {
		t.Fatalf("expected the kind CHECK to reject 'bogus'")
	}

	// Structural up -> down -> up reversibility for 0049.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0049: %v", err)
	}
	for _, tbl := range []string{"auth_handoff_tokens", "identity_auth_tokens"} {
		if tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after 0049 down, %s still exists", tbl)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0049: %v", err)
	}
	for _, tbl := range []string{"auth_handoff_tokens", "identity_auth_tokens"} {
		if !tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after re-applying 0049, %s does not exist", tbl)
		}
	}
}

// auditActorFKReferences returns the table the platform_audit_log.actor_admin_id FK points at.
func auditActorFKReferences(ctx context.Context, t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var ref string
	err := pool.QueryRow(ctx, `
		SELECT ccu.table_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.constraint_column_usage ccu ON ccu.constraint_name = tc.constraint_name
		WHERE tc.table_name = 'platform_audit_log'
		  AND tc.constraint_type = 'FOREIGN KEY'
		  AND tc.constraint_name = 'platform_audit_log_actor_admin_id_fkey'`).Scan(&ref)
	if err != nil {
		t.Fatalf("read audit actor FK target: %v", err)
	}
	return ref
}

// TestMigration0050AuditActorIdentity proves migration 0050: the platform_audit_log actor FK is
// repointed from platform_admins to identities (the super-admin folded into identities), and the
// down restores the platform_admins target — a clean up -> down -> up round-trip.
func TestMigration0050AuditActorIdentity(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0049 — the audit FK still points at platform_admins.
	if err := m.Migrate(49); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 49: %v", err)
	}
	if got := auditActorFKReferences(ctx, t, superPool); got != "platform_admins" {
		t.Fatalf("before 0050, audit actor FK should reference platform_admins, got %q", got)
	}

	// Step up to 0050 — the FK now references identities.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0050: %v", err)
	}
	if got := auditActorFKReferences(ctx, t, superPool); got != "identities" {
		t.Fatalf("after 0050 up, audit actor FK should reference identities, got %q", got)
	}

	// Structural up -> down -> up reversibility for 0050.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0050: %v", err)
	}
	if got := auditActorFKReferences(ctx, t, superPool); got != "platform_admins" {
		t.Fatalf("after 0050 down, audit actor FK should reference platform_admins again, got %q", got)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0050: %v", err)
	}
	if got := auditActorFKReferences(ctx, t, superPool); got != "identities" {
		t.Fatalf("after re-applying 0050, audit actor FK should reference identities, got %q", got)
	}
}

// functionExists reports whether a function with the given name exists.
func functionExists(ctx context.Context, t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = $1)`, name).Scan(&exists); err != nil {
		t.Fatalf("check function %s: %v", name, err)
	}
	return exists
}

// TestMigration0051IdentityMembershipsFn proves migration 0051: the SECURITY DEFINER
// identity_memberships() function is created (it returns only the passed identity's memberships,
// bypassing the users RLS that the app role cannot), and the down (drop) is shape-reversible with
// a clean up -> down -> up round-trip. It also asserts the function returns ONLY that identity's
// rows across tenants.
func TestMigration0051IdentityMembershipsFn(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	// Up to 0050 — the function does not exist yet.
	if err := m.Migrate(50); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 50: %v", err)
	}
	if functionExists(ctx, t, superPool, "identity_memberships") {
		t.Fatalf("before 0051, identity_memberships already exists")
	}

	// Step up to 0051 — creates the function.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0051: %v", err)
	}
	if !functionExists(ctx, t, superPool, "identity_memberships") {
		t.Fatalf("after 0051 up, identity_memberships does not exist")
	}

	// Seed two identities each with a membership at the same tenant, and assert the function
	// returns ONLY the queried identity's row (filtered, not all rows).
	t1 := time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC)
	var tenant, idA, idB string
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name,created_at) VALUES ('fn-a','Alpha',$1) RETURNING id`, t1).Scan(&tenant); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO tenant_domains (tenant_id,hostname,is_primary) VALUES ($1,'alpha.localhost',true)`, tenant); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (email,status,profile_values,created_at) VALUES ('a@x.io','active','{}',$1) RETURNING id`, t1).Scan(&idA); err != nil {
		t.Fatalf("insert identity A: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO identities (email,status,profile_values,created_at) VALUES ('b@x.io','active','{}',$1) RETURNING id`, t1).Scan(&idB); err != nil {
		t.Fatalf("insert identity B: %v", err)
	}
	for _, who := range []struct{ email, id string }{{"a@x.io", idA}, {"b@x.io", idB}} {
		if _, err := superPool.Exec(ctx,
			`INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,$3,'user','active')`,
			tenant, who.id, who.email); err != nil {
			t.Fatalf("insert membership %s: %v", who.email, err)
		}
	}
	var gotTenant, gotSlug string
	rows, err := superPool.Query(ctx, `SELECT tenant_id, slug FROM identity_memberships($1)`, idA)
	if err != nil {
		t.Fatalf("call identity_memberships: %v", err)
	}
	n := 0
	for rows.Next() {
		n++
		if err := rows.Scan(&gotTenant, &gotSlug); err != nil {
			t.Fatalf("scan: %v", err)
		}
	}
	rows.Close()
	if n != 1 || gotTenant != tenant || gotSlug != "fn-a" {
		t.Fatalf("identity_memberships(A) should return exactly A's one membership, got n=%d slug=%q", n, gotSlug)
	}

	// Structural up -> down -> up reversibility for 0051.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0051: %v", err)
	}
	if functionExists(ctx, t, superPool, "identity_memberships") {
		t.Fatalf("after 0051 down, identity_memberships still exists")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0051: %v", err)
	}
	if !functionExists(ctx, t, superPool, "identity_memberships") {
		t.Fatalf("after re-applying 0051, identity_memberships does not exist")
	}
}

// TestMigration0052DropLegacyAuth proves migration 0052: the dead pre-unified-identity auth
// tables (platform_admins, auth_tokens, platform_auth_tokens) are dropped, and the down recreates
// them (shape only) — a clean up -> down -> up round-trip.
func TestMigration0052DropLegacyAuth(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	legacy := []string{"platform_admins", "auth_tokens", "platform_auth_tokens"}

	// Up to 0051 — the legacy tables still exist.
	if err := m.Migrate(51); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 51: %v", err)
	}
	for _, tbl := range legacy {
		if !tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("before 0052, %s should still exist", tbl)
		}
	}

	// Step up to 0052 — drops all three.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0052: %v", err)
	}
	for _, tbl := range legacy {
		if tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after 0052 up, %s should be dropped", tbl)
		}
	}

	// Structural up -> down -> up reversibility for 0052.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0052: %v", err)
	}
	for _, tbl := range legacy {
		if !tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after 0052 down, %s should be recreated", tbl)
		}
	}
	// The audit FK still points at identities after the round-trip (0050 unaffected by 0052).
	if got := auditActorFKReferences(ctx, t, superPool); got != "identities" {
		t.Fatalf("after 0052 down, audit actor FK should still reference identities, got %q", got)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0052: %v", err)
	}
	for _, tbl := range legacy {
		if tableExists(ctx, t, superPool, tbl) {
			t.Fatalf("after re-applying 0052, %s should be dropped", tbl)
		}
	}
}

// TestMigration0054UsersFinalize proves migration 0054: users.identity_id becomes NOT NULL with a
// UNIQUE(tenant_id, identity_id) constraint, and the dead credential/profile columns are dropped.
// The down re-adds the columns + relaxes the constraints — a clean up -> down -> up round-trip.
func TestMigration0054UsersFinalize(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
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

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	dead := []string{"password_hash", "email_verified_at", "display_name", "profile_values"}

	// Up to 0053 — users still has the dead columns and a nullable identity_id.
	if err := m.Migrate(53); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 53: %v", err)
	}
	for _, col := range dead {
		if !columnExists(ctx, t, superPool, "users", col) {
			t.Fatalf("before 0054, users.%s should still exist", col)
		}
	}

	// Step up to 0054 — identity_id NOT NULL, dead columns dropped.
	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0054: %v", err)
	}
	var isNullable string
	if err := superPool.QueryRow(ctx,
		`SELECT is_nullable FROM information_schema.columns WHERE table_name='users' AND column_name='identity_id'`).Scan(&isNullable); err != nil {
		t.Fatalf("read identity_id nullability: %v", err)
	}
	if isNullable != "NO" {
		t.Fatalf("after 0054, users.identity_id should be NOT NULL, got is_nullable=%q", isNullable)
	}
	for _, col := range dead {
		if columnExists(ctx, t, superPool, "users", col) {
			t.Fatalf("after 0054 up, users.%s should be dropped", col)
		}
	}
	var hasUnique bool
	if err := superPool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='users_tenant_identity_key')`).Scan(&hasUnique); err != nil {
		t.Fatalf("check unique constraint: %v", err)
	}
	if !hasUnique {
		t.Fatalf("after 0054, users_tenant_identity_key unique constraint should exist")
	}

	// Structural up -> down -> up reversibility for 0054.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0054: %v", err)
	}
	for _, col := range dead {
		if !columnExists(ctx, t, superPool, "users", col) {
			t.Fatalf("after 0054 down, users.%s should be re-added", col)
		}
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0054: %v", err)
	}
	for _, col := range dead {
		if columnExists(ctx, t, superPool, "users", col) {
			t.Fatalf("after re-applying 0054, users.%s should be dropped", col)
		}
	}
}
