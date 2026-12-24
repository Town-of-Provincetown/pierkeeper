package main

import (
	"context"
	"database/sql"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/workloadid"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/alerts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/compliance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/documents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/errorreport"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ingest"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/insurance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/people"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/platform"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/profile"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/spatial"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/storage"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tracker"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func main() {
	cfg := config.Load()
	if err := cfg.ConfigureDemo(); err != nil {
		log.Fatal(err)
	}
	// Sentry first, so that each error after this point reaches it (internal/errorreport).
	if errorreport.Start(context.Background(), cfg.SentryDSN, cfg.AlertEnvironment, cfg.Release) {
		defer errorreport.Flush(2 * time.Second)
	}
	applyPreview(&cfg, os.Getenv("RAILWAY_ENVIRONMENT_NAME"), os.Getenv("RAILWAY_PUBLIC_DOMAIN"))
	if err := cfg.TestLogin.Validate(); err != nil {
		errorreport.Fatal("server: test login settings", "err", err)
	}
	if cfg.AppDatabaseURL == "" {
		errorreport.Fatal("server: APP_DATABASE_URL is required")
	}
	mailer, err := auth.NewMailer(cfg)
	if err != nil {
		errorreport.Fatal("server: mailer", "err", err)
	}
	ctx := context.Background()

	pool, err := pgxpool.New(ctx, cfg.AppDatabaseURL)
	if err != nil {
		errorreport.Fatal("server: db pool", "err", err)
	}
	defer pool.Close()

	// scs needs a database/sql handle; the "pgx" driver is registered by internal/db.
	sqlDB, err := sql.Open("pgx", cfg.AppDatabaseURL)
	if err != nil {
		errorreport.Fatal("server: sql open", "err", err)
	}
	defer sqlDB.Close()

	store := db.NewStore(pool)

	// Mailer: Postmark when configured; otherwise record disabled delivery without content.
	if cfg.EmailCaptureEndpoint != "" {
		log.Println("email: using local capture; message content omitted from logs")
	} else if cfg.PostmarkToken != "" {
		log.Println("email: using Postmark")
	} else {
		log.Println("email: POSTMARK_API_TOKEN unset — delivery disabled; message content omitted")
	}
	// An allowlist bounds who this deployment may email. Empty (production) wraps nothing.
	if _, restricted := mailer.(*auth.AllowlistMailer); restricted {
		log.Println("email: allowlist active; blocked message content is omitted")
	}

	// Every link that leaves the app is a base URL plus a page path. A handler passes the
	// request's base. Code with no request (a webhook, a worker) uses tenantBase.
	tenantBase := func(slug string) string { return tenancy.BaseURL(cfg.PlatformHost, slug) }
	link := func(base, path, rawToken string) string {
		return base + path + "?token=" + url.QueryEscape(rawToken)
	}

	sessions := auth.NewSessionManager(sqlDB, cfg.IsProduction() || cfg.SharedDevAdmin)
	authsvc := auth.NewService(store, mailer, link, tenantBase)
	// Two-factor sign-in (#632): every Railway deployment has its own key, or it does not start.
	twoFactorKey, err := auth.LoadTwoFactorKey(cfg.TwoFactorEncryptionKey, cfg.RailwayDeployment)
	if err != nil {
		errorreport.Fatal("server: two-factor key", "err", err)
	}
	authsvc.SetTwoFactorKey(twoFactorKey, totpIssuer(cfg.EnvironmentBanner))
	// Passkeys (#633): the RP ID is PLATFORM_HOST, so staging passkeys never work on production.
	if err := authsvc.SetPasskeys(cfg.PlatformHost, cfg.RailwayDeployment, totpIssuer(cfg.EnvironmentBanner)); err != nil {
		errorreport.Fatal("server: passkeys", "err", err)
	}
	authsvc.SetSessionInvalidator(func(subjectID uuid.UUID) error {
		return auth.InvalidateSessions(context.Background(), sessions, subjectID.String())
	})

	appsvc := applications.NewService(store, mailer, tenantBase, billing.NewService(store))
	permitsvc := permits.NewService(store)
	vesselsvc := vessels.NewService(store)
	billingsvc := billing.NewService(store)
	profilesvc := profile.NewService(store)
	platformsvc := platform.NewService(store, permitsvc, vesselsvc, profilesvc)

	// Async raster ingest: large uploads (the sonar mosaic) stream to durable staging (S3 when
	// configured, else a local dir) and are ingested in constant-memory GDAL windows by a
	// background worker. The API service stages + enqueues; the worker drains.
	// A PR review environment sets StorageDeleteDisabled above; log it.
	if cfg.StorageDeleteDisabled {
		log.Println("storage: deletes are off (PR review environment or STORAGE_DELETE_DISABLED=true)")
	}
	blob, err := storage.New(cfg)
	if err != nil {
		errorreport.Fatal("server: storage", "err", err)
	}
	if cfg.S3Bucket != "" {
		log.Printf("ingest staging: S3 bucket %q via %s", cfg.S3Bucket, cfg.S3Endpoint)
	} else {
		log.Printf("ingest staging: filesystem dir %s (set S3_BUCKET/BUCKET for object storage)", cfg.StagingDir)
	}
	vesselsvc.SetBlob(blob)
	ingestsvc := ingest.NewService(store, blob)

	// Finance: the GL registry + settings work without Stripe; configured publishable and secret keys
	// (sk_ or restricted rk_ with Accounts v2, Account Sessions, Checkout Sessions,
	// and Refunds access) enables Connect onboarding + online payments.
	var paymentProvider finance.PaymentProvider
	if cfg.StripeSecretKey != "" && cfg.StripePublishableKey != "" {
		paymentProvider = finance.NewStripeProvider(cfg.StripeSecretKey)
	}
	financesvc := finance.NewService(store, paymentProvider)
	// The invoice email offers card payment only where the municipality can actually take
	// one. Best-effort: any error reads as "no", which only ever omits a route.
	appsvc.SetCardPaymentsAvailable(func(ctx context.Context, tenantID uuid.UUID) bool {
		st, err := financesvc.Status(ctx, tenantID)
		return err == nil && st.Configured && st.CanAcceptPayments
	})
	// A payment that comes back in full emails the holder. Fires after the commit, never
	// inside it. A refund from the Stripe dashboard takes this path too (via the webhook).
	financesvc.SetRefundNotifier(appsvc.SendRefundEmail)
	financesvc.SetPurchaseNotifier(appsvc.SendPurchaseEmailForPayment)
	// A customer signed up in person gets a welcome email with a set-password link.
	appsvc.SetClaimLinker(authsvc.ClaimLink)
	// A bank payment that counted as paid and was then returned by the bank emails the
	// holder (the fee is owed again) and the harbormasters. After the commit, once.
	financesvc.SetBankFailureNotifier(appsvc.SendBankPaymentFailedEmails)
	// The vessel conversation emails: the owner (photos inline) and the active admins. After
	// the commit, best-effort.
	vesselsvc.SetChatNotifier(appsvc)
	// Fill the card (brand + last four) of card payments taken before it was recorded.
	go financesvc.BackfillPaymentCards(context.Background())

	docsvc := documents.NewService(store, blob)
	spatialsvc := spatial.NewService(store)
	spatialsvc.SetBlob(blob)
	server := api.NewServer(store, authsvc, sessions, spatialsvc, appsvc, platformsvc, permitsvc, billingsvc, vesselsvc, profilesvc, ingestsvc, docsvc, financesvc, cfg.PostmarkWebhookSecret, cfg.StripeWebhookSecret, cfg.StripeV2WebhookSecret)
	server.SetEvidence(documents.NewEvidenceService(store))
	go server.MapCatalogs().Run(context.Background())
	server.SetTestLogin(cfg.TestLogin)
	server.PreviewSignInEnabled = cfg.PreviewSignIn
	server.SharedDevAdmin = cfg.SharedDevAdmin
	if cfg.SharedDevAdmin {
		server.DeploymentSummary = cfg.DeploymentSummary(pool.Config().ConnConfig.Database, time.Now())
	}
	compliancesvc := compliance.NewService(store, blob, mailer, tenancy.BaseURL(cfg.PlatformHost, ""))
	server.SetCompliance(compliancesvc)
	trackersvc := tracker.NewService(store)
	trackersvc.SetMail(mailer, tenancy.BaseURL(cfg.PlatformHost, ""))
	trackersvc.SetBlob(blob)
	trackersvc.SetFeedbackPerHour(cfg.FeedbackPerHour)
	trackersvc.SetGitHubRepo(cfg.GitHubRepo)
	startGitHubSync := func(c tracker.GitHubClient) {
		trackersvc.SetGitHub(c)
		slog.Info("tracker: GitHub mirror on", "repo", cfg.GitHubRepo, "readOnly", cfg.GitHubPublicRead)
		if cfg.GitHubSyncDisabled {
			slog.Info("tracker: scheduled GitHub sync off")
			return
		}
		go tracker.NewGitHubRecoveryRunner(trackersvc).Run(context.Background())
	}
	if cfg.GitHubPublicRead {
		ghClient, err := tracker.NewGitHubPublicClient(cfg.GitHubRepo)
		if err != nil {
			slog.Error("tracker: GitHub repository invalid", "err", err)
		} else {
			startGitHubSync(ghClient)
		}
	} else if cfg.GitHubAppID != "" && cfg.GitHubAppInstallationID != "" && cfg.GitHubAppPrivateKey != "" {
		ghClient, err := tracker.NewGitHubAppClient(cfg.GitHubAppID, cfg.GitHubAppInstallationID, cfg.GitHubAppPrivateKey, cfg.GitHubRepo)
		if err != nil {
			slog.Error("tracker: GitHub App credentials invalid", "err", err)
		} else {
			startGitHubSync(ghClient)
		}
	} else {
		slog.Info("tracker: GitHub sync off (GITHUB_APP_* unset)")
	}
	server.SetTracker(trackersvc)
	server.SetGitHubWebhookSecret(cfg.GitHubWebhookSecret)
	server.SetPublicWaitlistsEnabled(os.Getenv("PUBLIC_WAITLIST_ENABLED") != "false")
	server.SetStripePublishableKey(cfg.StripePublishableKey)
	// Messages to customers: queued by the admin, sent by one background worker. No SMS
	// sender yet, so the text channel shows as not set up.
	messagingsvc := messaging.NewService(store, mailer, tenantBase)
	messagingsvc.SetBlob(blob)
	messagingsvc.SetClaimLinker(authsvc.ClaimLink)
	server.SetPeoplePhotos(people.NewPhotoService(store, blob))
	server.SetAuthorityLogoStorage(blob)
	server.SetAttachmentsStorage(blob)
	server.SetChartTiles(blob, cfg.ChartTilesBaseURL)
	// Certificate reading is on only with a Claude credential in the environment (the SDK
	// reads it itself). Off, the route answers 503 and the web hides the picker.
	// Preferred: workload identity federation. The server is its own OIDC issuer
	// (internal/workloadid): no API key exists, and nothing expires that a person renews.
	// The issuer always runs, so its discovery document and JWKS exist before the Claude
	// Console registers them; insurance.ChooseReader uses it once the rule's IDs are set.
	var identityToken option.IdentityTokenFunc
	warmDelay := time.Duration(0)
	issuer := workloadid.New(workloadid.NewDBKeyStore(store.Queries()), cfg.IssuerURL())
	if err := issuer.Start(context.Background()); err != nil {
		slog.Error("workloadid: the OIDC issuer did not start", "err", err)
	} else {
		server.SetWorkloadIssuer(issuer)
		identityToken = issuer.IdentityToken
		warmDelay = issuer.ReadyIn() + 5*time.Second
	}
	reader, credential := insurance.ChooseReader(cfg.AnthropicModel, insurance.Federation(cfg.ClaudeFederation), identityToken, config.ClaudeAPIKeyConfigured() && cfg.AlertEnvironment != "dev", "")
	if reader != nil {
		go func() { _ = insurance.WarmAfter(context.Background(), reader, warmDelay, credential) }()
		if credential == insurance.CredentialFederation {
			// After each new key, a fresh client exchanges once, so Anthropic learns the key
			// before a certificate read needs it.
			issuer.SetOnRotate(insurance.RewarmOnNewKey(context.Background(), cfg.AnthropicModel,
				insurance.Federation(cfg.ClaudeFederation), identityToken, workloadid.Warmup+5*time.Second, ""))
		}
		slog.Info("insurance: Claude credential", "credential", credential, "issuer", issuer.URL())
	}
	if reader != nil {
		extraction := insurance.NewService(store, docsvc, reader, cfg.AnthropicModel)
		extraction.Limits.PerDeploymentPerDay = cfg.InsuranceExtractionDailyCap
		server.SetInsuranceExtraction(extraction)
		server.SetDocumentChecker(documents.NewClaudeCheckerWithClient(reader.Client(), cfg.AnthropicModel))
		server.SetFeeSheetExtractor(permits.NewClaudeFeeSheetExtractor(reader.Client(), cfg.AnthropicModel))
		slog.Info("insurance: certificate reading on", "model", cfg.AnthropicModel, "dailyCap", cfg.InsuranceExtractionDailyCap)
	} else {
		slog.Info("insurance: certificate reading off (no Claude credential)")
	}
	server.SetMessaging(messagingsvc)
	// Production alerts: the health monitor (every 60 s, the same checks as /api/v1/health),
	// a spike of 500 responses, a spike of browser errors. ALERT_EMAILS empty ⇒ logged only.
	// The monitor cannot report the process's own crash: an external uptime monitor must
	// also watch /api/v1/health.
	alerter := alerts.New(mailer, cfg.AlertEmails, cfg.AlertEnvironment)
	if len(cfg.AlertEmails) == 0 {
		log.Println("alerts: ALERT_EMAILS unset — alerts will be logged, not emailed")
	} else {
		log.Printf("alerts: emailing %d address(es)", len(cfg.AlertEmails))
	}
	server.SetAlerter(alerter)
	go alerts.NewMonitor(alerter, func(ctx context.Context) error { return store.CheckHealth(ctx).Err() }).Run(context.Background())
	go messaging.NewWorker(messagingsvc).Run(context.Background())
	resolver := tenancy.NewPathResolver(api.NewLookup(store), time.Minute)
	handler := api.NewRouter(server, resolver, sessions, store, cfg.AllowedOrigins, cfg.EnvironmentBanner, cfg.PlatformHost)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           cfg.ProtectSite(handler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Daily permit-expiration sweep: run once on startup, then every 24h. Per-tenant inside
	// WithTenantTx (RLS). Best-effort — errors are logged, never fatal — and non-blocking so it
	// doesn't delay serving. Untested-by-design (the tested logic lives in the service).
	go func() {
		runSweep := func() {
			if err := appsvc.SweepAllTenants(context.Background(), time.Now().UTC()); err != nil {
				slog.Error("expiration sweep error", "err", err)
			}
		}
		runSweep()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			runSweep()
		}
	}()

	// Compliance reminders (#266): once on startup, then every 24h. SendReminders keys each
	// reminder (item, date, stage), so a restart or a second run the same day sends nothing new.
	// Untested-by-design here (the tested logic is in the compliance service).
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			// The automatic monitoring first (17.04(4)): its findings are on the Overview, so
			// the reminders below include them.
			if n, err := compliancesvc.RunMonitoring(context.Background()); err != nil {
				slog.Error("compliance monitoring error", "err", err)
			} else if n > 0 {
				log.Printf("compliance monitoring: %d new finding(s)", n)
			}
			if n, err := compliancesvc.SendReminders(context.Background()); err != nil {
				slog.Error("compliance reminders error", "err", err)
			} else if n > 0 {
				log.Printf("compliance reminders: %d email(s) sent", n)
			}
			<-ticker.C
		}
	}()

	// Bank-failure sweep: a returned bank payment is recorded as failed at once, but its lines
	// are put back as owed only when no other online payment is in progress on the invoice.
	// This completes the ones that were blocked. Every 10 minutes; idempotent; it emails only
	// when it changes the lines. Untested-by-design here (the tested logic is in the service).
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			financesvc.SweepBankFailures(context.Background())
			<-ticker.C
		}
	}()

	// Abandoned-purchase sweep: an online purchase nobody paid within 2 hours is voided, so
	// "Money owed" never fills with abandoned ice. Every 10 minutes; idempotent.
	// Untested-by-design here (the tested logic is in the sales service).
	salessvc := sales.NewService(store)
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			salessvc.SweepAllAbandonedPurchases(context.Background())
			<-ticker.C
		}
	}()

	// Private attachment cleanup uses tenant-scoped reservations. Never sweep published photos.
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			vesselsvc.SweepAllPhotoDrafts(context.Background())
			messagingsvc.SweepAllMooringPhotoDrafts(context.Background())
			<-ticker.C
		}
	}()

	// Daily research source freshness check (#426): off in Railway PR previews and when
	// SOURCE_CHECKER_DISABLED=true / DISABLE_SOURCE_CHECKER=true. Uses a Postgres advisory
	// lock so only one server replica runs checks at a time.
	if cfg.SourceCheckerDisabled {
		log.Println("authorityfacts: daily source checker off")
	} else {
		go authorityfacts.NewSourceChecker(store).Run(context.Background())
	}

	// Async ingest worker: drains pending ingest_jobs (per tenant), runs the windowed sonar
	// ingest, and clears the API tile cache when a new survey swaps in. An enqueue pokes it via
	// the notifier so it picks up immediately rather than waiting for the poll tick.
	worker := ingest.NewWorker(store, blob)
	worker.OnComplete(server.ClearSonarTileCache)
	ingestsvc.SetNotifier(worker.Notify)
	go worker.Run(context.Background())

	log.Printf("harbor-master listening on :%s", cfg.Port)
	errorreport.Fatal("server: stopped", "err", srv.ListenAndServe())
}

