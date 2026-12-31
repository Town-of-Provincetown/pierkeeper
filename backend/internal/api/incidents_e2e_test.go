package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func createIncidentTestAdmin(t *testing.T, e *mapEnv, slug, name, email, displayName string) (uuid.UUID, *client) {
	t.Helper()
	ctx := context.Background()
	var tid uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		INSERT INTO tenants (slug, name) VALUES ($1, $2)
		ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name
		RETURNING id`, slug, name).Scan(&tid); err != nil {
		t.Fatalf("insert tenant %s: %v", slug, err)
	}
	hash, err := auth.Hash("supersecret12")
	if err != nil {
		t.Fatal(err)
	}
	var identID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
			VALUES ($1, $2, false, 'active') RETURNING id
		),
		em AS (
			INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
			SELECT id, $3, true, now() FROM i
		)
		SELECT id FROM i`, hash, displayName, email).Scan(&identID); err != nil {
		t.Fatalf("insert admin identity %s: %v", email, err)
	}
	if _, err := e.superPool.Exec(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, $3, 'admin', 'active')`, tid, identID, email); err != nil {
		t.Fatalf("insert admin membership %s: %v", email, err)
	}
	c := e.anon(t, slug)
	c.ensureCSRF()
	if r := c.post("/api/v1/auth/login", obj("email", email, "password", "supersecret12")); r.StatusCode != 200 {
		t.Fatalf("login admin %s: %d", email, r.StatusCode)
	} else {
		r.Body.Close()
	}
	return tid, c
}

type uploadSpec struct {
	FieldName   string
	Filename    string
	ContentType string
	Data        []byte
}

func uploadIncidentMultipart(c *client, path string, fields map[string]string, files []uploadSpec) *http.Response {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for _, f := range files {
		h := make(textproto.MIMEHeader)
		fn := f.FieldName
		if fn == "" {
			fn = "files"
		}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fn, f.Filename))
		h.Set("Content-Type", f.ContentType)
		fw, err := mw.CreatePart(h)
		if err != nil {
			c.t.Fatalf("create multipart file part: %v", err)
		}
		_, _ = fw.Write(f.Data)
	}
	_ = mw.Close()
	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		c.t.Fatalf("new multipart request %s: %v", path, err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	c.extra(req)
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("POST multipart %s: %v", path, err)
	}
	return resp
}

type testEvidenceAttachment struct {
	ID                string  `json:"id"`
	EntityType        string  `json:"entityType"`
	EntityID          string  `json:"entityId"`
	Kind              string  `json:"kind"`
	Caption           string  `json:"caption"`
	OriginalFilename  string  `json:"originalFilename"`
	ContentType       string  `json:"contentType"`
	CollectedByName   string  `json:"collectedByName"`
	CollectedLocation string  `json:"collectedLocation"`
	EvidenceTag       string  `json:"evidenceTag"`
	DownloadUrl       *string `json:"downloadUrl"`
	ThumbUrl          *string `json:"thumbUrl"`
}

type testLogEntry struct {
	ID              string                   `json:"id"`
	EntryType       string                   `json:"entryType"`
	OccurredAt      time.Time                `json:"occurredAt"`
	RecordedAt      time.Time                `json:"recordedAt"`
	Note            string                   `json:"note"`
	LocationText    string                   `json:"locationText"`
	LocationLat     *float64                 `json:"locationLat"`
	LocationLng     *float64                 `json:"locationLng"`
	AuthorName      string                   `json:"authorName"`
	CorrectsEntryID *string                  `json:"correctsEntryId"`
	SupersededAt    *time.Time               `json:"supersededAt"`
	SupersededByID  *string                  `json:"supersededById"`
	Subjects        []map[string]any         `json:"subjects"`
	Attachments     []testEvidenceAttachment `json:"attachments"`
	Incidents       []struct {
		ID             string `json:"id"`
		IncidentNumber string `json:"incidentNumber"`
	} `json:"incidents"`
}

type testIncidentDetail struct {
	ID                    string                   `json:"id"`
	IncidentNumber        string                   `json:"incidentNumber"`
	Title                 string                   `json:"title"`
	IncidentType          string                   `json:"incidentType"`
	Status                string                   `json:"status"`
	OccurredAt            time.Time                `json:"occurredAt"`
	LocationText          string                   `json:"locationText"`
	WeatherText           string                   `json:"weatherText"`
	ResponsibleName       string                   `json:"responsibleName"`
	InvolvedPeople        []map[string]any         `json:"involvedPeople"`
	SelectedAttachmentIDs []string                 `json:"selectedAttachmentIds"`
	Narrative             string                   `json:"narrative"`
	Entries               []testLogEntry           `json:"entries"`
	Attachments           []testEvidenceAttachment `json:"attachments"`
	CustodyTransfers      []struct {
		ID            string  `json:"id"`
		AttachmentID  *string `json:"attachmentId"`
		ItemLabel     string  `json:"itemLabel"`
		FromCustodian string  `json:"fromCustodian"`
		ToCustodian   string  `json:"toCustodian"`
	} `json:"custodyTransfers"`
	Reports []struct {
		ID            string                   `json:"id"`
		VersionNumber int                      `json:"versionNumber"`
		ReportKind    string                   `json:"reportKind"`
		Title         string                   `json:"title"`
		Narrative     string                   `json:"narrative"`
		Timeline      []map[string]any         `json:"timeline"`
		Evidence      []testEvidenceAttachment `json:"evidence"`
		Custody       []map[string]any         `json:"custody"`
		FiledByName   string                   `json:"filedByName"`
	} `json:"reports"`
	Shares []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"shares"`
}

