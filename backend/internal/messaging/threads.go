package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/images"
)

const (
	ThreadAuthorStaff  = "staff"
	ThreadAuthorPerson = "person"
	ThreadAuthorHolder = "holder"
	ThreadAuthorSystem = "system"

	MaxThreadMessageLen = 5000
)

var (
	ErrThreadMessageEmpty     = errors.New("write a message")
	ErrThreadMessageTooLong   = errors.New("keep the message to 5,000 characters or fewer")
	ErrThreadRecipientFound   = errors.New("person not found")
	ErrThreadRecipientBlocked = errors.New("this person's account is blocked in this town")
	ErrMooringNotFound        = errors.New("mooring not found")
	ErrMooringHolderRequired  = errors.New("choose who receives the message")
	ErrMooringHolderAmbiguous = errors.New("this mooring has more than one active holder; choose who receives the message")
	ErrNotMooringHolder       = errors.New("only the current mooring holder can reply to this mooring thread")
)

// SenderFromIdentity builds a Sender from an authenticated identity.
func SenderFromIdentity(actor *auth.Identity) Sender {
	if actor == nil {
		return Sender{}
	}
	s := Sender{Email: actor.RealEmail()}
	if iid := actor.RealIdentityID(); iid != uuid.Nil {
		s.IdentityID = &iid
	}
	if mid := actor.RealUserID(); mid != uuid.Nil {
		s.MemberID = &mid
	}
	return s
}

// ThreadPhoto is one authorized photo attached to a mooring thread message.
type ThreadPhoto struct {
	ID             uuid.UUID
	MooringID      uuid.UUID
	Kind           string
	ContentType    string
	SizeBytes      int64
	Width          int
	Height         int
	Caption        string
	UploadedByName *string
	CreatedAt      time.Time
	storageKey     string
	thumbKey       string
}

// ThreadMessage is one entry in a person or mooring thread.
type ThreadMessage struct {
	ID               uuid.UUID
	AuthorRole       string
	AuthorUserID     *uuid.UUID
	AuthorIdentityID *uuid.UUID
	AuthorName       string
	Body             string
	AsksReply        bool
	Unread           bool
	EmailRequested   *bool
	EmailStatus      *string
	Photos           []ThreadPhoto
	CreatedAt        time.Time
}

// PersonThread is a direct conversation between town staff and one person.
type PersonThread struct {
	ID               *uuid.UUID
	UserID           uuid.UUID
	PersonName       string
	PersonEmail      string
	AwaitingPerson   bool
	ReadAt           *time.Time
	CanSend          bool
	CannotSendReason string
	Messages         []ThreadMessage
}

// MooringThread is one tenure conversation between town staff and one mooring holder.
// Keyed by (tenant_id, mooring_id, holder_user_id) so a mooring handoff isolates prior
// holder correspondence from the next holder.
type MooringThread struct {
	ID               *uuid.UUID
	MooringID        uuid.UUID
	MooringLabel     string
	HolderUserID     uuid.UUID
	HolderName       string
	HolderEmail      string
	AwaitingHolder   bool
	ReadAt           *time.Time
	CanSend          bool
	CannotSendReason string
	EmailAvailable   bool
	MooringRemoved   bool
	Messages         []ThreadMessage
}

// SendMooringMessageOptions configures a staff message on a mooring tenure thread.
type SendMooringMessageOptions struct {
	ExplicitHolderUserID *uuid.UUID
	Body                 string
	AsksReply            bool
	EmailChoice          *bool
	PhotoIDs             []uuid.UUID
	PhotoDraftIDs        []uuid.UUID
	IdempotencyKey       string
}

// ReplyMooringMessageOptions configures a current holder reply on a mooring tenure thread.
type ReplyMooringMessageOptions struct {
	IdentityID     *uuid.UUID
	Body           string
	PhotoDraftIDs  []uuid.UUID
	IdempotencyKey string
}

func checkThreadBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", ErrThreadMessageEmpty
	}
	if utf8.RuneCountInString(body) > MaxThreadMessageLen {
		return "", ErrThreadMessageTooLong
	}
	return body, nil
}

func pgThreadUUID(id *uuid.UUID) pgtype.UUID {
	if id == nil || *id == uuid.Nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func uuidFromPG(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func memberActiveForThread(ctx context.Context, q *gen.Queries, userID uuid.UUID) (gen.GetPersonMemberForThreadRow, error) {
	m, err := q.GetPersonMemberForThread(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetPersonMemberForThreadRow{}, ErrThreadRecipientFound
	}
	if err != nil {
		return gen.GetPersonMemberForThreadRow{}, err
	}
	if m.UserStatus != "active" || m.IdentityStatus != "active" {
		return gen.GetPersonMemberForThreadRow{}, ErrThreadRecipientBlocked
	}
	return m, nil
}

func residentFacingThreadMessage(m ThreadMessage) ThreadMessage {
	if m.AuthorRole == ThreadAuthorStaff || m.AuthorRole == ThreadAuthorSystem {
		m.AuthorName = feed.PublicStaffName(m.AuthorName)
		m.AuthorUserID = nil
		m.AuthorIdentityID = nil
	}
	return m
}

func fromOtherSideThread(staffViewer bool, authorRole, residentRole string) bool {
	if staffViewer {
		return authorRole == residentRole
	}
	return authorRole == ThreadAuthorStaff || authorRole == ThreadAuthorSystem
}

func unreadAfter(readAt *time.Time, createdAt time.Time, otherSide, hasReader bool) bool {
	if !hasReader || !otherSide {
		return false
	}
	return readAt == nil || createdAt.After(*readAt)
}

func buildThreadMessage(
	id uuid.UUID,
	authorRole string,
	authorUserID, authorIdentityID pgtype.UUID,
	authorName, body string,
	asksReply bool,
	emailRequested *bool,
	emailStatus *string,
	createdAt time.Time,
	readAt *time.Time,
	staffViewer, hasReader bool,
	residentRole string,
) ThreadMessage {
	m := ThreadMessage{
		ID: id, AuthorRole: authorRole,
		AuthorUserID:     uuidFromPG(authorUserID),
		AuthorIdentityID: uuidFromPG(authorIdentityID),
		AuthorName:       authorName, Body: body, AsksReply: asksReply,
		Unread:         unreadAfter(readAt, createdAt, fromOtherSideThread(staffViewer, authorRole, residentRole), hasReader),
		EmailRequested: emailRequested, EmailStatus: emailStatus, CreatedAt: createdAt,
	}
	if !staffViewer {
		m = residentFacingThreadMessage(m)
	}
	return m
}

func mooringTitle(label string) string {
	if strings.TrimSpace(label) != "" {
		return "mooring " + label
	}
	return "a mooring"
}

// ── Person threads ────────────────────────────────────────────────────────────

// PersonThreadForAdmin reads a person's direct thread for town staff.
func (s *Service) PersonThreadForAdmin(ctx context.Context, tid uuid.UUID, adminMemberID *uuid.UUID, userID uuid.UUID) (PersonThread, error) {
	return s.personThread(ctx, tid, true, adminMemberID, userID)
}

// PersonThreadForPerson reads a person's own direct thread, redacting staff email/IDs.
func (s *Service) PersonThreadForPerson(ctx context.Context, tid, userID uuid.UUID) (PersonThread, error) {
	return s.personThread(ctx, tid, false, &userID, userID)
}

func (s *Service) personThread(ctx context.Context, tid uuid.UUID, staffViewer bool, readerMemberID *uuid.UUID, userID uuid.UUID) (PersonThread, error) {
	var out PersonThread
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		member, e := q.GetPersonMemberForThread(ctx, userID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrThreadRecipientFound
		}
		if e != nil {
			return e
		}
		out = PersonThread{
			UserID: userID, PersonName: member.Name, PersonEmail: member.Email,
			CanSend: member.UserStatus == "active" && member.IdentityStatus == "active",
			Messages: []ThreadMessage{},
		}
		if !out.CanSend {
			out.CannotSendReason = ErrThreadRecipientBlocked.Error()
		}
		th, e := q.GetPersonThreadByUser(ctx, userID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		thID := th.ID
		out.ID = &thID
		out.AwaitingPerson = th.AwaitingPerson
		if readerMemberID != nil && *readerMemberID != uuid.Nil {
			r, e := q.GetPersonThreadRead(ctx, gen.GetPersonThreadReadParams{UserID: *readerMemberID, ThreadID: th.ID})
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if e == nil && r.Valid {
				t := r.Time
				out.ReadAt = &t
			}
		}
		rows, e := q.ListPersonThreadMessages(ctx, th.ID)
		if e != nil {
			return e
		}
		hasReader := readerMemberID != nil && *readerMemberID != uuid.Nil
		for _, r := range rows {
			out.Messages = append(out.Messages, buildThreadMessage(
				r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
				r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
				out.ReadAt, staffViewer, hasReader, ThreadAuthorPerson,
			))
		}
		return nil
	})
	return out, err
}

// SendPersonMessageFromStaff sends a direct staff message to a person inside one tenant tx.
func (s *Service) SendPersonMessageFromStaff(ctx context.Context, tid uuid.UUID, sender Sender, userID uuid.UUID, body string, asksReply bool) (ThreadMessage, error) {
	body, err := checkThreadBody(body)
	if err != nil {
		return ThreadMessage{}, err
	}
	var (
		out       ThreadMessage
		recipient gen.GetPersonMemberForThreadRow
	)
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		recipient, e = memberActiveForThread(ctx, q, userID)
		if e != nil {
			return e
		}
		staffID, staffName, e := feed.MemberAndName(ctx, q, sender.MemberID, feed.CtxName(ctx, feed.Or(sender.Email, "Staff")))
		if e != nil {
			return e
		}
		th, e := q.UpsertPersonThread(ctx, gen.UpsertPersonThreadParams{TenantID: tid, UserID: userID})
		if e != nil {
			return e
		}
		m, e := q.InsertPersonMessage(ctx, gen.InsertPersonMessageParams{
			TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorStaff,
			AuthorUserID: pgThreadUUID(staffID), AuthorIdentityID: pgThreadUUID(sender.IdentityID),
			AuthorName: staffName, Body: body, AsksReply: asksReply,
		})
		if e != nil {
			return e
		}
		if e := q.TouchPersonThread(ctx, gen.TouchPersonThreadParams{ID: th.ID, AwaitingPerson: asksReply}); e != nil {
			return e
		}
		if staffID != nil {
			if e := q.MarkPersonThreadRead(ctx, gen.MarkPersonThreadReadParams{TenantID: tid, UserID: *staffID, ThreadID: th.ID}); e != nil {
				return e
			}
		}
		detail, e := json.Marshal(map[string]any{"threadId": th.ID, "asksReply": asksReply})
		if e != nil {
			return e
		}
		if e := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tid, ActorUserID: pgThreadUUID(staffID), ActorIdentityID: pgThreadUUID(sender.IdentityID),
			ActorEmail: sender.Email, Action: "person.message.send", TargetUserID: pgThreadUUID(&userID), Detail: detail,
		}); e != nil {
			return e
		}
		if e := feed.Record(ctx, q, tid, feed.Event{
			Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorUserID: staffID,
			ActorIdentityID: sender.IdentityID, ActorName: staffName,
			SubjectUserID: &userID, SubjectName: recipient.Name,
			Summary: fmt.Sprintf("%s sent a message to %s: “%s”", feed.Or(staffName, "Staff"), feed.Or(recipient.Name, "a resident"), feed.Excerpt(body, 120)),
			Link:    "/admin/users/" + userID.String(),
			Detail:  map[string]any{"threadId": th.ID, "messageId": m.ID, "asksReply": asksReply},
		}); e != nil {
			return e
		}
		out = ThreadMessage{
			ID: m.ID, AuthorRole: ThreadAuthorStaff, AuthorUserID: staffID, AuthorIdentityID: sender.IdentityID,
			AuthorName: staffName, Body: body, AsksReply: asksReply, CreatedAt: m.CreatedAt.Time,
		}
		return nil
	})
	if err != nil {
		return ThreadMessage{}, err
	}
	s.goThreadEmail(ctx, func(c context.Context) {
		s.notifyResidentPersonMessage(c, tid, userID, recipient.Email, body, asksReply)
	})
	return out, nil
}

