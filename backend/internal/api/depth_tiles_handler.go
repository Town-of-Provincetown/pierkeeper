package api

import (
	"container/list"
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// tileCache is a bounded in-memory LRU of rendered tile PNGs, keyed by "tenantID|layer|z|x|y"
// (layer ∈ {"depth","sonar"} so the two raster layers coexist). It is CLEARED for a tenant
// whenever that tenant's depth OR sonar survey is ingested or deleted (so a new survey never
// serves stale tiles); within a survey's lifetime the rendered bytes are immutable, so a simple
// key without a survey version is correct.
//
// The budget is in BYTES (rendered PNGs vary in size — sonar RGBA tiles are far heavier than
// depth-colormap tiles), and eviction is least-recently-used: when the budget is exceeded the
// oldest tiles are dropped one at a time. This matters for panning a heavy layer — the previous
// flush-everything-when-full policy meant a pan past the cap nuked the whole cache, so every
// subsequent tile became a cold PostGIS re-render. LRU keeps the recently-viewed neighborhood hot.
type tileEntry struct {
	key  string
	data []byte
}

// tileEntryOverhead approximates the per-entry bookkeeping (key string + map/list node) so empty
// (204) tiles still consume budget and can't accumulate without bound.
const tileEntryOverhead = 96

type tileCache struct {
	mu       sync.Mutex
	maxBytes int
	curBytes int
	ll       *list.List               // front = most-recently-used
	entries  map[string]*list.Element // key → *list.Element wrapping *tileEntry
}

func newTileCache(maxBytes int) *tileCache {
	return &tileCache{maxBytes: maxBytes, ll: list.New(), entries: make(map[string]*list.Element)}
}

func tileKey(tenantID uuid.UUID, layer string, z, x, y int) string {
	return tenantID.String() + "|" + layer + "|" + strconv.Itoa(z) + "|" + strconv.Itoa(x) + "|" + strconv.Itoa(y)
}

func entrySize(e *tileEntry) int { return len(e.data) + len(e.key) + tileEntryOverhead }

// get returns the cached bytes (and true) for a key, marking it most-recently-used. A cached
// empty (no-content) tile is stored as a non-nil zero-length slice so 204s are memoized too.
func (c *tileCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(*tileEntry).data, true
}

func (c *tileCache) put(key string, b []byte) {
	if b == nil {
		b = []byte{} // memoize "no content" as a non-nil empty slice
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		e := el.Value.(*tileEntry)
		c.curBytes += len(b) - len(e.data)
		e.data = b
		c.ll.MoveToFront(el)
	} else {
		e := &tileEntry{key: key, data: b}
		c.entries[key] = c.ll.PushFront(e)
		c.curBytes += entrySize(e)
	}
	// Evict the least-recently-used until back under budget (always keep ≥1, the just-added one).
	for c.curBytes > c.maxBytes && c.ll.Len() > 1 {
		c.removeElement(c.ll.Back())
	}
}

func (c *tileCache) removeElement(el *list.Element) {
	e := el.Value.(*tileEntry)
	c.ll.Remove(el)
	delete(c.entries, e.key)
	c.curBytes -= entrySize(e)
}

// clearTenant drops every cached tile for a tenant. Called when its depth/sonar survey changes.
func (c *tileCache) clearTenant(tenantID uuid.UUID) {
	prefix := tenantID.String() + "|"
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.entries {
		if strings.HasPrefix(k, prefix) {
			c.removeElement(el)
		}
	}
}

// clearDepthTileCache drops a tenant's cached depth tiles; the upload/delete handlers call it
// after a successful survey mutation so the next request re-renders. (clearTenant drops ALL of the
// tenant's tiles regardless of layer — harmless, both layers re-render lazily.)
func (s *Server) clearDepthTileCache(tenantID uuid.UUID) {
	if s.tileCache != nil {
		s.tileCache.clearTenant(tenantID)
	}
}

// clearSonarTileCache drops a tenant's cached sonar tiles after a sonar-survey upload/delete.
func (s *Server) clearSonarTileCache(tenantID uuid.UUID) {
	if s.tileCache != nil {
		s.tileCache.clearTenant(tenantID)
	}
}

// ClearSonarTileCache is the exported hook the async ingest worker calls when a windowed sonar
// ingest finishes and the new survey is swapped in, so the next tile request renders fresh.
func (s *Server) ClearSonarTileCache(tenantID uuid.UUID) { s.clearSonarTileCache(tenantID) }

// handleDepthTile serves one color-by-depth XYZ PNG tile for the resolved tenant's bathymetry
// survey. PUBLIC (tenant required) and hand-mounted (binary image/png) — the generated strict
// GetDepthTile is intentionally NOT mounted. The y param may carry a ".png" suffix (MapLibre
// raster source URLs). 404 when there is no tenant; 204 when the tile is outside the survey
// coverage (or there is no survey); else 200 image/png with a 1-hour browser cache.
func (s *Server) handleDepthTile(w http.ResponseWriter, r *http.Request) {
	t, ok := tenancy.FromContext(r.Context())
	if !ok {
		http.Error(w, "no tenant", http.StatusNotFound)
		return
	}

	z, zok := atoiParam(chi.URLParam(r, "z"))
	x, xok := atoiParam(chi.URLParam(r, "x"))
	yRaw := strings.TrimSuffix(chi.URLParam(r, "y"), ".png")
	y, yok := atoiParam(yRaw)
	if !zok || !xok || !yok {
		http.Error(w, "bad tile coordinates", http.StatusBadRequest)
		return
	}

	key := tileKey(t.ID, "depth", z, x, y)
	if cached, hit := s.tileCache.get(key); hit {
		writeTile(w, cached)
		return
	}

	png, hasContent, err := s.spatial.RenderDepthTile(r.Context(), t.ID, z, x, y)
	if err != nil {
		http.Error(w, "tile render failed", http.StatusInternalServerError)
		return
	}
	if !hasContent {
		s.tileCache.put(key, nil) // memoize the 204
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.tileCache.put(key, png)
	writeTile(w, png)
}

// writeTile writes a cached/freshly-rendered tile: 204 for an empty (no-content) entry, else a
// cacheable PNG.
func writeTile(w http.ResponseWriter, png []byte) {
	// Cache empties too: an off-coverage tile is a 204, and without this the browser re-requests
	// every empty tile on each pan/zoom — for a sparse layer that's most of the tiles.
	w.Header().Set("Cache-Control", "public, max-age=3600")
	if len(png) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

// atoiParam parses a non-empty integer path param.
func atoiParam(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

// GetDepthTile satisfies the generated StrictServerInterface but is NOT mounted — the
// hand-mounted handleDepthTile wins on GET /map/depth-tiles/{z}/{x}/{y} (see router.go), since
// the strict response model can't carry an arbitrary binary body cleanly.
func (s *Server) GetDepthTile(_ context.Context, _ GetDepthTileRequestObject) (GetDepthTileResponseObject, error) {
	return GetDepthTile404Response{}, nil
}
