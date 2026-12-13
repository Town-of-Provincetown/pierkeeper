package config

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func testDevCode(t *testing.T, c Config) {
	t.Helper()
	h := c.ProtectSite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	run := func(r *http.Request, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("WWW-Authenticate") != "" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s status %d, want %d", r.URL, w.Code, want)
		}
		return w
	}
	const dest = "/explore?a=1&b=2"
	r := httptest.NewRequest("GET", dest, nil)
	r.SetBasicAuth("code", "test invite")
	run(r, 401)
	r.Header.Set("Accept", "text/html")
	page := run(r, 200).Body.String()
	if !strings.Contains(page, "/explore?a=1&amp;b=2") || strings.Count(page, "type=\"password\"") != 1 {
		t.Fatal("missing code form or return URL")
	}
	post := func(code, next, origin string, status int) *httptest.ResponseRecorder {
		t.Helper()
		body := url.Values{"code": {code}, "next": {next}}
		r := httptest.NewRequest("POST", "/_dev/access", strings.NewReader(body.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		return run(r, status)
	}
	origin := "https://" + c.PlatformHost
	post("test invite", dest, "https://example.org", 400)
	if w := post("wrong", dest, origin, 403); w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), "role=\"alert\"") {
		t.Fatal("bad code")
	}
	for _, unsafe := range []string{"//example.org", "/\\example.org", "https://example.org"} {
		if post("test invite", unsafe, origin, 303).Header().Get("Location") != "/" {
			t.Fatal("external redirect")
		}
	}
	w := post("test invite", dest, origin, 303)
	cookie := w.Result().Cookies()[0]
	if w.Header().Get("Location") != dest || !cookie.HttpOnly || !cookie.Secure || cookie.Domain != "" || cookie.Path != "/" || cookie.MaxAge != 2592000 || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("unsafe cookie or lost path")
	}
	for _, v := range []string{cookie.Value + "x", "1." + c.devSignature("1"), "invalid", cookie.Value} {
		r := httptest.NewRequest("GET", "/tiles/test", nil)
		r.AddCookie(&http.Cookie{Name: devCookie, Value: v})
		want := 401
		if v == cookie.Value {
			want = 204
		}
		run(r, want)
	}
}
