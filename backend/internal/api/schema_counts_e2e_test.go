package api_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// seedSchemaCounts adds, in one town, `copies` records of each kind that the Schema page counts,
// and one record of each kind that it must leave out (removed, expired, paid, a system message).
func seedSchemaCounts(t *testing.T, e *mapEnv, tid, holder, permitType uuid.UUID, copies int) {
	t.Helper()
	const point = `ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326)`
	const area = `ST_MakeEnvelope(-70.19, 42.04, -70.18, 42.05, 4326)`
	seed := func(name, sql string, args ...any) {
		t.Helper()
		if _, err := e.superPool.Exec(context.Background(), sql, args...); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	// n is the number of the copy. Copy 0 is the record to leave out, where the kind has one.
	seed("organizations", `
		WITH o AS (INSERT INTO organizations (legal_name, normalized_name, entity_kind)
			SELECT 'Boat Club ' || n, 'boat club ' || n, 'nonprofit' FROM generate_series(0, $2::int) n RETURNING id, legal_name)
		INSERT INTO organization_town_records (tenant_id, organization_id, status)
		SELECT $1, id, CASE WHEN legal_name = 'Boat Club 0' THEN 'deactivated' ELSE 'active' END FROM o`, tid, copies)
	seed("moorings", `INSERT INTO moorings (tenant_id, label, geom, removed_at)
		SELECT $1, 'SC-' || n, `+point+`, CASE WHEN n = 0 THEN now() END FROM generate_series(0, $2::int) n`, tid, copies)
	seed("mooring fields", `INSERT INTO mooring_fields (tenant_id, name, geom, removed_at)
		SELECT $1, 'Field ' || n, `+area+`, CASE WHEN n = 0 THEN now() END FROM generate_series(0, $2::int) n`, tid, copies)
	seed("restricted areas", `INSERT INTO restricted_areas (tenant_id, name, geom, removed_at)
		SELECT $1, 'Area ' || n, `+area+`, CASE WHEN n = 0 THEN now() END FROM generate_series(0, $2::int) n`, tid, copies)
	seed("patons", `INSERT INTO patons (tenant_id, aid_name, permitted_point, removed_at)
		SELECT $1, 'Aid ' || n, `+point+`, CASE WHEN n = 0 THEN now() END FROM generate_series(0, $2::int) n`, tid, copies)
	seed("vessel types", `INSERT INTO vessel_types (tenant_id, name, slug, removed_at)
		SELECT $1, 'Type ' || n, 'sc-type-' || n, CASE WHEN n = 0 THEN now() END FROM generate_series(0, $2::int) n`, tid, copies)
	seed("products", `INSERT INTO products (tenant_id, name, price_cents, gl_code_id, removed_at)
		SELECT $1, 'Ice ' || n, 500, (SELECT id FROM gl_codes WHERE tenant_id = $1 LIMIT 1), CASE WHEN n = 0 THEN now() END
		FROM generate_series(0, $2::int) n`, tid, copies)
	// Vessel 0 has no link to the town.
	seed("vessels", `
		WITH v AS (INSERT INTO vessels (origin_tenant_id, vessel_type_id, name, length_ft)
			SELECT $1, (SELECT id FROM vessel_types WHERE tenant_id = $1 AND slug = 'sc-type-1'), 'SC ' || n, 20
			FROM generate_series(0, $2::int) n RETURNING id, name)
		INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) SELECT $1, id FROM v WHERE name <> 'SC 0'`, tid, copies)
	for i, status := range []string{"granted", "under_review", "waitlisted"} {
		seed("applications "+status, `INSERT INTO permit_applications (tenant_id, application_number, permit_type_id, user_id, status)
			SELECT $1, 9000 + $5::int * 100 + n, $2, $3, $4 FROM generate_series(1, $6::int) n`, tid, permitType, holder, status, i, copies)
	}
	seed("permits", `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, status, application_id)
		SELECT $1, $2, $3, CASE WHEN n = 0 THEN 'expired' ELSE 'active' END,
			(SELECT id FROM permit_applications WHERE tenant_id = $1 AND application_number = 9000 + n)
		FROM generate_series(0, $4::int) n`, tid, permitType, holder, copies)
	seed("sales", `INSERT INTO sales (tenant_id, holder_user_id, settlement, total_cents)
		SELECT $1, $2, 'account', 500 FROM generate_series(1, $3::int)`, tid, holder, copies)
	seed("invoices", `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		SELECT $1, $2, 9000 + n, CASE WHEN n = 0 THEN 'void' ELSE 'open' END FROM generate_series(0, $3::int) n`, tid, holder, copies)
	seed("charges", `INSERT INTO charges (tenant_id, holder_user_id, kind, description, amount_cents, gl_code, status)
		SELECT $1, $2, 'manual', 'Fee', 500, '4000', CASE WHEN n = 0 THEN 'paid' ELSE 'owed' END FROM generate_series(0, $3::int) n`, tid, holder, copies)
	seed("payments", `INSERT INTO payments (tenant_id, holder_user_id, method, amount_cents, status)
		SELECT $1, $2, 'cash', 500, CASE WHEN n = 0 THEN 'failed' ELSE 'succeeded' END FROM generate_series(0, $3::int) n`, tid, holder, copies)
	seed("inspections", `INSERT INTO mooring_inspections (tenant_id, mooring_id, inspected_at, inspector_name, result)
		SELECT $1, (SELECT id FROM moorings WHERE tenant_id = $1 AND label = 'SC-1'), now(), 'Diver', 'pass' FROM generate_series(1, $2::int)`, tid, copies)
	seed("log entries", `INSERT INTO log_entries (tenant_id, note) SELECT $1, 'Note ' || n FROM generate_series(0, $2::int) n`, tid, copies)
	seed("corrected log entry", `UPDATE log_entries SET superseded_at = now(),
			superseded_by_id = (SELECT id FROM log_entries WHERE tenant_id = $1 AND note = 'Note 1')
		WHERE tenant_id = $1 AND note = 'Note 0'`, tid)
	seed("messages", `
		WITH th AS (INSERT INTO person_threads (tenant_id, user_id) VALUES ($1, $2) RETURNING id)
		INSERT INTO person_messages (tenant_id, thread_id, author_role, body)
		SELECT $1, th.id, CASE WHEN n = 0 THEN 'system' ELSE 'person' END, 'Hello' FROM th, generate_series(0, $3::int) n`, tid, holder, copies)
	seed("notices", `INSERT INTO broadcasts (tenant_id, sender_email, subject, body, channels)
		SELECT $1, 'boss@town.test', 'Storm', 'Check your lines.', '{email}' FROM generate_series(1, $2::int)`, tid, copies)
}

// The counts belong to the authority in the address, leave out what the list pages leave out, and
// equal the numbers that the list pages show.
func TestSchemaCounts(t *testing.T) {
	e := setupMapAPI(t)
	glou := gh151SeedGlouTenant(t, e)
	admin := gh151Login(t, e, "ptown", e.adminEmail, e.adminPass)
	holder, _ := seedApiMember(t, e, e.tenantID, "holder-counts@ptown.test", "Pat Holder", "user")
	glouHolder, _ := seedApiMember(t, e, glou.tenantID, "holder-counts@glou.test", "Glou Holder", "user")
	var permitType uuid.UUID
	if err := e.superPool.QueryRow(context.Background(), `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, e.tenantID).Scan(&permitType); err != nil {
		t.Fatal(err)
	}

	read := func(c *client) (out api.SchemaCounts) {
		t.Helper()
		decodeStatus(t, c.get("/api/v1/admin/schema/counts"), http.StatusOK, &out)
		return out
	}
	root := gh151Login(t, e, "", schemaRootEmail(t, e), "testpassword12")
	readPlatform := func() (out api.PlatformSchemaCounts) {
		t.Helper()
		decodeStatus(t, root.get("/api/v1/admin/platform/schema/counts"), http.StatusOK, &out)
		return out
	}
	ptownBefore, glouBefore, platformBefore := read(admin), read(glou.adminClient), readPlatform()
	seedSchemaCounts(t, e, e.tenantID, holder, permitType, 2)
	seedSchemaCounts(t, e, glou.tenantID, glouHolder, glou.permitTypeID, 3)

	// Every kind grows by the number of copies. Areas have two tables. People do not change.
	grown := func(c api.SchemaCounts, n int) api.SchemaCounts {
		for _, count := range []*int{
			&c.Organizations, &c.Moorings, &c.Vessels, &c.Patons, &c.VesselTypes, &c.Products, &c.ApplicationsInReview,
			&c.WaitlistPlaces, &c.ActivePermits, &c.Sales, &c.ChargesOwed, &c.OpenInvoices, &c.Payments, &c.Inspections,
			&c.LogEntries, &c.Messages, &c.Notices,
		} {
			*count += n
		}
		c.Areas += 2 * n
		return c
	}
	ptown := read(admin)
	if want := grown(ptownBefore, 2); ptown != want {
		t.Errorf("ptown counts\n got %+v\nwant %+v", ptown, want)
	}
	if got, want := read(glou.adminClient), grown(glouBefore, 3); got != want {
		t.Errorf("glou counts\n got %+v\nwant %+v", got, want)
	}
	// The platform has the records of both towns. seedSchemaCounts also adds one vessel to each town
	// that no town uses: the platform counts it. The organization that one town turned off stays.
	platform := readPlatform()
	want := platformBefore
	for _, count := range []*int{
		&want.Moorings, &want.Patons, &want.VesselTypes, &want.Products, &want.ApplicationsInReview, &want.WaitlistPlaces,
		&want.ActivePermits, &want.Sales, &want.ChargesOwed, &want.OpenInvoices, &want.Payments, &want.Inspections,
		&want.LogEntries, &want.Messages, &want.Notices,
	} {
		*count += 5
	}
	want.Areas += 10
	want.Vessels += 7
	want.Organizations += 7
	if platform != want {
		t.Errorf("platform counts\n got %+v\nwant %+v", platform, want)
	}
	if platform.Authorities != 2 || platform.Superusers == 0 || platform.Admins != ptown.Admins+glouBefore.Admins ||
		platform.Customers != ptown.Customers+glouBefore.Customers || platform.PermitTypes != ptown.PermitTypes+glouBefore.PermitTypes {
		t.Errorf("platform %+v, ptown %+v, glou %+v", platform, ptown, glouBefore)
	}

	if ptown.People != ptown.Admins+ptown.Customers || ptown.Admins == 0 || ptown.Customers == 0 {
		t.Errorf("people %d, admins %d, customers %d", ptown.People, ptown.Admins, ptown.Customers)
	}

	for _, list := range []struct {
		path, view string
		count      int
	}{
		{"people/directory?", "all", ptown.People},
		{"people/directory?account=staff&", "all", ptown.Admins},
		{"vessels/directory?", "all", ptown.Vessels},
		{"moorings/directory?", "all", ptown.Moorings},
		{"areas/directory?", "all", ptown.Areas},
		{"permits/directory?", "active", ptown.ActivePermits},
		{"permits/directory?stage=in_review&", "all", ptown.ApplicationsInReview},
		{"waitlist/directory?", "all", ptown.WaitlistPlaces},
	} {
		var page struct {
			Meta struct {
				ViewCounts map[string]int `json:"viewCounts"`
			} `json:"meta"`
		}
		decodeStatus(t, admin.get("/api/v1/admin/"+list.path+"pageSize=25"), http.StatusOK, &page)
		if got, ok := page.Meta.ViewCounts[list.view]; !ok || got != list.count {
			t.Errorf("%s shows %v, the Schema page shows %d", list.path, page.Meta.ViewCounts, list.count)
		}
	}
	for path, count := range map[string]int{"patons": ptown.Patons, "products": ptown.Products, "permit-types": ptown.PermitTypes} {
		var rows []map[string]any
		decodeStatus(t, admin.get("/api/v1/admin/"+path), http.StatusOK, &rows)
		if len(rows) != count {
			t.Errorf("%s lists %d, the Schema page shows %d", path, len(rows), count)
		}
	}
	var catalog api.AdminVesselTypeCatalog
	decodeStatus(t, admin.get("/api/v1/admin/vessel-types"), http.StatusOK, &catalog)
	if len(catalog.Types) != ptown.VesselTypes {
		t.Errorf("vessel-types lists %d, the Schema page shows %d", len(catalog.Types), ptown.VesselTypes)
	}
}

// schemaRootEmail adds a Superuser and returns the address.
func schemaRootEmail(t *testing.T, e *mapEnv) string {
	t.Helper()
	const email = "root-counts@harbor.test"
	hash, err := auth.Hash("testpassword12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(context.Background(), `
		WITH i AS (INSERT INTO identities (password_hash, display_name, is_platform_admin, status) VALUES ($1, 'Root', true, 'active') RETURNING id)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, $2, true, now() FROM i`, hash, email); err != nil {
		t.Fatal(err)
	}
	return email
}

func TestSchemaCountsNeedsAdmin(t *testing.T) {
	e := setupMapAPI(t)
	expectStatus(t, e.anon(t, "ptown").get("/api/v1/admin/schema/counts"), http.StatusUnauthorized, "a visitor")
	seedApiMember(t, e, e.tenantID, "plain-counts@ptown.test", "Plain Customer", "user")
	customer := gh151Login(t, e, "ptown", "plain-counts@ptown.test", "testpassword12")
	expectStatus(t, customer.get("/api/v1/admin/schema/counts"), http.StatusForbidden, "a customer")
	admin := gh151Login(t, e, "ptown", e.adminEmail, e.adminPass)
	expectStatus(t, admin.get("/api/v1/admin/platform/schema/counts"), http.StatusForbidden, "a town admin, for the platform")
	expectStatus(t, e.anon(t, "").get("/api/v1/admin/platform/schema/counts"), http.StatusUnauthorized, "a visitor, for the platform")
}
