package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"log/slog"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// ListMyDocuments returns all authorized evidence documents for the signed-in person,
// deduplicated by document ID with every source label and any linked insurance policy metadata.
// When archived=true, returns soft-deleted documents owned by the signed-in person instead.
func (s *Server) ListMyDocuments(ctx context.Context, req ListMyDocumentsRequestObject) (ListMyDocumentsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return ListMyDocuments404JSONResponse(ErrorResponse{Message: "Municipality not found."}), nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListMyDocuments401JSONResponse(ErrorResponse{Message: "Sign in to view your documents."}), nil
	}
	includeSuperseded := req.Params.IncludeSuperseded != nil && *req.Params.IncludeSuperseded
	var (
		items []documents.EvidenceItem
		err   error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		items, err = s.documents.ListMyArchivedEvidence(ctx, t.ID, id.IdentityID)
	} else {
		items, err = s.documents.ListMyEvidence(ctx, t.ID, id.IdentityID, includeSuperseded)
	}
	if err != nil {
		return nil, err
	}
	return ListMyDocuments200JSONResponse(evidenceItemsToAPI(items, "/"+t.Slug+"/api/v1/documents/")), nil
}

// RestoreDocument restores a soft-deleted document owned by the signed-in person.
func (s *Server) RestoreDocument(ctx context.Context, req RestoreDocumentRequestObject) (RestoreDocumentResponseObject, error) {
	if _, okT := tenancy.FromContext(ctx); !okT {
		return RestoreDocument404JSONResponse(ErrorResponse{Message: "Municipality not found."}), nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return RestoreDocument401JSONResponse(ErrorResponse{Message: "Sign in to restore documents."}), nil
	}
	if req.Id == uuid.Nil {
		return RestoreDocument400JSONResponse(ErrorResponse{Message: "Choose a valid document.", Field: fieldPtr("id")}), nil
	}
	doc, err := s.documents.Restore(ctx, req.Id, id.IdentityID)
	switch {
	case errors.Is(err, documents.ErrNotFound):
		return RestoreDocument404JSONResponse(ErrorResponse{Message: "This archived document does not exist."}), nil
	case errors.Is(err, documents.ErrNotOwner):
		return RestoreDocument403JSONResponse(ErrorResponse{Message: "You do not have access to this document."}), nil
	case err != nil:
		return nil, err
	}
	s.recordPersonal(ctx, "document.restored", nil, "", "restored the document "+feed.Or(doc.OriginalFilename, "(no name)"),
		map[string]any{"documentId": doc.ID})
	return RestoreDocument200JSONResponse(documentToAPI(doc)), nil
}

func documentToAPI(d documents.Document) Document {
	created := d.CreatedAt
	return Document{
		Id:               d.ID,
		OriginalFilename: d.OriginalFilename,
		ContentType:      d.ContentType,
		SizeBytes:        d.SizeBytes,
		ExpiryDate:       d.ExpiryDate,
		FinalizedAt:      d.FinalizedAt,
		CreatedAt:        &created,
		RemovedAt:        d.RemovedAt,
	}
}

