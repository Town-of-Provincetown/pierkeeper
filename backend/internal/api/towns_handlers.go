package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// GET /towns: every New England town as GeoJSON, for the map of the region. The body is the
// same for every visitor. It is about 1 MB of JSON. Each process keeps the body and a gzip
// copy for up to one minute. Each replica has its own cache. A browser keeps the body for up
// to the max-age of the response. The console clears the cache on this process only, when it
// links a town, sets a website, or changes the name or color of a municipality. Another
// replica shows the change within one minute.

// townsCache holds the last body of GET /towns and its gzip copy.
type townsCache struct {
	mu   sync.Mutex
	ttl  time.Duration
	now  func() time.Time
	at   time.Time
	body []byte
	gz   []byte
}

func newTownsCache(ttl time.Duration) *townsCache {
	return &townsCache{ttl: ttl, now: time.Now}
}

// get returns the body and its gzip copy. It calls build when the cache is empty or older
// than ttl, and it does not keep a failed build. The lock makes concurrent requests wait for
// one build instead of each running the query.
func (c *townsCache) get(ctx context.Context, build func(context.Context) (string, error)) ([]byte, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.body != nil && c.now().Sub(c.at) < c.ttl {
		return c.body, c.gz, nil
	}
	s, err := build(ctx)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, nil, err
	}
	if _, err := zw.Write([]byte(s)); err != nil {
		return nil, nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}
	c.body, c.gz, c.at = []byte(s), buf.Bytes(), c.now()
	return c.body, c.gz, nil
}

// clear drops the cached body, so the next request reads the towns again.
func (c *townsCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.body, c.gz = nil, nil
}

// acceptsGzip reports whether the request's Accept-Encoding names gzip with a quality above
// zero. "gzip;q=0" means the client refuses gzip.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		return !zeroQuality(params)
	}
	return false
}

// zeroQuality reports whether the parameters of one Accept-Encoding entry hold q=0 (also
// "q=0.0" or "q=0.000").
func zeroQuality(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		v = strings.TrimSpace(v)
		return strings.Trim(strings.TrimPrefix(v, "0."), "0") == "" && strings.HasPrefix(v, "0")
	}
	return false
}

func (s *Server) clearTownsCaches() {
	s.townsCache.clear()
	s.adminTownsCache.clear()
}

func (s *Server) serveTownsGeoJSON(w http.ResponseWriter, r *http.Request, cache *townsCache, build func(context.Context) (string, error), cacheControl string) {
	body, gz, err := cache.get(r.Context(), build)
	if err != nil {
		slog.ErrorContext(r.Context(), "api: towns geojson", "err", err)
		writeAPIError(w, http.StatusInternalServerError,
			"Something went wrong on our end. The harbormaster's team has been notified.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	// private: a session cookie can come with the response, so a shared cache must not keep it.
	h.Set("Cache-Control", cacheControl)
	h.Add("Vary", "Accept-Encoding")
	out := body
	if acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		out = gz
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

// handleTowns serves GET /towns. Public, at the root and in any town: the body does not
// depend on the town. Hand-mounted, because the generated strict server cannot send the
// cached bytes and their gzip copy.
func (s *Server) handleTowns(w http.ResponseWriter, r *http.Request) {
	s.serveTownsGeoJSON(w, r, s.townsCache, s.store.Queries().TownsFeatureCollection, "private, max-age=300")
}

// handleAdminTowns serves GET /admin/towns/geojson (super-admin only). Includes hidden towns.
func (s *Server) handleAdminTowns(w http.ResponseWriter, r *http.Request) {
	if _, ok := platformActor(r.Context()); !ok {
		writeAPIError(w, http.StatusUnauthorized, "Authentication required.")
		return
	}
	s.serveTownsGeoJSON(w, r, s.adminTownsCache, s.store.Queries().AdminTownsFeatureCollection, "private, no-store")
}

func townRef(geoid, name, state, suggestedSlug string, website *string, hidden bool, municipalitySlug *string) TownRef {
	return TownRef{
		Geoid:            geoid,
		Name:             name,
		State:            state,
		SuggestedSlug:    suggestedSlug,
		Website:          website,
		Hidden:           &hidden,
		MunicipalitySlug: municipalitySlug,
	}
}

// SearchTowns finds towns for the console's town field (super admin).
func (s *Server) SearchTowns(ctx context.Context, req SearchTownsRequestObject) (SearchTownsResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return SearchTowns401Response{}, nil
	}
	rows, err := s.platform.SearchTowns(ctx, req.Params.Q)
	if errors.Is(err, platform.ErrShortQuery) {
		return SearchTowns400JSONResponse{Message: "Type at least 2 letters of the town's name.", Field: fieldPtr("q")}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]TownRef, 0, len(rows))
	for _, r := range rows {
		out = append(out, townRef(r.Geoid, r.Name, r.State, r.SuggestedSlug, r.Website, r.Hidden, r.MunicipalitySlug))
	}
	return SearchTowns200JSONResponse(out), nil
}

// SetTownHidden hides or shows an unlinked town on the public map (super admin).
func (s *Server) SetTownHidden(ctx context.Context, req SetTownHiddenRequestObject) (SetTownHiddenResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return SetTownHidden401Response{}, nil
	}
	if req.Body == nil {
		return SetTownHidden400JSONResponse{Message: "The request has no body."}, nil
	}
	row, err := s.platform.SetTownHidden(ctx, actor, req.Geoid, req.Body.Hidden)
	switch {
	case errors.Is(err, platform.ErrInvalidGeoid):
		return SetTownHidden400JSONResponse{Message: "Invalid town id.", Field: fieldPtr("geoid")}, nil
	case errors.Is(err, platform.ErrTownNotFound):
		return SetTownHidden404JSONResponse{Message: "No town has that id.", Field: fieldPtr("geoid")}, nil
	case errors.Is(err, platform.ErrTownLinked):
		return SetTownHidden409JSONResponse{
			Message: "Remove the municipality link before hiding this town.",
			Field:   fieldPtr("hidden"),
		}, nil
	case err != nil:
		return nil, err
	}
	s.clearTownsCaches()
	return SetTownHidden200JSONResponse(townRef(row.Geoid, row.Name, row.State, row.SuggestedSlug, row.Website, row.Hidden, row.MunicipalitySlug)), nil
}

