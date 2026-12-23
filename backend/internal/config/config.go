package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	SiteAccess     map[string][]byte
	DevAccessCode  string // the shared code of the dev site; empty leaves dev open
	SharedDevAdmin bool
	TestLogin      TestLogin
	// PreviewSignIn lets a visitor sign in as a demo person with no password. No variable sets
	// it: only applyPreview (cmd/server) turns it on, in a pull request preview.
	PreviewSignIn  bool
	Port           string
	AppDatabaseURL string
	PlatformHost   string
	// WorkloadIssuerURL is the URL of the server's OIDC issuer when it differs from
	// "https://<PlatformHost>/oidc". The Claude Console knows the issuer by its URL, so a
	// deployment whose platform host moved keeps the old URL here. EMPTY means the default.
	WorkloadIssuerURL string
	AllowedOrigins    []string
	Environment       string // "development" | "production"
	PostmarkToken     string
	EmailFrom         string
	// EmailCaptureEndpoint is an opt-in, development-only Postmark-compatible loopback URL.
	EmailCaptureEndpoint string
	// RailwayDeployment prevents local mail capture in staging, production, or preview deployments.
	RailwayDeployment bool
	// Shared secret guarding the Postmark open/click webhook (POST /api/v1/webhooks/postmark).
	// Set the same value as the basic-auth password on the Postmark webhook config. Empty ⇒ the
	// endpoint rejects everything (tracking ingest disabled), never accepts unauthenticated writes.
	PostmarkWebhookSecret string
	// TwoFactorEncryptionKey is a base64 32-byte key that encrypts authenticator-app secrets
	// (TWO_FACTOR_ENCRYPTION_KEY). Every Railway deployment needs its own key: the server does
	// not start without it. Staging and production never share it. EMPTY outside Railway makes
	// a random key for the process (auth.LoadTwoFactorKey).
	TwoFactorEncryptionKey string
	// EmailAllowlist bounds who this deployment may email, as a comma-separated list of
	// addresses ("dockmaster@town.example.gov") or domains ("@pierkeeper.com").
	// EMPTY means no restriction, which is production's setting. Staging sets it, because
	// that site is public and its anonymous apply form mails whatever address a visitor
	// types — without it a stranger could send mail from our sending domain.
	EmailAllowlist string
	// EnvironmentBanner names this deployment on every page (a fixed red bar). EMPTY in
	// production; set on staging so a non-technical reviewer can never mistake one for the
	// other. A value, never a branch on the environment's name.
	EnvironmentBanner string
	// AlertEmails are the addresses that get the production alerts (internal/alerts):
	// the health check failing, a spike of 500 responses, a spike of browser errors.
	// Comma-separated. EMPTY ⇒ the alerts are logged only, never emailed.
	AlertEmails []string
	// AlertEnvironment names the deployment in each alert subject. Railway sets
	// RAILWAY_ENVIRONMENT_NAME ("production", "staging"); else ENVIRONMENT.
	AlertEnvironment string

	// Stripe (finance module). StripeSecretKey may be a full secret key (sk_) or a
	// restricted key (rk_) with Accounts v2, Account Sessions, Checkout Sessions, and
	// Refunds access. StripePublishableKey initializes the browser SDKs and must
	// belong to the same platform and mode. Either key empty disables online payments
	// (the GL registry / settings / offline flows still work).
	// StripeWebhookSecret verifies POST /api/v1/webhooks/stripe signatures (whsec_…);
	// StripeV2WebhookSecret independently verifies Accounts v2 thin notifications at
	// /api/v1/webhooks/stripe-v2. Empty ⇒ that endpoint 503s; neither ever accepts
	// unauthenticated writes.
	StripePublishableKey  string
	StripeSecretKey       string
	StripeWebhookSecret   string
	StripeV2WebhookSecret string

	// Object storage for staging large async uploads (the sonar mosaic). When S3Bucket is set,
	// the app uses the S3-compatible store; otherwise it falls back to a local filesystem dir
	// (StagingDir) — handy for dev/tests and single-instance deployments with a volume.
	S3Endpoint  string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
	S3Region    string
	S3UseSSL    bool
	StagingDir  string // filesystem fallback staging dir
	// StorageDeleteDisabled makes Store.Delete a logged no-op (STORAGE_DELETE_DISABLED=true).
	// A Railway PR environment inherits staging's bucket credentials, so it reads and
	// writes staging's bucket; it must never delete an object that staging uses. Writes
	// still go through: their keys are random and unique. cmd/server also turns it on in
	// a PR environment when the variable is not set.
	StorageDeleteDisabled bool

	// ChartTilesBaseURL sets an external base URL for Tideline chart PMTiles files, such as
	// https://tiles.pierkeeper.com. When empty, the server reads chart-tiles/* from storage.
	ChartTilesBaseURL string

	// Insurance certificate reading (Claude). The SDK reads its OWN credential from the
	// environment (ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, or the Workload Identity
	// Federation variables); the config never holds the key. AnthropicModel is the model
	// id (a cheaper model is a config change). InsuranceExtractionDailyCap bounds the whole
	// deployment per day; 0 or less = no cap.
	AnthropicModel              string
	InsuranceExtractionDailyCap int
	// FeedbackPerHour is how many messages one person can send with the feedback button in one
	// hour (#25). FEEDBACK_PER_HOUR; 100 when not set.
	FeedbackPerHour int
	// ClaudeFederation is the workload identity federation setup (non-secret IDs from the
	// Claude Console). Complete ⇒ the server is its own OIDC issuer (internal/workloadid)
	// and calls Claude with short-lived tokens; no API key is used, even if one is set.
	ClaudeFederation ClaudeFederation

	// SentryDSN is the DSN of the pierkeeper-server project in Sentry. EMPTY ⇒ nothing goes
	// to Sentry (local development and the tests). Release names the build in each event:
	// Railway sets RAILWAY_GIT_COMMIT_SHA.
	SentryDSN string
	Release   string

	// GitHub mirror of the tracker (#353, #409). Empty credentials disable live GitHub sync and
	// label updates; empty GitHubWebhookSecret disables POST /api/v1/webhooks/github (503).
	// GitHubSyncDisabled turns off the 15-minute scheduled GitHub recovery runner (#409).
	// Set by GITHUB_SYNC_DISABLED=true, and in previews.
	GitHubAppID             string
	GitHubAppInstallationID string
	GitHubAppPrivateKey     string
	GitHubWebhookSecret     string
	GitHubRepo              string
	GitHubSyncDisabled      bool
	// GitHubPublicRead reads the public repository without a key. Only the dev site sets it.
	GitHubPublicRead bool

	// SourceCheckerDisabled turns off the daily research source freshness worker (#426).
	// Set by SOURCE_CHECKER_DISABLED=true or DISABLE_SOURCE_CHECKER=true, and in previews.
	SourceCheckerDisabled bool
}