// CheckDocument inspects an uploaded document for readability and field match without blocking upload.
// Owners may check their own documents; tenant admins may check documents uploaded for or referenced
// by a record in their own municipality (enforced via WithTenantTx + RLS).
func (s *Server) CheckDocument(ctx context.Context, req CheckDocumentRequestObject) (CheckDocumentResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return CheckDocument404JSONResponse(ErrorResponse{Message: "Municipality not found."}), nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return CheckDocument401JSONResponse(ErrorResponse{Message: "Sign in to check documents."}), nil
	}
	if req.Id == uuid.Nil {
		return CheckDocument400JSONResponse(ErrorResponse{Message: "Choose a valid document.", Field: fieldPtr("id")}), nil
	}
	if req.Body == nil || strings.TrimSpace(req.Body.FieldLabel) == "" {
		return CheckDocument400JSONResponse(ErrorResponse{Message: "Enter the field label.", Field: fieldPtr("fieldLabel")}), nil
	}

	meta, err := s.documents.Meta(ctx, req.Id)
	if errors.Is(err, documents.ErrNotFound) {
		return CheckDocument404JSONResponse(ErrorResponse{Message: "Document not found."}), nil
	}
	if err != nil {
		return nil, err
	}

	if meta.IdentityID != id.IdentityID {
		if !(id.IsAdminHere() && id.TenantID == t.ID) {
			return CheckDocument403JSONResponse(ErrorResponse{Message: "You do not have access to this document."}), nil
		}
		allowed, err := s.documents.HasAccessInTenant(ctx, t.ID, meta)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return CheckDocument404JSONResponse(ErrorResponse{Message: "Document not found."}), nil
		}
	}
	if meta.RemovedAt != nil {
		return CheckDocument404JSONResponse(ErrorResponse{Message: "Document not found."}), nil
	}

	var instructions string
	if req.Body.Instructions != nil {
		instructions = *req.Body.Instructions
	}
	res, err := s.documents.Check(ctx, s.docChecker, meta, req.Body.FieldLabel, instructions)
	if err != nil {
		return nil, err
	}
	warnings := res.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	suggestions := res.Suggestions
	if suggestions == nil {
		suggestions = []string{}
	}
	return CheckDocument200JSONResponse(DocumentCheckResult{
		Status:      DocumentCheckResultStatus(res.Status),
		Summary:     res.Summary,
		Warnings:    warnings,
		Suggestions: suggestions,
	}), nil
}

// GetAdminUserDocuments returns authorized evidence documents referenced for one customer in the
// current town (profile, used vessels, linked insurance policies, and town applications/permits).
func (s *Server) GetAdminUserDocuments(ctx context.Context, req GetAdminUserDocumentsRequestObject) (GetAdminUserDocumentsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return GetAdminUserDocuments404JSONResponse(ErrorResponse{Message: "Municipality not found."}), nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminUserDocuments401JSONResponse(ErrorResponse{Message: "Sign in to view documents."}), nil
	}
	if !id.IsAdminHere() {
		return GetAdminUserDocuments403JSONResponse(ErrorResponse{Message: "Only a harbormaster can view customer documents."}), nil
	}
	if req.Id == uuid.Nil {
		return GetAdminUserDocuments400JSONResponse(ErrorResponse{Message: "Choose a valid customer.", Field: fieldPtr("id")}), nil
	}
	includeSuperseded := req.Params.IncludeSuperseded != nil && *req.Params.IncludeSuperseded
	items, err := s.documents.ListForAdminUser(ctx, t.ID, req.Id, includeSuperseded)
	if errors.Is(err, documents.ErrSubjectNotFound) {
		return GetAdminUserDocuments404JSONResponse(ErrorResponse{Message: "Customer not found in this town."}), nil
	}
	if err != nil {
		return nil, err
	}
	return GetAdminUserDocuments200JSONResponse(evidenceItemsToAPI(items, "/"+t.Slug+"/api/v1/admin/documents/")), nil
}

// GetAdminVesselDocuments returns authorized evidence documents referenced for one vessel used
// in the current town (vessel fields, linked insurance policy, and town applications/permits).
func (s *Server) GetAdminVesselDocuments(ctx context.Context, req GetAdminVesselDocumentsRequestObject) (GetAdminVesselDocumentsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return GetAdminVesselDocuments404JSONResponse(ErrorResponse{Message: "Municipality not found."}), nil
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return GetAdminVesselDocuments401JSONResponse(ErrorResponse{Message: "Sign in to view documents."}), nil
	}
	if !id.IsAdminHere() {
		return GetAdminVesselDocuments403JSONResponse(ErrorResponse{Message: "Only a harbormaster can view vessel documents."}), nil
	}
	if req.Id == uuid.Nil {
		return GetAdminVesselDocuments400JSONResponse(ErrorResponse{Message: "Choose a valid vessel.", Field: fieldPtr("id")}), nil
	}
	includeSuperseded := req.Params.IncludeSuperseded != nil && *req.Params.IncludeSuperseded
	items, err := s.documents.ListForAdminVessel(ctx, t.ID, req.Id, includeSuperseded)
	if errors.Is(err, documents.ErrSubjectNotFound) {
		return GetAdminVesselDocuments404JSONResponse(ErrorResponse{Message: "Vessel not found in this town."}), nil
	}
	if err != nil {
		return nil, err
	}
	return GetAdminVesselDocuments200JSONResponse(evidenceItemsToAPI(items, "/"+t.Slug+"/api/v1/admin/documents/")), nil
}

