package applications

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func ts(h int) time.Time { return time.Date(2026, 9, 1, h, 0, 0, 0, time.UTC) }

//go:fix inline
func strp(s string) *string { return new(s) }

// The record lists everything oldest first, as one conversation, in plain sentences, with
// the reader's names for the actors (the events table says "admin"; a resident reads
// "harbormaster").
func TestComposeActivityOrdersOldestFirstWithSentences(t *testing.T) {
	events := []ApplicationEventDTO{
		{FromStatus: nil, ToStatus: "submitted", ActorKind: "applicant", ActorName: "Jane", CreatedAt: ts(1)},
		{FromStatus: new("submitted"), ToStatus: "granted", ActorKind: "admin", ActorName: "Boss", CreatedAt: ts(3)},
		{FromStatus: nil, ToStatus: eventPermitRevoked, ActorKind: "admin", ActorName: "Boss", Note: "permit revoked", CreatedAt: ts(9)},
	}
	payments := []activityPayment{
		{ID: uuid.New(), AmountCents: 72000, Method: "card", Channel: "online", Status: "refunded", At: ts(5), RefundedAt: ts(7), RefundedByName: "Boss"},
		{ID: uuid.New(), AmountCents: 1000, Method: "check", Status: "succeeded", Reference: "#555", At: ts(4), RecordedByName: "Boss"},
	}
	emails := []EmailRecordDTO{
		{Kind: "status_granted", Subject: "Mooring permit application update", RecipientEmail: "jane@x", CreatedAt: ts(3).Add(time.Second)},
	}
	got := composeActivity(nil, events, payments, nil, emails, false)

	wantSummaries := []string{
		"Application submitted",                        // 01:00
		"Permit granted",                               // 03:00
		"Mooring permit application update",            // 03:00:01 (email)
		"Harbormaster recorded a $10.00 check payment", // 04:00
		"Paid $720.00 by card",                         // 05:00
		"Refunded $720.00",                             // 07:00 (from the payment row)
		"Permit revoked",                               // 09:00
	}
	if len(got) != len(wantSummaries) {
		t.Fatalf("got %d entries, want %d: %+v", len(got), len(wantSummaries), got)
	}
	for i, w := range wantSummaries {
		if got[i].Summary != w {
			t.Fatalf("entry %d: summary %q want %q", i, got[i].Summary, w)
		}
	}
	if got[6].Kind != "audit" || got[6].ActorKind != "harbormaster" || got[6].ActorName != "Boss" || got[6].Detail != "" {
		t.Fatalf("revoke entry: %+v", got[6])
	}
	if got[5].Kind != "refund" || got[5].Detail != "Returned to the original card" { // no card read yet
		t.Fatalf("refund entry: %+v", got[5])
	}
	if got[4].Kind != "payment" || got[4].ActorKind != "applicant" {
		t.Fatalf("card payment entry: %+v", got[4])
	}
	if got[3].ActorKind != "harbormaster" || got[3].Detail != "Reference #555" {
		t.Fatalf("check payment entry: %+v", got[3])
	}
	if got[2].Kind != "email" || got[2].ActorKind != "system" || got[2].Detail != "Sent to jane@x" || got[2].Email != nil {
		t.Fatalf("email entry (holder view carries no telemetry): %+v", got[2])
	}
	if got[0].Kind != "status" || got[1].Kind != "status" {
		t.Fatalf("status entries: %+v %+v", got[0], got[1])
	}

	// "other" is not a word a reader wants in the sentence; cash and check are.
	other := composeActivity(nil, nil, []activityPayment{{ID: uuid.New(), AmountCents: 1000, Method: "other", Status: "succeeded", At: ts(1)}}, nil, nil, false)
	if len(other) != 1 || other[0].Summary != "Harbormaster recorded a $10.00 payment" {
		t.Fatalf("other payment wording: %+v", other)
	}
	cash := composeActivity(nil, nil, []activityPayment{{ID: uuid.New(), AmountCents: 1000, Method: "cash", Status: "succeeded", At: ts(1)}}, nil, nil, false)
	if len(cash) != 1 || cash[0].Summary != "Harbormaster recorded a $10.00 cash payment" {
		t.Fatalf("cash payment wording: %+v", cash)
	}
}