// SetTownWebsite sets or clears a town's official website on the public chart (super admin).
func (s *Server) SetTownWebsite(ctx context.Context, req SetTownWebsiteRequestObject) (SetTownWebsiteResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return SetTownWebsite401Response{}, nil
	}
	if req.Body == nil {
		return SetTownWebsite400JSONResponse{Message: "The request has no body."}, nil
	}
	row, err := s.platform.SetTownWebsite(ctx, actor, req.Geoid, req.Body.Website)
	switch {
	case errors.Is(err, platform.ErrInvalidGeoid):
		return SetTownWebsite400JSONResponse{Message: "Invalid town id.", Field: fieldPtr("geoid")}, nil
	case errors.Is(err, platform.ErrInvalidWebsite):
		return SetTownWebsite400JSONResponse{
			Message: "Enter the full address of the website, for example https://www.chatham-ma.gov.",
			Field:   fieldPtr("website"),
		}, nil
	case errors.Is(err, platform.ErrTownNotFound):
		return SetTownWebsite404JSONResponse{Message: "No town has that id.", Field: fieldPtr("geoid")}, nil
	case err != nil:
		return nil, err
	}
	s.clearTownsCaches()
	return SetTownWebsite200JSONResponse(townRef(row.Geoid, row.Name, row.State, row.SuggestedSlug, row.Website, row.Hidden, row.MunicipalitySlug)), nil
}

