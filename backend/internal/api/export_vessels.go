package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const vesselsExportLocationBatchSize = 500

type vesselsExportRow struct {
	row       gen.ExportVesselsDirectoryRow
	locations string
}

type vesselsExportQuery struct {
	view         string
	sortBy       string
	sortDir      string
	qPattern     string
	vesselTypeID pgtype.UUID
	insurance    string
	location     string
	commercial   string
}

var vesselsExportColumns = csv.MustColumnSet(
	csv.Column[vesselsExportRow]{
		Key:    "vessel",
		Header: "Vessel",
		Value:  func(r vesselsExportRow) string { return formatVesselExportCell(r.row) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "owner",
		Header: "Owner",
		Value:  func(r vesselsExportRow) string { return formatVesselOwnerCell(r.row) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "loa",
		Header: "LOA",
		Value:  func(r vesselsExportRow) string { return formatVesselFeet(r.row.LengthFt) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "registration",
		Header: "Registration",
		Value:  func(r vesselsExportRow) string { return formatVesselRegistrationCell(r.row) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "location",
		Header: "On",
		Value:  func(r vesselsExportRow) string { return r.locations },
	},
	csv.Column[vesselsExportRow]{
		Key:    "insurance",
		Header: "Insurance",
		Value:  func(r vesselsExportRow) string { return formatVesselInsuranceCell(r.row) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "hullId",
		Header: "Hull ID",
		Value:  func(r vesselsExportRow) string { return strings.TrimSpace(r.row.HullID) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "documentation",
		Header: "USCG documentation",
		Value:  func(r vesselsExportRow) string { return strings.TrimSpace(r.row.DocumentationNumber) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "serial",
		Header: "Manufacturer serial",
		Value:  func(r vesselsExportRow) string { return strings.TrimSpace(r.row.SerialNumber) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "draft",
		Header: "Draft",
		Value:  func(r vesselsExportRow) string { return formatVesselDraftCell(r.row.DraftFt) },
	},
	csv.Column[vesselsExportRow]{
		Key:    "makeModel",
		Header: "Make and model",
		Value:  func(r vesselsExportRow) string { return strings.TrimSpace(r.row.MakeModel) },
	},
)

// handleExportVesselsDirectoryCSV streams matching or selected Vessels directory rows as CSV (#237).
func (s *Server) handleExportVesselsDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	var store *db.Store
	if s != nil {
		store = s.store
	}
	csv.Serve(w, r, csv.Config[vesselsExportRow]{
		Name:            "vessels",
		Records:         "vessels",
		Filename:        vesselsExportFilename(r),
		Store:           store,
		Columns:         vesselsExportColumns,
		ValidateFilters: validateVesselsExportFilters,
		Stream:          streamVesselsExportRows,
	})
}

func vesselsExportFilename(r *http.Request) string {
	if r != nil {
		if tenant, ok := tenancy.FromContext(r.Context()); ok && tenant != nil {
			if slug := strings.TrimSpace(tenant.Slug); slug != "" {
				return slug + "-vessels.csv"
			}
		}
	}
	return "vessels.csv"
}

func validateVesselsExportFilters(req csv.Request) error {
	_, err := parseVesselsExportRequest(req)
	return err
}

func parseVesselsExportRequest(req csv.Request) (vesselsExportQuery, error) {
	out := vesselsExportQuery{
		view:    vesselsDirectorySpec.DefaultView,
		sortBy:  vesselsDirectorySpec.DefaultSort,
		sortDir: string(vesselsDirectorySpec.DefaultDir),
	}
	if req.Filters == nil {
		return out, nil
	}

	q := strings.TrimSpace(req.Filters.Q)
	out.qPattern = DirectoryQuery{Q: q}.LikePattern()

	if view := strings.TrimSpace(req.Filters.View); view != "" {
		if !slices.Contains(vesselsDirectorySpec.Views, view) {
			return vesselsExportQuery{}, &csv.ValidationError{
				Field:   "filters.view",
				Message: "Unknown vessels directory view.",
			}
		}
		out.view = view
	}

	if sortBy := strings.TrimSpace(req.Filters.SortBy); sortBy != "" {
		spec, ok := vesselsDirectorySpec.SortFields[sortBy]
		if !ok {
			return vesselsExportQuery{}, &csv.ValidationError{
				Field:   "filters.sortBy",
				Message: "Unknown vessels sort field.",
			}
		}
		out.sortBy = sortBy
		if spec.DefaultDir != "" {
			out.sortDir = string(spec.DefaultDir)
		}
	}

	if sortDir := strings.ToLower(strings.TrimSpace(req.Filters.SortDir)); sortDir != "" {
		if sortDir != string(DirectorySortAsc) && sortDir != string(DirectorySortDesc) {
			return vesselsExportQuery{}, &csv.ValidationError{
				Field:   "filters.sortDir",
				Message: "Sort direction must be asc or desc.",
			}
		}
		out.sortDir = sortDir
	}

	if len(req.Filters.Criteria) > 0 {
		keys := make([]string, 0, len(req.Filters.Criteria))
		for k := range req.Filters.Criteria {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			raw := req.Filters.Criteria[k]
			switch k {
			case "type":
				if raw == nil {
					continue
				}
				val, ok := raw.(string)
				if !ok {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.type",
						Message: "Vessel type filter must be a valid UUID.",
					}
				}
				val = strings.TrimSpace(val)
				if val == "" {
					continue
				}
				id, err := uuid.Parse(val)
				if err != nil || id == uuid.Nil {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.type",
						Message: "Vessel type filter must be a valid UUID.",
					}
				}
				out.vesselTypeID = pgtype.UUID{Bytes: id, Valid: true}

			case "insurance":
				if raw == nil {
					continue
				}
				val, ok := raw.(string)
				if !ok {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.insurance",
						Message: "Unknown insurance filter value.",
					}
				}
				val = strings.TrimSpace(val)
				if val == "" {
					continue
				}
				if !slices.Contains(vesselsDirectorySpec.FilterValues["insurance"], val) {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.insurance",
						Message: "Unknown insurance filter value.",
					}
				}
				out.insurance = val

			case "location":
				if raw == nil {
					continue
				}
				val, ok := raw.(string)
				if !ok {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.location",
						Message: "Unknown location filter value.",
					}
				}
				val = strings.TrimSpace(val)
				if val == "" {
					continue
				}
				if !slices.Contains(vesselsDirectorySpec.FilterValues["location"], val) {
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.location",
						Message: "Unknown location filter value.",
					}
				}
				out.location = val

			case "commercial":
				if raw == nil {
					continue
				}
				switch v := raw.(type) {
				case bool:
					if v {
						out.commercial = "true"
					} else {
						out.commercial = "false"
					}
				case string:
					s := strings.TrimSpace(v)
					if s == "" {
						continue
					}
					if s != "true" && s != "false" {
						return vesselsExportQuery{}, &csv.ValidationError{
							Field:   "filters.criteria.commercial",
							Message: "Commercial filter must be true or false.",
						}
					}
					out.commercial = s
				default:
					return vesselsExportQuery{}, &csv.ValidationError{
						Field:   "filters.criteria.commercial",
						Message: "Commercial filter must be true or false.",
					}
				}

			default:
				return vesselsExportQuery{}, &csv.ValidationError{
					Field:   "filters.criteria." + k,
					Message: "Unknown vessels filter key.",
				}
			}
		}
	}

	return out, nil
}

func streamVesselsExportRows(
	ctx context.Context,
	q *gen.Queries,
	req csv.Request,
	emit func(vesselsExportRow) error,
) error {
	parsed, err := parseVesselsExportRequest(req)
	if err != nil {
		return err
	}

	selectedIDs := req.SelectedIDs
	if selectedIDs == nil {
		selectedIDs = []uuid.UUID{}
	}

	rows, err := q.ExportVesselsDirectory(ctx, gen.ExportVesselsDirectoryParams{
		SortKey:          parsed.sortBy,
		SortDir:          parsed.sortDir,
		HasSelectedIds:   len(selectedIDs) > 0,
		SelectedIds:      selectedIDs,
		QPattern:         parsed.qPattern,
		VesselTypeID:     parsed.vesselTypeID,
		InsuranceFilter:  parsed.insurance,
		LocationFilter:   parsed.location,
		CommercialFilter: parsed.commercial,
		ViewName:         parsed.view,
	})
	if err != nil {
		return err
	}

	needsLocations := vesselsExportIncludesColumn(req.Columns, "location")
	for start := 0; start < len(rows); start += vesselsExportLocationBatchSize {
		end := min(start+vesselsExportLocationBatchSize, len(rows))
		chunk := rows[start:end]

		var locationsByVessel map[uuid.UUID]string
		if needsLocations {
			chunkIDs := make([]uuid.UUID, len(chunk))
			for i, r := range chunk {
				chunkIDs[i] = r.ID
			}
			locationsByVessel, err = loadVesselsExportLocations(ctx, q, chunkIDs)
			if err != nil {
				return err
			}
		}

		for _, r := range chunk {
			if err := emit(vesselsExportRow{
				row:       r,
				locations: locationsByVessel[r.ID],
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func vesselsExportIncludesColumn(requested []string, key string) bool {
	if len(requested) == 0 {
		return true
	}
	for _, raw := range requested {
		if strings.TrimSpace(raw) == key {
			return true
		}
	}
	return false
}

func loadVesselsExportLocations(
	ctx context.Context,
	q *gen.Queries,
	vesselIDs []uuid.UUID,
) (map[uuid.UUID]string, error) {
	locRows, err := q.ListVesselsDirectoryLocations(ctx, vesselIDs)
	if err != nil {
		return nil, err
	}
	seenLocs := make(map[string]struct{}, len(locRows))
	labelsByVessel := make(map[uuid.UUID][]string, len(vesselIDs))
	for _, lr := range locRows {
		if !lr.VesselID.Valid {
			continue
		}
		vid := uuid.UUID(lr.VesselID.Bytes)
		var kind, rawLabel string
		if lr.MooringID.Valid {
			kind = string(VesselsDirectoryLocationKindMooring)
			rawLabel = lr.MooringLabel
		} else if lr.InventoryUnitID.Valid {
			kind = string(VesselsDirectoryLocationKindUnit)
			rawLabel = lr.UnitLabel
		} else {
			continue
		}
		dedupKey := fmt.Sprintf("%s:%s:%s:%s", vid, lr.PermitID, kind, rawLabel)
		if _, exists := seenLocs[dedupKey]; exists {
			continue
		}
		seenLocs[dedupKey] = struct{}{}

		disp := strings.TrimSpace(rawLabel)
		if disp == "" {
			disp = strings.TrimSpace(lr.PermitNumber)
		}
		if disp != "" {
			labelsByVessel[vid] = append(labelsByVessel[vid], disp)
		}
	}
	out := make(map[uuid.UUID]string, len(labelsByVessel))
	for vid, labels := range labelsByVessel {
		out[vid] = strings.Join(labels, "; ")
	}
	return out, nil
}

func formatVesselExportCell(r gen.ExportVesselsDirectoryRow) string {
	name := strings.TrimSpace(r.Name)
	if name == "" {
		name = "(unnamed)"
	}
	parts := []string{name}
	if typeName := strings.TrimSpace(r.TypeName); typeName != "" {
		parts = append(parts, typeName)
	}
	if r.Commercial {
		parts = append(parts, "Commercial")
	} else {
		parts = append(parts, "Recreational")
	}
	if r.RemovedAt.Valid {
		parts = append(parts, "Removed")
	}
	return strings.Join(parts, " · ")
}

func formatVesselOwnerCell(r gen.ExportVesselsDirectoryRow) string {
	if !r.IdentityID.Valid {
		return "Owner unknown"
	}
	if name := strings.TrimSpace(r.OwnerName); name != "" {
		return name
	}
	if email := strings.TrimSpace(r.OwnerEmail); email != "" {
		return email
	}
	return "Owner unknown"
}

func formatVesselFeet(v float64) string {
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'f', -1, 64) + " ft"
}

func formatVesselDraftCell(raw any) string {
	v := nullableFloat64(raw)
	if v == nil {
		return ""
	}
	return formatVesselFeet(*v)
}

func formatVesselRegistrationCell(r gen.ExportVesselsDirectoryRow) string {
	var parts []string
	if reg := strings.TrimSpace(r.RegistrationNumber); reg != "" {
		parts = append(parts, reg)
	}
	if permit := strings.TrimSpace(r.TownPermitNumber); permit != "" {
		parts = append(parts, "Town "+permit)
	}
	return strings.Join(parts, " · ")
}

func formatVesselInsuranceCell(r gen.ExportVesselsDirectoryRow) string {
	var label string
	switch r.InsuranceStatus {
	case "valid":
		label = "Valid"
	case "expiring":
		label = "Expiring"
	case "expired":
		label = "Expired"
	case "missing":
		label = "Missing"
	case "not_needed":
		label = "Not needed"
	default:
		label = "Missing"
	}
	if r.InsuranceExpiryDate.Valid {
		label += " (expires " + r.InsuranceExpiryDate.Time.UTC().Format("Jan 2, 2006") + ")"
	}
	return label
}
