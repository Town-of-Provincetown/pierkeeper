// Package alerts tells the operators when production is in trouble. An Alerter emails the
// addresses in ALERT_EMAILS through the normal Mailer (so EMAIL_ALLOWLIST still bounds a
// staging deployment), rendered by internal/email. Three sources feed it: the health
// monitor (Monitor), the count of 500 responses, and the count of browser error reports
// (Spike).
//
// Rules:
//   - At most one email for each alert key in each hour (Interval).
//   - When a condition that sent an email clears, one recovery email.
//   - No addresses: the alert is logged only, never emailed.
//
// Sending never blocks the caller: a request that counts a 500 must not wait for Postmark.
// Each email goes out in its own goroutine; tests call Wait.
package alerts

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// Interval is the shortest time between two alert emails for the same key.
const Interval = time.Hour

// Alert keys. One key = one condition.
const (
	KeyHealth       = "health"
	KeyServerErrors = "server-errors"
	KeyClientErrors = "client-errors"
)

// Alerter sends rate-limited alert emails. The zero value is not usable: call New.
type Alerter struct {
	mailer auth.Mailer
	to     []string
	env    string

	mu       sync.Mutex
	now      func() time.Time
	lastSent map[string]time.Time
	firing   map[string]bool
	spikes   []*Spike
	wg       sync.WaitGroup
	logf     func(format string, args ...any)
}

// New returns an Alerter that emails `to` through `mailer`. An empty `to` logs only.
// `environment` names the deployment in every subject ("production", "staging").
func New(mailer auth.Mailer, to []string, environment string) *Alerter {
	var clean []string
	for _, a := range to {
		if a = strings.TrimSpace(a); a != "" {
			clean = append(clean, a)
		}
	}
	if environment == "" {
		environment = "development"
	}
	return &Alerter{
		mailer:   mailer,
		to:       clean,
		env:      environment,
		now:      time.Now,
		lastSent: map[string]time.Time{},
		firing:   map[string]bool{},
		logf:     log.Printf,
	}
}

// SetClock replaces the clock (tests).
func (a *Alerter) SetClock(now func() time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

// SetLogf replaces the logger (tests).
func (a *Alerter) SetLogf(logf func(format string, args ...any)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logf = logf
}

// Recipients returns the addresses the Alerter emails (empty = log only).
func (a *Alerter) Recipients() []string { return append([]string(nil), a.to...) }

// Subject puts the product and the environment in front of a subject line.
func (a *Alerter) Subject(s string) string {
	return "PierKeeper " + a.env + ": " + s
}

// Fire reports that the condition `key` is true. It emails at most once per key per
// Interval; a repeat inside the interval is logged only. The condition stays "firing"
// until Resolve.
func (a *Alerter) Fire(key, subject string, body []string) {
	a.mu.Lock()
	now := a.now()
	logf := a.logf
	a.firing[key] = true
	last, sent := a.lastSent[key]
	if sent && now.Sub(last) < Interval {
		a.mu.Unlock()
		logf("alert %s (already emailed at %s, not emailed again): %s", key, last.UTC().Format(time.RFC3339), subject)
		return
	}
	a.lastSent[key] = now
	a.mu.Unlock()
	a.send(key, subject, body)
}

// Resolve reports that the condition `key` is false. When the condition was firing, it
// sends one recovery email (not rate-limited: a recovery always follows its alert).
func (a *Alerter) Resolve(key, subject string, body []string) {
	a.mu.Lock()
	if !a.firing[key] {
		a.mu.Unlock()
		return
	}
	delete(a.firing, key)
	// The next failure is a new incident, so it emails at once.
	delete(a.lastSent, key)
	a.mu.Unlock()
	a.send(key, subject, body)
}

// Firing reports whether the condition `key` is firing.
func (a *Alerter) Firing(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.firing[key]
}

// Wait blocks until every email started so far is sent (tests).
func (a *Alerter) Wait() { a.wg.Wait() }

func (a *Alerter) send(key, subject string, body []string) {
	a.mu.Lock()
	logf := a.logf
	a.mu.Unlock()
	if len(a.to) == 0 || a.mailer == nil {
		logf("alert %s (ALERT_EMAILS is empty, logged only): %s — %s", key, subject, strings.Join(body, " | "))
		return
	}
	logf("alert %s: emailing %d address(es): %s", key, len(a.to), subject)
	html, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: subject,
		Heading:   subject,
		Body:      body,
	})
	a.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, to := range a.to {
			if _, err := a.mailer.Send(ctx, auth.Email{To: to, Subject: subject, HTMLBody: html, TextBody: text}); err != nil {
				logf("alert %s: email to %s failed: %v", key, to, err)
			}
		}
	})
}

// Tick checks every Spike for recovery. The Monitor calls it on each check, so a spike
// that stops gets its recovery email even when no new event arrives.
func (a *Alerter) Tick() {
	a.mu.Lock()
	spikes := append([]*Spike(nil), a.spikes...)
	a.mu.Unlock()
	for _, s := range spikes {
		s.check()
	}
}

// Cut shortens s to at most n runes, with "…" when it was cut.
func Cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// plural writes "1 server error" / "2 server errors".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
