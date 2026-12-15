package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	ID             *uuid.UUID
	MooringID      uuid.UUID
	MooringLabel   string
	HolderUserID   uuid.UUID
	HolderName     string
	HolderEmail    string
	AwaitingHolder bool
	ReadAt         *time.Time
	Messages       []ThreadMessage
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

func resolveMooringHolderTx(ctx context.Context, q *gen.Queries, mooringID uuid.UUID, explicitHolderUserID *uuid.UUID) (uuid.UUID, error) {
	m, err := q.GetMooringForThread(ctx, mooringID)
	if errors.Is(err, pgx.ErrNoRows) {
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
			MooringID: mooringID, MooringLabel: m.Label,
			HolderUserID: holderUserID, HolderName: holder.Name, HolderEmail: holder.Email,
			Messages: []ThreadMessage{},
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
		// Always query through the (mooring_id, holder_user_id) key for holders so a tenure
		// handoff cannot leak another holder's thread.
		var msgs []ThreadMessage
		hasReader := readerMemberID != nil && *readerMemberID != uuid.Nil
		if staffViewer {
			rows, e := q.ListMooringThreadMessages(ctx, th.ID)
			if e != nil {
				return e
			}
			for _, r := range rows {
				msgs = append(msgs, buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					out.ReadAt, true, hasReader, ThreadAuthorHolder,
				))
			}
		} else {
			rows, e := q.ListMooringThreadMessagesForHolder(ctx, gen.ListMooringThreadMessagesForHolderParams{
				MooringID: mooringID, HolderUserID: holderUserID,
			})
			if e != nil {
				return e
			}
			for _, r := range rows {
				msgs = append(msgs, buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					out.ReadAt, false, hasReader, ThreadAuthorHolder,
				))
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
				ID: &thID, MooringID: mooringID, MooringLabel: m.Label,
				HolderUserID: th.HolderUserID, HolderName: th.HolderName, HolderEmail: th.HolderEmail,
				AwaitingHolder: th.AwaitingHolder, Messages: []ThreadMessage{},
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
			rows, e := q.ListMooringThreadMessages(ctx, th.ID)
			if e != nil {
				return e
			}
			for _, r := range rows {
				item.Messages = append(item.Messages, buildThreadMessage(
					r.ID, r.AuthorRole, r.AuthorUserID, r.AuthorIdentityID, r.AuthorName, r.Body,
					r.AsksReply, r.EmailRequested, r.EmailStatus, r.CreatedAt.Time,
					item.ReadAt, true, hasReader, ThreadAuthorHolder,
				))
			}
			out = append(out, item)
		}
		return nil
	})
	return out, err
}

