package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// The channels. A new one (e.g. a push notification) is a constant here, an entry in
// Channels, a case in deliver, and the value in the broadcasts/broadcast_deliveries CHECKs.
const (
	ChannelEmail = "email"
	ChannelInApp = "in_app"
	ChannelSMS   = "sms"
)

// Limits, so one message cannot fill a mailbox or a text with pages of text.
const (
	MaxSubject = 200
	MaxBody    = 10000
	// MaxSMSBody: a text this long is split by the carrier into a few segments; longer is
	// refused rather than cut, so the person never reads half a warning.
	MaxSMSBody = 640
	batchSize  = 50
	sampleSize = 25
)

// SMSSender sends one text message and returns the provider's id. Nil = texting is not set up.
type SMSSender interface {
	Send(ctx context.Context, to, body string) (string, error)
}

// ChannelInfo describes a channel to the sender: whether it can be used now.
type ChannelInfo struct {
	Key         string
	Label       string
	Available   bool
	Description string
}

var (
	ErrNoRecipients   = errors.New("nobody matches the audience")
	ErrBroadcastFound = errors.New("message not found")
)

// InputError names the field that is wrong, for ErrorResponse.
type InputError struct{ Field, Message string }

func (e *InputError) Error() string { return e.Message }

type Service struct {
	store     *db.Store
	mailer    auth.Mailer
	baseFor   func(slug string) string // a town's public base URL, for the in-app link
	sms       SMSSender
	notify    func()
	blob      storage.Store
	claimLink func(ctx context.Context, base, email, next string) (string, error)
	related   RelatedPeopleResolver
	threadWG  sync.WaitGroup
}

// WaitThreadEmails waits until background thread email deliveries finish.
func (s *Service) WaitThreadEmails() { s.threadWG.Wait() }

func NewService(store *db.Store, mailer auth.Mailer, baseFor func(slug string) string) *Service {
	return &Service{store: store, mailer: mailer, baseFor: baseFor}
}

// SetSMSSender turns the text channel on. Until it is called, texts cannot be chosen.
func (s *Service) SetSMSSender(sms SMSSender) { s.sms = sms }

// SetNotifier lets Send wake the background worker at once instead of at its next tick.
func (s *Service) SetNotifier(f func()) { s.notify = f }

// SetBlob sets object storage for mooring message photo drafts and inline email images.
func (s *Service) SetBlob(b storage.Store) { s.blob = b }

// SetClaimLinker sets the single-use claim link builder for unclaimed mooring holders.
func (s *Service) SetClaimLinker(fn func(ctx context.Context, base, email, next string) (string, error)) {
	s.claimLink = fn
}

// SetRelatedPeopleResolver registers the #206 dated Manager/Associate relationship resolver
// for vessels, moorings, and spatially matched areas.
func (s *Service) SetRelatedPeopleResolver(r RelatedPeopleResolver) { s.related = r }

// Channels lists every channel, with whether it can be used now.
func (s *Service) Channels() []ChannelInfo {
	return []ChannelInfo{
		{Key: ChannelEmail, Label: "Email", Available: true, Description: "Sent to the person's email address."},
		{Key: ChannelInApp, Label: "In the app", Available: true, Description: "Shown under the bell and in Messages when they sign in."},
		{Key: ChannelSMS, Label: "Text message", Available: s.sms != nil, Description: "Sent to the phone number in the person's profile."},
	}
}

func (s *Service) channelAvailable(key string) bool {
	for _, c := range s.Channels() {
		if c.Key == key {
			return c.Available
		}
	}
	return false
}

// Recipient is one person an audience reaches.
type Recipient struct {
	UserID    uuid.UUID
	Email     string
	Name      string
	Phone     string
	Role      string
	Unclaimed bool
}

// Preview is who an audience reaches, before anything is sent.
type Preview struct {
	Count               int
	WithEmail           int
	WithInApp           int
	WithPhone           int
	EmailOnlyCount      int
	SelectedCount       int
	Exclusions          Exclusions
	Audience            Audience
	ResolvedFingerprint string
	Sample              []Recipient // the first few, by name
	Summary             string
}

