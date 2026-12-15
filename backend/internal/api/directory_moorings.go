package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

const (
	defaultMooringsMapCap = 1000
	maxMooringsMapCap     = 2000
)

var mooringsDirectorySpec = DirectorySpec{
	Views:       []string{"all", "assigned", "available", "inspection_due", "off_position"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"label":          {Expr: "LOWER(NULLIF(label, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"holder":         {Expr: "LOWER(NULLIF(holder_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"vessel":         {Expr: "LOWER(NULLIF(vessel_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"nextInspection": {Expr: "next_inspection_due_at", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"depth":          {Expr: "COALESCE(survey_depth_m, measured_depth_m)", IDExpr: "id", DefaultDir: DirectorySortDesc},
		"ratedCapacity":  {Expr: "rated_capacity_ft", IDExpr: "id", DefaultDir: DirectorySortDesc},
	},
	DefaultSort: "label",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"field", "useClass", "status", "physicalState", "inspection"},
	FilterValues: map[string][]string{
		"status":        {"available", "applied_for", "assigned", "inactive", "expired_reserved", "expired", "removed", "derelict"},
		"physicalState": {"unknown", "planned", "set_in_service", "out_of_water", "damaged", "derelict", "removed"},
		"inspection":    {"due", "overdue", "passed", "needs_work", "failed", "uninspected"},
	},
}

type parsedMooringsFilters struct {
	qPattern            string
	fieldFilter         string
	fieldID             pgtype.UUID
	useClassFilter      string
	statusFilter        string
	physicalStateFilter string
	inspectionFilter    string
}

func parseMooringsDirectoryFilters(query DirectoryQuery) (parsedMooringsFilters, *DirectoryQueryError) {
	out := parsedMooringsFilters{
		qPattern:            query.LikePattern(),
		statusFilter:        query.Filter("status"),
		physicalStateFilter: query.Filter("physicalState"),
		inspectionFilter:    query.Filter("inspection"),
	}

	rawField := query.Filter("field")
	switch {
	case rawField == "":
	case rawField == "outside":
		out.fieldFilter = "outside"
	default:
		fid, err := uuid.Parse(rawField)
		if err != nil {
			return parsedMooringsFilters{}, &DirectoryQueryError{
				Field:   "field",
				Message: "Select a valid field filter.",
			}
		}
		out.fieldFilter = "id"
		out.fieldID = pgtype.UUID{Bytes: fid, Valid: true}
	}

	rawUseClass := strings.TrimSpace(query.Filter("useClass"))
	if rawUseClass != "" {
		if utf8.RuneCountInString(rawUseClass) > 120 {
			return parsedMooringsFilters{}, &DirectoryQueryError{
				Field:   "useClass",
				Message: "Use class filter must be at most 120 characters.",
			}
		}
		out.useClassFilter = rawUseClass
	}

	return out, nil
}

func hasUUIDPtr(has bool, id uuid.UUID) *openapi_types.UUID {
	if !has {
		return nil
	}
	v := openapi_types.UUID(id)
	return &v
}

func hasFloatPtr(has bool, v float64) *float64 {
	if !has {
		return nil
	}
	c := v
	return &c
}

func hasTSPtr(has bool, ts pgtype.Timestamptz) *time.Time {
	if !has || !ts.Valid {
		return nil
	}
	t := ts.Time.UTC()
	return &t
}

func numericFloatPtr(n pgtype.Numeric) *float64 {
	if !n.Valid {
		return nil
	}
	fv, err := n.Float64Value()
	if err != nil || !fv.Valid {
		return nil
	}
	v := fv.Float64
	return &v
}

func resolveMooringDirectoryDepth(hasSurvey bool, surveyDepth float64, measuredDepth *float64) *float64 {
	if hasSurvey {
		v := surveyDepth
		return &v
	}
	if measuredDepth != nil {
		v := *measuredDepth
		return &v
	}
	return nil
}

func parseMooringsMapCap(rawCap *int) (int, *DirectoryQueryError) {
	if rawCap == nil {
		return defaultMooringsMapCap, nil
	}
	if *rawCap < 1 || *rawCap > maxMooringsMapCap {
		return 0, &DirectoryQueryError{
			Field:   "cap",
			Message: fmt.Sprintf("Map feature cap must be from 1 to %d.", maxMooringsMapCap),
		}
	}
	return *rawCap, nil
}

// ListMooringsDirectory returns a paged, filtered, and sorted directory of moorings for the resolved municipality (#247).
func (s *Server) ListMooringsDirectory(ctx context.Context, req ListMooringsDirectoryRequestObject) (ListMooringsDirectoryResponseObject, error) {
	filters := map[string]string{}
	if req.Params.Field != nil {
		filters["field"] = *req.Params.Field
	}
	if req.Params.UseClass != nil {
		filters["useClass"] = *req.Params.UseClass
	}
	if req.Params.Status != nil {
		filters["status"] = string(*req.Params.Status)
	}
	if req.Params.PhysicalState != nil {
		filters["physicalState"] = string(*req.Params.PhysicalState)
	}
	if req.Params.Inspection != nil {
		filters["inspection"] = string(*req.Params.Inspection)
	}

	var dir *DirectorySortDirection
	if req.Params.Dir != nil {
		v := DirectorySortDirection(*req.Params.Dir)
		dir = &v
	}
	raw := DirectoryRawParams{
		Page:     req.Params.Page,
		PageSize: req.Params.PageSize,
		Q:        req.Params.Q,
		View:     req.Params.View,
		Sort:     req.Params.Sort,
		Dir:      dir,
		Filters:  filters,
	}

	tenant, _, authStatus := RequireTenantDirectoryContext(ctx)
	if authStatus == http.StatusUnauthorized {
		return ListMooringsDirectory401Response{}, nil
	}
	if authStatus == http.StatusForbidden {
		return ListMooringsDirectory403Response{}, nil
	}
	preQuery, preErr := ParseDirectoryParams(raw, mooringsDirectorySpec)
	if preErr != nil {
		return ListMooringsDirectory400JSONResponse(preErr.ErrorResponse()), nil
	}
	parsedFilters, filterErr := parseMooringsDirectoryFilters(preQuery)
	if filterErr != nil {
		return ListMooringsDirectory400JSONResponse(filterErr.ErrorResponse()), nil
	}

	var resp MooringsDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, mooringsDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		counts, err := q.CountMooringsDirectoryViews(ctx, gen.CountMooringsDirectoryViewsParams{
			QPattern:            parsedFilters.qPattern,
			FieldFilter:         parsedFilters.fieldFilter,
			FieldID:             parsedFilters.fieldID,
			UseClassFilter:      parsedFilters.useClassFilter,
			StatusFilter:        parsedFilters.statusFilter,
			PhysicalStateFilter: parsedFilters.physicalStateFilter,
			InspectionFilter:    parsedFilters.inspectionFilter,
			ViewName:            query.View,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListMooringsDirectory(ctx, gen.ListMooringsDirectoryParams{
			ViewName:            query.View,
			SortKey:             query.Sort,
			SortDir:             string(query.Dir),
			OffsetRows:          query.Offset32(),
			LimitRows:           query.Limit32(),
			QPattern:            parsedFilters.qPattern,
			FieldFilter:         parsedFilters.fieldFilter,
			FieldID:             parsedFilters.fieldID,
			UseClassFilter:      parsedFilters.useClassFilter,
			StatusFilter:        parsedFilters.statusFilter,
			PhysicalStateFilter: parsedFilters.physicalStateFilter,
			InspectionFilter:    parsedFilters.inspectionFilter,
		})
		if err != nil {
			return err
		}

		useClasses, err := q.ListMooringsDirectoryUseClasses(ctx)
		if err != nil {
			return err
		}
		if useClasses == nil {
			useClasses = []string{}
		}

		items := make([]MooringsDirectoryItem, 0, len(rows))
		for _, r := range rows {
			var geomObj map[string]any
			if err := json.Unmarshal([]byte(r.GeomJson), &geomObj); err != nil {
				return fmt.Errorf("directory_moorings: decode geometry: %w", err)
			}

			items = append(items, MooringsDirectoryItem{
				Id:                       r.ID,
				Label:                    r.Label,
				Geom:                     geomObj,
				ReservedRadiusM:          r.ReservedRadiusM,
				FieldId:                  hasUUIDPtr(r.HasFieldID, r.FieldID),
				FieldName:                optStringPtr(r.FieldName),
				Status:                   MooringTenureState(r.DerivedTenure),
				Tenure:                   MooringTenureState(r.DerivedTenure),
				PhysicalState:            MooringPhysicalState(r.PhysicalState),
				UseClass:                 optStringPtr(r.UseClass),
				Season:                   optStringPtr(r.Season),
				HolderUserId:             hasUUIDPtr(r.HasHolderUserID, r.HolderUserID),
				HolderName:               optStringPtr(r.HolderName),
				HolderEmail:              optStringPtr(r.HolderEmail),
				PermitId:                 hasUUIDPtr(r.HasPermitID, r.PermitID),
				PermitNumber:             optStringPtr(r.PermitNumber),
				VesselId:                 hasUUIDPtr(r.HasVesselID, r.VesselID),
				VesselName:               optStringPtr(r.VesselName),
				VesselLoaFt:              hasFloatPtr(r.HasVesselLoaFt, r.VesselLoaFt),
				InspectionState:          MooringsDirectoryInspectionState(r.InspectionState),
				LastInspectedAt:          optTSToPtr(r.LastInspectedAt),
				NextInspectionDueAt:      hasTSPtr(r.HasNextInspectionDueAt, r.NextInspectionDueAt),
				InspectionOverdue:        r.InspectionOverdue,
				OffPosition:              r.IsOffPosition,
				LatestPositionDistanceM:  hasFloatPtr(r.HasLatestPositionDistanceM, r.LatestPositionDistanceM),
				LatestPositionObservedAt: optTSToPtr(r.LatestPositionObservedAt),
				DepthMllwM:               resolveMooringDirectoryDepth(r.HasSurveyDepthM, r.SurveyDepthM, r.MeasuredDepthM),
				RatedCapacityFt:          numericFloatPtr(r.RatedCapacityFt),
			})
		}

		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), map[string]int{
			"all":            int(counts.AllCount),
			"assigned":       int(counts.AssignedCount),
			"available":      int(counts.AvailableCount),
			"inspection_due": int(counts.InspectionDueCount),
			"off_position":   int(counts.OffPositionCount),
		})
		_ = tenant

		resp = MooringsDirectoryPage{
			Items:      items,
			UseClasses: useClasses,
			Meta: DirectoryPageMeta{
				Page:       meta.Page,
				PageSize:   meta.PageSize,
				Total:      meta.Total,
				From:       meta.From,
				To:         meta.To,
				View:       meta.View,
				Sort:       meta.Sort,
				Dir:        DirectorySortDir(meta.Dir),
				ViewCounts: meta.ViewCounts,
			},
		}
		return nil
	})
	if status == http.StatusUnauthorized {
		return ListMooringsDirectory401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListMooringsDirectory403Response{}, nil
	}
	if fieldErr != nil {
		return ListMooringsDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListMooringsDirectory200JSONResponse(resp), nil
}

// ListMooringsDirectoryMap returns GeoJSON mooring features matching directory filters with explicit truncation metadata (#247).
func (s *Server) ListMooringsDirectoryMap(ctx context.Context, req ListMooringsDirectoryMapRequestObject) (ListMooringsDirectoryMapResponseObject, error) {
	filters := map[string]string{}
	if req.Params.Field != nil {
		filters["field"] = *req.Params.Field
	}
	if req.Params.UseClass != nil {
		filters["useClass"] = *req.Params.UseClass
	}
	if req.Params.Status != nil {
		filters["status"] = string(*req.Params.Status)
	}
	if req.Params.PhysicalState != nil {
		filters["physicalState"] = string(*req.Params.PhysicalState)
	}
	if req.Params.Inspection != nil {
		filters["inspection"] = string(*req.Params.Inspection)
	}

	raw := DirectoryRawParams{
		Q:       req.Params.Q,
		View:    req.Params.View,
		Filters: filters,
	}

	_, _, authStatus := RequireTenantDirectoryContext(ctx)
	if authStatus == http.StatusUnauthorized {
		return ListMooringsDirectoryMap401Response{}, nil
	}
	if authStatus == http.StatusForbidden {
		return ListMooringsDirectoryMap403Response{}, nil
	}
	preQuery, preErr := ParseDirectoryParams(raw, mooringsDirectorySpec)
	if preErr != nil {
		return ListMooringsDirectoryMap400JSONResponse(preErr.ErrorResponse()), nil
	}
	parsedFilters, filterErr := parseMooringsDirectoryFilters(preQuery)
	if filterErr != nil {
		return ListMooringsDirectoryMap400JSONResponse(filterErr.ErrorResponse()), nil
	}
	capVal, capErr := parseMooringsMapCap(req.Params.Cap)
	if capErr != nil {
		return ListMooringsDirectoryMap400JSONResponse(capErr.ErrorResponse()), nil
	}

	var resp MooringsDirectoryMapResponse
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, mooringsDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		rows, err := q.ListMooringsDirectoryMap(ctx, gen.ListMooringsDirectoryMapParams{
			CapLimit:            int32(capVal),
			QPattern:            parsedFilters.qPattern,
			FieldFilter:         parsedFilters.fieldFilter,
			FieldID:             parsedFilters.fieldID,
			UseClassFilter:      parsedFilters.useClassFilter,
			StatusFilter:        parsedFilters.statusFilter,
			PhysicalStateFilter: parsedFilters.physicalStateFilter,
			InspectionFilter:    parsedFilters.inspectionFilter,
			ViewName:            query.View,
		})
		if err != nil {
			return err
		}

		features := make([]map[string]any, 0, len(rows))
		total := 0
		if len(rows) > 0 {
			total = int(rows[0].TotalCount)
		}
		for _, r := range rows {
			var geomObj map[string]any
			if err := json.Unmarshal([]byte(r.GeomJson), &geomObj); err != nil {
				return fmt.Errorf("directory_moorings_map: decode geometry: %w", err)
			}
			props := map[string]any{
				"id":                r.ID.String(),
				"label":             r.Label,
				"status":            r.DerivedTenure,
				"tenure":            r.DerivedTenure,
				"physicalState":     r.PhysicalState,
				"inspectionState":   r.InspectionState,
				"inspectionOverdue": r.InspectionOverdue,
				"offPosition":       r.IsOffPosition,
			}
			if r.ReservedRadiusM != nil {
				props["reservedRadiusM"] = *r.ReservedRadiusM
			}
			if r.HasFieldID {
				props["fieldId"] = r.FieldID.String()
			}
			if r.FieldName != "" {
				props["fieldName"] = r.FieldName
			}
			if r.UseClass != "" {
				props["useClass"] = r.UseClass
			}
			if depth := resolveMooringDirectoryDepth(r.HasSurveyDepthM, r.SurveyDepthM, r.MeasuredDepthM); depth != nil {
				props["depthMllwM"] = *depth
			}
			if capFt := numericFloatPtr(r.RatedCapacityFt); capFt != nil {
				props["ratedCapacityFt"] = *capFt
			}
			if nextDue := hasTSPtr(r.HasNextInspectionDueAt, r.NextInspectionDueAt); nextDue != nil {
				props["nextInspectionDueAt"] = *nextDue
			}
			if r.DerivedTenure == "assigned" {
				if r.HasHolderUserID {
					props["holderUserId"] = r.HolderUserID.String()
				}
				if r.HolderName != "" {
					props["holderName"] = r.HolderName
				}
				if r.HolderEmail != "" {
					props["holderEmail"] = r.HolderEmail
					props["ownerEmail"] = r.HolderEmail
				}
				if r.PermitNumber != "" {
					props["permitNumber"] = r.PermitNumber
				}
				if r.VesselName != "" {
					props["vesselName"] = r.VesselName
				}
				if r.HasVesselLoaFt {
					props["vesselLoaFt"] = r.VesselLoaFt
				}
			}
			features = append(features, map[string]any{
				"type":       "Feature",
				"geometry":   geomObj,
				"properties": props,
			})
		}

		resp = MooringsDirectoryMapResponse{
			Type:      FeatureCollection,
			Cap:       capVal,
			Total:     total,
			Truncated: total > len(features),
			Features:  features,
		}
		return nil
	})
	if status == http.StatusUnauthorized {
		return ListMooringsDirectoryMap401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListMooringsDirectoryMap403Response{}, nil
	}
	if fieldErr != nil {
		return ListMooringsDirectoryMap400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListMooringsDirectoryMap200JSONResponse(resp), nil
}
