package api

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func (s *Server) evidenceService() *documents.EvidenceService {
	if s.evidence != nil {
		return s.evidence
	}
	return documents.NewEvidenceService(s.store)
}

func evidenceRecordToAPI(r documents.EvidenceRecord, downloadPrefix string) EvidenceRecord {
	dto := EvidenceRecord{
		Id:                    r.ID,
		EvidenceKind:          EvidenceKind(r.EvidenceKind),
		SubjectKind:           EvidenceSubjectKind(r.SubjectKind),
		SubjectId:             r.SubjectID,
		DocumentId:            r.DocumentID,
		InsurancePolicyId:     r.InsurancePolicyID,
		Issuer:                r.Issuer,
		EffectiveOn:           r.EffectiveOn,
		ExpiresOn:             r.ExpiresOn,
		Notes:                 r.Notes,
		VerificationState:     EvidenceVerificationState(r.VerificationState),
		CheckedByUserId:       r.CheckedByUserID,
		CheckedByIdentityId:   r.CheckedByIdentityID,
		CheckedAt:             r.CheckedAt,
		SubmittedByUserId:     r.SubmittedByUserID,
		SubmittedByIdentityId: r.SubmittedByIdentityID,
		SupersededAt:          r.SupersededAt,
		SupersededById:        r.SupersededByID,
		CreatedAt:             r.CreatedAt,
		UpdatedAt:             r.UpdatedAt,
	}
	if r.DocumentID != nil {
		u := downloadPrefix + r.DocumentID.String()
		dto.DownloadUrl = &u
	}
	if strings.TrimSpace(r.CheckedByName) != "" {
		name := r.CheckedByName
		dto.CheckedByName = &name
	}
	if strings.TrimSpace(r.SubmittedByName) != "" {
		name := r.SubmittedByName
		dto.SubmittedByName = &name
	}
	return dto
}

func optionalFieldPtr(field string) *string {
	if strings.TrimSpace(field) == "" {
		return nil
	}
	f := field
	return &f
}

func classifyEvidenceError(ctx context.Context, action string, err error) (int, *ErrorResponse, error) {
	var fe *documents.FieldError
	if errors.As(err, &fe) {
		resp := ErrorResponse{Message: fe.Message, Field: optionalFieldPtr(fe.Field)}
		if errors.Is(err, documents.ErrEvidenceSourceUnavailable) {
			return 409, &resp, nil
		}
		return 400, &resp, nil
	}
	switch {
	case errors.Is(err, documents.ErrInvalidEvidenceInput):
		return 400, &ErrorResponse{Message: err.Error()}, nil
	case errors.Is(err, documents.ErrEvidenceCheckForbidden):
		return 403, &ErrorResponse{Message: "You are not authorized to verify or modify this evidence."}, nil
	case errors.Is(err, documents.ErrNotOwner):
		return 403, &ErrorResponse{Message: "You do not have access to this record or document."}, nil
	case errors.Is(err, documents.ErrEvidenceNotFound):
		return 404, &ErrorResponse{Message: "Evidence record not found."}, nil
	case errors.Is(err, documents.ErrSubjectNotFound):
		return 404, &ErrorResponse{Message: "Record not found in this town."}, nil
	case errors.Is(err, documents.ErrNotFound):
		return 400, &ErrorResponse{Message: "Choose an active document or insurance policy.", Field: fieldPtr("documentId")}, nil
	case errors.Is(err, documents.ErrEvidenceSuperseded):
		return 409, &ErrorResponse{Message: "Superseded evidence records are read-only."}, nil
	case errors.Is(err, documents.ErrEvidenceSourceUnavailable):
		return 409, &ErrorResponse{Message: "This evidence source is no longer available to verify."}, nil
	default:
		slog.ErrorContext(ctx, "api: "+action, "err", err)
		return 500, nil, err
	}
}

func evidenceDownloadPrefix(slug string, adminContext bool) string {
	if adminContext {
		return "/" + slug + "/api/v1/admin/documents/"
	}
	return "/" + slug + "/api/v1/documents/"
}

func resolveEvidenceActor(ctx context.Context, adminOnly bool, authMsg string) (*tenancy.Tenant, *auth.Identity, int, *ErrorResponse) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return nil, nil, 404, &ErrorResponse{Message: "Municipality not found."}
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return nil, nil, 401, &ErrorResponse{Message: authMsg}
	}
	if adminOnly && !id.IsAdminHere() {
		return nil, nil, 403, &ErrorResponse{Message: "Only a harbormaster can manage town evidence."}
	}
	return t, id, 0, nil
}

