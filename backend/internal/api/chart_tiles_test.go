package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

type nonRangeStoreStub struct{}

func (nonRangeStoreStub) Put(context.Context, string, io.Reader, int64) error { return nil }
func (nonRangeStoreStub) Get(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (nonRangeStoreStub) Delete(context.Context, string) error { return nil }

func newChartTileTestRouter(srv *Server) http.Handler {
	r := chi.NewRouter()
	r.Get("/tiles/{file}", srv.handleChartTile)
	r.Head("/tiles/{file}", srv.handleChartTile)
	return r
}

func seedChartTile(t *testing.T, store storage.Store, file, content string) {
	t.Helper()
	if err := store.Put(context.Background(), "chart-tiles/"+file, strings.NewReader(content), int64(len(content))); err != nil {
		t.Fatalf("Put %s: %v", file, err)
	}
}

// TestChartTileAllowlistAndMissing verifies non-allowlisted names and missing files return 404.
func TestChartTileAllowlistAndMissing(t *testing.T) {
	store, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	seedChartTile(t, store, "secret.pmtiles", "private")

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	for _, path := range []string{
		"/tiles/secret.pmtiles",
		"/tiles/other.pmtiles",
		"/tiles/..%2Fsecret.pmtiles",
		"/tiles/protomaps-new-england.pmtiles",
		"/tiles/shoals-new-england.pmtiles",
		"/tiles/noaa-enc-new-england.pmtiles",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("GET %s: status = %d, want 404", path, rr.Code)
		}
	}

	// Nil storage and non-RangeStore also return 404.
	nilSrv := &Server{}
	for _, s := range []storage.Store{nil, nonRangeStoreStub{}} {
		nilSrv.SetChartTiles(s, "")
		rr := httptest.NewRecorder()
		newChartTileTestRouter(nilSrv).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/tiles/shoals-new-england.pmtiles", nil))
		if rr.Code != http.StatusNotFound {
			t.Errorf("store=%T: status = %d, want 404", s, rr.Code)
		}
	}
}

// TestChartTileHeadAndFullGet verifies HEAD metadata headers and full GET streaming.
func TestChartTileHeadAndFullGet(t *testing.T) {
	store, err := storage.New(config.Config{
		StagingDir:            t.TempDir(),
		StorageDeleteDisabled: true,
	})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	const payload = "PMTiles0123456789abcdefghijklmnopqrstuvwxyz"
	seedChartTile(t, store, "protomaps-new-england.pmtiles", payload)

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	headReq := httptest.NewRequest(http.MethodHead, "/tiles/protomaps-new-england.pmtiles", nil)
	headRR := httptest.NewRecorder()
	h.ServeHTTP(headRR, headReq)
	if headRR.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headRR.Code)
	}
	if got := headRR.Header().Get("Content-Type"); got != "application/vnd.pmtiles" {
		t.Errorf("HEAD Content-Type = %q, want application/vnd.pmtiles", got)
	}
	if got := headRR.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("HEAD Accept-Ranges = %q, want bytes", got)
	}
	if got := headRR.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Errorf("HEAD Cache-Control = %q, want public, max-age=86400", got)
	}
	if got := headRR.Header().Get("ETag"); got == "" {
		t.Error("HEAD ETag is empty, want non-empty")
	}
	if got := headRR.Header().Get("Content-Length"); got != strconv.Itoa(len(payload)) {
		t.Errorf("HEAD Content-Length = %q, want %d", got, len(payload))
	}
	if headRR.Body.Len() != 0 {
		t.Errorf("HEAD body length = %d, want 0", headRR.Body.Len())
	}

	getReq := httptest.NewRequest(http.MethodGet, "/tiles/protomaps-new-england.pmtiles", nil)
	getRR := httptest.NewRecorder()
	h.ServeHTTP(getRR, getReq)
	if getRR.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getRR.Code)
	}
	if getRR.Body.String() != payload {
		t.Fatalf("GET body = %q, want %q", getRR.Body.String(), payload)
	}
	if got := getRR.Header().Get("Content-Length"); got != strconv.Itoa(len(payload)) {
		t.Errorf("GET Content-Length = %q, want %d", got, len(payload))
	}
}

