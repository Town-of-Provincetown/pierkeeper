package api

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// Vessel conversations and the vessel timeline. Owner routes (RequireTenant + RequireAuth) are
// identity-scoped through vessels.Service; admin routes (RequireAdmin) go through the
// usage-link. A message's photos are VesselPhoto rows (id + vesselId): the web builds their
// image URLs from the existing image routes (/vessels/{vesselId}/photos/{id}/image for the
// owner, /admin/vessels/… for the harbormaster).

const (
	msgOwnerBlocked  = "The owner of this vessel is blocked in this town."
	msgOwnerUnknown  = "This vessel has no known owner, so there is no one to write to."
	msgVesselRemoved = "The owner removed this vessel."
)

// chatRefusal maps a chat-service error to a status + message + field (convention #9).
// ok=false means "not a refusal: a 500".
func chatRefusal(err error) (status int, msg, field string, ok bool) {
	switch {
	case errors.Is(err, vessels.ErrPhotoDraftNotFound), errors.Is(err, vessels.ErrPhotoDraftExpired), errors.Is(err, vessels.ErrPhotoDraftConflict):
		return 400, "An attachment is no longer available. Remove it and add the photo again.", "photoDraftIds", true
	case errors.Is(err, vessels.ErrTooManyPhotos):
		return 400, "The vessel has reached its photo limit. Remove unused photos before sending more.", "photoDraftIds", true
	case errors.Is(err, vessels.ErrMessageEmpty):
		return 400, "Write a message or add a photo.", "body", true
	case errors.Is(err, vessels.ErrMessageTooLong):
		return 400, "A message can have at most 5000 characters.", "body", true
	case errors.Is(err, vessels.ErrEmailUnavailable):
		return 400, "Email is not available. Send this message in the app.", "notifyEmail", true
	case errors.Is(err, vessels.ErrMessagePhoto):
		return 400, "One of the photos cannot be sent with this message. Use photos of this vessel that you added.", "photoIds", true
	case errors.Is(err, vessels.ErrTooManyMsgPhotos):
		return 400, "Send at most 50 photos in one message.", "photoIds", true
	case errors.Is(err, vessels.ErrOwnerBlocked):
		return 409, msgOwnerBlocked, "", true
	case errors.Is(err, vessels.ErrOwnerUnknown):
		return 409, msgOwnerUnknown, "", true
	case errors.Is(err, vessels.ErrVesselRemovedOwner):
		return 409, msgVesselRemoved, "", true
	case errors.Is(err, vessels.ErrNotOwner):
		return 403, "This vessel is not yours.", "", true
	case errors.Is(err, vessels.ErrRemoved), errors.Is(err, vessels.ErrNotFound):
		return 404, "Not found.", "", true
	}
	return 0, "", "", false
}

func vesselMessageToAPI(m vessels.VesselMessage) VesselMessage {
	return VesselMessage{
		Id: m.ID, AuthorRole: VesselMessageAuthorRole(m.AuthorRole), AuthorUserId: m.AuthorUserID,
		AuthorName: m.AuthorName, Body: m.Body, AsksReply: m.AsksReply, CreatedAt: m.CreatedAt,
		Unread: m.Unread, Photos: photosToAPI(m.Photos),
		EmailRequested: m.EmailRequested, EmailStatus: (*VesselMessageEmailStatus)(m.EmailStatus),
	}
}

// vesselThreadToAPI also says whether the viewer can write now, and why not.
func vesselThreadToAPI(t vessels.VesselThread) VesselThread {
	out := VesselThread{
		Id: t.ID, VesselId: t.VesselID, VesselName: t.VesselName, OwnerMemberId: t.OwnerMemberID,
		OwnerName: t.OwnerName, RemovedAt: t.RemovedAt, AwaitingOwner: t.AwaitingOwner, ReadAt: t.ReadAt,
		Messages: make([]VesselMessage, 0, len(t.Messages)), CanSend: true,
		EmailAvailable: &t.EmailAvailable,
	}
	for _, m := range t.Messages {
		out.Messages = append(out.Messages, vesselMessageToAPI(m))
	}
	switch {
	case t.RemovedAt != nil:
		out.CanSend, out.CannotSendReason = false, new(msgVesselRemoved)
	case t.OwnerUnknown:
		out.CanSend, out.CannotSendReason = false, new(msgOwnerUnknown)
	}
	return out
}

//go:fix inline
func strp(s string) *string { return new(s) }

