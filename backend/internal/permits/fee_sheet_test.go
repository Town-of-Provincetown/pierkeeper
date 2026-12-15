package permits

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/google/uuid"
)

func buildTestXLSX(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func validFeeSheetXLSX(t *testing.T) []byte {
	t.Helper()
	return buildTestXLSX(t, map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Fees" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Name</t></si><si><t>Price</t></si><si><t>Billing Period</t></si><si><t>GL Code</t></si><si><t>Spatial Mode</t></si><si><t>Kayak Rack</t></si><si><t>4200-KAYAK</t></si><si><t>inventory</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>3</v></c><c r="E1" t="s"><v>4</v></c></row>` +
			`<row r="2"><c r="A2" t="s"><v>5</v></c><c r="B2"><v>120.5</v></c><c r="C2" t="inlineStr"><is><t>seasonal</t></is></c><c r="D2" t="s"><v>6</v></c><c r="E2" t="s"><v>7</v></c></row>` +
			`<row r="3"><c r="A3" t="str"><v>Transient Slip</v></c><c r="B3" t="inlineStr"><is><t>$8.50/ft</t></is></c><c r="C3" t="inlineStr"><is><t>daily</t></is></c><c r="D3" t="inlineStr"><is><t>4100-SLIPS</t></is></c><c r="E3" t="inlineStr"><is><t>inventory</t></is></c></row>` +
			`</sheetData></worksheet>`,
	})
}

func TestWriteFeeSheetTemplateCSV(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFeeSheetTemplateCSV(&buf); err != nil {
		t.Fatalf("WriteFeeSheetTemplateCSV: %v", err)
	}
	b := buf.Bytes()
	if !bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("template must start with UTF-8 BOM")
	}
	rows, err := parseFeeSheetCSV(b)
	if err != nil {
		t.Fatalf("template must parse cleanly: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 example rows, got %d", len(rows))
	}
	if rows[0].Name != "Kayak Rack" || rows[0].PriceCents != 12000 || rows[0].PricingMode != "flat" {
		t.Fatalf("row 0 mismatch: %+v", rows[0])
	}
	if rows[1].Name != "Transient Slip" || rows[1].PriceCents != 450 || rows[1].PricingMode != "per_foot" || !rows[1].RequiresVessel {
		t.Fatalf("row 1 mismatch: %+v", rows[1])
	}
}

func TestDetectFeeSheetUpload(t *testing.T) {
	if _, _, err := DetectFeeSheetUpload("empty.csv", nil); err == nil {
		t.Fatal("expected error for empty upload")
	}
	oversized := bytes.Repeat([]byte("a"), int(FeeSheetMaxUploadBytes)+1)
	if _, _, err := DetectFeeSheetUpload("big.csv", oversized); err == nil {
		t.Fatal("expected error for oversized upload")
	}
	if _, _, err := DetectFeeSheetUpload("legacy.xls", []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1, 0}); err == nil {
		t.Fatal("expected error for legacy .xls")
	}
	if _, _, err := DetectFeeSheetUpload("fake.pdf", []byte("not a pdf")); err == nil {
		t.Fatal("expected error for mismatched .pdf")
	}
	if _, _, err := DetectFeeSheetUpload("bad.gif", []byte("GIF89a\x01\x00\x01\x00")); err == nil {
		t.Fatal("expected error for unsupported gif")
	}
	if _, _, err := DetectFeeSheetUpload("xss.csv", []byte("<svg onload=alert(1)>")); err == nil {
		t.Fatal("expected error for svg masquerading as csv")
	}
	if fmt, ct, err := DetectFeeSheetUpload("sheet.pdf", []byte("%PDF-1.4 sample")); err != nil || fmt != FeeSheetFormatPDF || ct != "application/pdf" {
		t.Fatalf("pdf detection failed: %v %v %v", fmt, ct, err)
	}
	if fmt, ct, err := DetectFeeSheetUpload("photo.png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}); err != nil || fmt != FeeSheetFormatImage || ct != "image/png" {
		t.Fatalf("png detection failed: %v %v %v", fmt, ct, err)
	}
	if fmt, ct, err := DetectFeeSheetUpload("photo.jpg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 16, 'J', 'F', 'I', 'F', 0, 1}); err != nil || fmt != FeeSheetFormatImage || ct != "image/jpeg" {
		t.Fatalf("jpeg detection failed: %v %v %v", fmt, ct, err)
	}
	if fmt, _, err := DetectFeeSheetUpload("fees.xlsx", validFeeSheetXLSX(t)); err != nil || fmt != FeeSheetFormatXLSX {
		t.Fatalf("xlsx detection failed: %v %v", fmt, err)
	}
	// Random zip without xl/ must be rejected.
	plainZip := buildTestXLSX(t, map[string]string{"hello.txt": "world"})
	if _, _, err := DetectFeeSheetUpload("fees.xlsx", plainZip); err == nil {
		t.Fatal("expected error for non-xlsx zip")
	}
}

