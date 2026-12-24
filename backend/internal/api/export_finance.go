package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// The server returns the invoice and charge lists whole, and the page filters and sorts them
// (web/src/lib/localDirectory.ts). So the page sends the ids it shows, in the order it shows them.

type invoiceExportRow struct {
	row gen.ListInvoicesForTenantRow
	loc *time.Location
}

var invoicesExportColumns = csv.MustColumnSet(
	csv.Column[invoiceExportRow]{Key: "reference", Header: "Invoice", Value: func(r invoiceExportRow) string {
		return billing.InvoiceReference(r.row.IssuedAt.Time, int(r.row.InvoiceNumber))
	}},
	csv.Column[invoiceExportRow]{Key: "customer", Header: "Customer", Value: func(r invoiceExportRow) string { return strOrEmpty(r.row.HolderName) }},
	csv.Column[invoiceExportRow]{Key: "email", Header: "Email", Value: func(r invoiceExportRow) string { return r.row.HolderEmail }},
	csv.Column[invoiceExportRow]{Key: "status", Header: "Status", Value: func(r invoiceExportRow) string { return exportLabel(r.row.Status) }},
	csv.Column[invoiceExportRow]{Key: "issued", Header: "Issued", Value: func(r invoiceExportRow) string { return exportDay(r.row.IssuedAt, r.loc) }},
	csv.Column[invoiceExportRow]{Key: "paid", Header: "Paid", Value: func(r invoiceExportRow) string { return exportDay(r.row.PaidAt, r.loc) }},
	csv.Column[invoiceExportRow]{Key: "total", Header: "Total", Value: func(r invoiceExportRow) string { return exportMoney(r.row.TotalCents) }},
	csv.Column[invoiceExportRow]{Key: "balance", Header: "Balance due", Value: func(r invoiceExportRow) string { return exportMoney(r.row.BalanceCents) }},
	csv.Column[invoiceExportRow]{Key: "memo", Header: "Memo", Value: func(r invoiceExportRow) string { return r.row.Memo }},
)

type chargeExportRow struct {
	row gen.ListChargesForTenantRow
	loc *time.Location
}

var chargesExportColumns = csv.MustColumnSet(
	csv.Column[chargeExportRow]{Key: "description", Header: "Charge", Value: func(r chargeExportRow) string { return r.row.Description }},
	csv.Column[chargeExportRow]{Key: "customer", Header: "Customer", Value: func(r chargeExportRow) string { return strOrEmpty(r.row.HolderName) }},
	csv.Column[chargeExportRow]{Key: "email", Header: "Email", Value: func(r chargeExportRow) string { return r.row.HolderEmail }},
	csv.Column[chargeExportRow]{Key: "kind", Header: "Kind", Value: func(r chargeExportRow) string { return exportLabel(r.row.Kind) }},
	csv.Column[chargeExportRow]{Key: "glCode", Header: "GL code", Value: func(r chargeExportRow) string { return r.row.GlCode }},
	csv.Column[chargeExportRow]{Key: "status", Header: "Status", Value: func(r chargeExportRow) string { return exportLabel(r.row.Status) }},
	csv.Column[chargeExportRow]{Key: "amount", Header: "Amount", Value: func(r chargeExportRow) string { return exportMoney(r.row.AmountCents) }},
	csv.Column[chargeExportRow]{Key: "created", Header: "Created", Value: func(r chargeExportRow) string { return exportDay(r.row.CreatedAt, r.loc) }},
	csv.Column[chargeExportRow]{Key: "paid", Header: "Paid", Value: func(r chargeExportRow) string { return exportDay(r.row.PaidAt, r.loc) }},
	csv.Column[chargeExportRow]{Key: "method", Header: "Method", Value: func(r chargeExportRow) string { return exportPaymentMethod(r.row) }},
	csv.Column[chargeExportRow]{Key: "paymentReference", Header: "Payment reference", Value: func(r chargeExportRow) string { return r.row.Reference }},
)

func exportMoney(cents int32) string { return fmt.Sprintf("%d.%02d", cents/100, cents%100) }

func exportDay(at pgtype.Timestamptz, loc *time.Location) string {
	if !at.Valid {
		return ""
	}
	return at.Time.In(loc).Format(time.DateOnly)
}

// exportLabel shows a stored key as words: "permit_fee" gives "Permit fee".
func exportLabel(key string) string {
	if key == "" {
		return ""
	}
	return strings.ToUpper(key[:1]) + strings.ReplaceAll(key[1:], "_", " ")
}

