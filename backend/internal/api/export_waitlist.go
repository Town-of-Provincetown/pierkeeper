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
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

var waitlistExportColumns = csv.MustColumnSet[gen.ExportWaitlistDirectoryRow](
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "rank",
		Header: "Rank",
		Value:  formatWaitlistExportRank,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "applicant",
		Header: "Applicant",
		Value:  formatWaitlistExportApplicant,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "queue",
		Header: "Queue",
		Value:  func(r gen.ExportWaitlistDirectoryRow) string { return r.PermitTypeName },
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "status",
		Header: "Status",
		Value:  formatWaitlistExportStatus,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "vessel",
		Header: "Vessel",
		Value:  formatWaitlistExportVessel,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "location",
		Header: "Location",
		Value:  formatWaitlistExportLocation,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "waitingSince",
		Header: "Waiting since",
		Value:  formatWaitlistExportWaitingSince,
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "publicWaitlist",
		Header: "Public waitlist",
		Value:  func(r gen.ExportWaitlistDirectoryRow) string { return formatWaitlistExportPublicVisibility(r.PublicWaitlistDetails) },
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "rateClass",
		Header: "Rate class",
		Value:  func(gen.ExportWaitlistDirectoryRow) string { return "" },
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "thisSeason",
		Header: "This season",
		Value:  func(gen.ExportWaitlistDirectoryRow) string { return "" },
	},
	csv.Column[gen.ExportWaitlistDirectoryRow]{
		Key:    "offerHistory",
		Header: "Offer history",
		Value:  func(gen.ExportWaitlistDirectoryRow) string { return "" },
	},
)

type waitlistExportFilters struct {
	view             string
	sortBy           string
	sortDir          string
	qPattern         string
	queueID          pgtype.UUID
	mooringFieldID   pgtype.UUID
	publicVisibility string
}

// handleExportWaitlistDirectoryCSV streams matching or selected Waitlists rows as CSV.
// It checks the town waitlists feature before csv.Serve runs.
func (s *Server) handleExportWaitlistDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	_, tenant, denyStatus, denyMsg := csv.Authorize(r.Context())
	if denyStatus != 0 {
		writeAPIError(w, denyStatus, denyMsg)
		return
	}
	if !tenant.AllowsWaitlists() {
		writeAPIErrorField(w, http.StatusForbidden, "Waitlists are not enabled for this Authority.", "waitlists")
		return
	}

	filename := "waitlists.csv"
	if slug := strings.TrimSpace(tenant.Slug); slug != "" {
		filename = slug + "-waitlists.csv"
	}

	csv.Serve(w, r, csv.Config[gen.ExportWaitlistDirectoryRow]{
		Name:     "waitlists",
		Records:  "waitlist entries",
		Filename: filename,
		Store:    s.store,
		Columns:  waitlistExportColumns,
		ValidateFilters: func(req csv.Request) error {
			_, err := parseWaitlistExportFilters(req.Filters)
			return err
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(gen.ExportWaitlistDirectoryRow) error) error {
			parsed, err := parseWaitlistExportFilters(req.Filters)
			if err != nil {
				return err
			}
			selectedIDs := req.SelectedIDs
			if selectedIDs == nil {
				selectedIDs = []uuid.UUID{}
			}
			rows, err := q.ExportWaitlistDirectory(ctx, gen.ExportWaitlistDirectoryParams{
				HasSelectedIds:   len(selectedIDs) > 0,
				SelectedIds:      selectedIDs,
				QueueID:          parsed.queueID,
				MooringFieldID:   parsed.mooringFieldID,
				PublicVisibility: parsed.publicVisibility,
				QPattern:         parsed.qPattern,
				ViewName:         parsed.view,
				SortKey:          parsed.sortBy,
				SortDir:          parsed.sortDir,
			})
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := emit(row); err != nil {
					return err
				}
			}
			return nil
		},
	})
}