// ReplyPersonMessageFromPerson sends a reply from the person in their direct thread.
func (s *Service) ReplyPersonMessageFromPerson(ctx context.Context, tid, userID uuid.UUID, identityID *uuid.UUID, body string) (ThreadMessage, error) {
	body, err := checkThreadBody(body)
	if err != nil {
		return ThreadMessage{}, err
	}
	var (
		out    ThreadMessage
		member gen.GetPersonMemberForThreadRow
	)
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		member, e = memberActiveForThread(ctx, q, userID)
		if e != nil {
			return e
		}
		out, e = s.replyPersonMessageTx(ctx, q, tid, userID, identityID, member, body)
		return e
	})
	if err != nil {
		return ThreadMessage{}, err
	}
	s.goThreadEmail(ctx, func(c context.Context) {
		s.notifyAdminsPersonMessage(c, tid, userID, member.Name, member.Email, body)
	})
	return out, nil
}

// ReplyPersonMessageFromIdentity sends a message from an authenticated identity in their
// direct office thread, creating an active town user record on first send if needed.
func (s *Service) ReplyPersonMessageFromIdentity(ctx context.Context, tid, identityID uuid.UUID, realIdentityID *uuid.UUID, body string) (ThreadMessage, error) {
	body, err := checkThreadBody(body)
	if err != nil {
		return ThreadMessage{}, err
	}
	var (
		out    ThreadMessage
		userID uuid.UUID
		member gen.GetPersonMemberForThreadRow
	)
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		uid, _, e := auth.EnsureTownRecordTx(ctx, q, tid, identityID)
		if errors.Is(e, auth.ErrRecordDeactivated) {
			return ErrThreadRecipientBlocked
		}
		if e != nil {
			return e
		}
		userID = uid
		member, e = memberActiveForThread(ctx, q, userID)
		if e != nil {
			return e
		}
		identID := realIdentityID
		if identID == nil || *identID == uuid.Nil {
			id := identityID
			identID = &id
		}
		out, e = s.replyPersonMessageTx(ctx, q, tid, userID, identID, member, body)
		return e
	})
	if err != nil {
		return ThreadMessage{}, err
	}
	s.goThreadEmail(ctx, func(c context.Context) {
		s.notifyAdminsPersonMessage(c, tid, userID, member.Name, member.Email, body)
	})
	return out, nil
}

func (s *Service) replyPersonMessageTx(ctx context.Context, q *gen.Queries, tid, userID uuid.UUID, identityID *uuid.UUID, member gen.GetPersonMemberForThreadRow, body string) (ThreadMessage, error) {
	th, e := q.UpsertPersonThread(ctx, gen.UpsertPersonThreadParams{TenantID: tid, UserID: userID})
	if e != nil {
		return ThreadMessage{}, e
	}
	identID := identityID
	if identID == nil || *identID == uuid.Nil {
		id := member.IdentityID
		identID = &id
	}
	m, e := q.InsertPersonMessage(ctx, gen.InsertPersonMessageParams{
		TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorPerson,
		AuthorUserID: pgThreadUUID(&userID), AuthorIdentityID: pgThreadUUID(identID),
		AuthorName: member.Name, Body: body, AsksReply: false,
	})
	if e != nil {
		return ThreadMessage{}, e
	}
	if e := q.TouchPersonThread(ctx, gen.TouchPersonThreadParams{ID: th.ID, AwaitingPerson: false}); e != nil {
		return ThreadMessage{}, e
	}
	if e := q.MarkPersonThreadRead(ctx, gen.MarkPersonThreadReadParams{TenantID: tid, UserID: userID, ThreadID: th.ID}); e != nil {
		return ThreadMessage{}, e
	}
	if e := feed.Record(ctx, q, tid, feed.Event{
		Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &userID,
		ActorIdentityID: identID, ActorName: member.Name,
		SubjectUserID: &userID, SubjectName: member.Name,
		Summary: fmt.Sprintf("%s wrote to the office: “%s”", feed.Or(member.Name, "A resident"), feed.Excerpt(body, 120)),
		Link:    "/console/messages/people/" + userID.String(),
		Detail:  map[string]any{"threadId": th.ID, "messageId": m.ID},
	}); e != nil {
		return ThreadMessage{}, e
	}
	return ThreadMessage{
		ID: m.ID, AuthorRole: ThreadAuthorPerson, AuthorUserID: &userID, AuthorIdentityID: identID,
		AuthorName: member.Name, Body: body, CreatedAt: m.CreatedAt.Time,
	}, nil
}

func (s *Service) goThreadEmail(ctx context.Context, fn func(context.Context)) {
	if s.mailer == nil {
		return
	}
	c := context.WithoutCancel(ctx)
	s.threadWG.Add(1)
	go func() {
		defer s.threadWG.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.ErrorContext(c, "messaging: thread email panicked", "panic", r)
			}
		}()
		fn(c)
	}()
}

