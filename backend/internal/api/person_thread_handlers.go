package api

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func personMessageToAPI(m messaging.ThreadMessage) PersonMessage {
	return PersonMessage{
		Id:           m.ID,
		AuthorRole:   PersonMessageAuthorRole(m.AuthorRole),
		AuthorUserId: m.AuthorUserID,
		AuthorName:   m.AuthorName,
		Body:         m.Body,
		AsksReply:    m.AsksReply,
		CreatedAt:    m.CreatedAt.UTC(),
		Unread:       m.Unread,
	}
}

func personThreadToAPI(th messaging.PersonThread, allowsMessaging bool) PersonThread {
	msgs := make([]PersonMessage, 0, len(th.Messages))
	for _, m := range th.Messages {
		msgs = append(msgs, personMessageToAPI(m))
	}
	canSend := th.CanSend && allowsMessaging
	var reason *string
	if !allowsMessaging {
		r := "Messaging is not enabled for this Authority."
		reason = &r
	} else if th.CannotSendReason != "" {
		r := th.CannotSendReason
		reason = &r
	}
	var uid *uuid.UUID
	if th.UserID != uuid.Nil {
		u := th.UserID
		uid = &u
	}
	var email *string
	if th.PersonEmail != "" {
		e := th.PersonEmail
		email = &e
	}
	return PersonThread{
		Id:               th.ID,
		UserId:           uid,
		PersonName:       th.PersonName,
		PersonEmail:      email,
		AwaitingPerson:   th.AwaitingPerson,
		ReadAt:           th.ReadAt,
		CanSend:          canSend,
		CannotSendReason: reason,
		Messages:         msgs,
	}
}

