package auth_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/google/uuid"
)

func TestLoginAttemptLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const password = "validpassword12"
	register := func(email string) uuid.UUID {
		t.Helper()
		id, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", email, password, "Person")
		if err != nil {
			t.Fatal(err)
		}
		return id.IdentityID
	}
	denied := func(svc *auth.Service, email, password string) {
		t.Helper()
		if id, err := svc.LoginIdentity(ctx, email, password); id != uuid.Nil || !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("expected generic denial: id=%s err=%v", id, err)
		}
	}
	state := func(id uuid.UUID) (int32, bool) {
		t.Helper()
		var count int32
		var locked bool
		if err := f.store.Pool().QueryRow(ctx, `SELECT failed_login_attempts, login_locked_until IS NOT NULL FROM identities WHERE id=$1`, id).Scan(&count, &locked); err != nil {
			t.Fatal(err)
		}
		return count, locked
	}

	t.Run("shared_across_instances_and_email_case", func(t *testing.T) {
		id := register("limited@example.test")
		otherID := register("unaffected@example.test")
		other := auth.NewService(f.store, f.mailer, nil, nil)
		for range 5 {
			denied(f.svc, "limited@example.test", "wrong")
		}
		denied(other, "LIMITED@example.test", password)
		if count, locked := state(id); count != 5 || !locked {
			t.Fatalf("counter did not persist: %d locked=%v", count, locked)
		}
		if got, err := other.LoginIdentity(ctx, "unaffected@example.test", password); err != nil || got != otherID {
			t.Fatalf("another identity was affected: %v", err)
		}
		// Blocked requests must not extend the deadline.
		var until, after string
		if err := f.store.Pool().QueryRow(ctx, `SELECT login_locked_until::text FROM identities WHERE id=$1`, id).Scan(&until); err != nil {
			t.Fatal(err)
		}
		denied(other, "limited@example.test", "wrong-again")
		if err := f.store.Pool().QueryRow(ctx, `SELECT login_locked_until::text FROM identities WHERE id=$1`, id).Scan(&after); err != nil || until != after {
			t.Fatalf("blocked request changed the deadline: %v", err)
		}
	})

	t.Run("success_and_expiry_clear_failures", func(t *testing.T) {
		id := register("expiry@example.test")
		for range 4 {
			denied(f.svc, "expiry@example.test", "wrong")
		}
		if _, err := f.svc.LoginIdentity(ctx, "expiry@example.test", password); err != nil {
			t.Fatal(err)
		}
		denied(f.svc, "expiry@example.test", "wrong")
		if count, locked := state(id); count != 1 || locked {
			t.Fatalf("success did not reset the window: %d locked=%v", count, locked)
		}
		for range 4 {
			denied(f.svc, "expiry@example.test", "wrong")
		}
		if _, err := f.store.Pool().Exec(ctx, `UPDATE identities SET login_window_started_at=now()-interval '30 minutes', login_locked_until=now()-interval '1 second' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.LoginIdentity(ctx, "expiry@example.test", password); err != nil {
			t.Fatalf("expired lock rejected the correct password: %v", err)
		}
		if count, locked := state(id); count != 0 || locked {
			t.Fatalf("expiry and success left state: %d locked=%v", count, locked)
		}
	})

	t.Run("verified_password_reset_recovers_locked_account", func(t *testing.T) {
		id := register("recover@example.test")
		for range 5 {
			denied(f.svc, "recover@example.test", "wrong")
		}
		if err := f.svc.RequestSetPassword(ctx, nil, "http://harbor.app", "recover@example.test"); err != nil {
			t.Fatal(err)
		}
		token := tokenFromLink(f.mailer.Last().TextBody)
		if err := f.svc.SetPassword(ctx, token, "short"); !errors.Is(err, auth.ErrWeakPassword) {
			t.Fatalf("short reset password: %v", err)
		}
		if count, locked := state(id); count != 5 || !locked {
			t.Fatal("rejected password reset cleared the lock")
		}
		if err := f.svc.SetPassword(ctx, token, "newpassword12"); err != nil {
			t.Fatal(err)
		}
		if count, locked := state(id); count != 0 || locked {
			t.Fatal("verified password reset did not clear the lock")
		}
		if _, err := f.svc.LoginIdentity(ctx, "recover@example.test", "newpassword12"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("concurrent_attempts_cannot_bypass_limit", func(t *testing.T) {
		id := register("parallel@example.test")
		results := make(chan error, 12)
		for range cap(results) {
			go func() {
				_, err := auth.NewService(f.store, f.mailer, nil, nil).LoginIdentity(ctx, "parallel@example.test", "wrong")
				results <- err
			}()
		}
		for range cap(results) {
			if err := <-results; !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Fatalf("parallel login: %v", err)
			}
		}
		if count, locked := state(id); count != 5 || !locked {
			t.Fatalf("concurrent counter: %d locked=%v", count, locked)
		}
		denied(f.svc, "parallel@example.test", password)
	})

	// The attempt that causes the lock names the identity, so the handler can record the lock
	// for monitoring (201 CMR 17.04(4), #10). It is still the generic denial.
	t.Run("the_locking_attempt_names_the_identity", func(t *testing.T) {
		id := register("lockout-signal@example.test")
		var locked *auth.LockedOutError
		for attempt := 1; attempt <= 6; attempt++ {
			got, err := f.svc.LoginIdentity(ctx, "lockout-signal@example.test", "wrong")
			if got != uuid.Nil || !errors.Is(err, auth.ErrInvalidCredentials) {
				t.Fatalf("attempt %d: expected generic denial: id=%s err=%v", attempt, got, err)
			}
			if isLock := errors.As(err, &locked); isLock != (attempt == 5) {
				t.Fatalf("attempt %d: lock signal=%v, want it only on attempt 5", attempt, isLock)
			}
			if attempt == 5 && locked.IdentityID != id {
				t.Fatalf("lock names %s, want %s", locked.IdentityID, id)
			}
		}
	})

	t.Run("unknown_accounts_create_no_state", func(t *testing.T) {
		for i := range 6 {
			denied(f.svc, fmt.Sprintf("unknown%d@example.test", i), "wrong")
		}
		var count int
		if err := f.store.Pool().QueryRow(ctx, `SELECT count(*) FROM identity_emails WHERE email LIKE 'unknown%@example.test'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("unknown login created identities: %d %v", count, err)
		}
	})
}
