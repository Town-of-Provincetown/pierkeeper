package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
	"github.com/google/uuid"
)

const reviewerTestCode = "synthetic-unit-test-reviewer-access-code"

func gateServer() *Server {
	sum := sha256.Sum256([]byte(reviewerTestCode))
	s := &Server{sessions: scs.New()}
	s.SetTestLogin(config.TestLogin{Enabled: true, Branch: "feature/262", EnvironmentName: "pr-262", EnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", ApprovedEnvironmentID: "d3755b84-ec66-4f9e-bbf0-a25e81d350d2", PlatformHost: "harbor.app", ReviewerKeySHA256: hex.EncodeToString(sum[:])})
	return s
}

// rootResolver resolves no town, so tenancy.Middleware only stores the host and the base.
type rootResolver struct{}

func (rootResolver) Resolve(context.Context, *http.Request) (*tenancy.Tenant, error) { return nil, nil }

// rootRequest runs next as a request at the root, with the host and base in its context.
func rootRequest(next http.Handler) http.Handler { return tenancy.Middleware(rootResolver{}, "")(next) }

// These HTTP tests use an in-memory session store and no application or database.
func TestTestLoginReviewerGateHTTP(t *testing.T) {
	s := gateServer()
	handler := s.sessions.LoadAndSave(rootRequest(auth.CSRF(s.sessions)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		switch r.URL.Path {
		case "/csrf":
			json.NewEncoder(w).Encode(auth.EnsureCSRF(ctx, s.sessions))
		case "/unlock":
			var body UnlockTestLoginJSONRequestBody
			_ = json.NewDecoder(r.Body).Decode(&body)
			res, err := s.UnlockTestLogin(ctx, UnlockTestLoginRequestObject{Body: &body})
			if err != nil {
				t.Fatal(err)
			}
			_ = res.VisitUnlockTestLoginResponse(w)
		case "/users":
			res, err := s.ListTestLoginUsers(ctx, ListTestLoginUsersRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			_ = res.VisitListTestLoginUsersResponse(w)
		case "/select":
			res, err := s.SelectTestLoginUser(ctx, SelectTestLoginUserRequestObject{})
			if err != nil {
				t.Fatal(err)
			}
			_ = res.VisitSelectTestLoginUserResponse(w)
		case "/state":
			res, _ := s.GetTestLogin(ctx, GetTestLoginRequestObject{})
			_ = res.VisitGetTestLoginResponse(w)
		}
	}))))
	request := func(method, path, body, csrf string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://harbor.app"+path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/users", "/select"} {
		w := request("GET", path, "", "", nil)
		if w.Code != 403 {
			t.Fatalf("ungated %s=%d", path, w.Code)
		}
	}
	w := request("GET", "/csrf", "", "", nil)
	var csrf string
	_ = json.NewDecoder(w.Body).Decode(&csrf)
	cookie := w.Result().Cookies()[0]
	w = request("POST", "/unlock", `{"accessCode":"`+reviewerTestCode+`"}`, "", cookie)
	if w.Code != 403 {
		t.Fatal("CSRF must be required")
	}
	w = request("POST", "/unlock", `{"accessCode":"incorrect-synthetic-reviewer-code-for-tests"}`, csrf, cookie)
	if w.Code != 403 {
		t.Fatal("wrong code must fail")
	}
	w = request("POST", "/unlock", `{"accessCode":"`+reviewerTestCode+`"}`, csrf, cookie)
	if w.Code != 204 {
		t.Fatalf("unlock=%d", w.Code)
	}
	rotated := w.Result().Cookies()[0]
	if rotated.Value == cookie.Value {
		t.Fatal("unlock must rotate session")
	}
	w = request("GET", "/state", "", "", rotated)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"unlocked":true`)) {
		t.Fatal(w.Body.String())
	}
	s.testLogin.Enabled = false
	w = request("GET", "/users", "", "", rotated)
	if w.Code != 404 {
		t.Fatal("disabled list must fail")
	}
	w = request("GET", "/select", "", "", rotated)
	if w.Code != 404 {
		t.Fatal("disabled selection must fail")
	}
	w = request("POST", "/unlock", `{}`, csrf, rotated)
	if w.Code != 404 {
		t.Fatal("disabled unlock must fail")
	}
}

func TestTestLoginSessionRevocation(t *testing.T) {
	s := gateServer()
	for _, tc := range []struct {
		name, grant string
		until       int64
		want        bool
	}{
		{"ordinary session", "", 0, true}, {"live test session", s.testLogin.Grant(), time.Now().Add(time.Hour).Unix(), true},
		{"expired test session", s.testLogin.Grant(), time.Now().Add(-time.Second).Unix(), false}, {"changed configuration", "other", time.Now().Add(time.Hour).Unix(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := s.sessions.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				auth.PutSession(ctx, s.sessions, uuid.New())
				if tc.grant != "" {
					s.sessions.Put(ctx, auth.TestLoginGrantKey, tc.grant)
					s.sessions.Put(ctx, auth.TestLoginUntilKey, tc.until)
				}
				s.validateTestLoginSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					got := s.sessions.Exists(r.Context(), "identity_id")
					if got != tc.want {
						t.Fatalf("identity exists=%v, want %v", got, tc.want)
					}
				})).ServeHTTP(w, r)
			}))
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		})
	}
}

func TestTestLoginUnlockRateAndHost(t *testing.T) {
	s := gateServer()
	h := s.sessions.LoadAndSave(rootRequest(s.limitTestLoginUnlock(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))))
	for i := range 6 {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "https://harbor.app/unlock", nil))
		want := 204
		if i == 5 {
			want = 429
		}
		if w.Code != want {
			t.Fatalf("attempt %d=%d want %d", i, w.Code, want)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "https://unknown.app/unlock", nil))
	if w.Code != 404 {
		t.Fatal("unknown host must not act as apex")
	}
}

func TestTestLoginCredentialSessionClearsMarker(t *testing.T) {
	s := gateServer()
	handler := s.sessions.LoadAndSave(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		s.sessions.Put(ctx, auth.TestLoginGrantKey, s.testLogin.Grant())
		s.sessions.Put(ctx, auth.TestLoginUntilKey, time.Now().Add(time.Minute).Unix())
		s.sessions.SetDeadline(ctx, time.Now().Add(time.Minute))
		if err := s.startSession(ctx, uuid.New(), auth.StrengthNone); err != nil {
			t.Fatal(err)
		}
		if s.sessions.Exists(ctx, auth.TestLoginGrantKey) || s.sessions.Exists(ctx, auth.TestLoginUntilKey) {
			t.Fatal("credential session retained test provenance")
		}
		if s.sessions.Deadline(ctx).Before(time.Now().Add(time.Hour)) {
			t.Fatal("credential session retained the test deadline")
		}
		if auth.SessionCSRF(ctx, s.sessions) == "" {
			t.Fatal("CSRF protection was lost")
		}
		s.testLogin.Enabled = false
		if !auth.TestLoginSessionValid(ctx, s.sessions, s.testLogin.Grant()) {
			t.Fatal("disabled picker revoked an ordinary session")
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}
