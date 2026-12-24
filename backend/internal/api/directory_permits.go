package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

var permitsDirectorySpec = DirectorySpec{
	Views:       []string{"needs_action", "payment_due", "active", "ending_soon", "all"},
	DefaultView: "needs_action",
	SortFields: map[string]DirectorySortSpec{
		"createdAt":    {Expr: "sort_created_at", IDExpr: "sort_id", DefaultDir: DirectorySortDesc},
		"holder":       {Expr: "LOWER(NULLIF(BTRIM(holder_name), ''))", IDExpr: "sort_id", DefaultDir: DirectorySortAsc},
		"type":         {Expr: "LOWER(permit_type_name)", IDExpr: "sort_id", DefaultDir: DirectorySortAsc},
		"status":       {Expr: "status", IDExpr: "sort_id", DefaultDir: DirectorySortAsc},
		"permitNumber": {Expr: "COALESCE(NULLIF(BTRIM(permit_number), ''), reference_str)", IDExpr: "sort_id", DefaultDir: DirectorySortAsc},
		"balance":      {Expr: "balance_cents", IDExpr: "sort_id", DefaultDir: DirectorySortDesc},
		"periodEnd":    {Expr: "period_end", IDExpr: "sort_id", DefaultDir: DirectorySortAsc},
	},
	DefaultSort: "createdAt",
	DefaultDir:  DirectorySortDesc,
	IDColumn:    "sort_id",
	FilterKeys:  []string{"type", "stage", "year"},
	FilterValues: map[string][]string{
		"stage": {
			"in_review",
			"waitlisted",
			"active",
			"pending_number",
			"payment_required",
			"payment_failed",
			"conditional",
			"expired",
			"revoked",
			"rejected",
			"withdrawn",
		},
	},
}

func formatDollarsCents(cents int) string {
	return fmt.Sprintf("$%.2f", float64(cents)/100.0)
}

func permitsDirectoryLaneAndNext(
	statusKind string,
	status string,
	permitNumber string,
	paymentState *string,
	balanceCents int,
	paidCents int,
	paymentFailed bool,
	waitlistPos *int,
	waitlistSize *int,
) (PermitsDirectoryItemLane, string) {
	if statusKind == "permit" {
		if status == "active" && paymentFailed {
			return PermitsDirectoryItemLaneAction, "Payment failed: follow up or cancel"
		}
		if status == "active" && permitNumber == "" {
			return PermitsDirectoryItemLaneAction, "Assign a permit number"
		}
		if status == "revoked" {
			return PermitsDirectoryItemLaneDone, "Permit revoked"
		}
		if status == "expired" {
			return PermitsDirectoryItemLaneDone, "Permit expired"
		}
		if paymentState != nil {
			switch *paymentState {
			case "open":
				paidNote := ""
				if paidCents > 0 {
					paidNote = fmt.Sprintf(" (%s paid)", formatDollarsCents(paidCents))
				}
				return PermitsDirectoryItemLanePayment, fmt.Sprintf("Payment required: %s due%s", formatDollarsCents(balanceCents), paidNote)
			case "refunded":
				return PermitsDirectoryItemLaneDone, "Permit issued; payment refunded"
			case "paid":
				return PermitsDirectoryItemLaneDone, "Permit issued and paid"
			}
		}
		return PermitsDirectoryItemLaneDone, "Permit issued"
	}

	switch status {
	case "submitted", "under_review":
		return PermitsDirectoryItemLaneAction, "Decide: approve, waitlist or reject"
	case "approved":
		return PermitsDirectoryItemLaneAction, "Approve to issue the permit"
	case "awaiting_applicant":
		return PermitsDirectoryItemLaneWaiting, "Waiting for the applicant to reply"
	case "proposed":
		return PermitsDirectoryItemLaneWaiting, "Waiting for the applicant to accept the proposed location"
	case "offered":
		return PermitsDirectoryItemLaneWaiting, "Waiting for the applicant to accept the offer"
	case "waitlisted":
		if waitlistPos != nil && waitlistSize != nil && *waitlistSize > 0 {
			return PermitsDirectoryItemLaneWaiting, fmt.Sprintf("On the waitlist (%d of %d)", *waitlistPos, *waitlistSize)
		}
		if waitlistPos != nil {
			return PermitsDirectoryItemLaneWaiting, fmt.Sprintf("On the waitlist (#%d)", *waitlistPos)
		}
		return PermitsDirectoryItemLaneWaiting, "On the waitlist"
	case "rejected":
		return PermitsDirectoryItemLaneDone, "Not approved"
	case "withdrawn":
		return PermitsDirectoryItemLaneDone, "Withdrawn by the applicant"
	case "granted":
		return PermitsDirectoryItemLaneDone, "Permit issued"
	default:
		return PermitsDirectoryItemLaneWaiting, strings.ReplaceAll(status, "_", " ")
	}
}