// TestChartTileRanges verifies 206 partial responses for bounded, clamped, open-ended, and suffix ranges.
func TestChartTileRanges(t *testing.T) {
	store, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	const payload = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ" // 36 bytes
	seedChartTile(t, store, "shoals-new-england.pmtiles", payload)

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	cases := []struct {
		name         string
		rangeHeader  string
		wantBody     string
		wantRangeHdr string
	}{
		{
			name:         "first 10 bytes",
			rangeHeader:  "bytes=0-9",
			wantBody:     "0123456789",
			wantRangeHdr: "bytes 0-9/36",
		},
		{
			name:         "clamped end",
			rangeHeader:  "bytes=30-999",
			wantBody:     "UVWXYZ",
			wantRangeHdr: "bytes 30-35/36",
		},
		{
			name:         "open-ended",
			rangeHeader:  "bytes=26-",
			wantBody:     "QRSTUVWXYZ",
			wantRangeHdr: "bytes 26-35/36",
		},
		{
			name:         "suffix",
			rangeHeader:  "bytes=-6",
			wantBody:     "UVWXYZ",
			wantRangeHdr: "bytes 30-35/36",
		},
		{
			name:         "suffix larger than file",
			rangeHeader:  "bytes=-200",
			wantBody:     payload,
			wantRangeHdr: "bytes 0-35/36",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/tiles/shoals-new-england.pmtiles", nil)
			req.Header.Set("Range", tc.rangeHeader)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusPartialContent {
				t.Fatalf("status = %d, want 206", rr.Code)
			}
			if got := rr.Header().Get("Content-Range"); got != tc.wantRangeHdr {
				t.Errorf("Content-Range = %q, want %q", got, tc.wantRangeHdr)
			}
			if got := rr.Header().Get("Content-Length"); got != strconv.Itoa(len(tc.wantBody)) {
				t.Errorf("Content-Length = %q, want %d", got, len(tc.wantBody))
			}
			if rr.Body.String() != tc.wantBody {
				t.Errorf("body = %q, want %q", rr.Body.String(), tc.wantBody)
			}
		})
	}
}

// TestChartTileInvalidRanges verifies malformed, multi-range, and out-of-bounds Range headers return 416.
func TestChartTileInvalidRanges(t *testing.T) {
	store, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	seedChartTile(t, store, "shoals-new-england.pmtiles", "0123456789") // 10 bytes

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	badRanges := []string{
		"bytes=10-12",
		"bytes=50-",
		"bytes=5-3",
		"bytes=-0",
		"bytes=0-1,2-3",
		"bytes=-",
		"bytes=abc-def",
		"bytes=+1-3",
		"bytes=5",
		"items=0-5",
	}

	for _, hdr := range badRanges {
		t.Run(hdr, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/tiles/shoals-new-england.pmtiles", nil)
			req.Header.Set("Range", hdr)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)

			if rr.Code != http.StatusRequestedRangeNotSatisfiable {
				t.Fatalf("Range=%q status = %d, want 416", hdr, rr.Code)
			}
			if got := rr.Header().Get("Content-Range"); got != "bytes */10" {
				t.Errorf("Range=%q Content-Range = %q, want bytes */10", hdr, got)
			}
		})
	}
}

// TestChartTileBaseURLRedirect verifies CHART_TILES_BASE_URL triggers a 302 redirect.
func TestChartTileBaseURLRedirect(t *testing.T) {
	srv := &Server{}
	srv.SetChartTiles(nil, "https://tiles.pierkeeper.com/")
	h := newChartTileTestRouter(srv)

	req := httptest.NewRequest(http.MethodGet, "/tiles/protomaps-new-england.pmtiles", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rr.Code)
	}
	if got := rr.Header().Get("Location"); got != "https://tiles.pierkeeper.com/protomaps-new-england.pmtiles" {
		t.Errorf("Location = %q, want https://tiles.pierkeeper.com/protomaps-new-england.pmtiles", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Errorf("Cache-Control = %q, want public, max-age=300", got)
	}

	// Disallowed filenames still return 404 even when CHART_TILES_BASE_URL is set.
	badReq := httptest.NewRequest(http.MethodGet, "/tiles/not-allowed.pmtiles", nil)
	badRR := httptest.NewRecorder()
	h.ServeHTTP(badRR, badReq)
	if badRR.Code != http.StatusNotFound {
		t.Fatalf("disallowed status = %d, want 404", badRR.Code)
	}

	// NOAA ENC archive also redirects to the configured base URL.
	noaaReq := httptest.NewRequest(http.MethodGet, "/tiles/noaa-enc-new-england.pmtiles", nil)
	noaaRR := httptest.NewRecorder()
	h.ServeHTTP(noaaRR, noaaReq)
	if noaaRR.Code != http.StatusFound {
		t.Fatalf("noaa status = %d, want 302", noaaRR.Code)
	}
	if got := noaaRR.Header().Get("Location"); got != "https://tiles.pierkeeper.com/noaa-enc-new-england.pmtiles" {
		t.Errorf("noaa Location = %q, want https://tiles.pierkeeper.com/noaa-enc-new-england.pmtiles", got)
	}
}

