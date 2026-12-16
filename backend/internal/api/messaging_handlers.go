package api

import (
	"context"
	"errors"
	"slices"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

var errMessagingOff = errors.New("messaging service not configured")

// audienceFromAPI converts the contract's Audience to the service's.
func audienceFromAPI(a Audience) messaging.Audience {
	out := messaging.Audience{
		Everyone:  a.Everyone != nil && *a.Everyone,
		OwesMoney: a.OwesMoney != nil && *a.OwesMoney,
		HasVessel: a.HasVessel != nil && *a.HasVessel,
	}
	if a.PermitTypeIds != nil {
		out.PermitTypeIDs = *a.PermitTypeIds
	}
	if a.UserIds != nil {
		out.UserIDs = *a.UserIds
	}
	if a.HolderStatuses != nil {
		for _, v := range *a.HolderStatuses {
			out.HolderStatuses = append(out.HolderStatuses, string(v))
		}
	}
	if a.ApplicantStatuses != nil {
		for _, v := range *a.ApplicantStatuses {
			out.ApplicantStatuses = append(out.ApplicantStatuses, string(v))
		}
	}
	if a.Roles != nil {
		for _, v := range *a.Roles {
			out.Roles = append(out.Roles, string(v))
		}
	}
	if a.RecordKind != nil {
		out.RecordKind = string(*a.RecordKind)
	}
	if a.SelectedIds != nil {
		out.SelectedIDs = *a.SelectedIds
	}
	return out
}

func audienceToAPI(a messaging.Audience) Audience {
	out := Audience{}
	t := true
	if a.Everyone {
		out.Everyone = &t
	}
	if a.OwesMoney {
		out.OwesMoney = &t
	}
	if a.HasVessel {
		out.HasVessel = &t
	}
	if len(a.PermitTypeIDs) > 0 {
		v := a.PermitTypeIDs
		out.PermitTypeIds = &v
	}
	if len(a.UserIDs) > 0 {
		v := a.UserIDs
		out.UserIds = &v
	}
	if len(a.HolderStatuses) > 0 {
		v := make([]AudienceHolderStatuses, 0, len(a.HolderStatuses))
		for _, s := range a.HolderStatuses {
			v = append(v, AudienceHolderStatuses(s))
		}
		out.HolderStatuses = &v
	}
	if len(a.ApplicantStatuses) > 0 {
		v := make([]AudienceApplicantStatuses, 0, len(a.ApplicantStatuses))
		for _, s := range a.ApplicantStatuses {
			v = append(v, AudienceApplicantStatuses(s))
		}
		out.ApplicantStatuses = &v
	}
	if len(a.Roles) > 0 {
		v := make([]AudienceRoles, 0, len(a.Roles))
		for _, s := range a.Roles {
			v = append(v, AudienceRoles(s))
		}
		out.Roles = &v
	}
	if a.RecordKind != "" {
		rk := RecordKind(a.RecordKind)
		out.RecordKind = &rk
	}
	if len(a.SelectedIDs) > 0 {
		v := a.SelectedIDs
		out.SelectedIds = &v
	}
	return out
}

// audienceRefusal maps an audience/input error to an ErrorResponse (nil when it is not one).
func audienceRefusal(err error) *ErrorResponse {
	var ae *messaging.AudienceError
	var ie *messaging.InputError
	switch {
	case errors.Is(err, messaging.ErrNoAudience):
		return &ErrorResponse{Message: "Choose who receives the message: everyone, a group, or people by name.", Field: fieldPtr("audience")}
	case errors.Is(err, messaging.ErrNoRecipients):
		return &ErrorResponse{Message: "Nobody matches the people you chose. Change the filters and try again.", Field: fieldPtr("audience")}
	case errors.As(err, &ae):
		return &ErrorResponse{Message: ae.Message, Field: fieldPtr(ae.Field)}
	case errors.As(err, &ie):
		return &ErrorResponse{Message: ie.Message, Field: fieldPtr(ie.Field)}
	}
	return nil
}

func broadcastToAPI(b messaging.Broadcast) Broadcast {
	return Broadcast{
		Id: b.ID, SenderEmail: b.SenderEmail, Subject: b.Subject, Body: b.Body, Channels: b.Channels,
		AudienceSummary: b.AudienceSummary, RecipientCount: b.RecipientCount, CreatedAt: b.CreatedAt,
		Pending: b.Pending, Sent: b.Sent, Failed: b.Failed, Skipped: b.Skipped,
	}
}

func (s *Server) ListMessageChannels(ctx context.Context, _ ListMessageChannelsRequestObject) (ListMessageChannelsResponseObject, error) {
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	out := ListMessageChannels200JSONResponse{}
	for _, c := range s.messaging.Channels() {
		out = append(out, MessageChannel{Key: MessageChannelKey(c.Key), Label: c.Label, Available: c.Available, Description: c.Description})
	}
	return out, nil
}

// authorizeMessageSender verifies authentication, resolved town context, messages.send
// permission, and the municipality's messaging feature flag. A platform Superuser holds
// standing town-admin access in any resolved town without needing a local town record.
func authorizeMessageSender(ctx context.Context) (*tenancy.Tenant, *auth.Identity, int, *ErrorResponse) {
	id, okI := auth.IdentityFrom(ctx)
	if !okI {
		return nil, nil, 401, nil
	}
	t, okT := tenancy.FromContext(ctx)
	if !okT || t == nil {
		return nil, nil, 400, &ErrorResponse{Message: "Open this page on the municipality's own site."}
	}
	allowed := false
	if id.IsPlatformAdmin && !id.IsImpersonating() {
		allowed = true
	} else if id.IsAdminHere() && id.Can(auth.PermissionSendMessages) && id.TenantID == t.ID {
		allowed = true
	}
	if !allowed {
		return nil, nil, 403, &ErrorResponse{Message: "You do not have permission to send messages."}
	}
	if !t.AllowsMessaging() {
		return nil, nil, 403, &ErrorResponse{Message: "Messaging is not enabled for this Authority.", Field: fieldPtr("messaging")}
	}
	return t, id, 0, nil
}

func (s *Server) PreviewMessageAudience(ctx context.Context, req PreviewMessageAudienceRequestObject) (PreviewMessageAudienceResponseObject, error) {
	t, _, status, refusal := authorizeMessageSender(ctx)
	switch status {
	case 401:
		return PreviewMessageAudience401Response{}, nil
	case 403:
		return PreviewMessageAudience403JSONResponse(*refusal), nil
	case 400:
		return PreviewMessageAudience400JSONResponse(*refusal), nil
	}
	if req.Body == nil {
		return PreviewMessageAudience400JSONResponse{Message: "Choose who receives the message.", Field: fieldPtr("audience")}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	p, err := s.messaging.PreviewAudience(ctx, t.ID, audienceFromAPI(req.Body.Audience))
	if r := audienceRefusal(err); r != nil {
		return PreviewMessageAudience400JSONResponse(*r), nil
	}
	if err != nil {
		return nil, err
	}
	withEmail := p.WithEmail
	withInApp := p.WithInApp
	emailOnlyCount := p.EmailOnlyCount
	selectedCount := p.SelectedCount
	exclusions := AudienceExclusions{
		UnknownHolder:  p.Exclusions.UnknownHolder,
		Blocked:        p.Exclusions.Blocked,
		MissingContact: p.Exclusions.MissingContact,
		Unavailable:    p.Exclusions.Unavailable,
		Total:          p.Exclusions.Total(),
	}
	audAPI := audienceToAPI(p.Audience)
	fp := p.ResolvedFingerprint
	out := PreviewMessageAudience200JSONResponse{
		Count:               p.Count,
		WithPhone:           p.WithPhone,
		WithEmail:           &withEmail,
		WithInApp:           &withInApp,
		EmailOnlyCount:      &emailOnlyCount,
		SelectedCount:       &selectedCount,
		Exclusions:          &exclusions,
		Audience:            &audAPI,
		ResolvedFingerprint: &fp,
		Summary:             p.Summary,
		Sample:              make([]AudienceRecipient, 0, len(p.Sample)),
	}
	for _, r := range p.Sample {
		emailOnly := r.Unclaimed && r.Email != ""
		hasEmail := r.Email != ""
		canInApp := !r.Unclaimed
		out.Sample = append(out.Sample, AudienceRecipient{
			UserId:    r.UserID,
			Email:     r.Email,
			Name:      r.Name,
			HasPhone:  !r.Unclaimed && r.Phone != "",
			EmailOnly: &emailOnly,
			HasEmail:  &hasEmail,
			CanInApp:  &canInApp,
		})
	}
	return out, nil
}

func (s *Server) SendBroadcast(ctx context.Context, req SendBroadcastRequestObject) (SendBroadcastResponseObject, error) {
	t, id, status, refusal := authorizeMessageSender(ctx)
	switch status {
	case 401:
		return SendBroadcast401Response{}, nil
	case 403:
		return SendBroadcast403JSONResponse(*refusal), nil
	case 400:
		return SendBroadcast400JSONResponse(*refusal), nil
	}
	if req.Body == nil {
		return SendBroadcast400JSONResponse{Message: "Write the message and choose who receives it.", Field: fieldPtr("audience")}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	chans := make([]string, 0, len(req.Body.Channels))
	for _, c := range req.Body.Channels {
		chans = append(chans, string(c))
	}
	var expectedFP string
	if req.Body.ExpectedFingerprint != nil {
		expectedFP = *req.Body.ExpectedFingerprint
	}
	b, err := s.messaging.Send(ctx, t.ID, id, messaging.SendInput{
		Subject:             req.Body.Subject,
		Body:                req.Body.Body,
		Channels:            chans,
		Audience:            audienceFromAPI(req.Body.Audience),
		ExpectedFingerprint: expectedFP,
	})
	if errors.Is(err, messaging.ErrStaleAudience) {
		return SendBroadcast409JSONResponse{
			Message: "The recipients changed since you previewed this message. Review the updated count before sending.",
			Field:   fieldPtr("audience"),
		}, nil
	}
	if r := audienceRefusal(err); r != nil {
		return SendBroadcast400JSONResponse(*r), nil
	}
	if err != nil {
		return nil, err
	}
	return SendBroadcast202JSONResponse(broadcastToAPI(b)), nil
}

func (s *Server) ListBroadcasts(ctx context.Context, _ ListBroadcastsRequestObject) (ListBroadcastsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return ListBroadcasts200JSONResponse{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	rows, err := s.messaging.List(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := ListBroadcasts200JSONResponse{}
	for _, b := range rows {
		out = append(out, broadcastToAPI(b))
	}
	return out, nil
}

func (s *Server) GetBroadcast(ctx context.Context, req GetBroadcastRequestObject) (GetBroadcastResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return GetBroadcast404Response{}, nil
	}
	if s.messaging == nil {
		return nil, errMessagingOff
	}
	d, err := s.messaging.Get(ctx, tid, req.Id)
	if errors.Is(err, messaging.ErrBroadcastFound) {
		return GetBroadcast404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	b := broadcastToAPI(d.Broadcast)
	out := GetBroadcast200JSONResponse{
		Audience: audienceToAPI(d.Audience), AudienceSummary: b.AudienceSummary, Body: b.Body, Channels: b.Channels,
		CreatedAt: b.CreatedAt, Failed: b.Failed, Id: b.Id, Pending: b.Pending, RecipientCount: b.RecipientCount,
		SenderEmail: b.SenderEmail, Sent: b.Sent, Skipped: b.Skipped, Subject: b.Subject,
		Recipients: make([]BroadcastRecipient, 0, len(d.Recipients)),
	}
	for _, r := range d.Recipients {
		rec := BroadcastRecipient{UserId: r.UserID, Email: r.Email, Name: r.Name, ReadAt: r.ReadAt, Deliveries: []BroadcastDelivery{}}
		for _, dl := range r.Deliveries {
			rec.Deliveries = append(rec.Deliveries, BroadcastDelivery{
				Channel: dl.Channel, Status: BroadcastDeliveryStatus(dl.Status), Detail: dl.Detail, At: dl.At,
				DeliveredAt: dl.Delivered, OpenedAt: dl.Opened, BouncedAt: dl.Bounced,
			})
		}
		out.Recipients = append(out.Recipients, rec)
	}
	return out, nil
}

func (s *Server) ListMyMessages(ctx context.Context, _ ListMyMessagesRequestObject) (ListMyMessagesResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListMyMessages401Response{}, nil
	}
	if !id.HasTownRecord() || s.messaging == nil {
		return ListMyMessages200JSONResponse{}, nil
	}
	rows, err := s.messaging.Inbox(ctx, id.TenantID, id.MembershipID)
	if err != nil {
		return nil, err
	}
	out := ListMyMessages200JSONResponse{}
	for _, m := range rows {
		out = append(out, InboxMessage{Id: m.ID, Subject: m.Subject, Body: m.Body, CreatedAt: m.CreatedAt, ReadAt: m.ReadAt})
	}
	return out, nil
}

func (s *Server) MarkMyMessageRead(ctx context.Context, req MarkMyMessageReadRequestObject) (MarkMyMessageReadResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return MarkMyMessageRead401Response{}, nil
	}
	if !id.HasTownRecord() || s.messaging == nil {
		return MarkMyMessageRead404Response{}, nil
	}
	err := s.messaging.MarkRead(ctx, id.TenantID, id.MembershipID, req.Id)
	if errors.Is(err, messaging.ErrBroadcastFound) {
		return MarkMyMessageRead404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return MarkMyMessageRead204Response{}, nil
}

// memberPermissionsToAPI lists the catalog with what the member holds and what the viewer may
// change: only a permission the viewer holds, and only on an admin member.
func memberPermissionsToAPI(viewer *auth.Identity, role string, granted []string) MemberPermissions {
	out := MemberPermissions{Role: role, Permissions: []PermissionInfo{}}
	for _, p := range auth.Permissions {
		out.Permissions = append(out.Permissions, PermissionInfo{
			Key: p.Key, Label: p.Label, Description: p.Description,
			Granted:   slices.Contains(granted, p.Key),
			CanChange: role == auth.RoleAdmin && viewer.Can(p.Key),
		})
	}
	return out
}

func (s *Server) GetMemberPermissions(ctx context.Context, req GetMemberPermissionsRequestObject) (GetMemberPermissionsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	tid, okT := adminTenant(ctx)
	if !ok {
		return GetMemberPermissions401Response{}, nil
	}
	if !okT {
		return GetMemberPermissions404Response{}, nil
	}
	role, granted, err := s.auth.MemberPermissions(ctx, tid, req.Id)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return GetMemberPermissions404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetMemberPermissions200JSONResponse(memberPermissionsToAPI(id, role, granted)), nil
}

func (s *Server) SetMemberPermissions(ctx context.Context, req SetMemberPermissionsRequestObject) (SetMemberPermissionsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	tid, okT := adminTenant(ctx)
	if !ok {
		return SetMemberPermissions401Response{}, nil
	}
	if !okT || req.Body == nil {
		return SetMemberPermissions404Response{}, nil
	}
	granted, err := s.auth.SetMemberPermissions(ctx, tid, id, req.Id, req.Body.Permissions)
	switch {
	case errors.Is(err, auth.ErrMemberNotFound):
		return SetMemberPermissions404Response{}, nil
	case errors.Is(err, auth.ErrUnknownPermission):
		return SetMemberPermissions400JSONResponse{Message: "That permission does not exist.", Field: fieldPtr("permissions")}, nil
	case errors.Is(err, auth.ErrNotAdminMember):
		return SetMemberPermissions400JSONResponse{Message: "Only an admin can hold a permission. Make this person an admin first.", Field: fieldPtr("permissions")}, nil
	case errors.Is(err, auth.ErrPermissionDenied):
		return SetMemberPermissions403JSONResponse{Message: "You can only give or remove a permission that you hold yourself.", Field: fieldPtr("permissions")}, nil
	case err != nil:
		return nil, err
	}
	return SetMemberPermissions200JSONResponse(memberPermissionsToAPI(id, auth.RoleAdmin, granted)), nil
}

// ListRoles returns the role catalog for the admin users page.
func (s *Server) ListRoles(ctx context.Context, _ ListRolesRequestObject) (ListRolesResponseObject, error) {
	out := make([]RoleInfo, 0, len(auth.Roles))
	for _, r := range auth.Roles {
		out = append(out, RoleInfo{Key: r.Key, Label: r.Label, Description: r.Description})
	}
	return ListRoles200JSONResponse(out), nil
}

// SetMemberRole changes a member's role (admin). Refusals say why.
func (s *Server) SetMemberRole(ctx context.Context, req SetMemberRoleRequestObject) (SetMemberRoleResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	tid, okT := adminTenant(ctx)
	if !ok {
		return SetMemberRole401Response{}, nil
	}
	if !okT || req.Body == nil {
		return SetMemberRole404JSONResponse{Message: "We did not find this person in this town."}, nil
	}
	err := s.auth.SetMemberRole(ctx, tid, id, req.Id, req.Body.Role)
	switch {
	case errors.Is(err, auth.ErrUnknownRole):
		return SetMemberRole400JSONResponse{Message: "That role does not exist.", Field: fieldPtr("role")}, nil
	case errors.Is(err, auth.ErrAdminRequiresEmail):
		return SetMemberRole400JSONResponse{Message: "Add an email address before granting Admin access.", Field: fieldPtr("role")}, nil
	case errors.Is(err, auth.ErrMemberNotFound):
		return SetMemberRole404JSONResponse{Message: "We did not find this person in this town."}, nil
	case errors.Is(err, auth.ErrOwnRole):
		return SetMemberRole409JSONResponse{Message: "You cannot change your own role. Ask another admin to do it.", Field: fieldPtr("role")}, nil
	case errors.Is(err, auth.ErrLastAdmin):
		return SetMemberRole409JSONResponse{Message: "This is the last admin. Make another person an admin first.", Field: fieldPtr("role")}, nil
	case err != nil:
		return nil, err
	}
	return SetMemberRole200JSONResponse{Id: req.Id, Role: req.Body.Role}, nil
}