// ListAuthorityTowns lists every New England town with its Authority state (super admin).
func (s *Server) ListAuthorityTowns(ctx context.Context, req ListAuthorityTownsRequestObject) (ListAuthorityTownsResponseObject, error) {
	if _, ok := platformActor(ctx); !ok {
		return ListAuthorityTowns401Response{}, nil
	}
	var statusFilter *string
	if req.Params.ResearchStatus != nil {
		st := string(*req.Params.ResearchStatus)
		statusFilter = &st
	}
	rows, err := s.platform.ListAuthorityTowns(ctx, statusFilter)
	if errors.Is(err, platform.ErrInvalidResearchStatus) {
		return ListAuthorityTowns400JSONResponse{
			Message: "Choose a valid research status filter.",
			Field:   fieldPtr("researchStatus"),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]AuthorityTown, 0, len(rows))
	for _, r := range rows {
		var authorityID *openapi_types.UUID
		if r.AuthorityID.Valid {
			id := uuid.UUID(r.AuthorityID.Bytes)
			authorityID = &id
		}
		tier := Free
		feeCents := tenancy.DefaultTransactionFeeCents
		features := authorityFeaturesToAPI(tenancy.DefaultListedFeatures())
		if authorityID != nil {
			if r.AuthorityTier != nil {
				tier = authorityTierToAPI(*r.AuthorityTier)
			}
			if r.AuthorityTransactionFeeCents != nil {
				feeCents = *r.AuthorityTransactionFeeCents
			}
			features = authorityFeaturesToAPI(tenancy.ParseFeatures(r.AuthorityFeatures))
		}
		out = append(out, AuthorityTown{
			Geoid:               r.Geoid,
			Name:                r.Name,
			State:               r.State,
			SuggestedSlug:       r.SuggestedSlug,
			Coastal:             r.Coastal,
			Hidden:              r.Hidden,
			Active:              authorityID != nil,
			AuthorityId:         authorityID,
			AuthoritySlug:       r.AuthoritySlug,
			AuthorityName:       r.AuthorityName,
			PrimaryColor:        r.AuthorityPrimaryColor,
			Tier:                tier,
			TransactionFeeCents: feeCents,
			Features:            features,
			ResearchStatus:      AuthorityResearchStatus(r.ResearchStatus),
			NeedsReviewCount:    r.NeedsReviewCount,
		})
	}
	return ListAuthorityTowns200JSONResponse(out), nil
}

