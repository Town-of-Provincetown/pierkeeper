package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSyntheticResetThroughLoopbackCapture(t *testing.T) {
	ctx := context.Background()
	dsn := testutil.MigratedPostgis(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `WITH i1 AS (INSERT INTO identities(status,failed_login_attempts,login_window_started_at,login_locked_until)
		VALUES ('active',5,now(),now()+interval '15 minutes') RETURNING id),
		e1 AS (INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,'reset-integration@example.test',true FROM i1),
		i2 AS (INSERT INTO identities(status,failed_login_attempts,login_window_started_at,login_locked_until)
		VALUES ('active',0,NULL,NULL) RETURNING id)
		INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,'blocked-integration@example.test',true FROM i2`); err != nil {
		t.Fatal(err)
	}
	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()
	store := db.NewStore(appPool)
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	mail := make(chan map[string]any, 4)
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/email" || r.Header.Get("X-Postmark-Server-Token") != "" {
			t.Error("capture request used the wrong route or a provider credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error("capture received invalid JSON")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mail <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"MessageID":"synthetic-reset-capture","ErrorCode":0}`)
	}))
	defer capture.Close()
	for key, value := range map[string]string{
		"ENVIRONMENT": "development", "EMAIL_CAPTURE_ENDPOINT": capture.URL + "/email",
		"EMAIL_FROM": "synthetic-sender@example.test", "EMAIL_ALLOWLIST": "reset-integration@example.test",
		"POSTMARK_API_TOKEN": "", "RAILWAY_ENVIRONMENT_NAME": "", "RAILWAY_SERVICE_ID": "",
	} {
		t.Setenv(key, value)
	}
	cfg := config.Load()
	mailer, err := auth.NewMailer(cfg)
	if err != nil {
		t.Fatal("development capture configuration was rejected")
	}
	sessions := scs.New()
	svc := auth.NewService(store, mailer, func(base, path, raw string) string {
		return base + path + "?token=" + url.QueryEscape(raw)
	}, func(slug string) string { return "http://harbor.app/" + slug })
	s := &Server{store: store, auth: svc, sessions: sessions}
	app := httptest.NewServer(NewRouter(s, tenancy.NewPathResolver(noTowns{}, 0), sessions, store, nil, "", ""))
	defer app.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	response, err := client.Get(app.URL + "/api/v1/auth/csrf")
	if err != nil {
		t.Fatal(err)
	}
	var csrf struct{ Token string }
	if err := json.NewDecoder(response.Body).Decode(&csrf); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	post := func(path string, body map[string]string, want int) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r, err := http.NewRequest(http.MethodPost, app.URL+"/api/v1/auth/"+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf.Token)
		response, err := client.Do(r)
		if err != nil {
			t.Fatal("synthetic auth request failed")
		}
		defer response.Body.Close()
		if response.StatusCode != want || response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("synthetic %s status=%d, expected %d with private auth headers", path, response.StatusCode, want)
		}
	}
	post("request-password-reset", map[string]string{"email": "reset-integration@example.test"}, http.StatusNoContent)
	var captured map[string]any
	select {
	case captured = <-mail:
	default:
		t.Fatal("reset did not reach loopback capture")
	}
	text, _ := captured["TextBody"].(string)
	html, _ := captured["HtmlBody"].(string)
	if captured["To"] != "reset-integration@example.test" || captured["From"] != "synthetic-sender@example.test" || captured["Subject"] != "Set your password" || html == "" || captured["TrackOpens"] == true || captured["TrackLinks"] != nil {
		t.Fatal("reset capture fields or tracking policy changed")
	}
	link := regexp.MustCompile(`http://[^\s<>]+/set-password\?token=[^\s<>]+`).FindString(text)
	parsed, err := url.Parse(link)
	if err != nil || parsed.Query().Get("token") == "" {
		t.Fatal("captured reset did not contain a token link")
	}
	token := parsed.Query().Get("token")
	post("set-password", map[string]string{"token": token, "password": "short"}, http.StatusBadRequest)
	post("set-password", map[string]string{"token": token, "password": "synthetic-reset-password"}, http.StatusNoContent)
	var reset bool
	if err := pool.QueryRow(ctx, `SELECT i.password_hash IS NOT NULL AND i.failed_login_attempts=0
		AND i.login_window_started_at IS NULL AND i.login_locked_until IS NULL
		FROM identities i JOIN identity_emails ie ON ie.identity_id=i.id WHERE ie.email='reset-integration@example.test'`).Scan(&reset); err != nil || !reset {
		t.Fatal("reset did not save the credential and clear the global lock")
	}
	post("set-password", map[string]string{"token": token, "password": "synthetic-reset-password"}, http.StatusBadRequest)
	post("request-password-reset", map[string]string{"email": "blocked-integration@example.test"}, http.StatusNoContent)
	post("request-password-reset", map[string]string{"email": "absent-integration@example.test"}, http.StatusNoContent)
	if len(mail) != 0 {
		t.Fatal("capture bypassed the allowlist or exposed an unknown identity")
	}
	if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), "set-password?token=") || strings.Contains(logs.String(), "blocked-integration@example.test") {
		t.Fatal("reset token or blocked message content entered service logs")
	}
}
