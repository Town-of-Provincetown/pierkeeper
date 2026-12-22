package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

type feedSubject struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Link string `json:"link"`
}

type feedItem struct {
	ID            int64          `json:"id"`
	OccurredAt    time.Time      `json:"occurredAt"`
	RecordedAt    time.Time      `json:"recordedAt"`
	Kind          string         `json:"kind"`
	Category      string         `json:"category"`
	Prominence    string         `json:"prominence"`
	ActorKind     string         `json:"actorKind"`
	ActorUserID   *string        `json:"actorUserId"`
	ActorName     string         `json:"actorName"`
	SubjectUserID *string        `json:"subjectUserId"`
	SubjectName   string         `json:"subjectName"`
	VesselID      *string        `json:"vesselId"`
	VesselName    string         `json:"vesselName"`
	MooringID     *string        `json:"mooringId"`
	ApplicationID *string        `json:"applicationId"`
	PermitID      *string        `json:"permitId"`
	InvoiceID     *string        `json:"invoiceId"`
	Subjects      []feedSubject  `json:"subjects"`
	Summary       string         `json:"summary"`
	Link          string         `json:"link"`
	Detail        map[string]any `json:"detail"`
}

type feedPage struct {
	Items            []feedItem `json:"items"`
	LatestRecordedAt time.Time  `json:"latestRecordedAt"`
	NextBefore       *int64     `json:"nextBefore"`
	NextSinceKey     *string    `json:"nextSinceKey"`
}