// ActivateAuthority creates an active Authority from a town in one click (super admin).
func (s *Server) ActivateAuthority(ctx context.Context, req ActivateAuthorityRequestObject) (ActivateAuthorityResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return ActivateAuthority401Response{}, nil
	}
	if req.Body == nil {
		return ActivateAuthority400JSONResponse{Message: "The request has no body."}, nil
	}
	var tierPtr *string
	if req.Body.Tier != nil {
		v := string(*req.Body.Tier)
		tierPtr = &v
	}
	var feePtr *int32
	if req.Body.TransactionFeeCents != nil {
		v := int32(*req.Body.TransactionFeeCents)
		feePtr = &v
	}
	t, err := s.platform.ActivateTown(ctx, actor, platform.ActivateTownParams{
		TownGeoid:           req.Body.TownGeoid,
		PrimaryColor:        req.Body.PrimaryColor,
		Tier:                tierPtr,
		TransactionFeeCents: feePtr,
		Features:            apiFeaturesToTenancy(req.Body.Features),
	})
	switch {
	case errors.Is(err, platform.ErrTownRequired):
		return ActivateAuthority400JSONResponse{
			Message: "Choose a town to activate.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case errors.Is(err, platform.ErrTownNotFound):
		return ActivateAuthority400JSONResponse{
			Message: "No town has that id. Choose a town from the list.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case errors.Is(err, platform.ErrInvalidColor):
		return ActivateAuthority400JSONResponse{
			Message: "Choose a valid hex color such as #0ea5e9.",
			Field:   fieldPtr("primaryColor"),
		}, nil
	case errors.Is(err, platform.ErrInvalidTier):
		return ActivateAuthority400JSONResponse{
			Message: "Choose a valid tier: free, standard, or custom.",
			Field:   fieldPtr("tier"),
		}, nil
	case errors.Is(err, platform.ErrInvalidTransactionFee):
		return ActivateAuthority400JSONResponse{
			Message: "Enter a transaction fee of $0.00 or more.",
			Field:   fieldPtr("transactionFeeCents"),
		}, nil
	case errors.Is(err, platform.ErrInvalidSlug):
		return ActivateAuthority400JSONResponse{
			Message: "The suggested slug for this town is reserved or invalid.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case errors.Is(err, platform.ErrTownTaken):
		return ActivateAuthority409JSONResponse{
			Message: "This town already has an active Authority.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case errors.Is(err, platform.ErrConflict):
		return ActivateAuthority409JSONResponse{
			Message: "That Authority address is already in use.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case err != nil:
		return nil, err
	}
	s.clearTownsCaches()
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return ActivateAuthority200JSONResponse(detail), nil
}

// SetTenantTown links an Authority to its town on the map and sets the town website (super admin).
// Audited by the platform service.
func (s *Server) SetTenantTown(ctx context.Context, req SetTenantTownRequestObject) (SetTenantTownResponseObject, error) {
	actor, ok := platformActor(ctx)
	if !ok {
		return SetTenantTown401Response{}, nil
	}
	if req.Body == nil {
		return SetTenantTown400JSONResponse{Message: "The request has no body."}, nil
	}
	t, err := s.platform.SetTown(ctx, actor, req.Id, platform.TownParams{TownGeoid: &req.Body.TownGeoid, Website: req.Body.Website})
	switch {
	case errors.Is(err, platform.ErrNotFound):
		return SetTenantTown404Response{}, nil
	case errors.Is(err, platform.ErrTownRequired):
		return SetTenantTown400JSONResponse{Message: "Choose a town to link.", Field: fieldPtr("townGeoid")}, nil
	case errors.Is(err, platform.ErrTownNotFound):
		return SetTenantTown400JSONResponse{Message: "No town has that id. Search for the town again.", Field: fieldPtr("townGeoid")}, nil
	case errors.Is(err, platform.ErrInvalidWebsite):
		return SetTenantTown400JSONResponse{
			Message: "Enter the full address of the website, for example https://www.provincetown-ma.gov.",
			Field:   fieldPtr("website"),
		}, nil
	case errors.Is(err, platform.ErrTownTaken):
		return SetTenantTown409JSONResponse{
			Message: "Another Authority is linked to that town.",
			Field:   fieldPtr("townGeoid"),
		}, nil
	case err != nil:
		return nil, err
	}
	// This process shows the change at the next read. Another replica shows it within one
	// minute, and a browser within the max-age.
	s.clearTownsCaches()
	detail, err := s.buildDetail(ctx, t)
	if err != nil {
		return nil, err
	}
	return SetTenantTown200JSONResponse(detail), nil
}

// GetTownPublicFacts serves GET /towns/{geoid}/facts. Public, at the root and in any town:
// returns approved, public researched facts for non-customer towns, or isCustomer=true with
// empty groups for customer Authorities.
func (s *Server) GetTownPublicFacts(ctx context.Context, req GetTownPublicFactsRequestObject) (GetTownPublicFactsResponseObject, error) {
	res, err := s.authorityFacts.GetTownPublicFacts(ctx, req.Geoid)
	if errors.Is(err, authorityfacts.ErrTownNotFound) {
		return GetTownPublicFacts404JSONResponse{Message: "No town has that id.", Field: fieldPtr("geoid")}, nil
	}
	if errors.Is(err, authorityfacts.ErrTownSheetDisabled) {
		return GetTownPublicFacts403JSONResponse{Message: "TownSheet is not enabled for this Authority.", Field: fieldPtr("townSheet")}, nil
	}
	if _, e, ok := authorityFactsRefusal(err); ok {
		return GetTownPublicFacts400JSONResponse(e), nil
	}
	if err != nil {
		return nil, err
	}

	cacheControl := "private, max-age=60"
	return GetTownPublicFacts200JSONResponse{
		Body: TownPublicFactsResponse{
			IsCustomer: res.IsCustomer,
			CheckedAt:  res.CheckedAt,
			Moorings:   publicTownFactsOut(res.Moorings),
			Slips:      publicTownFactsOut(res.Slips),
			Transient:  publicTownFactsOut(res.Transient),
			LaunchRamp: publicTownFactsOut(res.LaunchRamp),
			Office:     publicTownFactsOut(res.Office),
			Links:      publicTownFactsOut(res.Links),
		},
		Headers: GetTownPublicFacts200ResponseHeaders{
			CacheControl: &cacheControl,
		},
	}, nil
}

func publicTownFactsOut(items []authorityfacts.PublicTownFact) []TownPublicFact {
	out := make([]TownPublicFact, 0, len(items))
	for _, f := range items {
		out = append(out, TownPublicFact{
			Id:              openapi_types.UUID(f.ID),
			FieldKey:        f.FieldKey,
			Label:           f.Label,
			ValueType:       AuthorityFieldValueType(f.ValueType),
			Unit:            f.Unit,
			Value:           f.Value,
			Summary:         f.Summary,
			Qualifiers:      researchQualifiersStructOut(f.Qualifiers),
			SourceUrl:       f.SourceURL,
			LastConfirmedAt: f.LastConfirmedAt,
		})
	}
	return out
}
