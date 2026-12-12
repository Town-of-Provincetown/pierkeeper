package config

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func testLoginPolicy() TestLogin {
	key := sha256.Sum256([]byte("synthetic-reviewer-code-for-unit-tests-only"))
	return TestLogin{Enabled: true, Branch: "feature/262", PlatformHost: "harbor.app", EnvironmentName: "staging", EnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", ApprovedEnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", ReviewerKeySHA256: hex.EncodeToString(key[:])}
}

func TestTestLoginDeploymentGuards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*TestLogin)
		valid  bool
	}{
		{"any feature branch", func(p *TestLogin) { p.Branch = "fix/another-branch" }, true},
		{"repository-named preview", func(p *TestLogin) { p.EnvironmentName = "harbor-master-pr-262" }, true},
		{"invalid environment identifier", func(p *TestLogin) { p.EnvironmentID = "unknown"; p.ApprovedEnvironmentID = "unknown" }, false},
		{"staging branch", func(p *TestLogin) { p.Branch = "staging" }, true},
		{"production cookies stay secure", func(p *TestLogin) {}, true},
		{"main on staging", func(p *TestLogin) { p.Branch = "main" }, false},
		{"master on staging", func(p *TestLogin) { p.Branch = "master" }, false},
		{"full master ref", func(p *TestLogin) { p.Branch = "refs/heads/master" }, false},
		{"missing branch", func(p *TestLogin) { p.Branch = "" }, false},
		{"unknown branch", func(p *TestLogin) { p.Branch = "unknown" }, false},
		{"detached head", func(p *TestLogin) { p.Branch = "HEAD" }, false},
		{"invalid ref", func(p *TestLogin) { p.Branch = "x..y" }, false},
		{"production deployment", func(p *TestLogin) { p.EnvironmentName = "production" }, false},
		{"production suffix", func(p *TestLogin) { p.EnvironmentName = "hm-production" }, false},
		{"missing deployment", func(p *TestLogin) { p.EnvironmentName = "" }, false},
		{"unknown deployment", func(p *TestLogin) { p.EnvironmentName = "unknown" }, false},
		{"missing provider identity", func(p *TestLogin) { p.EnvironmentID = "" }, false},
		{"missing approval", func(p *TestLogin) { p.ApprovedEnvironmentID = "" }, false},
		{"contradictory approval", func(p *TestLogin) { p.ApprovedEnvironmentID = "another-environment" }, false},
		{"missing reviewer key", func(p *TestLogin) { p.ReviewerKeySHA256 = "" }, false},
		{"malformed reviewer key", func(p *TestLogin) { p.ReviewerKeySHA256 = "not-a-hash" }, false},
		{"missing apex", func(p *TestLogin) { p.PlatformHost = "" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := testLoginPolicy()
			tc.change(&p)
			if got := p.Validate() == nil; got != tc.valid {
				t.Fatalf("valid=%v, want %v", got, tc.valid)
			}
			if p.Available() != tc.valid {
				t.Fatal("availability disagrees")
			}
			if (p.Grant() != "") != tc.valid {
				t.Fatal("invalid grant")
			}
		})
	}
	p := testLoginPolicy()
	p.Enabled = false
	p.Branch = "master"
	if p.Validate() != nil || p.Available() || p.Grant() != "" {
		t.Fatal("disabled must keep ordinary startup available")
	}
	cfg := Config{Environment: "production", TestLogin: testLoginPolicy()}
	if !cfg.IsProduction() || !cfg.TestLogin.Available() {
		t.Fatal("cookie security must remain independent")
	}
}

func TestTestLoginLoadAndRevocation(t *testing.T) {
	t.Setenv("TEST_LOGIN_ENABLED", "true")
	t.Setenv("RAILWAY_GIT_BRANCH", "review/262")
	t.Setenv("RAILWAY_ENVIRONMENT_NAME", "pr-262")
	t.Setenv("RAILWAY_ENVIRONMENT_ID", "d3755b84-ec66-4f9e-bbf0-a25e81d350d2")
	t.Setenv("TEST_LOGIN_ENVIRONMENT_ID", "d3755b84-ec66-4f9e-bbf0-a25e81d350d2")
	t.Setenv("TEST_LOGIN_REVIEWER_KEY_SHA256", testLoginPolicy().ReviewerKeySHA256)
	p := Load().TestLogin
	if !p.Available() {
		t.Fatal("load did not read deployment evidence")
	}
	for _, mutate := range []func(*TestLogin){func(p *TestLogin) { p.Branch = "other" }, func(p *TestLogin) { p.ReviewerKeySHA256 = testLoginPolicy().Grant() }, func(p *TestLogin) { p.EnvironmentName = "other" }} {
		changed := p
		mutate(&changed)
		if p.Grant() == changed.Grant() {
			t.Fatal("configuration change must revoke previous grants")
		}
	}
	t.Setenv("TEST_LOGIN_ENABLED", "false")
	if Load().TestLogin.Available() {
		t.Fatal("flag must opt in")
	}
}
