package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/previewdb"
)

func previewState(t *testing.T, c *client) api.TestLoginState {
	t.Helper()
	r := c.get("/api/v1/auth/test-login")
	defer r.Body.Close()
	var out api.TestLoginState
	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Dev, staging and production never set PreviewSignInEnabled: the endpoint answers 404 there and
// the sign-in page does not offer the demo people.
func TestPreviewSignInIsOffByDefault(t *testing.T) {
	e := setupAPI(t)
	c := e.client(t, "ptown")
	c.ensureCSRF()
	for _, role := range []string{"customer", "admin", "superuser"} {
		expectStatus(t, c.post("/api/v1/auth/preview-sign-in", obj("role", role)), http.StatusNotFound, role)
	}
	expectStatus(t, c.get("/api/v1/auth/me"), http.StatusUnauthorized, "me after the refusals")
	if st := previewState(t, c); st.Preview != nil {
		t.Fatalf("state = %+v, want no preview", st)
	}
}

func TestPreviewSignInRoles(t *testing.T) {
	e := setupAPI(t, func(s *api.Server) { s.PreviewSignInEnabled = true })
	ctx := context.Background()
	pool := superPoolOf(t, e)
	for _, p := range []struct {
		email, role string
		superuser   bool
	}{{previewdb.CustomerEmail, "user", false}, {previewdb.AdminEmail, "admin", false}, {previewdb.SuperuserEmail, "", true}} {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `WITH i AS (INSERT INTO identities(display_name,is_platform_admin) VALUES('Demo',$2) RETURNING id), e AS (INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,$1,true FROM i) SELECT id FROM i`, p.email, p.superuser).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if p.role == "" {
			continue
		}
		if _, err := pool.Exec(ctx, `INSERT INTO users(tenant_id,identity_id,email,role) VALUES($1,$2,$3,$4)`, e.tenantA, id, p.email, p.role); err != nil {
			t.Fatal(err)
		}
	}

	c := e.client(t, "ptown")
	c.ensureCSRF()
	if st := previewState(t, c); st.Preview == nil || !*st.Preview {
		t.Fatalf("state = %+v, want preview", st)
	}
	csrf := c.csrf
	c.csrf = ""
	expectStatus(t, c.post("/api/v1/auth/preview-sign-in", obj("role", "superuser")), http.StatusForbidden, "no CSRF token")
	c.csrf = csrf
	expectStatus(t, c.post("/api/v1/auth/preview-sign-in", obj("role", "owner")), http.StatusBadRequest, "unknown role")

	// One browser changes from person to person. The incidents list is for staff only.
	for _, want := range []struct {
		role, email string
		incidents   int
	}{
		{"customer", previewdb.CustomerEmail, http.StatusForbidden},
		{"admin", previewdb.AdminEmail, http.StatusOK},
		{"superuser", previewdb.SuperuserEmail, http.StatusOK},
		{"customer", previewdb.CustomerEmail, http.StatusForbidden},
	} {
		c.ensureCSRF()
		r := c.post("/api/v1/auth/preview-sign-in", obj("role", want.role))
		var me api.Me
		if err := json.NewDecoder(r.Body).Decode(&me); err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK || me.Email != want.email || me.IsPlatformAdmin != (want.role == "superuser") {
			t.Fatalf("%s: status %d, me %+v", want.role, r.StatusCode, me)
		}
		expectStatus(t, c.get("/api/v1/admin/incidents"), want.incidents, want.role+" reads the incidents")
	}
}
