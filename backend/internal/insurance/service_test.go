package insurance

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

// jpegBytes starts with the JPEG magic so http.DetectContentType says image/jpeg.
var jpegBytes = []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 2, 3}

func newTestService(t *testing.T, reader CertificateReader) (*Service, uuid.UUID, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)
	var iid uuid.UUID
	if err := superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'svc@x.test', true FROM i) SELECT id FROM i`).Scan(&iid); err != nil {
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
		t.Fatal(err)
	}
	svc := NewService(store, documents.NewService(store, blob), reader, "claude-test")
	return svc, iid, superPool
}

func TestExtractStoresReadsAndRecords(t *testing.T) {
	fake := &FakeReader{Answer: RawAnswer{IsProofOfInsurance: true, PolicyNumber: new("POL0000001"), ExpiryDate: new("2099-01-01")}, Usage: Usage{InputTokens: 9000, OutputTokens: 300}}
	svc, iid, pool := newTestService(t, fake)
	res, err := svc.Extract(context.Background(), iid, Upload{Filename: "coi.pdf", Bytes: minimalPDF(1)})
	if err != nil {
		t.Fatal(err)
	}
	if res.DocumentID == uuid.Nil || !res.Draft.Readable || *res.Draft.Fields.PolicyNumber != "POL0000001" {
		t.Fatalf("%+v", res)
	}
	var status, ct string
	var in, out int
	if err := pool.QueryRow(context.Background(), `SELECT status, input_tokens, output_tokens FROM insurance_extractions WHERE identity_id=$1`, iid).Scan(&status, &in, &out); err != nil {
		t.Fatal(err)
	}
	if status != "ok" || in != 9000 || out != 300 {
		t.Fatalf("row: %s %d %d", status, in, out)
	}
	// The stored document carries the DETECTED type, not the declared one.
	if err := pool.QueryRow(context.Background(), `SELECT content_type FROM documents WHERE id=$1`, res.DocumentID).Scan(&ct); err != nil || ct != "application/pdf" {
		t.Fatalf("stored content type %q (%v)", ct, err)
	}
}

func TestExtractFailedReadKeepsTheDocument(t *testing.T) {
	fake := &FakeReader{Err: errors.New("boom")}
	svc, iid, pool := newTestService(t, fake)
	res, err := svc.Extract(context.Background(), iid, Upload{Filename: "coi.pdf", Bytes: minimalPDF(1)})
	if err != nil {
		t.Fatalf("a failed read is a 200 draft, not an error: %v", err)
	}
	if res.Draft.Readable || res.DocumentID == uuid.Nil {
		t.Fatalf("%+v", res)
	}
	var status, e string
	var docID uuid.UUID
	if err := pool.QueryRow(context.Background(), `SELECT status, error, document_id FROM insurance_extractions WHERE identity_id=$1`, iid).Scan(&status, &e, &docID); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || e == "" || docID != res.DocumentID {
		t.Fatalf("row: %s %q %s", status, e, docID)
	}
}

func TestExtractTrimNoteAndBrokenPDF(t *testing.T) {
	fake := &FakeReader{Answer: RawAnswer{IsProofOfInsurance: true}}
	svc, iid, pool := newTestService(t, fake)
	ctx := context.Background()
	res, err := svc.Extract(ctx, iid, Upload{Filename: "long.pdf", Bytes: minimalPDF(6)})
	if err != nil || !res.Draft.Readable || !hasNote(res.Draft, "first 4 pages") {
		t.Fatalf("a 6-page PDF is read with the trim note: %+v %v", res, err)
	}
	// A PDF header with garbage behind it: detected as a PDF, refused by pdfcpu → an
	// unreadable draft, the document kept, a failed row, and the reader never called.
	calls := fake.Calls
	res, err = svc.Extract(ctx, iid, Upload{Filename: "bad.pdf", Bytes: []byte("%PDF-1.4 not really a pdf")})
	if err != nil || res.Draft.Readable || res.DocumentID == uuid.Nil || fake.Calls != calls {
		t.Fatalf("broken pdf: %+v %v calls=%d", res, err, fake.Calls)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM insurance_extractions WHERE identity_id=$1 AND status='failed'`, iid).Scan(&n)
	if n != 1 {
		t.Fatalf("one failed row, got %d", n)
	}
}

