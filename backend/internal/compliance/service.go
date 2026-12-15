package compliance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// ErrNotFound: no such record.
var ErrNotFound = errors.New("compliance: not found")

// Refusal is a request that the rules refuse. Status is 400 (bad input) or 409 (a rule).
// Message is safe to show; Field names the input when there is one.
type Refusal struct {
	Status  int
	Message string
	Field   string
}

func (r *Refusal) Error() string { return r.Message }

func bad(field, msg string) error {
	return &Refusal{Status: http.StatusBadRequest, Field: field, Message: msg}
}
func forbidden(msg string) error { return &Refusal{Status: http.StatusForbidden, Message: msg} }
func conflict(msg string) error  { return &Refusal{Status: http.StatusConflict, Message: msg} }

// Actor is the super user who makes a change (recorded in platform_audit_log).
type Actor struct {
	ID    uuid.UUID
	Email string
	Name  string
}

// Service is the compliance section of the platform console.
type Service struct {
	store   *db.Store
	blob    storage.Store
	mailer  auth.Mailer
	baseURL string // the console, for example https://pierkeeper.com
	now     func() time.Time

	sendLink    func(ctx context.Context, base, email string) error        // the set-password email (#315)
	endSessions func(ctx context.Context, id uuid.UUID, keep string) error // ends the sessions of a person (#315)
}