// applyPreview changes the settings of a PR review environment, which inherits staging's
// variables. It is reached on its own generated host, so that host is its platform host:
// every link and redirect names it. Its banner names the preview, and it never deletes from
// the shared bucket. It does not use staging's Claude federation rule: its signing keys are in
// its own database copy, so Anthropic refuses every exchange, and each start reported that
// refusal as an error. Certificate reading is off in a preview. In another environment
// applyPreview changes nothing.
func applyPreview(cfg *config.Config, env, publicDomain string) {
	if !previewdb.IsPreview(env) {
		return
	}
	host := previewdb.PlatformHostFor(env, publicDomain, cfg.PlatformHost)
	if host == cfg.PlatformHost {
		log.Printf("preview: RAILWAY_PUBLIC_DOMAIN %q is missing or not a host name; links keep %s", publicDomain, cfg.PlatformHost)
	}
	cfg.PlatformHost = host
	cfg.TestLogin.PlatformHost = host
	cfg.WorkloadIssuerURL = "" // staging's issuer URL is not this server's
	cfg.ClaudeFederation = config.ClaudeFederation{}
	cfg.StorageDeleteDisabled = true
	cfg.SourceCheckerDisabled = true
	cfg.GitHubSyncDisabled = true
	cfg.EnvironmentBanner = previewdb.Banner(env)
	// Everyone with the address can sign in to a preview, so it must not write to GitHub with
	// staging's key. It reads the public repository only.
	cfg.GitHubPublicRead = true
	cfg.PreviewSignIn = previewdb.OpenSignIn(env, host)
}

// totpIssuer is the name that authenticator apps show: "PierKeeper", or "PierKeeper (Staging)"
// when the deployment shows a banner, so a staging code is never mistaken for production.
func totpIssuer(banner string) string {
	if b := strings.TrimSpace(banner); b != "" {
		return "PierKeeper (" + b + ")"
	}
	return "PierKeeper"
}
