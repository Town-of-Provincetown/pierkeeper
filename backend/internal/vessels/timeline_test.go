package vessels

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Pure tests of the conversation and timeline rules.

func TestTimelineVisibleTo(t *testing.T) {
	ptown, glou := uuid.New(), uuid.New()
	owner := Photo{ID: uuid.New(), Source: SourceOwner}
	shared := Photo{ID: uuid.New(), Source: SourceHarbormaster, TenantID: &ptown, SharedWithOwner: true}
	private := Photo{ID: uuid.New(), Source: SourceHarbormaster, TenantID: &ptown}

	// A message: the owner never receives a private photo.
	msg := TimelineEntry{Kind: TimelineMessage, Message: &VesselMessage{Body: "Look", Photos: []Photo{shared, private}}}
	got, ok := timelineVisibleTo(ViewerOwner(), msg)
	if !ok || len(got.Message.Photos) != 1 || got.Message.Photos[0].ID != shared.ID {
		t.Fatalf("owner message: %v %+v", ok, got.Message)
	}
	if len(msg.Message.Photos) != 2 {
		t.Fatal("the rule must not change the input entry")
	}
	if got, ok := timelineVisibleTo(ViewerTenant(ptown), msg); !ok || len(got.Message.Photos) != 2 {
		t.Fatal("ptown staff see both")
	}
	// A message with no body whose photos are all hidden is hidden.
	bare := TimelineEntry{Kind: TimelineMessage, Message: &VesselMessage{Photos: []Photo{private}}}
	if _, ok := timelineVisibleTo(ViewerOwner(), bare); ok {
		t.Fatal("an empty message with only private photos must be hidden from the owner")
	}

	// A photos entry: private photos only → hidden for the owner; another municipality sees
	// only the owner's photo.
	ph := TimelineEntry{Kind: TimelinePhotos, Photos: []Photo{private}}
	if _, ok := timelineVisibleTo(ViewerOwner(), ph); ok {
		t.Fatal("private photos are not shown to the owner")
	}
	mixed := TimelineEntry{Kind: TimelinePhotos, Photos: []Photo{owner, shared, private}}
	if got, ok := timelineVisibleTo(ViewerTenant(glou), mixed); !ok || len(got.Photos) != 1 || got.Photos[0].ID != owner.ID {
		t.Fatalf("another municipality: %+v", got.Photos)
	}

	// A record entry is shown to both sides.
	rec := TimelineEntry{Kind: TimelinePermit, Title: "x"}
	if _, ok := timelineVisibleTo(ViewerOwner(), rec); !ok {
		t.Fatal("a record entry is shown to the owner")
	}
	if _, ok := timelineVisibleTo(ViewerTenant(ptown), rec); !ok {
		t.Fatal("a record entry is shown to staff")
	}
}

func TestOwnerFacing(t *testing.T) {
	staffID := uuid.New()
	for _, c := range []struct{ role, name, want string }{
		{AuthorStaff, "Boss Admin", "Boss Admin"},
		{AuthorStaff, "boss@ptown.test", "The harbormaster"},
		{AuthorSystem, "", "The harbormaster"},
		{AuthorOwner, "owner@x.test", "owner@x.test"},
	} {
		m := ownerFacing(VesselMessage{AuthorRole: c.role, AuthorName: c.name, AuthorUserID: &staffID})
		if m.AuthorName != c.want {
			t.Fatalf("%s %q: %q", c.role, c.name, m.AuthorName)
		}
		if (c.role == AuthorOwner) != (m.AuthorUserID != nil) {
			t.Fatalf("%s: the author id is for owner messages only: %v", c.role, m.AuthorUserID)
		}
	}
}

func TestCheckMessage(t *testing.T) {
	if _, err := checkMessage("  ", nil); err != ErrMessageEmpty {
		t.Fatalf("empty: %v", err)
	}
	if b, err := checkMessage("", []uuid.UUID{uuid.New()}); err != nil || b != "" {
		t.Fatalf("photo only: %q %v", b, err)
	}
	if b, err := checkMessage("  Hi  ", nil); err != nil || b != "Hi" {
		t.Fatalf("trim: %q %v", b, err)
	}
	if _, err := checkMessage(strings.Repeat("é", MaxMessageLen+1), nil); err != ErrMessageTooLong {
		t.Fatalf("too long: %v", err)
	}
	if _, err := checkMessage(strings.Repeat("é", MaxMessageLen), nil); err != nil {
		t.Fatalf("at the limit (runes, not bytes): %v", err)
	}
	twelve := make([]uuid.UUID, 12)
	for i := range twelve {
		twelve[i] = uuid.New()
	}
	if _, err := checkMessage("x", twelve); err != nil {
		t.Fatalf("12 photos should pass: %v", err)
	}
	fifty := make([]uuid.UUID, MaxMessagePhotos)
	for i := range fifty {
		fifty[i] = uuid.New()
	}
	if _, err := checkMessage("x", fifty); err != nil {
		t.Fatalf("50 photos should pass: %v", err)
	}
	many := make([]uuid.UUID, MaxMessagePhotos+1)
	if _, err := checkMessage("x", many); err != ErrTooManyMsgPhotos {
		t.Fatalf("too many photos: %v", err)
	}
	a := uuid.New()
	if ids := cleanPhotoIDs([]uuid.UUID{a, uuid.Nil, a}); len(ids) != 1 || ids[0] != a {
		t.Fatalf("cleanPhotoIDs: %v", ids)
	}
}

