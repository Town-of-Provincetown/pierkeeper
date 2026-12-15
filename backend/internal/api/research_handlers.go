package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var errNoResearchKey = errors.New("research: agent route without a key")

func (s *Server) researchActor(ctx context.Context) (authorityfacts.Actor, bool) {
	a, ok := s.trackerKeyActor(ctx)
	if !ok || s.authorityFacts == nil {
		return authorityfacts.Actor{}, false
	}
	return authorityfacts.Actor{
		Name:  a.Email,
		KeyID: a.KeyID,
	}, true
}

func authorityFactsRefusal(err error) (int, ErrorResponse, bool) {
	var r *authorityfacts.Refusal
	if !errors.As(err, &r) {
		return 0, ErrorResponse{}, false
	}
	e := ErrorResponse{Message: r.Message}
	if r.Field != "" {
		e.Field = &r.Field
	}
	return r.Status, e, true
}

func authorityFieldOut(f gen.AuthorityField) AuthorityFieldDefinition {
	return AuthorityFieldDefinition{
		Key:        f.Key,
		Label:      f.Label,
		GroupKey:   AuthorityFieldGroup(f.GroupKey),
		ValueType:  AuthorityFieldValueType(f.ValueType),
		Unit:       f.Unit,
		IsPublic:   f.IsPublic,
		Comparable: f.Comparable,
		State:      AuthorityFieldState(f.State),
		BuiltIn:    f.BuiltIn,
		SortOrder:  f.SortOrder,
	}
}

func researchQualifiersOut(raw []byte) ResearchQualifiers {
	var q authorityfacts.Qualifiers
	_ = json.Unmarshal(raw, &q)
	out := ResearchQualifiers{
		MinLengthFt: q.MinLengthFt,
		MaxLengthFt: q.MaxLengthFt,
	}
	if q.Residency != "" {
		v := ResearchQualifiersResidency(q.Residency)
		out.Residency = &v
	}
	if q.VesselType != "" {
		v := ResearchQualifiersVesselType(q.VesselType)
		out.VesselType = &v
	}
	if q.Use != "" {
		v := ResearchQualifiersUse(q.Use)
		out.Use = &v
	}
	if q.Location != "" {
		v := q.Location
		out.Location = &v
	}
	return out
}

func (s *Server) GetResearchQueue(ctx context.Context, req GetResearchQueueRequestObject) (GetResearchQueueResponseObject, error) {
	if _, ok := s.researchActor(ctx); !ok {
		return nil, errNoResearchKey
	}
	items, err := s.authorityFacts.ListResearchQueue(ctx, req.Params.Limit)
	if _, e, ok := authorityFactsRefusal(err); ok {
		return GetResearchQueue400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}
	out := make([]ResearchQueueItem, 0, len(items))
	for _, it := range items {
		out = append(out, ResearchQueueItem{
			Geoid:               it.Geoid,
			Name:                it.Name,
			State:               it.State,
			Slug:                it.Slug,
			Coastal:             it.Coastal,
			Website:             it.Website,
			SourceChanged:       it.SourceChanged,
			SourceChangeReason:  it.SourceChangeReason,
			ResearchRequestedAt: it.ResearchRequestedAt,
			LastResearchedAt:    it.LastResearchedAt,
		})
	}
	return GetResearchQueue200JSONResponse{Items: out}, nil
}

func (s *Server) GetResearchAuthorityFacts(ctx context.Context, req GetResearchAuthorityFactsRequestObject) (GetResearchAuthorityFactsResponseObject, error) {
	if _, ok := s.researchActor(ctx); !ok {
		return nil, errNoResearchKey
	}
	res, err := s.authorityFacts.GetResearchAuthorityFacts(ctx, req.Slug)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return GetResearchAuthorityFacts404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	} else if err != nil {
		return nil, err
	}

	factsOut := make([]AuthorityFactRecord, 0, len(res.Facts))
	for _, f := range res.Facts {
		factsOut = append(factsOut, AuthorityFactRecord{
			Id:              f.ID,
			FieldKey:        f.FieldKey,
			Value:           json.RawMessage(f.Value),
			Qualifiers:      researchQualifiersOut(f.Qualifiers),
			QualifierKey:    f.QualifierKey,
			DisplayOrder:    f.DisplayOrder,
			SourceUrl:       f.SourceUrl,
			SourceKind:      AuthoritySourceKind(f.SourceKind),
			LinkedFromUrl:   f.LinkedFromUrl,
			Quote:           f.Quote,
			ReadAt:          f.ReadAt.Time.UTC(),
			LastConfirmedAt: tsPtr(f.LastConfirmedAt),
			Confidence:      f.Confidence,
			State:           AuthorityFactRecordState(f.State),
		})
	}
	fieldsOut := make([]AuthorityFieldDefinition, 0, len(res.Fields))
	for _, fld := range res.Fields {
		fieldsOut = append(fieldsOut, authorityFieldOut(fld))
	}

	return GetResearchAuthorityFacts200JSONResponse{
		Town: ResearchAuthorityTown{
			Geoid:            res.Town.Geoid,
			Name:             res.Town.Name,
			State:            res.Town.State,
			Slug:             res.Town.Slug,
			CensusKind:       res.Town.CensusKind,
			Coastal:          res.Town.Coastal,
			Hidden:           res.Town.Hidden,
			IsCustomer:       res.Town.IsCustomer,
			Website:          res.Town.Website,
			OfficialDomain:   res.Town.OfficialDomain,
			LastResearchedAt: res.Town.LastResearchedAt,
		},
		Facts:  factsOut,
		Fields: fieldsOut,
	}, nil
}

