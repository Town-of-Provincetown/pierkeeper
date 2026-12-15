package db

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Store wraps the pgx pool. The pool MUST connect as a non-superuser role so RLS applies.
type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Queries returns a non-tenant-scoped accessor (for the non-RLS tables only: tenants,
// identities, platform_audit_log).
func (s *Store) Queries() *gen.Queries { return gen.New(s.pool) }

// WithTx runs fn inside a plain transaction with NO tenant scope set. Use it only for
// non-tenant-scoped tables (tenants, identities, platform_audit_log); for anything
// RLS-protected use WithTenantTx so the tenant GUC is set.
func (s *Store) WithTx(ctx context.Context, fn func(q *gen.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := fn(gen.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WithTenantTx runs fn inside a transaction whose session is scoped to tenantID.
// set_config(..., true) is transaction-local, so it cannot leak across pooled conns.
func (s *Store) WithTenantTx(ctx context.Context, tenantID uuid.UUID, fn func(q *gen.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID.String()); err != nil {
		return fmt.Errorf("set tenant scope: %w", err)
	}
	if err := fn(gen.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WithTenantTxRaw is WithTenantTx but hands the callback the raw pgx.Tx (still scoped to the
// tenant GUC, so RLS applies). Use only when a query can't go through sqlc — e.g. the depth
// tile renderer's ST_DumpValues, which returns a double precision[][] that sqlc can't model
// (the same reason sridIsMetric reads raw). Prefer WithTenantTx everywhere else.
func (s *Store) WithTenantTxRaw(ctx context.Context, tenantID uuid.UUID, fn func(ctx context.Context, tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID.String()); err != nil {
		return fmt.Errorf("set tenant scope: %w", err)
	}
	if err := fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
