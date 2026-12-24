package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const mooringExportMetersToFeet = 3.28084

type mooringExportRow struct {
	row       gen.ExportMooringsDirectoryRow
	depthUnit string
}

var mooringsExportColumns = csv.MustColumnSet(
	csv.Column[mooringExportRow]{
		Key:    "mooring",
		Header: "Mooring",
		Value:  formatMooringExportMooring,
	},
	csv.Column[mooringExportRow]{
		Key:    "holder",
		Header: "Holder",
		Value:  formatMooringExportHolder,
	},
	csv.Column[mooringExportRow]{
		Key:    "vessel",
		Header: "Vessel",
		Value:  formatMooringExportVessel,
	},
	csv.Column[mooringExportRow]{
		Key:    "useClass",
		Header: "Use class",
		Value: func(item mooringExportRow) string {
			return strings.TrimSpace(item.row.UseClass)
		},
	},
	csv.Column[mooringExportRow]{
		Key:    "nextInspection",
		Header: "Next inspection",
		Value:  formatMooringExportNextInspection,
	},
	csv.Column[mooringExportRow]{
		Key:    "status",
		Header: "Status",
		Value:  formatMooringExportStatus,
	},
	csv.Column[mooringExportRow]{
		Key:    "depth",
		Header: "Depth at MLLW",
		Value:  formatMooringExportDepth,
	},
	csv.Column[mooringExportRow]{
		Key:    "ratedCapacity",
		Header: "Rated to",
		Value:  formatMooringExportRatedCapacity,
	},
	csv.Column[mooringExportRow]{
		Key:    "anchor",
		Header: "Anchor",
		Value: func(mooringExportRow) string {
			// Leave anchor blank until tackle storage (#207) provides active anchor records.
			return ""
		},
	},
)

func formatMooringExportMooring(item mooringExportRow) string {
	label := strings.TrimSpace(item.row.Label)
	if label == "" {
		label = "(unlabeled)"
	}
	field := strings.TrimSpace(item.row.FieldName)
	if field == "" {
		field = "Outside fields"
	}
	return label + " (" + field + ")"
}

func formatMooringExportHolder(item mooringExportRow) string {
	if item.row.DerivedTenure != "assigned" {
		return ""
	}
	name := strings.TrimSpace(item.row.HolderName)
	email := strings.TrimSpace(item.row.HolderEmail)
	if name != "" && email != "" && !strings.EqualFold(name, email) {
		return name + " (" + email + ")"
	}
	if name != "" {
		return name
	}
	return email
}

func formatMooringExportVessel(item mooringExportRow) string {
	if item.row.DerivedTenure != "assigned" {
		return ""
	}
	name := strings.TrimSpace(item.row.VesselName)
	if name == "" {
		return ""
	}
	if item.row.HasVesselLoaFt {
		return fmt.Sprintf("%s (%s ft)", name, formatMooringExportFloat(item.row.VesselLoaFt))
	}
	return name
}

func formatMooringExportNextInspection(item mooringExportRow) string {
	label := mooringInspectionStateLabel(item.row.InspectionState)
	if item.row.InspectionState != "uninspected" && item.row.HasNextInspectionDueAt && item.row.NextInspectionDueAt.Valid {
		return label + " (" + item.row.NextInspectionDueAt.Time.UTC().Format("Jan 2, 2006") + ")"
	}
	return label
}

func formatMooringExportStatus(item mooringExportRow) string {
	out := "Tenure: " + mooringTenureStateLabel(item.row.DerivedTenure) +
		"; Physical: " + mooringPhysicalStateExportLabel(item.row.PhysicalState)
	if item.row.IsOffPosition {
		out += "; Off position"
	}
	return out
}

func formatMooringExportDepth(item mooringExportRow) string {
	depthM := resolveMooringDirectoryDepth(item.row.HasSurveyDepthM, item.row.SurveyDepthM, item.row.MeasuredDepthM)
	if depthM == nil {
		return ""
	}
	unit := "ft"
	val := *depthM * mooringExportMetersToFeet
	if item.depthUnit == "m" {
		unit = "m"
		val = *depthM
	}
	if val == 0 {
		val = 0
	}
	return fmt.Sprintf("%.1f %s", val, unit)
}

