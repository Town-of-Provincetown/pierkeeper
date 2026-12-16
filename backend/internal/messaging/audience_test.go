package messaging

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

func TestNormalize(t *testing.T) {
	if _, err := (Audience{}).Normalize(); !errors.Is(err, ErrNoAudience) {
		t.Fatalf("empty audience: %v", err)
	}
	a, err := Audience{Everyone: true, OwesMoney: true}.Normalize()
	if err != nil || a.OwesMoney || !a.Everyone {
		t.Fatalf("everyone clears the filters: %+v %v", a, err)
	}
	id := uuid.New()
	a, _ = Audience{PermitTypeIDs: []uuid.UUID{id}}.Normalize()
	if len(a.HolderStatuses) != 1 || a.HolderStatuses[0] != "active" {
		t.Fatalf("a type alone means active holders: %+v", a)
	}
	var ae *AudienceError
	if _, err := (Audience{HolderStatuses: []string{"bogus"}}).Normalize(); !errors.As(err, &ae) || ae.Field != "holderStatuses" {
		t.Fatalf("bad status: %v", err)
	}
	if _, err := (Audience{UserIDs: []uuid.UUID{id}}).Normalize(); err != nil {
		t.Fatalf("people by hand alone: %v", err)
	}
	p := Audience{UserIDs: []uuid.UUID{id}}.params()
	if p.UseFilters {
		t.Fatal("people by hand alone must not match everyone")
	}
	if !(Audience{Everyone: true}).params().UseFilters {
		t.Fatal("everyone uses the (empty) filters")
	}
}

func TestSummary(t *testing.T) {
	m, k := uuid.New(), uuid.New()
	names := map[uuid.UUID]string{m: "Mooring", k: "Kayak rack"}
	cases := []struct {
		a    Audience
		want string
	}{
		{Audience{Everyone: true}, "Everyone"},
		{Audience{PermitTypeIDs: []uuid.UUID{m, k}, HolderStatuses: []string{"active"}}, "Holders of an active Mooring or Kayak rack permit"},
		{Audience{HolderStatuses: []string{"expired"}, OwesMoney: true}, "Holders of an expired permit · who owe money"},
		{Audience{ApplicantStatuses: []string{"waitlisted"}, PermitTypeIDs: []uuid.UUID{m}}, "Applicants for a Mooring permit (waitlisted)"},
		{Audience{HasVessel: true}, "People · with a boat"},
		{Audience{OwesMoney: true, Roles: []string{"user"}, UserIDs: []uuid.UUID{m, k}}, "People · who owe money · residents only · plus 2 people picked by hand"},
		{Audience{UserIDs: []uuid.UUID{m}}, "1 person picked by hand"},
		{Audience{Roles: []string{"admin", "user"}}, "Everyone"},
	}
	for _, c := range cases {
		if got := c.a.Summary(names); got != c.want {
			t.Errorf("Summary(%+v) = %q, want %q", c.a, got, c.want)
		}
	}
}

func TestValidateAndDeliveries(t *testing.T) {
	smsOff := func(c string) bool { return c != ChannelSMS }
	var ie *InputError
	if _, err := validate(SendInput{Subject: " ", Body: "x", Channels: []string{"email"}}, smsOff); !errors.As(err, &ie) || ie.Field != "subject" {
		t.Fatalf("blank subject: %v", err)
	}
	if _, err := validate(SendInput{Subject: "s", Body: "x", Channels: []string{"sms"}}, smsOff); !errors.As(err, &ie) || ie.Field != "channels" {
		t.Fatalf("sms off: %v", err)
	}
	if _, err := validate(SendInput{Subject: "s", Body: strings.Repeat("x", 700), Channels: []string{"sms"}}, func(string) bool { return true }); !errors.As(err, &ie) || ie.Field != "body" {
		t.Fatalf("long text: %v", err)
	}
	in, err := validate(SendInput{Subject: " s ", Body: "x", Channels: []string{"email", "email", "in_app"}}, smsOff)
	if err != nil || in.Subject != "s" || len(in.Channels) != 2 {
		t.Fatalf("dedup + trim: %+v %v", in, err)
	}
	if s, d := initialStatus(ChannelSMS, Recipient{}); s != "skipped" || d == "" {
		t.Fatalf("no phone → skipped: %s %s", s, d)
	}
	if s, _ := initialStatus(ChannelInApp, Recipient{}); s != "sent" {
		t.Fatalf("in-app is delivered at once: %s", s)
	}
	if s, _ := initialStatus(ChannelEmail, Recipient{Email: "a@x"}); s != "pending" {
		t.Fatalf("email waits for the sender: %s", s)
	}
	if got := Paragraphs("One\nline two\n\n\n  Three  \r\n\r\nFour"); len(got) != 3 || got[0] != "One\nline two" || got[1] != "Three" {
		t.Fatalf("paragraphs: %q", got)
	}
}

