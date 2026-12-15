package db_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0134HarborPublicDetails checks that migration 0134 adds description,
// season, and vhf_channel to harbor_settings and rolls back cleanly.
func TestMigration0134HarborPublicDetails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(133); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 133: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	cols := []string{"description", "season", "vhf_channel"}
	for _, col := range cols {
		if columnExists(ctx, t, pool, "harbor_settings", col) {
			t.Fatalf("before 0134, harbor_settings.%s should not exist", col)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("step up 0134: %v", err)
	}
	for _, col := range cols {
		if !columnExists(ctx, t, pool, "harbor_settings", col) {
			t.Fatalf("after 0134 up, harbor_settings.%s is missing", col)
		}
		assertColumnDefault(ctx, t, pool, "harbor_settings", col, "''::text")
	}

	var tid string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug, name, primary_color, logo_url) VALUES ('mig134test','Mig134','#000000','') RETURNING id`).Scan(&tid); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	for _, tc := range []struct {
		name string
		sql  string
		val  string
	}{
		{"description > 400", `INSERT INTO harbor_settings (tenant_id, description) VALUES ($1, $2)`, strings.Repeat("a", 401)},
		{"season > 120", `INSERT INTO harbor_settings (tenant_id, season) VALUES ($1, $2)`, strings.Repeat("a", 121)},
		{"vhf_channel > 40", `INSERT INTO harbor_settings (tenant_id, vhf_channel) VALUES ($1, $2)`, strings.Repeat("a", 41)},
	} {
		if _, err := pool.Exec(ctx, tc.sql, tid, tc.val); err == nil {
			t.Fatalf("expected length check to reject %s", tc.name)
		}
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO harbor_settings (tenant_id, description, season, vhf_channel) VALUES ($1, $2, $3, $4)`,
		tid, "Town moorings in Main Harbor.", "Apr 15 - Nov 15", "12"); err != nil {
		t.Fatalf("insert valid harbor public details: %v", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("step down 0134: %v", err)
	}
	for _, col := range cols {
		if columnExists(ctx, t, pool, "harbor_settings", col) {
			t.Fatalf("after 0134 down, harbor_settings.%s still exists", col)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0134: %v", err)
	}
	for _, col := range cols {
		if !columnExists(ctx, t, pool, "harbor_settings", col) {
			t.Fatalf("after re-applying 0134, harbor_settings.%s is missing", col)
		}
	}
}
