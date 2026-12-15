package db_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func assertPgCodeConstraint(t *testing.T, err error, code, constraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error code %s constraint %s, got nil", code, constraint)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("got code=%q constraint=%q (%s), want code=%q constraint=%q",
			pgErr.Code, pgErr.ConstraintName, pgErr.Message, code, constraint)
	}
}

// TestMigration0176OrganizationsFoundation verifies migration 0176 up/down/re-up,
// existing record preservation, organizations and organization_town_records constraints,
// forced RLS isolation, cross-town lookup privacy, and email-less admin triggers.
func TestMigration0176OrganizationsFoundation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()

	if err := m.Migrate(175); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 175: %v", err)
	}

	superPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("superpool: %v", err)
	}
	defer superPool.Close()

	// Seed two towns, email and phone-only identities, users, a vessel, and an insurance policy before 0176.
	tidA := uuid.New()
	tidB := uuid.New()
	if _, err := superPool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name) VALUES
			($1, 't0176a', 'Town A'),
			($2, 't0176b', 'Town B')`, tidA, tidB); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	var identEmailID, identPhoneID, identMergeID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone, status) VALUES ('Alice Admin', '+15085550101', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'alice@t0176.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&identEmailID); err != nil {
		t.Fatalf("seed email identity: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identities (display_name, phone, status)
		VALUES ('Walter Phone', '+15085550102', 'active')
		RETURNING id`).Scan(&identPhoneID); err != nil {
		t.Fatalf("seed phone-only identity: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Merge Primary', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'primary@t0176.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&identMergeID); err != nil {
		t.Fatalf("seed merge primary identity: %v", err)
	}

	var userAdminA, userPhoneA, userCustB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'alice@t0176.test', 'admin', 'active')
		RETURNING id`, tidA, identEmailID).Scan(&userAdminA); err != nil {
		t.Fatalf("seed admin user A: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, role, status)
		VALUES ($1, $2, 'user', 'active')
		RETURNING id`, tidA, identPhoneID).Scan(&userPhoneA); err != nil {
		t.Fatalf("seed phone user A: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'alice@t0176.test', 'user', 'active')
		RETURNING id`, tidB, identEmailID).Scan(&userCustB); err != nil {
		t.Fatalf("seed customer user B: %v", err)
	}

	var typeA, policyA, vesselA uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional')
		RETURNING id`, tidA).Scan(&typeA); err != nil {
		t.Fatalf("seed vessel type: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO insurance_policies (identity_id, insured_name)
		VALUES ($1, 'Alice Admin')
		RETURNING id`, identEmailID).Scan(&policyA); err != nil {
		t.Fatalf("seed insurance policy: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, insurance_policy_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, $4, 'Sailboat', 'sailboat', 'S/V Heron', 28)
		RETURNING id`, tidA, identEmailID, policyA, typeA).Scan(&vesselA); err != nil {
		t.Fatalf("seed vessel: %v", err)
	}

	// Apply migration 0176 up.
	if err := m.Steps(1); err != nil {
		t.Fatalf("migrate 0176 up: %v", err)
	}

	// Existing rows stay intact.
	var keptIdent, keptUsers, keptVessels, keptPolicies int
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM identities WHERE id IN ($1, $2, $3)`, identEmailID, identPhoneID, identMergeID).Scan(&keptIdent); err != nil || keptIdent != 3 {
		t.Fatalf("identities preserved: count=%d err=%v", keptIdent, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id IN ($1, $2, $3)`, userAdminA, userPhoneA, userCustB).Scan(&keptUsers); err != nil || keptUsers != 3 {
		t.Fatalf("users preserved: count=%d err=%v", keptUsers, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id = $1`, vesselA).Scan(&keptVessels); err != nil || keptVessels != 1 {
		t.Fatalf("vessels preserved: count=%d err=%v", keptVessels, err)
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM insurance_policies WHERE id = $1`, policyA).Scan(&keptPolicies); err != nil || keptPolicies != 1 {
		t.Fatalf("insurance_policies preserved: count=%d err=%v", keptPolicies, err)
	}

	// Check RLS flags and harbor_app privileges.
	for _, want := range []struct {
		table  string
		rls    bool
		forced bool
	}{
		{"organizations", false, false},
		{"organization_town_records", true, true},
	} {
		var rls, forced bool
		if err := superPool.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = $1`, want.table).Scan(&rls, &forced); err != nil {
			t.Fatalf("check rls %s: %v", want.table, err)
		}
		if rls != want.rls || forced != want.forced {
			t.Fatalf("%s rls=%v forced=%v, want %v/%v", want.table, rls, forced, want.rls, want.forced)
		}
		var privCount int
		if err := superPool.QueryRow(ctx, `
			SELECT count(*) FROM information_schema.role_table_grants
			WHERE table_schema = 'public' AND table_name = $1 AND grantee = 'harbor_app'
			  AND privilege_type IN ('SELECT', 'INSERT', 'UPDATE', 'DELETE')`, want.table).Scan(&privCount); err != nil || privCount != 4 {
			t.Fatalf("%s harbor_app grants count=%d err=%v", want.table, privCount, err)
		}
	}
	var isSuper, bypassRLS bool
	if err := superPool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'harbor_app'`).Scan(&isSuper, &bypassRLS); err != nil {
		t.Fatalf("check harbor_app: %v", err)
	}
	if isSuper || bypassRLS {
		t.Fatalf("harbor_app must not have superuser or BYPASSRLS")
	}

	// Verify organizations CHECK constraints.
	badOrgs := []struct {
		name string
		sql  string
	}{
		{"blank_legal_name", `INSERT INTO organizations (legal_name, normalized_name, entity_kind) VALUES ('   ', 'x', 'llc')`},
		{"blank_normalized_name", `INSERT INTO organizations (legal_name, normalized_name, entity_kind) VALUES ('X', '   ', 'llc')`},
		{"bad_state_lowercase", `INSERT INTO organizations (legal_name, normalized_name, state, entity_kind) VALUES ('X', 'x', 'ma', 'llc')`},
		{"bad_state_long", `INSERT INTO organizations (legal_name, normalized_name, state, entity_kind) VALUES ('X', 'x', 'MASS', 'llc')`},
		{"bad_entity_kind", `INSERT INTO organizations (legal_name, normalized_name, entity_kind) VALUES ('X', 'x', 'partnership')`},
		{"bad_phone", `INSERT INTO organizations (legal_name, normalized_name, entity_kind, phone) VALUES ('X', 'x', 'llc', '5085550100')`},
		{"uppercase_contact_email", `INSERT INTO organizations (legal_name, normalized_name, entity_kind, contact_email) VALUES ('X', 'x', 'llc', 'Boss@Org.Test')`},
		{"empty_contact_email", `INSERT INTO organizations (legal_name, normalized_name, entity_kind, contact_email) VALUES ('X', 'x', 'llc', '')`},
		{"bad_status", `INSERT INTO organizations (legal_name, normalized_name, entity_kind, status) VALUES ('X', 'x', 'llc', 'pending')`},
		{"bad_source_kind", `INSERT INTO organizations (legal_name, normalized_name, entity_kind, source_kind) VALUES ('X', 'x', 'llc', 'guess')`},
	}
	for _, tc := range badOrgs {
		if _, err := superPool.Exec(ctx, tc.sql); err == nil {
			t.Fatalf("expected CHECK failure for %s", tc.name)
		}
	}

	// Verify active partial unique indexes on organizations.
	var orgActiveID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, registration_number, entity_kind, status)
		VALUES ('Menantic Marine LLC', 'menantic marine llc', 'MA', 'REG-100', 'llc', 'active')
		RETURNING id`).Scan(&orgActiveID); err != nil {
		t.Fatalf("insert active org: %v", err)
	}
	// Duplicate active (normalized_name, state) fails.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, registration_number, entity_kind, status)
		VALUES ('Menantic Marine LLC', 'menantic marine llc', 'MA', 'REG-OTHER', 'llc', 'active')`); err == nil {
		t.Fatal("expected duplicate active (normalized_name, state) failure")
	}
	// Duplicate active (state, lower(registration_number)) fails case-insensitively.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, registration_number, entity_kind, status)
		VALUES ('Other Marine LLC', 'other marine llc', 'MA', 'reg-100', 'llc', 'active')`); err == nil {
		t.Fatal("expected duplicate active (state, lower(registration_number)) failure")
	}
	// Deactivated row does not block active uniqueness, and empty state/reg allows duplicates.
	if _, err := superPool.Exec(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, registration_number, entity_kind, status)
		VALUES ('Menantic Marine LLC', 'menantic marine llc', 'MA', 'reg-100', 'llc', 'deactivated')`); err != nil {
		t.Fatalf("deactivated duplicate should succeed: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, registration_number, entity_kind, status)
		VALUES ('Unknown State Co', 'unknown state co', '', '', 'other', 'active'),
		       ('Unknown State Co', 'unknown state co', '', '', 'other', 'active')`); err != nil {
		t.Fatalf("empty state duplicates should succeed: %v", err)
	}

	// Verify organization_town_records constraints including cross-tenant created_by_user_id FK and ON DELETE SET NULL.
	var creatorB uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'alice@t0176.test', 'user', 'active')
		ON CONFLICT (tenant_id, identity_id) DO UPDATE SET status = 'active'
		RETURNING id`, tidB, identEmailID).Scan(&creatorB); err != nil {
		t.Fatalf("get user B: %v", err)
	}
	if _, err := superPool.Exec(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, created_by_user_id)
		VALUES ($1, $2, $3)`, tidA, orgActiveID, creatorB); err == nil {
		t.Fatal("expected composite FK failure for cross-tenant created_by_user_id")
	}
	for _, tc := range []struct {
		name string
		sql  string
		args []any
	}{
		{"negative_limit", `INSERT INTO organization_town_records (tenant_id, organization_id, account_limit_cents) VALUES ($1, $2, -1)`, []any{tidA, orgActiveID}},
		{"blank_local_name", `INSERT INTO organization_town_records (tenant_id, organization_id, local_display_name) VALUES ($1, $2, '   ')`, []any{tidA, orgActiveID}},
		{"bad_status", `INSERT INTO organization_town_records (tenant_id, organization_id, status) VALUES ($1, $2, 'paused')`, []any{tidA, orgActiveID}},
		{"bad_source_kind", `INSERT INTO organization_town_records (tenant_id, organization_id, source_kind) VALUES ($1, $2, 'guess')`, []any{tidA, orgActiveID}},
	} {
		if _, err := superPool.Exec(ctx, tc.sql, tc.args...); err == nil {
			t.Fatalf("expected CHECK failure for %s", tc.name)
		}
	}

	// Verify ON DELETE SET NULL (created_by_user_id) keeps tenant_id intact.
	var tempCreatorA, otrTempID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, phone) VALUES ('Temp Creator', '+15085550177') RETURNING id)
		INSERT INTO users (tenant_id, identity_id, role, status)
		SELECT $1, id, 'user', 'active' FROM i RETURNING id`, tidA).Scan(&tempCreatorA); err != nil {
		t.Fatalf("seed temp creator: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, created_by_user_id)
		VALUES ($1, $2, $3) RETURNING id`, tidA, orgActiveID, tempCreatorA).Scan(&otrTempID); err != nil {
		t.Fatalf("insert otr with temp creator: %v", err)
	}
	if _, err := superPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, tempCreatorA); err != nil {
		t.Fatalf("delete temp creator user: %v", err)
	}
	var keptTenant uuid.UUID
	var clearedCreator *uuid.UUID
	if err := superPool.QueryRow(ctx, `
		SELECT tenant_id, created_by_user_id FROM organization_town_records WHERE id = $1`, otrTempID).Scan(&keptTenant, &clearedCreator); err != nil {
		t.Fatalf("query otr after creator delete: %v", err)
	}
	if keptTenant != tidA || clearedCreator != nil {
		t.Fatalf("expected tenant=%s and created_by_user_id=nil, got tenant=%s creator=%v", tidA, keptTenant, clearedCreator)
	}
	if _, err := superPool.Exec(ctx, `DELETE FROM organization_town_records WHERE id = $1`, otrTempID); err != nil {
		t.Fatalf("cleanup temp otr: %v", err)
	}

	// Verify forced RLS isolation, sqlc queries, and cross-town lookup privacy under harbor_app.
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatalf("appPool: %v", err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)

	addrBytes, _ := json.Marshal(map[string]string{
		"street": "1 Pier Way", "city": "Provincetown", "state": "MA", "zip": "02657",
	})
	orgPhone := "+15085550188"
	orgEmail := "billing@seaharbor.test"
	var orgSea gen.Organization
	if err := store.WithTx(ctx, func(q *gen.Queries) error {
		var e error
		orgSea, e = q.CreateOrganization(ctx, gen.CreateOrganizationParams{
			LegalName:           "Sea Harbor Charter LLC",
			NormalizedName:      "sea harbor charter llc",
			State:               "MA",
			RegistrationNumber:  "MA-901",
			EntityKind:          "llc",
			MailingAddress:      addrBytes,
			Phone:               &orgPhone,
			ContactEmail:        &orgEmail,
			Status:              "active",
			SourceKind:          "staff_entry",
			CreatedByIdentityID: pgtype.UUID{Bytes: identEmailID, Valid: true},
		})
		return e
	}); err != nil {
		t.Fatalf("CreateOrganization via harbor_app: %v", err)
	}

	// Global read queries succeed.
	gotByID, err := store.Queries().GetOrganizationByID(ctx, orgSea.ID)
	if err != nil || gotByID.LegalName != "Sea Harbor Charter LLC" {
		t.Fatalf("GetOrganizationByID: %+v err=%v", gotByID, err)
	}
	gotByName, err := store.Queries().GetOrganizationByNormalizedNameAndState(ctx, gen.GetOrganizationByNormalizedNameAndStateParams{
		NormalizedName: "sea harbor charter llc",
		State:          "MA",
	})
	if err != nil || gotByName.ID != orgSea.ID {
		t.Fatalf("GetOrganizationByNormalizedNameAndState: %+v err=%v", gotByName, err)
	}
	gotByReg, err := store.Queries().GetOrganizationByRegistrationNumber(ctx, gen.GetOrganizationByRegistrationNumberParams{
		State:              "MA",
		RegistrationNumber: "ma-901",
	})
	if err != nil || gotByReg.ID != orgSea.ID {
		t.Fatalf("GetOrganizationByRegistrationNumber: %+v err=%v", gotByReg, err)
	}

	// Town A creates a town record and searches global organizations.
	localA := "Sea Harbor (Ptown)"
	limitA := int32(250000)
	var recA gen.OrganizationTownRecord
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		var e error
		recA, e = q.CreateOrganizationTownRecord(ctx, gen.CreateOrganizationTownRecordParams{
			TenantID:            tidA,
			OrganizationID:      orgSea.ID,
			LocalDisplayName:    &localA,
			Status:              "active",
			AccountAllowed:      true,
			AccountLimitCents:   &limitA,
			SourceKind:          "staff_entry",
			CreatedByIdentityID: pgtype.UUID{Bytes: identEmailID, Valid: true},
			CreatedByUserID:     pgtype.UUID{Bytes: userAdminA, Valid: true},
		})
		if e != nil {
			return e
		}
		list, e := q.ListOrganizationTownRecords(ctx)
		if e != nil || len(list) != 1 || list[0].ID != recA.ID || *list[0].LocalDisplayName != localA {
			t.Fatalf("ListOrganizationTownRecords town A: len=%d err=%v", len(list), e)
		}
		byID, e := q.GetOrganizationTownRecordByID(ctx, recA.ID)
		if e != nil || *byID.ContactEmail != orgEmail || *byID.Phone != orgPhone {
			t.Fatalf("GetOrganizationTownRecordByID town A: err=%v", e)
		}
		byOrg, e := q.GetOrganizationTownRecordByOrganizationID(ctx, orgSea.ID)
		if e != nil || byOrg.ID != recA.ID {
			t.Fatalf("GetOrganizationTownRecordByOrganizationID town A: err=%v", e)
		}

		updatedName := "Sea Harbor Updated"
		upd, e := q.UpdateOrganizationTownRecord(ctx, gen.UpdateOrganizationTownRecordParams{
			ID:               recA.ID,
			LocalDisplayName: &updatedName,
			Status:           "active",
			AccountAllowed:   false,
		})
		if e != nil || *upd.LocalDisplayName != updatedName || upd.AccountAllowed {
			t.Fatalf("UpdateOrganizationTownRecord town A: %+v err=%v", upd, e)
		}

		hits, e := q.SearchGlobalOrganizations(ctx, gen.SearchGlobalOrganizationsParams{
			NamePattern: "%sea harbor%",
			State:       "MA",
			LimitRows:   10,
		})
		if e != nil || len(hits) != 1 || hits[0].ID != orgSea.ID || !hits[0].AlreadyInThisTown || !hits[0].LocalRecordID.Valid || hits[0].LocalRecordID.Bytes != recA.ID {
			t.Fatalf("SearchGlobalOrganizations town A: %+v err=%v", hits, e)
		}
		return nil
	}); err != nil {
		t.Fatalf("town A org checks: %v", err)
	}

	// Duplicate organization in the same town fails UNIQUE (tenant_id, organization_id).
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		_, dupErr := q.CreateOrganizationTownRecord(ctx, gen.CreateOrganizationTownRecordParams{
			TenantID:       tidA,
			OrganizationID: orgSea.ID,
			Status:         "active",
			SourceKind:     "staff_entry",
		})
		return dupErr
	}); err == nil {
		t.Fatal("expected duplicate town record error in town A")
	}

	// Town B cannot see Town A's organization_town_records or forge tenant_id = tidA,
	// and SearchGlobalOrganizations returns already_in_this_town=false with NULL local_record_id.
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		list, e := q.ListOrganizationTownRecords(ctx)
		if e != nil || len(list) != 0 {
			t.Fatalf("town B RLS leak in ListOrganizationTownRecords: len=%d err=%v", len(list), e)
		}
		if _, e := q.GetOrganizationTownRecordByID(ctx, recA.ID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("town B GetOrganizationTownRecordByID: want ErrNoRows, got %v", e)
		}
		if _, e := q.GetOrganizationTownRecordByOrganizationID(ctx, orgSea.ID); !errors.Is(e, pgx.ErrNoRows) {
			t.Fatalf("town B GetOrganizationTownRecordByOrganizationID: want ErrNoRows, got %v", e)
		}
		hits, e := q.SearchGlobalOrganizations(ctx, gen.SearchGlobalOrganizationsParams{
			NamePattern: "%sea harbor%",
			State:       "MA",
			LimitRows:   10,
		})
		if e != nil || len(hits) != 1 || hits[0].ID != orgSea.ID || hits[0].AlreadyInThisTown || hits[0].LocalRecordID.Valid {
			t.Fatalf("SearchGlobalOrganizations town B before link: %+v err=%v", hits, e)
		}
		return nil
	}); err != nil {
		t.Fatalf("town B isolation check: %v", err)
	}

	// Cross-tenant insert into tidA from tidB's session fails WITH CHECK RLS.
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		_, e := q.CreateOrganizationTownRecord(ctx, gen.CreateOrganizationTownRecordParams{
			TenantID:       tidA,
			OrganizationID: orgSea.ID,
			Status:         "active",
			SourceKind:     "staff_entry",
		})
		return e
	}); err == nil {
		t.Fatal("expected RLS WITH CHECK violation inserting town A record in town B session")
	}

	// Town B links the same global organization; each town sees only its own local_record_id.
	var recB gen.OrganizationTownRecord
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		var e error
		recB, e = q.CreateOrganizationTownRecord(ctx, gen.CreateOrganizationTownRecordParams{
			TenantID:       tidB,
			OrganizationID: orgSea.ID,
			Status:         "active",
			SourceKind:     "staff_entry",
		})
		if e != nil {
			return e
		}
		hits, e := q.SearchGlobalOrganizations(ctx, gen.SearchGlobalOrganizationsParams{
			RegistrationNumber: "ma-901",
			LimitRows:          10,
		})
		if e != nil || len(hits) != 1 || !hits[0].AlreadyInThisTown || !hits[0].LocalRecordID.Valid || hits[0].LocalRecordID.Bytes != recB.ID {
			t.Fatalf("SearchGlobalOrganizations town B after link: %+v err=%v", hits, e)
		}
		return nil
	}); err != nil {
		t.Fatalf("town B link org: %v", err)
	}
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		hits, e := q.SearchGlobalOrganizations(ctx, gen.SearchGlobalOrganizationsParams{
			RegistrationNumber: "MA-901",
			LimitRows:          10,
		})
		if e != nil || len(hits) != 1 || !hits[0].AlreadyInThisTown || hits[0].LocalRecordID.Bytes != recA.ID {
			t.Fatalf("SearchGlobalOrganizations town A after town B link: %+v err=%v", hits, e)
		}
		return nil
	}); err != nil {
		t.Fatalf("town A verify after town B link: %v", err)
	}

	// Verify DB triggers prevent email-less admin rows and deleting the last email of an admin.
	if err := store.WithTenantTx(ctx, tidB, func(q *gen.Queries) error {
		_, e := q.CreateMembership(ctx, gen.CreateMembershipParams{
			TenantID:   tidB,
			IdentityID: identPhoneID,
			Role:       "admin",
		})
		return e
	}); err == nil {
		t.Fatal("expected trigger error inserting admin membership for phone-only identity")
	} else {
		assertPgCodeConstraint(t, err, "23514", "users_admin_requires_email")
	}
	if err := store.WithTenantTx(ctx, tidA, func(q *gen.Queries) error {
		return q.SetMemberRole(ctx, gen.SetMemberRoleParams{Role: "admin", ID: userPhoneA})
	}); err == nil {
		t.Fatal("expected trigger error promoting phone-only identity to admin")
	} else {
		assertPgCodeConstraint(t, err, "23514", "users_admin_requires_email")
	}

	// Deleting the sole email of an admin in town A fails under harbor_app outside any tenant tx...
	_, err = appPool.Exec(ctx, `DELETE FROM identity_emails WHERE identity_id = $1`, identEmailID)
	assertPgCodeConstraint(t, err, "23514", "identity_emails_admin_requires_email")

	// ...and also fails inside town B's WithTenantTx (proving SECURITY DEFINER sees town A's admin row).
	txB, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := txB.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := txB.Exec(ctx, `DELETE FROM identity_emails WHERE identity_id = $1`, identEmailID); err != nil {
		t.Fatalf("deferred delete should wait until commit, got %v", err)
	}
	err = txB.Commit(ctx)
	assertPgCodeConstraint(t, err, "23514", "identity_emails_admin_requires_email")

	// Deleting a secondary alias succeeds when a primary email remains.
	var aliasID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		VALUES ($1, 'alice-alias@t0176.test', false, now())
		RETURNING id`, identEmailID).Scan(&aliasID); err != nil {
		t.Fatalf("insert alias: %v", err)
	}
	if _, err := appPool.Exec(ctx, `DELETE FROM identity_emails WHERE id = $1`, aliasID); err != nil {
		t.Fatalf("deleting secondary alias should succeed: %v", err)
	}

	// Account-merge pattern: moving an admin identity's email and reassigning its users row in one tx commits cleanly.
	var secMergeID, secUserID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Merge Secondary', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'secondary@t0176.test', true, now() FROM i)
		SELECT id FROM i`).Scan(&secMergeID); err != nil {
		t.Fatalf("seed merge secondary: %v", err)
	}
	if err := superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'secondary@t0176.test', 'admin', 'active')
		RETURNING id`, tidB, secMergeID).Scan(&secUserID); err != nil {
		t.Fatalf("seed merge secondary admin: %v", err)
	}
	mergeTx, err := appPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = mergeTx.Rollback(ctx) }()
	if _, err := mergeTx.Exec(ctx, `UPDATE identity_emails SET identity_id = $2, is_primary = false WHERE identity_id = $1`, secMergeID, identMergeID); err != nil {
		t.Fatalf("move email in merge tx: %v", err)
	}
	if _, err := mergeTx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tidB.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := mergeTx.Exec(ctx, `UPDATE users SET identity_id = $2 WHERE id = $1`, secUserID, identMergeID); err != nil {
		t.Fatalf("move user in merge tx: %v", err)
	}
	if err := mergeTx.Commit(ctx); err != nil {
		t.Fatalf("commit merge tx with deferred trigger: %v", err)
	}

	// Single-statement writable CTE seeding identity + identity_emails + admin user succeeds.
	var cteAdminUserID uuid.UUID
	if err := superPool.QueryRow(ctx, `
		WITH i AS (INSERT INTO identities (display_name, status) VALUES ('CTE Admin', 'active') RETURNING id),
		     e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'cte-admin@t0176.test', true, now() FROM i)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $1, id, 'cte-admin@t0176.test', 'admin', 'active' FROM i
		RETURNING id`, tidA).Scan(&cteAdminUserID); err != nil {
		t.Fatalf("writable CTE admin insert failed: %v", err)
	}

	// Down migration drops triggers, functions, and both tables cleanly while preserving pre-existing data.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("migrate 0176 down: %v", err)
	}
	for _, tbl := range []string{"organization_town_records", "organizations"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, tbl).Scan(&exists); err != nil || exists {
			t.Fatalf("%s must not exist after down: exists=%v err=%v", tbl, exists, err)
		}
	}
	for _, fn := range []string{"enforce_admin_requires_email", "prevent_removing_last_admin_email"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = $1)`, fn).Scan(&exists); err != nil || exists {
			t.Fatalf("function %s must not exist after down: exists=%v err=%v", fn, exists, err)
		}
	}
	for _, trg := range []string{"users_admin_requires_email", "identity_emails_admin_requires_email"} {
		var exists bool
		if err := superPool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = $1)`, trg).Scan(&exists); err != nil || exists {
			t.Fatalf("trigger %s must not exist after down: exists=%v err=%v", trg, exists, err)
		}
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM vessels WHERE id = $1`, vesselA).Scan(&keptVessels); err != nil || keptVessels != 1 {
		t.Fatalf("vessels altered after down: count=%d err=%v", keptVessels, err)
	}

	// Re-apply 0176 cleanly.
	if err := m.Steps(1); err != nil {
		t.Fatalf("re-apply 0176 up: %v", err)
	}
}
