package api_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

// TestComplianceE2E drives the compliance section over HTTP (#266): only a super user reaches
// it; the super user rules refuse with a message; the program, a review and an evidence file
// round-trip.
func TestComplianceE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var opsID string
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&opsID); err != nil {
		t.Fatal(err)
	}

	// A municipal admin is refused (AC 1).
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	for _, path := range []string{"/api/v1/admin/compliance/overview", "/api/v1/admin/compliance/program", "/api/v1/admin/platform/people"} {
		if r := boss.get(path); r.StatusCode != 403 {
			t.Fatalf("municipal admin %s: %d, want 403", path, r.StatusCode)
		}
	}
	if r := boss.put("/api/v1/admin/compliance/emails", obj("enabled", true)); r.StatusCode != 403 {
		t.Fatalf("municipal admin turns the compliance emails on: %d, want 403", r.StatusCode)
	}

	// Dates relative to today in Massachusetts, so the test does not age.
	ny, _ := time.LoadLocation("America/New_York")
	today := time.Now().In(ny).Format("2006-01-02")
	nextYear := time.Now().In(ny).AddDate(1, 0, 0).Format("2006-01-02")

	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("super user login: %d", r.StatusCode)
	}

	// Search, then promote the municipal admin; they get an email (AC 2).
	var page struct {
		Accounts []struct {
			Id, Email string
			SuperUser bool
		}
	}
	decode(t, ops.get("/api/v1/admin/platform/people?q=boss"), &page)
	found := page.Accounts
	if len(found) != 1 || found[0].Email != "boss@ptown.test" || found[0].SuperUser {
		t.Fatalf("search: %+v", found)
	}
	bossID := found[0].Id
	var person struct {
		SuperUser bool
		Status    string
	}
	decode(t, ops.put("/api/v1/admin/platform/people/"+bossID+"/super-user", obj("superUser", true)), &person)
	if !person.SuperUser {
		t.Fatalf("promote: %+v", person)
	}
	if mail := e.mail.to("boss@ptown.test"); len(mail) == 0 || !strings.Contains(mail[len(mail)-1].Subject, "super user") {
		t.Fatalf("no super user email: %+v", mail)
	}

	// The rules refuse with a message the page can show (AC 3).
	var refusal struct{ Message string }
	r := ops.put("/api/v1/admin/platform/people/"+opsID+"/super-user", obj("superUser", false))
	if r.StatusCode != 409 {
		t.Fatalf("own role: %d", r.StatusCode)
	}
	decode(t, r, &refusal)
	if !strings.Contains(refusal.Message, "your own super user role") {
		t.Fatalf("own role message: %q", refusal.Message)
	}
	if r := ops.put("/api/v1/admin/platform/people/"+opsID+"/status", obj("status", "deactivated")); r.StatusCode != 409 {
		t.Fatalf("own account: %d", r.StatusCode)
	}

	// The compliance emails are off at first. A super user turns them on and off. A municipal
	// admin cannot.
	var emails struct{ EmailsEnabled bool }
	decode(t, ops.get("/api/v1/admin/compliance/program"), &emails)
	if emails.EmailsEnabled {
		t.Fatal("the compliance emails are on before a super user turns them on")
	}
	decode(t, ops.put("/api/v1/admin/compliance/emails", obj("enabled", true)), &emails)
	if !emails.EmailsEnabled {
		t.Fatal("turn the compliance emails on: still off")
	}
	decode(t, ops.put("/api/v1/admin/compliance/emails", obj("enabled", false)), &emails)
	if emails.EmailsEnabled {
		t.Fatal("turn the compliance emails off: still on")
	}
	decode(t, ops.get("/api/v1/admin/compliance/program"), &emails)
	if emails.EmailsEnabled {
		t.Fatal("the program reads the compliance emails as on after they were turned off")
	}

	// The program saves and reads back (AC 5); the backup cannot lose the role (AC 4).
	var prog struct {
		LegalEntity  string
		BackupId     *string
		SuperUsers   []struct{ Id, Name string }
		Reviews      []struct{ Notes string }
		NextReviewOn *string
	}
	decode(t, ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "Menantic Aviation LLC", "responsibleId", opsID, "backupId", bossID, "adoptedOn", today)), &prog)
	if prog.LegalEntity != "Menantic Aviation LLC" || prog.BackupId == nil || *prog.BackupId != bossID || len(prog.SuperUsers) != 2 {
		t.Fatalf("program: %+v", prog)
	}
	r = ops.put("/api/v1/admin/platform/people/"+bossID+"/super-user", obj("superUser", false))
	if r.StatusCode != 409 {
		t.Fatalf("backup's role: %d", r.StatusCode)
	}
	decode(t, r, &refusal)
	if !strings.Contains(refusal.Message, "backup") {
		t.Fatalf("backup message: %q", refusal.Message)
	}
	// The refusal names the field replacementId, so the page asks for the new backup. The
	// list shows each person's program role before any change.
	var named struct{ Message, Field string }
	r = ops.put("/api/v1/admin/platform/people/"+bossID+"/status", obj("status", "deactivated", "replacementId", opsID))
	if r.StatusCode != 409 {
		t.Fatalf("the responsible person as the new backup: %d", r.StatusCode)
	}
	decode(t, r, &named)
	if named.Field != "replacementId" || !strings.Contains(named.Message, "two different people") {
		t.Fatalf("replacement refusal: %+v", named)
	}
	var withRoles struct {
		Accounts []struct {
			Id          string
			ProgramRole *string
		}
	}
	decode(t, ops.get("/api/v1/admin/platform/people?filter=super_users"), &withRoles)
	roleOf := map[string]string{}
	for _, p := range withRoles.Accounts {
		if p.ProgramRole != nil {
			roleOf[p.Id] = *p.ProgramRole
		}
	}
	if roleOf[opsID] != "responsible" || roleOf[bossID] != "backup" || len(roleOf) != 2 {
		t.Fatalf("program roles: %v", roleOf)
	}
	var bad struct{ Message, Field string }
	r = ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "", "responsibleId", opsID))
	if r.StatusCode != 400 {
		t.Fatalf("empty entity: %d", r.StatusCode)
	}
	decode(t, r, &bad)
	if bad.Field != "legalEntity" {
		t.Fatalf("empty entity field: %+v", bad)
	}

	// A review moves the next review date (AC 6).
	decode(t, ops.post("/api/v1/admin/compliance/reviews", obj("reviewedOn", today, "nextReviewOn", nextYear,
		"answers", obj("program_text", true), "notes", "First review.")), &prog)
	if len(prog.Reviews) != 1 || prog.Reviews[0].Notes != "First review." || prog.NextReviewOn == nil || *prog.NextReviewOn != nextYear {
		t.Fatalf("review: %+v", prog)
	}

	// Evidence with a PDF: add, open, delete (AC 7).
	pdf := []byte("%PDF-1.4 synthetic evidence")
	up := uploadTo(ops, "/api/v1/admin/compliance/evidence", "application/pdf", "filevault.pdf", pdf,
		map[string]string{"requirement": "17.04(5)", "title": "FileVault on", "recordedOn": today})
	if up.StatusCode != 200 {
		t.Fatalf("add evidence: %d", up.StatusCode)
	}
	var ev struct {
		Id       string
		HasFile  bool
		Filename string
	}
	decode(t, up, &ev)
	if !ev.HasFile || ev.Filename != "filevault.pdf" {
		t.Fatalf("evidence: %+v", ev)
	}
	file := ops.get("/api/v1/admin/compliance/evidence/" + ev.Id + "/file")
	body, _ := io.ReadAll(file.Body)
	file.Body.Close()
	if file.StatusCode != 200 || string(body) != string(pdf) || file.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("open file: %d %q", file.StatusCode, body)
	}
	bad = struct{ Message, Field string }{}
	r = uploadTo(ops, "/api/v1/admin/compliance/evidence", "application/pdf", "x.bin", []byte{0, 1, 2},
		map[string]string{"requirement": "17.04(5)", "title": "x", "recordedOn": today})
	if r.StatusCode != 400 {
		t.Fatalf("bad file type: %d", r.StatusCode)
	}
	decode(t, r, &bad)
	if bad.Field != "file" {
		t.Fatalf("bad file field: %+v", bad)
	}
	if r := ops.del("/api/v1/admin/compliance/evidence/" + ev.Id); r.StatusCode != 204 {
		t.Fatalf("delete evidence: %d", r.StatusCode)
	}
	if r := ops.get("/api/v1/admin/compliance/evidence/" + ev.Id + "/file"); r.StatusCode != 404 {
		t.Fatalf("deleted file: %d", r.StatusCode)
	}

	// The Overview lists the requirements (AC 8).
	var ov struct {
		Today string
		Items []struct{ Key, State, Link string }
	}
	decode(t, ops.get("/api/v1/admin/compliance/overview"), &ov)
	states := map[string]string{}
	for _, it := range ov.Items {
		states[it.Key] = it.State
	}
	if states["program.people"] != "ok" || states["program.adopted"] != "ok" || states["program.review"] != "ok" || states["drill"] != "missing" {
		t.Fatalf("overview: %v", states)
	}
}

