package applications

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

func TestAdminSubmittedEmailBodyAndEscaping(t *testing.T) {
	notice := adminAppNotice{
		ApplicationID:  uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		Reference:      "2026-0042",
		PermitTypeName: "Mooring permit",
		LocationLabel:  "M-12",
		Note:           "Need power nearby <script>alert(1)</script> & ramp access.",
		ApplicantName:  "Jane <img src=x> Doe",
		ApplicantEmail: "jane@example.test",
		ApplicantPhone: "+15085550123",
		Vessel: adminVesselFacts{
			Name:         "Sea Breeze & Sun",
			Type:         "Sailboat",
			LoaFt:        32.5,
			Registration: "MA-9988-XY",
			HullID:       "US-ABC12345",
		},
		PermitAnswers: []adminFieldAnswer{
			{Label: "Winter storage", Value: "Yes"},
			{Label: "Preferred harbor", Value: "North Basin"},
		},
		ProfileFacts: []adminFieldAnswer{
			{Label: "Mailing address", Value: "10 Commercial St, Provincetown, MA, 02657"},
			{Label: "Residency", Value: "Resident"},
		},
	}

	body := adminSubmittedEmailBody(notice)
	joined := strings.Join(body, "\n")
	for _, want := range []string{
		"Permit type: Mooring permit",
		"Application: 2026-0042",
		"Location: M-12",
		"Applicant: Jane <img src=x> Doe",
		"Email: jane@example.test",
		"Phone: +15085550123",
		"Vessel: Sea Breeze & Sun · Sailboat · 32.5 ft",
		"State registration #: MA-9988-XY",
		"Hull ID: US-ABC12345",
		"Note: Need power nearby <script>alert(1)</script> & ramp access.",
		"Winter storage: Yes",
		"Preferred harbor: North Basin",
		"Mailing address: 10 Commercial St, Provincetown, MA, 02657",
		"Residency: Resident",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("adminSubmittedEmailBody missing %q:\n%s", want, joined)
		}
	}

	htmlBody, textBody := email.Render(email.Message{
		Brand:   email.Brand{Name: "Provincetown", Color: "#0284c7"},
		Heading: "New Mooring permit application",
		Body:    body,
		Button:  &email.Button{Text: "Review application", URL: "https://pierkeeper.com/provincetown/admin/permits/" + notice.ApplicationID.String()},
	})
	if strings.Contains(htmlBody, "<script>") || strings.Contains(htmlBody, "<img src=x>") {
		t.Fatalf("HTMLBody contains unescaped tags:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; ramp access.") {
		t.Fatalf("HTMLBody missing escaped note:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "Jane &lt;img src=x&gt; Doe") {
		t.Fatalf("HTMLBody missing escaped applicant name:\n%s", htmlBody)
	}
	if strings.Contains(htmlBody, "&amp;lt;") || strings.Contains(htmlBody, "&amp;amp;") {
		t.Fatalf("HTMLBody double-escaped entities:\n%s", htmlBody)
	}
	if !strings.Contains(textBody, "Note: Need power nearby <script>alert(1)</script> & ramp access.") {
		t.Fatalf("TextBody missing clean text:\n%s", textBody)
	}
	if !strings.Contains(htmlBody, "/admin/permits/"+notice.ApplicationID.String()) || !strings.Contains(textBody, "/admin/permits/"+notice.ApplicationID.String()) {
		t.Fatalf("missing CTA link:\nHTML=%s\nTEXT=%s", htmlBody, textBody)
	}

	// Empty optional fields must be omitted cleanly.
	minimal := strings.Join(adminSubmittedEmailBody(adminAppNotice{
		PermitTypeName: "Kayak rack",
		ApplicantEmail: "kayaker@example.test",
	}), "\n")
	for _, forbidden := range []string{"Application:", "Location:", "Applicant:", "Phone:", "Vessel:", "State registration #:", "Hull ID:", "Note:"} {
		if strings.Contains(minimal, forbidden) {
			t.Fatalf("minimal body should omit %q:\n%s", forbidden, minimal)
		}
	}
	if !strings.Contains(minimal, "Email: kayaker@example.test") {
		t.Fatalf("minimal body missing email:\n%s", minimal)
	}
}

func TestAdminAppMessageEmailBodyAndEscaping(t *testing.T) {
	longParagraph1 := strings.Repeat("Here is the requested mooring detail. ", 10)
	longParagraph2 := "Second paragraph with <script>alert(2)</script> & registration info."
	msg := longParagraph1 + "\n\n" + longParagraph2

	notice := adminAppNotice{
		ApplicationID:  uuid.MustParse("22222222-2222-2222-2222-222222222222"),
		Reference:      "2026-0009",
		PermitTypeName: "Dock slip",
		PermitNumber:   "DS-2026-07",
		LocationLabel:  "North Pier › Slip 4",
		ApplicantName:  "Bob & Alice",
		ApplicantEmail: "crew@example.test",
		ApplicantPhone: "+15085550101",
		Vessel: adminVesselFacts{
			Name:         "Pequod",
			Type:         "Powerboat",
			LoaFt:        28,
			Registration: "MA-4421-AA",
			HullID:       "HIN554433",
		},
	}

	repliedBody := adminAppMessageEmailBody(notice, true, msg)
	joinedReplied := strings.Join(repliedBody, "\n")
	for _, want := range []string{
		"Bob & Alice replied to your request for information on a Dock slip application. It is back under review.",
		strings.TrimSpace(longParagraph1),
		longParagraph2,
		"Permit type: Dock slip",
		"Application: 2026-0009",
		"Permit #: DS-2026-07",
		"Location: North Pier › Slip 4",
		"Applicant: Bob & Alice",
		"Email: crew@example.test",
		"Phone: +15085550101",
		"Vessel: Pequod · Powerboat · 28 ft",
		"State registration #: MA-4421-AA",
		"Hull ID: HIN554433",
	} {
		if !strings.Contains(joinedReplied, want) {
			t.Fatalf("replied body missing %q:\n%s", want, joinedReplied)
		}
	}

	proactiveBody := adminAppMessageEmailBody(notice, false, "Quick question.\n\nCan I arrive early?")
	if !strings.Contains(proactiveBody[0], "sent a message about their Dock slip application.") {
		t.Fatalf("unexpected proactive intro: %q", proactiveBody[0])
	}

	htmlBody, textBody := email.Render(email.Message{
		Brand:   email.Brand{Name: "Provincetown", Color: "#0284c7"},
		Heading: "Applicant replied — Dock slip application",
		Body:    repliedBody,
		Button:  &email.Button{Text: "View and reply", URL: "https://pierkeeper.com/provincetown/admin/permits/" + notice.ApplicationID.String()},
	})
	if strings.Contains(htmlBody, "<script>") {
		t.Fatalf("HTMLBody was not escaped:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(2)&lt;/script&gt; &amp; registration info.") {
		t.Fatalf("HTMLBody missing escaped message text:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "<p style=\"margin:0 0 16px;color:#334155;font-size:15px;line-height:1.6;\">"+strings.TrimSpace(longParagraph1)+"</p>") {
		t.Fatalf("HTMLBody missing paragraph 1:\n%s", htmlBody)
	}
	if !strings.Contains(textBody, longParagraph2) {
		t.Fatalf("TextBody missing paragraph 2:\n%s", textBody)
	}
}

func TestFormatFieldAnswer(t *testing.T) {
	if _, ok := formatFieldAnswer("document", []string{"doc-uuid-1"}); ok {
		t.Fatal("document fields must be omitted")
	}
	if _, ok := formatFieldAnswer("text", "   "); ok {
		t.Fatal("blank text must be omitted")
	}
	if got, ok := formatFieldAnswer("boolean", false); !ok || got != "No" {
		t.Fatalf("boolean false: got %q, %v", got, ok)
	}
	if got, ok := formatFieldAnswer("boolean", true); !ok || got != "Yes" {
		t.Fatalf("boolean true: got %q, %v", got, ok)
	}
	if got, ok := formatFieldAnswer("address", map[string]any{
		"street":  "1 Pier Way",
		"street2": "Unit B",
		"city":    "Truro",
		"state":   "MA",
		"zip":     "02666",
	}); !ok || got != "1 Pier Way, Unit B, Truro, MA, 02666" {
		t.Fatalf("address: got %q, %v", got, ok)
	}
	if _, ok := formatFieldAnswer("address", map[string]any{"street": "  "}); ok {
		t.Fatal("empty address must be omitted")
	}
	if got, ok := formatFieldAnswer("number", 24.5); !ok || got != "24.5" {
		t.Fatalf("number: got %q, %v", got, ok)
	}
}
