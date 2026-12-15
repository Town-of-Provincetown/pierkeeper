package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const (
	// DefaultDirectoryPage is the 1-based default page number for paged directories (#165).
	DefaultDirectoryPage = 1
	// DefaultDirectoryPageSize is the default row count per page across all seven indexes (#160, #165).
	DefaultDirectoryPageSize = 25
	// MaxDirectoryPageSize caps server page sizes so one request never loads an unbounded table.
	MaxDirectoryPageSize = 100
	// MaxDirectoryPage bounds page numbers so (page - 1) * pageSize always fits safely in int32.
	MaxDirectoryPage = 100000
	// MaxDirectoryQueryLen bounds the trimmed search query q in runes.
	MaxDirectoryQueryLen = 200
)

// DirectorySortDirection is the allowlisted SQL sort direction ("asc" or "desc").
type DirectorySortDirection string

const (
	DirectorySortAsc  DirectorySortDirection = "asc"
	DirectorySortDesc DirectorySortDirection = "desc"
)

// Valid reports whether d is "asc" or "desc".
func (d DirectorySortDirection) Valid() bool {
	return d == DirectorySortAsc || d == DirectorySortDesc
}

// SQL returns the uppercase SQL direction keyword ("ASC" or "DESC").
func (d DirectorySortDirection) SQL() string {
	if d == DirectorySortDesc {
		return "DESC"
	}
	return "ASC"
}

// DirectorySortSpec binds an allowlisted API sort key to a static SQL expression.
// Expr and IDExpr must be compile-time SQL expressions — never user-supplied strings.
type DirectorySortSpec struct {
	Expr       string
	IDExpr     string
	DefaultDir DirectorySortDirection
}

// DirectorySpec configures allowlisted views, sort fields, and optional filters for one
// paged harbormaster directory (#165).
type DirectorySpec struct {
	Views        []string
	DefaultView  string
	SortFields   map[string]DirectorySortSpec
	DefaultSort  string
	DefaultDir   DirectorySortDirection
	IDColumn     string
	FilterKeys   []string
	FilterValues map[string][]string
}

// DirectoryRawParams captures already-bound query parameters (e.g. from oapi-codegen params)
// for shared validation via ParseDirectoryParams.
type DirectoryRawParams struct {
	Page     *int
	PageSize *int
	Q        *string
	View     *string
	Sort     *string
	Dir      *DirectorySortDirection
	Filters  map[string]string
}

// DirectoryQuery holds validated, bounded pagination, search, view, sort, and filter values.
type DirectoryQuery struct {
	Page     int
	PageSize int
	Q        string
	View     string
	Sort     string
	Dir      DirectorySortDirection
	Filters  map[string]string

	sortExpr string
	idExpr   string
}

// Offset returns the 0-based SQL row offset ((Page - 1) * PageSize).
func (q DirectoryQuery) Offset() int {
	return (q.Page - 1) * q.PageSize
}

// Limit returns PageSize.
func (q DirectoryQuery) Limit() int {
	return q.PageSize
}

// Offset32 returns the bounded 0-based SQL row offset as int32.
func (q DirectoryQuery) Offset32() int32 {
	// Page <= MaxDirectoryPage (100000) and PageSize <= MaxDirectoryPageSize (100), so
	// (Page - 1) * PageSize <= 9,999,900, well within int32 range.
	return int32(q.Offset()) // #nosec G115 -- bounded by MaxDirectoryPage * MaxDirectoryPageSize
}

// Limit32 returns PageSize as int32.
func (q DirectoryQuery) Limit32() int32 {
	return int32(q.PageSize) // #nosec G115 -- bounded by MaxDirectoryPageSize
}

// OrderByClause returns a deterministic SQL ORDER BY expression (without the ORDER BY keyword)
// that always appends a deterministic id tie-break matching the active direction.
func (q DirectoryQuery) OrderByClause() string {
	dirSQL := q.Dir.SQL()
	idCol := q.idExpr
	if idCol == "" {
		idCol = "id"
	}
	if q.sortExpr == "" {
		return idCol + " " + dirSQL
	}
	return fmt.Sprintf("%s %s, %s %s", q.sortExpr, dirSQL, idCol, dirSQL)
}