// TestComplianceRefusalsE2E covers the refusals the pages show, the unknown ids, and the
// account status round trip.
func TestComplianceRefusalsE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (password_hash,is_platform_admin,status)
		VALUES ($1,true,'active') RETURNING id) INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i`, hash); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	status := func(name string, r *http.Response, want int, field string) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("%s: %d, want %d", name, r.StatusCode, want)
		}
		if field != "" {
			var body struct{ Message, Field string }
			decode(t, r, &body)
			if body.Field != field || body.Message == "" {
				t.Fatalf("%s: %+v, want field %s", name, body, field)
			}
		}
	}
	unknown := uuid.NewString()
	status("long query", ops.get("/api/v1/admin/platform/people?q="+strings.Repeat("a", 101)), 400, "q")
	status("unknown account role", ops.put("/api/v1/admin/platform/people/"+unknown+"/super-user", obj("superUser", true)), 404, "")
	status("unknown account status", ops.put("/api/v1/admin/platform/people/"+unknown+"/status", obj("status", "deactivated")), 404, "")

	// Deactivate and reactivate the municipal admin.
	var bossID string
	if err := e.superPool.QueryRow(ctx, `SELECT identity_id::text FROM identity_emails WHERE email=$1`, e.adminEmail).Scan(&bossID); err != nil {
		t.Fatal(err)
	}
	var p struct{ Status string }
	decode(t, ops.put("/api/v1/admin/platform/people/"+bossID+"/status", obj("status", "deactivated")), &p)
	if p.Status != "deactivated" {
		t.Fatalf("deactivate: %+v", p)
	}
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 401 {
		t.Fatalf("a deactivated account signed in: %d", r.StatusCode)
	}
	status("promote a deactivated account", ops.put("/api/v1/admin/platform/people/"+bossID+"/super-user", obj("superUser", true)), 409, "")
	decode(t, ops.put("/api/v1/admin/platform/people/"+bossID+"/status", obj("status", "active")), &p)
	if p.Status != "active" {
		t.Fatalf("reactivate: %+v", p)
	}

	// Dates the server cannot read, and rules it refuses.
	status("program adopted date", ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "X", "adoptedOn", "11/02/2026")), 400, "adoptedOn")
	status("program next date", ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "X", "nextReviewOn", "soon")), 400, "nextReviewOn")
	status("program unknown person", ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "X", "responsibleId", unknown)), 400, "responsibleId")
	status("review date", ops.post("/api/v1/admin/compliance/reviews", obj("reviewedOn", "yesterday", "nextReviewOn", "2027-01-01", "answers", obj())), 400, "reviewedOn")
	status("review next date", ops.post("/api/v1/admin/compliance/reviews", obj("reviewedOn", "2026-01-01", "nextReviewOn", "x", "answers", obj())), 400, "nextReviewOn")
	status("review rule", ops.post("/api/v1/admin/compliance/reviews", obj("reviewedOn", "2026-01-01", "nextReviewOn", "2025-01-01", "answers", obj())), 400, "nextReviewOn")

	// Evidence: the list, an entry with no file, the refusals, the unknown ids.
	status("evidence date", uploadTo(ops, "/api/v1/admin/compliance/evidence", "application/pdf", "a.pdf", []byte("%PDF-1.4"),
		map[string]string{"requirement": "17.04(5)", "title": "x", "recordedOn": "tomorrow"}), 400, "recordedOn")
	status("evidence next date", uploadTo(ops, "/api/v1/admin/compliance/evidence", "application/pdf", "a.pdf", []byte("%PDF-1.4"),
		map[string]string{"requirement": "17.04(5)", "title": "x", "recordedOn": "2026-01-01", "nextReviewOn": "later"}), 400, "nextReviewOn")
	status("evidence title", uploadTo(ops, "/api/v1/admin/compliance/evidence", "application/pdf", "a.pdf", []byte("%PDF-1.4"),
		map[string]string{"requirement": "17.04(5)", "recordedOn": "2026-01-01"}), 400, "title")
	req, _ := http.NewRequest(http.MethodPost, ops.base+"/api/v1/admin/compliance/evidence", strings.NewReader("not a form"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.Header.Set("X-CSRF-Token", ops.csrf)
	r, err := ops.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	status("unreadable form", r, 400, "file")

	noFile := uploadTo(ops, "/api/v1/admin/compliance/evidence", "text/plain", "", nil,
		map[string]string{"requirement": "17.03(2)(f)", "title": "Railway DPA signed", "recordedOn": "2026-01-01", "nextReviewOn": "2027-01-01"})
	var ev struct {
		Id           string
		HasFile      bool
		NextReviewOn string
	}
	decode(t, noFile, &ev)
	var list []struct{ Id, Title string }
	decode(t, ops.get("/api/v1/admin/compliance/evidence"), &list)
	listed := false
	for _, it := range list {
		listed = listed || (it.Id == ev.Id && it.Title == "Railway DPA signed")
	}
	if !listed || ev.HasFile || ev.NextReviewOn != "2027-01-01" {
		t.Fatalf("list: %+v %+v", list, ev)
	}
	status("file of an entry with none", ops.get("/api/v1/admin/compliance/evidence/"+ev.Id+"/file"), 404, "")
	status("file of a bad id", ops.get("/api/v1/admin/compliance/evidence/not-a-uuid/file"), 404, "")
	status("delete unknown", ops.del("/api/v1/admin/compliance/evidence/"+unknown), 404, "")

	// A municipal admin cannot add evidence or open a file either.
	boss = e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	status("admin adds evidence", uploadTo(boss, "/api/v1/admin/compliance/evidence", "application/pdf", "a.pdf", []byte("%PDF-1.4"),
		map[string]string{"requirement": "17.04(5)", "title": "x", "recordedOn": "2026-01-01"}), 403, "")
	status("admin opens a file", boss.get("/api/v1/admin/compliance/evidence/"+ev.Id+"/file"), 403, "")
}

// TestComplianceProvidersDevicesE2E covers step 2 over HTTP (AC 10, AC 11).
func TestComplianceProvidersDevicesE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	hash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	var opsID string
	if err := e.superPool.QueryRow(ctx, `WITH i AS (INSERT INTO identities (password_hash,display_name,is_platform_admin,status)
		VALUES ($1,'Olive Ops',true,'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id,email,is_primary,verified_at) SELECT id,'ops@harbor.app',true,now() FROM i) SELECT id::text FROM i`, hash).Scan(&opsID); err != nil {
		t.Fatal(err)
	}
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	ny, _ := time.LoadLocation("America/New_York")
	today := time.Now().In(ny).Format("2006-01-02")
	nextYear := time.Now().In(ny).AddDate(1, 0, 0).Format("2006-01-02")
	expect := func(name string, r *http.Response, want int, field string) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("%s: %d, want %d", name, r.StatusCode, want)
		}
		if field != "" {
			var b struct{ Field string }
			decode(t, r, &b)
			if b.Field != field {
				t.Fatalf("%s: field %q, want %q", name, b.Field, field)
			}
		}
	}

	// Providers.
	var prov struct {
		Id            string
		Name          string
		TermsAccepted bool
		Links         []struct{ Label, Url string }
		NextReviewOn  string
	}
	decode(t, ops.post("/api/v1/admin/compliance/providers", obj("name", "Acme Mail", "termsAccepted", false, "actions", "Request the Deft SOC 2.",
		"links", []any{obj("label", "DPA", "url", "https://postmarkapp.com/dpa")}, "reviewedOn", today, "nextReviewOn", nextYear)), &prov)
	if prov.Name != "Acme Mail" || prov.TermsAccepted || len(prov.Links) != 1 || prov.NextReviewOn != nextYear {
		t.Fatalf("add provider: %+v", prov)
	}
	expect("duplicate", ops.post("/api/v1/admin/compliance/providers", obj("name", "Acme Mail", "termsAccepted", true, "links", []any{})), 409, "")
	expect("bad link", ops.post("/api/v1/admin/compliance/providers", obj("name", "X", "termsAccepted", true, "links", []any{obj("label", "a", "url", "ftp://x")})), 400, "links")
	expect("bad date", ops.post("/api/v1/admin/compliance/providers", obj("name", "X", "termsAccepted", true, "links", []any{}, "reviewedOn", "x")), 400, "reviewedOn")
	decode(t, ops.put("/api/v1/admin/compliance/providers/"+prov.Id, obj("name", "ignored", "termsAccepted", true, "links", []any{},
		"reviewedOn", today, "nextReviewOn", nextYear)), &prov)
	if prov.Name != "Acme Mail" || !prov.TermsAccepted {
		t.Fatalf("update provider: %+v", prov)
	}
	expect("update bad date", ops.put("/api/v1/admin/compliance/providers/"+prov.Id, obj("name", "x", "termsAccepted", true, "links", []any{}, "nextReviewOn", "x")), 400, "nextReviewOn")
	expect("update unknown", ops.put("/api/v1/admin/compliance/providers/"+uuid.NewString(), obj("name", "x", "termsAccepted", true, "links", []any{})), 404, "")
	var providers []struct{ Name string }
	decode(t, ops.get("/api/v1/admin/compliance/providers"), &providers)
	// Migration 0102's five providers, and Acme Mail.
	if len(providers) != 6 {
		t.Fatalf("providers: %+v", providers)
	}

	// Devices.
	var dev struct {
		Id, Name, OwnerName, NextCheckOn string
		FirewallOn                       bool
	}
	device := func(firewall bool) map[string]any {
		return obj("ownerId", opsID, "name", "Olive's laptop", "operatingSystem", "macOS", "diskEncrypted", true, "automaticUpdates", true,
			"firewallOn", firewall, "malwareProtection", true, "checkedOn", today, "nextCheckOn", nextYear)
	}
	decode(t, ops.post("/api/v1/admin/compliance/devices", device(false)), &dev)
	if dev.Name != "Olive's laptop" || dev.OwnerName != "Olive Ops" || dev.FirewallOn {
		t.Fatalf("add device: %+v", dev)
	}
	var overview struct{ Items []struct{ Key, State, Action string } }
	decode(t, ops.get("/api/v1/admin/compliance/overview"), &overview)
	found := false
	for _, it := range overview.Items {
		if it.Key == "device."+dev.Id {
			found = it.State == "missing" && strings.Contains(it.Action, "turn on the firewall")
		}
	}
	if !found {
		t.Fatalf("the failed check is not an action: %+v", overview.Items)
	}
	decode(t, ops.put("/api/v1/admin/compliance/devices/"+dev.Id, device(true)), &dev)
	if !dev.FirewallOn || dev.OwnerName != "Olive Ops" {
		t.Fatalf("update device: %+v", dev)
	}
	bad := device(true)
	bad["checkedOn"] = "x"
	expect("device date", ops.post("/api/v1/admin/compliance/devices", bad), 400, "checkedOn")
	bad = device(true)
	bad["nextCheckOn"] = "x"
	expect("device next date", ops.put("/api/v1/admin/compliance/devices/"+dev.Id, bad), 400, "nextCheckOn")
	bad = device(true)
	bad["ownerId"] = uuid.NewString()
	expect("device owner", ops.post("/api/v1/admin/compliance/devices", bad), 400, "ownerId")
	expect("update unknown device", ops.put("/api/v1/admin/compliance/devices/"+uuid.NewString(), device(true)), 404, "")
	var devices []struct{ Id string }
	decode(t, ops.get("/api/v1/admin/compliance/devices"), &devices)
	if len(devices) != 1 {
		t.Fatalf("devices: %+v", devices)
	}
	expect("delete device", ops.del("/api/v1/admin/compliance/devices/"+dev.Id), 204, "")
	expect("delete again", ops.del("/api/v1/admin/compliance/devices/"+dev.Id), 404, "")

	// A municipal admin is refused.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	expect("admin providers", boss.get("/api/v1/admin/compliance/providers"), 403, "")
	expect("admin devices", boss.get("/api/v1/admin/compliance/devices"), 403, "")
}

