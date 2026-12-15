package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// OptionalNullableString tracks whether an optional nullable JSON string field was omitted, set to null, or set to a string.
type OptionalNullableString struct {
	Set   bool
	Value *string
}

func (o *OptionalNullableString) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.Value = &s
	return nil
}

func (o OptionalNullableString) MarshalJSON() ([]byte, error) {
	if !o.Set || o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.Value)
}

func consoleActor(ctx context.Context) (authorityfacts.Actor, bool) {
	a, ok := platformActor(ctx)
	if !ok {
		return authorityfacts.Actor{}, false
	}
	return authorityfacts.Actor{
		ID:   a.ID,
		Name: a.Email,
	}, true
}

func authorityFactDetailFromTownRow(r gen.ListAuthorityFactsByTownRow, replaces *gen.ListAuthorityFactsByTownRow) AuthorityFactDetail {
	var reviewerName *string
	if r.ReviewerName != "" {
		rn := r.ReviewerName
		reviewerName = &rn
	}
	var replacesOut *AuthorityFactSummary
	if replaces != nil {
		replacesOut = &AuthorityFactSummary{
			Id:              openapi_types.UUID(replaces.ID),
			Value:           json.RawMessage(replaces.Value),
			SourceUrl:       replaces.SourceUrl,
			LastConfirmedAt: tsPtr(replaces.LastConfirmedAt),
		}
	}
	return AuthorityFactDetail{
		Id:               openapi_types.UUID(r.ID),
		TownGeoid:        r.TownGeoid,
		FieldKey:         r.FieldKey,
		FieldLabel:       r.FieldLabel,
		GroupKey:         AuthorityFieldGroup(r.GroupKey),
		ValueType:        AuthorityFieldValueType(r.ValueType),
		Unit:             r.Unit,
		FieldState:       AuthorityFieldState(r.FieldState),
		Value:            json.RawMessage(r.Value),
		Qualifiers:       researchQualifiersOut(r.Qualifiers),
		QualifierKey:     r.QualifierKey,
		DisplayOrder:     r.DisplayOrder,
		SourceUrl:        r.SourceUrl,
		SourceKind:       AuthoritySourceKind(r.SourceKind),
		LinkedFromUrl:    r.LinkedFromUrl,
		Quote:            r.Quote,
		ReadAt:           r.ReadAt.Time.UTC(),
		LastConfirmedAt:  tsPtr(r.LastConfirmedAt),
		Confidence:       r.Confidence,
		State:            AuthorityFactDetailState(r.State),
		AutoApproved:     r.AutoApproved,
		EditedByReviewer: r.EditedByReviewer,
		ProposerName:     r.ProposerName,
		ReviewerName:     reviewerName,
		ReviewedAt:       tsPtr(r.ReviewedAt),
		CreatedAt:        r.CreatedAt.Time.UTC(),
		ReplacesFact:     replacesOut,
	}
}

func authorityFactDetailFromRow(r gen.GetAuthorityFactRow) AuthorityFactDetail {
	var reviewerName *string
	if r.ReviewerName != "" {
		rn := r.ReviewerName
		reviewerName = &rn
	}
	return AuthorityFactDetail{
		Id:               openapi_types.UUID(r.ID),
		TownGeoid:        r.TownGeoid,
		FieldKey:         r.FieldKey,
		FieldLabel:       r.FieldLabel,
		GroupKey:         AuthorityFieldGroup(r.GroupKey),
		ValueType:        AuthorityFieldValueType(r.ValueType),
		Unit:             r.Unit,
		FieldState:       AuthorityFieldState(r.FieldState),
		Value:            json.RawMessage(r.Value),
		Qualifiers:       researchQualifiersOut(r.Qualifiers),
		QualifierKey:     r.QualifierKey,
		DisplayOrder:     r.DisplayOrder,
		SourceUrl:        r.SourceUrl,
		SourceKind:       AuthoritySourceKind(r.SourceKind),
		LinkedFromUrl:    r.LinkedFromUrl,
		Quote:            r.Quote,
		ReadAt:           r.ReadAt.Time.UTC(),
		LastConfirmedAt:  tsPtr(r.LastConfirmedAt),
		Confidence:       r.Confidence,
		State:            AuthorityFactDetailState(r.State),
		AutoApproved:     r.AutoApproved,
		EditedByReviewer: r.EditedByReviewer,
		ProposerName:     r.ProposerName,
		ReviewerName:     reviewerName,
		ReviewedAt:       tsPtr(r.ReviewedAt),
		CreatedAt:        r.CreatedAt.Time.UTC(),
	}
}

