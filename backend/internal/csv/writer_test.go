package csv_test

import (
	"bytes"
	stdcsv "encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
)

func TestFormatCellRFC4180AndFormulaNeutralization(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain", in: "Harbor Master", want: "Harbor Master"},
		{name: "unicode", in: "Mooring #42 — Café", want: "Mooring #42 — Café"},
		{name: "comma", in: "Provincetown, MA", want: `"Provincetown, MA"`},
		{name: "quotes", in: `Slip "A"`, want: `"Slip ""A"""`},
		{name: "newline", in: "line1\nline2", want: "\"line1\nline2\""},
		{name: "crlf", in: "line1\r\nline2", want: "\"line1\r\nline2\""},
		{name: "apostrophe_safe", in: "O'Brien", want: "O'Brien"},
		{name: "mid_equals_safe", in: "key=value", want: "key=value"},
		{name: "mid_dash_safe", in: "508-555-0100", want: "508-555-0100"},
		{name: "leading_space_safe", in: " note", want: " note"},
		{name: "leading_lf_safe", in: "\nnote", want: "\"\nnote\""},
		{name: "formula_equals", in: "=SUM(A1:A2)", want: "'=SUM(A1:A2)"},
		{name: "formula_plus", in: "+1+1", want: "'+1+1"},
		{name: "formula_minus", in: "-1+1", want: "'-1+1"},
		{name: "formula_at", in: "@SUM(A1)", want: "'@SUM(A1)"},
		{name: "formula_tab", in: "\t=cmd", want: "'\t=cmd"},
		{name: "formula_tab_text", in: "\tfoo", want: "'\tfoo"},
		{name: "formula_cr", in: "\r=cmd", want: "\"'\r=cmd\""},
		{name: "formula_cr_text", in: "\rfoo", want: "\"'\rfoo\""},
		{name: "formula_space_then_equals", in: "  =CMD()", want: "'  =CMD()"},
		{name: "formula_lf_then_plus", in: "\n+1+1", want: "\"'\n+1+1\""},
		{name: "formula_nbsp_then_equals", in: "\u00a0=CMD()", want: "'\u00a0=CMD()"},
		{name: "formula_vtab_then_equals", in: "\v=1+1", want: "'\v=1+1"},
		{name: "formula_ff_then_minus", in: "\f-1+1", want: "'\f-1+1"},
		{name: "formula_emspace_then_at", in: "\u2003@SUM(1,1)", want: "\"'\u2003@SUM(1,1)\""},
		{name: "formula_ideographic_space_then_plus", in: "\u3000+1", want: "'\u3000+1"},
		{name: "formula_line_sep_then_equals", in: "\u2028=1", want: "'\u2028=1"},
		{name: "formula_with_comma_and_quote", in: `=HYPERLINK("http://x","click")`, want: `"'=HYPERLINK(""http://x"",""click"")"`},
		{name: "whitespace_only", in: "   ", want: "   "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := csv.FormatCell(tc.in)
			if got != tc.want {
				t.Fatalf("FormatCell(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestWriterWritesSingleUTF8BOMAndCRLF(t *testing.T) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	if err := w.WriteHeader([]string{"Name", "Notes"}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := w.WriteRow([]string{"Alice, Bob", "=1+1"}); err != nil {
		t.Fatalf("WriteRow 1: %v", err)
	}
	if err := w.WriteRow([]string{"\"Quoted\"\nLine", "plain"}); err != nil {
		t.Fatalf("WriteRow 2: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	raw := buf.Bytes()
	if !bytes.HasPrefix(raw, csv.BOM) {
		t.Fatalf("expected UTF-8 BOM prefix %x, got %x", csv.BOM, raw[:min(3, len(raw))])
	}
	afterBOM := raw[len(csv.BOM):]
	if bytes.Contains(afterBOM, csv.BOM) {
		t.Fatal("BOM appeared more than once in stream")
	}
	want := "Name,Notes\r\n\"Alice, Bob\",'=1+1\r\n\"\"\"Quoted\"\"\nLine\",plain\r\n"
	if string(afterBOM) != want {
		t.Fatalf("CSV body mismatch:\ngot:  %q\nwant: %q", string(afterBOM), want)
	}
	if w.RowsWritten() != 2 {
		t.Fatalf("RowsWritten = %d, want 2", w.RowsWritten())
	}

	r := stdcsv.NewReader(bytes.NewReader(afterBOM))
	records, err := r.ReadAll()
	if err != nil {
		t.Fatalf("encoding/csv ReadAll: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("parsed %d records, want 3", len(records))
	}
	if records[1][0] != "Alice, Bob" || records[1][1] != "'=1+1" {
		t.Fatalf("unexpected row 1: %#v", records[1])
	}
	if records[2][0] != "\"Quoted\"\nLine" || records[2][1] != "plain" {
		t.Fatalf("unexpected row 2: %#v", records[2])
	}
}

func TestWriterStreamsLargeExportsWithoutRowCap(t *testing.T) {
	rec := httptest.NewRecorder()
	w := csv.NewWriter(rec)

	if err := w.WriteHeader([]string{"ID", "Label"}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	const totalRows = 25000
	for i := 0; i < totalRows; i++ {
		if err := w.WriteRow([]string{fmt.Sprintf("id-%d", i), fmt.Sprintf("Mooring %d", i)}); err != nil {
			t.Fatalf("WriteRow(%d): %v", i, err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if !rec.Flushed {
		t.Fatal("expected ResponseRecorder to be flushed during large stream")
	}
	if w.RowsWritten() != totalRows {
		t.Fatalf("RowsWritten = %d, want %d", w.RowsWritten(), totalRows)
	}

	raw := rec.Body.Bytes()
	if !bytes.HasPrefix(raw, csv.BOM) {
		t.Fatal("missing UTF-8 BOM on large export")
	}
	lines := strings.Split(strings.TrimSuffix(string(raw[len(csv.BOM):]), "\r\n"), "\r\n")
	if len(lines) != totalRows+1 {
		t.Fatalf("line count = %d, want %d", len(lines), totalRows+1)
	}
	if lines[0] != "ID,Label" || lines[totalRows] != fmt.Sprintf("id-%d,Mooring %d", totalRows-1, totalRows-1) {
		t.Fatalf("unexpected boundary lines: first=%q last=%q", lines[0], lines[totalRows])
	}
}

type failingWriter struct {
	failAfter int
	written   int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.written+len(p) > f.failAfter {
		return 0, errors.New("disk full")
	}
	f.written += len(p)
	return len(p), nil
}

func TestWriterPropagatesIOErrors(t *testing.T) {
	// Ensure WriteHeader error propagates on tiny failing writer.
	w1 := csv.NewWriter(&failingWriter{failAfter: 0})
	if err := w1.WriteHeader([]string{"A"}); err != nil {
		t.Fatalf("unexpected buffered error: %v", err)
	}
	if err := w1.Flush(); err == nil {
		t.Fatal("expected Flush error from failing writer")
	}

	// Ensure WriteRow triggers periodic Flush and surfaces write errors mid-stream.
	w2 := csv.NewWriter(&failingWriter{failAfter: 100})
	_ = w2.WriteHeader([]string{"Col"})
	var gotErr error
	for i := 0; i < 500; i++ {
		if err := w2.WriteRow([]string{"value"}); err != nil {
			gotErr = err
			break
		}
	}
	if gotErr == nil {
		t.Fatal("expected mid-stream write error after periodic flush")
	}
	_ = io.Discard
}