func (s *Server) listEvidenceCore(ctx context.Context, adminOnly bool, subjectKind EvidenceSubjectKind, subjectID uuid.UUID, evidenceKind *EvidenceKind, includeSuperseded *bool) ([]EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to view evidence.")
	if status != 0 {
		return nil, status, errResp, nil
	}
	var kindFilter *documents.EvidenceKind
	if evidenceKind != nil {
		k := documents.EvidenceKind(*evidenceKind)
		kindFilter = &k
	}
	incSup := includeSuperseded != nil && *includeSuperseded
	rows, err := s.evidenceService().ListEvidence(ctx, t.ID, id, documents.SubjectKind(subjectKind), subjectID, kindFilter, incSup)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "list evidence", err)
		return nil, status, errResp, unhandled
	}
	prefix := evidenceDownloadPrefix(t.Slug, adminOnly)
	out := make([]EvidenceRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, evidenceRecordToAPI(r, prefix))
	}
	return out, 200, nil, nil
}

func (s *Server) createEvidenceCore(ctx context.Context, adminOnly bool, body *CreateEvidenceRequest) (EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to submit evidence.")
	if status != 0 {
		return EvidenceRecord{}, status, errResp, nil
	}
	if body == nil {
		return EvidenceRecord{}, 400, &ErrorResponse{Message: "Provide the evidence details."}, nil
	}
	in := documents.CreateEvidenceInput{
		EvidenceKind:      documents.EvidenceKind(body.EvidenceKind),
		SubjectKind:       documents.SubjectKind(body.SubjectKind),
		SubjectID:         body.SubjectId,
		DocumentID:        body.DocumentId,
		InsurancePolicyID: body.InsurancePolicyId,
		Issuer:            deref(body.Issuer),
		EffectiveOn:       deref(body.EffectiveOn),
		ExpiresOn:         deref(body.ExpiresOn),
		Notes:             deref(body.Notes),
		MarkChecked:       body.MarkChecked != nil && *body.MarkChecked,
	}
	rec, err := s.evidenceService().CreateEvidence(ctx, t.ID, id, in)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "create evidence", err)
		return EvidenceRecord{}, status, errResp, unhandled
	}
	return evidenceRecordToAPI(rec, evidenceDownloadPrefix(t.Slug, adminOnly)), 201, nil, nil
}

func (s *Server) getEvidenceCore(ctx context.Context, adminOnly bool, evidenceID uuid.UUID) (EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to view evidence.")
	if status != 0 {
		return EvidenceRecord{}, status, errResp, nil
	}
	rec, err := s.evidenceService().GetEvidence(ctx, t.ID, id, evidenceID)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "get evidence", err)
		return EvidenceRecord{}, status, errResp, unhandled
	}
	return evidenceRecordToAPI(rec, evidenceDownloadPrefix(t.Slug, adminOnly)), 200, nil, nil
}

func (s *Server) checkEvidenceCore(ctx context.Context, adminOnly bool, evidenceID uuid.UUID) (EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to verify evidence.")
	if status != 0 {
		return EvidenceRecord{}, status, errResp, nil
	}
	rec, err := s.evidenceService().MarkEvidenceChecked(ctx, t.ID, id, evidenceID)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "check evidence", err)
		return EvidenceRecord{}, status, errResp, unhandled
	}
	return evidenceRecordToAPI(rec, evidenceDownloadPrefix(t.Slug, adminOnly)), 200, nil, nil
}

func (s *Server) updateEvidenceCore(ctx context.Context, adminOnly bool, evidenceID uuid.UUID, body *UpdateEvidenceMetadataRequest) (EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to update evidence.")
	if status != 0 {
		return EvidenceRecord{}, status, errResp, nil
	}
	if body == nil {
		return EvidenceRecord{}, 400, &ErrorResponse{Message: "Provide the fields to update."}, nil
	}
	in := documents.UpdateEvidenceMetadataInput{
		Issuer:           deref(body.Issuer),
		PreserveIssuer:   body.Issuer == nil,
		EffectiveOn:      deref(body.EffectiveOn),
		ExpiresOn:        deref(body.ExpiresOn),
		ClearEffectiveOn: body.ClearEffectiveOn != nil && *body.ClearEffectiveOn,
		ClearExpiresOn:   body.ClearExpiresOn != nil && *body.ClearExpiresOn,
		Notes:            deref(body.Notes),
		PreserveNotes:    body.Notes == nil,
	}
	rec, err := s.evidenceService().UpdateEvidenceMetadata(ctx, t.ID, id, evidenceID, in)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "update evidence", err)
		return EvidenceRecord{}, status, errResp, unhandled
	}
	return evidenceRecordToAPI(rec, evidenceDownloadPrefix(t.Slug, adminOnly)), 200, nil, nil
}

