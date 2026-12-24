package db_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0183VesselNumbers verifies that each vessel type gets the four numbers together and
// optional, that the other fields keep their order, and that the down migration takes the two new
// fields away.
func TestMigration0183VesselNumbers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(m.Migrate(prevMigrationBefore(t, 183)))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()

	var tenant uuid.UUID
	must(pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('t0183', 'Town') RETURNING id`).Scan(&tenant))
	addType := func(slug string, builtIn bool, fields ...[2]string) (id uuid.UUID) {
		t.Helper()
		must(pool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug, built_in) VALUES ($1, $2, $2, $3) RETURNING id`, tenant, slug, builtIn).Scan(&id))
		for i, f := range fields {
			_, err := pool.Exec(ctx, `INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, requirement, required_commercial_only, position, built_in)
				VALUES ($1, $2, $3, $3, 'text', $4, $5, $6, $7)`, tenant, id, f[0], f[1], f[1] != "optional", i, f[0] != "serial_number")
			must(err)
		}
		return id
	}
	power := addType("powerboat", true, [2]string{"beam_ft", "optional"}, [2]string{"registration_number", "required_to_submit"},
		[2]string{"hull_id", "optional"}, [2]string{"year", "optional"})
	kayak := addType("kayak", true, [2]string{"color", "optional"}, [2]string{"town_permit_number", "optional"})
	custom := addType("raft", false, [2]string{"serial_number", "required_to_approve"}, [2]string{"color", "required_to_submit"})
	empty := addType("empty", false)

	check := func(name string, id uuid.UUID, want ...string) {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT field_key || CASE WHEN requirement = 'optional' AND NOT required_commercial_only THEN '' ELSE '!' END
			FROM vessel_type_fields WHERE vessel_type_id = $1 ORDER BY position`, id)
		must(err)
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		must(err)
		if !slices.Equal(got, want) {
			t.Errorf("%s fields = %v, want %v", name, got, want)
		}
	}
	up := func() {
		t.Helper()
		must(m.Migrate(183))
		check("powerboat", power, "beam_ft", "documentation_number", "registration_number", "hull_id", "serial_number", "year")
		check("kayak", kayak, "color", "town_permit_number", "documentation_number", "registration_number", "hull_id", "serial_number")
		check("raft", custom, "documentation_number", "registration_number", "hull_id", "serial_number", "color!")
		check("empty", empty, "documentation_number", "registration_number", "hull_id", "serial_number")
	}
	up()
	var label string
	must(pool.QueryRow(ctx, `SELECT label FROM vessel_type_fields WHERE vessel_type_id = $1 AND field_key = 'registration_number'`, power).Scan(&label))
	if label != "State registration #" {
		t.Errorf("registration label = %q", label)
	}

	must(m.Migrate(prevMigrationBefore(t, 183)))
	check("powerboat after down", power, "beam_ft", "registration_number!", "hull_id", "year")
	up()
}
