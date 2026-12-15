package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestMigration0157SoftDeleteDocuments proves migration 0157 adds removed_at to documents,
// refuses down while soft-deleted documents exist, and round-trips cleanly.
func TestMigration0157SoftDeleteDocuments(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	dsn := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, dsn)
	defer closeM()
	super, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close()

	if err := m.Migrate(156); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 156: %v", err)
	}
	if columnExists(ctx, t, super, "documents", "removed_at") {
		t.Fatal("before 0157, documents.removed_at already exists")
	}

	if err := m.Migrate(157); err != nil {
		t.Fatalf("0157 up: %v", err)
	}
	if !columnExists(ctx, t, super, "documents", "removed_at") {
		t.Fatal("after 0157 up, documents.removed_at is missing")
	}

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var identID, docID string
	must(super.QueryRow(ctx, `INSERT INTO identities (status, display_name) VALUES ('active', 'Doc Tester') RETURNING id::text`).Scan(&identID))
	must(super.QueryRow(ctx, `
		INSERT INTO documents (identity_id, storage_key, original_filename, content_type, size_bytes)
		VALUES ($1::uuid, 'documents/test/file.pdf', 'file.pdf', 'application/pdf', 12)
		RETURNING id::text`, identID).Scan(&docID))

	// Soft delete sets removed_at.
	_, err = super.Exec(ctx, `UPDATE documents SET removed_at = now() WHERE id = $1::uuid`, docID)
	must(err)

	// Down refuses while soft-deleted documents exist.
	if err := m.Migrate(156); err == nil {
		t.Fatal("0157 down must refuse while soft-deleted documents exist")
	}
	must(m.Force(157))

	// Clear removed_at (restore) so down can drop the column cleanly.
	_, err = super.Exec(ctx, `UPDATE documents SET removed_at = NULL WHERE id = $1::uuid`, docID)
	must(err)

	if err := m.Migrate(156); err != nil {
		t.Fatalf("0157 down: %v", err)
	}
	if columnExists(ctx, t, super, "documents", "removed_at") {
		t.Fatal("after 0157 down, documents.removed_at still exists")
	}
	if err := m.Migrate(157); err != nil {
		t.Fatalf("0157 up again: %v", err)
	}
}