func NewService(store *db.Store, blob storage.Store, mailer auth.Mailer, baseURL string) *Service {
	return &Service{store: store, blob: blob, mailer: mailer, baseURL: strings.TrimRight(baseURL, "/"), now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

var newYork = func() *time.Location {
	l, err := time.LoadLocation("America/New_York")
	if err != nil {
		return time.UTC
	}
	return l
}()

// Today is the calendar day in Massachusetts, as UTC midnight (the form Evaluate uses).
func (s *Service) Today() time.Time {
	y, m, d := s.now().In(newYork).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ---------- dates ----------

// ParseDay reads "YYYY-MM-DD". field names the input for the refusal.
func ParseDay(field, v string) (time.Time, error) {
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, bad(field, "Enter the date as YYYY-MM-DD.")
	}
	return d, nil
}

func pgDay(d *time.Time) pgtype.Date {
	if d == nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: *d, Valid: true}
}

func dayOf(d pgtype.Date) *time.Time {
	if !d.Valid {
		return nil
	}
	t := time.Date(d.Time.Year(), d.Time.Month(), d.Time.Day(), 0, 0, 0, 0, time.UTC)
	return &t
}

func pgID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func idOf(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func audit(ctx context.Context, q *gen.Queries, a Actor, action string, detail map[string]any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	p := gen.InsertPlatformAuditParams{ActorEmail: a.Email, Action: action, Detail: b}
	if a.ID != uuid.Nil {
		p.ActorAdminID = pgtype.UUID{Bytes: a.ID, Valid: true}
	}
	return q.InsertPlatformAudit(ctx, p)
}

// ---------- accounts and super users ----------

// PersonName is the name to show: the display name, else the email, else the phone. An account
// can have no email (issue #15), so a label never reads the email alone.
func PersonName(displayName *string, email, phone string) string {
	if displayName != nil && strings.TrimSpace(*displayName) != "" {
		return strings.TrimSpace(*displayName)
	}
	if email != "" {
		return email
	}
	return phone
}

// SetSuperUser gives or removes the super user role. Rules: not your own role; not the last
// active super user; not a deactivated account. When the person is the program's responsible
// person or backup, replacement names the new person in the same transaction (see
// replaceInProgram). A new super user gets an email.
func (s *Service) SetSuperUser(ctx context.Context, actor Actor, id uuid.UUID, on bool, replacement *uuid.UUID) (gen.GetPlatformPersonRow, error) {
	var person gen.GetPlatformPersonRow
	granted := false
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		supers, err := q.LockActiveSuperUsers(ctx)
		if err != nil {
			return err
		}
		person, err = q.GetPlatformPerson(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if person.IsPlatformAdmin == on {
			return nil
		}
		if on {
			if person.Status != "active" {
				return conflict("Reactivate the account before you make it a super user.")
			}
			// A super user signs in and gets the platform's security emails, so the account needs
			// an email. A person with only a phone cannot sign in.
			if strings.TrimSpace(person.Email) == "" {
				return conflict("Add an email to this account before you make it a super user.")
			}
			granted = true
		} else {
			if id == actor.ID {
				return conflict("You cannot remove your own super user role. Ask another super user.")
			}
			if person.Status == "active" && len(supers) <= 1 {
				return conflict("This is the last super user. Make someone else a super user first.")
			}
			if err := replaceInProgram(ctx, q, actor, id, supers, replacement); err != nil {
				return err
			}
		}
		if _, err := q.SetIdentityPlatformAdmin(ctx, gen.SetIdentityPlatformAdminParams{ID: id, IsPlatformAdmin: on}); err != nil {
			return err
		}
		person.IsPlatformAdmin = on
		action := "platform.super_user.revoke"
		if on {
			action = "platform.super_user.grant"
		}
		return audit(ctx, q, actor, action, map[string]any{"identityId": id, "email": person.Email})
	})
	if err != nil {
		return person, err
	}
	if granted {
		s.emailNewSuperUser(ctx, person)
	}
	return person, nil
}

// SetStatus deactivates or reactivates an account. A deactivated account cannot sign in
// anywhere. Rules: not your own account; not the last active super user. When the person is
// the program's responsible person or backup, replacement names the new person (see
// replaceInProgram).
func (s *Service) SetStatus(ctx context.Context, actor Actor, id uuid.UUID, status string, replacement *uuid.UUID) (gen.GetPlatformPersonRow, error) {
	if status != "active" && status != "deactivated" {
		return gen.GetPlatformPersonRow{}, bad("status", "The status is active or deactivated.")
	}
	var person gen.GetPlatformPersonRow
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		supers, err := q.LockActiveSuperUsers(ctx)
		if err != nil {
			return err
		}
		person, err = q.GetPlatformPerson(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if person.Status == status {
			return nil
		}
		if status == "deactivated" {
			if id == actor.ID {
				return conflict("You cannot deactivate your own account.")
			}
			if person.IsPlatformAdmin && len(supers) <= 1 {
				return conflict("This is the last super user. Make someone else a super user first.")
			}
			if err := replaceInProgram(ctx, q, actor, id, supers, replacement); err != nil {
				return err
			}
		}
		if _, err := q.SetIdentityStatus(ctx, gen.SetIdentityStatusParams{ID: id, Status: status}); err != nil {
			return err
		}
		person.Status = status
		return audit(ctx, q, actor, "platform.account."+map[string]string{"active": "reactivate", "deactivated": "deactivate"}[status],
			map[string]any{"identityId": id, "email": person.Email})
	})
	return person, err
}

