package applications

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
)

func TestNextPermitNumber(t *testing.T) {
	cases := map[string]string{
		"K-009":   "K-010",
		"K-9":     "K-10",
		"2026-41": "2026-42",
		"M99":     "M100",
		"101":     "102",
		"ABC":     "",
		"":        "",
	}
	for in, want := range cases {
		if got := NextPermitNumber(in); got != want {
			t.Errorf("NextPermitNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWelcomeLines(t *testing.T) {
	paid := welcomeLines("Kayak rack", IssueResult{PermitNumber: "K-1", FeeCents: 4000, Payment: "paid"}, "check")
	if paid[0] != "The harbormaster set up your account and issued your Kayak rack permit #K-1." || paid[1] != "Your $40.00 fee is paid by check. Thank you." {
		t.Fatalf("paid: %q", paid)
	}
	due := welcomeLines("Kayak rack", IssueResult{PermitNumber: "K-2", FeeCents: 4000, Payment: "invoice", Conditional: true}, "")
	if due[1] != "Your $40.00 fee is due. Set your password to pay it online, from your phone if you like." {
		t.Fatalf("due: %q", due)
	}
	if due[2] != "To finalize the permit, complete your profile after you sign in." {
		t.Fatalf("conditional: %q", due)
	}
	waived := welcomeLines("Mooring", IssueResult{PermitNumber: "M-1", Payment: "waived"}, "")
	if waived[1] != "There is no fee for this permit." {
		t.Fatalf("waived: %q", waived)
	}
}

func TestInvoiceEmailBody(t *testing.T) {
	lines := []invoiceEmailLine{{"Winter storage", 30000}}
	b := invoiceEmailBody("2026-0007", "Provincetown", lines, 30000, true, "  Due in May. ", false, false)
	if b[0] != "Invoice 2026-0007 from Provincetown." || b[1] != "A note from the harbormaster: Due in May." {
		t.Fatalf("note goes first, trimmed: %q", b)
	}
	if !strings.Contains(strings.Join(b, "\n"), "Total due: $300.00.") || !strings.Contains(strings.Join(b, "\n"), "choose Pay online") {
		t.Fatalf("total and how to pay: %q", b)
	}
	// No note: no note line.
	if b := invoiceEmailBody("2026-0007", "P", lines, 30000, false, "", false, false); strings.Contains(strings.Join(b, "\n"), "note") {
		t.Fatalf("empty note shows: %q", b)
	}
	// Unclaimed: told to set a password to pay online.
	if b := invoiceEmailBody("2026-0007", "P", lines, 30000, true, "", true, false); !strings.Contains(strings.Join(b, "\n"), "set your password") {
		t.Fatalf("unclaimed copy: %q", b)
	}
	// Settled.
	if b := invoiceEmailBody("2026-0007", "P", lines, 0, true, "", false, false); b[len(b)-1] != "This invoice is settled — no payment is due." {
		t.Fatalf("settled: %q", b)
	}
}

func TestGrantedWithFeeBody(t *testing.T) {
	lines := []invoiceEmailLine{{"Kayak Rack permit", 12000}}
	b := strings.Join(grantedWithFeeBody("Kayak Rack", "2026-0006", lines, 12000, true, false), "\n")
	for _, want := range []string{"Your Kayak Rack application has been granted.", "Invoice 2026-0006:", "Kayak Rack permit — $120.00", "Total due: $120.00.", "open it with the button below to pay online", "check or cash"} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %q in:\n%s", want, b)
		}
	}
	if strings.Contains(b, "mark it paid") {
		t.Fatal("the email must not say the office marks it paid")
	}
	if b := strings.Join(grantedWithFeeBody("Kayak Rack", "2026-0006", lines, 12000, false, false), "\n"); strings.Contains(b, "online") {
		t.Fatalf("no card payments: no online line:\n%s", b)
	}
}

func TestInvoicePayPath(t *testing.T) {
	inv := uuid.New()
	permit, app := uuid.New(), uuid.New()
	if got := invoicePayPath(inv, []billing.Charge{{ApplicationID: &app}, {PermitID: &permit}}); got != "/permits/"+permit.String() {
		t.Fatalf("a permit's line wins: %s", got)
	}
	if got := invoicePayPath(inv, []billing.Charge{{ApplicationID: &app}}); got != "/permits/"+app.String() {
		t.Fatalf("an application's fee opens its record: %s", got)
	}
	if got := invoicePayPath(inv, []billing.Charge{{}}); got != "/invoices/"+inv.String() {
		t.Fatalf("a manual invoice opens the invoice: %s", got)
	}
	b := strings.Join(invoiceEmailBody("2026-0007", "P", []invoiceEmailLine{{"Kayak", 100}}, 100, true, "", false, true), "\n")
	if !strings.Contains(b, "Your permit and its fee are on the same page") {
		t.Fatalf("a permit's invoice says where to pay: %s", b)
	}
}