func (s *Service) typeNames(ctx context.Context, q *gen.Queries) (map[uuid.UUID]string, error) {
	rows, err := q.ListAllPermitTypes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}

// PreviewAudience counts who an audience reaches and returns exclusions and a fingerprint.
func (s *Service) PreviewAudience(ctx context.Context, tid uuid.UUID, a Audience) (Preview, error) {
	a, err := a.Normalize()
	if err != nil {
		return Preview{}, err
	}
	var p Preview
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var names map[uuid.UUID]string
		if !a.HasRecordSelection() && len(a.PermitTypeIDs) > 0 {
			var e error
			names, e = s.typeNames(ctx, q)
			if e != nil {
				return e
			}
		}
		res, e := s.resolveAudienceTx(ctx, q, tid, a)
		if e != nil {
			return e
		}
		p = Preview{
			Count:               len(res.Recipients),
			WithEmail:           res.WithEmail,
			WithInApp:           res.WithInApp,
			WithPhone:           res.WithPhone,
			EmailOnlyCount:      res.EmailOnlyCount,
			SelectedCount:       res.SelectedCount,
			Exclusions:          res.Exclusions,
			Audience:            res.Audience,
			ResolvedFingerprint: res.Fingerprint,
			Sample:              res.Recipients[:min(len(res.Recipients), sampleSize)],
			Summary:             a.Summary(names),
		}
		return nil
	})
	return p, err
}

// SendInput is a message to send.
type SendInput struct {
	Subject             string
	Body                string
	Channels            []string
	Audience            Audience
	ExpectedFingerprint string
}

// Broadcast is a sent message with its delivery counts.
type Broadcast struct {
	ID              uuid.UUID
	SenderEmail     string
	Subject         string
	Body            string
	Channels        []string
	AudienceSummary string
	RecipientCount  int
	CreatedAt       time.Time
	Pending         int
	Sent            int
	Failed          int
	Skipped         int
}

func validate(in SendInput, available func(string) bool) (SendInput, error) {
	in.Subject = strings.TrimSpace(in.Subject)
	in.Body = strings.TrimSpace(in.Body)
	if in.Subject == "" {
		return in, &InputError{Field: "subject", Message: "Write a subject."}
	}
	if utf8.RuneCountInString(in.Subject) > MaxSubject {
		return in, &InputError{Field: "subject", Message: "Keep the subject to 200 characters or fewer."}
	}
	if in.Body == "" {
		return in, &InputError{Field: "body", Message: "Write the message."}
	}
	if utf8.RuneCountInString(in.Body) > MaxBody {
		return in, &InputError{Field: "body", Message: "Keep the message to 10,000 characters or fewer."}
	}
	var chans []string
	for _, c := range in.Channels {
		if slices.Contains(chans, c) {
			continue
		}
		if c != ChannelEmail && c != ChannelInApp && c != ChannelSMS {
			return in, &InputError{Field: "channels", Message: "Choose email, in the app, or text message."}
		}
		if !available(c) {
			return in, &InputError{Field: "channels", Message: "Text messages are not set up yet. Choose email or in the app."}
		}
		chans = append(chans, c)
	}
	if len(chans) == 0 {
		return in, &InputError{Field: "channels", Message: "Choose at least one way to send it."}
	}
	if slices.Contains(chans, ChannelSMS) && utf8.RuneCountInString(smsText(in.Subject, in.Body)) > MaxSMSBody {
		return in, &InputError{Field: "body", Message: "A text message must be 640 characters or fewer, with the subject. Shorten it, or send the long version by email only."}
	}
	in.Channels = chans
	return in, nil
}

// smsText is the text a person receives: the subject, then the message.
func smsText(subject, body string) string { return subject + "\n\n" + body }

// Sender is who a message is from: the staff membership (nil for a non-member), their
// global identity, and their email.
type Sender struct {
	MemberID   *uuid.UUID
	IdentityID *uuid.UUID
	Email      string
}

