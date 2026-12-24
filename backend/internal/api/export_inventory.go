package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var (
	inventoryExportLevelAliases = []string{"level", "tier", "row"}
	inventoryExportWidthAliases = []string{"width", "widthin", "width_in", "widthft", "width_ft"}
	inventoryExportPowerAliases = []string{"power", "shorepower", "shore_power", "electric"}
)

type inventoryExportRow struct {
	row    gen.ExportInventoryRecordsRow
	traits map[string]any
}

type inventoryExportFilters struct {
	qPattern     string
	view         string
	sortKey      string
	sortDir      string
	siteID       pgtype.UUID
	permitTypeID pgtype.UUID
	statusFilter string
}

// handleExportInventoryRecordsCSV streams filtered or selected inventory unit records as CSV (#234).
func (s *Server) handleExportInventoryRecordsCSV(w http.ResponseWriter, r *http.Request) {
	_, tenant, denyStatus, denyMsg := csv.Authorize(r.Context())
	if denyStatus != 0 {
		writeAPIError(w, denyStatus, denyMsg)
		return
	}

	rawRootID := strings.TrimSpace(chi.URLParam(r, "rootId"))
	rootID, err := uuid.Parse(rawRootID)
	if err != nil || rootID == uuid.Nil {
		writeAPIErrorField(w, http.StatusBadRequest, "Inventory root ID must be a valid UUID.", "rootId")
		return
	}

	if s == nil || s.store == nil {
		slog.ErrorContext(r.Context(), "csv: inventory export store is not configured")
		writeAPIError(w, http.StatusInternalServerError, "The export could not be completed. Please try again.")
		return
	}

	var rootRow gen.GetInventoryDirectoryRootRow
	var traitRows []gen.ListInventoryTraitDefsRow
	err = s.store.WithTenantTx(r.Context(), tenant.ID, func(q *gen.Queries) error {
		var qErr error
		rootRow, qErr = q.GetInventoryDirectoryRoot(r.Context(), rootID)
		if qErr != nil {
			return qErr
		}
		traitRows, qErr = q.ListInventoryTraitDefs(r.Context(), pgtype.UUID{Bytes: rootID, Valid: true})
		return qErr
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeAPIError(w, http.StatusNotFound, "Inventory location not found.")
		return
	}
	if err != nil {
		if clientClosed(r, err) {
			slog.InfoContext(r.Context(), "csv: client closed inventory export root lookup",
				"tenant_id", tenant.ID.String())
			writeAPIError(w, statusClientClosedRequest, "The request was canceled.")
			return
		}
		slog.ErrorContext(r.Context(), "csv: load inventory export root failed",
			"tenant_id", tenant.ID.String(),
			"err", csv.SanitizeErrorString(err.Error()))
		writeAPIError(w, http.StatusInternalServerError, "The export could not be completed. Please try again.")
		return
	}

	cols := inventoryExportBuildColumns(traitRows)
	var parsed inventoryExportFilters

	csv.Serve(w, r, csv.Config[inventoryExportRow]{
		Name:     "inventory_records",
		Records:  "places",
		Filename: inventoryExportFilename(tenant.Slug, rootRow.Slug),
		Store:    s.store,
		Columns:  cols,
		ValidateFilters: func(req csv.Request) error {
			var vErr error
			parsed, vErr = inventoryExportParseFilters(req.Filters)
			return vErr
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(inventoryExportRow) error) error {
			selectedIDs := req.SelectedIDs
			if selectedIDs == nil {
				selectedIDs = []uuid.UUID{}
			}
			hasSelected := len(selectedIDs) > 0
			qPattern := ""
			if !hasSelected {
				qPattern = parsed.qPattern
			}

			rows, qErr := q.ExportInventoryRecords(ctx, gen.ExportInventoryRecordsParams{
				RootID:         rootID,
				HasSelectedIds: hasSelected,
				SelectedIds:    selectedIDs,
				QPattern:       qPattern,
				SiteID:         parsed.siteID,
				PermitTypeID:   parsed.permitTypeID,
				StatusFilter:   parsed.statusFilter,
				ViewName:       parsed.view,
				SortKey:        parsed.sortKey,
				SortDir:        parsed.sortDir,
			})
			if qErr != nil {
				return qErr
			}

			for _, row := range rows {
				var traitsMap map[string]any
				if len(row.Traits) > 0 {
					if uErr := json.Unmarshal(row.Traits, &traitsMap); uErr != nil {
						return fmt.Errorf("decode inventory traits: %w", uErr)
					}
				}
				if eErr := emit(inventoryExportRow{row: row, traits: traitsMap}); eErr != nil {
					return eErr
				}
			}
			return nil
		},
	})
}

func inventoryExportFilename(tenantSlug, rootSlug string) string {
	tSlug := strings.TrimSpace(tenantSlug)
	rSlug := strings.TrimSpace(rootSlug)
	switch {
	case tSlug != "" && rSlug != "":
		return tSlug + "-" + rSlug + "-records.csv"
	case tSlug != "":
		return tSlug + "-inventory.csv"
	case rSlug != "":
		return rSlug + "-records.csv"
	default:
		return "inventory.csv"
	}
}

func inventoryExportFindTraitDef(defs []gen.ListInventoryTraitDefsRow, aliases []string) *gen.ListInventoryTraitDefsRow {
	for _, alias := range aliases {
		for i := range defs {
			if strings.EqualFold(strings.TrimSpace(defs[i].Key), alias) {
				return &defs[i]
			}
		}
	}
	return nil
}

func inventoryExportTraitHeader(def *gen.ListInventoryTraitDefsRow, fallback string) string {
	if def != nil {
		if label := strings.TrimSpace(def.Label); label != "" {
			return label
		}
	}
	return fallback
}

func inventoryExportFormatTrait(traits map[string]any, def *gen.ListInventoryTraitDefsRow) string {
	if def == nil || len(traits) == 0 {
		return ""
	}
	val, found := traits[def.Key]
	if !found {
		target := strings.TrimSpace(def.Key)
		matchedKey := ""
		for k := range traits {
			if strings.EqualFold(strings.TrimSpace(k), target) {
				if !found || k < matchedKey {
					matchedKey = k
					found = true
				}
			}
		}
		if found {
			val = traits[matchedKey]
		}
	}
	if !found || val == nil {
		return ""
	}
	switch v := val.(type) {
	case bool:
		if v {
			return "Yes"
		}
		return "No"
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return ""
		}
		if v == 0 {
			return "0"
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case string:
		return strings.TrimSpace(v)
	default:
		return ""
	}
}

func inventoryExportBuildColumns(traitRows []gen.ListInventoryTraitDefsRow) *csv.ColumnSet[inventoryExportRow] {
	levelDef := inventoryExportFindTraitDef(traitRows, inventoryExportLevelAliases)
	widthDef := inventoryExportFindTraitDef(traitRows, inventoryExportWidthAliases)
	powerDef := inventoryExportFindTraitDef(traitRows, inventoryExportPowerAliases)

	return csv.MustColumnSet(
		csv.Column[inventoryExportRow]{
			Key:    "place",
			Header: "Place",
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatPlace(r.row) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "status",
			Header: "Status",
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatStatus(r.row) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "holder",
			Header: "Holder",
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatHolder(r.row) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "term",
			Header: "Term",
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatTerm(r.row) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "vessel",
			Header: "Vessel",
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatVessel(r.row) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "permitTypes",
			Header: "Permit types",
			Value:  func(r inventoryExportRow) string { return r.row.PermitTypesText },
		},
		csv.Column[inventoryExportRow]{
			Key:    "level",
			Header: inventoryExportTraitHeader(levelDef, "Level"),
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatTrait(r.traits, levelDef) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "width",
			Header: inventoryExportTraitHeader(widthDef, "Width"),
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatTrait(r.traits, widthDef) },
		},
		csv.Column[inventoryExportRow]{
			Key:    "power",
			Header: inventoryExportTraitHeader(powerDef, "Power"),
			Value:  func(r inventoryExportRow) string { return inventoryExportFormatTrait(r.traits, powerDef) },
		},
	)
}