// ListPermitsDirectory returns a unified paged registry of applications and granted permits (#182, #201).
func (s *Server) ListPermitsDirectory(ctx context.Context, req ListPermitsDirectoryRequestObject) (ListPermitsDirectoryResponseObject, error) {
	_, _, preStatus := RequireTenantDirectoryContext(ctx)
	if preStatus == http.StatusUnauthorized {
		return ListPermitsDirectory401Response{}, nil
	}
	if preStatus == http.StatusForbidden {
		return ListPermitsDirectory403Response{}, nil
	}

	filters := map[string]string{}
	var typeUUID pgtype.UUID
	if req.Params.Type != nil {
		rawType := strings.TrimSpace(*req.Params.Type)
		if rawType != "" {
			parsed, err := uuid.Parse(rawType)
			if err != nil {
				return ListPermitsDirectory400JSONResponse{
					Message: "Permit type filter must be a valid ID.",
					Field:   fieldPtr("type"),
				}, nil
			}
			typeUUID = pgtype.UUID{Bytes: parsed, Valid: true}
			filters["type"] = parsed.String()
		}
	}

	var yearParam *int32
	if req.Params.Year != nil {
		rawYear := strings.TrimSpace(*req.Params.Year)
		if rawYear != "" {
			y, err := strconv.ParseInt(rawYear, 10, 32)
			if err != nil || y < 1900 || y > 2100 {
				return ListPermitsDirectory400JSONResponse{
					Message: "Year filter must be a four-digit year.",
					Field:   fieldPtr("year"),
				}, nil
			}
			v := int32(y)
			yearParam = &v
			filters["year"] = rawYear
		}
	}

	if req.Params.Stage != nil {
		filters["stage"] = strings.TrimSpace(*req.Params.Stage)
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

	var resp PermitsDirectoryPage
	status, fieldErr, err := WithTenantDirectoryTx(ctx, s, permitsDirectorySpec, raw, func(ctx context.Context, q *gen.Queries, _ tenancy.Tenant, _ *auth.Identity, query DirectoryQuery) error {
		qPattern := query.LikePattern()
		stageFilter := query.Filter("stage")

		counts, err := q.CountPermitsDirectoryViews(ctx, gen.CountPermitsDirectoryViewsParams{
			QPattern:    qPattern,
			TypeID:      typeUUID,
			YearFilter:  yearParam,
			StageFilter: stageFilter,
			ViewName:    query.View,
		})
		if err != nil {
			return err
		}

		rows, err := q.ListPermitsDirectoryPage(ctx, gen.ListPermitsDirectoryPageParams{
			SortKey:     query.Sort,
			SortDir:     string(query.Dir),
			OffsetRows:  query.Offset32(),
			LimitRows:   query.Limit32(),
			QPattern:    qPattern,
			TypeID:      typeUUID,
			YearFilter:  yearParam,
			StageFilter: stageFilter,
			ViewName:    query.View,
		})
		if err != nil {
			return err
		}

		typeRows, err := q.ListPermitsDirectoryTypeOptions(ctx)
		if err != nil {
			return err
		}
		permitTypes := make([]PermitsDirectoryTypeOption, 0, len(typeRows))
		for _, tr := range typeRows {
			permitTypes = append(permitTypes, PermitsDirectoryTypeOption{
				Id:   tr.ID,
				Name: tr.Name,
			})
		}

		yearRows, err := q.ListPermitsDirectoryYears(ctx)
		if err != nil {
			return err
		}
		years := make([]int, 0, len(yearRows))
		for _, yr := range yearRows {
			years = append(years, int(yr))
		}

		items := make([]PermitsDirectoryItem, 0, len(rows))
		for _, r := range rows {
			var key string
			if r.HasApplicationID {
				key = r.ApplicationID.String()
			} else {
				key = "permit-" + r.PermitID.String()
			}

			detailKey := r.PermitNumber
			if detailKey == "" && r.HasApplicationID {
				detailKey = r.ApplicationID.String()
			} else if detailKey == "" && r.HasPermitID {
				detailKey = r.PermitID.String()
			}
			href := "/console/permits/" + detailKey

			var paymentState *string
			if r.HasPaymentState {
				ps := r.PaymentState
				paymentState = &ps
			}

			var feeCents *int
			feeEstimated := false
			if r.BilledCents > 0 {
				v := int(r.BilledCents)
				feeCents = &v
			} else if r.HasApplicationID && r.ChargeCount == 0 {
				loa := 0.0
				if r.HasVesselLengthFt {
					loa = r.VesselLengthFt
				}
				est := billing.PermitFeeCents(r.PricingMode, int(r.TypePriceCents), loa, int(r.TypeMinimumChargeCents))
				feeCents = &est
				feeEstimated = true
			}

			var periodStart, periodEnd *openapi_types.Date
			if r.PeriodStart.Valid {
				d := openapi_types.Date{Time: r.PeriodStart.Time}
				periodStart = &d
			}
			if r.PeriodEnd.Valid {
				d := openapi_types.Date{Time: r.PeriodEnd.Time}
				periodEnd = &d
			}

			waitlistPos := hasIntPtr(r.HasWaitlistPos, r.WaitlistPos)
			waitlistSz := hasIntPtr(r.HasWaitlistPos && r.WaitlistSz > 0, r.WaitlistSz)

			lane, next := permitsDirectoryLaneAndNext(
				r.StatusKind,
				r.Status,
				r.PermitNumber,
				paymentState,
				int(r.BalanceCents),
				int(r.PaidCents),
				r.PaymentFailed,
				waitlistPos,
				waitlistSz,
			)

			items = append(items, PermitsDirectoryItem{
				Key:               key,
				Href:              href,
				ApplicationId:     hasUUIDPtr(r.HasApplicationID, r.ApplicationID),
				PermitId:          hasUUIDPtr(r.HasPermitID, r.PermitID),
				Reference:         optStringPtr(r.ReferenceStr),
				PermitNumber:      optStringPtr(r.PermitNumber),
				HolderUserId:      hasUUIDPtr(r.HasHolderUserID, r.HolderUserID),
				HolderName:        r.HolderName,
				HolderEmail:       r.HolderEmail,
				PermitTypeId:      r.PermitTypeID,
				PermitTypeName:    r.PermitTypeName,
				Status:            r.Status,
				StatusKind:        PermitsDirectoryItemStatusKind(r.StatusKind),
				ApplicationStatus: hasStringPtr(r.HasApplicationStatus, r.ApplicationStatus),
				Conditional:       r.Conditional,
				PaymentState:      paymentState,
				BalanceCents:      int(r.BalanceCents),
				FeeCents:          feeCents,
				FeeEstimated:      feeEstimated,
				PaidCents:         int(r.PaidCents),
				PaymentFailed:     r.PaymentFailed,
				Year:              hasIntPtr(r.HasRecordYear, r.RecordYear),
				PeriodStart:       periodStart,
				PeriodEnd:         periodEnd,
				SpotLabel:         optStringPtr(r.SpotLabel),
				MooringId:         hasUUIDPtr(r.HasMooringID, r.MooringID),
				MooringFieldId:    hasUUIDPtr(r.HasMooringFieldID, r.MooringFieldID),
				VesselId:          hasUUIDPtr(r.HasVesselID, r.VesselID),
				VesselName:        optStringPtr(r.VesselName),
				VesselLengthFt:    hasFloatPtr(r.HasVesselLengthFt, r.VesselLengthFt),
				IsMooring:         r.IsMooring,
				Lane:              lane,
				Next:              next,
				WaitlistPosition:  waitlistPos,
				WaitlistSize:      waitlistSz,
				CreatedAt:         r.SortCreatedAt.Time.UTC(),
			})
		}

		meta := BuildDirectoryMeta(query, int(counts.FilteredTotal), len(items), map[string]int{
			"needs_action": int(counts.NeedsActionCount),
			"payment_due":  int(counts.PaymentDueCount),
			"active":       int(counts.ActiveCount),
			"ending_soon":  int(counts.EndingSoonCount),
			"all":          int(counts.AllCount),
		})

		resp = PermitsDirectoryPage{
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
			FilterOptions: PermitsDirectoryFilterOptions{
				PermitTypes: permitTypes,
				Years:       years,
			},
		}
		return nil
	})
	if status == http.StatusUnauthorized {
		return ListPermitsDirectory401Response{}, nil
	}
	if status == http.StatusForbidden {
		return ListPermitsDirectory403Response{}, nil
	}
	if fieldErr != nil {
		return ListPermitsDirectory400JSONResponse(fieldErr.ErrorResponse()), nil
	}
	if err != nil {
		return nil, err
	}
	return ListPermitsDirectory200JSONResponse(resp), nil
}

func hasStringPtr(has bool, v string) *string {
	if !has {
		return nil
	}
	c := v
	return &c
}
