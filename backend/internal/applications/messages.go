package applications

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

// Author roles on a thread message (mirrors application_messages.author_role).
const (
	authorHM        = "hm"
	authorApplicant = "applicant"
	authorSystem    = "system"
)

// Message is one entry in the HM↔applicant thread on an application.
type Message struct {
	ID         uuid.UUID `json:"id"`
	AuthorRole string    `json:"authorRole"`
	AuthorName string    `json:"authorName"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"createdAt"`
}

// messageAuthorName prefers the display name, falls back to the email, else "Harbormaster"
// for an HM message and "System" otherwise (a system message carries a NULL author).
func messageAuthorName(role string, name, email *string) string {
	if name != nil && *name != "" {
		return *name
	}
	if email != nil && *email != "" {
		return *email
	}
	if role == authorHM {
		return "Harbormaster"
	}
	return "System"
}

func threadMessageAuthorName(r gen.ListApplicationMessagesRow) string {
	email := r.AuthorEmail
	if r.IsPlatformActor {
		email = nil
	}
	return messageAuthorName(r.AuthorRole, r.AuthorName, email)
}

// loadMessages reads the thread for an application inside the caller's tx and maps it to DTOs.
func loadMessages(ctx context.Context, q *gen.Queries, appID uuid.UUID) ([]ApplicationMessageDTO, error) {
	rows, e := q.ListApplicationMessages(ctx, appID)
	if e != nil {
		return nil, e
	}
	out := make([]ApplicationMessageDTO, 0, len(rows))
	for _, r := range rows {
		id := r.ID
		out = append(out, ApplicationMessageDTO{
			ID:         &id,
			AuthorRole: r.AuthorRole,
			AuthorName: threadMessageAuthorName(r),
			Body:       r.Body,
			CreatedAt:  r.CreatedAt.Time,
		})
	}
	return out, nil
}

// toMessage maps a freshly-inserted message row to the public Message DTO.
func toMessage(role, authorName, body string, row gen.InsertApplicationMessageRow) Message {
	return Message{ID: row.ID, AuthorRole: role, AuthorName: authorName, Body: body, CreatedAt: row.CreatedAt.Time}
}

// PostAdminMessage records a plain HM message on an application (no status change) and emails
// the applicant best-effort. Empty body → ErrBadRequest.
func (s *Service) PostAdminMessage(ctx context.Context, tenantID, appID, adminUserID uuid.UUID, body, base string) (Message, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Message{}, ErrBadRequest
	}
	var out Message
	var toEmail, typeName, authorName string
	var recipientUserID, msgID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		toEmail = app.ApplicantEmail
		typeName = app.PermitTypeName
		recipientUserID = app.UserID
		authorName = adminDisplayName(ctx, q, adminUserID)
		row, e := q.InsertApplicationMessage(ctx, gen.InsertApplicationMessageParams{
			TenantID: tenantID, ApplicationID: appID, AuthorUserID: pgUUID(&adminUserID),
			AuthorIdentityID: pgUUID(feed.CtxIdentityID(ctx)), AuthorRole: authorHM, Body: body,
		})
		if e != nil {
			return e
		}
		if e := recordMessageFeed(ctx, q, tenantID, appID, authorHM, adminUserID, body); e != nil {
			return e
		}
		msgID = row.ID
		out = toMessage(authorHM, authorName, body, row)
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	s.sendApplicantMessage(ctx, tenantID, toEmail, typeName, body, base,
		emailMeta{RecipientUserID: &recipientUserID, ApplicationID: &appID, ApplicationMessageID: &msgID})
	return out, nil
}

// RequestInfo records an HM message AND moves the application to awaiting_applicant (the HM
// needs more information), then emails the applicant best-effort. Empty body → ErrBadRequest;
// an illegal transition (e.g. from granted) → ErrIllegalTransition.
func (s *Service) RequestInfo(ctx context.Context, tenantID, appID, adminUserID uuid.UUID, body, base string) error {
	body = strings.TrimSpace(body)
	if body == "" {
		return ErrBadRequest
	}
	var toEmail, typeName string
	var recipientUserID, msgID uuid.UUID
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		if !CanTransition(app.Status, StatusAwaitingApplicant) {
			return ErrIllegalTransition
		}
		toEmail = app.ApplicantEmail
		typeName = app.PermitTypeName
		recipientUserID = app.UserID
		// The HM's request is recorded as a thread message.
		row, e := q.InsertApplicationMessage(ctx, gen.InsertApplicationMessageParams{
			TenantID: tenantID, ApplicationID: appID, AuthorUserID: pgUUID(&adminUserID),
			AuthorIdentityID: pgUUID(feed.CtxIdentityID(ctx)), AuthorRole: authorHM, Body: body,
		})
		if e != nil {
			return e
		}
		if e := recordMessageFeed(ctx, q, tenantID, appID, authorHM, adminUserID, body); e != nil {
			return e
		}
		msgID = row.ID
		if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusAwaitingApplicant}); e != nil {
			return e
		}
		from := app.Status
		return recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
			TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusAwaitingApplicant,
			ActorUserID: pgUUID(&adminUserID), ActorKind: "admin", Note: "",
		}, nil)
	})
	if err != nil {
		return err
	}
	s.sendInfoRequested(ctx, tenantID, toEmail, typeName, body, base,
		emailMeta{RecipientUserID: &recipientUserID, ApplicationID: &appID, ApplicationMessageID: &msgID})
	return nil
}