func formatMooringExportRatedCapacity(item mooringExportRow) string {
	capFt := numericFloatPtr(item.row.RatedCapacityFt)
	if capFt == nil {
		return ""
	}
	return formatMooringExportFloat(*capFt) + " ft"
}

func formatMooringExportFloat(v float64) string {
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func mooringInspectionStateLabel(state string) string {
	switch state {
	case "passed":
		return "Passed"
	case "due":
		return "Due"
	case "needs_work":
		return "Needs work"
	case "overdue":
		return "Overdue"
	case "failed":
		return "Failed"
	default:
		return "Uninspected"
	}
}

func mooringTenureStateLabel(state string) string {
	switch state {
	case "available":
		return "Available"
	case "applied_for":
		return "Applied for"
	case "assigned":
		return "Assigned"
	case "inactive":
		return "Inactive"
	case "expired_reserved":
		return "Expired – reserved"
	case "expired":
		return "Expired"
	case "removed":
		return "Removed"
	case "derelict":
		return "Derelict"
	default:
		return state
	}
}

func mooringPhysicalStateExportLabel(state string) string {
	switch state {
	case "unknown":
		return "Unknown"
	case "planned":
		return "Planned"
	case "set_in_service":
		return "Set in service"
	case "out_of_water":
		return "Out of water"
	case "damaged":
		return "Damaged"
	case "derelict":
		return "Derelict"
	case "removed":
		return "Removed"
	default:
		return state
	}
}

func mooringExportLikePattern(q string) string {
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(trimmed) + "%"
}

func parseMooringsExportParams(req csv.Request) (gen.ExportMooringsDirectoryParams, error) {
	view := mooringsDirectorySpec.DefaultView
	sortKey := mooringsDirectorySpec.DefaultSort
	sortDir := string(mooringsDirectorySpec.DefaultDir)

	var (
		qPattern            string
		fieldFilter         string
		fieldID             pgtype.UUID
		useClassFilter      string
		statusFilter        string
		physicalStateFilter string
		inspectionFilter    string
	)

	if req.Filters != nil {
		qPattern = mooringExportLikePattern(req.Filters.Q)

		if req.Filters.View != "" {
			if !slices.Contains(mooringsDirectorySpec.Views, req.Filters.View) {
				return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
					Message: "Unknown directory view.",
					Field:   "filters.view",
				}
			}
			view = req.Filters.View
		}

		if req.Filters.SortBy != "" {
			sortSpec, ok := mooringsDirectorySpec.SortFields[req.Filters.SortBy]
			if !ok {
				return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
					Message: "Unknown sort field.",
					Field:   "filters.sortBy",
				}
			}
			sortKey = req.Filters.SortBy
			if sortSpec.DefaultDir != "" {
				sortDir = string(sortSpec.DefaultDir)
			}
		}

		if req.Filters.SortDir != "" {
			if req.Filters.SortDir != "asc" && req.Filters.SortDir != "desc" {
				return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
					Message: "Sort direction must be asc or desc.",
					Field:   "filters.sortDir",
				}
			}
			sortDir = req.Filters.SortDir
		}

		if len(req.Filters.Criteria) > 0 {
			keys := make([]string, 0, len(req.Filters.Criteria))
			for k := range req.Filters.Criteria {
				keys = append(keys, k)
			}
			sort.Strings(keys)

			for _, k := range keys {
				raw := req.Filters.Criteria[k]
				if !slices.Contains(mooringsDirectorySpec.FilterKeys, k) {
					return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
						Message: "Unknown mooring filter.",
						Field:   "filters.criteria." + k,
					}
				}
				if raw == nil {
					continue
				}
				strVal, ok := raw.(string)
				if !ok {
					return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
						Message: "Filter value must be text.",
						Field:   "filters.criteria." + k,
					}
				}
				val := strings.TrimSpace(strVal)
				if val == "" {
					continue
				}

				switch k {
				case "field":
					if val == "outside" {
						fieldFilter = "outside"
					} else {
						fid, err := uuid.Parse(val)
						if err != nil {
							return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
								Message: "Select a valid field filter.",
								Field:   "filters.criteria.field",
							}
						}
						fieldFilter = "id"
						fieldID = pgtype.UUID{Bytes: fid, Valid: true}
					}
				case "useClass":
					if utf8.RuneCountInString(val) > 120 {
						return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
							Message: "Use class filter must be at most 120 characters.",
							Field:   "filters.criteria.useClass",
						}
					}
					useClassFilter = val
				case "status":
					if !slices.Contains(mooringsDirectorySpec.FilterValues["status"], val) {
						return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
							Message: "Unknown status filter value.",
							Field:   "filters.criteria.status",
						}
					}
					statusFilter = val
				case "physicalState":
					if !slices.Contains(mooringsDirectorySpec.FilterValues["physicalState"], val) {
						return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
							Message: "Unknown physicalState filter value.",
							Field:   "filters.criteria.physicalState",
						}
					}
					physicalStateFilter = val
				case "inspection":
					if !slices.Contains(mooringsDirectorySpec.FilterValues["inspection"], val) {
						return gen.ExportMooringsDirectoryParams{}, &csv.ValidationError{
							Message: "Unknown inspection filter value.",
							Field:   "filters.criteria.inspection",
						}
					}
					inspectionFilter = val
				}
			}
		}
	}

	selectedIDs := req.SelectedIDs
	hasSelectedIDs := len(selectedIDs) > 0
	if !hasSelectedIDs {
		selectedIDs = []uuid.UUID{}
	}

	return gen.ExportMooringsDirectoryParams{
		SortKey:             sortKey,
		SortDir:             sortDir,
		HasSelectedIds:      hasSelectedIDs,
		SelectedIds:         selectedIDs,
		QPattern:            qPattern,
		FieldFilter:         fieldFilter,
		FieldID:             fieldID,
		UseClassFilter:      useClassFilter,
		StatusFilter:        statusFilter,
		PhysicalStateFilter: physicalStateFilter,
		InspectionFilter:    inspectionFilter,
		ViewName:            view,
	}, nil
}