// TestComplianceTrainingOffboardingIncidentsE2E covers step 3 over HTTP (AC 12-14).
func TestComplianceTrainingOffboardingIncidentsE2E(t *testing.T) {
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
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	ny, _ := time.LoadLocation("America/New_York")
	today := time.Now().In(ny).Format("2006-01-02")
	expect := func(name string, r *http.Response, want int, field string) {
		t.Helper()
		defer r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("%s: %d, want %d", name, r.StatusCode, want)
		}
		if field != "" {
			var b struct{ Field string }
			decode(t, r, &b)
			if b.Field != field {
				t.Fatalf("%s: field %q, want %q", name, b.Field, field)
			}
		}
	}

	// Training (AC 12).
	var tr struct {
		BriefingVersion string
		People          []struct {
			Name, State string
			ConfirmedOn *string
		}
	}
	decode(t, ops.get("/api/v1/admin/compliance/training"), &tr)
	if tr.BriefingVersion == "" || len(tr.People) != 1 || tr.People[0].State != "missing" {
		t.Fatalf("training before: %+v", tr)
	}
	expect("old briefing", ops.post("/api/v1/admin/compliance/training", obj("briefingVersion", "1999-01")), 400, "briefingVersion")
	decode(t, ops.post("/api/v1/admin/compliance/training", obj("briefingVersion", tr.BriefingVersion)), &tr)
	if tr.People[0].State != "ok" || tr.People[0].ConfirmedOn == nil || *tr.People[0].ConfirmedOn != today {
		t.Fatalf("training after: %+v", tr)
	}

	// Offboarding (AC 13). Migration 0103 adds Seth's record.
	var list struct {
		Steps   []struct{ Key, Text string }
		Records []struct {
			Id, PersonName string
			Steps          map[string]string
			CompletedOn    *string
		}
	}
	decode(t, ops.get("/api/v1/admin/compliance/offboarding"), &list)
	if len(list.Steps) != 9 || len(list.Records) != 1 || list.Records[0].PersonName != "Seth Webster" || list.Records[0].Steps["github"] != "done" {
		t.Fatalf("offboarding list: %+v", list)
	}
	expect("no name", ops.post("/api/v1/admin/compliance/offboarding", obj("personName", "", "startedOn", today)), 400, "personName")
	expect("bad date", ops.post("/api/v1/admin/compliance/offboarding", obj("personName", "X", "startedOn", "x")), 400, "startedOn")
	var rec struct {
		Id          string
		Steps       map[string]string
		CompletedOn *string
	}
	decode(t, ops.post("/api/v1/admin/compliance/offboarding", obj("personName", "Casey Contractor", "personEmail", "casey@x.test", "startedOn", today)), &rec)
	if rec.Steps["railway"] != "open" || rec.CompletedOn != nil {
		t.Fatalf("start: %+v", rec)
	}
	all := map[string]any{}
	for _, st := range list.Steps {
		all[st.Key] = "not_applicable"
	}
	all["github"] = "done"
	decode(t, ops.put("/api/v1/admin/compliance/offboarding/"+rec.Id, obj("steps", all, "notes", "Contract ended.")), &rec)
	if rec.CompletedOn == nil || *rec.CompletedOn != today {
		t.Fatalf("complete: %+v", rec)
	}
	expect("unknown step", ops.put("/api/v1/admin/compliance/offboarding/"+rec.Id, obj("steps", obj("nope", "done"))), 400, "steps")
	expect("unknown record", ops.put("/api/v1/admin/compliance/offboarding/"+uuid.NewString(), obj("steps", all)), 404, "")

	// Incidents and drills (AC 14).
	expect("bad kind", ops.post("/api/v1/admin/compliance/incidents", obj("kind", "drill", "occurredOn", today, "title", "", "personalInfoInvolved", false)), 400, "title")
	expect("bad date", ops.post("/api/v1/admin/compliance/incidents", obj("kind", "drill", "occurredOn", "x", "title", "x", "personalInfoInvolved", false)), 400, "occurredOn")
	var inc struct{ Id, Kind, Title string }
	decode(t, ops.post("/api/v1/admin/compliance/incidents", obj("kind", "drill", "occurredOn", today, "title", "Lost license document",
		"participants", "Olive", "actions", "Called the backup.", "personalInfoInvolved", false)), &inc)
	if inc.Kind != "drill" || inc.Title != "Lost license document" {
		t.Fatalf("drill: %+v", inc)
	}
	var incidents []struct{ Id string }
	decode(t, ops.get("/api/v1/admin/compliance/incidents"), &incidents)
	if len(incidents) != 1 {
		t.Fatalf("incidents: %+v", incidents)
	}
	var ov struct{ Items []struct{ Key, State string } }
	decode(t, ops.get("/api/v1/admin/compliance/overview"), &ov)
	for _, it := range ov.Items {
		if it.Key == "drill" && it.State != "ok" {
			t.Fatalf("the drill row after a drill: %s", it.State)
		}
	}

	// A municipal admin is refused.
	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	for _, path := range []string{"/api/v1/admin/compliance/training", "/api/v1/admin/compliance/offboarding", "/api/v1/admin/compliance/incidents"} {
		expect("admin "+path, boss.get(path), 403, "")
	}
}

