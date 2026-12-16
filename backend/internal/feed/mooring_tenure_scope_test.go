package feed_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

func pgUUIDOpt(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func pgTimeOpt(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func createTenure(t *testing.T, f subjectFixture, tid uuid.UUID, arg gen.CreateMooringTenureParams) {
	t.Helper()
	arg.TenantID = tid
	if arg.SourceKind == "" {
		arg.SourceKind = "grant"
	}
	if err := f.store.WithTenantTx(context.Background(), tid, func(q *gen.Queries) error {
		_, err := q.CreateMooringTenure(context.Background(), arg)
		return err
	}); err != nil {
		t.Fatalf("create tenure: %v", err)
	}
}

func recordFeedEvent(t *testing.T, f subjectFixture, tid uuid.UUID, ev feed.Event) {
	t.Helper()
	if err := f.store.WithTenantTx(context.Background(), tid, func(q *gen.Queries) error {
		return feed.Record(context.Background(), q, tid, ev)
	}); err != nil {
		t.Fatalf("record %s (%s): %v", ev.Kind, ev.Summary, err)
	}
}

func collectPaged(t *testing.T, svc *feed.Service, tid uuid.UUID, base feed.Filter, limit int) []gen.ActivityFeed {
	t.Helper()
	ctx := context.Background()
	f := base
	f.Limit = &limit
	var all []gen.ActivityFeed
	seen := map[int64]bool{}
	for range 50 {
		p, err := svc.List(ctx, tid, f)
		if err != nil {
			t.Fatalf("paged list (%s): %v", f.Order, err)
		}
		for _, it := range p.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate activity row %d (%q) across pages", it.ID, it.Summary)
			}
			seen[it.ID] = true
			all = append(all, it)
		}
		if p.NextBefore == nil {
			return all
		}
		f.Before = p.NextBefore
	}
	t.Fatal("paged list exceeded 50 pages")
	return nil
}

func assertCountsMatchItems(t *testing.T, svc *feed.Service, tid uuid.UUID, f feed.Filter, items []gen.ActivityFeed) {
	t.Helper()
	got, err := svc.Counts(context.Background(), tid, f)
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	want := make(map[string]int64, len(feed.Categories))
	for _, c := range feed.Categories {
		want[c] = 0
	}
	for _, it := range items {
		want[it.Category]++
	}
	for _, c := range feed.Categories {
		if got[c] != want[c] {
			t.Fatalf("category count %q = %d, want %d (full got=%v want=%v)", c, got[c], want[c], got, want)
		}
	}
}

func itemSummaries(items []gen.ActivityFeed) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Summary
	}
	return out
}

