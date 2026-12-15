package db_test

import (
	"context"
	"errors"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// channelFixture is one tenant, one holder and one invoice, written as the superuser.
type channelFixture struct {
	pool                        *pgxpool.Pool
	tenantID, holderID, invoice string
}

func newChannelFixture(t *testing.T, ctx context.Context, dsn, slug string) channelFixture {
	t.Helper()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	f := channelFixture{pool: pool}
	email := slug + "@example.com"
	if err := pool.QueryRow(ctx,
		`INSERT INTO tenants (slug,name) VALUES ($1,$1) RETURNING id`, slug).Scan(&f.tenantID); err != nil {
		t.Fatalf("tenant: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`WITH ident AS (INSERT INTO identities (email,status) VALUES ($2,'active') RETURNING id)
		 INSERT INTO users (tenant_id,identity_id,email,role)
		 SELECT $1,id,$2,'user' FROM ident RETURNING id`, f.tenantID, email).Scan(&f.holderID); err != nil {
		t.Fatalf("holder: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO invoices (tenant_id,invoice_number,holder_user_id) VALUES ($1,1,$2) RETURNING id`,
		f.tenantID, f.holderID).Scan(&f.invoice); err != nil {
		t.Fatalf("invoice: %v", err)
	}
	return f
}

// payment inserts a payment row. An empty channel leaves the column out of the insert.
func (f channelFixture) payment(t *testing.T, ctx context.Context, method, channel, status string, onInvoice bool) (string, error) {
	t.Helper()
	var invoice *string
	if onInvoice {
		invoice = &f.invoice
	}
	var id string
	var err error
	if channel == "" {
		err = f.pool.QueryRow(ctx,
			`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,status,checkout_invoice_id)
			 VALUES ($1,$2,1000,$3,$4,$5) RETURNING id`,
			f.tenantID, f.holderID, method, status, invoice).Scan(&id)
	} else {
		err = f.pool.QueryRow(ctx,
			`INSERT INTO payments (tenant_id,holder_user_id,amount_cents,method,channel,status,checkout_invoice_id)
			 VALUES ($1,$2,1000,$3,$4,$5,$6) RETURNING id`,
			f.tenantID, f.holderID, method, channel, status, invoice).Scan(&id)
	}
	return id, err
}

func (f channelFixture) mustPayment(t *testing.T, ctx context.Context, method, channel, status string, onInvoice bool) string {
	t.Helper()
	id, err := f.payment(t, ctx, method, channel, status, onInvoice)
	if err != nil {
		t.Fatalf("payment %s/%s/%s: %v", method, channel, status, err)
	}
	return id
}

func (f channelFixture) charge(t *testing.T, ctx context.Context) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO charges (tenant_id,holder_user_id,kind,invoice_id,description,amount_cents,gl_code)
		 VALUES ($1,$2,'manual',$3,'Channel probe',1000,'4000-X') RETURNING id`,
		f.tenantID, f.holderID, f.invoice).Scan(&id); err != nil {
		t.Fatalf("charge: %v", err)
	}
	return id
}

func (f channelFixture) channelOf(t *testing.T, ctx context.Context, id string) string {
	t.Helper()
	var c string
	if err := f.pool.QueryRow(ctx, `SELECT channel FROM payments WHERE id=$1`, id).Scan(&c); err != nil {
		t.Fatalf("channel of %s: %v", id, err)
	}
	return c
}

// wantPgError fails unless err is a Postgres error with this SQLSTATE and constraint.
func wantPgError(t *testing.T, err error, code, constraint, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("%s: want SQLSTATE %s (%s), got %v", what, code, constraint, err)
	}
	if pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("%s: got SQLSTATE %s constraint %q, want %s %q", what, pgErr.Code, pgErr.ConstraintName, code, constraint)
	}
}

func (f channelFixture) columns(t *testing.T, ctx context.Context) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'payments' AND column_name IN ('ach_failed_at','channel')`).Scan(&n); err != nil {
		t.Fatalf("columns: %v", err)
	}
	return n
}