// PostApplicantMessage records an applicant's reply on their own application. If the
// application is awaiting_applicant it bounces back to under_review (a SYSTEM-actor event,
// like waitlist auto-advance) and the active admins are notified. Empty body → ErrBadRequest;
// a non-owner → ErrNotOwner.
func (s *Service) PostApplicantMessage(ctx context.Context, tenantID, appID, userID uuid.UUID, body string) (Message, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Message{}, ErrBadRequest
	}
	var out Message
	var bounced bool
	var typeName, applicantName string
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplicationForAdmin(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		if app.UserID != userID {
			return ErrNotOwner
		}
		typeName = app.PermitTypeName
		if app.ApplicantName != nil {
			applicantName = *app.ApplicantName
		}
		authorName := messageAuthorName(authorApplicant, app.ApplicantName, &app.ApplicantEmail)
		row, e := q.InsertApplicationMessage(ctx, gen.InsertApplicationMessageParams{
			TenantID: tenantID, ApplicationID: appID, AuthorUserID: pgUUID(&userID),
			AuthorIdentityID: pgUUID(feed.CtxIdentityID(ctx)), AuthorRole: authorApplicant, Body: body,
		})
		if e != nil {
			return e
		}
		if e := recordMessageFeed(ctx, q, tenantID, appID, authorApplicant, userID, body); e != nil {
			return e
		}
		out = toMessage(authorApplicant, authorName, body, row)

		// A reply to a request-for-info bounces the application back to under_review, recorded
		// as a system-actor event (NULL actor — the move is automatic, not an HM action).
		if app.Status == StatusAwaitingApplicant {
			if e := q.SetApplicationStatus(ctx, gen.SetApplicationStatusParams{ID: appID, Status: StatusUnderReview}); e != nil {
				return e
			}
			from := app.Status
			if e := recordAppEvent(ctx, q, tenantID, gen.InsertApplicationEventParams{
				TenantID: tenantID, ApplicationID: appID, FromStatus: &from, ToStatus: StatusUnderReview,
				ActorUserID: pgUUID(nil), ActorKind: authorSystem, Note: "",
			}, nil); e != nil {
				return e
			}
			bounced = true
		}
		return nil
	})
	if err != nil {
		return Message{}, err
	}
	// Notify the active admins (best-effort, after commit). A reply to a request-for-info uses the
	// "replied" copy (the app bounced back to under_review); a proactive message uses the generic
	// "new message" copy. Either way the HM gets an email with full context.
	if bounced {
		s.notifyAdminsReplied(ctx, tenantID, appID, applicantName, typeName, body)
	} else {
		s.notifyAdminsApplicantMessage(ctx, tenantID, appID, applicantName, typeName, body)
	}
	return out, nil
}

// ListMessagesForOwner returns the thread for an application owned by userID (applicant view).
// A non-owner → ErrNotOwner.
func (s *Service) ListMessagesForOwner(ctx context.Context, tenantID, appID, userID uuid.UUID) ([]Message, error) {
	var out []Message
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		app, e := q.GetApplication(ctx, appID)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrNotFound
		} else if e != nil {
			return e
		}
		if app.UserID != userID {
			return ErrNotOwner
		}
		rows, e := q.ListApplicationMessages(ctx, appID)
		if e != nil {
			return e
		}
		out = make([]Message, 0, len(rows))
		for _, r := range rows {
			out = append(out, Message{
				ID:         r.ID,
				AuthorRole: r.AuthorRole,
				AuthorName: threadMessageAuthorName(r),
				Body:       r.Body,
				CreatedAt:  r.CreatedAt.Time,
			})
		}
		return nil
	})
	return out, err
}

// adminDisplayName resolves an admin user's display name (or email) inside the caller's tx,
// for stamping the message author name on the returned DTO; falls back to the request actor's
// name or "Harbormaster" (for a Superuser without a town user row).
func adminDisplayName(ctx context.Context, q *gen.Queries, adminUserID uuid.UUID) string {
	if adminUserID == uuid.Nil {
		return feed.CtxName(ctx, "Harbormaster")
	}
	u, e := q.GetUserByID(ctx, adminUserID)
	if e != nil {
		return feed.CtxName(ctx, "Harbormaster")
	}
	return messageAuthorName(authorHM, u.DisplayName, &u.Email)
}