func (s *Service) threadBrandAndBase(ctx context.Context, tid uuid.UUID) (email.Brand, string) {
	brand, base := email.DefaultBrand, ""
	if t, err := s.store.Queries().GetTenantByID(ctx, tid); err == nil {
		brand = email.Brand{Name: t.Name, Color: t.PrimaryColor}
		if s.baseFor != nil {
			base = s.baseFor(t.Slug)
		}
	}
	return brand, base
}

func (s *Service) notifyResidentPersonMessage(ctx context.Context, tid, userID uuid.UUID, toEmail, body string, asksReply bool) {
	if strings.TrimSpace(toEmail) == "" || s.mailer == nil {
		return
	}
	brand, base := s.threadBrandAndBase(ctx, tid)
	subject := brand.Name + " harbormaster: a message for you"
	heading := "Message from the harbormaster"
	if asksReply {
		subject = brand.Name + " harbormaster: reply requested"
		heading = "The harbormaster asked you to reply"
	}
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View and reply", URL: base + "/account/messages/office"}
	}
	html, text := email.Render(email.Message{
		Brand: brand, Preheader: heading, Heading: heading,
		Body: Paragraphs(body), Button: btn,
	})
	providerID, err := s.mailer.Send(ctx, auth.Email{To: toEmail, Subject: subject, HTMLBody: html, TextBody: text, Track: true})
	if err != nil {
		slog.ErrorContext(ctx, "messaging: person thread email failed", "tenant", tid, "user", userID, "err", err)
		return
	}
	var pid *string
	if providerID != "" {
		pid = &providerID
	}
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, e := q.InsertEmailMessage(ctx, gen.InsertEmailMessageParams{
			TenantID: tid, ProviderMessageID: pid, Kind: "person_message",
			Subject: subject, RecipientEmail: toEmail,
			RecipientUserID: pgtype.UUID{Bytes: userID, Valid: true},
		})
		return e
	}); err != nil {
		slog.ErrorContext(ctx, "messaging: record person thread email", "tenant", tid, "user", userID, "err", err)
	}
}

func (s *Service) notifyAdminsPersonMessage(ctx context.Context, tid, userID uuid.UUID, personName, personEmail, body string) {
	if s.mailer == nil {
		return
	}
	var emails []string
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListTenantAdmins(ctx)
		for _, r := range rows {
			if r.Status == "active" && strings.TrimSpace(r.Email) != "" {
				emails = append(emails, r.Email)
			}
		}
		return e
	}); err != nil {
		slog.ErrorContext(ctx, "messaging: list active admins", "tenant", tid, "err", err)
		return
	}
	if len(emails) == 0 {
		return
	}
	brand, base := s.threadBrandAndBase(ctx, tid)
	who := feed.Or(strings.TrimSpace(personName), strings.TrimSpace(personEmail))
	if who == "" {
		who = "A resident"
	}
	subject := who + " sent a message to the office"
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View and reply", URL: base + "/console/messages/people/" + userID.String()}
	}
	lines := append([]string{who + " wrote:"}, Paragraphs(body)...)
	if strings.TrimSpace(personEmail) != "" {
		lines = append(lines, "Email: "+personEmail)
	}
	lines = append(lines, "Open the conversation to read and reply.")
	html, text := email.Render(email.Message{
		Brand: brand, Preheader: subject, Heading: subject,
		Body: lines, Button: btn,
	})
	for _, to := range emails {
		if _, err := s.mailer.Send(ctx, auth.Email{To: to, Subject: subject, HTMLBody: html, TextBody: text}); err != nil {
			slog.ErrorContext(ctx, "messaging: admin person thread alert failed", "tenant", tid, "user", userID, "err", err)
		}
	}
}

// MarkPersonThreadRead records read_at for readerUserID on threadUserID's person thread.
func (s *Service) MarkPersonThreadRead(ctx context.Context, tid, readerUserID, threadUserID uuid.UUID) error {
	if readerUserID == uuid.Nil {
		return nil
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		th, e := q.GetPersonThreadByUser(ctx, threadUserID)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		return q.MarkPersonThreadRead(ctx, gen.MarkPersonThreadReadParams{TenantID: tid, UserID: readerUserID, ThreadID: th.ID})
	})
}

// ── Mooring threads & recipient resolution ────────────────────────────────────

// ResolveMooringRecipient resolves the single responsible active recipient for a mooring
// context inside WithTenantTx, or returns ErrMooringHolderRequired / ErrMooringHolderAmbiguous
// so staff must choose explicitly.
func (s *Service) ResolveMooringRecipient(ctx context.Context, tid, mooringID uuid.UUID, explicitHolderUserID *uuid.UUID) (uuid.UUID, error) {
	var resolved uuid.UUID
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		id, e := resolveMooringHolderTx(ctx, q, mooringID, explicitHolderUserID)
		resolved = id
		return e
	})
	return resolved, err
}

// mooringEmailResizeSem limits concurrent image resizes for mooring emails to 2.
var mooringEmailResizeSem = make(chan struct{}, 2)

func cleanMooringPhotoIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func checkMooringMessageInput(body string, photoIDs, draftIDs []uuid.UUID, idempotencyKey string) (string, *string, error) {
	body = strings.TrimSpace(body)
	if utf8.RuneCountInString(body) > MaxThreadMessageLen {
		return "", nil, ErrThreadMessageTooLong
	}
	totalPhotos := len(photoIDs) + len(draftIDs)
	if body == "" && totalPhotos == 0 {
		return "", nil, ErrThreadMessageEmpty
	}
	if totalPhotos > MaxMooringMessagePhotos {
		return "", nil, ErrTooManyMooringMsgPhotos
	}
	var keyPtr *string
	if idempotencyKey != "" {
		trimmed := strings.TrimSpace(idempotencyKey)
		if trimmed == "" || utf8.RuneCountInString(trimmed) > 128 {
			return "", nil, ErrInvalidIdempotencyKey
		}
		keyPtr = &trimmed
	}
	return body, keyPtr, nil
}

func buildThreadPhoto(
	id, mooringID uuid.UUID,
	kind, storageKey, thumbKey, contentType string,
	sizeBytes int64,
	width, height int32,
	caption string,
	uploadedByName string,
	createdAt time.Time,
	staffViewer bool,
) ThreadPhoto {
	p := ThreadPhoto{
		ID:          id,
		MooringID:   mooringID,
		Kind:        kind,
		ContentType: contentType,
		SizeBytes:   sizeBytes,
		Width:       int(width),
		Height:      int(height),
		Caption:     caption,
		CreatedAt:   createdAt,
		storageKey:  storageKey,
		thumbKey:    thumbKey,
	}
	if staffViewer && strings.TrimSpace(uploadedByName) != "" {
		name := uploadedByName
		p.UploadedByName = &name
	}
	return p
}

func loadMooringThreadPhotosTx(ctx context.Context, q *gen.Queries, threadID uuid.UUID, staffViewer bool) (map[uuid.UUID][]ThreadPhoto, error) {
	rows, err := q.ListMooringThreadMessagePhotos(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID][]ThreadPhoto)
	for _, r := range rows {
		out[r.MessageID] = append(out[r.MessageID], buildThreadPhoto(
			r.ID, r.MooringID, r.Kind, r.StorageKey, r.ThumbStorageKey, r.ContentType,
			r.SizeBytes, r.Width, r.Height, r.Caption, r.UploadedByName, r.CreatedAt.Time, staffViewer,
		))
	}
	return out, nil
}

func loadMooringMessagePhotosTx(ctx context.Context, q *gen.Queries, messageID uuid.UUID, staffViewer bool) ([]ThreadPhoto, error) {
	rows, err := q.ListMooringMessagePhotosByMessageID(ctx, messageID)
	if err != nil {
		return nil, err
	}
	out := make([]ThreadPhoto, 0, len(rows))
	for _, r := range rows {
		out = append(out, buildThreadPhoto(
			r.ID, r.MooringID, r.Kind, r.StorageKey, r.ThumbStorageKey, r.ContentType,
			r.SizeBytes, r.Width, r.Height, r.Caption, r.UploadedByName, r.CreatedAt.Time, staffViewer,
		))
	}
	return out, nil
}

