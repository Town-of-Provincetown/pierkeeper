package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// The compliance section of the platform console (#10, #266): super users, the program and
// its reviews, the evidence register and the Overview. The routes sit in the
// RequireSuperAdmin group; complianceActor checks again (defense in depth).

// SetCompliance wires the compliance service (cmd/server and the e2e tests).
// It also wires the account actions of #315 to the auth service and the sessions.
func (s *Server) SetCompliance(c *compliance.Service) {
	s.compliance = c
	c.SetAccountHooks(
		func(ctx context.Context, base, email string) error {
			return s.auth.RequestSetPassword(ctx, nil, base, email)
		},
		func(ctx context.Context, id uuid.UUID, keep string) error {
			if s.sessions == nil {
				return nil
			}
			return auth.InvalidateOtherSessions(ctx, s.sessions, id.String(), keep)
		})
}

// complianceActor is the super user acting. false when there is none, when impersonating,
// or when no compliance service is wired (a test server built without it).
func (s *Server) complianceActor(ctx context.Context) (compliance.Actor, bool) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok || !id.IsPlatformAdmin || id.IsImpersonating() || s.compliance == nil {
		return compliance.Actor{}, false
	}
	return compliance.Actor{ID: id.IdentityID, Email: id.Email, Name: id.DisplayName}, true
}

// refusal splits a service error: a rule's refusal (400 or 409, safe to show), else a 500.
func refusal(err error) (*compliance.Refusal, bool) {
	var r *compliance.Refusal
	return r, errors.As(err, &r)
}

func errBody(r *compliance.Refusal) ErrorResponse {
	e := ErrorResponse{Message: r.Message}
	if r.Field != "" {
		e.Field = &r.Field
	}
	return e
}

func optDay(field string, v *string) (*time.Time, error) {
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, nil
	}
	d, err := compliance.ParseDay(field, strings.TrimSpace(*v))
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func pgDayStr(valid bool, t time.Time) *string {
	if !valid {
		return nil
	}
	s := t.Format("2006-01-02")
	return &s
}

// personOut gives one account. roles is the program's people (compliance.ProgramRoles); a nil
// map gives no role.
func personOut(p gen.GetPlatformPersonRow, towns []compliance.Municipality, now time.Time, roles map[uuid.UUID]string, kinds []string) PlatformPerson {
	out := PlatformPerson{Id: p.ID, Email: p.Email, Phone: strPtrIfSet(p.Phone), Name: compliance.PersonName(p.DisplayName, p.Email, p.Phone),
		Status: PlatformPersonStatus(p.Status), SuperUser: p.IsPlatformAdmin, CreatedAt: p.CreatedAt.Time,
		HasPassword: p.HasPassword, EmailVerified: p.Email != "" && p.EmailVerifiedAt.Valid, Locked: compliance.IsLocked(p, now),
		Municipalities: make([]PlatformPersonMunicipality, 0, len(towns)), TwoFactorKinds: factorKindsOut(kinds)}
	if out.Locked {
		until := p.LoginLockedUntil.Time
		out.LockedUntil = &until
	}
	for _, t := range towns {
		out.Municipalities = append(out.Municipalities, PlatformPersonMunicipality{Slug: t.Slug, Name: t.Name})
	}
	if r, ok := roles[p.ID]; ok {
		role := PlatformPersonProgramRole(r)
		out.ProgramRole = &role
	}
	return out
}

// personWithTowns is personOut with the municipalities and the program role of the account read for it.
func (s *Server) personWithTowns(ctx context.Context, p gen.GetPlatformPersonRow) (PlatformPerson, error) {
	towns, err := s.compliance.Municipalities(ctx, []uuid.UUID{p.ID})
	if err != nil {
		return PlatformPerson{}, err
	}
	roles, err := s.compliance.ProgramRoles(ctx)
	if err != nil {
		return PlatformPerson{}, err
	}
	kinds, err := s.compliance.FactorKinds(ctx, []uuid.UUID{p.ID})
	if err != nil {
		return PlatformPerson{}, err
	}
	return personOut(p, towns[p.ID], s.compliance.Now(), roles, kinds[p.ID]), nil
}

// ---------- accounts and super users ----------

