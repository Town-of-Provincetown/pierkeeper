package api

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/alerts"
)

// clientErrorBodyLimit caps the body of POST /client-errors (16 KB). The longest valid
// report is about 5 KB, so a larger body is not a report.
const clientErrorBodyLimit = 16 << 10

// The field limits of ClientErrorReport (the same as openapi.yaml; counted in characters).
var clientErrorLimits = []struct {
	field string
	max   int
}{
	{"message", 500}, {"stack", 4000}, {"page", 300}, {"requestId", 100}, {"userAgent", 300}, {"release", 64},
}

// SetAlerter turns on alert emails: the 5xx counter (fed by logRefusals) and the
// browser-error counter (fed by ReportClientError). Nil leaves both off; the reports are
// still logged.
func (s *Server) SetAlerter(a *alerts.Alerter) {
	s.alerter = a
	if a == nil {
		s.serverErrors, s.clientErrors = nil, nil
		return
	}
	s.serverErrors = a.ServerErrors()
	s.clientErrors = a.ClientErrors()
}

// recordServerError counts one 5xx response toward the server-error alert.
// GET /api/v1/health is not counted: its 503 is the health monitor's own alert.
func (s *Server) recordServerError(r *http.Request, status int) {
	if s.serverErrors == nil || r.URL.Path == "/api/v1/health" {
		return
	}
	s.serverErrors.Record(fmt.Sprintf("req=%s %s %s -> %d", middleware.GetReqID(r.Context()), r.Method, r.URL.Path, status))
}

// limitClientErrors guards POST /client-errors: a 16 KB body cap and 30 reports per
// minute for each client address. The endpoint is public and needs no CSRF token, so
// this is what keeps it harmless.
func (s *Server) limitClientErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.clientErrLimit.Allow(clientIP(r)) {
			writeAPIError(w, http.StatusTooManyRequests, "Too many error reports from this address. Try again in a minute.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, clientErrorBodyLimit)
		next.ServeHTTP(w, r)
	})
}

// clientIP is the address of the client. middleware.RealIP (first in the chain) has
// already put the first X-Forwarded-For hop (Railway's edge sets it) into RemoteAddr.
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// ReportClientError logs one browser error and counts it toward the browser-error alert.
// It stores nothing and never logs a cookie or a header.
func (s *Server) ReportClientError(ctx context.Context, req ReportClientErrorRequestObject) (ReportClientErrorResponseObject, error) {
	if req.Body == nil {
		return ReportClientError400JSONResponse{Message: "Send a report."}, nil
	}
	b := *req.Body
	values := map[string]string{
		"message": b.Message, "page": b.Page,
		"stack": deref(b.Stack), "requestId": deref(b.RequestId), "userAgent": deref(b.UserAgent), "release": deref(b.Release),
	}
	for _, l := range clientErrorLimits {
		if n := utf8.RuneCountInString(values[l.field]); n > l.max {
			return ReportClientError400JSONResponse{
				Message: fmt.Sprintf("The %s is too long (%d characters). The limit is %d.", l.field, n, l.max),
				Field:   fieldPtr(l.field),
			}, nil
		}
	}
	message := oneLine(b.Message)
	page := oneLine(b.Page)
	if message == "" {
		return ReportClientError400JSONResponse{Message: "The message is empty.", Field: fieldPtr("message")}, nil
	}
	if page == "" {
		return ReportClientError400JSONResponse{Message: "The page is empty.", Field: fieldPtr("page")}, nil
	}
	log.Printf("client-error req=%s host=%s page=%s request=%s release=%s message=%s stack=%s",
		middleware.GetReqID(ctx), oneLine(hostFrom(ctx)), page, oneLine(values["requestId"]), oneLine(values["release"]),
		message, stackHead(values["stack"], 3))
	if s.clientErrors != nil {
		s.clientErrors.Record(alerts.Cut(message, 200) + " — page " + page)
	}
	return ReportClientError204Response{}, nil
}

// oneLine removes every control character (new lines too), so a report cannot forge a
// second log line, and trims the spaces.
func oneLine(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

// stackHead keeps the first n non-empty lines of a stack trace, joined by " | ".
func stackHead(stack string, n int) string {
	var out []string
	for line := range strings.SplitSeq(stack, "\n") {
		if line = oneLine(line); line != "" {
			out = append(out, line)
			if len(out) == n {
				break
			}
		}
	}
	return strings.Join(out, " | ")
}