// A harbormaster's free-text note on a status transition is internal: the admin sees it, the
// holder does not. The audit actions' code-written notes are safe for both. A note that only repeats the summary is dropped. The placeholder
// "system" actor name is blanked; a real name stays.
func TestEventDetailAndActor(t *testing.T) {
	cases := []struct {
		name       string
		ev         ApplicationEventDTO
		forAdmin   bool
		wantDetail string
		wantActor  string
	}{
		{"admin note shown to admin", ApplicationEventDTO{ToStatus: "rejected", ActorKind: "admin", ActorName: "Boss", Note: "No insurance on file"}, true, "No insurance on file", "Boss"},
		{"admin note hidden from holder", ApplicationEventDTO{ToStatus: "rejected", ActorKind: "admin", ActorName: "Boss", Note: "No insurance on file"}, false, "", "Boss"},
		// The real rows: a renewal is stamped with the applicant actor, an assigned number with
		// the admin actor. Both notes are written in code, so the holder sees them.
		{"renewal term shown to holder", ApplicationEventDTO{ToStatus: eventPermitRenewed, ActorKind: "applicant", ActorName: "Jane", Note: "permit renewed; new term ends 2027-01-01"}, false, "permit renewed; new term ends 2027-01-01", "Jane"},
		{"assigned number shown to holder", ApplicationEventDTO{ToStatus: eventPermitNumberAssigned, ActorKind: "admin", ActorName: "Boss", Note: "permit number assigned: 123"}, false, "permit number assigned: 123", "Boss"},
		{"admin email fallback hidden from holder", ApplicationEventDTO{ToStatus: "granted", ActorKind: "admin", ActorName: "boss@ptown.test"}, false, "", ""},
		{"admin email fallback shown to admin", ApplicationEventDTO{ToStatus: "granted", ActorKind: "admin", ActorName: "boss@ptown.test"}, true, "", "boss@ptown.test"},
		{"system placeholder name is blanked", ApplicationEventDTO{ToStatus: "offered", ActorKind: "system", ActorName: "system", Note: "auto-advanced"}, false, "auto-advanced", ""},
		{"note equal to the summary is suppressed for admin", ApplicationEventDTO{ToStatus: eventPermitRevoked, ActorKind: "admin", ActorName: "Boss", Note: "PERMIT REVOKED"}, true, "", "Boss"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := eventDetail(c.ev, c.forAdmin); got != c.wantDetail {
				t.Fatalf("detail %q want %q", got, c.wantDetail)
			}
			if got := eventActorName(c.ev, c.forAdmin); got != c.wantActor {
				t.Fatalf("actor %q want %q", got, c.wantActor)
			}
		})
	}
}

// Delivery telemetry is for the harbormaster only, exactly as on the workspace.
func TestComposeActivityTelemetryIsAdminOnly(t *testing.T) {
	d := ts(2)
	rec := EmailRecordDTO{Kind: "invoice", Subject: "Invoice 2026-0001", RecipientEmail: "jane@x", CreatedAt: ts(1), DeliveredAt: &d, OpenCount: 2, ClickCount: 1}
	holder := newestFirst(composeActivity(nil, nil, nil, nil, []EmailRecordDTO{rec}, false))
	admin := newestFirst(composeActivity(nil, nil, nil, nil, []EmailRecordDTO{rec}, true))
	if holder[0].Detail != "Sent to jane@x" {
		t.Fatalf("holder detail: %q", holder[0].Detail)
	}
	if admin[0].Detail != "Sent to jane@x · Delivered · Opened ×2 · Link clicked" {
		t.Fatalf("admin detail: %q", admin[0].Detail)
	}
	b := ts(3)
	bounced := newestFirst(composeActivity(nil, nil, nil, nil, []EmailRecordDTO{{Subject: "x", RecipientEmail: "jane@x", CreatedAt: ts(1), BouncedAt: &b}}, true))
	if bounced[0].Detail != "Sent to jane@x · Bounced" {
		t.Fatalf("bounced detail: %q", bounced[0].Detail)
	}
}

