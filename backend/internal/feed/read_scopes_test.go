package feed_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

func TestReadMooringAndPermitScopes(t *testing.T) {
	ctx := context.Background()
	f := newSubjectFixture(t)

	// Add a second mooring and second permit in tidA to ensure scoped queries exclude sibling records.
	var mooringA2, permitA2, ptA uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, f.tidA).Scan(&ptA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'assigned', $2, 'M-A2') RETURNING id`, f.tidA, f.userA2).Scan(&mooringA2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'A-002', 'active') RETURNING id`, f.tidA, ptA, f.userA2, mooringA2).Scan(&permitA2); err != nil {
		t.Fatal(err)
	}

	record := func(tid uuid.UUID, ev feed.Event) {
		t.Helper()
		if err := f.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			return feed.Record(ctx, q, tid, ev)
		}); err != nil {
			t.Fatalf("record %s: %v", ev.Kind, err)
		}
	}

	baseTime := time.Now().UTC().Add(-2 * time.Hour)
	at := func(d time.Duration) *time.Time { v := baseTime.Add(d); return &v }

	// 1. Direct mooring_id + explicit mooring tag + second person tag (tests deduplication + person tag).
	record(f.tidA, feed.Event{
		Kind:       "setup.harbor",
		ActorKind:  feed.ActorStaff,
		ActorName:  "Harbor Staff",
		MooringID:  &f.mooringA,
		OccurredAt: at(10 * time.Minute),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: f.mooringA},
			{Kind: feed.SubjectPerson, ID: f.userA2},
		},
		Summary: "Updated mooring M-A1 note",
	})

	// 2. No direct mooring_id or permit_id; linked only via activity_subject_tags.
	record(f.tidA, feed.Event{
		Kind:       "message.from_staff",
		ActorKind:  feed.ActorStaff,
		ActorName:  "Harbor Staff",
		OccurredAt: at(20 * time.Minute),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: f.mooringA},
			{Kind: feed.SubjectPermit, ID: f.permitA},
			{Kind: feed.SubjectVessel, ID: f.vesselA},
		},
		Summary: "Tagged mooring, permit, and vessel message",
	})

	// 3. Minor row with direct permit_id + explicit permit/invoice tags.
	record(f.tidA, feed.Event{
		Kind:       "email.opened",
		ActorKind:  feed.ActorSystem,
		PermitID:   &f.permitA,
		OccurredAt: at(30 * time.Minute),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectPermit, ID: f.permitA},
			{Kind: feed.SubjectInvoice, ID: f.invoiceA},
		},
		Summary: "Opened renewal email for A-001",
	})

	// 4. Noise row in tidA for sibling mooringA2 / permitA2.
	record(f.tidA, feed.Event{
		Kind:       "permit.renewed",
		ActorKind:  feed.ActorStaff,
		ActorName:  "Harbor Staff",
		MooringID:  &mooringA2,
		PermitID:   &permitA2,
		OccurredAt: at(40 * time.Minute),
		Summary:    "Renewed sibling permit A-002",
	})

	// 5. Cross-tenant row in tidB for mooringB / permitB.
	record(f.tidB, feed.Event{
		Kind:       "permit.renewed",
		ActorKind:  feed.ActorStaff,
		ActorName:  "Other Staff",
		MooringID:  &f.mooringB,
		PermitID:   &f.permitB,
		OccurredAt: at(50 * time.Minute),
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: f.mooringB},
			{Kind: feed.SubjectPermit, ID: f.permitB},
		},
		Summary: "Other town row",
	})

	// 6. Direct-column-only row in tidA (bypassing backfill) with mooring_id = mooringA and no tag rows.
	var directOnlyID int64
	if err := f.superPool.QueryRow(ctx, `INSERT INTO activity_feed (tenant_id, occurred_at, kind, category, prominence, actor_kind, actor_name, mooring_id, summary)
		VALUES ($1, $2, 'setup.harbor', 'setup', 'major', 'staff', 'Harbor Staff', $3, 'Direct mooring column only') RETURNING id`,
		f.tidA, at(60*time.Minute), f.mooringA).Scan(&directOnlyID); err != nil {
		t.Fatal(err)
	}

	summaries := func(p feed.Page) []string {
		out := make([]string, len(p.Items))
		for i, it := range p.Items {
			out[i] = it.Summary
		}
		return out
	}

	// Mooring scope (newest): returns direct-only + tagged + direct+tagged without duplicates.
	mooringPage, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	wantMooring := []string{
		"Direct mooring column only",
		"Tagged mooring, permit, and vessel message",
		"Updated mooring M-A1 note",
	}
	if got := summaries(mooringPage); !slices.Equal(got, wantMooring) {
		t.Fatalf("mooring newest = %v, want %v", got, wantMooring)
	}
	// Verify Page.Subjects hydration.
	if len(mooringPage.Subjects[directOnlyID]) != 0 {
		t.Fatalf("direct-only row should have 0 explicit tags, got %+v", mooringPage.Subjects[directOnlyID])
	}
	taggedMsg := mooringPage.Items[1]
	wantTags := []feed.SubjectTag{
		{Kind: feed.SubjectVessel, ID: f.vesselA},
		{Kind: feed.SubjectMooring, ID: f.mooringA},
		{Kind: feed.SubjectPermit, ID: f.permitA},
	}
	if !slices.Equal(mooringPage.Subjects[taggedMsg.ID], wantTags) {
		t.Fatalf("Page.Subjects[%d] = %+v, want %+v", taggedMsg.ID, mooringPage.Subjects[taggedMsg.ID], wantTags)
	}

	// Oldest + cursor paging under mooring scope.
	limit := 2
	oldest1, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest, Limit: &limit})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(oldest1); !slices.Equal(got, []string{"Updated mooring M-A1 note", "Tagged mooring, permit, and vessel message"}) || oldest1.NextBefore == nil {
		t.Fatalf("mooring oldest page 1 = %v (next=%v)", got, oldest1.NextBefore)
	}
	oldest2, err := f.svc.List(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true, Order: feed.OrderOldest, Before: oldest1.NextBefore, Limit: &limit})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(oldest2); !slices.Equal(got, []string{"Direct mooring column only"}) || oldest2.NextBefore != nil {
		t.Fatalf("mooring oldest page 2 = %v (next=%v)", got, oldest2.NextBefore)
	}

	// Permit scope: includes minor toggle and tag + direct column deduplication.
	permitAll, err := f.svc.List(ctx, f.tidA, feed.Filter{Permit: &f.permitA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(permitAll); !slices.Equal(got, []string{"Opened renewal email for A-001", "Tagged mooring, permit, and vessel message"}) {
		t.Fatalf("permit all = %v", got)
	}
	permitMajor, err := f.svc.List(ctx, f.tidA, feed.Filter{Permit: &f.permitA, IncludeMinor: false})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(permitMajor); !slices.Equal(got, []string{"Tagged mooring, permit, and vessel message"}) {
		t.Fatalf("permit major = %v", got)
	}

	// Person and vessel scopes also match explicit activity_subject_tags.
	personTagged, err := f.svc.List(ctx, f.tidA, feed.Filter{Person: &f.userA2, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(personTagged); !slices.Equal(got, []string{"Updated mooring M-A1 note"}) {
		t.Fatalf("person tagged = %v", got)
	}
	vesselTagged, err := f.svc.List(ctx, f.tidA, feed.Filter{Vessel: &f.vesselA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(vesselTagged); !slices.Equal(got, []string{"Tagged mooring, permit, and vessel message"}) {
		t.Fatalf("vessel tagged = %v", got)
	}

	// Counts parity under mooring and permit scopes.
	mooringCounts, err := f.svc.Counts(ctx, f.tidA, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if mooringCounts["setup"] != 2 || mooringCounts["messages"] != 1 || mooringCounts["permits"] != 0 {
		t.Fatalf("mooring counts = %v", mooringCounts)
	}
	permitCountsAll, err := f.svc.Counts(ctx, f.tidA, feed.Filter{Permit: &f.permitA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if permitCountsAll["messages"] != 1 || permitCountsAll["email"] != 1 || permitCountsAll["permits"] != 0 {
		t.Fatalf("permit counts (all) = %v", permitCountsAll)
	}
	permitCountsMajor, err := f.svc.Counts(ctx, f.tidA, feed.Filter{Permit: &f.permitA, IncludeMinor: false})
	if err != nil {
		t.Fatal(err)
	}
	if permitCountsMajor["messages"] != 1 || permitCountsMajor["email"] != 0 {
		t.Fatalf("permit counts (major) = %v", permitCountsMajor)
	}

	// Live Since polling honors mooring and permit scopes and returns subject tags.
	sinceMark := mooringPage.LatestRecordedAt.Add(-5 * time.Minute)
	liveMooring, err := f.svc.List(ctx, f.tidA, feed.Filter{Since: &sinceMark, Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(liveMooring.Items) != 3 || len(liveMooring.Subjects[taggedMsg.ID]) != 3 {
		t.Fatalf("live mooring = %d items, tags=%+v", len(liveMooring.Items), liveMooring.Subjects[taggedMsg.ID])
	}
	livePermit, err := f.svc.List(ctx, f.tidA, feed.Filter{Since: &sinceMark, Permit: &f.permitA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := summaries(livePermit); !slices.Equal(got, []string{"Tagged mooring, permit, and vessel message", "Opened renewal email for A-001"}) {
		t.Fatalf("live permit = %v", got)
	}

	// Cross-tenant isolation: tenant B cannot see tenant A's mooring/permit rows, and vice versa.
	crossPage, err := f.svc.List(ctx, f.tidB, feed.Filter{Mooring: &f.mooringA, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(crossPage.Items) != 0 {
		t.Fatalf("cross-tenant mooring read leaked %d rows", len(crossPage.Items))
	}
	crossPermitCounts, err := f.svc.Counts(ctx, f.tidA, feed.Filter{Permit: &f.permitB, IncludeMinor: true})
	if err != nil {
		t.Fatal(err)
	}
	for cat, n := range crossPermitCounts {
		if n != 0 {
			t.Fatalf("cross-tenant permit counts leaked %s=%d", cat, n)
		}
	}
}