func (s *Server) GetAuthorityResearch(ctx context.Context, req GetAuthorityResearchRequestObject) (GetAuthorityResearchResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return GetAuthorityResearch401Response{}, nil
	}
	ws, err := s.authorityFacts.GetConsoleWorkspace(ctx, req.Slug)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return GetAuthorityResearch404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if err != nil {
		return nil, err
	}

	var municipality *MunicipalityDetail
	if ws.Tenant != nil {
		detail, err := s.buildDetail(ctx, *ws.Tenant)
		if err != nil {
			return nil, err
		}
		municipality = &detail
	}

	var tenantID *openapi_types.UUID
	if ws.Authority.TenantID != nil {
		tid := openapi_types.UUID(*ws.Authority.TenantID)
		tenantID = &tid
	}
	var researchState *AuthorityResearchState
	if ws.Authority.ResearchState != nil {
		researchState = &AuthorityResearchState{
			TownGeoid:           ws.Authority.ResearchState.TownGeoid,
			Slug:                ws.Authority.ResearchState.Slug,
			SourceChangedAt:     ws.Authority.ResearchState.SourceChangedAt,
			SourceChangeReason:  ws.Authority.ResearchState.SourceChangeReason,
			ResearchRequestedAt: ws.Authority.ResearchState.ResearchRequestedAt,
		}
	}

	approvedOut := make([]AuthorityFactDetail, 0, len(ws.ApprovedFacts))
	for _, f := range ws.ApprovedFacts {
		approvedOut = append(approvedOut, authorityFactDetailFromTownRow(f.Row, nil))
	}
	proposedOut := make([]AuthorityFactDetail, 0, len(ws.ProposedFacts))
	for _, f := range ws.ProposedFacts {
		proposedOut = append(proposedOut, authorityFactDetailFromTownRow(f.Row, f.ReplacesFact))
	}
	fieldsOut := make([]AuthorityFieldDefinition, 0, len(ws.Fields))
	for _, fld := range ws.Fields {
		fieldsOut = append(fieldsOut, authorityFieldOut(fld))
	}
	proposedFieldsOut := make([]AuthorityFieldDefinition, 0, len(ws.ProposedFields))
	for _, fld := range ws.ProposedFields {
		proposedFieldsOut = append(proposedFieldsOut, authorityFieldOut(fld))
	}
	auditOut := make([]AuthorityAuditEntry, 0, len(ws.AuditLog))
	for _, entry := range ws.AuditLog {
		var detailMap map[string]any
		_ = json.Unmarshal(entry.Detail, &detailMap)
		if detailMap == nil {
			detailMap = map[string]any{}
		}
		auditOut = append(auditOut, AuthorityAuditEntry{
			Id:         openapi_types.UUID(entry.ID),
			Action:     entry.Action,
			ActorEmail: entry.ActorEmail,
			Detail:     detailMap,
			CreatedAt:  entry.CreatedAt.Time.UTC(),
		})
	}

	logoOut := authorityLogoStateOut(ws.Logo)
	var headerLogoURL *string
	if logoOut.Approved != nil {
		u := logoOut.Approved.Url
		if ws.Authority.Hidden && !ws.Authority.Active {
			u = logoOut.Approved.PreviewUrl
		}
		headerLogoURL = &u
	}
	return GetAuthorityResearch200JSONResponse{
		Authority: AuthorityResearchHeader{
			Name:             ws.Authority.Name,
			Slug:             ws.Authority.Slug,
			Active:           ws.Authority.Active,
			IsCustomer:       ws.Authority.IsCustomer,
			TenantId:         tenantID,
			PrimaryColor:     ws.Authority.PrimaryColor,
			LogoUrl:          headerLogoURL,
			TownGeoid:        ws.Authority.TownGeoid,
			TownName:         ws.Authority.TownName,
			State:            ws.Authority.State,
			CensusKind:       ws.Authority.CensusKind,
			Coastal:          ws.Authority.Coastal,
			Hidden:           ws.Authority.Hidden,
			Website:             ws.Authority.Website,
			OfficialDomain:      ws.Authority.OfficialDomain,
			Tier:                authorityTierToAPI(ws.Authority.Tier),
			TransactionFeeCents: ws.Authority.TransactionFeeCents,
			Features:            authorityFeaturesToAPI(ws.Authority.Features),
			ResearchStatus:      AuthorityResearchStatus(ws.Authority.ResearchStatus),
			NeedsReviewCount: ws.Authority.NeedsReviewCount,
			LastResearchedAt: ws.Authority.LastResearchedAt,
			ResearchState:    researchState,
		},
		Municipality:   municipality,
		Logo:           &logoOut,
		ApprovedFacts:  approvedOut,
		ProposedFacts:  proposedOut,
		Fields:         fieldsOut,
		ProposedFields: proposedFieldsOut,
		Settings: ResearchSettings{
			AutoApproveEnabled:   ws.Settings.AutoApproveEnabled,
			AutoApproveThreshold: ws.Settings.AutoApproveThreshold,
			UpdatedAt:            ws.Settings.UpdatedAt,
			UpdatedByEmail:       ws.Settings.UpdatedByEmail,
		},
		AuditLog: auditOut,
	}, nil
}