func timelineToAPI(es []vessels.TimelineEntry) []TimelineEntry {
	out := make([]TimelineEntry, 0, len(es))
	for _, e := range es {
		t := TimelineEntry{At: e.At, Kind: TimelineEntryKind(e.Kind)}
		switch e.Kind {
		case vessels.TimelineMessage:
			if e.Message != nil {
				m := vesselMessageToAPI(*e.Message)
				t.Message = &m
			}
		case vessels.TimelinePhotos:
			ps := photosToAPI(e.Photos)
			src := TimelineEntryPhotosSource(e.PhotosSource)
			t.Photos, t.PhotosSource = &ps, &src
			if e.UploadedBy != "" {
				t.UploadedBy = new(e.UploadedBy)
			}
		default:
			ev := TimelineEntryEvent(e.Event)
			t.Event, t.Title, t.Link = &ev, new(e.Title), new(e.Link)
			t.ApplicationId, t.PermitId = e.ApplicationID, e.PermitID
			t.TypeName, t.Reference = new(e.TypeName), new(e.Reference)
			if e.PermitNumber != "" {
				t.PermitNumber = new(e.PermitNumber)
			}
		}
		out = append(out, t)
	}
	return out
}

func idsOf(p *[]uuid.UUID) []uuid.UUID {
	if p == nil {
		return nil
	}
	return *p
}

// staffViewer is the admin as a chat viewer: their membership here, or none (a platform
// super-admin with no membership has no read state).
func staffViewer(id *auth.Identity) vessels.ChatViewer {
	if id.MembershipID == uuid.Nil {
		return vessels.ChatStaff(nil)
	}
	m := id.MembershipID
	return vessels.ChatStaff(&m)
}

// ---- owner ----

func (s *Server) GetVesselThread(ctx context.Context, req GetVesselThreadRequestObject) (GetVesselThreadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return GetVesselThread404Response{}, nil
	}
	if !okI {
		return GetVesselThread401Response{}, nil
	}
	th, err := s.vessels.Thread(ctx, t.ID, vessels.ChatOwner(id.IdentityID), req.Id)
	if err != nil {
		st, _, _, ok := chatRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 403:
			return GetVesselThread403Response{}, nil
		default:
			return GetVesselThread404Response{}, nil
		}
	}
	return GetVesselThread200JSONResponse(vesselThreadToAPI(th)), nil
}

func (s *Server) ReplyToVesselThread(ctx context.Context, req ReplyToVesselThreadRequestObject) (ReplyToVesselThreadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return ReplyToVesselThread404Response{}, nil
	}
	if !okI {
		return ReplyToVesselThread401Response{}, nil
	}
	if !t.AllowsMessaging() {
		return ReplyToVesselThread403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return ReplyToVesselThread400JSONResponse(apiError("Send the message as JSON.", "body")), nil
	}
	m, err := s.vessels.ReplyFromOwnerWithDraftsAndUploader(ctx, t.ID, id.IdentityID, id.RealIdentityID(), req.Id, strOrEmpty(req.Body.Body), idsOf(req.Body.PhotoIds), idsOf(req.Body.PhotoDraftIds))
	if err != nil {
		st, msg, field, ok := chatRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 400:
			return ReplyToVesselThread400JSONResponse(apiError(msg, field)), nil
		case st == 403:
			return ReplyToVesselThread403JSONResponse{Message: "You do not own this vessel."}, nil
		case st == 409:
			return ReplyToVesselThread409JSONResponse(apiError(msg, field)), nil
		default:
			return ReplyToVesselThread404Response{}, nil
		}
	}
	return ReplyToVesselThread201JSONResponse(vesselMessageToAPI(m)), nil
}

func (s *Server) MarkVesselThreadRead(ctx context.Context, req MarkVesselThreadReadRequestObject) (MarkVesselThreadReadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return MarkVesselThreadRead404Response{}, nil
	}
	if !okI {
		return MarkVesselThreadRead401Response{}, nil
	}
	if err := s.vessels.MarkRead(ctx, t.ID, vessels.ChatOwner(id.IdentityID), req.Id); err != nil {
		st, _, _, ok := chatRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 403:
			return MarkVesselThreadRead403Response{}, nil
		default:
			return MarkVesselThreadRead404Response{}, nil
		}
	}
	return MarkVesselThreadRead204Response{}, nil
}

func (s *Server) GetVesselTimeline(ctx context.Context, req GetVesselTimelineRequestObject) (GetVesselTimelineResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return GetVesselTimeline404Response{}, nil
	}
	if !okI {
		return GetVesselTimeline401Response{}, nil
	}
	es, err := s.vessels.Timeline(ctx, t.ID, vessels.ChatOwner(id.IdentityID), req.Id)
	if err != nil {
		st, _, _, ok := chatRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 403:
			return GetVesselTimeline403Response{}, nil
		default:
			return GetVesselTimeline404Response{}, nil
		}
	}
	return GetVesselTimeline200JSONResponse(timelineToAPI(es)), nil
}

