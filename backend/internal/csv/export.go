package csv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// MaxRequestBodyBytes bounds incoming JSON export requests while supporting large selections.
const MaxRequestBodyBytes = 4 << 20

// Filter carries shared directory filter predicates matching CsvExportFilter in OpenAPI.
type Filter struct {
	Q        string         `json:"q,omitempty"`
	View     string         `json:"view,omitempty"`
	SortBy   string         `json:"sortBy,omitempty"`
	SortDir  string         `json:"sortDir,omitempty"`
	Criteria map[string]any `json:"criteria,omitempty"`
}

// Request carries the shared POST CSV export payload matching CsvExportRequest in OpenAPI.
type Request struct {
	SelectedIDs []uuid.UUID `json:"selectedIds,omitempty"`
	Filters     *Filter     `json:"filters,omitempty"`
	Columns     []string    `json:"columns,omitempty"`
	TimeZone    string      `json:"timeZone,omitempty"`

	location *time.Location
}

// Location is the time zone that the caller asked for. It is UTC when the request names none.
func (r Request) Location() *time.Location {
	if r.location == nil {
		return time.UTC
	}
	return r.location
}

// ValidationError describes a 400 refusal matching ErrorResponse { message, field }.
type ValidationError struct {
	Message string
	Field   string
}

func (e *ValidationError) Error() string { return e.Message }

type apiErrorBody struct {
	Message string  `json:"message"`
	Field   *string `json:"field,omitempty"`
}

// Config configures one authorized, tenant-scoped CSV export endpoint.
type Config[T any] struct {
	Name string
	// Records is the plural name of the records in the Logbook sentence, such as "moorings".
	// When it is empty, the sentence uses Name.
	Records             string
	Filename            string
	Store               *db.Store
	Columns             *ColumnSet[T]
	RequiredPermissions []string
	ValidateFilters     func(req Request) error
	Stream              func(ctx context.Context, q *gen.Queries, req Request, emit func(T) error) error
}

// Authorize resolves the municipality and verifies staff admin permissions.
func Authorize(ctx context.Context, requiredPermissions ...string) (*auth.Identity, *tenancy.Tenant, int, string) {
	t, okT := tenancy.FromContext(ctx)
	if !okT || t == nil {
		return nil, nil, http.StatusNotFound, "Municipality not found."
	}
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return nil, nil, http.StatusUnauthorized, "Sign in to export records."
	}
	if !id.IsAdminHere() {
		return nil, nil, http.StatusForbidden, "Only a harbormaster can export records."
	}
	for _, perm := range requiredPermissions {
		if !id.Can(perm) {
			return nil, nil, http.StatusForbidden, "You do not have permission to export these records."
		}
	}
	return id, t, 0, ""
}

// ParseRequest decodes and validates a POST CSV export JSON body.
func ParseRequest(r *http.Request) (Request, error) {
	if r == nil || r.Body == nil {
		return Request{}, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxRequestBodyBytes+1))
	if err != nil {
		return Request{}, &ValidationError{Message: "We could not read that export request."}
	}
	if len(raw) > MaxRequestBodyBytes {
		return Request{}, &ValidationError{
			Message: "The export request is too large. Narrow your selection and try again.",
			Field:   "selectedIds",
		}
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Request{}, nil
	}
	if trimmed[0] != '{' {
		return Request{}, &ValidationError{
			Message: "We could not read that export request. Check the selection and filters.",
		}
	}

	var req Request
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return Request{}, &ValidationError{
			Message: "We could not read that export request. Check the selection and filters.",
		}
	}
	if dec.More() {
		return Request{}, &ValidationError{
			Message: "We could not read that export request.",
		}
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return Request{}, &ValidationError{
			Message: "We could not read that export request.",
		}
	}
	if err := ValidateRequest(&req); err != nil {
		return Request{}, err
	}
	return req, nil
}

