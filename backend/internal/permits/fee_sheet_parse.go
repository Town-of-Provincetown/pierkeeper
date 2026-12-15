package permits

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/fields"
)

const (
	// FeeSheetMaxUploadBytes bounds fee-sheet uploads (10 MB).
	FeeSheetMaxUploadBytes int64 = 10 << 20

	feeSheetMaxXLSXFiles      = 64
	feeSheetMaxXLSXEntryBytes = 5 << 20
	feeSheetMaxXLSXTotalBytes = 20 << 20
	feeSheetMaxRows           = 250
	feeSheetMaxCols           = 64
)

// FeeSheetFormat identifies the normalized uploaded file format.
type FeeSheetFormat string

const (
	FeeSheetFormatCSV   FeeSheetFormat = "csv"
	FeeSheetFormatXLSX  FeeSheetFormat = "xlsx"
	FeeSheetFormatPDF   FeeSheetFormat = "pdf"
	FeeSheetFormatImage FeeSheetFormat = "image"
)

// ErrFeeSheetInvalid is wrapped by FeeSheetError for 400 validation refusals.
var ErrFeeSheetInvalid = errors.New("invalid fee sheet")

// FeeSheetError describes a refusal on a named request field (convention #9).
type FeeSheetError struct {
	Field   string
	Message string
	Err     error
}

func (e *FeeSheetError) Error() string { return e.Message }

func (e *FeeSheetError) Unwrap() error {
	if e.Err != nil {
		return e.Err
	}
	return ErrFeeSheetInvalid
}

func feeSheetFileErr(msg string) *FeeSheetError {
	return &FeeSheetError{Field: "file", Message: msg, Err: ErrFeeSheetInvalid}
}

// RawFeeSheetRow holds one parsed or extracted permit-type row before tenant matching.
type RawFeeSheetRow struct {
	SourceLine               *int
	Name                     string
	Slug                     string
	Description              string
	StandardConditions       string
	PriceCents               int
	PricingMode              string
	MinimumChargeCents       int
	RequiresVessel           bool
	BillingPeriod            string
	ExpirationMode           string
	ExpirationIntervalMonths int
	Renewable                bool
	RenewalGraceDays         int
	Active                   bool
	GLCodeHint               string
	SpatialModeHint          string
	RequiredFields           []FieldInput
	Warnings                 []string
}

