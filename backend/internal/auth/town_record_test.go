package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func newPerson(t *testing.T, f *fixture, email string) uuid.UUID {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var id uuid.UUID
	if err := pool.QueryRow(context.Background(),
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, $1, true FROM i) SELECT id FROM i`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func countRecords(t *testing.T, f *fixture, identityID, tenantID uuid.UUID) int {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM users WHERE identity_id=$1 AND tenant_id=$2`, identityID, tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestEnsureTownRecord_CreatesOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "once@x.test")
	id, created, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	if err != nil || !created || id == uuid.Nil {
		t.Fatalf("first call: %v %v %v", id, created, err)
	}
	again, created2, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	if err != nil || created2 || again != id {
		t.Fatalf("second call: %v %v %v", again, created2, err)
	}
	if n := countRecords(t, f, person, f.tenantA); n != 1 {
		t.Fatalf("want 1 record, got %d", n)
	}
	pool, _ := pgxpool.New(ctx, f.superDSN)
	defer pool.Close()
	var role, email string
	if err := pool.QueryRow(ctx, `SELECT role, email FROM users WHERE id=$1`, id).Scan(&role, &email); err != nil {
		t.Fatal(err)
	}
	if role != auth.RoleUser || email != "once@x.test" {
		t.Fatalf("role %q email %q", role, email)
	}
}

func TestEnsureTownRecord_Deactivated(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "off@x.test")
	id, _, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := pgxpool.New(ctx, f.superDSN)
	defer pool.Close()
	if _, err := pool.Exec(ctx, `UPDATE users SET status='deactivated' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person); !errors.Is(err, auth.ErrRecordDeactivated) {
		t.Fatalf("want ErrRecordDeactivated, got %v", err)
	}
	if n := countRecords(t, f, person, f.tenantA); n != 1 {
		t.Fatalf("want 1 record, got %d", n)
	}
}

func TestEnsureTownRecord_RollsBackWithCaller(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "roll@x.test")
	boom := errors.New("boom")
	err := f.store.WithTenantTx(ctx, f.tenantA, func(q *gen.Queries) error {
		if _, created, e := auth.EnsureTownRecordTx(ctx, q, f.tenantA, person); e != nil || !created {
			t.Fatalf("inside tx: %v %v", created, e)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want boom, got %v", err)
	}
	if n := countRecords(t, f, person, f.tenantA); n != 0 {
		t.Fatalf("the record must roll back, got %d", n)
	}
}

func TestEnsureTownRecord_OtherTownUntouched(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "two@x.test")
	if _, _, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person); err != nil {
		t.Fatal(err)
	}
	if n := countRecords(t, f, person, f.tenantB); n != 0 {
		t.Fatalf("town B must have no record, got %d", n)
	}
	if _, _, err := f.svc.EnsureTownRecord(ctx, f.tenantB, person); err != nil {
		t.Fatal(err)
	}
	if countRecords(t, f, person, f.tenantA) != 1 || countRecords(t, f, person, f.tenantB) != 1 {
		t.Fatal("each town must hold exactly one record")
	}
}

func TestResolveSetsTenantIDWithoutRecord(t *testing.T) {
	f := newFixture(t)
	person := newPerson(t, f, "norec@x.test")
	ctx := tenancy.WithTenant(context.Background(), &tenancy.Tenant{ID: f.tenantA, Slug: "ptown", Name: "Provincetown"})
	id := f.svc.Resolve(ctx, person)
	if id == nil {
		t.Fatal("nil identity")
	}
	if id.TenantID != f.tenantA || id.MembershipID != uuid.Nil || id.Role != "" || id.HasTownRecord() {
		t.Fatalf("unexpected: %+v", id)
	}
}
