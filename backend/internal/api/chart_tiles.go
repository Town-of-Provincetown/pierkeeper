package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/go-chi/chi/v5"
	"github.com/minio/minio-go/v7"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
)

// allowedChartTileFiles maps each allowed file name to itself. The handler uses the value,
// a constant, and never the text of the request, to build a redirect or an object key.
var allowedChartTileFiles = map[string]string{
	"protomaps-new-england.pmtiles": "protomaps-new-england.pmtiles",
	"shoals-new-england.pmtiles":    "shoals-new-england.pmtiles",
	"noaa-enc-new-england.pmtiles":  "noaa-enc-new-england.pmtiles",
}

// handleChartTile serves allowed Tideline PMTiles archives from object storage with HTTP byte
// range support, or redirects to CHART_TILES_BASE_URL when configured.
func (s *Server) handleChartTile(w http.ResponseWriter, r *http.Request) {
	file, ok := allowedChartTileFiles[chi.URLParam(r, "file")]
	if !ok {
		http.NotFound(w, r)
		return
	}

	if base := strings.TrimRight(strings.TrimSpace(s.chartTilesBaseURL), "/"); base != "" {
		w.Header().Set("Cache-Control", "public, max-age=300")
		// #nosec G710 -- base is the server's own CHART_TILES_BASE_URL, and file is a constant from allowedChartTileFiles, never the request's text.
		http.Redirect(w, r, base+"/"+file, http.StatusFound)
		return
	}

	if s.storage == nil {
		http.NotFound(w, r)
		return
	}
	rs, ok := s.storage.(storage.RangeStore)
	if !ok {
		http.NotFound(w, r)
		return
	}

	key := "chart-tiles/" + file
	info, err := rs.Stat(r.Context(), key)
	if err != nil {
		if isChartTileNotFound(err) {
			http.NotFound(w, r)
			return
		}
		chartTileReadFailed(w, r, "chart tiles: stat object", err, "key", key)
		return
	}

	w.Header().Set("Content-Type", "application/vnd.pmtiles")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if info.ETag != "" {
		w.Header().Set("ETag", info.ETag)
	}

	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}

	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		start, end, valid := parseByteRange(rangeHeader, info.Size)
		if !valid {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", info.Size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		rc, err := rs.GetRange(r.Context(), key, start, end)
		if err != nil {
			if isChartTileNotFound(err) {
				http.NotFound(w, r)
				return
			}
			chartTileReadFailed(w, r, "chart tiles: read range", err, "key", key, "start", start, "end", end)
			return
		}
		defer rc.Close()

		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, info.Size))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		if _, err := io.Copy(w, rc); err != nil && !isClientDisconnect(r.Context(), err) {
			slog.ErrorContext(r.Context(), "chart tiles: stream range", "key", key, "start", start, "end", end, "err", err)
		}
		return
	}

	rc, err := s.storage.Get(r.Context(), key)
	if err != nil {
		if isChartTileNotFound(err) {
			http.NotFound(w, r)
			return
		}
		chartTileReadFailed(w, r, "chart tiles: read object", err, "key", key)
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, rc); err != nil && !isClientDisconnect(r.Context(), err) {
		slog.ErrorContext(r.Context(), "chart tiles: stream object", "key", key, "err", err)
	}
}

// chartTileReadFailed reports a failed read from object storage and answers 500. It does
// neither when the client is gone: the map cancels the requests of tiles that it does not
// need any more (a pan or a zoom), and the read then fails with "context canceled". That is
// not a fault, and nobody reads the answer.
func chartTileReadFailed(w http.ResponseWriter, r *http.Request, msg string, err error, attrs ...any) {
	if isClientDisconnect(r.Context(), err) {
		return
	}
	slog.ErrorContext(r.Context(), msg, append(attrs, "err", err)...)
	http.Error(w, "chart tile read failed", http.StatusInternalServerError)
}

func isClientDisconnect(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

func isChartTileNotFound(err error) bool {
	if errors.Is(err, fs.ErrNotExist) || os.IsNotExist(err) {
		return true
	}
	resp := minio.ToErrorResponse(err)
	return resp.Code == "NoSuchKey" || resp.Code == "NoSuchBucket" || resp.StatusCode == http.StatusNotFound
}

// parseByteRange parses one single HTTP Range header of the form bytes=<start>-<end>,
// bytes=<start>-, or bytes=-<suffix>. It rejects multi-range, malformed, and out-of-bounds values.
func parseByteRange(header string, size int64) (int64, int64, bool) {
	eq := strings.IndexByte(header, '=')
	if eq <= 0 || !strings.EqualFold(strings.TrimSpace(header[:eq]), "bytes") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(header[eq+1:])
	if spec == "" || strings.ContainsRune(spec, ',') {
		return 0, 0, false
	}
	startStr, endStr, hasDash := strings.Cut(spec, "-")
	if !hasDash {
		return 0, 0, false
	}
	startStr = strings.TrimSpace(startStr)
	endStr = strings.TrimSpace(endStr)
	if startStr == "" && endStr == "" {
		return 0, 0, false
	}

	// Suffix range: bytes=-<suffix>
	if startStr == "" {
		suffix, ok := parseNonNegativeInt64(endStr)
		if !ok || suffix <= 0 || size <= 0 {
			return 0, 0, false
		}
		if suffix >= size {
			return 0, size - 1, true
		}
		return size - suffix, size - 1, true
	}

	start, ok := parseNonNegativeInt64(startStr)
	if !ok || start >= size {
		return 0, 0, false
	}

	// Open-ended range: bytes=<start>-
	if endStr == "" {
		return start, size - 1, true
	}

	end, ok := parseNonNegativeInt64(endStr)
	if !ok || start > end {
		return 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	return start, end, true
}

func parseNonNegativeInt64(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
