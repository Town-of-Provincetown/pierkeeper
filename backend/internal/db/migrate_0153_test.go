package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0153Attachments verifies up, down, re-up, check constraints, and forced RLS
// tenant isolation for migration 0153.
func TestMigration0153Attachments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(152); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 152: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0153a', 'Town A'),
			($2, 't0153b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0153 up: %v", err)
	}

	var rls, forced bool
	if err := superPool.QueryRow(ctx, `
		SELECT relrowsecurity, relforcerowsecurity
		FROM pg_class WHERE relname = 'attachments'`).Scan(&rls, &forced); err != nil {
		t.Fatalf("check rls: %v", err)
	}
	if !rls || !forced {
		t.Fatalf("attachments rls=%v forced=%v, want true/true", rls, forced)
	}

	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `
		SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app role: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must lack superuser and BYPASSRLS (super=%v bypass=%v)", isSuper, bypassRLS)
	}

	entityID := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO attachments (tenant_id, entity_type, entity_id, scope, caption, storage_key, content_type, size_bytes)
		VALUES ($1, 'inventory_node', $2, 'group', 'Rack A', 'attachments/a/1.jpg', 'image/jpeg', 1234)`,
		tidA, entityID); err != nil {
		t.Fatalf("insert attachment: %v", err)
	}

	// Invalid scope must fail check constraint.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO attachments (tenant_id, entity_type, entity_id, scope, storage_key, content_type, size_bytes)
		VALUES ($1, 'inventory_node', $2, 'invalid', 'attachments/a/2.jpg', 'image/jpeg', 1234)`,
		tidA, entityID); err == nil {
		t.Fatal("expected check constraint error for invalid scope")
	}

	// Verify harbor_app RLS isolation between tidA and tidB.
	countFor := func(tid uuid.UUID) int {
		tx, err := superPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SET LOCAL ROLE harbor_app`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tid.String()); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM attachments WHERE entity_type = 'inventory_node' AND entity_id = $1`, entityID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if gotA, gotB := countFor(tidA), countFor(tidB); gotA != 1 || gotB != 0 {
		t.Fatalf("RLS isolation failed: countA=%d countB=%d", gotA, gotB)
	}

	// Down and re-up must succeed cleanly.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0153 down: %v", err)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0153 re-up: %v", err)
	}
}
