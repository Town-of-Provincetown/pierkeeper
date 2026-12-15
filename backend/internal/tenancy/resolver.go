package tenancy

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

// Resolver maps a request to a tenant, or (nil,nil) for platform context.
type Resolver interface {
	Resolve(ctx context.Context, r *http.Request) (*Tenant, error)
}

// ErrNoSuchMunicipality says the first path segment is not a town, and the request asked the
// API (`/<unknown>/api/...`). The middleware answers it with 404 JSON.
var ErrNoSuchMunicipality = errors.New("no such municipality")

// SlugRedirectError says the request used a prior slug alias instead of the canonical slug.
type SlugRedirectError struct {
	CanonicalSlug string
	Location      string
}

func (e *SlugRedirectError) Error() string {
	return "redirect to canonical slug " + e.CanonicalSlug
}

const (
	// maxSlugLen is the longest first segment that can be a town. A longer segment is never looked up.
	maxSlugLen = 80
	// maxCacheEntries is the most slugs the resolver keeps in its cache.
	maxCacheEntries = 4096
)

// SlugLookup abstracts the DB lookup so the resolver is unit-testable.
type SlugLookup interface {
	TenantForSlug(ctx context.Context, slug string) (*Tenant, error)
}

// PathResolver reads the town from the first path segment.
// It strips that segment, so `/provincetown/api/v1/map` routes as `/api/v1/map`.
// It is the only code that reads the slug from the URL (convention 4).
// It caches each lookup for `ttl`, including a miss, and never caches an error.
// A ttl of 0 turns the cache off.
type PathResolver struct {
	lookup SlugLookup
	ttl    time.Duration
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	tenant *Tenant
	until  time.Time
}

// NewPathResolver returns a resolver that caches each lookup for ttl.
func NewPathResolver(lookup SlugLookup, ttl time.Duration) *PathResolver {
	return &PathResolver{lookup: lookup, ttl: ttl, now: time.Now, cache: map[string]cacheEntry{}}
}

// splitFirst returns the first path segment and the rest of the path with a leading slash.
// "/provincetown/api/v1/map" → ("provincetown", "/api/v1/map"); "/provincetown" → ("provincetown", "/").
func splitFirst(path string) (first, rest string) {
	p := strings.TrimPrefix(path, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i], p[i:]
	}
	return p, "/"
}

// townShaped reports whether a path segment can be a town: not empty, not reserved, not too long, a valid slug.
func townShaped(first string) bool {
	return first != "" && len(first) <= maxSlugLen && !IsReserved(first) && slug.Valid(first)
}

// TownShaped reports whether s can be the slug of a town. platform.Create uses it, so the
// server can always resolve a new town at /<slug>.
func TownShaped(s string) bool { return townShaped(s) }

// PagePath returns the path without a leading segment that has the shape of a town.
// It does not look the segment up.
// Middleware that runs before the resolver uses it to test a page path.
// The paths `/provincetown/set-password` and `/set-password` are the same page.
func PagePath(path string) string {
	first, rest := splitFirst(path)
	if townShaped(first) {
		return rest
	}
	return path
}

// Resolve returns the town for the request and strips the town from the request path.
func (p *PathResolver) Resolve(ctx context.Context, r *http.Request) (*Tenant, error) {
	first, rest := splitFirst(r.URL.Path)
	if !townShaped(first) {
		return nil, nil // platform context
	}
	t, err := p.cached(ctx, first)
	if err != nil {
		return nil, err
	}
	if t == nil {
		if next, _ := splitFirst(rest); next == "api" {
			return nil, ErrNoSuchMunicipality
		}
		return nil, nil // an unknown page path: the SPA decides what to show
	}
	if t.Slug != first {
		return nil, &SlugRedirectError{
			CanonicalSlug: t.Slug,
			Location:      canonicalRedirectLocation(r, t.Slug),
		}
	}
	r.URL.Path = rest
	if rp := r.URL.RawPath; rp != "" {
		if strings.HasPrefix(rp, "/"+first+"/") || rp == "/"+first {
			_, r.URL.RawPath = splitFirst(rp)
		} else {
			r.URL.RawPath = "" // the slug itself was percent-encoded: let Go re-encode from Path
		}
	}
	return t, nil
}

// canonicalRedirectLocation builds the target path with the canonical slug, the escaped suffix,
// and any query string.
func canonicalRedirectLocation(r *http.Request, canonicalSlug string) string {
	trimmed := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	suffix := ""
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		suffix = trimmed[i:]
	}
	loc := "/" + canonicalSlug + suffix
	if r.URL.RawQuery != "" {
		loc += "?" + r.URL.RawQuery
	}
	return loc
}

// cached looks up a slug through the bounded cache.
func (p *PathResolver) cached(ctx context.Context, s string) (*Tenant, error) {
	if p.ttl <= 0 {
		return p.lookup.TenantForSlug(ctx, s)
	}
	now := p.now()
	p.mu.Lock()
	if e, ok := p.cache[s]; ok && now.Before(e.until) {
		p.mu.Unlock()
		return e.tenant, nil
	}
	p.mu.Unlock()
	t, err := p.lookup.TenantForSlug(ctx, s)
	if err != nil {
		return nil, err // never cache an error
	}
	p.mu.Lock()
	if len(p.cache) >= maxCacheEntries {
		for k, e := range p.cache {
			if !now.Before(e.until) {
				delete(p.cache, k)
			}
		}
	}
	if len(p.cache) < maxCacheEntries {
		p.cache[s] = cacheEntry{tenant: t, until: now.Add(p.ttl)}
	}
	p.mu.Unlock()
	return t, nil
}