func TestParseFeeSheetCSVAndXLSX(t *testing.T) {
	csvData := "\ufeffTown Fee Schedule\r\n" +
		"Permit Type,Fee,Frequency,Minimum,GL,Where,Fields\r\n" +
		"\"Dinghy, Dock\",\"$150.00\",yearly,,4300-DOCK,locations,\"Registration:text, Insurance:document\"\r\n" +
		"Mooring Per Foot,$10.00/ft,season,$200.00,4000-MOORING,none,\r\n"
	rows, err := parseFeeSheetCSV([]byte(csvData))
	if err != nil {
		t.Fatalf("parseFeeSheetCSV: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 csv rows, got %d", len(rows))
	}
	if rows[0].Name != "Dinghy, Dock" || rows[0].PriceCents != 15000 || rows[0].BillingPeriod != "annual" || len(rows[0].RequiredFields) != 2 {
		t.Fatalf("csv row 0: %+v", rows[0])
	}
	if rows[0].RequiredFields[1].Type != "document" || rows[0].RequiredFields[1].Label != "Insurance" {
		t.Fatalf("csv row 0 field 1: %+v", rows[0].RequiredFields[1])
	}
	if rows[1].PricingMode != "per_foot" || rows[1].MinimumChargeCents != 20000 || !rows[1].RequiresVessel || rows[1].BillingPeriod != "seasonal" {
		t.Fatalf("csv row 1: %+v", rows[1])
	}

	xlsxRows, err := parseFeeSheetXLSX(validFeeSheetXLSX(t))
	if err != nil {
		t.Fatalf("parseFeeSheetXLSX: %v", err)
	}
	if len(xlsxRows) != 2 {
		t.Fatalf("want 2 xlsx rows, got %d", len(xlsxRows))
	}
	if xlsxRows[0].Name != "Kayak Rack" || xlsxRows[0].PriceCents != 12050 || xlsxRows[0].BillingPeriod != "seasonal" || xlsxRows[0].GLCodeHint != "4200-KAYAK" {
		t.Fatalf("xlsx row 0: %+v", xlsxRows[0])
	}
	if xlsxRows[1].Name != "Transient Slip" || xlsxRows[1].PriceCents != 850 || xlsxRows[1].PricingMode != "per_foot" {
		t.Fatalf("xlsx row 1: %+v", xlsxRows[1])
	}

	// XXE / DOCTYPE declaration inside xlsx must be rejected.
	xxe := buildTestXLSX(t, map[string]string{
		"[Content_Types].xml": `<?xml version="1.0"?><Types/>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0"?><!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><worksheet><sheetData><row><c><v>&xxe;</v></c></row></sheetData></worksheet>`,
	})
	if _, err := parseFeeSheetXLSX(xxe); err == nil {
		t.Fatal("expected error for XXE doctype in xlsx")
	}
}

