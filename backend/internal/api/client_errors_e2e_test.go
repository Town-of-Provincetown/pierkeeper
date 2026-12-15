package api_test

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/alerts"
)

// syncBuffer collects the server log while the test runs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestClientErrorReportsE2E walks POST /api/v1/client-errors: a valid report is logged
// (204, no CSRF token, no sign-in), a bad one is refused with the field (400), the 20th
// report in 10 minutes emails one alert, and the 31st request in a minute is refused (429).
func TestClientErrorReportsE2E(t *testing.T) {
	e := setupMapAPISerial(t) // serial: this test replaces the output of the log package
	const ptown = "ptown"
	const ops = "ops@harbormaster.test"
	alerter := alerts.New(e.mail, []string{ops}, "staging")
	e.srv.SetAlerter(alerter)

	logs := &syncBuffer{}
	log.SetOutput(io.MultiWriter(os.Stderr, logs))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	// A fresh client: no CSRF token, no session.
	c := e.client(t, ptown)
	c.header("Cookie", "session=secret-cookie-value")
	requests := 0
	send := func(body any) *http.Response {
		t.Helper()
		requests++
		return c.post("/api/v1/client-errors", body)
	}
	valid := func(i int) map[string]any {
		return obj("message", "TypeError: x is undefined\nsecond line", "page", "/admin/permits",
			"stack", "at A (a.js:1)\nat B (b.js:2)\nat C (c.js:3)\nat D (d.js:4)",
			"requestId", "srv-req-42", "userAgent", "Mozilla/5.0", "release", "abc123")
	}

	r := send(valid(0))
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("valid report: %d", r.StatusCode)
	}
	r.Body.Close()
	line := ""
	for l := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(l, "client-error req=") {
			line = l
		}
	}
	for _, want := range []string{"page=/admin/permits", "request=srv-req-42", "message=TypeError: x is undefined second line", "at A (a.js:1) | at B (b.js:2) | at C (c.js:3)"} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line lacks %q: %q", want, line)
		}
	}
	if strings.Contains(line, "at D") || strings.Contains(logs.String(), "secret-cookie-value") {
		t.Fatalf("the log line has more than it should: %q", line)
	}

	// A message over 500 characters: 400 with the field.
	r = send(obj("message", strings.Repeat("x", 501), "page", "/"))
	var er struct {
		Message string `json:"message"`
		Field   string `json:"field"`
	}
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("long message: %d", r.StatusCode)
	}
	decode(t, r, &er)
	if er.Field != "message" || !strings.Contains(er.Message, "500") {
		t.Fatalf("long message refusal: %+v", er)
	}
	// No page: 400 with the field.
	r = send(obj("message", "boom", "page", " "))
	decode(t, r, &er)
	if er.Field != "page" {
		t.Fatalf("empty page refusal: %+v", er)
	}
	// A body over 16 KB: 400.
	r = send(obj("message", "boom", "page", "/", "stack", strings.Repeat("y", 17<<10)))
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body: %d", r.StatusCode)
	}
	r.Body.Close()

	// 18 more valid reports: 19 in the window, no alert yet.
	for i := 1; i < 19; i++ {
		r := send(valid(i))
		if r.StatusCode != http.StatusNoContent {
			t.Fatalf("report %d: %d", i, r.StatusCode)
		}
		r.Body.Close()
	}
	alerter.Wait()
	if n := len(e.mail.to(ops)); n != 0 {
		t.Fatalf("alerted after 19 reports: %d emails", n)
	}
	// The 20th and 21st: exactly one alert email.
	for i := 19; i < 21; i++ {
		r := send(valid(i))
		if r.StatusCode != http.StatusNoContent {
			t.Fatalf("report %d: %d", i, r.StatusCode)
		}
		r.Body.Close()
	}
	alerter.Wait()
	got := e.mail.to(ops)
	if len(got) != 1 {
		t.Fatalf("alert emails after 21 reports = %d, want 1", len(got))
	}
	if got[0].Subject != "PierKeeper staging: 20 browser errors in 10 minutes" {
		t.Fatalf("subject = %q", got[0].Subject)
	}
	if !strings.Contains(got[0].TextBody, "TypeError: x is undefined second line — page /admin/permits") {
		t.Fatalf("body lacks the message and page:\n%s", got[0].TextBody)
	}

	// The limit is 30 requests a minute for each client address; refused ones count too.
	for requests < 30 {
		r := send(valid(requests))
		if r.StatusCode != http.StatusNoContent {
			t.Fatalf("request %d: %d", requests, r.StatusCode)
		}
		r.Body.Close()
	}
	r = send(valid(31))
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("request 31: %d, want 429", r.StatusCode)
	}
	decode(t, r, &er)
	if !strings.Contains(er.Message, "Too many") {
		t.Fatalf("429 body: %+v", er)
	}
	alerter.Wait()
	if n := len(e.mail.to(ops)); n != 1 {
		t.Fatalf("alert emails at the end = %d, want 1 (one per hour)", n)
	}

	// Another client address has its own limit, and the apex (no municipality) accepts a
	// report too. middleware.RealIP takes the address from X-Forwarded-For.
	apex := e.client(t, "")
	apex.header("X-Forwarded-For", "203.0.113.9")
	r = apex.post("/api/v1/client-errors", obj("message", "boom", "page", "/"))
	if r.StatusCode != http.StatusNoContent {
		t.Fatalf("apex report: %d", r.StatusCode)
	}
	r.Body.Close()
}