// A card refund is recorded twice in the database (payment_refunds + the payment row) and
// must show ONCE; an in-flight refund shows as in progress; a failed one is not shown; a
// succeeded component on a payment that is not yet refunded is a partial.
func TestComposeActivityRefundRows(t *testing.T) {
	pid := uuid.New()
	refundedPayment := activityPayment{ID: pid, AmountCents: 5000, Method: "card", Channel: "online", Status: "refunded", At: ts(1), RefundedAt: ts(4)}
	refunds := []activityRefund{
		{PaymentID: pid, AmountCents: 5000, Status: "succeeded", Source: "admin", At: ts(4)},
		{PaymentID: pid, AmountCents: 5000, Status: "failed", Source: "admin", At: ts(2)},
	}
	got := newestFirst(composeActivity(nil, nil, []activityPayment{refundedPayment}, refunds, nil, false))
	if len(got) != 2 || got[0].Summary != "Refunded $50.00" || got[1].Summary != "Paid $50.00 by card" {
		t.Fatalf("refunded payment must list one refund and one payment: %+v", got)
	}

	live := activityPayment{ID: pid, AmountCents: 5000, Method: "card", Channel: "online", Status: "succeeded", At: ts(1)}
	inflight := newestFirst(composeActivity(nil, nil, []activityPayment{live}, []activityRefund{{PaymentID: pid, AmountCents: 5000, Status: "pending", Source: "dashboard", At: ts(2)}}, nil, false))
	if len(inflight) != 2 || inflight[0].Summary != "Refund of $50.00 in progress" || inflight[0].ActorKind != "system" || inflight[0].Detail != "Issued from the Stripe dashboard" {
		t.Fatalf("in-flight refund: %+v", inflight)
	}
	partial := newestFirst(composeActivity(nil, nil, []activityPayment{live}, []activityRefund{{PaymentID: pid, AmountCents: 1000, Status: "succeeded", Source: "dashboard", At: ts(2)}}, nil, false))
	if len(partial) != 2 || partial[0].Summary != "Partial refund of $10.00" {
		t.Fatalf("partial refund: %+v", partial)
	}
}

// An offline refund has no payment_refunds row at all: the entry comes from the payment.
func TestComposeActivityOfflineRefundComesFromThePayment(t *testing.T) {
	p := activityPayment{ID: uuid.New(), AmountCents: 1000, Method: "cash", Status: "refunded", At: ts(1), RefundedAt: ts(2), RefundedByName: "Boss"}
	got := newestFirst(composeActivity(nil, nil, []activityPayment{p}, nil, nil, false))
	if len(got) != 2 || got[0].Summary != "Refunded $10.00" || got[0].ActorKind != "harbormaster" || got[0].ActorName != "Boss" || got[0].Detail != "Recorded by the harbormaster's office" {
		t.Fatalf("offline refund: %+v", got)
	}
}

// An unknown status still reads as words, never as a database token.
func TestStatusSentenceFallsBackToWords(t *testing.T) {
	if got := statusSentence("some_new_state"); got != "Some new state" {
		t.Fatalf("got %q", got)
	}
}

func TestCardLabel(t *testing.T) {
	for _, c := range []struct{ brand, last4, want string }{
		{"visa", "4242", "Visa •••• 4242"},
		{"amex", "0005", "American Express •••• 0005"},
		{"link", "", "Link"},
		{"", "", "card"},
		{"new_brand", "1111", "New brand •••• 1111"},
		{"us_bank_account", "6789", "Bank •••• 6789"},
	} {
		if got := CardLabel(c.brand, c.last4); got != c.want {
			t.Fatalf("CardLabel(%q,%q) = %q, want %q", c.brand, c.last4, got, c.want)
		}
	}
	p := activityPayment{ID: uuid.New(), AmountCents: 5000, Method: "card", Channel: "online", Status: "refunded", At: ts(1), RefundedAt: ts(2), CardBrand: "visa", CardLast4: "4242"}
	got := newestFirst(composeActivity(nil, nil, []activityPayment{p}, nil, nil, false))
	if got[0].Detail != "Returned to Visa •••• 4242" || got[1].Summary != "Paid $50.00 by Visa •••• 4242" {
		t.Fatalf("card in activity: %+v", got)
	}
}