// Send records the message, its recipients and one pending delivery per recipient per
// channel, then wakes the background sender. In-app is delivered at once. A channel that
// cannot reach a person (no phone for a text) is recorded as skipped, with the reason.
func (s *Service) Send(ctx context.Context, tid uuid.UUID, actor *auth.Identity, in SendInput) (Broadcast, error) {
	return s.send(ctx, tid, SenderFromIdentity(actor), actor, in)
}

// NotifyMember sends ONE person an in-app message from the staff member who acted: a notice
// about something done to their record (a harbormaster photo of their vessel). It goes through
// the same path as a broadcast, so it is under the bell (an unread announcement), in the
// person's Messages, and in the admin's message list. It writes NO broadcast.sent feed row:
// the action it tells about has its own row.
func (s *Service) NotifyMember(ctx context.Context, tid uuid.UUID, sender Sender, memberID uuid.UUID, subject, body string) (Broadcast, error) {
	return s.send(ctx, tid, sender, nil, SendInput{
		Subject: subject, Body: body, Channels: []string{ChannelInApp},
		Audience: Audience{UserIDs: []uuid.UUID{memberID}},
	})
}

// send is the shared body of Send and NotifyMember. actor nil = no feed row.
func (s *Service) send(ctx context.Context, tid uuid.UUID, sender Sender, actor *auth.Identity, in SendInput) (Broadcast, error) {
	in, err := validate(in, s.channelAvailable)
	if err != nil {
		return Broadcast{}, err
	}
	aud, err := in.Audience.Normalize()
	if err != nil {
		return Broadcast{}, err
	}
	var out Broadcast
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var names map[uuid.UUID]string
		if !aud.HasRecordSelection() && len(aud.PermitTypeIDs) > 0 {
			var e error
			names, e = s.typeNames(ctx, q)
			if e != nil {
				return e
			}
		}
		res, e := s.resolveAudienceTx(ctx, q, tid, aud)
		if e != nil {
			return e
		}
		if expected := strings.TrimSpace(in.ExpectedFingerprint); expected != "" && expected != res.Fingerprint {
			return ErrStaleAudience
		}
		people := res.Recipients
		if len(people) == 0 {
			return ErrNoRecipients
		}
		if aud.HasRecordSelection() && !hasAnyDeliverable(people, in.Channels) {
			return &InputError{
				Field:   "channels",
				Message: "None of the selected recipients can be reached on the chosen channels. Choose email or change the selection.",
			}
		}
		audJSON, _ := json.Marshal(aud)
		var senderID, senderIdentityID pgtype.UUID
		if sender.MemberID != nil && *sender.MemberID != uuid.Nil {
			senderID = pgtype.UUID{Bytes: *sender.MemberID, Valid: true}
		}
		if sender.IdentityID != nil && *sender.IdentityID != uuid.Nil {
			senderIdentityID = pgtype.UUID{Bytes: *sender.IdentityID, Valid: true}
		}
		summary := aud.Summary(names)
		b, e := q.InsertBroadcast(ctx, gen.InsertBroadcastParams{
			TenantID: tid, SenderUserID: senderID, SenderIdentityID: senderIdentityID, SenderEmail: sender.Email,
			Subject: in.Subject, Body: in.Body, Channels: in.Channels, Audience: audJSON,
			AudienceSummary: summary, RecipientCount: int32(len(people)),
		})
		if e != nil {
			return e
		}
		out = Broadcast{ID: b.ID, SenderEmail: sender.Email, Subject: in.Subject, Body: in.Body, Channels: in.Channels,
			AudienceSummary: summary, RecipientCount: len(people), CreatedAt: b.CreatedAt.Time}
		for _, p := range people {
			rid, e := q.InsertBroadcastRecipient(ctx, gen.InsertBroadcastRecipientParams{
				TenantID: tid, BroadcastID: b.ID, UserID: p.UserID, Email: p.Email, Name: p.Name, Phone: p.Phone,
			})
			if e != nil {
				return e
			}
			for _, c := range in.Channels {
				status, detail := initialStatus(c, p)
				if e := q.InsertBroadcastDelivery(ctx, gen.InsertBroadcastDeliveryParams{
					TenantID: tid, BroadcastID: b.ID, RecipientID: rid, Channel: c, Status: status, Detail: detail,
				}); e != nil {
					return e
				}
				switch status {
				case "pending":
					out.Pending++
				case "sent":
					out.Sent++
				case "skipped":
					out.Skipped++
				}
			}
		}
		if actor == nil {
			return nil
		}
		return recordBroadcast(ctx, q, tid, actor, out)
	})
	if err != nil {
		return Broadcast{}, err
	}
	slog.Info("messaging: broadcast queued", "tenant", tid, "broadcast", out.ID, "by", sender.Email,
		"recipients", out.RecipientCount, "channels", strings.Join(out.Channels, ","))
	if s.notify != nil && out.Pending > 0 {
		s.notify()
	}
	return out, nil
}

