package db_test

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestIdentityPhotoMigration applies 0085, checks the columns, and that the down refuses while
// a person has a photo, then round-trips.
func TestIdentityPhotoMigration(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, closeM := depthMigrator(t, superDSN)
	defer closeM()
	if err := m.Migrate(85); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 85: %v", err)
	}
	pool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var iid string
	if err := pool.QueryRow(ctx, `INSERT INTO identities (email, status, photo_key, photo_thumb_key, photo_content_type, photo_updated_at)
		VALUES ('p85@x.test','active','k','t','image/jpeg',now()) RETURNING id::text`).Scan(&iid); err != nil {
		t.Fatalf("the photo columns: %v", err)
	}
	if err := m.Steps(-1); err == nil {
		t.Fatal("0085 down must refuse while a person has a photo")
	}
	if err := m.Force(85); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identities SET photo_key='', photo_thumb_key='', photo_content_type='', photo_updated_at=NULL WHERE id=$1`, iid); err != nil {
		t.Fatal(err)
	}
	if err := m.Steps(-1); err != nil {
		t.Fatalf("0085 down: %v", err)
	}
	var has bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_name='identities' AND column_name='photo_key')`).Scan(&has); err != nil || has {
		t.Fatal("down must drop the photo columns")
	}
	if err := m.Steps(1); err != nil {
		t.Fatalf("0085 up again: %v", err)
	}
}
