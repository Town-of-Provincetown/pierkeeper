package api

import (
	"context"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inbox"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The inbox: every conversation a person has with the municipality (/me), or every resident
// conversation here (/admin). A read model over the application threads, the vessel threads
// and the announcements (internal/inbox).

func conversationToAPI(c inbox.Conversation) Conversation {
	out := Conversation{
		Kind: ConversationKind(c.Kind), Id: c.ID, Title: c.Title, LastAt: c.LastAt.UTC(),
		LastSnippet: c.LastSnippet, LastFromRole: ConversationLastFromRole(c.LastFromRole),
		LastFromName: c.LastFromName, Unread: c.Unread, NeedsReply: c.NeedsReply, Link: c.Link,
		VesselId: c.VesselID, ApplicationId: c.ApplicationID, CounterpartUserId: c.CounterpartUserID,
	}
	if c.VesselName != "" {
		out.VesselName = new(c.VesselName)
	}
	if c.PermitNumber != "" {
		out.PermitNumber = new(c.PermitNumber)
	}
	if c.CounterpartName != "" {
		out.CounterpartName = new(c.CounterpartName)
	}
	return out
}

func inboxPageToAPI(p inbox.Page) InboxPage {
	out := InboxPage{Items: make([]Conversation, 0, len(p.Items))}
	for _, c := range p.Items {
		out.Items = append(out.Items, conversationToAPI(c))
	}
	if p.NextBefore != "" {
		out.NextBefore = new(p.NextBefore)
	}
	return out
}

func (s *Server) ListMyInbox(ctx context.Context, req ListMyInboxRequestObject) (ListMyInboxResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return ListMyInbox404Response{}, nil
	}
	if !okI {
		return ListMyInbox401Response{}, nil
	}
	p := req.Params
	f := inbox.Filter{
		Vessel: p.Vessel, Application: p.Application,
		UnreadOnly: p.Unread != nil && *p.Unread, Q: strOrEmpty(p.Q), Before: strOrEmpty(p.Before), Limit: p.Limit,
	}
	if p.Kind != nil {
		f.Kind = string(*p.Kind)
	}
	// A visitor with no membership here has no conversation here: uuid.Nil matches no row
	// (the filters are still checked).
	member := uuid.Nil
	if id.HasTownRecord() {
		member = id.MembershipID
	}
	page, err := s.inbox.ForMember(ctx, t.ID, member, f)
	if fe, ok := inbox.AsError(err); ok {
		return ListMyInbox400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if err != nil {
		return nil, err
	}
	return ListMyInbox200JSONResponse(inboxPageToAPI(page)), nil
}

func (s *Server) GetMyInboxCount(ctx context.Context, _ GetMyInboxCountRequestObject) (GetMyInboxCountResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return GetMyInboxCount404Response{}, nil
	}
	if !okI {
		return GetMyInboxCount401Response{}, nil
	}
	if !id.HasTownRecord() {
		return GetMyInboxCount200JSONResponse{}, nil
	}
	n, err := s.inbox.UnreadForMember(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	return GetMyInboxCount200JSONResponse{Unread: n.Unread, Capped: n.Capped}, nil
}

// adminMember is the admin's membership here; nil for a platform super-admin with none.
func adminMember(id *auth.Identity) *uuid.UUID {
	if id.MembershipID == uuid.Nil {
		return nil
	}
	m := id.MembershipID
	return &m
}

func (s *Server) ListAdminInbox(ctx context.Context, req ListAdminInboxRequestObject) (ListAdminInboxResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return ListAdminInbox404Response{}, nil
	case 401:
		return ListAdminInbox401Response{}, nil
	case 403:
		return ListAdminInbox403Response{}, nil
	}
	p := req.Params
	f := inbox.Filter{
		Person: p.Person, Vessel: p.Vessel,
		UnreadOnly: p.Unread != nil && *p.Unread, Q: strOrEmpty(p.Q), Before: strOrEmpty(p.Before), Limit: p.Limit,
	}
	if p.Kind != nil {
		f.Kind = string(*p.Kind)
	}
	page, err := s.inbox.ForAdmin(ctx, tid, adminMember(id), f)
	if fe, ok := inbox.AsError(err); ok {
		return ListAdminInbox400JSONResponse{Message: fe.Message, Field: fieldPtr(fe.Field)}, nil
	}
	if err != nil {
		return nil, err
	}
	return ListAdminInbox200JSONResponse(inboxPageToAPI(page)), nil
}

func (s *Server) GetAdminInboxCount(ctx context.Context, _ GetAdminInboxCountRequestObject) (GetAdminInboxCountResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return GetAdminInboxCount404Response{}, nil
	case 401:
		return GetAdminInboxCount401Response{}, nil
	case 403:
		return GetAdminInboxCount403Response{}, nil
	}
	n, err := s.inbox.UnreadForAdmin(ctx, tid, adminMember(id))
	if err != nil {
		return nil, err
	}
	return GetAdminInboxCount200JSONResponse{Unread: n.Unread, Capped: n.Capped}, nil
}