// initialStatus is a delivery's first state: in-app is delivered by being recorded for a
// claimed account; unclaimed accounts can receive email only; a channel with no address to
// reach is skipped; everything else waits for the sender.
func initialStatus(channel string, p Recipient) (string, string) {
	switch channel {
	case ChannelInApp:
		if p.Unclaimed {
			return "skipped", "Account not claimed yet"
		}
		return "sent", ""
	case ChannelEmail:
		if p.Email == "" {
			return "skipped", "No email address"
		}
	case ChannelSMS:
		if p.Unclaimed {
			return "skipped", "Account not claimed yet"
		}
		if p.Phone == "" {
			return "skipped", "No phone number in the profile"
		}
	}
	return "pending", ""
}

// DeliverPending sends this tenant's pending deliveries in batches until none are left.
// Returns how many it attempted.
func (s *Service) DeliverPending(ctx context.Context, tid uuid.UUID) (int, error) {
	// The worker has no request, so the link base comes from the town's slug.
	// When the tenant cannot be read, the base is empty and the email has no button.
	brand, base := email.DefaultBrand, ""
	if t, err := s.store.Queries().GetTenantByID(ctx, tid); err == nil {
		brand = email.Brand{Name: t.Name, Color: t.PrimaryColor}
		base = s.baseFor(t.Slug)
	}
	total := 0
	for {
		var batch []gen.ClaimPendingDeliveriesRow
		if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			var e error
			batch, e = q.ClaimPendingDeliveries(ctx, batchSize)
			return e
		}); err != nil {
			return total, err
		}
		if len(batch) == 0 {
			return total, nil
		}
		for _, d := range batch {
			status, detail, emailID := s.deliver(ctx, tid, brand, base, d)
			if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
				return q.FinishDelivery(ctx, gen.FinishDeliveryParams{ID: d.ID, Status: status, Detail: detail, EmailMessageID: emailID})
			}); err != nil {
				return total, err
			}
			total++
		}
	}
}

// deliver sends one delivery and returns its final status.
func (s *Service) deliver(ctx context.Context, tid uuid.UUID, brand email.Brand, base string, d gen.ClaimPendingDeliveriesRow) (string, string, pgtype.UUID) {
	switch d.Channel {
	case ChannelEmail:
		html, text := email.Render(BroadcastEmail(brand, base, d.BroadcastID, d.Subject, d.Body, d.HasInApp))
		providerID, err := s.mailer.Send(ctx, auth.Email{To: d.Email, Subject: d.Subject, HTMLBody: html, TextBody: text, Track: true})
		if err != nil {
			slog.Warn("messaging: email failed", "tenant", tid, "broadcast", d.BroadcastID, "to", d.Email, "err", err)
			return "failed", "The email could not be sent", pgtype.UUID{}
		}
		var emailID pgtype.UUID
		var pid *string
		if providerID != "" {
			pid = &providerID
		}
		_ = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			id, e := q.InsertEmailMessage(ctx, gen.InsertEmailMessageParams{
				TenantID: tid, ProviderMessageID: pid, Kind: "broadcast", Subject: d.Subject, RecipientEmail: d.Email,
				RecipientUserID: pgtype.UUID{Bytes: d.UserID, Valid: true},
			})
			if e == nil {
				emailID = pgtype.UUID{Bytes: id, Valid: true}
			}
			return e
		})
		return "sent", "", emailID
	case ChannelSMS:
		if s.sms == nil {
			return "failed", "Text messages are not set up", pgtype.UUID{}
		}
		if _, err := s.sms.Send(ctx, d.Phone, smsText(d.Subject, d.Body)); err != nil {
			slog.Warn("messaging: text failed", "tenant", tid, "broadcast", d.BroadcastID, "err", err)
			return "failed", "The text could not be sent", pgtype.UUID{}
		}
		return "sent", "", pgtype.UUID{}
	}
	return "failed", "Unknown channel", pgtype.UUID{}
}