func TestChatSentences(t *testing.T) {
	if s := photosSharedSentence(1); s != "The harbormaster shared 1 photo." {
		t.Fatal(s)
	}
	if s := photosSharedSentence(3); s != "The harbormaster shared 3 photos." {
		t.Fatal(s)
	}
	if s := staffMessageSentence("Boss", "Sea Breeze", "Jane", 2, true); s != "Boss sent a message about Sea Breeze to Jane with 2 photos and asked for a reply" {
		t.Fatal(s)
	}
	if s := staffMessageSentence("Boss", "Sea Breeze", "Jane", 0, false); s != "Boss sent a message about Sea Breeze to Jane" {
		t.Fatal(s)
	}
	if s := ownerMessageSentence("Jane", "Sea Breeze", "Fixed it", 1); s != "Jane wrote about Sea Breeze: “Fixed it” (1 photo)" {
		t.Fatal(s)
	}
	if !fromOtherSide(false, AuthorSystem) || !fromOtherSide(false, AuthorStaff) || fromOtherSide(false, AuthorOwner) {
		t.Fatal("owner side: staff and system are the other side")
	}
	if !fromOtherSide(true, AuthorOwner) || fromOtherSide(true, AuthorStaff) || fromOtherSide(true, AuthorSystem) {
		t.Fatal("staff side: only the owner is the other side")
	}
	e := VesselMessageEmail{PhotoCount: 7, Inline: make([]auth.InlineImage, MaxInlinePhotos)}
	if e.MorePhotos() != 2 {
		t.Fatalf("MorePhotos = %d", e.MorePhotos())
	}
}

func TestRecordEntryAndGroups(t *testing.T) {
	appID, permitID := uuid.New(), uuid.New()
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	row := gen.ListVesselTimelineRecordsRow{
		Kind: "applied", At: pgtype.Timestamptz{Time: at, Valid: true}, ApplicationID: appID,
		TypeName: "Mooring permit", ApplicationNumber: 4, ApplicationCreatedAt: pgtype.Timestamptz{Time: at, Valid: true},
	}
	e := recordEntry(row, false)
	if e.Kind != TimelineApplication || e.Title != "Applied for a Mooring permit (2026-0004)" || e.Link != "/permits/"+appID.String() {
		t.Fatalf("applied: %+v", e)
	}
	row.Kind, row.PermitID, row.PermitNumber = "granted", pgtype.UUID{Bytes: permitID, Valid: true}, "M-104"
	e = recordEntry(row, true)
	if e.Kind != TimelinePermit || e.Title != "Granted, permit M-104" || e.Link != "/admin/permits/M-104" || *e.PermitID != permitID {
		t.Fatalf("granted: %+v", e)
	}
	row.Kind = "expired"
	if e := recordEntry(row, false); e.Title != "Permit M-104 expired" {
		t.Fatal(e.Title)
	}
	row.Kind, row.PermitNumber = "revoked", ""
	if e := recordEntry(row, false); e.Title != "Revoked the permit" {
		t.Fatal(e.Title)
	}
	row.TypeName = "Kayak rack"
	row.Kind = "withdrawn"
	if e := recordEntry(row, false); e.Kind != TimelineApplication || e.Title != "Application 2026-0004: withdrawn" {
		t.Fatalf("withdrawal: %+v", e)
	}
	row.Kind = "applied"
	if e := recordEntry(row, false); !strings.HasPrefix(e.Title, "Applied for a Kayak rack permit") {
		t.Fatal(e.Title)
	}

	tid := uuid.New()
	boss, deputy := "Boss", "Deputy"
	day1 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	ps := []Photo{
		{ID: uuid.New(), Source: SourceOwner, CreatedAt: day1.Add(2 * time.Hour)},
		{ID: uuid.New(), Source: SourceOwner, CreatedAt: day1},
		{ID: uuid.New(), Source: SourceHarbormaster, TenantID: &tid, UploadedByName: &boss, CreatedAt: day1.Add(time.Hour)},
		{ID: uuid.New(), Source: SourceHarbormaster, TenantID: &tid, UploadedByName: &deputy, CreatedAt: day1.Add(time.Hour)},
		{ID: uuid.New(), Source: SourceOwner, CreatedAt: day1.Add(48 * time.Hour)},
	}
	g := groupPhotos(ps)
	if len(g) != 4 {
		t.Fatalf("groups = %d, want 4 (owner day 1, Boss, Deputy, owner day 3)", len(g))
	}
	if len(g[0].Photos) != 2 || !g[0].At.Equal(day1) || g[0].PhotosSource != SourceOwner {
		t.Fatalf("first group: %+v", g[0])
	}
}
