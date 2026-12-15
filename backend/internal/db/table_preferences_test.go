package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0168IdentityTablePreferences checks migration 0168 up, constraints, cascades,
// down (preserving identities.admin_navigation_order), and re-up.
func TestMigration0168IdentityTablePreferences(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(167); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("migrate to 167: %v", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer pool.Close()

	id := uuid.New()
	tenantID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO identities (id, display_name, admin_navigation_order) VALUES ($1, 'Prefs 0168', ARRAY['users', 'vessels'])`,
		id,
	); err != nil {
		t.Fatalf("seed identity: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, slug, name) VALUES ($1, 'tp-0168', 'TP 0168')`,
		tenantID,
	); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}

	if err := m.Migrate(168); err != nil {
		t.Fatalf("migrate 0168 up: %v", err)
	}

	// Existing identities.admin_navigation_order must remain intact.
	var navOrder []string
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE id = $1`, id).Scan(&navOrder); err != nil {
		t.Fatalf("read admin_navigation_order after up: %v", err)
	}
	if len(navOrder) != 2 || navOrder[0] != "users" || navOrder[1] != "vessels" {
		t.Fatalf("admin_navigation_order altered on up: %v", navOrder)
	}

	exec := func(sql string, args ...any) error {
		_, err := pool.Exec(ctx, sql, args...)
		return err
	}

	// Constraint checks: list_key length, schema_version >= 1, object jsonb, and 16 KiB limit.
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, '', '{}'::jsonb)`, id); err == nil {
		t.Fatal("empty list_key was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, $2, '{}'::jsonb)`, id, strings.Repeat("a", 65)); err == nil {
		t.Fatal("65-char list_key was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, schema_version, preferences) VALUES ($1, 'people', 0, '{}'::jsonb)`, id); err == nil {
		t.Fatal("schema_version = 0 was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, 'people', '[]'::jsonb)`, id); err == nil {
		t.Fatal("non-object jsonb array was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, 'people', '"text"'::jsonb)`, id); err == nil {
		t.Fatal("non-object jsonb string was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, 'people', 'null'::jsonb)`, id); err == nil {
		t.Fatal("non-object jsonb null was accepted")
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, $2, '{}'::jsonb)`, id, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("64-char list_key was rejected: %v", err)
	}
	if err := exec(`DELETE FROM identity_table_preferences WHERE identity_id = $1 AND list_key = $2`, id, strings.Repeat("a", 64)); err != nil {
		t.Fatalf("delete 64-char list_key row: %v", err)
	}
	oversized := fmt.Sprintf(`{"pad":%q}`, strings.Repeat("x", 16385))
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, preferences) VALUES ($1, 'people', $2::jsonb)`, id, oversized); err == nil {
		t.Fatal("preferences exceeding 16384 bytes were accepted")
	}

	// Valid platform (tenant_id IS NULL) and tenant rows, plus generated scope_key values.
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, tenant_id, schema_version, preferences) VALUES ($1, 'people', NULL, 1, '{"density":"compact"}'::jsonb)`, id); err != nil {
		t.Fatalf("insert platform row: %v", err)
	}
	if err := exec(`INSERT INTO identity_table_preferences (identity_id, list_key, tenant_id, schema_version, preferences) VALUES ($1, 'people', $2, 2, '{"density":"comfortable"}'::jsonb)`, id, tenantID); err != nil {
		t.Fatalf("insert tenant row: %v", err)
	}

	var platformScopeKey, tenantScopeKey uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT scope_key FROM identity_table_preferences WHERE identity_id = $1 AND list_key = 'people' AND tenant_id IS NULL`, id).Scan(&platformScopeKey); err != nil {
		t.Fatalf("read platform scope_key: %v", err)
	}
	if platformScopeKey != uuid.Nil {
		t.Fatalf("platform scope_key = %s, want %s", platformScopeKey, uuid.Nil)
	}
	if err := pool.QueryRow(ctx, `SELECT scope_key FROM identity_table_preferences WHERE identity_id = $1 AND list_key = 'people' AND tenant_id = $2`, id, tenantID).Scan(&tenantScopeKey); err != nil {
		t.Fatalf("read tenant scope_key: %v", err)
	}
	if tenantScopeKey != tenantID {
		t.Fatalf("tenant scope_key = %s, want %s", tenantScopeKey, tenantID)
	}

	// Deleting a tenant cascades only that tenant's row, leaving platform preferences intact.
	if err := exec(`DELETE FROM tenants WHERE id = $1`, tenantID); err != nil {
		t.Fatalf("delete tenant: %v", err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM identity_table_preferences WHERE identity_id = $1`, id).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("remaining rows after tenant delete = %d (err=%v), want 1", remaining, err)
	}

	// Deleting the identity cascades the remaining row.
	if err := exec(`DELETE FROM identities WHERE id = $1`, id); err != nil {
		t.Fatalf("delete identity: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM identity_table_preferences`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("rows left after identity delete = %d (err=%v), want 0", remaining, err)
	}

	// Re-seed an identity with admin_navigation_order and verify down migration preserves it.
	id2 := uuid.New()
	if err := exec(`INSERT INTO identities (id, display_name, admin_navigation_order) VALUES ($1, 'Keep Nav', ARRAY['permits'])`, id2); err != nil {
		t.Fatalf("seed id2: %v", err)
	}
	if err := m.Migrate(167); err != nil {
		t.Fatalf("migrate 0168 down: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('identity_table_preferences') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("after down, identity_table_preferences exists=%v err=%v", exists, err)
	}
	if err := pool.QueryRow(ctx, `SELECT admin_navigation_order FROM identities WHERE id = $1`, id2).Scan(&navOrder); err != nil {
		t.Fatalf("read admin_navigation_order after down: %v", err)
	}
	if len(navOrder) != 1 || navOrder[0] != "permits" {
		t.Fatalf("admin_navigation_order altered on down: %v", navOrder)
	}

	if err := m.Migrate(168); err != nil {
		t.Fatalf("migrate 0168 re-up: %v", err)
	}
}

// TestIdentityTablePreferencesStorage verifies sqlc queries via harbor_app: no preseeded rows,
// concurrent/independent upserts across list_keys and platform/tenant scopes, future
// schema_version >= 1 compatibility, and single-row DeleteIdentityTablePreference isolation.
func TestIdentityTablePreferencesStorage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)

	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatalf("super pool: %v", err)
	}
	defer superPool.Close()

	var idA, idB, tenantA, tenantB uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Identity A') RETURNING id`).Scan(&idA); err != nil {
		t.Fatalf("seed identity A: %v", err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO identities (display_name) VALUES ('Identity B') RETURNING id`).Scan(&idB); err != nil {
		t.Fatalf("seed identity B: %v", err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-a', 'Town A') RETURNING id`).Scan(&tenantA); err != nil {
		t.Fatalf("seed tenant A: %v", err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('town-b', 'Town B') RETURNING id`).Scan(&tenantB); err != nil {
		t.Fatalf("seed tenant B: %v", err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatalf("app pool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	nullTenant := pgtype.UUID{}
	pgTenantA := pgtype.UUID{Bytes: tenantA, Valid: true}
	pgTenantB := pgtype.UUID{Bytes: tenantB, Valid: true}

	// 1. Identities without saved preferences have no preseeded rows.
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		platRows, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   nullTenant,
		})
		if err != nil {
			return err
		}
		if len(platRows) != 0 {
			t.Fatalf("expected 0 preseeded platform rows for idA, got %d", len(platRows))
		}
		tenantRows, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   pgTenantA,
		})
		if err != nil {
			return err
		}
		if len(tenantRows) != 0 {
			t.Fatalf("expected 0 preseeded tenant rows for idA, got %d", len(tenantRows))
		}
		return nil
	}); err != nil {
		t.Fatalf("check empty preferences: %v", err)
	}

	// 2. Concurrent upserts across multiple list_keys and platform/tenant scopes never overwrite each other.
	type saveCase struct {
		name       string
		identityID uuid.UUID
		listKey    string
		tenantID   pgtype.UUID
		version    int32
		density    string
	}
	cases := []saveCase{
		{name: "idA-platform-accounts", identityID: idA, listKey: "platform-user-accounts", tenantID: nullTenant, version: 1, density: "compact"},
		{name: "idA-platform-people", identityID: idA, listKey: "people", tenantID: nullTenant, version: 1, density: "comfortable"},
		{name: "idA-tenantA-people", identityID: idA, listKey: "people", tenantID: pgTenantA, version: 1, density: "compact"},
		{name: "idA-tenantA-vessels", identityID: idA, listKey: "vessels", tenantID: pgTenantA, version: 1, density: "comfortable"},
		{name: "idA-tenantB-people", identityID: idA, listKey: "people", tenantID: pgTenantB, version: 1, density: "comfortable"},
		{name: "idB-tenantA-people", identityID: idB, listKey: "people", tenantID: pgTenantA, version: 1, density: "compact"},
	}

	var wg sync.WaitGroup
	errs := make(chan error, len(cases))
	for _, tc := range cases {
		wg.Add(1)
		go func(c saveCase) {
			defer wg.Done()
			payload, err := json.Marshal(map[string]any{
				"density": c.density,
				"tag":     c.name,
			})
			if err != nil {
				errs <- err
				return
			}
			err = store.WithTx(ctx, func(q *gen.Queries) error {
				row, err := q.UpsertIdentityTablePreference(ctx, gen.UpsertIdentityTablePreferenceParams{
					IdentityID:    c.identityID,
					ListKey:       c.listKey,
					SchemaVersion: c.version,
					Preferences:   payload,
					TenantID:      c.tenantID,
				})
				if err != nil {
					return err
				}
				wantScope := uuid.Nil
				if c.tenantID.Valid {
					wantScope = c.tenantID.Bytes
				}
				if row.ScopeKey != wantScope {
					return fmt.Errorf("%s: scope_key = %s, want %s", c.name, row.ScopeKey, wantScope)
				}
				return nil
			})
			if err != nil {
				errs <- fmt.Errorf("%s: %w", c.name, err)
			}
		}(tc)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Verify scope-isolated reads and deterministic list_key ordering.
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		platRows, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   nullTenant,
		})
		if err != nil {
			return err
		}
		if len(platRows) != 2 || platRows[0].ListKey != "people" || platRows[1].ListKey != "platform-user-accounts" {
			t.Fatalf("unexpected platform rows for idA: %+v", platRows)
		}
		for _, r := range platRows {
			if r.TenantID.Valid || r.ScopeKey != uuid.Nil {
				t.Fatalf("platform row has tenant scope: %+v", r)
			}
		}

		tARows, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   pgTenantA,
		})
		if err != nil {
			return err
		}
		if len(tARows) != 2 || tARows[0].ListKey != "people" || tARows[1].ListKey != "vessels" {
			t.Fatalf("unexpected tenantA rows for idA: %+v", tARows)
		}

		tBRows, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   pgTenantB,
		})
		if err != nil {
			return err
		}
		if len(tBRows) != 1 || tBRows[0].ListKey != "people" {
			t.Fatalf("unexpected tenantB rows for idA: %+v", tBRows)
		}

		// Verify each saved payload remained distinct.
		for _, c := range cases {
			got, err := q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
				IdentityID: c.identityID,
				ListKey:    c.listKey,
				TenantID:   c.tenantID,
			})
			if err != nil {
				return fmt.Errorf("get %s: %w", c.name, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(got.Preferences, &decoded); err != nil {
				return fmt.Errorf("unmarshal %s: %w", c.name, err)
			}
			if decoded["tag"] != c.name || decoded["density"] != c.density {
				return fmt.Errorf("row %s overwritten: got %v", c.name, decoded)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("verify concurrent upserts: %v", err)
	}

	// 3. Future schema_version >= 1 rows can be stored and read back cleanly without DB errors,
	// and updating one row leaves all sibling list_keys and scopes untouched.
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		v2Payload := []byte(`{"columns":{"order":["name","status"]},"density":"compact","v2Flag":true}`)
		upserted, err := q.UpsertIdentityTablePreference(ctx, gen.UpsertIdentityTablePreferenceParams{
			IdentityID:    idA,
			ListKey:       "future-list",
			SchemaVersion: 2,
			Preferences:   v2Payload,
			TenantID:      nullTenant,
		})
		if err != nil {
			return fmt.Errorf("upsert v2: %w", err)
		}
		if upserted.SchemaVersion != 2 {
			t.Fatalf("upserted schema_version = %d, want 2", upserted.SchemaVersion)
		}

		got, err := q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
			IdentityID: idA,
			ListKey:    "future-list",
			TenantID:   nullTenant,
		})
		if err != nil {
			return fmt.Errorf("get v2: %w", err)
		}
		if got.SchemaVersion != 2 {
			t.Fatalf("read schema_version = %d, want 2", got.SchemaVersion)
		}

		listed, err := q.ListIdentityTablePreferences(ctx, gen.ListIdentityTablePreferencesParams{
			IdentityID: idA,
			TenantID:   nullTenant,
		})
		if err != nil {
			return fmt.Errorf("list with v2: %w", err)
		}
		if len(listed) != 3 {
			t.Fatalf("expected 3 platform rows including v2 row, got %d", len(listed))
		}
		return nil
	}); err != nil {
		t.Fatalf("future schema_version test: %v", err)
	}

	// 4. Concurrent in-place ON CONFLICT DO UPDATE via harbor_app updates only targeted rows.
	updateCases := []saveCase{
		{name: "idA-platform-accounts-v2", identityID: idA, listKey: "platform-user-accounts", tenantID: nullTenant, version: 1, density: "comfortable"},
		{name: "idA-tenantA-people-v2", identityID: idA, listKey: "people", tenantID: pgTenantA, version: 2, density: "comfortable"},
	}
	var updateWG sync.WaitGroup
	updateErrs := make(chan error, len(updateCases))
	for _, tc := range updateCases {
		updateWG.Add(1)
		go func(c saveCase) {
			defer updateWG.Done()
			payload, err := json.Marshal(map[string]any{
				"density": c.density,
				"tag":     c.name,
			})
			if err != nil {
				updateErrs <- err
				return
			}
			if err := store.WithTx(ctx, func(q *gen.Queries) error {
				row, err := q.UpsertIdentityTablePreference(ctx, gen.UpsertIdentityTablePreferenceParams{
					IdentityID:    c.identityID,
					ListKey:       c.listKey,
					SchemaVersion: c.version,
					Preferences:   payload,
					TenantID:      c.tenantID,
				})
				if err != nil {
					return err
				}
				if row.SchemaVersion != c.version {
					return fmt.Errorf("%s: schema_version = %d, want %d", c.name, row.SchemaVersion, c.version)
				}
				return nil
			}); err != nil {
				updateErrs <- fmt.Errorf("%s: %w", c.name, err)
			}
		}(tc)
	}
	updateWG.Wait()
	close(updateErrs)
	for err := range updateErrs {
		t.Fatal(err)
	}
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		for _, c := range updateCases {
			got, err := q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
				IdentityID: c.identityID,
				ListKey:    c.listKey,
				TenantID:   c.tenantID,
			})
			if err != nil {
				return fmt.Errorf("get updated %s: %w", c.name, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(got.Preferences, &decoded); err != nil {
				return fmt.Errorf("unmarshal updated %s: %w", c.name, err)
			}
			if decoded["tag"] != c.name || decoded["density"] != c.density || got.SchemaVersion != c.version {
				return fmt.Errorf("updated row %s mismatch: got %v version=%d", c.name, decoded, got.SchemaVersion)
			}
		}
		// Untouched sibling rows retain their original payloads.
		for _, untouched := range []saveCase{
			{name: "idA-platform-people", identityID: idA, listKey: "people", tenantID: nullTenant, density: "comfortable"},
			{name: "idA-tenantA-vessels", identityID: idA, listKey: "vessels", tenantID: pgTenantA, density: "comfortable"},
			{name: "idA-tenantB-people", identityID: idA, listKey: "people", tenantID: pgTenantB, density: "comfortable"},
			{name: "idB-tenantA-people", identityID: idB, listKey: "people", tenantID: pgTenantA, density: "compact"},
		} {
			got, err := q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
				IdentityID: untouched.identityID,
				ListKey:    untouched.listKey,
				TenantID:   untouched.tenantID,
			})
			if err != nil {
				return fmt.Errorf("get untouched %s: %w", untouched.name, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(got.Preferences, &decoded); err != nil {
				return err
			}
			if decoded["tag"] != untouched.name || decoded["density"] != untouched.density {
				return fmt.Errorf("untouched row %s mutated: %v", untouched.name, decoded)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("verify concurrent in-place updates: %v", err)
	}

	// 5. DeleteIdentityTablePreference removes only the targeted (identity_id, list_key, scope_key) row.
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		deleted, err := q.DeleteIdentityTablePreference(ctx, gen.DeleteIdentityTablePreferenceParams{
			IdentityID: idA,
			ListKey:    "people",
			TenantID:   pgTenantA,
		})
		if err != nil {
			return err
		}
		if deleted != 1 {
			t.Fatalf("deleted = %d, want 1", deleted)
		}

		// Idempotent repeat delete returns 0 rows.
		again, err := q.DeleteIdentityTablePreference(ctx, gen.DeleteIdentityTablePreferenceParams{
			IdentityID: idA,
			ListKey:    "people",
			TenantID:   pgTenantA,
		})
		if err != nil {
			return err
		}
		if again != 0 {
			t.Fatalf("repeat delete = %d, want 0", again)
		}

		// Deleted row is gone.
		_, err = q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
			IdentityID: idA,
			ListKey:    "people",
			TenantID:   pgTenantA,
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expected ErrNoRows for deleted row, got %v", err)
		}

		// Sibling list_key in same tenant, same list_key in platform & tenantB, and idB's row survive.
		for _, survivor := range []saveCase{
			{name: "idA-platform-people", identityID: idA, listKey: "people", tenantID: nullTenant},
			{name: "idA-tenantA-vessels", identityID: idA, listKey: "vessels", tenantID: pgTenantA},
			{name: "idA-tenantB-people", identityID: idA, listKey: "people", tenantID: pgTenantB},
			{name: "idB-tenantA-people", identityID: idB, listKey: "people", tenantID: pgTenantA},
		} {
			if _, err := q.GetIdentityTablePreference(ctx, gen.GetIdentityTablePreferenceParams{
				IdentityID: survivor.identityID,
				ListKey:    survivor.listKey,
				TenantID:   survivor.tenantID,
			}); err != nil {
				return fmt.Errorf("survivor %s missing after delete: %w", survivor.name, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("delete isolation test: %v", err)
	}
}
