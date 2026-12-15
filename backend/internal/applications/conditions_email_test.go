package applications

import (
	"errors"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

func TestValidateSpecialConditions(t *testing.T) {
	got, err := validateSpecialConditions("  Bow in only.\nNo dinghy.  ")
	if err != nil {
		t.Fatalf("valid special conditions: %v", err)
	}
	if got != "Bow in only.\nNo dinghy." {
		t.Fatalf("got %q", got)
	}

	tooLong := strings.Repeat("a", MaxConditionsRunes+1)
	if _, err := validateSpecialConditions(tooLong); !errors.Is(err, ErrSpecialConditionsTooLong) {
		t.Fatalf("want ErrSpecialConditionsTooLong, got %v", err)
	}
}

func TestGrantEmailConditionsAndEscaping(t *testing.T) {
	conds := permitConditions{
		Standard: "Display sticker.\nKeep clear <script>alert(1)</script> & lock gate.",
		Special:  "Bow in only.\nCheck in at office.",
	}

	// 1. Granted status body (no fee)
	body := grantedStatusBody("Kayak rack", conds)
	joined := strings.Join(body, "\n")
	for _, want := range []string{
		"Your Kayak rack application has been granted.",
		"Standard conditions:",
		"Display sticker.",
		"Keep clear <script>alert(1)</script> & lock gate.",
		"Special conditions:",
		"Bow in only.",
		"Check in at office.",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("grantedStatusBody missing %q:\n%s", want, joined)
		}
	}

	// Render through email.Render and verify HTML escaping + multiline <p> blocks.
	htmlBody, textBody := email.Render(email.Message{
		Brand:   email.Brand{Name: "Provincetown", Color: "#0284c7"},
		Heading: "Application update",
		Body:    body,
	})
	if strings.Contains(htmlBody, "<script>") {
		t.Fatalf("HTMLBody was not escaped:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; lock gate.") {
		t.Fatalf("HTMLBody missing escaped text:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "<p style=\"margin:0 0 16px;color:#334155;font-size:15px;line-height:1.6;\">Bow in only.</p>") {
		t.Fatalf("HTMLBody missing separate paragraph for multiline line:\n%s", htmlBody)
	}
	if !strings.Contains(textBody, "Standard conditions:\n\nDisplay sticker.") {
		t.Fatalf("TextBody missing formatted lines:\n%s", textBody)
	}

	// 2. Empty conditions omit headings completely.
	plain := strings.Join(grantedStatusBody("Kayak rack", permitConditions{}), "\n")
	if strings.Contains(plain, "conditions:") {
		t.Fatalf("empty conditions should not include headings:\n%s", plain)
	}

	// 3. Granted-with-fee body includes non-empty conditions.
	feeLines := []invoiceEmailLine{{"Kayak rack permit", 4000}}
	withFee := strings.Join(appendConditionLines(grantedWithFeeBody("Kayak rack", "2026-0001", feeLines, 4000, true, false), conds), "\n")
	if !strings.Contains(withFee, "Standard conditions:") || !strings.Contains(withFee, "Special conditions:") {
		t.Fatalf("grantedWithFeeBody missing conditions:\n%s", withFee)
	}
}
