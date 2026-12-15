package applications

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

func TestUTCDateTimestamp(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	in := time.Date(2026, 7, 15, 22, 30, 45, 123, loc) // 2026-07-16 03:30:45 UTC
	got := utcDateTimestamp(in)
	if !got.Valid {
		t.Fatal("expected valid pgtype.Timestamptz")
	}
	want := time.Date(2026, 7, 16, 0, 0, 0, 0, time.UTC)
	if !got.Time.Equal(want) {
		t.Fatalf("utcDateTimestamp(%v) = %v, want %v", in, got.Time, want)
	}
}

func TestResolveTenureActor(t *testing.T) {
	ctx := context.Background()

	t.Run("system actor with nil user", func(t *testing.T) {
		u, id, err := resolveTenureActor(ctx, nil, uuid.Nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Valid || id.Valid {
			t.Fatalf("expected (NULL, NULL), got (%v, %v)", u, id)
		}
	})

	t.Run("superuser without tenant users row", func(t *testing.T) {
		superID := uuid.New()
		superCtx := feed.WithActorIdentity(ctx, feed.ActorStaff, nil, &superID, "Super")
		u, id, err := resolveTenureActor(superCtx, nil, uuid.Nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Valid {
			t.Fatalf("expected NULL user ID, got %v", u)
		}
		if !id.Valid || uuid.UUID(id.Bytes) != superID {
			t.Fatalf("expected identity ID %s, got %v", superID, id)
		}
	})

	t.Run("superuser impersonating a town member", func(t *testing.T) {
		memberUserID := uuid.New()
		memberIdentID := uuid.New()
		impIdentID := uuid.New()
		impCtx := feed.WithImpersonator(ctx, feed.ActorStaff, &memberUserID, &memberIdentID, "Town Member", impIdentID, "Superuser")

		u, id, err := resolveTenureActor(impCtx, nil, memberUserID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if u.Valid {
			t.Fatalf("expected NULL user ID during impersonation, got %v", uuid.UUID(u.Bytes))
		}
		if !id.Valid || uuid.UUID(id.Bytes) != impIdentID {
			t.Fatalf("expected impersonator identity ID %s, got %v", impIdentID, id)
		}
	})

	t.Run("regular town member resolves user and identity", func(t *testing.T) {
		superDSN := testutil.MigratedPostgis(t)
		pool, err := pgxpool.New(ctx, superDSN)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)

		var tenantID, memberIdentID, memberUserID uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('tenure-actor', 'Tenure Actor') RETURNING id`).Scan(&tenantID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx,
			`WITH i AS (INSERT INTO identities (display_name, status) VALUES ('Member', 'active') RETURNING id),
			      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'member@tenure.test', true FROM i)
			 SELECT id FROM i`).Scan(&memberIdentID); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'member@tenure.test', 'admin', 'active') RETURNING id`,
			tenantID, memberIdentID).Scan(&memberUserID); err != nil {
			t.Fatal(err)
		}

		appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(appPool.Close)
		store := db.NewStore(appPool)

		err = store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
			u, id, e := resolveTenureActor(ctx, q, memberUserID)
			if e != nil {
				return e
			}
			if !u.Valid || uuid.UUID(u.Bytes) != memberUserID {
				t.Fatalf("got user ID %v, want %s", u, memberUserID)
			}
			if !id.Valid || uuid.UUID(id.Bytes) != memberIdentID {
				t.Fatalf("got identity ID %v, want %s", id, memberIdentID)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