func TestMooringTenureBoundariesGapsRenewalsAndDedup(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Seed Holder B's vessel, application, and permit for Mooring M1's later tenure.
	var identA2, vtA, ptA, vesselB2, appB2, permitB2 uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, f.userA2).Scan(&identA2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM vessel_types WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&vtA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&ptA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Second Wind', 26) RETURNING id`, identA2, f.tidA, vtA).Scan(&vesselB2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, f.tidA, vesselB2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 2, 'granted', $4, $5) RETURNING id`, f.tidA, f.userA2, ptA, vesselB2, f.mooringA).Scan(&appB2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'A-002', 'active') RETURNING id`, f.tidA, ptA, appB2, f.userA2, f.mooringA).Scan(&permitB2); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Truncate(time.Second).Add(-10 * 24 * time.Hour)
	t1 := t0.Add(24 * time.Hour)
	t2 := t0.Add(48 * time.Hour)
	t2Rec := t2.Add(6 * time.Hour) // late expiry sweep recorded after effective ended_at
	t3 := t0.Add(72 * time.Hour)
	at := func(v time.Time) *time.Time { return &v }
	strPtr := func(s string) *string { return &s }

	// Tenure 1: Holder A [T0, T1] (renewed).
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       f.mooringA,
		HolderUserID:    f.userA1,
		PermitID:        pgUUIDOpt(&f.permitA),
		ApplicationID:   pgUUIDOpt(&f.appA),
		VesselID:        pgUUIDOpt(&f.vesselA),
		StartedAt:       pgTimeOpt(&t0),
		EndedAt:         pgTimeOpt(&t1),
		RecordedAt:      pgTimeOpt(&t0),
		EndedRecordedAt: pgTimeOpt(&t1),
		SourceKind:      "grant",
		EndReason:       strPtr("renewed"),
	})
	// Tenure 2: Holder A contiguous renewal [T1, T2] (expired, recorded late at T2+6h).
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       f.mooringA,
		HolderUserID:    f.userA1,
		PermitID:        pgUUIDOpt(&f.permitA),
		ApplicationID:   pgUUIDOpt(&f.appA),
		VesselID:        pgUUIDOpt(&f.vesselA),
		StartedAt:       pgTimeOpt(&t1),
		EndedAt:         pgTimeOpt(&t2),
		RecordedAt:      pgTimeOpt(&t1),
		EndedRecordedAt: pgTimeOpt(&t2Rec),
		SourceKind:      "renewal",
		EndReason:       strPtr("expired"),
	})
	// Gap: (T2, T3) unoccupied.
	// Tenure 3: Holder B [T3, +inf) active.
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:     f.mooringA,
		HolderUserID:  f.userA2,
		PermitID:      pgUUIDOpt(&permitB2),
		ApplicationID: pgUUIDOpt(&appB2),
		VesselID:      pgUUIDOpt(&vesselB2),
		StartedAt:     pgTimeOpt(&t3),
		RecordedAt:    pgTimeOpt(&t3),
		SourceKind:    "grant",
	})

	// Excluded: Holder A at T0 - 1s (before start, carries search token "HARBOR-MATCH").
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t0.Add(-time.Second)),
		Summary: "EXCLUDED Holder A pre-tenure HARBOR-MATCH",
	})
	// Included: Holder A at exact T0 (inclusive start).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t0),
		Summary: "Holder A at exact T0 HARBOR-MATCH",
	})
	// Included once: pure inherited row at renewal seam T1 matching Tenure 1 and Tenure 2.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "invoice.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t1),
		Summary: "Holder A inherited at renewal seam T1",
	})
	// Included once: direct mooring_id + explicit overlapping tags at renewal seam T1.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "permit.renewed", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &f.mooringA, SubjectUserID: &f.userA1, PermitID: &f.permitA, VesselID: &f.vesselA,
		OccurredAt: at(t1),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: f.mooringA},
			{Kind: feed.SubjectPerson, ID: f.userA1},
			{Kind: feed.SubjectPermit, ID: f.permitA},
			{Kind: feed.SubjectVessel, ID: f.vesselA},
		},
		Summary: "Direct + inherited overlap at T1",
	})
	// Included: Holder A at exact T2 (inclusive end).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t2),
		Summary: "Holder A at exact T2",
	})
	// Excluded: Holder A at T2 + 1s (in unoccupied gap even though before ended_recorded_at).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t2.Add(time.Second)),
		Summary: "EXCLUDED Holder A in gap HARBOR-MATCH",
	})
	// Included: direct physical mooring event during gap.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "mooring.inspection_recorded", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &f.mooringA, OccurredAt: at(t2.Add(12 * time.Hour)),
		Summary: "Direct inspection during gap",
	})
	// Included: explicit mooring-tagged harbor log entry during gap.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(t2.Add(13 * time.Hour)),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectMooring, ID: f.mooringA}},
		Summary:    "Tagged mooring log entry during gap",
	})
	// Excluded: Holder B at T3 - 1s (pre-tenure).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA2, OccurredAt: at(t3.Add(-time.Second)),
		Summary: "EXCLUDED Holder B pre-tenure",
	})
	// Included: Holder B resident self-action at exact T3 without subject_user_id.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "person.profile_updated", ActorKind: feed.ActorResident, ActorUserID: &f.userA2,
		ActorName: "Arthur Two", OccurredAt: at(t3),
		Summary: "Holder B self-update at exact T3",
	})
	// Included (minor): Holder B sign-in at T3 + 1h.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "person.signed_in", ActorKind: feed.ActorResident, ActorUserID: &f.userA2,
		SubjectUserID: &f.userA2, ActorName: "Arthur Two", SubjectName: "Arthur Two",
		OccurredAt: at(t3.Add(time.Hour)),
		Summary:    "Holder B signed in during tenure",
	})
	// Excluded: Holder A during Holder B's tenure.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t3.Add(2 * time.Hour)),
		Summary: "EXCLUDED Holder A during Holder B tenure",
	})

	wantOldestAll := []string{
		"Holder A at exact T0 HARBOR-MATCH",
		"Holder A inherited at renewal seam T1",
		"Direct + inherited overlap at T1",
		"Holder A at exact T2",
		"Direct inspection during gap",
		"Tagged mooring log entry during gap",
		"Holder B self-update at exact T3",
		"Holder B signed in during tenure",
	}
	wantNewestAll := slices.Clone(wantOldestAll)
	slices.Reverse(wantNewestAll)

	// 1. Full newest + oldest + paged reads (limit=2) return identical deduplicated sets.
	baseFilter := feed.Filter{Mooring: &f.mooringA, IncludeMinor: true}
	newestPage, err := f.svc.List(ctx, f.tidA, baseFilter)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(newestPage.Items); !slices.Equal(got, wantNewestAll) {
		t.Fatalf("newest = %v\nwant   = %v", got, wantNewestAll)
	}

	pagedNewest := collectPaged(t, f.svc, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderNewest}, 2)
	if got := itemSummaries(pagedNewest); !slices.Equal(got, wantNewestAll) {
		t.Fatalf("paged newest = %v\nwant         = %v", got, wantNewestAll)
	}

	pagedOldest := collectPaged(t, f.svc, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest}, 2)
	if got := itemSummaries(pagedOldest); !slices.Equal(got, wantOldestAll) {
		t.Fatalf("paged oldest = %v\nwant         = %v", got, wantOldestAll)
	}

	// 2. Counts parity for IncludeMinor: true and IncludeMinor: false.
	assertCountsMatchItems(t, f.svc, f.tidA, baseFilter, newestPage.Items)

	majorFilter := feed.Filter{Mooring: &f.mooringA, IncludeMinor: false}
	majorPage, err := f.svc.List(ctx, f.tidA, majorFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantNewestMajor := wantNewestAll[1:] // excludes minor Holder B signed in
	if got := itemSummaries(majorPage.Items); !slices.Equal(got, wantNewestMajor) {
		t.Fatalf("major newest = %v\nwant         = %v", got, wantNewestMajor)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, majorFilter, majorPage.Items)

	// 3. Text search Q matches in-tenure row and still excludes out-of-tenure matches.
	qFilter := feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Q: "HARBOR-MATCH"}
	qPage, err := f.svc.List(ctx, f.tidA, qFilter)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(qPage.Items); !slices.Equal(got, []string{"Holder A at exact T0 HARBOR-MATCH"}) {
		t.Fatalf("search Q = %v", got)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, qFilter, qPage.Items)

	// 4. From/To combined with Mooring matches exact inclusive window and Counts.
	fromToFilter := feed.Filter{
		Mooring:      &f.mooringA,
		IncludeMinor: true,
		From:         at(t1),
		To:           at(t2),
	}
	ftPage, err := f.svc.List(ctx, f.tidA, fromToFilter)
	if err != nil {
		t.Fatal(err)
	}
	wantFromTo := []string{
		"Holder A at exact T2",
		"Direct + inherited overlap at T1",
		"Holder A inherited at renewal seam T1",
	}
	if got := itemSummaries(ftPage.Items); !slices.Equal(got, wantFromTo) {
		t.Fatalf("from/to = %v\nwant    = %v", got, wantFromTo)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, fromToFilter, ftPage.Items)
}

