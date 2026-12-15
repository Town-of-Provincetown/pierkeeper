package insurance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
)

// MaxUploadBytes is the size limit of a certificate upload (10 MB).
// A certificate is a few pages or one photo.
const MaxUploadBytes int64 = 10 << 20

// prepareTimeout is the time limit for the page count and the trim of one PDF.
const prepareTimeout = 10 * time.Second

var (
	ErrUnsupported = errors.New("unsupported certificate type")
	ErrTooLarge    = errors.New("certificate too large")
)

// readableTypes are the types the model accepts. The document store also accepts HEIC,
// but the model does not. The web accept list makes an iPhone convert HEIC to JPEG.
var readableTypes = map[string]bool{
	"application/pdf": true, "image/jpeg": true, "image/png": true, "image/webp": true,
}

// Upload is the file as received. The service detects the real type from the bytes.
// It does not use the type the browser declares.
type Upload struct {
	Filename string
	Bytes    []byte
}

// Result is the stored certificate and the draft.
type Result struct {
	DocumentID uuid.UUID
	Draft      Draft
}

// Service reads certificates. It stores the file, applies the limits, calls the reader,
// records the call and normalizes the answer.
type Service struct {
	store  *db.Store
	docs   *documents.Service
	reader CertificateReader
	Model  string // recorded on each row
	Limits Limits
	now    func() time.Time
}

func NewService(store *db.Store, docs *documents.Service, reader CertificateReader, model string) *Service {
	return &Service{store: store, docs: docs, reader: reader, Model: model, Limits: DefaultLimits, now: time.Now}
}

// Extract checks the size and the type, reserves a slot under the limits, stores the file,
// trims it, reads it and finishes the reserved row. Then it normalizes the answer.
// A failed read is NOT an error. It returns an unreadable draft, keeps the document and
// finishes the row as "failed". Errors are only the refusals (ErrUnsupported, ErrTooLarge,
// *LimitError) and a failure to store the file. A refusal writes no document and no row.
func (s *Service) Extract(ctx context.Context, identityID uuid.UUID, up Upload) (Result, error) {
	if int64(len(up.Bytes)) > MaxUploadBytes {
		return Result{}, ErrTooLarge
	}
	ct := detectType(up.Bytes)
	if !readableTypes[ct] {
		return Result{}, ErrUnsupported
	}
	rowID, err := s.reserve(ctx, identityID)
	if err != nil {
		return Result{}, err
	}
	doc, err := s.docs.Upload(ctx, identityID, nil, up.Filename, ct, int64(len(up.Bytes)), "", bytes.NewReader(up.Bytes))
	if err != nil {
		s.finish(ctx, rowID, nil, "failed", Usage{}, 0, err)
		return Result{}, fmt.Errorf("store the certificate: %w", err)
	}
	res := Result{DocumentID: doc.ID}

	pctx, cancel := context.WithTimeout(ctx, prepareTimeout)
	modelBytes, trimmed, prepErr := safePrepare(pctx, up.Bytes, ct)
	cancel()
	if prepErr != nil {
		s.finish(ctx, rowID, &doc.ID, "failed", Usage{}, 0, prepErr)
		res.Draft = Unreadable()
		return res, nil
	}
	started := s.now()
	raw, usage, readErr := s.reader.Read(ctx, Input{Bytes: modelBytes, ContentType: ct})
	elapsed := s.now().Sub(started)
	if readErr != nil {
		s.finish(ctx, rowID, &doc.ID, "failed", usage, elapsed, readErr)
		res.Draft = Unreadable()
		return res, nil
	}
	s.finish(ctx, rowID, &doc.ID, "ok", usage, elapsed, nil)
	res.Draft = Normalize(raw, s.now().UTC())
	if trimmed {
		res.Draft.Notes = append(res.Draft.Notes, fmt.Sprintf("Only the first %d pages were read.", MaxPages))
	}
	return res, nil
}

// prepareHook replaces PrepareForModel in tests only. It is nil in production.
var prepareHook func(ctx context.Context, data []byte, contentType string) ([]byte, bool, error)