func (s *Server) AddAuthorityResearchFact(ctx context.Context, req AddAuthorityResearchFactRequestObject) (AddAuthorityResearchFactResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return AddAuthorityResearchFact401Response{}, nil
	}
	if req.Body == nil {
		return AddAuthorityResearchFact400JSONResponse{Message: "The request has no body."}, nil
	}
	var qualJSON json.RawMessage
	if req.Body.Qualifiers != nil {
		var err error
		qualJSON, err = json.Marshal(req.Body.Qualifiers)
		if err != nil {
			return AddAuthorityResearchFact400JSONResponse{Message: "Invalid qualifiers.", Field: fieldPtr("qualifiers")}, nil
		}
	}
	var sourceKind *string
	if req.Body.SourceKind != nil {
		sk := string(*req.Body.SourceKind)
		sourceKind = &sk
	}
	quote := ""
	if req.Body.Quote != nil {
		quote = *req.Body.Quote
	}

	row, err := s.authorityFacts.ManualAddFact(ctx, actor, req.Slug, authorityfacts.ManualAddFactInput{
		FieldKey:      req.Body.FieldKey,
		Value:         req.Body.Value,
		Qualifiers:    qualJSON,
		SourceURL:     req.Body.SourceUrl,
		SourceKind:    sourceKind,
		LinkedFromURL: req.Body.LinkedFromUrl,
		Quote:         quote,
	})
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return AddAuthorityResearchFact404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrFieldNotFound) {
		return AddAuthorityResearchFact404JSONResponse{Message: "Field not found.", Field: fieldPtr("fieldKey")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return AddAuthorityResearchFact409JSONResponse(e), nil
		}
		return AddAuthorityResearchFact400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return AddAuthorityResearchFact201JSONResponse(authorityFactDetailFromRow(row)), nil
}