// A person with only a phone (issue #15): the email channel skips them with a reason, the text
// channel reaches the phone, and the in-app channel always delivers.
func TestDeliveriesForAPersonWithOnlyAPhone(t *testing.T) {
	p := Recipient{Phone: "+15085550142"}
	if s, d := initialStatus(ChannelEmail, p); s != "skipped" || d != "No email address" {
		t.Fatalf("email: %s %q", s, d)
	}
	if s, _ := initialStatus(ChannelSMS, p); s != "pending" {
		t.Fatalf("sms: %s", s)
	}
	if s, _ := initialStatus(ChannelInApp, p); s != "sent" {
		t.Fatalf("in app: %s", s)
	}
}

func TestNormalizeSelectedRecords(t *testing.T) {
	id1, id2, id3 := uuid.New(), uuid.New(), uuid.New()

	// All 7 record kinds normalize cleanly and deduplicate preserving first-seen order.
	for _, kind := range []string{
		RecordKindPeople, RecordKindPermits, RecordKindWaitlists, RecordKindInventory,
		RecordKindVessels, RecordKindMoorings, RecordKindAreas,
	} {
		got, err := (Audience{RecordKind: kind, SelectedIDs: []uuid.UUID{id1, id2, id1, id3}}).Normalize()
		if err != nil {
			t.Fatalf("kind %s: unexpected err: %v", kind, err)
		}
		if !got.HasRecordSelection() || got.RecordKind != kind {
			t.Fatalf("kind %s: unexpected normalized %+v", kind, got)
		}
		if len(got.SelectedIDs) != 3 || got.SelectedIDs[0] != id1 || got.SelectedIDs[1] != id2 || got.SelectedIDs[2] != id3 {
			t.Fatalf("kind %s: dedup order mismatch: %+v", kind, got.SelectedIDs)
		}
	}

	expectFieldErr := func(name string, a Audience, wantField string) {
		t.Helper()
		var ae *AudienceError
		_, err := a.Normalize()
		if !errors.As(err, &ae) || ae.Field != wantField {
			t.Fatalf("%s: got err=%v, want AudienceError{Field:%q}", name, err, wantField)
		}
	}

	expectFieldErr("unknown kind", Audience{RecordKind: "bogus", SelectedIDs: []uuid.UUID{id1}}, "recordKind")
	expectFieldErr("unknown kind with everyone", Audience{RecordKind: "bogus", Everyone: true}, "recordKind")
	expectFieldErr("missing recordKind", Audience{SelectedIDs: []uuid.UUID{id1}}, "recordKind")
	expectFieldErr("missing recordKind with everyone", Audience{SelectedIDs: []uuid.UUID{id1}, Everyone: true}, "recordKind")
	expectFieldErr("empty selectedIds", Audience{RecordKind: RecordKindVessels}, "selectedIds")
	expectFieldErr("empty selectedIds with everyone", Audience{RecordKind: RecordKindVessels, Everyone: true}, "selectedIds")
	expectFieldErr("nil uuid in selectedIds", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1, uuid.Nil}}, "selectedIds")

	// Mutual exclusion: never allow combining selected records with everyone, filters, or userIds.
	expectFieldErr("combine with everyone", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, Everyone: true}, "audience")
	expectFieldErr("combine with owesMoney", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, OwesMoney: true}, "audience")
	expectFieldErr("combine with hasVessel", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, HasVessel: true}, "audience")
	expectFieldErr("combine with permitTypeIds", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, PermitTypeIDs: []uuid.UUID{id2}}, "audience")
	expectFieldErr("combine with holderStatuses", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, HolderStatuses: []string{"active"}}, "audience")
	expectFieldErr("combine with applicantStatuses", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, ApplicantStatuses: []string{"waitlisted"}}, "audience")
	expectFieldErr("combine with roles", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, Roles: []string{"user"}}, "audience")
	expectFieldErr("combine with userIds", Audience{RecordKind: RecordKindVessels, SelectedIDs: []uuid.UUID{id1}, UserIDs: []uuid.UUID{id2}}, "audience")

	// Cap at MaxSelectedRecordIDs.
	atCap := make([]uuid.UUID, MaxSelectedRecordIDs)
	for i := range atCap {
		atCap[i] = uuid.New()
	}
	if got, err := (Audience{RecordKind: RecordKindPeople, SelectedIDs: atCap}).Normalize(); err != nil || len(got.SelectedIDs) != MaxSelectedRecordIDs {
		t.Fatalf("at cap (%d): len=%d err=%v", MaxSelectedRecordIDs, len(got.SelectedIDs), err)
	}
	overCap := append(atCap, uuid.New())
	expectFieldErr("over cap", Audience{RecordKind: RecordKindPeople, SelectedIDs: overCap}, "selectedIds")
}