func (s *Server) replaceEvidenceCore(ctx context.Context, adminOnly bool, priorID uuid.UUID, body *ReplaceEvidenceRequest) (EvidenceRecord, int, *ErrorResponse, error) {
	t, id, status, errResp := resolveEvidenceActor(ctx, adminOnly, "Sign in to replace evidence.")
	if status != 0 {
		return EvidenceRecord{}, status, errResp, nil
	}
	if body == nil {
		return EvidenceRecord{}, 400, &ErrorResponse{Message: "Provide the replacement evidence details."}, nil
	}
	in := documents.ReplaceEvidenceInput{
		DocumentID:        body.DocumentId,
		InsurancePolicyID: body.InsurancePolicyId,
		Issuer:            deref(body.Issuer),
		EffectiveOn:       deref(body.EffectiveOn),
		ExpiresOn:         deref(body.ExpiresOn),
		Notes:             deref(body.Notes),
		MarkChecked:       body.MarkChecked != nil && *body.MarkChecked,
	}
	rec, err := s.evidenceService().ReplaceEvidence(ctx, t.ID, id, priorID, in)
	if err != nil {
		status, errResp, unhandled := classifyEvidenceError(ctx, "replace evidence", err)
		return EvidenceRecord{}, status, errResp, unhandled
	}
	return evidenceRecordToAPI(rec, evidenceDownloadPrefix(t.Slug, adminOnly)), 201, nil, nil
}

// --- Admin Evidence Handlers (auth.RequireAdmin) ---

func (s *Server) ListAdminEvidence(ctx context.Context, req ListAdminEvidenceRequestObject) (ListAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.listEvidenceCore(ctx, true, req.Params.SubjectKind, req.Params.SubjectId, req.Params.EvidenceKind, req.Params.IncludeSuperseded)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return ListAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return ListAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return ListAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return ListAdminEvidence404JSONResponse(*errResp), nil
	default:
		return ListAdminEvidence200JSONResponse(out), nil
	}
}

func (s *Server) CreateAdminEvidence(ctx context.Context, req CreateAdminEvidenceRequestObject) (CreateAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.createEvidenceCore(ctx, true, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return CreateAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return CreateAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return CreateAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return CreateAdminEvidence404JSONResponse(*errResp), nil
	default:
		return CreateAdminEvidence201JSONResponse(out), nil
	}
}

func (s *Server) GetAdminEvidence(ctx context.Context, req GetAdminEvidenceRequestObject) (GetAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.getEvidenceCore(ctx, true, req.Id)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return GetAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return GetAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return GetAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return GetAdminEvidence404JSONResponse(*errResp), nil
	default:
		return GetAdminEvidence200JSONResponse(out), nil
	}
}

func (s *Server) CheckAdminEvidence(ctx context.Context, req CheckAdminEvidenceRequestObject) (CheckAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.checkEvidenceCore(ctx, true, req.Id)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return CheckAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return CheckAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return CheckAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return CheckAdminEvidence404JSONResponse(*errResp), nil
	case 409:
		return CheckAdminEvidence409JSONResponse(*errResp), nil
	default:
		return CheckAdminEvidence200JSONResponse(out), nil
	}
}

func (s *Server) UpdateAdminEvidence(ctx context.Context, req UpdateAdminEvidenceRequestObject) (UpdateAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.updateEvidenceCore(ctx, true, req.Id, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return UpdateAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return UpdateAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return UpdateAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return UpdateAdminEvidence404JSONResponse(*errResp), nil
	case 409:
		return UpdateAdminEvidence409JSONResponse(*errResp), nil
	default:
		return UpdateAdminEvidence200JSONResponse(out), nil
	}
}

func (s *Server) ReplaceAdminEvidence(ctx context.Context, req ReplaceAdminEvidenceRequestObject) (ReplaceAdminEvidenceResponseObject, error) {
	out, status, errResp, err := s.replaceEvidenceCore(ctx, true, req.Id, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return ReplaceAdminEvidence400JSONResponse(*errResp), nil
	case 401:
		return ReplaceAdminEvidence401JSONResponse(*errResp), nil
	case 403:
		return ReplaceAdminEvidence403JSONResponse(*errResp), nil
	case 404:
		return ReplaceAdminEvidence404JSONResponse(*errResp), nil
	case 409:
		return ReplaceAdminEvidence409JSONResponse(*errResp), nil
	default:
		return ReplaceAdminEvidence201JSONResponse(out), nil
	}
}