func (s *Server) SearchPlatformPeople(ctx context.Context, req SearchPlatformPeopleRequestObject) (SearchPlatformPeopleResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return SearchPlatformPeople403Response{}, nil
	}
	q, filter, page := "", "", 1
	if req.Params.Q != nil {
		q = *req.Params.Q
	}
	if req.Params.Filter != nil {
		filter = string(*req.Params.Filter)
	}
	if req.Params.Page != nil {
		page = *req.Params.Page
	}
	res, err := s.compliance.ListAccounts(ctx, q, filter, page)
	if r, ok := refusal(err); ok {
		return SearchPlatformPeople400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(res.Accounts))
	for _, p := range res.Accounts {
		ids = append(ids, p.ID)
	}
	towns, err := s.compliance.Municipalities(ctx, ids)
	if err != nil {
		return nil, err
	}
	roles, err := s.compliance.ProgramRoles(ctx)
	if err != nil {
		return nil, err
	}
	kinds, err := s.compliance.FactorKinds(ctx, ids)
	if err != nil {
		return nil, err
	}
	now := s.compliance.Now()
	out := PlatformPeoplePage{Accounts: make([]PlatformPerson, 0, len(res.Accounts)), Total: res.Total, Page: res.Page, PageSize: res.PageSize}
	for _, p := range res.Accounts {
		out.Accounts = append(out.Accounts, personOut(p, towns[p.ID], now, roles, kinds[p.ID]))
	}
	return SearchPlatformPeople200JSONResponse(out), nil
}

// sessionToken is the token of the session of the request ("" when there is none).
func (s *Server) sessionToken(ctx context.Context) string {
	if s.sessions == nil {
		return ""
	}
	defer func() { _ = recover() }() // a context with no session (a test) has no token
	return s.sessions.Token(ctx)
}

func (s *Server) SendPlatformPasswordEmail(ctx context.Context, req SendPlatformPasswordEmailRequestObject) (SendPlatformPasswordEmailResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return SendPlatformPasswordEmail403Response{}, nil
	}
	p, err := s.compliance.SendPasswordEmail(ctx, actor, req.Id)
	if errors.Is(err, compliance.ErrNotFound) {
		return SendPlatformPasswordEmail404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return SendPlatformPasswordEmail409JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return SendPlatformPasswordEmail200JSONResponse(out), nil
}

func (s *Server) SetPlatformPassword(ctx context.Context, req SetPlatformPasswordRequestObject) (SetPlatformPasswordResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return SetPlatformPassword403Response{}, nil
	}
	p, err := s.compliance.SetPassword(ctx, actor, req.Id, req.Body.Password, req.Body.ConfirmPassword, s.sessionToken(ctx))
	if errors.Is(err, compliance.ErrNotFound) {
		return SetPlatformPassword404Response{}, nil
	} else if r, ok := refusal(err); ok {
		if r.Status == http.StatusBadRequest {
			return SetPlatformPassword400JSONResponse(errBody(r)), nil
		}
		return SetPlatformPassword409JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return SetPlatformPassword200JSONResponse(out), nil
}

func (s *Server) UnlockPlatformAccount(ctx context.Context, req UnlockPlatformAccountRequestObject) (UnlockPlatformAccountResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return UnlockPlatformAccount403Response{}, nil
	}
	p, err := s.compliance.Unlock(ctx, actor, req.Id)
	if errors.Is(err, compliance.ErrNotFound) {
		return UnlockPlatformAccount404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return UnlockPlatformAccount409JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return UnlockPlatformAccount200JSONResponse(out), nil
}

func (s *Server) SignOutPlatformAccount(ctx context.Context, req SignOutPlatformAccountRequestObject) (SignOutPlatformAccountResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return SignOutPlatformAccount403Response{}, nil
	}
	p, err := s.compliance.SignOut(ctx, actor, req.Id, s.sessionToken(ctx))
	if errors.Is(err, compliance.ErrNotFound) {
		return SignOutPlatformAccount404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return SignOutPlatformAccount200JSONResponse(out), nil
}

