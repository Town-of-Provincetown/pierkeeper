package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventorySlugsMigration proves 0081 adds inventory_nodes.slug, backfills every root
// from its name with the -2 dedupe (two "Kayak racks" give kayak-racks and kayak-racks-2),
// leaves groups and units at ”, and adds the partial unique index. The down migration drops
// both.
func TestInventorySlugsMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(80); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 80: %v", err)
	}

	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	tenant := func(slug string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1,$1) RETURNING id`, slug).Scan(&id); err != nil {
			t.Fatalf("tenant %s: %v", slug, err)
		}
		return id
	}
	t1, t2 := tenant("slugs81a"), tenant("slugs81b")

	base := time.Now().Add(-time.Hour)
	root := func(tid uuid.UUID, name string, age int) uuid.UUID {
		id := uuid.New()
		if _, err := pool.Exec(ctx,
			`INSERT INTO inventory_nodes (id, tenant_id, root_id, path, kind, name, created_at)
			 VALUES ($1,$2,$1,ARRAY[$1]::uuid[],'group',$3,$4)`,
			id, tid, name, base.Add(time.Duration(age)*time.Minute)); err != nil {
			t.Fatalf("root: %v", err)
		}
		return id
	}
	first := root(t1, "Kayak racks", 0)
	second := root(t1, "Kayak  Racks!", 1)
	symbols := root(t1, "!!!", 2)
	other := root(t2, "Kayak racks", 0)
	unitID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name)
		 VALUES ($1,$2,$3,$3,ARRAY[$3,$1]::uuid[],'unit','Slot 1')`, unitID, t1, first); err != nil {
		t.Fatalf("unit: %v", err)
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("0081 up: %v", err)
	}
	slugOf := func(id uuid.UUID) string {
		var s string
		if err := pool.QueryRow(ctx, `SELECT slug FROM inventory_nodes WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatalf("slug of %s: %v", id, err)
		}
		return s
	}
	for _, c := range []struct {
		id   uuid.UUID
		want string
	}{{first, "kayak-racks"}, {second, "kayak-racks-2"}, {symbols, "inventory"}, {other, "kayak-racks"}, {unitID, ""}} {
		if got := slugOf(c.id); got != c.want {
			t.Errorf("slug = %q, want %q", got, c.want)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE inventory_nodes SET slug = 'kayak-racks' WHERE id = $1`, second); !pgerr.IsConstraint(err, "inventory_nodes_tenant_slug_key") {
		t.Fatalf("a repeated slug in one municipality: err = %v, want the unique index", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("0081 down: %v", err)
	}
	var hasCol, hasIdx bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='inventory_nodes' AND column_name='slug'),
		        EXISTS(SELECT 1 FROM pg_indexes WHERE indexname = 'inventory_nodes_tenant_slug_key')`).Scan(&hasCol, &hasIdx); err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if hasCol || hasIdx {
		t.Fatalf("after 0081 down: column %v, index %v; want neither", hasCol, hasIdx)
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0081 up again: %v", err)
	}
}
