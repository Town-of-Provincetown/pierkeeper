package workloadid

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// DBKeyStore keeps the public keys in oidc_signing_keys (a platform table, no RLS).
type DBKeyStore struct{ q *gen.Queries }

// NewDBKeyStore wraps the platform queries (store.Queries()).
func NewDBKeyStore(q *gen.Queries) *DBKeyStore { return &DBKeyStore{q: q} }

func (s *DBKeyStore) Publish(ctx context.Context, kid string, publicJWK []byte, expires time.Time) error {
	return s.q.InsertOIDCSigningKey(ctx, gen.InsertOIDCSigningKeyParams{
		Kid:       kid,
		PublicJwk: publicJWK,
		ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
	})
}

func (s *DBKeyStore) Live(ctx context.Context) ([][]byte, error) {
	rows, err := s.q.ListLiveOIDCSigningKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.PublicJwk)
	}
	return out, nil
}

func (s *DBKeyStore) Prune(ctx context.Context) error {
	_, err := s.q.DeleteExpiredOIDCSigningKeys(ctx)
	return err
}