// A bank payment reads as the applicant's own payment (channel online), says "(clearing)"
// while the bank has not cleared it, and a returned one keeps its original line and adds a
// system line at the time the bank returned it.
func TestComposeActivityBankPayments(t *testing.T) {
	bank := func(status string) activityPayment {
		return activityPayment{ID: uuid.New(), AmountCents: 72000, Method: "us_bank_account", Channel: "online", Status: status, At: ts(2), CardBrand: "us_bank_account", CardLast4: "6789"}
	}

	got := newestFirst(composeActivity(nil, nil, []activityPayment{bank("processing")}, nil, nil, false))
	if len(got) != 1 || got[0].Summary != "Paid $720.00 by Bank •••• 6789 (clearing)" || got[0].ActorKind != "applicant" {
		t.Fatalf("processing: %+v", got)
	}

	got = newestFirst(composeActivity(nil, nil, []activityPayment{bank("succeeded")}, nil, nil, false))
	if len(got) != 1 || got[0].Summary != "Paid $720.00 by Bank •••• 6789" || got[0].ActorKind != "applicant" {
		t.Fatalf("succeeded: %+v", got)
	}

	failed := bank("failed")
	failed.ACHFailedAt = ts(6)
	got = newestFirst(composeActivity(nil, nil, []activityPayment{failed}, nil, nil, false))
	if len(got) != 2 {
		t.Fatalf("failed: want 2 entries, got %+v", got)
	}
	if got[0].Summary != "Bank payment of $720.00 failed" || got[0].ActorKind != "system" || !got[0].At.Equal(ts(6)) ||
		got[0].Detail != "The fee is due again. The permit stays active." {
		t.Fatalf("failure entry: %+v", got[0])
	}
	if got[1].Summary != "Paid $720.00 by Bank •••• 6789" || !got[1].At.Equal(ts(2)) {
		t.Fatalf("original entry: %+v", got[1])
	}

	// Stripe has not given the account details yet.
	unread := bank("processing")
	unread.CardBrand, unread.CardLast4 = "", ""
	got = newestFirst(composeActivity(nil, nil, []activityPayment{unread}, nil, nil, false))
	if got[0].Summary != "Paid $720.00 by bank (clearing)" {
		t.Fatalf("unread bank: %+v", got)
	}

	// A refunded bank payment goes back to the account.
	refunded := bank("refunded")
	refunded.RefundedAt = ts(8)
	got = newestFirst(composeActivity(nil, nil, []activityPayment{refunded}, nil, nil, false))
	if got[0].Detail != "Returned to Bank •••• 6789" {
		t.Fatalf("bank refund: %+v", got)
	}
}

// newestFirst reverses a composed list. The wording tests below were written newest first;
// the order itself is asserted by TestComposeActivityOrdersOldestFirstWithSentences.
func newestFirst(in []ActivityEntry) []ActivityEntry {
	out := make([]ActivityEntry, len(in))
	for i, e := range in {
		out[len(in)-1-i] = e
	}
	return out
}

// A message and the email that delivered it are ONE entry. The admin reads the message with
// that email's delivery record; the holder reads the message alone. An email that carried no
// message stays its own entry. A harbormaster known only by an email address reads
// "Harbormaster" to the holder.
func TestComposeActivityMergesAMessageWithItsEmail(t *testing.T) {
	hmMsg, applicantMsg := uuid.New(), uuid.New()
	messages := []ApplicationMessageDTO{
		{ID: &hmMsg, AuthorRole: "hm", AuthorName: "boss@town.gov", Body: "Please send your registration.", CreatedAt: ts(2)},
		{ID: &applicantMsg, AuthorRole: "applicant", AuthorName: "Jane", Body: "Sent it.", CreatedAt: ts(4)},
	}
	emails := []EmailRecordDTO{
		{ID: uuid.New(), Kind: "info_requested", Subject: "Information requested", RecipientEmail: "jane@x", ApplicationMessageID: &hmMsg, CreatedAt: ts(2).Add(time.Second), OpenCount: 1},
		{ID: uuid.New(), Kind: "status_granted", Subject: "Your permit was granted", RecipientEmail: "jane@x", CreatedAt: ts(5)},
	}

	admin := composeActivity(messages, nil, nil, nil, emails, true)
	if len(admin) != 3 {
		t.Fatalf("admin: want 3 entries (2 messages + 1 email), got %+v", admin)
	}
	if admin[0].Kind != "message" || admin[0].Body != "Please send your registration." || admin[0].ActorKind != "harbormaster" ||
		admin[0].ActorName != "boss@town.gov" || admin[0].Summary != "The harbormaster wrote" {
		t.Fatalf("admin hm message: %+v", admin[0])
	}
	if admin[0].Email == nil || admin[0].Email.Subject != "Information requested" {
		t.Fatalf("the admin reads the delivering email on the message: %+v", admin[0].Email)
	}
	if admin[1].Kind != "message" || admin[1].ActorKind != "applicant" || admin[1].Email != nil {
		t.Fatalf("applicant message (no email delivered it): %+v", admin[1])
	}
	if admin[2].Kind != "email" || admin[2].Summary != "Your permit was granted" || admin[2].Email == nil {
		t.Fatalf("an email with no message stays its own entry, with its record for the admin: %+v", admin[2])
	}

	holder := composeActivity(messages, nil, nil, nil, emails, false)
	if len(holder) != 3 || holder[0].Email != nil || holder[2].Email != nil {
		t.Fatalf("the holder gets no delivery records: %+v", holder)
	}
	if holder[0].ActorName != "" {
		t.Fatalf("a harbormaster known only by email reads Harbormaster to the holder: %q", holder[0].ActorName)
	}
}