func (s *Server) SubmitResearchAuthorityFacts(ctx context.Context, req SubmitResearchAuthorityFactsRequestObject) (SubmitResearchAuthorityFactsResponseObject, error) {
	actor, ok := s.researchActor(ctx)
	if !ok {
		return nil, errNoResearchKey
	}
	if req.Body == nil {
		return SubmitResearchAuthorityFacts400JSONResponse{Message: "Send a research submission body."}, nil
	}

	rawPayload, err := json.Marshal(req.Body)
	if err != nil {
		return SubmitResearchAuthorityFacts400JSONResponse{Message: "We could not read that submission."}, nil
	}

	var in authorityfacts.ResearchSubmissionInput
	in.RawPayload = rawPayload
	if req.Body.Notes != nil {
		in.Notes = *req.Body.Notes
	}
	if req.Body.NotFoundFields != nil {
		in.NotFoundFields = *req.Body.NotFoundFields
	}
	if req.Body.ConfirmedFactIds != nil {
		in.ConfirmedFactIDs = make([]uuid.UUID, 0, len(*req.Body.ConfirmedFactIds))
		for _, id := range *req.Body.ConfirmedFactIds {
			in.ConfirmedFactIDs = append(in.ConfirmedFactIDs, uuid.UUID(id))
		}
	}
	if req.Body.ProposedFields != nil {
		in.ProposedFields = make([]authorityfacts.ProposeFieldInput, 0, len(*req.Body.ProposedFields))
		for _, pf := range *req.Body.ProposedFields {
			isPublic := true
			if pf.IsPublic != nil {
				isPublic = *pf.IsPublic
			}
			comparable := false
			if pf.Comparable != nil {
				comparable = *pf.Comparable
			}
			sortOrder := int32(0)
			if pf.SortOrder != nil {
				sortOrder = *pf.SortOrder
			}
			in.ProposedFields = append(in.ProposedFields, authorityfacts.ProposeFieldInput{
				Key:        pf.Key,
				Label:      pf.Label,
				GroupKey:   string(pf.GroupKey),
				ValueType:  string(pf.ValueType),
				Unit:       pf.Unit,
				IsPublic:   isPublic,
				Comparable: comparable,
				SortOrder:  sortOrder,
			})
		}
	}
	if req.Body.ProposedFacts != nil {
		in.ProposedFacts = make([]authorityfacts.ResearchProposedFactInput, 0, len(*req.Body.ProposedFacts))
		for _, pf := range *req.Body.ProposedFacts {
			var qualJSON json.RawMessage
			if pf.Qualifiers != nil {
				qualJSON, err = json.Marshal(pf.Qualifiers)
				if err != nil {
					return SubmitResearchAuthorityFacts400JSONResponse{Message: "Invalid qualifiers.", Field: fieldPtr("proposedFacts")}, nil
				}
			}
			order := int32(0)
			if pf.DisplayOrder != nil {
				order = *pf.DisplayOrder
			}
			quote := ""
			if pf.Quote != nil {
				quote = *pf.Quote
			}
			in.ProposedFacts = append(in.ProposedFacts, authorityfacts.ResearchProposedFactInput{
				FieldKey:      pf.FieldKey,
				Value:         pf.Value,
				Qualifiers:    qualJSON,
				DisplayOrder:  order,
				SourceURL:     pf.SourceUrl,
				LinkedFromURL: pf.LinkedFromUrl,
				Quote:         quote,
				ReadAt:        pf.ReadAt,
				Confidence:    pf.Confidence,
			})
		}
	}

	res, err := s.authorityFacts.SubmitResearch(ctx, actor, req.Slug, in)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return SubmitResearchAuthorityFacts404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return SubmitResearchAuthorityFacts409JSONResponse(e), nil
		}
		return SubmitResearchAuthorityFacts400JSONResponse(e), nil
	} else if err != nil {
		return nil, err
	}

	factsOut := make([]ResearchCreatedFact, 0, len(res.ProposedFacts))
	for _, f := range res.ProposedFacts {
		factsOut = append(factsOut, ResearchCreatedFact{
			Id:           f.ID,
			FieldKey:     f.FieldKey,
			QualifierKey: f.QualifierKey,
			SourceKind:   AuthoritySourceKind(f.SourceKind),
			State:        ResearchCreatedFactState(f.State),
			AutoApproved: f.AutoApproved,
		})
	}
	fieldsOut := make([]AuthorityFieldDefinition, 0, len(res.ProposedFields))
	for _, fld := range res.ProposedFields {
		fieldsOut = append(fieldsOut, authorityFieldOut(fld))
	}
	confirmedOut := make([]openapi_types.UUID, 0, len(res.ConfirmedFactIDs))
	for _, id := range res.ConfirmedFactIDs {
		confirmedOut = append(confirmedOut, openapi_types.UUID(id))
	}
	return SubmitResearchAuthorityFacts201JSONResponse{
		SubmissionId:     res.SubmissionID,
		TownGeoid:        res.TownGeoid,
		Slug:             res.Slug,
		SubmittedAt:      res.SubmittedAt,
		ProposedFacts:    factsOut,
		ConfirmedFactIds: confirmedOut,
		ProposedFields:   fieldsOut,
		NotFoundFields:   res.NotFoundFields,
	}, nil
}

