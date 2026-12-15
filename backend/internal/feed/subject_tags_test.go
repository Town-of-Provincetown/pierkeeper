package feed_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type subjectFixture struct {
	superPool *pgxpool.Pool
	store     *db.Store
	svc       *feed.Service

	tidA, tidB         uuid.UUID
	userA1, userA2     uuid.UUID
	userB              uuid.UUID
	vesselA, vesselB   uuid.UUID
	vesselUnused       uuid.UUID
	mooringA, mooringB uuid.UUID
	appA, appB         uuid.UUID
	permitA, permitB   uuid.UUID
	invoiceA, invoiceB uuid.UUID
}

func newSubjectFixture(t *testing.T) subjectFixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	var f subjectFixture
	f.superPool = superPool
	f.store = db.NewStore(appPool)
	f.svc = feed.NewService(f.store)

	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('feed-tags-a', 'FeedTagsA') RETURNING id`).Scan(&f.tidA))
	must(superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('feed-tags-b', 'FeedTagsB') RETURNING id`).Scan(&f.tidB))

	mkMember := func(tid uuid.UUID, email, name string) (uuid.UUID, uuid.UUID) {
		var ident, member uuid.UUID
		must(superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status, display_name) VALUES ('active', $2) RETURNING id),
			e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $1, true FROM i) SELECT id FROM i`, email, name).Scan(&ident))
		must(superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, $3, 'user', 'active') RETURNING id`, tid, ident, email).Scan(&member))
		return ident, member
	}
	var identA1, identB uuid.UUID
	identA1, f.userA1 = mkMember(f.tidA, "a1@tags.test", "Alice One")
	_, f.userA2 = mkMember(f.tidA, "a2@tags.test", "Arthur Two")
	identB, f.userB = mkMember(f.tidB, "b@tags.test", "Bob Other")

	var vtA, vtB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat', 'sailboat') RETURNING id`, f.tidA).Scan(&vtA))
	must(superPool.QueryRow(ctx, `INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Sailboat', 'sailboat') RETURNING id`, f.tidB).Scan(&vtB))
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Sea Star', 24) RETURNING id`, identA1, f.tidA, vtA).Scan(&f.vesselA))
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Unused Skiff', 12) RETURNING id`, identA1, f.tidA, vtA).Scan(&f.vesselUnused))
	must(superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Other Tide', 28) RETURNING id`, identB, f.tidB, vtB).Scan(&f.vesselB))
	_, err = superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($3, $4)`, f.tidA, f.vesselA, f.tidB, f.vesselB)
	must(err)

	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-A1') RETURNING id`, f.tidA, f.userA1).Scan(&f.mooringA))
	must(superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.05), 4326), 'assigned', $2, 'M-B1') RETURNING id`, f.tidB, f.userB).Scan(&f.mooringB))

	var glA, glB, ptA, ptB uuid.UUID
	must(superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, f.tidA).Scan(&glA))
	must(superPool.QueryRow(ctx, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, f.tidB).Scan(&glB))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, f.tidA, glA).Scan(&ptA))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Mooring', 'mooring', 1000, $2, 'mooring') RETURNING id`, f.tidB, glB).Scan(&ptB))

	must(superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, f.tidA, f.userA1, ptA, f.vesselA, f.mooringA).Scan(&f.appA))
	must(superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 1, 'granted', $4, $5) RETURNING id`, f.tidB, f.userB, ptB, f.vesselB, f.mooringB).Scan(&f.appB))

	must(superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'A-001', 'active') RETURNING id`, f.tidA, ptA, f.appA, f.userA1, f.mooringA).Scan(&f.permitA))
	must(superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'B-001', 'active') RETURNING id`, f.tidB, ptB, f.appB, f.userB, f.mooringB).Scan(&f.permitB))

	must(superPool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 1, 'open') RETURNING id`, f.tidA, f.userA1).Scan(&f.invoiceA))
	must(superPool.QueryRow(ctx, `INSERT INTO invoices (tenant_id, holder_user_id, invoice_number, status)
		VALUES ($1, $2, 1, 'open') RETURNING id`, f.tidB, f.userB).Scan(&f.invoiceB))

	return f
}