// DetectFeeSheetUpload validates size, magic bytes, and file extension, returning the format and content type.
func DetectFeeSheetUpload(filename string, data []byte) (FeeSheetFormat, string, error) {
	if len(data) == 0 {
		return "", "", feeSheetFileErr("Choose a fee sheet file to upload.")
	}
	if int64(len(data)) > FeeSheetMaxUploadBytes {
		return "", "", feeSheetFileErr("The fee sheet file is too large (10 MB at most).")
	}

	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(filename)))

	// Reject legacy binary .xls (OLE2 compound document).
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		return "", "", feeSheetFileErr("Legacy .xls files are not supported. Save the spreadsheet as .xlsx or CSV and try again.")
	}

	// PDF magic check (%PDF- in first 1024 bytes).
	if bytes.Contains(data[:min(1024, len(data))], []byte("%PDF-")) {
		if ext != "" && ext != ".pdf" {
			return "", "", feeSheetFileErr("This file is a PDF, not a " + ext + " file. Upload a valid CSV, Excel (.xlsx), PDF, or photo.")
		}
		return FeeSheetFormatPDF, "application/pdf", nil
	}

	// Image magic check via net/http sniff (JPEG, PNG, WebP).
	sniffed := sniffContentType(data)
	switch sniffed {
	case "image/jpeg":
		if ext != "" && ext != ".jpg" && ext != ".jpeg" {
			return "", "", feeSheetFileErr("This file is a JPEG image, not a " + ext + " file.")
		}
		return FeeSheetFormatImage, "image/jpeg", nil
	case "image/png":
		if ext != "" && ext != ".png" {
			return "", "", feeSheetFileErr("This file is a PNG image, not a " + ext + " file.")
		}
		return FeeSheetFormatImage, "image/png", nil
	case "image/webp":
		if ext != "" && ext != ".webp" {
			return "", "", feeSheetFileErr("This file is a WebP image, not a " + ext + " file.")
		}
		return FeeSheetFormatImage, "image/webp", nil
	}

	// ZIP / XLSX magic check (PK\x03\x04 or empty zip PK\x05\x06).
	if len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && ((data[2] == 0x03 && data[3] == 0x04) || (data[2] == 0x05 && data[3] == 0x06)) {
		if ext != "" && ext != ".xlsx" {
			return "", "", feeSheetFileErr("This file is an Excel (.xlsx) or ZIP archive, not a " + ext + " file.")
		}
		if err := validateXLSXContainer(data); err != nil {
			return "", "", err
		}
		return FeeSheetFormatXLSX, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", nil
	}

	// If the filename promised a binary format, reject non-matching bytes clearly.
	switch ext {
	case ".pdf", ".png", ".jpg", ".jpeg", ".webp", ".xlsx":
		return "", "", feeSheetFileErr("This file does not look like a valid " + strings.TrimPrefix(ext, ".") + " file. Upload a CSV, Excel (.xlsx), PDF, PNG, JPEG, or WebP file.")
	case ".gif", ".bmp", ".tiff", ".tif", ".svg", ".doc", ".docx", ".xls", ".numbers":
		return "", "", feeSheetFileErr("Unsupported file type. Upload a CSV, Excel (.xlsx), PDF, PNG, JPEG, or WebP file.")
	}

	// CSV check: must be valid UTF-8 text without NUL bytes.
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return "", "", feeSheetFileErr("Unsupported file format. Upload a CSV, Excel (.xlsx), PDF, PNG, JPEG, or WebP file.")
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if trimmed == "" {
		return "", "", feeSheetFileErr("The fee sheet file is empty.")
	}
	lowerHead := strings.ToLower(trimmed[:min(64, len(trimmed))])
	if strings.HasPrefix(lowerHead, "<html") || strings.HasPrefix(lowerHead, "<!doctype") || strings.HasPrefix(lowerHead, "<svg") || strings.HasPrefix(lowerHead, "<?xml") {
		return "", "", feeSheetFileErr("Unsupported file format. Upload a CSV, Excel (.xlsx), PDF, PNG, JPEG, or WebP file.")
	}
	if ext != "" && ext != ".csv" && ext != ".txt" {
		return "", "", feeSheetFileErr("Unsupported file extension. Upload a CSV, Excel (.xlsx), PDF, PNG, JPEG, or WebP file.")
	}
	return FeeSheetFormatCSV, "text/csv", nil
}

func sniffContentType(data []byte) string {
	ct := http.DetectContentType(data)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.TrimSpace(strings.ToLower(ct))
}

func validateXLSXContainer(data []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return feeSheetFileErr("This Excel (.xlsx) file is corrupt or unreadable.")
	}
	if len(zr.File) == 0 || len(zr.File) > feeSheetMaxXLSXFiles {
		return feeSheetFileErr("This Excel (.xlsx) file is corrupt or has too many entries.")
	}
	hasContentTypes := false
	hasXL := false
	for _, f := range zr.File {
		name := strings.TrimPrefix(path.Clean("/"+f.Name), "/")
		if name == "[Content_Types].xml" {
			hasContentTypes = true
		}
		if strings.HasPrefix(name, "xl/") {
			hasXL = true
		}
	}
	if !hasContentTypes || !hasXL {
		return feeSheetFileErr("This ZIP file is not a valid Excel (.xlsx) workbook.")
	}
	return nil
}

// parseFeeSheetCSV parses a CSV file into normalized RawFeeSheetRow entries.
func parseFeeSheetCSV(data []byte) ([]RawFeeSheetRow, error) {
	cleaned := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	cleaned = bytes.ReplaceAll(cleaned, []byte("\r\n"), []byte("\n"))
	cleaned = bytes.ReplaceAll(cleaned, []byte("\r"), []byte("\n"))

	r := csv.NewReader(bytes.NewReader(cleaned))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, feeSheetFileErr("The CSV file could not be read. Check that quotes and commas are valid.")
	}
	return parseFeeSheetTable(records)
}

