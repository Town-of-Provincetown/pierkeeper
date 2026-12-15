package api

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
)

func mooringActor(ctx context.Context) *auth.Identity {
	id, _ := auth.IdentityFrom(ctx)
	return id
}

func mooringInspectionToAPI(in spatial.MooringInspection) MooringInspection {
	return MooringInspection{
		Id:                   in.ID,
		MooringId:            in.MooringID,
		InspectedAt:          in.InspectedAt.UTC(),
		InspectorName:        in.InspectorName,
		Result:               MooringInspectionResult(in.Result),
		Notes:                in.Notes,
		ReportDocumentId:     in.ReportDocumentID,
		RecordedByUserId:     in.RecordedByUserID,
		RecordedByIdentityId: in.RecordedByIdentityID,
		SupersededAt:         in.SupersededAt,
		SupersededById:       in.SupersededByID,
		CreatedAt:            in.CreatedAt.UTC(),
		UpdatedAt:            in.UpdatedAt.UTC(),
	}
}

func mooringInspectionSummaryToAPI(s spatial.InspectionSummary) MooringInspectionSummary {
	out := MooringInspectionSummary{
		MooringId:      s.MooringID,
		IntervalMonths: s.IntervalMonths,
		Status:         MooringInspectionStatus(s.Status),
		Passed:         s.Passed,
		Compliant:      s.Compliant,
		Overdue:        s.Overdue,
		NextDueAt:      s.NextDueAt,
	}
	if s.Latest != nil {
		latest := mooringInspectionToAPI(*s.Latest)
		out.Latest = &latest
	}
	return out
}

func parseRequiredTimestamp(raw *string, field, missingMsg, invalidMsg string) (time.Time, *ErrorResponse) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return time.Time{}, &ErrorResponse{
			Message: missingMsg,
			Field:   fieldPtr(field),
		}
	}
	s := strings.TrimSpace(*raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			if t.IsZero() {
				break
			}
			return t.UTC(), nil
		}
	}
	return time.Time{}, &ErrorResponse{
		Message: invalidMsg,
		Field:   fieldPtr(field),
	}
}

func parseInspectionTimestamp(raw *string) (time.Time, *ErrorResponse) {
	return parseRequiredTimestamp(raw, "inspectedAt", "Enter the inspection date.", "Enter a valid inspection date.")
}

func parseInspectionInput(b *MooringInspectionInput) (spatial.CreateInspectionInput, *ErrorResponse) {
	inspectedAt, errResp := parseInspectionTimestamp(b.InspectedAt)
	if errResp != nil {
		return spatial.CreateInspectionInput{}, errResp
	}
	var reportDocID *uuid.UUID
	if b.ReportDocumentId != nil {
		if *b.ReportDocumentId == uuid.Nil {
			return spatial.CreateInspectionInput{}, &ErrorResponse{
				Message: "Choose a valid report document for this mooring.",
				Field:   fieldPtr("reportDocumentId"),
			}
		}
		id := *b.ReportDocumentId
		reportDocID = &id
	}
	return spatial.CreateInspectionInput{
		InspectedAt:      inspectedAt,
		InspectorName:    b.InspectorName,
		Result:           b.Result,
		Notes:            strOrEmpty(b.Notes),
		ReportDocumentID: reportDocID,
	}, nil
}

func (s *Server) ListMooringInspections(ctx context.Context, req ListMooringInspectionsRequestObject) (ListMooringInspectionsResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return ListMooringInspections400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	includeSuperseded := req.Params.IncludeSuperseded != nil && *req.Params.IncludeSuperseded
	res, err := s.spatial.ListMooringInspectionsWithSummary(ctx, tid, req.Id, includeSuperseded, time.Now().UTC())
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return ListMooringInspections404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list mooring inspections", "err", err)
		return nil, err
	}
	inspections := make([]MooringInspection, 0, len(res.Inspections))
	for _, item := range res.Inspections {
		inspections = append(inspections, mooringInspectionToAPI(item))
	}
	return ListMooringInspections200JSONResponse{
		Summary:     mooringInspectionSummaryToAPI(res.Summary),
		Inspections: inspections,
	}, nil
}