// SendMooringMessageFromStaff sends a staff message in the holder's tenure thread for mooringID.
func (s *Service) SendMooringMessageFromStaff(ctx context.Context, tid uuid.UUID, sender Sender, mooringID uuid.UUID, explicitHolderUserID *uuid.UUID, body string, asksReply bool) (MooringThread, ThreadMessage, error) {
	body, err := checkThreadBody(body)
	if err != nil {
		return MooringThread{}, ThreadMessage{}, err
	}
	var threadOut MooringThread
	var msgOut ThreadMessage
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		holderID, e := resolveMooringHolderTx(ctx, q, mooringID, explicitHolderUserID)
		if e != nil {
			return e
		}
		mooring, e := q.GetMooringForThread(ctx, mooringID)
		if errors.Is(e, pgx.ErrNoRows) || (e == nil && mooring.RemovedAt.Valid) {
			return ErrMooringNotFound
		}
		if e != nil {
			return e
		}
		holder, e := memberActiveForThread(ctx, q, holderID)
		if e != nil {
			return e
		}
		staffID, staffName, e := feed.MemberAndName(ctx, q, sender.MemberID, feed.CtxName(ctx, feed.Or(sender.Email, "Staff")))
		if e != nil {
			return e
		}
		th, e := q.UpsertMooringThread(ctx, gen.UpsertMooringThreadParams{
			TenantID: tid, MooringID: mooringID, HolderUserID: holderID,
		})
		if e != nil {
			return e
		}
		m, e := q.InsertMooringMessage(ctx, gen.InsertMooringMessageParams{
			TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorStaff,
			AuthorUserID: pgThreadUUID(staffID), AuthorIdentityID: pgThreadUUID(sender.IdentityID),
			AuthorName: staffName, Body: body, AsksReply: asksReply,
		})
		if e != nil {
			return e
		}
		if e := q.TouchMooringThread(ctx, gen.TouchMooringThreadParams{ID: th.ID, AwaitingHolder: asksReply}); e != nil {
			return e
		}
		if staffID != nil {
			if e := q.MarkMooringThreadRead(ctx, gen.MarkMooringThreadReadParams{TenantID: tid, UserID: *staffID, ThreadID: th.ID}); e != nil {
				return e
			}
		}
		detail, e := json.Marshal(map[string]any{"mooringId": mooringID, "threadId": th.ID, "asksReply": asksReply})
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
		if e := feed.Record(ctx, q, tid, feed.Event{
			Kind: "message.from_staff", ActorKind: feed.ActorStaff, ActorUserID: staffID,
			ActorIdentityID: sender.IdentityID, ActorName: staffName,
			SubjectUserID: &holderID, SubjectName: holder.Name, MooringID: &mid,
			Summary: fmt.Sprintf("%s sent a message about %s to %s: “%s”",
				feed.Or(staffName, "Staff"), mooringTitle(mooring.Label), feed.Or(holder.Name, "a resident"), feed.Excerpt(body, 120)),
			Link:   "/admin/harbor",
			Detail: map[string]any{"threadId": th.ID, "messageId": m.ID, "mooringId": mooringID, "asksReply": asksReply},
		}); e != nil {
			return e
		}
		thID := th.ID
		msgOut = ThreadMessage{
			ID: m.ID, AuthorRole: ThreadAuthorStaff, AuthorUserID: staffID, AuthorIdentityID: sender.IdentityID,
			AuthorName: staffName, Body: body, AsksReply: asksReply, CreatedAt: m.CreatedAt.Time,
		}
		threadOut = MooringThread{
			ID: &thID, MooringID: mooringID, MooringLabel: mooring.Label,
			HolderUserID: holderID, HolderName: holder.Name, HolderEmail: holder.Email,
			AwaitingHolder: asksReply, Messages: []ThreadMessage{msgOut},
		}
		return nil
	})
	return threadOut, msgOut, err
}

// ReplyMooringMessageFromHolder lets the current mooring holder reply in their own tenure thread.
func (s *Service) ReplyMooringMessageFromHolder(ctx context.Context, tid, mooringID, holderUserID uuid.UUID, identityID *uuid.UUID, body string) (ThreadMessage, error) {
	body, err := checkThreadBody(body)
	if err != nil {
		return ThreadMessage{}, err
	}
	var out ThreadMessage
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
		th, e := q.UpsertMooringThread(ctx, gen.UpsertMooringThreadParams{
			TenantID: tid, MooringID: mooringID, HolderUserID: holderUserID,
		})
		if e != nil {
			return e
		}
		identID := identityID
		if identID == nil || *identID == uuid.Nil {
			id := member.IdentityID
			identID = &id
		}
		m, e := q.InsertMooringMessage(ctx, gen.InsertMooringMessageParams{
			TenantID: tid, ThreadID: th.ID, AuthorRole: ThreadAuthorHolder,
			AuthorUserID: pgThreadUUID(&holderUserID), AuthorIdentityID: pgThreadUUID(identID),
			AuthorName: member.Name, Body: body, AsksReply: false,
		})
		if e != nil {
			return e
		}
		if e := q.TouchMooringThread(ctx, gen.TouchMooringThreadParams{ID: th.ID, AwaitingHolder: false}); e != nil {
			return e
		}
		if e := q.MarkMooringThreadRead(ctx, gen.MarkMooringThreadReadParams{TenantID: tid, UserID: holderUserID, ThreadID: th.ID}); e != nil {
			return e
		}
		mid := mooringID
		if e := feed.Record(ctx, q, tid, feed.Event{
			Kind: "message.from_resident", ActorKind: feed.ActorResident, ActorUserID: &holderUserID,
			ActorIdentityID: identID, ActorName: member.Name,
			SubjectUserID: &holderUserID, SubjectName: member.Name, MooringID: &mid,
			Summary: fmt.Sprintf("%s wrote about %s: “%s”", feed.Or(member.Name, "A resident"), mooringTitle(mooring.Label), feed.Excerpt(body, 120)),
			Link:    "/admin/harbor",
			Detail:  map[string]any{"threadId": th.ID, "messageId": m.ID, "mooringId": mooringID},
		}); e != nil {
			return e
		}
		out = ThreadMessage{
			ID: m.ID, AuthorRole: ThreadAuthorHolder, AuthorUserID: &holderUserID, AuthorIdentityID: identID,
			AuthorName: member.Name, Body: body, CreatedAt: m.CreatedAt.Time,
		}
		return nil
	})
	return out, err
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
