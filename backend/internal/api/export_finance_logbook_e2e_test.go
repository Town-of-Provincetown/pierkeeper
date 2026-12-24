package api_test

import (
	"bytes"
	"context"
	stdcsv "encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
)

// exportCSV posts one export and returns the rows. The first row is the header.
func (c *client) exportCSV(path string, body any) [][]string {
	c.t.Helper()
	resp := c.post(path, body)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		c.t.Fatalf("export %s: %d %s", path, resp.StatusCode, raw)
	}
	if !bytes.HasPrefix(raw, csv.BOM) {
		c.t.Fatalf("export %s: no BOM", path)
	}
	rows, err := stdcsv.NewReader(bytes.NewReader(raw[len(csv.BOM):])).ReadAll()
	if err != nil {
		c.t.Fatal(err)
	}
	return rows
}

func (c *client) exportRefused(path string, body any, status int, field string) {
	c.t.Helper()
	resp := c.post(path, body)
	defer resp.Body.Close()
	var e struct{ Message, Field string }
	_ = json.NewDecoder(resp.Body).Decode(&e)
	if resp.StatusCode != status || e.Field != field {
		c.t.Fatalf("export %s %v: got %d %+v, want %d %q", path, body, resp.StatusCode, e, status, field)
	}
}

func csvColumn(rows [][]string, header string) []string {
	i := slices.Index(rows[0], header)
	out := []string{}
	for _, row := range rows[1:] {
		out = append(out, row[i])
	}
	return out
}