func (s *Server) UpdateAuthorityResearchFact(ctx context.Context, req UpdateAuthorityResearchFactRequestObject) (UpdateAuthorityResearchFactResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return UpdateAuthorityResearchFact401Response{}, nil
	}
	if req.Body == nil {
		return UpdateAuthorityResearchFact400JSONResponse{Message: "The request has no body."}, nil
	}
	var qualJSON json.RawMessage
	if req.Body.Qualifiers != nil {
		var err error
		qualJSON, err = json.Marshal(req.Body.Qualifiers)
		if err != nil {
			return UpdateAuthorityResearchFact400JSONResponse{Message: "Invalid qualifiers.", Field: fieldPtr("qualifiers")}, nil
		}
	}
	var sourceKind *string
	if req.Body.SourceKind != nil {
		sk := string(*req.Body.SourceKind)
		sourceKind = &sk
	}

	var valRaw json.RawMessage
	if req.Body.Value != nil {
		valRaw = *req.Body.Value
	}
	row, err := s.authorityFacts.EditApprovedFact(ctx, actor, req.Slug, uuid.UUID(req.Id), authorityfacts.EditApprovedFactInput{
		Value:         valRaw,
		Qualifiers:    qualJSON,
		SourceURL:     req.Body.SourceUrl,
		SourceKind:    sourceKind,
		LinkedFromURL: req.Body.LinkedFromUrl.Value,
		HasLinkedFrom: req.Body.LinkedFromUrl.Set,
		Quote:         req.Body.Quote,
	})
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return UpdateAuthorityResearchFact404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrFactNotFound) {
		return UpdateAuthorityResearchFact404JSONResponse{Message: "Fact not found.", Field: fieldPtr("id")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return UpdateAuthorityResearchFact409JSONResponse(e), nil
		}
		return UpdateAuthorityResearchFact400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateAuthorityResearchFact200JSONResponse(authorityFactDetailFromRow(row)), nil
}

func (s *Server) ReorderAuthorityResearchFacts(ctx context.Context, req ReorderAuthorityResearchFactsRequestObject) (ReorderAuthorityResearchFactsResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return ReorderAuthorityResearchFacts401Response{}, nil
	}
	if req.Body == nil {
		return ReorderAuthorityResearchFacts400JSONResponse{Message: "The request has no body."}, nil
	}
	ids := make([]uuid.UUID, len(req.Body.FactIds))
	for i, id := range req.Body.FactIds {
		ids[i] = uuid.UUID(id)
	}
	rows, err := s.authorityFacts.ReorderApprovedFacts(ctx, actor, req.Slug, string(req.Body.GroupKey), ids)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return ReorderAuthorityResearchFacts404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return ReorderAuthorityResearchFacts409JSONResponse(e), nil
		}
		return ReorderAuthorityResearchFacts400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]AuthorityFactDetail, 0, len(rows))
	for _, r := range rows {
		out = append(out, authorityFactDetailFromTownRow(r, nil))
	}
	return ReorderAuthorityResearchFacts200JSONResponse(out), nil
}

func (s *Server) DecideAuthorityResearchFact(ctx context.Context, req DecideAuthorityResearchFactRequestObject) (DecideAuthorityResearchFactResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return DecideAuthorityResearchFact401Response{}, nil
	}
	if req.Body == nil {
		return DecideAuthorityResearchFact400JSONResponse{Message: "The request has no body."}, nil
	}
	var qualJSON json.RawMessage
	if req.Body.Qualifiers != nil {
		var err error
		qualJSON, err = json.Marshal(req.Body.Qualifiers)
		if err != nil {
			return DecideAuthorityResearchFact400JSONResponse{Message: "Invalid qualifiers.", Field: fieldPtr("qualifiers")}, nil
		}
	}
	var sourceKind *string
	if req.Body.SourceKind != nil {
		sk := string(*req.Body.SourceKind)
		sourceKind = &sk
	}
	var valRaw json.RawMessage
	if req.Body.Value != nil {
		valRaw = *req.Body.Value
	}
	row, err := s.authorityFacts.DecideFact(ctx, actor, req.Slug, uuid.UUID(req.Id), authorityfacts.DecideFactInput{
		Decision:        string(req.Body.Decision),
		Value:           valRaw,
		Qualifiers:      qualJSON,
		SourceURL:       req.Body.SourceUrl,
		SourceKind:      sourceKind,
		LinkedFromURL:   req.Body.LinkedFromUrl.Value,
		HasLinkedFrom:   req.Body.LinkedFromUrl.Set,
		Quote:           req.Body.Quote,
		RejectionReason: req.Body.RejectionReason,
	})
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return DecideAuthorityResearchFact404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrFactNotFound) {
		return DecideAuthorityResearchFact404JSONResponse{Message: "Fact not found.", Field: fieldPtr("id")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return DecideAuthorityResearchFact409JSONResponse(e), nil
		}
		return DecideAuthorityResearchFact400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return DecideAuthorityResearchFact200JSONResponse(authorityFactDetailFromRow(row)), nil
}

