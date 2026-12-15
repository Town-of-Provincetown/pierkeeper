package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

var errInventoryRootNotFound = errors.New("inventory root not found")

var inventoryRecordsDirectorySpec = DirectorySpec{
	Views:       []string{"all", "open", "shared", "retired"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"place":  {Expr: "LOWER(NULLIF(unit_title, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"holder": {Expr: "LOWER(NULLIF(holder_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"term":   {Expr: "period_end", IDExpr: "id", DefaultDir: DirectorySortAsc},
	},
	DefaultSort: "place",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"site", "permitType", "status"},
	FilterValues: map[string][]string{
		"status": {"open", "taken", "retired"},
	},
}

// ListInventoryRecords lists non-removed unit records under one root for a municipality (#183).
func (s *Server) ListInventoryRecords(ctx context.Context, req ListInventoryRecordsRequestObject) (ListInventoryRecordsResponseObject, error) {
	filters := map[string]string{}
	var siteID pgtype.UUID
	if req.Params.Site != nil {
		filters["site"] = req.Params.Site.String()
		siteID = pgtype.UUID{Bytes: *req.Params.Site, Valid: true}
	}
	var permitTypeID pgtype.UUID
	if req.Params.PermitType != nil {
		filters["permitType"] = req.Params.PermitType.String()
		permitTypeID = pgtype.UUID{Bytes: *req.Params.PermitType, Valid: true}
	}
	if req.Params.Status != nil {
		filters["status"] = string(*req.Params.Status)
	}

	var rawDir *DirectorySortDirection
	if req.Params.Dir != nil {
		d := DirectorySortDirection(*req.Params.Dir)
		rawDir = &d
	}

	raw := DirectoryRawParams{
		Page:     req.Params.Page,
		PageSize: req.Params.PageSize,
		Q:        req.Params.Q,
		View:     req.Params.View,
		Sort:     req.Params.Sort,
		Dir:      rawDir,
		Filters:  filters,
	}

	var resp InventoryRecordsPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, inventoryRecordsDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		rootRow, err := q.GetInventoryDirectoryRoot(ctx, req.RootId)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInventoryRootNotFound
		}
		if err != nil {
			return err
		}

		traitRows, err := q.ListInventoryTraitDefs(ctx, pgtype.UUID{Bytes: req.RootId, Valid: true})
		if err != nil {
			return err
		}
		traitDefs := make([]InventoryTraitDef, 0, len(traitRows))
		for _, td := range traitRows {
			var opts []string
			if len(td.Options) > 0 {
				if err := json.Unmarshal(td.Options, &opts); err != nil {
					return fmt.Errorf("directory_inventory: decode trait options: %w", err)
				}
			}
			if opts == nil {
				opts = []string{}
			}
			traitDefs = append(traitDefs, InventoryTraitDef{
				RootId:    td.RootID,
				Key:       td.Key,
				Label:     td.Label,
				FieldType: InventoryTraitDefFieldType(td.FieldType),
				Options:   opts,
				Position:  int(td.Position),
			})
		}

		siteRows, err := q.ListInventoryDirectorySites(ctx, req.RootId)
		if err != nil {
			return err
		}
		sites := make([]InventoryRecordsSiteOption, 0, len(siteRows))
		for _, sr := range siteRows {
			sites = append(sites, InventoryRecordsSiteOption{
				Id:     sr.ID,
				Name:   sr.Name,
				Label:  sr.Label,
				Active: sr.Active,
			})
		}

		ptRows, err := q.ListInventoryDirectoryPermitTypes(ctx, req.RootId)
		if err != nil {
			return err
		}
		permitTypes := make([]InventoryRecordsPermitTypeOption, 0, len(ptRows))
		for _, ptr := range ptRows {
			permitTypes = append(permitTypes, InventoryRecordsPermitTypeOption{
				Id:   ptr.ID,
				Name: ptr.Name,
				Slug: ptr.Slug,
			})
		}

		qPattern := query.LikePattern()
		statusFilter := query.Filter("status")

		counts, err := q.CountInventoryRecordsViews(ctx, gen.CountInventoryRecordsViewsParams{
			ViewName:     query.View,
			RootID:       req.RootId,
			QPattern:     qPattern,
			SiteID:       siteID,
			PermitTypeID: permitTypeID,
			StatusFilter: statusFilter,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListInventoryRecords(ctx, gen.ListInventoryRecordsParams{
			ViewName:     query.View,
			SortKey:      query.Sort,
			SortDir:      string(query.Dir),
			OffsetRows:   query.Offset32(),
			LimitRows:    query.Limit32(),
			RootID:       req.RootId,
			QPattern:     qPattern,
			SiteID:       siteID,
			PermitTypeID: permitTypeID,
			StatusFilter: statusFilter,
		})
		if err != nil {
			return err
		}

		items := make([]InventoryRecordItem, 0, len(rows))
		for _, r := range rows {
			traitsMap := map[string]any{}
			if len(r.Traits) > 0 {
				if err := json.Unmarshal(r.Traits, &traitsMap); err != nil {
					return fmt.Errorf("directory_inventory: decode traits: %w", err)
				}
			}
			if traitsMap == nil {
				traitsMap = map[string]any{}
			}

			var ptList []InventoryRecordsPermitTypeOption
			if len(r.PermitTypesJson) > 0 {
				if err := json.Unmarshal(r.PermitTypesJson, &ptList); err != nil {
					return fmt.Errorf("directory_inventory: decode permit types: %w", err)
				}
			}
			if ptList == nil {
				ptList = []InventoryRecordsPermitTypeOption{}
			}

			var markerPoint *[]float64
			if r.HasMarker {
				pts := []float64{r.MarkerLng, r.MarkerLat}
				markerPoint = &pts
			}

			var holder *InventoryRecordHolder
			if r.HasPermitID && r.HasHolderUserID {
				h := InventoryRecordHolder{
					PermitId:     r.PermitID,
					PermitNumber: r.PermitNumber,
					HolderUserId: r.HolderUserID,
					Name:         r.HolderName,
					Email:        r.HolderEmail,
					Shared:       r.IsShared,
				}
				if r.HasPeriodStart && r.PeriodStart.Valid {
					d := openapi_types.Date{Time: r.PeriodStart.Time}
					h.PeriodStart = &d
				}
				if r.HasPeriodEnd && r.PeriodEnd.Valid {
					d := openapi_types.Date{Time: r.PeriodEnd.Time}
					h.PeriodEnd = &d
				}
				holder = &h
			}

			var vessel *InventoryRecordVessel
			if r.HasVesselID {
				vessel = &InventoryRecordVessel{
					Id:       r.VesselID,
					Name:     r.VesselName,
					LengthFt: hasFloatPtr(r.HasVesselLengthFt, r.VesselLengthFt),
				}
			}

			items = append(items, InventoryRecordItem{
				Id:                r.ID,
				ParentId:          hasUUIDPtr(r.HasParentID, r.ParentID),
				RootId:            r.RootID,
				Name:              r.Name,
				Code:              r.Code,
				Title:             r.UnitTitle,
				PathLabel:         r.PathLabel,
				SiteId:            hasUUIDPtr(r.HasSiteID, r.SiteID),
				SiteName:          optStringPtr(r.SiteName),
				Active:            r.Active,
				EffectiveActive:   r.EffectiveActive,
				RetiredByAncestor: r.RetiredByAncestor,
				Status:            InventoryRecordStatus(r.DerivedStatus),
				Capacity:          int(r.UnitCapacity),
				Unlimited:         r.Unlimited,
				HeldCount:         int(r.HeldCount),
				AvailableCount:    int(r.AvailableCount),
				GpsSource:         InventoryRecordGpsSource(r.GpsSource),
				GpsMissing:        r.GpsMissing,
				MarkerPoint:       markerPoint,
				Traits:            traitsMap,
				PermitTypes:       ptList,
				Holder:            holder,
				Vessel:            vessel,
			})
		}

		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), map[string]int{
			"all":     int(counts.AllCount),
			"open":    int(counts.OpenCount),
			"shared":  int(counts.SharedCount),
			"retired": int(counts.RetiredCount),
		})

		resp = InventoryRecordsPage{
			Root: InventoryRecordsRootSummary{
				Id:     rootRow.ID,
				Name:   rootRow.Name,
				Slug:   rootRow.Slug,
				Active: rootRow.Active,
			},
			TraitDefs:   traitDefs,
			Sites:       sites,
			PermitTypes: permitTypes,
			Items:       items,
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
		return ListInventoryRecords401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListInventoryRecords403Response{}, nil
	}
	if fieldErr != nil {
		return ListInventoryRecords400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if errors.Is(err, errInventoryRootNotFound) {
		return ListInventoryRecords404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ListInventoryRecords200JSONResponse(resp), nil
}

// GetInventoryPlaceDetail returns full detail context for one inventory unit (#221).
func (s *Server) GetInventoryPlaceDetail(ctx context.Context, req GetInventoryPlaceDetailRequestObject) (GetInventoryPlaceDetailResponseObject, error) {
	tenant, _, authStatus := RequireTenantDirectoryContext(ctx)
	if authStatus == http.StatusUnauthorized {
		return GetInventoryPlaceDetail401Response{}, nil
	}
	if authStatus == http.StatusForbidden {
		return GetInventoryPlaceDetail403Response{}, nil
	}

	var resp InventoryPlaceDetail
	err := s.store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
		nodeRow, err := q.GetInventoryPlaceDetailNode(ctx, req.Id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInventoryRootNotFound
		}
		if err != nil {
			return err
		}

		traitRows, err := q.ListInventoryTraitDefs(ctx, pgtype.UUID{Bytes: nodeRow.RootID, Valid: true})
		if err != nil {
			return err
		}
		traitDefs := make([]InventoryTraitDef, 0, len(traitRows))
		for _, td := range traitRows {
			var opts []string
			if len(td.Options) > 0 {
				if err := json.Unmarshal(td.Options, &opts); err != nil {
					return fmt.Errorf("directory_inventory: decode place trait options: %w", err)
				}
			}
			if opts == nil {
				opts = []string{}
			}
			traitDefs = append(traitDefs, InventoryTraitDef{
				RootId:    td.RootID,
				Key:       td.Key,
				Label:     td.Label,
				FieldType: InventoryTraitDefFieldType(td.FieldType),
				Options:   opts,
				Position:  int(td.Position),
			})
		}

		permitRows, err := q.ListInventoryPlacePermits(ctx, req.Id)
		if err != nil {
			return err
		}
		activePermits := make([]InventoryPlacePermit, 0, len(permitRows))
		pastPermits := make([]InventoryPlacePermit, 0)
		vessels := make([]InventoryPlaceVessel, 0)
		seenVessels := make(map[uuid.UUID]struct{})

		for _, pr := range permitRows {
			var periodStart, periodEnd *openapi_types.Date
			if pr.HasPeriodStart && pr.PeriodStart.Valid {
				d := openapi_types.Date{Time: pr.PeriodStart.Time}
				periodStart = &d
			}
			if pr.HasPeriodEnd && pr.PeriodEnd.Valid {
				d := openapi_types.Date{Time: pr.PeriodEnd.Time}
				periodEnd = &d
			}

			item := InventoryPlacePermit{
				PermitId:       pr.PermitID,
				PermitNumber:   pr.PermitNumber,
				PermitTypeId:   pr.PermitTypeID,
				PermitTypeName: pr.PermitTypeName,
				Status:         pr.Status,
				Conditional:    pr.Conditional,
				HolderUserId:   pr.HolderUserID,
				HolderName:     pr.HolderName,
				HolderEmail:    pr.HolderEmail,
				HolderPhone:    pr.HolderPhone,
				PeriodStart:    periodStart,
				PeriodEnd:      periodEnd,
				VesselId:       hasUUIDPtr(pr.HasVesselID, pr.VesselID),
				VesselName:     optStringPtr(pr.VesselName),
				VesselTypeName: optStringPtr(pr.VesselTypeName),
				VesselLengthFt: hasFloatPtr(pr.HasVesselLengthFt, pr.VesselLengthFt),
			}
			if pr.Status == "active" {
				activePermits = append(activePermits, item)
				if pr.HasVesselID {
					if _, dup := seenVessels[pr.VesselID]; !dup {
						seenVessels[pr.VesselID] = struct{}{}
						vessels = append(vessels, InventoryPlaceVessel{
							Id:           pr.VesselID,
							Name:         pr.VesselName,
							TypeName:     pr.VesselTypeName,
							LengthFt:     hasFloatPtr(pr.HasVesselLengthFt, pr.VesselLengthFt),
							PermitId:     pr.PermitID,
							PermitNumber: pr.PermitNumber,
						})
					}
				}
			} else {
				pastPermits = append(pastPermits, item)
			}
		}

		appRows, err := q.ListInventoryPlacePendingApplications(ctx, req.Id)
		if err != nil {
			return err
		}
		pendingApps := make([]InventoryPlaceApplication, 0, len(appRows))
		for _, ar := range appRows {
			pendingApps = append(pendingApps, InventoryPlaceApplication{
				ApplicationId:     ar.ApplicationID,
				ApplicationNumber: int(ar.ApplicationNumber),
				Status:            ar.Status,
				PermitTypeId:      ar.PermitTypeID,
				PermitTypeName:    ar.PermitTypeName,
				ApplicantUserId:   ar.ApplicantUserID,
				ApplicantName:     ar.ApplicantName,
				ApplicantEmail:    ar.ApplicantEmail,
				CreatedAt:         ar.CreatedAt.Time.UTC(),
				VesselId:          hasUUIDPtr(ar.HasVesselID, ar.VesselID),
				VesselName:        optStringPtr(ar.VesselName),
			})
		}

		actRows, err := q.ListInventoryPlaceActivity(ctx, req.Id)
		if err != nil {
			return err
		}
		activity := make([]InventoryPlaceActivityItem, 0, len(actRows))
		for _, af := range actRows {
			activity = append(activity, InventoryPlaceActivityItem{
				Id:            af.ID,
				Kind:          af.Kind,
				Category:      af.Category,
				ActorName:     af.ActorName,
				Summary:       af.Summary,
				RecordedAt:    af.RecordedAt.Time.UTC(),
				PermitId:      hasUUIDPtr(af.HasPermitID, af.PermitID),
				ApplicationId: hasUUIDPtr(af.HasApplicationID, af.ApplicationID),
			})
		}

		var ancestors []InventoryPlaceAncestor
		if len(nodeRow.AncestorsJson) > 0 {
			if err := json.Unmarshal(nodeRow.AncestorsJson, &ancestors); err != nil {
				return fmt.Errorf("directory_inventory: decode ancestors: %w", err)
			}
		}
		if ancestors == nil {
			ancestors = []InventoryPlaceAncestor{}
		}

		var permitTypes []InventoryRecordsPermitTypeOption
		if len(nodeRow.PermitTypesJson) > 0 {
			if err := json.Unmarshal(nodeRow.PermitTypesJson, &permitTypes); err != nil {
				return fmt.Errorf("directory_inventory: decode place permit types: %w", err)
			}
		}
		if permitTypes == nil {
			permitTypes = []InventoryRecordsPermitTypeOption{}
		}

		traitsMap := map[string]any{}
		if len(nodeRow.Traits) > 0 {
			if err := json.Unmarshal(nodeRow.Traits, &traitsMap); err != nil {
				return fmt.Errorf("directory_inventory: decode place traits: %w", err)
			}
		}
		if traitsMap == nil {
			traitsMap = map[string]any{}
		}

		var markerPoint *[]float64
		if nodeRow.HasMarker {
			pts := []float64{nodeRow.MarkerLng, nodeRow.MarkerLat}
			markerPoint = &pts
		}

		var geomMap *map[string]any
		if nodeRow.GeomJson != "" {
			gm := geomToMap(nodeRow.GeomJson)
			geomMap = &gm
		}

		resp = InventoryPlaceDetail{
			Root: InventoryRecordsRootSummary{
				Id:     nodeRow.RootID,
				Name:   nodeRow.RootName,
				Slug:   nodeRow.RootSlug,
				Active: nodeRow.RootActive,
			},
			Node: InventoryPlaceNode{
				Id:                  nodeRow.ID,
				ParentId:            hasUUIDPtr(nodeRow.HasParentID, nodeRow.ParentID),
				RootId:              nodeRow.RootID,
				Kind:                nodeRow.Kind,
				Name:                nodeRow.Name,
				Code:                nodeRow.Code,
				Title:               nodeRow.UnitTitle,
				PathLabel:           nodeRow.FullPathLabel,
				Ancestors:           ancestors,
				Active:              nodeRow.Active,
				EffectiveActive:     nodeRow.EffectiveActive,
				RetiredByAncestor:   nodeRow.RetiredByAncestor,
				RetiredAncestorName: optStringPtr(nodeRow.RetiredAncestorName),
				Status:              InventoryRecordStatus(nodeRow.DerivedStatus),
				Capacity:            int(nodeRow.UnitCapacity),
				Unlimited:           nodeRow.Unlimited,
				HeldCount:           int(nodeRow.HeldCount),
				AvailableCount:      int(nodeRow.AvailableCount),
				GpsSource:           InventoryRecordGpsSource(nodeRow.GpsSource),
				GpsMissing:          nodeRow.GpsMissing,
				InheritedFromName:   optStringPtr(nodeRow.InheritedFromName),
				MarkerPoint:         markerPoint,
				Geom:                geomMap,
				Traits:              traitsMap,
				Photos:              []InventoryPhoto{},
			},
			TraitDefs:           traitDefs,
			PermitTypes:         permitTypes,
			ActivePermits:       activePermits,
			PastPermits:         pastPermits,
			PendingApplications: pendingApps,
			Vessels:             vessels,
			Activity:            activity,
		}
		return nil
	})
	if errors.Is(err, errInventoryRootNotFound) {
		return GetInventoryPlaceDetail404Response{}, nil
	}
	if err != nil {
		return nil, err
	}
	if s.attachments != nil {
		atts, attErr := s.attachments.ListForEntity(ctx, tenant.ID, attachments.EntityInventoryNode, req.Id)
		if attErr != nil {
			return nil, attErr
		}
		photos := make([]InventoryPhoto, 0, len(atts))
		for _, a := range atts {
			photos = append(photos, attachmentToInventoryPhoto(a))
		}
		resp.Node.Photos = photos
	}
	return GetInventoryPlaceDetail200JSONResponse(resp), nil
}