func validateExistingMooringPhotosTx(ctx context.Context, q *gen.Queries, mooringID uuid.UUID, existingIDs []uuid.UUID) (map[uuid.UUID]gen.ListMooringPhotosByIDsForMessageRow, error) {
	if len(existingIDs) == 0 {
		return nil, nil
	}
	rows, err := q.ListMooringPhotosByIDsForMessage(ctx, gen.ListMooringPhotosByIDsForMessageParams{
		MooringID: mooringID, Ids: existingIDs,
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]gen.ListMooringPhotosByIDsForMessageRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	for _, id := range existingIDs {
		r, ok := byID[id]
		if !ok {
			return nil, ErrMooringMessagePhoto
		}
		// Staff can attach only non-removed inspection or hardware gallery photos via PhotoIDs.
		// Private 'message' photos from another tenure thread cannot be re-attached across threads.
		if r.Kind != MooringPhotoKindInspection && r.Kind != MooringPhotoKindHardware {
			return nil, ErrMooringMessagePhoto
		}
	}
	return byID, nil
}

func loadMooringPhotosInOrderTx(
	ctx context.Context,
	q *gen.Queries,
	mooringID uuid.UUID,
	existingByID map[uuid.UUID]gen.ListMooringPhotosByIDsForMessageRow,
	existingIDs, promotedIDs []uuid.UUID,
	staffViewer bool,
) ([]ThreadPhoto, error) {
	total := len(existingIDs) + len(promotedIDs)
	if total == 0 {
		return nil, nil
	}
	promotedByID := make(map[uuid.UUID]gen.ListMooringPhotosByIDsForMessageRow, len(promotedIDs))
	if len(promotedIDs) > 0 {
		rows, err := q.ListMooringPhotosByIDsForMessage(ctx, gen.ListMooringPhotosByIDsForMessageParams{
			MooringID: mooringID, Ids: promotedIDs,
		})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			promotedByID[r.ID] = r
		}
	}
	out := make([]ThreadPhoto, 0, total)
	for _, id := range existingIDs {
		r, ok := existingByID[id]
		if !ok {
			return nil, ErrMooringMessagePhoto
		}
		out = append(out, buildThreadPhoto(
			r.ID, r.MooringID, r.Kind, r.StorageKey, r.ThumbStorageKey, r.ContentType,
			r.SizeBytes, r.Width, r.Height, r.Caption, r.UploadedByName, r.CreatedAt.Time, staffViewer,
		))
	}
	for _, id := range promotedIDs {
		r, ok := promotedByID[id]
		if !ok {
			return nil, ErrMooringMessagePhoto
		}
		out = append(out, buildThreadPhoto(
			r.ID, r.MooringID, r.Kind, r.StorageKey, r.ThumbStorageKey, r.ContentType,
			r.SizeBytes, r.Width, r.Height, r.Caption, r.UploadedByName, r.CreatedAt.Time, staffViewer,
		))
	}
	return out, nil
}

func resolveMooringHolderTx(ctx context.Context, q *gen.Queries, mooringID uuid.UUID, explicitHolderUserID *uuid.UUID) (uuid.UUID, error) {
	m, err := q.GetMooringForThread(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && m.RemovedAt.Valid) {
		return uuid.Nil, ErrMooringNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	if explicitHolderUserID != nil && *explicitHolderUserID != uuid.Nil {
		if _, err := memberActiveForThread(ctx, q, *explicitHolderUserID); err != nil {
			return uuid.Nil, err
		}
		return *explicitHolderUserID, nil
	}
	seen := map[uuid.UUID]bool{}
	var candidates []uuid.UUID
	if m.OwnerUserID.Valid {
		id := uuid.UUID(m.OwnerUserID.Bytes)
		if _, err := memberActiveForThread(ctx, q, id); err == nil {
			seen[id] = true
			candidates = append(candidates, id)
		}
	}
	holders, err := q.ListActiveMooringPermitHolders(ctx, pgThreadUUID(&mooringID))
	if err != nil {
		return uuid.Nil, err
	}
	for _, id := range holders {
		if seen[id] {
			continue
		}
		if _, err := memberActiveForThread(ctx, q, id); err == nil {
			seen[id] = true
			candidates = append(candidates, id)
		}
	}
	switch len(candidates) {
	case 0:
		return uuid.Nil, ErrMooringHolderRequired
	case 1:
		return candidates[0], nil
	default:
		return uuid.Nil, ErrMooringHolderAmbiguous
	}
}

func isCurrentMooringHolderTx(ctx context.Context, q *gen.Queries, mooringID, holderUserID uuid.UUID) (gen.GetMooringForThreadRow, bool, error) {
	m, err := q.GetMooringForThread(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return gen.GetMooringForThreadRow{}, false, ErrMooringNotFound
	}
	if err != nil {
		return gen.GetMooringForThreadRow{}, false, err
	}
	if m.OwnerUserID.Valid && uuid.UUID(m.OwnerUserID.Bytes) == holderUserID {
		return m, true, nil
	}
	holders, err := q.ListActiveMooringPermitHolders(ctx, pgThreadUUID(&mooringID))
	if err != nil {
		return gen.GetMooringForThreadRow{}, false, err
	}
	for _, id := range holders {
		if id == holderUserID {
			return m, true, nil
		}
	}
	return m, false, nil
}

// MooringThreadForHolder reads ONLY the tenure thread keyed by (tenant_id, mooring_id, holder_user_id).
// On mooring handoff, Holder B never sees prior staff messages with Holder A.
func (s *Service) MooringThreadForHolder(ctx context.Context, tid, mooringID, holderUserID uuid.UUID) (MooringThread, error) {
	return s.mooringThread(ctx, tid, false, &holderUserID, mooringID, holderUserID)
}

// MooringThreadForAdmin reads one holder's thread on a mooring for town staff.
func (s *Service) MooringThreadForAdmin(ctx context.Context, tid uuid.UUID, adminMemberID *uuid.UUID, mooringID, holderUserID uuid.UUID) (MooringThread, error) {
	return s.mooringThread(ctx, tid, true, adminMemberID, mooringID, holderUserID)
}

func (s *Service) mooringThread(ctx context.Context, tid uuid.UUID, staffViewer bool, readerMemberID *uuid.UUID, mooringID, holderUserID uuid.UUID) (MooringThread, error) {
	var out MooringThread
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMooringForThread(ctx, mooringID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		holder, e := q.GetPersonMemberForThread(ctx, holderUserID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrThreadRecipientFound
		}
		if e != nil {
			return e
		}
		out = MooringThread{
			MooringID:      mooringID,
			MooringLabel:   m.Label,
			HolderUserID:   holderUserID,
			HolderName:     holder.Name,
			HolderEmail:    holder.Email,
			MooringRemoved: m.RemovedAt.Valid,
			EmailAvailable: s.mailer != nil && strings.TrimSpace(holder.Email) != "",
			Messages:       []ThreadMessage{},
		}
		activeMember := holder.UserStatus == "active" && holder.IdentityStatus == "active"
		switch {
		case m.RemovedAt.Valid:
			out.CanSend = false
			out.CannotSendReason = "This mooring was removed."
		case !activeMember:
			out.CanSend = false
			out.CannotSendReason = ErrThreadRecipientBlocked.Error()
		case staffViewer:
			out.CanSend = true
		default:
			_, isHolder, holderErr := isCurrentMooringHolderTx(ctx, q, mooringID, holderUserID)
			if holderErr != nil {
				return holderErr
			}
			out.CanSend = isHolder
			if !isHolder {
				out.CannotSendReason = ErrNotMooringHolder.Error()
			}
		}
		th, e := q.GetMooringThreadByMooringAndHolder(ctx, gen.GetMooringThreadByMooringAndHolderParams{
			MooringID: mooringID, HolderUserID: holderUserID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		thID := th.ID
		out.ID = &thID
		out.AwaitingHolder = th.AwaitingHolder
		if readerMemberID != nil && *readerMemberID != uuid.Nil {
			r, e := q.GetMooringThreadRead(ctx, gen.GetMooringThreadReadParams{UserID: *readerMemberID, ThreadID: th.ID})
			if e != nil && !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
			if e == nil && r.Valid {
				t := r.Time
				out.ReadAt = &t
			}
		}
		photosByMsg, e := loadMooringThreadPhotosTx(ctx, q, th.ID, staffViewer)
		if e != nil {
			return e
		}
		// Always query through the (mooring_id, holder_user_id) key for holders so a tenure
		// handoff cannot leak another holder's thread.
		msgs := make([]ThreadMessage, 0)
		hasReader := readerMemberID != nil && *readerMemberID != uuid.Nil
		if staffViewer {
			rows, e := q.ListMooringThreadMessages(ctx, th.ID)
			if e != nil {
				return e
			}
			for _, r := range rows {
				photos := photosByMsg[r.ID]
				if strings.TrimSpace(r.Body) == "" && len(photos) == 0 {
					continue
				}
				msg := buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					out.ReadAt, true, hasReader, ThreadAuthorHolder,
				)
				msg.Photos = photos
				msgs = append(msgs, msg)
			}
		} else {
			rows, e := q.ListMooringThreadMessagesForHolder(ctx, gen.ListMooringThreadMessagesForHolderParams{
				MooringID: mooringID, HolderUserID: holderUserID,
			})
			if e != nil {
				return e
			}
			for _, r := range rows {
				photos := photosByMsg[r.ID]
				if strings.TrimSpace(r.Body) == "" && len(photos) == 0 {
					continue
				}
				msg := buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					out.ReadAt, false, hasReader, ThreadAuthorHolder,
				)
				msg.Photos = photos
				msgs = append(msgs, msg)
			}
		}
		out.Messages = msgs
		return nil
	})
	return out, err
}

