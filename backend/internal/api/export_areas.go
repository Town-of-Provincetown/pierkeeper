package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	areasExportMetersToFeet    = 3.28084
	areasExportSqMetersPerAcre = 4046.8564224
)

type areasExportRow struct {
	row       gen.ExportAreasDirectoryRow
	depthUnit string
}

type areasExportParams struct {
	qPattern       string
	view           string
	sortKey        string
	sortDir        string
	kindFilter     string
	waitlistFilter string
	geometryFilter string
}

// areasExportColumns defines the eight authorized data columns for the Areas CSV export.
// The allowlist excludes UI-only columns such as "actions".
var areasExportColumns = csv.MustColumnSet(
	csv.Column[areasExportRow]{
		Key:    "area",
		Header: "Area",
		Value:  func(r areasExportRow) string { return areasExportFormatName(r.row) },
	},
	csv.Column[areasExportRow]{
		Key:    "kind",
		Header: "Kind",
		Value:  func(r areasExportRow) string { return areasExportFormatKind(r.row.Kind) },
	},
	csv.Column[areasExportRow]{
		Key:    "moorings",
		Header: "Moorings",
		Value:  func(r areasExportRow) string { return areasExportFormatMoorings(r.row) },
	},
	csv.Column[areasExportRow]{
		Key:    "waiting",
		Header: "Waiting",
		Value:  func(r areasExportRow) string { return areasExportFormatWaiting(r.row) },
	},
	csv.Column[areasExportRow]{
		Key:    "rules",
		Header: "Rules",
		Value:  func(areasExportRow) string { return "" },
	},
	csv.Column[areasExportRow]{
		Key:    "depthRange",
		Header: "Depth range",
		Value:  func(r areasExportRow) string { return areasExportFormatDepthRange(r.row, r.depthUnit) },
	},
	csv.Column[areasExportRow]{
		Key:    "notices",
		Header: "Notices",
		Value:  func(areasExportRow) string { return "" },
	},
	csv.Column[areasExportRow]{
		Key:    "geometry",
		Header: "Geometry",
		Value:  func(r areasExportRow) string { return areasExportFormatGeometry(r.row) },
	},
)

func areasExportFilename(r *http.Request) string {
	if tenant, ok := tenancy.FromContext(r.Context()); ok && tenant != nil {
		if slug := strings.TrimSpace(tenant.Slug); slug != "" {
			return slug + "-areas.csv"
		}
	}
	return "areas.csv"
}

func areasExportLikePattern(q string) string {
	q = strings.TrimSpace(q)
	if q == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(q) + "%"
}

func areasExportFormatName(r gen.ExportAreasDirectoryRow) string {
	name := strings.TrimSpace(r.Name)
	if name == "" {
		name = "Unnamed area"
	}
	if harbor := strings.TrimSpace(r.HarborName); harbor != "" {
		name += " · " + harbor
	}
	if r.Archived {
		name += " (Archived)"
	}
	return name
}

func areasExportFormatKind(kind string) string {
	switch kind {
	case string(AreaDirectoryKindMooringField):
		return "Mooring field"
	case string(AreaDirectoryKindRestrictedArea):
		return "Restricted area"
	default:
		return ""
	}
}

func areasExportFormatMoorings(r gen.ExportAreasDirectoryRow) string {
	if r.Kind != string(AreaDirectoryKindMooringField) || !r.HasMooringCount {
		return ""
	}
	return fmt.Sprintf("%d (%d assigned, %d available)", r.MooringCount, r.AssignedMooringCount, r.AvailableMooringCount)
}

func areasExportFormatWaiting(r gen.ExportAreasDirectoryRow) string {
	if r.Kind != string(AreaDirectoryKindMooringField) || !r.HasWaitingCount {
		return ""
	}
	state := "Closed"
	if r.WaitlistOpen {
		state = "Open"
	}
	return fmt.Sprintf("%d (%s)", r.WaitingCount, state)
}

func areasExportFormatDepth(meters float64, unit string) string {
	val := meters
	if unit != "m" {
		unit = "ft"
		val = meters * areasExportMetersToFeet
	}
	if math.Abs(val) < 0.05 {
		val = 0
	}
	return fmt.Sprintf("%.1f %s", val, unit)
}

func areasExportFormatDepthRange(r gen.ExportAreasDirectoryRow, unit string) string {
	if !r.HasMinDepthM || !r.HasMaxDepthM {
		return ""
	}
	minText := areasExportFormatDepth(r.MinDepthM, unit)
	maxText := areasExportFormatDepth(r.MaxDepthM, unit)
	if minText == maxText {
		return minText
	}
	return minText + " – " + maxText
}

func areasExportFormatGeometry(r gen.ExportAreasDirectoryRow) string {
	if !r.HasGeometry {
		return "Missing geometry"
	}
	if !r.HasAreaSqM {
		return ""
	}
	acres := r.AreaSqM / areasExportSqMetersPerAcre
	if acres >= 0.1 {
		return fmt.Sprintf("%.1f acres", acres)
	}
	return fmt.Sprintf("%d m²", int64(math.Round(r.AreaSqM)))
}

