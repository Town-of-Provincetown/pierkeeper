package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0061GLRegistry proves 0061 creates gl_codes (RLS forced), seeds it from the
// existing free-text permit_types.gl_code values, backfills gl_code_id NOT NULL, drops the
// text column — and that down restores the text column from the registry.
func TestMigration0061GLRegistry(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	// Land on 0060, seed a tenant + two permit types with free-text GL codes.
	if err := m.Migrate(60); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 60: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	var tid string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name) VALUES ('glm','GLM') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	for _, ins := range []string{
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code, billing_period, spatial_mode)
		 VALUES ($1,'Kayak rack','kayak',12000,'4200-KAYAK','annual','none')`,
		`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code, billing_period, spatial_mode)
		 VALUES ($1,'Dock','dock',5000,'4300-DOCK','annual','none')`,
	} {
		if _, err := pool.Exec(ctx, ins, tid); err != nil {
			t.Fatalf("seed permit type: %v", err)
		}
	}
	// A charge-only code (its permit type never existed / was renamed): the registry
	// seed must pick it up too, so reports can group every code ever billed to.
	var uid string
	if err := pool.QueryRow(ctx,
		`INSERT INTO identities (email, status) VALUES ('glm@example.com','active') RETURNING id`).Scan(&uid); err != nil {
		t.Fatalf("identity: %v", err)
	}
	var member string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role) VALUES ($1,$2,'glm@example.com','user') RETURNING id`,
		tid, uid).Scan(&member); err != nil {
		t.Fatalf("membership: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code)
		 VALUES ($1,$2,'permit_fee','Legacy fee',1000,'4900-LEGACY')`, tid, member); err != nil {
		t.Fatalf("charge: %v", err)
	}

	// Up to 0061.
	if err := m.Migrate(61); err != nil {
		t.Fatalf("migrate to 61: %v", err)
	}
	var relforce bool
	if err := pool.QueryRow(ctx,
		`SELECT relforcerowsecurity FROM pg_class WHERE relname='gl_codes'`).Scan(&relforce); err != nil {
		t.Fatalf("rls check: %v", err)
	}
	if !relforce {
		t.Fatal("gl_codes does not FORCE row level security")
	}
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM gl_codes WHERE tenant_id=$1 AND code IN ('4200-KAYAK','4300-DOCK','4900-LEGACY')`, tid).Scan(&n); err != nil {
		t.Fatalf("registry count: %v", err)
	}
	if n != 3 {
		t.Fatalf("expected 3 seeded registry rows (2 permit types + 1 charge-only), got %d", n)
	}
	var code string
	if err := pool.QueryRow(ctx,
		`SELECT g.code FROM permit_types pt JOIN gl_codes g ON g.id = pt.gl_code_id WHERE pt.slug='kayak'`).Scan(&code); err != nil {
		t.Fatalf("fk backfill: %v", err)
	}
	if code != "4200-KAYAK" {
		t.Fatalf("fk points at %q, want 4200-KAYAK", code)
	}
	var hasText bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='permit_types' AND column_name='gl_code')`).Scan(&hasText); err != nil {
		t.Fatalf("column check: %v", err)
	}
	if hasText {
		t.Fatal("permit_types.gl_code text column should be dropped after 0061 up")
	}

	// Down to 0060: text column restored from the registry, table gone.
	if err := m.Migrate(60); err != nil {
		t.Fatalf("migrate down to 60: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT gl_code FROM permit_types WHERE slug='dock'`).Scan(&code); err != nil {
		t.Fatalf("down restore: %v", err)
	}
	if code != "4300-DOCK" {
		t.Fatalf("down restored %q, want 4300-DOCK", code)
	}
}