// TestActivityFeedReadE2E covers GET /admin/activity and /admin/activity/counts: the order,
// paging, every filter, the live window (an out-of-order commit and a window larger than
// one page), the refusals, and who may read (a resident 403, the apex 404, another
// municipality isolated).
func TestActivityFeedReadE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/register", obj("email", "feed-res@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	var res uuid.UUID
	e.giveRecord(t, "feed-res@x.test")
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM users WHERE email='feed-res@x.test'`).Scan(&res); err != nil {
		t.Fatalf("resident id: %v", err)
	}
	boss := e.ownerID
	vessel := uuid.New()

	// Another municipality with its own row.
	var other uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('glouc','Gloucester') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	rec := func(tid uuid.UUID, ev feed.Event) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error { return feed.Record(ctx, q, tid, ev) }); err != nil {
			t.Fatalf("record %s: %v", ev.Kind, err)
		}
	}
	at := func(d time.Duration) *time.Time { v := time.Now().UTC().Add(d); return &v }
	rec(other, feed.Event{Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorName: "Glouc Admin", Summary: "Gloucester secret sale"})

	// The sign-in and the sign-up above wrote their own rows. Start from an empty feed, so the
	// checks below see only the rows this test writes.
	if _, err := e.superPool.Exec(ctx, `DELETE FROM activity_feed WHERE tenant_id=$1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	// Five rows in Provincetown, in id order.
	rec(e.tenantID, feed.Event{Kind: "application.submitted", ActorKind: feed.ActorResident, ActorUserID: &res, SubjectUserID: &res,
		Summary: "feed-res@x.test applied for a Kayak rack permit", Link: "/admin/permits/x", OccurredAt: at(-3 * time.Hour)})
	rec(e.tenantID, feed.Event{Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorUserID: &boss, SubjectUserID: &res,
		VesselID: &vessel, VesselName: "Sea Breeze", Summary: "Boss Admin sent a message", Detail: map[string]any{"chars": 12},
		OccurredAt: at(-2 * time.Hour)})
	rec(e.tenantID, feed.Event{Kind: "email.opened", ActorKind: feed.ActorSystem, SubjectUserID: &res,
		Summary: "Opened the email Your permit", OccurredAt: at(-1 * time.Hour)})
	rec(e.tenantID, feed.Event{Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &boss, SubjectName: "Bob Smith",
		Summary: "Recorded $50.00 for 100% of the fee"})
	rec(e.tenantID, feed.Event{Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorUserID: &boss,
		Summary: "Sold 1000 bags of ice"})

	read := func(c *client, v url.Values) feedPage {
		t.Helper()
		r := c.get("/api/v1/admin/activity?" + v.Encode())
		if r.StatusCode != 200 {
			r.Body.Close()
			t.Fatalf("activity %s: %d", v.Encode(), r.StatusCode)
		}
		var p feedPage
		decode(t, r, &p)
		return p
	}
	q := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	kinds := func(p feedPage) []string {
		var out []string
		for _, it := range p.Items {
			out = append(out, it.Kind)
		}
		return out
	}
	want := func(name string, p feedPage, ks ...string) {
		t.Helper()
		if got := kinds(p); strings.Join(got, ",") != strings.Join(ks, ",") {
			t.Fatalf("%s: got %v, want %v", name, got, ks)
		}
	}

	// 1. Newest first; the other municipality's row is not there; the fields come through.
	all := read(admin, q())
	want("newest", all, "sale.recorded", "payment.received", "email.opened", "message.from_staff", "application.submitted")
	if all.NextBefore != nil || all.NextSinceKey != nil || all.LatestRecordedAt.IsZero() {
		t.Fatalf("first page cursors: %+v", all)
	}
	msg := all.Items[3]
	if msg.Category != "messages" || msg.Prominence != "major" || msg.ActorKind != "staff" || msg.ActorName != "Boss Admin" ||
		msg.SubjectName != "feed-res@x.test" || msg.VesselName != "Sea Breeze" || msg.VesselID == nil || *msg.VesselID != vessel.String() ||
		msg.ActorUserID == nil || *msg.ActorUserID != boss.String() || msg.Detail["chars"] != float64(12) {
		t.Fatalf("message row: %+v", msg)
	}
	if all.Items[2].Prominence != "minor" || all.Items[2].ActorName != "System" || all.Items[4].Link != "/admin/permits/x" {
		t.Fatalf("rows: %+v", all.Items)
	}

	// 2. Oldest first.
	want("oldest", read(admin, q("order", "oldest")), "application.submitted", "message.from_staff", "email.opened", "payment.received", "sale.recorded")

	// 3. Paging with before: newest pages go back, oldest pages go forward.
	p1 := read(admin, q("limit", "2"))
	want("page 1", p1, "sale.recorded", "payment.received")
	if p1.NextBefore == nil || *p1.NextBefore != p1.Items[1].ID {
		t.Fatalf("page 1 nextBefore: %v", p1.NextBefore)
	}
	p2 := read(admin, q("limit", "2", "before", fmt.Sprint(*p1.NextBefore)))
	want("page 2", p2, "email.opened", "message.from_staff")
	p3 := read(admin, q("limit", "2", "before", fmt.Sprint(*p2.NextBefore)))
	want("page 3", p3, "application.submitted")
	if p3.NextBefore != nil {
		t.Fatalf("last page has nextBefore %d", *p3.NextBefore)
	}
	o1 := read(admin, q("limit", "3", "order", "oldest"))
	want("oldest page 1", o1, "application.submitted", "message.from_staff", "email.opened")
	o2 := read(admin, q("limit", "3", "order", "oldest", "before", fmt.Sprint(*o1.NextBefore)))
	want("oldest page 2", o2, "payment.received", "sale.recorded")
	if o2.NextBefore != nil {
		t.Fatal("oldest last page has nextBefore")
	}

	// 4. Filters.
	want("person resident (actor or subject)", read(admin, q("person", res.String())), "email.opened", "message.from_staff", "application.submitted")
	want("person admin", read(admin, q("person", boss.String())), "sale.recorded", "payment.received", "message.from_staff")
	want("vessel", read(admin, q("vessel", vessel.String())), "message.from_staff")
	want("categories", read(admin, q("categories", "applications, messages")), "message.from_staff", "application.submitted")
	want("minor hidden", read(admin, q("minor", "false")), "sale.recorded", "payment.received", "message.from_staff", "application.submitted")
	want("from/to", read(admin, q("from", at(-150*time.Minute).Format(time.RFC3339), "to", at(-30*time.Minute).Format(time.RFC3339))),
		"email.opened", "message.from_staff")
	want("q literal %", read(admin, q("q", "100%")), "payment.received")
	want("q vessel name", read(admin, q("q", "sea breeze")), "message.from_staff")
	want("q subject name", read(admin, q("q", "Bob")), "payment.received")
	want("q no match", read(admin, q("q", "Gloucester")))

	// 5. Refusals: 400 with the field.
	refused := func(v url.Values, field string) {
		t.Helper()
		r := admin.get("/api/v1/admin/activity?" + v.Encode())
		var body struct {
			Message string  `json:"message"`
			Field   *string `json:"field"`
		}
		code := r.StatusCode
		decode(t, r, &body)
		if code != 400 || body.Field == nil || *body.Field != field || body.Message == "" {
			t.Fatalf("%s: want 400 field %s, got %d %+v", v.Encode(), field, code, body)
		}
	}
	refused(q("categories", "applications,parking"), "categories")
	refused(q("q", strings.Repeat("x", 101)), "q")
	refused(q("limit", "0"), "limit")
	refused(q("limit", "201"), "limit")
	refused(q("from", at(time.Hour).Format(time.RFC3339), "to", at(-time.Hour).Format(time.RFC3339)), "from")
	refused(q("sinceKey", "x|1"), "sinceKey")
	refused(q("since", at(-time.Hour).Format(time.RFC3339), "sinceKey", "not-a-key"), "sinceKey")
	refused(q("since", at(-time.Hour).Format(time.RFC3339), "before", "5"), "before")

	// 6. Counts: every category, under the same filters.
	counts := func(v url.Values) map[string]int {
		t.Helper()
		r := admin.get("/api/v1/admin/activity/counts?" + v.Encode())
		if r.StatusCode != 200 {
			t.Fatalf("counts: %d", r.StatusCode)
		}
		var c struct {
			Counts map[string]int `json:"counts"`
		}
		decode(t, r, &c)
		return c.Counts
	}
	c := counts(q())
	if c["applications"] != 1 || c["messages"] != 1 || c["email"] != 1 || c["payments"] != 1 || c["sales"] != 1 ||
		c["setup"] != 0 || len(c) != len(feed.Categories) {
		t.Fatalf("counts: %v", c)
	}
	if c := counts(q("minor", "false")); c["email"] != 0 || c["sales"] != 1 {
		t.Fatalf("counts without minor: %v", c)
	}
	if c := counts(q("person", res.String())); c["applications"] != 1 || c["payments"] != 0 {
		t.Fatalf("counts by person: %v", c)
	}

	// 7. The live window returns a row whose id is LOWER than one already returned: tx A
	// inserts first (the lower id) but commits after tx B.
	since := all.LatestRecordedAt.Add(-5 * time.Minute)
	live := func(extra ...string) feedPage {
		v := q(extra...)
		v.Set("since", since.Format(time.RFC3339Nano))
		return read(admin, v)
	}
	inserted, release, doneA := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		doneA <- e.store.WithTenantTx(ctx, e.tenantID, func(q *gen.Queries) error {
			if err := feed.Record(ctx, q, e.tenantID, feed.Event{Kind: "permit.renewed", ActorKind: feed.ActorResident, ActorUserID: &res, Summary: "Slow commit A"}); err != nil {
				close(inserted)
				return err
			}
			close(inserted)
			<-release
			return nil
		})
	}()
	<-inserted
	rec(e.tenantID, feed.Event{Kind: "permit.revoked", ActorKind: feed.ActorStaff, ActorUserID: &boss, Summary: "Fast commit B"})
	find := func(p feedPage, summary string) *feedItem {
		for i := range p.Items {
			if p.Items[i].Summary == summary {
				return &p.Items[i]
			}
		}
		return nil
	}
	first := live()
	b := find(first, "Fast commit B")
	if b == nil || find(first, "Slow commit A") != nil {
		t.Fatalf("first poll: want B and not A, got %v", kinds(first))
	}
	close(release)
	if err := <-doneA; err != nil {
		t.Fatalf("tx A: %v", err)
	}
	second := live()
	a := find(second, "Slow commit A")
	if a == nil || find(second, "Fast commit B") == nil {
		t.Fatalf("second poll: want A and B, got %v", kinds(second))
	}
	if a.ID >= b.ID {
		t.Fatalf("A should have the lower id: A %d, B %d", a.ID, b.ID)
	}
	// The window is in (recordedAt, id) order and honors the filters.
	for i := 1; i < len(second.Items); i++ {
		x, y := second.Items[i-1], second.Items[i]
		if x.RecordedAt.After(y.RecordedAt) || (x.RecordedAt.Equal(y.RecordedAt) && x.ID > y.ID) {
			t.Fatalf("live order broken at %d: %+v %+v", i, x, y)
		}
	}
	if p := live("categories", "permits"); len(p.Items) != 2 {
		t.Fatalf("live with a category: %v", kinds(p))
	}

	// 8. More than 500 rows in the window: the first page stops at 500 with nextSinceKey; the
	// next page has the rest AND a row written after the first page was read.
	mark := read(admin, q("limit", "1")).LatestRecordedAt
	if err := e.store.WithTenantTx(ctx, e.tenantID, func(q *gen.Queries) error {
		for i := range 501 {
			if err := feed.Record(ctx, q, e.tenantID, feed.Event{Kind: "email.delivered", ActorKind: feed.ActorSystem,
				Summary: fmt.Sprintf("Burst %d", i)}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("burst: %v", err)
	}
	burst := func(key string) feedPage {
		v := q("since", mark.Format(time.RFC3339Nano))
		if key != "" {
			v.Set("sinceKey", key)
		}
		return read(admin, v)
	}
	b1 := burst("")
	if len(b1.Items) != feed.SinceLimit || b1.NextSinceKey == nil || b1.Items[0].Summary != "Burst 0" || b1.Items[499].Summary != "Burst 499" {
		t.Fatalf("burst page 1: %d items, key %v", len(b1.Items), b1.NextSinceKey)
	}
	rec(e.tenantID, feed.Event{Kind: "person.signed_in", ActorKind: feed.ActorResident, ActorUserID: &res, Summary: "After the burst"})
	b2 := burst(*b1.NextSinceKey)
	if len(b2.Items) != 2 || b2.Items[0].Summary != "Burst 500" || b2.Items[1].Summary != "After the burst" || b2.NextSinceKey != nil {
		t.Fatalf("burst page 2: %+v", b2)
	}

	// 9. A resident gets 403; the apex has no feed (404).
	for _, path := range []string{"/api/v1/admin/activity", "/api/v1/admin/activity/counts"} {
		r := resident.get(path)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("resident %s: %d, want 403", path, r.StatusCode)
		}
	}
	if _, err := e.superPool.Exec(ctx, `UPDATE identities SET is_platform_admin = true WHERE id = (SELECT identity_id FROM identity_emails WHERE email = $1)`, e.adminEmail); err != nil {
		t.Fatal(err)
	}
	apex := e.client(t, "")
	apex.ensureCSRF()
	if r := apex.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("apex login: %d", r.StatusCode)
	}
	for _, path := range []string{"/api/v1/admin/activity", "/api/v1/admin/activity/counts"} {
		r := apex.get(path)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("apex %s: %d, want 403", path, r.StatusCode)
		}
	}
}

