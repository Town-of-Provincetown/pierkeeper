package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func inviteAdminActor(t *testing.T, f *mergeFixture, tenant uuid.UUID, email string) *Identity {
	t.Helper()
	ctx := context.Background()
	ident, err := f.svc.Register(ctx, &tenant, "http://harbor.app/ptown", email, "adminpassword12", "Harbor Boss")
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := f.svc.EnsureTownRecord(ctx, tenant, ident.IdentityID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE users SET role='admin' WHERE id=$1`, rec); err != nil {
		t.Fatal(err)
	}
	return &Identity{
		IdentityID:   ident.IdentityID,
		MembershipID: rec,
		TenantID:     tenant,
		Email:        email,
		Role:         RoleAdmin,
		DisplayName:  "Harbor Boss",
	}
}

func TestInvitePersonEligibilityCooldownAndAudit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)
	actor := inviteAdminActor(t, f, f.tenantA, "boss@ptown.test")

	// 1. Create an unclaimed person with an email (no set-password link sent yet).
	made, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Maria Costa",
		Email:       "maria@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !made.Invite.CanInvite || made.Invite.BlockedReason != "" {
		t.Fatalf("new unclaimed person should be invitable: %+v", made.Invite)
	}

	// Send invitation: succeeds, Track is false, token works, role unchanged, audit + Logbook recorded.
	beforeCount := f.mailer.count()
	res, err := f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	if err != nil {
		t.Fatalf("InvitePerson: %v", err)
	}
	if !res.Sent || !res.CooldownUntil.Equal(f.now.Add(InviteCooldown).Truncate(time.Microsecond)) {
		t.Fatalf("result: %+v, want Sent=true CooldownUntil=%v", res, f.now.Add(InviteCooldown).Truncate(time.Microsecond))
	}
	if f.mailer.count() != beforeCount+1 {
		t.Fatalf("want 1 email sent, got %d", f.mailer.count()-beforeCount)
	}
	msg := f.mailer.last()
	if msg.To != "maria@x.test" || msg.Track {
		t.Fatalf("sent email must target maria@x.test with Track=false: to=%q track=%v", msg.To, msg.Track)
	}
	if !strings.Contains(msg.TextBody, "/set-password?token=") || !strings.Contains(msg.HTMLBody, "/set-password?token=") {
		t.Fatalf("expected set-password link in email bodies")
	}

	var role string
	if err := f.superPool.QueryRow(ctx, `SELECT role FROM users WHERE id=$1`, made.ID).Scan(&role); err != nil || role != RoleUser {
		t.Fatalf("role changed after invite: %q (%v)", role, err)
	}
	var auditCount int
	var detail string
	if err := f.superPool.QueryRow(ctx, `SELECT count(*), coalesce(max(detail::text), '') FROM admin_audit_log WHERE action='member.invited' AND target_user_id=$1`, made.ID).Scan(&auditCount, &detail); err != nil || auditCount != 1 {
		t.Fatalf("audit rows: %d (%v)", auditCount, err)
	}
	if strings.Contains(detail, "token") {
		t.Fatalf("audit detail must never contain token: %s", detail)
	}
	var summary string
	if err := f.superPool.QueryRow(ctx, `SELECT summary FROM activity_feed WHERE kind='member.invited' AND subject_user_id=$1`, made.ID).Scan(&summary); err != nil || summary != "Harbor Boss sent an invitation to Maria Costa" {
		t.Fatalf("activity_feed summary = %q (%v)", summary, err)
	}

	// 2. Immediate repeat within 15-minute cooldown is refused.
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	var coolErr *InviteCooldownError
	if !errors.As(err, &coolErr) {
		t.Fatalf("repeat within 15m: err = %v, want InviteCooldownError", err)
	}
	if !coolErr.Until.Equal(res.CooldownUntil) {
		t.Fatalf("cooldown until = %v, want %v", coolErr.Until, res.CooldownUntil)
	}

	// GetAdminUser reports canInvite=false with reason=cooldown and matching cooldownUntil.
	row, err := f.svc.GetAdminUser(ctx, f.tenantA, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	st := f.svc.EvaluateInviteState(row.Status, row.IdentityStatus, row.HasPassword, row.LoginLockedUntil, row.Email, row.LastInviteSentAt)
	if st.CanInvite || st.BlockedReason != InviteBlockedCooldown || st.CooldownUntil == nil {
		t.Fatalf("expected cooldown state, got %+v", st)
	}

	// 3. Advance clock past 15 minutes: eligible again and succeeds.
	f.now = f.now.Add(InviteCooldown + time.Second)
	res2, err := f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	if err != nil || !res2.Sent {
		t.Fatalf("invite after cooldown: res=%+v err=%v", res2, err)
	}

	// 4. Claim account using the emailed token: subsequent invite is refused as already_claimed.
	_, after, ok := strings.Cut(f.mailer.last().TextBody, "token=")
	if !ok {
		t.Fatal("missing token in email text")
	}
	rawTok := strings.Fields(after)[0]
	if err := f.svc.SetPassword(ctx, rawTok, "mariaPassword123"); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	f.now = f.now.Add(InviteCooldown + time.Second)
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	var pe *PersonError
	if !errors.As(err, &pe) || pe.Status != 409 || !strings.Contains(pe.Message, "already has a password") {
		t.Fatalf("claimed invite: err = %v, want 409 already claimed", err)
	}
}

func TestInvitePersonCrossTownUnclaimedAllowed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)
	actorA := inviteAdminActor(t, f, f.tenantA, "boss-a@ptown.test")
	actorB := inviteAdminActor(t, f, f.tenantB, "boss-b@glou.test")

	// Create unclaimed person in town A, then link the same email in town B.
	madeA, err := f.svc.CreatePerson(ctx, actorA, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Cross Town",
		Email:       "cross@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	madeB, err := f.svc.CreatePerson(ctx, actorB, f.tenantB, "http://harbor.app/glou", PersonInput{
		DisplayName: "Cross Town",
		Email:       "cross@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !madeB.ExistingAccount {
		t.Fatal("expected ExistingAccount=true in town B")
	}

	// Contact details ARE locked due to identity_in_other_towns, yet invitation MUST be allowed.
	lockReason, err := f.svc.ContactLockReason(ctx, f.tenantA, madeA.ID)
	if err != nil || lockReason != contactLockedOtherTowns {
		t.Fatalf("expected contact lock %q, got %q (%v)", contactLockedOtherTowns, lockReason, err)
	}
	rowA, err := f.svc.GetAdminUser(ctx, f.tenantA, madeA.ID)
	if err != nil {
		t.Fatal(err)
	}
	stA := f.svc.EvaluateInviteState(rowA.Status, rowA.IdentityStatus, rowA.HasPassword, rowA.LoginLockedUntil, rowA.Email, rowA.LastInviteSentAt)
	if !stA.CanInvite {
		t.Fatalf("cross-town unclaimed person must have canInvite=true, got %+v", stA)
	}
	res, err := f.svc.InvitePerson(ctx, actorA, f.tenantA, "http://harbor.app/ptown", madeA.ID)
	if err != nil || !res.Sent {
		t.Fatalf("cross-town invite failed: res=%+v err=%v", res, err)
	}

	// Town B also sees the shared global identity's 15-minute cooldown!
	_, err = f.svc.InvitePerson(ctx, actorB, f.tenantB, "http://harbor.app/glou", madeB.ID)
	var coolErr *InviteCooldownError
	if !errors.As(err, &coolErr) {
		t.Fatalf("town B immediate repeat: err = %v, want InviteCooldownError", err)
	}
}

func TestInvitePersonIneligibleStates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)
	actor := inviteAdminActor(t, f, f.tenantA, "boss@ptown.test")

	// Missing email -> 400 on field "email".
	phoneOnly, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Phone Only",
		Phone:       "508-555-0142",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if phoneOnly.Invite.CanInvite || phoneOnly.Invite.BlockedReason != InviteBlockedMissingEmail {
		t.Fatalf("phone-only invite state: %+v", phoneOnly.Invite)
	}
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", phoneOnly.ID)
	var pe *PersonError
	if !errors.As(err, &pe) || pe.Status != 400 || pe.Field != "email" {
		t.Fatalf("missing email: err = %v, want 400 field=email", err)
	}

	// Member deactivated (blocked in town) -> 409.
	blocked, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Blocked User",
		Email:       "blocked@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.BlockPerson(ctx, actor, blocked.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", blocked.ID)
	if !errors.As(err, &pe) || pe.Status != 409 || pe.Field != "status" {
		t.Fatalf("blocked user: err = %v, want 409 field=status", err)
	}

	// Identity deactivated -> 409.
	deactIdent, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Deact Identity",
		Email:       "deact-ident@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET status='deactivated' WHERE id=(SELECT identity_id FROM users WHERE id=$1)`, deactIdent.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", deactIdent.ID)
	if !errors.As(err, &pe) || pe.Status != 409 || !strings.Contains(pe.Message, "deactivated") {
		t.Fatalf("deactivated identity: err = %v, want 409", err)
	}

	// Login locked -> 409.
	locked, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Locked User",
		Email:       "locked@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET login_locked_until=$2 WHERE id=(SELECT identity_id FROM users WHERE id=$1)`, locked.ID, f.now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", locked.ID)
	if !errors.As(err, &pe) || pe.Status != 409 || !strings.Contains(pe.Message, "temporarily locked") {
		t.Fatalf("locked identity: err = %v, want 409", err)
	}

	// Foreign town ID -> ErrMemberNotFound.
	actorB := inviteAdminActor(t, f, f.tenantB, "boss-b@glou.test")
	inB, err := f.svc.CreatePerson(ctx, actorB, f.tenantB, "http://harbor.app/glou", PersonInput{
		DisplayName: "Other Town",
		Email:       "other-town@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", inB.ID); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("foreign town id: err = %v, want ErrMemberNotFound", err)
	}
	if _, err := f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", uuid.New()); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("unknown id: err = %v, want ErrMemberNotFound", err)
	}
}

func TestInvitePersonConcurrentBurstSendsOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)
	actor := inviteAdminActor(t, f, f.tenantA, "boss@ptown.test")

	made, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Race Target",
		Email:       "race@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	const burst = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, burst)
	for i := range burst {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	cooldowns := 0
	for _, err := range errs {
		var ce *InviteCooldownError
		switch {
		case err == nil:
			succeeded++
		case errors.As(err, &ce):
			cooldowns++
		default:
			t.Fatalf("unexpected error in concurrent invite burst: %v", err)
		}
	}
	if succeeded != 1 || cooldowns != burst-1 {
		t.Fatalf("concurrent burst: succeeded=%d cooldowns=%d, want 1 and %d", succeeded, cooldowns, burst-1)
	}
	var tokenRows, auditRows, feedRows int
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM identity_auth_tokens WHERE identity_id=(SELECT identity_id FROM users WHERE id=$1) AND kind='set_password'`, made.ID).Scan(&tokenRows); err != nil || tokenRows != 1 {
		t.Fatalf("token rows = %d (%v), want 1", tokenRows, err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='member.invited' AND target_user_id=$1`, made.ID).Scan(&auditRows); err != nil || auditRows != 1 {
		t.Fatalf("audit rows = %d (%v), want 1", auditRows, err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='member.invited' AND subject_user_id=$1`, made.ID).Scan(&feedRows); err != nil || feedRows != 1 {
		t.Fatalf("feed rows = %d (%v), want 1", feedRows, err)
	}
}

func TestInvitePersonMailerFailureRollsBackAndRedactsLogs(t *testing.T) {
	ctx := context.Background()
	f := newMergeFixture(t)
	actor := inviteAdminActor(t, f, f.tenantA, "boss@ptown.test")

	made, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Mail Fail",
		Email:       "mailfail@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prevLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLog) })

	// Swap mailer to failingMailer temporarily.
	origMailer := f.svc.mailer
	f.svc.mailer = failingMailer{}
	_, err = f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	if err == nil {
		t.Fatal("expected InvitePerson to fail when mailer fails")
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "level=ERROR") || !strings.Contains(logged, "auth: send invitation email") {
		t.Fatalf("expected slog.ErrorContext entry, got: %s", logged)
	}
	for _, secret := range []string{"mailfail@x.test", "token=", "set-password"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("error log leaked %q: %s", secret, logged)
		}
	}

	// Verify rollback: zero tokens, zero audit rows, zero feed rows, and retry succeeds immediately!
	var tokens, audits, feeds int
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM identity_auth_tokens WHERE identity_id=(SELECT identity_id FROM users WHERE id=$1)`, made.ID).Scan(&tokens)
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE action='member.invited' AND target_user_id=$1`, made.ID).Scan(&audits)
	_ = f.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE kind='member.invited' AND subject_user_id=$1`, made.ID).Scan(&feeds)
	if tokens != 0 || audits != 0 || feeds != 0 {
		t.Fatalf("failed mail must roll back: tokens=%d audits=%d feeds=%d", tokens, audits, feeds)
	}

	f.svc.mailer = origMailer
	res, err := f.svc.InvitePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", made.ID)
	if err != nil || !res.Sent {
		t.Fatalf("retry after mailer recovery must not be trapped in cooldown: res=%+v err=%v", res, err)
	}
}

