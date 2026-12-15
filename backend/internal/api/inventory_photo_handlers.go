package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func attachmentToInventoryPhoto(a attachments.Attachment) InventoryPhoto {
	return InventoryPhoto{
		Id:          a.ID,
		NodeId:      a.EntityID,
		Scope:       InventoryPhotoScope(a.Scope),
		Caption:     a.Caption,
		ContentType: a.ContentType,
		Width:       a.Width,
		Height:      a.Height,
		CreatedAt:   a.CreatedAt,
		RemovedAt:   a.RemovedAt,
	}
}

func (s *Server) hydrateInventoryNodes(ctx context.Context, tenantID uuid.UUID, nodes []InventoryNode) {
	if s.attachments == nil || len(nodes) == 0 {
		return
	}
	byNode, err := s.attachments.ListByEntityType(ctx, tenantID, attachments.EntityInventoryNode)
	if err != nil {
		return
	}
	for i := range nodes {
		atts := byNode[nodes[i].Id]
		if len(atts) == 0 {
			continue
		}
		photos := make([]InventoryPhoto, 0, len(atts))
		for _, a := range atts {
			photos = append(photos, attachmentToInventoryPhoto(a))
		}
		nodes[i].Photos = &photos
	}
}

func (s *Server) hydrateInventoryTree(ctx context.Context, tenantID uuid.UUID, tree *InventoryTree) {
	if s.attachments == nil || tree == nil {
		return
	}
	byNode, err := s.attachments.ListByEntityType(ctx, tenantID, attachments.EntityInventoryNode)
	if err != nil {
		return
	}
	if atts := byNode[tree.Root.Id]; len(atts) > 0 {
		photos := make([]InventoryPhoto, 0, len(atts))
		for _, a := range atts {
			photos = append(photos, attachmentToInventoryPhoto(a))
		}
		tree.Root.Photos = &photos
	}
	for i := range tree.Nodes {
		atts := byNode[tree.Nodes[i].Id]
		if len(atts) == 0 {
			continue
		}
		photos := make([]InventoryPhoto, 0, len(atts))
		for _, a := range atts {
			photos = append(photos, attachmentToInventoryPhoto(a))
		}
		tree.Nodes[i].Photos = &photos
	}
}

func (s *Server) ListInventoryNodePhotos(ctx context.Context, req ListInventoryNodePhotosRequestObject) (ListInventoryNodePhotosResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return ListInventoryNodePhotos404Response{}, nil
	}
	if err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
		_, e := q.GetInventoryNode(ctx, req.Id)
		return e
	}); err != nil {
		return ListInventoryNodePhotos404Response{}, nil
	}
	atts, err := s.attachments.ListForEntity(ctx, t.ID, attachments.EntityInventoryNode, req.Id)
	if err != nil {
		return nil, err
	}
	out := make(ListInventoryNodePhotos200JSONResponse, 0, len(atts))
	for _, a := range atts {
		out = append(out, attachmentToInventoryPhoto(a))
	}
	return out, nil
}

func (s *Server) ListAdminInventoryNodePhotos(ctx context.Context, req ListAdminInventoryNodePhotosRequestObject) (ListAdminInventoryNodePhotosResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, e := q.GetInventoryNode(ctx, req.Id)
		return e
	}); err != nil {
		return ListAdminInventoryNodePhotos404Response{}, nil
	}
	var (
		atts []attachments.Attachment
		err  error
	)
	if req.Params.Archived != nil && *req.Params.Archived {
		atts, err = s.attachments.ListArchivedForEntity(ctx, tid, attachments.EntityInventoryNode, req.Id)
	} else {
		atts, err = s.attachments.ListForEntity(ctx, tid, attachments.EntityInventoryNode, req.Id)
	}
	if err != nil {
		return nil, err
	}
	out := make(ListAdminInventoryNodePhotos200JSONResponse, 0, len(atts))
	for _, a := range atts {
		out = append(out, attachmentToInventoryPhoto(a))
	}
	return out, nil
}

func (s *Server) UpdateInventoryPhoto(ctx context.Context, req UpdateInventoryPhotoRequestObject) (UpdateInventoryPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return UpdateInventoryPhoto404Response{}, nil
	}
	if req.Body == nil {
		return UpdateInventoryPhoto400JSONResponse(msgNoBody), nil
	}
	var scope *string
	if req.Body.Scope != nil {
		sc := string(*req.Body.Scope)
		scope = &sc
	}
	a, err := s.attachments.UpdateMeta(ctx, tid, req.PhotoId, scope, req.Body.Caption)
	if errors.Is(err, attachments.ErrNotFound) {
		return UpdateInventoryPhoto404Response{}, nil
	}
	if errors.Is(err, attachments.ErrInvalidScope) {
		return UpdateInventoryPhoto400JSONResponse{Message: err.Error(), Field: fieldPtr("scope")}, nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateInventoryPhoto200JSONResponse(attachmentToInventoryPhoto(a)), nil
}