func TestMooringTenureHandoffPrivacyAndScopeExclusions(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Add sibling mooring M2, unrelated Kayak permit/app, second vessel V2, and stranger user in tidA.
	var identA1, identA2, identStranger, userStranger uuid.UUID
	var vtA, glA, ptKayak, ptMooring, mooringA2, vesselAOther, vesselB2, appKayak, permitKayak, appB2, permitB2 uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, f.userA1).Scan(&identA1))
	must(f.superPool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id = $1`, f.userA2).Scan(&identA2))
	must(f.superPool.QueryRow(ctx, `SELECT id FROM vessel_types WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&vtA))
	must(f.superPool.QueryRow(ctx, `SELECT id FROM gl_codes WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&glA))
	must(f.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&ptMooring))

	must(f.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status, display_name) VALUES ('active', 'Sam Stranger') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'stranger@tags.test', true FROM i) SELECT id FROM i`).Scan(&identStranger))
	must(f.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'stranger@tags.test', 'user', 'active') RETURNING id`,
		f.tidA, identStranger).Scan(&userStranger))

	must(f.superPool.QueryRow(ctx, `INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode)
		VALUES ($1, 'Kayak Rack', 'kayak-rack', 500, $2, 'none') RETURNING id`, f.tidA, glA).Scan(&ptKayak))
	must(f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'assigned', $2, 'M-A2') RETURNING id`, f.tidA, f.userA1).Scan(&mooringA2))
	must(f.superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Other Boat', 18) RETURNING id`, identA1, f.tidA, vtA).Scan(&vesselAOther))
	must(f.superPool.QueryRow(ctx, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Holder B Boat', 25) RETURNING id`, identA2, f.tidA, vtA).Scan(&vesselB2))
	_, err := f.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($1, $3)`, f.tidA, vesselAOther, vesselB2)
	must(err)

	must(f.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
		VALUES ($1, $2, $3, 10, 'granted') RETURNING id`, f.tidA, f.userA1, ptKayak).Scan(&appKayak))
	must(f.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'K-001', 'active') RETURNING id`, f.tidA, ptKayak, appKayak, f.userA1).Scan(&permitKayak))

	must(f.superPool.QueryRow(ctx, `INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status, vessel_id, mooring_id)
		VALUES ($1, $2, $3, 11, 'granted', $4, $5) RETURNING id`, f.tidA, f.userA2, ptMooring, vesselB2, f.mooringA).Scan(&appB2))
	must(f.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, application_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, $5, 'A-003', 'active') RETURNING id`, f.tidA, ptMooring, appB2, f.userA2, f.mooringA).Scan(&permitB2))

	t0 := time.Now().UTC().Truncate(time.Second).Add(-5 * 24 * time.Hour)
	t1 := t0.Add(24 * time.Hour)
	t2 := t0.Add(48 * time.Hour)
	at := func(v time.Time) *time.Time { return &v }
	strPtr := func(s string) *string { return &s }

	// M1 Tenure 1: Holder A [T0, T1]. M1 Tenure 2: Holder B [T2, +inf).
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID: f.mooringA, HolderUserID: f.userA1,
		PermitID: pgUUIDOpt(&f.permitA), ApplicationID: pgUUIDOpt(&f.appA), VesselID: pgUUIDOpt(&f.vesselA),
		StartedAt: pgTimeOpt(&t0), EndedAt: pgTimeOpt(&t1), RecordedAt: pgTimeOpt(&t0), EndedRecordedAt: pgTimeOpt(&t1),
		SourceKind: "grant", EndReason: strPtr("released"),
	})
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID: f.mooringA, HolderUserID: f.userA2,
		PermitID: pgUUIDOpt(&permitB2), ApplicationID: pgUUIDOpt(&appB2), VesselID: pgUUIDOpt(&vesselB2),
		StartedAt: pgTimeOpt(&t2), RecordedAt: pgTimeOpt(&t2), SourceKind: "grant",
	})
	// M2 Tenure: Holder A simultaneously holds sibling mooring M2 during [T0, T1].
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID: mooringA2, HolderUserID: f.userA1,
		StartedAt: pgTimeOpt(&t0), EndedAt: pgTimeOpt(&t1), RecordedAt: pgTimeOpt(&t0), EndedRecordedAt: pgTimeOpt(&t1),
		SourceKind: "grant", EndReason: strPtr("released"),
	})

	midA := t0.Add(6 * time.Hour)
	midB := t2.Add(6 * time.Hour)

	// --- EXCLUDED: private conversations (person_threads, vessel_threads, application_messages, broadcast) ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(midA), Summary: "EXCLUDED person_thread staff to A in tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, OccurredAt: at(midA), Summary: "EXCLUDED person_thread A to staff in tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t1.Add(time.Hour)), Summary: "EXCLUDED person_thread A after tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA2, OccurredAt: at(t2.Add(-time.Hour)), Summary: "EXCLUDED person_thread B before tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &f.userA2,
		SubjectUserID: &f.userA2, OccurredAt: at(midB), Summary: "EXCLUDED person_thread B during tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "vessel.message_from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, VesselID: &f.vesselA, OccurredAt: at(midA), Summary: "EXCLUDED vessel_thread staff",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "vessel.message_from_owner", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, VesselID: &f.vesselA, OccurredAt: at(midA), Summary: "EXCLUDED vessel_thread owner",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, ApplicationID: &f.appA, OccurredAt: at(midA), Summary: "EXCLUDED app_message staff",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, ApplicationID: &f.appA, OccurredAt: at(midA), Summary: "EXCLUDED app_message resident",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "broadcast.sent", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(midA), Summary: "EXCLUDED broadcast",
	})

	// --- EXCLUDED: conversation email notification rows ---
	for _, ek := range []string{"person_message", "vessel_message", "hm_message", "info_requested", "mooring_message"} {
		recordFeedEvent(t, f, f.tidA, feed.Event{
			Kind: "email.sent", ActorKind: feed.ActorSystem, SubjectUserID: &f.userA1,
			OccurredAt: at(midA), Detail: map[string]any{"emailKind": ek},
			Summary: "EXCLUDED email " + ek,
		})
	}
	// --- INCLUDED: billing invoice email during tenure ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "email.sent", ActorKind: feed.ActorSystem, SubjectUserID: &f.userA1,
		OccurredAt: at(midA), Detail: map[string]any{"emailKind": "invoice"},
		Summary: "INCLUDED invoice email during A tenure",
	})

	// --- EXCLUDED: sibling mooring M2 events during overlap ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "mooring.inspection_recorded", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &mooringA2, SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "EXCLUDED sibling mooring M2 inspection",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &mooringA2, SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "EXCLUDED sibling mooring M2 message",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: mooringA2},
			{Kind: feed.SubjectPerson, ID: f.userA1},
		},
		Summary: "EXCLUDED sibling mooring M2 tagged log entry",
	})

	// --- EXCLUDED: unrelated permit, application, and second vessel events ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "permit.renewed", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, PermitID: &permitKayak, OccurredAt: at(midA),
		Summary: "EXCLUDED kayak permit renewal",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectPerson, ID: f.userA1},
			{Kind: feed.SubjectPermit, ID: permitKayak},
		},
		Summary: "EXCLUDED kayak permit tagged log",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "application.status", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, ApplicationID: &appKayak, OccurredAt: at(midA),
		Summary: "EXCLUDED kayak application status",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectPerson, ID: f.userA1},
			{Kind: feed.SubjectApplication, ID: appKayak},
		},
		Summary: "EXCLUDED kayak application tagged log",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "vessel.updated", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, VesselID: &vesselAOther, OccurredAt: at(midA),
		Summary: "EXCLUDED unrelated vessel V2 updated",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectPerson, ID: f.userA1},
			{Kind: feed.SubjectVessel, ID: vesselAOther},
		},
		Summary: "EXCLUDED unrelated vessel V2 tagged log",
	})

	// --- INCLUDED: matching tenure records and vessel-less holder events ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "vessel.updated", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, VesselID: &f.vesselA, OccurredAt: at(midA),
		Summary: "INCLUDED tenure vesselA updated",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "insurance.updated", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "INCLUDED vessel-less insurance updated",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "application.status", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, ApplicationID: &f.appA, OccurredAt: at(midA),
		Summary: "INCLUDED tenure appA granted",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectVessel, ID: f.vesselA}},
		Summary:    "INCLUDED vesselA-only tagged harbor log",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectPermit, ID: f.permitA}},
		Summary:    "INCLUDED permitA-only tagged harbor log",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectApplication, ID: f.appA}},
		Summary:    "INCLUDED appA-only tagged harbor log",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(midA),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectPerson, ID: f.userA1}},
		Summary:    "INCLUDED personA-only tagged harbor log in tenure",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "log_entry.created", ActorKind: feed.ActorStaff, ActorName: "Staff",
		OccurredAt: at(t1.Add(time.Second)),
		Subjects:   []feed.SubjectTag{{Kind: feed.SubjectPerson, ID: f.userA1}},
		Summary:    "EXCLUDED personA-only tagged harbor log outside tenure",
	})

	// --- EXCLUDED: admin-holder staff actions, setup/system, and UI preferences ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &f.userA1,
		SubjectUserID: &userStranger, OccurredAt: at(midA),
		Summary: "EXCLUDED admin-holder staff payment for stranger",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorUserID: &f.userA1,
		OccurredAt: at(midA),
		Summary:    "EXCLUDED admin-holder walk-in counter sale",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "setup.product", ActorKind: feed.ActorStaff, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "EXCLUDED setup event",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "system.expiry_sweep", ActorKind: feed.ActorSystem, SubjectUserID: &f.userA1,
		OccurredAt: at(midA),
		Summary:    "EXCLUDED system event",
	})
	for _, prefKind := range []string{
		"person.navigation_updated",
		"person.table_preferences_updated",
		"person.table_preferences_reset",
	} {
		recordFeedEvent(t, f, f.tidA, feed.Event{
			Kind: prefKind, ActorKind: feed.ActorStaff, ActorUserID: &f.userA1,
			SubjectUserID: &f.userA1, OccurredAt: at(midA),
			Summary: "EXCLUDED admin UI pref " + prefKind,
		})
	}

	// --- INCLUDED: direct mooring thread messages on M1 (preserved for Town Admins) ---
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &f.mooringA, SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "INCLUDED direct M1 mooring message from staff",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		MooringID: &f.mooringA, SubjectUserID: &f.userA1, OccurredAt: at(midA),
		Summary: "INCLUDED direct M1 mooring reply from holder",
	})

	filter := feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest}
	page, err := f.svc.List(ctx, f.tidA, filter)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"INCLUDED invoice email during A tenure",
		"INCLUDED tenure vesselA updated",
		"INCLUDED vessel-less insurance updated",
		"INCLUDED tenure appA granted",
		"INCLUDED vesselA-only tagged harbor log",
		"INCLUDED permitA-only tagged harbor log",
		"INCLUDED appA-only tagged harbor log",
		"INCLUDED personA-only tagged harbor log in tenure",
		"INCLUDED direct M1 mooring message from staff",
		"INCLUDED direct M1 mooring reply from holder",
	}
	if got := itemSummaries(page.Items); !slices.Equal(got, want) {
		t.Fatalf("privacy/scope list = %v\nwant               = %v", got, want)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true}, page.Items)

	// Sibling mooring M2 has NULL permit_id, application_id, and vessel_id on its tenure.
	// It still excludes unrelated permits, applications, and M1 events, while inheriting
	// vessel-less and vessel-linked holder rows during [T0, T1].
	m2Page, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &mooringA2, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	wantM2 := []string{
		"INCLUDED invoice email during A tenure",
		"EXCLUDED sibling mooring M2 inspection",
		"EXCLUDED sibling mooring M2 message",
		"EXCLUDED sibling mooring M2 tagged log entry",
		"EXCLUDED unrelated vessel V2 updated",
		"EXCLUDED unrelated vessel V2 tagged log",
		"INCLUDED tenure vesselA updated",
		"INCLUDED vessel-less insurance updated",
		"INCLUDED personA-only tagged harbor log in tenure",
	}
	if got := itemSummaries(m2Page.Items); !slices.Equal(got, wantM2) {
		t.Fatalf("M2 null-link tenure list = %v\nwant                     = %v", got, wantM2)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &mooringA2, IncludeMinor: true}, m2Page.Items)
}