func (s *Server) CreateMooringInspection(ctx context.Context, req CreateMooringInspectionRequestObject) (CreateMooringInspectionResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return CreateMooringInspection400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	in, errResp := parseInspectionInput(req.Body)
	if errResp != nil {
		return CreateMooringInspection400JSONResponse(*errResp), nil
	}
	res, err := s.spatial.CreateMooringInspectionWithSummary(ctx, tid, req.Id, mooringActor(ctx), in)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return CreateMooringInspection404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return CreateMooringInspection403Response{}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return CreateMooringInspection400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create mooring inspection", "err", err)
		return nil, err
	}
	return CreateMooringInspection200JSONResponse{
		Inspection: mooringInspectionToAPI(res.Inspection),
		Summary:    mooringInspectionSummaryToAPI(res.Summary),
	}, nil
}

func (s *Server) CorrectMooringInspection(ctx context.Context, req CorrectMooringInspectionRequestObject) (CorrectMooringInspectionResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return CorrectMooringInspection400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	if req.InspectionId == uuid.Nil {
		return CorrectMooringInspection400JSONResponse{Message: "Choose a valid mooring inspection.", Field: fieldPtr("inspectionId")}, nil
	}
	in, errResp := parseInspectionInput(req.Body)
	if errResp != nil {
		return CorrectMooringInspection400JSONResponse(*errResp), nil
	}
	res, err := s.spatial.CorrectMooringInspectionWithSummary(ctx, tid, req.Id, req.InspectionId, mooringActor(ctx), in)
	if errors.Is(err, spatial.ErrMooringNotFound) || errors.Is(err, spatial.ErrInspectionNotFound) {
		return CorrectMooringInspection404JSONResponse{Message: "We did not find that mooring inspection."}, nil
	}
	if errors.Is(err, spatial.ErrInspectionSuperseded) {
		return CorrectMooringInspection409JSONResponse{Message: "This inspection has already been superseded."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return CorrectMooringInspection403Response{}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return CorrectMooringInspection400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: correct mooring inspection", "err", err)
		return nil, err
	}
	return CorrectMooringInspection200JSONResponse{
		Inspection: mooringInspectionToAPI(res.Inspection),
		Summary:    mooringInspectionSummaryToAPI(res.Summary),
	}, nil
}

func parseBulkInspectionsRequest(b *BulkMooringInspectionsRequest) spatial.BulkInspectionInput {
	var out spatial.BulkInspectionInput
	var defaultRawDate *string
	if b.Defaults != nil {
		d := &spatial.BulkInspectionDefaults{
			InspectorName: b.Defaults.InspectorName,
			Result:        b.Defaults.Result,
			Notes:         b.Defaults.Notes,
		}
		if b.Defaults.ReportDocumentId != nil {
			id := *b.Defaults.ReportDocumentId
			d.ReportDocumentID = &id
		}
		defaultRawDate = b.Defaults.InspectedAt
		out.Defaults = d
	}

	out.Items = make([]spatial.BulkInspectionItem, 0, len(b.Items))
	for _, it := range b.Items {
		item := spatial.BulkInspectionItem{
			MooringID:             it.MooringId,
			InspectorName:         it.InspectorName,
			Result:                it.Result,
			Notes:                 it.Notes,
			ClearReportDocumentID: it.ClearReportDocumentId != nil && *it.ClearReportDocumentId,
		}
		if it.ReportDocumentId != nil {
			id := *it.ReportDocumentId
			item.ReportDocumentID = &id
		}

		rawDate := defaultRawDate
		if it.InspectedAt != nil {
			rawDate = it.InspectedAt
		}
		if rawDate != nil {
			parsed, errResp := parseInspectionTimestamp(rawDate)
			if errResp != nil {
				item.PreValidationError = &spatial.FieldError{
					Field:   "inspectedAt",
					Message: errResp.Message,
					Cause:   spatial.ErrInvalidMooring,
				}
			} else {
				item.InspectedAt = &parsed
			}
		}

		out.Items = append(out.Items, item)
	}
	return out
}

func (s *Server) bulkCreateMooringInspectionsCore(ctx context.Context, body *BulkMooringInspectionsRequest) (BulkMooringInspectionsResponse, *ErrorResponse, int, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return BulkMooringInspectionsResponse{}, nil, 0, errNoTenant
	}
	if body == nil {
		return BulkMooringInspectionsResponse{}, &ErrorResponse{
			Message: "Select at least one mooring.",
			Field:   fieldPtr("items"),
		}, 400, nil
	}
	in := parseBulkInspectionsRequest(body)
	res, err := s.spatial.BulkCreateMooringInspections(ctx, tid, mooringActor(ctx), in)
	if errors.Is(err, spatial.ErrForbidden) {
		return BulkMooringInspectionsResponse{}, nil, 403, nil
	}
	if r, ok := structureFieldError(err); ok {
		return BulkMooringInspectionsResponse{}, &r, 400, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: bulk create mooring inspections", "err", err)
		return BulkMooringInspectionsResponse{}, nil, 500, err
	}

	results := make([]BulkMooringInspectionItemResult, 0, len(res.Results))
	for _, r := range res.Results {
		apiRow := BulkMooringInspectionItemResult{
			MooringId: r.MooringID,
			Status:    BulkMooringInspectionResultStatus(r.Status),
		}
		if r.Inspection != nil {
			insp := mooringInspectionToAPI(*r.Inspection)
			apiRow.Inspection = &insp
		}
		if r.Summary != nil {
			sum := mooringInspectionSummaryToAPI(*r.Summary)
			apiRow.Summary = &sum
		}
		if r.Error != "" {
			msg := r.Error
			apiRow.Error = &msg
		}
		if r.Field != "" {
			f := r.Field
			apiRow.Field = &f
		}
		results = append(results, apiRow)
	}

	return BulkMooringInspectionsResponse{
		SavedCount: res.SavedCount,
		ErrorCount: res.ErrorCount,
		Results:    results,
	}, nil, 200, nil
}