func TestIncidentsLogbookWorkflowIsolationAndSharingE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	// Primary admin (ptown) + second officer (ptown) + wellfleet & truro towns + a customer.
	adminA := e.client(t, "ptown")
	adminA.ensureCSRF()
	if r := adminA.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("adminA login: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	_, officer2 := createIncidentTestAdmin(t, e, "ptown", "Provincetown", "officer2@ptown.test", "Deputy Dana")
	wellfleetID, adminB := createIncidentTestAdmin(t, e, "wellfleet", "Wellfleet", "chief@wellfleet.test", "Chief Brady")
	truroID, adminC := createIncidentTestAdmin(t, e, "truro", "Truro", "harbor@truro.test", "Harbor Tim")

	// Customer in ptown: never notified and gets 403 on all staff log/incident routes.
	cust := e.anon(t, "ptown")
	if r := cust.post("/api/v1/auth/register", obj("email", "boater@ptown.test", "password", "supersecret12", "displayName", "Casey Boater")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register customer: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	e.giveRecord(t, "boater@ptown.test")
	var custUserID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND email = 'boater@ptown.test'`, e.tenantID).Scan(&custUserID); err != nil {
		t.Fatal(err)
	}
	// A second person has the same name, so the pages of this town add the email to each name.
	createIncidentTestAdmin(t, e, "ptown", "Provincetown", "namesake@ptown.test", "Casey Boater")
	const custLabel = "Casey Boater boater@ptown.test"
	mailsBefore := len(e.mail.to("boater@ptown.test"))

	for _, denied := range []string{"/api/v1/admin/log-entries", "/api/v1/admin/incidents", "/api/v1/admin/incidents/shared"} {
		if r := cust.get(denied); r.StatusCode != 403 {
			t.Fatalf("customer GET %s: want 403, got %d", denied, r.StatusCode)
		} else {
			r.Body.Close()
		}
	}

	// 1. Routine entries without incident or Customer/vessel.
	var patrolEntry testLogEntry
	r := adminA.post("/api/v1/admin/log-entries", obj(
		"entryType", "patrol",
		"note", "Morning inner harbor check clear; light chop from SW.",
		"locationText", "MacMillan Float C",
	))
	if r.StatusCode != 201 {
		t.Fatalf("create patrol entry: %d", r.StatusCode)
	}
	decode(t, r, &patrolEntry)
	if patrolEntry.AuthorName != "Boss Admin" || len(patrolEntry.Incidents) != 0 || len(patrolEntry.Subjects) != 0 {
		t.Fatalf("unexpected patrol entry: %+v", patrolEntry)
	}

	// 2. Photo-only entry (no text note) via multipart /with-evidence.
	pngBytes := makeValidTestPNG(32, 24)
	r = uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/with-evidence", map[string]string{
		"entryType":         "observation",
		"locationText":      "West Breakwater",
		"collectedLocation": "West Breakwater",
		"evidenceTag":       "PH-101",
		"caption":           "Floating piling near channel",
	}, []uploadSpec{{
		FieldName:   "files",
		Filename:    "piling.png",
		ContentType: "image/png",
		Data:        pngBytes,
	}})
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("create photo-only entry: %d body=%s", r.StatusCode, string(b))
	}
	var photoEntry testLogEntry
	decode(t, r, &photoEntry)
	if photoEntry.Note != "" || len(photoEntry.Attachments) != 1 || photoEntry.Attachments[0].Kind != "photo" {
		t.Fatalf("unexpected photo-only entry: %+v", photoEntry)
	}
	if photoEntry.Attachments[0].DownloadUrl == nil || photoEntry.Attachments[0].ThumbUrl == nil {
		t.Fatalf("expected downloadUrl and thumbUrl on photo attachment: %+v", photoEntry.Attachments[0])
	}

	// Verify image download headers and thumbnail endpoint.
	dlImg := getRootPath(adminA, *photoEntry.Attachments[0].DownloadUrl)
	if dlImg.StatusCode != 200 {
		t.Fatalf("download photo: %d", dlImg.StatusCode)
	}
	if ct := dlImg.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("image Content-Type = %q", ct)
	}
	if cc := dlImg.Header.Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if nosniff := dlImg.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", nosniff)
	}
	if csp := dlImg.Header.Get("Content-Security-Policy"); csp != "default-src 'none'; sandbox" {
		t.Fatalf("Content-Security-Policy = %q", csp)
	}
	if disp := dlImg.Header.Get("Content-Disposition"); !strings.HasPrefix(disp, "inline;") {
		t.Fatalf("image Content-Disposition = %q", disp)
	}
	dlImg.Body.Close()

	dlThumb := getRootPath(adminA, *photoEntry.Attachments[0].ThumbUrl)
	if dlThumb.StatusCode != 200 || dlThumb.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumbnail: status=%d ct=%q", dlThumb.StatusCode, dlThumb.Header.Get("Content-Type"))
	}
	dlThumb.Body.Close()

	// A file of any type is accepted, also one over the old limit of 25 MB. A page never opens in
	// the browser: it downloads as plain bytes.
	page := []byte("<html><script>alert(1)</script></html>")
	video := append([]byte("\x00\x00\x00\x18ftypmp42"), make([]byte, 30<<20)...)
	r = uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/with-evidence", map[string]string{
		"entryType": "observation",
	}, []uploadSpec{
		{FieldName: "files", Filename: "evil.html", ContentType: "text/html", Data: page},
		{FieldName: "files", Filename: "dock.mp4", ContentType: "video/mp4", Data: video},
	})
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("upload any type: %d body=%s", r.StatusCode, b)
	}
	var anyEntry testLogEntry
	decode(t, r, &anyEntry)
	if len(anyEntry.Attachments) != 2 {
		t.Fatalf("want 2 files, got %+v", anyEntry.Attachments)
	}
	for _, a := range anyEntry.Attachments {
		dl := getRootPath(adminA, *a.DownloadUrl)
		body, err := io.ReadAll(dl.Body)
		dl.Body.Close()
		if err != nil || dl.StatusCode != 200 || (!bytes.Equal(body, page) && !bytes.Equal(body, video)) {
			t.Fatalf("download: %d, %d bytes, %v", dl.StatusCode, len(body), err)
		}
		if ct, disp := dl.Header.Get("Content-Type"), dl.Header.Get("Content-Disposition"); ct != "application/octet-stream" || !strings.HasPrefix(disp, "attachment;") || dl.ContentLength != int64(len(body)) {
			t.Fatalf("download headers: %q, %q, length %d", ct, disp, dl.ContentLength)
		}
	}

	// An empty file and a file over 100 MB are refused, with the name of the file.
	for _, bad := range []struct {
		size, status int
		message      string
	}{{0, 400, "big.bin is empty."}, {100<<20 + 1, 413, "big.bin is larger than 100 MB."}} {
		r = uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/with-evidence", nil, []uploadSpec{{
			FieldName: "files", Filename: "big.bin", ContentType: "application/octet-stream", Data: make([]byte, bad.size),
		}})
		var refusal struct{ Message, Field string }
		if err := json.NewDecoder(r.Body).Decode(&refusal); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != bad.status || refusal.Message != bad.message || refusal.Field != "file" {
			t.Fatalf("%d bytes: %d %+v", bad.size, r.StatusCode, refusal)
		}
	}

	// 3. Second staff member logs an entry at an EARLIER occurredAt time and attaches Customer quietly.
	earlier := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	later := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	var officerEntry testLogEntry
	r = officer2.post("/api/v1/admin/log-entries", obj(
		"entryType", "assist",
		"occurredAt", earlier.Format(time.RFC3339),
		"note", "Assisted the skiff of @"+custLabel+" near Slip 4.",
		"locationText", "Slip 4",
		"subjects", []any{obj("kind", "person", "id", custUserID, "roleLabel", "Operator")},
	))
	if r.StatusCode != 201 {
		t.Fatalf("officer2 entry: %d", r.StatusCode)
	}
	decode(t, r, &officerEntry)

	// Adjust occurredAt, location, and coordinates on patrolEntry via PATCH.
	lat, lng := 42.049, -70.181
	r = adminA.patch("/api/v1/admin/log-entries/"+patrolEntry.ID, obj(
		"occurredAt", later.Format(time.RFC3339),
		"locationText", "MacMillan Float C South",
		"locationLat", lat,
		"locationLng", lng,
	))
	if r.StatusCode != 200 {
		t.Fatalf("patch entry: %d", r.StatusCode)
	}
	decode(t, r, &patrolEntry)
	if patrolEntry.LocationText != "MacMillan Float C South" || patrolEntry.LocationLat == nil {
		t.Fatalf("patch did not update location: %+v", patrolEntry)
	}

	// 4. Correct an entry: original preserved with supersededAt + supersededById, double correction returns 409.
	r = adminA.post("/api/v1/admin/log-entries/"+patrolEntry.ID+"/correct", obj(
		"entryType", "patrol",
		"occurredAt", later.Format(time.RFC3339),
		"note", "Correction: chop was NW 15 kt near Float C South.",
		"locationText", "MacMillan Float C South",
	))
	if r.StatusCode != 201 {
		t.Fatalf("correct entry: %d", r.StatusCode)
	}
	var correctedEntry testLogEntry
	decode(t, r, &correctedEntry)
	if correctedEntry.CorrectsEntryID == nil || *correctedEntry.CorrectsEntryID != patrolEntry.ID {
		t.Fatalf("corrected entry link missing: %+v", correctedEntry)
	}
	var originalAfter testLogEntry
	decode(t, adminA.get("/api/v1/admin/log-entries/"+patrolEntry.ID), &originalAfter)
	if originalAfter.SupersededAt == nil || originalAfter.SupersededByID == nil || *originalAfter.SupersededByID != correctedEntry.ID {
		t.Fatalf("original entry was not marked superseded: %+v", originalAfter)
	}
	if r := adminA.post("/api/v1/admin/log-entries/"+patrolEntry.ID+"/correct", obj("note", "Second try")); r.StatusCode != 409 {
		t.Fatalf("double correction want 409, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// 5. Start incident from multi-staff observations; check timeline event order (earlier -> photo -> later).
	r = adminA.post("/api/v1/admin/incidents", obj(
		"title", "Breakwater piling and skiff assist",
		"incidentType", "navigation",
		"locationText", "MacMillan Pier & West Breakwater",
		"weatherText", "NW 15 kt, light chop",
		"narrative", "Removed drifting piling and assisted disabled skiff back to Slip 4.",
		"involvedPeople", []any{obj("userId", custUserID, "name", custLabel, "role", "Operator")},
		"logEntryIds", []string{correctedEntry.ID, officerEntry.ID, photoEntry.ID},
	))
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("create incident: %d body=%s", r.StatusCode, string(b))
	}
	var inc testIncidentDetail
	decode(t, r, &inc)
	wantPrefix := fmt.Sprintf("INC-%d-", time.Now().UTC().Year())
	if !strings.HasPrefix(inc.IncidentNumber, wantPrefix) {
		t.Fatalf("incidentNumber %q missing prefix %q", inc.IncidentNumber, wantPrefix)
	}
	if len(inc.Entries) != 3 {
		t.Fatalf("want 3 timeline entries, got %d", len(inc.Entries))
	}
	// First entry must be earliest (officerEntry).
	if inc.Entries[0].ID != officerEntry.ID || inc.Entries[0].AuthorName != "Deputy Dana" {
		t.Fatalf("timeline not ordered by occurredAt ASC: first=%+v", inc.Entries[0])
	}

	// Link photoEntry to a second incident too, and unlink correctedEntry from first without deleting original.
	r = adminA.post("/api/v1/admin/incidents", obj(
		"title", "Secondary piling recovery tracking",
		"incidentType", "salvage_debris",
		"logEntryIds", []string{photoEntry.ID},
	))
	if r.StatusCode != 201 {
		t.Fatalf("create second incident: %d", r.StatusCode)
	}
	var inc2 testIncidentDetail
	decode(t, r, &inc2)

	if r := adminA.del("/api/v1/admin/incidents/" + inc.ID + "/entries/" + correctedEntry.ID); r.StatusCode != 200 {
		t.Fatalf("unlink entry: %d", r.StatusCode)
	} else {
		decode(t, r, &inc)
	}
	if len(inc.Entries) != 2 {
		t.Fatalf("after unlink want 2 entries, got %d", len(inc.Entries))
	}
	var stillExists testLogEntry
	if r := adminA.get("/api/v1/admin/log-entries/" + correctedEntry.ID); r.StatusCode != 200 {
		t.Fatalf("unlinked log entry disappeared: %d", r.StatusCode)
	} else {
		decode(t, r, &stillExists)
	}

	// Customer received zero emails from any log entry, subject link, or incident involvedPeople.
	if got := len(e.mail.to("boater@ptown.test")); got != mailsBefore {
		t.Fatalf("linking customer sent unexpected emails: before=%d after=%d", mailsBefore, got)
	}

	// 6. Direct PDF evidence on incident + custody transfer + check PDF Content-Disposition attachment.
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	r = uploadIncidentMultipart(adminA, "/api/v1/admin/incidents/"+inc.ID+"/evidence", map[string]string{
		"caption":           "Signed witness statement",
		"collectedLocation": "Harbormaster Office",
		"evidenceTag":       "DOC-201",
	}, []uploadSpec{{
		FieldName:   "file",
		Filename:    "witness-statement.pdf",
		ContentType: "application/pdf",
		Data:        pdfBytes,
	}})
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("upload incident pdf: %d body=%s", r.StatusCode, string(b))
	}
	var pdfAtt testEvidenceAttachment
	decode(t, r, &pdfAtt)
	dlPDF := getRootPath(adminA, *pdfAtt.DownloadUrl)
	if dlPDF.StatusCode != 200 || !strings.HasPrefix(dlPDF.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("incident pdf download: status=%d disp=%q", dlPDF.StatusCode, dlPDF.Header.Get("Content-Disposition"))
	}
	dlPDF.Body.Close()

	photoAttID := photoEntry.Attachments[0].ID
	r = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/custody", obj(
		"attachmentId", photoAttID,
		"itemLabel", "Salvaged piling section & camera card",
		"evidenceTag", "PH-101",
		"fromCustodian", "Boss Admin",
		"toCustodian", "Evidence Locker #2",
		"locationText", "MacMillan Pier Office",
		"notes", "Logged after recovery.",
	))
	if r.StatusCode != 201 {
		t.Fatalf("record custody transfer: %d", r.StatusCode)
	}
	r.Body.Close()

	// Select BOTH attachments on draft before filing v1.
	r = adminA.patch("/api/v1/admin/incidents/"+inc.ID, obj(
		"selectedAttachmentIds", []string{photoAttID, pdfAtt.ID},
	))
	if r.StatusCode != 200 {
		t.Fatalf("select attachments: %d", r.StatusCode)
	}
	r.Body.Close()

	// 7. File Initial Report v1 -> freeze snapshot; add new observation + edit draft -> v1 remains frozen; file v2.
	r = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj())
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("file report v1: %d body=%s", r.StatusCode, string(b))
	}
	decode(t, r, &inc)
	if inc.Status != "filed" || len(inc.Reports) != 1 || inc.Reports[0].VersionNumber != 1 || inc.Reports[0].ReportKind != "initial" {
		t.Fatalf("unexpected v1 filed state: status=%s reports=%+v", inc.Status, inc.Reports)
	}
	v1ID := inc.Reports[0].ID
	v1Narrative := inc.Reports[0].Narrative
	v1TimelineLen := len(inc.Reports[0].Timeline)

	// Re-link correctedEntry + edit narrative after v1 filing.
	if r := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/entries", obj("logEntryIds", []string{correctedEntry.ID})); r.StatusCode != 200 {
		t.Fatalf("link entry after v1: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminA.patch("/api/v1/admin/incidents/"+inc.ID, obj(
		"narrative", "Updated narrative for supplemental filing.",
	)); r.StatusCode != 200 {
		t.Fatalf("patch incident after v1: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	r = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj())
	if r.StatusCode != 201 {
		t.Fatalf("file supplemental report v2: %d", r.StatusCode)
	}
	decode(t, r, &inc)
	if len(inc.Reports) != 2 {
		t.Fatalf("want 2 filed reports, got %d", len(inc.Reports))
	}
	var gotV1, gotV2 int
	for _, rep := range inc.Reports {
		if rep.VersionNumber == 1 {
			gotV1++
			if rep.Narrative != v1Narrative || len(rep.Timeline) != v1TimelineLen || rep.ReportKind != "initial" {
				t.Fatalf("v1 mutated after edits/v2: %+v", rep)
			}
		}
		if rep.VersionNumber == 2 {
			gotV2++
			if rep.ReportKind != "supplemental" || rep.Narrative != "Updated narrative for supplemental filing." || len(rep.Timeline) != v1TimelineLen+1 {
				t.Fatalf("unexpected v2 snapshot: %+v", rep)
			}
		}
	}
	if gotV1 != 1 || gotV2 != 1 {
		t.Fatalf("expected v1 and v2 counts = 1 each, got %d and %d", gotV1, gotV2)
	}

	// 8. Cross-municipality sharing: share ONLY v1 and ONLY photoAttID with Wellfleet (not Truro, not pdfAtt, not v2).
	var targets []struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	decode(t, adminA.get("/api/v1/admin/incidents/share-targets"), &targets)
	var sawWellfleet, sawPtown bool
	for _, tgt := range targets {
		if tgt.Slug == "wellfleet" {
			sawWellfleet = true
		}
		if tgt.Slug == "ptown" {
			sawPtown = true
		}
	}
	if !sawWellfleet || sawPtown {
		t.Fatalf("unexpected share targets: %+v", targets)
	}

	r = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+v1ID+"/shares", obj(
		"recipientTenantId", wellfleetID.String(),
		"selectedAttachmentIds", []string{photoAttID},
		"note", "Sharing drifting debris photo for mutual aid coordination.",
	))
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("approve share: %d body=%s", r.StatusCode, string(b))
	}
	var share struct {
		ID                    string   `json:"id"`
		Status                string   `json:"status"`
		SelectedAttachmentIds []string `json:"selectedAttachmentIds"`
	}
	decode(t, r, &share)
	if share.Status != "active" || len(share.SelectedAttachmentIds) != 1 {
		t.Fatalf("unexpected share response: %+v", share)
	}
	// Duplicate active share returns 409.
	if r := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+v1ID+"/shares", obj(
		"recipientTenantId", wellfleetID.String(),
		"selectedAttachmentIds", []string{photoAttID},
	)); r.StatusCode != 409 {
		t.Fatalf("duplicate share want 409, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// Truro sees empty shared list and gets 404 on direct share access.
	var truroList []map[string]any
	decode(t, adminC.get("/api/v1/admin/incidents/shared"), &truroList)
	if len(truroList) != 0 {
		t.Fatalf("truro saw unauthorized shared report: %+v", truroList)
	}
	if r := adminC.get("/api/v1/admin/incidents/shared/" + share.ID); r.StatusCode != 404 {
		t.Fatalf("truro direct get share want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	_ = truroID

	// Wellfleet sees v1 ONLY, selected attachment ONLY, and plain-text timeline without originating links.
	var wfList []map[string]any
	decode(t, adminB.get("/api/v1/admin/incidents/shared"), &wfList)
	if len(wfList) != 1 {
		t.Fatalf("wellfleet want 1 shared summary, got %d", len(wfList))
	}
	var wfDetail struct {
		ShareID               string                   `json:"shareId"`
		OriginatingTenantSlug string                   `json:"originatingTenantSlug"`
		VersionNumber         int                      `json:"versionNumber"`
		Narrative             string                   `json:"narrative"`
		Timeline              []map[string]any         `json:"timeline"`
		Evidence              []testEvidenceAttachment `json:"evidence"`
	}
	decode(t, adminB.get("/api/v1/admin/incidents/shared/"+share.ID), &wfDetail)
	if wfDetail.VersionNumber != 1 || wfDetail.Narrative != v1Narrative {
		t.Fatalf("shared detail leaked wrong version or narrative: %+v", wfDetail)
	}
	if len(wfDetail.Evidence) != 1 || wfDetail.Evidence[0].ID != photoAttID {
		t.Fatalf("shared detail evidence leak or missing selected attachment: %+v", wfDetail.Evidence)
	}
	if wfDetail.Evidence[0].DownloadUrl == nil || !strings.HasPrefix(*wfDetail.Evidence[0].DownloadUrl, "/wellfleet/api/v1/admin/incidents/shared/") {
		t.Fatalf("shared downloadUrl leaked originating URL or is wrong: %+v", wfDetail.Evidence[0].DownloadUrl)
	}
	// Verify no internal originating links leaked in timeline subjects.
	rawTimeline, _ := json.Marshal(wfDetail.Timeline)
	// The recipient gets the plain name in the links, the note and the people involved. The town
	// that filed the report keeps the email, which tells the two people apart.
	r = adminB.get("/api/v1/admin/incidents/shared/" + share.ID)
	rawShared, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawShared), "boater@ptown.test") {
		t.Errorf("the shared report holds an email that staff did not enter: %s", rawShared)
	}
	if n := strings.Count(string(rawShared), "Casey Boater"); n != 4 {
		t.Errorf("the shared report names the person %d times, want 4 (name, label, note, person involved): %s", n, rawShared)
	}
	if filed, _ := json.Marshal(inc.Reports[0].Timeline); !strings.Contains(string(filed), custLabel) {
		t.Errorf("the filed version lost the label: %s", filed)
	}
	if strings.Contains(string(rawTimeline), "/console/") {
		t.Fatalf("shared timeline leaked originating-town link: %s", string(rawTimeline))
	}

	// Wellfleet cannot open unselected pdfAtt from shared route (404), and CAN open photoAtt -> writes 201 CMR 17.04(4) feed/audit row.
	if r := adminB.get("/api/v1/admin/incidents/shared/" + share.ID + "/evidence/" + pdfAtt.ID + "/file"); r.StatusCode != 404 {
		t.Fatalf("unselected shared attachment want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	dlShared := getRootPath(adminB, *wfDetail.Evidence[0].DownloadUrl)
	if dlShared.StatusCode != 200 {
		t.Fatalf("wellfleet download shared photo: %d", dlShared.StatusCode)
	}
	dlShared.Body.Close()

	var wfDownloadFeedCount int
	if err := e.superPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM activity_feed WHERE tenant_id = $1 AND kind = 'incident.shared_evidence_downloaded'`,
		wellfleetID).Scan(&wfDownloadFeedCount); err != nil {
		t.Fatal(err)
	}
	if wfDownloadFeedCount != 1 {
		t.Fatalf("want 1 incident.shared_evidence_downloaded feed row in Wellfleet, got %d", wfDownloadFeedCount)
	}

	// Wellfleet cannot access Provincetown's internal incident or revoke Provincetown's share.
	if r := adminB.get("/api/v1/admin/incidents/" + inc.ID); r.StatusCode != 404 {
		t.Fatalf("wellfleet cross-tenant incident read want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminB.post("/api/v1/admin/incidents/"+inc.ID+"/shares/"+share.ID+"/revoke", obj("reason", "Nope")); r.StatusCode != 404 {
		t.Fatalf("wellfleet revoke want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// Provincetown revokes access -> Wellfleet loses access immediately; second revoke returns 409.
	if r := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/shares/"+share.ID+"/revoke", obj("reason", "Mutual aid response closed.")); r.StatusCode != 200 {
		t.Fatalf("revoke share: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/shares/"+share.ID+"/revoke", obj()); r.StatusCode != 409 {
		t.Fatalf("double revoke want 409, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminB.get("/api/v1/admin/incidents/shared/" + share.ID); r.StatusCode != 404 {
		t.Fatalf("revoked share detail want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := getRootPath(adminB, *wfDetail.Evidence[0].DownloadUrl); r.StatusCode != 404 {
		t.Fatalf("revoked share download want 404, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// 9. Superuser without a users row in ptown creates a log entry cleanly.
	saHash, err := auth.Hash("superadminpw12")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx, `
		WITH i AS (
			INSERT INTO identities (password_hash, display_name, is_platform_admin, status)
			VALUES ($1, 'Olive Ops', true, 'active') RETURNING id
		)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
		SELECT id, 'ops-incidents@harbor.app', true, now() FROM i`, saHash); err != nil {
		t.Fatal(err)
	}
	sa := e.anon(t, "ptown")
	if r := sa.post("/api/v1/auth/login", obj("email", "ops-incidents@harbor.app", "password", "superadminpw12")); r.StatusCode != 200 {
		t.Fatalf("superuser login: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	var saEntry testLogEntry
	if r := sa.post("/api/v1/admin/log-entries", obj("entryType", "observation", "note", "Superuser dock check.")); r.StatusCode != 201 {
		t.Fatalf("superuser create entry: %d", r.StatusCode)
	} else {
		decode(t, r, &saEntry)
	}
	if saEntry.AuthorName != "Olive Ops" {
		t.Fatalf("superuser authorName = %q, want Olive Ops", saEntry.AuthorName)
	}

	// 10. Audit log contains creation, filing, share approval, and share revocation on ptown.
	var auditCount int
	if err := e.superPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM admin_audit_log
		WHERE tenant_id = $1
		  AND action IN ('log_entry.create','incident.create','incident.report_file','incident.share_approve','incident.share_revoke')`,
		e.tenantID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 6 {
		t.Fatalf("expected >= 6 harbor audit log rows, got %d", auditCount)
	}
}

func TestIncidentsCoverageAndValidationE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()

	adminA := e.client(t, "ptown")
	adminA.ensureCSRF()
	if r := adminA.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	var adminAUserID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND role = 'admin' LIMIT 1`, e.tenantID).Scan(&adminAUserID); err != nil {
		t.Fatal(err)
	}

	cust := e.anon(t, "ptown")
	if r := cust.post("/api/v1/auth/register", obj("email", "cov-cust@ptown.test", "password", "supersecret12", "displayName", "Cov Boater")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register customer: %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	e.giveRecord(t, "cov-cust@ptown.test")
	var custUserID string
	if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND email = 'cov-cust@ptown.test'`, e.tenantID).Scan(&custUserID); err != nil {
		t.Fatal(err)
	}

	wellfleetID, adminB := createIncidentTestAdmin(t, e, "wellfleet", "Wellfleet", "cov-wf@wellfleet.test", "Chief Brady")

	// Empty log entry / bad entry type / invalid filter params.
	for _, bad := range []struct {
		url  string
		want int
	}{
		{"/api/v1/admin/log-entries?entryType=invalid", 400},
		{"/api/v1/admin/log-entries?limit=999", 400},
		{"/api/v1/admin/log-entries?from=2026-12-16T00:00:00Z&to=2026-12-15T00:00:00Z", 400},
		{"/api/v1/admin/log-entries/" + uuid.NewString(), 404},
		{"/api/v1/admin/incidents?status=invalid", 400},
		{"/api/v1/admin/incidents?incidentType=invalid", 400},
		{"/api/v1/admin/incidents?limit=999", 400},
		{"/api/v1/admin/incidents/" + uuid.NewString(), 404},
	} {
		r := adminA.get(bad.url)
		if r.StatusCode != bad.want {
			t.Fatalf("GET %s want %d, got %d", bad.url, bad.want, r.StatusCode)
		}
		r.Body.Close()
	}

	if r := adminA.post("/api/v1/admin/log-entries", obj("entryType", "patrol", "note", "   ")); r.StatusCode != 400 {
		t.Fatalf("empty note want 400, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
	if r := adminA.post("/api/v1/admin/log-entries", obj("entryType", "bogus", "note", "x")); r.StatusCode != 400 {
		t.Fatalf("bad entryType want 400, got %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	// Valid entry with customer subject JSON via multipart + validation error cases on multipart.
	subsJSON, _ := json.Marshal([]map[string]any{{"kind": "person", "id": custUserID, "roleLabel": "Owner"}})
	r := uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/with-evidence", map[string]string{
		"entryType":    "patrol",
		"note":         "Checked pier piling.",
		"occurredAt":   "2026-12-15T10:00:00Z",
		"locationLat":  "42.05",
		"locationLng":  "-70.18",
		"subjectsJson": string(subsJSON),
	}, []uploadSpec{{
		FieldName:   "files",
		Filename:    "check.png",
		ContentType: "image/png",
		Data:        makeValidTestPNG(20, 20),
	}})
	if r.StatusCode != 201 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("create multipart entry with subjects: %d %s", r.StatusCode, string(b))
	}
	var entry1 testLogEntry
	decode(t, r, &entry1)

	for _, badFields := range []map[string]string{
		{"occurredAt": "not-a-time", "note": "x"},
		{"locationLat": "not-a-float", "note": "x"},
		{"locationLng": "not-a-float", "note": "x"},
		{"subjectsJson": "{bad-json", "note": "x"},
		{"collectedAt": "bad-time", "note": "x"},
	} {
		resp := uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/with-evidence", badFields, nil)
		if resp.StatusCode != 400 {
			t.Fatalf("multipart bad fields %+v want 400, got %d", badFields, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Attach extra photo directly to existing log entry & test missing file / bad timestamp / downloads.
	if resp := uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/"+entry1.ID+"/evidence", map[string]string{}, nil); resp.StatusCode != 400 {
		t.Fatalf("upload log evidence missing file want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/"+entry1.ID+"/evidence", map[string]string{"collectedAt": "bad"}, []uploadSpec{{
		FieldName: "file", Filename: "a.png", ContentType: "image/png", Data: makeValidTestPNG(16, 16),
	}}); resp.StatusCode != 400 {
		t.Fatalf("upload log evidence bad timestamp want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	resp := uploadIncidentMultipart(adminA, "/api/v1/admin/log-entries/"+entry1.ID+"/evidence", map[string]string{
		"caption": "Close-up", "evidenceTag": "EV-1", "collectedLocation": "Float 1",
	}, []uploadSpec{{
		FieldName: "file", Filename: "closeup.png", ContentType: "image/png", Data: makeValidTestPNG(16, 16),
	}})
	if resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload log entry evidence: %d %s", resp.StatusCode, string(b))
	}
	var att2 testEvidenceAttachment
	decode(t, resp, &att2)

	for _, dl := range []struct {
		url  string
		want int
	}{
		{"/api/v1/admin/log-entries/" + entry1.ID + "/evidence/" + att2.ID + "/file", 200},
		{"/api/v1/admin/log-entries/" + entry1.ID + "/evidence/" + att2.ID + "/file?thumb=1", 200},
		{"/api/v1/admin/log-entries/not-a-uuid/evidence/" + att2.ID + "/file", 404},
		{"/api/v1/admin/log-entries/" + entry1.ID + "/evidence/" + uuid.NewString() + "/file", 404},
	} {
		dr := adminA.get(dl.url)
		if dr.StatusCode != dl.want {
			t.Fatalf("GET %s want %d, got %d", dl.url, dl.want, dr.StatusCode)
		}
		dr.Body.Close()
	}

	// Update log entry coordinates/clear/subjects + correction with explicit subjects + errors.
	if resp := adminA.patch("/api/v1/admin/log-entries/"+entry1.ID, obj(
		"clearLocationCoords", true,
		"locationText", "South Pier",
		"subjects", []any{obj("kind", "person", "id", custUserID, "roleLabel", "Witness")},
	)); resp.StatusCode != 200 {
		t.Fatalf("patch entry clear coords + subjects: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := adminA.patch("/api/v1/admin/log-entries/"+uuid.NewString(), obj("locationText", "X")); resp.StatusCode != 404 {
		t.Fatalf("patch missing entry want 404, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := adminA.patch("/api/v1/admin/log-entries/"+entry1.ID, obj("locationLat", 99.0)); resp.StatusCode != 400 {
		t.Fatalf("patch bad coords want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := adminA.post("/api/v1/admin/log-entries/"+entry1.ID+"/correct", obj("note", "  ")); resp.StatusCode != 400 {
		t.Fatalf("empty correction note want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	var entry2 testLogEntry
	if resp := adminA.post("/api/v1/admin/log-entries", obj("entryType", "assist", "note", "Second observation.")); resp.StatusCode != 201 {
		t.Fatalf("create entry2: %d", resp.StatusCode)
	} else {
		decode(t, resp, &entry2)
	}
	if resp := adminA.post("/api/v1/admin/log-entries/"+entry1.ID+"/correct", obj(
		"entryType", "patrol",
		"note", "Corrected pier note.",
		"subjects", []any{obj("kind", "person", "id", custUserID, "roleLabel", "Operator")},
	)); resp.StatusCode != 201 {
		t.Fatalf("correct entry1 with subjects: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Create incident, link/unlink, update all fields, evidence download/errors, custody, reports, and share errors.
	if resp := adminA.post("/api/v1/admin/incidents", obj("title", "Bad type", "incidentType", "bogus")); resp.StatusCode != 400 {
		t.Fatalf("bad incident type want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := adminA.post("/api/v1/admin/incidents", obj("title", strings.Repeat("a", 205), "incidentType", "other")); resp.StatusCode != 400 {
		t.Fatalf("overlong incident title want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	var inc testIncidentDetail
	if resp := adminA.post("/api/v1/admin/incidents", obj(
		"title", "Float damage inspection",
		"incidentType", "property_damage",
		"logEntryIds", []string{entry1.ID},
	)); resp.StatusCode != 201 {
		t.Fatalf("create incident: %d", resp.StatusCode)
	} else {
		decode(t, resp, &inc)
	}

	// Link entry2, test bad link requests, then unlink missing link.
	if resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/entries", obj("logEntryIds", []string{})); resp.StatusCode != 400 {
		t.Fatalf("link empty list want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/entries", obj("logEntryIds", []string{entry2.ID})); resp.StatusCode != 200 {
		t.Fatalf("link entry2: %d", resp.StatusCode)
	} else {
		decode(t, resp, &inc)
	}
	if resp := adminA.del("/api/v1/admin/incidents/" + inc.ID + "/entries/" + uuid.NewString()); resp.StatusCode != 404 {
		t.Fatalf("unlink missing entry want 404, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Filtered list queries hit all SQL filter branches cleanly.
	filterEntriesURL := fmt.Sprintf("/api/v1/admin/log-entries?entryType=patrol&person=%s&vessel=%s&mooring=%s&permit=%s&incidentId=%s&from=2020-01-01T00:00:00Z&to=2030-01-01T00:00:00Z&q=pier&includeSuperseded=true&limit=10",
		custUserID, uuid.NewString(), uuid.NewString(), uuid.NewString(), inc.ID)
	var filteredEntries []testLogEntry
	decode(t, adminA.get(filterEntriesURL), &filteredEntries)

	var filteredInc []map[string]any
	decode(t, adminA.get("/api/v1/admin/incidents?status=draft&incidentType=property_damage&q=Float&limit=10"), &filteredInc)
	if len(filteredInc) != 1 {
		t.Fatalf("filtered incidents want 1, got %d", len(filteredInc))
	}

	// UpdateIncident validation errors + valid full update + responsibleUserId clear/set.
	for _, badBody := range []map[string]any{
		obj("title", ""),
		obj("incidentType", "bad_type"),
		obj("responsibleUserId", uuid.NewString()),
		obj("responsibleUserId", custUserID), // a customer is not staff
		obj("selectedAttachmentIds", []string{uuid.NewString()}),
	} {
		resp := adminA.patch("/api/v1/admin/incidents/"+inc.ID, badBody)
		if resp.StatusCode != 400 {
			t.Fatalf("patch incident invalid %+v want 400, got %d", badBody, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Direct evidence validation + upload + thumbnail download.
	if resp := uploadIncidentMultipart(adminA, "/api/v1/admin/incidents/"+inc.ID+"/evidence", map[string]string{}, nil); resp.StatusCode != 400 {
		t.Fatalf("upload incident evidence missing file want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := uploadIncidentMultipart(adminA, "/api/v1/admin/incidents/"+inc.ID+"/evidence", map[string]string{"collectedAt": "bad"}, []uploadSpec{{
		FieldName: "file", Filename: "ev.png", ContentType: "image/png", Data: makeValidTestPNG(24, 24),
	}}); resp.StatusCode != 400 {
		t.Fatalf("upload incident evidence bad timestamp want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	resp = uploadIncidentMultipart(adminA, "/api/v1/admin/incidents/"+inc.ID+"/evidence", map[string]string{
		"caption": "Cleat photo", "evidenceTag": "EV-10", "collectedLocation": "Slip 1",
	}, []uploadSpec{{
		FieldName: "file", Filename: "cleat.png", ContentType: "image/png", Data: makeValidTestPNG(24, 24),
	}})
	if resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload incident photo: %d %s", resp.StatusCode, string(b))
	}
	var incPhoto testEvidenceAttachment
	decode(t, resp, &incPhoto)

	for _, dl := range []struct {
		url  string
		want int
	}{
		{"/api/v1/admin/incidents/" + inc.ID + "/evidence/" + incPhoto.ID + "/file", 200},
		{"/api/v1/admin/incidents/" + inc.ID + "/evidence/" + incPhoto.ID + "/file?thumb=1", 200},
		{"/api/v1/admin/incidents/not-uuid/evidence/" + incPhoto.ID + "/file", 404},
		{"/api/v1/admin/incidents/" + inc.ID + "/evidence/" + uuid.NewString() + "/file", 404},
	} {
		dr := adminA.get(dl.url)
		if dr.StatusCode != dl.want {
			t.Fatalf("GET %s want %d, got %d", dl.url, dl.want, dr.StatusCode)
		}
		dr.Body.Close()
	}

	// File report requires narrative -> 400, then update all fields and file with explicit selectedAttachmentIds.
	if resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj()); resp.StatusCode != 400 {
		t.Fatalf("file report empty narrative want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	nowStr := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	if resp := adminA.patch("/api/v1/admin/incidents/"+inc.ID, obj(
		"title", "Float damage inspection updated",
		"incidentType", "mooring",
		"occurredAt", nowStr,
		"locationText", "South Pier Slip 1",
		"weatherText", "SW 8 kt",
		"responsibleUserId", adminAUserID,
		"involvedPeople", []any{obj("name", "Sam Skipper", "role", "Owner")},
		"narrative", "Inspected bent cleat and photographed damage.",
		"selectedAttachmentIds", []string{incPhoto.ID},
	)); resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("patch full incident: %d %s", resp.StatusCode, string(b))
	} else {
		resp.Body.Close()
	}

	// Clear responsible user path.
	if resp := adminA.patch("/api/v1/admin/incidents/"+inc.ID, obj("clearResponsibleUser", true)); resp.StatusCode != 200 {
		t.Fatalf("clear responsible user: %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// Custody validation + linked attachment custody transfer.
	for _, badCust := range []map[string]any{
		obj("itemLabel", "", "fromCustodian", "A", "toCustodian", "B"),
		obj("itemLabel", "Bolt", "fromCustodian", "", "toCustodian", "B"),
		obj("itemLabel", "Bolt", "fromCustodian", "A", "toCustodian", ""),
		obj("attachmentId", uuid.NewString(), "itemLabel", "Bolt", "fromCustodian", "A", "toCustodian", "B"),
	} {
		resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/custody", badCust)
		if resp.StatusCode != 400 {
			t.Fatalf("bad custody %+v want 400, got %d", badCust, resp.StatusCode)
		}
		resp.Body.Close()
	}
	if resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/custody", obj(
		"attachmentId", incPhoto.ID,
		"itemLabel", "Sheared cleat bolt",
		"evidenceTag", "EV-10",
		"fromCustodian", "Boss Admin",
		"toCustodian", "Locker 1",
		"locationText", "Harbor Locker",
		"notes", "Bagged and tagged",
	)); resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("valid linked custody: %d %s", resp.StatusCode, string(b))
	} else {
		resp.Body.Close()
	}

	// File report with invalid attachment override (400), then valid override (201).
	if resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj("selectedAttachmentIds", []string{uuid.NewString()})); resp.StatusCode != 400 {
		t.Fatalf("file report foreign attachment want 400, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	resp = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj("selectedAttachmentIds", []string{incPhoto.ID}))
	if resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("file report valid override: %d %s", resp.StatusCode, string(b))
	}
	decode(t, resp, &inc)
	reportID := inc.Reports[0].ID

	// Share validation errors + valid share + shared thumb download + bad UUIDs.
	for _, badShare := range []map[string]any{
		obj("recipientTenantId", e.tenantID.String()),
		obj("recipientTenantId", uuid.NewString()),
		obj("recipientTenantId", wellfleetID.String(), "selectedAttachmentIds", []string{uuid.NewString()}),
	} {
		resp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+reportID+"/shares", badShare)
		if resp.StatusCode != 400 {
			t.Fatalf("bad share %+v want 400, got %d", badShare, resp.StatusCode)
		}
		resp.Body.Close()
	}

	resp = adminA.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+reportID+"/shares", obj(
		"recipientTenantId", wellfleetID.String(),
		"selectedAttachmentIds", []string{incPhoto.ID},
		"note", "Please watch slip",
	))
	if resp.StatusCode != 201 {
		t.Fatalf("approve share: %d", resp.StatusCode)
	}
	var sh struct {
		ID string `json:"id"`
	}
	decode(t, resp, &sh)

	// Read incident while share is active (covers share hydration in GetIncident).
	decode(t, adminA.get("/api/v1/admin/incidents/"+inc.ID), &inc)
	if len(inc.Shares) != 1 || inc.Shares[0].Status != "active" {
		t.Fatalf("expected 1 active share on incident detail: %+v", inc.Shares)
	}

	for _, dl := range []struct {
		url  string
		want int
	}{
		{"/api/v1/admin/incidents/shared/" + sh.ID + "/evidence/" + incPhoto.ID + "/file?thumb=1", 200},
		{"/api/v1/admin/incidents/shared/not-uuid/evidence/" + incPhoto.ID + "/file", 404},
		{"/api/v1/admin/incidents/shared/" + sh.ID + "/evidence/not-uuid/file", 404},
	} {
		dr := adminB.get(dl.url)
		if dr.StatusCode != dl.want {
			t.Fatalf("wellfleet GET %s want %d, got %d", dl.url, dl.want, dr.StatusCode)
		}
		dr.Body.Close()
	}

	if revResp := adminA.post("/api/v1/admin/incidents/"+inc.ID+"/shares/"+sh.ID+"/revoke", obj("reason", "Complete")); revResp.StatusCode != 200 {
		t.Fatalf("revoke share: %d", revResp.StatusCode)
	} else {
		revResp.Body.Close()
	}
	decode(t, adminA.get("/api/v1/admin/incidents/"+inc.ID), &inc)
	if len(inc.Shares) != 1 || inc.Shares[0].Status != "revoked" {
		t.Fatalf("expected revoked share on incident detail: %+v", inc.Shares)
	}

	// Resident/Customer receives 403 across write & single-item endpoints.
	for _, reqFn := range []*http.Response{
		cust.get("/api/v1/admin/log-entries/" + entry1.ID),
		cust.post("/api/v1/admin/log-entries", obj("entryType", "patrol", "note", "no")),
		cust.patch("/api/v1/admin/log-entries/"+entry1.ID, obj("locationText", "no")),
		cust.post("/api/v1/admin/log-entries/"+entry1.ID+"/correct", obj("note", "no")),
		cust.get("/api/v1/admin/incidents/" + inc.ID),
		cust.post("/api/v1/admin/incidents", obj("title", "no", "incidentType", "other")),
		cust.patch("/api/v1/admin/incidents/"+inc.ID, obj("title", "no")),
		cust.post("/api/v1/admin/incidents/"+inc.ID+"/entries", obj("logEntryIds", []string{entry1.ID})),
		cust.del("/api/v1/admin/incidents/" + inc.ID + "/entries/" + entry1.ID),
		cust.post("/api/v1/admin/incidents/"+inc.ID+"/custody", obj("itemLabel", "x", "fromCustodian", "a", "toCustodian", "b")),
		cust.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj()),
		cust.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+reportID+"/shares", obj("recipientTenantId", wellfleetID.String())),
		cust.post("/api/v1/admin/incidents/"+inc.ID+"/shares/"+sh.ID+"/revoke", obj("reason", "no")),
		cust.get("/api/v1/admin/incidents/share-targets"),
		cust.get("/api/v1/admin/incidents/shared/" + sh.ID),
	} {
		if reqFn.StatusCode != 403 {
			t.Fatalf("resident want 403, got %d for %s", reqFn.StatusCode, reqFn.Request.URL.Path)
		}
		reqFn.Body.Close()
	}
}

// A note keeps the label from the day that staff wrote it, and the record can change before the
// filing. The recipient of the report must not get the old contact or the new one.
func TestSharedReportAfterARecordChangesE2E(t *testing.T) {
	e := setupMapAPI(t)
	ctx := context.Background()
	admin := e.client(t, "ptown")
	admin.ensureCSRF()
	admin.mustPost("login", "/api/v1/auth/login", 200, obj("email", e.adminEmail, "password", e.adminPass))
	wellfleetID, recipient := createIncidentTestAdmin(t, e, "wellfleet", "Wellfleet", "chief@wellfleet.test", "Chief Brady")

	const rename = `UPDATE identities SET display_name = $2 WHERE id = (SELECT identity_id FROM identity_emails WHERE email = $1)`
	const newEmail = `UPDATE identity_emails SET email = $2 WHERE email = $1`
	people := []struct{ displayName, email, label, change, changed, to string }{
		{"Ann Lee", "ann@x.test", "Ann Lee ann@x.test", rename, "other-ann@x.test", "Ann Roy"}, // the name is unique now
		{"Bo Kim", "bo@x.test", "Bo Kim bo@x.test", newEmail, "bo@x.test", "bo-new@x.test"},
		{"", "cy@x.test", "cy@x.test", rename, "cy@x.test", "Cy Orr"},
		{"Di Fox", "di@x.test", "Di Fox di@x.test", rename, "di@x.test", "Di Orr"},
	}
	createIncidentTestAdmin(t, e, "ptown", "Provincetown", "other-ann@x.test", "Ann Lee")
	createIncidentTestAdmin(t, e, "ptown", "Provincetown", "other-bo@x.test", "Bo Kim")
	createIncidentTestAdmin(t, e, "ptown", "Provincetown", "other-di@x.test", "Di Fox")

	var entryIDs []string
	for _, p := range people {
		createIncidentTestAdmin(t, e, "ptown", "Provincetown", p.email, p.displayName)
		var userID string
		if err := e.superPool.QueryRow(ctx, `SELECT id::text FROM users WHERE tenant_id = $1 AND email = $2`, e.tenantID, p.email).Scan(&userID); err != nil {
			t.Fatal(err)
		}
		var entry testLogEntry
		decode(t, admin.post("/api/v1/admin/log-entries", obj(
			"note", "Met @"+p.label+". Call dock@town.test.",
			"subjects", []any{obj("kind", "person", "id", userID)},
		)), &entry)
		entryIDs = append(entryIDs, entry.ID)
	}
	for _, p := range people {
		if _, err := e.superPool.Exec(ctx, p.change, p.changed, p.to); err != nil {
			t.Fatal(err)
		}
	}

	var inc testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj(
		"title", "Float check", "incidentType", "other", "narrative", "Then @Ed Poe ed@x.test left.", "logEntryIds", entryIDs,
	)), &inc)
	decode(t, admin.post("/api/v1/admin/incidents/"+inc.ID+"/reports", obj()), &inc)
	var share struct{ ID string }
	decode(t, admin.post("/api/v1/admin/incidents/"+inc.ID+"/reports/"+inc.Reports[0].ID+"/shares",
		obj("recipientTenantId", wellfleetID.String(), "selectedAttachmentIds", []string{})), &share)

	r := recipient.get("/api/v1/admin/incidents/shared/" + share.ID)
	raw, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("shared report: %d %v", r.StatusCode, err)
	}
	if strings.Contains(string(raw), "@x.test") {
		t.Errorf("the shared report holds a contact from a record: %s", raw)
	}
	for _, want := range []string{
		"Met @Ann Lee. Call dock@town.test.", "Met @Bo Kim. Call", "Met @No name on file. Call", "Met @Di Fox. Call", "Then @Ed Poe left.",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the shared report does not hold %q: %s", want, raw)
		}
	}
}