// ListMooringThreadsForAdmin lists all tenure threads and messages for a mooring, newest thread first.
// Town Admins see every holder's correspondence across handoffs.
func (s *Service) ListMooringThreadsForAdmin(ctx context.Context, tid uuid.UUID, adminMemberID *uuid.UUID, mooringID uuid.UUID) ([]MooringThread, error) {
	var out []MooringThread
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMooringForThread(ctx, mooringID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		threads, e := q.ListMooringThreadsByMooring(ctx, mooringID)
		if e != nil {
			return e
		}
		out = make([]MooringThread, 0, len(threads))
		hasReader := adminMemberID != nil && *adminMemberID != uuid.Nil
		for _, th := range threads {
			thID := th.ID
			item := MooringThread{
				ID:             &thID,
				MooringID:      mooringID,
				MooringLabel:   m.Label,
				HolderUserID:   th.HolderUserID,
				HolderName:     th.HolderName,
				HolderEmail:    th.HolderEmail,
				AwaitingHolder: th.AwaitingHolder,
				MooringRemoved: m.RemovedAt.Valid,
				EmailAvailable: s.mailer != nil && strings.TrimSpace(th.HolderEmail) != "",
				Messages:       []ThreadMessage{},
			}
			switch {
			case m.RemovedAt.Valid:
				item.CanSend = false
				item.CannotSendReason = "This mooring was removed."
			case th.HolderUserStatus != "active" || th.HolderIdentityStatus != "active":
				item.CanSend = false
				item.CannotSendReason = ErrThreadRecipientBlocked.Error()
			default:
				item.CanSend = true
			}
			if hasReader {
				r, e := q.GetMooringThreadRead(ctx, gen.GetMooringThreadReadParams{UserID: *adminMemberID, ThreadID: th.ID})
				if e != nil && !errors.Is(e, pgx.ErrNoRows) {
					return e
				}
				if e == nil && r.Valid {
					t := r.Time
					item.ReadAt = &t
				}
			}
			photosByMsg, e := loadMooringThreadPhotosTx(ctx, q, th.ID, true)
			if e != nil {
				return e
			}
			rows, e := q.ListMooringThreadMessages(ctx, th.ID)
			if e != nil {
				return e
			}
			for _, r := range rows {
				photos := photosByMsg[r.ID]
				if strings.TrimSpace(r.Body) == "" && len(photos) == 0 {
					continue
				}
				msg := buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					item.ReadAt, true, hasReader, ThreadAuthorHolder,
				)
				msg.Photos = photos
				item.Messages = append(item.Messages, msg)
			}
			out = append(out, item)
		}
		return nil
	})
	return out, err
}

type pendingMooringEmail struct {
	mooringID    uuid.UUID
	threadID     uuid.UUID
	messageID    uuid.UUID
	holderUserID uuid.UUID
	authorName   string
	body         string
	asksReply    bool
	photoIDs     []uuid.UUID
}

type mooringReplyNotice struct {
	mooringID    uuid.UUID
	mooringLabel string
	holderUserID uuid.UUID
	holderName   string
	holderEmail  string
	body         string
	photoCount   int
}

func staffMooringFeedSummary(staffName, mooringLabel, holderName, body string, photoCount int) string {
	who := feed.Or(staffName, "Staff")
	target := feed.Or(holderName, "a resident")
	title := mooringTitle(mooringLabel)
	if body != "" {
		return fmt.Sprintf("%s sent a message about %s to %s: “%s”", who, title, target, feed.Excerpt(body, 120))
	}
	if photoCount == 1 {
		return fmt.Sprintf("%s sent a photo about %s to %s", who, title, target)
	}
	return fmt.Sprintf("%s sent %d photos about %s to %s", who, photoCount, title, target)
}

func holderMooringFeedSummary(holderName, mooringLabel, body string, photoCount int) string {
	who := feed.Or(holderName, "A resident")
	title := mooringTitle(mooringLabel)
	if body != "" {
		return fmt.Sprintf("%s wrote about %s: “%s”", who, title, feed.Excerpt(body, 120))
	}
	if photoCount == 1 {
		return fmt.Sprintf("%s sent a photo about %s", who, title)
	}
	return fmt.Sprintf("%s sent %d photos about %s", who, photoCount, title)
}

// SendMooringMessageFromStaff sends a staff message in the holder's tenure thread for mooringID.
func (s *Service) SendMooringMessageFromStaff(ctx context.Context, tid uuid.UUID, sender Sender, mooringID uuid.UUID, explicitHolderUserID *uuid.UUID, body string, asksReply bool) (MooringThread, ThreadMessage, error) {
	return s.SendMooringMessageFromStaffWithOptions(ctx, tid, sender, mooringID, SendMooringMessageOptions{
		ExplicitHolderUserID: explicitHolderUserID,
		Body:                 body,
		AsksReply:            asksReply,
	})
}

