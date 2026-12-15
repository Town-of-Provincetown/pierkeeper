package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/getsentry/sentry-go"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/errorreport"
)

// sentryIssues turns Sentry on with a mock transport and makes the default logger send to
// it. It returns a function that counts the issues sent so far.
func sentryIssues(t *testing.T) func() []*sentry.Event {
	t.Helper()
	tr := &sentry.MockTransport{}
	if _, err := errorreport.Init(errorreport.Options{DSN: "https://public@example.invalid/1", Transport: tr}); err != nil {
		t.Fatal(err)
	}
	prev := slog.Default()
	slog.SetDefault(slog.New(errorreport.NewHandler(context.Background(), slog.NewTextHandler(&bytes.Buffer{}, nil), true)))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		sentry.CurrentHub().BindClient(nil)
	})
	return func() []*sentry.Event {
		var issues []*sentry.Event
		for _, e := range tr.Events() {
			if len(e.Exception) > 0 {
				issues = append(issues, e)
			}
		}
		return issues
	}
}

func serve(h http.Handler, method, path string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Code
}

// A handler that answers 500 without a log line still makes one Sentry issue.
func TestServerErrorWithoutALogLineIsAnIssue(t *testing.T) {
	issues := sentryIssues(t)
	h := logRefusals(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "tile render failed", http.StatusInternalServerError)
	}))
	if code := serve(h, http.MethodGet, "/api/v1/depth/1/2/3.png"); code != 500 {
		t.Fatalf("status = %d", code)
	}
	got := issues()
	if len(got) != 1 || got[0].Message != "api: server error without a logged cause" {
		t.Fatalf("issues = %d %+v", len(got), got)
	}
	if got[0].Contexts["log"]["path"] != "/api/v1/depth/1/2/3.png" || got[0].Contexts["log"]["status"] != "500" {
		t.Fatalf("log context = %v", got[0].Contexts["log"])
	}
}

// A handler that logged its cause makes one issue, not two.
func TestServerErrorWithALoggedCauseIsOneIssue(t *testing.T) {
	issues := sentryIssues(t)
	h := logRefusals(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slog.ErrorContext(r.Context(), "stripe webhook: record failed", "err", errors.New("db down"))
		http.Error(w, "record failed", http.StatusInternalServerError)
	}))
	serve(h, http.MethodPost, "/api/v1/webhooks/stripe")
	got := issues()
	if len(got) != 1 || got[0].Message != "stripe webhook: record failed" {
		t.Fatalf("issues = %d %+v", len(got), got)
	}
}

// A refusal (4xx) and the health check's 503 make no issue.
func TestRefusalsAndHealthMakeNoIssue(t *testing.T) {
	issues := sentryIssues(t)
	status := http.StatusConflict
	h := logRefusals(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	serve(h, http.MethodPost, "/api/v1/permits")
	status = http.StatusServiceUnavailable
	serve(h, http.MethodGet, "/api/v1/health")
	serve(h, http.MethodGet, "/provincetown/api/v1/health")
	if n := len(issues()); n != 0 {
		t.Fatalf("got %d issues, want 0", n)
	}
}

// The issue's title is the log message and its last frame is the code that logged, not the
// logging path (slog, errorreport, the SDK): Sentry groups issues by that frame.
func TestIssueTitleAndLastFrameAreTheCaller(t *testing.T) {
	issues := sentryIssues(t)
	slog.ErrorContext(context.Background(), "stripe webhook: record event", "err", errors.New("db down"))
	got := issues()
	if len(got) != 1 {
		t.Fatalf("got %d issues, want 1", len(got))
	}
	x := got[0].Exception[0]
	if len(got[0].Exception) != 1 || x.Type != "stripe webhook: record event" || x.Value != "db down" {
		t.Fatalf("exception = %+v", got[0].Exception)
	}
	frames := x.Stacktrace.Frames
	last := frames[len(frames)-1]
	if last.Function != "TestIssueTitleAndLastFrameAreTheCaller" || !strings.HasSuffix(last.Module, "/internal/api") {
		t.Fatalf("last frame = %s.%s, want this test", last.Module, last.Function)
	}
	for _, f := range frames {
		if f.Module == "log/slog" || strings.HasSuffix(f.Module, "/internal/errorreport") {
			t.Fatalf("a logging frame is in the stack: %s.%s", f.Module, f.Function)
		}
	}
}

// The client closed the request (the person left the page): the query stopped with
// "context canceled". That is no Sentry issue and no 5xx. Any other handler error, and a
// canceled error while the request itself is still live, stay a 500 issue.
func TestHandlerErrorOfAClosedRequestIsNoIssue(t *testing.T) {
	issues := sentryIssues(t)
	failWith := func(err error, cancelRequest bool) int {
		h := logRefusals(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cancelRequest {
				ctx, cancel := context.WithCancel(r.Context())
				cancel()
				r = r.WithContext(ctx)
			}
			handlerError(w, r, err)
		}))
		return serve(h, http.MethodGet, "/api/v1/admin/tracker/items/315/timeline")
	}

	if code := failWith(fmt.Errorf("timeline: %w", context.Canceled), true); code != statusClientClosedRequest {
		t.Fatalf("closed request: status = %d, want %d", code, statusClientClosedRequest)
	}
	if got := issues(); len(got) != 0 {
		t.Fatalf("closed request: issues = %d %+v", len(got), got)
	}

	if code := failWith(context.Canceled, false); code != http.StatusInternalServerError {
		t.Fatalf("canceled inside a live request: status = %d", code)
	}
	if code := failWith(errors.New("db down"), true); code != http.StatusInternalServerError {
		t.Fatalf("other error: status = %d", code)
	}
	got := issues()
	if len(got) != 2 || got[0].Message != "api: handler error" || got[1].Message != "api: handler error" {
		t.Fatalf("issues = %d %+v", len(got), got)
	}
}

// The client closed the connection while the server wrote the answer, for example a survey
// layer that the map stopped loading. The write fails with "broken pipe" or "connection
// reset by peer", and the request context can still be live. That is no Sentry issue and
// no 5xx either.
func TestHandlerErrorOfAClosedConnectionIsNoIssue(t *testing.T) {
	issues := sentryIssues(t)
	for _, errno := range []syscall.Errno{syscall.EPIPE, syscall.ECONNRESET} {
		err := fmt.Errorf("survey layer: %w", &net.OpError{Op: "write", Net: "tcp",
			Err: os.NewSyscallError("write", errno)})
		h := logRefusals(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlerError(w, r, err)
		}))
		if code := serve(h, http.MethodGet, "/api/v1/admin/survey/layer"); code != statusClientClosedRequest {
			t.Fatalf("%v: status = %d, want %d", errno, code, statusClientClosedRequest)
		}
	}
	if got := issues(); len(got) != 0 {
		t.Fatalf("closed connection: issues = %d %+v", len(got), got)
	}
}
