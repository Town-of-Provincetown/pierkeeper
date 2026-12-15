package vessels_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// chatNotifier records the emails the service asks for.
type chatNotifier struct {
	mu      sync.Mutex
	owner   []vessels.VesselMessageEmail
	replies []vessels.VesselReplyNotice
}

func (c *chatNotifier) SendVesselMessageEmail(_ context.Context, _ uuid.UUID, in vessels.VesselMessageEmail) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owner = append(c.owner, in)
	return nil
}

func (c *chatNotifier) NotifyAdminsVesselReply(_ context.Context, _ uuid.UUID, in vessels.VesselReplyNotice) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.replies = append(c.replies, in)
	return nil
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			im.Set(x, y, color.RGBA{R: 10, G: 80, B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// useVessel puts the vessel on an application at tid (the usage-link).
func useVessel(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid, identityID, vesselID uuid.UUID, n int) {
	t.Helper()
	var ptid uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id=$1 AND slug='chat-permit'`, tid).Scan(&ptid); err != nil {
		if err := pool.QueryRow(ctx, `WITH g AS (INSERT INTO gl_codes (tenant_id, code) VALUES ($1,'4000-CHAT') RETURNING id)
			INSERT INTO permit_types (tenant_id,name,slug,price_cents,gl_code_id,spatial_mode)
			SELECT $1,'Mooring permit','chat-permit',0,g.id,'none' FROM g RETURNING id`, tid).Scan(&ptid); err != nil {
			t.Fatalf("permit type: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,application_number,status,vessel_id)
		SELECT $1, u.id, $2, $5, 'submitted', $4 FROM users u WHERE u.tenant_id=$1 AND u.identity_id=$3`, tid, ptid, identityID, vesselID, n); err != nil {
		t.Fatalf("application: %v", err)
	}
}

func seedAdmin(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tid uuid.UUID, email string) uuid.UUID {
	t.Helper()
	var member uuid.UUID
	if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status,display_name) VALUES ('active','Boss Admin') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,$1,true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role) SELECT $2, id, $1, 'admin' FROM i RETURNING id`, email, tid).Scan(&member); err != nil {
		t.Fatalf("admin: %v", err)
	}
	return member
}

func TestVesselChat(t *testing.T) {
	ctx, store, pool, tid, ownerIdentity, otherIdentity := setup(t)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := vessels.NewService(store).SetBlob(blob)
	notes := &chatNotifier{}
	svc.SetChatNotifier(notes)

	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	vid, err := svc.Create(ctx, ownerIdentity, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Sea Breeze", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	otherVessel, err := svc.Create(ctx, otherIdentity, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Other", LengthFt: 10})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, ownerIdentity, vid, 1)
	useVessel(ctx, t, pool, tid, otherIdentity, otherVessel, 2)
	adminID := seedAdmin(ctx, t, pool, tid, "boss@chat.test")
	staff := vessels.Actor{UserID: &adminID, Email: "boss@chat.test"}
	staffView := vessels.ChatStaff(&adminID)
	ownerView := vessels.ChatOwner(ownerIdentity)

	img := pngBytes(t, 1600, 1200)
	private, err := svc.AddPhotoForTenant(ctx, tid, staff, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img, Caption: "Chafe"})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitChatEmails()
	if len(notes.owner) != 0 {
		t.Fatal("a private photo must not email the owner")
	}

	// Refusals: empty, a photo of another vessel, an owner photo, too long.
	if _, err := svc.SendFromStaff(ctx, tid, staff, vid, "  ", nil, false); !errors.Is(err, vessels.ErrMessageEmpty) {
		t.Fatalf("empty: %v", err)
	}
	otherPhoto, err := svc.AddPhotoForTenant(ctx, tid, staff, otherVessel, vessels.PhotoUpload{ContentType: "image/png", Data: img})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendFromStaff(ctx, tid, staff, vid, "x", []uuid.UUID{otherPhoto.ID}, false); !errors.Is(err, vessels.ErrMessagePhoto) {
		t.Fatalf("another vessel's photo: %v", err)
	}
	ownerPhoto, err := svc.AddPhoto(ctx, ownerIdentity, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img, Caption: "Mine"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendFromStaff(ctx, tid, staff, vid, "x", []uuid.UUID{ownerPhoto.ID}, false); !errors.Is(err, vessels.ErrMessagePhoto) {
		t.Fatalf("an owner photo in a staff message: %v", err)
	}

	// A staff message with the private photo asks for a reply: the photo is now shared.
	sent, err := svc.SendFromStaff(ctx, tid, staff, vid, "Your bow line is chafed. Can you replace it?", []uuid.UUID{private.ID}, true)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if sent.AuthorName != "Boss Admin" || len(sent.Photos) != 1 || !sent.Photos[0].SharedWithOwner {
		t.Fatalf("sent: %+v", sent)
	}
	svc.WaitChatEmails()
	if len(notes.owner) != 1 {
		t.Fatalf("owner emails = %d, want 1", len(notes.owner))
	}
	em := notes.owner[0]
	if em.Kind != vessels.EmailKindMessage || !em.AsksReply || em.VesselName != "Sea Breeze" || em.OwnerEmail != "a@svc.test" ||
		em.PhotoCount != 1 || len(em.Inline) != 1 || em.Inline[0].ContentID != "p1" || em.Inline[0].ContentType != "image/jpeg" {
		t.Fatalf("owner email: %+v", em)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(em.Inline[0].Data))
	if err != nil || cfg.Width != 1200 || cfg.Height != 900 {
		t.Fatalf("inline photo is not 1200x900: %v %dx%d", err, cfg.Width, cfg.Height)
	}

	// The owner's thread: one unread message that asks for a reply.
	th, err := svc.Thread(ctx, tid, ownerView, vid)
	if err != nil {
		t.Fatal(err)
	}
	if th.ID == nil || !th.AwaitingOwner || len(th.Messages) != 1 || !th.Messages[0].Unread || len(th.Messages[0].Photos) != 1 {
		t.Fatalf("owner thread: %+v", th)
	}
	// Staff sent it, so it is not unread for the sender.
	if st, _ := svc.Thread(ctx, tid, staffView, vid); st.Messages[0].Unread {
		t.Fatal("the sender's own message is not unread")
	}
	if err := svc.MarkRead(ctx, tid, ownerView, vid); err != nil {
		t.Fatal(err)
	}
	if th, _ = svc.Thread(ctx, tid, ownerView, vid); th.Messages[0].Unread || !th.AwaitingOwner {
		t.Fatalf("after read: unread %v (want false), awaiting %v (want true)", th.Messages[0].Unread, th.AwaitingOwner)
	}

	// Another private photo: the owner's timeline never shows it; staff see it.
	hidden, err := svc.AddPhotoForTenant(ctx, tid, staff, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img, Caption: "Internal"})
	if err != nil {
		t.Fatal(err)
	}
	ownerTL, err := svc.Timeline(ctx, tid, ownerView, vid)
	if err != nil {
		t.Fatal(err)
	}
	if timelineHas(ownerTL, hidden.ID) {
		t.Fatal("the owner's timeline shows a private photo")
	}
	if !timelineHas(ownerTL, ownerPhoto.ID) || !timelineHas(ownerTL, private.ID) {
		t.Fatal("the owner's timeline must show their photo and the shared one")
	}
	if !timelineKind(ownerTL, vessels.TimelineApplication, "Applied for a Mooring permit") {
		t.Fatalf("the owner's timeline must show the application: %+v", ownerTL)
	}
	staffTL, err := svc.Timeline(ctx, tid, staffView, vid)
	if err != nil {
		t.Fatal(err)
	}
	if !timelineHas(staffTL, hidden.ID) {
		t.Fatal("staff see their private photo")
	}
	for _, e := range staffTL {
		if e.Kind == vessels.TimelinePhotos {
			for _, p := range e.Photos {
				if p.ID == private.ID {
					t.Fatal("a photo sent in a message must not be listed again as a loose photo")
				}
			}
		}
	}

	// The owner replies with their own photo: awaiting clears, the admins are told.
	reply, err := svc.ReplyFromOwner(ctx, tid, ownerIdentity, vid, "Replaced it today.", []uuid.UUID{ownerPhoto.ID})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if reply.AuthorRole != vessels.AuthorOwner || len(reply.Photos) != 1 {
		t.Fatalf("reply: %+v", reply)
	}
	svc.WaitChatEmails()
	if len(notes.replies) != 1 || notes.replies[0].VesselName != "Sea Breeze" || notes.replies[0].PhotoCount != 1 {
		t.Fatalf("admin notice: %+v", notes.replies)
	}
	st, err := svc.Thread(ctx, tid, staffView, vid)
	if err != nil {
		t.Fatal(err)
	}
	if st.AwaitingOwner || len(st.Messages) != 2 || !st.Messages[1].Unread {
		t.Fatalf("staff thread after reply: %+v", st)
	}
	// The owner may not attach a harbormaster photo.
	if _, err := svc.ReplyFromOwner(ctx, tid, ownerIdentity, vid, "x", []uuid.UUID{private.ID}); !errors.Is(err, vessels.ErrMessagePhoto) {
		t.Fatalf("owner with a harbormaster photo: %v", err)
	}
	// Another person cannot write about this vessel.
	if _, err := svc.ReplyFromOwner(ctx, tid, otherIdentity, vid, "x", nil); !errors.Is(err, vessels.ErrNotOwner) {
		t.Fatalf("a stranger: %v", err)
	}

	// A shared upload is a system entry, and the owner is emailed.
	svc.WaitChatEmails()
	before := len(notes.owner)
	if _, err := svc.AddPhotoForTenant(ctx, tid, staff, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img, Shared: true}); err != nil {
		t.Fatal(err)
	}
	// Sharing a private photo later is one too.
	yes := true
	if _, err := svc.UpdatePhotoForTenant(ctx, tid, staff, vid, hidden.ID, nil, &yes); err != nil {
		t.Fatal(err)
	}
	// A caption change on a shared photo writes nothing.
	caption := "Changed"
	if _, err := svc.UpdatePhotoForTenant(ctx, tid, staff, vid, hidden.ID, &caption, nil); err != nil {
		t.Fatal(err)
	}
	svc.WaitChatEmails()
	if len(notes.owner) != before+2 || notes.owner[before].Kind != vessels.EmailKindPhotosShared {
		t.Fatalf("system emails: %+v", notes.owner[before:])
	}
	th, _ = svc.Thread(ctx, tid, ownerView, vid)
	sys := 0
	for _, m := range th.Messages {
		if m.AuthorRole == vessels.AuthorSystem {
			sys++
			if m.Body != "The harbormaster shared 1 photo." || len(m.Photos) != 1 || !m.Unread {
				t.Fatalf("system entry: %+v", m)
			}
		}
	}
	if sys != 2 {
		t.Fatalf("system entries = %d, want 2", sys)
	}

	// The feed has the two message kinds (not one per system entry).
	var staffRows, ownerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind='vessel.message_from_staff'), count(*) FILTER (WHERE kind='vessel.message_from_owner')
		FROM activity_feed WHERE tenant_id=$1`, tid).Scan(&staffRows, &ownerRows); err != nil {
		t.Fatal(err)
	}
	if staffRows != 1 || ownerRows != 1 {
		t.Fatalf("feed rows: staff %d owner %d, want 1 and 1", staffRows, ownerRows)
	}
	var audit int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action='vessel.message.send'`, tid).Scan(&audit); err != nil || audit != 1 {
		t.Fatalf("audit rows = %d (%v), want 1", audit, err)
	}

	// A second municipality sees no thread: the vessel is not used there.
	var tid2 uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('chat-two','Chat Two') RETURNING id`).Scan(&tid2); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Thread(ctx, tid2, vessels.ChatStaff(nil), vid); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatalf("another municipality: %v", err)
	}
	if _, err := svc.SendFromStaff(ctx, tid2, vessels.Actor{}, vid, "x", nil, false); !errors.Is(err, vessels.ErrNotFound) {
		t.Fatalf("another municipality send: %v", err)
	}
	// The owner at a municipality where the vessel is not used: an empty thread.
	if th, err := svc.Thread(ctx, tid2, ownerView, vid); err != nil || th.ID != nil || len(th.Messages) != 0 {
		t.Fatalf("owner elsewhere: %+v %v", th, err)
	}

	// A platform super-admin with no membership: no read state, MarkRead is a no-op.
	if err := svc.MarkRead(ctx, tid, vessels.ChatStaff(nil), vid); err != nil {
		t.Fatal(err)
	}
	if th, _ := svc.Thread(ctx, tid, vessels.ChatStaff(nil), vid); th.Messages[1].Unread {
		t.Fatal("no membership, no unread")
	}

	// An owner with no membership here: the send is refused.
	var strangerIdentity uuid.UUID
	if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'nomember@chat.test',true FROM i) SELECT id FROM i`).Scan(&strangerIdentity); err != nil {
		t.Fatal(err)
	}
	strangerVessel, err := svc.Create(ctx, strangerIdentity, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Drifter", LengthFt: 9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO permit_applications (tenant_id,user_id,permit_type_id,application_number,status,vessel_id)
		SELECT tenant_id, user_id, permit_type_id, 3, 'submitted', $2 FROM permit_applications WHERE tenant_id=$1 AND application_number=1`, tid, strangerVessel); err != nil {
		t.Fatal(err)
	}
	// The owner has no record in this town: a staff message creates it (same transaction).
	if _, err := svc.SendFromStaff(ctx, tid, staff, strangerVessel, "Hello", nil, false); err != nil {
		t.Fatalf("owner without a town record: %v", err)
	}
	var strangerRecords int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE tenant_id=$1 AND identity_id=$2 AND status='active'`, tid, strangerIdentity).Scan(&strangerRecords); err != nil || strangerRecords != 1 {
		t.Fatalf("record created: %d %v", strangerRecords, err)
	}
	// A blocked record refuses the send.
	if _, err := pool.Exec(ctx, `UPDATE users SET status='deactivated' WHERE tenant_id=$1 AND identity_id=$2`, tid, strangerIdentity); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendFromStaff(ctx, tid, staff, strangerVessel, "Hello again", nil, false); !errors.Is(err, vessels.ErrOwnerBlocked) {
		t.Fatalf("blocked owner: %v", err)
	}

	// The owner removes the vessel: the owner routes refuse, staff cannot send.
	if err := svc.Delete(ctx, ownerIdentity, vid); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Thread(ctx, tid, ownerView, vid); !errors.Is(err, vessels.ErrRemoved) {
		t.Fatalf("owner thread on a removed vessel: %v", err)
	}
	if _, err := svc.ReplyFromOwner(ctx, tid, ownerIdentity, vid, "x", nil); !errors.Is(err, vessels.ErrRemoved) {
		t.Fatalf("owner reply on a removed vessel: %v", err)
	}
	if _, err := svc.SendFromStaff(ctx, tid, staff, vid, "x", nil, false); !errors.Is(err, vessels.ErrVesselRemovedOwner) {
		t.Fatalf("staff send on a removed vessel: %v", err)
	}
	if st, err := svc.Thread(ctx, tid, staffView, vid); err != nil || len(st.Messages) == 0 || st.RemovedAt == nil {
		t.Fatalf("staff still read a removed vessel's thread: %v", err)
	}
}

func timelineHas(es []vessels.TimelineEntry, photoID uuid.UUID) bool {
	for _, e := range es {
		ps := e.Photos
		if e.Message != nil {
			ps = e.Message.Photos
		}
		for _, p := range ps {
			if p.ID == photoID {
				return true
			}
		}
	}
	return false
}

func timelineKind(es []vessels.TimelineEntry, kind, titlePrefix string) bool {
	for _, e := range es {
		if e.Kind == kind && strings.HasPrefix(e.Title, titlePrefix) {
			return true
		}
	}
	return false
}

// TestVesselChatReviewFixes: the email rendition and its fallback, the send-time visibility
// check, the batch upload, the owner-facing staff name, the hidden empty message and the owner
// timeline of one municipality.
func TestVesselChatReviewFixes(t *testing.T) {
	ctx, store, pool, tid, ownerIdentity, _ := setup(t)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := vessels.NewService(store).SetBlob(blob)
	notes := &chatNotifier{}
	svc.SetChatNotifier(notes)
	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	vid, err := svc.Create(ctx, ownerIdentity, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Sea Breeze", LengthFt: 12})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, ownerIdentity, vid, 1)
	// A staff member whose display name is empty: the feed name falls back to the email.
	var nameless uuid.UUID
	if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status,display_name) VALUES ('active','') RETURNING id),
		e AS (INSERT INTO identity_emails (identity_id,email,is_primary) SELECT id,'clerk@chat.test',true FROM i)
		INSERT INTO users (tenant_id,identity_id,email,role) SELECT $1, id, 'clerk@chat.test', 'admin' FROM i RETURNING id`, tid).Scan(&nameless); err != nil {
		t.Fatal(err)
	}
	staff := vessels.Actor{UserID: &nameless, Email: "clerk@chat.test"}
	ownerView := vessels.ChatOwner(ownerIdentity)
	img := pngBytes(t, 1600, 1200)

	// 1. An upload stores a 1200px email rendition beside the original.
	p, err := svc.AddPhotoForTenant(ctx, tid, staff, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img})
	if err != nil {
		t.Fatal(err)
	}
	rc, err := blob.Get(ctx, vessels.EmailKeyForTest(vid, p.ID))
	if err != nil {
		t.Fatalf("no email rendition: %v", err)
	}
	cfg, _, err := image.DecodeConfig(rc)
	rc.Close()
	if err != nil || cfg.Width != 1200 || cfg.Height != 900 {
		t.Fatalf("rendition: %v %dx%d", err, cfg.Width, cfg.Height)
	}

	// 2. Send-time visibility: a private photo is skipped; a shared one is read from the
	//    rendition, or resized from the original when the rendition is missing.
	if got := svc.InlinePhotosForTest(ctx, vid, []uuid.UUID{p.ID}); len(got) != 0 {
		t.Fatalf("a private photo must not reach an email: %d", len(got))
	}
	yes, no := true, false
	if _, err := svc.UpdatePhotoForTenant(ctx, tid, staff, vid, p.ID, nil, &yes); err != nil {
		t.Fatal(err)
	}
	svc.WaitChatEmails()
	if got := svc.InlinePhotosForTest(ctx, vid, []uuid.UUID{p.ID}); len(got) != 1 {
		t.Fatalf("a shared photo: %d", len(got))
	}
	if err := blob.Delete(ctx, vessels.EmailKeyForTest(vid, p.ID)); err != nil {
		t.Fatal(err)
	}
	got := svc.InlinePhotosForTest(ctx, vid, []uuid.UUID{p.ID})
	if len(got) != 1 {
		t.Fatalf("fallback: %d", len(got))
	}
	if c, _, err := image.DecodeConfig(bytes.NewReader(got[0].Data)); err != nil || c.Width != 1200 {
		t.Fatalf("fallback size: %v %d", err, c.Width)
	}
	if _, err := svc.UpdatePhotoForTenant(ctx, tid, staff, vid, p.ID, nil, &no); err != nil {
		t.Fatal(err)
	}
	if got := svc.InlinePhotosForTest(ctx, vid, []uuid.UUID{p.ID}); len(got) != 0 {
		t.Fatalf("an unshared photo must be skipped at send time: %d", len(got))
	}

	// 3. The owner reads the staff member by display name only: never the email address.
	notes.mu.Lock()
	notes.owner = nil
	notes.mu.Unlock()
	if _, err := svc.SendFromStaff(ctx, tid, staff, vid, "", []uuid.UUID{p.ID}, false); err != nil {
		t.Fatalf("photo-only message: %v", err)
	}
	svc.WaitChatEmails()
	if len(notes.owner) != 1 || notes.owner[0].AuthorName != "The harbormaster" {
		t.Fatalf("owner email author: %+v", notes.owner)
	}
	th, err := svc.Thread(ctx, tid, ownerView, vid)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range th.Messages {
		if m.AuthorRole != vessels.AuthorOwner && (m.AuthorName != "The harbormaster" || m.AuthorUserID != nil) {
			t.Fatalf("owner-facing staff entry: %+v", m)
		}
	}
	staffTh, _ := svc.Thread(ctx, tid, vessels.ChatStaff(&nameless), vid)
	if last := staffTh.Messages[len(staffTh.Messages)-1]; last.AuthorName != "clerk@chat.test" || last.AuthorUserID == nil {
		t.Fatalf("staff read the real author: %+v", last)
	}

	// 4. The photo-only message: unshared again, it has nothing left for the owner and is hidden.
	before := len(th.Messages)
	if _, err := svc.UpdatePhotoForTenant(ctx, tid, staff, vid, p.ID, nil, &no); err != nil {
		t.Fatal(err)
	}
	th, _ = svc.Thread(ctx, tid, ownerView, vid)
	if len(th.Messages) != before-1 {
		t.Fatalf("an empty message must be hidden from the owner: %d → %d", before, len(th.Messages))
	}
	if st, _ := svc.Thread(ctx, tid, vessels.ChatStaff(&nameless), vid); len(st.Messages) != before {
		t.Fatalf("staff still see it: %d", len(st.Messages))
	}

	// 5. A batch: 3 shared photos → one system entry, one email with the 3 inline.
	notes.mu.Lock()
	notes.owner = nil
	notes.mu.Unlock()
	ups := []vessels.PhotoUpload{{ContentType: "image/png", Data: img, Caption: "Dock"}, {ContentType: "image/png", Data: img, Caption: "Dock"}, {ContentType: "image/png", Data: img, Caption: "Dock"}}
	batch, err := svc.AddPhotosForTenant(ctx, tid, staff, vid, ups, true)
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if len(batch) != 3 || batch[0].Caption != "Dock" || !batch[2].SharedWithOwner {
		t.Fatalf("batch photos: %+v", batch)
	}
	svc.WaitChatEmails()
	if len(notes.owner) != 1 || notes.owner[0].Kind != vessels.EmailKindPhotosShared || notes.owner[0].PhotoCount != 3 || len(notes.owner[0].Inline) != 3 {
		t.Fatalf("batch email: %+v", notes.owner)
	}
	var sysBodies int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vessel_messages WHERE tenant_id=$1 AND body='The harbormaster shared 3 photos.'`, tid).Scan(&sysBodies); err != nil || sysBodies != 1 {
		t.Fatalf("one system entry for the batch: %d %v", sysBodies, err)
	}
	var added int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action='vessel.photo.add' AND (detail->>'count')::int = 3`, tid).Scan(&added); err != nil || added != 1 {
		t.Fatalf("one audit row for the batch: %d %v", added, err)
	}
	eleven := make([]vessels.PhotoUpload, 11)
	for i := range eleven {
		eleven[i] = vessels.PhotoUpload{ContentType: "image/png", Data: img}
	}
	if _, err := svc.AddPhotosForTenant(ctx, tid, staff, vid, eleven, true); !errors.Is(err, vessels.ErrTooManyBatchPhotos) {
		t.Fatalf("11 photos: %v", err)
	}

	// 6. The owner's timeline at one municipality leaves out another municipality's shared photo.
	var tid2 uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('chat-three','Chat Three') RETURNING id`).Scan(&tid2); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (tenant_id,identity_id,email,role) VALUES ($1,$2,'a@svc.test','user')`, tid2, ownerIdentity); err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid2, ownerIdentity, vid, 1)
	elsewhere, err := svc.AddPhotoForTenant(ctx, tid2, vessels.Actor{}, vid, vessels.PhotoUpload{ContentType: "image/png", Data: img, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	svc.WaitChatEmails()
	tl, err := svc.Timeline(ctx, tid, ownerView, vid)
	if err != nil {
		t.Fatal(err)
	}
	if timelineHas(tl, elsewhere.ID) || !timelineHas(tl, batch[0].ID) {
		t.Fatal("the owner's timeline here shows only this municipality's photos")
	}
	if tl2, _ := svc.Timeline(ctx, tid2, ownerView, vid); !timelineHas(tl2, elsewhere.ID) {
		t.Fatal("the other municipality's timeline shows its own photo")
	}
}

func TestVesselMessagesAndGalleryCommitAboveTenPhotos(t *testing.T) {
	ctx, store, pool, tid, ownerIdentity, otherIdentity := setup(t)
	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc := vessels.NewService(store).SetBlob(blob)
	notes := &chatNotifier{}
	svc.SetChatNotifier(notes)

	kayak := typeIDBySlug(ctx, t, store, tid, "kayak")
	vid, err := svc.Create(ctx, ownerIdentity, tid, vessels.VesselWrite{VesselTypeID: kayak, Name: "Batch Boat", LengthFt: 18})
	if err != nil {
		t.Fatal(err)
	}
	useVessel(ctx, t, pool, tid, ownerIdentity, vid, 1)
	adminMember := seedAdmin(ctx, t, pool, tid, "batch-admin@chat.test")
	var adminIdentity uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT identity_id FROM users WHERE id=$1`, adminMember).Scan(&adminIdentity); err != nil {
		t.Fatal(err)
	}
	staff := vessels.Actor{UserID: &adminMember, IdentityID: &adminIdentity, Email: "batch-admin@chat.test"}
	img := pngBytes(t, 1600, 1200)
	up := vessels.PhotoUpload{ContentType: "image/png", Data: img}

	// 1. Staff commits 12 gallery drafts in one transaction: 1 timeline entry, 1 audit row,
	//    1 feed row, and 1 owner email with MaxInlinePhotos (5) inline and 7 more noted.
	galleryDrafts := make([]uuid.UUID, 12)
	for i := range galleryDrafts {
		galleryDrafts[i] = uuid.New()
		if _, err := svc.StageGalleryPhotoDraft(ctx, tid, adminIdentity, vid, galleryDrafts[i], staff, up); err != nil {
			t.Fatalf("stage gallery draft %d: %v", i, err)
		}
	}
	committed, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{
		DraftIDs: galleryDrafts,
		Caption:  "Storm prep",
		Shared:   true,
	})
	if err != nil {
		t.Fatalf("commit gallery drafts: %v", err)
	}
	if len(committed) != 12 {
		t.Fatalf("committed = %d, want 12", len(committed))
	}
	for _, p := range committed {
		if !p.SharedWithOwner || p.Caption != "Storm prep" {
			t.Fatalf("committed photo: %+v", p)
		}
	}
	svc.WaitChatEmails()
	notes.mu.Lock()
	if len(notes.owner) != 1 {
		notes.mu.Unlock()
		t.Fatalf("owner emails = %d, want 1", len(notes.owner))
	}
	em := notes.owner[0]
	notes.mu.Unlock()
	if em.Kind != vessels.EmailKindPhotosShared || em.PhotoCount != 12 || len(em.Inline) != vessels.MaxInlinePhotos || em.MorePhotos() != 7 {
		t.Fatalf("gallery commit email: %+v", em)
	}

	var sysCount, auditCount, feedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vessel_messages m JOIN vessel_threads th ON th.id=m.thread_id WHERE th.vessel_id=$1 AND m.author_role='system'`, vid).Scan(&sysCount); err != nil || sysCount != 1 {
		t.Fatalf("system messages = %d, %v", sysCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action='vessel.photo.add' AND (detail->>'count')::int = 12`, tid).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("audit rows = %d, %v", auditCount, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND kind='vessel.photo_added' AND vessel_id=$2`, tid, vid).Scan(&feedCount); err != nil || feedCount != 1 {
		t.Fatalf("feed rows = %d, %v", feedCount, err)
	}
	tl, err := svc.Timeline(ctx, tid, vessels.ChatOwner(ownerIdentity), vid)
	if err != nil {
		t.Fatal(err)
	}
	photoMessages := 0
	for _, entry := range tl {
		if entry.Kind == vessels.TimelinePhotos {
			t.Fatalf("committed system-shared photos must not duplicate as loose timeline photos: %+v", entry)
		}
		if entry.Kind == vessels.TimelineMessage && entry.Message != nil && len(entry.Message.Photos) == 12 {
			photoMessages++
		}
	}
	if photoMessages != 1 {
		t.Fatalf("expected 1 timeline entry with 12 photos, got %d", photoMessages)
	}

	// 2. Staff commits 12 private gallery drafts: 1 timeline entry for staff, 0 for owner, 0 emails.
	privDrafts := make([]uuid.UUID, 12)
	for i := range privDrafts {
		privDrafts[i] = uuid.New()
		if _, err := svc.StageGalleryPhotoDraft(ctx, tid, adminIdentity, vid, privDrafts[i], staff, up); err != nil {
			t.Fatalf("stage private gallery draft %d: %v", i, err)
		}
	}
	privCommitted, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{
		DraftIDs: privDrafts,
		Caption:  "Private check",
		Shared:   false,
	})
	if err != nil {
		t.Fatalf("commit private drafts: %v", err)
	}
	if len(privCommitted) != 12 || privCommitted[0].SharedWithOwner {
		t.Fatalf("private commit: %+v", privCommitted)
	}
	svc.WaitChatEmails()
	notes.mu.Lock()
	if len(notes.owner) != 1 {
		notes.mu.Unlock()
		t.Fatalf("private commit must not email owner: %d", len(notes.owner))
	}
	notes.mu.Unlock()
	staffTL, err := svc.Timeline(ctx, tid, vessels.ChatStaff(&adminMember), vid)
	if err != nil {
		t.Fatal(err)
	}
	privGroups := 0
	for _, entry := range staffTL {
		if entry.Kind == vessels.TimelinePhotos && len(entry.Photos) == 12 {
			privGroups++
		}
	}
	if privGroups != 1 {
		t.Fatalf("expected 1 private timeline group with 12 photos, got %d", privGroups)
	}

	// 3. Refusals on gallery draft commit: empty, >50, foreign draft, long caption, over 50 total.
	if _, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{}); !errors.Is(err, vessels.ErrNoBatchPhotos) {
		t.Fatalf("empty commit: %v", err)
	}
	if _, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{DraftIDs: make([]uuid.UUID, 51)}); !errors.Is(err, vessels.ErrTooManyDraftBatch) {
		t.Fatalf("51 draft commit: %v", err)
	}
	if _, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{DraftIDs: []uuid.UUID{uuid.New()}, Caption: strings.Repeat("x", 301)}); !errors.Is(err, vessels.ErrCaptionTooLong) {
		t.Fatalf("long caption commit: %v", err)
	}
	if _, err := svc.CommitPhotoDraftsForTenant(ctx, tid, otherIdentity, staff, vid, vessels.GalleryDraftCommit{DraftIDs: []uuid.UUID{uuid.New()}}); !errors.Is(err, vessels.ErrPhotoDraftNotFound) {
		t.Fatalf("foreign commit: %v", err)
	}

	// 4. Owner and staff can each send >10 (12) photos in one vessel message via drafts,
	//    and 51 photos in one message is refused.
	ownerMsgDrafts := make([]uuid.UUID, 12)
	for i := range ownerMsgDrafts {
		ownerMsgDrafts[i] = uuid.New()
		if _, err := svc.StagePhotoDraft(ctx, tid, ownerIdentity, vid, ownerMsgDrafts[i], false, vessels.Actor{}, up); err != nil {
			t.Fatalf("stage owner msg draft %d: %v", i, err)
		}
	}
	ownerMsg, err := svc.ReplyFromOwnerWithDrafts(ctx, tid, ownerIdentity, vid, "Twelve owner photos", nil, ownerMsgDrafts)
	if err != nil || len(ownerMsg.Photos) != 12 {
		t.Fatalf("owner 12-photo reply: %+v %v", ownerMsg, err)
	}
	staffMsgDrafts := make([]uuid.UUID, 12)
	for i := range staffMsgDrafts {
		staffMsgDrafts[i] = uuid.New()
		if _, err := svc.StagePhotoDraft(ctx, tid, adminIdentity, vid, staffMsgDrafts[i], true, staff, up); err != nil {
			t.Fatalf("stage staff msg draft %d: %v", i, err)
		}
	}
	staffMsg, err := svc.SendFromStaffWithDrafts(ctx, tid, staff, vid, "Twelve staff photos", nil, true, nil, adminIdentity, staffMsgDrafts)
	if err != nil || len(staffMsg.Photos) != 12 {
		t.Fatalf("staff 12-photo send: %+v %v", staffMsg, err)
	}
	svc.WaitChatEmails()
	notes.mu.Lock()
	last := notes.owner[len(notes.owner)-1]
	notes.mu.Unlock()
	if last.Kind != vessels.EmailKindMessage || last.PhotoCount != 12 || len(last.Inline) != vessels.MaxInlinePhotos || last.MorePhotos() != 7 {
		t.Fatalf("staff 12-photo email: %+v", last)
	}
	tooMany := make([]uuid.UUID, 51)
	for i := range tooMany {
		tooMany[i] = uuid.New()
	}
	if _, err := svc.SendFromStaffWithDrafts(ctx, tid, staff, vid, "Too many", nil, false, nil, adminIdentity, tooMany); !errors.Is(err, vessels.ErrTooManyMsgPhotos) {
		t.Fatalf("51 msg photos: %v", err)
	}

	// 5. Removed vessel: StagePhotoDraft still refuses, while StageGalleryPhotoDraft + CommitPhotoDraftsForTenant succeeds without emailing.
	if err := svc.Delete(ctx, ownerIdentity, vid); err != nil {
		t.Fatal(err)
	}
	remDraft := uuid.New()
	if _, err := svc.StagePhotoDraft(ctx, tid, adminIdentity, vid, remDraft, true, staff, up); !errors.Is(err, vessels.ErrVesselRemovedOwner) {
		t.Fatalf("message draft on removed vessel: %v", err)
	}
	if _, err := svc.StageGalleryPhotoDraft(ctx, tid, adminIdentity, vid, remDraft, staff, up); err != nil {
		t.Fatalf("gallery draft on removed vessel: %v", err)
	}
	notes.mu.Lock()
	beforeRemoved := len(notes.owner)
	notes.mu.Unlock()
	if ps, err := svc.CommitPhotoDraftsForTenant(ctx, tid, adminIdentity, staff, vid, vessels.GalleryDraftCommit{
		DraftIDs: []uuid.UUID{remDraft},
		Shared:   true,
	}); err != nil || len(ps) != 1 {
		t.Fatalf("gallery commit on removed vessel: %v", err)
	}
	svc.WaitChatEmails()
	notes.mu.Lock()
	afterRemoved := len(notes.owner)
	notes.mu.Unlock()
	if afterRemoved != beforeRemoved {
		t.Fatal("removed vessel gallery commit must not email owner")
	}
}