// TestChartTileNoaaEncServe verifies HEAD, GET, and byte-range responses for noaa-enc-new-england.pmtiles.
func TestChartTileNoaaEncServe(t *testing.T) {
	store, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	const payload = "NOAA-ENC-PMTILES-DATA"
	seedChartTile(t, store, "noaa-enc-new-england.pmtiles", payload)

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	headReq := httptest.NewRequest(http.MethodHead, "/tiles/noaa-enc-new-england.pmtiles", nil)
	headRR := httptest.NewRecorder()
	h.ServeHTTP(headRR, headReq)
	if headRR.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headRR.Code)
	}
	if got := headRR.Header().Get("Content-Length"); got != strconv.Itoa(len(payload)) {
		t.Errorf("HEAD Content-Length = %q, want %d", got, len(payload))
	}

	getReq := httptest.NewRequest(http.MethodGet, "/tiles/noaa-enc-new-england.pmtiles", nil)
	getRR := httptest.NewRecorder()
	h.ServeHTTP(getRR, getReq)
	if getRR.Code != http.StatusOK || getRR.Body.String() != payload {
		t.Fatalf("GET status=%d body=%q, want 200 %q", getRR.Code, getRR.Body.String(), payload)
	}

	rangeReq := httptest.NewRequest(http.MethodGet, "/tiles/noaa-enc-new-england.pmtiles", nil)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRR := httptest.NewRecorder()
	h.ServeHTTP(rangeRR, rangeReq)
	if rangeRR.Code != http.StatusPartialContent || rangeRR.Body.String() != "NOAA-ENC" {
		t.Fatalf("Range status=%d body=%q, want 206 NOAA-ENC", rangeRR.Code, rangeRR.Body.String())
	}
}

type failWriteResponseWriter struct {
	header http.Header
	code   int
	err    error
}

func (w *failWriteResponseWriter) Header() http.Header         { return w.header }
func (w *failWriteResponseWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *failWriteResponseWriter) Write(_ []byte) (int, error) { return 0, w.err }

// TestChartTileDisconnectSkipsErrorLog verifies client-aborted streams do not emit error logs (Sentry)
// while real server write failures still do.
func TestChartTileDisconnectSkipsErrorLog(t *testing.T) {
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if !isClientDisconnect(canceledCtx, errors.New("write")) {
		t.Fatal("expected canceled context to be treated as client disconnect")
	}
	for _, err := range []error{context.Canceled, syscall.EPIPE, syscall.ECONNRESET} {
		if !isClientDisconnect(context.Background(), err) {
			t.Fatalf("expected %v to be treated as client disconnect", err)
		}
	}
	if isClientDisconnect(context.Background(), errors.New("disk failure")) {
		t.Fatal("unexpected client disconnect for non-disconnect error")
	}

	store, err := storage.New(config.Config{StagingDir: t.TempDir()})
	if err != nil {
		t.Fatalf("storage.New: %v", err)
	}
	seedChartTile(t, store, "protomaps-new-england.pmtiles", "0123456789")

	srv := &Server{}
	srv.SetChartTiles(store, "")
	h := newChartTileTestRouter(srv)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for _, hdr := range []string{"bytes=0-4", ""} {
		req := httptest.NewRequest(http.MethodGet, "/tiles/protomaps-new-england.pmtiles", nil)
		if hdr != "" {
			req.Header.Set("Range", hdr)
		}
		h.ServeHTTP(&failWriteResponseWriter{header: make(http.Header), err: syscall.EPIPE}, req)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected no error logs on client EPIPE, got %q", buf.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/tiles/protomaps-new-england.pmtiles", nil)
	h.ServeHTTP(&failWriteResponseWriter{header: make(http.Header), err: errors.New("write boom")}, req)
	if !strings.Contains(buf.String(), "chart tiles: stream object") {
		t.Fatalf("expected error log on unexpected write failure, got %q", buf.String())
	}
}
