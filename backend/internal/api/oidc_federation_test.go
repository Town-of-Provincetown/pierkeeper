package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/go-chi/chi/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/insurance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/workloadid"
)

// memKeys is an in-memory workloadid.KeyStore.
type memKeys struct {
	mu   sync.Mutex
	keys [][]byte
}

func (m *memKeys) Publish(_ context.Context, _ string, jwk []byte, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys = append(m.keys, jwk)
	return nil
}
func (m *memKeys) Live(context.Context) ([][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]byte(nil), m.keys...), nil
}
func (m *memKeys) Prune(context.Context) error { return nil }

// fakeAnthropic does what Anthropic does with a jwt-bearer exchange: it reads the issuer's
// discovery document and JWKS over HTTP, verifies the ES256 signature and the claims, and
// only then mints an access token. A Models call must carry that token.
type fakeAnthropic struct {
	t         *testing.T
	exchanges int
	listed    int
	lastBody  map[string]any
}

const fakeAccessToken = "sk-ant-oat01-test-token"

func (f *fakeAnthropic) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		f.lastBody = body
		if body["grant_type"] != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			http.Error(w, "grant_type", http.StatusBadRequest)
			return
		}
		if !f.verify(body["assertion"].(string)) {
			http.Error(w, `{"type":"error","error":{"type":"authentication_error","message":"Authentication failed"}}`, http.StatusUnauthorized)
			return
		}
		f.exchanges++
		writeJSON(w, http.StatusOK, map[string]any{"access_token": fakeAccessToken, "token_type": "Bearer", "expires_in": 3600, "scope": "workspace:inference"})
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeAccessToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		f.listed++
		writeJSON(w, http.StatusOK, map[string]any{"data": []any{}, "has_more": false, "first_id": nil, "last_id": nil})
	})
	return mux
}

func (f *fakeAnthropic) verify(token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	var header map[string]string
	var claims map[string]any
	if json.Unmarshal(b64d(f.t, parts[0]), &header) != nil || json.Unmarshal(b64d(f.t, parts[1]), &claims) != nil {
		return false
	}
	iss, _ := claims["iss"].(string)
	// Discovery, then the JWKS it names, as Anthropic's "discovery" mode does.
	var disc map[string]any
	if !getJSON(iss+"/.well-known/openid-configuration", &disc) || disc["issuer"] != iss {
		return false
	}
	var set struct {
		Keys []map[string]string `json:"keys"`
	}
	if !getJSON(disc["jwks_uri"].(string), &set) {
		return false
	}
	now := float64(time.Now().Unix())
	if claims["sub"] != workloadid.Subject || claims["aud"] != workloadid.Audience || claims["exp"].(float64) < now || claims["iat"].(float64) > now+30 {
		return false
	}
	for _, k := range set.Keys {
		if k["kid"] != header["kid"] {
			continue
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, b64d(f.t, k["x"])...), b64d(f.t, k["y"])...))
		if err != nil {
			return false
		}
		sig := b64d(f.t, parts[2])
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		return len(sig) == 64 && ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	return false
}

func getJSON(url string, v any) bool {
	res, err := http.Get(url)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK && json.NewDecoder(res.Body).Decode(v) == nil
}

func b64d(t *testing.T, s string) []byte {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	return b
}

// TestWorkloadIdentityFederationEndToEnd: the server's issuer routes serve its discovery
// document and JWKS; the Claude SDK signs an identity token through the issuer, exchanges it,
// and calls the API with the short-lived token. No API key is involved.
func TestWorkloadIdentityFederationEndToEnd(t *testing.T) {
	keys := &memKeys{}
	// The issuer's routes, as the router mounts them.
	srv := &Server{}
	r := chi.NewRouter()
	r.Get("/oidc/.well-known/openid-configuration", srv.handleOIDCDiscovery)
	r.Get("/oidc/jwks.json", srv.handleOIDCJWKS)
	site := httptest.NewServer(r)
	defer site.Close()

	// No issuer yet: the routes say so.
	for _, path := range []string{"/oidc/jwks.json", "/oidc/.well-known/openid-configuration"} {
		if res, _ := http.Get(site.URL + path); res.StatusCode != http.StatusNotFound {
			t.Fatalf("without an issuer %s must be 404, got %d", path, res.StatusCode)
		}
	}

	issuer := workloadid.New(keys, site.URL+"/oidc")
	// The key is published at `published`; real time is then still inside its warm-up.
	published := time.Now()
	issuer.SetClock(func() time.Time { return published })
	if err := issuer.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv.SetWorkloadIssuer(issuer)

	fake := &fakeAnthropic{t: t}
	anthropic := httptest.NewServer(fake.handler())
	defer anthropic.Close()
	reader := insurance.NewFederatedClaudeReader("claude-opus-5-5", issuer.IdentityToken, option.FederationOptions{
		FederationRuleID: "fdrl_test",
		OrganizationID:   "00000000-0000-0000-0000-000000000000",
		ServiceAccountID: "svac_test",
	}, anthropic.URL)

	// Warming up: the issuer refuses to sign, so the call fails without reaching Anthropic.
	if err := reader.Warm(context.Background()); err == nil {
		t.Fatal("a call during the key's warm-up must fail")
	}
	if fake.exchanges != 0 {
		t.Fatal("no exchange may happen during the warm-up")
	}

	// Ready: move the publication back by the warm-up, so the issuer signs with real time
	// (Anthropic refuses an iat in the future). The SDK exchanges the identity token and
	// calls the API with the access token.
	issuer.SetClock(func() time.Time { return published.Add(-workloadid.Warmup) })
	if err := issuer.Rotate(context.Background()); err != nil {
		t.Fatal(err)
	}
	issuer.SetClock(time.Now)
	if err := reader.Warm(context.Background()); err != nil {
		t.Fatalf("federated call: %v", err)
	}
	if fake.exchanges != 1 || fake.listed != 1 {
		t.Fatalf("exchanges %d, model lists %d; want 1 and 1", fake.exchanges, fake.listed)
	}
	if fake.lastBody["federation_rule_id"] != "fdrl_test" || fake.lastBody["service_account_id"] != "svac_test" {
		t.Fatalf("exchange body %v", fake.lastBody)
	}

	// The access token is cached: a second call makes no second exchange.
	if err := reader.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fake.exchanges != 1 || fake.listed != 2 {
		t.Fatalf("exchanges %d, model lists %d; want 1 and 2 (token cached)", fake.exchanges, fake.listed)
	}
}

// failingKeys cannot read its keys.
type failingKeys struct{ memKeys }

func (f *failingKeys) Live(context.Context) ([][]byte, error) { return nil, context.DeadlineExceeded }

func TestOIDCJWKSReportsAStoreFailure(t *testing.T) {
	srv := &Server{}
	srv.SetWorkloadIssuer(workloadid.New(&failingKeys{}, "https://harbor.example/oidc"))
	w := httptest.NewRecorder()
	srv.handleOIDCJWKS(w, httptest.NewRequest(http.MethodGet, "/oidc/jwks.json", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", w.Code)
	}
}