func (s *Server) BulkCreateMooringInspections(ctx context.Context, req BulkCreateMooringInspectionsRequestObject) (BulkCreateMooringInspectionsResponseObject, error) {
	res, errResp, status, err := s.bulkCreateMooringInspectionsCore(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 403:
		return BulkCreateMooringInspections403Response{}, nil
	case 400:
		return BulkCreateMooringInspections400JSONResponse(*errResp), nil
	default:
		return BulkCreateMooringInspections200JSONResponse(res), nil
	}
}

func (s *Server) BulkRecordMooringInspections(ctx context.Context, req BulkRecordMooringInspectionsRequestObject) (BulkRecordMooringInspectionsResponseObject, error) {
	res, errResp, status, err := s.bulkCreateMooringInspectionsCore(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	switch status {
	case 403:
		return BulkRecordMooringInspections403Response{}, nil
	case 400:
		return BulkRecordMooringInspections400JSONResponse(*errResp), nil
	default:
		return BulkRecordMooringInspections200JSONResponse(res), nil
	}
}

func positionCheckToAPI(c spatial.PositionCheck) PositionCheck {
	var adoptedAt *time.Time
	if c.AdoptedAt != nil {
		t := c.AdoptedAt.UTC()
		adoptedAt = &t
	}
	return PositionCheck{
		Id:                   c.ID,
		MooringId:            c.MooringID,
		InspectionId:         c.InspectionID,
		ObservedGeom:         geomToMap(c.ObservedGeomJSON),
		AccuracyM:            c.AccuracyM,
		ObservedAt:           c.ObservedAt.UTC(),
		Source:               PositionCheckSource(c.Source),
		DistanceM:            c.DistanceM,
		ToleranceM:           c.ToleranceM,
		OffPosition:          c.OffPosition,
		AdoptedAt:            adoptedAt,
		AdoptedByUserId:      c.AdoptedByUserID,
		AdoptedByIdentityId:  c.AdoptedByIdentityID,
		RecordedByUserId:     c.RecordedByUserID,
		RecordedByIdentityId: c.RecordedByIdentityID,
		Notes:                c.Notes,
		CreatedAt:            c.CreatedAt.UTC(),
	}
}

func parsePositionCheckInput(b *PositionCheckInput) (spatial.PositionCheckInput, *ErrorResponse) {
	if b.ObservedGeom == nil {
		return spatial.PositionCheckInput{}, &ErrorResponse{
			Message: "observedGeom is required",
			Field:   fieldPtr("observedGeom"),
		}
	}
	observedAt, errResp := parseRequiredTimestamp(b.ObservedAt, "observedAt", "Enter the observation date.", "Enter a valid observation date.")
	if errResp != nil {
		return spatial.PositionCheckInput{}, errResp
	}
	var inspectionID *uuid.UUID
	if b.InspectionId != nil {
		if *b.InspectionId == uuid.Nil {
			return spatial.PositionCheckInput{}, &ErrorResponse{
				Message: "Choose a valid inspection for this mooring.",
				Field:   fieldPtr("inspectionId"),
			}
		}
		id := *b.InspectionId
		inspectionID = &id
	}
	return spatial.PositionCheckInput{
		ObservedGeomJSON: marshalGeom(*b.ObservedGeom),
		AccuracyM:        b.AccuracyM,
		ObservedAt:       &observedAt,
		Source:           strOrEmpty(b.Source),
		InspectionID:     inspectionID,
		Notes:            strOrEmpty(b.Notes),
	}, nil
}

func (s *Server) ListMooringPositionChecks(ctx context.Context, req ListMooringPositionChecksRequestObject) (ListMooringPositionChecksResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return ListMooringPositionChecks400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	rows, err := s.spatial.ListMooringPositionChecks(ctx, tid, req.Id)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return ListMooringPositionChecks404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: list mooring position checks", "err", err)
		return nil, err
	}
	out := make([]PositionCheck, 0, len(rows))
	for _, row := range rows {
		out = append(out, positionCheckToAPI(row))
	}
	return ListMooringPositionChecks200JSONResponse(out), nil
}