// SendMooringMessageFromStaffWithOptions sends a staff message in the holder's tenure thread,
// optionally linking permitted mooring gallery photos, atomically promoting private staff photo
// drafts on success, tracking actual email delivery state, and deduplicating retried sends by
// idempotency key.
func (s *Service) SendMooringMessageFromStaffWithOptions(
	ctx context.Context,
	tid uuid.UUID,
	sender Sender,
	mooringID uuid.UUID,
	opts SendMooringMessageOptions,
) (MooringThread, ThreadMessage, error) {
	photoIDs := cleanMooringPhotoIDs(opts.PhotoIDs)
	draftIDs := cleanMooringPhotoIDs(opts.PhotoDraftIDs)
	body, idemKey, err := checkMooringMessageInput(opts.Body, photoIDs, draftIDs, opts.IdempotencyKey)
	if err != nil {
		return MooringThread{}, ThreadMessage{}, err
	}
	notifyEmail := opts.EmailChoice == nil || *opts.EmailChoice

	var (
		threadOut MooringThread
		msgOut    ThreadMessage
		pending   *pendingMooringEmail
	)
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		mooring, e := q.GetMooringForThread(ctx, mooringID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}

		// Check idempotency across the mooring before resolving the current holder, checking
		// removal, validating email choice, or promoting drafts so retries after handoff,
		// release, or removal return the original holder thread without leaking to a new holder.
		if idemKey != nil {
			lockKey := "mooring-msg:" + tid.String() + ":" + mooringID.String() + ":" + ThreadAuthorStaff + ":" + *idemKey
			if e := q.LockMooringMessageWriter(ctx, lockKey); e != nil {
				return e
			}
			existingMsg, me := q.GetStaffMooringMessageByIdempotencyKey(ctx, gen.GetStaffMooringMessageByIdempotencyKeyParams{
				MooringID: mooringID, IdempotencyKey: idemKey,
			})
			if me != nil && !errors.Is(me, pgx.ErrNoRows) {
				return me
			}
			if me == nil {
				photos, pe := loadMooringMessagePhotosTx(ctx, q, existingMsg.ID, true)
				if pe != nil {
					return pe
				}
				thID := existingMsg.ThreadID
				msgOut = ThreadMessage{
					ID:               existingMsg.ID,
					AuthorRole:       existingMsg.AuthorRole,
					AuthorUserID:     uuidFromPG(existingMsg.AuthorUserID),
					AuthorIdentityID: uuidFromPG(existingMsg.AuthorIdentityID),
					AuthorName:       existingMsg.AuthorName,
					Body:             existingMsg.Body,
					AsksReply:        existingMsg.AsksReply,
					EmailRequested:   existingMsg.EmailRequested,
					EmailStatus:      existingMsg.EmailStatus,
					Photos:           photos,
					CreatedAt:        existingMsg.CreatedAt.Time,
				}
				threadOut = MooringThread{
					ID:             &thID,
					MooringID:      mooringID,
					MooringLabel:   mooring.Label,
					HolderUserID:   existingMsg.HolderUserID,
					HolderName:     existingMsg.HolderName,
					HolderEmail:    existingMsg.HolderEmail,
					AwaitingHolder: existingMsg.AwaitingHolder,
					CanSend:        !mooring.RemovedAt.Valid,
					EmailAvailable: s.mailer != nil && strings.TrimSpace(existingMsg.HolderEmail) != "",
					MooringRemoved: mooring.RemovedAt.Valid,
					Messages:       []ThreadMessage{msgOut},
				}
				return nil
			}
		}

		if mooring.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		holderID, e := resolveMooringHolderTx(ctx, q, mooringID, opts.ExplicitHolderUserID)
		if e != nil {
			return e
		}
		holder, e := memberActiveForThread(ctx, q, holderID)
		if e != nil {
			return e
		}
		available := s.mailer != nil && strings.TrimSpace(holder.Email) != ""

		if opts.EmailChoice != nil && *opts.EmailChoice && !available {
			return ErrMooringEmailUnavailable
		}
		existingByID, e := validateExistingMooringPhotosTx(ctx, q, mooringID, photoIDs)
		if e != nil {
			return e
		}
		staffID, staffName, e := feed.MemberAndName(ctx, q, sender.MemberID, feed.CtxName(ctx, feed.Or(sender.Email, "Staff")))
		if e != nil {
			return e
		}
		uploaderIdentID := uuid.Nil
		if sender.IdentityID != nil {
			uploaderIdentID = *sender.IdentityID
		}
		promotedIDs, e := s.promoteMooringPhotoDraftsTx(ctx, q, tid, mooringID, uploaderIdentID, staffID, true, draftIDs)
		if e != nil {
			return e
		}
		attachedPhotos, e := loadMooringPhotosInOrderTx(ctx, q, mooringID, existingByID, photoIDs, promotedIDs, true)
		if e != nil {
			return e
		}
		allPhotoIDs := make([]uuid.UUID, 0, len(attachedPhotos))
		for _, p := range attachedPhotos {
			allPhotoIDs = append(allPhotoIDs, p.ID)
		}

		th, e := q.UpsertMooringThread(ctx, gen.UpsertMooringThreadParams{
			TenantID: tid, MooringID: mooringID, HolderUserID: holderID,
		})
		if e != nil {
			return e
		}
		emailReq := notifyEmail
		var emailStatus *string
		if notifyEmail {
			status := "pending"
			if !available {
				status = "unavailable"
			}
			emailStatus = &status
		}
		m, e := q.InsertMooringMessage(ctx, gen.InsertMooringMessageParams{
			TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorStaff,
			AuthorUserID: pgThreadUUID(staffID), AuthorIdentityID: pgThreadUUID(sender.IdentityID),
			AuthorName: staffName, Body: body, AsksReply: opts.AsksReply,
			EmailRequested: &emailReq, EmailStatus: emailStatus, IdempotencyKey: idemKey,
		})
		if e != nil {
			return e
		}
		for pos, pid := range allPhotoIDs {
			if e := q.InsertMooringMessagePhoto(ctx, gen.InsertMooringMessagePhotoParams{
				TenantID: tid, MessageID: m.ID, PhotoID: pid, Position: int32(pos),
			}); e != nil {
				return e
			}
		}
		if e := q.TouchMooringThread(ctx, gen.TouchMooringThreadParams{ID: th.ID, AwaitingHolder: opts.AsksReply}); e != nil {
			return e
		}
		if staffID != nil {
			if e := q.MarkMooringThreadRead(ctx, gen.MarkMooringThreadReadParams{TenantID: tid, UserID: *staffID, ThreadID: th.ID}); e != nil {
				return e
			}
		}
		detail, e := json.Marshal(map[string]any{
			"mooringId":   mooringID,
			"threadId":    th.ID,
			"asksReply":   opts.AsksReply,
			"photoIds":    allPhotoIDs,
			"notifyEmail": notifyEmail,
		})
		if e != nil {
			return e
		}
		if e := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tid, ActorUserID: pgThreadUUID(staffID), ActorIdentityID: pgThreadUUID(sender.IdentityID),
			ActorEmail: sender.Email, Action: "mooring.message.send", TargetUserID: pgThreadUUID(&holderID), Detail: detail,
		}); e != nil {
			return e
		}
		mid := mooringID
		if e := feed.Guard(ctx, q, "message.from_staff", func() error {
			return feed.Record(ctx, q, tid, feed.Event{
				Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorUserID: staffID,
				ActorIdentityID: sender.IdentityID, ActorName: staffName,
				SubjectUserID: &holderID, SubjectName: holder.Name, MooringID: &mid,
				Summary: staffMooringFeedSummary(staffName, mooring.Label, holder.Name, body, len(allPhotoIDs)),
				Link:    "/console/moorings/" + mooringID.String(),
				Detail:  map[string]any{"threadId": th.ID, "messageId": m.ID, "mooringId": mooringID, "asksReply": opts.AsksReply, "photoIds": allPhotoIDs},
			})
		}); e != nil {
			return e
		}
		thID := th.ID
		msgOut = ThreadMessage{
			ID:               m.ID,
			AuthorRole:       ThreadAuthorStaff,
			AuthorUserID:     staffID,
			AuthorIdentityID: sender.IdentityID,
			AuthorName:       staffName,
			Body:             body,
			AsksReply:        opts.AsksReply,
			EmailRequested:   &emailReq,
			EmailStatus:      emailStatus,
			Photos:           attachedPhotos,
			CreatedAt:        m.CreatedAt.Time,
		}
		threadOut = MooringThread{
			ID:             &thID,
			MooringID:      mooringID,
			MooringLabel:   mooring.Label,
			HolderUserID:   holderID,
			HolderName:     holder.Name,
			HolderEmail:    holder.Email,
			AwaitingHolder: opts.AsksReply,
			CanSend:        true,
			EmailAvailable: available,
			MooringRemoved: false,
			Messages:       []ThreadMessage{msgOut},
		}
		if notifyEmail && available {
			pending = &pendingMooringEmail{
				mooringID:    mooringID,
				threadID:     th.ID,
				messageID:    m.ID,
				holderUserID: holderID,
				authorName:   staffName,
				body:         body,
				asksReply:    opts.AsksReply,
				photoIDs:     allPhotoIDs,
			}
		}
		return nil
	})
	if err != nil {
		return MooringThread{}, ThreadMessage{}, err
	}
	if pending != nil {
		p := *pending
		s.goThreadEmail(ctx, func(c context.Context) {
			s.notifyHolderMooringMessage(c, tid, p)
		})
	}
	return threadOut, msgOut, nil
}

// ReplyMooringMessageFromHolder lets the current mooring holder reply in their own tenure thread.
func (s *Service) ReplyMooringMessageFromHolder(ctx context.Context, tid, mooringID, holderUserID uuid.UUID, identityID *uuid.UUID, body string) (ThreadMessage, error) {
	return s.ReplyMooringMessageFromHolderWithOptions(ctx, tid, mooringID, holderUserID, ReplyMooringMessageOptions{
		IdentityID: identityID,
		Body:       body,
	})
}

