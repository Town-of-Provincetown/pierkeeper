package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var waitlistDirectorySpec = DirectorySpec{
	Views:       []string{"all", "waitlisted", "offered"},
	DefaultView: "all",
	SortFields: map[string]DirectorySortSpec{
		"rank":         {Expr: "position", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"waitingSince": {Expr: "fs.waitlisted_at", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"applicant":    {Expr: "LOWER(NULLIF(applicant_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"vessel":       {Expr: "LOWER(NULLIF(vessel_name, ''))", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"queue":        {Expr: "LOWER(permit_type_name)", IDExpr: "id", DefaultDir: DirectorySortAsc},
		"status":       {Expr: "status", IDExpr: "id", DefaultDir: DirectorySortAsc},
	},
	DefaultSort: "rank",
	DefaultDir:  DirectorySortAsc,
	IDColumn:    "id",
	FilterKeys:  []string{"queue", "publicVisibility"},
	FilterValues: map[string][]string{
		"publicVisibility": {"visible", "suppressed", "redacted"},
	},
}

func decodeWaitlistPublicDetails(raw []byte) (bool, []WaitlistDirectoryItemRedactedFields) {
	suppressed := true
	redacted := []WaitlistDirectoryItemRedactedFields{}
	var pub struct {
		Suppressed     *bool    `json:"suppressed"`
		RedactedFields []string `json:"redactedFields"`
	}
	if json.Unmarshal(raw, &pub) == nil && pub.Suppressed != nil {
		suppressed = *pub.Suppressed
		for _, f := range pub.RedactedFields {
			redacted = append(redacted, WaitlistDirectoryItemRedactedFields(f))
		}
	}
	return suppressed, redacted
}

// ListWaitlistDirectory returns paged admin waitlists with full-queue FIFO rank computed before filtering and paging (#184).
func (s *Server) ListWaitlistDirectory(ctx context.Context, req ListWaitlistDirectoryRequestObject) (ListWaitlistDirectoryResponseObject, error) {
	tenantCtx, _, preStatus := RequireTenantDirectoryContext(ctx)
	if preStatus == http.StatusUnauthorized {
		return ListWaitlistDirectory401Response{}, nil
	}
	if preStatus == http.StatusForbidden {
		return ListWaitlistDirectory403JSONResponse{Message: "Administrator access required."}, nil
	}
	if !tenantCtx.AllowsWaitlists() {
		return ListWaitlistDirectory403JSONResponse{
			Message: "Waitlists are not enabled for this Authority.",
			Field:   fieldPtr("waitlists"),
		}, nil
	}

	filters := map[string]string{}
	var queueID pgtype.UUID
	if req.Params.Queue != nil {
		qStr := strings.TrimSpace(*req.Params.Queue)
		if qStr != "" {
			parsed, err := uuid.Parse(qStr)
			if err != nil {
				return ListWaitlistDirectory400JSONResponse{
					Message: "Queue filter must be a valid permit type ID.",
					Field:   fieldPtr("queue"),
				}, nil
			}
			filters["queue"] = parsed.String()
			queueID = pgtype.UUID{Bytes: parsed, Valid: true}
		}
	}
	if req.Params.PublicVisibility != nil {
		filters["publicVisibility"] = *req.Params.PublicVisibility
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

	var mooringFieldID pgtype.UUID
	if req.Params.MooringFieldId != nil {
		id := uuid.UUID(*req.Params.MooringFieldId)
		mooringFieldID = pgtype.UUID{Bytes: id, Valid: true}
	}

	var resp WaitlistDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, waitlistDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, tenant tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		publicEnabled, err := q.PublicWaitlistEnabled(ctx, tenant.ID)
		if err != nil {
			return err
		}

		queueRows, err := q.ListWaitlistQueues(ctx)
		if err != nil {
			return err
		}
		queues := make([]WaitlistQueueSummary, 0, len(queueRows))
		for _, qr := range queueRows {
			queues = append(queues, WaitlistQueueSummary{
				Id:              qr.ID,
				Name:            qr.Name,
				Slug:            qr.Slug,
				WaitlistMode:    qr.WaitlistMode,
				Active:          qr.Active,
				TotalCount:      int(qr.TotalCount),
				WaitlistedCount: int(qr.WaitlistedCount),
				OfferedCount:    int(qr.OfferedCount),
			})
		}

		qPattern := query.LikePattern()
		pubVisFilter := query.Filter("publicVisibility")

		counts, err := q.GetWaitlistDirectoryCounts(ctx, gen.GetWaitlistDirectoryCountsParams{
			ViewName:         query.View,
			QueueID:          queueID,
			MooringFieldID:   mooringFieldID,
			PublicVisibility: pubVisFilter,
			QPattern:         qPattern,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListWaitlistDirectoryPage(ctx, gen.ListWaitlistDirectoryPageParams{
			ViewName:         query.View,
			SortKey:          query.Sort,
			SortDir:          string(query.Dir),
			OffsetRows:       query.Offset32(),
			LimitRows:        query.Limit32(),
			QueueID:          queueID,
			MooringFieldID:   mooringFieldID,
			PublicVisibility: pubVisFilter,
			QPattern:         qPattern,
		})
		if err != nil {
			return err
		}

		items := make([]WaitlistDirectoryItem, 0, len(rows))
		for _, r := range rows {
			var waitlistedAt *time.Time
			if r.HasWaitlistedAt && r.WaitlistedAt.Valid {
				t := r.WaitlistedAt.Time.UTC()
				waitlistedAt = &t
			}
			suppressed, redacted := decodeWaitlistPublicDetails(r.PublicWaitlistDetails)
			items = append(items, WaitlistDirectoryItem{
				Id:                r.ID,
				ApplicationNumber: int(r.ApplicationNumber),
				CreatedAt:         r.CreatedAt.Time.UTC(),
				Reference:         r.ReferenceStr,
				Status:            WaitlistDirectoryItemStatus(r.Status),
				PermitTypeId:      r.PermitTypeID,
				PermitTypeName:    r.PermitTypeName,
				Position:          int(r.Position),
				QueueSize:         int(r.QueueSize),
				WaitlistedAt:      waitlistedAt,
				RejectedOffers:    int(r.RejectedOffers),
				ApplicantUserId:   r.ApplicantUserID,
				ApplicantName:     r.ApplicantName,
				ApplicantEmail:    r.ApplicantEmail,
				VesselId:          hasUUIDPtr(r.HasVesselID, r.VesselID),
				VesselName:        optStringPtr(r.VesselName),
				VesselTypeName:    optStringPtr(r.VesselTypeName),
				VesselLengthFt:    hasFloatPtr(r.HasVesselLengthFt, r.VesselLengthFt),
				Location: WaitlistDirectoryLocation{
					Id:        hasUUIDPtr(r.HasLocationID, r.LocationID),
					Kind:      WaitlistDirectoryLocationKind(r.LocationKind),
					Label:     r.LocationLabel,
					IsOffered: r.IsOfferedLocation,
				},
				Suppressed:     suppressed,
				RedactedFields: redacted,
			})
		}

		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), map[string]int{
			"all":        int(counts.AllCount),
			"waitlisted": int(counts.WaitlistedCount),
			"offered":    int(counts.OfferedCount),
		})

		resp = WaitlistDirectoryPage{
			Queues:        queues,
			PublicEnabled: publicEnabled,
			Items:         items,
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
		return ListWaitlistDirectory401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListWaitlistDirectory403JSONResponse{Message: "Administrator access required."}, nil
	}
	if fieldErr != nil {
		return ListWaitlistDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListWaitlistDirectory200JSONResponse(resp), nil
}