func TestExportFinanceAndLogbookCSVE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	admin := incidentAdmin(t, e)
	jane := e.anon(t, "ptown")
	if r := jane.post("/api/v1/auth/register", obj("email", "jane-export@x.test", "password", "janepassword12", "displayName", "Jane Doe")); r.StatusCode != http.StatusOK {
		t.Fatalf("register: %d", r.StatusCode)
	}
	e.giveRecord(t, "jane-export@x.test")
	var janeID string
	if err := e.superPool.QueryRow(ctx, `SELECT u.id FROM users u JOIN identity_emails m ON m.identity_id = u.identity_id WHERE m.email = 'jane-export@x.test'`).Scan(&janeID); err != nil {
		t.Fatal(err)
	}
	gl := glCodeID(t, admin, "9000-MISC")

	type invoice struct {
		ID        string `json:"id"`
		Reference string `json:"reference"`
		Charges   []struct {
			ID string `json:"id"`
		} `json:"charges"`
	}
	bill := func(memo, line string, cents int) (inv invoice) {
		t.Helper()
		decode(t, admin.post("/api/v1/admin/invoices", obj("holderUserId", janeID, "memo", memo, "sendEmail", false,
			"lines", []any{obj("description", line, "amountCents", cents, "glCodeId", gl)})), &inv)
		return inv
	}
	first := bill("Dock repair", "Cleat", 2505)
	second := bill("=SUM(A1)", "Rope", 1000)
	if r := admin.post("/api/v1/admin/invoices/"+second.ID+"/void", nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("void: %d", r.StatusCode)
	}

	const invoices, charges, logbook = "/api/v1/admin/invoices/export", "/api/v1/admin/charges/export", "/api/v1/admin/activity/export"

	// Only staff can export.
	for _, path := range []string{invoices, charges, logbook} {
		if r := jane.post(path, obj()); r.StatusCode != http.StatusForbidden {
			t.Fatalf("customer %s: %d", path, r.StatusCode)
		}
	}

	// Invoices: all, by status, and by id in the order of the request.
	if got := csvColumn(admin.exportCSV(invoices, obj()), "Invoice"); len(got) != 2 {
		t.Fatalf("invoices: %v", got)
	}
	rows := admin.exportCSV(invoices, obj("filters", obj("view", "open"), "columns", []string{"reference", "email", "total", "balance", "memo"}))
	if want := []string{first.Reference, "jane-export@x.test", "25.05", "25.05", "Dock repair"}; len(rows) != 2 || !slices.Equal(rows[1], want) {
		t.Fatalf("open invoices: %v", rows)
	}
	rows = admin.exportCSV(invoices, obj("selectedIds", []string{first.ID, second.ID}))
	if got := csvColumn(rows, "Invoice"); !slices.Equal(got, []string{first.Reference, second.Reference}) {
		t.Fatalf("order of the ids: %v", got)
	}
	if got := csvColumn(rows, "Memo"); got[1] != "'=SUM(A1)" {
		t.Fatalf("a formula must be text: %v", got)
	}

	// Charges: the same rules.
	rows = admin.exportCSV(charges, obj("selectedIds", []string{second.Charges[0].ID, first.Charges[0].ID}, "columns", []string{"description", "kind", "status", "amount"}))
	if !slices.Equal(rows[1], []string{"Rope", "Manual", "Void", "10.00"}) || !slices.Equal(rows[2], []string{"Cleat", "Manual", "Owed", "25.05"}) {
		t.Fatalf("charges: %v", rows)
	}
	if got := csvColumn(admin.exportCSV(charges, obj("filters", obj("view", "void"))), "Charge"); !slices.Equal(got, []string{"Rope"}) {
		t.Fatalf("void charges: %v", got)
	}
	for _, path := range []string{invoices, charges} {
		admin.exportRefused(path, obj("filters", obj("view", "late")), 400, "filters.view")
		admin.exportRefused(path, obj("filters", obj("q", "x")), 400, "filters.q")
		admin.exportRefused(path, obj("filters", obj("sortBy", "x")), 400, "filters.sortBy")
		admin.exportRefused(path, obj("filters", obj("sortDir", "asc")), 400, "filters.sortDir")
		admin.exportRefused(path, obj("filters", obj("criteria", obj("a", "b"))), 400, "filters.criteria")
	}

	// Logbook: the filters of the page, the note and the place, and the time zone.
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	admin.mustPost("entry", "/api/v1/admin/log-entries", 201, obj("note", "Loose zincplate", "locationText", "West side", "occurredAt", at))
	admin.mustPost("entry", "/api/v1/admin/log-entries", 201, obj("note", "Second entry"))
	harbor := obj("categories", "harbor")
	rows = admin.exportCSV(logbook, obj("timeZone", "America/New_York", "filters", obj("q", "zincplate", "criteria", harbor), "columns", []string{"when", "category", "note", "place"}))
	if len(rows) != 2 || !slices.Equal(rows[1], []string{"2026-01-01 22:04", "Harbor", "Loose zincplate", "West side"}) {
		t.Fatalf("logbook: %v", rows)
	}
	newest := csvColumn(admin.exportCSV(logbook, obj("filters", obj("criteria", harbor))), "Note")
	oldest := csvColumn(admin.exportCSV(logbook, obj("filters", obj("sortDir", "asc", "criteria", harbor))), "Note")
	slices.Reverse(oldest)
	if len(newest) != 2 || !slices.Equal(newest, oldest) {
		t.Fatalf("order: %v and %v", newest, oldest)
	}
	for _, c := range []struct {
		body  any
		field string
	}{
		{obj("selectedIds", []string{first.ID}), "selectedIds"},
		{obj("timeZone", "Mars/Base"), "timeZone"},
		{obj("filters", obj("view", "x")), "filters.view"},
		{obj("filters", obj("sortBy", "x")), "filters.sortBy"},
		{obj("filters", obj("q", strings.Repeat("x", 101))), "filters.q"},
		{obj("filters", obj("criteria", obj("from", "yesterday"))), "filters.criteria.from"},
		{obj("filters", obj("criteria", obj("person", "x"))), "filters.criteria.person"},
		{obj("filters", obj("criteria", obj("categories", "x"))), "filters.criteria.categories"},
		{obj("filters", obj("criteria", obj("minor", "x"))), "filters.criteria.minor"},
		{obj("filters", obj("criteria", obj("minor", true))), "filters.criteria.minor"},
		{obj("filters", obj("criteria", obj("other", "x"))), "filters.criteria.other"},
	} {
		admin.exportRefused(logbook, c.body, 400, c.field)
	}

	// The audit row names the export and its columns. It never holds the search text.
	var detail string
	if err := e.superPool.QueryRow(ctx, `SELECT detail::text FROM admin_audit_log WHERE action = 'records.exported' AND detail->>'searched' = 'true'`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"logbook"`) || !strings.Contains(detail, `"note"`) || strings.Contains(detail, "zincplate") {
		t.Fatalf("audit detail: %s", detail)
	}
	var summary string
	if err := e.superPool.QueryRow(ctx, `SELECT summary FROM activity_feed WHERE kind = 'records.exported' AND detail->>'export' = 'invoices' LIMIT 1`).Scan(&summary); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(summary, " exported invoices to a CSV file") {
		t.Fatalf("summary: %q", summary)
	}
	var audit, feed int64
	if err := e.superPool.QueryRow(ctx, `SELECT (SELECT count(*) FROM admin_audit_log WHERE action='records.exported'), (SELECT count(*) FROM activity_feed WHERE kind='records.exported')`).Scan(&audit, &feed); err != nil {
		t.Fatal(err)
	}
	if audit == 0 || audit != feed {
		t.Fatalf("each export writes one audit row and one Logbook row: got %d and %d", audit, feed)
	}

	// The Logbook reads its rows in batches. A file longer than one batch is complete.
	if _, err := e.superPool.Exec(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_name, summary, occurred_at)
		SELECT tenant_id, kind, category, prominence, actor_kind, actor_name, 'batch row', now() - n * interval '1 minute'
		FROM (SELECT * FROM activity_feed WHERE kind = 'records.exported' LIMIT 1) one, generate_series(1, 1203) n`); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"asc", "desc"} {
		if got := len(admin.exportCSV(logbook, obj("filters", obj("q", "batch row", "sortDir", dir)))) - 1; got != 1203 {
			t.Fatalf("%s: %d rows, want 1203", dir, got)
		}
	}
}