func evidenceItemsToAPI(items []documents.EvidenceItem, downloadPrefix string) []DocumentEvidenceItem {
	out := make([]DocumentEvidenceItem, 0, len(items))
	for _, it := range items {
		sources := make([]DocumentEvidenceSource, 0, len(it.Sources))
		for _, src := range it.Sources {
			sources = append(sources, DocumentEvidenceSource{
				Kind:     DocumentEvidenceSourceKind(src.Kind),
				Label:    src.Label,
				RecordId: src.RecordID,
			})
		}
		evList := make([]EvidenceRecord, 0, len(it.Evidence))
		for _, ev := range it.Evidence {
			evList = append(evList, evidenceRecordToAPI(ev, downloadPrefix))
		}
		vState := EvidenceVerificationState(it.VerificationState)
		if vState == "" {
			vState = EvidenceVerificationState(documents.VerificationUnverified)
		}
		dto := DocumentEvidenceItem{
			Id:                it.ID,
			Filename:          it.Filename,
			ContentType:       it.ContentType,
			SizeBytes:         it.SizeBytes,
			ExpiryDate:        it.ExpiryDate,
			CreatedAt:         it.CreatedAt,
			FinalizedAt:       it.FinalizedAt,
			RemovedAt:         it.RemovedAt,
			DownloadUrl:       downloadPrefix + it.ID.String(),
			Sources:           sources,
			VerificationState: &vState,
			Evidence:          &evList,
		}
		if it.InsurancePolicy != nil {
			p := it.InsurancePolicy
			vn, hull := p.VesselName, p.HullID
			an, ap, ae := p.AgentName, p.AgentPhone, p.AgentEmail
			dto.InsurancePolicy = &DocumentEvidenceInsurance{
				Id:                  p.ID,
				InsuredName:         p.InsuredName,
				Provider:            p.Provider,
				PolicyNumber:        p.PolicyNumber,
				EffectiveDate:       p.EffectiveDate,
				ExpiryDate:          p.ExpiryDate,
				LiabilityLimitCents: p.LiabilityLimitCents,
				VesselName:          &vn,
				HullId:              &hull,
				AgentName:           &an,
				AgentPhone:          &ap,
				AgentEmail:          &ae,
			}
		}
		out = append(out, dto)
	}
	return out
}

// handleDocumentUpload (RequireAuth) streams a multipart `file` (plus an optional `expiryDate`
// field) into object storage and records an identity-owned documents row. Documents are small
// (≤25 MB), so the file part is buffered to get an accurate size + sniffed content-type. Returns
// the Document JSON. Hand-mounted (multipart) rather than via the strict gen.
func (s *Server) handleDocumentUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}
	s.uploadDocumentFor(w, r, id.IdentityID, nil, nil)
}

// Staff uploads for the selected customer use the same limits and storage path as personal uploads.
// The customer must be active HERE; the upload never belongs to the acting staff member.
func (s *Server) handleAdminCustomerDocumentUpload(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.IdentityFrom(r.Context())
	if !ok {
		writeAPIError(w, 401, "Sign in to add a document.")
		return
	}
	if !actor.IsAdminHere() {
		writeAPIError(w, 403, "Only a harbormaster can add a customer's document.")
		return
	}
	memberID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeAPIError(w, 400, "Choose an active customer at this municipality.")
		return
	}
	var owner uuid.UUID
	err = s.store.WithTenantTx(r.Context(), actor.TenantID, func(q *gen.Queries) error {
		customer, e := q.GetUserByID(r.Context(), memberID)
		if e != nil {
			return e
		}
		if customer.Status != "active" {
			return vessels.ErrCustomerUnavailable
		}
		owner = customer.IdentityID
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, vessels.ErrCustomerUnavailable) {
		writeAPIError(w, 400, "Choose an active customer at this municipality.")
		return
	}
	if err != nil {
		slog.Error("resolve customer for document upload", "err", err)
		writeAPIError(w, 500, "The customer could not be loaded. Please try again.")
		return
	}
	s.uploadDocumentFor(w, r, owner, &actor.TenantID, &memberID)
}