func (s *Server) recordInventoryAttachmentFeed(ctx context.Context, q *gen.Queries, tid uuid.UUID, action string, a attachments.Attachment, verb string) error {
	actor := inventoryActor(ctx)
	nodeName := "a location"
	link := "/admin/inventory"
	if a.EntityType == attachments.EntityInventoryNode {
		if node, err := q.GetInventoryNode(ctx, a.EntityID); err == nil {
			if node.Name != "" {
				nodeName = node.Name
			}
			link = "/admin/inventory/" + node.RootID.String()
		}
	}
	detail := map[string]any{
		"photoId":    a.ID.String(),
		"entityType": a.EntityType,
		"entityId":   a.EntityID.String(),
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	var actorUserID, actorIdentID pgtype.UUID
	if actor.UserID != nil && *actor.UserID != uuid.Nil {
		actorUserID = pgtype.UUID{Bytes: *actor.UserID, Valid: true}
	}
	if actor.IdentityID != nil && *actor.IdentityID != uuid.Nil {
		actorIdentID = pgtype.UUID{Bytes: *actor.IdentityID, Valid: true}
	}
	if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
		TenantID:        tid,
		ActorUserID:     actorUserID,
		ActorIdentityID: actorIdentID,
		ActorEmail:      actor.Email,
		Action:          action,
		Detail:          b,
	}); err != nil {
		return err
	}
	return feed.RecordActing(ctx, q, tid, feed.Event{
		Kind:   "setup.inventory",
		Link:   link,
		Detail: map[string]any{"action": action, "photoId": a.ID.String(), "entityId": a.EntityID.String()},
	}, func(actorName string) string {
		return actorName + " " + verb + " a photo on " + nodeName
	})
}

func (s *Server) DeleteInventoryPhoto(ctx context.Context, req DeleteInventoryPhotoRequestObject) (DeleteInventoryPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return DeleteInventoryPhoto404Response{}, nil
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		att, e := s.attachments.DeleteTx(ctx, q, req.PhotoId)
		if e != nil {
			return e
		}
		return s.recordInventoryAttachmentFeed(ctx, q, tid, "inventory.photo.delete", att, "removed")
	})
	if errors.Is(err, attachments.ErrNotFound) {
		return DeleteInventoryPhoto404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return DeleteInventoryPhoto204Response{}, nil
}

func (s *Server) RestoreInventoryPhoto(ctx context.Context, req RestoreInventoryPhotoRequestObject) (RestoreInventoryPhotoResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return RestoreInventoryPhoto404Response{}, nil
	}
	var att attachments.Attachment
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		att, e = s.attachments.RestoreTx(ctx, q, req.PhotoId)
		if e != nil {
			return e
		}
		return s.recordInventoryAttachmentFeed(ctx, q, tid, "inventory.photo.restore", att, "restored")
	})
	if errors.Is(err, attachments.ErrNotFound) {
		return RestoreInventoryPhoto404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return RestoreInventoryPhoto200JSONResponse(attachmentToInventoryPhoto(att)), nil
}

func (s *Server) handleUploadInventoryNodePhoto(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tid, ok := adminTenant(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	nodeID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid inventory node id.", "id")
		return
	}
	// Verify node belongs to this tenant.
	var nodeExists bool
	_ = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		_, e := q.GetInventoryNode(ctx, nodeID)
		nodeExists = e == nil
		return nil
	})
	if !nodeExists {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, attachments.MaxImageBytes+1<<20)
	if err := r.ParseMultipartForm(attachments.MaxImageBytes); err != nil { // #nosec G120 -- MaxBytesReader caps the entire multipart body above.
		writeJSONError(w, http.StatusBadRequest, "Upload a photo up to 20 MB.", "file")
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Choose a photo file to upload.", "file")
		return
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, attachments.MaxImageBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Could not read photo file.", "file")
		return
	}
	scope := r.FormValue("scope")
	caption := r.FormValue("caption")
	actor := inventoryActor(ctx)
	var actorID uuid.UUID
	if actor.IdentityID != nil {
		actorID = *actor.IdentityID
	}
	att, err := s.attachments.UploadImage(ctx, tid, attachments.EntityInventoryNode, nodeID, scope, caption, actorID, raw)
	if errors.Is(err, attachments.ErrInvalidScope) {
		writeJSONError(w, http.StatusBadRequest, err.Error(), "scope")
		return
	}
	if errors.Is(err, attachments.ErrInvalidImage) {
		writeJSONError(w, http.StatusBadRequest, err.Error(), "file")
		return
	}
	if err != nil {
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(attachmentToInventoryPhoto(att))
}

func (s *Server) handleGetInventoryPhotoImage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	photoID, err := uuid.Parse(chi.URLParam(r, "photoId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	thumb := r.URL.Query().Get("size") == "thumb"
	b, ct, err := s.attachments.GetImage(ctx, t.ID, photoID, thumb)
	if errors.Is(err, attachments.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(b) // #nosec G705 -- UploadImage detects JPEG, PNG or WebP and securityHeaders sets nosniff.
}

func (s *Server) handleGetAdminInventoryPhotoImage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tid, ok := adminTenant(ctx)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	photoID, err := uuid.Parse(chi.URLParam(r, "photoId"))
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	thumb := r.URL.Query().Get("size") == "thumb"
	var b []byte
	var ct string
	if r.URL.Query().Get("archived") == "true" {
		b, ct, err = s.attachments.GetArchivedImage(ctx, tid, photoID, thumb)
	} else {
		b, ct, err = s.attachments.GetImage(ctx, tid, photoID, thumb)
	}
	if errors.Is(err, attachments.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(b) // #nosec G705 -- Archived images use the same detected raster types and nosniff header.
}

func writeJSONError(w http.ResponseWriter, status int, msg, field string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorResponse{Message: msg, Field: &field})
}