func TestSummarySelectedRecords(t *testing.T) {
	one := []uuid.UUID{uuid.New()}
	three := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	cases := []struct {
		kind     string
		oneWant  string
		manyWant string
	}{
		{RecordKindPeople, "1 selected person", "3 selected people"},
		{RecordKindPermits, "1 selected permit", "3 selected permits"},
		{RecordKindWaitlists, "1 selected waitlist entry", "3 selected waitlist entries"},
		{RecordKindInventory, "1 selected inventory unit", "3 selected inventory units"},
		{RecordKindVessels, "1 selected vessel", "3 selected vessels"},
		{RecordKindMoorings, "1 selected mooring", "3 selected moorings"},
		{RecordKindAreas, "1 selected area", "3 selected areas"},
	}
	for _, c := range cases {
		if got := (Audience{RecordKind: c.kind, SelectedIDs: one}).Summary(nil); got != c.oneWant {
			t.Errorf("Summary(1 %s) = %q, want %q", c.kind, got, c.oneWant)
		}
		if got := (Audience{RecordKind: c.kind, SelectedIDs: three}).Summary(nil); got != c.manyWant {
			t.Errorf("Summary(3 %s) = %q, want %q", c.kind, got, c.manyWant)
		}
	}
}

func TestInitialStatusAndDeliverablesForUnclaimed(t *testing.T) {
	unclaimedWithEmail := Recipient{UserID: uuid.New(), Email: "u@x.test", Phone: "+15085550199", Unclaimed: true}
	if s, d := initialStatus(ChannelEmail, unclaimedWithEmail); s != "pending" || d != "" {
		t.Fatalf("unclaimed email: %s %q", s, d)
	}
	if s, d := initialStatus(ChannelInApp, unclaimedWithEmail); s != "skipped" || d != "Account not claimed yet" {
		t.Fatalf("unclaimed in_app: %s %q", s, d)
	}
	if s, d := initialStatus(ChannelSMS, unclaimedWithEmail); s != "skipped" || d != "Account not claimed yet" {
		t.Fatalf("unclaimed sms: %s %q", s, d)
	}
	if hasAnyDeliverable([]Recipient{unclaimedWithEmail}, []string{ChannelInApp}) {
		t.Fatal("unclaimed email-only recipient must not be deliverable via in_app only")
	}
	if hasAnyDeliverable([]Recipient{unclaimedWithEmail}, []string{ChannelInApp, ChannelSMS}) {
		t.Fatal("unclaimed email-only recipient must not be deliverable via in_app+sms")
	}
	if !hasAnyDeliverable([]Recipient{unclaimedWithEmail}, []string{ChannelEmail, ChannelInApp}) {
		t.Fatal("unclaimed email-only recipient must be deliverable when email is chosen")
	}

	unclaimedNoEmail := Recipient{UserID: uuid.New(), Phone: "+15085550198", Unclaimed: true}
	if s, d := initialStatus(ChannelEmail, unclaimedNoEmail); s != "skipped" || d != "No email address" {
		t.Fatalf("unclaimed no-email email: %s %q", s, d)
	}
	if s, d := initialStatus(ChannelInApp, unclaimedNoEmail); s != "skipped" || d != "Account not claimed yet" {
		t.Fatalf("unclaimed no-email in_app: %s %q", s, d)
	}

	id := uuid.New()
	if m := BroadcastEmail(email.DefaultBrand, "https://pierkeeper.com/ptown", id, "Subj", "Body", false); m.Button != nil {
		t.Fatalf("email-only broadcast must not render account button: %+v", m.Button)
	}
	if m := BroadcastEmail(email.DefaultBrand, "https://pierkeeper.com/ptown", id, "Subj", "Body", true); m.Button == nil || !strings.Contains(m.Button.URL, id.String()) {
		t.Fatalf("in-app broadcast should render account button: %+v", m.Button)
	}
}

