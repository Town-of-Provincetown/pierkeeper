package profile_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestProfileSeedAndSchema proves SeedDefaults seeds the 4 built-in profile fields (idempotent),
// SaveSchema atomically replaces them while preserving built-in integrity (requirement editable,
// dropped built-ins re-added), and SaveProfile validates + merges + syncs display_name +
// clears the conditional flag once the profile is complete.
func TestProfileSeedAndSchema(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var tid, userID, identityID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('profile-seed','Profile Seed') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	// Profile is GLOBAL (identity-owned): an identity + a membership linking it to the tenant.
	if err := superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'u@p.test',true FROM i) SELECT id FROM i`).Scan(&identityID); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if err := superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,'u@p.test','user','active') RETURNING id`, tid, identityID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	// A permit type + a conditional active permit for this user, to assert ProfileComplete clears it.
	var ptID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`WITH g AS (
		   INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4100')
		   ON CONFLICT (tenant_id, code) WHERE removed_at IS NULL DO UPDATE SET code = EXCLUDED.code RETURNING id
		 )
		 INSERT INTO permit_types (tenant_id,name,slug,description,price_cents,gl_code_id,active,billing_period,spatial_mode)
		 SELECT $1,'Kayak rack','kayak-rack','',0,g.id,'t','annual','none' FROM g RETURNING id`, tid).Scan(&ptID); err != nil {
		t.Fatalf("seed permit type: %v", err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO permits (tenant_id,permit_type_id,holder_user_id,permit_number,status,conditional)
		 VALUES ($1,$2,$3,'P-1','active',true)`, tid, ptID, userID); err != nil {
		t.Fatalf("seed conditional permit: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	svc := profile.NewService(db.NewStore(appPool))

	// SeedDefaults: 4 built-ins, idempotent.
	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatalf("re-seed: %v", err)
	}
	flds, builtIns, err := svc.GetSchema(ctx, tid)
	if err != nil {
		t.Fatalf("get schema: %v", err)
	}
	if len(flds) != 4 || len(builtIns) != 4 {
		t.Fatalf("want 4 seeded + 4 catalog, got %d / %d", len(flds), len(builtIns))
	}

	// SaveSchema: drop everything; built-ins must be re-added.
	saved, err := svc.SaveSchema(ctx, tid, nil)
	if err != nil {
		t.Fatalf("save empty schema: %v", err)
	}
	if len(saved) != 4 {
		t.Fatalf("after dropping all, want 4 built-ins re-added, got %d", len(saved))
	}

	// SaveProfile: incomplete (no mailing_address) → ErrBadRequest. Keyed by IDENTITY.
	if _, err := svc.SaveProfile(ctx, tid, identityID, map[string]any{"full_name": "Cap"}); err == nil {
		t.Fatalf("expected validation error for incomplete profile")
	}
	if conditionalCount(ctx, t, superPool, userID) != 1 {
		t.Fatalf("conditional permit should remain after failed save")
	}

	// SaveProfile: complete → identity display_name synced + conditional cleared (at this tenant).
	full := map[string]any{"street": "1 Main St", "city": "Provincetown", "state": "MA", "zip": "02657"}
	merged, err := svc.SaveProfile(ctx, tid, identityID, map[string]any{"full_name": "Cap Ahab", "mailing_address": full})
	if err != nil {
		t.Fatalf("save complete: %v", err)
	}
	if merged["full_name"] != "Cap Ahab" {
		t.Fatalf("merged: %+v", merged)
	}
	var dn string
	if err := superPool.QueryRow(ctx, `SELECT display_name FROM identities WHERE id=$1`, identityID).Scan(&dn); err != nil {
		t.Fatalf("read identity display_name: %v", err)
	}
	if dn != "Cap Ahab" {
		t.Fatalf("identity display_name not synced: %q", dn)
	}
	// And the global profile values live on the identity.
	var pv string
	if err := superPool.QueryRow(ctx, `SELECT profile_values->>'full_name' FROM identities WHERE id=$1`, identityID).Scan(&pv); err != nil {
		t.Fatalf("read identity profile_values: %v", err)
	}
	if pv != "Cap Ahab" {
		t.Fatalf("global profile_values not stored on identity: %q", pv)
	}
	if conditionalCount(ctx, t, superPool, userID) != 0 {
		t.Fatalf("conditional permit should be cleared once profile is complete")
	}
}

func conditionalCount(ctx context.Context, t *testing.T, pool *pgxpool.Pool, userID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM permits WHERE holder_user_id=$1 AND conditional`, userID).Scan(&n); err != nil {
		t.Fatalf("count conditional: %v", err)
	}
	return n
}

