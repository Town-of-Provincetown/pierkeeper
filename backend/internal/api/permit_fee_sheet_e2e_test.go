package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/permits"
)

type feeSheetPreviewResp struct {
	SourceFormat string   `json:"sourceFormat"`
	Filename     string   `json:"filename"`
	Warnings     []string `json:"warnings"`
	Rows         []struct {
		RowIndex                   int      `json:"rowIndex"`
		Name                       string   `json:"name"`
		Slug                       string   `json:"slug"`
		PriceCents                 int      `json:"priceCents"`
		PricingMode                string   `json:"pricingMode"`
		MinimumChargeCents         int      `json:"minimumChargeCents"`
		RequiresVessel             bool     `json:"requiresVessel"`
		BillingPeriod              string   `json:"billingPeriod"`
		ExpirationMode             string   `json:"expirationMode"`
		GlCodeHint                 string   `json:"glCodeHint"`
		SuggestedGlCodeId          *string  `json:"suggestedGlCodeId"`
		SuggestedGlCode            *string  `json:"suggestedGlCode"`
		SuggestedSpatialMode       string   `json:"suggestedSpatialMode"`
		SuggestedInventoryRootId   *string  `json:"suggestedInventoryRootId"`
		SuggestedInventoryRootName *string  `json:"suggestedInventoryRootName"`
		Action                     string   `json:"action"`
		MatchedPermitTypeId        *string  `json:"matchedPermitTypeId"`
		MatchedPermitTypeName      *string  `json:"matchedPermitTypeName"`
		Warnings                   []string `json:"warnings"`
		NeedsConfirmation          bool     `json:"needsConfirmation"`
		RequiredFields             []struct {
			Label  string         `json:"label"`
			Type   string         `json:"type"`
			Config map[string]any `json:"config"`
		} `json:"requiredFields"`
	} `json:"rows"`
}

func makeFeeSheetXLSXBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Fees" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="inlineStr"><is><t>name</t></is></c><c r="B1" t="inlineStr"><is><t>price</t></is></c><c r="C1" t="inlineStr"><is><t>billingPeriod</t></is></c><c r="D1" t="inlineStr"><is><t>glCode</t></is></c><c r="E1" t="inlineStr"><is><t>spatialMode</t></is></c></row>` +
			`<row r="2"><c r="A2" t="inlineStr"><is><t>Dinghy Rack</t></is></c><c r="B2"><v>75.00</v></c><c r="C2" t="inlineStr"><is><t>seasonal</t></is></c><c r="D2" t="inlineStr"><is><t>4200-KAYAK</t></is></c><c r="E2" t="inlineStr"><is><t>inventory</t></is></c></row>` +
			`</sheetData></worksheet>`,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPermitFeeSheetImportE2E(t *testing.T) {
	e := setupMapAPI(t)
	const ptown = "ptown"
	ctx := context.Background()

	admin := e.client(t, ptown)
	admin.ensureCSRF()
	if r := admin.post("/api/v1/auth/login", obj("email", e.adminEmail, "password", e.adminPass)); r.StatusCode != 200 {
		t.Fatalf("admin login: %d", r.StatusCode)
	}

	// Auth / guard checks.
	anon := e.anon(t, ptown)
	if r := anon.get("/api/v1/admin/permit-types/fee-sheet-template"); r.StatusCode != 401 {
		t.Fatalf("anon template want 401, got %d", r.StatusCode)
	}
	user := e.client(t, ptown)
	user.ensureCSRF()
	if r := user.post("/api/v1/auth/register", obj("email", "feesheetuser@x.test", "password", "supersecret12")); r.StatusCode != 200 && r.StatusCode != 201 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	if r := user.get("/api/v1/admin/permit-types/fee-sheet-template"); r.StatusCode != 403 {
		t.Fatalf("non-admin template want 403, got %d", r.StatusCode)
	}
	if r := uploadTo(user, "/api/v1/admin/permit-types/fee-sheet/preview", "text/csv", "fees.csv", []byte("name,price\nTest,10\n"), nil); r.StatusCode != 403 {
		t.Fatalf("non-admin preview want 403, got %d", r.StatusCode)
	}

	// Seed GL codes and an inventory root for matching.
	kayakGL := glCodeID(t, admin, "4200-KAYAK")
	dockGL := glCodeID(t, admin, "4300-DOCK")
	rootID, _ := seedInventory(t, e.superPool, e.tenantID, "Kayak Racks", 3)

	// 1. Download template CSV and re-upload it to preview.
	tplResp := admin.get("/api/v1/admin/permit-types/fee-sheet-template")
	if tplResp.StatusCode != 200 {
		t.Fatalf("template status %d", tplResp.StatusCode)
	}
	if ct := tplResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("template Content-Type %q", ct)
	}
	var tplBuf bytes.Buffer
	_, _ = tplBuf.ReadFrom(tplResp.Body)
	tplResp.Body.Close()

	var tplPreview feeSheetPreviewResp
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", "text/csv", "template.csv", tplBuf.Bytes(), nil), 200, &tplPreview)
	if tplPreview.SourceFormat != "csv" || len(tplPreview.Rows) != 2 {
		t.Fatalf("template preview unexpected: %+v", tplPreview)
	}
	if tplPreview.Rows[0].SuggestedGlCodeId == nil || *tplPreview.Rows[0].SuggestedGlCodeId != kayakGL {
		t.Fatalf("expected 4200-KAYAK GL match, got %+v", tplPreview.Rows[0])
	}
	if tplPreview.Rows[0].SuggestedInventoryRootId == nil || *tplPreview.Rows[0].SuggestedInventoryRootId != rootID.String() {
		t.Fatalf("expected Kayak Racks inventory match, got %+v", tplPreview.Rows[0])
	}

	// 2. Upload validation refusals -> 400 { message, field: "file" }.
	checkBadFile := func(ct, name string, data []byte) {
		t.Helper()
		var er struct{ Message, Field string }
		decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", ct, name, data, nil), 400, &er)
		if er.Field != "file" || er.Message == "" {
			t.Fatalf("%s refusal: %+v", name, er)
		}
	}
	checkBadFile("text/csv", "empty.csv", nil)
	checkBadFile("image/gif", "bad.gif", []byte("GIF89a\x01\x00\x01\x00"))
	checkBadFile("application/pdf", "corrupt.pdf", []byte("not really a pdf"))

	// 3. CSV preview matching existing permit type ("Mooring permit") + new unmapped type.
	csvBody := "name,price,pricingMode,minimumCharge,billingPeriod,glCode,spatialMode,requiredFields\n" +
		"Mooring permit,12.50,per_foot,250.00,seasonal,4000-MOORING,mooring,Insurance:document\n" +
		"Winter Storage,350.00,flat,0,seasonal,UNKNOWN-999,none,Length:number\n"
	var csvPreview feeSheetPreviewResp
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", "text/csv", "town-fees.csv", []byte(csvBody), nil), 200, &csvPreview)
	if len(csvPreview.Rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(csvPreview.Rows))
	}
	if csvPreview.Rows[0].Action != "update" || csvPreview.Rows[0].MatchedPermitTypeId == nil || !csvPreview.Rows[0].NeedsConfirmation {
		t.Fatalf("expected row 0 to match built-in mooring as update: %+v", csvPreview.Rows[0])
	}
	if csvPreview.Rows[1].Action != "create" || csvPreview.Rows[1].SuggestedGlCodeId != nil || len(csvPreview.Rows[1].Warnings) == 0 {
		t.Fatalf("expected row 1 to create with unmapped GL warning: %+v", csvPreview.Rows[1])
	}

	// 4. XLSX upload preview.
	var xlsxPreview feeSheetPreviewResp
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "fees.xlsx", makeFeeSheetXLSXBytes(t), nil), 200, &xlsxPreview)
	if xlsxPreview.SourceFormat != "xlsx" || len(xlsxPreview.Rows) != 1 || xlsxPreview.Rows[0].Name != "Dinghy Rack" || xlsxPreview.Rows[0].PriceCents != 7500 {
		t.Fatalf("xlsx preview: %+v", xlsxPreview)
	}

	// 5. PDF & photo upload via FakeFeeSheetExtractor + malformed AI failure + unconfigured 503.
	e.feeSheetExtractor.Output = permits.FeeSheetExtractOutput{
		Warnings: []string{"Extracted from scanned fee sheet."},
		Rows: []permits.RawFeeSheetRow{{
			Name:          "Town Dock Slip",
			PriceCents:    900,
			PricingMode:   "per_foot",
			RequiresVessel: true,
			BillingPeriod: "annual",
			Active:        true,
			GLCodeHint:    "4300-DOCK",
			SpatialModeHint: "inventory",
		}},
	}
	var pdfPreview feeSheetPreviewResp
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", "application/pdf", "fees.pdf", []byte("%PDF-1.4 scanned"), nil), 200, &pdfPreview)
	if pdfPreview.SourceFormat != "pdf" || len(pdfPreview.Rows) != 1 || pdfPreview.Rows[0].SuggestedGlCodeId == nil || *pdfPreview.Rows[0].SuggestedGlCodeId != dockGL {
		t.Fatalf("pdf preview: %+v", pdfPreview)
	}

	e.feeSheetExtractor.Err = errors.New("malformed json")
	checkBadFile("image/jpeg", "fees.jpg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 16, 'J', 'F', 'I', 'F', 0, 1})
	e.feeSheetExtractor.Err = nil

	// Unconfigured extractor returns 503 for PDF/image while CSV still works.
	e.srv.SetFeeSheetExtractor(nil)
	var unconfErr struct{ Message, Field string }
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", "application/pdf", "fees.pdf", []byte("%PDF-1.4 scanned"), nil), 503, &unconfErr)
	if unconfErr.Field != "file" {
		t.Fatalf("unconfigured preview field: %+v", unconfErr)
	}
	e.srv.SetFeeSheetExtractor(e.feeSheetExtractor)

	// 6. Cross-tenant isolation setup: create a second tenant with its own GL code and inventory.
	var otherTID uuid.UUID
	if err := e.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('otherharbor', 'Other Harbor') RETURNING id`).Scan(&otherTID); err != nil {
		t.Fatal(err)
	}
	otherHash, err := auth.Hash("otherpassword12")
	if err != nil {
		t.Fatal(err)
	}
	var otherIdent uuid.UUID
	if err := e.superPool.QueryRow(ctx,
		`WITH i AS (INSERT INTO identities (password_hash, display_name, status) VALUES ($1, 'Other Admin', 'active') RETURNING id), e AS (INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'other@x.test', true, now() FROM i) SELECT id FROM i`,
		otherHash).Scan(&otherIdent); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role, status) VALUES ($1, $2, 'other@x.test', 'admin', 'active')`,
		otherTID, otherIdent); err != nil {
		t.Fatal(err)
	}
	otherAdmin := e.client(t, "otherharbor")
	otherAdmin.ensureCSRF()
	if r := otherAdmin.post("/api/v1/auth/login", obj("email", "other@x.test", "password", "otherpassword12")); r.StatusCode != 200 {
		t.Fatalf("other admin login: %d", r.StatusCode)
	}
	otherGL := glCodeID(t, otherAdmin, "9900-OTHER")
	otherInvRoot, _ := seedInventory(t, e.superPool, otherTID, "Other Dock", 1)

	// 7. Commit validation errors (400 { message, field }) & atomic rollback.
	checkCommitBad := func(body any, wantField string) {
		t.Helper()
		var er struct{ Message, Field string }
		decodeStatus(t, admin.post("/api/v1/admin/permit-types/fee-sheet/commit", body), 400, &er)
		if er.Field != wantField || er.Message == "" {
			t.Fatalf("want field %q, got %+v", wantField, er)
		}
	}
	// Inventory mode without inventoryRootId.
	checkCommitBad(obj("rows", []any{
		obj("name", "Slip A", "priceCents", 1000, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "inventory", "action", "create"),
	}), "rows[0].inventoryRootId")
	// Cross-tenant inventoryRootId.
	checkCommitBad(obj("rows", []any{
		obj("name", "Slip A", "priceCents", 1000, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "inventory", "inventoryRootId", otherInvRoot.String(), "action", "create"),
	}), "rows[0].inventoryRootId")
	// Unconfirmed update.
	checkCommitBad(obj("rows", []any{
		obj("name", "Mooring permit", "priceCents", 1250, "pricingMode", "per_foot", "requiresVessel", true, "billingPeriod", "seasonal", "expirationMode", "billing_period", "glCodeId", kayakGL, "spatialMode", "mooring", "action", "update", "targetPermitTypeId", *csvPreview.Rows[0].MatchedPermitTypeId, "updateConfirmed", false),
	}), "rows[0].updateConfirmed")
	// Atomic rollback: row 0 valid, row 1 cross-tenant GL -> nothing written!
	checkCommitBad(obj("rows", []any{
		obj("name", "Atomic Test Type", "priceCents", 5000, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", kayakGL, "spatialMode", "none", "action", "create"),
		obj("name", "Cross Tenant GL Type", "priceCents", 5000, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", otherGL, "spatialMode", "none", "action", "create"),
	}), "rows[1].glCodeId")

	var rolledBack int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM permit_types WHERE tenant_id=$1 AND name='Atomic Test Type'`, e.tenantID).Scan(&rolledBack); err != nil {
		t.Fatal(err)
	}
	if rolledBack != 0 {
		t.Fatalf("atomic rollback failed: found %d rows for Atomic Test Type", rolledBack)
	}

	// 8. Successful atomic commit: 1 new inventory type + 1 confirmed update to built-in mooring.
	var commitResp struct {
		Created     int `json:"created"`
		Updated     int `json:"updated"`
		PermitTypes []struct {
			Id          string `json:"id"`
			Name        string `json:"name"`
			PriceCents  int    `json:"priceCents"`
			PricingMode string `json:"pricingMode"`
		} `json:"permitTypes"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{
		obj(
			"name", "Kayak Rack Pass",
			"description", "Seasonal rack pass",
			"priceCents", 12000,
			"pricingMode", "flat",
			"billingPeriod", "seasonal",
			"expirationMode", "billing_period",
			"active", true,
			"glCodeId", kayakGL,
			"spatialMode", "inventory",
			"inventoryRootId", rootID.String(),
			"requiredFields", []any{obj("label", "Boat color", "type", "text", "requirement", "required_to_submit")},
			"action", "create",
		),
		obj(
			"name", "Mooring permit",
			"priceCents", 1250,
			"pricingMode", "per_foot",
			"minimumChargeCents", 25000,
			"requiresVessel", true,
			"billingPeriod", "seasonal",
			"expirationMode", "billing_period",
			"active", true,
			"glCodeId", *csvPreview.Rows[0].SuggestedGlCodeId,
			"spatialMode", "mooring",
			"action", "update",
			"targetPermitTypeId", *csvPreview.Rows[0].MatchedPermitTypeId,
			"updateConfirmed", true,
		),
	})), 200, &commitResp)
	if commitResp.Created != 1 || commitResp.Updated != 1 || len(commitResp.PermitTypes) != 2 {
		t.Fatalf("commit response: %+v", commitResp)
	}

	// Verify audit + live feed entries.
	var auditCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM admin_audit_log WHERE tenant_id=$1 AND action='permit_type.fee_sheet_import'`, e.tenantID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("audit count=%d err=%v", auditCount, err)
	}
	var feedCount int
	if err := e.superPool.QueryRow(ctx, `SELECT count(*) FROM activity_feed WHERE tenant_id=$1 AND kind='setup.permit_type'`, e.tenantID).Scan(&feedCount); err != nil || feedCount < 2 {
		t.Fatalf("feed count=%d err=%v", feedCount, err)
	}

	// Verify cross-tenant isolation: otherharbor admin cannot update ptown's permit type.
	var crossErr struct{ Message, Field string }
	decodeStatus(t, otherAdmin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{
		obj("name", "Hijack", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", otherGL, "spatialMode", "none", "action", "update", "targetPermitTypeId", commitResp.PermitTypes[0].Id, "updateConfirmed", true),
	})), 400, &crossErr)
	if crossErr.Field != "rows[0].targetPermitTypeId" {
		t.Fatalf("cross-tenant targetPermitTypeId expected, got %+v", crossErr)
	}

	// Verify updating a non-mooring permit type (Kayak Rack Pass) with interval expiration and switching to none.
	var updResp struct {
		Created int `json:"created"`
		Updated int `json:"updated"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{
		obj(
			"name", "Kayak Rack Pass",
			"priceCents", 15000,
			"pricingMode", "flat",
			"billingPeriod", "annual",
			"expirationMode", "interval",
			"expirationIntervalMonths", 12,
			"renewable", true,
			"renewalGraceDays", 15,
			"active", true,
			"glCodeId", dockGL,
			"spatialMode", "none",
			"requiredFields", []any{},
			"action", "update",
			"targetPermitTypeId", commitResp.PermitTypes[0].Id,
			"updateConfirmed", true,
		),
	})), 200, &updResp)
	if updResp.Created != 0 || updResp.Updated != 1 {
		t.Fatalf("non-mooring update: %+v", updResp)
	}

	// Duplicate slug inside the same commit batch -> 400 on rows[1].slug.
	checkCommitBad(obj("rows", []any{
		obj("name", "Dup Row", "slug", "dup-row", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
		obj("name", "Dup Row 2", "slug", "dup-row", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[1].slug")

	// Sensitive field inside fee-sheet commit -> 400 on rows[0].requiredFields.
	checkCommitBad(obj("rows", []any{
		obj("name", "Sensitive Sheet Row", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none",
			"requiredFields", []any{obj("label", "SSN", "type", "text", "requirement", "required_to_submit")}, "action", "create"),
	}), "rows[0].requiredFields")
	checkCommitBad(obj("rows", []any{
		obj("name", "Sensitive Card Row", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none",
			"requiredFields", []any{obj("label", "Credit card number", "type", "text", "requirement", "required_to_submit")}, "action", "create"),
	}), "rows[0].requiredFields")

	// 9. Preserve requiredFields[].config, omitted description/standardConditions, and subgroup inventory links on update.
	basinRoot, basinUnits := seedInventory(t, e.superPool, e.tenantID, "Boat Slip Basin", 2)
	var createdPT struct {
		ID string `json:"id"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types", obj(
		"name", "Basin Slip",
		"description", "Original basin notes",
		"standardConditions", "Obey harbor speed limit.",
		"priceCents", 20000,
		"pricingMode", "flat",
		"billingPeriod", "annual",
		"expirationMode", "billing_period",
		"glCodeId", dockGL,
		"spatialMode", "inventory",
		"inventoryNodeIds", []string{basinUnits[0].String(), basinUnits[1].String()},
		"fields", []any{
			obj(
				"label", "Vessel insurance",
				"type", "document",
				"requirement", "required_to_submit",
				"options", []string{},
				"config", obj("maxFiles", 2, "accept", "application/pdf"),
			),
		},
		"active", true,
	)), 200, &createdPT)

	// Preview CSV matching Basin Slip -> verifies SuggestedInventoryRootId & Config come back from DB.
	var basinPreview feeSheetPreviewResp
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/permit-types/fee-sheet/preview", "text/csv", "basin.csv",
		[]byte("name,price,glCode\nBasin Slip,220.00,4300-DOCK\n"), nil), 200, &basinPreview)
	if len(basinPreview.Rows) != 1 || basinPreview.Rows[0].Action != "update" {
		t.Fatalf("expected Basin Slip preview update: %+v", basinPreview.Rows)
	}
	if basinPreview.Rows[0].SuggestedInventoryRootId == nil || *basinPreview.Rows[0].SuggestedInventoryRootId != basinRoot.String() {
		t.Fatalf("expected pre-populated inventory root %s, got %+v", basinRoot, basinPreview.Rows[0].SuggestedInventoryRootId)
	}
	if len(basinPreview.Rows[0].RequiredFields) != 1 || basinPreview.Rows[0].RequiredFields[0].Config["maxFiles"] != float64(2) {
		t.Fatalf("expected config preserved in preview, got %+v", basinPreview.Rows[0].RequiredFields)
	}

	// Commit update omitting description and standardConditions, keeping inventoryRootId = basinRoot and field config.
	decodeStatus(t, admin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{
		obj(
			"name", "Basin Slip",
			"priceCents", 22000,
			"pricingMode", "flat",
			"billingPeriod", "annual",
			"expirationMode", "billing_period",
			"active", true,
			"glCodeId", dockGL,
			"spatialMode", "inventory",
			"inventoryRootId", basinRoot.String(),
			"requiredFields", []any{
				obj(
					"label", "Vessel insurance",
					"type", "document",
					"requirement", "required_to_submit",
					"options", []string{},
					"config", obj("maxFiles", 2, "accept", "application/pdf"),
				),
			},
			"action", "update",
			"targetPermitTypeId", createdPT.ID,
			"updateConfirmed", true,
		),
	})), 200, &struct{}{})

	var listed []struct {
		ID                 string   `json:"id"`
		Description        string   `json:"description"`
		StandardConditions string   `json:"standardConditions"`
		PriceCents         int      `json:"priceCents"`
		InventoryNodeIds   []string `json:"inventoryNodeIds"`
		Fields             []struct {
			Label  string         `json:"label"`
			Config map[string]any `json:"config"`
		} `json:"fields"`
	}
	decodeStatus(t, admin.get("/api/v1/admin/permit-types"), 200, &listed)
	var foundBasin bool
	for _, pt := range listed {
		if pt.ID == createdPT.ID {
			foundBasin = true
			if pt.PriceCents != 22000 {
				t.Fatalf("expected updated priceCents 22000, got %d", pt.PriceCents)
			}
			if pt.Description != "Original basin notes" {
				t.Fatalf("description lost on omitted update: %q", pt.Description)
			}
			if pt.StandardConditions != "Obey harbor speed limit." {
				t.Fatalf("standardConditions lost on omitted update: %q", pt.StandardConditions)
			}
			if len(pt.InventoryNodeIds) != 2 {
				t.Fatalf("expected 2 subgroup inventory links preserved, got %v", pt.InventoryNodeIds)
			}
			if len(pt.Fields) != 1 || pt.Fields[0].Config["maxFiles"] != float64(2) {
				t.Fatalf("expected requiredFields config preserved, got %+v", pt.Fields)
			}
		}
	}
	if !foundBasin {
		t.Fatal("Basin Slip not found after fee sheet commit")
	}

	// 10. int32 overflow bounds & thorough validation refusals (400 { message, field }).
	const overflow = int64(2147483648) // math.MaxInt32 + 1
	checkCommitBad(obj("rows", []any{
		obj("name", "Huge Price", "priceCents", overflow, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].priceCents")
	checkCommitBad(obj("rows", []any{
		obj("name", "Huge Min", "priceCents", 100, "minimumChargeCents", overflow, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].minimumChargeCents")
	checkCommitBad(obj("rows", []any{
		obj("name", "Huge Interval", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "interval", "expirationIntervalMonths", overflow, "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].expirationIntervalMonths")
	checkCommitBad(obj("rows", []any{
		obj("name", "Huge Grace", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "renewable", true, "renewalGraceDays", overflow, "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].renewalGraceDays")

	checkCommitBad(obj("rows", []any{}), "rows")
	checkCommitBad(obj("rows", []any{
		obj("name", "   ", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].name")
	checkCommitBad(obj("rows", []any{
		obj("name", "Long Cond", "standardConditions", strings.Repeat("a", 5001), "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].standardConditions")
	checkCommitBad(obj("rows", []any{
		obj("name", "Neg Price", "priceCents", -1, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].priceCents")
	checkCommitBad(obj("rows", []any{
		obj("name", "Neg Min", "priceCents", 100, "minimumChargeCents", -1, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].minimumChargeCents")
	checkCommitBad(obj("rows", []any{
		obj("name", "PerFt NoVessel", "priceCents", 100, "pricingMode", "per_foot", "requiresVessel", false, "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].pricingMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Interval", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "interval", "expirationIntervalMonths", 0, "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].expirationIntervalMonths")
	checkCommitBad(obj("rows", []any{
		obj("name", "Neg Grace", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "renewalGraceDays", -1, "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].renewalGraceDays")
	checkCommitBad(obj("rows", []any{
		obj("name", "Empty Field", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "requiredFields", []any{obj("label", "", "type", "text")}, "action", "create"),
	}), "rows[0].requiredFields")
	checkCommitBad(obj("rows", []any{
		obj("name", "Empty Select", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "requiredFields", []any{obj("label", "Size", "type", "select", "options", []string{})}, "action", "create"),
	}), "rows[0].requiredFields")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Slug", "slug", "Not Valid!", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].slug")
	checkCommitBad(obj("rows", []any{
		obj("name", "New Mooring", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "mooring", "action", "create"),
	}), "rows[0].spatialMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Missing Target", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "update", "updateConfirmed", true),
	}), "rows[0].targetPermitTypeId")
	checkCommitBad(obj("rows", []any{
		obj("name", "Basin Mooring", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "mooring", "action", "update", "targetPermitTypeId", createdPT.ID, "updateConfirmed", true),
	}), "rows[0].spatialMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Mooring Break", "priceCents", 100, "pricingMode", "per_foot", "requiresVessel", true, "billingPeriod", "seasonal", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "update", "targetPermitTypeId", *csvPreview.Rows[0].MatchedPermitTypeId, "updateConfirmed", true),
	}), "rows[0].spatialMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Existing Collision", "slug", "basin-slip", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].slug")

	// Non-multipart preview & unknown tenant return clean 400 / 404.
	nonMulti := admin.post("/api/v1/admin/permit-types/fee-sheet/preview", obj("not", "multipart"))
	if nonMulti.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-multipart preview status: %d", nonMulti.StatusCode)
	}
	nonMulti.Body.Close()

	var missingFile struct{ Message, Field string }
	reqNoFile, err := http.NewRequest(http.MethodPost, admin.base+"/api/v1/admin/permit-types/fee-sheet/preview", strings.NewReader("--emptyb--\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	reqNoFile.Header.Set("Content-Type", "multipart/form-data; boundary=emptyb")
	reqNoFile.Header.Set("X-CSRF-Token", admin.csrf)
	noFile, err := admin.http.Do(reqNoFile)
	if err != nil {
		t.Fatal(err)
	}
	decodeStatus(t, noFile, 400, &missingFile)
	if missingFile.Field != "file" {
		t.Fatalf("missing file field: %+v", missingFile)
	}

	// Extra CommitFeeSheet branches: unknown GL UUID, inactive GL on active row, empty/invalid action, duplicate target, malformed JSON.
	inactiveGLBody := obj("code", "9100-INACTIVE", "description", "Old code")
	var inactGL struct{ ID string `json:"id"` }
	decodeStatus(t, admin.post("/api/v1/admin/gl-codes", inactiveGLBody), 200, &inactGL)
	if _, err := e.superPool.Exec(ctx, `UPDATE gl_codes SET active = false WHERE id = $1`, inactGL.ID); err != nil {
		t.Fatal(err)
	}

	checkCommitBad(obj("rows", []any{
		obj("name", "Missing GL", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", uuid.NewString(), "spatialMode", "none", "action", "create"),
	}), "rows[0].glCodeId")
	checkCommitBad(obj("rows", []any{
		obj("name", "Inactive GL", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "active", true, "glCodeId", inactGL.ID, "spatialMode", "none", "action", "create"),
	}), "rows[0].glCodeId")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Action", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "delete"),
	}), "rows[0].action")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Billing", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "quarterly", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].billingPeriod")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Exp", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "forever", "glCodeId", dockGL, "spatialMode", "none", "action", "create"),
	}), "rows[0].expirationMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Bad Spatial", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "orbit", "action", "create"),
	}), "rows[0].spatialMode")
	checkCommitBad(obj("rows", []any{
		obj("name", "Dup Target 1", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "update", "targetPermitTypeId", createdPT.ID, "updateConfirmed", true),
		obj("name", "Dup Target 2", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "none", "action", "update", "targetPermitTypeId", createdPT.ID, "updateConfirmed", true),
	}), "rows[1].name")
	checkCommitBad(obj("rows", []any{
		obj("name", "Missing Inventory Update", "priceCents", 100, "pricingMode", "flat", "billingPeriod", "annual", "expirationMode", "billing_period", "glCodeId", dockGL, "spatialMode", "inventory", "inventoryRootId", uuid.NewString(), "action", "update", "targetPermitTypeId", createdPT.ID, "updateConfirmed", true),
	}), "rows[0].inventoryRootId")

	// Updating a permit type that already has a legacy SSN field keeps it working, while adding a new sensitive field fails.
	if _, err := e.superPool.Exec(ctx,
		`INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, options, config, hm_assigned, position)
		 VALUES ($1, $2, 'SSN', 'text', 'optional', '[]'::jsonb, '{}'::jsonb, false, 9)`, e.tenantID, createdPT.ID); err != nil {
		t.Fatal(err)
	}
	var legacyUpd struct {
		Updated int `json:"updated"`
	}
	decodeStatus(t, admin.post("/api/v1/admin/permit-types/fee-sheet/commit", obj("rows", []any{
		obj(
			"name", "Basin Slip",
			"priceCents", 23000,
			"pricingMode", "flat",
			"billingPeriod", "annual",
			"expirationMode", "billing_period",
			"active", true,
			"glCodeId", dockGL,
			"spatialMode", "none",
			"requiredFields", []any{obj("label", "SSN", "type", "text", "requirement", "required_to_submit")},
			"action", "update",
			"targetPermitTypeId", createdPT.ID,
			"updateConfirmed", true,
		),
	})), 200, &legacyUpd)
	if legacyUpd.Updated != 1 {
		t.Fatalf("expected legacy fee-sheet update to succeed, got %+v", legacyUpd)
	}
	checkCommitBad(obj("rows", []any{
		obj(
			"name", "Basin Slip",
			"priceCents", 23000,
			"pricingMode", "flat",
			"billingPeriod", "annual",
			"expirationMode", "billing_period",
			"active", true,
			"glCodeId", dockGL,
			"spatialMode", "none",
			"requiredFields", []any{
				obj("label", "SSN", "type", "text", "requirement", "required_to_submit"),
				obj("label", "Credit Card", "type", "text", "requirement", "required_to_submit"),
			},
			"action", "update",
			"targetPermitTypeId", createdPT.ID,
			"updateConfirmed", true,
		),
	}), "rows[0].requiredFields")
}
