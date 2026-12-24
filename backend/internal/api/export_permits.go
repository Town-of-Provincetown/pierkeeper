package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// permitsExportColumns lists the ten authorized data columns for the Permits directory CSV export.
// UI-only columns such as "actions" are excluded.
var permitsExportColumns = csv.MustColumnSet(
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "record",
		Header: "Record",
		Value:  formatPermitExportRecord,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "holder",
		Header: "Holder",
		Value:  formatPermitExportHolder,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "type",
		Header: "Type",
		Value:  func(r gen.ExportPermitsDirectoryRow) string { return r.PermitTypeName },
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "stage",
		Header: "Stage",
		Value:  formatPermitExportStage,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "payment",
		Header: "Payment",
		Value:  formatPermitExportPayment,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "term",
		Header: "Term",
		Value:  formatPermitExportTerm,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "location",
		Header: "Location",
		Value:  func(r gen.ExportPermitsDirectoryRow) string { return r.SpotLabel },
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "vessel",
		Header: "Vessel",
		Value:  formatPermitExportVessel,
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "season",
		Header: "Season",
		// Season schema is pending (I37); always export blank and never infer from dates.
		Value: func(gen.ExportPermitsDirectoryRow) string { return "" },
	},
	csv.Column[gen.ExportPermitsDirectoryRow]{
		Key:    "rateClass",
		Header: "Rate class",
		// Rate class schema is pending (I38); always export blank and never infer.
		Value: func(gen.ExportPermitsDirectoryRow) string { return "" },
	},
)

type permitsExportFilterParams struct {
	qPattern    string
	view        string
	sortKey     string
	sortDir     string
	typeID      pgtype.UUID
	stageFilter string
	yearFilter  *int32
}