func (s *Server) uploadDocumentFor(w http.ResponseWriter, r *http.Request, owner uuid.UUID, tenantID, memberID *uuid.UUID) {
	r.Body = http.MaxBytesReader(w, r.Body, documents.MaxUploadBytes+(1<<20)) // file + small fields
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}
	var expiryDate, filename, contentType string
	var buf []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if tooLarge(err) {
				http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid multipart form", http.StatusBadRequest)
			return
		}
		switch part.FormName() {
		case "expiryDate":
			b, _ := io.ReadAll(io.LimitReader(part, 1<<10))
			expiryDate = strings.TrimSpace(string(b))
			part.Close()
		case "file":
			filename = part.FileName()
			contentType = part.Header.Get("Content-Type")
			b, e := io.ReadAll(io.LimitReader(part, documents.MaxUploadBytes+1))
			part.Close()
			if e != nil {
				if tooLarge(e) {
					http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
					return
				}
				http.Error(w, "read failed", http.StatusBadRequest)
				return
			}
			buf = b
		default:
			part.Close()
		}
	}
	if len(buf) == 0 {
		http.Error(w, "no file", http.StatusBadRequest)
		return
	}
	if int64(len(buf)) > documents.MaxUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	}
	doc, err := s.documents.Upload(r.Context(), owner, tenantID, filename, contentType, int64(len(buf)), expiryDate, bytes.NewReader(buf))
	switch {
	case errors.Is(err, documents.ErrTooLarge):
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return
	case errors.Is(err, documents.ErrUnsupported):
		http.Error(w, "unsupported file type", http.StatusUnsupportedMediaType)
		return
	case err != nil:
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	if memberID == nil {
		s.recordPersonal(r.Context(), "document.uploaded", nil, "", "uploaded the document "+feed.Or(filename, "(no name)"),
			map[string]any{"documentId": doc.ID, "contentType": contentType})
	} else {
		actor, _ := auth.IdentityFrom(r.Context())
		detail, _ := json.Marshal(map[string]any{"documentId": doc.ID, "customerUserId": *memberID})
		err := s.store.WithTenantTx(r.Context(), *tenantID, func(q *gen.Queries) error {
			if err := q.InsertAdminAudit(r.Context(), gen.InsertAdminAuditParams{
				TenantID:        *tenantID,
				ActorUserID:     pgtype.UUID{Bytes: actor.RealUserID(), Valid: actor.RealUserID() != uuid.Nil},
				ActorIdentityID: pgtype.UUID{Bytes: actor.RealIdentityID(), Valid: actor.RealIdentityID() != uuid.Nil},
				ActorEmail:      actor.RealEmail(),
				Action:          "document.upload",
				TargetUserID:    pgtype.UUID{Bytes: *memberID, Valid: true},
				Detail:          detail,
			}); err != nil {
				return err
			}
			return feed.RecordActing(r.Context(), q, *tenantID, feed.Event{
				Kind: "document.uploaded", SubjectUserID: memberID, Link: "/admin/users/" + memberID.String(),
				Detail: map[string]any{"documentId": doc.ID, "customerUserId": *memberID},
			}, func(name string) string { return name + " uploaded a document for a customer" })
		})
		if err != nil {
			_ = s.documents.PurgeUpload(context.Background(), doc.ID, owner)
			writeAPIError(w, 500, "The document could not be saved. Please try again.")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(doc)
}

// handleDocumentDownload (RequireAuth) streams a document's bytes to its owner. (HM usage-link
// access is added when the review surfaces need it.) 404 if unknown; 403 if not the owner.
func (s *Server) handleDocumentDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	meta, err := s.documents.Meta(r.Context(), docID)
	if errors.Is(err, documents.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	if !canAccessDocument(id, meta) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if meta.RemovedAt != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	doc, rc, err := s.documents.Open(r.Context(), docID)
	if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", doc.ContentType)
	w.Header().Set("Content-Disposition", "inline; filename=\""+sanitizeFilename(doc.OriginalFilename)+"\"")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, rc)
}

// handleAdminDocumentDownload (RequireAdmin) streams a document to the harbormaster via the
// usage-link: the document must be referenced by an application or permit at the HM's tenant. 404
// (not 403) when unknown OR not referenced here, so it never leaks another municipality's documents.
func (s *Server) handleAdminDocumentDownload(w http.ResponseWriter, r *http.Request) {
	t, ok := tenancy.FromContext(r.Context())
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	referenced, err := s.documents.ReferencedInTenant(r.Context(), t.ID, docID)
	if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	if !referenced {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	doc, rc, err := s.documents.Open(r.Context(), docID)
	if errors.Is(err, documents.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	} else if err != nil {
		http.Error(w, "error", http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	s.recordStaffDownload(r.Context(), t.ID, doc)
	w.Header().Set("Content-Type", doc.ContentType)
	w.Header().Set("Content-Disposition", "inline; filename=\""+sanitizeFilename(doc.OriginalFilename)+"\"")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, rc)
}

// recordStaffDownload writes document.downloaded: a harbormaster opened a person's document,
// for example a license scan (201 CMR 17.04(4), #10). Best-effort: a feed failure never stops
// the download. The owner's own download is not recorded (feed.Exempt).
func (s *Server) recordStaffDownload(ctx context.Context, tenantID uuid.UUID, doc documents.Document) {
	e := feed.Event{Kind: "document.downloaded", Detail: map[string]any{"documentId": doc.ID}}
	whose := "a person's"
	if owner := s.auth.Resolve(ctx, doc.IdentityID); owner != nil {
		_, mid, name := feed.Actor(owner.Role, owner.MembershipID, owner.DisplayName, owner.Email)
		e.SubjectUserID, e.SubjectName, whose = mid, name, name+"'s"
		if mid != nil {
			e.Link = "/admin/users/" + mid.String()
		}
	}
	what := "opened " + whose + " document " + feed.Or(doc.OriginalFilename, "(no name)")
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		return feed.RecordActing(ctx, q, tenantID, e, func(actor string) string { return actor + " " + what })
	})
	if err != nil {
		slog.Warn("feed: document download not recorded", "document", doc.ID, "err", err)
	}
}

// handleDocumentDelete (RequireAuth) lets the owner remove a document until it's finalized (part of
// an approved permit's record). 204 ok; 404 unknown; 403 not owner; 409 finalized.
func (s *Server) handleDocumentDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.IdentityFrom(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}
	docID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	name := ""
	if meta, e := s.documents.Meta(r.Context(), docID); e == nil && meta.IdentityID == id.IdentityID {
		name = meta.OriginalFilename
	}
	switch err := s.documents.Delete(r.Context(), docID, id.IdentityID); {
	case errors.Is(err, documents.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, documents.ErrNotOwner):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, documents.ErrFinalized):
		http.Error(w, "part of an approved permit", http.StatusConflict)
	case err != nil:
		http.Error(w, "error", http.StatusInternalServerError)
	default:
		s.recordPersonal(r.Context(), "document.removed", nil, "", "removed the document "+feed.Or(name, "(no name)"),
			map[string]any{"documentId": docID})
		w.WriteHeader(http.StatusNoContent)
	}
}

// canAccessDocument authorizes a document read: the owner always; (HM usage-link access TBD).
func canAccessDocument(id *auth.Identity, meta documents.Document) bool {
	return id.IdentityID == meta.IdentityID
}

func tooLarge(err error) bool {
	var mbe *http.MaxBytesError
	return errors.As(err, &mbe)
}

func sanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\"", "")
	name = strings.ReplaceAll(name, "\n", "")
	name = strings.ReplaceAll(name, "\r", "")
	if name == "" {
		return "document"
	}
	return name
}
