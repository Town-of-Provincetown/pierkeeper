package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/phone"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const peopleExportBatchSize = 500

type peopleExportRow struct {
	row            gen.ExportPeopleDirectoryRow
	holds          string
	twoFactorKinds []string
}

type peopleExportQuery struct {
	q         string
	view      string
	sortBy    string
	sortDir   string
	holds     string
	account   string
	kind      string
	residency string
}

// peopleExportColumns defines the 11 visible data columns for the People CSV export.
// The UI-only actions column is omitted so callers cannot export it.
var peopleExportColumns = csv.MustColumnSet[peopleExportRow](
	csv.Column[peopleExportRow]{
		Key:    "name",
		Header: "Name",
		Value:  func(r peopleExportRow) string { return formatPeopleExportName(r.row) },
	},
	csv.Column[peopleExportRow]{
		Key:    "residency",
		Header: "Residency",
		Value:  func(peopleExportRow) string { return "" },
	},
	csv.Column[peopleExportRow]{
		Key:    "contact",
		Header: "Contact",
		Value:  func(r peopleExportRow) string { return formatPeopleExportContact(r.row) },
	},
	csv.Column[peopleExportRow]{
		Key:    "holds",
		Header: "Holds",
		Value:  func(r peopleExportRow) string { return r.holds },
	},
	csv.Column[peopleExportRow]{
		Key:    "vessels",
		Header: "Vessels",
		Value:  func(r peopleExportRow) string { return strconv.Itoa(int(r.row.VesselCount)) },
	},
	csv.Column[peopleExportRow]{
		Key:    "balance",
		Header: "Balance",
		Value:  func(r peopleExportRow) string { return formatPeopleExportBalance(r.row.BalanceCents, r.row.HasBillingHistory) },
	},
	csv.Column[peopleExportRow]{
		Key:    "account",
		Header: "Account",
		Value:  func(r peopleExportRow) string { return formatPeopleExportAccount(r.row) },
	},
	csv.Column[peopleExportRow]{
		Key:    "twoFactor",
		Header: "Sign-in",
		Value:  func(r peopleExportRow) string { return formatPeopleExportTwoFactor(r.twoFactorKinds) },
	},
	csv.Column[peopleExportRow]{
		Key:    "customerSince",
		Header: "Customer since",
		Value:  func(r peopleExportRow) string { return formatPeopleExportCustomerSince(r.row.CreatedAt) },
	},
	csv.Column[peopleExportRow]{
		Key:    "mailingAddress",
		Header: "Mailing address",
		Value:  func(r peopleExportRow) string { return formatPeopleExportMailingAddress(r.row.MailingAddressJson) },
	},
	csv.Column[peopleExportRow]{
		Key:    "preferredContact",
		Header: "Preferred contact",
		Value:  func(peopleExportRow) string { return "" },
	},
)

// handleExportPeopleDirectoryCSV streams filtered or selected People rows as a CSV attachment.
func (s *Server) handleExportPeopleDirectoryCSV(w http.ResponseWriter, r *http.Request) {
	filename := "people.csv"
	if tenant, ok := tenancy.FromContext(r.Context()); ok && tenant != nil {
		if slug := strings.TrimSpace(tenant.Slug); slug != "" {
			filename = slug + "-people.csv"
		}
	}

	csv.Serve(w, r, csv.Config[peopleExportRow]{
		Name:     "people",
		Records:  "people",
		Filename: filename,
		Store:    s.store,
		Columns:  peopleExportColumns,
		ValidateFilters: func(req csv.Request) error {
			_, err := parsePeopleExportFilters(req)
			return err
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(peopleExportRow) error) error {
			return streamPeopleDirectoryExport(ctx, q, req, emit)
		},
	})
}

