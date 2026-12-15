package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestInsuranceCertificatesMigration applies 0087, checks the policy columns and the
// insurance_extractions table, that the down refuses while an extraction row exists, then
// round-trips.
func TestInsuranceCertificatesMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(87); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 87: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var iid, docID, polID string
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status) VALUES ('p87@x.test','active') RETURNING id::text`).Scan(&iid); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO documents (identity_id, storage_key, original_filename, content_type, size_bytes)
		VALUES ($1,'k','coi.pdf','application/pdf',10) RETURNING id::text`, iid).Scan(&docID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO insurance_policies (identity_id, insured_name, document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email)
		VALUES ($1,'Jane',$2,50000000,'Sea Breeze','ABC12345D404','Bay State Agency','555-010-2883','a@b.test') RETURNING id::text`, iid, docID).Scan(&polID); err != nil {
		t.Fatalf("the policy columns: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO insurance_extractions (identity_id, document_id, model, status, input_tokens, output_tokens, duration_ms)
		VALUES ($1,$2,'claude-opus-5-5','pending',9000,300,2100)`, iid, docID); err != nil {
		t.Fatalf("the extractions table: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE insurance_extractions SET status='ok'`); err != nil {
		t.Fatalf("finish a pending row: %v", err)
	}
	// Deleting the document clears the link, never the policy.
	if _, err := pool.Exec(ctx, `DELETE FROM documents WHERE id=$1`, docID); err != nil {
		t.Fatal(err)
	}
	var hasDoc bool
	if err := pool.QueryRow(ctx, `SELECT document_id IS NOT NULL FROM insurance_policies WHERE id=$1`, polID).Scan(&hasDoc); err != nil || hasDoc {
		t.Fatalf("document_id must be SET NULL on delete: %v %v", hasDoc, err)
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("0087 down must refuse while an extraction row exists")
	}
	if err := m.Force(87); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM insurance_extractions`); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0087 down: %v", err)
	}
	var has bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='insurance_policies' AND column_name='document_id')`).Scan(&has); err != nil || has {
		t.Fatal("down must drop the policy columns")
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name='insurance_extractions')`).Scan(&has); err != nil || has {
		t.Fatal("down must drop insurance_extractions")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0087 up again: %v", err)
	}
}