// LikePattern escapes LIKE/ILIKE metacharacters in Q and wraps it in %...%, or returns ""
// when Q is empty.
func (q DirectoryQuery) LikePattern() string {
	if q.Q == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + replacer.Replace(q.Q) + "%"
}

// Filter returns the validated value for an allowlisted filter key, or "" if unset.
func (q DirectoryQuery) Filter(key string) string {
	if q.Filters == nil {
		return ""
	}
	return q.Filters[key]
}

// DirectoryQueryError describes a 400 validation error mapped to ErrorResponse { message, field }.
type DirectoryQueryError struct {
	Field   string
	Message string
}

func (e *DirectoryQueryError) Error() string { return e.Message }

// ErrorResponse converts the validation error into the generated API ErrorResponse envelope.
func (e *DirectoryQueryError) ErrorResponse() ErrorResponse {
	return ErrorResponse{Message: e.Message, Field: fieldPtr(e.Field)}
}

// DirectoryMeta matches the OpenAPI DirectoryPageMeta contract (#165).
type DirectoryMeta struct {
	Page       int                    `json:"page"`
	PageSize   int                    `json:"pageSize"`
	Total      int                    `json:"total"`
	From       int                    `json:"from"`
	To         int                    `json:"to"`
	View       string                 `json:"view"`
	Sort       string                 `json:"sort"`
	Dir        DirectorySortDirection `json:"dir"`
	ViewCounts map[string]int         `json:"viewCounts"`
}

// ParseDirectoryQuery parses and validates standard paged-directory query parameters from r
// against spec. Invalid parameters return a *DirectoryQueryError naming the offending field.
func ParseDirectoryQuery(r *http.Request, spec DirectorySpec) (DirectoryQuery, *DirectoryQueryError) {
	if r == nil || r.URL == nil {
		return ParseDirectoryValues(url.Values{}, spec)
	}
	return ParseDirectoryValues(r.URL.Query(), spec)
}

// ParseDirectoryValues parses and validates standard paged-directory query parameters from url.Values.
func ParseDirectoryValues(values url.Values, spec DirectorySpec) (DirectoryQuery, *DirectoryQueryError) {
	var raw DirectoryRawParams

	if values.Has("page") {
		s := strings.TrimSpace(values.Get("page"))
		n, err := strconv.Atoi(s)
		if err != nil {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "page",
				Message: "Page must be a whole number of 1 or more.",
			}
		}
		raw.Page = &n
	}

	if values.Has("pageSize") {
		s := strings.TrimSpace(values.Get("pageSize"))
		n, err := strconv.Atoi(s)
		if err != nil {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "pageSize",
				Message: fmt.Sprintf("Page size must be a whole number from 1 to %d.", MaxDirectoryPageSize),
			}
		}
		raw.PageSize = &n
	}

	if values.Has("q") {
		s := values.Get("q")
		raw.Q = &s
	}

	if values.Has("view") {
		s := values.Get("view")
		raw.View = &s
	}

	if values.Has("sort") {
		s := values.Get("sort")
		raw.Sort = &s
	}

	if values.Has("dir") {
		s := strings.TrimSpace(values.Get("dir"))
		if s != "" {
			d := DirectorySortDirection(s)
			raw.Dir = &d
		}
	}

	if len(spec.FilterKeys) > 0 {
		raw.Filters = make(map[string]string, len(spec.FilterKeys))
		for _, key := range spec.FilterKeys {
			if values.Has(key) {
				raw.Filters[key] = values.Get(key)
			}
		}
	}

	return ParseDirectoryParams(raw, spec)
}

