package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/config"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/ratelimit"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const reviewerGrantKey = "test_login_reviewer"
const reviewerUntilKey = "test_login_reviewer_until"
const reviewerTTL = time.Hour

func (s *Server) SetTestLogin(policy config.TestLogin) {
	s.testLogin = policy
	// One deployment-wide limit avoids trusting client-controlled forwarding headers.
	s.testLoginLimit = ratelimit.New(5, time.Minute)
}

func (s *Server) testLoginAtHost(ctx context.Context) bool {
	if !s.testLogin.Available() {
		return false
	}
	if _, ok := tenancy.FromContext(ctx); ok {
		return true
	}
	host := hostFrom(ctx)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.EqualFold(host, s.testLogin.PlatformHost)
}

func (s *Server) reviewerUnlocked(ctx context.Context) bool {
	return s.testLoginAtHost(ctx) && s.sessions.GetString(ctx, reviewerGrantKey) == s.testLogin.Grant() &&
		time.Now().Unix() < s.sessions.GetInt64(ctx, reviewerUntilKey)
}

func (s *Server) validateTestLoginSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.TestLoginSessionValid(r.Context(), s.sessions, s.testLogin.Grant()) {
			if err := s.sessions.Destroy(r.Context()); err != nil {
				slog.Error("test login: session close failed", "err", err)
				writeAPIError(w, http.StatusInternalServerError, "The test session could not be closed.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) limitTestLoginUnlock(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.testLoginAtHost(r.Context()) {
			http.NotFound(w, r)
			return
		}
		if s.testLoginLimit == nil || !s.testLoginLimit.Allow("reviewer") {
			writeAPIError(w, http.StatusTooManyRequests, "Too many reviewer access attempts. Try again in one minute.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) GetTestLogin(ctx context.Context, _ GetTestLoginRequestObject) (GetTestLoginResponseObject, error) {
	out := GetTestLogin200JSONResponse{Enabled: s.testLoginAtHost(ctx), Unlocked: s.reviewerUnlocked(ctx)}
	if s.PreviewSignInEnabled {
		out.Preview = &s.PreviewSignInEnabled
	}
	return out, nil
}

func (s *Server) UnlockTestLogin(ctx context.Context, req UnlockTestLoginRequestObject) (UnlockTestLoginResponseObject, error) {
	if !s.testLoginAtHost(ctx) {
		return UnlockTestLogin404Response{}, nil
	}
	if req.Body == nil || len(req.Body.AccessCode) < 32 || len(req.Body.AccessCode) > 256 {
		return UnlockTestLogin403Response{}, nil
	}
	want, _ := hex.DecodeString(s.testLogin.ReviewerKeySHA256)
	got := sha256.Sum256([]byte(req.Body.AccessCode))
	if subtle.ConstantTimeCompare(got[:], want) != 1 {
		return UnlockTestLogin403Response{}, nil
	}
	if err := s.sessions.RenewToken(ctx); err != nil {
		return nil, err
	}
	s.sessions.Put(ctx, reviewerGrantKey, s.testLogin.Grant())
	s.sessions.Put(ctx, reviewerUntilKey, time.Now().Add(reviewerTTL).Unix())
	return UnlockTestLogin204Response{}, nil
}

func (s *Server) ListTestLoginUsers(ctx context.Context, _ ListTestLoginUsersRequestObject) (ListTestLoginUsersResponseObject, error) {
	if !s.testLoginAtHost(ctx) {
		return ListTestLoginUsers404Response{}, nil
	}
	if !s.reviewerUnlocked(ctx) {
		return ListTestLoginUsers403Response{}, nil
	}
	users, err := s.auth.TestLoginUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListTestLoginUsers200JSONResponse, 0, len(users))
	for _, u := range users {
		out = append(out, TestLoginUser{IdentityId: u.IdentityID, Email: u.Email, DisplayName: u.DisplayName, Group: TestLoginUserGroup(u.Group)})
	}
	return out, nil
}

func (s *Server) SelectTestLoginUser(ctx context.Context, req SelectTestLoginUserRequestObject) (SelectTestLoginUserResponseObject, error) {
	if !s.testLoginAtHost(ctx) {
		return SelectTestLoginUser404Response{}, nil
	}
	if !s.reviewerUnlocked(ctx) || req.Body == nil {
		return SelectTestLoginUser403Response{}, nil
	}
	// Use exactly the list policy again; client role and tenant fields never grant access.
	users, err := s.auth.TestLoginUsers(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.IdentityID != req.Body.IdentityId {
			continue
		}
		id := s.auth.Resolve(ctx, u.IdentityID)
		if id == nil {
			return SelectTestLoginUser403Response{}, nil
		}
		// Audit authorization before creating a session, including apex selections.
		detail, _ := json.Marshal(map[string]any{"identityId": u.IdentityID, "method": "test_login", "stage": "authorized"})
		audit := gen.InsertPlatformAuditParams{ActorAdminID: pgtype.UUID{Bytes: u.IdentityID, Valid: true}, ActorEmail: u.Email, Action: "auth.test_login", Detail: detail}
		if tenant, ok := tenancy.FromContext(ctx); ok {
			audit.TenantID = pgtype.UUID{Bytes: tenant.ID, Valid: true}
		}
		if err := s.store.Queries().InsertPlatformAudit(ctx, audit); err != nil {
			return nil, err
		}
		// A test sign-in (staging only, behind the reviewer key) counts as strong (#632).
		if err := s.startSession(ctx, u.IdentityID, auth.StrengthStrong); err != nil {
			return nil, err
		}
		s.sessions.Put(ctx, auth.TestLoginGrantKey, s.testLogin.Grant())
		s.sessions.Put(ctx, auth.TestLoginUntilKey, s.sessions.GetInt64(ctx, reviewerUntilKey))
		s.sessions.SetDeadline(ctx, time.Unix(s.sessions.GetInt64(ctx, reviewerUntilKey), 0))
		s.recordSignIn(ctx, id, " using test login")
		return SelectTestLoginUser200JSONResponse(s.meFrom(ctx, id)), nil
	}
	return SelectTestLoginUser403Response{}, nil
}