// Migration 0071 adds payments.channel (online|offline) and ach_failed_at, and widens the
// method and status checks for bank payments. The backfill marks every card payment as
// online (pending ones included) and every other payment as offline. The one-pending-attempt
// index and the charge guard then key on the channel. The down migration refuses while a
// bank or processing payment exists, and it restores the 0064 index and charge guard.
func TestMigration0071PaymentsChannel(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(70); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 70: %v", err)
	}
	f := newChannelFixture(t, ctx, superDSN, "chan")

	succeededCard := f.mustPayment(t, ctx, "card", "", "succeeded", false)
	cash := f.mustPayment(t, ctx, "cash", "", "succeeded", false)
	// A pending attempt on the invoice: the backfill must mark it online too, or the
	// new index and guard would stop seeing a live checkout.
	pendingCard := f.mustPayment(t, ctx, "card", "", "pending", true)

	if err := m.Migrate(71); err != nil {
		t.Fatalf("migrate to 71: %v", err)
	}
	for id, want := range map[string]string{succeededCard: "online", pendingCard: "online", cash: "offline"} {
		if got := f.channelOf(t, ctx, id); got != want {
			t.Fatalf("payment %s channel = %q, want %q", id, got, want)
		}
	}
	if f.columns(t, ctx) != 2 {
		t.Fatal("payments.channel and ach_failed_at must exist")
	}
	if _, err := f.payment(t, ctx, "card", "sideways", "pending", false); err == nil {
		t.Fatal("an unknown channel must be refused")
	}

	// The backfilled pending card attempt is live: a second online attempt (a bank one)
	// on the same invoice violates the index, and the invoice's charge is frozen.
	_, err := f.payment(t, ctx, "us_bank_account", "online", "pending", true)
	wantPgError(t, err, "23505", "payments_one_pending_checkout_per_invoice", "second pending online attempt")
	chargeID := f.charge(t, ctx)
	_, err = f.pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID)
	wantPgError(t, err, "23514", "charges_no_active_checkout", "charge change during a pending checkout")

	// The index ignores an offline pending row on the same invoice while the online one is live.
	offlinePending := f.mustPayment(t, ctx, "cash", "offline", "pending", true)
	if _, err := f.pool.Exec(ctx, `DELETE FROM payments WHERE id=$1`, offlinePending); err != nil {
		t.Fatalf("remove offline probe: %v", err)
	}

	// Swap the card attempt for a pending bank one: the guards cover a bank attempt too.
	if _, err := f.pool.Exec(ctx, `UPDATE payments SET status='failed' WHERE id=$1`, pendingCard); err != nil {
		t.Fatalf("fail card attempt: %v", err)
	}
	bankID := f.mustPayment(t, ctx, "us_bank_account", "online", "pending", true)
	_, err = f.payment(t, ctx, "card", "online", "pending", true)
	wantPgError(t, err, "23505", "payments_one_pending_checkout_per_invoice", "second attempt beside a bank attempt")
	_, err = f.pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID)
	wantPgError(t, err, "23514", "charges_no_active_checkout", "charge change during a pending bank attempt")

	// Clearing (processing) is not a pending attempt, so the charge is free again.
	if _, err := f.pool.Exec(ctx, `UPDATE payments SET status='processing' WHERE id=$1`, bankID); err != nil {
		t.Fatalf("processing status: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID); err != nil {
		t.Fatalf("a processing payment is not a pending attempt: %v", err)
	}

	// The down migration refuses while a bank or processing payment exists.
	if err := m.Migrate(70); err == nil {
		t.Fatal("the down migration must refuse while a bank payment exists")
	}
	if err := m.Force(71); err != nil {
		t.Fatalf("clear the expected dirty state: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE payments SET method='card' WHERE id=$1`, bankID); err != nil {
		t.Fatalf("make it a card row: %v", err)
	}
	if err := m.Migrate(70); err == nil {
		t.Fatal("the down migration must refuse while a processing payment exists")
	}
	if err := m.Force(71); err != nil {
		t.Fatalf("clear the expected dirty state: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `DELETE FROM payments WHERE id=$1`, bankID); err != nil {
		t.Fatalf("remove the processing row: %v", err)
	}
	if err := m.Migrate(70); err != nil {
		t.Fatalf("down to 70: %v", err)
	}
	if f.columns(t, ctx) != 0 {
		t.Fatal("the down migration must drop channel and ach_failed_at")
	}
	if _, err := f.payment(t, ctx, "us_bank_account", "", "succeeded", false); err == nil {
		t.Fatal("after the down migration, us_bank_account must be refused again")
	}

	// The restored 0064 index and charge guard key on method = 'card' again.
	f.mustPayment(t, ctx, "card", "", "pending", true)
	_, err = f.payment(t, ctx, "card", "", "pending", true)
	wantPgError(t, err, "23505", "payments_one_pending_checkout_per_invoice", "restored index")
	freshCharge := f.charge(t, ctx)
	_, err = f.pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, freshCharge)
	wantPgError(t, err, "23514", "charges_no_active_checkout", "restored charge guard")
}

// Migration 0072 derives payments.channel from the method on every write. During a deploy
// the old server still inserts card attempts without a channel; without the trigger those
// rows would default to offline and escape the checkout guards. 0072 also corrects any row
// written that way between 0071 and 0072.
func TestMigration0072PaymentsChannelGuard(t *testing.T) {
	ctx := context.Background()
	t.Parallel()
	superDSN := testutil.RequirePostgis(t)
	m, sqlDB := newMigrator(t, superDSN)
	defer sqlDB.Close()
	if err := m.Migrate(71); err != nil && err != migrate.ErrNoChange {
		t.Fatalf("migrate to 71: %v", err)
	}
	f := newChannelFixture(t, ctx, superDSN, "guard")

	// The old binary, between 0071 and 0072: a pending card attempt with no channel.
	window := f.mustPayment(t, ctx, "card", "", "pending", true)
	if got := f.channelOf(t, ctx, window); got != "offline" {
		t.Fatalf("before 0072 the default gives %q; the test premise needs offline", got)
	}
	if err := m.Migrate(72); err != nil {
		t.Fatalf("migrate to 72: %v", err)
	}
	if got := f.channelOf(t, ctx, window); got != "online" {
		t.Fatalf("0072 must correct the window row to online, got %q", got)
	}
	// The corrected row is a live attempt again: the index and guard see it.
	_, err := f.payment(t, ctx, "card", "", "pending", true)
	wantPgError(t, err, "23505", "payments_one_pending_checkout_per_invoice", "second attempt after the backfill")
	chargeID := f.charge(t, ctx)
	_, err = f.pool.Exec(ctx, `UPDATE charges SET status='void' WHERE id=$1`, chargeID)
	wantPgError(t, err, "23514", "charges_no_active_checkout", "charge change after the backfill")

	// After 0072, the trigger sets the channel from the method.
	noChannel := f.mustPayment(t, ctx, "card", "", "succeeded", false)
	wrongChannel := f.mustPayment(t, ctx, "card", "offline", "succeeded", false)
	cash := f.mustPayment(t, ctx, "cash", "", "succeeded", false)
	cashClaimsOnline := f.mustPayment(t, ctx, "cash", "online", "succeeded", false)
	for id, want := range map[string]string{
		noChannel: "online", wrongChannel: "online", cash: "offline", cashClaimsOnline: "offline",
	} {
		if got := f.channelOf(t, ctx, id); got != want {
			t.Fatalf("payment %s channel = %q, want %q", id, got, want)
		}
	}
	// An update of the channel alone cannot move a card payment offline.
	if _, err := f.pool.Exec(ctx, `UPDATE payments SET channel='offline' WHERE id=$1`, noChannel); err != nil {
		t.Fatalf("update channel: %v", err)
	}
	if got := f.channelOf(t, ctx, noChannel); got != "online" {
		t.Fatalf("an update must keep a card payment online, got %q", got)
	}

	if err := m.Migrate(71); err != nil {
		t.Fatalf("down to 71: %v", err)
	}
	var n int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_trigger WHERE tgname = 'payments_channel_from_method'`).Scan(&n); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if n != 0 {
		t.Fatal("the down migration must drop the trigger")
	}
	after := f.mustPayment(t, ctx, "card", "", "succeeded", false)
	if got := f.channelOf(t, ctx, after); got != "offline" {
		t.Fatalf("without the trigger the column default applies, got %q", got)
	}
}