func TestExtractRefusals(t *testing.T) {
	fake := &FakeReader{Answer: RawAnswer{IsProofOfInsurance: true}}
	svc, iid, pool := newTestService(t, fake)
	ctx := context.Background()
	// The declared type is ignored: these bytes are not a readable file.
	if _, err := svc.Extract(ctx, iid, Upload{Filename: "a.pdf", Bytes: []byte("hello")}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("plain text declared as pdf: %v", err)
	}
	if _, err := svc.Extract(ctx, iid, Upload{Filename: "a.pdf", Bytes: make([]byte, MaxUploadBytes+1)}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM documents`).Scan(&n)
	if n != 0 || fake.Calls != 0 {
		t.Fatalf("a refusal stores nothing and calls nothing: docs=%d calls=%d", n, fake.Calls)
	}
	// Five reads today → the sixth is refused, and no row is written for it.
	svc.Limits = Limits{PerPersonPerDay: 5, PerPersonPer30Days: 15, PerDeploymentPerDay: 0}
	for range 5 {
		if _, err := svc.Extract(ctx, iid, Upload{Filename: "a.jpg", Bytes: jpegBytes}); err != nil {
			t.Fatal(err)
		}
	}
	var le *LimitError
	_, err := svc.Extract(ctx, iid, Upload{Filename: "a.jpg", Bytes: jpegBytes})
	if !errors.As(err, &le) || le.Kind != LimitPersonDay {
		t.Fatalf("sixth: %v", err)
	}
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM insurance_extractions WHERE identity_id=$1`, iid).Scan(&n)
	if n != 5 || fake.Calls != 5 {
		t.Fatalf("rows %d calls %d", n, fake.Calls)
	}
	// Backdate them a week: the day limit clears, the 30-day limit holds at 15.
	if _, err := pool.Exec(ctx, `UPDATE insurance_extractions SET created_at = now() - interval '7 days'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO insurance_extractions (identity_id, model, status, created_at)
		SELECT $1, 'm', 'ok', now() - interval '3 days' FROM generate_series(1, 10)`, iid); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Extract(ctx, iid, Upload{Filename: "a.jpg", Bytes: jpegBytes})
	if !errors.As(err, &le) || le.Kind != LimitPersonMonth {
		t.Fatalf("month: %v", err)
	}
	// The deployment cap counts everyone.
	svc.Limits = Limits{PerPersonPerDay: 0, PerPersonPer30Days: 0, PerDeploymentPerDay: 1}
	if _, err := pool.Exec(ctx, `UPDATE insurance_extractions SET created_at = now() - interval '7 days'`); err != nil {
		t.Fatal(err)
	}
	var other uuid.UUID
	_ = pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'other@x.test', true FROM i) SELECT id FROM i`).Scan(&other)
	if _, err := pool.Exec(ctx, `INSERT INTO insurance_extractions (identity_id, model, status) VALUES ($1,'m','ok')`, other); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Extract(ctx, iid, Upload{Filename: "a.jpg", Bytes: jpegBytes})
	if !errors.As(err, &le) || le.Kind != LimitDeployment {
		t.Fatalf("deployment: %v", err)
	}
}

// slowReader answers after a delay and counts the calls.
type slowReader struct{ calls atomic.Int32 }

func (r *slowReader) Read(ctx context.Context, in Input) (RawAnswer, Usage, error) {
	r.calls.Add(1)
	time.Sleep(100 * time.Millisecond)
	return RawAnswer{IsProofOfInsurance: true}, Usage{InputTokens: 1}, nil
}

func TestExtractReservesUnderLoad(t *testing.T) {
	r := &slowReader{}
	svc, iid, pool := newTestService(t, r)
	svc.Limits = Limits{PerPersonPerDay: 5, PerPersonPer30Days: 50, PerDeploymentPerDay: 0}
	var wg sync.WaitGroup
	var ok, limited atomic.Int32
	start := make(chan struct{})
	for range 10 {
		wg.Go(func() {
			<-start
			_, err := svc.Extract(context.Background(), iid, Upload{Filename: "a.jpg", Bytes: jpegBytes})
			var le *LimitError
			switch {
			case err == nil:
				ok.Add(1)
			case errors.As(err, &le) && le.Kind == LimitPersonDay:
				limited.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if ok.Load() != 5 || limited.Load() != 5 || r.calls.Load() != 5 {
		t.Fatalf("ok=%d limited=%d calls=%d", ok.Load(), limited.Load(), r.calls.Load())
	}
	var n, nok int
	_ = pool.QueryRow(context.Background(), `SELECT count(*), count(*) FILTER (WHERE status='ok') FROM insurance_extractions`).Scan(&n, &nok)
	if n != 5 || nok != 5 {
		t.Fatalf("rows=%d ok=%d", n, nok)
	}
}

// cancelReader cancels the request context from inside Read, like a client that disconnects.
type cancelReader struct{ cancel context.CancelFunc }

func (r *cancelReader) Read(ctx context.Context, in Input) (RawAnswer, Usage, error) {
	r.cancel()
	return RawAnswer{IsProofOfInsurance: true}, Usage{InputTokens: 7}, nil
}

func TestExtractFinishesAfterCancel(t *testing.T) {
	r := &cancelReader{}
	svc, iid, pool := newTestService(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	if _, err := svc.Extract(ctx, iid, Upload{Filename: "a.jpg", Bytes: jpegBytes}); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM insurance_extractions WHERE identity_id=$1`, iid).Scan(&status); err != nil || status != "ok" {
		t.Fatalf("row status %q (%v)", status, err)
	}
}