// replaceInProgram lets a super user remove or block the program's responsible person or
// backup in one step. The person who leaves the role must be replaced first, so the program
// always names its people. With no replacement, the refusal names the field
// "replacementId": the page then asks for the new person. The replacement must be another
// active super user, and not the person who holds the other role.
func replaceInProgram(ctx context.Context, q *gen.Queries, actor Actor, id uuid.UUID, supers []uuid.UUID, replacement *uuid.UUID) error {
	p, err := q.GetComplianceProgram(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	role, label, other := "", "", (*uuid.UUID)(nil)
	if r := idOf(p.ResponsibleIdentityID); r != nil && *r == id {
		role, label, other = "responsible", "responsible person", idOf(p.BackupIdentityID)
	} else if b := idOf(p.BackupIdentityID); b != nil && *b == id {
		role, label, other = "backup", "backup", idOf(p.ResponsibleIdentityID)
	}
	if role == "" {
		return nil
	}
	if replacement == nil {
		return &Refusal{Status: http.StatusConflict, Field: "replacementId",
			Message: "This person is the program's " + label + ". Choose the new " + label + "."}
	}
	active := false
	for _, s := range supers {
		active = active || s == *replacement
	}
	switch {
	case *replacement == id || !active:
		return &Refusal{Status: http.StatusConflict, Field: "replacementId", Message: "Choose another active super user as the new " + label + "."}
	case other != nil && *other == *replacement:
		return &Refusal{Status: http.StatusConflict, Field: "replacementId",
			Message: "The responsible person and the backup must be two different people. Choose someone else."}
	}
	if err := q.ReplaceComplianceProgramPerson(ctx, gen.ReplaceComplianceProgramPersonParams{OldID: id, NewID: *replacement}); err != nil {
		return err
	}
	return audit(ctx, q, actor, "compliance.program.replace", map[string]any{"role": role, "from": id, "to": *replacement})
}

// ProgramRoles gives the role in the program of each person who holds one: "responsible" or
// "backup". The super user page shows it before a change, so the page can ask for the new
// person in the same step.
func (s *Service) ProgramRoles(ctx context.Context) (map[uuid.UUID]string, error) {
	roles := map[uuid.UUID]string{}
	p, err := s.store.Queries().GetComplianceProgram(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return roles, nil
	} else if err != nil {
		return nil, err
	}
	if r := idOf(p.ResponsibleIdentityID); r != nil {
		roles[*r] = "responsible"
	}
	if b := idOf(p.BackupIdentityID); b != nil {
		roles[*b] = "backup"
	}
	return roles, nil
}

func (s *Service) emailNewSuperUser(ctx context.Context, p gen.GetPlatformPersonRow) {
	if s.mailer == nil {
		return
	}
	name := PersonName(p.DisplayName, p.Email, p.Phone)
	htmlBody, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: "You can now manage the platform and the security program.",
		Heading:   "You are now a super user",
		Body: []string{
			"Hello " + name + ",",
			"You are now a super user of PierKeeper. You can manage the municipalities, the super users and the company's security program.",
			"Please read the security briefing and record the check of your computer. The Compliance section shows what to do.",
		},
		Button: &email.Button{Text: "Open Compliance", URL: s.baseURL + "/admin/compliance"},
	})
	if _, err := s.mailer.Send(ctx, auth.Email{To: p.Email, Subject: "You are now a PierKeeper super user", TextBody: text, HTMLBody: htmlBody}); err != nil {
		slog.Warn("compliance: super user email failed", "identity", p.ID, "err", err)
	}
}

// ---------- program and reviews ----------

// ReviewQuestion is one question of the yearly program review.
type ReviewQuestion struct {
	Key  string
	Text string
}

// ReviewQuestions are the checks of the yearly review (docs/security/wisp.md, "Evidence and review").
var ReviewQuestions = []ReviewQuestion{
	{"program_text", "The program (docs/security/wisp.md) still describes how we work."},
	{"people", "The responsible person and the backup are still correct."},
	{"access", "Only people who need it have access: super users, Railway, GitHub and the provider dashboards."},
	{"providers", "Each provider's security terms and reports are reviewed."},
	{"devices", "Each super user's computer passed its check."},
	{"training", "Each super user confirmed the security briefing this year."},
	{"incidents", "Incidents and this year's drill are recorded, and their follow-up is done."},
	{"risks", "The risk register (docs/security/201-cmr-17-assessment.md) is reviewed."},
}

// ProgramView is the Program page.
type ProgramView struct {
	Program    gen.ComplianceProgram
	SuperUsers []gen.ListActiveSuperUsersRow
	Reviews    []gen.ComplianceReview
}

func (s *Service) Program(ctx context.Context) (ProgramView, error) {
	var v ProgramView
	q := s.store.Queries()
	if err := q.EnsureComplianceProgram(ctx); err != nil {
		return v, err
	}
	var err error
	if v.Program, err = q.GetComplianceProgram(ctx); err != nil {
		return v, err
	}
	if v.SuperUsers, err = q.ListActiveSuperUsers(ctx); err != nil {
		return v, err
	}
	v.Reviews, err = q.ListComplianceReviews(ctx)
	return v, err
}