func streamPeopleDirectoryExport(
	ctx context.Context,
	q *gen.Queries,
	req csv.Request,
	emit func(peopleExportRow) error,
) error {
	query, err := parsePeopleExportFilters(req)
	if err != nil {
		return err
	}

	selectedIDs := req.SelectedIDs
	hasSelectedIDs := len(selectedIDs) > 0
	if selectedIDs == nil {
		selectedIDs = []uuid.UUID{}
	}

	pattern := ""
	phoneDigits := ""
	if !hasSelectedIDs {
		pattern = DirectoryQuery{Q: query.q}.LikePattern()
		phoneDigits = peoplePhoneSearchDigits(query.q)
	}

	rows, err := q.ExportPeopleDirectory(ctx, gen.ExportPeopleDirectoryParams{
		HasSelectedIds:  hasSelectedIDs,
		HoldsFilter:     query.holds,
		ViewName:        query.view,
		SortKey:         query.sortBy,
		SortDir:         query.sortDir,
		SelectedIds:     selectedIDs,
		Pattern:         pattern,
		PhoneDigits:     phoneDigits,
		KindFilter:      query.kind,
		ResidencyFilter: query.residency,
		AccountFilter:   query.account,
	})
	if err != nil {
		return err
	}

	needHolds := peopleExportWantsColumn(req.Columns, "holds")
	needTwoFactor := peopleExportWantsColumn(req.Columns, "twoFactor")

	for start := 0; start < len(rows); start += peopleExportBatchSize {
		end := min(start+peopleExportBatchSize, len(rows))
		batch := rows[start:end]

		var holdsByUser map[uuid.UUID][]string
		var factorsByUser map[uuid.UUID][]string
		if needHolds || needTwoFactor {
			userIDs := make([]uuid.UUID, len(batch))
			for i, r := range batch {
				userIDs[i] = r.ID
			}
			if needHolds {
				holdsByUser, err = loadPeopleExportHolds(ctx, q, userIDs)
				if err != nil {
					return err
				}
			}
			if needTwoFactor {
				factorsByUser, err = loadPeopleExportFactors(ctx, q, userIDs)
				if err != nil {
					return err
				}
			}
		}

		for _, r := range batch {
			out := peopleExportRow{
				row:            r,
				holds:          strings.Join(holdsByUser[r.ID], "; "),
				twoFactorKinds: factorsByUser[r.ID],
			}
			if err := emit(out); err != nil {
				return err
			}
		}
	}

	return nil
}

