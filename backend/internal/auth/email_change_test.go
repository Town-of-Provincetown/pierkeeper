package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func TestEmailChangeServiceEdges(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)

	// Unclaimed (passwordless) identity cannot request an email change.
	if _, err := f.svc.GetOrCreateMembership(ctx, f.tenantA, "unclaimed@example.com", "Unclaimed"); err != nil {
		t.Fatal(err)
	}
	unclaimed, err := f.store.Queries().GetIdentityByEmail(ctx, "unclaimed@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RequestEmailChange(ctx, unclaimed.ID, nil, "https://pierkeeper.com", "anything", "next@example.com"); !errors.Is(err, auth.ErrNoPassword) {
		t.Fatalf("expected ErrNoPassword, got %v", err)
	}

	// Register an active account.
	id, err := f.svc.Register(ctx, &f.tenantA, "https://pierkeeper.com", "active@example.com", "correcthorse1", "Active")
	if err != nil {
		t.Fatal(err)
	}

	// Invalid emails.
	for _, bad := range []string{"", "no-at", "has space@example.com", "Name <a@example.com>"} {
		if _, err := f.svc.RequestEmailChange(ctx, id.IdentityID, &f.tenantA, "https://pierkeeper.com", "correcthorse1", bad); !errors.Is(err, auth.ErrInvalidEmail) {
			t.Fatalf("email %q: expected ErrInvalidEmail, got %v", bad, err)
		}
	}

	// Same email.
	if _, err := f.svc.RequestEmailChange(ctx, id.IdentityID, &f.tenantA, "https://pierkeeper.com", "correcthorse1", "ACTIVE@example.com"); !errors.Is(err, auth.ErrSameEmail) {
		t.Fatalf("expected ErrSameEmail, got %v", err)
	}

	// Resend with no pending change.
	if _, err := f.svc.ResendEmailChange(ctx, id.IdentityID, &f.tenantA, "https://pierkeeper.com"); !errors.Is(err, auth.ErrNoPendingEmailChange) {
		t.Fatalf("expected ErrNoPendingEmailChange, got %v", err)
	}

	// Confirm with empty/unknown token.
	if err := f.svc.ConfirmEmailChange(ctx, " "); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for blank token, got %v", err)
	}
	if err := f.svc.ConfirmEmailChange(ctx, "unknown-token"); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for unknown token, got %v", err)
	}

	// Deactivated identity cannot confirm a pending token.
	if _, err := f.svc.RequestEmailChange(ctx, id.IdentityID, &f.tenantA, "https://pierkeeper.com", "correcthorse1", "updated@example.com"); err != nil {
		t.Fatal(err)
	}
	tok := tokenFromLink(f.mailer.Last().TextBody)
	if tok == "" {
		// Last email was security alert to old email; extract from pool or re-issue via resend.
		if _, err := f.svc.ResendEmailChange(ctx, id.IdentityID, &f.tenantA, "https://pierkeeper.com"); err != nil {
			t.Fatal(err)
		}
		tok = tokenFromLink(f.mailer.Last().TextBody)
	}
	if _, err := f.store.Pool().Exec(ctx, `UPDATE identities SET status = 'deactivated' WHERE id = $1`, id.IdentityID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.ConfirmEmailChange(ctx, tok); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for deactivated identity, got %v", err)
	}
}