// ProgramInput is a save of the Program page.
type ProgramInput struct {
	LegalEntity   string
	ResponsibleID *uuid.UUID
	BackupID      *uuid.UUID
	AdoptedOn     *time.Time
	NextReviewOn  *time.Time

	LegalConfirmedOn                                 *time.Time // a lawyer confirmed what applies
	LegalConfirmedBy, LegalNotes                     string
	BackupContact, CounselContact, MunicipalContacts string
}

// CoverageRequirements are the requirements that no console page covers. Each needs an
// evidence entry every year (the Overview says which are missing). "backup" is the program's
// own yearly restore test, not a requirement of 201 CMR 17.00.
var CoverageRequirements = []ReviewQuestion{
	{"17.03(2)(c)", "Records outside the office"},
	{"17.03(2)(g)", "Physical access to records"},
	{"17.04(1)", "Secure sign-in"},
	{"17.04(2)", "Access control"},
	{"17.04(3)", "Encryption in transit"},
	{"backup", "Backup restore test"},
}

// UpdateProgram saves the legal entity, the two people and the dates. The responsible person
// and the backup are two different active super users. The adopter is recorded when the
// adoption date is first set or changes.
func (s *Service) UpdateProgram(ctx context.Context, actor Actor, in ProgramInput) (ProgramView, error) {
	in.LegalEntity = strings.TrimSpace(in.LegalEntity)
	if in.LegalEntity == "" {
		return ProgramView{}, bad("legalEntity", "Enter the legal entity that operates PierKeeper.")
	}
	if len([]rune(in.LegalEntity)) > 200 {
		return ProgramView{}, bad("legalEntity", "Use at most 200 characters.")
	}
	if in.ResponsibleID != nil && in.BackupID != nil && *in.ResponsibleID == *in.BackupID {
		return ProgramView{}, bad("backupId", "The backup must be a different person.")
	}
	today := s.Today()
	if in.AdoptedOn != nil && in.AdoptedOn.After(today) {
		return ProgramView{}, bad("adoptedOn", "The adoption date cannot be in the future.")
	}
	if in.LegalConfirmedOn != nil && in.LegalConfirmedOn.After(today) {
		return ProgramView{}, bad("legalConfirmedOn", "The date cannot be in the future.")
	}
	for field, v := range map[string]*string{"legalConfirmedBy": &in.LegalConfirmedBy, "legalNotes": &in.LegalNotes,
		"backupContact": &in.BackupContact, "counselContact": &in.CounselContact, "municipalContacts": &in.MunicipalContacts} {
		*v = strings.TrimSpace(*v)
		if err := checkText(field, *v, maxText); err != nil {
			return ProgramView{}, err
		}
	}
	if in.LegalConfirmedOn != nil && in.LegalConfirmedBy == "" {
		return ProgramView{}, bad("legalConfirmedBy", "Name the lawyer or firm who confirmed it.")
	}
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.EnsureComplianceProgram(ctx); err != nil {
			return err
		}
		supers, err := q.ListActiveSuperUsers(ctx)
		if err != nil {
			return err
		}
		active := map[uuid.UUID]bool{}
		for _, p := range supers {
			active[p.ID] = true
		}
		if in.ResponsibleID != nil && !active[*in.ResponsibleID] {
			return bad("responsibleId", "Choose an active super user.")
		}
		if in.BackupID != nil && !active[*in.BackupID] {
			return bad("backupId", "Choose an active super user.")
		}
		old, err := q.GetComplianceProgram(ctx)
		if err != nil {
			return err
		}
		adoptedBy := old.AdoptedByIdentityID
		if in.AdoptedOn == nil {
			adoptedBy = pgtype.UUID{}
		} else if o := dayOf(old.AdoptedOn); o == nil || !o.Equal(*in.AdoptedOn) {
			adoptedBy = pgID(&actor.ID)
		}
		if _, err := q.UpdateComplianceProgram(ctx, gen.UpdateComplianceProgramParams{
			LegalEntity: in.LegalEntity, ResponsibleIdentityID: pgID(in.ResponsibleID), BackupIdentityID: pgID(in.BackupID),
			AdoptedOn: pgDay(in.AdoptedOn), AdoptedByIdentityID: adoptedBy, NextReviewOn: pgDay(in.NextReviewOn),
			LegalConfirmedOn: pgDay(in.LegalConfirmedOn), LegalConfirmedBy: in.LegalConfirmedBy, LegalNotes: in.LegalNotes,
			BackupContact: in.BackupContact, CounselContact: in.CounselContact, MunicipalContacts: in.MunicipalContacts,
		}); err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.program.update", map[string]any{
			"legalEntity": in.LegalEntity, "responsibleId": in.ResponsibleID, "backupId": in.BackupID,
			"adoptedOn": dayString(in.AdoptedOn), "nextReviewOn": dayString(in.NextReviewOn),
		})
	})
	if err != nil {
		return ProgramView{}, err
	}
	return s.Program(ctx)
}