func (s *Server) ImpersonatePlatformPerson(ctx context.Context, req ImpersonatePlatformPersonRequestObject) (ImpersonatePlatformPersonResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return ImpersonatePlatformPerson403JSONResponse{Message: "Only an active super user can sign in as another person."}, nil
	}
	person, expiresAt, err := s.compliance.StartImpersonation(ctx, actor, req.Id)
	if errors.Is(err, compliance.ErrNotFound) {
		return ImpersonatePlatformPerson404Response{}, nil
	} else if r, ok := refusal(err); ok {
		if r.Status == http.StatusBadRequest {
			return ImpersonatePlatformPerson400JSONResponse(errBody(r)), nil
		}
		return ImpersonatePlatformPerson403JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	if err := auth.StartImpersonation(ctx, s.sessions, actor.ID, person.ID, expiresAt); err != nil {
		return nil, err
	}
	imp := &auth.Impersonator{
		IdentityID:  actor.ID,
		Email:       actor.Email,
		DisplayName: actor.Name,
		ExpiresAt:   expiresAt,
	}
	target := s.auth.ResolveImpersonated(ctx, person.ID, imp)
	if target == nil {
		_ = s.sessions.Destroy(ctx)
		return ImpersonatePlatformPerson403JSONResponse{Message: "You cannot sign in as this account."}, nil
	}
	return ImpersonatePlatformPerson200JSONResponse(s.meFrom(ctx, target)), nil
}

func (s *Server) SetPlatformSuperUser(ctx context.Context, req SetPlatformSuperUserRequestObject) (SetPlatformSuperUserResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return SetPlatformSuperUser403Response{}, nil
	}
	p, err := s.compliance.SetSuperUser(ctx, actor, req.Id, req.Body.SuperUser, req.Body.ReplacementId)
	if errors.Is(err, compliance.ErrNotFound) {
		return SetPlatformSuperUser404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return SetPlatformSuperUser409JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return SetPlatformSuperUser200JSONResponse(out), nil
}

func (s *Server) SetPlatformAccountStatus(ctx context.Context, req SetPlatformAccountStatusRequestObject) (SetPlatformAccountStatusResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return SetPlatformAccountStatus403Response{}, nil
	}
	p, err := s.compliance.SetStatus(ctx, actor, req.Id, string(req.Body.Status), req.Body.ReplacementId)
	if errors.Is(err, compliance.ErrNotFound) {
		return SetPlatformAccountStatus404Response{}, nil
	} else if r, ok := refusal(err); ok {
		if r.Status == http.StatusBadRequest {
			return SetPlatformAccountStatus400JSONResponse(errBody(r)), nil
		}
		return SetPlatformAccountStatus409JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	out, err := s.personWithTowns(ctx, p)
	if err != nil {
		return nil, err
	}
	return SetPlatformAccountStatus200JSONResponse(out), nil
}

// ---------- overview ----------

func (s *Server) GetComplianceOverview(ctx context.Context, _ GetComplianceOverviewRequestObject) (GetComplianceOverviewResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return GetComplianceOverview403Response{}, nil
	}
	items, err := s.compliance.Overview(ctx)
	if err != nil {
		return nil, err
	}
	out := GetComplianceOverview200JSONResponse{Today: s.compliance.Today().Format("2006-01-02"), Items: make([]ComplianceItem, 0, len(items))}
	for _, it := range items {
		ci := ComplianceItem{Key: it.Key, Area: ComplianceItemArea(it.Area), Title: it.Title, State: ComplianceItemState(it.State), Action: it.Action, Link: it.Link}
		if it.DueOn != nil {
			d := it.DueOn.Format("2006-01-02")
			ci.DueOn = &d
		}
		out.Items = append(out.Items, ci)
	}
	return out, nil
}

// ---------- program and reviews ----------

