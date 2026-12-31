package tracker

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
)

func generateTestKeys(t *testing.T) (*rsa.PrivateKey, string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs1PEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8PEM := string(pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: pkcs8Bytes,
	}))
	return key, pkcs1PEM, pkcs8PEM
}

func TestGitHubAppClientKeysJWTAndPagination(t *testing.T) {
	pubKey, pkcs1PEM, pkcs8PEM := generateTestKeys(t)

	// Accepts PKCS#8 with literal \n sequences (as stored in Railway env vars).
	escaped := strings.ReplaceAll(pkcs8PEM, "\n", `\n`)
	if _, err := NewGitHubAppClient("12345", "67890", escaped, "arelplane/harbormaster"); err != nil {
		t.Fatalf("PKCS8 escaped key failed: %v", err)
	}
	if _, err := NewGitHubAppClient("", "67890", pkcs1PEM, "arelplane/harbormaster"); err == nil {
		t.Fatal("expected error for missing app id")
	}

	var tokenCalls atomic.Int32
	var updates atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/67890/access_tokens":
			tokenCalls.Add(1)
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			parts := strings.Split(tok, ".")
			if len(parts) != 3 {
				t.Fatalf("invalid JWT parts: %q", tok)
			}
			sig, err := base64.RawURLEncoding.DecodeString(parts[2])
			if err != nil {
				t.Fatalf("decode JWT sig: %v", err)
			}
			sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if err := rsa.VerifyPKCS1v15(&pubKey.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
				t.Fatalf("JWT signature invalid: %v", err)
			}
			claimsRaw, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims map[string]any
			_ = json.Unmarshal(claimsRaw, &claims)
			if claims["iss"] != "12345" {
				t.Fatalf("JWT iss = %v, want 12345", claims["iss"])
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "ghs_test_token",
				"expires_at": time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339),
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/issues":
			if r.Header.Get("Authorization") != "Bearer ghs_test_token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			page := r.URL.Query().Get("page")
			if page == "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/arelplane/harbormaster/issues?state=all&per_page=100&page=2>; rel="next"`, srv.URL))
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"number": 10, "title": "Issue ten", "state": "open", "user": map[string]string{"login": "pete"}, "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z"},
					{"number": 11, "title": "PR eleven", "state": "open", "user": map[string]string{"login": "pete"}, "pull_request": map[string]any{"url": "x"}, "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z"},
				})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"number": 12, "title": "Issue twelve", "state": "closed", "user": map[string]string{"login": "arel"}, "created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-02T00:00:00Z"},
				})
			}

		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number": 21, "title": "Fix #10", "state": "open", "draft": false,
					"user": map[string]string{"login": "pete"}, "html_url": "https://github.com/arelplane/harbormaster/pull/21",
					"head": map[string]string{"ref": "fix-10"}, "base": map[string]string{"ref": "staging"},
					"created_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-02T00:00:00Z",
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/issues/10/events":
			if r.URL.Query().Get("page") == "" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/arelplane/harbormaster/issues/10/events?per_page=100&page=2>; rel="next"`, srv.URL))
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 1001, "event": "labeled", "created_at": "2026-12-01T00:00:01Z", "label": map[string]string{"name": "P1"}},
					{"id": 1002, "event": "assigned", "created_at": "2026-12-01T00:00:02Z"},
				})
			} else {
				_ = json.NewEncoder(w).Encode([]map[string]any{
					{"id": 1003, "event": "labeled", "created_at": "2026-12-02T00:00:00Z", "label": map[string]string{"name": "P2"}},
					{"id": 1004, "event": "closed", "created_at": "2026-12-03T00:00:00Z", "state_reason": "completed"},
					{"id": 1005, "event": "reopened", "created_at": "2026-12-04T00:00:00Z"},
				})
			}

		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var body struct {
				Query     string
				Variables map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			v := body.Variables
			switch body.Query {
			case projectQuery:
				if v["owner"] != "arelplane" || v["number"] != float64(3) {
					t.Errorf("wrong project: %v", v)
				}
				nodes := `[{"id":"other","content":{"number":10,"repository":{"nameWithOwner":"other/repo"}},"value":{"name":"Done"}},{"id":"pr","content":{}}]`
				next := true
				if v["cursor"] == "next" {
					nodes = `[{"id":"item","content":{"number":10,"repository":{"nameWithOwner":"arelplane/harbormaster"}},"value":{"name":"Ready","updatedAt":"2026-12-01T13:00:00Z"}}]`
					next = false
				}
				fmt.Fprintf(w, `{"data":{"organization":{"projectV2":{"id":"board","field":{"id":"field","options":[{"id":"1","name":"Backlog"},{"id":"2","name":"Ready"},{"id":"3","name":"In progress"},{"id":"4","name":"In review"},{"id":"5","name":"Done"}]},"items":{"nodes":%s,"pageInfo":{"hasNextPage":%t,"endCursor":"next"}}}}}}`, nodes, next)
			case projectItemQuery:
				fmt.Fprint(w, `{"data":{"node":{"project":{"number":3,"owner":{"login":"arelplane"}},"content":{"number":10,"repository":{"nameWithOwner":"arelplane/harbormaster"}},"value":{"name":"In review"}}}}`)
			case projectIssueQuery:
				if v["number"] != float64(501) || v["repo"] != "harbormaster" {
					t.Errorf("wrong issue: %v", v)
				}
				fmt.Fprint(w, `{"data":{"repository":{"issue":{"id":"new"}}}}`)
			case addProjectItem:
				if v["issue"] != "new" || v["project"] != "board" {
					t.Errorf("wrong new item: %v", v)
				}
				fmt.Fprint(w, `{"data":{"addProjectV2ItemById":{"item":{"id":"added"}}}}`)
			case updateProjectStatus:
				if v["project"] != "board" || v["field"] != "field" || v["option"] != "3" || (v["item"] != "item" && v["item"] != "added") {
					t.Errorf("wrong update: %v", v)
				}
				updates.Add(1)
				fmt.Fprintf(w, `{"data":{"updateProjectV2ItemFieldValue":{"projectV2Item":{"id":"%s","value":{"name":"In progress"}}}}}`, v["item"])
			default:
				t.Errorf("unexpected query: %q", body.Query)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/repos/arelplane/harbormaster/issues":
			var body struct {
				Title  string   `json:"title"`
				Body   string   `json:"body"`
				Labels []string `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":   501,
				"title":    body.Title,
				"state":    "open",
				"html_url": "https://github.com/arelplane/harbormaster/issues/501",
				"user":     map[string]string{"login": "pierkeeper-bot"},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/issues/501":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":   501,
				"title":    "Created from idea",
				"state":    "open",
				"html_url": "https://github.com/arelplane/harbormaster/issues/501",
				"user":     map[string]string{"login": "pierkeeper-bot"},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/issues/502":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":       502,
				"title":        "A PR not an issue",
				"state":        "open",
				"pull_request": map[string]any{"url": "x"},
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewGitHubAppClient("12345", "67890", pkcs1PEM, "arelplane/harbormaster")
	if err != nil {
		t.Fatalf("NewGitHubAppClient: %v", err)
	}
	client.SetAPIBase(srv.URL)

	ctx := context.Background()
	issues, err := client.ListIssues(ctx)
	if err != nil {
		t.Fatalf("ListIssues: %v", err)
	}
	if len(issues) != 2 || issues[0].Number != 10 || issues[1].Number != 12 {
		t.Fatalf("ListIssues = %+v, want [10, 12]", issues)
	}
	prs, err := client.ListPullRequests(ctx)
	if err != nil {
		t.Fatalf("ListPullRequests: %v", err)
	}
	if len(prs) != 1 || prs[0].Number != 21 || prs[0].Base.Ref != "staging" {
		t.Fatalf("ListPullRequests = %+v", prs)
	}
	events, err := client.ListIssueEvents(ctx, 10)
	if err != nil {
		t.Fatalf("ListIssueEvents: %v", err)
	}
	if len(events) != 4 || events[0].ID != 1001 || events[1].ID != 1003 || events[2].ID != 1004 || events[3].ID != 1005 {
		t.Fatalf("ListIssueEvents = %+v, want 4 relevant events across 2 pages", events)
	}
	if events[0].Label == nil || events[0].Label.Name != "P1" || events[2].StateReason == nil || *events[2].StateReason != "completed" {
		t.Fatalf("ListIssueEvents fields = %+v", events)
	}
	if n, st, err := client.ProjectItem(ctx, "item"); err != nil || n != 10 || st.Status != "in_review" {
		t.Fatalf("project item: %d %+v %v", n, st, err)
	}
	if issues[0].Project.Status != "ready" || issues[0].Project.At.IsZero() || issues[1].Project.Status != "" {
		t.Fatalf("project read: %+v", issues)
	}
	if err := client.SetProjectStatus(ctx, 10, "ready", "in_progress"); err != nil {
		t.Fatal(err)
	}
	if err := client.SetProjectStatus(ctx, 10, "", "ready"); err != nil {
		t.Fatal(err)
	}
	if err := client.SetProjectStatus(ctx, 10, "in_review", "done"); err == nil {
		t.Fatal("stale move accepted")
	}
	if err := client.SetProjectStatus(ctx, 501, "", "in_progress"); err != nil {
		t.Fatal(err)
	}
	if updates.Load() != 2 || tokenCalls.Load() != 1 {
		t.Fatalf("updates=%d tokens=%d", updates.Load(), tokenCalls.Load())
	}
	created, err := client.CreateIssue(ctx, "Created from idea", "## What it does\n\nTracks ideas.", []string{"enhancement"})
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	if created.Number != 501 || created.HTMLURL != "https://github.com/arelplane/harbormaster/issues/501" {
		t.Fatalf("CreateIssue = %+v", created)
	}
	gotIssue, found, err := client.GetIssue(ctx, 501)
	if err != nil || !found || gotIssue.Number != 501 {
		t.Fatalf("GetIssue(501) = (%+v, %v, %v)", gotIssue, found, err)
	}
	if _, found, err := client.GetIssue(ctx, 502); err != nil || found {
		t.Fatalf("GetIssue(502 PR) = (%v, %v), want (false, nil)", found, err)
	}
	if _, found, err := client.GetIssue(ctx, 999); err != nil || found {
		t.Fatalf("GetIssue(999 missing) = (%v, %v), want (false, nil)", found, err)
	}
}