// safePrepare calls PrepareForModel. A panic inside the PDF library becomes ErrUnreadable,
// so the caller finishes the reserved row as failed.
func safePrepare(ctx context.Context, data []byte, ct string) (out []byte, trimmed bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, trimmed = nil, false
			err = fmt.Errorf("%w: pdf library panic", ErrUnreadable)
		}
	}()
	if prepareHook != nil {
		return prepareHook(ctx, data, ct)
	}
	return PrepareForModel(ctx, data, ct)
}

// detectType names the file from its bytes. The type the browser declared is not trusted.
// http.DetectContentType knows PDF, JPEG, PNG and WebP.
func detectType(b []byte) string {
	ct := http.DetectContentType(b)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.TrimSpace(strings.ToLower(ct))
	if !readableTypes[ct] && bytes.Contains(b[:min(1024, len(b))], []byte("%PDF-")) {
		// The PDF specification allows junk before the header in the first 1024 bytes.
		// pdfcpu then accepts the file or refuses it safely.
		return "application/pdf"
	}
	return ct
}

// reserve takes a slot for one read. In one transaction it takes a lock for the person,
// counts the reads today and in 30 days (this person) and today (everyone), and inserts a
// pending row. The lock makes parallel requests of one person wait in turn, so each request
// counts the pending rows of the requests before it. A pending row counts toward the limits.
// A server crash can leave a pending row. It counts for 24 hours. We accept this.
func (s *Service) reserve(ctx context.Context, identityID uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		if err := q.LockInsuranceExtractions(ctx, identityID.String()); err != nil {
			return err
		}
		// Person lock first, then the global lock, in every reserver: no deadlock. The global
		// lock makes the deployment count exact; it is held only for the counts and the insert.
		if err := q.LockInsuranceExtractionsGlobal(ctx); err != nil {
			return err
		}
		now := s.now()
		day := pgtype.Timestamptz{Time: now.Add(-24 * time.Hour), Valid: true}
		month := pgtype.Timestamptz{Time: now.Add(-30 * 24 * time.Hour), Valid: true}
		personDay, err := q.CountInsuranceExtractionsForIdentitySince(ctx, gen.CountInsuranceExtractionsForIdentitySinceParams{IdentityID: identityID, Since: day})
		if err != nil {
			return err
		}
		personMonth, err := q.CountInsuranceExtractionsForIdentitySince(ctx, gen.CountInsuranceExtractionsForIdentitySinceParams{IdentityID: identityID, Since: month})
		if err != nil {
			return err
		}
		deployment, err := q.CountInsuranceExtractionsSince(ctx, day)
		if err != nil {
			return err
		}
		if k := s.Limits.Exceeded(personDay, personMonth, deployment); k != LimitNone {
			return &LimitError{Kind: k}
		}
		id, err = q.ReserveInsuranceExtraction(ctx, gen.ReserveInsuranceExtractionParams{IdentityID: identityID, Model: s.Model})
		return err
	})
	return id, err
}

// finish completes the reserved row. It does not use the cancel signal of the request, so a
// client that disconnects cannot leave the row pending. A failure is logged, not returned.
// It never logs the answer.
func (s *Service) finish(ctx context.Context, id uuid.UUID, docID *uuid.UUID, status string, u Usage, elapsed time.Duration, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	errText := ""
	if cause != nil {
		errText = cut(cause.Error(), 200)
		slog.Warn("insurance: certificate read failed", "extraction", id, "error", errText)
	}
	doc := pgtype.UUID{}
	if docID != nil {
		doc = pgtype.UUID{Bytes: *docID, Valid: true}
	}
	err := s.store.Queries().FinishInsuranceExtraction(ctx, gen.FinishInsuranceExtractionParams{
		ID: id, DocumentID: doc, Status: status,
		InputTokens: int32(u.InputTokens), OutputTokens: int32(u.OutputTokens), DurationMs: int32(elapsed.Milliseconds()), Error: errText,
	})
	if err != nil {
		slog.Error("insurance: could not finish the extraction", "extraction", id, "error", err)
	}
}
