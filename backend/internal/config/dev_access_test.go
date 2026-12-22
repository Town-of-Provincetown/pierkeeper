package config

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testDevCode = "a long example code"

func TestDevAccessCodeSetting(t *testing.T) {
	for code, ok := range map[string]bool{"": true, testDevCode: true, "short": false, testDevCode + " ": false} {
		if err := new(Config).setDevAccess(code); (err == nil) != ok {
			t.Errorf("%q: %v", code, err)
		}
	}
}

func TestDevAccess(t *testing.T) {
	c := Config{PlatformHost: "dev.pierkeeper.com", DevAccessCode: testDevCode, EnvironmentBanner: "Development"}
	h := c.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	run := func(r *http.Request, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("WWW-Authenticate") != "" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || !strings.Contains(w.Header().Get("X-Robots-Tag"), "noindex") {
			t.Fatalf("%s %s: status %d, want %d, headers %v", r.Method, r.URL, w.Code, want, w.Header())
		}
		return w
	}
	const dest = "/console/tracker?a=1&b=2"

	// Pages show the form. The API and files show nothing.
	r := httptest.NewRequest("GET", dest, nil)
	run(r, 401)
	r.Header.Set("Accept", "text/html")
	page := run(r, 401)
	if !strings.Contains(page.Body.String(), "/console/tracker?a=1&amp;b=2") || page.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatal("the form lost the page address, or the browser will send Origin: null")
	}
	run(httptest.NewRequest("POST", "/api/v1/feedback", nil), 401)

	// These callers check their own keys or show no private data.
	run(httptest.NewRequest("GET", "/api/v1/health", nil), 204)
	run(httptest.NewRequest("POST", "/api/v1/webhooks/stripe", nil), 204)
	agent := httptest.NewRequest("GET", "/api/v1/tracker/items", nil)
	run(agent, 401)
	agent.Header.Set("Authorization", "Bearer pkt_example")
	run(agent, 204)

	origin := "https://" + c.PlatformHost
	post := func(code, next, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", devAccessPath, strings.NewReader(url.Values{"code": {code}, "next": {next}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		return run(r, status)
	}
	post(testDevCode, dest, "https://example.org", 400)
	post(testDevCode, dest, "null", 400)
	for _, wrong := range []string{"", "wrong"} {
		if w := post(wrong, dest, origin, 403); w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), `role="alert"`) {
			t.Fatal("accepted a wrong code")
		}
	}
	for _, unsafe := range []string{"", "//example.org", "/\\example.org", "/\texample.org", "https://example.org", devAccessPath} {
		if got := post(testDevCode, unsafe, origin, 303).Header().Get("Location"); got != "/" {
			t.Fatalf("%q redirects to %q", unsafe, got)
		}
	}
	w := post(testDevCode, dest, origin, 303)
	cookie := w.Result().Cookies()[0]
	if w.Header().Get("Location") != dest || !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" || cookie.Path != "/" || cookie.MaxAge != 2592000 || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unsafe cookie or lost path: %v", cookie)
	}
	other := c
	other.DevAccessCode = "another long example code"
	soon := "9999999999"
	for value, want := range map[string]int{
		cookie.Value: 204, cookie.Value + "x": 401, "1." + c.devSignature("1"): 401,
		"invalid": 401, soon + "." + other.devSignature(soon): 401,
	} {
		r := httptest.NewRequest("GET", "/tiles/test", nil)
		r.AddCookie(&http.Cookie{Name: devCookie, Value: value})
		run(r, want)
	}
	expired := httptest.NewRequest("GET", "/", nil)
	expired.AddCookie(cookie)
	if c.hasDevCookie(expired, time.Now().Add(devAccessTime+time.Minute)) {
		t.Fatal("the cookie never expires")
	}
}