func programOut(v compliance.ProgramView) ComplianceProgram {
	p := v.Program
	out := ComplianceProgram{LegalEntity: p.LegalEntity, EmailsEnabled: p.EmailsEnabled, AdoptedOn: pgDayStr(p.AdoptedOn.Valid, p.AdoptedOn.Time),
		NextReviewOn:     pgDayStr(p.NextReviewOn.Valid, p.NextReviewOn.Time),
		LegalConfirmedOn: pgDayStr(p.LegalConfirmedOn.Valid, p.LegalConfirmedOn.Time), LegalConfirmedBy: p.LegalConfirmedBy,
		LegalNotes: p.LegalNotes, BackupContact: p.BackupContact, CounselContact: p.CounselContact, MunicipalContacts: p.MunicipalContacts,
		SuperUsers: []PersonRef{}, ReviewQuestions: []ComplianceReviewQuestion{}, Reviews: []ComplianceReview{}}
	if p.ResponsibleIdentityID.Valid {
		id := openapi_types.UUID(p.ResponsibleIdentityID.Bytes)
		out.ResponsibleId = &id
	}
	if p.BackupIdentityID.Valid {
		id := openapi_types.UUID(p.BackupIdentityID.Bytes)
		out.BackupId = &id
	}
	for _, u := range v.SuperUsers {
		ref := PersonRef{Id: u.ID, Email: u.Email, Name: compliance.PersonName(u.DisplayName, u.Email, u.Phone)}
		out.SuperUsers = append(out.SuperUsers, ref)
		if p.AdoptedByIdentityID.Valid && uuid.UUID(p.AdoptedByIdentityID.Bytes) == u.ID {
			adopter := ref
			out.AdoptedBy = &adopter
		}
	}
	for _, q := range compliance.ReviewQuestions {
		out.ReviewQuestions = append(out.ReviewQuestions, ComplianceReviewQuestion{Key: q.Key, Text: q.Text})
	}
	for _, r := range v.Reviews {
		rv := ComplianceReview{Id: r.ID, ReviewedOn: r.ReviewedOn.Time.Format("2006-01-02"), ReviewerEmail: r.ReviewerEmail,
			Notes: r.Notes, NextReviewOn: r.NextReviewOn.Time.Format("2006-01-02"), Answers: map[string]bool{}}
		_ = json.Unmarshal(r.Checklist, &rv.Answers)
		out.Reviews = append(out.Reviews, rv)
	}
	return out
}

func (s *Server) GetComplianceProgram(ctx context.Context, _ GetComplianceProgramRequestObject) (GetComplianceProgramResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return GetComplianceProgram403Response{}, nil
	}
	v, err := s.compliance.Program(ctx)
	if err != nil {
		return nil, err
	}
	return GetComplianceProgram200JSONResponse(programOut(v)), nil
}

func (s *Server) UpdateComplianceProgram(ctx context.Context, req UpdateComplianceProgramRequestObject) (UpdateComplianceProgramResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return UpdateComplianceProgram403Response{}, nil
	}
	b := req.Body
	adopted, err := optDay("adoptedOn", b.AdoptedOn)
	if r, ok := refusal(err); ok {
		return UpdateComplianceProgram400JSONResponse(errBody(r)), nil
	}
	next, err := optDay("nextReviewOn", b.NextReviewOn)
	if r, ok := refusal(err); ok {
		return UpdateComplianceProgram400JSONResponse(errBody(r)), nil
	}
	legal, err := optDay("legalConfirmedOn", b.LegalConfirmedOn)
	if r, ok := refusal(err); ok {
		return UpdateComplianceProgram400JSONResponse(errBody(r)), nil
	}
	v, err := s.compliance.UpdateProgram(ctx, actor, compliance.ProgramInput{LegalEntity: b.LegalEntity,
		ResponsibleID: b.ResponsibleId, BackupID: b.BackupId, AdoptedOn: adopted, NextReviewOn: next,
		LegalConfirmedOn: legal, LegalConfirmedBy: str(b.LegalConfirmedBy), LegalNotes: str(b.LegalNotes),
		BackupContact: str(b.BackupContact), CounselContact: str(b.CounselContact), MunicipalContacts: str(b.MunicipalContacts)})
	if r, ok := refusal(err); ok {
		return UpdateComplianceProgram400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return UpdateComplianceProgram200JSONResponse(programOut(v)), nil
}

func (s *Server) SetComplianceEmails(ctx context.Context, req SetComplianceEmailsRequestObject) (SetComplianceEmailsResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return SetComplianceEmails403Response{}, nil
	}
	v, err := s.compliance.SetEmails(ctx, actor, req.Body.Enabled)
	return SetComplianceEmails200JSONResponse(programOut(v)), err // an error makes a 500
}