// --- Member / Assigned Servicer Evidence Handlers (RequireTenant + RequireAuth) ---

func (s *Server) ListEvidence(ctx context.Context, req ListEvidenceRequestObject) (ListEvidenceResponseObject, error) {
	out, status, errResp, err := s.listEvidenceCore(ctx, false, req.Params.SubjectKind, req.Params.SubjectId, req.Params.EvidenceKind, req.Params.IncludeSuperseded)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return ListEvidence400JSONResponse(*errResp), nil
	case 401:
		return ListEvidence401JSONResponse(*errResp), nil
	case 403:
		return ListEvidence403JSONResponse(*errResp), nil
	case 404:
		return ListEvidence404JSONResponse(*errResp), nil
	default:
		return ListEvidence200JSONResponse(out), nil
	}
}

func (s *Server) CreateEvidence(ctx context.Context, req CreateEvidenceRequestObject) (CreateEvidenceResponseObject, error) {
	out, status, errResp, err := s.createEvidenceCore(ctx, false, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return CreateEvidence400JSONResponse(*errResp), nil
	case 401:
		return CreateEvidence401JSONResponse(*errResp), nil
	case 403:
		return CreateEvidence403JSONResponse(*errResp), nil
	case 404:
		return CreateEvidence404JSONResponse(*errResp), nil
	default:
		return CreateEvidence201JSONResponse(out), nil
	}
}

func (s *Server) GetEvidence(ctx context.Context, req GetEvidenceRequestObject) (GetEvidenceResponseObject, error) {
	out, status, errResp, err := s.getEvidenceCore(ctx, false, req.Id)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return GetEvidence400JSONResponse(*errResp), nil
	case 401:
		return GetEvidence401JSONResponse(*errResp), nil
	case 403:
		return GetEvidence403JSONResponse(*errResp), nil
	case 404:
		return GetEvidence404JSONResponse(*errResp), nil
	default:
		return GetEvidence200JSONResponse(out), nil
	}
}

func (s *Server) CheckEvidence(ctx context.Context, req CheckEvidenceRequestObject) (CheckEvidenceResponseObject, error) {
	out, status, errResp, err := s.checkEvidenceCore(ctx, false, req.Id)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return CheckEvidence400JSONResponse(*errResp), nil
	case 401:
		return CheckEvidence401JSONResponse(*errResp), nil
	case 403:
		return CheckEvidence403JSONResponse(*errResp), nil
	case 404:
		return CheckEvidence404JSONResponse(*errResp), nil
	case 409:
		return CheckEvidence409JSONResponse(*errResp), nil
	default:
		return CheckEvidence200JSONResponse(out), nil
	}
}

func (s *Server) UpdateEvidence(ctx context.Context, req UpdateEvidenceRequestObject) (UpdateEvidenceResponseObject, error) {
	out, status, errResp, err := s.updateEvidenceCore(ctx, false, req.Id, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return UpdateEvidence400JSONResponse(*errResp), nil
	case 401:
		return UpdateEvidence401JSONResponse(*errResp), nil
	case 403:
		return UpdateEvidence403JSONResponse(*errResp), nil
	case 404:
		return UpdateEvidence404JSONResponse(*errResp), nil
	case 409:
		return UpdateEvidence409JSONResponse(*errResp), nil
	default:
		return UpdateEvidence200JSONResponse(out), nil
	}
}

func (s *Server) ReplaceEvidence(ctx context.Context, req ReplaceEvidenceRequestObject) (ReplaceEvidenceResponseObject, error) {
	out, status, errResp, err := s.replaceEvidenceCore(ctx, false, req.Id, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 400:
		return ReplaceEvidence400JSONResponse(*errResp), nil
	case 401:
		return ReplaceEvidence401JSONResponse(*errResp), nil
	case 403:
		return ReplaceEvidence403JSONResponse(*errResp), nil
	case 404:
		return ReplaceEvidence404JSONResponse(*errResp), nil
	case 409:
		return ReplaceEvidence409JSONResponse(*errResp), nil
	default:
		return ReplaceEvidence201JSONResponse(out), nil
	}
}
