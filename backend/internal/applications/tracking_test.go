package applications_test

import (
	"context"
	"testing"
	"time"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
)

// TestEmailTrackingRecordAndEvents proves the audit loop end to end at the service layer: sending
// an applicant email records an email_messages row (with the provider MessageID), the webhook
// ingest (RecordProviderEmailEvent) resolves that id cross-tenant and updates the rollup, and
// GetDetail surfaces it as emailActivity linked inline to the thread message.
func TestEmailTrackingRecordAndEvents(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	p := pt(-70.178, 42.046)
	appID, _, err := f.svc.Submit(ctx, f.tenant, withIntake(applications.SubmitInput{
		Kind: applications.KindPoint, Point: &p, ApplicantEmail: "bo@x.test",
	}))
	if err != nil {
		t.Fatal(err)
	}

	// HM sends a message → an email_messages row is recorded with the capMailer's provider id.
	msg, err := f.svc.PostAdminMessage(ctx, f.tenant, appID, f.adminID, "How big is your boat?", "http://harbor.app/ptown")
	if err != nil {
		t.Fatalf("PostAdminMessage: %v", err)
	}

	// Find the recorded provider MessageID for that message email.
	var providerID string
	if err := f.superPool.QueryRow(ctx,
		`SELECT provider_message_id FROM email_messages WHERE application_id=$1 AND kind='hm_message'`,
		appID).Scan(&providerID); err != nil {
		t.Fatalf("read recorded email: %v", err)
	}
	if providerID == "" {
		t.Fatal("recorded email has empty provider id (capMailer should return one)")
	}

	// Webhook ingest: delivered → opened → opened → clicked.
	at := time.Date(2026, 6, 18, 14, 0, 0, 0, time.UTC)
	for _, ev := range []applications.ProviderEmailEvent{
		{ProviderMessageID: providerID, Type: applications.EmailEventDelivered, OccurredAt: at},
		{ProviderMessageID: providerID, Type: applications.EmailEventOpened, OccurredAt: at.Add(time.Minute)},
		{ProviderMessageID: providerID, Type: applications.EmailEventOpened, OccurredAt: at.Add(2 * time.Minute)},
		{ProviderMessageID: providerID, Type: applications.EmailEventClicked, OccurredAt: at.Add(3 * time.Minute), ClickedURL: "https://app.localhost/applications"},
	} {
		ok, err := f.svc.RecordProviderEmailEvent(ctx, ev)
		if err != nil || !ok {
			t.Fatalf("RecordProviderEmailEvent(%s): ok=%v err=%v", ev.Type, ok, err)
		}
	}

	// An unknown provider id is a no-op (ok=false, no error) — the webhook 200-acks it.
	if ok, err := f.svc.RecordProviderEmailEvent(ctx, applications.ProviderEmailEvent{
		ProviderMessageID: "nope-unknown", Type: applications.EmailEventOpened, OccurredAt: at,
	}); ok || err != nil {
		t.Fatalf("unknown provider id: want ok=false err=nil, got ok=%v err=%v", ok, err)
	}

	// GetDetail surfaces the rollup + the inline message linkage.
	d, err := f.svc.GetDetail(ctx, f.tenant, appID)
	if err != nil {
		t.Fatalf("GetDetail: %v", err)
	}
	var rec *applications.EmailRecordDTO
	for i := range d.EmailActivity {
		if d.EmailActivity[i].Kind == "hm_message" {
			rec = &d.EmailActivity[i]
		}
	}
	if rec == nil {
		t.Fatalf("no hm_message email in activity: %+v", d.EmailActivity)
	}
	if rec.DeliveredAt == nil {
		t.Error("deliveredAt not set after a delivered event")
	}
	if rec.OpenCount != 2 {
		t.Errorf("openCount = %d, want 2", rec.OpenCount)
	}
	if rec.ClickCount != 1 {
		t.Errorf("clickCount = %d, want 1", rec.ClickCount)
	}
	if rec.ApplicationMessageID == nil || *rec.ApplicationMessageID != msg.ID {
		t.Errorf("applicationMessageId = %v, want %v (inline thread linkage)", rec.ApplicationMessageID, msg.ID)
	}
	if len(rec.Events) != 4 {
		t.Errorf("events = %d, want 4 (delivered+2 opens+click)", len(rec.Events))
	}
}