func TestClaudeFeeSheetExtractor(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "ok":
			resp := map[string]any{
				"id":          "msg_1",
				"type":        "message",
				"role":        "assistant",
				"model":       "claude-test",
				"stop_reason": "end_turn",
				"content": []map[string]any{{
					"type": "text",
					"text": `{"fileWarnings":["Handwritten total column ignored."],"rows":[{"name":"Guest Slip","description":"Overnight dockage","priceCents":600,"pricingMode":"per_foot","minimumChargeCents":6000,"requiresVessel":true,"billingPeriod":"daily","expirationMode":"billing_period","expirationIntervalMonths":0,"renewable":false,"renewalGraceDays":0,"glCodeHint":"4100-SLIPS","spatialModeHint":"inventory","standardConditions":"","requiredFields":[{"label":"Insurance","type":"document"}],"warnings":[]}]}`,
				}},
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "bad_json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_2", "type": "message", "role": "assistant", "stop_reason": "end_turn",
				"content": []map[string]any{{"type": "text", "text": "not json at all"}},
			})
		case "refusal":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_3", "type": "message", "role": "assistant", "stop_reason": "refusal",
				"content": []map[string]any{},
			})
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	ext := NewClaudeFeeSheetExtractorWithConfig("claude-test", srv.URL, "test-key")
	mode = "ok"
	out, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes:       []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
		ContentType: "image/png",
		Filename:    "fees.png",
	})
	if err != nil {
		t.Fatalf("Extract ok: %v", err)
	}
	if len(out.Rows) != 1 || out.Rows[0].Name != "Guest Slip" || out.Rows[0].PriceCents != 600 || out.Rows[0].PricingMode != "per_foot" {
		t.Fatalf("extracted rows: %+v", out)
	}
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Handwritten") {
		t.Fatalf("extracted warnings: %+v", out.Warnings)
	}

	mode = "bad_json"
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg", Filename: "fees.jpg",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("bad_json: want ErrFeeSheetUnreadable, got %v", err)
	}

	mode = "refusal"
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg", Filename: "fees.jpg",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("refusal: want ErrFeeSheetUnreadable, got %v", err)
	}

	// Corrupt PDF is rejected locally by pdfcpu before calling Anthropic.
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte("%PDF-1.4 corrupt"), ContentType: "application/pdf", Filename: "bad.pdf",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("corrupt pdf: want ErrFeeSheetUnreadable, got %v", err)
	}

	// HTTP 500 error triggers summarizeFeeSheetAIError.
	mode = "err"
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg", Filename: "fees.jpg",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("500 err: want ErrFeeSheetUnreadable, got %v", err)
	}
}