// parseFeeSheetXLSX safely extracts the first worksheet from an .xlsx archive and parses it.
func parseFeeSheetXLSX(data []byte) ([]RawFeeSheetRow, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, feeSheetFileErr("This Excel (.xlsx) file is corrupt or unreadable.")
	}
	if len(zr.File) == 0 || len(zr.File) > feeSheetMaxXLSXFiles {
		return nil, feeSheetFileErr("This Excel (.xlsx) file is corrupt or has too many entries.")
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		norm := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, `\`, "/")), "/")
		entries[norm] = f
	}

	var totalRead int64
	readEntry := func(name string, required bool) ([]byte, error) {
		f, ok := entries[name]
		if !ok {
			if required {
				return nil, feeSheetFileErr("This Excel (.xlsx) file is missing worksheet data.")
			}
			return nil, nil
		}
		if f.UncompressedSize64 > uint64(feeSheetMaxXLSXEntryBytes) {
			return nil, feeSheetFileErr("This Excel (.xlsx) file contains a worksheet that is too large.")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, feeSheetFileErr("This Excel (.xlsx) file could not be opened.")
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, feeSheetMaxXLSXEntryBytes+1))
		if err != nil {
			return nil, feeSheetFileErr("This Excel (.xlsx) file could not be read.")
		}
		if int64(len(b)) > feeSheetMaxXLSXEntryBytes {
			return nil, feeSheetFileErr("This Excel (.xlsx) file contains a worksheet that is too large.")
		}
		totalRead += int64(len(b))
		if totalRead > feeSheetMaxXLSXTotalBytes {
			return nil, feeSheetFileErr("This Excel (.xlsx) file expands past the allowed size limit.")
		}
		return b, nil
	}

	var sharedStrings []string
	if ssBytes, err := readEntry("xl/sharedStrings.xml", false); err != nil {
		return nil, err
	} else if len(ssBytes) > 0 {
		sharedStrings, err = parseXLSXSharedStrings(ssBytes)
		if err != nil {
			return nil, err
		}
	}

	sheetPath, err := findFirstWorksheetPath(entries, readEntry)
	if err != nil {
		return nil, err
	}
	sheetBytes, err := readEntry(sheetPath, true)
	if err != nil {
		return nil, err
	}
	table, err := parseXLSXWorksheet(sheetBytes, sharedStrings)
	if err != nil {
		return nil, err
	}
	return parseFeeSheetTable(table)
}

func newSafeXMLDecoder(data []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	d.Entity = map[string]string{}
	return d
}

func checkXMLTokenSafe(tok xml.Token) error {
	if dir, ok := tok.(xml.Directive); ok {
		upper := strings.ToUpper(string(dir))
		if strings.Contains(upper, "DOCTYPE") || strings.Contains(upper, "ENTITY") {
			return feeSheetFileErr("This Excel (.xlsx) file contains unsupported XML declarations.")
		}
	}
	return nil
}

func parseXLSXSharedStrings(data []byte) ([]string, error) {
	d := newSafeXMLDecoder(data)
	var out []string
	var inSI bool
	var inT bool
	var cur strings.Builder
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, feeSheetFileErr("This Excel (.xlsx) file has corrupt shared strings.")
		}
		if err := checkXMLTokenSafe(tok); err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				cur.Reset()
			case "t":
				if inSI {
					inT = true
				}
			}
		case xml.CharData:
			if inSI && inT {
				cur.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "si":
				inSI = false
				out = append(out, cur.String())
			}
		}
	}
	return out, nil
}

func findFirstWorksheetPath(entries map[string]*zip.File, readEntry func(string, bool) ([]byte, error)) (string, error) {
	wbBytes, err := readEntry("xl/workbook.xml", false)
	if err != nil {
		return "", err
	}
	relsBytes, err := readEntry("xl/_rels/workbook.xml.rels", false)
	if err != nil {
		return "", err
	}
	if len(wbBytes) > 0 && len(relsBytes) > 0 {
		rID := firstSheetRelID(wbBytes)
		if rID != "" {
			if target := resolveRelTarget(relsBytes, rID); target != "" {
				norm := strings.TrimPrefix(target, "/")
				if !strings.HasPrefix(norm, "xl/") {
					norm = path.Clean("xl/" + norm)
				}
				norm = strings.TrimPrefix(norm, "/")
				if _, ok := entries[norm]; ok {
					return norm, nil
				}
			}
		}
	}
	if _, ok := entries["xl/worksheets/sheet1.xml"]; ok {
		return "xl/worksheets/sheet1.xml", nil
	}
	for name := range entries {
		if strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml") {
			return name, nil
		}
	}
	return "", feeSheetFileErr("This Excel (.xlsx) file contains no worksheets.")
}

func firstSheetRelID(wbBytes []byte) string {
	d := newSafeXMLDecoder(wbBytes)
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if err := checkXMLTokenSafe(tok); err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "sheet" {
			for _, a := range se.Attr {
				if a.Name.Local == "id" {
					return a.Value
				}
			}
		}
	}
}

func resolveRelTarget(relsBytes []byte, relID string) string {
	d := newSafeXMLDecoder(relsBytes)
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if err := checkXMLTokenSafe(tok); err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			var id, target string
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "Id":
					id = a.Value
				case "Target":
					target = a.Value
				}
			}
			if id == relID {
				return target
			}
		}
	}
}

func parseXLSXWorksheet(data []byte, sharedStrings []string) ([][]string, error) {
	d := newSafeXMLDecoder(data)
	var rows [][]string
	var curRow []string
	var inRow bool
	var inCell bool
	var cellType string
	var cellCol int
	var nextSeqCol int
	var inVal bool
	var inInline bool
	var inInlineT bool
	var valBuf strings.Builder

	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, feeSheetFileErr("This Excel (.xlsx) worksheet is corrupt or unreadable.")
		}
		if err := checkXMLTokenSafe(tok); err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow = true
				curRow = nil
				nextSeqCol = 0
			case "c":
				if !inRow {
					continue
				}
				inCell = true
				cellType = ""
				cellCol = nextSeqCol
				valBuf.Reset()
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "t":
						cellType = a.Value
					case "r":
						if idx, ok := xlsxColIndex(a.Value); ok {
							cellCol = idx
						}
					}
				}
				nextSeqCol = cellCol + 1
			case "v":
				if inCell {
					inVal = true
					valBuf.Reset()
				}
			case "is":
				if inCell {
					inInline = true
					valBuf.Reset()
				}
			case "t":
				if inCell && inInline {
					inInlineT = true
				}
			}
		case xml.CharData:
			if inCell && (inVal || (inInline && inInlineT)) {
				valBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inVal = false
			case "t":
				inInlineT = false
			case "is":
				inInline = false
			case "c":
				if !inCell {
					continue
				}
				inCell = false
				if cellCol >= 0 && cellCol < feeSheetMaxCols {
					val := resolveXLSXCellValue(cellType, valBuf.String(), sharedStrings)
					for len(curRow) <= cellCol {
						curRow = append(curRow, "")
					}
					curRow[cellCol] = val
				}
			case "row":
				if inRow {
					inRow = false
					rows = append(rows, curRow)
					if len(rows) > feeSheetMaxRows+20 {
						return nil, feeSheetFileErr(fmt.Sprintf("This fee sheet has too many rows (at most %d permit types).", feeSheetMaxRows))
					}
				}
			}
		}
	}
	return rows, nil
}

func xlsxColIndex(ref string) (int, bool) {
	col := 0
	seen := false
	for _, r := range ref {
		if r >= 'A' && r <= 'Z' {
			col = col*26 + int(r-'A'+1)
			seen = true
		} else if r >= 'a' && r <= 'z' {
			col = col*26 + int(r-'a'+1)
			seen = true
		} else {
			break
		}
	}
	if !seen {
		return 0, false
	}
	return col - 1, true
}

func resolveXLSXCellValue(cellType, raw string, shared []string) string {
	switch cellType {
	case "s":
		idx, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || idx < 0 || idx >= len(shared) {
			return ""
		}
		return shared[idx]
	case "b":
		if strings.TrimSpace(raw) == "1" {
			return "true"
		}
		return "false"
	case "e":
		return ""
	default:
		return raw
	}
}

var colAliases = map[string]string{
	"name":                     "name",
	"permittype":               "name",
	"permitname":               "name",
	"feename":                  "name",
	"permit":                   "name",
	"title":                    "name",
	"item":                     "name",
	"category":                 "name",
	"slug":                     "slug",
	"link":                     "slug",
	"description":              "description",
	"desc":                     "description",
	"notes":                    "description",
	"details":                  "description",
	"price":                    "price",
	"fee":                      "price",
	"amount":                   "price",
	"rate":                     "price",
	"cost":                     "price",
	"priceusd":                 "price",
	"feeusd":                   "price",
	"pricecents":               "priceCents",
	"pricingmode":              "pricingMode",
	"pricing":                  "pricingMode",
	"ratetype":                 "pricingMode",
	"unit":                     "pricingMode",
	"minimumcharge":            "minimumCharge",
	"minimum":                  "minimumCharge",
	"mincharge":                "minimumCharge",
	"minfee":                   "minimumCharge",
	"floor":                    "minimumCharge",
	"minimumchargecents":       "minimumChargeCents",
	"requiresvessel":           "requiresVessel",
	"vesselrequired":           "requiresVessel",
	"boatrequired":             "requiresVessel",
	"requiresboat":             "requiresVessel",
	"vessel":                   "requiresVessel",
	"billingperiod":            "billingPeriod",
	"period":                   "billingPeriod",
	"frequency":                "billingPeriod",
	"billingfrequency":         "billingPeriod",
	"billing":                  "billingPeriod",
	"term":                     "billingPeriod",
	"expirationmode":           "expirationMode",
	"expires":                  "expirationMode",
	"expiration":               "expirationMode",
	"expiry":                   "expirationMode",
	"expirationintervalmonths": "expirationIntervalMonths",
	"intervalmonths":           "expirationIntervalMonths",
	"months":                   "expirationIntervalMonths",
	"renewable":                "renewable",
	"canrenew":                 "renewable",
	"renewalgracedays":         "renewalGraceDays",
	"gracedays":                "renewalGraceDays",
	"glcode":                   "glCode",
	"gl":                       "glCode",
	"accountcode":              "glCode",
	"accountingcode":           "glCode",
	"revenuecode":              "glCode",
	"fundcode":                 "glCode",
	"spatialmode":              "spatialMode",
	"locationmode":             "spatialMode",
	"where":                    "spatialMode",
	"placement":                "spatialMode",
	"space":                    "spatialMode",
	"standardconditions":       "standardConditions",
	"conditions":               "standardConditions",
	"terms":                    "standardConditions",
	"requiredfields":           "requiredFields",
	"fields":                   "requiredFields",
	"customfields":             "requiredFields",
	"active":                   "active",
	"enabled":                  "active",
	"onsale":                   "active",
}

func normalizeColKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parseFeeSheetTable(table [][]string) ([]RawFeeSheetRow, error) {
	if len(table) == 0 {
		return nil, feeSheetFileErr("The fee sheet has no rows to import.")
	}

	headerIdx := -1
	var colMap map[int]string
	limit := min(10, len(table))
	for i := range limit {
		if isBlankSlice(table[i]) {
			continue
		}
		m := mapHeaderRow(table[i])
		if hasCanonical(m, "name") && (len(m) >= 2 || len(table) > i+1) {
			headerIdx = i
			colMap = m
			break
		}
	}
	if headerIdx < 0 {
		return nil, feeSheetFileErr("Could not find a header row with a permit name column (such as \"name\"). Download the CSV template to see the expected columns.")
	}

	var colIndices []int
	for colIdx := range colMap {
		colIndices = append(colIndices, colIdx)
	}
	slices.Sort(colIndices)

	var out []RawFeeSheetRow
	for i := headerIdx + 1; i < len(table); i++ {
		rec := table[i]
		if isBlankSlice(rec) {
			continue
		}
		vals := map[string]string{}
		for _, colIdx := range colIndices {
			key := colMap[colIdx]
			if colIdx < len(rec) {
				v := strings.TrimSpace(rec[colIdx])
				if v != "" {
					vals[key] = v
				}
			}
		}
		name := strings.TrimSpace(vals["name"])
		if name == "" {
			continue
		}
		if len(out) >= feeSheetMaxRows {
			return nil, feeSheetFileErr(fmt.Sprintf("Import at most %d permit types at a time.", feeSheetMaxRows))
		}
		lineNum := i + 1
		out = append(out, buildRawRowFromCols(lineNum, vals))
	}

	if len(out) == 0 {
		return nil, feeSheetFileErr("The fee sheet has headers, but no permit type rows.")
	}
	return out, nil
}

func mapHeaderRow(row []string) map[int]string {
	m := map[int]string{}
	for i, cell := range row {
		key := normalizeColKey(cell)
		if canonical, ok := colAliases[key]; ok {
			m[i] = canonical
		}
	}
	return m
}

func hasCanonical(m map[int]string, target string) bool {
	for _, v := range m {
		if v == target {
			return true
		}
	}
	return false
}

func isBlankSlice(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

func buildRawRowFromCols(lineNum int, vals map[string]string) RawFeeSheetRow {
	var warnings []string

	priceCents := 0
	inferredPerFoot := false
	if raw, ok := vals["priceCents"]; ok {
		if c, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && c >= 0 && c <= math.MaxInt32 {
			priceCents = c
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read priceCents %q; defaulted to $0.00.", raw))
		}
	} else if raw, ok := vals["price"]; ok {
		c, perFoot, ok := parseMoneyCell(raw)
		if ok {
			priceCents = c
			inferredPerFoot = perFoot
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read price %q; defaulted to $0.00.", raw))
		}
	} else {
		warnings = append(warnings, "Price was missing; defaulted to $0.00.")
	}

	pricingMode, pmWarn := normalizePricingMode(vals["pricingMode"], inferredPerFoot)
	if pmWarn != "" {
		warnings = append(warnings, pmWarn)
	}

	minCents := 0
	if raw, ok := vals["minimumChargeCents"]; ok {
		if c, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && c >= 0 && c <= math.MaxInt32 {
			minCents = c
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read minimumChargeCents %q; defaulted to $0.00.", raw))
		}
	} else if raw, ok := vals["minimumCharge"]; ok {
		if c, _, ok := parseMoneyCell(raw); ok {
			minCents = c
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read minimum charge %q; defaulted to $0.00.", raw))
		}
	}

	requiresVessel := false
	if raw, ok := vals["requiresVessel"]; ok {
		if b, ok := parseBoolCell(raw); ok {
			requiresVessel = b
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read requiresVessel %q; defaulted to false.", raw))
		}
	}
	if pricingMode == billing.PricingModePerFoot && !requiresVessel {
		requiresVessel = true
	}

	billingPeriod, bpWarn := normalizeBillingPeriod(vals["billingPeriod"])
	if bpWarn != "" {
		warnings = append(warnings, bpWarn)
	}

	expMode, expWarn := normalizeExpirationMode(vals["expirationMode"])
	if expWarn != "" {
		warnings = append(warnings, expWarn)
	}
	expMonths := 0
	if raw, ok := vals["expirationIntervalMonths"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			expMonths = n
		} else {
			warnings = append(warnings, fmt.Sprintf("Could not read expirationIntervalMonths %q.", raw))
		}
	}
	if expMode == "interval" && expMonths < 1 {
		expMonths = 12
		warnings = append(warnings, "Interval expiration had no month count; defaulted to 12 months.")
	}

	renewable := false
	if raw, ok := vals["renewable"]; ok {
		if b, ok := parseBoolCell(raw); ok {
			renewable = b
		}
	}
	graceDays := 0
	if raw, ok := vals["renewalGraceDays"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			graceDays = n
		}
	}

	active := true
	if raw, ok := vals["active"]; ok {
		if b, ok := parseBoolCell(raw); ok {
			active = b
		}
	}

	reqFields, rfWarns := parseRequiredFieldsCell(vals["requiredFields"])
	warnings = append(warnings, rfWarns...)

	line := lineNum
	return RawFeeSheetRow{
		SourceLine:               &line,
		Name:                     strings.TrimSpace(vals["name"]),
		Slug:                     strings.TrimSpace(vals["slug"]),
		Description:              strings.TrimSpace(vals["description"]),
		StandardConditions:       strings.TrimSpace(vals["standardConditions"]),
		PriceCents:               priceCents,
		PricingMode:              pricingMode,
		MinimumChargeCents:       minCents,
		RequiresVessel:           requiresVessel,
		BillingPeriod:            billingPeriod,
		ExpirationMode:           expMode,
		ExpirationIntervalMonths: expMonths,
		Renewable:                renewable,
		RenewalGraceDays:         graceDays,
		Active:                   active,
		GLCodeHint:               strings.TrimSpace(vals["glCode"]),
		SpatialModeHint:          strings.TrimSpace(vals["spatialMode"]),
		RequiredFields:           reqFields,
		Warnings:                 warnings,
	}
}

var (
	reMoneyPerFoot = regexp.MustCompile(`(?i)(?:/\s*(?:ft|foot)\b|\bper\s+(?:ft|foot)\b)`)
	reMoneyPeriod  = regexp.MustCompile(`(?i)(?:/\s*(?:yr|year|mo|month)\b|\bper\s+(?:yr|year|mo|month)\b|\busd\b)`)
	reMoneyCommas  = regexp.MustCompile(`^\d{1,3}(?:,\d{3})+(?:\.\d+)?(?:[eE][+-]?\d+)?$`)
)

func parseMoneyCell(raw string) (cents int, perFoot bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, false
	}
	if reMoneyPerFoot.MatchString(s) {
		perFoot = true
	}
	cleaned := reMoneyPerFoot.ReplaceAllString(s, " ")
	cleaned = reMoneyPeriod.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	if strings.EqualFold(cleaned, "free") || strings.EqualFold(cleaned, "none") || strings.EqualFold(cleaned, "n/a") {
		return 0, perFoot, true
	}
	if strings.HasPrefix(cleaned, "$") {
		cleaned = strings.TrimSpace(cleaned[1:])
	}
	if cleaned == "" || strings.ContainsRune(cleaned, '_') {
		return 0, false, false
	}
	if reMoneyCommas.MatchString(cleaned) {
		cleaned = strings.ReplaceAll(cleaned, ",", "")
	}
	f, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, false, false
	}
	centsF := math.Round(f * 100)
	if centsF > float64(math.MaxInt32) {
		return 0, false, false
	}
	return int(centsF), perFoot, true
}

func parseBoolCell(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "t", "yes", "y", "1":
		return true, true
	case "false", "f", "no", "n", "0":
		return false, true
	default:
		return false, false
	}
}

func normalizePricingMode(raw string, inferredPerFoot bool) (string, string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.NewReplacer("-", "_", " ", "_").Replace(s)
	switch s {
	case "":
		if inferredPerFoot {
			return billing.PricingModePerFoot, ""
		}
		return billing.PricingModeFlat, ""
	case "flat", "fixed", "flat_fee":
		return billing.PricingModeFlat, ""
	case "per_foot", "per_ft", "foot", "ft", "loa", "per_foot_loa":
		return billing.PricingModePerFoot, ""
	default:
		if inferredPerFoot {
			return billing.PricingModePerFoot, fmt.Sprintf("Unrecognized pricing mode %q; used per_foot from rate.", raw)
		}
		return billing.PricingModeFlat, fmt.Sprintf("Unrecognized pricing mode %q; defaulted to flat.", raw)
	}
}

func normalizeBillingPeriod(raw string) (string, string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.NewReplacer("-", "_", " ", "_").Replace(s)
	switch s {
	case "":
		return "annual", "Billing period was missing; defaulted to annual."
	case "one_time", "onetime", "once", "single":
		return "one_time", ""
	case "daily", "day", "per_day", "night", "nightly":
		return "daily", ""
	case "weekly", "week", "per_week":
		return "weekly", ""
	case "monthly", "month", "per_month":
		return "monthly", ""
	case "seasonal", "season", "per_season":
		return "seasonal", ""
	case "annual", "annually", "yearly", "year", "per_year":
		return "annual", ""
	default:
		return "annual", fmt.Sprintf("Unrecognized billing period %q; defaulted to annual.", raw)
	}
}

func normalizeExpirationMode(raw string) (string, string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.NewReplacer("-", "_", " ", "_").Replace(s)
	switch s {
	case "", "billing_period", "period", "end_of_period":
		return "billing_period", ""
	case "none", "never", "no_expiry":
		return "none", ""
	case "interval", "every_n", "months":
		return "interval", ""
	case "calendar_year_end", "year_end", "dec_31", "calendar_year":
		return "calendar_year_end", ""
	default:
		return "billing_period", fmt.Sprintf("Unrecognized expiration mode %q; defaulted to billing_period.", raw)
	}
}

func parseRequiredFieldsCell(raw string) ([]FieldInput, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '|'
	})
	var out []FieldInput
	var warns []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		label := p
		ft := "text"
		if idx := strings.LastIndex(p, ":"); idx > 0 && idx < len(p)-1 {
			candLabel := strings.TrimSpace(p[:idx])
			candType := strings.ToLower(strings.TrimSpace(p[idx+1:]))
			switch candType {
			case "text", "number", "date", "boolean", "document":
				label = candLabel
				ft = candType
			case "doc", "file", "upload":
				label = candLabel
				ft = "document"
			case "bool", "yesno", "checkbox":
				label = candLabel
				ft = "boolean"
			case "select":
				label = candLabel
				ft = "text"
				warns = append(warns, fmt.Sprintf("Field %q uses select without options; set to text.", candLabel))
			}
		}
		if label != "" {
			out = append(out, FieldInput{
				Label:       label,
				Type:        ft,
				Requirement: fields.RequirementSubmit,
				Options:     []string{},
				Config:      map[string]any{},
			})
		}
	}
	return out, warns
}
