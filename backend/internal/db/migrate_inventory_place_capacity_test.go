package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventoryPlaceCapacityMigration proves 0115: every existing unit holds one permit
// (capacity 1), a permit type that sells places takes its quantity from them, and the trigger
// keeps the limit of each place (1, a number, or none) where the unique index kept one permit.
// The down migration refuses while a place holds two active permits, then puts the index back.
func TestInventoryPlaceCapacityMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)

	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(114); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 114: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()
	must := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	var tid, holder, glID, fixedType, plainType uuid.UUID
	must("tenant", pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('cap115','cap115') RETURNING id`).Scan(&tid))
	must("holder", pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (email) VALUES ('cap115@x.test') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, role) SELECT $1, i.id, 'user' FROM i RETURNING id`, tid).Scan(&holder))
	must("gl code", pool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, 'G115') RETURNING id`, tid).Scan(&glID))
	must("inventory type", pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, gl_code_id, price_cents, spatial_mode, capacity_mode, capacity)
		VALUES ($1, 'Rack', 'rack', $2, 0, 'inventory', 'fixed', 3) RETURNING id`, tid, glID).Scan(&fixedType))
	must("plain type", pool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, gl_code_id, price_cents, spatial_mode, capacity_mode, capacity)
		VALUES ($1, 'Sticker', 'sticker', $2, 0, 'none', 'fixed', 3) RETURNING id`, tid, glID).Scan(&plainType))
	root, unit := uuid.New(), uuid.New()
	_, err = pool.Exec(ctx, `INSERT INTO inventory_nodes (id, tenant_id, root_id, path, kind, name) VALUES ($1,$2,$1,ARRAY[$1]::uuid[],'group','Racks')`, root, tid)
	must("root", err)
	_, err = pool.Exec(ctx, `INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name) VALUES ($1,$2,$3,$3,ARRAY[$3,$1]::uuid[],'unit','Slot 1')`, unit, tid, root)
	must("unit", err)
	permit := func(status string) (uuid.UUID, error) {
		var id uuid.UUID
		err := pool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status, inventory_unit_id)
			VALUES ($1, $2, $3, '', $4, $5) RETURNING id`, tid, fixedType, holder, status, unit).Scan(&id)
		return id, err
	}
	first, err := permit("active")
	must("first permit", err)

	must("0115 up", m.Steps(1))

	// Existing units hold one permit. The type that sells places reads its quantity from them;
	// a type with no place keeps its own quantity.
	var capacity *int
	must("capacity", pool.QueryRow(ctx, `SELECT capacity FROM inventory_nodes WHERE id = $1`, unit).Scan(&capacity))
	if capacity == nil || *capacity != 1 {
		t.Fatalf("capacity of an existing unit = %v, want 1", capacity)
	}
	modeOf := func(id uuid.UUID) (mode string, n int) {
		must("type", pool.QueryRow(ctx, `SELECT capacity_mode, capacity FROM permit_types WHERE id = $1`, id).Scan(&mode, &n))
		return
	}
	if mode, n := modeOf(fixedType); mode != "inventory" || n != 0 {
		t.Fatalf("inventory type = %s/%d, want inventory/0", mode, n)
	}
	if mode, n := modeOf(plainType); mode != "fixed" || n != 3 {
		t.Fatalf("type with no place = %s/%d, want fixed/3", mode, n)
	}

	full := func(err error) bool {
		return pgerr.IsUniqueViolation(err) && pgerr.IsConstraint(err, "permits_active_unit_key")
	}
	// One permit: a second active permit is refused, under the name of the old index.
	if _, err := permit("active"); !full(err) {
		t.Fatalf("second active permit on a place of 1: err = %v, want the capacity refusal", err)
	}
	// A permit that is not active takes no room, and cannot become active on a full place.
	waiting, err := permit("expired")
	must("expired permit", err)
	if _, err := pool.Exec(ctx, `UPDATE permits SET status = 'active' WHERE id = $1`, waiting); !full(err) {
		t.Fatalf("activate a permit on a full place: err = %v, want the capacity refusal", err)
	}
	// An update of the permit that holds the place does not count itself.
	_, err = pool.Exec(ctx, `UPDATE permits SET status = 'active', permit_number = 'A' WHERE id = $1`, first)
	must("update the holder permit", err)

	// A limit of 2: one more, then refused. No limit: any number.
	if _, err := pool.Exec(ctx, `UPDATE inventory_nodes SET capacity = 0 WHERE id = $1`, unit); !pgerr.IsConstraint(err, "inventory_nodes_capacity_check") {
		t.Fatalf("capacity 0: err = %v, want the check", err)
	}
	_, err = pool.Exec(ctx, `UPDATE inventory_nodes SET capacity = 2 WHERE id = $1`, unit)
	must("capacity 2", err)
	_, err = pool.Exec(ctx, `UPDATE permits SET status = 'active' WHERE id = $1`, waiting)
	must("second permit on a place of 2", err)
	if _, err := permit("active"); !full(err) {
		t.Fatalf("third active permit on a place of 2: err = %v, want the capacity refusal", err)
	}
	_, err = pool.Exec(ctx, `UPDATE inventory_nodes SET capacity = NULL WHERE id = $1`, unit)
	must("no limit", err)
	third, err := permit("active")
	must("third permit on a place with no limit", err)

	// Down refuses while the place holds more than one active permit.
	if err := m.Steps(-1); err == nil || !strings.Contains(err.Error(), "more than one active permit") {
		t.Fatalf("0115 down with a shared place: err = %v, want the refusal", err)
	}
	// A failed migration leaves the version dirty: set it back, end the extra permits, go down.
	must("force 115", m.Force(115))
	_, err = pool.Exec(ctx, `UPDATE permits SET status = 'revoked' WHERE id = ANY($1)`, []uuid.UUID{waiting, third})
	must("end the extra permits", err)
	must("0115 down", m.Steps(-1))

	var hasCol, hasTrigger, hasIndex bool
	must("lookup", pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='inventory_nodes' AND column_name='capacity'),
		        EXISTS(SELECT 1 FROM pg_trigger WHERE tgname = 'permits_unit_capacity'),
		        EXISTS(SELECT 1 FROM pg_indexes WHERE indexname = 'permits_active_unit_key')`).Scan(&hasCol, &hasTrigger, &hasIndex))
	if hasCol || hasTrigger || !hasIndex {
		t.Fatalf("after 0115 down: column %v, trigger %v, unique index %v; want false, false, true", hasCol, hasTrigger, hasIndex)
	}
	if _, err := permit("active"); !pgerr.IsUniqueViolation(err) {
		t.Fatalf("after down, a second active permit: err = %v, want the unique index", err)
	}
	must("0115 up again", m.Steps(1))
}