// TestActivityVesselsForPersonE2E covers GET /admin/activity/vessels (#826): the vessels a
// person owns and the vessels in the person's stories, one time each. Unrelated vessels, other
// municipalities and residents get nothing.
func TestActivityVesselsForPersonE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	id := func(sql string, args ...any) uuid.UUID {
		t.Helper()
		var out uuid.UUID
		if err := e.superPool.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	person := func(name string) (ident, member uuid.UUID) {
		t.Helper()
		ident = id(`INSERT INTO identities (status, display_name) VALUES ('active', $1) RETURNING id`, name)
		member = id(`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`, e.tenantID, ident)
		return ident, member
	}
	annIdent, ann := person("Ann Owner")
	benIdent, ben := person("Ben Other")
	camIdent, cam := person("Cam None")
	vesselType := id(`INSERT INTO vessel_types (tenant_id, name, slug) VALUES ($1, 'Test type', 'test-type-826') RETURNING id`, e.tenantID)
	vessel := func(owner uuid.UUID, name string, used bool) uuid.UUID {
		t.Helper()
		v := id(`INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
			VALUES ($1, $2, $3, 'Test type', 'test-type-826', $4, 20) RETURNING id`, e.tenantID, owner, vesselType, name)
		if used {
			if _, err := e.superPool.Exec(ctx, `INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2)`, e.tenantID, v); err != nil {
				t.Fatal(err)
			}
		}
		return v
	}
	own := vessel(annIdent, "Alpha", true)
	vessel(annIdent, "Elsewhere", false) // not used at this municipality
	past := vessel(benIdent, "Bravo", true)
	tagged := vessel(benIdent, "Charlie", true)
	vessel(benIdent, "Unrelated", true)
	gone := uuid.New() // no vessel record: only the stories name it

	rec := func(tid uuid.UUID, ev feed.Event) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error { return feed.Record(ctx, q, tid, ev) }); err != nil {
			t.Fatalf("record %s: %v", ev.Kind, err)
		}
	}
	staff := func(ev feed.Event) feed.Event {
		ev.Kind, ev.ActorKind, ev.ActorUserID = "message.from_staff", feed.ActorStaff, &e.ownerID
		return ev
	}
	// Two stories name the same vessel, and one story names Ann's own vessel.
	rec(e.tenantID, staff(feed.Event{SubjectUserID: &ann, VesselID: &past, VesselName: "Old Bravo", Summary: "First story"}))
	rec(e.tenantID, staff(feed.Event{SubjectUserID: &ann, VesselID: &past, VesselName: "Bravo", Summary: "Second story"}))
	rec(e.tenantID, staff(feed.Event{SubjectUserID: &ann, VesselID: &own, VesselName: "Alpha", Summary: "Own vessel"}))
	rec(e.tenantID, staff(feed.Event{SubjectUserID: &ann, VesselID: &gone, VesselName: "Delta", Summary: "Removed vessel"}))
	// Only tags link this story to Ann and to the vessel.
	rec(e.tenantID, staff(feed.Event{Summary: "Tagged story", Subjects: []feed.SubjectTag{
		{Kind: feed.SubjectPerson, ID: ann}, {Kind: feed.SubjectVessel, ID: tagged},
	}}))

	names := func(member uuid.UUID) []string {
		t.Helper()
		r := admin.get("/api/v1/admin/activity/vessels?person=" + member.String())
		if r.StatusCode != http.StatusOK {
			r.Body.Close()
			t.Fatalf("vessels: %d", r.StatusCode)
		}
		var rows []struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			OwnerName string `json:"ownerName"`
		}
		decode(t, r, &rows)
		if rows == nil {
			t.Fatal("vessels: want a list, got null")
		}
		out := make([]string, 0, len(rows))
		for _, v := range rows {
			out = append(out, v.Name+"/"+v.OwnerName)
		}
		return out
	}
	want := []string{"Alpha/Ann Owner", "Bravo/Ben Other", "Charlie/Ben Other", "Delta/"}
	if got := names(ann); !slices.Equal(got, want) {
		t.Fatalf("Ann's vessels: %v, want %v", got, want)
	}
	// The stories about Ann do not change Ben's list.
	if got := names(ben); !slices.Equal(got, []string{"Bravo/Ben Other", "Charlie/Ben Other", "Unrelated/Ben Other"}) {
		t.Fatalf("Ben's vessels: %v", got)
	}
	if got := names(cam); len(got) != 0 {
		t.Fatalf("a person with no vessels and no stories: %v, want none", got)
	}

	// The same person has a story in another municipality. It stays there.
	other := id(`INSERT INTO tenants (slug, name) VALUES ('glouc-826', 'Gloucester') RETURNING id`)
	camOther := id(`INSERT INTO users (tenant_id, identity_id, role, status) VALUES ($1, $2, 'user', 'active') RETURNING id`, other, camIdent)
	secret := uuid.New()
	rec(other, feed.Event{Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorName: "Glouc Staff",
		SubjectUserID: &camOther, SubjectName: "Cam None", VesselID: &secret, VesselName: "Secret", Summary: "Gloucester story"})
	for _, member := range []uuid.UUID{cam, camOther} {
		if got := names(member); len(got) != 0 {
			t.Fatalf("another municipality's vessel: %v, want none", got)
		}
	}

	// The person is required. A resident gets 403.
	r := admin.get("/api/v1/admin/activity/vessels")
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("no person: %d, want 400", r.StatusCode)
	}
	resident := e.client(t, ptown)
	resident.ensureCSRF()
	if r := resident.post("/api/v1/auth/register", obj("email", "vessels-res@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	r = resident.get("/api/v1/admin/activity/vessels?person=" + ann.String())
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("resident: %d, want 403", r.StatusCode)
	}
}