// RequestAuthorityResearchAgain queues an Authority for immediate research (super-admin only).
func (s *Server) RequestAuthorityResearchAgain(ctx context.Context, req RequestAuthorityResearchAgainRequestObject) (RequestAuthorityResearchAgainResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return RequestAuthorityResearchAgain401Response{}, nil
	}
	if s.authorityFacts == nil {
		return nil, errors.New("authorityfacts service not configured")
	}
	st, err := s.authorityFacts.RequestResearchAgain(ctx, authorityfacts.Actor{
		ID:   actor.ID,
		Name: actor.Email,
	}, req.Slug)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return RequestAuthorityResearchAgain404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return RequestAuthorityResearchAgain409JSONResponse(e), nil
		}
		return RequestAuthorityResearchAgain404JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return RequestAuthorityResearchAgain200JSONResponse{
		TownGeoid:           st.TownGeoid,
		Slug:                st.Slug,
		SourceChangedAt:     st.SourceChangedAt,
		SourceChangeReason:  st.SourceChangeReason,
		ResearchRequestedAt: st.ResearchRequestedAt,
	}, nil
}

// ListAuthorityTrackedSources returns the research state and tracked source URLs for one Authority (super-admin only).
func (s *Server) ListAuthorityTrackedSources(ctx context.Context, req ListAuthorityTrackedSourcesRequestObject) (ListAuthorityTrackedSourcesResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return ListAuthorityTrackedSources401Response{}, nil
	}
	if s.authorityFacts == nil {
		return nil, errors.New("authorityfacts service not configured")
	}
	res, err := s.authorityFacts.ListTrackedSources(ctx, req.Slug)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return ListAuthorityTrackedSources404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if err != nil {
		return nil, err
	}
	sourcesOut := make([]AuthorityTrackedSource, 0, len(res.Sources))
	for _, src := range res.Sources {
		sourcesOut = append(sourcesOut, AuthorityTrackedSource{
			Url:             src.URL,
			Format:          AuthorityTrackedSourceFormat(src.Format),
			ContentType:     src.ContentType,
			LastStatus:      src.LastStatus,
			LastCheckedAt:   src.LastCheckedAt,
			LastChangedAt:   src.LastChangedAt,
			ErrorCount:      src.ErrorCount,
			LastError:       src.LastError,
			FactCount:       src.FactCount,
			LastConfirmedAt: src.LastConfirmedAt,
		})
	}
	return ListAuthorityTrackedSources200JSONResponse{
		TownGeoid: res.TownGeoid,
		State: AuthorityResearchState{
			TownGeoid:           res.State.TownGeoid,
			Slug:                res.State.Slug,
			SourceChangedAt:     res.State.SourceChangedAt,
			SourceChangeReason:  res.State.SourceChangeReason,
			ResearchRequestedAt: res.State.ResearchRequestedAt,
		},
		Sources: sourcesOut,
	}, nil
}
