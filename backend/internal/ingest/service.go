package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// Service is the API-facing side of async ingest: stage an upload + enqueue a job, and read job
// status. The Worker (worker.go) is the background side that runs the jobs.
type Service struct {
	store  *db.Store
	blob   storage.Store
	notify func() // optional: poke the worker to pick up a new job immediately
}

func NewService(store *db.Store, blob storage.Store) *Service {
	return &Service{store: store, blob: blob}
}

// SetNotifier wires the worker's wake-up signal so an enqueue is picked up without waiting for the
// poll tick.
func (s *Service) SetNotifier(f func()) { s.notify = f }

// Job is the status DTO surfaced to the polling UI.
type Job struct {
	ID           uuid.UUID  `json:"id"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"` // pending | running | succeeded | failed
	WindowsTotal int        `json:"windowsTotal"`
	WindowsDone  int        `json:"windowsDone"`
	Error        string     `json:"error"`
	SurveyID     *uuid.UUID `json:"surveyId"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}

// EnqueueSonar streams the upload to durable staging and creates a pending sonar job. The HTTP
// handler returns the job id immediately; the worker ingests it. size may be -1 if unknown.
func (s *Service) EnqueueSonar(ctx context.Context, tenantID uuid.UUID, name string, r io.Reader, size int64) (uuid.UUID, error) {
	key := fmt.Sprintf("sonar/%s/%s.tif", tenantID, uuid.New())
	if err := s.blob.Put(ctx, key, r, size); err != nil {
		return uuid.Nil, fmt.Errorf("stage upload: %w", err)
	}
	var jobID uuid.UUID
	if err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		row, e := q.EnqueueIngestJob(ctx, gen.EnqueueIngestJobParams{
			TenantID: tenantID, Kind: "sonar", StagingKey: key, OriginalName: name,
		})
		if e != nil {
			return e
		}
		jobID = row.ID
		return feed.RecordActing(ctx, q, tenantID, feed.Event{
			Kind: "setup.survey", Link: "/admin/harbor",
			Detail: map[string]any{"survey": "sonar", "jobId": row.ID, "file": name},
		}, func(actor string) string { return actor + " uploaded the sonar imagery " + name })
	}); err != nil {
		_ = s.blob.Delete(ctx, key) // don't leak the staged object on enqueue failure
		return uuid.Nil, err
	}
	if s.notify != nil {
		s.notify()
	}
	return jobID, nil
}

// GetJob returns a job by id (RLS-scoped to the tenant); exists=false when not found.
func (s *Service) GetJob(ctx context.Context, tenantID, jobID uuid.UUID) (Job, bool, error) {
	return s.getOne(ctx, tenantID, func(q *gen.Queries) (jobRow, error) {
		r, e := q.GetIngestJob(ctx, jobID)
		return jobRow(r), e
	})
}

// GetLatestSonarJob returns the most recent sonar job (drives the panel's status on load).
func (s *Service) GetLatestSonarJob(ctx context.Context, tenantID uuid.UUID) (Job, bool, error) {
	return s.getOne(ctx, tenantID, func(q *gen.Queries) (jobRow, error) {
		r, e := q.GetLatestIngestJobForKind(ctx, "sonar")
		return jobRow(r), e
	})
}

// jobRow is the shared shape of the GetIngestJob / GetLatestIngestJobForKind rows (identical
// columns) so getOne can map either.
type jobRow struct {
	ID           uuid.UUID
	Kind         string
	Status       string
	WindowsTotal int32
	WindowsDone  int32
	ErrorMessage string
	SurveyID     pgtype.UUID
	CreatedAt    pgtype.Timestamptz
	UpdatedAt    pgtype.Timestamptz
}

func (s *Service) getOne(ctx context.Context, tenantID uuid.UUID, load func(*gen.Queries) (jobRow, error)) (Job, bool, error) {
	var out Job
	found := false
	err := s.store.WithTenantTx(ctx, tenantID, func(q *gen.Queries) error {
		r, e := load(q)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		found = true
		out = Job{
			ID: r.ID, Kind: r.Kind, Status: r.Status,
			WindowsTotal: int(r.WindowsTotal), WindowsDone: int(r.WindowsDone),
			Error: r.ErrorMessage, CreatedAt: r.CreatedAt.Time, UpdatedAt: r.UpdatedAt.Time,
		}
		if r.SurveyID.Valid {
			id := uuid.UUID(r.SurveyID.Bytes)
			out.SurveyID = &id
		}
		return nil
	})
	return out, found, err
}
