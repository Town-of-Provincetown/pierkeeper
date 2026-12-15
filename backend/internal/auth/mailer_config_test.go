package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
)

func TestConfiguredMailerCapturesSyntheticMail(t *testing.T) {
	type captured struct {
		path, credential string
		body             map[string]any
	}
	requests := make(chan captured, 1)
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		requests <- captured{path: r.URL.Path, credential: r.Header.Get("X-Postmark-Server-Token"), body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ErrorCode":0,"MessageID":"synthetic-capture-id"}`))
	}))
	defer capture.Close()
	m, err := NewMailer(config.Config{Environment: "development", EmailFrom: "synthetic-sender@example.test", EmailCaptureEndpoint: capture.URL + "/email"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Send(context.Background(), Email{To: "synthetic-recipient@example.test", Subject: "Synthetic verification", TextBody: "https://town.example/verify-email?token=synthetic-token"})
	if err != nil || id != "synthetic-capture-id" {
		t.Fatalf("capture result: id=%q err=%v", id, err)
	}
	got := <-requests
	if got.path != "/email" || got.credential != "" || got.body["To"] != "synthetic-recipient@example.test" || got.body["From"] != "synthetic-sender@example.test" || got.body["TextBody"] != "https://town.example/verify-email?token=synthetic-token" {
		t.Fatal("capture request was missing synthetic content or included a credential")
	}
}

func TestConfiguredMailerCaptureRefusesRedirects(t *testing.T) {
	var escaped atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped.Add(1)
		w.WriteHeader(200)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A 307 would replay the message body if the client followed the redirect.
		w.Header().Set("Location", target.URL+"/email")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	m, err := NewMailer(config.Config{Environment: "development", EmailCaptureEndpoint: redirect.URL + "/email"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(context.Background(), Email{TextBody: "synthetic-token"}); err == nil {
		t.Fatal("capture accepted a redirect")
	}
	if escaped.Load() != 0 {
		t.Fatal("capture replayed a message to a redirect target")
	}
}

func TestConfiguredMailerCaptureKeepsAllowlist(t *testing.T) {
	var reached atomic.Int32
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.WriteHeader(200)
	}))
	defer capture.Close()
	m, err := NewMailer(config.Config{Environment: "development", EmailCaptureEndpoint: capture.URL + "/email", EmailAllowlist: "approved@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Send(context.Background(), Email{To: "blocked@example.test", TextBody: "synthetic-token"}); err != nil {
		t.Fatal(err)
	}
	if reached.Load() != 0 {
		t.Fatal("capture bypassed the recipient allowlist")
	}
}

func TestConfiguredMailerPreservesDefaultsAndRejectsUnsafeCapture(t *testing.T) {
	if mailer, err := NewMailer(config.Config{Environment: "production"}); err != nil {
		t.Fatal(err)
	} else if _, ok := mailer.(LogMailer); !ok {
		t.Fatal("unconfigured mail default changed")
	}
	mailer, err := NewMailer(config.Config{Environment: "production", PostmarkToken: "synthetic-provider-credential", EmailFrom: "synthetic@example.test"})
	if err != nil {
		t.Fatal(err)
	}
	provider, ok := mailer.(*PostmarkMailer)
	if !ok || provider.Token != "synthetic-provider-credential" || provider.Endpoint != "" || provider.HTTP != nil {
		t.Fatal("production provider configuration changed")
	}
	for _, cfg := range []config.Config{
		{Environment: "production", EmailCaptureEndpoint: "http://127.0.0.1:2525/email"},
		{Environment: "development", EmailCaptureEndpoint: "http://capture.example:2525/email"},
		{Environment: "development", EmailCaptureEndpoint: "http://127.0.0.1:2525/email", PostmarkToken: "synthetic-provider-credential"},
	} {
		if mailer, err := NewMailer(cfg); err == nil || mailer != nil {
			t.Fatal("unsafe capture must fail without falling back to another mailer")
		}
	}
}