// ---------- emails (best-effort, branded per-municipality) ----------

// sendApplicantMessage tells the applicant the harbor master sent them a message, with a CTA
// linking to their applications (where the thread is read/replied to). base == "" → no button.
func (s *Service) sendApplicantMessage(ctx context.Context, tenantID uuid.UUID, to, typeName, body, base string, meta emailMeta) {
	if to == "" {
		return
	}
	name := typeNameOr(typeName)
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View message & reply", URL: applicationLink(base, meta.ApplicationID)}
	}
	meta.Kind = "hm_message"
	s.sendRendered(ctx, tenantID, to, "New message about your "+name+" application", email.Message{
		Brand:     s.brandForTenant(ctx, tenantID),
		Preheader: "The harbor master sent you a message.",
		Heading:   "New message from the harbor master",
		Body:      []string{"The harbor master sent you a message about your " + name + " application:", body, "Sign in to view the message and reply."},
		Button:    btn,
	}, meta)
}

// sendInfoRequested tells the applicant the harbor master needs more information, with a CTA
// linking to their applications (where the thread is read/replied to). base == "" → no button.
func (s *Service) sendInfoRequested(ctx context.Context, tenantID uuid.UUID, to, typeName, body, base string, meta emailMeta) {
	if to == "" {
		return
	}
	name := typeNameOr(typeName)
	var btn *email.Button
	if base != "" {
		btn = &email.Button{Text: "View request & reply", URL: applicationLink(base, meta.ApplicationID)}
	}
	meta.Kind = "info_requested"
	s.sendRendered(ctx, tenantID, to, "More information needed for your "+name+" application", email.Message{
		Brand:     s.brandForTenant(ctx, tenantID),
		Preheader: "The harbor master needs more information.",
		Heading:   "More information needed",
		Body:      []string{"The harbor master needs more information about your " + name + " application:", body, "Sign in to view the request and reply."},
		Button:    btn,
	}, meta)
}

// notifyAdminsReplied emails the municipality's active admins that an applicant replied to a
// request for information (the application is back under review). Best-effort, after commit.
func (s *Service) notifyAdminsReplied(ctx context.Context, tenantID, appID uuid.UUID, applicantName, typeName, messageBody string) {
	s.notifyAdminsAppMessage(ctx, tenantID, appID, applicantName, typeName, messageBody, true)
}

// notifyAdminsApplicantMessage emails the municipality's active admins that an applicant sent a
// message about their application — a PROACTIVE message (NOT a reply to a request-for-info, which
// uses notifyAdminsReplied + bounces the app to under_review). Best-effort, after commit. Without
// this, a boater messaging the HM out of the blue left the HM with no notification.
func (s *Service) notifyAdminsApplicantMessage(ctx context.Context, tenantID, appID uuid.UUID, applicantName, typeName, messageBody string) {
	s.notifyAdminsAppMessage(ctx, tenantID, appID, applicantName, typeName, messageBody, false)
}

func (s *Service) notifyAdminsAppMessage(ctx context.Context, tenantID, appID uuid.UUID, applicantName, typeName, messageBody string, bounced bool) {
	notice, err := s.loadAdminAppNotice(ctx, tenantID, appID)
	if err != nil {
		notice = adminAppNotice{
			ApplicationID:  appID,
			PermitTypeName: typeName,
			ApplicantName:  strings.TrimSpace(applicantName),
		}
	}
	if notice.ApplicantName == "" {
		notice.ApplicantName = strings.TrimSpace(applicantName)
	}
	if notice.PermitTypeName == "" {
		notice.PermitTypeName = typeName
	}

	name := typeNameOr(notice.PermitTypeName)
	subject := "New message — " + name + " application"
	preheader := "An applicant sent you a message."
	if bounced {
		subject = "Applicant replied — " + name + " application"
		preheader = "An applicant replied to your request for information."
	}
	s.emailActiveAdmins(ctx, tenantID, subject, email.Message{
		Brand:     s.brandForTenant(ctx, tenantID),
		Preheader: preheader,
		Heading:   subject,
		Body:      adminAppMessageEmailBody(notice, bounced, messageBody),
		Button:    s.adminRecordButton(ctx, tenantID, appID),
	})
}

// adminRecordButton is the "View and reply" button of a harbormaster's message email. Mail to a
// harbormaster links to the ADMIN view of the record (convention #20). The base is the
// town's base URL (tenantBase), because an applicant's message does not carry the admin's
// request base. No base → no button.
func (s *Service) adminRecordButton(ctx context.Context, tenantID, appID uuid.UUID) *email.Button {
	base := s.tenantBase(ctx, tenantID)
	if base == "" {
		return nil
	}
	return &email.Button{Text: "View and reply", URL: adminRecordLink(base, appID)}
}
