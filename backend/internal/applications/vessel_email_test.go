package applications

import (
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/vessels"
)

func TestVesselMessageEmailWords(t *testing.T) {
	msg := vessels.VesselMessageEmail{
		Kind: vessels.EmailKindMessage, VesselName: "Sea Breeze", AuthorName: "Boss Admin",
		Body: "Your pennant is chafed.\n\nPlease check it.", AsksReply: true, PhotoCount: 7,
		Inline: make([]auth.InlineImage, 5),
	}
	if got := vesselMessageSubject("Provincetown", msg); got != "Provincetown harbormaster asked about Sea Breeze" {
		t.Fatal(got)
	}
	msg.AsksReply = false
	if got := vesselMessageSubject("Provincetown", msg); got != "Provincetown harbormaster: a message about Sea Breeze" {
		t.Fatal(got)
	}
	msg.AsksReply = true
	body := vesselMessageBody("Provincetown", msg)
	want := []string{
		"Boss Admin at Provincetown wrote to you about Sea Breeze:",
		"Your pennant is chafed.",
		"Please check it.",
		"The harbormaster asks you to reply. Open your vessel page to answer, and add photos if they help.",
		"There are 2 more photos on your vessel page.",
	}
	if strings.Join(body, "|") != strings.Join(want, "|") {
		t.Fatalf("body: %q", body)
	}
	shared := vessels.VesselMessageEmail{Kind: vessels.EmailKindPhotosShared, VesselName: "Sea Breeze", PhotoCount: 1, Inline: make([]auth.InlineImage, 1)}
	if got := vesselMessageSubject("Provincetown", shared); got != "Provincetown harbormaster shared a photo of Sea Breeze" {
		t.Fatal(got)
	}
	if got := vesselMessageBody("Provincetown", shared); len(got) != 1 || got[0] != "The harbormaster at Provincetown shared a photo of Sea Breeze with you." {
		t.Fatalf("shared body: %q", got)
	}
}

// TestVesselMessageEmailCID: the rendered HTML refers to each inline image by its ContentID.
func TestVesselMessageEmailCID(t *testing.T) {
	html, text := email.Render(email.Message{Heading: "x", Body: []string{"y"}, Images: []email.Image{{ContentID: "p1"}, {ContentID: "p2"}}})
	if !strings.Contains(html, `src="cid:p1"`) || !strings.Contains(html, `src="cid:p2"`) || !strings.Contains(text, "(2 photos attached)") {
		t.Fatalf("html/text: %s / %s", html, text)
	}
}

func TestVesselReplyAndItemWords(t *testing.T) {
	longBody := strings.Repeat("Pennant line checked and replaced. ", 12) + "\n\nSecond paragraph with <script>alert(1)</script> & details."
	notice := vessels.VesselReplyNotice{
		OwnerName:          "Jane Doe",
		OwnerEmail:         "jane@example.test",
		OwnerPhone:         "+15085550199",
		VesselName:         "Sea Breeze",
		VesselType:         "Sailboat",
		VesselLoaFt:        28.5,
		VesselRegistration: "MA-1234-AB",
		VesselHullID:       "HIN987654",
		Body:               longBody,
		PhotoCount:         2,
	}
	body := vesselReplyBody(notice)
	joined := strings.Join(body, "\n")
	for _, want := range []string{
		"Jane Doe wrote about Sea Breeze (2 photos):",
		strings.TrimSpace(strings.Repeat("Pennant line checked and replaced. ", 12)),
		"Second paragraph with <script>alert(1)</script> & details.",
		"Owner: Jane Doe",
		"Email: jane@example.test",
		"Phone: +15085550199",
		"Vessel: Sea Breeze · Sailboat · 28.5 ft",
		"State registration #: MA-1234-AB",
		"Hull ID: HIN987654",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("vesselReplyBody missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "…") {
		t.Fatalf("vesselReplyBody truncated full message:\n%s", joined)
	}

	htmlBody, textBody := email.Render(email.Message{
		Brand:   email.Brand{Name: "Provincetown", Color: "#0284c7"},
		Heading: "Jane Doe replied about Sea Breeze",
		Body:    body,
		Button:  &email.Button{Text: "View and reply", URL: "https://harbor.test/ptown/admin/vessels/v1"},
	})
	if strings.Contains(htmlBody, "<script>") {
		t.Fatalf("HTMLBody was not escaped:\n%s", htmlBody)
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(1)&lt;/script&gt; &amp; details.") {
		t.Fatalf("HTMLBody missing escaped text:\n%s", htmlBody)
	}
	if strings.Contains(htmlBody, "&amp;lt;") || strings.Contains(htmlBody, "&amp;amp;") {
		t.Fatalf("HTMLBody double-escaped entities:\n%s", htmlBody)
	}
	if !strings.Contains(textBody, "Second paragraph with <script>alert(1)</script> & details.") {
		t.Fatalf("TextBody missing clean text:\n%s", textBody)
	}

	// Empty optional fields are omitted cleanly.
	minimal := strings.Join(vesselReplyBody(vessels.VesselReplyNotice{
		OwnerName:  "Jane Doe",
		VesselName: "Sea Breeze",
		PhotoCount: 1,
	}), "\n")
	for _, forbidden := range []string{"Email:", "Phone:", "State registration #:", "Hull ID:"} {
		if strings.Contains(minimal, forbidden) {
			t.Fatalf("minimal vesselReplyBody should omit %q:\n%s", forbidden, minimal)
		}
	}
	if !strings.Contains(minimal, "Jane Doe sent 1 photo of Sea Breeze.") {
		t.Fatalf("minimal photo-only line: %s", minimal)
	}

	if got := vesselItemTitle("Sea Breeze", true, 1); got != "The harbormaster asked about Sea Breeze (1 photo)" {
		t.Fatal(got)
	}
	if got := vesselItemTitle("Sea Breeze", false, 0); got != "New message about Sea Breeze" {
		t.Fatal(got)
	}
}
