package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInventoryCodesMigration proves 0080 adds inventory_nodes.code with a partial unique
// index: a non-empty code is unique in a municipality, an empty code can repeat, and the
// same code can exist in two municipalities. The down migration drops both.
func TestInventoryCodesMigration(t *testing.T) {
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

	indexExists := func() bool {
		var ok bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_indexes WHERE indexname = 'inventory_nodes_tenant_code_key')`).Scan(&ok); err != nil {
			t.Fatalf("index lookup: %v", err)
		}
		return ok
	}
	if !indexExists() {
		t.Fatal("the index inventory_nodes_tenant_code_key is missing after 0080 up")
	}

	tenant := func(slug string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ($1,$1) RETURNING id`, slug).Scan(&id); err != nil {
			t.Fatalf("tenant %s: %v", slug, err)
		}
		return id
	}
	t1, t2 := tenant("codes80a"), tenant("codes80b")

	root := func(tid uuid.UUID) uuid.UUID {
		id := uuid.New()
		if _, err := pool.Exec(ctx,
			`INSERT INTO inventory_nodes (id, tenant_id, root_id, path, kind, name) VALUES ($1,$2,$1,ARRAY[$1]::uuid[],'group','Racks')`,
			id, tid); err != nil {
			t.Fatalf("root: %v", err)
		}
		return id
	}
	r1, r2 := root(t1), root(t2)

	unit := func(tid, rootID uuid.UUID, code string) error {
		id := uuid.New()
		_, err := pool.Exec(ctx,
			`INSERT INTO inventory_nodes (id, tenant_id, parent_id, root_id, path, kind, name, code)
			 VALUES ($1,$2,$3,$3,ARRAY[$3,$1]::uuid[],'unit',$4,$4)`,
			id, tid, rootID, code)
		return err
	}

	// The default is '' for a row inserted without a code.
	var def string
	if err := pool.QueryRow(ctx, `SELECT code FROM inventory_nodes WHERE id = $1`, r1).Scan(&def); err != nil || def != "" {
		t.Fatalf("default code = %q (err %v), want ''", def, err)
	}

	if err := unit(t1, r1, "097"); err != nil {
		t.Fatalf("first 097: %v", err)
	}
	if err := unit(t1, r1, "097"); !pgerr.IsConstraint(err, "inventory_nodes_tenant_code_key") {
		t.Fatalf("a second 097 in one municipality: err = %v, want the unique index", err)
	}
	if err := unit(t2, r2, "097"); err != nil {
		t.Fatalf("097 in another municipality: %v", err)
	}
	for i := range 3 {
		if err := unit(t1, r1, ""); err != nil {
			t.Fatalf("empty code #%d: %v", i, err)
		}
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("0080 down: %v", err)
	}
	if indexExists() {
		t.Fatal("the index is still there after 0080 down")
	}
	var hasCol bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='inventory_nodes' AND column_name='code')`).Scan(&hasCol); err != nil {
		t.Fatalf("column lookup: %v", err)
	}
	if hasCol {
		t.Fatal("inventory_nodes.code is still there after 0080 down")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0080 up again: %v", err)
	}
}
