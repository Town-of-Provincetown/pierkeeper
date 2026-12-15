package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/alerts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type memMailer struct {
	mu   sync.Mutex
	sent []auth.Email
}

func (m *memMailer) Send(_ context.Context, e auth.Email) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, e)
	return "", nil
}

// TestServerErrorsCountedInLogRefusals: every 5xx that passes logRefusals counts toward
// the server-error alert, except the health check's own 503; the 10th in 5 minutes emails.
func TestServerErrorsCountedInLogRefusals(t *testing.T) {
	m := &memMailer{}
	a := alerts.New(m, []string{"ops@example.gov"}, "production")
	a.SetLogf(func(string, ...any) {})
	s := &Server{}
	s.SetAlerter(a)

	status := http.StatusInternalServerError
	h := middleware.RequestID(logRefusals(s.recordServerError)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, status, "boom")
	})))
	hit := func(method, path string) {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, path, nil))
	}

	for range 5 {
		hit(http.MethodGet, "/api/v1/health") // not counted
	}
	status = http.StatusBadRequest
	hit(http.MethodPost, "/api/v1/applications") // a 400 is not counted
	status = http.StatusInternalServerError
	for range 9 {
		hit(http.MethodGet, "/api/v1/map")
	}
	a.Wait()
	if len(m.sent) != 0 {
		t.Fatalf("alerted after 9 server errors: %d", len(m.sent))
	}
	status = http.StatusBadGateway
	hit(http.MethodPost, "/api/v1/admin/permits/issue")
	a.Wait()
	if len(m.sent) != 1 {
		t.Fatalf("emails after 10 server errors = %d, want 1", len(m.sent))
	}
	if m.sent[0].Subject != "PierKeeper production: 10 server errors in 5 minutes" {
		t.Fatalf("subject = %q", m.sent[0].Subject)
	}
	if !strings.Contains(m.sent[0].TextBody, "POST /api/v1/admin/permits/issue -> 502") || !strings.Contains(m.sent[0].TextBody, "req=") {
		t.Fatalf("body lacks the request: %s", m.sent[0].TextBody)
	}
}

func TestOneLineAndStackHead(t *testing.T) {
	if got := oneLine(" a\nb\r\x00c\x1b[31m "); got != "a b  c [31m" {
		t.Fatalf("oneLine = %q", got)
	}
	if got := stackHead("\n x \n\ny\nz\nw", 3); got != "x | y | z" {
		t.Fatalf("stackHead = %q", got)
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "198.51.100.7:5555"
	if clientIP(r) != "198.51.100.7" {
		t.Fatal(clientIP(r))
	}
	r.RemoteAddr = "198.51.100.8" // RealIP sets it without a port
	if clientIP(r) != "198.51.100.8" {
		t.Fatal(clientIP(r))
	}
}