func Load() Config {
	return Config{
		TestLogin:              loadTestLogin(),
		Port:                   env("PORT", "8080"),
		AppDatabaseURL:         env("APP_DATABASE_URL", ""),
		PlatformHost:           env("PLATFORM_HOST", "harbor.app"),
		WorkloadIssuerURL:      env("WORKLOAD_ISSUER_URL", ""),
		AllowedOrigins:         splitCSV(env("ALLOWED_ORIGINS", "")),
		Environment:            env("ENVIRONMENT", "development"),
		PostmarkToken:          env("POSTMARK_API_TOKEN", ""),
		EmailFrom:              env("EMAIL_FROM", "no-reply@harbor.app"),
		EmailCaptureEndpoint:   env("EMAIL_CAPTURE_ENDPOINT", ""),
		RailwayDeployment:      os.Getenv("RAILWAY_ENVIRONMENT_NAME") != "" || os.Getenv("RAILWAY_SERVICE_ID") != "",
		PostmarkWebhookSecret:  env("POSTMARK_WEBHOOK_SECRET", ""),
		TwoFactorEncryptionKey: env("TWO_FACTOR_ENCRYPTION_KEY", ""),
		EmailAllowlist:         env("EMAIL_ALLOWLIST", ""),
		EnvironmentBanner:      env("ENVIRONMENT_BANNER", ""),
		AlertEmails:            splitCSV(env("ALERT_EMAILS", "")),
		AlertEnvironment:       firstEnv("RAILWAY_ENVIRONMENT_NAME", "ENVIRONMENT"),
		StripePublishableKey:   env("STRIPE_PUBLISHABLE_KEY", ""),
		StripeSecretKey:        env("STRIPE_SECRET_KEY", ""),
		StripeWebhookSecret:    env("STRIPE_WEBHOOK_SECRET", ""),
		StripeV2WebhookSecret:  env("STRIPE_V2_WEBHOOK_SECRET", ""),

		// Accept either our own S3_* names or Railway's native bucket variables (BUCKET /
		// ENDPOINT / ACCESS_KEY_ID / SECRET_ACCESS_KEY / REGION — see the bucket's Credentials
		// tab), so connecting a Railway Storage Bucket needs no renaming. ENDPOINT is a full
		// https:// URL (parsed in internal/storage/s3.go).
		S3Endpoint:  firstEnv("S3_ENDPOINT", "ENDPOINT", "BUCKET_ENDPOINT", "AWS_ENDPOINT_URL_S3"),
		S3Bucket:    firstEnv("S3_BUCKET", "BUCKET", "BUCKET_NAME"),
		S3AccessKey: firstEnv("S3_ACCESS_KEY_ID", "ACCESS_KEY_ID", "AWS_ACCESS_KEY_ID", "BUCKET_ACCESS_KEY_ID"),
		S3SecretKey: firstEnv("S3_SECRET_ACCESS_KEY", "SECRET_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "BUCKET_SECRET_ACCESS_KEY"),
		S3Region:    s3Region(firstEnv("S3_REGION", "REGION", "AWS_REGION", "BUCKET_REGION")),
		S3UseSSL:    env("S3_USE_SSL", "true") != "false",
		StagingDir:  env("INGEST_STAGING_DIR", os.TempDir()+"/harbor-ingest"),

		StorageDeleteDisabled: env("STORAGE_DELETE_DISABLED", "") == "true",
		ChartTilesBaseURL:     env("CHART_TILES_BASE_URL", ""),

		AnthropicModel:              env("ANTHROPIC_MODEL", "claude-opus-5-5"),
		InsuranceExtractionDailyCap: envInt("INSURANCE_EXTRACTION_DAILY_CAP", 200),
		FeedbackPerHour:             envInt("FEEDBACK_PER_HOUR", 100),
		ClaudeFederation: ClaudeFederation{
			RuleID:           os.Getenv("ANTHROPIC_FEDERATION_RULE_ID"),
			OrganizationID:   os.Getenv("ANTHROPIC_ORGANIZATION_ID"),
			ServiceAccountID: os.Getenv("ANTHROPIC_SERVICE_ACCOUNT_ID"),
			WorkspaceID:      os.Getenv("ANTHROPIC_WORKSPACE_ID"),
		},
		SentryDSN:               env("SENTRY_DSN", ""),
		Release:                 firstEnv("RAILWAY_GIT_COMMIT_SHA", "RELEASE"),
		GitHubAppID:             env("GITHUB_APP_ID", ""),
		GitHubAppInstallationID: env("GITHUB_APP_INSTALLATION_ID", ""),
		GitHubAppPrivateKey:     env("GITHUB_APP_PRIVATE_KEY", ""),
		GitHubWebhookSecret:     env("GITHUB_WEBHOOK_SECRET", ""),
		GitHubRepo:              env("GITHUB_REPO", "Town-of-Provincetown/pierkeeper"),
		GitHubSyncDisabled:      env("GITHUB_SYNC_DISABLED", "") == "true",
		SourceCheckerDisabled:   env("SOURCE_CHECKER_DISABLED", "") == "true" || env("DISABLE_SOURCE_CHECKER", "") == "true",
	}
}

// s3Region normalizes the configured region: an empty or "auto" value (Railway/R2 use "auto",
// which trips SigV4 signing on some clients) falls back to the widely-accepted "us-east-1".
func s3Region(r string) string {
	if r == "" || r == "auto" {
		return "us-east-1"
	}
	return r
}

// firstEnv returns the first non-empty value among the given env var names.
func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// IsProduction reports the configured production mode.
func (c Config) IsProduction() bool { return c.Environment == "production" }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// ClaudeConfigured reports whether a Claude API credential is in the environment. It mirrors
// the SDK's own chain (an API key, an auth token, or a federation rule) without reading the
// value: the SDK resolves the credential itself when the client is built.
// ClaudeAPIKeyConfigured reports whether an API key or auth token is in the environment (the
// fallback credential; workload identity federation needs none).
func ClaudeAPIKeyConfigured() bool {
	return os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != ""
}

func ClaudeConfigured() bool {
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_FEDERATION_RULE_ID"} {
		if os.Getenv(k) != "" {
			return true
		}
	}
	return false
}

// envInt reads an integer env var; empty or not a number → def.
func envInt(k string, def int) int {
	v := os.Getenv(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

// ClaudeFederation holds the IDs of a Claude workload identity federation rule. None of them
// is a secret: the credential is the identity token the server signs itself. Its fields
// match insurance.Federation, so main converts it directly.
type ClaudeFederation struct {
	RuleID           string // fdrl_...
	OrganizationID   string // the organization UUID
	ServiceAccountID string // svac_...
	WorkspaceID      string // wrkspc_... (optional when the rule names one workspace)
}

// IssuerURL is the URL of the server's OIDC issuer: WorkloadIssuerURL without a slash at the
// end, or "https://<PlatformHost>/oidc" when it is empty.
func (c Config) IssuerURL() string {
	if u := strings.TrimRight(strings.TrimSpace(c.WorkloadIssuerURL), "/"); u != "" {
		return u
	}
	return "https://" + c.PlatformHost + "/oidc"
}