func parseWaitlistExportFilters(f *csv.Filter) (waitlistExportFilters, error) {
	out := waitlistExportFilters{
		view:    waitlistDirectorySpec.DefaultView,
		sortBy:  waitlistDirectorySpec.DefaultSort,
		sortDir: string(waitlistDirectorySpec.DefaultDir),
	}
	if f == nil {
		return out, nil
	}

	if f.View != "" {
		if !slices.Contains(waitlistDirectorySpec.Views, f.View) {
			return waitlistExportFilters{}, &csv.ValidationError{
				Message: "Unknown directory view.",
				Field:   "filters.view",
			}
		}
		out.view = f.View
	}

	if f.SortBy != "" {
		sortSpec, ok := waitlistDirectorySpec.SortFields[f.SortBy]
		if !ok {
			return waitlistExportFilters{}, &csv.ValidationError{
				Message: "Unknown sort field.",
				Field:   "filters.sortBy",
			}
		}
		out.sortBy = f.SortBy
		if sortSpec.DefaultDir != "" {
			out.sortDir = string(sortSpec.DefaultDir)
		}
	}

	if f.SortDir != "" {
		if f.SortDir != string(DirectorySortAsc) && f.SortDir != string(DirectorySortDesc) {
			return waitlistExportFilters{}, &csv.ValidationError{
				Message: "Sort direction must be asc or desc.",
				Field:   "filters.sortDir",
			}
		}
		out.sortDir = f.SortDir
	}

	out.qPattern = waitlistExportLikePattern(f.Q)

	if len(f.Criteria) > 0 {
		keys := make([]string, 0, len(f.Criteria))
		for k := range f.Criteria {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			rawVal := f.Criteria[k]
			switch k {
			case "queue":
				if rawVal == nil {
					continue
				}
				strVal, ok := rawVal.(string)
				if !ok {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Queue filter must be a valid permit type ID.",
						Field:   "filters.criteria.queue",
					}
				}
				trimmed := strings.TrimSpace(strVal)
				if trimmed == "" {
					continue
				}
				parsed, err := uuid.Parse(trimmed)
				if err != nil || parsed == uuid.Nil {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Queue filter must be a valid permit type ID.",
						Field:   "filters.criteria.queue",
					}
				}
				out.queueID = pgtype.UUID{Bytes: parsed, Valid: true}

			case "mooringFieldId":
				if rawVal == nil {
					continue
				}
				strVal, ok := rawVal.(string)
				if !ok {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Mooring field filter must be a valid mooring field ID.",
						Field:   "filters.criteria.mooringFieldId",
					}
				}
				trimmed := strings.TrimSpace(strVal)
				if trimmed == "" {
					continue
				}
				parsed, err := uuid.Parse(trimmed)
				if err != nil || parsed == uuid.Nil {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Mooring field filter must be a valid mooring field ID.",
						Field:   "filters.criteria.mooringFieldId",
					}
				}
				out.mooringFieldID = pgtype.UUID{Bytes: parsed, Valid: true}

			case "publicVisibility":
				if rawVal == nil {
					continue
				}
				strVal, ok := rawVal.(string)
				if !ok {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Unknown publicVisibility filter value.",
						Field:   "filters.criteria.publicVisibility",
					}
				}
				trimmed := strings.TrimSpace(strVal)
				if trimmed == "" {
					continue
				}
				if !slices.Contains(waitlistDirectorySpec.FilterValues["publicVisibility"], trimmed) {
					return waitlistExportFilters{}, &csv.ValidationError{
						Message: "Unknown publicVisibility filter value.",
						Field:   "filters.criteria.publicVisibility",
					}
				}
				out.publicVisibility = trimmed

			default:
				return waitlistExportFilters{}, &csv.ValidationError{
					Message: "This directory does not support that filter.",
					Field:   "filters.criteria." + k,
				}
			}
		}
	}

	return out, nil
}

func waitlistExportLikePattern(q string) string {
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(trimmed) + "%"
}

func waitlistFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func formatWaitlistExportRank(r gen.ExportWaitlistDirectoryRow) string {
	out := fmt.Sprintf("#%d of %d", r.Position, r.QueueSize)
	if r.RejectedOffers > 0 {
		out += " (Kept place)"
	}
	return out
}

func formatWaitlistExportApplicant(r gen.ExportWaitlistDirectoryRow) string {
	name := strings.TrimSpace(r.ApplicantName)
	email := strings.TrimSpace(r.ApplicantEmail)
	ref := strings.TrimSpace(r.ReferenceStr)

	label := waitlistFirstNonEmpty(name, email, ref)
	parts := make([]string, 0, 3)
	if label != "" {
		parts = append(parts, label)
	}
	if email != "" && !strings.EqualFold(email, label) {
		parts = append(parts, email)
	}
	if ref != "" && !strings.EqualFold(ref, label) {
		parts = append(parts, ref)
	}
	return strings.Join(parts, " · ")
}

func formatWaitlistExportStatus(r gen.ExportWaitlistDirectoryRow) string {
	if r.Status == "offered" {
		return "Offered"
	}
	return "Waitlisted"
}

func formatWaitlistExportVessel(r gen.ExportWaitlistDirectoryRow) string {
	name := strings.TrimSpace(r.VesselName)
	if name == "" && !r.HasVesselLengthFt {
		return ""
	}
	if name == "" {
		name = "Vessel"
	}
	if !r.HasVesselLengthFt {
		return name
	}
	size := strconv.FormatFloat(r.VesselLengthFt, 'f', -1, 64) + " ft"
	vesselType := strings.TrimSpace(r.VesselTypeName)
	if vesselType != "" {
		return name + " (" + vesselType + " · " + size + ")"
	}
	return name + " (" + size + ")"
}

func formatWaitlistExportLocation(r gen.ExportWaitlistDirectoryRow) string {
	label := strings.TrimSpace(r.LocationLabel)
	if r.LocationKind == "none" || label == "" {
		return ""
	}
	if r.IsOfferedLocation {
		return label + " (Offered spot)"
	}
	return label
}

func formatWaitlistExportWaitingSince(r gen.ExportWaitlistDirectoryRow) string {
	if !r.HasWaitlistedAt || !r.WaitlistedAt.Valid {
		return ""
	}
	return r.WaitlistedAt.Time.UTC().Format("Jan 2, 2006")
}

func formatWaitlistExportPublicVisibility(raw []byte) string {
	suppressed, redacted := decodeWaitlistPublicDetails(raw)
	if suppressed {
		return "Suppressed"
	}
	if len(redacted) > 0 {
		fields := make([]string, 0, len(redacted))
		for _, f := range redacted {
			s := strings.TrimSpace(string(f))
			if s != "" {
				fields = append(fields, s)
			}
		}
		if len(fields) > 0 {
			return "Redacted (" + strings.Join(fields, ", ") + ")"
		}
	}
	return "Publicly visible"
}
