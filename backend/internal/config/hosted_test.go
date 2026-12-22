package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConfigureDemoIsolation(t *testing.T) {
	t.Setenv("RAILWAY_ENVIRONMENT_ID", devEnvironmentID)
	t.Setenv("RAILWAY_GIT_BRANCH", "development")
	for _, name := range []string{"production", "pr-22", ""} {
		t.Setenv("RAILWAY_ENVIRONMENT_NAME", name)
		c := Config{RailwayDeployment: true, PlatformHost: "dev.pierkeeper.com", EnvironmentBanner: "original"}
		t.Setenv("DEV_SHARED_ADMIN", "true")
		if c.ConfigureDemo() == nil || c.SharedDevAdmin {
			t.Fatalf("demo flag accepted on %q", name)
		}
		t.Setenv("DEV_SHARED_ADMIN", "")
		if c.ConfigureDemo() != nil || c.SharedDevAdmin || c.EnvironmentBanner != "original" || c.SiteAccess != nil {
			t.Fatalf("changed settings on %q", name)
		}
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "dev")
	t.Setenv("RAILWAY_ENVIRONMENT_ID", "other")
	c := Config{RailwayDeployment: true}
	if c.ConfigureDemo() == nil {
		t.Fatal("accepted unexpected environment ID")
	}
}

func TestStagingChecksRunAtStartup(t *testing.T) {
	sum := sha256.Sum256([]byte("test invite"))
	invite := "alex:" + hex.EncodeToString(sum[:])
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "staging")
	t.Setenv("RAILWAY_GIT_BRANCH", "staging")
	t.Setenv("SITE_ACCESS_SHA256", invite)
	federation := ClaudeFederation{RuleID: "rule"}
	base := Config{RailwayDeployment: true, PlatformHost: "staging.pierkeeper.com", GitHubAppID: "123", ClaudeFederation: federation,
		StripeSecretKey: "rk_test_a", StripePublishableKey: "pk_test_b", PostmarkToken: "mail", EmailAllowlist: "a@example.test, @example.test"}
	c := base
	if err := c.ConfigureDemo(); err != nil || len(c.SiteAccess) != 1 {
		t.Fatalf("staging: %v", err)
	}
	if c.GitHubPublicRead || c.GitHubAppID != "123" || c.ClaudeFederation != federation || c.SourceCheckerDisabled || c.GitHubSyncDisabled {
		t.Fatal("staging lost an integration")
	}
	for name, change := range map[string]func(*Config){
		"live Stripe key":      func(c *Config) { c.StripeSecretKey = "rk_live_a" },
		"no email allowlist":   func(c *Config) { c.EmailAllowlist = "" },
		"invalid domain":       func(c *Config) { c.EmailAllowlist = "@" },
		"domain without a dot": func(c *Config) { c.EmailAllowlist = "@localhost" },
		"wrong host":           func(c *Config) { c.PlatformHost = "pierkeeper.com" },
	} {
		c := base
		change(&c)
		if c.ConfigureDemo() == nil {
			t.Errorf("accepted %s", name)
		}
	}
	t.Setenv("DEV_SHARED_ADMIN", "true")
	c = base
	if c.ConfigureDemo() == nil || c.SharedDevAdmin {
		t.Error("accepted the demo administrator")
	}
	t.Setenv("DEV_SHARED_ADMIN", "")
	t.Setenv("SITE_ACCESS_SHA256", "")
	c = base
	if c.ConfigureDemo() == nil {
		t.Error("accepted staging without invitations")
	}
}

