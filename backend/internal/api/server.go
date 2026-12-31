package api

import (
	"context"
	"errors"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/workloadid"
	"log"
	"strings"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/alerts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/attachments"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inbox"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/incidents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/insurance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/inventory"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/mapcatalogs"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/people"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ratelimit"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/search"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

// Server implements the generated StrictServerInterface.
type Server struct {
	DeploymentSummary string
	SharedDevAdmin    bool
	// testSignInStrength is set only by export_test.go, so it is nil in every real build. The
	// API tests use it to give the seeded super user a strong password sign-in, so that tests
	// about other features do not each pass a second factor.
	testSignInStrength func(context.Context, uuid.UUID) auth.Strength
	testLogin          config.TestLogin
	// PreviewSignInEnabled serves POST /auth/preview-sign-in. Only a pull request preview sets it.
	PreviewSignInEnabled   bool
	testLoginLimit         *ratelimit.Limiter
	publicWaitlistsEnabled bool
	// issuer is the server's own OIDC issuer for Claude workload identity federation
	// (nil = no federation: /oidc answers 404).
	issuer            *workloadid.Issuer
	store             *db.Store
	auth              *auth.Service
	sessions          *scs.SessionManager
	spatial           *spatial.Service
	apps              *applications.Service
	platform          *platform.Service
	permits           *permits.Service
	feeSheetExtractor permits.FeeSheetExtractor // set by SetFeeSheetExtractor; nil = PDF/photo fee-sheet extraction is off
	billing           *billing.Service
	vessels           *vessels.Service
	profile           *profile.Service
	ingest            *ingest.Service
	documents         *documents.Service
	evidence          *documents.EvidenceService
	attachments       *attachments.Service
	incidents         *incidents.Service
	docChecker        documents.Checker    // set by SetDocumentChecker; nil = document content check is skipped
	people            *people.PhotoService // the person's profile photo (SetPeoplePhotos)
	extraction        *insurance.Service   // set by SetInsuranceExtraction; nil = certificate reading is off
	finance           *finance.Service
	inventory         *inventory.Service
	sales             *sales.Service
	feed              *feed.Service      // the live activity feed (reads; writes go through feed.Record)
	inbox             *inbox.Service     // every conversation (application + vessel threads, announcements)
	messaging         *messaging.Service // set by SetMessaging; nil = messages to customers are off
	// tileCache memoizes rendered depth-tile PNGs (per tenant|z|x|y), cleared on survey
	// ingest/delete. See depth_tiles_handler.go.
	tileCache *tileCache
	// townsCache keeps the body of GET /towns for one minute (towns_handlers.go).
	// adminTownsCache keeps the super-user GeoJSON body (GET /admin/towns/geojson).
	townsCache      *townsCache
	adminTownsCache *townsCache
	// postmarkWebhookSecret guards POST /api/v1/webhooks/postmark (basic-auth password). Empty ⇒
	// the endpoint rejects everything (tracking ingest disabled). See email_webhook_handler.go.
	postmarkWebhookSecret string
	// stripeWebhookSecret verifies POST /api/v1/webhooks/stripe signatures. Empty ⇒ the
	// endpoint rejects everything (payments not configured). See stripe_webhook_handler.go.
	stripePublishableKey string
	stripeWebhookSecret  string
	// stripeV2WebhookSecret verifies Accounts v2 thin notifications on the separate
	// /api/v1/webhooks/stripe-v2 destination.
	stripeV2WebhookSecret string
	// Alerts (SetAlerter): the 5xx counter and the browser-error counter. Nil = off.
	alerter      *alerts.Alerter
	serverErrors *alerts.Spike
	clientErrors *alerts.Spike
	// clientErrLimit allows 30 browser error reports per minute for each client address.
	clientErrLimit      *ratelimit.Limiter
	compliance          *compliance.Service     // the platform console's compliance section (#266)
	tracker             *tracker.Service        // the platform console's tracker (#301)
	authorityFacts      *authorityfacts.Service // open municipal harbor facts and research (#424, #425)
	search              *search.Service         // universal role-scoped search (#69)
	githubWebhookSecret string                  // verifies POST /api/v1/webhooks/github (#353)
	mapCatalogs         *mapcatalogs.Service    // layers of public data catalogs on the map (0185)
	storage             storage.Store
	chartTilesBaseURL   string
}

func NewServer(store *db.Store, authsvc *auth.Service, sessions *scs.SessionManager, spatialsvc *spatial.Service, appsvc *applications.Service, platformsvc *platform.Service, permitsvc *permits.Service, billingsvc *billing.Service, vesselsvc *vessels.Service, profilesvc *profile.Service, ingestsvc *ingest.Service, documentsvc *documents.Service, financesvc *finance.Service, postmarkWebhookSecret, stripeWebhookSecret string, stripeV2WebhookSecrets ...string) *Server {
	// 128 MB byte-budgeted LRU of rendered raster tiles (depth + sonar). Sized to keep a panning
	// session's neighborhood hot across zooms (heavy sonar RGBA tiles are ~tens of KB each).
	stripeV2WebhookSecret := ""
	if len(stripeV2WebhookSecrets) > 0 {
		stripeV2WebhookSecret = stripeV2WebhookSecrets[0]
	}
	attSvc := attachments.NewService(store, nil)
	return &Server{publicWaitlistsEnabled: true, store: store, auth: authsvc, sessions: sessions, spatial: spatialsvc, apps: appsvc, platform: platformsvc, permits: permitsvc, billing: billingsvc, vessels: vesselsvc, profile: profilesvc, ingest: ingestsvc, documents: documentsvc, evidence: documents.NewEvidenceService(store), attachments: attSvc, incidents: incidents.NewService(store, attSvc), finance: financesvc, inventory: inventory.NewService(store), sales: sales.NewService(store), feed: feed.NewService(store), inbox: inbox.NewService(store), authorityFacts: authorityfacts.NewService(store), search: search.NewService(store), mapCatalogs: mapcatalogs.NewService(store), tileCache: newTileCache(128 << 20), townsCache: newTownsCache(time.Minute), adminTownsCache: newTownsCache(time.Minute), postmarkWebhookSecret: postmarkWebhookSecret, stripeWebhookSecret: stripeWebhookSecret, stripeV2WebhookSecret: stripeV2WebhookSecret, clientErrLimit: ratelimit.New(30, time.Minute)}
}

func (s *Server) now() time.Time {
	if s.compliance != nil {
		return s.compliance.Now()
	}
	return time.Now()
}

// Lookup adapts the store into tenancy.SlugLookup (non-tenant-scoped read).
type Lookup struct{ store *db.Store }

func NewLookup(store *db.Store) *Lookup { return &Lookup{store: store} }

// TenantForSlug is the PathResolver's lookup: a municipality by its slug, the first segment of
// its URLs. Unknown returns (nil, nil). A database error surfaces, so the middleware answers 502.
func (l *Lookup) TenantForSlug(ctx context.Context, slug string) (*tenancy.Tenant, error) {
	row, err := l.store.Queries().GetTenantBySlugOrAlias(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	feats := tenancy.ParseFeatures(row.Features)
	var logoURL *string
	if row.LogoSha256 != nil && *row.LogoSha256 != "" {
		u := authorityfacts.LogoPublicURL(row.Slug, *row.LogoSha256)
		logoURL = &u
	}
	return &tenancy.Tenant{
		ID:                  row.ID,
		Slug:                row.Slug,
		Name:                row.Name,
		PrimaryColor:        row.PrimaryColor,
		LogoURL:             logoURL,
		Tier:                row.Tier,
		TransactionFeeCents: row.TransactionFeeCents,
		Features:            &feats,
	}, nil
}

// The linker sets this value when the image builds. A runtime variable can change on redeploy.
var buildRevision string

// GetHealth reports whether the app can actually serve, not merely whether the process
// is running. It used to return a hardcoded "ok", which let a total PostGIS outage look
// green for hours: /health answered 200 while every map, permit and application read
// failed with `could not access file "$libdir/postgis-3"`. A check that touches nothing
// verifies nothing.
//
// The checks live in db.Store.CheckHealth, which the alert monitor (internal/alerts) also
// runs every minute, so the endpoint and the alerts can never disagree.
func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	return healthResponse(s.store.CheckHealth(ctx), buildRevision), nil
}

func healthResponse(h db.HealthCheck, revision string) GetHealthResponseObject {
	body := Health{Status: "ok", Database: &h.DatabaseOK, Postgis: &h.PostGISOK}
	if !h.OK() {
		body.Status = "degraded"
		body.Detail = &h.Detail
		log.Printf("health: degraded — %s", h.Detail)
		// 503 so uptime monitoring and Railway see the outage instead of a green tick.
		return GetHealth503JSONResponse{
			Body:    body,
			Headers: GetHealth503ResponseHeaders{XPierKeeperRevision: strPtrIfSet(revision)},
		}
	}
	return GetHealth200JSONResponse{
		Body:    body,
		Headers: GetHealth200ResponseHeaders{XPierKeeperRevision: strPtrIfSet(revision)},
	}
}

func approvedTenantLogoURL(raw *string) *string {
	if raw == nil {
		return nil
	}
	v := strings.TrimSpace(*raw)
	if strings.HasPrefix(v, "/api/v1/authorities/") || strings.HasPrefix(v, "/api/v1/towns/") {
		return &v
	}
	return nil
}

func (s *Server) GetTenant(ctx context.Context, _ GetTenantRequestObject) (GetTenantResponseObject, error) {
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return GetTenant404Response{}, nil
	}
	logoURL := approvedTenantLogoURL(t.LogoURL)
	if s.store != nil {
		sha, err := s.store.Queries().GetApprovedLogoShaByTenantID(ctx, t.ID)
		switch {
		case err == nil && sha != "":
			u := authorityfacts.LogoPublicURL(t.Slug, sha)
			logoURL = &u
		case errors.Is(err, pgx.ErrNoRows):
			logoURL = nil
		case err != nil:
			return nil, err
		}
	}
	tier := authorityTierToAPI(t.Tier)
	feeCents := t.TransactionFeeCents
	feats := authorityFeaturesToAPI(t.EffectiveFeatures())
	return GetTenant200JSONResponse{
		Slug: t.Slug,
		Name: t.Name,
		Theme: Theme{
			PrimaryColor: t.PrimaryColor,
			LogoUrl:      logoURL,
		},
		Tier:                &tier,
		TransactionFeeCents: &feeCents,
		Features:            &feats,
	}, nil
}