func TestComposeWaitlistOfferHistoryAndDeclineSentences(t *testing.T) {
	offered := StatusOffered
	events := []ApplicationEventDTO{
		{FromStatus: nil, ToStatus: StatusWaitlisted, ActorKind: "applicant", ActorName: "Maria Costa", CreatedAt: ts(1)},
		{FromStatus: new(StatusWaitlisted), ToStatus: StatusOffered, ActorKind: "admin", ActorName: "harbormaster@ptown.test", Note: "Internal note for staff only", CreatedAt: ts(2)},
		{FromStatus: &offered, ToStatus: StatusWaitlisted, ActorKind: "applicant", ActorName: "Maria Costa", CreatedAt: ts(3)},
		{FromStatus: new(StatusWaitlisted), ToStatus: StatusOffered, ActorKind: "system", ActorName: "system", CreatedAt: ts(4)},
		{FromStatus: &offered, ToStatus: StatusWithdrawn, ActorKind: "applicant", ActorName: "Maria Costa", CreatedAt: ts(5)},
		{FromStatus: &offered, ToStatus: StatusApproved, ActorKind: "applicant", ActorName: "Maria Costa", CreatedAt: ts(6)},
	}

	adminHist := ComposeWaitlistOfferHistory(events, true)
	if len(adminHist) != 5 {
		t.Fatalf("adminHist len=%d want 5: %+v", len(adminHist), adminHist)
	}
	wantOutcomes := []string{"offered", "declined_stay", "offered", "declined_leave", "accepted"}
	for i, want := range wantOutcomes {
		if adminHist[i].Outcome != want {
			t.Fatalf("adminHist[%d].Outcome=%q want %q", i, adminHist[i].Outcome, want)
		}
	}
	if adminHist[0].ActorKind != "harbormaster" || adminHist[0].ActorName != "harbormaster@ptown.test" {
		t.Fatalf("admin sees staff actor: %+v", adminHist[0])
	}
	if adminHist[1].Summary != "Declined offer and kept place on the waitlist" {
		t.Fatalf("declined_stay summary=%q", adminHist[1].Summary)
	}
	if adminHist[3].Summary != "Declined offer and left the waitlist" {
		t.Fatalf("declined_leave summary=%q", adminHist[3].Summary)
	}
	if adminHist[4].Summary != "Accepted offer" {
		t.Fatalf("accepted summary=%q", adminHist[4].Summary)
	}

	holderHist := ComposeWaitlistOfferHistory(events, false)
	if holderHist[0].ActorName != "" {
		t.Fatalf("holder must not see staff email fallback: %+v", holderHist[0])
	}
	if holderHist[2].ActorKind != "system" || holderHist[2].ActorName != "" {
		t.Fatalf("system actor blanked: %+v", holderHist[2])
	}

	// Activity composition uses context-specific decline summaries while omitting internal admin notes for holder.
	actHolder := composeActivity(nil, events[:4], nil, nil, nil, false)
	if actHolder[1].Detail != "" {
		t.Fatalf("holder must not see admin note on offer: %+v", actHolder[1])
	}
	if actHolder[2].Summary != "Declined offer and kept place on the waitlist" {
		t.Fatalf("activity declined_stay summary=%q", actHolder[2].Summary)
	}
	actLeave := composeActivity(nil, events[4:5], nil, nil, nil, false)
	if actLeave[0].Summary != "Declined offer and left the waitlist" {
		t.Fatalf("activity declined_leave summary=%q", actLeave[0].Summary)
	}
}

func TestDecodePublicWaitlistVisibilityFailClosed(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte(`{}`), []byte(`bad-json`), []byte(`{"redactedFields":["vesselName"]}`)} {
		suppressed, redacted := decodePublicWaitlistVisibility(raw)
		if !suppressed || len(redacted) != 0 {
			t.Fatalf("raw=%q want (true, []), got (%v, %+v)", string(raw), suppressed, redacted)
		}
	}
	suppressed, redacted := decodePublicWaitlistVisibility([]byte(`{"suppressed":false,"redactedFields":["vesselName"]}`))
	if suppressed || len(redacted) != 1 || redacted[0] != "vesselName" {
		t.Fatalf("explicit visible want (false, [vesselName]), got (%v, %+v)", suppressed, redacted)
	}
}
