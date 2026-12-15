package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/api"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSharedDevConsole(t *testing.T) {
	e := setupAPI(t, func(s *api.Server) { s.SharedDevAdmin = true })
	ctx := context.Background()
	check := func(r *http.Response, want int) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("%s: %d want %d", r.Request.URL, r.StatusCode, want)
		}
	}
	c := e.client(t, "")
	check(c.get("/api/v1/auth/me"), 503)
	check(c.get("/api/v1/health"), 200)
	check(c.get("/"), 200)
	pool, err := pgxpool.New(ctx, e.superDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `WITH i AS (INSERT INTO identities(is_platform_admin,status) VALUES(true,'active') RETURNING id)
 INSERT INTO identity_emails(identity_id,email,is_primary) SELECT id,'shared-dev@example.invalid',true FROM i`)
	if err != nil {
		t.Fatal(err)
	}
	for _, town := range []string{"", "ptown"} {
		client := e.client(t, town)
		r := client.get("/api/v1/auth/me")
		var me api.Me
		err = json.NewDecoder(r.Body).Decode(&me)
		r.Body.Close()
		if err != nil || !me.IsPlatformAdmin || me.TwoFactor == nil || me.TwoFactor.Required != "none" {
			t.Fatalf("demo me: %v %+v", err, me)
		}
		if town == "" {
			check(client.get("/api/v1/admin/authorities"), 200)
		} else {
			check(client.get("/api/v1/admin/roles"), 200)
			client.ensureCSRF()
			const path = "/api/v1/admin/vessel-types"
			var vessel struct{ ID string }
			body := obj("name", "Demo skiff", "slug", "demo-skiff", "active", true, "insuranceShow", "never", "insuranceRequired", "optional", "fields", []any{})
			decodeStatus(t, client.post(path, body), 200, &vessel)
			body["name"] = "Renamed demo skiff"
			check(client.put(path+"/"+vessel.ID, body), 200)
			check(deleteReq(client, path+"/"+vessel.ID), 204)
		}
	}
	check(c.post("/api/v1/admin/authorities/activate", obj()), 403)
}