func (s *Server) BulkApproveAuthorityResearchFacts(ctx context.Context, req BulkApproveAuthorityResearchFactsRequestObject) (BulkApproveAuthorityResearchFactsResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return BulkApproveAuthorityResearchFacts401Response{}, nil
	}
	var minConf *float64
	if req.Body != nil {
		minConf = req.Body.MinConfidence
	}
	res, err := s.authorityFacts.BulkApproveFacts(ctx, actor, req.Slug, minConf)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return BulkApproveAuthorityResearchFacts404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return BulkApproveAuthorityResearchFacts409JSONResponse(e), nil
		}
		return BulkApproveAuthorityResearchFacts400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	ids := make([]openapi_types.UUID, len(res.ApprovedFactIDs))
	for i, id := range res.ApprovedFactIDs {
		ids[i] = openapi_types.UUID(id)
	}
	return BulkApproveAuthorityResearchFacts200JSONResponse{
		ApprovedCount:   res.ApprovedCount,
		ApprovedFactIds: ids,
	}, nil
}

func (s *Server) DecideAuthorityResearchField(ctx context.Context, req DecideAuthorityResearchFieldRequestObject) (DecideAuthorityResearchFieldResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return DecideAuthorityResearchField401Response{}, nil
	}
	if req.Body == nil {
		return DecideAuthorityResearchField400JSONResponse{Message: "The request has no body."}, nil
	}
	fld, err := s.authorityFacts.DecideField(ctx, actor, req.Slug, req.Id, string(req.Body.Decision), req.Body.RejectionReason)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return DecideAuthorityResearchField404JSONResponse{Message: "No Authority has that slug.", Field: fieldPtr("slug")}, nil
	}
	if errors.Is(err, authorityfacts.ErrFieldNotFound) {
		return DecideAuthorityResearchField404JSONResponse{Message: "Field not found.", Field: fieldPtr("id")}, nil
	}
	if status, e, ok := authorityFactsRefusal(err); ok {
		if status == http.StatusConflict {
			return DecideAuthorityResearchField409JSONResponse(e), nil
		}
		return DecideAuthorityResearchField400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return DecideAuthorityResearchField200JSONResponse(authorityFieldOut(fld)), nil
}

func (s *Server) GetResearchSettings(ctx context.Context, _ GetResearchSettingsRequestObject) (GetResearchSettingsResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return GetResearchSettings401Response{}, nil
	}
	cfg, err := s.authorityFacts.GetResearchSettings(ctx)
	if err != nil {
		return nil, err
	}
	return GetResearchSettings200JSONResponse{
		AutoApproveEnabled:   cfg.AutoApproveEnabled,
		AutoApproveThreshold: cfg.AutoApproveThreshold,
		UpdatedAt:            cfg.UpdatedAt,
		UpdatedByEmail:       cfg.UpdatedByEmail,
	}, nil
}

func (s *Server) UpdateResearchSettings(ctx context.Context, req UpdateResearchSettingsRequestObject) (UpdateResearchSettingsResponseObject, error) {
	actor, ok := consoleActor(ctx)
	if !ok {
		return UpdateResearchSettings401Response{}, nil
	}
	if req.Body == nil {
		return UpdateResearchSettings400JSONResponse{Message: "The request has no body."}, nil
	}
	cfg, err := s.authorityFacts.UpdateResearchSettings(ctx, actor, req.Body.AutoApproveEnabled, req.Body.AutoApproveThreshold)
	if _, e, ok := authorityFactsRefusal(err); ok {
		return UpdateResearchSettings400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}
	return UpdateResearchSettings200JSONResponse{
		AutoApproveEnabled:   cfg.AutoApproveEnabled,
		AutoApproveThreshold: cfg.AutoApproveThreshold,
		UpdatedAt:            cfg.UpdatedAt,
		UpdatedByEmail:       cfg.UpdatedByEmail,
	}, nil
}