func inventoryExportFormatPlace(r gen.ExportInventoryRecordsRow) string {
	if r.PathLabel != "" {
		return r.PathLabel + " › " + r.UnitTitle
	}
	return r.UnitTitle
}

func inventoryExportFormatStatus(r gen.ExportInventoryRecordsRow) string {
	if r.DerivedStatus == "retired" {
		if r.RetiredByAncestor {
			return "Retired (parent retired)"
		}
		return "Retired"
	}
	if r.Unlimited {
		return fmt.Sprintf("No limit · %d %s", r.HeldCount, inventoryExportPluralWord(r.HeldCount, "permit", "permits"))
	}
	if r.UnitCapacity > 1 {
		openCount := max(r.UnitCapacity-r.HeldCount, 0)
		return fmt.Sprintf("%d of %d open", openCount, r.UnitCapacity)
	}
	if r.DerivedStatus == "taken" {
		return "Occupied"
	}
	return "Open"
}

func inventoryExportFormatHolder(r gen.ExportInventoryRecordsRow) string {
	if !r.HasPermitID || !r.HasHolderUserID {
		return ""
	}
	if r.IsShared {
		return fmt.Sprintf("%d %s", r.HeldCount, inventoryExportPluralWord(r.HeldCount, "holder", "holders"))
	}
	name := strings.TrimSpace(r.HolderName)
	if name == "" {
		name = strings.TrimSpace(r.HolderEmail)
	}
	num := strings.TrimSpace(r.PermitNumber)
	if name != "" && num != "" {
		return name + " · " + num
	}
	if name != "" {
		return name
	}
	return num
}

