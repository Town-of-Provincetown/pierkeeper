package config

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	devCookie        = "__Host-pierkeeper-dev"
	devAccessPath    = "/_dev/access"
	devAccessTime    = 30 * 24 * time.Hour
	minDevAccessCode = 16
)

// setDevAccess reads DEV_ACCESS_CODE. Without a code, dev stays open to each visitor.
func (c *Config) setDevAccess(code string) error {
	if code != "" && (len(code) < minDevAccessCode || strings.TrimSpace(code) != code) {
		return errors.New("DEV_ACCESS_CODE needs at least 16 characters and no space at the start or end")
	}
	c.DevAccessCode = code
	return nil
}

// devSignature signs a cookie with the code, so a new code ends all access.
func (c Config) devSignature(expiry string) string {
	mac := hmac.New(sha256.New, []byte(c.DevAccessCode))
	mac.Write([]byte("dev access until " + expiry))
	return hex.EncodeToString(mac.Sum(nil))
}

func (c Config) hasDevCookie(r *http.Request, now time.Time) bool {
	cookie, err := r.Cookie(devCookie)
	if err != nil {
		return false
	}
	expiry, sig, _ := strings.Cut(cookie.Value, ".")
	until, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && until > now.Unix() && hmac.Equal([]byte(sig), []byte(c.devSignature(expiry)))
}

// allowDev reports whether the browser has access. If not, it writes the response.
// The cookie opens the site only. Application sessions stay independent.
func (c Config) allowDev(w http.ResponseWriter, r *http.Request) bool {
	now := time.Now()
	submitted := r.Method == http.MethodPost && r.URL.Path == devAccessPath
	if !submitted && c.hasDevCookie(r, now) {
		return true
	}
	status, next, failed := http.StatusUnauthorized, r.URL.RequestURI(), false
	if submitted {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if r.Header.Get("Origin") != "https://"+c.PlatformHost || r.ParseForm() != nil {
			http.Error(w, "Invalid request", http.StatusBadRequest)
			return false
		}
		next = r.PostForm.Get("next")
		got, want := sha256.Sum256([]byte(r.PostForm.Get("code"))), sha256.Sum256([]byte(c.DevAccessCode))
		if hmac.Equal(got[:], want[:]) {
			expiry := strconv.FormatInt(now.Add(devAccessTime).Unix(), 10)
			http.SetCookie(w, &http.Cookie{Name: devCookie, Value: expiry + "." + c.devSignature(expiry), Path: "/",
				MaxAge: int(devAccessTime.Seconds()), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
			w.Header().Set("Location", localPath(next))
			w.WriteHeader(http.StatusSeeOther)
			return false
		}
		status, failed = http.StatusForbidden, true
	} else if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Error(w, "Dev access code required", http.StatusUnauthorized)
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	// With "no-referrer" the browser sends "Origin: null" and the check above refuses the form.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	_ = devForm.Execute(w, struct {
		Action, Next string
		Failed       bool
	}{devAccessPath, localPath(next), failed})
	return false
}

// localPath keeps a path on this site. Any other address becomes "/".
func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, devAccessPath) {
		return "/"
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "/"
		}
	}
	return next
}

var devForm = template.Must(template.New("dev").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Dev access · PierKeeper</title>
<style>
*{box-sizing:border-box}body{margin:0;display:grid;place-items:center;min-height:100svh;background:#edf0ef;color:#0d1b1e;font:1rem/1.5 system-ui;padding:1rem}
form{width:min(100%,24rem);background:#fbfcfb;border:1px solid #d9e0e0;border-radius:1rem;padding:clamp(1.4rem,6vw,2.25rem)}
h1{font-size:1.65rem;margin:.35rem 0 1.25rem}label{font-weight:600}
input,button{font:inherit;width:100%;border:1px solid #5f7075;border-radius:.5rem;padding:.75rem;margin-top:.4rem}
button{background:#a8146a;color:white;border:0;font-weight:650;cursor:pointer;margin-top:1rem}
:focus-visible{outline:3px solid #0d1b1e;outline-offset:3px}p{margin:.85rem 0 0;font-size:.9rem;color:#3f5157}[role=alert]{color:#a21537}
</style>
<form method="post" action="{{.Action}}">
<strong>PierKeeper</strong><h1>Development site</h1>
<input type="hidden" name="next" value="{{.Next}}">
<label for="code">Access code</label>
<input id="code" type="password" name="code" required autocomplete="current-password" autocapitalize="none" autofocus>
{{if .Failed}}<p role="alert">The code is not correct. Try again.</p>{{end}}
<button>Continue</button><p>This browser keeps access for 30 days.</p>
</form></html>`))
