package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const devCookie = "__Host-pierkeeper-dev"

func (c Config) devSignature(expiry string) string {
	mac := hmac.New(sha256.New, c.devAccessKey)
	mac.Write(c.SiteAccess["code"])
	mac.Write([]byte(expiry))
	return hex.EncodeToString(mac.Sum(nil))
}

// The Dev cookie grants access to the site only. App sessions remain independent.
func (c Config) allowDev(w http.ResponseWriter, r *http.Request) bool {
	now := time.Now()
	if cookie, err := r.Cookie(devCookie); err == nil {
		expiry, sig, _ := strings.Cut(cookie.Value, ".")
		until, err := strconv.ParseInt(expiry, 10, 64)
		if err == nil && until > now.Unix() && hmac.Equal([]byte(sig), []byte(c.devSignature(expiry))) {
			return true
		}
	}
	next := r.URL.RequestURI()
	failed := false
	if r.Method == http.MethodPost && r.URL.Path == "/_dev/access" {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if r.Header.Get("Origin") != "https://"+c.PlatformHost || r.ParseForm() != nil {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return false
		}
		next = r.PostForm.Get("next")
		if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
			next = "/"
		}
		code := r.PostForm.Get("code")
		sum := sha256.Sum256([]byte(code))
		if code != "" && hmac.Equal(sum[:], c.SiteAccess["code"]) {
			const lifetime = 30 * 24 * time.Hour
			expiry := strconv.FormatInt(now.Add(lifetime).Unix(), 10)
			http.SetCookie(w, &http.Cookie{Name: devCookie, Value: expiry + "." + c.devSignature(expiry), Path: "/", MaxAge: int(lifetime.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, next, http.StatusSeeOther)
			return false
		}
		failed = true
	} else if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Error(w, "Dev code required", http.StatusUnauthorized)
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if failed {
		w.WriteHeader(http.StatusForbidden)
	}
	_ = devForm.Execute(w, struct {
		Next   string
		Failed bool
	}{next, failed})
	return false
}

var devForm = template.Must(template.New("dev").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Dev access · PierKeeper</title>
<style>
*{box-sizing:border-box}body{margin:0;display:grid;place-items:center;min-height:100svh;background:#edf5f6;color:#0d1b1e;font:1rem/1.5 system-ui;padding:1rem}
form{width:min(100%,24rem);background:white;border:1px solid #d4e3e5;border-radius:1rem;padding:clamp(1.4rem,6vw,2.25rem)}
strong{color:#a8146a}h1{font-size:1.65rem;margin:.35rem 0 1.25rem}label{font-weight:600}
input,button{font:inherit;width:100%;border:1px solid #586d72;border-radius:.5rem;padding:.75rem;margin-top:.4rem}
button{background:#a8146a;color:white;border:0;font-weight:650;cursor:pointer;margin-top:1rem}
:focus-visible{outline:3px solid #007582;outline-offset:3px}p{margin:.85rem 0 0;font-size:.9rem;color:#46585d}[role=alert]{color:#a21537}
</style>
<form method="post" action="/_dev/access">
<strong>PierKeeper</strong><h1>Development site</h1>
<input type="hidden" name="next" value="{{.Next}}">
<label for="code">Access code</label>
<input id="code" type="password" name="code" required autocomplete="current-password" autocapitalize="none" autofocus>
{{if .Failed}}<p role="alert">That code didn’t match. Try again.</p>{{end}}
<button>Continue</button><p>This browser will have access for 30 days.</p>
</form></html>`))