func loadPeopleExportHolds(ctx context.Context, q *gen.Queries, userIDs []uuid.UUID) (map[uuid.UUID][]string, error) {
	holdsByUser := make(map[uuid.UUID][]string, len(userIDs))

	permits, err := q.ListPeopleDirectoryActivePermits(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, pm := range permits {
		holdsByUser[pm.HolderUserID] = append(
			holdsByUser[pm.HolderUserID],
			formatPeopleExportPermitHold(pm.PermitNumber, pm.PermitTypeName),
		)
	}

	waitlists, err := q.ListPeopleDirectoryWaitlists(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, wl := range waitlists {
		holdsByUser[wl.UserID] = append(
			holdsByUser[wl.UserID],
			formatPeopleExportWaitlistHold(wl.CreatedAt, wl.ApplicationNumber, wl.PermitTypeName, wl.Status),
		)
	}

	return holdsByUser, nil
}

func loadPeopleExportFactors(ctx context.Context, q *gen.Queries, userIDs []uuid.UUID) (map[uuid.UUID][]string, error) {
	factorsByUser := make(map[uuid.UUID][]string, len(userIDs))
	factorRows, err := q.ListPeopleDirectoryFactorKinds(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	for _, fr := range factorRows {
		factorsByUser[fr.UserID] = fr.Kinds
	}
	return factorsByUser, nil
}

func parsePeopleExportFilters(req csv.Request) (peopleExportQuery, error) {
	out := peopleExportQuery{
		view:    peopleDirectorySpec.DefaultView,
		sortBy:  peopleDirectorySpec.DefaultSort,
		sortDir: string(peopleDirectorySpec.DefaultDir),
	}
	if req.Filters == nil {
		return out, nil
	}
	f := req.Filters
	out.q = strings.TrimSpace(f.Q)

	if f.View != "" {
		if !slices.Contains(peopleDirectorySpec.Views, f.View) {
			return peopleExportQuery{}, &csv.ValidationError{
				Message: "Unknown directory view.",
				Field:   "filters.view",
			}
		}
		out.view = f.View
	}

	if f.SortBy != "" {
		sortSpec, ok := peopleDirectorySpec.SortFields[f.SortBy]
		if !ok {
			return peopleExportQuery{}, &csv.ValidationError{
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
		out.sortDir = f.SortDir
	}

	if len(f.Criteria) > 0 {
		keys := make([]string, 0, len(f.Criteria))
		for k := range f.Criteria {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if !slices.Contains(peopleDirectorySpec.FilterKeys, k) {
				return peopleExportQuery{}, &csv.ValidationError{
					Message: "Unknown filter criterion.",
					Field:   "filters.criteria." + k,
				}
			}
			raw := f.Criteria[k]
			if raw == nil {
				continue
			}
			strVal, ok := raw.(string)
			if !ok {
				return peopleExportQuery{}, &csv.ValidationError{
					Message: fmt.Sprintf("Filter %s must be a text value.", k),
					Field:   "filters.criteria." + k,
				}
			}
			val := strings.TrimSpace(strVal)
			if val == "" {
				continue
			}
			if allowed := peopleDirectorySpec.FilterValues[k]; len(allowed) > 0 && !slices.Contains(allowed, val) {
				return peopleExportQuery{}, &csv.ValidationError{
					Message: fmt.Sprintf("Unknown %s filter value.", k),
					Field:   "filters.criteria." + k,
				}
			}
			switch k {
			case "holds":
				out.holds = val
			case "account":
				out.account = val
			case "kind":
				out.kind = val
			case "residency":
				out.residency = val
			}
		}
	}

	return out, nil
}

func peopleExportWantsColumn(requested []string, key string) bool {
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

func formatPeopleExportName(r gen.ExportPeopleDirectoryRow) string {
	if r.DisplayName != nil {
		if name := strings.TrimSpace(*r.DisplayName); name != "" {
			return name
		}
	}
	if email := strings.TrimSpace(r.Email); email != "" {
		return email
	}
	if formatted := phone.Format(strings.TrimSpace(r.Phone)); formatted != "" {
		return formatted
	}
	return "Unnamed"
}

func formatPeopleExportContact(r gen.ExportPeopleDirectoryRow) string {
	email := strings.TrimSpace(r.Email)
	formattedPhone := phone.Format(strings.TrimSpace(r.Phone))
	switch {
	case email != "" && formattedPhone != "":
		return email + " · " + formattedPhone
	case email != "":
		return email
	default:
		return formattedPhone
	}
}

func formatPeopleExportPermitHold(permitNumber, permitTypeName string) string {
	label := strings.TrimSpace(permitNumber)
	if label == "" {
		label = "Pending #"
	}
	ptName := strings.TrimSpace(permitTypeName)
	if ptName == "" {
		return label
	}
	return label + " (" + ptName + ")"
}

func formatPeopleExportWaitlistHold(createdAt pgtype.Timestamptz, applicationNumber int32, permitTypeName, status string) string {
	ref := peopleAppReference(createdAt, applicationNumber)
	ptName := strings.TrimSpace(permitTypeName)
	st := strings.TrimSpace(status)
	switch {
	case ptName != "" && st != "":
		return ref + " (" + ptName + ", " + st + ")"
	case ptName != "":
		return ref + " (" + ptName + ")"
	case st != "":
		return ref + " (" + st + ")"
	default:
		return ref
	}
}

func formatPeopleExportBalance(balanceCents int32, hasBillingHistory bool) string {
	if balanceCents > 0 {
		return formatDollarsCents(int(balanceCents))
	}
	if hasBillingHistory {
		return "$0.00"
	}
	return ""
}

func formatPeopleExportAccount(r gen.ExportPeopleDirectoryRow) string {
	parts := make([]string, 0, 3)
	if r.Status == "active" {
		parts = append(parts, "Active")
	} else {
		parts = append(parts, "Blocked")
	}
	if !r.HasAccount {
		parts = append(parts, "No sign-in yet")
	} else if strings.TrimSpace(r.Email) != "" && !r.EmailVerifiedAt.Valid {
		parts = append(parts, "Unverified")
	}
	if r.Role == "admin" {
		parts = append(parts, "Staff")
	}
	return strings.Join(parts, " · ")
}

func formatPeopleExportTwoFactor(kinds []string) string {
	if len(kinds) == 0 {
		return "No two-factor"
	}
	labels := make([]string, 0, len(kinds))
	for _, k := range kinds {
		switch k {
		case "passkey":
			labels = append(labels, "Passkey")
		case "totp":
			labels = append(labels, "Authenticator app")
		case "email":
			labels = append(labels, "Email codes")
		default:
			if trimmed := strings.TrimSpace(k); trimmed != "" {
				labels = append(labels, trimmed)
			}
		}
	}
	if len(labels) == 0 {
		return "No two-factor"
	}
	return "Two-factor: " + strings.Join(labels, ", ")
}

func formatPeopleExportCustomerSince(ts pgtype.Timestamptz) string {
	if !ts.Valid {
		return ""
	}
	return ts.Time.UTC().Format("Jan 2, 2006")
}

func formatPeopleExportMailingAddress(raw []byte) string {
	if formatted := formatMailingAddress(raw); formatted != nil {
		return *formatted
	}
	return ""
}
