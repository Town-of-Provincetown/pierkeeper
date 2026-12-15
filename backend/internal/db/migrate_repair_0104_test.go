package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestRepairSkipped0097And0098 reproduces staging on November 2, 2026: the database is at a
// later version, but the objects of 0097 and 0098 are missing (they were skipped). 0104 adds
// them back; on a complete database it changes nothing.
func TestRepairSkipped0097And0098(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	count := func(q string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	checks := `SELECT count(*) FROM pg_constraint WHERE conrelid = 'identities'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%failed_login_attempts%'`
	repaired := func(name string) {
		t.Helper()
		for _, c := range [][2]string{
			{"identities", "failed_login_attempts"}, {"identities", "login_window_started_at"}, {"identities", "login_locked_until"},
			{"permit_applications", "public_waitlist_details"}, {"permit_applications", "rejected_mooring_offers"},
		} {
			if n := count(`SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='` + c[0] + `' AND column_name='` + c[1] + `'`); n != 1 {
				t.Fatalf("%s: %s.%s missing", name, c[0], c[1])
			}
		}
		if n := count(`SELECT count(*) FROM pg_class WHERE relname='public_waitlist_settings' AND relrowsecurity AND relforcerowsecurity`); n != 1 {
			t.Fatalf("%s: public_waitlist_settings without forced RLS", name)
		}
		if n := count(`SELECT count(*) FROM pg_policies WHERE tablename='public_waitlist_settings' AND policyname='tenant_isolation'`); n != 1 {
			t.Fatalf("%s: %d tenant policies", name, n)
		}
		if n := count(checks); n != 1 {
			t.Fatalf("%s: %d checks on failed_login_attempts", name, n)
		}
		if n := count(`SELECT count(*) FROM information_schema.role_table_grants WHERE grantee='harbor_app' AND table_name='public_waitlist_settings' AND privilege_type='SELECT'`); n != 1 {
			t.Fatalf("%s: harbor_app cannot read public_waitlist_settings", name)
		}
	}
	repaired("complete database")

	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	// Remove what 0097 and 0098 added, as on staging, then run 0104 again. By number: newer
	// migrations come after 0104.
	if err := m.Migrate(103); err != nil {
		t.Fatalf("down to 0103: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		ALTER TABLE identities DROP COLUMN failed_login_attempts, DROP COLUMN login_window_started_at, DROP COLUMN login_locked_until;
		DROP TABLE public_waitlist_settings;
		ALTER TABLE permit_applications DROP COLUMN public_waitlist_details, DROP COLUMN rejected_mooring_offers`); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(104); err != nil {
		t.Fatalf("0104 up on the skipped database: %v", err)
	}
	repaired("database that skipped 0097 and 0098")
	// And again on the repaired database: still one of each.
	if err := m.Migrate(103); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(104); err != nil {
		t.Fatalf("0104 up twice: %v", err)
	}
	repaired("second run")
}