// ParseDirectoryParams validates already-parsed directory parameters against spec.
func ParseDirectoryParams(raw DirectoryRawParams, spec DirectorySpec) (DirectoryQuery, *DirectoryQueryError) {
	page := DefaultDirectoryPage
	if raw.Page != nil {
		if *raw.Page < 1 || *raw.Page > MaxDirectoryPage {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "page",
				Message: fmt.Sprintf("Page must be a number from 1 to %d.", MaxDirectoryPage),
			}
		}
		page = *raw.Page
	}

	pageSize := DefaultDirectoryPageSize
	if raw.PageSize != nil {
		if *raw.PageSize < 1 || *raw.PageSize > MaxDirectoryPageSize {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "pageSize",
				Message: fmt.Sprintf("Page size must be from 1 to %d.", MaxDirectoryPageSize),
			}
		}
		pageSize = *raw.PageSize
	}

	q := ""
	if raw.Q != nil {
		q = strings.TrimSpace(*raw.Q)
		if utf8.RuneCountInString(q) > MaxDirectoryQueryLen {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "q",
				Message: fmt.Sprintf("Search query must be at most %d characters.", MaxDirectoryQueryLen),
			}
		}
	}

	view := spec.DefaultView
	if view == "" && len(spec.Views) > 0 {
		view = spec.Views[0]
	}
	if raw.View != nil {
		v := strings.TrimSpace(*raw.View)
		if v != "" {
			if !slices.Contains(spec.Views, v) {
				return DirectoryQuery{}, &DirectoryQueryError{
					Field:   "view",
					Message: "Unknown directory view.",
				}
			}
			view = v
		}
	}
	if view != "" && len(spec.Views) > 0 && !slices.Contains(spec.Views, view) {
		return DirectoryQuery{}, &DirectoryQueryError{
			Field:   "view",
			Message: "Unknown directory view.",
		}
	}

	sortKey := spec.DefaultSort
	if raw.Sort != nil {
		s := strings.TrimSpace(*raw.Sort)
		if s != "" {
			if _, ok := spec.SortFields[s]; !ok {
				return DirectoryQuery{}, &DirectoryQueryError{
					Field:   "sort",
					Message: "Unknown sort field.",
				}
			}
			sortKey = s
		}
	}

	var sortSpec DirectorySortSpec
	if sortKey != "" {
		var ok bool
		sortSpec, ok = spec.SortFields[sortKey]
		if !ok {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "sort",
				Message: "Unknown sort field.",
			}
		}
	}

	dir := spec.DefaultDir
	if sortSpec.DefaultDir != "" {
		dir = sortSpec.DefaultDir
	}
	if dir == "" {
		dir = DirectorySortAsc
	}
	if raw.Dir != nil && *raw.Dir != "" {
		if !raw.Dir.Valid() {
			return DirectoryQuery{}, &DirectoryQueryError{
				Field:   "dir",
				Message: "Sort direction must be asc or desc.",
			}
		}
		dir = *raw.Dir
	}
	if !dir.Valid() {
		return DirectoryQuery{}, &DirectoryQueryError{
			Field:   "dir",
			Message: "Sort direction must be asc or desc.",
		}
	}

	idExpr := spec.IDColumn
	if sortSpec.IDExpr != "" {
		idExpr = sortSpec.IDExpr
	}
	if idExpr == "" {
		idExpr = "id"
	}

	filters := map[string]string{}
	if len(spec.FilterKeys) > 0 && len(raw.Filters) > 0 {
		for _, key := range spec.FilterKeys {
			val, ok := raw.Filters[key]
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			if val == "" {
				continue
			}
			if allowed := spec.FilterValues[key]; len(allowed) > 0 && !slices.Contains(allowed, val) {
				return DirectoryQuery{}, &DirectoryQueryError{
					Field:   key,
					Message: fmt.Sprintf("Unknown %s filter value.", key),
				}
			}
			filters[key] = val
		}
	}

	return DirectoryQuery{
		Page:     page,
		PageSize: pageSize,
		Q:        q,
		View:     view,
		Sort:     sortKey,
		Dir:      dir,
		Filters:  filters,
		sortExpr: sortSpec.Expr,
		idExpr:   idExpr,
	}, nil
}

// BuildDirectoryMeta computes the 1-based display range (0/0 when empty) and copies viewCounts
// into a non-nil map matching DirectoryPageMeta (#165).
func BuildDirectoryMeta(query DirectoryQuery, total, rowCount int, viewCounts map[string]int) DirectoryMeta {
	if total < 0 {
		total = 0
	}
	from, to := 0, 0
	if total > 0 && rowCount > 0 {
		from = query.Offset() + 1
		to = query.Offset() + rowCount
	}
	counts := make(map[string]int, len(viewCounts))
	for k, v := range viewCounts {
		counts[k] = v
	}
	return DirectoryMeta{
		Page:       query.Page,
		PageSize:   query.PageSize,
		Total:      total,
		From:       from,
		To:         to,
		View:       query.View,
		Sort:       query.Sort,
		Dir:        query.Dir,
		ViewCounts: counts,
	}
}

