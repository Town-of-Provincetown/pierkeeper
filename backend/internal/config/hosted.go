package config

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/jackc/pgx/v5/pgconn"
)

const devEnvironmentID = "d1c8b245-1e5c-463c-9fa1-c3f4bde71c8e"

// ConfigureDemo keeps the existing staging and production configuration intact.
// A misplaced demo flag or an unexpected development environment must fail before migrations.
func (c *Config) ConfigureDemo() error {
	if os.Getenv("RAILWAY_ENVIRONMENT_NAME") != "dev" {
		if os.Getenv("DEV_SHARED_ADMIN") == "true" {
			return errors.New("demo admin is only available in the isolated development environment")
		}
		return nil
	}
	if !c.RailwayDeployment || os.Getenv("RAILWAY_ENVIRONMENT_ID") != devEnvironmentID {
		return errors.New("unexpected development environment")
	}
	return c.Hosted()
}

// Hosted checks the same settings before migrations and before the server starts.
func (c *Config) Hosted() error {
	if !c.RailwayDeployment {
		return nil
	}
	site := os.Getenv("RAILWAY_ENVIRONMENT_NAME")
	shared := os.Getenv("DEV_SHARED_ADMIN") == "true"
	if shared && (site != "dev" || os.Getenv("RAILWAY_ENVIRONMENT_ID") != devEnvironmentID || c.PostmarkToken != "" || c.StripeSecretKey != "" || c.StripePublishableKey != "" || c.TestLogin.Enabled) {
		return errors.New("shared admin requires isolated Dev with mail, payments and test login off")
	}
	branch := os.Getenv("RAILWAY_GIT_BRANCH")
	host := site + ".pierkeeper.com"
	switch site {
	case "production":
		if branch != "production" || c.PlatformHost != "pierkeeper.com" || c.TestLogin.Enabled {
			return errors.New("invalid production branch, host or test login")
		}
		c.EnvironmentBanner = ""
		c.AllowedOrigins = []string{"https://" + c.PlatformHost}
		return nil
	case "staging", "dev":
		// Allow the assigned Railway address while the Dev CNAME is pending.
		// Never trust a request header or another project's generated domain.
		if site == "dev" && os.Getenv("RAILWAY_ENVIRONMENT_ID") == devEnvironmentID &&
			c.PlatformHost == "web-dev-f1fff8a3.up.railway.app" {
			host = c.PlatformHost
		}
		expectedBranch := site
		if site == "dev" {
			expectedBranch = "development"
		}
		if branch != expectedBranch || c.PlatformHost != host {
			return errors.New("Railway branch and PLATFORM_HOST must match the site")
		}
		c.AllowedOrigins = []string{"https://" + host}
		if site == "staging" {
			c.SiteAccess = map[string][]byte{}
			for _, entry := range splitCSV(os.Getenv("SITE_ACCESS_SHA256")) {
				user, digest, ok := strings.Cut(entry, ":")
				b, err := hex.DecodeString(digest)
				if !ok || user == "" || err != nil || len(b) != sha256.Size {
					return errors.New("invalid SITE_ACCESS_SHA256")
				}
				c.SiteAccess[user] = b
			}
			if len(c.SiteAccess) == 0 {
				return errors.New("SITE_ACCESS_SHA256 is required")
			}
		}
		c.EnvironmentBanner = "Staging — Release candidate · Test data"
		if site == "dev" {
			c.EnvironmentBanner = "Development — Experimental features · Test data"
			// Only the dev service may point at this private database.
			for _, dsn := range []string{os.Getenv("DATABASE_URL"), c.AppDatabaseURL} {
				db, err := pgconn.ParseConfig(dsn)
				if err != nil || db.Host != "harbor-db.railway.internal" || db.Database != "pierkeeper_dev" || len(db.Fallbacks) > 1 || (len(db.Fallbacks) == 1 && db.Fallbacks[0].Host != db.Host) {
					return errors.New("dev requires the private pierkeeper_dev database")
				}
			}
			if c.S3Bucket == "" || c.S3AccessKey == "" || c.S3SecretKey == "" || c.S3Endpoint == "" {
				return errors.New("dev requires dedicated bucket credentials")
			}
		}
	default:
		if !previewdb.IsPreview(site) {
			return errors.New("unknown Railway environment")
		}
	}
	if c.StripeSecretKey != "" || c.StripePublishableKey != "" {
		if !(strings.HasPrefix(c.StripeSecretKey, "sk_test_") || strings.HasPrefix(c.StripeSecretKey, "rk_test_")) || !strings.HasPrefix(c.StripePublishableKey, "pk_test_") {
			return errors.New("nonproduction requires a pair of Stripe test keys")
		}
	}
	if c.PostmarkToken != "" {
		if strings.TrimSpace(c.EmailAllowlist) == "" {
			return errors.New("nonproduction mail requires EMAIL_ALLOWLIST")
		}
		for _, recipient := range splitCSV(c.EmailAllowlist) {
			addr, err := mail.ParseAddress(recipient)
			if err != nil || addr.Address != recipient {
				return errors.New("list individual nonproduction email addresses")
			}
		}
	}
	if site != "staging" {
		c.GitHubAppID = ""
		c.GitHubAppPrivateKey = ""
		c.GitHubWebhookSecret = ""
		c.GitHubSyncDisabled = true
	}
	if shared {
		c.SharedDevAdmin = true
		c.EnvironmentBanner = "Development — Shared admin · Test data only"
	}
	c.ClaudeFederation = ClaudeFederation{}
	c.SourceCheckerDisabled = true
	return nil
}

// ProtectSite runs before static files, sessions and town routing. Providers
// authenticate their own POST callbacks. Health must stay reachable by Railway.
func (c Config) ProtectSite(next http.Handler) http.Handler {
	if c.SiteAccess == nil {
		if c.EnvironmentBanner != "" {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Robots-Tag", "noindex, nofollow")
				next.ServeHTTP(w, r)
			})
		}
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		w.Header().Set("Cache-Control", "private, no-store")
		path := r.URL.Path
		if r.Method == http.MethodGet && path == "/api/v1/health" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodPost {
			switch path {
			case "/api/v1/webhooks/stripe", "/api/v1/webhooks/stripe-v2", "/api/v1/webhooks/postmark", "/api/v1/webhooks/github":
				next.ServeHTTP(w, r)
				return
			}
		}
		user, key, ok := r.BasicAuth()
		sum := sha256.Sum256([]byte(key))
		if !ok || subtle.ConstantTimeCompare(sum[:], c.SiteAccess[user]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="PierKeeper review"`)
			http.Error(w, "Invitation required", http.StatusUnauthorized)
			return
		}
		r.Header.Del("Authorization")
		next.ServeHTTP(w, r)
	})
}

// DeploymentSummary never includes a connection string or a provider key.
func (c Config) DeploymentSummary(database string, started time.Time) string {
	mode := "disabled"
	if c.StripeSecretKey != "" && c.StripePublishableKey != "" {
		mode = "live"
		if strings.HasPrefix(c.StripePublishableKey, "pk_test_") {
			mode = "sandbox"
		}
	}
	return strings.Join([]string{c.AlertEnvironment, os.Getenv("RAILWAY_GIT_BRANCH"), c.Release,
		"Started " + started.UTC().Format(time.RFC3339), "Database " + database, "Stripe " + mode}, " | ")
}
