package api_test

import (
	"context"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestPlatformPeoplePhoneOnlyE2E: the console search finds an account that has a phone and no
// email, by its phone, and shows the phone where the email would be. A name is never blank.
func TestPlatformPeoplePhoneOnlyE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `INSERT INTO identities (phone,display_name) VALUES ('+15085550142','Pat Phone'), ('+15085550143',NULL)`); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super user login: %d", r.StatusCode)
	}
	type person struct {
		Email string `json:"email"`
		Phone string `json:"phone"`
		Name  string `json:"name"`
	}
	find := func(q string) []person {
		t.Helper()
		var out struct {
			Accounts []person `json:"accounts"`
		}
		decode(t, ops.get("/api/v1/admin/platform/people?q="+q), &out)
		return out.Accounts
	}
	got := find("Pat")
	if len(got) != 1 || got[0].Email != "" || got[0].Phone != "+15085550142" || got[0].Name != "Pat Phone" {
		t.Fatalf("by name: %+v", got)
	}
	got = find("5550143")
	if len(got) != 1 || got[0].Phone != "+15085550143" || got[0].Name != "+15085550143" {
		t.Fatalf("by phone, no name: %+v", got)
	}
}
