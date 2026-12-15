package ingest_test

import (
	"bytes"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// TestWorkerLifecycleE2E enqueues a sonar job through the Service (staging to the filesystem
// store) and drives the Worker until the job succeeds — exercising enqueue → claim → windowed
// ingest → complete, the progress updates, and the onComplete hook.
func TestWorkerLifecycleE2E(t *testing.T) {
	if !raster.Available() {
		t.Skip("GDAL CLI not available")
	}
	ctx := t.Context()

	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)
	var tid uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug,name) VALUES ('worker','Worker') RETURNING id`).Scan(&tid); err != nil {
		t.Fatal(err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	store := db.NewStore(appPool)

	blob, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}

	svc := ingest.NewService(store, blob)
	worker := ingest.NewWorker(store, blob)
	svc.SetNotifier(worker.Notify)
	var completed atomic.Int32
	worker.OnComplete(func(uuid.UUID) { completed.Add(1) })

	go worker.Run(ctx)

	// Enqueue a 3000×2400 raster: 2×2 full-res windows + 3 overview levels = 7 windows.
	data, err := os.ReadFile(makeFilledGeoTIFF(t, 3000, 2400))
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := svc.EnqueueSonar(ctx, tid, "harbor.tif", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("EnqueueSonar: %v", err)
	}

	// Poll until terminal.
	var final ingest.Job
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		job, ok, err := svc.GetJob(ctx, tid, jobID)
		if err != nil {
			t.Fatalf("GetJob: %v", err)
		}
		if ok && (job.Status == "succeeded" || job.Status == "failed") {
			final = job
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if final.Status != "succeeded" {
		t.Fatalf("job status = %q (error %q), want succeeded", final.Status, final.Error)
	}
	if final.SurveyID == nil {
		t.Fatal("succeeded job has nil surveyId")
	}
	if final.WindowsTotal != 7 || final.WindowsDone != 7 {
		t.Errorf("progress = %d/%d, want 7/7", final.WindowsDone, final.WindowsTotal)
	}
	if completed.Load() != 1 {
		t.Errorf("onComplete called %d times, want 1", completed.Load())
	}

	// The survey is active with tiles.
	var active bool
	var tiles int
	if err := superPool.QueryRow(ctx, `SELECT active FROM sonar_surveys WHERE id=$1`, *final.SurveyID).Scan(&active); err != nil {
		t.Fatalf("read survey: %v", err)
	}
	if !active {
		t.Error("survey not active after success")
	}
	if err := superPool.QueryRow(ctx, `SELECT count(*) FROM sonar_raster_tiles WHERE survey_id=$1`, *final.SurveyID).Scan(&tiles); err != nil {
		t.Fatal(err)
	}
	if tiles < 1 {
		t.Errorf("tiles = %d, want >= 1", tiles)
	}

	// The latest-sonar-job read returns it.
	latest, ok, err := svc.GetLatestSonarJob(ctx, tid)
	if err != nil || !ok {
		t.Fatalf("GetLatestSonarJob: ok=%v err=%v", ok, err)
	}
	if latest.ID != jobID {
		t.Errorf("latest job id = %s, want %s", latest.ID, jobID)
	}
}