func TestVerifyGitHubSignature(t *testing.T) {
	secret := "top-secret-webhook"
	body := []byte(`{"action":"opened"}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !VerifyGitHubSignature(secret, body, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyGitHubSignature(secret, body, "sha256=0000") {
		t.Fatal("short signature accepted")
	}
	if VerifyGitHubSignature(secret, []byte(`{"action":"closed"}`), sig) {
		t.Fatal("tampered body accepted")
	}
	if VerifyGitHubSignature("", body, sig) {
		t.Fatal("empty secret accepted")
	}
}

func TestExtractLinkedIssues(t *testing.T) {
	got := ExtractLinkedIssues(
		"arelplane/harbormaster",
		400,
		"Fix #353 and #400 in tracker",
		"Closes #12, resolves https://github.com/arelplane/harbormaster/issues/99. Mentions #77 without closing.",
		"feat/353",
		"staging",
	)
	want := []int32{12, 99, 353}
	if !slices.Equal(got, want) {
		t.Fatalf("ExtractLinkedIssues = %v, want %v", got, want)
	}

	release := ExtractLinkedIssues(
		"arelplane/harbormaster",
		401,
		"Release: December 7",
		"Includes #353 and #354 from staging.",
		"staging",
		"master",
	)
	if wantRel := []int32{353, 354}; !slices.Equal(release, wantRel) {
		t.Fatalf("release PR ExtractLinkedIssues = %v, want %v", release, wantRel)
	}
	if empty := ExtractLinkedIssues("arelplane/harbormaster", 402, "Cleanup", "Resolves https://github.com/other/repo/issues/9", "feat/x", "staging"); len(empty) != 0 {
		t.Fatalf("expected empty linked issues, got %v", empty)
	}
}

func TestGitHubAppClientErrorPaths(t *testing.T) {
	_, pkcs1PEM, _ := generateTestKeys(t)

	// Key validation and repo format failures.
	if _, err := NewGitHubAppClient("1", "2", "not-pem", "arelplane/harbormaster"); err == nil {
		t.Fatal("expected invalid PEM error")
	}
	if _, err := NewGitHubAppClient("1", "2", pkcs1PEM, "invalidrepo"); err == nil {
		t.Fatal("expected invalid repo error")
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	ecPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}))
	if _, err := NewGitHubAppClient("1", "2", ecPEM, "arelplane/harbormaster"); err == nil {
		t.Fatal("expected non-RSA key error")
	}

	// VerifyGitHubSignature missing prefix and bad hex.
	if VerifyGitHubSignature("sec", []byte("x"), "deadbeef") {
		t.Fatal("missing sha256= prefix accepted")
	}
	if VerifyGitHubSignature("sec", []byte("x"), "sha256=zzzz") {
		t.Fatal("invalid hex accepted")
	}

	// REST and GraphQL failure responses.
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/app/installations/2/access_tokens":
			if mode == "token-fail" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("boom"))
				return
			}
			if mode == "token-empty" {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"token":"","expires_at":"2030-01-01T00:00:00Z"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_ok","expires_at":"2030-01-01T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/issues":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("rate limited"))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/arelplane/harbormaster/pulls":
			w.WriteHeader(http.StatusBadGateway)
		case r.URL.Path == "/graphql":
			fmt.Fprint(w, `{"data":{"organization":null},"errors":[{"message":"Projects access denied"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	c1, err := NewGitHubAppClient("1", "2", pkcs1PEM, "arelplane/harbormaster")
	if err != nil {
		t.Fatal(err)
	}
	c1.SetAPIBase(srv.URL)

	mode = "token-fail"
	if _, err := c1.ListIssues(ctx); err == nil {
		t.Fatal("expected token 500 error")
	}
	mode = "token-empty"
	if _, err := c1.ListIssues(ctx); err == nil {
		t.Fatal("expected empty token error")
	}

	mode = "ok"
	if _, err := c1.ListIssues(ctx); err == nil {
		t.Fatal("expected ListIssues 403 error")
	}
	if _, err := c1.ListPullRequests(ctx); err == nil {
		t.Fatal("expected ListPullRequests 502 error")
	}
	if err := c1.SetProjectStatus(ctx, 7, "", "ready"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("GraphQL failure: %v", err)
	}
	if err := c1.SetProjectStatus(ctx, 7, "", "missing"); err == nil {
		t.Fatal("accepted invalid option")
	}
	if _, _, err := c1.doJSON(ctx, http.MethodGet, "https://evil.example/steal", nil, nil); err == nil {
		t.Fatal("expected unexpected URL refusal")
	}
	if _, err := c1.CreateIssue(ctx, "Fail", "body", nil); err == nil {
		t.Fatal("expected CreateIssue 404 error")
	}
	if _, found, err := c1.GetIssue(ctx, 7); err != nil || found {
		t.Fatalf("GetIssue(7 404) = (%v, %v), want (false, nil)", found, err)
	}
	if _, err := c1.ListIssueEvents(ctx, 7); err == nil {
		t.Fatal("expected ListIssueEvents 404 error")
	}
}

func TestFormatGitHubIssueBodyAndLabels(t *testing.T) {
	p1 := "P1"
	muni := "Provincetown"
	feat := Item{
		GetTrackerItemByNumberRow: gen.GetTrackerItemByNumberRow{
			Number:           12,
			Kind:             "feature",
			Title:            "Export permits",
			WhatItDoes:       "Exports all permits as CSV.",
			HowItDoesIt:      "A button on the permits page.",
			Priority:         &p1,
			Areas:            []string{"permits", "platform"},
			ReporterName:     "pete@pierkeeper.com",
			MunicipalityName: &muni,
			PageUrl:          "https://staging.pierkeeper.com/provincetown/admin/permits",
		},
	}
	featBody := FormatGitHubIssueBody(feat)
	for _, want := range []string{"## What it does", "Exports all permits as CSV.", "## How it does it", "A button on the permits page.", "Tracker item #12", "Municipality: Provincetown", "Page: https://staging.pierkeeper.com/provincetown/admin/permits"} {
		if !strings.Contains(featBody, want) {
			t.Fatalf("feature body missing %q:\n%s", want, featBody)
		}
	}
	// The repository is public: the body never names the sender.
	if strings.Contains(featBody, feat.ReporterName) {
		t.Fatalf("feature body names the sender:\n%s", featBody)
	}
	if got := FormatGitHubIssueLabels(feat); !slices.Equal(got, []string{"enhancement", "P1", "permits", "platform"}) {
		t.Fatalf("feature labels = %v", got)
	}

	bug := Item{
		GetTrackerItemByNumberRow: gen.GetTrackerItemByNumberRow{
			Number:                 13,
			Kind:                   "bug",
			Title:                  "Blank map",
			WhatHappened:           "Map is empty.",
			WhatShouldHaveHappened: "Moorings appear.",
			StepsToRecreate:        "Open the harbor map.",
			Areas:                  []string{"maps"},
			ReporterName:           "ops@pierkeeper.com",
		},
	}
	bugBody := FormatGitHubIssueBody(bug)
	for _, want := range []string{"## What happened", "Map is empty.", "## What should have happened", "Moorings appear.", "## Steps to recreate", "Open the harbor map."} {
		if !strings.Contains(bugBody, want) {
			t.Fatalf("bug body missing %q:\n%s", want, bugBody)
		}
	}
	if strings.Contains(bugBody, bug.ReporterName) {
		t.Fatalf("bug body names the sender:\n%s", bugBody)
	}
	if got := FormatGitHubIssueLabels(bug); !slices.Equal(got, []string{"bug", "maps"}) {
		t.Fatalf("bug labels = %v", got)
	}
}
