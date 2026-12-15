package feed

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

// Service writes feed rows that have no tenant transaction of their own.
type Service struct {
	store *db.Store
}

func NewService(store *db.Store) *Service { return &Service{store: store} }

// RecordNow writes one row in its own tenant transaction. A failure is logged, not returned.
// Use it ONLY for a write with no transaction for the request's municipality: sign-in, and
// the global vessel, insurance and document writes (recorded after the write succeeds).
// Everything else calls Record in the action's own transaction.
func (s *Service) RecordNow(ctx context.Context, tid uuid.UUID, e Event) {
	if s == nil || s.store == nil || tid == uuid.Nil {
		return
	}
	err := s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		return Record(ctx, q, tid, e)
	})
	if err != nil {
		slog.Warn("feed: record failed", "tenant", tid, "kind", e.Kind, "err", err)
	}
}
