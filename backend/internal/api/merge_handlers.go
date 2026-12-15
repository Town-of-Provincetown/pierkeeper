package api

import (
	"context"
	"errors"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

const stopImpersonatingToMergeMsg = "Stop impersonating before merging accounts."

func (s *Server) ListAuthEmails(ctx context.Context, _ ListAuthEmailsRequestObject) (ListAuthEmailsResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ListAuthEmails401Response{}, nil
	}
	rows, err := s.auth.ListEmails(ctx, id.IdentityID)
	if err != nil {
		return nil, err
	}
	return ListAuthEmails200JSONResponse{Emails: toAPIIdentityEmails(rows)}, nil
}

func (s *Server) StartAccountMerge(ctx context.Context, req StartAccountMergeRequestObject) (StartAccountMergeResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return StartAccountMerge401Response{}, nil
	}
	if id.IsImpersonating() {
		return StartAccountMerge403JSONResponse{Message: stopImpersonatingToMergeMsg}, nil
	}
	if req.Body == nil {
		return StartAccountMerge400JSONResponse{
			Message: "Enter an email address or phone number.",
			Field:   fieldPtr("identifier"),
		}, nil
	}
	channel := ""
	if req.Body.Channel != nil {
		channel = string(*req.Body.Channel)
	}
	res, err := s.auth.StartMerge(ctx, id.IdentityID, requestTenantID(ctx), req.Body.Identifier, channel)
	if me, ok := errors.AsType[*auth.MergeError](err); ok {
		body := ErrorResponse{Message: me.Message, Field: fieldPtr(me.Field)}
		if me.Status == 429 {
			return StartAccountMerge429JSONResponse(body), nil
		}
		return StartAccountMerge400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return StartAccountMerge200JSONResponse{
		ChallengeToken:    res.ChallengeToken,
		Channel:           MergeChannel(res.Channel),
		MaskedDestination: res.MaskedDestination,
		SmsAvailable:      res.SMSAvailable,
	}, nil
}

func (s *Server) VerifyAccountMerge(ctx context.Context, req VerifyAccountMergeRequestObject) (VerifyAccountMergeResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return VerifyAccountMerge401Response{}, nil
	}
	if id.IsImpersonating() {
		return VerifyAccountMerge403JSONResponse{Message: stopImpersonatingToMergeMsg}, nil
	}
	if req.Body == nil {
		return VerifyAccountMerge400JSONResponse{
			Message: "Enter the verification code.",
			Field:   fieldPtr("code"),
		}, nil
	}
	res, err := s.auth.VerifyMerge(ctx, id.IdentityID, req.Body.ChallengeToken, req.Body.Code)
	if me, ok := errors.AsType[*auth.MergeError](err); ok {
		body := ErrorResponse{Message: me.Message, Field: fieldPtr(me.Field)}
		if me.Status == 409 {
			return VerifyAccountMerge409JSONResponse(body), nil
		}
		return VerifyAccountMerge400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}

	towns := make([]MergeTownSummary, 0, len(res.Secondary.Towns))
	for _, t := range res.Secondary.Towns {
		towns = append(towns, MergeTownSummary{
			TenantId: openapi_types.UUID(t.TenantID),
			Slug:     t.Slug,
			Name:     t.Name,
			Overlap:  t.Overlap,
		})
	}
	emails := res.Secondary.Emails
	if emails == nil {
		emails = []string{}
	}
	conflicts := make([]MergeFieldConflict, 0, len(res.Conflicts))
	for _, c := range res.Conflicts {
		townNames := c.TownNames
		if townNames == nil {
			townNames = []string{}
		}
		conflicts = append(conflicts, MergeFieldConflict{
			Key:              c.Key,
			Label:            c.Label,
			FieldType:        c.FieldType,
			TownNames:        townNames,
			PrimaryDisplay:   c.PrimaryDisplay,
			SecondaryDisplay: c.SecondaryDisplay,
		})
	}

	return VerifyAccountMerge200JSONResponse{
		MergeToken: res.MergeToken,
		Secondary: MergeSecondarySummary{
			PrimaryEmail:     res.Secondary.PrimaryEmail,
			Emails:           emails,
			Phone:            res.Secondary.Phone,
			DisplayName:      res.Secondary.DisplayName,
			Towns:            towns,
			VesselCount:      res.Secondary.VesselCount,
			ApplicationCount: res.Secondary.ApplicationCount,
			PermitCount:      res.Secondary.PermitCount,
		},
		Conflicts: conflicts,
	}, nil
}

func (s *Server) ExecuteAccountMerge(ctx context.Context, req ExecuteAccountMergeRequestObject) (ExecuteAccountMergeResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return ExecuteAccountMerge401Response{}, nil
	}
	if id.IsImpersonating() {
		return ExecuteAccountMerge403JSONResponse{Message: stopImpersonatingToMergeMsg}, nil
	}
	if req.Body == nil {
		return ExecuteAccountMerge400JSONResponse{
			Message: "Missing merge token.",
			Field:   fieldPtr("mergeToken"),
		}, nil
	}
	resolutions := map[string]string{}
	if req.Body.Resolutions != nil {
		for k, v := range *req.Body.Resolutions {
			resolutions[k] = string(v)
		}
	}
	res, err := s.auth.ExecuteMerge(ctx, id.IdentityID, req.Body.MergeToken, resolutions)
	if me, ok := errors.AsType[*auth.MergeError](err); ok {
		body := ErrorResponse{Message: me.Message, Field: fieldPtr(me.Field)}
		if me.Status == 409 {
			return ExecuteAccountMerge409JSONResponse(body), nil
		}
		return ExecuteAccountMerge400JSONResponse(body), nil
	}
	if err != nil {
		return nil, err
	}
	return ExecuteAccountMerge200JSONResponse{
		SurvivingIdentityId: openapi_types.UUID(res.SurvivingIdentityID),
		Emails:              toAPIIdentityEmails(res.Emails),
		MergedTownCount:     res.MergedTownCount,
		MovedVesselCount:    res.MovedVesselCount,
	}, nil
}

func toAPIIdentityEmails(rows []auth.IdentityEmailRecord) []IdentityEmail {
	out := make([]IdentityEmail, 0, len(rows))
	for _, r := range rows {
		out = append(out, IdentityEmail{
			Id:         openapi_types.UUID(r.ID),
			Email:      openapi_types.Email(r.Email),
			IsPrimary:  r.IsPrimary,
			Verified:   r.Verified,
			VerifiedAt: r.VerifiedAt,
		})
	}
	return out
}