func TestSubjectTagsMultiAndDedupe(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Record ONE event with multiple subjects across all 6 kinds plus duplicate entries.
	err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		return feed.Record(ctx, q, f.tidA, feed.Event{
			Kind:          "message.from_staff",
			ActorKind:     feed.ActorStaff,
			ActorName:     "Harbor Staff",
			SubjectUserID: &f.userA1,
			VesselID:      &f.vesselA,
			MooringID:     &f.mooringA,
			ApplicationID: &f.appA,
			PermitID:      &f.permitA,
			InvoiceID:     &f.invoiceA,
			Subjects: []feed.SubjectTag{
				{Kind: feed.SubjectPerson, ID: f.userA1}, // overlaps SubjectUserID
				{Kind: feed.SubjectPerson, ID: f.userA2}, // second person on the same event
				{Kind: feed.SubjectPerson, ID: f.userA2}, // duplicate in slice
				{Kind: feed.SubjectVessel, ID: f.vesselA},
				{Kind: feed.SubjectMooring, ID: f.mooringA},
				{Kind: feed.SubjectApplication, ID: f.appA},
				{Kind: feed.SubjectPermit, ID: f.permitA},
				{Kind: feed.SubjectInvoice, ID: f.invoiceA},
			},
			Summary: "Sent a multi-subject message",
			Link:    "/admin/permits/" + f.appA.String(),
		})
	})
	if err != nil {
		t.Fatalf("record multi-subject event: %v", err)
	}

	page, err := f.svc.List(ctx, f.tidA, feed.Filter{IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected exactly 1 activity_feed row, got %d", len(page.Items))
	}
	activityID := page.Items[0].ID

	var tags []feed.SubjectTag
	var byID map[int64][]feed.SubjectTag
	err = f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		var e error
		tags, e = feed.ListSubjectTags(ctx, q, activityID)
		if e != nil {
			return e
		}
		// Writing overlapping tags again is idempotent (no duplicates, no error).
		if e := feed.WriteSubjectTags(ctx, q, f.tidA, activityID, []feed.SubjectTag{
			{Kind: feed.SubjectPerson, ID: f.userA1},
			{Kind: feed.SubjectPermit, ID: f.permitA},
		}); e != nil {
			return e
		}
		byID, e = feed.ListSubjectTagsByIDs(ctx, q, []int64{activityID})
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 7 {
		t.Fatalf("expected 7 deduplicated subject tags, got %d: %+v", len(tags), tags)
	}
	if len(byID[activityID]) != 7 {
		t.Fatalf("ListSubjectTagsByIDs mismatch: %+v", byID)
	}
}