// handleExportPermitsDirectoryCSV streams filtered or selected Permits directory rows as CSV (#236).
func (s *Server) handleExportPermitsDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	var parsed permitsExportFilterParams
	csv.Serve(w, r, csv.Config[gen.ExportPermitsDirectoryRow]{
		Name:     "permits",
		Records:  "permits",
		Filename: permitsExportFilename(r),
		Store:    s.store,
		Columns:  permitsExportColumns,
		ValidateFilters: func(req csv.Request) error {
			var err error
			parsed, err = parsePermitsExportFilters(req)
			return err
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ExportPermitsDirectoryRow) error) error {
			selectedIDs := req.SelectedIDs
			if selectedIDs == nil {
				selectedIDs = []uuid.UUID{}
			}
			rows, err := q.ExportPermitsDirectory(ctx, gen.ExportPermitsDirectoryParams{
				SortKey:        parsed.sortKey,
				SortDir:        parsed.sortDir,
				HasSelectedIds: len(selectedIDs) > 0,
				SelectedIds:    selectedIDs,
				QPattern:       parsed.qPattern,
				TypeID:         parsed.typeID,
				YearFilter:     parsed.yearFilter,
				StageFilter:    parsed.stageFilter,
				ViewName:       parsed.view,
			})
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := emit(row); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func permitsExportFilename(r *http.Request) string {
	if r != nil {
		if t, ok := tenancy.FromContext(r.Context()); ok && t != nil {
			if slug := strings.TrimSpace(t.Slug); slug != "" {
				return slug + "-permits.csv"
			}
		}
	}
	return "permits.csv"
}

func parsePermitsExportFilters(req csv.Request) (permitsExportFilterParams, error) {
	out := permitsExportFilterParams{
		view:    permitsDirectorySpec.DefaultView,
		sortKey: permitsDirectorySpec.DefaultSort,
		sortDir: string(permitsDirectorySpec.DefaultDir),
	}

	if req.Filters == nil {
		return out, nil
	}

	f := req.Filters
	out.qPattern = permitsExportLikePattern(f.Q)

	if f.View != "" {
		if !slices.Contains(permitsDirectorySpec.Views, f.View) {
			return permitsExportFilterParams{}, &csv.ValidationError{
				Field:   "filters.view",
				Message: "Unknown directory view.",
			}
		}
		out.view = f.View
	}

	sortSpec := permitsDirectorySpec.SortFields[out.sortKey]
	if f.SortBy != "" {
		spec, ok := permitsDirectorySpec.SortFields[f.SortBy]
		if !ok {
			return permitsExportFilterParams{}, &csv.ValidationError{
				Field:   "filters.sortBy",
				Message: "Unknown sort field.",
			}
		}
		out.sortKey = f.SortBy
		sortSpec = spec
	}
	if sortSpec.DefaultDir != "" {
		out.sortDir = string(sortSpec.DefaultDir)
	}
	if f.SortDir != "" {
		out.sortDir = f.SortDir
	}

	if len(f.Criteria) == 0 {
		return out, nil
	}

	keys := make([]string, 0, len(f.Criteria))
	for k := range f.Criteria {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, key := range keys {
		rawVal := f.Criteria[key]
		switch key {
		case "type":
			if rawVal == nil {
				continue
			}
			s, ok := rawVal.(string)
			if !ok {
				return permitsExportFilterParams{}, &csv.ValidationError{
					Field:   "filters.criteria.type",
					Message: "Permit type filter must be a valid ID.",
				}
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			parsedID, err := uuid.Parse(s)
			if err != nil {
				return permitsExportFilterParams{}, &csv.ValidationError{
					Field:   "filters.criteria.type",
					Message: "Permit type filter must be a valid ID.",
				}
			}
			out.typeID = pgtype.UUID{Bytes: parsedID, Valid: true}

		case "stage":
			if rawVal == nil {
				continue
			}
			s, ok := rawVal.(string)
			if !ok {
				return permitsExportFilterParams{}, &csv.ValidationError{
					Field:   "filters.criteria.stage",
					Message: "Unknown stage filter value.",
				}
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if !slices.Contains(permitsDirectorySpec.FilterValues["stage"], s) {
				return permitsExportFilterParams{}, &csv.ValidationError{
					Field:   "filters.criteria.stage",
					Message: "Unknown stage filter value.",
				}
			}
			out.stageFilter = s

		case "year":
			if rawVal == nil {
				continue
			}
			yr, ok := parsePermitsExportYear(rawVal)
			if !ok {
				return permitsExportFilterParams{}, &csv.ValidationError{
					Field:   "filters.criteria.year",
					Message: "Year filter must be a four-digit year.",
				}
			}
			out.yearFilter = yr

		default:
			return permitsExportFilterParams{}, &csv.ValidationError{
				Field:   "filters.criteria." + key,
				Message: "Unknown filter criterion.",
			}
		}
	}

	return out, nil
}

func parsePermitsExportYear(raw any) (*int32, bool) {
	var y int
	switch v := raw.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, true
		}
		parsed, err := strconv.Atoi(s)
		if err != nil {
			return nil, false
		}
		y = parsed
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return nil, false
		}
		if v < 1900 || v > 2100 {
			return nil, false
		}
		y = int(v)
	case int:
		y = v
	case int32:
		y = int(v)
	case int64:
		if v < 1900 || v > 2100 {
			return nil, false
		}
		y = int(v)
	default:
		return nil, false
	}
	if y < 1900 || y > 2100 {
		return nil, false
	}
	v32 := int32(y) // #nosec G115 -- bounded to 1900..2100
	return &v32, true
}

func permitsExportLikePattern(raw string) string {
	q := strings.TrimSpace(raw)
	if q == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(q) + "%"
}

func formatPermitExportRecord(r gen.ExportPermitsDirectoryRow) string {
	var b strings.Builder
	switch {
	case r.PermitNumber != "":
		b.WriteString("Permit #")
		b.WriteString(r.PermitNumber)
	case r.ReferenceStr != "":
		b.WriteString("#")
		b.WriteString(r.ReferenceStr)
	default:
		b.WriteString("Permit record")
	}
	if r.StatusKind == "permit" && r.Status == "active" && r.PermitNumber == "" {
		b.WriteString(" (Pending #)")
	}
	if r.Conditional {
		b.WriteString(" (Conditional)")
	}
	return b.String()
}

func formatPermitExportHolder(r gen.ExportPermitsDirectoryRow) string {
	trimmedName := strings.TrimSpace(r.HolderName)
	trimmedEmail := strings.TrimSpace(r.HolderEmail)
	if trimmedName != "" && trimmedEmail != "" && !strings.EqualFold(trimmedName, trimmedEmail) {
		return r.HolderName + " (" + trimmedEmail + ")"
	}
	if trimmedName != "" {
		return r.HolderName
	}
	return trimmedEmail
}

func formatPermitExportStage(r gen.ExportPermitsDirectoryRow) string {
	stage := strings.ReplaceAll(strings.TrimSpace(r.Status), "_", " ")
	if r.HasWaitlistPos && r.WaitlistSz > 0 {
		return fmt.Sprintf("%s (#%d of %d)", stage, r.WaitlistPos, r.WaitlistSz)
	}
	return stage
}

func formatPermitExportPayment(r gen.ExportPermitsDirectoryRow) string {
	var statusPart string
	switch {
	case r.PaymentFailed:
		statusPart = "Payment failed"
	case r.HasPaymentState && r.PaymentState == "refunded":
		statusPart = "Refunded"
	case r.HasPaymentState && r.PaymentState == "open":
		statusPart = formatDollarsCents(int(r.BalanceCents)) + " due"
	case r.HasPaymentState && r.PaymentState == "paid":
		statusPart = "Paid"
	case r.HasPaymentState && r.PaymentState == "unbilled":
		statusPart = "Not billed"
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

	var feePart string
	if feeCents != nil {
		if feeEstimated {
			feePart = "Estimated fee " + formatDollarsCents(*feeCents)
		} else {
			feePart = "Fee " + formatDollarsCents(*feeCents)
		}
		if r.PaidCents > 0 && r.BalanceCents > 0 {
			feePart += " · " + formatDollarsCents(int(r.PaidCents)) + " paid · " + formatDollarsCents(int(r.BalanceCents)) + " due"
		}
	}

	switch {
	case statusPart != "" && feePart != "":
		return statusPart + " · " + feePart
	case statusPart != "":
		return statusPart
	default:
		return feePart
	}
}

func formatPermitExportTerm(r gen.ExportPermitsDirectoryRow) string {
	if r.PeriodStart.Valid || r.PeriodEnd.Valid {
		startStr := "—"
		if r.PeriodStart.Valid {
			startStr = r.PeriodStart.Time.UTC().Format("Jan 2, 2006")
		}
		endStr := "no expiry"
		if r.PeriodEnd.Valid {
			endStr = r.PeriodEnd.Time.UTC().Format("Jan 2, 2006")
		}
		return startStr + " – " + endStr
	}
	if r.HasRecordYear {
		return strconv.Itoa(int(r.RecordYear))
	}
	return ""
}

func formatPermitExportVessel(r gen.ExportPermitsDirectoryRow) string {
	if r.VesselName == "" {
		return ""
	}
	if r.HasVesselLengthFt {
		return fmt.Sprintf("%s (%s ft)", r.VesselName, strconv.FormatFloat(r.VesselLengthFt, 'f', -1, 64))
	}
	return r.VesselName
}