// TestComplianceMonitoringE2E: the program's legal and contact fields, and the automatic
// monitoring's findings and their review over HTTP.
func TestComplianceMonitoringE2E(t *testing.T) {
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
	ops := e.anon(t, "")
	if r := ops.post("/api/v1/auth/login", obj("email", "ops@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	ny, _ := time.LoadLocation("America/New_York")
	today := time.Now().In(ny).Format("2006-01-02")

	// The legal confirmation and the contacts.
	var bad struct{ Field string }
	r := ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "Menantic Aviation LLC", "legalConfirmedOn", "x"))
	if r.StatusCode != 400 {
		t.Fatalf("bad legal date: %d", r.StatusCode)
	}
	decode(t, r, &bad)
	if bad.Field != "legalConfirmedOn" {
		t.Fatalf("field: %+v", bad)
	}
	var prog struct{ LegalConfirmedBy, CounselContact, MunicipalContacts string }
	decode(t, ops.put("/api/v1/admin/compliance/program", obj("legalEntity", "Menantic Aviation LLC", "legalConfirmedOn", today, "legalConfirmedBy", "Firm LLP",
		"legalNotes", "Applies.", "backupContact", "555-0100", "counselContact", "555-0101", "municipalContacts", "Provincetown: the harbormaster")), &prog)
	if prog.LegalConfirmedBy != "Firm LLP" || prog.MunicipalContacts != "Provincetown: the harbormaster" {
		t.Fatalf("program: %+v", prog)
	}

	// Bulk document access today: one finding, an email, and the review. The email needs the
	// switch of the compliance emails, which is off at first.
	if r := ops.put("/api/v1/admin/compliance/emails", obj("enabled", true)); r.StatusCode != 200 {
		t.Fatalf("turn the compliance emails on: %d", r.StatusCode)
	}
	for i := 0; i <= 25; i++ {
		if _, err := e.superPool.Exec(ctx, `INSERT INTO activity_feed (tenant_id, kind, category, prominence, actor_kind, actor_name, summary)
			VALUES ($1, 'document.downloaded', 'vessels', 'major', 'staff', 'Boss Admin', 'synthetic')`, e.tenantID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := e.compliance.RunMonitoring(ctx); err != nil || n != 1 {
		t.Fatalf("monitoring: %d %v", n, err)
	}
	if mail := e.mail.to("ops@harbor.app"); len(mail) == 0 || !strings.Contains(mail[len(mail)-1].Subject, "1 finding(s) to review") {
		t.Fatalf("finding email: %+v", mail)
	}
	var mon struct {
		Thresholds struct{ DocumentsPerDay int }
		Findings   []struct {
			Id, Summary string
			ReviewedOn  *string
		}
		Records []struct{ Title string }
	}
	decode(t, ops.get("/api/v1/admin/compliance/monitoring"), &mon)
	if mon.Thresholds.DocumentsPerDay != 25 || len(mon.Findings) != 1 || !strings.Contains(mon.Findings[0].Summary, "Boss Admin opened 26 documents") || len(mon.Records) != 1 {
		t.Fatalf("monitoring: %+v", mon)
	}
	r = ops.post("/api/v1/admin/compliance/monitoring/"+mon.Findings[0].Id+"/review", obj("note", " "))
	if r.StatusCode != 400 {
		t.Fatalf("empty note: %d", r.StatusCode)
	}
	r.Body.Close()
	var f struct{ ReviewedOn *string }
	decode(t, ops.post("/api/v1/admin/compliance/monitoring/"+mon.Findings[0].Id+"/review", obj("note", "Expected: renewals.")), &f)
	if f.ReviewedOn == nil || *f.ReviewedOn != today {
		t.Fatalf("review: %+v", f)
	}
	if r := ops.post("/api/v1/admin/compliance/monitoring/"+uuid.NewString()+"/review", obj("note", "x")); r.StatusCode != 404 {
		t.Fatalf("unknown finding: %d", r.StatusCode)
	}

	boss := e.anon(t, "ptown")
	if r := boss.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}
	if r := boss.get("/api/v1/admin/compliance/monitoring"); r.StatusCode != 403 {
		t.Fatalf("admin monitoring: %d", r.StatusCode)
	}
}
