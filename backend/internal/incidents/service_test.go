package incidents

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func testAdminIdentity(tid uuid.UUID) *auth.Identity {
	return &auth.Identity{
		IdentityID: uuid.New(),
		TenantID:   tid,
		Role:       auth.RoleAdmin,
		Email:      "staff@town.test",
	}
}

func TestHelpersAndFieldError(t *testing.T) {
	t.Parallel()

	err := invalidField("title", "Enter title.")
	if err.Error() != "Enter title." {
		t.Fatalf("Error() = %q", err.Error())
	}
	fe, ok := AsFieldError(err)
	if !ok || fe.Field != "title" || !errors.Is(err, ErrInvalidField) {
		t.Fatalf("AsFieldError unexpected: %+v ok=%v", fe, ok)
	}
	if _, ok := AsFieldError(ErrNotFound); ok {
		t.Fatal("AsFieldError matched non-FieldError")
	}

	tid := uuid.New()
	if !isAdminForTenant(testAdminIdentity(tid), tid) {
		t.Fatal("expected admin to be authorized for own tenant")
	}
	if !isAdminForTenant(&auth.Identity{IsPlatformAdmin: true}, tid) {
		t.Fatal("expected superuser to be authorized")
	}
	if isAdminForTenant(nil, tid) || isAdminForTenant(testAdminIdentity(tid), uuid.Nil) {
		t.Fatal("nil actor or zero tenant must fail")
	}
	if isAdminForTenant(testAdminIdentity(tid), uuid.New()) {
		t.Fatal("cross-tenant admin must fail")
	}

	id := uuid.New()
	wantLinks := map[string]string{
		"person":      "/console/users/" + id.String(),
		"vessel":      "/console/vessels/" + id.String(),
		"mooring":     "/console/moorings/" + id.String(),
		"application": "/console/applications/" + id.String(),
		"permit":      "/console/permits/" + id.String(),
		"invoice":     "/console/invoices/" + id.String(),
		"other":       "",
	}
	for kind, want := range wantLinks {
		if got := subjectAdminLink(kind, id); got != want {
			t.Fatalf("subjectAdminLink(%q) = %q, want %q", kind, got, want)
		}
	}

	if tags := subjectsToFeedTags(nil); tags != nil {
		t.Fatalf("subjectsToFeedTags(nil) = %+v", tags)
	}
	tags := subjectsToFeedTags([]Subject{{Kind: "vessel", ID: id}})
	if len(tags) != 1 || tags[0].ID != id {
		t.Fatalf("subjectsToFeedTags = %+v", tags)
	}

	if got := pgUUIDToPtr(pgtype.UUID{}); got != nil {
		t.Fatalf("pgUUIDToPtr(invalid) = %v", got)
	}
	if got := pgUUIDToPtr(pgtype.UUID{Bytes: id, Valid: true}); got == nil || *got != id {
		t.Fatalf("pgUUIDToPtr(valid) = %v", got)
	}
	if got := uuidPtrToPG(nil); got.Valid {
		t.Fatal("uuidPtrToPG(nil) should be invalid")
	}
	nilUUID := uuid.Nil
	if got := uuidPtrToPG(&nilUUID); got.Valid {
		t.Fatal("uuidPtrToPG(Nil) should be invalid")
	}
	if got := uuidPtrToPG(&id); !got.Valid {
		t.Fatal("uuidPtrToPG(id) should be valid")
	}
	if got := pgTimeToPtr(pgtype.Timestamptz{}); got != nil {
		t.Fatal("pgTimeToPtr(invalid) should be nil")
	}
	now := time.Now().UTC()
	if got := pgTimeToPtr(pgtype.Timestamptz{Time: now, Valid: true}); got == nil || !got.Equal(now) {
		t.Fatalf("pgTimeToPtr(valid) = %v", got)
	}
	if got := timePtrToPG(nil); got.Valid {
		t.Fatal("timePtrToPG(nil) should be invalid")
	}
	if got := timePtrToPG(&now); !got.Valid {
		t.Fatal("timePtrToPG(now) should be valid")
	}

	lat, lng := 42.05, -70.18
	badLat, badLng, inf := 95.0, -185.0, math.Inf(1)
	if err := validateCoords(nil, nil); err != nil {
		t.Fatalf("nil coords unexpected err: %v", err)
	}
	if err := validateCoords(&lat, &lng); err != nil {
		t.Fatalf("valid coords unexpected err: %v", err)
	}
	for _, pair := range [][2]*float64{
		{&lat, nil}, {nil, &lng}, {&badLat, &lng}, {&inf, &lng}, {&lat, &badLng}, {&lat, &inf},
	} {
		if err := validateCoords(pair[0], pair[1]); err == nil {
			t.Fatalf("expected validateCoords error for %+v", pair)
		}
	}

	for _, raw := range []string{"", "bad-json", `{"type":"Polygon","coordinates":[]}`, `{"type":"Point","coordinates":[1]}`} {
		la, ln := parseGeoJSONPoint(raw)
		if la != nil || ln != nil {
			t.Fatalf("parseGeoJSONPoint(%q) = %v, %v", raw, la, ln)
		}
	}
	la, ln := parseGeoJSONPoint(`{"type":"Point","coordinates":[-70.18,42.05]}`)
	if la == nil || ln == nil || *la != 42.05 || *ln != -70.18 {
		t.Fatalf("parseGeoJSONPoint valid failed: %v, %v", la, ln)
	}

	if et, err := normalizeEntryType(""); err != nil || et != EntryTypeObservation {
		t.Fatalf("normalizeEntryType empty: %q %v", et, err)
	}
	if it, err := normalizeIncidentType(""); err != nil || it != IncidentTypeOther {
		t.Fatalf("normalizeIncidentType empty: %q %v", it, err)
	}
	if !isValidIncidentStatus(IncidentStatusFiled) || isValidIncidentStatus("bogus") {
		t.Fatal("isValidIncidentStatus mismatch")
	}
	if !isValidSubjectKind("vessel") || isValidSubjectKind("bogus") {
		t.Fatal("isValidSubjectKind mismatch")
	}

	deduped := dedupeUUIDs([]uuid.UUID{uuid.Nil, id, id})
	if len(deduped) != 1 || deduped[0] != id {
		t.Fatalf("dedupeUUIDs = %+v", deduped)
	}
}

func TestServiceValidationAndAuthGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc := NewService(nil, nil)
	tid := uuid.New()
	admin := testAdminIdentity(tid)
	other := testAdminIdentity(uuid.New())
	past := time.Now().UTC().Add(-time.Hour)
	now := time.Now().UTC()
	badLat := 99.0

	// Forbidden guards across methods (zero DB dependency).
	if _, err := svc.CreateEntry(ctx, tid, other, CreateEntryInput{Note: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateEntry forbidden got %v", err)
	}
	if _, err := svc.CreateEntryWithEvidence(ctx, tid, admin, CreateEntryInput{Note: "x"}, nil); err == nil {
		t.Fatal("CreateEntryWithEvidence empty files should fail")
	}
	if _, err := svc.ListEntries(ctx, tid, other, ListEntriesFilter{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ListEntries forbidden got %v", err)
	}
	if _, err := svc.GetEntry(ctx, tid, other, uuid.New()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("GetEntry forbidden got %v", err)
	}
	if _, err := svc.GetEntry(ctx, tid, admin, uuid.Nil); err == nil {
		t.Fatal("GetEntry nil id should fail")
	}
	if _, err := svc.UpdateEntry(ctx, tid, other, uuid.New(), UpdateEntryInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UpdateEntry forbidden got %v", err)
	}
	if _, err := svc.UpdateEntry(ctx, tid, admin, uuid.Nil, UpdateEntryInput{}); err == nil {
		t.Fatal("UpdateEntry nil id should fail")
	}
	if _, err := svc.CorrectEntry(ctx, tid, other, uuid.New(), CreateEntryInput{Note: "x"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CorrectEntry forbidden got %v", err)
	}
	if _, err := svc.CorrectEntry(ctx, tid, admin, uuid.Nil, CreateEntryInput{Note: "x"}); err == nil {
		t.Fatal("CorrectEntry nil id should fail")
	}
	if _, err := svc.AttachEntryEvidence(ctx, tid, other, uuid.New(), EvidenceMetadata{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("AttachEntryEvidence forbidden got %v", err)
	}
	if _, err := svc.AttachEntryEvidence(ctx, tid, admin, uuid.Nil, EvidenceMetadata{}); err == nil {
		t.Fatal("AttachEntryEvidence nil id should fail")
	}
	if _, err := svc.AttachEntryEvidence(ctx, tid, admin, uuid.New(), EvidenceMetadata{Caption: strings.Repeat("a", 305)}); err == nil {
		t.Fatal("AttachEntryEvidence overlong caption should fail")
	}
	if _, err := svc.AttachEntryEvidence(ctx, tid, admin, uuid.New(), EvidenceMetadata{}); !errors.Is(err, attachments.ErrNoStorage) {
		t.Fatalf("AttachEntryEvidence nil storage got %v", err)
	}
	if _, _, _, err := svc.OpenEntryEvidence(ctx, tid, other, uuid.New(), uuid.New(), false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("OpenEntryEvidence forbidden got %v", err)
	}
	if _, _, _, err := svc.OpenEntryEvidence(ctx, tid, admin, uuid.Nil, uuid.New(), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("OpenEntryEvidence nil storage/id got %v", err)
	}

	// CreateEntry / ListEntries / CorrectEntry input validation guards.
	overNote := strings.Repeat("a", 10005)
	overLoc := strings.Repeat("a", 205)
	for _, bad := range []CreateEntryInput{
		{Note: overNote},
		{Note: "ok", LocationText: overLoc},
		{Note: "ok", LocationLat: &badLat, LocationLng: &badLat},
	} {
		if _, err := svc.CreateEntry(ctx, tid, admin, bad); err == nil {
			t.Fatalf("CreateEntry expected validation failure for %+v", bad)
		}
	}
	if _, err := svc.CreateEntryWithEvidence(ctx, tid, admin, CreateEntryInput{Note: "ok"}, []EvidenceMetadata{{Caption: strings.Repeat("c", 301)}}); err == nil {
		t.Fatal("CreateEntryWithEvidence long caption should fail")
	}
	if _, err := svc.CreateEntryWithEvidence(ctx, tid, admin, CreateEntryInput{Note: "ok"}, []EvidenceMetadata{{CollectedLocation: overLoc}}); err == nil {
		t.Fatal("CreateEntryWithEvidence long collectedLocation should fail")
	}
	if _, err := svc.CreateEntryWithEvidence(ctx, tid, admin, CreateEntryInput{Note: "ok"}, []EvidenceMetadata{{EvidenceTag: strings.Repeat("t", 85)}}); err == nil {
		t.Fatal("CreateEntryWithEvidence long evidenceTag should fail")
	}
	if _, err := svc.CreateEntryWithEvidence(ctx, tid, admin, CreateEntryInput{Note: "ok"}, []EvidenceMetadata{{}}); !errors.Is(err, attachments.ErrNoStorage) {
		t.Fatalf("CreateEntryWithEvidence nil storage got %v", err)
	}
	if _, err := svc.ListEntries(ctx, tid, admin, ListEntriesFilter{From: &now, To: &past}); err == nil {
		t.Fatal("ListEntries reversed range should fail")
	}
	if _, err := svc.ListEntries(ctx, tid, admin, ListEntriesFilter{Q: overLoc}); err == nil {
		t.Fatal("ListEntries long query should fail")
	}
	if _, err := svc.UpdateEntry(ctx, tid, admin, uuid.New(), UpdateEntryInput{LocationText: &overLoc}); err == nil {
		t.Fatal("UpdateEntry long location should fail")
	}
	if _, err := svc.CorrectEntry(ctx, tid, admin, uuid.New(), CreateEntryInput{Note: overNote}); err == nil {
		t.Fatal("CorrectEntry long note should fail")
	}
	if _, err := svc.CorrectEntry(ctx, tid, admin, uuid.New(), CreateEntryInput{Note: "ok", LocationText: overLoc}); err == nil {
		t.Fatal("CorrectEntry long loc should fail")
	}
	if _, err := svc.CorrectEntry(ctx, tid, admin, uuid.New(), CreateEntryInput{Note: "ok", LocationLat: &badLat, LocationLng: &badLat}); err == nil {
		t.Fatal("CorrectEntry bad coords should fail")
	}
	if _, err := svc.CreateIncident(ctx, tid, admin, CreateIncidentInput{LocationText: overLoc}); err == nil {
		t.Fatal("CreateIncident long location should fail")
	}
	if _, err := svc.CreateIncident(ctx, tid, admin, CreateIncidentInput{WeatherText: overLoc}); err == nil {
		t.Fatal("CreateIncident long weather should fail")
	}
	if _, err := svc.RecordCustodyTransfer(ctx, tid, admin, uuid.New(), CreateCustodyTransferInput{
		ItemLabel: "Bolt", EvidenceTag: strings.Repeat("t", 85), FromCustodian: "A", ToCustodian: "B",
	}); err == nil {
		t.Fatal("RecordCustodyTransfer long tag should fail")
	}
	if _, err := svc.RecordCustodyTransfer(ctx, tid, admin, uuid.New(), CreateCustodyTransferInput{
		ItemLabel: "Bolt", FromCustodian: overLoc, ToCustodian: "B",
	}); err == nil {
		t.Fatal("RecordCustodyTransfer long fromCustodian should fail")
	}

	// Incident / Custody / Report / Share forbidden and ID/length guards.
	if _, err := svc.CreateIncident(ctx, tid, other, CreateIncidentInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("CreateIncident forbidden got %v", err)
	}
	if _, err := svc.ListIncidents(ctx, tid, other, ListIncidentsFilter{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ListIncidents forbidden got %v", err)
	}
	if _, err := svc.ListIncidents(ctx, tid, admin, ListIncidentsFilter{Q: overLoc}); err == nil {
		t.Fatal("ListIncidents long q should fail")
	}
	if _, err := svc.GetIncident(ctx, tid, other, uuid.New()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("GetIncident forbidden got %v", err)
	}
	if _, err := svc.GetIncident(ctx, tid, admin, uuid.Nil); err == nil {
		t.Fatal("GetIncident nil id should fail")
	}
	if _, err := svc.UpdateIncident(ctx, tid, other, uuid.New(), UpdateIncidentInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UpdateIncident forbidden got %v", err)
	}
	if _, err := svc.UpdateIncident(ctx, tid, admin, uuid.Nil, UpdateIncidentInput{}); err == nil {
		t.Fatal("UpdateIncident nil id should fail")
	}
	if _, err := svc.LinkEntries(ctx, tid, other, uuid.New(), []uuid.UUID{uuid.New()}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("LinkEntries forbidden got %v", err)
	}
	if _, err := svc.LinkEntries(ctx, tid, admin, uuid.Nil, []uuid.UUID{uuid.New()}); err == nil {
		t.Fatal("LinkEntries nil id should fail")
	}
	if _, err := svc.UnlinkEntry(ctx, tid, other, uuid.New(), uuid.New()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UnlinkEntry forbidden got %v", err)
	}
	if _, err := svc.UnlinkEntry(ctx, tid, admin, uuid.Nil, uuid.New()); err == nil {
		t.Fatal("UnlinkEntry nil id should fail")
	}
	if _, err := svc.AttachIncidentEvidence(ctx, tid, other, uuid.New(), EvidenceMetadata{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("AttachIncidentEvidence forbidden got %v", err)
	}
	if _, err := svc.AttachIncidentEvidence(ctx, tid, admin, uuid.Nil, EvidenceMetadata{}); err == nil {
		t.Fatal("AttachIncidentEvidence nil id should fail")
	}
	if _, err := svc.AttachIncidentEvidence(ctx, tid, admin, uuid.New(), EvidenceMetadata{Caption: strings.Repeat("a", 305)}); err == nil {
		t.Fatal("AttachIncidentEvidence long caption should fail")
	}
	if _, err := svc.AttachIncidentEvidence(ctx, tid, admin, uuid.New(), EvidenceMetadata{}); !errors.Is(err, attachments.ErrNoStorage) {
		t.Fatalf("AttachIncidentEvidence nil storage got %v", err)
	}
	if _, _, _, err := svc.OpenIncidentEvidence(ctx, tid, other, uuid.New(), uuid.New(), false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("OpenIncidentEvidence forbidden got %v", err)
	}
	if _, _, _, err := svc.OpenIncidentEvidence(ctx, tid, admin, uuid.Nil, uuid.New(), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("OpenIncidentEvidence nil id got %v", err)
	}
	if _, err := svc.RecordCustodyTransfer(ctx, tid, other, uuid.New(), CreateCustodyTransferInput{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("RecordCustodyTransfer forbidden got %v", err)
	}
	if _, err := svc.RecordCustodyTransfer(ctx, tid, admin, uuid.Nil, CreateCustodyTransferInput{}); err == nil {
		t.Fatal("RecordCustodyTransfer nil id should fail")
	}
	if _, err := svc.RecordCustodyTransfer(ctx, tid, admin, uuid.New(), CreateCustodyTransferInput{
		ItemLabel: overLoc, FromCustodian: "a", ToCustodian: "b",
	}); err == nil {
		t.Fatal("RecordCustodyTransfer long itemLabel should fail")
	}
	if _, err := svc.FileReport(ctx, tid, other, uuid.New(), nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("FileReport forbidden got %v", err)
	}
	if _, err := svc.FileReport(ctx, tid, admin, uuid.Nil, nil); err == nil {
		t.Fatal("FileReport nil id should fail")
	}
	if _, err := svc.ListShareTargets(ctx, tid, other); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ListShareTargets forbidden got %v", err)
	}
	if _, err := svc.ApproveShare(ctx, tid, other, uuid.New(), uuid.New(), uuid.New(), nil, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ApproveShare forbidden got %v", err)
	}
	if _, err := svc.ApproveShare(ctx, tid, admin, uuid.Nil, uuid.New(), uuid.New(), nil, ""); err == nil {
		t.Fatal("ApproveShare nil report should fail")
	}
	if _, err := svc.ApproveShare(ctx, tid, admin, uuid.New(), uuid.New(), uuid.New(), nil, strings.Repeat("n", 1005)); err == nil {
		t.Fatal("ApproveShare long note should fail")
	}
	if _, err := svc.RevokeShare(ctx, tid, other, uuid.New(), uuid.New(), ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("RevokeShare forbidden got %v", err)
	}
	if _, err := svc.RevokeShare(ctx, tid, admin, uuid.Nil, uuid.New(), ""); err == nil {
		t.Fatal("RevokeShare nil id should fail")
	}
	if _, err := svc.RevokeShare(ctx, tid, admin, uuid.New(), uuid.New(), strings.Repeat("r", 505)); err == nil {
		t.Fatal("RevokeShare long reason should fail")
	}
	if _, err := svc.ListSharedReports(ctx, tid, other); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ListSharedReports forbidden got %v", err)
	}
	if _, err := svc.GetSharedReport(ctx, tid, other, uuid.New()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("GetSharedReport forbidden got %v", err)
	}
	if _, err := svc.GetSharedReport(ctx, tid, admin, uuid.Nil); err == nil {
		t.Fatal("GetSharedReport nil id should fail")
	}
	if _, _, _, err := svc.OpenSharedAttachment(ctx, tid, other, uuid.New(), uuid.New(), false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("OpenSharedAttachment forbidden got %v", err)
	}
	if _, _, _, err := svc.OpenSharedAttachment(ctx, tid, admin, uuid.Nil, uuid.New(), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("OpenSharedAttachment nil id got %v", err)
	}
}