// handleExportMooringsDirectoryCSV streams filtered or selected Moorings rows as CSV (#254).
func (s *Server) handleExportMooringsDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	filename := "moorings.csv"
	if tenant, ok := tenancy.FromContext(r.Context()); ok && tenant != nil {
		if slug := strings.TrimSpace(tenant.Slug); slug != "" {
			filename = slug + "-moorings.csv"
		}
	}

	var store *db.Store
	if s != nil {
		store = s.store
	}

	var parsedParams gen.ExportMooringsDirectoryParams
	csv.Serve(w, r, csv.Config[mooringExportRow]{
		Name:     "moorings_directory",
		Records:  "moorings",
		Filename: filename,
		Store:    store,
		Columns:  mooringsExportColumns,
		ValidateFilters: func(req csv.Request) error {
			p, err := parseMooringsExportParams(req)
			if err != nil {
				return err
			}
			parsedParams = p
			return nil
		},
		Stream: func(ctx context.Context, q *gen.Queries, _ csv.Request, emit func(mooringExportRow) error) error {
			tenant, ok := tenancy.FromContext(ctx)
			if !ok || tenant == nil {
				return errors.New("export_moorings: missing tenant in context")
			}

			depthUnit := "ft"
			settings, err := q.GetHarborSettings(ctx, tenant.ID)
			if err == nil && settings.DepthUnit == "m" {
				depthUnit = "m"
			} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			rows, err := q.ExportMooringsDirectory(ctx, parsedParams)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := emit(mooringExportRow{row: row, depthUnit: depthUnit}); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