// ReplyMooringMessageFromHolderWithOptions lets the current mooring holder reply with text and/or
// private holder photo drafts, deduplicating safe retries by idempotency key and alerting active
// town admins off-request after commit.
func (s *Service) ReplyMooringMessageFromHolderWithOptions(
	ctx context.Context,
	tid, mooringID, holderUserID uuid.UUID,
	opts ReplyMooringMessageOptions,
) (ThreadMessage, error) {
	draftIDs := cleanMooringPhotoIDs(opts.PhotoDraftIDs)
	body, idemKey, err := checkMooringMessageInput(opts.Body, nil, draftIDs, opts.IdempotencyKey)
	if err != nil {
		return ThreadMessage{}, err
	}
	var (
		out    ThreadMessage
		notice *mooringReplyNotice
	)
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		member, e := memberActiveForThread(ctx, q, holderUserID)
		if e != nil {
			return e
		}
		mooring, ok, e := isCurrentMooringHolderTx(ctx, q, mooringID, holderUserID)
		if e != nil {
			return e
		}
		if mooring.RemovedAt.Valid {
			return ErrMooringNotFound
		}
		if !ok {
			return ErrNotMooringHolder
		}
		identID := opts.IdentityID
		if identID == nil || *identID == uuid.Nil {
			id := member.IdentityID
			identID = &id
		}
		if idemKey != nil {
			lockKey := "mooring-msg:" + tid.String() + ":" + mooringID.String() + ":" + holderUserID.String() + ":" + ThreadAuthorHolder + ":" + *idemKey
			if e := q.LockMooringMessageWriter(ctx, lockKey); e != nil {
				return e
			}
			existingThread, te := q.GetMooringThreadByMooringAndHolder(ctx, gen.GetMooringThreadByMooringAndHolderParams{
				MooringID: mooringID, HolderUserID: holderUserID,
			})
			if te != nil && !errors.Is(te, pgx.ErrNoRows) {
				return te
			}
			if te == nil {
				existingMsg, me := q.GetMooringMessageByIdempotencyKey(ctx, gen.GetMooringMessageByIdempotencyKeyParams{
					ThreadID: existingThread.ID, AuthorRole: ThreadAuthorHolder, IdempotencyKey: idemKey,
				})
				if me != nil && !errors.Is(me, pgx.ErrNoRows) {
					return me
				}
				if me == nil {
					photos, pe := loadMooringMessagePhotosTx(ctx, q, existingMsg.ID, false)
					if pe != nil {
						return pe
					}
					out = ThreadMessage{
						ID:               existingMsg.ID,
						AuthorRole:       existingMsg.AuthorRole,
						AuthorUserID:     uuidFromPG(existingMsg.AuthorUserID),
						AuthorIdentityID: uuidFromPG(existingMsg.AuthorIdentityID),
						AuthorName:       existingMsg.AuthorName,
						Body:             existingMsg.Body,
						AsksReply:        existingMsg.AsksReply,
						EmailRequested:   existingMsg.EmailRequested,
						EmailStatus:      existingMsg.EmailStatus,
						Photos:           photos,
						CreatedAt:        existingMsg.CreatedAt.Time,
					}
					return nil
				}
			}
		}

		promotedIDs, e := s.promoteMooringPhotoDraftsTx(ctx, q, tid, mooringID, *identID, &holderUserID, false, draftIDs)
		if e != nil {
			return e
		}
		attachedPhotos, e := loadMooringPhotosInOrderTx(ctx, q, mooringID, nil, nil, promotedIDs, false)
		if e != nil {
			return e
		}
		th, e := q.UpsertMooringThread(ctx, gen.UpsertMooringThreadParams{
			TenantID: tid, MooringID: mooringID, HolderUserID: holderUserID,
		})
		if e != nil {
			return e
		}
		m, e := q.InsertMooringMessage(ctx, gen.InsertMooringMessageParams{
			TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorHolder,
			AuthorUserID: pgThreadUUID(&holderUserID), AuthorIdentityID: pgThreadUUID(identID),
			AuthorName: member.Name, Body: body, AsksReply: false,
			IdempotencyKey: idemKey,
		})
		if e != nil {
			return e
		}
		for pos, pid := range promotedIDs {
			if e := q.InsertMooringMessagePhoto(ctx, gen.InsertMooringMessagePhotoParams{
				TenantID: tid, MessageID: m.ID, PhotoID: pid, Position: int32(pos),
			}); e != nil {
				return e
			}
		}
		if e := q.TouchMooringThread(ctx, gen.TouchMooringThreadParams{ID: th.ID, AwaitingHolder: false}); e != nil {
			return e
		}
		if e := q.MarkMooringThreadRead(ctx, gen.MarkMooringThreadReadParams{TenantID: tid, UserID: holderUserID, ThreadID: th.ID}); e != nil {
			return e
		}
		mid := mooringID
		if e := feed.Guard(ctx, q, "message.from_resident", func() error {
			return feed.Record(ctx, q, tid, feed.Event{
				Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &holderUserID,
				ActorIdentityID: identID, ActorName: member.Name,
				SubjectUserID: &holderUserID, SubjectName: member.Name, MooringID: &mid,
				Summary: holderMooringFeedSummary(member.Name, mooring.Label, body, len(promotedIDs)),
				Link:    "/console/moorings/" + mooringID.String(),
				Detail:  map[string]any{"threadId": th.ID, "messageId": m.ID, "mooringId": mooringID, "photoIds": promotedIDs},
			})
		}); e != nil {
			return e
		}
		out = ThreadMessage{
			ID:               m.ID,
			AuthorRole:       ThreadAuthorHolder,
			AuthorUserID:     &holderUserID,
			AuthorIdentityID: identID,
			AuthorName:       member.Name,
			Body:             body,
			Photos:           attachedPhotos,
			CreatedAt:        m.CreatedAt.Time,
		}
		notice = &mooringReplyNotice{
			mooringID:    mooringID,
			mooringLabel: mooring.Label,
			holderUserID: holderUserID,
			holderName:   member.Name,
			holderEmail:  member.Email,
			body:         body,
			photoCount:   len(promotedIDs),
		}
		return nil
	})
	if err != nil {
		return ThreadMessage{}, err
	}
	if notice != nil {
		n := *notice
		s.goThreadEmail(ctx, func(c context.Context) {
			s.notifyAdminsMooringReply(c, tid, n)
		})
	}
	return out, nil
}

type emailPhotoRef struct {
	id          uuid.UUID
	storageKey  string
	contentType string
}

func (s *Service) setMooringMessageEmailStatus(ctx context.Context, tid, messageID uuid.UUID, status string) {
	st := status
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return q.SetMooringMessageEmailResult(ctx, gen.SetMooringMessageEmailResultParams{
			ID: messageID, EmailStatus: &st,
		})
	}); err != nil {
		slog.ErrorContext(ctx, "messaging: update mooring email status failed", "tenant", tid, "message", messageID, "status", status, "err", err)
	}
}