// areasExportParseFilters validates and normalizes Areas export filter parameters.
func areasExportParseFilters(req csv.Request) (areasExportParams, error) {
	params := areasExportParams{
		view:    areasDirectorySpec.DefaultView,
		sortKey: areasDirectorySpec.DefaultSort,
		sortDir: string(areasDirectorySpec.DefaultDir),
	}
	if req.Filters == nil {
		return params, nil
	}

	params.qPattern = areasExportLikePattern(req.Filters.Q)

	if req.Filters.View != "" {
		if !slices.Contains(areasDirectorySpec.Views, req.Filters.View) {
			return areasExportParams{}, &csv.ValidationError{
				Field:   "filters.view",
				Message: "Unknown directory view.",
			}
		}
		params.view = req.Filters.View
	}

	if req.Filters.SortBy != "" {
		sortSpec, ok := areasDirectorySpec.SortFields[req.Filters.SortBy]
		if !ok {
			return areasExportParams{}, &csv.ValidationError{
				Field:   "filters.sortBy",
				Message: "Unknown sort field.",
			}
		}
		params.sortKey = req.Filters.SortBy
		if sortSpec.DefaultDir != "" {
			params.sortDir = string(sortSpec.DefaultDir)
		}
	}

	if req.Filters.SortDir != "" {
		if req.Filters.SortDir != string(DirectorySortAsc) && req.Filters.SortDir != string(DirectorySortDesc) {
			return areasExportParams{}, &csv.ValidationError{
				Field:   "filters.sortDir",
				Message: "Sort direction must be asc or desc.",
			}
		}
		params.sortDir = req.Filters.SortDir
	}

	if len(req.Filters.Criteria) > 0 {
		keys := make([]string, 0, len(req.Filters.Criteria))
		for k := range req.Filters.Criteria {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			rawVal := req.Filters.Criteria[k]
			if !slices.Contains(areasDirectorySpec.FilterKeys, k) {
				return areasExportParams{}, &csv.ValidationError{
					Field:   "filters.criteria." + k,
					Message: "Unknown filter key.",
				}
			}
			if rawVal == nil {
				continue
			}
			strVal, ok := rawVal.(string)
			if !ok {
				return areasExportParams{}, &csv.ValidationError{
					Field:   "filters.criteria." + k,
					Message: fmt.Sprintf("Filter %s must be a string.", k),
				}
			}
			val := strings.TrimSpace(strVal)
			if val == "" {
				continue
			}
			if allowed := areasDirectorySpec.FilterValues[k]; len(allowed) > 0 && !slices.Contains(allowed, val) {
				return areasExportParams{}, &csv.ValidationError{
					Field:   "filters.criteria." + k,
					Message: fmt.Sprintf("Unknown %s filter value.", k),
				}
			}
			switch k {
			case "kind":
				params.kindFilter = val
			case "waitlist":
				params.waitlistFilter = val
			case "geometry":
				params.geometryFilter = val
			}
		}
	}

	return params, nil
}

// handleExportAreasDirectoryCSV streams filtered or selected Areas rows as CSV (#233).
func (s *Server) handleExportAreasDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	var parsed areasExportParams
	csv.Serve(w, r, csv.Config[areasExportRow]{
		Name:     "areas",
		Records:  "fields and areas",
		Filename: areasExportFilename(r),
		Store:    s.store,
		Columns:  areasExportColumns,
		ValidateFilters: func(req csv.Request) error {
			p, err := areasExportParseFilters(req)
			if err != nil {
				return err
			}
			parsed = p
			return nil
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(areasExportRow) error) error {
			tenant, ok := tenancy.FromContext(ctx)
			if !ok || tenant == nil {
				return errors.New("areas export: missing municipality context")
			}

			depthUnit := "ft"
			settings, err := q.GetHarborSettings(ctx, tenant.ID)
			if err == nil {
				if settings.DepthUnit == "m" {
					depthUnit = "m"
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			selectedIDs := req.SelectedIDs
			if selectedIDs == nil {
				selectedIDs = []uuid.UUID{}
			}
			rows, err := q.ExportAreasDirectory(ctx, gen.ExportAreasDirectoryParams{
				SortKey:        parsed.sortKey,
				SortDir:        parsed.sortDir,
				HasSelectedIds: len(selectedIDs) > 0,
				SelectedIds:    selectedIDs,
				QPattern:       parsed.qPattern,
				KindFilter:     parsed.kindFilter,
				WaitlistFilter: parsed.waitlistFilter,
				GeometryFilter: parsed.geometryFilter,
				ViewName:       parsed.view,
			})
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := emit(areasExportRow{row: row, depthUnit: depthUnit}); err != nil {
					return err
				}
			}
			return nil
		},
	})
}