func TestMooringTenureBackdatedAndLiveSinceCursor(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	t0 := time.Now().UTC().Truncate(time.Second).Add(-14 * 24 * time.Hour)
	t1 := t0.Add(48 * time.Hour)
	t2 := t0.Add(96 * time.Hour)
	at := func(v time.Time) *time.Time { return &v }
	strPtr := func(s string) *string { return &s }

	// Closed Tenure 1 for Holder A [T0, T1], active Tenure 2 for Holder B [T2, +inf).
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID: f.mooringA, HolderUserID: f.userA1,
		PermitID: pgUUIDOpt(&f.permitA), ApplicationID: pgUUIDOpt(&f.appA), VesselID: pgUUIDOpt(&f.vesselA),
		StartedAt: pgTimeOpt(&t0), EndedAt: pgTimeOpt(&t1), RecordedAt: pgTimeOpt(&t0), EndedRecordedAt: pgTimeOpt(&t1),
		SourceKind: "grant", EndReason: strPtr("expired"),
	})
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID: f.mooringA, HolderUserID: f.userA2,
		StartedAt: pgTimeOpt(&t2), RecordedAt: pgTimeOpt(&t2), SourceKind: "grant",
	})

	// Capture database clock before recording backdated events.
	beforePage, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	sinceMark := beforePage.LatestRecordedAt

	// Insert NOW (recorded_at = clock_timestamp()):
	// 1. Backdated Holder A payment inside closed Tenure 1.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t0.Add(time.Hour)),
		Summary: "Backdated in-tenure Holder A payment",
	})
	// 2. Backdated Holder A payment outside closed Tenure 1 (in gap).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(t1.Add(time.Hour)),
		Summary: "EXCLUDED backdated out-of-tenure payment",
	})
	// 3. Backdated direct physical inspection in gap (always included via Branch 1).
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "mooring.inspection_recorded", ActorKind: feed.ActorStaff, ActorName: "Staff",
		MooringID: &f.mooringA, OccurredAt: at(t1.Add(2 * time.Hour)),
		Summary: "Backdated direct inspection in gap",
	})

	// Live polling uses (recorded_at, id), so both qualifying backdated rows arrive in recorded order.
	live, err := f.svc.List(ctx, f.tidA, feed.Filter{Since: &sinceMark, Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	wantLive := []string{
		"Backdated in-tenure Holder A payment",
		"Backdated direct inspection in gap",
	}
	if got := itemSummaries(live.Items); !slices.Equal(got, wantLive) {
		t.Fatalf("live since = %v\nwant       = %v", got, wantLive)
	}

	// Verify SinceKey continuation advances past the first row cleanly.
	key := feed.FormatSinceKey(live.Items[0].RecordedAt.Time, live.Items[0].ID)
	cont, err := f.svc.List(ctx, f.tidA, feed.Filter{
		Since:        &sinceMark,
		SinceKey:     key,
		Mooring:      &f.mooringA,
		IncludeMinor: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(cont.Items); !slices.Equal(got, []string{"Backdated direct inspection in gap"}) {
		t.Fatalf("live sinceKey continuation = %v", got)
	}

	// History reads and counts agree with the live filter predicate.
	hist, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(hist.Items); !slices.Equal(got, wantLive) {
		t.Fatalf("history = %v\nwant    = %v", got, wantLive)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true}, hist.Items)
}

func TestMooringTenureUnknownDatesAndCrossTenantIsolation(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Add extra moorings in tidA so each edge case runs on an isolated mooring.
	var mooringM2, mooringM3, mooringM4, mooringM5 uuid.UUID
	if err := f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'assigned', $2, 'M-A2') RETURNING id`, f.tidA, f.userA1).Scan(&mooringM2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.195, 42.05), 4326), 'assigned', $2, 'M-A3') RETURNING id`, f.tidA, f.userA1).Scan(&mooringM3); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.05), 4326), 'assigned', $2, 'M-A4') RETURNING id`, f.tidA, f.userA1).Scan(&mooringM4); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.205, 42.05), 4326), 'assigned', $2, 'M-A5') RETURNING id`, f.tidA, f.userA1).Scan(&mooringM5); err != nil {
		t.Fatal(err)
	}

	tRec := time.Now().UTC().Truncate(time.Second).Add(-4 * 24 * time.Hour)
	at := func(v time.Time) *time.Time { return &v }
	strPtr := func(s string) *string { return &s }

	// Case 1 (mooringA): Unknown started_at (NULL), active backfill at tRec, vessel_id NULL.
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:    f.mooringA,
		HolderUserID: f.userA1,
		RecordedAt:   pgTimeOpt(&tRec),
		SourceKind:   "backfill",
	})

	// Case 2 (mooringM2): Unknown started_at (NULL), closed with backdated ended_at < recorded_at.
	backdatedEnd := tRec.Add(-24 * time.Hour)
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       mooringM2,
		HolderUserID:    f.userA1,
		EndedAt:         pgTimeOpt(&backdatedEnd),
		RecordedAt:      pgTimeOpt(&tRec),
		EndedRecordedAt: pgTimeOpt(&tRec),
		SourceKind:      "backfill",
		EndReason:       strPtr("expired"),
	})

	// Case 3 (mooringM3): Known started_at, unknown ended_at (NULL), closed at ended_recorded_at = tEr.
	tStart := tRec.Add(-48 * time.Hour)
	tEr := tRec.Add(-12 * time.Hour)
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       mooringM3,
		HolderUserID:    f.userA1,
		StartedAt:       pgTimeOpt(&tStart),
		RecordedAt:      pgTimeOpt(&tStart),
		EndedRecordedAt: pgTimeOpt(&tEr),
		SourceKind:      "staff_entry",
		EndReason:       strPtr("unknown"),
	})

	// Case 4 (mooringM4): Both started_at and ended_at are NULL, closed from recorded_at to ended_recorded_at.
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       mooringM4,
		HolderUserID:    f.userA1,
		RecordedAt:      pgTimeOpt(&backdatedEnd),
		EndedRecordedAt: pgTimeOpt(&tEr),
		SourceKind:      "staff_entry",
		EndReason:       strPtr("unknown"),
	})

	// Case 5 (mooringM5): Zero-width clamped tenure (started_at = ended_at = tStart).
	createTenure(t, f, f.tidA, gen.CreateMooringTenureParams{
		MooringID:       mooringM5,
		HolderUserID:    f.userA1,
		StartedAt:       pgTimeOpt(&tStart),
		EndedAt:         pgTimeOpt(&tStart),
		RecordedAt:      pgTimeOpt(&tStart),
		EndedRecordedAt: pgTimeOpt(&tEr),
		SourceKind:      "grant",
		EndReason:       strPtr("expired"),
	})

	// Seed Holder A events spanning all timestamps.
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tStart.Add(-time.Second)), Summary: "at tStart-1s",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tStart), Summary: "at tStart",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(backdatedEnd), Summary: "at tRec-24h",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tEr), Summary: "at tEr",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tEr.Add(time.Second)), Summary: "at tEr+1s",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tRec.Add(-time.Second)), Summary: "at tRec-1s",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff",
		SubjectUserID: &f.userA1, OccurredAt: at(tRec), Summary: "at tRec",
	})
	recordFeedEvent(t, f, f.tidA, feed.Event{
		Kind: "vessel.updated", ActorKind: feed.ActorResident, ActorUserID: &f.userA1,
		SubjectUserID: &f.userA1, VesselID: &f.vesselA, OccurredAt: at(tRec.Add(time.Hour)), Summary: "at tRec+1h vessel",
	})

	// Seed Tenant B tenure + matching-timestamp events for cross-tenant verification.
	createTenure(t, f, f.tidB, gen.CreateMooringTenureParams{
		MooringID: f.mooringB, HolderUserID: f.userB,
		StartedAt: pgTimeOpt(&tStart), RecordedAt: pgTimeOpt(&tStart), SourceKind: "grant",
	})
	recordFeedEvent(t, f, f.tidB, feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorName: "Staff B",
		SubjectUserID: &f.userB, OccurredAt: at(tRec), Summary: "Tenant B payment",
	})

	// Verify Case 1: active backfill with NULL started_at includes [tRec, +inf) and excludes < tRec.
	p1, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(p1.Items); !slices.Equal(got, []string{"at tRec", "at tRec+1h vessel"}) {
		t.Fatalf("case 1 (unknown start active) = %v, want [at tRec, at tRec+1h vessel]", got)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true}, p1.Items)

	// Verify Case 2: unknown start + backdated ended_at < recorded_at yields zero fabricated history.
	p2, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &mooringM2, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Items) != 0 {
		t.Fatalf("case 2 (unknown start closed backdated) leaked %v", itemSummaries(p2.Items))
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &mooringM2, IncludeMinor: true}, p2.Items)

	// Verify Case 3: known start + unknown ended_at closes at ended_recorded_at (tEr), not open-ended.
	p3, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &mooringM3, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(p3.Items); !slices.Equal(got, []string{"at tStart", "at tRec-24h", "at tEr"}) {
		t.Fatalf("case 3 (known start unknown end) = %v, want [at tStart, at tRec-24h, at tEr]", got)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &mooringM3, IncludeMinor: true}, p3.Items)

	// Verify Case 4: unknown started_at and unknown ended_at use [recorded_at, ended_recorded_at].
	p4, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &mooringM4, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(p4.Items); !slices.Equal(got, []string{"at tRec-24h", "at tEr"}) {
		t.Fatalf("case 4 (both dates unknown closed) = %v, want [at tRec-24h, at tEr]", got)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &mooringM4, IncludeMinor: true}, p4.Items)

	// Verify Case 5: zero-width clamped tenure matches only exact tStart.
	p5, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &mooringM5, IncludeMinor: true, Order: feed.OrderOldest})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemSummaries(p5.Items); !slices.Equal(got, []string{"at tStart"}) {
		t.Fatalf("case 5 (zero-width clamped) = %v, want [at tStart]", got)
	}
	assertCountsMatchItems(t, f.svc, f.tidA, feed.Filter{Mooring: &mooringM5, IncludeMinor: true}, p5.Items)

	// Verify Case 6: cross-tenant isolation across List (newest, oldest, since) and Counts.
	sincePast := tStart.Add(-time.Hour)
	for _, tc := range []struct {
		name    string
		tid     uuid.UUID
		mooring uuid.UUID
	}{
		{"tidB reading tidA mooring", f.tidB, f.mooringA},
		{"tidA reading tidB mooring", f.tidA, f.mooringB},
	} {
		for _, filt := range []feed.Filter{
			{Mooring: &tc.mooring, IncludeMinor: true, Order: feed.OrderNewest},
			{Mooring: &tc.mooring, IncludeMinor: true, Order: feed.OrderOldest},
			{Mooring: &tc.mooring, IncludeMinor: true, Since: &sincePast},
		} {
			p, err := f.svc.List(ctx, tc.tid, filt)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if len(p.Items) != 0 {
				t.Fatalf("%s leaked %d rows: %v", tc.name, len(p.Items), itemSummaries(p.Items))
			}
		}
		assertCountsMatchItems(t, f.svc, tc.tid, feed.Filter{Mooring: &tc.mooring, IncludeMinor: true}, nil)
	}
}