func TestHosted(t *testing.T) {
	sum := sha256.Sum256([]byte("test invite"))
	t.Setenv("SITE_ACCESS_SHA256", "alex:"+hex.EncodeToString(sum[:]))
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "dev")
	t.Setenv("RAILWAY_GIT_BRANCH", "development")
	const dsn = "postgres://u@harbor-db.railway.internal/pierkeeper_dev"
	t.Setenv("DATABASE_URL", dsn)
	base := Config{RailwayDeployment: true, PlatformHost: "dev.pierkeeper.com", AppDatabaseURL: dsn,
		S3Bucket: "dev", S3AccessKey: "a", S3SecretKey: "b", S3Endpoint: "https://storage.example.test", GitHubAppID: "123"}
	t.Run("development rejects the old branch and other environments", func(t *testing.T) {
		for _, branch := range []string{"dev", "staging", "production", ""} {
			t.Setenv("RAILWAY_GIT_BRANCH", branch)
			c := base
			if c.Hosted() == nil {
				t.Fatalf("accepted %q on dev", branch)
			}
		}
	})
	t.Run("shared admin is limited to the isolated dev deployment", func(t *testing.T) {
		t.Setenv("DEV_SHARED_ADMIN", "true")
		t.Setenv("RAILWAY_ENVIRONMENT_ID", devEnvironmentID)
		c := base
		if err := c.ConfigureDemo(); err != nil || !c.SharedDevAdmin || !strings.Contains(c.EnvironmentBanner, "Shared admin") {
			t.Fatalf("dev: %v", err)
		}
		for _, change := range []func(*Config){
			func(c *Config) { c.PostmarkToken = "mail"; c.EmailAllowlist = "a@example.test" },
			func(c *Config) { c.StripeSecretKey = "sk_test_a"; c.StripePublishableKey = "pk_test_b" },
			func(c *Config) { c.TestLogin.Enabled = true },
		} {
			c = base
			change(&c)
			if c.Hosted() == nil {
				t.Fatal("shared admin with integrations")
			}
		}
		t.Setenv("RAILWAY_ENVIRONMENT_ID", "other")
		if base.Hosted() == nil {
			t.Fatal("wrong project")
		}
		t.Setenv("RAILWAY_ENVIRONMENT_ID", devEnvironmentID)
		for _, site := range []string{"production", "staging", "pierkeeper-pr-123"} {
			t.Setenv("RAILWAY_ENVIRONMENT_NAME", site)
			if base.Hosted() == nil {
				t.Fatal(site)
			}
		}
	})
	for _, change := range []func(*Config){
		func(c *Config) { c.PlatformHost = "pierkeeper.com" },
		func(c *Config) { c.AppDatabaseURL = "postgres://u@harbor-db.railway.internal/production" },
		func(c *Config) { c.S3Bucket = "" },
		func(c *Config) { c.StripeSecretKey = "sk_live_bad"; c.StripePublishableKey = "pk_test_example" },
		func(c *Config) { c.PostmarkToken = "token"; c.EmailAllowlist = ", " },
		func(c *Config) { c.PostmarkToken = "token"; c.EmailAllowlist = "@example.test" },
	} {
		c := base
		change(&c)
		if c.Hosted() == nil {
			t.Fatal("unsafe settings accepted")
		}
	}
	t.Run("Dev requires the canonical host", func(t *testing.T) {
		c := base
		t.Setenv("RAILWAY_ENVIRONMENT_ID", devEnvironmentID)
		c.PlatformHost = "web-dev-f1fff8a3.up.railway.app"
		if c.Hosted() == nil {
			t.Fatal("accepted retired Railway host")
		}
		c = base
		t.Setenv("RAILWAY_ENVIRONMENT_ID", "another")
		if c.ConfigureDemo() == nil {
			t.Fatal("accepted another environment")
		}
		t.Setenv("RAILWAY_ENVIRONMENT_ID", "d1c8b245-1e5c-463c-9fa1-c3f4bde71c8e")
		if err := c.Hosted(); err != nil || c.AllowedOrigins[0] != "https://"+c.PlatformHost || c.SiteAccess != nil {
			t.Fatalf("Dev URL must allow anonymous access with the exact origin: %v", err)
		}
		c.PlatformHost = "another.up.railway.app"
		if c.Hosted() == nil {
			t.Fatal("accepted another host")
		}
	})
	c := base
	c.StripeSecretKey = "rk_test_example"
	c.StripePublishableKey = "pk_test_example"
	if err := c.Hosted(); err != nil {
		t.Fatal(err)
	}
	if c.GitHubAppID != "" || c.AllowedOrigins[0] != "https://dev.pierkeeper.com" || !strings.HasPrefix(c.EnvironmentBanner, "Development") {
		t.Fatal("wrong dev settings")
	}
	if !c.GitHubPublicRead || c.GitHubSyncDisabled || c.GitHubAppPrivateKey != "" || c.GitHubWebhookSecret != "" {
		t.Fatal("dev must read GitHub on a schedule and without a key")
	}
	summary := c.DeploymentSummary("pierkeeper_dev", time.Unix(0, 0))
	if !strings.Contains(summary, "sandbox") || strings.Contains(summary, "example") {
		t.Fatal("summary must only contain payment mode")
	}
	t.Setenv("DEV_ACCESS_CODE", "short")
	if dev := base; dev.Hosted() == nil {
		t.Fatal("accepted a short access code")
	}
	t.Setenv("DEV_ACCESS_CODE", testDevCode)
	if dev := base; dev.Hosted() != nil || dev.DevAccessCode != testDevCode {
		t.Fatal("dev lost its access code")
	}
	t.Setenv("DEV_ACCESS_CODE", "")
	for _, invite := range []string{"", "obsolete"} {
		t.Setenv("SITE_ACCESS_SHA256", invite)
		dev := base
		if err := dev.Hosted(); err != nil {
			t.Fatal(err)
		}
		handler := dev.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
		for _, path := range []string{"/", "/explore", "/provincetown-ma", "/tiles/protomaps-new-england.pmtiles", "/api/v1/auth/me"} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 204 || w.Header().Get("WWW-Authenticate") != "" || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
				t.Errorf("Dev blocked %s or lost noindex", path)
			}
		}
	}
	t.Setenv("SITE_ACCESS_SHA256", "alex:"+hex.EncodeToString(sum[:]))
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "staging")
	t.Setenv("RAILWAY_GIT_BRANCH", "staging")
	c = Config{RailwayDeployment: true, PlatformHost: "staging.pierkeeper.com", PostmarkToken: "example", EmailAllowlist: "alex@example.test"}
	if err := c.Hosted(); err != nil {
		t.Fatal(err)
	}
	h := c.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("leaked invite")
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		method, path, key string
		status            int
	}{
		{"GET", "/api/v1/health", "", 204}, {"POST", "/api/v1/webhooks/stripe", "", 204},
		{"GET", "/oidc/jwks.json", "", 204}, {"GET", "/oidc/.well-known/openid-configuration", "", 204}, {"GET", "/oidc/other", "", 401},
		{"GET", "/api/v1/webhooks/stripe", "", 401}, {"GET", "/provincetown", "bad", 401},
		{"GET", "/api/v1/health/", "", 401}, {"GET", "/provincetown", "test invite", 204},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.key != "" {
			r.SetBasicAuth("alex", tc.key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
			t.Errorf("%v: %d", tc, w.Code)
		}
	}
	open := c.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Error("the tracker API lost its key")
		}
		w.WriteHeader(204)
	}))
	for path, status := range map[string]int{"/api/v1/tracker/items": 204, "/api/v1/auth/me": 401, "/provincetown": 401} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer key")
		w := httptest.NewRecorder()
		open.ServeHTTP(w, r)
		if w.Code != status {
			t.Errorf("API key on %s: %d", path, w.Code)
		}
	}
	t.Setenv("SITE_ACCESS_SHA256", "")
	if c.Hosted() == nil {
		t.Fatal("missing invitations")
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "production")
	t.Setenv("RAILWAY_GIT_BRANCH", "production")
	c = Config{RailwayDeployment: true, PlatformHost: "pierkeeper.com", EnvironmentBanner: "bad"}
	if err := c.Hosted(); err != nil || c.EnvironmentBanner != "" || c.SiteAccess != nil {
		t.Fatalf("production %v", err)
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "prod")
	if c.Hosted() == nil {
		t.Fatal("unknown environment")
	}
}

func TestHostedBoundary(t *testing.T) {
	local := Config{}
	if err := local.Hosted(); err != nil {
		t.Fatal(err)
	}
	h := local.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 204 {
		t.Fatal("local gate")
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "production")
	t.Setenv("RAILWAY_GIT_BRANCH", "development")
	c := Config{RailwayDeployment: true, PlatformHost: "pierkeeper.com"}
	if c.Hosted() == nil {
		t.Fatal("production branch mismatch")
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "staging")
	t.Setenv("RAILWAY_GIT_BRANCH", "staging")
	t.Setenv("SITE_ACCESS_SHA256", "alex:short")
	c.PlatformHost = "staging.pierkeeper.com"
	if c.Hosted() == nil {
		t.Fatal("invalid invite")
	}
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "pierkeeper-pr-12")
	c.PostmarkToken = "example"
	if c.Hosted() == nil {
		t.Fatal("unrestricted preview mail")
	}
	c.PostmarkToken = ""
	if err := c.Hosted(); err != nil {
		t.Fatal(err)
	}
}