// SetStripePublishableKey configures browser SDK initialization at runtime.
func (s *Server) SetStripePublishableKey(key string) { s.stripePublishableKey = key }

// SetMessaging turns on messages to customers (the admin Messages page and the resident inbox).
func (s *Server) SetMessaging(m *messaging.Service) { s.messaging = m }

// SetInsuranceExtraction turns on certificate reading (POST /insurance-policies/extract) and
// Me.features.insuranceExtraction. Nil keeps it off: the route answers 503.
func (s *Server) SetInsuranceExtraction(svc *insurance.Service) { s.extraction = svc }

// SetDocumentChecker configures AI document readability and field-match checking (nil = skipped cleanly).
func (s *Server) SetDocumentChecker(c documents.Checker) { s.docChecker = c }

// SetEvidence configures the typed evidence service.
func (s *Server) SetEvidence(e *documents.EvidenceService) { s.evidence = e }

// SetEvidenceServicerChecker configures the Mooring Servicer assignment checker (#44 seam)
// on the server's typed evidence service.
func (s *Server) SetEvidenceServicerChecker(c documents.ServicerAssignmentChecker) {
	if s.evidence != nil {
		s.evidence.SetServicerChecker(c)
	}
}

// SetFeeSheetExtractor configures AI extraction for PDF and photo fee sheets (nil = CSV/XLSX only).
func (s *Server) SetFeeSheetExtractor(e permits.FeeSheetExtractor) { s.feeSheetExtractor = e }

