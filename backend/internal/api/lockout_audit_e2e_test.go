package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A lock of an account is audited at the platform level, once, even when the person has no
// record in any town. The monthly count of the compliance monitoring (201 CMR 17.04(4)) reads it.
func TestLockoutOfAPersonWithNoRecordIsAudited(t *testing.T) {
	e := setupAPI(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	audits := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM platform_audit_log WHERE action = 'auth.account_locked'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	locks := func() int {
		t.Helper()
		now := time.Now()
		n, err := compliance.NewService(e.store, nil, nil, "").PlatformLocks(ctx, now.Add(-time.Hour), now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	lockAt := func(host, email string) {
		t.Helper()
		for attempt := 1; attempt <= 6; attempt++ { // the sixth attempt lands during the lock
			c := e.client(t, host)
			c.ensureCSRF()
			r := c.post("/api/v1/auth/login", obj("email", email, "password", "wrong"))
			r.Body.Close()
			if r.StatusCode != 401 {
				t.Fatalf("%s attempt %d: %d", host, attempt, r.StatusCode)
			}
		}
	}
	register := func(host, email string) {
		t.Helper()
		c := e.client(t, host)
		c.ensureCSRF()
		r := c.post("/api/v1/auth/register", obj("email", email, "password", "validpassword12"))
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("register %s: %d", email, r.StatusCode)
		}
	}

	beforeAudits, beforeLocks := audits(), locks()
	register("", "no-record-1@example.test")
	lockAt("ptown", "no-record-1@example.test")
	if got := feedRowsBySlug(t, pool, "person.locked_out"); len(got) != 0 {
		t.Fatalf("a person with no record has town feed rows: %v", got)
	}
	if got := audits(); got != beforeAudits+1 {
		t.Fatalf("platform audit rows after one lock: %d, want %d", got, beforeAudits+1)
	}
	if got := locks(); got != beforeLocks+1 {
		t.Fatalf("monthly lock count after one lock: %d, want %d", got, beforeLocks+1)
	}

	// A lock at the root counts once too.
	register("", "no-record-2@example.test")
	lockAt("", "no-record-2@example.test")
	if got := audits(); got != beforeAudits+2 {
		t.Fatalf("platform audit rows after two locks: %d, want %d", got, beforeAudits+2)
	}
	if got := locks(); got != beforeLocks+2 {
		t.Fatalf("monthly lock count after two locks: %d, want %d", got, beforeLocks+2)
	}

	// A person with records in two towns: the lock writes one platform row, two town rows, and
	// the count goes up by one.
	register("", "two-records@example.test")
	addTownRecord(t, pool, "two-records@example.test", "ptown")
	addTownRecord(t, pool, "two-records@example.test", "glou")
	lockAt("", "two-records@example.test")
	if got := audits(); got != beforeAudits+3 {
		t.Fatalf("platform audit rows after three locks: %d, want %d", got, beforeAudits+3)
	}
	if got := locks(); got != beforeLocks+3 {
		t.Fatalf("monthly lock count after three locks: %d, want %d", got, beforeLocks+3)
	}
}
