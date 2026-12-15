package applications_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
)

// TestAdminMessageEmailLinksToApplications verifies that both HM→applicant notification emails
// (a plain message and a request-for-info) carry a CTA deep-linking to the EXACT application's
// record page (/permits/{applicationID}, which the show page resolves), where the thread is read
// and replied to — not the generic applications list.
func TestAdminMessageEmailLinksToApplications(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	const base = "http://harbor.app/ptown" // the request base

	p := pt(-70.178, 42.046)
	id, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "bo@x.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	wantLink := base + "/permits/" + id.String()

	// A plain HM message → the email links to the applications page (HTML button + text URL).
	if _, err := f.svc.PostAdminMessage(ctx, f.tenant, id, f.adminID, "What's your boat like?", base); err != nil {
		t.Fatalf("PostAdminMessage: %v", err)
	}
	f.mailer.mu.Lock()
	msgMail := f.mailer.last
	f.mailer.mu.Unlock()
	if !strings.Contains(msgMail.HTMLBody, wantLink) || !strings.Contains(msgMail.TextBody, wantLink) {
		t.Fatalf("message email missing per-application link %q:\nHTML=%s\nTEXT=%s", wantLink, msgMail.HTMLBody, msgMail.TextBody)
	}

	// A request-for-info → same deep link.
	if err := f.svc.RequestInfo(ctx, f.tenant, id, f.adminID, "Please send your registration.", base); err != nil {
		t.Fatalf("RequestInfo: %v", err)
	}
	f.mailer.mu.Lock()
	infoMail := f.mailer.last
	f.mailer.mu.Unlock()
	if !strings.Contains(infoMail.HTMLBody, wantLink) || !strings.Contains(infoMail.TextBody, wantLink) {
		t.Fatalf("request-info email missing per-application link %q:\nHTML=%s\nTEXT=%s", wantLink, infoMail.HTMLBody, infoMail.TextBody)
	}
}