func (s *Server) CreateMooringPositionCheck(ctx context.Context, req CreateMooringPositionCheckRequestObject) (CreateMooringPositionCheckResponseObject, error) {
	tid, ok := adminTenant(ctx)
	if !ok || req.Body == nil {
		return nil, errNoTenant
	}
	if req.Id == uuid.Nil {
		return CreateMooringPositionCheck400JSONResponse{Message: "Choose a valid mooring.", Field: fieldPtr("id")}, nil
	}
	in, errResp := parsePositionCheckInput(req.Body)
	if errResp != nil {
		return CreateMooringPositionCheck400JSONResponse(*errResp), nil
	}
	chk, err := s.spatial.RecordPositionCheck(ctx, tid, req.Id, mooringActor(ctx), in)
	if errors.Is(err, spatial.ErrMooringNotFound) {
		return CreateMooringPositionCheck404JSONResponse{Message: "We did not find that mooring."}, nil
	}
	if errors.Is(err, spatial.ErrForbidden) {
		return CreateMooringPositionCheck403Response{}, nil
	}
	if errors.Is(err, spatial.ErrInspectionNotFound) {
		return CreateMooringPositionCheck400JSONResponse{
			Message: "Choose a valid inspection for this mooring.",
			Field:   fieldPtr("inspectionId"),
		}, nil
	}
	if r, ok := structureFieldError(err); ok {
		return CreateMooringPositionCheck400JSONResponse(r), nil
	}
	if err != nil {
		slog.ErrorContext(ctx, "api: create mooring position check", "err", err)
		return nil, err
	}
	return CreateMooringPositionCheck200JSONResponse(positionCheckToAPI(chk)), nil
}
