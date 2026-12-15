package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// failingRangeStore fails every read with err. With statOK, Stat succeeds and only the read of
// the bytes fails.
type failingRangeStore struct {
	nonRangeStoreStub
	err    error
	statOK bool
}

func (f failingRangeStore) Stat(context.Context, string) (storage.ObjectInfo, error) {
	if f.statOK {
		return storage.ObjectInfo{Size: 100}, nil
	}
	return storage.ObjectInfo{}, f.err
}

func (f failingRangeStore) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, f.err
}

func (f failingRangeStore) GetRange(context.Context, string, int64, int64) (io.ReadCloser, error) {
	return nil, f.err
}

// TestChartTileCanceledRequestIsNotAnError: the map cancels the request of a tile that it does
// not need any more. The read from object storage then fails with "context canceled". The
// handler must not log that at error level (an error line becomes a Sentry issue, as on
// staging on December 7, 2026). A failed read of a live request is still an error and a 500.
//
// The test replaces the slog default, so it is not parallel.
func TestChartTileCanceledRequestIsNotAnError(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	get := func(ctx context.Context, store failingRangeStore, rangeHeader string) *httptest.ResponseRecorder {
		srv := &Server{storage: store}
		req := httptest.NewRequest(http.MethodGet, "/tiles/protomaps-new-england.pmtiles", nil).WithContext(ctx)
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		w := httptest.NewRecorder()
		newChartTileTestRouter(srv).ServeHTTP(w, req)
		return w
	}
	// The three reads of the handler: the metadata, a byte range, and the whole object.
	reads := []struct {
		name, msg, rangeHeader string
		statOK                 bool
	}{
		{"stat", "chart tiles: stat object", "", false},
		{"range", "chart tiles: read range", "bytes=0-9", true},
		{"object", "chart tiles: read object", "", true},
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, rd := range reads {
		get(canceled, failingRangeStore{err: context.Canceled, statOK: rd.statOK}, rd.rangeHeader)
		if logs.Len() != 0 {
			t.Errorf("%s: a canceled request logged an error: %s", rd.name, logs.String())
		}
		logs.Reset()
	}

	for _, rd := range reads {
		w := get(context.Background(), failingRangeStore{err: errors.New("the bucket does not answer"), statOK: rd.statOK}, rd.rangeHeader)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("%s: failed read of a live request: status %d, want 500", rd.name, w.Code)
		}
		if !strings.Contains(logs.String(), rd.msg) || !strings.Contains(logs.String(), "the bucket does not answer") {
			t.Errorf("%s: failed read of a live request: no error line with the cause, got %q", rd.name, logs.String())
		}
		logs.Reset()
	}
}