// SetEmails turns the compliance emails on or off: the reminders (SendReminders) and the
// emails about new findings (RunMonitoring). The findings and the Overview do not change.
func (s *Service) SetEmails(ctx context.Context, actor Actor, enabled bool) (ProgramView, error) {
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.SetComplianceEmailsEnabled(ctx, enabled); err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.emails.update", map[string]any{"enabled": enabled})
	})
	if err != nil {
		return ProgramView{}, err
	}
	return s.Program(ctx)
}

func dayString(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format("2006-01-02")
}

// ReviewInput is a recorded program review.
type ReviewInput struct {
	ReviewedOn   time.Time
	Answers      map[string]bool
	Notes        string
	NextReviewOn time.Time
}

// RecordReview saves a review and moves the program's next review date.
func (s *Service) RecordReview(ctx context.Context, actor Actor, in ReviewInput) (ProgramView, error) {
	if in.ReviewedOn.After(s.Today()) {
		return ProgramView{}, bad("reviewedOn", "The review date cannot be in the future.")
	}
	if !in.NextReviewOn.After(in.ReviewedOn) {
		return ProgramView{}, bad("nextReviewOn", "The next review must be after this review.")
	}
	if in.NextReviewOn.After(in.ReviewedOn.AddDate(1, 0, 0)) {
		return ProgramView{}, bad("nextReviewOn", "Review the program at least once a year.")
	}
	if len([]rune(in.Notes)) > 5000 {
		return ProgramView{}, bad("notes", "Use at most 5,000 characters.")
	}
	known := map[string]bool{}
	for _, rq := range ReviewQuestions {
		known[rq.Key] = true
	}
	answers := map[string]bool{}
	for k, v := range in.Answers {
		if !known[k] {
			return ProgramView{}, bad("answers", "Unknown review question: "+k)
		}
		answers[k] = v
	}
	checklist, err := json.Marshal(answers)
	if err != nil {
		return ProgramView{}, err
	}
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.EnsureComplianceProgram(ctx); err != nil {
			return err
		}
		next := in.NextReviewOn
		if _, err := q.InsertComplianceReview(ctx, gen.InsertComplianceReviewParams{
			ReviewedOn: pgDay(&in.ReviewedOn), ReviewerIdentityID: pgID(&actor.ID), ReviewerEmail: actor.Email,
			Checklist: checklist, Notes: strings.TrimSpace(in.Notes), NextReviewOn: pgDay(&next),
		}); err != nil {
			return err
		}
		if err := q.SetComplianceProgramNextReview(ctx, pgDay(&next)); err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.review.record", map[string]any{"reviewedOn": dayString(&in.ReviewedOn), "nextReviewOn": dayString(&next)})
	})
	if err != nil {
		return ProgramView{}, err
	}
	return s.Program(ctx)
}

// ---------- evidence ----------

// EvidenceMaxBytes is the largest evidence file (the same limit as documents).
const EvidenceMaxBytes = 25 << 20

// evidenceTypes are the file types the register accepts (sniffed, not the browser's word).
var evidenceTypes = map[string]bool{"application/pdf": true, "image/png": true, "image/jpeg": true, "text/plain; charset=utf-8": true}

// EvidenceInput is a new entry of the register.
type EvidenceInput struct {
	Requirement  string
	Title        string
	Notes        string
	RecordedOn   time.Time
	NextReviewOn *time.Time
	Filename     string // with File: the file's name
	File         []byte // optional
}

