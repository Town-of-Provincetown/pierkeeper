package alerts

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

type fakeMailer struct {
	mu   sync.Mutex
	sent []auth.Email
}

func (f *fakeMailer) Send(_ context.Context, m auth.Email) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	return "", nil
}

func (f *fakeMailer) subjects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s []string
	for _, m := range f.sent {
		s = append(s, m.Subject)
	}
	return s
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)} }
func quiet(string, ...any)           {}
func newTest(to ...string) (*Alerter, *fakeMailer, *clock) {
	m := &fakeMailer{}
	c := newClock()
	a := New(m, to, "staging")
	a.SetClock(c.now)
	a.SetLogf(quiet)
	return a, m, c
}

func TestFireOncePerHourThenRecovery(t *testing.T) {
	a, m, c := newTest("ops@example.gov", "oncall@example.gov")

	a.Fire("k", a.Subject("down"), []string{"detail"})
	a.Wait()
	if got := len(m.subjects()); got != 2 {
		t.Fatalf("first alert sent %d emails, want 2 (one per address)", got)
	}
	if s := m.subjects()[0]; s != "PierKeeper staging: down" {
		t.Fatalf("subject = %q", s)
	}

	c.add(59 * time.Minute)
	a.Fire("k", a.Subject("down"), nil)
	a.Wait()
	if got := len(m.subjects()); got != 2 {
		t.Fatalf("a repeat inside the hour emailed: %d emails", got)
	}

	c.add(2 * time.Minute)
	a.Fire("k", a.Subject("down"), nil)
	a.Wait()
	if got := len(m.subjects()); got != 4 {
		t.Fatalf("a repeat after the hour did not email: %d emails", got)
	}

	a.Resolve("k", a.Subject("up"), nil)
	a.Wait()
	if got := m.subjects(); len(got) != 6 || got[5] != "PierKeeper staging: up" {
		t.Fatalf("recovery not sent: %v", got)
	}
	// A second resolve sends nothing; the next fire is a new incident and emails at once.
	a.Resolve("k", a.Subject("up"), nil)
	a.Fire("k", a.Subject("down again"), nil)
	a.Wait()
	if got := len(m.subjects()); got != 8 {
		t.Fatalf("after recovery: %d emails, want 8", got)
	}
}

func TestResolveWithoutFireSendsNothing(t *testing.T) {
	a, m, _ := newTest("ops@example.gov")
	a.Resolve("k", "up", nil)
	a.Wait()
	if len(m.subjects()) != 0 {
		t.Fatal("a recovery with no alert was sent")
	}
}

func TestEmptyRecipientsLogOnly(t *testing.T) {
	m := &fakeMailer{}
	a := New(m, []string{" ", ""}, "")
	var lines []string
	a.SetLogf(func(f string, args ...any) { lines = append(lines, fmt.Sprintf(f, args...)) })
	a.Fire("k", a.Subject("down"), []string{"detail"})
	a.Wait()
	if len(m.subjects()) != 0 {
		t.Fatal("an alert was emailed with no ALERT_EMAILS")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "logged only") || !strings.Contains(lines[0], "PierKeeper development: down") {
		t.Fatalf("log lines = %v", lines)
	}
}

func TestSpikeThresholdWindowAndRecovery(t *testing.T) {
	a, m, c := newTest("ops@example.gov")
	s := a.ServerErrors() // 10 in 5 minutes

	for i := range 9 {
		s.Record(fmt.Sprintf("req=r%d POST /x", i))
		c.add(10 * time.Second)
	}
	a.Wait()
	if len(m.subjects()) != 0 {
		t.Fatal("alerted below the threshold")
	}
	// Events older than the window do not count.
	c.add(5 * time.Minute)
	if n := s.Count(); n != 0 {
		t.Fatalf("count after the window = %d", n)
	}
	for i := range 10 {
		s.Record(fmt.Sprintf("req=q%d GET /api/v1/map", i))
	}
	a.Wait()
	got := m.subjects()
	if len(got) != 1 || got[0] != "PierKeeper staging: 10 server errors in 5 minutes" {
		t.Fatalf("subjects = %v", got)
	}
	body := m.sent[0].TextBody
	for _, want := range []string{"req=q9 GET /api/v1/map", "req=q5", "threshold is 10"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "req=q4") {
		t.Fatal("the body lists more than the 5 most recent events")
	}
	// More errors in the hour: no second email.
	s.Record("req=more")
	a.Wait()
	if len(m.subjects()) != 1 {
		t.Fatal("a second alert inside the hour")
	}
	// The window passes: Tick sends one recovery.
	c.add(6 * time.Minute)
	a.Tick()
	a.Tick()
	a.Wait()
	if got := m.subjects(); len(got) != 2 || got[1] != "PierKeeper staging: server errors are back to normal" {
		t.Fatalf("recovery: %v", got)
	}
}