// BroadcastEmail is the email a recipient gets: the subject as the heading, the message as
// paragraphs (a blank line starts a new one), and — when it was also sent in the app — a
// button to read it there.
func BroadcastEmail(brand email.Brand, base string, id uuid.UUID, subject, body string, inApp bool) email.Message {
	m := email.Message{Brand: brand, Heading: subject, Body: Paragraphs(body)}
	if len(m.Body) > 0 {
		m.Preheader = m.Body[0]
	}
	if inApp && base != "" {
		m.Button = &email.Button{Text: "Read it in your account", URL: base + "/account/messages/" + id.String()}
	}
	return m
}

// Paragraphs splits a message on blank lines; single line breaks stay inside a paragraph.
func Paragraphs(body string) []string {
	var out []string
	for p := range strings.SplitSeq(strings.ReplaceAll(body, "\r\n", "\n"), "\n\n") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// List returns the sent messages, newest first.
func (s *Service) List(ctx context.Context, tid uuid.UUID) ([]Broadcast, error) {
	var out []Broadcast
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListBroadcasts(ctx)
		if e != nil {
			return e
		}
		out = make([]Broadcast, 0, len(rows))
		for _, r := range rows {
			out = append(out, Broadcast{
				ID: r.ID, SenderEmail: r.SenderEmail, Subject: r.Subject, Body: r.Body, Channels: r.Channels,
				AudienceSummary: r.AudienceSummary, RecipientCount: int(r.RecipientCount), CreatedAt: r.CreatedAt.Time,
				Pending: int(r.PendingCount), Sent: int(r.SentCount), Failed: int(r.FailedCount), Skipped: int(r.SkippedCount),
			})
		}
		return nil
	})
	return out, err
}

// Delivery is one channel's delivery to one recipient.
type Delivery struct {
	Channel   string
	Status    string
	Detail    string
	At        *time.Time
	Delivered *time.Time // email: the provider delivered it
	Opened    *time.Time // email: first opened
	Bounced   *time.Time // email: bounced
}

// RecipientDeliveries is one recipient and every channel's delivery to them.
type RecipientDeliveries struct {
	UserID     uuid.UUID
	Email      string
	Name       string
	ReadAt     *time.Time // in-app: when they read it
	Deliveries []Delivery
}

// BroadcastDetail is a sent message with every recipient.
type BroadcastDetail struct {
	Broadcast
	Audience   Audience
	Recipients []RecipientDeliveries
}

func ts(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

// Get returns one sent message with each recipient's deliveries.
func (s *Service) Get(ctx context.Context, tid, id uuid.UUID) (BroadcastDetail, error) {
	var out BroadcastDetail
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		b, e := q.GetBroadcast(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrBroadcastFound
		}
		if e != nil {
			return e
		}
		out.Broadcast = Broadcast{ID: b.ID, SenderEmail: b.SenderEmail, Subject: b.Subject, Body: b.Body, Channels: b.Channels,
			AudienceSummary: b.AudienceSummary, RecipientCount: int(b.RecipientCount), CreatedAt: b.CreatedAt.Time}
		_ = json.Unmarshal(b.Audience, &out.Audience)
		rows, e := q.ListBroadcastDeliveries(ctx, id)
		if e != nil {
			return e
		}
		index := map[uuid.UUID]int{}
		for _, r := range rows {
			i, ok := index[r.RecipientID]
			if !ok {
				i = len(out.Recipients)
				index[r.RecipientID] = i
				out.Recipients = append(out.Recipients, RecipientDeliveries{UserID: r.UserID, Email: r.Email, Name: r.Name, ReadAt: ts(r.ReadAt)})
			}
			out.Recipients[i].Deliveries = append(out.Recipients[i].Deliveries, Delivery{
				Channel: r.Channel, Status: r.Status, Detail: r.Detail, At: ts(r.AttemptedAt),
				Delivered: ts(r.DeliveredAt), Opened: ts(r.FirstOpenedAt), Bounced: ts(r.BouncedAt),
			})
			switch r.Status {
			case "pending", "sending":
				out.Pending++
			case "sent":
				out.Sent++
			case "failed":
				out.Failed++
			case "skipped":
				out.Skipped++
			}
		}
		return nil
	})
	return out, err
}