// ValidateRequest normalizes and validates a parsed Request.
func ValidateRequest(req *Request) error {
	if req == nil {
		return nil
	}
	if len(req.SelectedIDs) > 0 {
		seen := make(map[uuid.UUID]struct{}, len(req.SelectedIDs))
		dedup := make([]uuid.UUID, 0, len(req.SelectedIDs))
		for _, id := range req.SelectedIDs {
			if id == uuid.Nil {
				return &ValidationError{
					Message: "Choose valid record IDs to export.",
					Field:   "selectedIds",
				}
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			dedup = append(dedup, id)
		}
		req.SelectedIDs = dedup
	}
	req.TimeZone = strings.TrimSpace(req.TimeZone)
	if req.TimeZone != "" {
		loc, err := time.LoadLocation(req.TimeZone)
		if err != nil || req.TimeZone == "Local" {
			return &ValidationError{Message: "Unknown time zone.", Field: "timeZone"}
		}
		req.location = loc
	}
	if req.Filters != nil {
		req.Filters.View = strings.TrimSpace(req.Filters.View)
		req.Filters.SortBy = strings.TrimSpace(req.Filters.SortBy)
		req.Filters.SortDir = strings.ToLower(strings.TrimSpace(req.Filters.SortDir))
		if len([]rune(req.Filters.Q)) > 500 {
			return &ValidationError{
				Message: "Search query must be 500 characters or fewer.",
				Field:   "filters.q",
			}
		}
		if len(req.Filters.View) > 100 {
			return &ValidationError{
				Message: "View name must be 100 characters or fewer.",
				Field:   "filters.view",
			}
		}
		if len(req.Filters.SortBy) > 100 {
			return &ValidationError{
				Message: "Sort field must be 100 characters or fewer.",
				Field:   "filters.sortBy",
			}
		}
		if req.Filters.SortDir != "" && req.Filters.SortDir != "asc" && req.Filters.SortDir != "desc" {
			return &ValidationError{
				Message: "Sort direction must be asc or desc.",
				Field:   "filters.sortDir",
			}
		}
	}
	return nil
}

// SanitizeFilename produces a safe attachment filename ending in .csv.
func SanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, `\`, "/")
	name = filepath.Base(name)
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == '/' || r == ';' {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." || clean == ".." {
		return "export.csv"
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".csv") {
		clean += ".csv"
	}
	return clean
}

// WriteDownloadHeaders sets safe HTTP headers for downloading a CSV attachment.
func WriteDownloadHeaders(w http.ResponseWriter, filename string) {
	safe := SanitizeFilename(filename)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safe}))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// Serve authorizes the caller, validates request parameters and columns, runs the query
// inside WithTenantTx, and streams a safe CSV file without logging customer records on error.
func Serve[T any](w http.ResponseWriter, r *http.Request, cfg Config[T]) {
	if cfg.Store == nil || cfg.Columns == nil || cfg.Stream == nil {
		slog.ErrorContext(r.Context(), "csv: export handler misconfigured", "export", safeExportName(cfg.Name))
		writeErrorJSON(w, http.StatusInternalServerError, "The export could not be completed. Please try again.", "")
		return
	}

	id, tenant, denyStatus, denyMsg := Authorize(r.Context(), cfg.RequiredPermissions...)
	if denyStatus != 0 {
		writeErrorJSON(w, denyStatus, denyMsg, "")
		return
	}

	req, err := ParseRequest(r)
	if err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			writeErrorJSON(w, http.StatusBadRequest, ve.Message, ve.Field)
			return
		}
		writeErrorJSON(w, http.StatusBadRequest, "We could not read that export request.", "")
		return
	}

	cols, err := cfg.Columns.Resolve(req.Columns)
	if err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			writeErrorJSON(w, http.StatusBadRequest, ve.Message, ve.Field)
			return
		}
		writeErrorJSON(w, http.StatusBadRequest, "Choose valid columns to export.", "columns")
		return
	}

	if cfg.ValidateFilters != nil {
		if err := cfg.ValidateFilters(req); err != nil {
			var ve *ValidationError
			if errors.As(err, &ve) {
				writeErrorJSON(w, http.StatusBadRequest, ve.Message, ve.Field)
				return
			}
			slog.ErrorContext(r.Context(), "csv: filter validation failed",
				"export", safeExportName(cfg.Name),
				"tenant_id", tenant.ID.String(),
				"err", sanitizeErrorValue(err))
			writeErrorJSON(w, http.StatusInternalServerError, "The export could not be completed. Please try again.", "")
			return
		}
	}

	// Record the export in its own transaction before the first row leaves the server. A
	// connection that breaks later cannot remove the record.
	if err := cfg.Store.WithTenantTx(r.Context(), tenant.ID, func(q *gen.Queries) error {
		return recordExport(r.Context(), q, tenant.ID, id, exportFacts(cfg, req, cols))
	}); err != nil {
		if clientClosed(r, err) {
			writeErrorJSON(w, 499, "The request was canceled.", "")
			return
		}
		slog.ErrorContext(r.Context(), "csv: export audit failed",
			"export", safeExportName(cfg.Name),
			"tenant_id", tenant.ID.String(),
			"err", sanitizeErrorValue(err))
		writeErrorJSON(w, http.StatusInternalServerError, "The export could not be completed. Please try again.", "")
		return
	}

	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = c.Header
	}

	cw := NewWriter(w)
	started := false
	startStream := func() error {
		if started {
			return nil
		}
		started = true
		WriteDownloadHeaders(w, cfg.Filename)
		w.WriteHeader(http.StatusOK)
		return cw.WriteHeader(headers)
	}

	cells := make([]string, len(cols))
	txErr := cfg.Store.WithTenantTx(r.Context(), tenant.ID, func(q *gen.Queries) error {
		return cfg.Stream(r.Context(), q, req, func(row T) error {
			if err := startStream(); err != nil {
				return err
			}
			for i, col := range cols {
				cells[i] = col.Value(row)
			}
			return cw.WriteRow(cells)
		})
	})

	if txErr != nil {
		var ve *ValidationError
		if !started && errors.As(txErr, &ve) {
			writeErrorJSON(w, http.StatusBadRequest, ve.Message, ve.Field)
			return
		}
		if clientClosed(r, txErr) {
			slog.InfoContext(r.Context(), "csv: client closed export stream",
				"export", safeExportName(cfg.Name),
				"tenant_id", tenant.ID.String(),
				"started", started,
				"rows_written", cw.RowsWritten())
			if !started {
				writeErrorJSON(w, 499, "The request was canceled.", "")
			}
			return
		}
		slog.ErrorContext(r.Context(), "csv: export failed",
			"export", safeExportName(cfg.Name),
			"tenant_id", tenant.ID.String(),
			"started", started,
			"rows_written", cw.RowsWritten(),
			"selected_count", len(req.SelectedIDs),
			"column_count", len(cols),
			"err", sanitizeErrorValue(txErr))
		if !started {
			writeErrorJSON(w, http.StatusInternalServerError, "The export could not be completed. Please try again.", "")
			return
		}
		// Rows are already on the way. Break the connection, so the browser sees a failed
		// download and not a short file that looks complete.
		panic(http.ErrAbortHandler)
	}

	if !started {
		if err := startStream(); err != nil {
			logStreamWriteError(r, cfg.Name, tenant.ID, cw.RowsWritten(), err)
			return
		}
	}
	if err := cw.Flush(); err != nil {
		logStreamWriteError(r, cfg.Name, tenant.ID, cw.RowsWritten(), err)
	}
}

func logStreamWriteError(r *http.Request, exportName string, tenantID uuid.UUID, rows int64, err error) {
	if clientClosed(r, err) {
		slog.InfoContext(r.Context(), "csv: client closed export stream",
			"export", safeExportName(exportName),
			"tenant_id", tenantID.String(),
			"rows_written", rows)
		return
	}
	slog.ErrorContext(r.Context(), "csv: stream flush failed",
		"export", safeExportName(exportName),
		"tenant_id", tenantID.String(),
		"rows_written", rows,
		"err", sanitizeErrorValue(err))
}

func writeErrorJSON(w http.ResponseWriter, status int, message, field string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	var fp *string
	if field != "" {
		fp = &field
	}
	_ = json.NewEncoder(w).Encode(apiErrorBody{Message: message, Field: fp})
}

func safeExportName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "records"
	}
	return name
}

func clientClosed(r *http.Request, err error) bool {
	if errors.Is(err, context.Canceled) && r != nil && errors.Is(r.Context().Err(), context.Canceled) {
		return true
	}
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

var (
	logEmailRE     = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	logPhoneRE     = regexp.MustCompile(`(?:\+?1[-.\s]?)?\(?\d{3}\)?[-.\s]?\d{3}[-.\s]?\d{4}`)
	logSensitiveKV = regexp.MustCompile(`(?i)\b([A-Za-z0-9_.]*(?:email|name|holder|owner|person|customer|phone|address|street|token|password|secret|cookie|row|record|cell|value|query)|q)\s*([=:])\s*`)
	logNextKV      = regexp.MustCompile(`\s+[A-Za-z0-9_.]+\s*[=:]`)
	logControlRepl = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
)

type sanitizedError struct {
	msg string
}

func (e sanitizedError) Error() string { return e.msg }

func sanitizeErrorValue(err error) error {
	if err == nil {
		return nil
	}
	return sanitizedError{msg: SanitizeErrorString(err.Error())}
}

func redactSensitiveKV(s string) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		loc := logSensitiveKV.FindStringIndex(s[pos:])
		if loc == nil {
			b.WriteString(s[pos:])
			break
		}
		valStart := pos + loc[1]
		b.WriteString(s[pos:valStart])
		if valStart >= len(s) {
			pos = valStart
			break
		}
		if strings.HasPrefix(s[valStart:], "[redacted]") {
			b.WriteString("[redacted]")
			pos = valStart + len("[redacted]")
			continue
		}
		if s[valStart] == '"' || s[valStart] == '\'' {
			quote := s[valStart]
			end := valStart + 1
			for end < len(s) {
				if s[end] == '\\' && end+1 < len(s) {
					end += 2
					continue
				}
				if s[end] == quote {
					end++
					break
				}
				end++
			}
			b.WriteString("[redacted]")
			pos = end
			continue
		}
		end := len(s)
		if dIdx := strings.IndexAny(s[valStart:], ",;)|:"); dIdx >= 0 && valStart+dIdx < end {
			end = valStart + dIdx
		}
		if nLoc := logNextKV.FindStringIndex(s[valStart:end]); nLoc != nil && valStart+nLoc[0] < end {
			end = valStart + nLoc[0]
		}
		b.WriteString("[redacted]")
		pos = end
	}
	return b.String()
}

// SanitizeErrorString removes control characters, emails, phone numbers, and common PII
// key-value fields from an error string before logging or reporting to Sentry.
func SanitizeErrorString(s string) string {
	s = logControlRepl.Replace(s)
	s = redactSensitiveKV(s)
	s = logEmailRE.ReplaceAllString(s, "[redacted-email]")
	s = logPhoneRE.ReplaceAllString(s, "[redacted-phone]")
	s = strings.TrimSpace(s)
	const maxRunes = 256
	if utf8.RuneCountInString(s) > maxRunes {
		runes := []rune(s)
		s = string(runes[:maxRunes]) + "..."
	}
	return s
}
