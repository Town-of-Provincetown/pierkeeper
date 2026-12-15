package api

import (
	"context"
	"errors"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// ListMyActionItems is the personal notification bell: what the signed-in person must act on at
// this municipality. Every link is a personal URL.
func (s *Server) ListMyActionItems(ctx context.Context, _ ListMyActionItemsRequestObject) (ListMyActionItemsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return ListMyActionItems404Response{}, nil
	}
	if !okI {
		return ListMyActionItems401Response{}, nil
	}
	// A visitor with no membership here has nothing at this municipality.
	if !id.HasTownRecord() {
		return ListMyActionItems200JSONResponse{Items: []ActionItem{}, Count: 0}, nil
	}
	items, n, err := s.apps.ActionItemsForHolder(ctx, t.ID, id.MembershipID, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return ListMyActionItems200JSONResponse(actionItemsToAPI(items, n)), nil
}

// ListAdminActionItems is the admin notification bell: what the harbormaster must act on. Every
// link is an admin URL.
func (s *Server) ListAdminActionItems(ctx context.Context, _ ListAdminActionItemsRequestObject) (ListAdminActionItemsResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	items, n, err := s.apps.ActionItemsForAdmin(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	return ListAdminActionItems200JSONResponse(actionItemsToAPI(items, n)), nil
}

// MarkApplicationRead: the applicant has read their record's messages (the personal record page).
func (s *Server) MarkApplicationRead(ctx context.Context, req MarkApplicationReadRequestObject) (MarkApplicationReadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return MarkApplicationRead401Response{}, nil
	}
	if !id.HasTownRecord() {
		return MarkApplicationRead404Response{}, nil
	}
	err := s.apps.MarkRecordRead(ctx, t.ID, id.MembershipID, req.Id, true)
	if errors.Is(err, applications.ErrNotFound) {
		return MarkApplicationRead404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return MarkApplicationRead204Response{}, nil
}

// MarkApplicationReadAdmin: this admin has read the record's messages (the admin record page).
func (s *Server) MarkApplicationReadAdmin(ctx context.Context, req MarkApplicationReadAdminRequestObject) (MarkApplicationReadAdminResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT || !okI {
		return nil, errNoTenant
	}
	err := s.apps.MarkRecordRead(ctx, t.ID, id.MembershipID, req.Id, false)
	if errors.Is(err, applications.ErrNotFound) {
		return MarkApplicationReadAdmin404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return MarkApplicationReadAdmin204Response{}, nil
}

func actionItemsToAPI(items []applications.ActionItem, n int) ActionItems {
	out := ActionItems{Items: make([]ActionItem, 0, len(items)), Count: n}
	for _, a := range items {
		item := ActionItem{
			Kind: ActionItemKind(a.Kind), Title: a.Title, Detail: a.Detail, Href: a.Href, At: a.At.UTC(),
		}
		if len(a.History) > 0 {
			hist := make([]ActionItemHistoryEntry, 0, len(a.History))
			for _, h := range a.History {
				hist = append(hist, ActionItemHistoryEntry{At: h.At.UTC(), Summary: h.Summary})
			}
			item.History = &hist
		}
		out.Items = append(out.Items, item)
	}
	return out
}