func exportPaymentMethod(c gen.ListChargesForTenantRow) string {
	method := exportLabel(c.Method)
	if c.Method == "us_bank_account" {
		method = "Bank"
	}
	if brand := strOrEmpty(c.CardBrand); brand != "" {
		method = strings.TrimSpace(exportLabel(brand) + " " + strOrEmpty(c.CardLast4))
	}
	return method
}

// financeExportStatus reads the one filter of a finance list: view is "all" or a status.
// Search, sort and other filters are the work of the page, which sends selectedIds.
func financeExportStatus(req csv.Request, statuses ...string) (*string, error) {
	f := req.Filters
	if f == nil {
		return nil, nil
	}
	refuse := func(field string) error {
		return &csv.ValidationError{Message: "Send selectedIds to export a search, a sort or a filter of this list.", Field: field}
	}
	switch {
	case strings.TrimSpace(f.Q) != "":
		return nil, refuse("filters.q")
	case f.SortBy != "":
		return nil, refuse("filters.sortBy")
	case f.SortDir != "":
		return nil, refuse("filters.sortDir")
	case len(f.Criteria) > 0:
		return nil, refuse("filters.criteria")
	case f.View == "" || f.View == "all":
		return nil, nil
	case !slices.Contains(statuses, f.View):
		return nil, &csv.ValidationError{Message: "Unknown directory view.", Field: "filters.view"}
	}
	return &f.View, nil
}

// emitSelected gives the rows to emit. With selected ids, it gives only those rows, in the order
// of the ids. An id of another municipality is not in rows, so it gives nothing.
func emitSelected[T any](rows []T, selected []uuid.UUID, idOf func(T) uuid.UUID, emit func(T) error) error {
	if len(selected) > 0 {
		byID := make(map[uuid.UUID]T, len(rows))
		for _, row := range rows {
			byID[idOf(row)] = row
		}
		rows = make([]T, 0, len(selected))
		for _, id := range selected {
			if row, ok := byID[id]; ok {
				rows = append(rows, row)
			}
		}
	}
	for _, row := range rows {
		if err := emit(row); err != nil {
			return err
		}
	}
	return nil
}

func exportFilename(ctx context.Context, records string) string {
	if tenant, ok := tenancy.FromContext(ctx); ok && tenant != nil && strings.TrimSpace(tenant.Slug) != "" {
		return strings.TrimSpace(tenant.Slug) + "-" + records + ".csv"
	}
	return records + ".csv"
}

// handleExportInvoicesCSV streams invoices as CSV (#26).
func (s *Server) handleExportInvoicesCSV(w http.ResponseWriter, r *http.Request) {
	var status *string
	csv.Serve(w, r, csv.Config[invoiceExportRow]{
		Name: "invoices", Records: "invoices", Filename: exportFilename(r.Context(), "invoices"),
		Store: s.store, Columns: invoicesExportColumns,
		ValidateFilters: func(req csv.Request) (err error) {
			status, err = financeExportStatus(req, "open", "paid", "void", "refunded")
			return err
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(invoiceExportRow) error) error {
			rows, err := q.ListInvoicesForTenant(ctx, gen.ListInvoicesForTenantParams{Status: status})
			if err != nil {
				return err
			}
			return emitSelected(rows, req.SelectedIDs, func(row gen.ListInvoicesForTenantRow) uuid.UUID { return row.ID },
				func(row gen.ListInvoicesForTenantRow) error { return emit(invoiceExportRow{row, req.Location()}) })
		},
	})
}

// handleExportChargesCSV streams charges as CSV (#26).
func (s *Server) handleExportChargesCSV(w http.ResponseWriter, r *http.Request) {
	var status *string
	csv.Serve(w, r, csv.Config[chargeExportRow]{
		Name: "charges", Records: "charges", Filename: exportFilename(r.Context(), "charges"),
		Store: s.store, Columns: chargesExportColumns,
		ValidateFilters: func(req csv.Request) (err error) {
			status, err = financeExportStatus(req, "owed", "paid", "void", "refunded")
			return err
		},
		Stream: func(ctx context.Context, q *gen.Queries, req csv.Request, emit func(chargeExportRow) error) error {
			rows, err := q.ListChargesForTenant(ctx, status)
			if err != nil {
				return err
			}
			return emitSelected(rows, req.SelectedIDs, func(row gen.ListChargesForTenantRow) uuid.UUID { return row.ID },
				func(row gen.ListChargesForTenantRow) error { return emit(chargeExportRow{row, req.Location()}) })
		},
	})
}
