package api_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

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