func (s *Server) GetMyOfficeThread(ctx context.Context, _ GetMyOfficeThreadRequestObject) (GetMyOfficeThreadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return GetMyOfficeThread404Response{}, nil
	}
	if !okI {
		return GetMyOfficeThread401Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	if !id.HasTownRecord() {
		// Authenticated resident with no town record yet: return an empty thread ready for first send.
		th := messaging.PersonThread{
			PersonName: id.DisplayName,
			CanSend:    true,
			Messages:   []messaging.ThreadMessage{},
		}
		return GetMyOfficeThread200JSONResponse(personThreadToAPI(th, t.AllowsMessaging())), nil
	}
	th, err := s.messaging.PersonThreadForPerson(ctx, t.ID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	// Do not expose staff/person email metadata redundantly if empty; resident sees their own name.
	th.PersonEmail = ""
	return GetMyOfficeThread200JSONResponse(personThreadToAPI(th, t.AllowsMessaging())), nil
}

func (s *Server) SendMyOfficeMessage(ctx context.Context, req SendMyOfficeMessageRequestObject) (SendMyOfficeMessageResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return SendMyOfficeMessage404Response{}, nil
	}
	if !okI {
		return SendMyOfficeMessage401Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	if !t.AllowsMessaging() {
		return SendMyOfficeMessage403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return SendMyOfficeMessage400JSONResponse(apiError("Send the message as JSON.", "body")), nil
	}
	var realID *uuid.UUID
	if rid := id.RealIdentityID(); rid != uuid.Nil {
		realID = &rid
	}
	var (
		m   messaging.ThreadMessage
		err error
	)
	if id.HasTownRecord() {
		m, err = s.messaging.ReplyPersonMessageFromPerson(ctx, t.ID, id.MembershipID, realID, req.Body.Body)
	} else {
		m, err = s.messaging.ReplyPersonMessageFromIdentity(ctx, t.ID, id.IdentityID, realID, req.Body.Body)
	}
	if err != nil {
		switch {
		case errors.Is(err, messaging.ErrThreadMessageEmpty), errors.Is(err, messaging.ErrThreadMessageTooLong):
			return SendMyOfficeMessage400JSONResponse(apiError(err.Error(), "body")), nil
		case errors.Is(err, messaging.ErrThreadRecipientBlocked):
			return SendMyOfficeMessage409JSONResponse(apiError(err.Error(), "body")), nil
		default:
			return nil, err
		}
	}
	return SendMyOfficeMessage201JSONResponse(personMessageToAPI(m)), nil
}

func (s *Server) MarkMyOfficeThreadRead(ctx context.Context, _ MarkMyOfficeThreadReadRequestObject) (MarkMyOfficeThreadReadResponseObject, error) {
	t, okT := tenancy.FromContext(ctx)
	id, okI := auth.IdentityFrom(ctx)
	if !okT {
		return MarkMyOfficeThreadRead404Response{}, nil
	}
	if !okI {
		return MarkMyOfficeThreadRead401Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	if !id.HasTownRecord() {
		return MarkMyOfficeThreadRead204Response{}, nil
	}
	if err := s.messaging.MarkPersonThreadRead(ctx, t.ID, id.MembershipID, id.MembershipID); err != nil {
		return nil, err
	}
	return MarkMyOfficeThreadRead204Response{}, nil
}

func (s *Server) GetAdminUserThread(ctx context.Context, req GetAdminUserThreadRequestObject) (GetAdminUserThreadResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return GetAdminUserThread404Response{}, nil
	case 401:
		return GetAdminUserThread401Response{}, nil
	case 403:
		return GetAdminUserThread403Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	t, _ := tenancy.FromContext(ctx)
	th, err := s.messaging.PersonThreadForAdmin(ctx, tid, adminMember(id), req.Id)
	if err != nil {
		if errors.Is(err, messaging.ErrThreadRecipientFound) {
			return GetAdminUserThread404Response{}, nil
		}
		return nil, err
	}
	return GetAdminUserThread200JSONResponse(personThreadToAPI(th, t.AllowsMessaging())), nil
}

func (s *Server) SendAdminUserMessage(ctx context.Context, req SendAdminUserMessageRequestObject) (SendAdminUserMessageResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return SendAdminUserMessage404Response{}, nil
	case 401:
		return SendAdminUserMessage401Response{}, nil
	case 403:
		return SendAdminUserMessage403JSONResponse{Message: "Admin access is required."}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	if t, okT := tenancy.FromContext(ctx); okT && !t.AllowsMessaging() {
		return SendAdminUserMessage403JSONResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}, nil
	}
	if req.Body == nil {
		return SendAdminUserMessage400JSONResponse(apiError("Send the message as JSON.", "body")), nil
	}
	asks := req.Body.AsksReply != nil && *req.Body.AsksReply
	m, err := s.messaging.SendPersonMessageFromStaff(ctx, tid, messaging.SenderFromIdentity(id), req.Id, req.Body.Body, asks)
	if err != nil {
		switch {
		case errors.Is(err, messaging.ErrThreadMessageEmpty), errors.Is(err, messaging.ErrThreadMessageTooLong):
			return SendAdminUserMessage400JSONResponse(apiError(err.Error(), "body")), nil
		case errors.Is(err, messaging.ErrThreadRecipientBlocked):
			return SendAdminUserMessage409JSONResponse(apiError(err.Error(), "body")), nil
		case errors.Is(err, messaging.ErrThreadRecipientFound):
			return SendAdminUserMessage404Response{}, nil
		default:
			return nil, err
		}
	}
	return SendAdminUserMessage201JSONResponse(personMessageToAPI(m)), nil
}

func (s *Server) MarkAdminUserThreadRead(ctx context.Context, req MarkAdminUserThreadReadRequestObject) (MarkAdminUserThreadReadResponseObject, error) {
	tid, id, st := adminChat(ctx)
	switch st {
	case 404:
		return MarkAdminUserThreadRead404Response{}, nil
	case 401:
		return MarkAdminUserThreadRead401Response{}, nil
	case 403:
		return MarkAdminUserThreadRead403Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	if m := adminMember(id); m != nil {
		if err := s.messaging.MarkPersonThreadRead(ctx, tid, *m, req.Id); err != nil {
			return nil, err
		}
	}
	return MarkAdminUserThreadRead204Response{}, nil
}
