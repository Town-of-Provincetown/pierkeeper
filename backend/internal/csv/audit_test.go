package csv_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// An export writes its audit row before the first record leaves the server. When the server
// cannot write that row, it sends no records.
func TestServeRecordsTheExportFirst(t *testing.T) {
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	super, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()
	app, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	var tenantID, identityID uuid.UUID
	if err := super.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown','Provincetown') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	if err := super.QueryRow(ctx, `INSERT INTO identities (display_name, status) VALUES ('Dana Reyes', 'active') RETURNING id`).Scan(&identityID); err != nil {
		t.Fatal(err)
	}

	streamed := false
	cfg := csv.Config[string]{
		Name: "gear_list", Store: db.NewStore(app),
		Columns: csv.MustColumnSet(csv.Column[string]{Key: "name", Header: "Name", Value: func(s string) string { return s }}),
		Stream: func(_ context.Context, _ *gen.Queries, _ csv.Request, emit func(string) error) error {
			streamed = true
			return emit("Anchor")
		},
	}
	export := func(who uuid.UUID, body string) *httptest.ResponseRecorder {
		id := &auth.Identity{IdentityID: who, Email: "dana@ptown.test", TenantID: tenantID, Role: auth.RoleAdmin}
		r := httptest.NewRequest(http.MethodPost, "/export", strings.NewReader(body))
		r = r.WithContext(auth.WithIdentity(tenancy.WithTenant(ctx, &tenancy.Tenant{ID: tenantID, Slug: "ptown"}), id))
		rec := httptest.NewRecorder()
		csv.Serve(rec, r, cfg)
		return rec
	}

	// An identity that does not exist breaks the audit row.
	if rec := export(uuid.New(), `{}`); rec.Code != http.StatusInternalServerError || streamed {
		t.Fatalf("no audit row, no records: %d, streamed %v", rec.Code, streamed)
	}
	if rec := export(identityID, `{"filters":{"q":"Sam Resident","view":"all","criteria":{"b":"1","a":"2"}}}`); rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	if rec := export(identityID, `{"selectedIds":["`+uuid.NewString()+`"]}`); rec.Code != http.StatusOK {
		t.Fatalf("export: %d %s", rec.Code, rec.Body)
	}
	// A refused request is not an export.
	if rec := export(identityID, `{"columns":["secret"]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad column: %d", rec.Code)
	}

	rows, err := super.Query(ctx, `SELECT a.detail::text, f.summary FROM admin_audit_log a JOIN activity_feed f ON f.detail = a.detail AND f.kind = a.action
		WHERE a.action = 'records.exported' AND a.actor_identity_id = $1 ORDER BY a.created_at`, identityID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var detail, summary string
		if err := rows.Scan(&detail, &summary); err != nil {
			t.Fatal(err)
		}
		got = append(got, detail+" "+summary)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 records, got %v", got)
	}
	for _, want := range []string{`"filters": ["a", "b"]`, `"searched": true`, `"columns": ["name"]`, "exported gear list to a CSV file"} {
		if !strings.Contains(got[0], want) {
			t.Fatalf("no %s in %s", want, got[0])
		}
	}
	if strings.Contains(got[0], "Sam Resident") || !strings.Contains(got[1], `"requestedCount": 1`) {
		t.Fatalf("details: %v", got)
	}
}
