package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

var areasDirectorySpec = DirectorySpec{
	Views:       []string{"all", "mooring_fields", "restricted", "archived"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"name":     {Expr: "LOWER(NULLIF(btrim(name), ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"kind":     {Expr: "kind", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"moorings": {Expr: "mooring_count", IDExpr: "id", DefaultDir: DirectorySortDesc},
		"waiting":  {Expr: "waiting_count", IDExpr: "id", DefaultDir: DirectorySortDesc},
	},
	DefaultSort: "name",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"kind", "waitlist", "geometry"},
	FilterValues: map[string][]string{
		"kind":     {"mooring_field", "restricted_area"},
		"waitlist": {"open", "closed"},
		"geometry": {"has_geometry", "missing"},
	},
}

func hasIntPtr(has bool, v int32) *int {
	if !has {
		return nil
	}
	c := int(v)
	return &c
}

func hasBoolPtr(has bool, v bool) *bool {
	if !has {
		return nil
	}
	c := v
	return &c
}

// ListAreasDirectory returns a paged, filtered, and sorted directory of mooring fields and restricted areas (#185).
func (s *Server) ListAreasDirectory(ctx context.Context, req ListAreasDirectoryRequestObject) (ListAreasDirectoryResponseObject, error) {
	filters := map[string]string{}
	if req.Params.Kind != nil {
		filters["kind"] = string(*req.Params.Kind)
	}
	if req.Params.Waitlist != nil {
		filters["waitlist"] = string(*req.Params.Waitlist)
	}
	if req.Params.Geometry != nil {
		filters["geometry"] = string(*req.Params.Geometry)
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

	var resp AreasDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, areasDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		qPattern := query.LikePattern()
		kindFilter := query.Filter("kind")
		waitlistFilter := query.Filter("waitlist")
		geometryFilter := query.Filter("geometry")

		counts, err := q.CountAreasDirectoryViews(ctx, gen.CountAreasDirectoryViewsParams{
			QPattern:       qPattern,
			KindFilter:     kindFilter,
			WaitlistFilter: waitlistFilter,
			GeometryFilter: geometryFilter,
			ViewName:       query.View,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListAreasDirectoryPage(ctx, gen.ListAreasDirectoryPageParams{
			QPattern:       qPattern,
			KindFilter:     kindFilter,
			WaitlistFilter: waitlistFilter,
			GeometryFilter: geometryFilter,
			ViewName:       query.View,
			SortKey:        query.Sort,
			SortDir:        string(query.Dir),
			OffsetRows:     query.Offset32(),
			LimitRows:      query.Limit32(),
		})
		if err != nil {
			return err
		}

		items := make([]AreasDirectoryItem, 0, len(rows))
		for _, r := range rows {
			items = append(items, AreasDirectoryItem{
				Id:                    r.ID,
				Kind:                  AreaDirectoryKind(r.Kind),
				Name:                  r.Name,
				HarborName:            optStringPtr(r.HarborName),
				HasGeometry:           r.HasGeometry,
				AreaSqM:               hasFloatPtr(r.HasAreaSqM, r.AreaSqM),
				CentroidLng:           hasFloatPtr(r.HasCentroidLng, r.CentroidLng),
				CentroidLat:           hasFloatPtr(r.HasCentroidLat, r.CentroidLat),
				Archived:              r.Archived,
				RemovedAt:             optTSToPtr(r.RemovedAt),
				CreatedAt:             r.CreatedAt.Time.UTC(),
				MooringCount:          hasIntPtr(r.HasMooringCount, r.MooringCount),
				AssignedMooringCount:  hasIntPtr(r.HasAssignedMooringCount, r.AssignedMooringCount),
				AvailableMooringCount: hasIntPtr(r.HasAvailableMooringCount, r.AvailableMooringCount),
				WaitlistOpen:          hasBoolPtr(r.HasWaitlistOpen, r.WaitlistOpen),
				WaitingCount:          hasIntPtr(r.HasWaitingCount, r.WaitingCount),
				MinDepthM:             hasFloatPtr(r.HasMinDepthM, r.MinDepthM),
				MaxDepthM:             hasFloatPtr(r.HasMaxDepthM, r.MaxDepthM),
			})
		}

		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), map[string]int{
			"all":            int(counts.AllCount),
			"mooring_fields": int(counts.MooringFieldsCount),
			"restricted":     int(counts.RestrictedCount),
			"archived":       int(counts.ArchivedCount),
		})

		resp = AreasDirectoryPage{
			Items: items,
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
		return ListAreasDirectory401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListAreasDirectory403Response{}, nil
	}
	if fieldErr != nil {
		return ListAreasDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListAreasDirectory200JSONResponse(resp), nil
}

// ListAreasDirectoryMap returns GeoJSON mooring field and restricted area features matching directory filters (#185, #204).
func (s *Server) ListAreasDirectoryMap(ctx context.Context, req ListAreasDirectoryMapRequestObject) (ListAreasDirectoryMapResponseObject, error) {
	filters := map[string]string{}
	if req.Params.Kind != nil {
		filters["kind"] = string(*req.Params.Kind)
	}
	if req.Params.Waitlist != nil {
		filters["waitlist"] = string(*req.Params.Waitlist)
	}
	if req.Params.Geometry != nil {
		filters["geometry"] = string(*req.Params.Geometry)
	}

	raw := DirectoryRawParams{
		Q:       req.Params.Q,
		View:    req.Params.View,
		Filters: filters,
	}

	_, _, authStatus := RequireTenantDirectoryContext(ctx)
	if authStatus == http.StatusUnauthorized {
		return ListAreasDirectoryMap401Response{}, nil
	}
	if authStatus == http.StatusForbidden {
		return ListAreasDirectoryMap403Response{}, nil
	}
	if _, preErr := ParseDirectoryParams(raw, areasDirectorySpec); preErr != nil {
		return ListAreasDirectoryMap400JSONResponse(preErr.ErrorResponse()), nil
	}
	capVal, capErr := parseMooringsMapCap(req.Params.Cap)
	if capErr != nil {
		return ListAreasDirectoryMap400JSONResponse(capErr.ErrorResponse()), nil
	}

	var resp AreasDirectoryMapResponse
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, areasDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		qPattern := query.LikePattern()
		kindFilter := query.Filter("kind")
		waitlistFilter := query.Filter("waitlist")
		geometryFilter := query.Filter("geometry")

		counts, err := q.CountAreasDirectoryViews(ctx, gen.CountAreasDirectoryViewsParams{
			QPattern:       qPattern,
			KindFilter:     kindFilter,
			WaitlistFilter: waitlistFilter,
			GeometryFilter: geometryFilter,
			ViewName:       query.View,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListAreasDirectoryMap(ctx, gen.ListAreasDirectoryMapParams{
			QPattern:       qPattern,
			KindFilter:     kindFilter,
			WaitlistFilter: waitlistFilter,
			GeometryFilter: geometryFilter,
			ViewName:       query.View,
			CapLimit:       int32(capVal),
		})
		if err != nil {
			return err
		}

		features := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			var geomObj map[string]any
			if err := json.Unmarshal([]byte(r.GeomJson), &geomObj); err != nil {
				return fmt.Errorf("directory_areas_map: decode geometry: %w", err)
			}
			props := map[string]any{
				"id":       r.ID.String(),
				"kind":     r.Kind,
				"name":     r.Name,
				"archived": r.Archived,
			}
			if r.HarborName != "" {
				props["harborName"] = r.HarborName
			}
			if r.HasAreaSqM {
				props["areaSqM"] = r.AreaSqM
			}
			if r.HasWaitlistOpen {
				props["waitlistOpen"] = r.WaitlistOpen
			}
			if r.HasWaitingCount {
				props["waitingCount"] = int(r.WaitingCount)
			}
			if r.HasMooringCount {
				props["mooringCount"] = int(r.MooringCount)
			}
			if r.HasAssignedMooringCount {
				props["assignedMooringCount"] = int(r.AssignedMooringCount)
			}
			if r.HasAvailableMooringCount {
				props["availableMooringCount"] = int(r.AvailableMooringCount)
			}
			features = append(features, map[string]any{
				"type":       "Feature",
				"geometry":   geomObj,
				"properties": props,
			})
		}

		mappedTotal := int(counts.MappedCount)
		resp = AreasDirectoryMapResponse{
			Type:                 AreasDirectoryMapResponseTypeFeatureCollection,
			Cap:                  capVal,
			Total:                int(counts.FilteredTotal),
			MappedTotal:          mappedTotal,
			MissingGeometryCount: int(counts.MissingGeometryCount),
			Truncated:            mappedTotal > len(features),
			Features:             features,
		}
		return nil
	})
	if status == http.StatusUnauthorized {
		return ListAreasDirectoryMap401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListAreasDirectoryMap403Response{}, nil
	}
	if fieldErr != nil {
		return ListAreasDirectoryMap400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListAreasDirectoryMap200JSONResponse(resp), nil
}

var errAreaNotFound = errors.New("area not found")

// GetAreaDetail returns full detail context for one mooring field or restricted area (#223).
func (s *Server) GetAreaDetail(ctx context.Context, req GetAreaDetailRequestObject) (GetAreaDetailResponseObject, error) {
	tenant, _, authStatus := RequireTenantDirectoryContext(ctx)
	if authStatus == http.StatusUnauthorized {
		return GetAreaDetail401Response{}, nil
	}
	if authStatus == http.StatusForbidden {
		return GetAreaDetail403Response{}, nil
	}
	if req.Kind != string(AreaDirectoryKindMooringField) && req.Kind != string(AreaDirectoryKindRestrictedArea) {
		return GetAreaDetail400JSONResponse{
			Message: "Area kind must be mooring_field or restricted_area.",
			Field:   fieldPtr("kind"),
		}, nil
	}

	var resp AreaDetail
	err := s.store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
		row, err := q.GetAreaDetailRecord(ctx, gen.GetAreaDetailRecordParams{
			AreaKind: req.Kind,
			AreaID:   req.Id,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return errAreaNotFound
		}
		if err != nil {
			return err
		}

		var geomPtr *map[string]any
		if row.HasGeometry && row.GeomJson != "" {
			var geomObj map[string]any
			if err := json.Unmarshal([]byte(row.GeomJson), &geomObj); err != nil {
				return fmt.Errorf("directory_areas_detail: decode geometry: %w", err)
			}
			geomPtr = &geomObj
		}

		var bboxPtr *[]float64
		if row.HasBbox {
			b := []float64{row.BboxWest, row.BboxSouth, row.BboxEast, row.BboxNorth}
			bboxPtr = &b
		}

		var countsPtr *AreaDetailMooringCounts
		if row.HasMooringCounts {
			countsPtr = &AreaDetailMooringCounts{
				Total:      int(row.TotalMoorings),
				Assigned:   int(row.AssignedMoorings),
				Available:  int(row.AvailableMoorings),
				AppliedFor: int(row.AppliedForMoorings),
				Expired:    int(row.ExpiredMoorings),
				Inactive:   int(row.InactiveMoorings),
				Other:      int(row.OtherMoorings),
			}
		}

		moorings := make([]AreaDetailMooring, 0)
		if row.Kind == string(AreaDirectoryKindMooringField) && row.HasGeometry {
			mRows, err := q.ListAreaDetailMoorings(ctx, row.ID)
			if err != nil {
				return err
			}
			moorings = make([]AreaDetailMooring, 0, len(mRows))
			for _, mr := range mRows {
				assigned := mr.Status == "assigned"
				var holderUserID, permitID, vesselID *openapi_types.UUID
				var holderName, holderEmail, permitNumber, vesselName *string
				var vesselLengthFt *float64
				if assigned {
					holderUserID = hasUUIDPtr(mr.HasHolderUserID, mr.HolderUserID)
					holderName = optStringPtr(mr.HolderName)
					holderEmail = optStringPtr(mr.HolderEmail)
					permitID = hasUUIDPtr(mr.HasPermitID, mr.PermitID)
					permitNumber = optStringPtr(mr.PermitNumber)
					vesselID = hasUUIDPtr(mr.HasVesselID, mr.VesselID)
					vesselName = optStringPtr(mr.VesselName)
					vesselLengthFt = hasFloatPtr(mr.HasVesselLengthFt, mr.VesselLengthFt)
				}
				moorings = append(moorings, AreaDetailMooring{
					Id:              mr.ID,
					Label:           mr.Label,
					Status:          mr.Status,
					PhysicalState:   mr.PhysicalState,
					HolderUserId:    holderUserID,
					HolderName:      holderName,
					HolderEmail:     holderEmail,
					PermitId:        permitID,
					PermitNumber:    permitNumber,
					VesselId:        vesselID,
					VesselName:      vesselName,
					VesselLengthFt:  vesselLengthFt,
					SurveyDepthM:    hasFloatPtr(mr.HasSurveyDepthM, mr.SurveyDepthM),
					MeasuredDepthM:  hasFloatPtr(mr.HasMeasuredDepthM, mr.MeasuredDepthM),
					RatedCapacityFt: hasFloatPtr(mr.HasRatedCapacityFt, mr.RatedCapacityFt),
					IsOffPosition:   mr.IsOffPosition,
				})
			}
		}

		waitlist := make([]AreaDetailWaitlistEntry, 0)
		if row.Kind == string(AreaDirectoryKindMooringField) {
			wRows, err := q.ListAreaDetailWaitlistEntries(ctx, row.ID)
			if err != nil {
				return err
			}
			waitlist = make([]AreaDetailWaitlistEntry, 0, len(wRows))
			for _, wr := range wRows {
				waitlist = append(waitlist, AreaDetailWaitlistEntry{
					ApplicationId:     wr.ApplicationID,
					ApplicationNumber: int(wr.ApplicationNumber),
					Reference:         wr.ReferenceStr,
					Status:            wr.Status,
					Position:          int(wr.Position),
					QueueSize:         int(wr.QueueSize),
					PermitTypeId:      wr.PermitTypeID,
					PermitTypeName:    wr.PermitTypeName,
					ApplicantUserId:   wr.ApplicantUserID,
					ApplicantName:     wr.ApplicantName,
					ApplicantEmail:    wr.ApplicantEmail,
					VesselId:          hasUUIDPtr(wr.HasVesselID, wr.VesselID),
					VesselName:        optStringPtr(wr.VesselName),
					VesselLengthFt:    hasFloatPtr(wr.HasVesselLengthFt, wr.VesselLengthFt),
					WaitlistedAt:      optTSToPtr(wr.WaitlistedAt),
					CreatedAt:         wr.CreatedAt.Time.UTC(),
				})
			}
		}

		aRows, err := q.ListAreaDetailActivity(ctx, gen.ListAreaDetailActivityParams{
			AreaKind: row.Kind,
			AreaID:   row.ID,
		})
		if err != nil {
			return err
		}
		activity := make([]AreaDetailActivityItem, 0, len(aRows))
		for _, ar := range aRows {
			detailMap := map[string]any{}
			if len(ar.Detail) > 0 {
				if err := json.Unmarshal(ar.Detail, &detailMap); err != nil {
					return fmt.Errorf("directory_areas_detail: decode activity detail: %w", err)
				}
				if detailMap == nil {
					detailMap = map[string]any{}
				}
			}
			activity = append(activity, AreaDetailActivityItem{
				Id:            ar.ID,
				OccurredAt:    ar.OccurredAt.Time.UTC(),
				RecordedAt:    ar.RecordedAt.Time.UTC(),
				Kind:          ar.Kind,
				Category:      ar.Category,
				Prominence:    ar.Prominence,
				ActorKind:     ar.ActorKind,
				ActorUserId:   hasUUIDPtr(ar.HasActorUserID, ar.ActorUserID),
				ActorName:     ar.ActorName,
				SubjectUserId: hasUUIDPtr(ar.HasSubjectUserID, ar.SubjectUserID),
				SubjectName:   ar.SubjectName,
				VesselId:      hasUUIDPtr(ar.HasVesselID, ar.VesselID),
				VesselName:    ar.VesselName,
				MooringId:     hasUUIDPtr(ar.HasMooringID, ar.MooringID),
				ApplicationId: hasUUIDPtr(ar.HasApplicationID, ar.ApplicationID),
				PermitId:      hasUUIDPtr(ar.HasPermitID, ar.PermitID),
				InvoiceId:     hasUUIDPtr(ar.HasInvoiceID, ar.InvoiceID),
				Summary:       ar.Summary,
				Link:          ar.Link,
				Detail:        detailMap,
			})
		}

		resp = AreaDetail{
			Area: AreaDetailRecord{
				Id:            row.ID,
				Kind:          AreaDirectoryKind(row.Kind),
				Name:          row.Name,
				HarborName:    row.HarborName,
				Archived:      row.Archived,
				RemovedAt:     optTSToPtr(row.RemovedAt),
				CreatedAt:     row.CreatedAt.Time.UTC(),
				HasGeometry:   row.HasGeometry,
				Geometry:      geomPtr,
				Bbox:          bboxPtr,
				CentroidLng:   hasFloatPtr(row.HasCentroid, row.CentroidLng),
				CentroidLat:   hasFloatPtr(row.HasCentroid, row.CentroidLat),
				AreaSqM:       hasFloatPtr(row.HasAreaSqM, row.AreaSqM),
				MinDepthM:     hasFloatPtr(row.HasMinDepthM, row.MinDepthM),
				MaxDepthM:     hasFloatPtr(row.HasMaxDepthM, row.MaxDepthM),
				WaitlistOpen:  hasBoolPtr(row.HasWaitlistOpen, row.WaitlistOpen),
				WaitingCount:  hasIntPtr(row.HasWaitingCount, row.WaitingCount),
				MooringCounts: countsPtr,
			},
			Moorings: moorings,
			Waitlist: waitlist,
			Activity: activity,
		}
		return nil
	})
	if errors.Is(err, errAreaNotFound) {
		return GetAreaDetail404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetAreaDetail200JSONResponse(resp), nil
}