func researchQualifiersStructOut(q *authorityfacts.Qualifiers) *ResearchQualifiers {
	if q == nil {
		return nil
	}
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
	return &out
}

func (s *Server) CompareAuthorities(ctx context.Context, req CompareAuthoritiesRequestObject) (CompareAuthoritiesResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return CompareAuthorities401Response{}, nil
	}
	var vesselType *string
	if req.Params.VesselType != nil {
		vt := string(*req.Params.VesselType)
		vesselType = &vt
	}
	var use *string
	if req.Params.Use != nil {
		u := string(*req.Params.Use)
		use = &u
	}
	var state *string
	if req.Params.State != nil {
		st := string(*req.Params.State)
		state = &st
	}
	includeHidden := false
	if req.Params.IncludeHidden != nil {
		includeHidden = *req.Params.IncludeHidden
	}

	res, err := s.authorityFacts.CompareAuthorities(ctx, authorityfacts.CompareAuthoritiesInput{
		FieldKey:      req.Params.Field,
		LengthFt:      req.Params.LengthFt,
		VesselType:    vesselType,
		Taxpayer:      req.Params.Taxpayer,
		Use:           use,
		State:         state,
		IncludeHidden: includeHidden,
	})
	if _, e, ok := authorityFactsRefusal(err); ok {
		return CompareAuthorities400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}

	fieldsOut := make([]AuthorityFieldDefinition, 0, len(res.Fields))
	for _, fld := range res.Fields {
		fieldsOut = append(fieldsOut, authorityFieldOut(fld))
	}
	var fieldOut *AuthorityFieldDefinition
	if res.Field != nil {
		f := authorityFieldOut(*res.Field)
		fieldOut = &f
	}
	var vtOut *AuthorityCompareVesselType
	if res.VesselType != nil {
		v := AuthorityCompareVesselType(*res.VesselType)
		vtOut = &v
	}
	var stateOut *AuthorityCompareState
	if res.State != nil {
		st := AuthorityCompareState(*res.State)
		stateOut = &st
	}

	rowsOut := make([]AuthorityCompareRow, 0, len(res.Rows))
	for _, r := range res.Rows {
		var valPtr *json.RawMessage
		if len(r.Value) > 0 {
			v := json.RawMessage(r.Value)
			valPtr = &v
		}
		var srcKind *AuthoritySourceKind
		if r.SourceKind != nil {
			sk := AuthoritySourceKind(*r.SourceKind)
			srcKind = &sk
		}
		rowsOut = append(rowsOut, AuthorityCompareRow{
			Geoid:              r.Geoid,
			Name:               r.Name,
			State:              r.State,
			Slug:               r.Slug,
			AuthorityName:      r.AuthorityName,
			Active:             r.Active,
			Hidden:             r.Hidden,
			Status:             AuthorityCompareStatus(r.Status),
			CalculatedCents:    r.CalculatedCents,
			Seasonal:           r.Seasonal,
			RatePeriod:         r.RatePeriod,
			RateBasis:          r.RateBasis,
			MatchCount:         r.MatchCount,
			TotalApprovedCount: r.TotalApprovedCount,
			Value:              valPtr,
			Qualifiers:         researchQualifiersStructOut(r.Qualifiers),
			SourceUrl:          r.SourceURL,
			SourceKind:         srcKind,
			LastConfirmedAt:    r.LastConfirmedAt,
		})
	}

	return CompareAuthorities200JSONResponse{
		Fields:        fieldsOut,
		Field:         fieldOut,
		LengthFt:      res.LengthFt,
		VesselType:    vtOut,
		Taxpayer:      res.Taxpayer,
		Use:           AuthorityCompareUse(res.Use),
		State:         stateOut,
		IncludeHidden: res.IncludeHidden,
		Rows:          rowsOut,
	}, nil
}
