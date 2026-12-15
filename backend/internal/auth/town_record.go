package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// ErrRecordDeactivated means the person's internal record in this town is deactivated.
var ErrRecordDeactivated = errors.New("the account is deactivated in this town")

// EnsureTownRecordTx returns the person's internal record in the town tid. It creates the
// record (role "user") when none exists. Call it inside the transaction of the action that
// needs the record. It never grants a role. q must run inside WithTenantTx for tid.
func EnsureTownRecordTx(ctx context.Context, q *gen.Queries, tid, identityID uuid.UUID) (id uuid.UUID, created bool, err error) {
	m, err := q.GetMembership(ctx, gen.GetMembershipParams{IdentityID: identityID, TenantID: tid})
	switch {
	case err == nil && m.Status != "active":
		return uuid.Nil, false, ErrRecordDeactivated
	case err == nil:
		return m.ID, false, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, false, err
	}
	ident, err := q.GetIdentityByID(ctx, identityID)
	if err != nil {
		return uuid.Nil, false, err
	}
	cm, err := q.CreateMembership(ctx, gen.CreateMembershipParams{
		TenantID: tid, IdentityID: identityID, Email: ptrOrNil(ident.Email), Role: RoleUser,
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	return cm.ID, true, nil
}

// EnsureTownRecord opens its own tenant transaction and calls EnsureTownRecordTx.
func (s *Service) EnsureTownRecord(ctx context.Context, tid, identityID uuid.UUID) (uuid.UUID, bool, error) {
	var (
		id      uuid.UUID
		created bool
	)
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var e error
		id, created, e = EnsureTownRecordTx(ctx, q, tid, identityID)
		return e
	})
	return id, created, err
}