func (s *Service) ListEvidence(ctx context.Context) ([]gen.ComplianceEvidence, error) {
	return s.store.Queries().ListComplianceEvidence(ctx)
}

// CreateEvidence stores the file (when there is one) in the bucket, then the entry.
func (s *Service) CreateEvidence(ctx context.Context, actor Actor, in EvidenceInput) (gen.ComplianceEvidence, error) {
	in.Requirement, in.Title, in.Notes = strings.TrimSpace(in.Requirement), strings.TrimSpace(in.Title), strings.TrimSpace(in.Notes)
	switch {
	case in.Requirement == "" || len(in.Requirement) > 60:
		return gen.ComplianceEvidence{}, bad("requirement", "Choose the requirement this evidence is for.")
	case in.Title == "":
		return gen.ComplianceEvidence{}, bad("title", "Enter a title.")
	case len([]rune(in.Title)) > 200:
		return gen.ComplianceEvidence{}, bad("title", "Use at most 200 characters.")
	case len([]rune(in.Notes)) > 5000:
		return gen.ComplianceEvidence{}, bad("notes", "Use at most 5,000 characters.")
	case in.RecordedOn.After(s.Today()):
		return gen.ComplianceEvidence{}, bad("recordedOn", "The date cannot be in the future.")
	case in.NextReviewOn != nil && !in.NextReviewOn.After(in.RecordedOn):
		return gen.ComplianceEvidence{}, bad("nextReviewOn", "The next review must be after the date of the evidence.")
	case len(in.File) > EvidenceMaxBytes:
		return gen.ComplianceEvidence{}, bad("file", "The file is larger than 25 MB.")
	}
	key, ctype, filename := "", "", ""
	if len(in.File) > 0 {
		ctype = http.DetectContentType(in.File)
		if !evidenceTypes[ctype] {
			return gen.ComplianceEvidence{}, bad("file", "Upload a PDF, a PNG or JPEG image, or a text file.")
		}
		filename = strings.TrimSpace(in.Filename)
		if filename == "" {
			filename = "evidence"
		}
		key = "compliance/" + uuid.NewString()
		if err := s.blob.Put(ctx, key, bytes.NewReader(in.File), int64(len(in.File))); err != nil {
			return gen.ComplianceEvidence{}, fmt.Errorf("store evidence file: %w", err)
		}
	}
	var row gen.ComplianceEvidence
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.InsertComplianceEvidence(ctx, gen.InsertComplianceEvidenceParams{
			Requirement: in.Requirement, Title: in.Title, Notes: in.Notes, RecordedOn: pgDay(&in.RecordedOn),
			RecordedByIdentityID: pgID(&actor.ID), RecordedByEmail: actor.Email, NextReviewOn: pgDay(in.NextReviewOn),
			StorageKey: key, Filename: filename, ContentType: ctype, SizeBytes: int64(len(in.File)),
		})
		if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.evidence.add", map[string]any{"evidenceId": row.ID, "requirement": in.Requirement, "title": in.Title})
	})
	if err != nil && key != "" {
		_ = s.blob.Delete(context.Background(), key) // the entry failed: do not keep its file
	}
	return row, err
}

// OpenEvidenceFile opens an entry's file. ErrNotFound when the entry or its file is absent.
func (s *Service) OpenEvidenceFile(ctx context.Context, id uuid.UUID) (gen.ComplianceEvidence, io.ReadCloser, error) {
	row, err := s.store.Queries().GetComplianceEvidence(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.StorageKey == "") {
		return row, nil, ErrNotFound
	} else if err != nil {
		return row, nil, err
	}
	rc, err := s.blob.Get(ctx, row.StorageKey)
	if err != nil {
		return row, nil, fmt.Errorf("read evidence file: %w", err)
	}
	return row, rc, nil
}