func TestInvitePersonSuperuserSupportViewAudit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)
	actor := inviteAdminActor(t, f, f.tenantA, "boss@ptown.test")

	made, err := f.svc.CreatePerson(ctx, actor, f.tenantA, "http://harbor.app/ptown", PersonInput{
		DisplayName: "Support Target",
		Email:       "support-target@x.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Superuser with standing town access and NO users row in tenantA.
	var superIdentID uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (is_platform_admin, status, display_name) VALUES (true, 'active', 'Platform Ops') RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'super@pierkeeper.test', true, now() FROM i)
		 SELECT id FROM i`).Scan(&superIdentID); err != nil {
		t.Fatal(err)
	}
	superActor := &Identity{
		IdentityID:      superIdentID,
		TenantID:        f.tenantA,
		Email:           "super@pierkeeper.test",
		DisplayName:     "Platform Ops",
		IsPlatformAdmin: true,
	}

	res, err := f.svc.InvitePerson(ctx, superActor, f.tenantA, "http://harbor.app/ptown", made.ID)
	if err != nil || !res.Sent {
		t.Fatalf("superuser invite: res=%+v err=%v", res, err)
	}
	var actorUserID *uuid.UUID
	var actorIdentID *uuid.UUID
	if err := f.superPool.QueryRow(ctx,
		`SELECT actor_user_id, actor_identity_id FROM admin_audit_log WHERE action='member.invited' AND target_user_id=$1`, made.ID,
	).Scan(&actorUserID, &actorIdentID); err != nil {
		t.Fatal(err)
	}
	if actorUserID != nil || actorIdentID == nil || *actorIdentID != superIdentID {
		t.Fatalf("superuser audit actor = (user=%v, ident=%v), want (nil, %s)", actorUserID, actorIdentID, superIdentID)
	}
}