// ---- harbormaster (RequireAdmin; the usage-link is checked in the service) ----

// adminChat resolves the tenant and the admin; ok=false → 404 (apex) or 403.
func adminChat(ctx context.Context) (uuid.UUID, *auth.Identity, int) {
	t, okT := tenancy.FromContext(ctx)
	if !okT {
		return uuid.Nil, nil, 404
	}
	id, okI := auth.IdentityFrom(ctx)
	if !okI {
		return uuid.Nil, nil, 401
	}
	if !id.IsAdminHere() || id.TenantID != t.ID {
		return uuid.Nil, nil, 403
	}
	return t.ID, id, 0
}

func (s *Server) GetAdminVesselThread(ctx context.Context, req GetAdminVesselThreadRequestObject) (GetAdminVesselThreadResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return GetAdminVesselThread404Response{}, nil
	case 401:
		return GetAdminVesselThread401Response{}, nil
	case 403:
		return GetAdminVesselThread403Response{}, nil
	}
	th, err := s.vessels.Thread(ctx, tid, staffViewer(id), req.Id)
	if err != nil {
		if _, _, _, ok := chatRefusal(err); ok {
			return GetAdminVesselThread404Response{}, nil
		}
		return nil, err
	}
	return GetAdminVesselThread200JSONResponse(vesselThreadToAPI(th)), nil
}

func (s *Server) SendAdminVesselMessage(ctx context.Context, req SendAdminVesselMessageRequestObject) (SendAdminVesselMessageResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return SendAdminVesselMessage404Response{}, nil
	case 401:
		return SendAdminVesselMessage401Response{}, nil
	case 403:
		return SendAdminVesselMessage403JSONResponse{Message: "Admin access is required."}, nil
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsMessaging() {
		return SendAdminVesselMessage403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return SendAdminVesselMessage400JSONResponse(apiError("Send the message as JSON.", "body")), nil
	}
	asks := req.Body.AsksReply != nil && *req.Body.AsksReply
	m, err := s.vessels.SendFromStaffWithDrafts(ctx, tid, vesselActor(id), req.Id, strOrEmpty(req.Body.Body), idsOf(req.Body.PhotoIds), asks, req.Body.NotifyEmail, id.RealIdentityID(), idsOf(req.Body.PhotoDraftIds))
	if err != nil {
		st, msg, field, ok := chatRefusal(err)
		switch {
		case !ok:
			return nil, err
		case st == 400:
			return SendAdminVesselMessage400JSONResponse(apiError(msg, field)), nil
		case st == 409:
			return SendAdminVesselMessage409JSONResponse(apiError(msg, field)), nil
		default:
			return SendAdminVesselMessage404Response{}, nil
		}
	}
	return SendAdminVesselMessage201JSONResponse(vesselMessageToAPI(m)), nil
}

func (s *Server) MarkAdminVesselThreadRead(ctx context.Context, req MarkAdminVesselThreadReadRequestObject) (MarkAdminVesselThreadReadResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return MarkAdminVesselThreadRead404Response{}, nil
	case 401:
		return MarkAdminVesselThreadRead401Response{}, nil
	case 403:
		return MarkAdminVesselThreadRead403Response{}, nil
	}
	if err := s.vessels.MarkRead(ctx, tid, staffViewer(id), req.Id); err != nil {
		if _, _, _, ok := chatRefusal(err); ok {
			return MarkAdminVesselThreadRead404Response{}, nil
		}
		return nil, err
	}
	return MarkAdminVesselThreadRead204Response{}, nil
}

func (s *Server) GetAdminVesselTimeline(ctx context.Context, req GetAdminVesselTimelineRequestObject) (GetAdminVesselTimelineResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return GetAdminVesselTimeline404Response{}, nil
	case 401:
		return GetAdminVesselTimeline401Response{}, nil
	case 403:
		return GetAdminVesselTimeline403Response{}, nil
	}
	es, err := s.vessels.Timeline(ctx, tid, staffViewer(id), req.Id)
	if err != nil {
		if _, _, _, ok := chatRefusal(err); ok {
			return GetAdminVesselTimeline404Response{}, nil
		}
		return nil, err
	}
	return GetAdminVesselTimeline200JSONResponse(timelineToAPI(es)), nil
}