// InboxMessage is a message a person received in the app.
type InboxMessage struct {
	ID        uuid.UUID
	Subject   string
	Body      string
	CreatedAt time.Time
	ReadAt    *time.Time
}

// Inbox lists the messages a person received in the app, newest first.
func (s *Service) Inbox(ctx context.Context, tid, userID uuid.UUID) ([]InboxMessage, error) {
	var out []InboxMessage
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, e := q.ListMyBroadcasts(ctx, userID)
		if e != nil {
			return e
		}
		out = make([]InboxMessage, 0, len(rows))
		for _, r := range rows {
			out = append(out, InboxMessage{ID: r.ID, Subject: r.Subject, Body: r.Body, CreatedAt: r.CreatedAt.Time, ReadAt: ts(r.ReadAt)})
		}
		return nil
	})
	return out, err
}

// MarkRead marks a message read for the person. A message they did not receive in the app
// is ErrBroadcastFound, so nobody can probe another person's messages.
func (s *Service) MarkRead(ctx context.Context, tid, userID, id uuid.UUID) error {
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		n, e := q.MarkBroadcastRead(ctx, gen.MarkBroadcastReadParams{BroadcastID: id, UserID: userID})
		if e != nil || n > 0 {
			return e
		}
		rows, e := q.ListMyBroadcasts(ctx, userID)
		if e != nil {
			return e
		}
		for _, r := range rows {
			if r.ID == id {
				return nil // already read
			}
		}
		return ErrBroadcastFound
	})
}

// ResetStuck puts every tenant's 'sending' deliveries back to pending (run once at start).
func (s *Service) ResetStuck(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.Error("messaging: list tenants", "err", err)
		return
	}
	for _, t := range tenants {
		_ = s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
			n, e := q.ResetSendingDeliveries(ctx)
			if n > 0 {
				slog.Warn("messaging: resumed deliveries left in flight", "tenant", t.ID, "count", n)
			}
			return e
		})
	}
}

// DeliverAllTenants runs DeliverPending for every tenant (best-effort: log and continue).
func (s *Service) DeliverAllTenants(ctx context.Context) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.Error("messaging: list tenants", "err", err)
		return
	}
	for _, t := range tenants {
		if n, err := s.DeliverPending(ctx, t.ID); err != nil {
			slog.Error("messaging: deliver", "tenant", t.ID, "err", err)
		} else if n > 0 {
			slog.Info("messaging: delivered", "tenant", t.ID, "count", n)
		}
	}
}

// Worker sends pending deliveries in the background: at start, when Send pokes it, and on a
// tick as a backstop. One goroutine, so deliveries are sent one at a time.
type Worker struct {
	svc  *Service
	poke chan struct{}
	tick time.Duration
}

func NewWorker(svc *Service) *Worker {
	w := &Worker{svc: svc, poke: make(chan struct{}, 1), tick: 30 * time.Second}
	svc.SetNotifier(w.Notify)
	return w
}

// Notify wakes the worker; it never blocks.
func (w *Worker) Notify() {
	select {
	case w.poke <- struct{}{}:
	default:
	}
}

// Run sends until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	w.svc.ResetStuck(ctx)
	t := time.NewTicker(w.tick)
	defer t.Stop()
	for {
		w.svc.DeliverAllTenants(ctx)
		select {
		case <-ctx.Done():
			return
		case <-w.poke:
		case <-t.C:
		}
	}
}
