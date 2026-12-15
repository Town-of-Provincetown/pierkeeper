// Package errorreport sends the server's errors to Sentry.
//
// The rule (AGENTS.md, "Every error goes to Sentry"): code reports an error with
// slog.ErrorContext(ctx, "<area>: <what failed>", "err", err). The default logger, which
// main installs with Install, writes the line to standard error as before, sends it to
// Sentry Logs, and makes a Sentry issue from each record at the Error level. A panic in a
// request reaches Sentry through the sentryhttp middleware in internal/api.
//
// Without SENTRY_DSN (local development, the tests) nothing goes to Sentry, and the logger
// only writes to standard error.
package errorreport

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
	"github.com/getsentry/sentry-go"
	sentryslog "github.com/getsentry/sentry-go/slog"
	"github.com/go-chi/chi/v5/middleware"
)

// Options configures the Sentry client. An empty DSN turns Sentry off.
type Options struct {
	DSN         string
	Environment string // "production", "staging", "preview" (see Environment)
	Tags        map[string]string
	Release     string // the commit that Railway built
	// Production samples 10 percent of the request traces. Every other environment
	// samples all of them, so that a person who checks a change sees its trace.
	Production bool
	// Transport replaces the network transport (tests only).
	Transport sentry.Transport
}

// Environment returns the Sentry environment for a Railway environment name, and the tags
// that go on each event. Every PR review environment ("harbor-master-pr-12") is "preview",
// so Sentry has one environment for all of them; the tag railway_environment names the PR.
func Environment(railwayName string) (string, map[string]string) {
	if previewdb.IsPreview(railwayName) {
		return "preview", map[string]string{"railway_environment": railwayName}
	}
	if railwayName == "" {
		return "development", nil
	}
	return railwayName, nil
}

// TracesSampleRate is the share of request traces that go to Sentry.
func (o Options) TracesSampleRate() float64 {
	if o.Production {
		return 0.1
	}
	return 1.0
}

// Init starts the Sentry client. It returns false when the DSN is empty. Call Flush
// before the process stops.
func Init(o Options) (bool, error) {
	if o.DSN == "" {
		return false, nil
	}
	err := sentry.Init(sentry.ClientOptions{
		Dsn:              o.DSN,
		Environment:      o.Environment,
		Release:          o.Release,
		EnableTracing:    true,
		TracesSampleRate: o.TracesSampleRate(),
		AttachStacktrace: true,
		// The server handles residents' personal data. Sentry gets no IP addresses,
		// cookies or request bodies.
		SendDefaultPII: false,
		// Email addresses, tokens and other personal data are removed (scrub.go).
		BeforeSend:    scrubEvent,
		BeforeSendLog: scrubLog,
		Transport:     o.Transport,
	})
	if err != nil {
		return false, fmt.Errorf("errorreport: sentry init: %w", err)
	}
	// Each request's hub is a copy of the current hub, so these tags go on every event.
	for k, v := range o.Tags {
		sentry.CurrentHub().Scope().SetTag(k, v)
	}
	return true, nil
}

// Start is what cmd/server runs first: it starts Sentry for the Railway environment and
// installs the default logger. It returns true when Sentry is on. A bad DSN is logged and
// leaves Sentry off; it never stops the server. Call Flush before the process stops.
func Start(ctx context.Context, dsn, railwayEnv, release string) bool {
	env, tags := Environment(railwayEnv)
	on, err := Init(Options{
		DSN:         dsn,
		Environment: env,
		Tags:        tags,
		Release:     release,
		Production:  env == "production",
	})
	Install(ctx, on)
	switch {
	case err != nil:
		slog.Warn("sentry: off", "err", err)
	case on:
		slog.Info("sentry: on", "environment", env, "release", release)
	default:
		slog.Info("sentry: SENTRY_DSN unset — errors are logged only")
	}
	return on
}

// Flush waits at most timeout for the events in the queue to go out.
func Flush(timeout time.Duration) { sentry.Flush(timeout) }

// Install makes the default slog logger write to standard error and, when Sentry is on,
// to Sentry. The standard "log" package writes through it too (at the Info level).
func Install(ctx context.Context, sentryOn bool) {
	slog.SetDefault(slog.New(NewHandler(ctx, slog.NewTextHandler(os.Stderr, nil), sentryOn)))
}

