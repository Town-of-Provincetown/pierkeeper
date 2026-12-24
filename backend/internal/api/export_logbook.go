package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
)

type logbookExportRow struct {
	row   gen.ActivityFeed
	entry *gen.ListLogEntriesByIDsRow // the staff entry of the row, if it has one
	loc   *time.Location
}

var logbookExportColumns = csv.MustColumnSet(
	csv.Column[logbookExportRow]{Key: "when", Header: "When", Value: func(r logbookExportRow) string { return exportMoment(r.row.OccurredAt, r.loc) }},
	csv.Column[logbookExportRow]{Key: "category", Header: "Category", Value: func(r logbookExportRow) string { return exportLabel(r.row.Category) }},
	csv.Column[logbookExportRow]{Key: "by", Header: "By", Value: func(r logbookExportRow) string { return r.row.ActorName }},
	csv.Column[logbookExportRow]{Key: "activity", Header: "Activity", Value: func(r logbookExportRow) string { return r.row.Summary }},
	csv.Column[logbookExportRow]{Key: "note", Header: "Note", Value: func(r logbookExportRow) string {
		if r.entry == nil {
			return ""
		}
		return r.entry.Note
	}},
	csv.Column[logbookExportRow]{Key: "place", Header: "Place", Value: func(r logbookExportRow) string {
		if r.entry == nil {
			return ""
		}
		return r.entry.LocationText
	}},
	csv.Column[logbookExportRow]{Key: "customer", Header: "Customer", Value: func(r logbookExportRow) string { return r.row.SubjectName }},
	csv.Column[logbookExportRow]{Key: "vessel", Header: "Vessel", Value: func(r logbookExportRow) string { return r.row.VesselName }},
	csv.Column[logbookExportRow]{Key: "recorded", Header: "Recorded", Value: func(r logbookExportRow) string { return exportMoment(r.row.RecordedAt, r.loc) }},
)

func exportMoment(at pgtype.Timestamptz, loc *time.Location) string {
	if !at.Valid {
		return ""
	}
	return at.Time.In(loc).Format("2006-01-02 15:04")
}

// parseLogbookExport reads the same filters as GET /admin/activity.
func parseLogbookExport(req csv.Request) (feed.Filter, error) {
	out := feed.Filter{IncludeMinor: true, Order: feed.OrderNewest}
	if len(req.SelectedIDs) > 0 {
		return out, &csv.ValidationError{Message: "The Logbook exports by filter, not by selected rows.", Field: "selectedIds"}
	}
	f := req.Filters
	if f == nil {
		return out, nil
	}
	if f.View != "" {
		return out, &csv.ValidationError{Message: "Unknown directory view.", Field: "filters.view"}
	}
	if f.SortBy != "" {
		return out, &csv.ValidationError{Message: "Unknown sort field.", Field: "filters.sortBy"}
	}
	out.Q = f.Q
	if f.SortDir == "asc" {
		out.Order = feed.OrderOldest
	}
	for key, raw := range f.Criteria {
		field := "filters.criteria." + key
		val, ok := raw.(string)
		if !ok {
			return out, &csv.ValidationError{Message: "Filter value must be text.", Field: field}
		}
		if val = strings.TrimSpace(val); val == "" {
			continue
		}
		switch key {
		case "from", "to":
			at, err := time.Parse(time.RFC3339, val)
			if err != nil {
				return out, &csv.ValidationError{Message: "Choose a valid date and time.", Field: field}
			}
			if key == "from" {
				out.From = &at
			} else {
				out.To = &at
			}
		case "person", "vessel", "mooring", "permit":
			id, err := uuid.Parse(val)
			if err != nil {
				return out, &csv.ValidationError{Message: "Choose a valid " + key + ".", Field: field}
			}
			switch key {
			case "person":
				out.Person = &id
			case "vessel":
				out.Vessel = &id
			case "mooring":
				out.Mooring = &id
			case "permit":
				out.Permit = &id
			}
		case "categories":
			out.Categories = feed.SplitCategories(val)
		case "minor":
			if val != "true" && val != "false" {
				return out, &csv.ValidationError{Message: "Use true or false.", Field: field}
			}
			out.IncludeMinor = val == "true"
		default:
			return out, &csv.ValidationError{Message: "Unknown Logbook filter.", Field: field}
		}
	}
	return out, nil
}

// logbookExportError names the request field of a filter that the feed refuses.
func logbookExportError(err error) error {
	fe, ok := feed.AsError(err)
	if !ok {
		return err
	}
	field := "filters.criteria." + fe.Field
	if fe.Field == "q" {
		field = "filters.q"
	}
	return &csv.ValidationError{Message: fe.Message, Field: field}
}

// handleExportLogbookCSV streams the Logbook rows that match the filters as CSV (#26).
func (s *Server) handleExportLogbookCSV(w http.ResponseWriter, r *http.Request) {
	var filter feed.Filter
	csv.Serve(w, r, csv.Config[logbookExportRow]{
		Name: "logbook", Records: "the Logbook", Filename: exportFilename(r.Context(), "logbook"),
		Store: s.store, Columns: logbookExportColumns,
		ValidateFilters: func(req csv.Request) (err error) {
			if filter, err = parseLogbookExport(req); err != nil {
				return err
			}
			return logbookExportError(filter.Validate())
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(logbookExportRow) error) error {
			return feed.Export(ctx, q, filter, func(rows []gen.ActivityFeed) error {
				entries, err := logbookExportEntries(ctx, q, rows)
				if err != nil {
					return err
				}
				for _, row := range rows {
					if err := emit(logbookExportRow{row: row, entry: entries[row.LogEntryID.Bytes], loc: req.Location()}); err != nil {
						return err
					}
				}
				return nil
			})
		},
	})
}

func logbookExportEntries(ctx context.Context, q *gen.Queries, rows []gen.ActivityFeed) (map[uuid.UUID]*gen.ListLogEntriesByIDsRow, error) {
	var ids []uuid.UUID
	for _, row := range rows {
		if row.LogEntryID.Valid {
			ids = append(ids, row.LogEntryID.Bytes)
		}
	}
	out := make(map[uuid.UUID]*gen.ListLogEntriesByIDsRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	entries, err := q.ListLogEntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		out[entries[i].ID] = &entries[i]
	}
	return out, nil
}