// SetWorkloadIssuer serves the issuer's discovery document and JWKS under /oidc.
func (s *Server) SetWorkloadIssuer(i *workloadid.Issuer) { s.issuer = i }

// SetPeoplePhotos gives the server the profile-photo service (nil = the photo routes refuse).
func (s *Server) SetPeoplePhotos(p *people.PhotoService) { s.people = p }

// SetGitHubWebhookSecret sets the shared secret for POST /api/v1/webhooks/github (#353).
func (s *Server) SetGitHubWebhookSecret(secret string) { s.githubWebhookSecret = secret }

// SetChartTiles configures the object store and optional external base URL for /tiles/{file}.
func (s *Server) SetChartTiles(store storage.Store, baseURL string) {
	s.storage = store
	s.chartTilesBaseURL = strings.TrimSpace(baseURL)
	if s.authorityFacts != nil && store != nil {
		s.authorityFacts.SetBlob(store)
	}
	if s.spatial != nil && store != nil {
		s.spatial.SetBlob(store)
	}
	if s.attachments != nil && store != nil {
		s.attachments.SetBlob(store)
	}
}

// SetAttachmentsStorage configures the object store used for general attachments.
func (s *Server) SetAttachmentsStorage(store storage.Store) {
	if s.attachments != nil {
		s.attachments.SetBlob(store)
	}
}

// SetAuthorityLogoStorage configures the object store used for Authority logos.
func (s *Server) SetAuthorityLogoStorage(store storage.Store) {
	if s.authorityFacts != nil {
		s.authorityFacts.SetBlob(store)
	}
	if s.spatial != nil && store != nil {
		s.spatial.SetBlob(store)
	}
}
