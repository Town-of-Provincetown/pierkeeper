package inbox

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

func TestCursorRoundTrip(t *testing.T) {
	c := cursor{Unread: true, At: time.Date(2026, 10, 19, 12, 30, 0, 123456789, time.UTC), ID: uuid.New()}
	got, err := parseCursor(formatCursor(c))
	if err != nil || got.Unread != c.Unread || !got.At.Equal(c.At) || got.ID != c.ID {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	for _, bad := range []string{"x", "MXwyMDI2", formatCursor(c)[:5]} {
		if _, err := parseCursor(bad); err == nil {
			t.Fatalf("bad cursor %q accepted", bad)
		}
	}
}

// TestSortKey: unread first, then the newest, then the larger id — the order of the SQL.
func TestSortKey(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	a := cursor{Unread: false, At: t0.Add(3 * time.Hour), ID: uuid.MustParse("00000000-0000-0000-0000-000000000001")}
	b := cursor{Unread: true, At: t0, ID: uuid.MustParse("00000000-0000-0000-0000-000000000002")}
	c := cursor{Unread: true, At: t0.Add(time.Hour), ID: uuid.MustParse("00000000-0000-0000-0000-000000000003")}
	d := cursor{Unread: false, At: t0.Add(3 * time.Hour), ID: uuid.MustParse("00000000-0000-0000-0000-000000000009")}
	list := []cursor{a, b, c, d}
	sort.SliceStable(list, func(i, j int) bool { return before(list[i], list[j]) })
	want := []cursor{c, b, d, a}
	for i := range want {
		if list[i].ID != want[i].ID {
			t.Fatalf("order %d: got %s want %s", i, list[i].ID, want[i].ID)
		}
	}
}

func TestFilterCheck(t *testing.T) {
	long := strings.Repeat("x", MaxQuery+1)
	zero, big := 0, MaxLimit+1
	cases := []struct {
		f     Filter
		admin bool
		field string
	}{
		{Filter{Kind: "nope"}, false, "kind"},
		{Filter{Kind: KindAnnouncement}, true, "kind"},
		{Filter{Q: long}, false, "q"},
		{Filter{Before: "garbage"}, false, "before"},
		{Filter{Limit: &zero}, false, "limit"},
		{Filter{Limit: &big}, true, "limit"},
	}
	for _, tc := range cases {
		_, err := tc.f.check(tc.admin)
		fe, ok := AsError(err)
		if !ok || fe.Field != tc.field {
			t.Fatalf("%+v: %v", tc.f, err)
		}
	}
	a, err := Filter{Kind: KindAnnouncement, Q: "50%_off"}.check(false)
	if err != nil || *a.kind != KindAnnouncement || *a.q != `50\%\_off` || a.limit != DefaultLimit {
		t.Fatalf("ok filter: %+v %v", a, err)
	}
	for _, admin := range []bool{false, true} {
		off, err := Filter{Kind: KindOffice}.check(admin)
		if err != nil || off.kind == nil || *off.kind != KindOffice {
			t.Fatalf("office filter admin=%v: %+v %v", admin, off, err)
		}
	}
}

func TestWords(t *testing.T) {
	at := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	if got := applicationTitle("Mooring permit", "", at, 4); got != "Mooring permit · 2026-0004" {
		t.Fatal(got)
	}
	if got := applicationTitle("Mooring permit", "M-104", at, 4); got != "Mooring permit · M-104" {
		t.Fatal(got)
	}
	if got := snippet("", 2); got != "2 photos" {
		t.Fatal(got)
	}
	if got := snippet(strings.Repeat("a", 200), 0); len([]rune(got)) != MaxSnippet {
		t.Fatalf("snippet length %d", len([]rune(got)))
	}
	if fromRole("hm") != FromStaff || fromRole("owner") != FromResident || fromRole("person") != FromResident || fromRole("system") != FromSystem {
		t.Fatal("fromRole")
	}
	if fromName(FromStaff, "") != "The harbormaster" || fromName(FromStaff, "Boss") != "Boss" || fromName(FromSystem, "Boss") != "PierKeeper" {
		t.Fatal("fromName")
	}
}

func TestCapCount(t *testing.T) {
	if c := capCount(0); c.Unread != 0 || c.Capped {
		t.Fatalf("0: %+v", c)
	}
	if c := capCount(CountCap); c.Unread != CountCap || c.Capped {
		t.Fatalf("at the cap: %+v", c)
	}
	if c := capCount(CountCap + 1); c.Unread != CountCap || !c.Capped {
		t.Fatalf("over the cap: %+v", c)
	}
}

// TestMemberRowStaffName: a resident reads a staff display name, never an email address.
func TestMemberRowStaffName(t *testing.T) {
	for _, c := range []struct{ role, name, want string }{
		{"hm", "boss@ptown.test", "The harbormaster"},
		{"staff", "Boss Admin", "Boss Admin"},
		{"staff", "", "The harbormaster"},
		{"owner", "Jane", "Jane"},
	} {
		got := memberRow(gen.ListInboxForMemberRow{Kind: KindVessel, LastRole: c.role, LastName: c.name})
		if got.LastFromName != c.want {
			t.Fatalf("%s %q: %q", c.role, c.name, got.LastFromName)
		}
	}
	uid := uuid.New()
	mOffice := memberRow(gen.ListInboxForMemberRow{Kind: KindOffice, ID: uid, LastRole: "staff", LastName: "boss@ptown.test"})
	if mOffice.Title != "Harbormaster Office" || mOffice.Link != "/account/messages/office" || mOffice.LastFromName != "The harbormaster" {
		t.Fatalf("member office row: %+v", mOffice)
	}
	aOffice := adminRow(gen.ListInboxForAdminRow{Kind: KindOffice, ID: uid, CounterpartUserID: uid, CounterpartName: "Pat Boater", LastRole: "person", LastName: "Pat Boater"})
	if aOffice.Title != "Harbormaster Office" || aOffice.Link != "/console/messages/people/"+uid.String() || aOffice.LastFromRole != FromResident {
		t.Fatalf("admin office row: %+v", aOffice)
	}
}