func TestComputeFingerprintAndExclusions(t *testing.T) {
	a := Recipient{UserID: uuid.New(), Email: "a@x.test", Name: "Alice", Phone: "+15085550100"}
	b := Recipient{UserID: uuid.New(), Email: "b@x.test", Name: "Bob", Unclaimed: true}
	ex := Exclusions{UnknownHolder: 1, Blocked: 2, MissingContact: 3, Unavailable: 4}
	if ex.Total() != 10 {
		t.Fatalf("Exclusions.Total() = %d, want 10", ex.Total())
	}
	fp1 := computeFingerprint([]Recipient{a, b}, ex)
	fp2 := computeFingerprint([]Recipient{b, a}, ex)
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("fingerprint should be order-independent: %q vs %q", fp1, fp2)
	}
	if computeFingerprint([]Recipient{a}, ex) == fp1 {
		t.Fatal("removing a recipient must change fingerprint")
	}
	bClaimed := b
	bClaimed.Unclaimed = false
	if computeFingerprint([]Recipient{a, bClaimed}, ex) == fp1 {
		t.Fatal("changing unclaimed state must change fingerprint")
	}
	aNoEmail := a
	aNoEmail.Email = ""
	if computeFingerprint([]Recipient{aNoEmail, b}, ex) == fp1 {
		t.Fatal("changing email presence must change fingerprint")
	}
	aNoPhone := a
	aNoPhone.Phone = ""
	if computeFingerprint([]Recipient{aNoPhone, b}, ex) == fp1 {
		t.Fatal("changing phone presence must change fingerprint")
	}
	for _, mutated := range []Exclusions{
		{UnknownHolder: 2, Blocked: 2, MissingContact: 3, Unavailable: 4},
		{UnknownHolder: 1, Blocked: 3, MissingContact: 3, Unavailable: 4},
		{UnknownHolder: 1, Blocked: 2, MissingContact: 4, Unavailable: 4},
		{UnknownHolder: 1, Blocked: 2, MissingContact: 3, Unavailable: 5},
	} {
		if computeFingerprint([]Recipient{a, b}, mutated) == fp1 {
			t.Fatalf("exclusion change %+v must change fingerprint", mutated)
		}
	}
}