// TestProfilePhoneIsTheAccountPhone proves the profile field "phone" and identities.phone are one
// value (issue #15): GetProfile returns the column, SaveProfile normalizes and writes the column
// and keeps the number out of profile_values, a bad number is refused, a blank number does not
// erase the phone, and a legacy text value still shows until it is replaced.
func TestProfilePhoneIsTheAccountPhone(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer superPool.Close()
	var tid, identityID uuid.UUID
	if err := superPool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ('profile-phone','Profile Phone') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (status,profile_values) VALUES ('active','{"phone":"call after 5"}') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'ph@p.test',true FROM i) SELECT id FROM i`).Scan(&identityID); err != nil {
		t.Fatal(err)
	}
	if _, err := superPool.Exec(ctx,
		`INSERT INTO users (tenant_id,identity_id,email,role,status) VALUES ($1,$2,'ph@p.test','user','active')`, tid, identityID); err != nil {
		t.Fatal(err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	svc := profile.NewService(db.NewStore(appPool))
	if err := svc.SeedDefaults(ctx, tid); err != nil {
		t.Fatal(err)
	}
	addr := map[string]any{"street": "1 Main St", "city": "Provincetown", "state": "MA", "zip": "02657"}
	base := func(phone string) map[string]any {
		return map[string]any{"full_name": "Cap Ahab", "mailing_address": addr, "phone": phone}
	}
	column := func() (phone *string, stored *string) {
		t.Helper()
		if err := superPool.QueryRow(ctx, `SELECT phone, profile_values->>'phone' FROM identities WHERE id=$1`, identityID).Scan(&phone, &stored); err != nil {
			t.Fatal(err)
		}
		return
	}

	// A legacy text value shows until it is replaced.
	got, err := svc.GetProfile(ctx, identityID)
	if err != nil || got["phone"] != "call after 5" {
		t.Fatalf("legacy value: %v %v", got["phone"], err)
	}

	// A bad number is refused and names the field.
	_, err = svc.SaveProfile(ctx, tid, identityID, base("555-0142"))
	if !errors.Is(err, profile.ErrBadRequest) || !strings.Contains(err.Error(), "Phone") {
		t.Fatalf("want ErrBadRequest naming Phone, got %v", err)
	}
	if p, _ := column(); p != nil {
		t.Fatalf("a refused save must not write the column: %v", *p)
	}

	// A good number goes to the column, not to profile_values.
	merged, err := svc.SaveProfile(ctx, tid, identityID, base("508 555 0142"))
	if err != nil {
		t.Fatal(err)
	}
	if merged["phone"] != "+15085550142" {
		t.Fatalf("merged phone: %v", merged["phone"])
	}
	if p, s := column(); p == nil || *p != "+15085550142" || s != nil {
		t.Fatalf("column %v, stored key %v", p, s)
	}
	got, err = svc.GetProfile(ctx, identityID)
	if err != nil || got["phone"] != "+15085550142" {
		t.Fatalf("GetProfile: %v %v", got["phone"], err)
	}
	_, vals, err := svc.GetProfileForUser(ctx, tid, identityID)
	if err != nil || vals["phone"] != "+15085550142" {
		t.Fatalf("GetProfileForUser: %v %v", vals["phone"], err)
	}

	// A blank phone does not erase the phone.
	if _, err := svc.SaveProfile(ctx, tid, identityID, base("")); err != nil {
		t.Fatal(err)
	}
	if p, _ := column(); p == nil || *p != "+15085550142" {
		t.Fatalf("a blank phone must not erase: %v", p)
	}
	// A new number replaces it.
	if _, err := svc.SaveProfile(ctx, tid, identityID, base("(617) 555-0100")); err != nil {
		t.Fatal(err)
	}
	if p, _ := column(); p == nil || *p != "+16175550100" {
		t.Fatalf("replace: %v", p)
	}
}