func (s *Service) readMooringBlob(ctx context.Context, key string, limit int64) ([]byte, error) {
	rc, err := s.blob.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

func (s *Service) mooringEmailImage(ctx context.Context, ref emailPhotoRef) ([]byte, error) {
	if s.blob == nil {
		return nil, ErrMooringNoPhotoStore
	}
	if b, err := s.readMooringBlob(ctx, mooringEmailKey(ref.storageKey), MaxMooringPhotoBytes); err == nil && len(b) > 0 {
		return b, nil
	}
	mooringEmailResizeSem <- struct{}{}
	defer func() { <-mooringEmailResizeSem }()
	data, err := s.readMooringBlob(ctx, ref.storageKey, MaxMooringPhotoBytes+1)
	if err != nil {
		return nil, err
	}
	th, err := images.Resize(data, ref.contentType, MooringInlinePhotoSide, MooringInlinePhotoQuality)
	if err != nil {
		return nil, err
	}
	return th.JPEG, nil
}

func (s *Service) mooringInlinePhotos(ctx context.Context, mooringID uuid.UUID, refs []emailPhotoRef) []auth.InlineImage {
	if s.blob == nil || len(refs) == 0 {
		return nil
	}
	var out []auth.InlineImage
	for _, ref := range refs {
		if len(out) >= MaxMooringInlinePhotos {
			break
		}
		data, err := s.mooringEmailImage(ctx, ref)
		if err != nil {
			slog.ErrorContext(ctx, "messaging: mooring inline photo read failed", "mooring", mooringID, "photo", ref.id, "err", err)
			continue
		}
		n := len(out) + 1
		out = append(out, auth.InlineImage{
			ContentID:   "p" + strconv.Itoa(n),
			Name:        fmt.Sprintf("photo-%d.jpg", n),
			ContentType: "image/jpeg",
			Data:        data,
		})
	}
	return out
}

func (s *Service) notifyHolderMooringMessage(ctx context.Context, tid uuid.UUID, p pendingMooringEmail) {
	if s.mailer == nil {
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, "unavailable")
		return
	}
	var (
		mooringLabel  string
		toEmail       string
		unclaimed     bool
		visiblePhotos []emailPhotoRef
		canDeliver    bool
	)
	// Re-verify mooring, thread ownership, active recipient email, and non-removed photos
	// at send time. Never re-resolve moorings.owner_user_id so a handoff cannot leak
	// Holder A's private message or photos to Holder B.
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		m, e := q.GetMooringForThread(ctx, p.mooringID)
		if errors.Is(e, pgx.ErrNoRows) || (e == nil && m.RemovedAt.Valid) {
			return nil
		}
		if e != nil {
			return e
		}
		th, e := q.GetMooringThreadByMooringAndHolder(ctx, gen.GetMooringThreadByMooringAndHolderParams{
			MooringID: p.mooringID, HolderUserID: p.holderUserID,
		})
		if errors.Is(e, pgx.ErrNoRows) || (e == nil && th.ID != p.threadID) {
			return nil
		}
		if e != nil {
			return e
		}
		holder, e := memberActiveForThread(ctx, q, p.holderUserID)
		if errors.Is(e, ErrThreadRecipientFound) || errors.Is(e, ErrThreadRecipientBlocked) {
			return nil
		}
		if e != nil {
			return e
		}
		if strings.TrimSpace(holder.Email) == "" {
			return nil
		}
		mooringLabel = m.Label
		toEmail = holder.Email
		if ident, ie := q.GetIdentityByID(ctx, holder.IdentityID); ie == nil {
			unclaimed = ident.PasswordHash == nil || *ident.PasswordHash == ""
		}
		for _, pid := range p.photoIDs {
			row, pe := q.GetMooringPhotoForEmail(ctx, gen.GetMooringPhotoForEmailParams{
				ID: pid, MooringID: p.mooringID, MessageID: p.messageID,
			})
			if errors.Is(pe, pgx.ErrNoRows) {
				continue
			}
			if pe != nil {
				return pe
			}
			visiblePhotos = append(visiblePhotos, emailPhotoRef{
				id: pid, storageKey: row.StorageKey, contentType: row.ContentType,
			})
		}
		canDeliver = true
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "messaging: mooring email send-time check failed", "tenant", tid, "message", p.messageID, "err", err)
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, "failed")
		return
	}
	if !canDeliver || (strings.TrimSpace(p.body) == "" && len(visiblePhotos) == 0) {
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, "unavailable")
		return
	}

	inline := s.mooringInlinePhotos(ctx, p.mooringID, visiblePhotos)
	morePhotos := len(visiblePhotos) - len(inline)

	brand, base := s.threadBrandAndBase(ctx, tid)
	title := mooringTitle(mooringLabel)
	subject := brand.Name + " harbormaster: a message about " + title
	heading := "A message about " + title
	if p.asksReply {
		subject = brand.Name + " harbormaster asked about " + title
		heading = "A question about " + title
	}
	who := feed.PublicStaffName(p.authorName)
	var bodyLines []string
	if strings.TrimSpace(p.body) != "" {
		bodyLines = append(bodyLines, who+" at "+brand.Name+" wrote to you about "+title+":")
		bodyLines = append(bodyLines, Paragraphs(p.body)...)
	} else if len(visiblePhotos) == 1 {
		bodyLines = append(bodyLines, who+" at "+brand.Name+" sent you a photo about "+title+".")
	} else {
		bodyLines = append(bodyLines, fmt.Sprintf("%s at %s sent you %d photos about %s.", who, brand.Name, len(visiblePhotos), title))
	}
	if p.asksReply {
		bodyLines = append(bodyLines, "The harbormaster asks you to reply. Open your mooring conversation to answer, and add photos if they help.")
	}
	switch {
	case morePhotos == 1:
		bodyLines = append(bodyLines, "There is 1 more photo in your mooring conversation.")
	case morePhotos > 1:
		bodyLines = append(bodyLines, fmt.Sprintf("There are %d more photos in your mooring conversation.", morePhotos))
	}

	path := "/account/messages/moorings/" + p.mooringID.String()
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View and reply", URL: base + path}
	}
	track := true
	if unclaimed && s.claimLink != nil && base != "" {
		link, e := s.claimLink(ctx, base, toEmail, path)
		if e != nil {
			slog.ErrorContext(ctx, "messaging: mooring claim link", "err", e, "mooring_id", p.mooringID, "thread_id", p.threadID)
		} else if link != "" {
			btn = &email.Button{Text: "Set your password and reply", URL: link}
			track = false
		}
	}
	emailImages := make([]email.Image, 0, len(inline))
	for i, im := range inline {
		emailImages = append(emailImages, email.Image{
			ContentID: im.ContentID,
			Alt:       fmt.Sprintf("Photo %d of %s", i+1, title),
		})
	}
	html, text := email.Render(email.Message{
		Brand:     brand,
		Preheader: heading,
		Heading:   heading,
		Body:      bodyLines,
		Images:    emailImages,
		Button:    btn,
	})
	providerID, err := s.mailer.Send(ctx, auth.Email{
		To:       toEmail,
		Subject:  subject,
		HTMLBody: html,
		TextBody: text,
		Track:    track,
		Inline:   inline,
	})
	if err != nil {
		slog.ErrorContext(ctx, "messaging: mooring thread email failed", "tenant", tid, "mooring", p.mooringID, "message", p.messageID, "err", err)
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, "failed")
		return
	}
	if providerID == "" {
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, "unavailable")
		return
	}
	sentStatus := "sent"
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if _, e := q.InsertEmailMessage(ctx, gen.InsertEmailMessageParams{
			TenantID:          tid,
			ProviderMessageID: &providerID,
			Kind:              "mooring_message",
			Subject:           subject,
			RecipientEmail:    toEmail,
			RecipientUserID:   pgtype.UUID{Bytes: p.holderUserID, Valid: true},
		}); e != nil {
			return e
		}
		return q.SetMooringMessageEmailResult(ctx, gen.SetMooringMessageEmailResultParams{
			ID: p.messageID, EmailStatus: &sentStatus,
		})
	}); err != nil {
		slog.ErrorContext(ctx, "messaging: record mooring thread email failed", "tenant", tid, "mooring", p.mooringID, "message", p.messageID, "err", err)
		s.setMooringMessageEmailStatus(ctx, tid, p.messageID, sentStatus)
	}
}

func (s *Service) notifyAdminsMooringReply(ctx context.Context, tid uuid.UUID, n mooringReplyNotice) {
	if s.mailer == nil {
		return
	}
	var emails []string
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListTenantAdmins(ctx)
		for _, r := range rows {
			if r.Status == "active" && strings.TrimSpace(r.Email) != "" {
				emails = append(emails, r.Email)
			}
		}
		return e
	}); err != nil {
		slog.ErrorContext(ctx, "messaging: list active admins for mooring reply", "tenant", tid, "mooring", n.mooringID, "err", err)
		return
	}
	if len(emails) == 0 {
		return
	}
	brand, base := s.threadBrandAndBase(ctx, tid)
	who := feed.Or(strings.TrimSpace(n.holderName), strings.TrimSpace(n.holderEmail))
	if who == "" {
		who = "A mooring holder"
	}
	title := mooringTitle(n.mooringLabel)
	subject := who + " wrote about " + title
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View and reply", URL: base + "/console/moorings/" + n.mooringID.String()}
	}
	var lines []string
	if strings.TrimSpace(n.body) != "" {
		intro := who + " wrote about " + title
		switch {
		case n.photoCount == 1:
			intro += " (1 photo)"
		case n.photoCount > 1:
			intro += fmt.Sprintf(" (%d photos)", n.photoCount)
		}
		lines = append(lines, intro+":")
		lines = append(lines, Paragraphs(n.body)...)
	} else if n.photoCount == 1 {
		lines = append(lines, who+" sent 1 photo about "+title+".")
	} else {
		lines = append(lines, fmt.Sprintf("%s sent %d photos about %s.", who, n.photoCount, title))
	}
	if strings.TrimSpace(n.holderEmail) != "" {
		lines = append(lines, "Email: "+n.holderEmail)
	}
	lines = append(lines, "Open the mooring to read the conversation and reply.")
	html, text := email.Render(email.Message{
		Brand:     brand,
		Preheader: subject,
		Heading:   subject,
		Body:      lines,
		Button:    btn,
	})
	for _, to := range emails {
		if _, err := s.mailer.Send(ctx, auth.Email{To: to, Subject: subject, HTMLBody: html, TextBody: text}); err != nil {
			slog.ErrorContext(ctx, "messaging: admin mooring reply alert failed", "tenant", tid, "mooring", n.mooringID, "holder", n.holderUserID, "err", err)
		}
	}
}

// MarkMooringThreadRead marks (mooringID, holderUserID)'s thread as read for readerUserID.
func (s *Service) MarkMooringThreadRead(ctx context.Context, tid, readerUserID, mooringID, holderUserID uuid.UUID) error {
	if readerUserID == uuid.Nil {
		return nil
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		th, e := q.GetMooringThreadByMooringAndHolder(ctx, gen.GetMooringThreadByMooringAndHolderParams{
			MooringID: mooringID, HolderUserID: holderUserID,
		})
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		return q.MarkMooringThreadRead(ctx, gen.MarkMooringThreadReadParams{TenantID: tid, UserID: readerUserID, ThreadID: th.ID})
	})
}