func TestMonitorAlertsAfterThreeFailuresThenRecovers(t *testing.T) {
	a, m, c := newTest("ops@example.gov")
	fail := errors.New("postgis unavailable: could not access file \"$libdir/postgis-3\"")
	var probeErr error
	mon := NewMonitor(a, func(context.Context) error { return probeErr })
	ctx := context.Background()

	probeErr = fail
	mon.Step(ctx)
	mon.Step(ctx)
	a.Wait()
	if len(m.subjects()) != 0 {
		t.Fatal("alerted after 2 failures")
	}
	// A success resets the count.
	probeErr = nil
	mon.Step(ctx)
	probeErr = fail
	mon.Step(ctx)
	mon.Step(ctx)
	a.Wait()
	if len(m.subjects()) != 0 {
		t.Fatal("the failure count did not reset on success")
	}
	mon.Step(ctx) // third in a row
	a.Wait()
	got := m.subjects()
	if len(got) != 1 || got[0] != "PierKeeper staging: health check failing" {
		t.Fatalf("subjects = %v", got)
	}
	if !strings.Contains(m.sent[0].TextBody, "postgis-3") {
		t.Fatalf("the detail is missing: %s", m.sent[0].TextBody)
	}
	// Still failing inside the hour: no more email.
	c.add(time.Minute)
	mon.Step(ctx)
	a.Wait()
	if len(m.subjects()) != 1 {
		t.Fatal("emailed again inside the hour")
	}
	probeErr = nil
	mon.Step(ctx)
	mon.Step(ctx)
	a.Wait()
	if got := m.subjects(); len(got) != 2 || got[1] != "PierKeeper staging: health check passing again" {
		t.Fatalf("recovery: %v", got)
	}
}

func TestMonitorRunStopsWithContext(t *testing.T) {
	a, _, _ := newTest()
	calls := make(chan struct{}, 10)
	mon := NewMonitor(a, func(context.Context) error {
		select {
		case calls <- struct{}{}:
		default:
		}
		return nil
	})
	mon.Interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { mon.Run(ctx); close(done) }()
	<-calls
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}

func TestCut(t *testing.T) {
	if Cut("Élise", 3) != "Éli…" || Cut("abc", 3) != "abc" {
		t.Fatal("Cut is wrong")
	}
}

// errorRecords collects the default logger's Error records for one test.
type errorRecords struct {
	mu   sync.Mutex
	msgs []string
}

func (h *errorRecords) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelError }
func (h *errorRecords) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.msgs = append(h.msgs, r.Message)
	return nil
}
func (h *errorRecords) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *errorRecords) WithGroup(string) slog.Handler      { return h }

// The health alert reaches Sentry as one Error record when it starts (convention #24),
// even without ALERT_EMAILS; a longer outage does not repeat it each minute.
func TestHealthAlertLogsOneErrorWhenItStarts(t *testing.T) {
	rec := &errorRecords{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })

	a, _, _ := newTest()
	mon := NewMonitor(a, func(context.Context) error { return errors.New("database unreachable") })
	for i := 0; i < FailuresToAlert+3; i++ {
		mon.Step(context.Background())
	}
	a.Wait()
	if len(rec.msgs) != 1 || rec.msgs[0] != "alerts: health check failing" {
		t.Fatalf("Error records = %v, want one health alert", rec.msgs)
	}
}