func TestFeeSheetNormalizationHelpers(t *testing.T) {
	// Test all billing period, expiration mode, pricing mode, money, bool, and spatial inference branches.
	csvData := "name,price,pricingMode,requiresVessel,billingPeriod,expirationMode,expirationIntervalMonths,renewable,renewalGraceDays,active,spatialMode,requiredFields\n" +
		"Daily Pass,free,flat,false,daily,none,0,no,0,false,area,\"Notes:text, Date:date, Flag:bool, Choice:select\"\n" +
		"Weekly Pass,$15.00,unknown,maybe,weekly,calendar_year_end,0,yes,7,true,mooring,Bad:\n" +
		"Monthly Pass,25,flat,0,monthly,interval,0,1,0,1,weird,\n" +
		"One Time Pass,10,flat,0,one_time,weird,0,0,0,1,,\n" +
		"Beach Zone Pass,30,flat,0,unknown,billing_period,0,0,0,1,,\n"
	rows, err := parseFeeSheetCSV([]byte(csvData))
	if err != nil {
		t.Fatalf("parseFeeSheetCSV: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("want 5 rows, got %d", len(rows))
	}
	if rows[0].PriceCents != 0 || rows[0].BillingPeriod != "daily" || rows[0].ExpirationMode != "none" || rows[0].Active || len(rows[0].RequiredFields) != 4 {
		t.Fatalf("row 0: %+v", rows[0])
	}
	if rows[1].BillingPeriod != "weekly" || rows[1].ExpirationMode != "calendar_year_end" || !rows[1].Renewable || rows[1].RenewalGraceDays != 7 {
		t.Fatalf("row 1: %+v", rows[1])
	}
	if rows[2].BillingPeriod != "monthly" || rows[2].ExpirationMode != "interval" || rows[2].ExpirationIntervalMonths != 12 {
		t.Fatalf("row 2: %+v", rows[2])
	}
	if rows[3].BillingPeriod != "one_time" {
		t.Fatalf("row 3: %+v", rows[3])
	}
	if rows[4].BillingPeriod != "annual" {
		t.Fatalf("row 4: %+v", rows[4])
	}
	if got, _ := suggestSpatialMode("", "Beach Zone Pass", "Sandy beach access", nil); got != "area" {
		t.Fatalf("expected area inference, got %q", got)
	}
	if got, _ := suggestSpatialMode("", "Kayak Storage", "", nil); got != "inventory" {
		t.Fatalf("expected inventory inference, got %q", got)
	}
	if got, _ := suggestSpatialMode("mooring", "Guest Pass", "", nil); got != "none" {
		t.Fatalf("expected non-mooring fallback for mooring hint, got %q", got)
	}
	if got, _ := suggestSpatialMode("unknown-hint", "Slip Pass", "", nil); got != "inventory" {
		t.Fatalf("expected inventory inference on unknown hint, got %q", got)
	}
}

func TestFeeSheetParseMoneyRangesScientificAndDeterministicCols(t *testing.T) {
	// Valid money values including scientific notation and thousand commas.
	for _, tc := range []struct {
		raw        string
		wantCents  int
		wantPerFt  bool
		wantParsed bool
	}{
		{"$150.00", 15000, false, true},
		{"$1,250.50", 125050, false, true},
		{"1.5E+3", 150000, false, true},
		{"$1.5e3 / yr", 150000, false, true},
		{"$8.50 / ft", 850, true, true},
		{"12 per foot", 1200, true, true},
		{"Free", 0, false, true},
		{"$ 42.00 USD", 4200, false, true},
		// Ambiguous multi-number ranges, negative, underscore, and int32 overflow must fail cleanly.
		{"$100 - $200", 0, false, false},
		{"100-200", 0, false, false},
		{"$8 / 25 ft", 0, false, false},
		{"10 20", 0, false, false},
		{"1_000", 0, false, false},
		{"-25.00", 0, false, false},
		{"99999999999", 0, false, false},
		{"", 0, false, false},
	} {
		cents, perFt, ok := parseMoneyCell(tc.raw)
		if ok != tc.wantParsed || cents != tc.wantCents || perFt != tc.wantPerFt {
			t.Fatalf("parseMoneyCell(%q) = (%d, %v, %v), want (%d, %v, %v)",
				tc.raw, cents, perFt, ok, tc.wantCents, tc.wantPerFt, tc.wantParsed)
		}
	}

	// Deterministic column order when two columns map to the same canonical field.
	csvDup := "name,fee,price\nHarbor Pass,$10.00,$25.00\n"
	first, err := parseFeeSheetCSV([]byte(csvDup))
	if err != nil {
		t.Fatalf("parseFeeSheetCSV dup cols: %v", err)
	}
	for i := range 25 {
		again, err := parseFeeSheetCSV([]byte(csvDup))
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if again[0].PriceCents != first[0].PriceCents {
			t.Fatalf("non-deterministic column resolution on iter %d: %d vs %d", i, again[0].PriceCents, first[0].PriceCents)
		}
	}
}

func TestFeeSheetCSVAndXLSXEdgeErrors(t *testing.T) {
	if _, err := parseFeeSheetCSV([]byte("")); err == nil {
		t.Fatal("expected error for empty CSV")
	}
	if _, err := parseFeeSheetCSV([]byte("price,gl\n10,4100\n")); err == nil {
		t.Fatal("expected error for CSV missing name column")
	}
	if _, err := parseFeeSheetCSV([]byte("name,price\n,\n")); err == nil {
		t.Fatal("expected error for CSV with headers but no rows")
	}
	// > 200 rows rejected cleanly.
	var many strings.Builder
	many.WriteString("name,price\n")
	for i := range feeSheetMaxRows + 1 {
		many.WriteString("Permit " + strings.Repeat("x", 1+i%5) + ",10\n")
	}
	if _, err := parseFeeSheetCSV([]byte(many.String())); err == nil {
		t.Fatal("expected error when CSV exceeds max rows")
	}

	// Oversized priceCents integer overflow warns and defaults to 0.
	ovRows, err := parseFeeSheetCSV([]byte("name,priceCents,minimumChargeCents,price,expirationIntervalMonths\nBig,99999999999,99999999999,,abc\nBadMoney,,,,-5\nRange, , ,$100 - $200,6\n"))
	if err != nil || len(ovRows) != 3 {
		t.Fatalf("unexpected result for warning rows: %v %+v", err, ovRows)
	}
	if ovRows[0].PriceCents != 0 || ovRows[0].MinimumChargeCents != 0 || len(ovRows[0].Warnings) == 0 {
		t.Fatalf("expected warnings for overflow priceCents/minCharge: %+v", ovRows[0])
	}
	if ovRows[2].PriceCents != 0 || len(ovRows[2].Warnings) == 0 {
		t.Fatalf("expected warning for range price: %+v", ovRows[2])
	}

	// Corrupt xlsx zip & zip missing worksheets.
	if _, err := parseFeeSheetXLSX([]byte("not a zip")); err == nil {
		t.Fatal("expected error for invalid zip")
	}
	noSheet := buildTestXLSX(t, map[string]string{"xl/sharedStrings.xml": `<sst/>`})
	if _, err := parseFeeSheetXLSX(noSheet); err == nil {
		t.Fatal("expected error for xlsx missing worksheet")
	}
	// FeeSheetError formatting.
	fe := &FeeSheetError{Field: "file", Message: "bad file"}
	if fe.Error() != "bad file" {
		t.Fatalf("FeeSheetError.Error: %q", fe.Error())
	}
}

func TestClaudeFeeSheetExtractorExtraPaths(t *testing.T) {
	var stopReason string
	var textPayload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_extra",
			"type":        "message",
			"role":        "assistant",
			"stop_reason": stopReason,
			"content":     []map[string]any{{"type": "text", "text": textPayload}},
		})
	}))
	defer srv.Close()

	ext := NewClaudeFeeSheetExtractorWithConfig("claude-test", srv.URL, "test-key")

	// Unsupported content type.
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte("abc"), ContentType: "text/csv", Filename: "fees.csv",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("unsupported content type: %v", err)
	}

	// max_tokens stop reason.
	stopReason = "max_tokens"
	textPayload = "{}"
	if _, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg", Filename: "fees.jpg",
	}); !errors.Is(err, ErrFeeSheetUnreadable) {
		t.Fatalf("max_tokens: %v", err)
	}

	// Sanitization, truncation, > max warnings, unknown field type, interval month default, blank row skip.
	stopReason = "end_turn"
	longWarn := strings.Repeat("W", feeSheetMaxWarningLen+20)
	textPayload, _ = jsonMarshalString(map[string]any{
		"fileWarnings": []string{longWarn, "w2", "w3", "w4", "w5", "w6", "w7"},
		"rows": []map[string]any{
			{"name": "   \n  "}, // skipped
			{
				"name":                     "Row\x00 1",
				"priceCents":               1200,
				"pricingMode":              "weird_mode",
				"billingPeriod":            "weird_period",
				"expirationMode":           "interval",
				"expirationIntervalMonths": 0,
				"requiredFields": []map[string]any{
					{"label": "", "type": "text"},
					{"label": "Options", "type": "select"},
					{"label": "Unknown", "type": "custom_type"},
				},
			},
		},
	})
	out, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: []byte{0xff, 0xd8, 0xff}, ContentType: "image/webp", Filename: "fees.webp",
	})
	if err != nil {
		t.Fatalf("Extract sanitized: %v", err)
	}
	if len(out.Warnings) != 6 || len(out.Rows) != 1 {
		t.Fatalf("unexpected out: %+v", out)
	}
	if out.Rows[0].ExpirationIntervalMonths != 12 || len(out.Rows[0].RequiredFields) != 2 || out.Rows[0].RequiredFields[0].Type != "text" {
		t.Fatalf("row 0 normalization: %+v", out.Rows[0])
	}

	// summarizeFeeSheetAIError branches.
	if got := summarizeFeeSheetAIError(context.DeadlineExceeded); got != "timed out" {
		t.Fatalf("DeadlineExceeded: %q", got)
	}
	if got := summarizeFeeSheetAIError(context.Canceled); got != "canceled" {
		t.Fatalf("Canceled: %q", got)
	}
	if got := summarizeFeeSheetAIError(errors.New("boom")); got != "request failed" {
		t.Fatalf("generic err: %q", got)
	}
}

