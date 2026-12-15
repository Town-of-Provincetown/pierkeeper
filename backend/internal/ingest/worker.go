package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// Worker is the background side of async ingest: it claims pending ingest_jobs (per tenant, the
// SweepAllTenants pattern), pulls the staged upload, runs the windowed ingest, and updates job
// status. Single in-process worker — jobs run serially, which is plenty for occasional uploads.
type Worker struct {
	store      *db.Store
	blob       storage.Store
	wake       chan struct{}
	onComplete func(tenantID uuid.UUID) // hook to clear the API tile cache after a survey swaps in
	pollEvery  time.Duration
}

func NewWorker(store *db.Store, blob storage.Store) *Worker {
	return &Worker{store: store, blob: blob, wake: make(chan struct{}, 1), pollEvery: 30 * time.Second}
}

// OnComplete registers a hook run after a job succeeds (used to clear the tenant's tile cache).
func (w *Worker) OnComplete(f func(uuid.UUID)) { w.onComplete = f }

// Notify pokes the worker to drain now (non-blocking; coalesces).
func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run drives the worker until ctx is cancelled: reset orphaned jobs on boot, drain once, then
// drain on wake or on the poll tick.
func (w *Worker) Run(ctx context.Context) {
	if !raster.Available() {
		log.Printf("ingest worker: GDAL CLI not found — sonar ingest jobs will fail until it is installed")
	}
	w.resetStuck(ctx)
	w.drainAll(ctx)
	t := time.NewTicker(w.pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
			w.drainAll(ctx)
		case <-t.C:
			w.drainAll(ctx)
		}
	}
}

func (w *Worker) tenantIDs(ctx context.Context) []uuid.UUID {
	rows, err := w.store.Queries().ListTenants(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "ingest worker: list tenants", "err", err)
		return nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids
}

// resetStuck marks any job left 'running' by a crash/deploy as failed (it can't resume).
func (w *Worker) resetStuck(ctx context.Context) {
	for _, tid := range w.tenantIDs(ctx) {
		_ = w.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			return q.ResetStuckIngestJobs(ctx)
		})
	}
}

// drainAll processes every pending job across all tenants until none remain.
func (w *Worker) drainAll(ctx context.Context) {
	for _, tid := range w.tenantIDs(ctx) {
		for {
			if ctx.Err() != nil {
				return
			}
			processed := w.processOne(ctx, tid)
			if !processed {
				break
			}
		}
	}
}

// processOne claims and runs the next pending job for a tenant. Returns false when there is none.
func (w *Worker) processOne(ctx context.Context, tid uuid.UUID) bool {
	var job gen.ClaimNextIngestJobRow
	claimed := false
	if err := w.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		r, e := q.ClaimNextIngestJob(ctx)
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		} else if e != nil {
			return e
		}
		job = r
		claimed = true
		return nil
	}); err != nil {
		slog.ErrorContext(ctx, "ingest worker: claim a job", "detail", fmt.Sprintf("ingest worker: claim (tenant %s)", tid), "err", err)
		return false
	}
	if !claimed {
		return false
	}

	if err := w.run(ctx, tid, job); err != nil {
		slog.ErrorContext(ctx, "ingest job failed", "detail", fmt.Sprintf("ingest job %s failed", job.ID), "err", err)
		_ = w.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			if e := q.FailIngestJob(ctx, gen.FailIngestJobParams{ID: job.ID, ErrorMessage: truncErr(err)}); e != nil {
				return e
			}
			return recordIngest(ctx, q, tid, job, "The sonar imagery "+job.OriginalName+" could not be processed: "+truncErr(err), false)
		})
	}
	// The staged upload is consumed either way.
	_ = w.blob.Delete(ctx, job.StagingKey)
	return true
}

// run downloads the staged file and ingests it (sonar = windowed GDAL ingest), updating progress.
func (w *Worker) run(ctx context.Context, tid uuid.UUID, job gen.ClaimNextIngestJobRow) error {
	if job.Kind != "sonar" {
		return errors.New("unknown ingest kind: " + job.Kind)
	}
	if !raster.Available() {
		return errors.New("GDAL CLI not installed on the server")
	}

	// Download the staged object to a temp file (GDAL reads a path).
	tmp, err := os.CreateTemp("", "ingest-*.tif")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	rc, err := w.blob.Get(ctx, job.StagingKey)
	if err != nil {
		tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, rc)
	rc.Close()
	tmp.Close()
	if copyErr != nil {
		return copyErr
	}

	totalSet := false
	progress := func(done, total int) {
		_ = w.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
			if !totalSet {
				totalSet = true
				return q.SetIngestJobWindows(ctx, gen.SetIngestJobWindowsParams{ID: job.ID, WindowsTotal: int32(total)})
			}
			return q.SetIngestJobProgress(ctx, gen.SetIngestJobProgressParams{ID: job.ID, WindowsDone: int32(done)})
		})
	}

	surveyID, err := IngestSonarWindowed(ctx, w.store, tid, tmp.Name(), job.OriginalName, progress)
	if err != nil {
		return err
	}

	if err := w.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		if e := q.CompleteIngestJob(ctx, gen.CompleteIngestJobParams{
			ID: job.ID, SurveyID: pgtype.UUID{Bytes: surveyID, Valid: true},
		}); e != nil {
			return e
		}
		return recordIngest(ctx, q, tid, job, "The sonar imagery "+job.OriginalName+" is ready on the map", true)
	}); err != nil {
		return err
	}
	if w.onComplete != nil {
		w.onComplete(tid)
	}
	return nil
}

func truncErr(err error) string {
	// Cut at 500 runes, not bytes: a cut rune is not valid UTF-8, and Postgres refuses it.
	s := strings.ToValidUTF8(err.Error(), "\uFFFD")
	if r := []rune(s); len(r) > 500 {
		return string(r[:500])
	}
	return s
}

// recordIngest writes system.survey_ingest (the system, minor) in the job's tenant tx.
func recordIngest(ctx context.Context, q *gen.Queries, tid uuid.UUID, job gen.ClaimNextIngestJobRow, summary string, ok bool) error {
	return feed.Record(ctx, q, tid, feed.Event{
		Kind: "system.survey_ingest", ActorKind: feed.ActorSystem, Summary: summary, Link: "/admin/harbor",
		Detail: map[string]any{"jobId": job.ID, "kind": job.Kind, "succeeded": ok},
	})
}