// DeleteEvidence removes an entry, then its file.
func (s *Service) DeleteEvidence(ctx context.Context, actor Actor, id uuid.UUID) error {
	var key string
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		key, err = q.DeleteComplianceEvidence(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.evidence.delete", map[string]any{"evidenceId": id})
	})
	if err != nil {
		return err
	}
	if key != "" {
		if err := s.blob.Delete(ctx, key); err != nil {
			slog.Warn("compliance: evidence file not deleted", "key", key, "err", err)
		}
	}
	return nil
}

// ---------- overview and reminders ----------

// Overview evaluates every requirement today.
func (s *Service) Overview(ctx context.Context) ([]Item, error) {
	q := s.store.Queries()
	if err := q.EnsureComplianceProgram(ctx); err != nil {
		return nil, err
	}
	prog, err := q.GetComplianceProgram(ctx)
	if err != nil {
		return nil, err
	}
	in := Inputs{Today: s.Today(), ResponsibleID: idOf(prog.ResponsibleIdentityID), BackupID: idOf(prog.BackupIdentityID),
		AdoptedOn: dayOf(prog.AdoptedOn), NextReviewOn: dayOf(prog.NextReviewOn), LegalConfirmedOn: dayOf(prog.LegalConfirmedOn),
		ContactsComplete: prog.BackupContact != "" && prog.CounselContact != "" && prog.MunicipalContacts != ""}
	supers, err := q.ListActiveSuperUsers(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range supers {
		in.SuperUsers = append(in.SuperUsers, Person{ID: p.ID, Name: PersonName(p.DisplayName, p.Email, p.Phone)})
	}
	providers, err := q.ListComplianceProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range providers {
		in.Providers = append(in.Providers, Provider{Key: p.ID.String(), Name: p.Name, NextReviewOn: dayOf(p.NextReviewOn),
			TermsAccepted: p.TermsState == "accepted", Actions: p.Actions})
	}
	devices, err := q.ListComplianceDevices(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range devices {
		in.Devices = append(in.Devices, Device{Key: d.ID.String(), Name: d.Name, OwnerID: idOf(d.OwnerIdentityID),
			DiskEncrypted: d.DiskEncrypted, AutomaticUpdates: d.AutomaticUpdates, FirewallOn: d.FirewallOn,
			MalwareProtection: d.MalwareProtection, NextCheckOn: dayOf(d.NextCheckOn)})
	}
	trainings, err := q.LatestComplianceTraining(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range trainings {
		tr := Training{PersonID: t.IdentityID, Name: PersonName(&t.DisplayName, t.Email, "")}
		if t.ConfirmedAt.Valid {
			y, m, d := t.ConfirmedAt.Time.In(newYork).Date()
			on := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			tr.ConfirmedOn = &on
		}
		in.Trainings = append(in.Trainings, tr)
	}
	last, err := q.LastComplianceDrill(ctx)
	if err != nil {
		return nil, err
	}
	if last.Valid && last.Time.Year() > 1 {
		in.LastDrill = dayOf(last)
	}
	evidence, err := q.ListComplianceEvidence(ctx)
	if err != nil {
		return nil, err
	}
	covered := map[string]*Coverage{}
	for _, r := range CoverageRequirements {
		c := Coverage{Code: r.Key, Label: r.Text}
		in.Coverage = append(in.Coverage, c)
	}
	for i := range in.Coverage {
		covered[in.Coverage[i].Code] = &in.Coverage[i]
	}
	for _, e := range evidence {
		on := dayOf(e.RecordedOn)
		if c, ok := covered[e.Requirement]; ok {
			if c.LatestOn == nil || on.After(*c.LatestOn) {
				c.LatestOn = on
			}
			continue // the coverage item stands for these entries
		}
		if e.Requirement == "17.04(4)" && e.RecordedByEmail == MonitoringEvidenceBy {
			if in.MonitoringLastOn == nil || on.After(*in.MonitoringLastOn) {
				in.MonitoringLastOn = on
			}
			continue
		}
		if e.NextReviewOn.Valid {
			in.EvidenceReview = append(in.EvidenceReview, Evidence{Key: e.ID.String(), Title: e.Title, NextReviewOn: dayOf(e.NextReviewOn)})
		}
	}
	findings, err := q.ListMonitoringFindings(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range findings {
		if !f.ReviewedOn.Valid {
			in.OpenFindings = append(in.OpenFindings, Finding{Key: f.ID.String(), Summary: f.Summary})
		}
	}
	offboarding, err := q.ListComplianceOffboarding(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range offboarding {
		in.Offboardings = append(in.Offboardings, Offboarding{Key: o.ID.String(), Name: o.PersonName, Complete: o.CompletedOn.Valid})
	}
	return Evaluate(in), nil
}

// SendReminders runs once a day. It sends nothing while the compliance emails are off
// (SetEmails). When an item reaches a new reminder stage (30 days before,
// the due date, each week while late, each week while missing), every active super user gets
// one email that lists every item that needs them. A stage is sent once; a failed send is
// unmarked, so the next run tries again. Returns the number of emails sent.
func (s *Service) SendReminders(ctx context.Context) (int, error) {
	// While the emails are off, no stage is marked as sent. When a super user turns them on,
	// the next run sends the stage of that day.
	if on, err := s.store.Queries().ComplianceEmailsEnabled(ctx); err != nil || !on {
		return 0, err
	}
	items, err := s.Overview(ctx)
	if err != nil {
		return 0, err
	}
	today := s.Today()
	q := s.store.Queries()
	type mark struct {
		key, stage string
		on         time.Time
	}
	var marks []mark
	for _, it := range items {
		stage, on := Stage(today, it)
		if stage == "" {
			continue
		}
		n, err := q.MarkComplianceReminderSent(ctx, gen.MarkComplianceReminderSentParams{ItemKey: it.Key, DueOn: pgDay(&on), Stage: stage})
		if err != nil {
			return 0, err
		}
		if n == 1 {
			marks = append(marks, mark{it.Key, stage, on})
		}
	}
	if len(marks) == 0 {
		return 0, nil
	}
	unmark := func() {
		for _, m := range marks {
			on := m.on
			if err := q.UnmarkComplianceReminderSent(context.Background(), gen.UnmarkComplianceReminderSentParams{ItemKey: m.key, DueOn: pgDay(&on), Stage: m.stage}); err != nil {
				slog.Error("compliance: reminder unmark failed", "item", m.key, "err", err)
			}
		}
	}
	supers, err := q.ListActiveSuperUsers(ctx)
	if err != nil || len(supers) == 0 || s.mailer == nil {
		unmark()
		return 0, err
	}
	var open []Item
	for _, it := range items {
		if it.State != StateOK {
			open = append(open, it)
		}
	}
	subject, text, htmlBody := reminderEmail(s.baseURL, open)
	sent := 0
	for _, p := range supers {
		if _, err := s.mailer.Send(ctx, auth.Email{To: p.Email, Subject: subject, TextBody: text, HTMLBody: htmlBody}); err != nil {
			slog.Warn("compliance: reminder email failed", "identity", p.ID, "err", err)
			continue
		}
		sent++
	}
	if sent == 0 {
		unmark()
	}
	return sent, nil
}

var stateWords = map[State]string{StateLate: "Late", StateMissing: "Not done", StateDueSoon: "Due soon", StateOK: "OK"}

// reminderEmail is the reminder, in the shared email design (internal/email): one paragraph
// per item, worst first, with what to do. The button opens the Overview, which links to
// each page.
func reminderEmail(baseURL string, open []Item) (subject, text, htmlBody string) {
	subject = fmt.Sprintf("PierKeeper compliance: %d item(s) need you", len(open))
	body := []string{"These parts of the security program need a super user:"}
	for _, it := range open {
		when := ""
		if it.DueOn != nil {
			when = " (due " + it.DueOn.Format("January 2, 2006") + ")"
		}
		body = append(body, stateWords[it.State]+": "+it.Title+when+". "+it.Action)
	}
	htmlBody, text = email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: fmt.Sprintf("%d item(s) of the security program need you.", len(open)),
		Heading:   "The security program needs you",
		Body:      body,
		Button:    &email.Button{Text: "Open the Overview", URL: baseURL + "/admin/compliance"},
	})
	return subject, text, htmlBody
}