func jsonMarshalString(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func buildMinimalOnePagePDF() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offs := make([]int, 5)
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R >>\nendobj\n",
		"4 0 obj\n<< /Length 0 >>\nstream\n\nendstream\nendobj\n",
	}
	for i, obj := range objs {
		offs[i+1] = buf.Len()
		buf.WriteString(obj)
	}
	xref := buf.Len()
	buf.WriteString(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", len(objs)+1))
	for i := 1; i <= len(objs); i++ {
		buf.WriteString(fmt.Sprintf("%010d 00000 n \n", offs[i]))
	}
	buf.WriteString(fmt.Sprintf("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref))
	return buf.Bytes()
}

func TestFeeSheetXLSXCellsPDFAndGLSuggestions(t *testing.T) {
	// Valid 1-page PDF triggers document block path in ClaudeFeeSheetExtractor.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_pdf", "type": "message", "role": "assistant", "stop_reason": "end_turn",
			"content": []map[string]any{{"type": "text", "text": `{"fileWarnings":[],"rows":[{"name":"PDF Permit","priceCents":5000,"pricingMode":"flat","billingPeriod":"annual","expirationMode":"billing_period","requiredFields":[]}]}`}},
		})
	}))
	defer srv.Close()

	ext := NewClaudeFeeSheetExtractorWithConfig("claude-test", srv.URL, "test-key")
	pdfOut, err := ext.Extract(context.Background(), FeeSheetExtractInput{
		Bytes: buildMinimalOnePagePDF(), ContentType: "application/pdf", Filename: "fees.pdf",
	})
	if err != nil || len(pdfOut.Rows) != 1 || pdfOut.Rows[0].Name != "PDF Permit" {
		t.Fatalf("valid PDF extract: err=%v out=%+v", err, pdfOut)
	}

	// NewClaudeFeeSheetExtractor wraps a preconfigured Anthropic SDK client cleanly.
	wrappedExt := NewClaudeFeeSheetExtractor(
		anthropic.NewClient(option.WithAPIKey("test"), option.WithBaseURL(srv.URL)),
		"claude-test",
	)
	if wrappedExt == nil {
		t.Fatal("expected non-nil NewClaudeFeeSheetExtractor")
	}

	// Sparse columns, boolean cells, invalid refs, and ZIP entry count cap on XLSX.
	sparseXLSX := buildTestXLSX(t, map[string]string{
		"[Content_Types].xml": `<?xml version="1.0"?><Types/>`,
		"xl/sharedStrings.xml": `<?xml version="1.0"?><sst><si><t>name</t></si><si><t>price</t></si><si><t>active</t></si><si><t>Guest</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0"?><worksheet><sheetData>` +
			`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c><c r="D1" t="s"><v>2</v></c></row>` +
			`<row r="2"><c r="A2" t="s"><v>3</v></c><c r="C2"><v>45.00</v></c><c r="D2" t="b"><v>1</v></c></row>` +
			`</sheetData></worksheet>`,
	})
	sparseRows, err := parseFeeSheetXLSX(sparseXLSX)
	if err != nil || len(sparseRows) != 1 || sparseRows[0].PriceCents != 4500 || !sparseRows[0].Active {
		t.Fatalf("sparse xlsx parse: err=%v rows=%+v", err, sparseRows)
	}

	tooManyFiles := map[string]string{}
	for i := range feeSheetMaxXLSXFiles + 2 {
		tooManyFiles[fmt.Sprintf("xl/extra_%d.xml", i)] = "<a/>"
	}
	if _, err := parseFeeSheetXLSX(buildTestXLSX(t, tooManyFiles)); err == nil {
		t.Fatal("expected error for zip exceeding max files")
	}

	// suggestGLCode branches: inactive code, UNASSIGNED placeholder, token-based description match, and ambiguous fallback.
	idActive := uuid.New()
	idInactive := uuid.New()
	idUnassigned := uuid.New()
	glList := []gen.ListGLCodesRow{
		{ID: idUnassigned, Code: "UNASSIGNED", Description: "Placeholder", Active: true},
		{ID: idInactive, Code: "4100-OLD", Description: "Retired mooring code", Active: false},
		{ID: idActive, Code: "4200-RACK", Description: "Kayak rack storage permits", Active: true},
	}
	if gid, _, warns := suggestGLCode("4100-OLD", "Kayak Pass", nil, glList); gid == nil || *gid != idActive || len(warns) == 0 {
		t.Fatalf("inactive GL suggestion: gid=%v warns=%v", gid, warns)
	}
	if gid, _, warns := suggestGLCode("", "Kayak rack fee", nil, glList); gid == nil || *gid != idActive || len(warns) != 0 {
		t.Fatalf("token-match GL suggestion: gid=%v warns=%v", gid, warns)
	}
	if gid, _, warns := suggestGLCode("", "Unrelated Fee", nil, []gen.ListGLCodesRow{glList[0]}); gid != nil || len(warns) == 0 {
		t.Fatalf("unassigned-only GL suggestion: gid=%v warns=%v", gid, warns)
	}
}