// typeReader keeps the content type it was given.
type typeReader struct{ got string }

func (r *typeReader) Read(ctx context.Context, in Input) (RawAnswer, Usage, error) {
	r.got = in.ContentType
	return RawAnswer{IsProofOfInsurance: true}, Usage{}, nil
}

func TestExtractWebPIsDetected(t *testing.T) {
	r := &typeReader{}
	svc, iid, _ := newTestService(t, r)
	webp := append([]byte("RIFF\x10\x00\x00\x00WEBPVP8 "), 1, 2, 3, 4, 5, 6, 7, 8)
	if _, err := svc.Extract(context.Background(), iid, Upload{Filename: "a.webp", Bytes: webp}); err != nil {
		t.Fatal(err)
	}
	if r.got != "image/webp" {
		t.Fatalf("reader got %q", r.got)
	}
}

func TestExtractBOMPrefixedPDF(t *testing.T) {
	r := &typeReader{}
	svc, iid, _ := newTestService(t, r)
	body := append([]byte{0xEF, 0xBB, 0xBF}, minimalPDF(1)...)
	res, err := svc.Extract(context.Background(), iid, Upload{Filename: "bom.pdf", Bytes: body})
	if err != nil || res.DocumentID == uuid.Nil {
		t.Fatalf("%+v %v", res, err)
	}
	if !res.Draft.Readable || r.got != "application/pdf" {
		t.Fatalf("readable=%v reader type=%q", res.Draft.Readable, r.got)
	}
}

func TestExtractSurvivesAPdfLibraryPanic(t *testing.T) {
	prepareHook = func(context.Context, []byte, string) ([]byte, bool, error) { panic("hostile") }
	t.Cleanup(func() { prepareHook = nil })
	fake := &FakeReader{Answer: RawAnswer{IsProofOfInsurance: true}}
	svc, iid, pool := newTestService(t, fake)
	ctx := context.Background()
	res, err := svc.Extract(ctx, iid, Upload{Filename: "x.pdf", Bytes: minimalPDF(1)})
	if err != nil || res.Draft.Readable || fake.Calls != 0 {
		t.Fatalf("a panic must give an unreadable draft: %+v %v", res, err)
	}
	var pending, failed int
	_ = pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='pending'), count(*) FILTER (WHERE status='failed') FROM insurance_extractions WHERE identity_id=$1`, iid).Scan(&pending, &failed)
	if pending != 0 || failed != 1 {
		t.Fatalf("the row must be failed: pending=%d failed=%d", pending, failed)
	}
}