func (s *Server) RecordComplianceReview(ctx context.Context, req RecordComplianceReviewRequestObject) (RecordComplianceReviewResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return RecordComplianceReview403Response{}, nil
	}
	b := req.Body
	reviewed, err := compliance.ParseDay("reviewedOn", b.ReviewedOn)
	if r, ok := refusal(err); ok {
		return RecordComplianceReview400JSONResponse(errBody(r)), nil
	}
	next, err := compliance.ParseDay("nextReviewOn", b.NextReviewOn)
	if r, ok := refusal(err); ok {
		return RecordComplianceReview400JSONResponse(errBody(r)), nil
	}
	notes := ""
	if b.Notes != nil {
		notes = *b.Notes
	}
	v, err := s.compliance.RecordReview(ctx, actor, compliance.ReviewInput{ReviewedOn: reviewed, Answers: b.Answers, Notes: notes, NextReviewOn: next})
	if r, ok := refusal(err); ok {
		return RecordComplianceReview400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return RecordComplianceReview200JSONResponse(programOut(v)), nil
}

// ---------- evidence ----------

func evidenceOut(e gen.ComplianceEvidence) ComplianceEvidence {
	return ComplianceEvidence{Id: e.ID, Requirement: e.Requirement, Title: e.Title, Notes: e.Notes,
		RecordedOn: e.RecordedOn.Time.Format("2006-01-02"), RecordedByEmail: e.RecordedByEmail,
		NextReviewOn: pgDayStr(e.NextReviewOn.Valid, e.NextReviewOn.Time), HasFile: e.StorageKey != "",
		Filename: e.Filename, SizeBytes: e.SizeBytes}
}

func (s *Server) ListComplianceEvidence(ctx context.Context, _ ListComplianceEvidenceRequestObject) (ListComplianceEvidenceResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return ListComplianceEvidence403Response{}, nil
	}
	rows, err := s.compliance.ListEvidence(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListComplianceEvidence200JSONResponse, 0, len(rows))
	for _, e := range rows {
		out = append(out, evidenceOut(e))
	}
	return out, nil
}

func (s *Server) DeleteComplianceEvidence(ctx context.Context, req DeleteComplianceEvidenceRequestObject) (DeleteComplianceEvidenceResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok {
		return DeleteComplianceEvidence403Response{}, nil
	}
	err := s.compliance.DeleteEvidence(ctx, actor, req.Id)
	if errors.Is(err, compliance.ErrNotFound) {
		return DeleteComplianceEvidence404Response{}, nil
	} else if err != nil {
		return nil, err
	}
	return DeleteComplianceEvidence204Response{}, nil
}

// AddComplianceEvidence and DownloadComplianceEvidence satisfy the generated interface but
// are NOT mounted: handleAddComplianceEvidence (multipart) and handleComplianceEvidenceFile
// (a stream) win in router.go, as for the depth survey upload.
func (s *Server) AddComplianceEvidence(_ context.Context, _ AddComplianceEvidenceRequestObject) (AddComplianceEvidenceResponseObject, error) {
	return AddComplianceEvidence403Response{}, nil
}

func (s *Server) DownloadComplianceEvidence(_ context.Context, _ DownloadComplianceEvidenceRequestObject) (DownloadComplianceEvidenceResponseObject, error) {
	return DownloadComplianceEvidence404Response{}, nil
}

