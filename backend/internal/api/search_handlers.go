package api

import (
	"context"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/search"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func (s *Server) UniversalSearch(ctx context.Context, req UniversalSearchRequestObject) (UniversalSearchResponseObject, error) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return UniversalSearch401Response{}, nil
	}

	var scopes []search.AuthorityScope
	if tenant, hasTenant := tenancy.FromContext(ctx); hasTenant {
		scopes = []search.AuthorityScope{{
			TenantID:   tenant.ID,
			TenantSlug: tenant.Slug,
			TenantName: tenant.Name,
			IsAdmin:    id.IsAdminHere(),
		}}
	} else {
		memberships, err := s.auth.ListMemberships(ctx, id.IdentityID)
		if err != nil {
			return nil, err
		}
		scopes = make([]search.AuthorityScope, 0, len(memberships))
		for _, m := range memberships {
			scopes = append(scopes, search.AuthorityScope{
				TenantID:   m.TenantID,
				TenantSlug: m.Slug,
				TenantName: m.Name,
				IsAdmin:    m.Role == auth.RoleAdmin,
			})
		}
	}

	res, err := s.search.Search(ctx, id.IdentityID, scopes, req.Params.Q)
	if err != nil {
		return nil, err
	}

	people := make([]SearchPersonItem, 0, len(res.People))
	for _, p := range res.People {
		var userID *openapi_types.UUID
		if p.UserID != nil {
			u := openapi_types.UUID(*p.UserID)
			userID = &u
		}
		contacts := make([]SearchAuthorizedContact, 0, len(p.AuthorizedContacts))
		for _, c := range p.AuthorizedContacts {
			contacts = append(contacts, SearchAuthorizedContact{
				Name:  c.Name,
				Role:  c.Role,
				Phone: c.Phone,
				Email: c.Email,
			})
		}
		people = append(people, SearchPersonItem{
			Id:                    openapi_types.UUID(p.ID),
			UserId:                userID,
			Name:                  p.Name,
			Label:                 p.Label,
			Email:                 p.Email,
			Phone:                 p.Phone,
			Role:                  p.Role,
			Status:                p.Status,
			EmergencyContactName:  p.EmergencyContactName,
			EmergencyContactPhone: p.EmergencyContactPhone,
			AuthorizedContacts:    contacts,
			TenantSlug:            p.TenantSlug,
			TenantName:            p.TenantName,
			To:                    p.To,
			QuickAction: SearchQuickAction{
				Id:    p.QuickAction.ID,
				Label: p.QuickAction.Label,
				To:    p.QuickAction.To,
			},
		})
	}

	vessels := make([]SearchVesselItem, 0, len(res.Vessels))
	for _, v := range res.Vessels {
		vessels = append(vessels, SearchVesselItem{
			Id:         openapi_types.UUID(v.ID),
			Name:       v.Name,
			Label:      v.Label,
			Number:     v.Number,
			TypeName:   v.TypeName,
			LengthFt:   v.LengthFt,
			OwnerName:  v.OwnerName,
			OwnerPhone: v.OwnerPhone,
			TenantSlug: v.TenantSlug,
			TenantName: v.TenantName,
			To:         v.To,
			QuickAction: SearchQuickAction{
				Id:    v.QuickAction.ID,
				Label: v.QuickAction.Label,
				To:    v.QuickAction.To,
			},
		})
	}

	moorings := make([]SearchMooringItem, 0, len(res.Moorings))
	for _, m := range res.Moorings {
		moorings = append(moorings, SearchMooringItem{
			Id:           openapi_types.UUID(m.ID),
			Label:        m.Label,
			Status:       m.Status,
			HolderName:   m.HolderName,
			VesselName:   m.VesselName,
			PermitNumber: m.PermitNumber,
			TenantSlug:   m.TenantSlug,
			TenantName:   m.TenantName,
			To:           m.To,
			QuickAction: SearchQuickAction{
				Id:    m.QuickAction.ID,
				Label: m.QuickAction.Label,
				To:    m.QuickAction.To,
			},
		})
	}

	slips := make([]SearchSlipItem, 0, len(res.Slips))
	for _, sl := range res.Slips {
		slips = append(slips, SearchSlipItem{
			Id:           openapi_types.UUID(sl.ID),
			Label:        sl.Label,
			Code:         sl.Code,
			Status:       sl.Status,
			HolderName:   sl.HolderName,
			PermitNumber: sl.PermitNumber,
			TenantSlug:   sl.TenantSlug,
			TenantName:   sl.TenantName,
			To:           sl.To,
			QuickAction: SearchQuickAction{
				Id:    sl.QuickAction.ID,
				Label: sl.QuickAction.Label,
				To:    sl.QuickAction.To,
			},
		})
	}

	permits := make([]SearchPermitItem, 0, len(res.Permits))
	for _, pm := range res.Permits {
		permits = append(permits, SearchPermitItem{
			Id:             openapi_types.UUID(pm.ID),
			PermitKey:      pm.PermitKey,
			PermitNumber:   pm.PermitNumber,
			PermitTypeName: pm.PermitTypeName,
			Status:         pm.Status,
			HolderName:     pm.HolderName,
			VesselName:     pm.VesselName,
			LocationLabel:  pm.LocationLabel,
			TenantSlug:     pm.TenantSlug,
			TenantName:     pm.TenantName,
			To:             pm.To,
			QuickAction: SearchQuickAction{
				Id:    pm.QuickAction.ID,
				Label: pm.QuickAction.Label,
				To:    pm.QuickAction.To,
			},
		})
	}

	return UniversalSearch200JSONResponse{
		People:   people,
		Vessels:  vessels,
		Moorings: moorings,
		Slips:    slips,
		Permits:  permits,
	}, nil
}