func inventoryExportFormatTerm(r gen.ExportInventoryRecordsRow) string {
	if !r.HasPermitID || !r.HasHolderUserID || r.IsShared {
		return ""
	}
	if !r.HasPeriodEnd || !r.PeriodEnd.Valid {
		return "Open-ended"
	}
	endText := r.PeriodEnd.Time.UTC().Format("Jan 2, 2006")
	if r.HasPeriodStart && r.PeriodStart.Valid {
		startText := r.PeriodStart.Time.UTC().Format("Jan 2, 2006")
		return startText + " – " + endText
	}
	return "Ends " + endText
}

func inventoryExportFormatVessel(r gen.ExportInventoryRecordsRow) string {
	if !r.HasVesselID {
		return ""
	}
	name := strings.TrimSpace(r.VesselName)
	if r.HasVesselLengthFt {
		lenText := strconv.FormatFloat(r.VesselLengthFt, 'f', -1, 64)
		if name == "" {
			return fmt.Sprintf("(%s ft)", lenText)
		}
		return fmt.Sprintf("%s (%s ft)", name, lenText)
	}
	return name
}

func inventoryExportPluralWord(n int32, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func inventoryExportParseFilters(f *csv.Filter) (inventoryExportFilters, error) {
	out := inventoryExportFilters{
		view:    inventoryRecordsDirectorySpec.DefaultView,
		sortKey: inventoryRecordsDirectorySpec.DefaultSort,
		sortDir: string(inventoryRecordsDirectorySpec.DefaultDir),
	}
	if f == nil {
		return out, nil
	}

	out.qPattern = inventoryExportEscapeLikePattern(f.Q)

	if f.View != "" {
		if !slices.Contains(inventoryRecordsDirectorySpec.Views, f.View) {
			return inventoryExportFilters{}, &csv.ValidationError{
				Message: "Unknown directory view.",
				Field:   "filters.view",
			}
		}
		out.view = f.View
	}

	if f.SortBy != "" {
		sortSpec, ok := inventoryRecordsDirectorySpec.SortFields[f.SortBy]
		if !ok {
			return inventoryExportFilters{}, &csv.ValidationError{
				Message: "Unknown sort field.",
				Field:   "filters.sortBy",
			}
		}
		out.sortKey = f.SortBy
		if sortSpec.DefaultDir != "" {
			out.sortDir = string(sortSpec.DefaultDir)
		}
	}

	if f.SortDir != "" {
		if f.SortDir != string(DirectorySortAsc) && f.SortDir != string(DirectorySortDesc) {
			return inventoryExportFilters{}, &csv.ValidationError{
				Message: "Sort direction must be asc or desc.",
				Field:   "filters.sortDir",
			}
		}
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
		case "site":
			val, err := inventoryExportCriteriaString(rawVal, "filters.criteria.site", "Site filter must be a valid UUID.")
			if err != nil {
				return inventoryExportFilters{}, err
			}
			if val == "" {
				continue
			}
			id, pErr := uuid.Parse(val)
			if pErr != nil || id == uuid.Nil {
				return inventoryExportFilters{}, &csv.ValidationError{
					Message: "Site filter must be a valid UUID.",
					Field:   "filters.criteria.site",
				}
			}
			out.siteID = pgtype.UUID{Bytes: id, Valid: true}

		case "permitType":
			val, err := inventoryExportCriteriaString(rawVal, "filters.criteria.permitType", "Permit type filter must be a valid UUID.")
			if err != nil {
				return inventoryExportFilters{}, err
			}
			if val == "" {
				continue
			}
			id, pErr := uuid.Parse(val)
			if pErr != nil || id == uuid.Nil {
				return inventoryExportFilters{}, &csv.ValidationError{
					Message: "Permit type filter must be a valid UUID.",
					Field:   "filters.criteria.permitType",
				}
			}
			out.permitTypeID = pgtype.UUID{Bytes: id, Valid: true}

		case "status":
			val, err := inventoryExportCriteriaString(rawVal, "filters.criteria.status", "Unknown status filter value.")
			if err != nil {
				return inventoryExportFilters{}, err
			}
			if val == "" {
				continue
			}
			if !slices.Contains(inventoryRecordsDirectorySpec.FilterValues["status"], val) {
				return inventoryExportFilters{}, &csv.ValidationError{
					Message: "Unknown status filter value.",
					Field:   "filters.criteria.status",
				}
			}
			out.statusFilter = val

		default:
			return inventoryExportFilters{}, &csv.ValidationError{
				Message: "Unknown filter criterion.",
				Field:   "filters.criteria." + key,
			}
		}
	}

	return out, nil
}

func inventoryExportCriteriaString(raw any, field, msg string) (string, error) {
	if raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", &csv.ValidationError{Message: msg, Field: field}
	}
	return strings.TrimSpace(s), nil
}

func inventoryExportEscapeLikePattern(raw string) string {
	q := strings.TrimSpace(raw)
	if q == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(q) + "%"
}