// handleAddComplianceEvidence (RequireSuperAdmin) reads the multipart form: the fields and an
// optional `file` (at most 25 MB).
func (s *Server) handleAddComplianceEvidence(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.complianceActor(r.Context())
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, compliance.EvidenceMaxBytes+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil { // #nosec G120 -- the body is capped by MaxBytesReader above
		if tooLarge(err) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "The file is larger than 25 MB.")
			return
		}
		writeAPIErrorField(w, http.StatusBadRequest, "The form could not be read. Please try again.", "file")
		return
	}
	in := compliance.EvidenceInput{Requirement: r.FormValue("requirement"), Title: r.FormValue("title"), Notes: r.FormValue("notes")}
	var err error
	if in.RecordedOn, err = compliance.ParseDay("recordedOn", r.FormValue("recordedOn")); err == nil {
		next := r.FormValue("nextReviewOn")
		in.NextReviewOn, err = optDay("nextReviewOn", &next)
	}
	if err == nil {
		if f, hdr, ferr := r.FormFile("file"); ferr == nil {
			in.Filename = sanitizeFilename(hdr.Filename)
			in.File, err = io.ReadAll(io.LimitReader(f, compliance.EvidenceMaxBytes+1))
			f.Close()
		}
	}
	var row gen.ComplianceEvidence
	if err == nil {
		row, err = s.compliance.CreateEvidence(r.Context(), actor, in)
	}
	if ref, ok := refusal(err); ok {
		writeAPIErrorField(w, ref.Status, ref.Message, ref.Field)
		return
	} else if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "The evidence could not be saved. Please try again.")
		return
	}
	writeJSON(w, http.StatusOK, evidenceOut(row))
}

// handleComplianceEvidenceFile (RequireSuperAdmin) streams an entry's file.
func (s *Server) handleComplianceEvidenceFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.complianceActor(r.Context()); !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	row, rc, err := s.compliance.OpenEvidenceFile(r.Context(), id)
	if errors.Is(err, compliance.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", row.ContentType)
	w.Header().Set("Content-Disposition", "inline; filename=\""+sanitizeFilename(row.Filename)+"\"")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, rc)
}

// ---------- automatic monitoring ----------

func findingOut(f gen.ComplianceMonitoringFinding) ComplianceFinding {
	return ComplianceFinding{Id: f.ID, Kind: ComplianceFindingKind(f.Kind), Summary: f.Summary,
		FoundOn: f.FoundOn.Time.Format("2006-01-02"), EventOn: f.EventOn.Time.Format("2006-01-02"),
		ReviewedOn: pgDayStr(f.ReviewedOn.Valid, f.ReviewedOn.Time), ReviewedByEmail: f.ReviewedByEmail, ReviewNote: f.ReviewNote}
}

func (s *Server) GetComplianceMonitoring(ctx context.Context, _ GetComplianceMonitoringRequestObject) (GetComplianceMonitoringResponseObject, error) {
	if _, ok := s.complianceActor(ctx); !ok {
		return GetComplianceMonitoring403Response{}, nil
	}
	findings, err := s.compliance.ListFindings(ctx)
	if err != nil {
		return nil, err
	}
	evidence, err := s.compliance.ListEvidence(ctx)
	if err != nil {
		return nil, err
	}
	out := GetComplianceMonitoring200JSONResponse{
		Thresholds: ComplianceMonitoringThresholds{DocumentsPerDay: compliance.BulkDocumentsPerDay, DocumentsPerMonth: compliance.BulkDocumentsPerMonth,
			RepeatedLocks: compliance.RepeatedLocks, ManyLocksPerDay: compliance.ManyLocksPerDay},
		Findings: make([]ComplianceFinding, 0, len(findings)), Records: []ComplianceEvidence{},
	}
	for _, f := range findings {
		out.Findings = append(out.Findings, findingOut(f))
	}
	for _, e := range evidence {
		if e.Requirement == "17.04(4)" && e.RecordedByEmail == compliance.MonitoringEvidenceBy {
			out.Records = append(out.Records, evidenceOut(e))
		}
	}
	return out, nil
}

func (s *Server) ReviewComplianceFinding(ctx context.Context, req ReviewComplianceFindingRequestObject) (ReviewComplianceFindingResponseObject, error) {
	actor, ok := s.complianceActor(ctx)
	if !ok || req.Body == nil {
		return ReviewComplianceFinding403Response{}, nil
	}
	row, err := s.compliance.ReviewFinding(ctx, actor, req.Id, req.Body.Note)
	if errors.Is(err, compliance.ErrNotFound) {
		return ReviewComplianceFinding404Response{}, nil
	} else if r, ok := refusal(err); ok {
		return ReviewComplianceFinding400JSONResponse(errBody(r)), nil
	} else if err != nil {
		return nil, err
	}
	return ReviewComplianceFinding200JSONResponse(findingOut(row)), nil
}
