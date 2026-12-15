package vessels_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func TestService_TenderLinksDAGAndHistory(t *testing.T) {
	ctx, store, pool, tid, identityA, identityB := setup(t)
	svc := vessels.NewService(store)

	dinghy := typeIDBySlug(ctx, t, store, tid, "dinghy")
	powerboat := typeIDBySlug(ctx, t, store, tid, "powerboat")

	createUsed := func(owner uuid.UUID, typeID uuid.UUID, name string, lengthFt float64, appNum int) uuid.UUID {
		t.Helper()
		fv := map[string]any{}
		if typeID == powerboat {
			fv["registration_number"] = "MA-" + name
		}
		id, err := svc.Create(ctx, owner, tid, vessels.VesselWrite{
			VesselTypeID: typeID, Name: name, LengthFt: lengthFt, FieldValues: fv,
		})
		if err != nil {
			t.Fatalf("create vessel %s: %v", name, err)
		}
		useVessel(ctx, t, pool, tid, owner, id, appNum)
		return id
	}

	parent1 := createUsed(identityA, powerboat, "Heron", 32, 101)
	parent2 := createUsed(identityB, powerboat, "Gannet", 28, 102)
	tender1 := createUsed(identityA, dinghy, "Pip", 10, 103)
	subTender := createUsed(identityA, dinghy, "Micro", 7, 104)
	unused := uuid.Nil
	if u, err := svc.Create(ctx, identityA, tid, vessels.VesselWrite{
		VesselTypeID: dinghy, Name: "Unregistered", LengthFt: 9,
	}); err != nil {
		t.Fatal(err)
	} else {
		unused = u
	}

	var staffUserID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id=$1 AND identity_id=$2`, tid, identityA).Scan(&staffUserID); err != nil {
		t.Fatal(err)
	}
	actor := vessels.Actor{UserID: &staffUserID, IdentityID: &identityA, Email: "a@svc.test"}

	// Validation & authorization refusals.
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: parent1,
	}); !errors.Is(err, vessels.ErrTenderSelfLink) {
		t.Fatalf("self-link: want ErrTenderSelfLink, got %v", err)
	}
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: unused, TenderVesselID: tender1,
	}); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatalf("unused parent: want ErrNotFound, got %v", err)
	}
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: unused,
	}); !errors.Is(err, vessels.ErrTenderVesselNotFound) {
		t.Fatalf("unused tender: want ErrTenderVesselNotFound, got %v", err)
	}
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1, SourceKind: "invalid",
	}); err == nil {
		t.Fatal("expected invalid sourceKind error")
	}
	tooLong := strings.Repeat("x", 201)
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1, SourceRef: &tooLong,
	}); err == nil {
		t.Fatal("expected sourceRef too long error")
	}
	nulRef := "abc\x00def"
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1, SourceRef: &nulRef,
	}); err == nil {
		t.Fatal("expected NUL sourceRef error")
	}

	tStart := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tBefore := tStart.Add(-time.Hour)
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1, StartAt: &tStart, EndAt: &tBefore,
	}); err == nil {
		t.Fatal("expected endAt < startAt error")
	}

	// D1: B general DAG — one tender serves multiple active parents at the same time.
	ref := "app-101"
	l1, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1, StartAt: &tStart,
		SourceKind: vessels.TenderSourceApplication, SourceRef: &ref,
	})
	if err != nil {
		t.Fatalf("create link 1: %v", err)
	}
	if !l1.Active || l1.SourceKind != vessels.TenderSourceApplication || l1.SourceRef == nil || *l1.SourceRef != "app-101" {
		t.Fatalf("unexpected link 1: %+v", l1)
	}

	l2, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent2, TenderVesselID: tender1, StartAt: &tStart,
	})
	if err != nil {
		t.Fatalf("create link 2 (multi-parent): %v", err)
	}

	// Duplicate active link fails.
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1,
	}); !errors.Is(err, vessels.ErrTenderLinkDuplicate) {
		t.Fatalf("duplicate active: want ErrTenderLinkDuplicate, got %v", err)
	}

	// Multi-level DAG: tender1 -> subTender is valid, plus parent1 -> subTender (diamond DAG) is valid.
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: tender1, TenderVesselID: subTender, StartAt: &tStart,
	}); err != nil {
		t.Fatalf("create link tender1 -> subTender: %v", err)
	}
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: subTender, StartAt: &tStart,
	}); err != nil {
		t.Fatalf("create diamond link parent1 -> subTender: %v", err)
	}

	// Direct cycle: tender1 -> parent1 fails.
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: tender1, TenderVesselID: parent1,
	}); !errors.Is(err, vessels.ErrTenderCycle) {
		t.Fatalf("direct cycle: want ErrTenderCycle, got %v", err)
	}

	// Transitive 3-hop cycle: subTender -> parent1 fails.
	if _, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: subTender, TenderVesselID: parent1,
	}); !errors.Is(err, vessels.ErrTenderCycle) {
		t.Fatalf("transitive cycle: want ErrTenderCycle, got %v", err)
	}

	// List in both directions for tender1: 2 parentVessels (parent1, parent2) and 1 tender (subTender).
	tl, err := svc.ListTenderLinks(ctx, tid, tender1, vessels.TenderLinkStatusActive, nil)
	if err != nil {
		t.Fatalf("list tender1: %v", err)
	}
	if len(tl.ParentVessels) != 2 || len(tl.Tenders) != 1 {
		t.Fatalf("tender1 links: got %d parents, %d tenders", len(tl.ParentVessels), len(tl.Tenders))
	}

	// End link l1: preserves historical row, allows re-linking, rejects double-end and bad end date.
	if _, err := svc.EndTenderLink(ctx, tid, actor, parent1, l1.ID, &tBefore); err == nil {
		t.Fatal("expected endAt < startAt error on EndTenderLink")
	}
	tEnd := tStart.Add(24 * time.Hour)
	ended, err := svc.EndTenderLink(ctx, tid, actor, tender1, l1.ID, &tEnd)
	if err != nil {
		t.Fatalf("end link 1 via tender id: %v", err)
	}
	if ended.EndAt == nil || !ended.EndAt.Equal(tEnd) || ended.Active {
		t.Fatalf("ended link state: %+v", ended)
	}
	if _, err := svc.EndTenderLink(ctx, tid, actor, parent1, l1.ID, nil); !errors.Is(err, vessels.ErrTenderLinkAlreadyEnded) {
		t.Fatalf("double end: want ErrTenderLinkAlreadyEnded, got %v", err)
	}

	// Active vs historical vs all vs point-in-time asOf.
	activeParent1, err := svc.ListTenderLinks(ctx, tid, parent1, vessels.TenderLinkStatusActive, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeParent1.Tenders) != 1 || activeParent1.Tenders[0].TenderVesselID != subTender {
		t.Fatalf("active parent1 tenders: %+v", activeParent1.Tenders)
	}
	histParent1, err := svc.ListTenderLinks(ctx, tid, parent1, vessels.TenderLinkStatusHistorical, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(histParent1.Tenders) != 1 || histParent1.Tenders[0].ID != l1.ID {
		t.Fatalf("historical parent1 tenders: %+v", histParent1.Tenders)
	}
	allParent1, err := svc.ListTenderLinks(ctx, tid, parent1, vessels.TenderLinkStatusAll, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(allParent1.Tenders) != 2 {
		t.Fatalf("all parent1 tenders: want 2, got %d", len(allParent1.Tenders))
	}
	midPoint := tStart.Add(12 * time.Hour)
	atMid, err := svc.ListTenderLinks(ctx, tid, parent1, vessels.TenderLinkStatusActive, &midPoint)
	if err != nil {
		t.Fatal(err)
	}
	if len(atMid.Tenders) != 2 {
		t.Fatalf("asOf midPoint parent1 tenders: want 2, got %d", len(atMid.Tenders))
	}

	// Re-linking parent1 -> tender1 succeeds after l1 ended, and historical row remains intact.
	l1Again, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent1, TenderVesselID: tender1,
	})
	if err != nil {
		t.Fatalf("re-link after end: %v", err)
	}
	if l1Again.ID == l1.ID {
		t.Fatal("expected new row id after ending prior link")
	}

	// Future startAt renders active=false until asOf reaches it; unnamed and removed vessels work cleanly.
	unnamed := createUsed(identityA, dinghy, "", 8, 105)
	if err := svc.Delete(ctx, identityA, unnamed); err != nil {
		t.Fatalf("soft-remove unnamed vessel: %v", err)
	}
	futureStart := time.Now().UTC().Add(48 * time.Hour)
	futureLink, err := svc.CreateTenderLink(ctx, tid, actor, vessels.CreateTenderLinkInput{
		ParentVesselID: parent2, TenderVesselID: unnamed, StartAt: &futureStart,
	})
	if err != nil {
		t.Fatalf("create future link with removed vessel: %v", err)
	}
	if futureLink.Active || futureLink.TenderVesselRemovedAt == nil {
		t.Fatalf("unexpected future/removed link: %+v", futureLink)
	}
	if _, err := svc.EndTenderLink(ctx, tid, actor, uuid.Nil, futureLink.ID, nil); err == nil {
		t.Fatal("expected nil vesselID error")
	}
	if _, err := svc.EndTenderLink(ctx, tid, actor, parent2, uuid.Nil, nil); err == nil {
		t.Fatal("expected nil linkID error")
	}
	if _, err := svc.EndTenderLink(ctx, tid, actor, parent2, uuid.New(), nil); !errors.Is(err, vessels.ErrTenderLinkNotFound) {
		t.Fatalf("unknown linkID: want ErrTenderLinkNotFound, got %v", err)
	}
	if _, err := svc.ListTenderLinks(ctx, tid, parent2, "invalid", nil); err == nil {
		t.Fatal("expected invalid status error")
	}

	// Cross-town isolation: another town sees zero links even if it uses the same global vessels.
	var otherTid uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('other-tender', 'Other Town') RETURNING id`).Scan(&otherTid); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListTenderLinks(ctx, otherTid, parent1, vessels.TenderLinkStatusActive, nil); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatalf("other town list without usage: want ErrNotFound, got %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($1, $3)`, otherTid, parent1, tender1); err != nil {
		t.Fatal(err)
	}
	otherList, err := svc.ListTenderLinks(ctx, otherTid, parent1, vessels.TenderLinkStatusAll, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherList.Tenders) != 0 || len(otherList.ParentVessels) != 0 {
		t.Fatalf("other town leaked links: %+v", otherList)
	}
	// Town B can even create the opposite direction (tender1 -> parent1) independently of Town A.
	if _, err := svc.CreateTenderLink(ctx, otherTid, vessels.Actor{Email: "other@svc.test"}, vessels.CreateTenderLinkInput{
		ParentVesselID: tender1, TenderVesselID: parent1,
	}); err != nil {
		t.Fatalf("other town independent graph: %v", err)
	}

	// Verify audit and feed rows in tid.
	var auditCount, feedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action IN ('vessel.tender_link.add', 'vessel.tender_link.end')`, tid).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 7 {
		t.Fatalf("audit count: want 7, got %d", auditCount)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND kind IN ('vessel.tender_link_added', 'vessel.tender_link_ended')`, tid).Scan(&feedCount); err != nil {
		t.Fatal(err)
	}
	if feedCount != 7 {
		t.Fatalf("feed count: want 7, got %d", feedCount)
	}
	_ = l2
}