func TestSubjectTagsValidationAndCrossTenant(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Seed one valid activity row in tidA and one in tidB.
	var activityA, activityB int64
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		if err := feed.Record(ctx, q, f.tidA, feed.Event{
			Kind: "setup.harbor", ActorKind: feed.ActorStaff, ActorName: "Staff A", Summary: "Row A",
		}); err != nil {
			return err
		}
		rows, err := q.ListActivityNewest(ctx, gen.ListActivityNewestParams{IncludeMinor: true, RowLimit: 1})
		if err == nil && len(rows) == 1 {
			activityA = rows[0].ID
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.WithTenantTx(ctx, f.tidB, func(q *gen.Queries) error {
		if err := feed.Record(ctx, q, f.tidB, feed.Event{
			Kind: "setup.harbor", ActorKind: feed.ActorStaff, ActorName: "Staff B", Summary: "Row B",
		}); err != nil {
			return err
		}
		rows, err := q.ListActivityNewest(ctx, gen.ListActivityNewestParams{IncludeMinor: true, RowLimit: 1})
		if err == nil && len(rows) == 1 {
			activityB = rows[0].ID
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Format errors return explicit sentinels.
	err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		if e := feed.WriteSubjectTags(ctx, q, f.tidA, activityA, []feed.SubjectTag{{Kind: "harbor", ID: uuid.New()}}); !errors.Is(e, feed.ErrUnknownSubjectKind) {
			t.Fatalf("expected ErrUnknownSubjectKind, got %v", e)
		}
		if e := feed.WriteSubjectTags(ctx, q, f.tidA, activityA, []feed.SubjectTag{{Kind: feed.SubjectPerson, ID: uuid.Nil}}); !errors.Is(e, feed.ErrInvalidSubjectID) {
			t.Fatalf("expected ErrInvalidSubjectID, got %v", e)
		}
		// Unknown IDs and cross-tenant targets for every allowed kind must return ErrSubjectNotFound.
		badTargets := []feed.SubjectTag{
			{Kind: feed.SubjectPerson, ID: uuid.New()},
			{Kind: feed.SubjectPerson, ID: f.userB},
			{Kind: feed.SubjectVessel, ID: uuid.New()},
			{Kind: feed.SubjectVessel, ID: f.vesselUnused},
			{Kind: feed.SubjectVessel, ID: f.vesselB},
			{Kind: feed.SubjectMooring, ID: uuid.New()},
			{Kind: feed.SubjectMooring, ID: f.mooringB},
			{Kind: feed.SubjectApplication, ID: uuid.New()},
			{Kind: feed.SubjectApplication, ID: f.appB},
			{Kind: feed.SubjectPermit, ID: uuid.New()},
			{Kind: feed.SubjectPermit, ID: f.permitB},
			{Kind: feed.SubjectInvoice, ID: uuid.New()},
			{Kind: feed.SubjectInvoice, ID: f.invoiceB},
		}
		for _, bad := range badTargets {
			if e := feed.WriteSubjectTags(ctx, q, f.tidA, activityA, []feed.SubjectTag{bad}); !errors.Is(e, feed.ErrSubjectNotFound) {
				t.Fatalf("expected ErrSubjectNotFound for %+v, got %v", bad, e)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Tagging an activity row belonging to another tenant is rejected by composite FK.
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		return feed.WriteSubjectTags(ctx, q, f.tidA, activityB, []feed.SubjectTag{{Kind: feed.SubjectPerson, ID: f.userA1}})
	}); err == nil {
		t.Fatal("must reject writing tags in tidA against tidB activityID")
	}
}

func TestSubjectTagsGuardSavepointRollback(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	var dropped []string
	prev := feed.OnDrop(func(kind string, err error) {
		dropped = append(dropped, kind+": "+err.Error())
	})
	defer feed.OnDrop(prev)

	// 1. feed.Record with a valid tag + a cross-tenant tag rolls back the feed savepoint,
	// writes zero feed rows or partial tags, reports to OnDrop, and keeps the main transaction
	// usable and committed.
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		if err := feed.Record(ctx, q, f.tidA, feed.Event{
			Kind:      "message.from_staff",
			ActorKind: feed.ActorStaff,
			ActorName: "Harbor Staff",
			Subjects: []feed.SubjectTag{
				{Kind: feed.SubjectPerson, ID: f.userA1},
				{Kind: feed.SubjectMooring, ID: f.mooringB}, // cross-tenant
			},
			Summary: "Should roll back feed savepoint",
		}); err != nil {
			return err
		}
		// Main transaction remains healthy for subsequent queries and business writes.
		_, err := q.FeedMemberName(ctx, f.userA1)
		return err
	}); err != nil {
		t.Fatalf("main tx failed after guarded feed drop: %v", err)
	}

	// Verify 0 activity_feed rows and 0 activity_subject_tags rows were committed.
	page, err := f.svc.List(ctx, f.tidA, feed.Filter{IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected 0 rows after savepoint rollback, got %d", len(page.Items))
	}

	// 2. RecordSubjectTags on an already-written activity row: a failed tag batch rolls back
	// ONLY the RecordSubjectTags savepoint, leaving the main transaction, the activity row,
	// and earlier tags committed.
	var keptActivityID int64
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		if err := feed.Record(ctx, q, f.tidA, feed.Event{
			Kind:          "setup.harbor",
			ActorKind:     feed.ActorStaff,
			ActorName:     "Harbor Staff",
			SubjectUserID: &f.userA1,
			Summary:       "Main action committed",
		}); err != nil {
			return err
		}
		rows, err := q.ListActivityNewest(ctx, gen.ListActivityNewestParams{IncludeMinor: true, RowLimit: 1})
		if err != nil {
			return err
		}
		keptActivityID = rows[0].ID

		// Attempt to add a valid tag + an unknown invoice tag inside Guard: rolls back both tags
		// in this batch without losing the activity row or earlier tag.
		if err := feed.RecordSubjectTags(ctx, q, f.tidA, keptActivityID, "setup.harbor", []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: f.mooringA},
			{Kind: feed.SubjectInvoice, ID: f.invoiceB}, // cross-tenant
		}); err != nil {
			return err
		}
		// Main transaction is still alive and can write another valid tag.
		return feed.RecordSubjectTags(ctx, q, f.tidA, keptActivityID, "setup.harbor", []feed.SubjectTag{
			{Kind: feed.SubjectPermit, ID: f.permitA},
		})
	}); err != nil {
		t.Fatalf("main tx failed after RecordSubjectTags savepoint rollback: %v", err)
	}

	var gotTags []feed.SubjectTag
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		var e error
		gotTags, e = feed.ListSubjectTags(ctx, q, keptActivityID)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if len(gotTags) != 2 ||
		gotTags[0] != (feed.SubjectTag{Kind: feed.SubjectPerson, ID: f.userA1}) ||
		gotTags[1] != (feed.SubjectTag{Kind: feed.SubjectPermit, ID: f.permitA}) {
		t.Fatalf("unexpected tags after savepoint rollback: %+v", gotTags)
	}
	if len(dropped) != 2 {
		t.Fatalf("expected 2 OnDrop reports, got %d: %v", len(dropped), dropped)
	}
}

