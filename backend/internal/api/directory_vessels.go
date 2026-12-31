package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

var vesselsDirectorySpec = DirectorySpec{
	Views:       []string{"all", "on_location", "insurance_needed", "removed"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"name":         {Expr: "LOWER(name)", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"owner":        {Expr: "LOWER(NULLIF(owner_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"loa":          {Expr: "length_ft", IDExpr: "id", DefaultDir: DirectorySortDesc},
		"registration": {Expr: "LOWER(NULLIF(registration_number, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"draft":        {Expr: "draft_ft", IDExpr: "id", DefaultDir: DirectorySortDesc},
	},
	DefaultSort: "name",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"type", "insurance", "location", "commercial"},
	FilterValues: map[string][]string{
		"insurance":  {"valid", "expiring", "expired", "missing", "not_needed"},
		"location":   {"on_location", "not_on_location"},
		"commercial": {"true", "false"},
	},
}

func optUUIDPtr(u pgtype.UUID) *openapi_types.UUID {
	if !u.Valid {
		return nil
	}
	v := uuid.UUID(u.Bytes)
	return &v
}

func optTSToPtr(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	t := ts.Time
	return &t
}

func optStringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullableFloat64(v any) *float64 {
	switch n := v.(type) {
	case nil:
		return nil
	case float64:
		val := n
		return &val
	case float32:
		val := float64(n)
		return &val
	case int64:
		val := float64(n)
		return &val
	default:
		return nil
	}
}

// ListVesselsDirectory lists vessels used in the path-resolved municipality (#181).
func (s *Server) ListVesselsDirectory(ctx context.Context, req ListVesselsDirectoryRequestObject) (ListVesselsDirectoryResponseObject, error) {
	filters := map[string]string{}
	var vesselTypeID pgtype.UUID
	if req.Params.Type != nil {
		filters["type"] = req.Params.Type.String()
		vesselTypeID = pgtype.UUID{Bytes: *req.Params.Type, Valid: true}
	}
	if req.Params.Insurance != nil {
		filters["insurance"] = string(*req.Params.Insurance)
	}
	if req.Params.Location != nil {
		filters["location"] = string(*req.Params.Location)
	}
	if req.Params.Commercial != nil {
		filters["commercial"] = string(*req.Params.Commercial)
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

	var resp VesselsDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, vesselsDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		pattern := query.LikePattern()
		insFilter := query.Filter("insurance")
		locFilter := query.Filter("location")
		commFilter := query.Filter("commercial")

		counts, err := q.CountVesselsDirectoryViews(ctx, gen.CountVesselsDirectoryViewsParams{
			QPattern:         pattern,
			VesselTypeID:     vesselTypeID,
			InsuranceFilter:  insFilter,
			LocationFilter:   locFilter,
			CommercialFilter: commFilter,
			ViewName:         query.View,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListVesselsDirectory(ctx, gen.ListVesselsDirectoryParams{
			ViewName:         query.View,
			SortKey:          query.Sort,
			SortDir:          string(query.Dir),
			OffsetRows:       query.Offset32(),
			LimitRows:        query.Limit32(),
			QPattern:         pattern,
			VesselTypeID:     vesselTypeID,
			InsuranceFilter:  insFilter,
			LocationFilter:   locFilter,
			CommercialFilter: commFilter,
		})
		if err != nil {
			return err
		}

		vesselIDs := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			vesselIDs = append(vesselIDs, r.ID)
		}

		locationsByVessel := make(map[uuid.UUID][]VesselsDirectoryLocation, len(rows))
		if len(vesselIDs) > 0 {
			locRows, err := q.ListVesselsDirectoryLocations(ctx, vesselIDs)
			if err != nil {
				return err
			}
			seenLocs := make(map[string]struct{}, len(locRows))
			for _, lr := range locRows {
				if !lr.VesselID.Valid {
					continue
				}
				vid := uuid.UUID(lr.VesselID.Bytes)
				var loc VesselsDirectoryLocation
				if lr.MooringID.Valid {
					mid := uuid.UUID(lr.MooringID.Bytes)
					loc = VesselsDirectoryLocation{
						Kind:         VesselsDirectoryLocationKindMooring,
						Label:        lr.MooringLabel,
						PermitId:     lr.PermitID,
						MooringId:    &mid,
						PermitNumber: lr.PermitNumber,
						Href:         "/console/moorings/" + mid.String(),
					}
				} else if lr.InventoryUnitID.Valid {
					uid := uuid.UUID(lr.InventoryUnitID.Bytes)
					loc = VesselsDirectoryLocation{
						Kind:            VesselsDirectoryLocationKindUnit,
						Label:           lr.UnitLabel,
						PermitId:        lr.PermitID,
						InventoryUnitId: &uid,
						PermitNumber:    lr.PermitNumber,
						Href:            "/console/permits/" + peoplePermitKey(lr.PermitNumber, lr.PermitID),
					}
				} else {
					continue
				}
				dedupKey := fmt.Sprintf("%s:%s:%s:%s", vid, lr.PermitID, loc.Kind, loc.Label)
				if _, exists := seenLocs[dedupKey]; exists {
					continue
				}
				seenLocs[dedupKey] = struct{}{}
				locationsByVessel[vid] = append(locationsByVessel[vid], loc)
			}
		}

		items := make([]VesselsDirectoryItem, 0, len(rows))
		for _, r := range rows {
			fv := map[string]any{}
			if len(r.FieldValues) > 0 {
				if err := json.Unmarshal(r.FieldValues, &fv); err != nil {
					return err
				}
			}
			locs := locationsByVessel[r.ID]
			if locs == nil {
				locs = []VesselsDirectoryLocation{}
			}
			var expDate *openapi_types.Date
			if r.InsuranceExpiryDate.Valid {
				d := openapi_types.Date{Time: r.InsuranceExpiryDate.Time}
				expDate = &d
			}
			var removedAt = optTSToPtr(r.RemovedAt)
			items = append(items, VesselsDirectoryItem{
				Id:                  r.ID,
				IdentityId:          optUUIDPtr(r.IdentityID),
				OwnerMemberId:       optUUIDPtr(r.OwnerMemberID),
				OwnerName:           optStringPtr(r.OwnerName),
				OwnerEmail:          r.OwnerEmail,
				VesselTypeId:        r.VesselTypeID,
				TypeName:            r.TypeName,
				Name:                r.Name,
				LengthFt:            r.LengthFt,
				Commercial:          r.Commercial,
				RegistrationNumber:  optStringPtr(r.RegistrationNumber),
				TownPermitNumber:    optStringPtr(r.TownPermitNumber),
				HullId:              optStringPtr(r.HullID),
				DocumentationNumber: optStringPtr(r.DocumentationNumber),
				SerialNumber:        optStringPtr(r.SerialNumber),
				DraftFt:             nullableFloat64(r.DraftFt),
				MakeModel:           optStringPtr(r.MakeModel),
				InsuranceStatus:     VesselsDirectoryInsuranceStatus(r.InsuranceStatus),
				InsuranceExpiryDate: expDate,
				InsurancePolicyId:   optUUIDPtr(r.InsurancePolicyID),
				Locations:           locs,
				HeroPhotoId:         optUUIDPtr(r.HeroPhotoID),
				RemovedAt:           removedAt,
				FieldValues:         fv,
			})
		}

		viewCounts := map[string]int{
			"all":              int(counts.AllCount),
			"on_location":      int(counts.OnLocationCount),
			"insurance_needed": int(counts.InsuranceNeededCount),
			"removed":          int(counts.RemovedCount),
		}
		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), viewCounts)
		resp = VesselsDirectoryPage{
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
	if status == 401 {
		return ListVesselsDirectory401Response{}, nil
	}
	if status == 403 {
		return ListVesselsDirectory403Response{}, nil
	}
	if fieldErr != nil {
		return ListVesselsDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListVesselsDirectory200JSONResponse(resp), nil
}
