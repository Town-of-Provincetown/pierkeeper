package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func superQuery(t *testing.T, f *fixture, sql string, args ...any) (out []string) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func superExec(t *testing.T, f *fixture, sql string, args ...any) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), f.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func superActor(f *fixture) *auth.Identity {
	return &auth.Identity{IdentityID: f.adminID, Email: "ops@harbor.app", IsPlatformAdmin: true}
}

func TestCreateTenantAdminPromotesExistingRecord(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "boater@x.test")
	superExec(t, f, `UPDATE identities SET password_hash='x' WHERE id=$1`, person)
	rec, _, err := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "http://harbor.app/ptown", "Boater@x.test", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != rec || got.Created || got.Role != auth.RoleAdmin || got.Status != "active" {
		t.Fatalf("promotion: %+v (record %v)", got, rec)
	}
	if n := countRecords(t, f, person, f.tenantA); n != 1 {
		t.Fatalf("want 1 record, got %d", n)
	}
	if f.mailer.Count() != 0 {
		t.Fatalf("a person with a password gets no email, sent %d", f.mailer.Count())
	}
	if r := superQuery(t, f, `SELECT count(*)::text FROM admin_audit_log WHERE action='member.role' AND target_user_id=$1`, rec); r[0] != "1" {
		t.Fatalf("promotion audited: %v", r)
	}
	// An active admin cannot be added a second time.
	if _, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "b", "boater@x.test", ""); !errors.Is(err, auth.ErrEmailTaken) {
		t.Fatalf("want ErrEmailTaken, got %v", err)
	}
}

func TestCreateTenantAdminReactivatesDeactivatedRecord(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	person := newPerson(t, f, "back@x.test")
	rec, _, _ := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	superExec(t, f, `UPDATE users SET status='deactivated' WHERE id=$1`, rec)
	got, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "b", "back@x.test", "")
	if err != nil || got.ID != rec || got.Status != "active" || got.Role != auth.RoleAdmin {
		t.Fatalf("reactivate: %+v %v", got, err)
	}
}

func TestCreateTenantAdminCreatesRecordAndAuditsSuperUserGrant(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The super user grants himself in a town where he has no record.
	got, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "http://harbor.app/ptown", "ops@harbor.app", "")
	if err != nil || !got.Created || got.Role != auth.RoleAdmin {
		t.Fatalf("self grant: %+v %v", got, err)
	}
	if n := countRecords(t, f, f.adminID, f.tenantA); n != 1 {
		t.Fatalf("want 1 record, got %d", n)
	}
	rows := superQuery(t, f, `SELECT concat_ws('|', actor_email, tenant_id::text, detail->>'email', detail->>'self') FROM platform_audit_log WHERE action='platform.town_admin.grant'`)
	want := "ops@harbor.app|" + f.tenantA.String() + "|ops@harbor.app|true"
	if len(rows) != 1 || rows[0] != want {
		t.Fatalf("audit rows %v, want %q", rows, want)
	}
	// A grant by a town admin writes no platform audit row.
	town := &auth.Identity{IdentityID: uuid.New(), Email: "boss@x.test", Role: auth.RoleAdmin}
	if _, err := f.svc.CreateTenantAdmin(ctx, town, f.tenantA, "b", "new@x.test", ""); err != nil {
		t.Fatal(err)
	}
	if r := superQuery(t, f, `SELECT count(*)::text FROM platform_audit_log WHERE action='platform.town_admin.grant'`); r[0] != "1" {
		t.Fatalf("a town admin grant must not enter the platform log: %v", r)
	}
}

func townActor(f *fixture) *auth.Identity {
	a := superActor(f)
	a.TenantID = f.tenantA
	return a
}

func TestDeactivateUserRefusesTheLastAdmin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "b", "one@x.test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.BlockPerson(ctx, townActor(f), a.ID); !errors.Is(err, auth.ErrLastAdmin) {
		t.Fatalf("want ErrLastAdmin, got %v", err)
	}
	if r := superQuery(t, f, `SELECT status FROM users WHERE id=$1`, a.ID); r[0] != "active" {
		t.Fatalf("status %v", r)
	}
	b, err := f.svc.CreateTenantAdmin(ctx, superActor(f), f.tenantA, "b", "two@x.test", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.BlockPerson(ctx, townActor(f), a.ID); err != nil {
		t.Fatalf("two admins: %v", err)
	}
	// Now b is the last one.
	if err := f.svc.BlockPerson(ctx, townActor(f), b.ID); !errors.Is(err, auth.ErrLastAdmin) {
		t.Fatalf("want ErrLastAdmin, got %v", err)
	}
	// A customer is deactivated freely.
	person := newPerson(t, f, "cust@x.test")
	rec, _, _ := f.svc.EnsureTownRecord(ctx, f.tenantA, person)
	if err := f.svc.BlockPerson(ctx, townActor(f), rec); err != nil {
		t.Fatal(err)
	}
}