func TestBackfillSubjectTags(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Insert raw activity_feed rows bypassing feed.Record (one with provable columns, one with
	// an unused vessel ID that must not be guessed/tagged).
	var row1, row2 int64
	if err := f.superPool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind,
		subject_user_id, vessel_id, mooring_id, application_id, permit_id, invoice_id, summary)
		VALUES ($1, 'permit.renewed', 'permits', 'major', 'staff', $2, $3, $4, $5, $6, $7, 'raw 1') RETURNING id`,
		f.tidA, f.userA1, f.vesselA, f.mooringA, f.appA, f.permitA, f.invoiceA).Scan(&row1); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind,
		vessel_id, summary)
		VALUES ($1, 'vessel.added', 'vessels', 'major', 'resident', $2, 'raw 2') RETURNING id`,
		f.tidA, f.vesselUnused).Scan(&row2); err != nil {
		t.Fatal(err)
	}

	var firstCount, secondCount int64
	var tags1, tags2 []feed.SubjectTag
	if err := f.store.WithTenantTx(ctx, f.tidA, func(q *gen.Queries) error {
		var err error
		firstCount, err = feed.BackfillSubjectTags(ctx, q, nil)
		if err != nil {
			return err
		}
		secondCount, err = feed.BackfillSubjectTags(ctx, q, nil)
		if err != nil {
			return err
		}
		tags1, err = feed.ListSubjectTags(ctx, q, row1)
		if err != nil {
			return err
		}
		tags2, err = feed.ListSubjectTags(ctx, q, row2)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if firstCount != 6 || secondCount != 0 {
		t.Fatalf("backfill counts = (%d, %d), want (6, 0)", firstCount, secondCount)
	}
	if len(tags1) != 6 || len(tags2) != 0 {
		t.Fatalf("backfilled tag counts = (%d, %d), want (6, 0)", len(tags1), len(tags2))
	}
}