// TestActivityFeedMooringAndPermitScopesE2E covers mooring and permit scopes across
// GET /admin/activity and /admin/activity/counts, ActivityItem.mooringId and subjects,
// tag deduplication, since polling, and cross-tenant isolation.
func TestActivityFeedMooringAndPermitScopesE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Create tenant-scoped holder, mooring, permit, and a second tenant for isolation.
	var holderIdent, holderID, ptID, mooringA, mooringB, permitA, otherTenant uuid.UUID
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status, display_name) VALUES ('active', 'Mooring Holder') RETURNING id),
		ie AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'holder@ptown.test', true FROM i) SELECT id FROM i`).Scan(&holderIdent); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'holder@ptown.test', 'user', 'active') RETURNING id`,
		e.tenantID, holderIdent).Scan(&holderID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 LIMIT 1`, e.tenantID).Scan(&ptID); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'assigned', $2, 'M-101') RETURNING id`, e.tenantID, holderID).Scan(&mooringA); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.19, 42.05), 4326), 'assigned', $2, 'M-102') RETURNING id`, e.tenantID, holderID).Scan(&mooringB); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		VALUES ($1, $2, $3, $4, 'P-101', 'active') RETURNING id`, e.tenantID, ptID, holderID, mooringA).Scan(&permitA); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glouc-scopes', 'Gloucester') RETURNING id`).Scan(&otherTenant); err != nil {
		t.Fatal(err)
	}
	var otherMooring, otherPermit uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.66, 42.61), 4326), 'available', 'G-1') RETURNING id`, otherTenant).Scan(&otherMooring); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4000') RETURNING id),
		pt AS (INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id, spatial_mode) SELECT $1, 'Mooring', 'mooring', 0, id, 'mooring' FROM g RETURNING id),
		i AS (INSERT INTO identities (status, display_name) VALUES ('active', 'Glouc Holder') RETURNING id),
		u AS (INSERT INTO users (tenant_id, identity_id, email, role, status) SELECT $1, id, 'g@glouc.test', 'user', 'active' FROM i RETURNING id)
		INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status)
		SELECT $1, pt.id, u.id, $2, 'G-001', 'active' FROM pt, u RETURNING id`, otherTenant, otherMooring).Scan(&otherPermit); err != nil {
		t.Fatal(err)
	}

	rec := func(tid uuid.UUID, ev feed.Event) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error { return feed.Record(ctx, q, tid, ev) }); err != nil {
			t.Fatalf("record %s: %v", ev.Kind, err)
		}
	}

	if _, err := e.superPool.Exec(ctx, `DELETE FROM activity_feed WHERE tenant_id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	// Row 1: direct mooring_id + explicit mooring tag (deduplication) and person tag.
	rec(e.tenantID, feed.Event{
		Kind: "setup.harbor", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		MooringID: &mooringA,
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: mooringA},
			{Kind: feed.SubjectPerson, ID: holderID},
		},
		Summary: "Updated mooring M-101 hardware",
	})
	// Row 2: tagged-only mooring + permit (no direct mooring_id or permit_id column).
	rec(e.tenantID, feed.Event{
		Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		Subjects: []feed.SubjectTag{
			{Kind: feed.SubjectMooring, ID: mooringA},
			{Kind: feed.SubjectPermit, ID: permitA},
		},
		Summary: "Messaged holder about mooring M-101 and permit P-101",
	})
	// Row 3: sibling mooring B (must not appear in mooringA or permitA reads).
	rec(e.tenantID, feed.Event{
		Kind: "setup.harbor", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		MooringID: &mooringB,
		Summary:   "Updated mooring M-102",
	})
	// Row 4: cross-tenant row in otherTenant.
	rec(otherTenant, feed.Event{
		Kind: "permit.renewed", ActorKind: feed.ActorStaff, ActorName: "Glouc Staff",
		MooringID: &otherMooring, PermitID: &otherPermit,
		Subjects: []feed.SubjectTag{{Kind: feed.SubjectMooring, ID: otherMooring}, {Kind: feed.SubjectPermit, ID: otherPermit}},
		Summary:  "Gloucester secret renewal",
	})

	read := func(v url.Values) feedPage {
		t.Helper()
		r := admin.get("/api/v1/admin/activity?" + v.Encode())
		if r.StatusCode != 200 {
			r.Body.Close()
			t.Fatalf("activity %s: %d", v.Encode(), r.StatusCode)
		}
		var p feedPage
		decode(t, r, &p)
		return p
	}
	counts := func(v url.Values) map[string]int {
		t.Helper()
		r := admin.get("/api/v1/admin/activity/counts?" + v.Encode())
		if r.StatusCode != 200 {
			r.Body.Close()
			t.Fatalf("counts %s: %d", v.Encode(), r.StatusCode)
		}
		var c struct {
			Counts map[string]int `json:"counts"`
		}
		decode(t, r, &c)
		return c.Counts
	}

	// Mooring scope read: returns 2 deduplicated items with mooringId and subjects populated.
	mp := read(url.Values{"mooring": {mooringA.String()}})
	if len(mp.Items) != 2 {
		t.Fatalf("mooring scope got %d items, want 2: %+v", len(mp.Items), mp.Items)
	}
	if mp.Items[0].Summary != "Messaged holder about mooring M-101 and permit P-101" || mp.Items[0].MooringID != nil {
		t.Fatalf("tagged-only row unexpected: %+v", mp.Items[0])
	}
	if len(mp.Items[0].Subjects) != 2 ||
		mp.Items[0].Subjects[0].Kind != "mooring" || mp.Items[0].Subjects[0].ID != mooringA.String() ||
		mp.Items[0].Subjects[0].Link != "/console/moorings/"+mooringA.String() ||
		mp.Items[0].Subjects[1].Kind != "permit" || mp.Items[0].Subjects[1].ID != permitA.String() ||
		mp.Items[0].Subjects[1].Link != "/console/permits/"+permitA.String() {
		t.Fatalf("tagged-only subjects unexpected: %+v", mp.Items[0].Subjects)
	}
	if mp.Items[1].MooringID == nil || *mp.Items[1].MooringID != mooringA.String() {
		t.Fatalf("direct mooring row missing mooringId: %+v", mp.Items[1])
	}
	if len(mp.Items[1].Subjects) != 2 || mp.Items[1].Subjects[0].Kind != "person" || mp.Items[1].Subjects[0].ID != holderID.String() {
		t.Fatalf("direct mooring subjects unexpected: %+v", mp.Items[1].Subjects)
	}

	// Mooring counts parity.
	mc := counts(url.Values{"mooring": {mooringA.String()}})
	if mc["messages"] != 1 || mc["setup"] != 1 {
		t.Fatalf("mooring counts unexpected: %v", mc)
	}

	// Permit scope read + counts parity.
	pp := read(url.Values{"permit": {permitA.String()}})
	if len(pp.Items) != 1 || pp.Items[0].ID != mp.Items[0].ID {
		t.Fatalf("permit scope got %+v", pp.Items)
	}
	pc := counts(url.Values{"permit": {permitA.String()}})
	if pc["messages"] != 1 || pc["setup"] != 0 {
		t.Fatalf("permit counts unexpected: %v", pc)
	}

	// Since polling with permit scope picks up a newly recorded direct-permit row.
	since := pp.LatestRecordedAt.Add(-5 * time.Minute)
	rec(e.tenantID, feed.Event{
		Kind: "permit.renewed", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		PermitID: &permitA, MooringID: &mooringA,
		Summary: "Renewed permit P-101",
	})
	livePermit := read(url.Values{"permit": {permitA.String()}, "since": {since.Format(time.RFC3339Nano)}})
	if len(livePermit.Items) != 2 || livePermit.Items[1].Summary != "Renewed permit P-101" ||
		livePermit.Items[1].PermitID == nil || *livePermit.Items[1].PermitID != permitA.String() ||
		livePermit.Items[1].MooringID == nil || *livePermit.Items[1].MooringID != mooringA.String() {
		t.Fatalf("live permit poll unexpected: %+v", livePermit.Items)
	}

	// Cross-tenant isolation: querying ptown with otherTenant's mooring/permit returns 0 rows and 0 counts.
	if cross := read(url.Values{"mooring": {otherMooring.String()}}); len(cross.Items) != 0 {
		t.Fatalf("cross-tenant mooring read returned %+v", cross.Items)
	}
	if crossC := counts(url.Values{"permit": {otherPermit.String()}}); crossC["permits"] != 0 {
		t.Fatalf("cross-tenant permit counts returned %v", crossC)
	}
}

// TestActivityFeedMooringTenureInheritedE2E tests mooring Logbook inheritance over HTTP for #244.
// It checks tenure bounds across a handoff, private office threads, search, paging, counts,
// live polling with backdated rows, auth errors, and tenant isolation.
func TestActivityFeedMooringTenureInheritedE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Register Holder A and Holder B in ptown.
	registerMember := func(email string) (*client, uuid.UUID) {
		t.Helper()
		c := e.client(t, ptown)
		c.ensureCSRF()
		if r := c.post("/api/v1/auth/register", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
		e.giveRecord(t, email)
		var uid uuid.UUID
		if err := e.superPool.QueryRow(ctx, `SELECT id FROM users WHERE tenant_id = $1 AND email = $2`, e.tenantID, email).Scan(&uid); err != nil {
			t.Fatalf("lookup %s: %v", email, err)
		}
		return c, uid
	}
	_, holderAID := registerMember("tenure-a@ptown.test")
	holderBClient, holderBID := registerMember("tenure-b@ptown.test")

	// Seed mooring M1 in ptown and a second tenant with its own admin for cross-tenant checks.
	var mooringM1, otherTenant uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO moorings (tenant_id, geom, status, owner_user_id, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.181, 42.051), 4326), 'assigned', $2, 'M-244') RETURNING id`, e.tenantID, holderBID).Scan(&mooringM1); err != nil {
		t.Fatal(err)
	}
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glouc-tenure', 'Gloucester') RETURNING id`).Scan(&otherTenant); err != nil {
		t.Fatal(err)
	}
	otherHash, err := auth.Hash("otheradmin123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (
			INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
			VALUES ($1, 'Glouc Admin', false, 'active') RETURNING id
		), ie AS (
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, 'boss@glouc-tenure.test', true, now() FROM i
		)
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		SELECT $2, id, 'boss@glouc-tenure.test', 'admin', 'active' FROM i`, otherHash, otherTenant); err != nil {
		t.Fatal(err)
	}
	otherAdmin := e.client(t, "glouc-tenure")
	otherAdmin.ensureCSRF()
	if r := otherAdmin.post("/api/v1/auth/login", obj("email", "boss@glouc-tenure.test", "password", "otheradmin123")); r.StatusCode != 200 {
		t.Fatalf("other admin login: %d", r.StatusCode)
	}

	// Seed tenures on M1: Holder A [t0, t1] -> gap (t1, t2) -> Holder B [t2, +inf).
	t0 := time.Now().UTC().Truncate(time.Second).Add(-72 * time.Hour)
	t1 := t0.Add(24 * time.Hour)
	t2 := t0.Add(48 * time.Hour)
	pgT := func(v time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: v, Valid: true} }
	endReason := "released"
	if err := e.store.WithTenantTx(ctx, e.tenantID, func(q *gen.Queries) error {
		if _, err := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID: e.tenantID, MooringID: mooringM1, HolderUserID: holderAID,
			StartedAt: pgT(t0), EndedAt: pgT(t1), RecordedAt: pgT(t0), EndedRecordedAt: pgT(t1),
			SourceKind: "grant", EndReason: &endReason,
		}); err != nil {
			return err
		}
		_, err := q.CreateMooringTenure(ctx, gen.CreateMooringTenureParams{
			TenantID: e.tenantID, MooringID: mooringM1, HolderUserID: holderBID,
			StartedAt: pgT(t2), RecordedAt: pgT(t2), SourceKind: "grant",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// Clear setup sign-in/register feed rows before seeding scenario rows.
	if _, err := e.superPool.Exec(ctx, `DELETE FROM activity_feed WHERE tenant_id = $1`, e.tenantID); err != nil {
		t.Fatal(err)
	}

	// Exercise real private office thread endpoints for both Holder A and Holder B.
	r := admin.post("/api/v1/admin/users/"+holderAID.String()+"/thread/messages", obj("body", "Private office note for Holder A", "asksReply", true))
	if r.StatusCode != 201 {
		t.Fatalf("admin office message to A: %d", r.StatusCode)
	}
	r.Body.Close()
	e.mail.settle()
	// Backdate Holder A's real office message + tracked email into [t0, t1] to verify exclusion even during tenure.
	if _, err := e.superPool.Exec(ctx, `UPDATE activity_feed SET occurred_at = $1 WHERE tenant_id = $2 AND subject_user_id = $3`,
		t0.Add(6*time.Hour), e.tenantID, holderAID); err != nil {
		t.Fatal(err)
	}
	r = holderBClient.post("/api/v1/me/office-thread/messages", obj("body", "Private office message from Holder B"))
	if r.StatusCode != 201 {
		t.Fatalf("holder B office message: %d", r.StatusCode)
	}
	r.Body.Close()
	e.mail.settle()

	rec := func(ev feed.Event) {
		t.Helper()
		if err := e.store.WithTenantTx(ctx, e.tenantID, func(q *gen.Queries) error {
			return feed.Record(ctx, q, e.tenantID, ev)
		}); err != nil {
			t.Fatalf("record %s: %v", ev.Kind, err)
		}
	}
	at := func(v time.Time) *time.Time { return &v }

	rec(feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t0.Add(-time.Second)),
		Summary: "EXCLUDED Holder A pre-tenure TENURE-TOKEN",
	})
	rec(feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t0),
		Summary: "Holder A payment at T0 TENURE-TOKEN",
	})
	rec(feed.Event{
		Kind: "invoice.created", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t1),
		Summary: "Holder A invoice at T1",
	})
	rec(feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t1.Add(time.Second)),
		Summary: "EXCLUDED Holder A in gap TENURE-TOKEN",
	})
	rec(feed.Event{
		Kind: "mooring.inspection_recorded", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		MooringID: &mooringM1, OccurredAt: at(t1.Add(6 * time.Hour)),
		Summary: "Direct inspection in gap",
	})
	rec(feed.Event{
		Kind: "payment.received", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderBID, OccurredAt: at(t2.Add(-time.Second)),
		Summary: "EXCLUDED Holder B pre-tenure",
	})
	rec(feed.Event{
		Kind: "invoice.created", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderBID, OccurredAt: at(t2),
		Summary: "Holder B invoice at T2",
	})

	read := func(c *client, v url.Values) feedPage {
		t.Helper()
		resp := c.get("/api/v1/admin/activity?" + v.Encode())
		if resp.StatusCode != 200 {
			resp.Body.Close()
			t.Fatalf("activity %s: %d", v.Encode(), resp.StatusCode)
		}
		var p feedPage
		decode(t, resp, &p)
		return p
	}
	readCounts := func(c *client, v url.Values) map[string]int {
		t.Helper()
		resp := c.get("/api/v1/admin/activity/counts?" + v.Encode())
		if resp.StatusCode != 200 {
			resp.Body.Close()
			t.Fatalf("counts %s: %d", v.Encode(), resp.StatusCode)
		}
		var body struct {
			Counts map[string]int `json:"counts"`
		}
		decode(t, resp, &body)
		return body.Counts
	}
	summaries := func(p feedPage) []string {
		out := make([]string, len(p.Items))
		for i, it := range p.Items {
			out[i] = it.Summary
		}
		return out
	}

	// 1. Full mooring read excludes private office messages and out-of-tenure events.
	full := read(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}})
	wantFull := []string{
		"Holder B invoice at T2",
		"Direct inspection in gap",
		"Holder A invoice at T1",
		"Holder A payment at T0 TENURE-TOKEN",
	}
	if got := summaries(full); !slices.Equal(got, wantFull) {
		t.Fatalf("mooring list = %v\nwant         = %v", got, wantFull)
	}

	// 2. Counts parity.
	mc := readCounts(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}})
	if mc["payments"] != 3 || mc["setup"] != 1 || mc["messages"] != 0 || mc["email"] != 0 {
		t.Fatalf("mooring counts = %v, want payments=3 setup=1 messages=0 email=0", mc)
	}

	// 3. Search q parity (list + counts) excludes out-of-tenure matches with the same token.
	qPage := read(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}, "q": {"TENURE-TOKEN"}})
	if got := summaries(qPage); !slices.Equal(got, []string{"Holder A payment at T0 TENURE-TOKEN"}) {
		t.Fatalf("search q list = %v", got)
	}
	qc := readCounts(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}, "q": {"TENURE-TOKEN"}})
	if qc["payments"] != 1 || qc["setup"] != 0 {
		t.Fatalf("search q counts = %v", qc)
	}

	// 4. Paging with before walks all 4 rows cleanly without duplicates.
	p1 := read(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}, "limit": {"2"}})
	if got := summaries(p1); !slices.Equal(got, wantFull[:2]) || p1.NextBefore == nil {
		t.Fatalf("page 1 = %v (next=%v)", got, p1.NextBefore)
	}
	p2 := read(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}, "limit": {"2"}, "before": {fmt.Sprint(*p1.NextBefore)}})
	if got := summaries(p2); !slices.Equal(got, wantFull[2:]) || p2.NextBefore != nil {
		t.Fatalf("page 2 = %v (next=%v)", got, p2.NextBefore)
	}

	// 5. Live polling (since + sinceKey) picks up backdated in-tenure + direct rows and excludes out-of-tenure.
	mark := full.LatestRecordedAt
	rec(feed.Event{
		Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t0.Add(time.Hour)),
		Summary: "Backdated in-tenure sale",
	})
	rec(feed.Event{
		Kind: "sale.recorded", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		SubjectUserID: &holderAID, OccurredAt: at(t1.Add(2 * time.Hour)),
		Summary: "EXCLUDED backdated out-of-tenure sale",
	})
	rec(feed.Event{
		Kind: "mooring.position_checked", ActorKind: feed.ActorStaff, ActorUserID: &e.ownerID,
		MooringID: &mooringM1, OccurredAt: at(t1.Add(3 * time.Hour)),
		Summary: "Backdated direct position check",
	})
	live := read(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}, "since": {mark.Format(time.RFC3339Nano)}})
	if got := summaries(live); !slices.Equal(got, []string{"Backdated in-tenure sale", "Backdated direct position check"}) {
		t.Fatalf("live since = %v", got)
	}
	sinceKey := feed.FormatSinceKey(live.Items[0].RecordedAt, live.Items[0].ID)
	liveNext := read(admin, url.Values{
		"mooring":  {mooringM1.String()},
		"minor":    {"true"},
		"since":    {mark.Format(time.RFC3339Nano)},
		"sinceKey": {sinceKey},
	})
	if got := summaries(liveNext); !slices.Equal(got, []string{"Backdated direct position check"}) {
		t.Fatalf("live sinceKey = %v", got)
	}
	mcAfter := readCounts(admin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}})
	if mcAfter["payments"] != 3 || mcAfter["sales"] != 1 || mcAfter["setup"] != 2 || mcAfter["messages"] != 0 {
		t.Fatalf("counts after live inserts = %v", mcAfter)
	}

	// 6. Auth (401 unauthenticated, 403 resident) and cross-tenant isolation (0 rows, 0 counts).
	anon := e.client(t, ptown)
	for _, path := range []string{
		"/api/v1/admin/activity?mooring=" + mooringM1.String(),
		"/api/v1/admin/activity/counts?mooring=" + mooringM1.String(),
	} {
		resp := anon.get(path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anon %s = %d, want 401", path, resp.StatusCode)
		}
		resp = holderBClient.get(path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("resident %s = %d, want 403", path, resp.StatusCode)
		}
	}
	if cross := read(otherAdmin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}}); len(cross.Items) != 0 {
		t.Fatalf("other tenant admin leaked %d rows", len(cross.Items))
	}
	crossCounts := readCounts(otherAdmin, url.Values{"mooring": {mooringM1.String()}, "minor": {"true"}})
	for cat, n := range crossCounts {
		if n != 0 {
			t.Fatalf("other tenant admin counts leaked %s=%d", cat, n)
		}
	}
}