// NewHandler returns base alone when Sentry is off. When Sentry is on, it returns a
// handler that also sends Info and above to Sentry Logs, and Error and above as issues.
func NewHandler(ctx context.Context, base slog.Handler, sentryOn bool) slog.Handler {
	if !sentryOn {
		return base
	}
	logs := sentryslog.Option{
		LogLevel: []slog.Level{slog.LevelInfo, slog.LevelWarn, slog.LevelError, sentryslog.LevelFatal},
	}.NewSentryHandler(ctx)
	return slog.NewMultiHandler(base, logs, &issueHandler{})
}

// callerFrames drops the frames of the logging path (log/slog, this package, the SDK), so
// the last frame is the code that logged the error.
func callerFrames(frames []sentry.Frame) []sentry.Frame {
	kept := frames[:0]
	for _, f := range frames {
		m := f.Module
		if m == "log/slog" || strings.HasPrefix(m, "github.com/getsentry/") ||
			strings.HasSuffix(m, "/internal/errorreport") {
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

type reportedKey struct{}

// Track marks a request's context. reported tells, after the handler ran, whether an issue
// was made during the request. The API's logRefusals middleware uses it: a 5xx without an
// issue gets one, so a handler that answers 500 without a log line still reaches Sentry.
func Track(ctx context.Context) (tracked context.Context, reported func() bool) {
	var flag atomic.Bool
	return context.WithValue(ctx, reportedKey{}, &flag), flag.Load
}

// issueHandler makes one Sentry issue from each record at the Error level or above.
type issueHandler struct {
	attrs  []slog.Attr
	groups []string
}

func (h *issueHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelError }

func (h *issueHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := *h
	c.attrs = append([]slog.Attr{}, h.attrs...)
	for _, a := range attrs {
		// The key keeps the groups that exist now, not the groups added later.
		c.attrs = append(c.attrs, slog.Attr{Key: h.key(a.Key), Value: a.Value})
	}
	return &c
}

// key puts the current groups in front of an attribute key: "mail.to".
func (h *issueHandler) key(k string) string {
	for i := len(h.groups) - 1; i >= 0; i-- {
		k = h.groups[i] + "." + k
	}
	return k
}

func (h *issueHandler) WithGroup(name string) slog.Handler {
	if name == "" { // the slog contract: an empty group name changes nothing
		return h
	}
	c := *h
	c.groups = append(append([]string{}, h.groups...), name)
	return &c
}

func (h *issueHandler) Handle(ctx context.Context, r slog.Record) error {
	hub := sentry.GetHubFromContext(ctx)
	if hub == nil {
		hub = sentry.CurrentHub()
	}
	client := hub.Client()
	if client == nil {
		return nil
	}

	var err error
	extra := map[string]any{}
	add := func(key string, a slog.Attr) {
		a.Value = a.Value.Resolve()
		if a.Equal(slog.Attr{}) {
			return
		}
		if e, ok := a.Value.Any().(error); ok && err == nil {
			err = e
			return
		}
		extra[key] = a.Value.String()
	}
	for _, a := range h.attrs {
		add(a.Key, a)
	}
	r.Attrs(func(a slog.Attr) bool { add(h.key(a.Key), a); return true })

	// The issue's title is "<log message>: <error>". Its stack is the error's own stack when
	// it has one, else the stack of the log call. Sentry groups an issue by its stack, so the
	// frames of slog, this package and the SDK go: else every issue ends in Handle.
	value := r.Message
	stack := (*sentry.Stacktrace)(nil)
	if err != nil {
		value = err.Error()
		stack = sentry.ExtractStacktrace(err)
	}
	if stack == nil {
		stack = sentry.NewStacktrace()
	}
	stack.Frames = callerFrames(stack.Frames)
	event := sentry.NewEvent()
	event.Level = sentry.LevelError
	if r.Level >= sentryslog.LevelFatal {
		event.Level = sentry.LevelFatal
	}
	event.Exception = []sentry.Exception{{Type: r.Message, Value: value, Stacktrace: stack}}
	event.Message = r.Message
	if len(extra) > 0 {
		event.Contexts["log"] = extra // EventFromException always makes the map
	}
	event.Tags = map[string]string{"logger": "slog"}
	// The chi request id joins the issue to the server log line (X-Request-Id).
	if id := middleware.GetReqID(ctx); id != "" {
		event.Tags["request_id"] = id
	}
	hub.CaptureEvent(event)
	if flag, ok := ctx.Value(reportedKey{}).(*atomic.Bool); ok {
		flag.Store(true)
	}
	return nil
}