// RequireTenantDirectoryContext verifies authentication, path-resolved tenant context, and
// town-admin (or platform super-user inside a town) authorization before any directory query runs.
// Returns (tenant, identity, 0) on success, or HTTP 401 / 403 on refusal.
func RequireTenantDirectoryContext(ctx context.Context) (tenancy.Tenant, *auth.Identity, int) {
	id, ok := auth.IdentityFrom(ctx)
	if !ok {
		return tenancy.Tenant{}, nil, http.StatusUnauthorized
	}
	tenant, atTenant := tenancy.FromContext(ctx)
	if !atTenant || tenant == nil {
		return tenancy.Tenant{}, nil, http.StatusForbidden
	}
	if !id.IsAdminHere() && !id.IsPlatformAdmin {
		return tenancy.Tenant{}, nil, http.StatusForbidden
	}
	if !id.IsPlatformAdmin && id.TenantID != uuid.Nil && id.TenantID != tenant.ID {
		return tenancy.Tenant{}, nil, http.StatusForbidden
	}
	return *tenant, id, 0
}

// WriteDirectoryError writes a 400 ErrorResponse naming the offending query parameter.
func WriteDirectoryError(w http.ResponseWriter, err *DirectoryQueryError) {
	if err == nil {
		return
	}
	writeAPIErrorField(w, http.StatusBadRequest, err.Message, err.Field)
}

// RunTenantDirectory enforces authentication and admin authorization, parses/validates query
// parameters against spec, and executes fn inside s.store.WithTenantTx. Unauthorized (401/403)
// and invalid-parameter (400) requests fail before any DB transaction or query executes.
func RunTenantDirectory(
	w http.ResponseWriter,
	r *http.Request,
	s *Server,
	spec DirectorySpec,
	fn func(ctx context.Context, q *gen.Queries, tenant tenancy.Tenant, id *auth.Identity, query DirectoryQuery) (any, error),
) {
	tenant, id, status := RequireTenantDirectoryContext(r.Context())
	if status == http.StatusUnauthorized {
		writeAPIError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	if status == http.StatusForbidden {
		writeAPIError(w, http.StatusForbidden, "Administrator access required.")
		return
	}

	query, fieldErr := ParseDirectoryQuery(r, spec)
	if fieldErr != nil {
		WriteDirectoryError(w, fieldErr)
		return
	}

	if s == nil || s.store == nil {
		handlerError(w, r, errors.New("directory: store is not configured"))
		return
	}

	var result any
	err := s.store.WithTenantTx(r.Context(), tenant.ID, func(q *gen.Queries) error {
		var fnErr error
		result, fnErr = fn(r.Context(), q, tenant, id, query)
		return fnErr
	})
	if err != nil {
		var dirErr *DirectoryQueryError
		if errors.As(err, &dirErr) {
			WriteDirectoryError(w, dirErr)
			return
		}
		handlerError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, result)
}

// WithTenantDirectoryTx enforces auth/tenant scoping, validates raw parameters, and runs fn
// inside s.store.WithTenantTx for strict oapi-codegen handlers. Returns (status, fieldErr, err)
// where status is 401/403 before any DB call, fieldErr is non-nil for 400 validation errors,
// and err is non-nil for unexpected internal errors.
func WithTenantDirectoryTx(
	ctx context.Context,
	s *Server,
	spec DirectorySpec,
	raw DirectoryRawParams,
	fn func(ctx context.Context, q *gen.Queries, tenant tenancy.Tenant, id *auth.Identity, query DirectoryQuery) error,
) (int, *DirectoryQueryError, error) {
	tenant, id, status := RequireTenantDirectoryContext(ctx)
	if status != 0 {
		return status, nil, nil
	}

	query, fieldErr := ParseDirectoryParams(raw, spec)
	if fieldErr != nil {
		return http.StatusBadRequest, fieldErr, nil
	}

	if s == nil || s.store == nil {
		return 0, nil, errors.New("directory: store is not configured")
	}

	err := s.store.WithTenantTx(ctx, tenant.ID, func(q *gen.Queries) error {
		return fn(ctx, q, tenant, id, query)
	})
	if err != nil {
		var dirErr *DirectoryQueryError
		if errors.As(err, &dirErr) {
			return http.StatusBadRequest, dirErr, nil
		}
		return 0, nil, err
	}
	return http.StatusOK, nil, nil
}
