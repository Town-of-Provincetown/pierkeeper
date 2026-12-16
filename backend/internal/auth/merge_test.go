package auth

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/testutil"
)

type mergeFakeMailer struct {
	mu   sync.Mutex
	sent []Email
	err  error
}

func (m *mergeFakeMailer) Send(_ context.Context, msg Email) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return "", m.err
	}
	m.sent = append(m.sent, msg)
	return "mail-1", nil
}

func (m *mergeFakeMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func (m *mergeFakeMailer) last() Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sent) == 0 {
		return Email{}
	}
	return m.sent[len(m.sent)-1]
}

type mergeFakeSMS struct {
	mu   sync.Mutex
	sent []struct{ to, body string }
	err  error
}

func (s *mergeFakeSMS) Send(_ context.Context, to, body string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return "", s.err
	}
	s.sent = append(s.sent, struct{ to, body string }{to: to, body: body})
	return "sms-1", nil
}

func (s *mergeFakeSMS) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

func (s *mergeFakeSMS) last() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) == 0 {
		return "", ""
	}
	last := s.sent[len(s.sent)-1]
	return last.to, last.body
}

func extractMergeCode(body string) string {
	return regexp.MustCompile(`\b\d{6}\b`).FindString(body)
}

func extractMergeLinkToken(body string) string {
	_, after, ok := strings.Cut(body, "token=")
	if !ok {
		return ""
	}
	if j := strings.IndexAny(after, " \n\t"); j >= 0 {
		return after[:j]
	}
	return after
}

type mergeFixture struct {
	store     *db.Store
	svc       *Service
	mailer    *mergeFakeMailer
	superPool *pgxpool.Pool
	tenantA   uuid.UUID
	tenantB   uuid.UUID
	now       time.Time
	invMu     sync.Mutex
	invalid   []uuid.UUID
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	ctx := context.Background()
	superDSN := testutil.MigratedPostgis(t)
	superPool, err := pgxpool.New(ctx, superDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(superPool.Close)

	var a, b uuid.UUID
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('ptown', 'Provincetown') RETURNING id`).Scan(&a); err != nil {
		t.Fatal(err)
	}
	if err := superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('glou', 'Gloucester') RETURNING id`).Scan(&b); err != nil {
		t.Fatal(err)
	}

	appPool, err := pgxpool.New(ctx, testutil.AppDSN(t, superDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)

	store := db.NewStore(appPool)
	mailer := &mergeFakeMailer{}
	link := func(base, path, raw string) string { return base + path + "?token=" + raw }
	svc := NewService(store, mailer, link, func(slug string) string { return "http://harbor.app/" + slug })

	f := &mergeFixture{
		store:     store,
		svc:       svc,
		mailer:    mailer,
		superPool: superPool,
		tenantA:   a,
		tenantB:   b,
		now:       time.Now().UTC(),
	}
	svc.now = func() time.Time { return f.now }
	svc.SetSessionInvalidator(func(id uuid.UUID) error {
		f.invMu.Lock()
		f.invalid = append(f.invalid, id)
		f.invMu.Unlock()
		return nil
	})
	return f
}

func (f *mergeFixture) invalidatedIDs() []uuid.UUID {
	f.invMu.Lock()
	defer f.invMu.Unlock()
	out := make([]uuid.UUID, len(f.invalid))
	copy(out, f.invalid)
	return out
}

func TestMergePureHelpers(t *testing.T) {
	t.Parallel()

	// Masking helpers.
	if got := maskEmail("alice@example.com"); got == "" || got == "alice@example.com" || !strings.Contains(got, "@") {
		t.Fatalf("maskEmail = %q", got)
	}
	if got := maskPhone("+15085550199"); !strings.HasSuffix(got, "0199") || strings.Contains(got, "508") {
		t.Fatalf("maskPhone = %q", got)
	}

	// MergeError.Error.
	me := &MergeError{Status: 400, Field: "identifier", Message: "Bad input."}
	if me.Error() != "Bad input." {
		t.Fatalf("MergeError.Error = %q", me.Error())
	}

	// Key sorting, humanize, type inference, nonEmptyStrings.
	keys := []string{"zeta_field", "mailing_address", "phone", "full_name", "alpha-field", "seasonal_address"}
	sortKeysForMerge(keys)
	wantOrder := []string{"full_name", "phone", "mailing_address", "seasonal_address", "alpha-field", "zeta_field"}
	if strings.Join(keys, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("sortKeysForMerge = %v, want %v", keys, wantOrder)
	}
	if got := humanizeFieldKey("boat_slip-size"); got != "Boat slip size" {
		t.Fatalf("humanizeFieldKey = %q", got)
	}
	if got := humanizeFieldKey("   "); got != "   " {
		t.Fatalf("humanizeFieldKey blank = %q", got)
	}
	if inferMergeFieldType(true) != "boolean" || inferMergeFieldType(float64(12)) != "number" ||
		inferMergeFieldType(map[string]any{"street": "1 Main"}) != "address" || inferMergeFieldType("abc") != "text" {
		t.Fatal("unexpected inferMergeFieldType result")
	}
	if got := nonEmptyStrings("", "MA", "", "02657"); len(got) != 2 || got[0] != "MA" || got[1] != "02657" {
		t.Fatalf("nonEmptyStrings = %v", got)
	}

	// Blank detection and equality.
	if !mergeValueBlank(nil) || !mergeValueBlank("  ") || !mergeValueBlank([]string{"", " "}) ||
		!mergeValueBlank([]any{}) || !mergeValueBlank(map[string]any{"street": "  "}) {
		t.Fatal("expected blank values to return true")
	}
	if mergeValueBlank("hi") || mergeValueBlank([]string{"a"}) || mergeValueBlank(map[string]any{"n": 1}) || mergeValueBlank(false) {
		t.Fatal("expected non-blank values to return false")
	}
	if !mergeValuesEqual("text", "phone", "(508) 555-0142", "+15085550142") {
		t.Fatal("normalized phones must compare equal")
	}
	if mergeValuesEqual("text", "phone", "508-555-0142", "508-555-0199") {
		t.Fatal("distinct phones must not compare equal")
	}
	if mergeValuesEqual("text", "phone", "abc", "def") || !mergeValuesEqual("text", "phone", " abc ", "abc") {
		t.Fatal("unparseable phone fallback equality failed")
	}
	if !mergeValuesEqual("document", "cert", []any{"d1", "d2"}, []any{"d1", "d2"}) ||
		mergeValuesEqual("document", "cert", []any{"d1"}, []any{"d2"}) {
		t.Fatal("document equality check failed")
	}
	if !mergeValuesEqual("address", "mailing_address",
		map[string]any{"street": "1 Main St ", "city": "Provincetown", "state": "MA", "zip": "02657"},
		map[string]any{"street": " 1 Main St", "city": "Provincetown", "state": "MA", "zip": "02657"}) {
		t.Fatal("addresses with extra whitespace must compare equal")
	}
	if mergeValuesEqual("address", "mailing_address",
		map[string]any{"street": "1 Main St", "city": "Provincetown"},
		map[string]any{"street": "2 Commercial St", "city": "Provincetown"}) {
		t.Fatal("distinct addresses must not compare equal")
	}
	if !mergeValuesEqual("text", "note", " hello ", "hello") || !mergeValuesEqual("number", "age", float64(5), float64(5)) {
		t.Fatal("trimmed strings / numbers must compare equal")
	}

	// Formatting display values.
	docID := uuid.New()
	missingDocID := uuid.New()
	docNames := map[string]string{docID.String(): "insurance-2026.pdf"}
	if got := formatMergeDisplayValue("text", "phone", "+15085550142", docNames); got != "(508) 555-0142" {
		t.Fatalf("format phone = %q", got)
	}
	if got := formatMergeDisplayValue("text", "phone", "not-a-phone", docNames); got != "not-a-phone" {
		t.Fatalf("format invalid phone = %q", got)
	}
	if got := formatMergeDisplayValue("document", "cert", []any{docID.String(), missingDocID.String()}, docNames); got != "insurance-2026.pdf, Uploaded document" {
		t.Fatalf("format document = %q", got)
	}
	if got := formatMergeDisplayValue("address", "mailing_address", map[string]any{
		"street": "10 Commercial St", "street2": "Apt 2", "city": "Provincetown", "state": "MA", "zip": "02657",
	}, docNames); got != "10 Commercial St, Apt 2, Provincetown, MA 02657" {
		t.Fatalf("format address = %q", got)
	}
	if got := formatAddressDisplay(map[string]any{"raw": "x"}); got != `{"raw":"x"}` {
		t.Fatalf("format empty address fallback = %q", got)
	}
	if formatMergeDisplayValue("boolean", "b", true, nil) != "Yes" || formatMergeDisplayValue("boolean", "b", false, nil) != "No" {
		t.Fatal("format boolean failed")
	}
	if formatMergeDisplayValue("number", "n", float64(42), nil) != "42" || formatMergeDisplayValue("number", "n", float64(3.5), nil) != "3.5" {
		t.Fatal("format number failed")
	}
	if formatMergeDisplayValue("text", "s", " trimmed ", nil) != "trimmed" {
		t.Fatal("format string failed")
	}
	if formatMergeDisplayValue("text", "m", map[string]any{"street": "5 Wharf Rd"}, nil) != "5 Wharf Rd" {
		t.Fatal("format untyped map failed")
	}
	if formatMergeDisplayValue("text", "arr", []string{"a", "b"}, nil) != `["a","b"]` {
		t.Fatal("format default json failed")
	}
	if m := decodeProfileMap([]byte("null")); len(m) != 0 {
		t.Fatalf("decodeProfileMap null = %v", m)
	}

	// Account settings merge helper.
	lim100 := int32(10000)
	lim250 := int32(25000)
	if a, l := mergeAccountSettings(townRecord{AccountAllowed: false}, townRecord{AccountAllowed: false}); a || l != nil {
		t.Fatal("both disallowed should remain disallowed")
	}
	if a, l := mergeAccountSettings(townRecord{AccountAllowed: true, AccountLimitCents: nil}, townRecord{AccountAllowed: true, AccountLimitCents: &lim100}); !a || l != nil {
		t.Fatal("unlimited should beat capped")
	}
	if a, l := mergeAccountSettings(townRecord{AccountAllowed: true, AccountLimitCents: &lim100}, townRecord{AccountAllowed: true, AccountLimitCents: &lim250}); !a || l == nil || *l != 25000 {
		t.Fatalf("expected 25000 cap, got allowed=%v limit=%v", a, l)
	}
	if a, l := mergeAccountSettings(townRecord{AccountAllowed: true, AccountLimitCents: &lim100}, townRecord{AccountAllowed: false}); !a || l == nil || *l != 10000 {
		t.Fatalf("expected 10000 cap when only primary allowed, got allowed=%v limit=%v", a, l)
	}

	// buildMergeConflicts & resolveMergedProfile.
	tid1, tid2 := uuid.New(), uuid.New()
	pName, sName := "Alice P", "Alice S"
	pRaw, _ := json.Marshal(map[string]any{
		"mailing_address": map[string]any{"street": "1 Pier Rd", "city": "Provincetown", "state": "MA", "zip": "02657"},
		"license_doc":     docID.String(),
		"resident":        true,
		"same_field":      "equal",
		"blank_on_sec":    "kept",
		"full_name":       "   ",
	})
	sRaw, _ := json.Marshal(map[string]any{
		"mailing_address": map[string]any{"street": "2 Harbor Way", "city": "Gloucester", "state": "MA", "zip": "01930"},
		"license_doc":     missingDocID.String(),
		"resident":        false,
		"same_field":      "equal",
		"extra_note":      "carried over",
		"blank_on_sec":    "  ",
	})
	primaryRow := gen.GetIdentityForMergeRow{
		ID: uuid.New(), Phone: "+15085550101", DisplayName: &pName, ProfileValues: pRaw,
	}
	secondaryRow := gen.GetIdentityForMergeRow{
		ID: uuid.New(), Phone: "+15085550102", DisplayName: &sName, ProfileValues: sRaw,
	}
	pTowns := []townRecord{{TenantID: tid1, Name: "Provincetown"}, {TenantID: tid2, Name: "Gloucester"}}
	sTowns := []townRecord{{TenantID: tid1, Name: "Provincetown"}, {TenantID: tid2, Name: "Gloucester"}}

	conflicts, err := buildMergeConflicts(
		context.Background(),
		func(tid uuid.UUID) ([]gen.ListProfileFieldsForMergeRow, error) {
			return []gen.ListProfileFieldsForMergeRow{
				{FieldKey: "full_name", Label: "Full name", FieldType: "text"},
				{FieldKey: "phone", Label: "Phone", FieldType: "text"},
				{FieldKey: "mailing_address", Label: "Mailing address", FieldType: "address"},
				{FieldKey: "license_doc", Label: "Harbor license", FieldType: "document"},
			}, nil
		},
		func(_ context.Context, ids []uuid.UUID) ([]gen.GetDocumentFilenamesByIDsRow, error) {
			return []gen.GetDocumentFilenamesByIDsRow{{ID: docID, OriginalFilename: "license.pdf"}}, nil
		},
		primaryRow, secondaryRow, pTowns, sTowns,
	)
	if err != nil {
		t.Fatalf("buildMergeConflicts: %v", err)
	}
	if len(conflicts) != 5 {
		t.Fatalf("expected 5 conflicts (full_name, phone, mailing_address, license_doc, resident), got %d: %+v", len(conflicts), conflicts)
	}
	if conflicts[3].PrimaryDisplay != "license.pdf" || conflicts[3].SecondaryDisplay != "Uploaded document" {
		t.Fatalf("unexpected document conflict display: %+v", conflicts[3])
	}
	if len(conflicts[0].TownNames) != 2 {
		t.Fatalf("expected 2 overlapping town names, got %v", conflicts[0].TownNames)
	}

	res := map[string]string{
		"full_name":       "secondary",
		"phone":           "secondary",
		"mailing_address": "primary",
		"license_doc":     "primary",
		"resident":        "secondary",
	}
	full, stored, disp, phoneOut := resolveMergedProfile(primaryRow, secondaryRow, conflicts, res)
	if disp == nil || *disp != "Alice S" || full["full_name"] != "Alice S" {
		t.Fatalf("expected secondary full_name synced to displayName, got disp=%v full=%v", disp, full["full_name"])
	}
	if phoneOut == nil || *phoneOut != "+15085550102" {
		t.Fatalf("expected secondary phone synced, got %v", phoneOut)
	}
	if _, hasPhoneKey := stored["phone"]; hasPhoneKey {
		t.Fatal("stored profile_values must strip phone when E.164 phone column is set")
	}
	if full["extra_note"] != "carried over" || full["resident"] != false {
		t.Fatalf("expected non-conflicting extra_note and secondary resident flag, got %+v", full)
	}

	// Verify resolveMergedProfile fallback when displayName is empty and phone is invalid.
	_, keptStored, nilDisp, badPhone := resolveMergedProfile(
		gen.GetIdentityForMergeRow{ID: uuid.New(), Phone: "+15085550101"},
		gen.GetIdentityForMergeRow{ID: uuid.New(), ProfileValues: []byte(`{"phone":"invalid-phone"}`)},
		[]MergeFieldConflict{{Key: "phone", Label: "Phone"}},
		map[string]string{"phone": "secondary"},
	)
	if keptStored["phone"] != "invalid-phone" || nilDisp != nil || badPhone == nil || *badPhone != "+15085550101" {
		t.Fatalf("unexpected fallback resolveMergedProfile: stored=%v disp=%v phone=%v", keptStored, nilDisp, badPhone)
	}
}

func TestMerge_SMSFlow_Validation_And_AntiEnumeration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	// Create primary (email) and two phone-bearing accounts.
	pIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "primary-sms@x.test", "correcthorse1", "Primary User")
	if err != nil {
		t.Fatal(err)
	}
	sIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "sec-sms@x.test", "correcthorse1", "Secondary SMS")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET phone = '+15085550188' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identity_emails SET verified_at = now() WHERE identity_id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}

	// Basic StartMerge validation before SMS is wired.
	assertMergeStatus := func(err error, wantStatus int, wantField string) {
		t.Helper()
		var me *MergeError
		if !errors.As(err, &me) || me.Status != wantStatus || (wantField != "" && me.Field != wantField) {
			t.Fatalf("got err=%v, want MergeError(status=%d, field=%q)", err, wantStatus, wantField)
		}
	}
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "sec-sms@x.test", "bogus")
	assertMergeStatus(err, 400, "channel")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "   ", "auto")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "bad@", "auto")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "primary-sms@x.test", "auto")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "508-555-0188", "auto")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "sec-sms@x.test", "sms")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "123", "sms")
	assertMergeStatus(err, 400, "identifier")

	// Wire fake SMS sender.
	sms := &mergeFakeSMS{}
	f.svc.SetSMSSender(sms)
	if !f.svc.SMSAvailable() {
		t.Fatal("expected SMSAvailable() == true")
	}

	// Invalid phone format & phone with channel=email refusals.
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "123", "auto")
	assertMergeStatus(err, 400, "identifier")
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "508-555-0188", "email")
	assertMergeStatus(err, 400, "channel")

	// Email + channel=sms when target has NO phone -> anti-enumeration dummy challenge with "***", no SMS sent.
	noPhoneIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "nophone@x.test", "correcthorse1", "No Phone")
	if err != nil {
		t.Fatal(err)
	}
	_ = noPhoneIdent
	dummySMS, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "nophone@x.test", "sms")
	if err != nil {
		t.Fatalf("dummy sms start: %v", err)
	}
	if dummySMS.Channel != "sms" || dummySMS.MaskedDestination != "***" || !dummySMS.SMSAvailable || sms.count() != 0 {
		t.Fatalf("unexpected dummy sms result: %+v smsCount=%d", dummySMS, sms.count())
	}
	_, err = f.svc.VerifyMerge(ctx, pIdent.IdentityID, dummySMS.ChallengeToken, "000000")
	assertMergeStatus(err, 400, "code")

	// Unknown phone -> anti-enumeration dummy challenge with masked phone, no SMS sent.
	unknownPhone, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "508-555-0197", "auto")
	if err != nil {
		t.Fatalf("unknown phone start: %v", err)
	}
	if unknownPhone.Channel != "sms" || !strings.HasSuffix(unknownPhone.MaskedDestination, "0197") || sms.count() != 0 {
		t.Fatalf("unexpected unknown phone result: %+v smsCount=%d", unknownPhone, sms.count())
	}

	// Email + channel=sms when target HAS a phone -> sends SMS and masks target phone.
	emailToSMS, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "sec-sms@x.test", "sms")
	if err != nil {
		t.Fatalf("email+sms start: %v", err)
	}
	if emailToSMS.Channel != "sms" || !strings.HasSuffix(emailToSMS.MaskedDestination, "0188") || sms.count() != 1 {
		t.Fatalf("unexpected email+sms result: %+v smsCount=%d", emailToSMS, sms.count())
	}

	// Non-unique phone (two active identities sharing same phone) -> 400 refusal.
	var dupPhoneID uuid.UUID
	if err := f.superPool.QueryRow(ctx, `INSERT INTO identities (phone, status) VALUES ('+15085550188', 'active') RETURNING id`).Scan(&dupPhoneID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "(508) 555-0188", "auto")
	assertMergeStatus(err, 400, "identifier")
	if _, err := f.superPool.Exec(ctx, `DELETE FROM identities WHERE id = $1`, dupPhoneID); err != nil {
		t.Fatal(err)
	}

	// SMS sender failure propagates error.
	sms.err = errors.New("twilio down")
	if _, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "508-555-0188", "auto"); err == nil {
		t.Fatal("expected SMS send error")
	}
	sms.err = nil

	// Unique phone OTP flow: Start -> Verify -> Execute.
	startRes, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "508-555-0188", "auto")
	if err != nil {
		t.Fatalf("phone start: %v", err)
	}
	to, body := sms.last()
	code := extractMergeCode(body)
	if to != "+15085550188" || len(code) != 6 {
		t.Fatalf("unexpected sms: to=%q body=%q", to, body)
	}
	verRes, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, startRes.ChallengeToken, code)
	if err != nil {
		t.Fatalf("verify sms merge: %v", err)
	}
	execRes, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, verRes.MergeToken, map[string]string{"full_name": "primary"})
	if err != nil {
		t.Fatalf("execute sms merge: %v", err)
	}
	if execRes.SurvivingIdentityID != pIdent.IdentityID || len(execRes.Emails) != 2 {
		t.Fatalf("unexpected execute result: %+v", execRes)
	}
	if inv := f.invalidatedIDs(); len(inv) != 1 || inv[0] != sIdent.IdentityID {
		t.Fatalf("expected secondary session invalidation for %s, got %v", sIdent.IdentityID, inv)
	}
}

func TestMerge_RateLimit_AttemptCap_And_Aliases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	pIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "primary@x.test", "correcthorse1", "Primary")
	if err != nil {
		t.Fatal(err)
	}
	sIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "secondary@x.test", "correcthorse1", "Secondary")
	if err != nil {
		t.Fatal(err)
	}

	// Anti-enumeration on nonexistent, deactivated, and platform-admin targets.
	if _, err := f.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (status) VALUES ('deactivated') RETURNING id)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'deact@x.test', true, now() FROM i`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `WITH i AS (INSERT INTO identities (is_platform_admin, status) VALUES (true, 'active') RETURNING id)
		INSERT INTO identity_emails (identity_id, email, is_primary, verified_at) SELECT id, 'super@x.test', true, now() FROM i`); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"missing@x.test", "deact@x.test", "super@x.test"} {
		before := f.mailer.count()
		res, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, target, "auto")
		if err != nil {
			t.Fatalf("start %s: %v", target, err)
		}
		if res.Channel != "email" || res.MaskedDestination == "" || f.mailer.count() != before {
			t.Fatalf("anti-enumeration broken for %s: res=%+v mailDelta=%d", target, res, f.mailer.count()-before)
		}
		if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, res.ChallengeToken, "123456"); err == nil {
			t.Fatalf("dummy verify for %s must fail", target)
		}
	}

	// Rate limit: 3 starts already recorded; 7 more succeed (total 10), 11th returns 429.
	var lastChallenge MergeStartResult
	for i := 0; i < 7; i++ {
		res, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email")
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		lastChallenge = res
	}
	if _, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email"); err == nil {
		t.Fatal("expected 429 rate limit on 11th start")
	} else if me, ok := errors.AsType[*MergeError](err); !ok || me.Status != 429 {
		t.Fatalf("expected 429 MergeError, got %v", err)
	}

	// Verify 5-attempt OTP cap on lastChallenge.
	for i := 0; i < 5; i++ {
		if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, lastChallenge.ChallengeToken, "000000"); err == nil {
			t.Fatalf("wrong code attempt %d succeeded", i)
		}
	}
	_, err = f.svc.VerifyMerge(ctx, pIdent.IdentityID, lastChallenge.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if me, ok := errors.AsType[*MergeError](err); !ok || me.Status != 400 || !strings.Contains(me.Message, "Too many") {
		t.Fatalf("expected too many attempts refusal, got %v", err)
	}

	// Advance clock past 1 hour so rate limit resets.
	f.now = f.now.Add(61 * time.Minute)

	// Expired challenge & ExecuteMerge edge cases.
	expStart, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	expCode := extractMergeCode(f.mailer.last().TextBody)
	f.now = f.now.Add(11 * time.Minute)
	if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, expStart.ChallengeToken, expCode); err == nil {
		t.Fatal("expected expired challenge refusal")
	}

	// Verify edge cases: empty token/code, unknown token, secondary deactivated or deleted before verify.
	if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, "", "123456"); err == nil {
		t.Fatal("expected empty token refusal")
	}
	if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, "unknown-challenge-tok", "123456"); err == nil {
		t.Fatal("expected unknown token refusal")
	}

	// Mailer error propagation on StartMerge.
	f.mailer.err = errors.New("smtp down")
	if _, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email"); err == nil {
		t.Fatal("expected mailer error")
	}
	f.mailer.err = nil

	// Deactivated or deleted secondary between StartMerge and VerifyMerge -> 409.
	stDeact, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	codeDeact := extractMergeCode(f.mailer.last().TextBody)
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET status = 'deactivated' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, stDeact.ChallengeToken, codeDeact); err == nil {
		t.Fatal("expected 409 when secondary deactivated before verify")
	} else if me, ok := errors.AsType[*MergeError](err); !ok || me.Status != 409 {
		t.Fatalf("expected 409 MergeError, got %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET status = 'active' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}

	// Expired mergeToken + secondary state changes between verify and execute -> 409.
	stState, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	verState, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, stState.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET status = 'deactivated' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, verState.MergeToken, nil); err == nil {
		t.Fatal("expected 409 when secondary deactivated before execute")
	} else if me, ok := errors.AsType[*MergeError](err); !ok || me.Status != 409 {
		t.Fatalf("expected 409 MergeError, got %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET status = 'active' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(16 * time.Minute)
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, verState.MergeToken, nil); err == nil {
		t.Fatal("expected expired mergeToken refusal")
	}
	f.now = f.now.Add(61 * time.Minute)

	// Fresh challenge -> verify -> empty/bad mergeToken + missing conflict resolution -> valid execute.
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET display_name = 'Primary Name' WHERE id = $1`, pIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `UPDATE identities SET display_name = 'Secondary Name' WHERE id = $1`, sIdent.IdentityID); err != nil {
		t.Fatal(err)
	}
	st2, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "secondary@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	ver2, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, st2.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, "", nil); err == nil {
		t.Fatal("expected empty mergeToken refusal")
	}
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, "unknown-token", nil); err == nil {
		t.Fatal("expected unknown mergeToken refusal")
	}
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, ver2.MergeToken, map[string]string{"full_name": "invalid"}); err == nil {
		t.Fatal("expected missing/invalid conflict resolution refusal")
	} else if me, ok := errors.AsType[*MergeError](err); !ok || me.Field != "resolutions.full_name" {
		t.Fatalf("expected resolutions.full_name field error, got %v", err)
	}

	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, ver2.MergeToken, map[string]string{"full_name": "primary"}); err != nil {
		t.Fatalf("execute merge: %v", err)
	}

	// Single-use mergeToken: second call returns 400.
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, ver2.MergeToken, map[string]string{"full_name": "primary"}); err == nil {
		t.Fatal("reused mergeToken must fail")
	}

	// ListEmails includes both primary and verified alias.
	emails, err := f.svc.ListEmails(ctx, pIdent.IdentityID)
	if err != nil {
		t.Fatal(err)
	}
	if len(emails) != 2 || !emails[0].IsPrimary || emails[0].Email != "primary@x.test" || emails[1].IsPrimary || emails[1].Email != "secondary@x.test" || !emails[1].Verified {
		t.Fatalf("unexpected emails after merge: %+v", emails)
	}

	// ResendVerification with merged verified alias sends NO email; RequestSetPassword sends to the alias and resets primary password.
	beforeVerifyMail := f.mailer.count()
	if err := f.svc.ResendVerification(ctx, &f.tenantA, "http://harbor.app/ptown", "secondary@x.test"); err != nil {
		t.Fatalf("ResendVerification alias: %v", err)
	}
	if f.mailer.count() != beforeVerifyMail {
		t.Fatal("ResendVerification must not email an already-verified alias")
	}

	if err := f.svc.RequestSetPassword(ctx, &f.tenantA, "http://harbor.app/ptown", "secondary@x.test"); err != nil {
		t.Fatalf("RequestSetPassword alias: %v", err)
	}
	resetMail := f.mailer.last()
	if resetMail.To != "secondary@x.test" {
		t.Fatalf("expected reset email to alias secondary@x.test, got %q", resetMail.To)
	}
	resetTok := extractMergeLinkToken(resetMail.TextBody)
	if resetTok == "" {
		t.Fatal("expected reset token in email")
	}
	if err := f.svc.SetPassword(ctx, resetTok, "new-merged-password-1"); err != nil {
		t.Fatalf("SetPassword via alias: %v", err)
	}
	if gotID, err := f.svc.LoginIdentity(ctx, "primary@x.test", "new-merged-password-1"); err != nil || gotID != pIdent.IdentityID {
		t.Fatalf("login with new password on primary failed: id=%v err=%v", gotID, err)
	}
}

func TestMerge_Concurrency_ABBA_And_SingleUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	a, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "a-conc@x.test", "correcthorse1", "User A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "b-conc@x.test", "correcthorse1", "User B")
	if err != nil {
		t.Fatal(err)
	}

	// Start and verify A <- B and B <- A concurrently before executing both at the same time (AB-BA test).
	stAB, err := f.svc.StartMerge(ctx, a.IdentityID, &f.tenantA, "b-conc@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	codeAB := extractMergeCode(f.mailer.last().TextBody)
	verAB, err := f.svc.VerifyMerge(ctx, a.IdentityID, stAB.ChallengeToken, codeAB)
	if err != nil {
		t.Fatal(err)
	}

	stBA, err := f.svc.StartMerge(ctx, b.IdentityID, &f.tenantA, "a-conc@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	codeBA := extractMergeCode(f.mailer.last().TextBody)
	verBA, err := f.svc.VerifyMerge(ctx, b.IdentityID, stBA.ChallengeToken, codeBA)
	if err != nil {
		t.Fatal(err)
	}

	type outcome struct {
		err error
	}
	ch := make(chan outcome, 2)
	start := make(chan struct{})
	go func() {
		<-start
		_, e := f.svc.ExecuteMerge(ctx, a.IdentityID, verAB.MergeToken, map[string]string{"full_name": "primary"})
		ch <- outcome{err: e}
	}()
	go func() {
		<-start
		_, e := f.svc.ExecuteMerge(ctx, b.IdentityID, verBA.MergeToken, map[string]string{"full_name": "primary"})
		ch <- outcome{err: e}
	}()
	close(start)

	o1, o2 := <-ch, <-ch
	successes := 0
	for _, o := range []outcome{o1, o2} {
		if o.err == nil {
			successes++
		} else if me, ok := errors.AsType[*MergeError](o.err); !ok || (me.Status != 400 && me.Status != 409) {
			t.Fatalf("unexpected concurrent merge error (possible deadlock/500): %v", o.err)
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 concurrent merge to succeed, got %d (o1=%v o2=%v)", successes, o1.err, o2.err)
	}

	// Single-use concurrency on a fresh pair.
	c, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "c-conc@x.test", "correcthorse1", "Same")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "d-conc@x.test", "correcthorse1", "Same")
	if err != nil {
		t.Fatal(err)
	}
	_ = d
	stCD, err := f.svc.StartMerge(ctx, c.IdentityID, &f.tenantA, "d-conc@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	verCD, err := f.svc.VerifyMerge(ctx, c.IdentityID, stCD.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatal(err)
	}
	ch2 := make(chan error, 2)
	gate := make(chan struct{})
	for range 2 {
		go func() {
			<-gate
			_, e := f.svc.ExecuteMerge(ctx, c.IdentityID, verCD.MergeToken, nil)
			ch2 <- e
		}()
	}
	close(gate)
	e1, e2 := <-ch2, <-ch2
	if (e1 == nil) == (e2 == nil) {
		t.Fatalf("expected exactly one single-use execution to succeed: e1=%v e2=%v", e1, e2)
	}
}

func TestRunMergeSteps(t *testing.T) {
	t.Parallel()

	var ran []int
	err := runMergeSteps(
		func() error { ran = append(ran, 1); return nil },
		func() error { ran = append(ran, 2); return nil },
	)
	if err != nil || len(ran) != 2 || ran[0] != 1 || ran[1] != 2 {
		t.Fatalf("happy path: err=%v ran=%v", err, ran)
	}

	wantErr := errors.New("step 2 failed")
	ran = nil
	err = runMergeSteps(
		func() error { ran = append(ran, 1); return nil },
		func() error { ran = append(ran, 2); return wantErr },
		func() error { ran = append(ran, 3); return nil },
	)
	if !errors.Is(err, wantErr) || len(ran) != 2 || ran[0] != 1 || ran[1] != 2 {
		t.Fatalf("error path: err=%v ran=%v", err, ran)
	}
}

func TestMergeRelationshipsAndOrganizationProvenance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	// Register primary P, secondary S, plus bystanders C and D.
	p, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "primary-rel@x.test", "correcthorse1", "Primary Person")
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "secondary-rel@x.test", "correcthorse1", "Primary Person")
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "bystander-c@x.test", "correcthorse1", "Bystander C")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "bystander-d@x.test", "correcthorse1", "Bystander D")
	if err != nil {
		t.Fatal(err)
	}

	// Seed town records in town A for P, S, C, D and in town B for S only (Case A).
	var pUserA, sUserA, cUserA, dUserA, sUserB uuid.UUID
	for _, tc := range []struct {
		tid   uuid.UUID
		ident uuid.UUID
		email string
		out   *uuid.UUID
	}{
		{f.tenantA, p.IdentityID, "primary-rel@x.test", &pUserA},
		{f.tenantA, s.IdentityID, "secondary-rel@x.test", &sUserA},
		{f.tenantA, c.IdentityID, "bystander-c@x.test", &cUserA},
		{f.tenantA, d.IdentityID, "bystander-d@x.test", &dUserA},
		{f.tenantB, s.IdentityID, "secondary-rel@x.test", &sUserB},
	} {
		if err := f.superPool.QueryRow(ctx, `
			INSERT INTO users (tenant_id, identity_id, email, role, status)
			VALUES ($1, $2, $3, 'user', 'active')
			RETURNING id`, tc.tid, tc.ident, tc.email).Scan(tc.out); err != nil {
			t.Fatal(err)
		}
	}

	// Seed organizations, town records (created by secondary), vessels, and a mooring.
	var org1ID, org2ID, otrA1, otrA2, otrB1, vtA, vessel1, vessel2, mooringA uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, entity_kind, created_by_identity_id)
		VALUES ('Harbor Org One LLC', 'harbor org one llc', 'MA', 'llc', $1) RETURNING id`, s.IdentityID).Scan(&org1ID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO organizations (legal_name, normalized_name, state, entity_kind)
		VALUES ('Harbor Org Two LLC', 'harbor org two llc', 'MA', 'llc') RETURNING id`).Scan(&org2ID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, created_by_identity_id, created_by_user_id)
		VALUES ($1, $2, $3, $4) RETURNING id`, f.tenantA, org1ID, s.IdentityID, sUserA).Scan(&otrA1); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id)
		VALUES ($1, $2) RETURNING id`, f.tenantA, org2ID).Scan(&otrA2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO organization_town_records (tenant_id, organization_id, created_by_identity_id, created_by_user_id)
		VALUES ($1, $2, $3, $4) RETURNING id`, f.tenantB, org1ID, s.IdentityID, sUserB).Scan(&otrB1); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
		VALUES ($1, 'Sailboat', 'sailboat', 1, true, true, 'always', 'optional') RETURNING id`, f.tenantA).Scan(&vtA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'S/V Solo', 26) RETURNING id`, f.tenantA, s.IdentityID, vtA).Scan(&vessel1); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO vessels (origin_tenant_id, identity_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft)
		VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'S/V Shared', 30) RETURNING id`, f.tenantA, p.IdentityID, vtA).Scan(&vessel2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id) VALUES ($1, $2), ($1, $3)`, f.tenantA, vessel1, vessel2); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, label, geom) VALUES ($1, 'M-MERGE', ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326)) RETURNING id`,
		f.tenantA).Scan(&mooringA); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2025, 8, 1, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC)

	// Seed every relationship merge scenario in town A and town B:
	// 1. Direct P <-> S links (must collapse without self-link violation).
	// 2. Solo S -> vessel1 (must move to P intact).
	// 3. Adjacent non-overlapping S -> otrA1 [t0, t1) and P -> otrA1 [t1, NULL) (both kept on P).
	// 4. Duplicate active S -> vessel2 [t1, NULL) with context='captain' and P -> vessel2 [t2, NULL) (coalesced to [t1, NULL) inheriting context).
	// 5. Overlapping ended P -> mooringA [t0, t2) and active S -> mooringA [t1, NULL) (coalesced to active [t0, NULL)).
	// 6. Overlapping ended P -> otrA2 [t0, t2) and S -> otrA2 [t1, t3) (coalesced to ended [t0, t3)).
	// 7. Incoming links: C -> S [t0, NULL) and C -> P [t1, NULL) (coalesced on object_id=P); D -> S [t1, NULL) (moved to object_id=P).
	// 8. Town B relationship on sUserB recorded by secondaryIdentity (stays on sUserB, actor identity moves to primary).
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO relationships (
			tenant_id, subject_kind, subject_id, object_kind, object_id, role, context_kind, notes,
			start_at, end_at, recorded_by_identity_id, recorded_by_user_id, ended_by_identity_id, ended_by_user_id, ended_recorded_at
		) VALUES
			($1, 'person', $2, 'person', $3, 'associate', 'emergency', 'P to S', $11, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $3, 'person', $2, 'associate', 'household', 'S to P', $11, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $3, 'vessel', $6, 'manager', 'captain', 'Solo vessel', $11, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $3, 'organization', $4, 'associate', '', 'Prior term', $11, $12, $15, $3, $15, $3, now()),
			($1, 'person', $2, 'organization', $4, 'associate', '', 'Current term', $12, NULL, NULL, NULL, NULL, NULL, NULL),
			($1, 'person', $3, 'vessel', $7, 'manager', 'captain', 'Earlier active', $12, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $2, 'vessel', $7, 'manager', '', '', $13, NULL, NULL, NULL, NULL, NULL, NULL),
			($1, 'person', $2, 'mooring', $8, 'associate', '', 'Old mooring', $11, $13, NULL, NULL, NULL, NULL, now()),
			($1, 'person', $3, 'mooring', $8, 'associate', 'servicer', 'Active mooring', $12, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $2, 'organization', $5, 'manager', '', 'Ended P', $11, $13, NULL, NULL, NULL, NULL, now()),
			($1, 'person', $3, 'organization', $5, 'manager', '', 'Ended S', $12, $14, $15, $3, $15, $3, now()),
			($1, 'person', $9, 'person', $3, 'associate', 'emergency', 'C for S', $11, NULL, $15, $3, NULL, NULL, NULL),
			($1, 'person', $9, 'person', $2, 'associate', '', '', $12, NULL, NULL, NULL, NULL, NULL, NULL),
			($1, 'person', $10, 'person', $3, 'associate', 'household', 'D for S', $12, NULL, $15, $3, NULL, NULL, NULL)`,
		f.tenantA, pUserA, sUserA, otrA1, otrA2, vessel1, vessel2, mooringA, cUserA, dUserA, t0, t1, t2, t3, s.IdentityID,
	); err != nil {
		t.Fatalf("seed town A relationships: %v", err)
	}
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO relationships (tenant_id, subject_kind, subject_id, object_kind, object_id, role, start_at, recorded_by_identity_id, recorded_by_user_id)
		VALUES ($1, 'person', $2, 'organization', $3, 'manager', $4, $5, $2)`,
		f.tenantB, sUserB, otrB1, t0, s.IdentityID); err != nil {
		t.Fatalf("seed town B relationship: %v", err)
	}

	// Execute self-service merge: S -> P.
	st, err := f.svc.StartMerge(ctx, p.IdentityID, &f.tenantA, "secondary-rel@x.test", "email")
	if err != nil {
		t.Fatalf("StartMerge: %v", err)
	}
	ver, err := f.svc.VerifyMerge(ctx, p.IdentityID, st.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatalf("VerifyMerge: %v", err)
	}
	if _, err := f.svc.ExecuteMerge(ctx, p.IdentityID, ver.MergeToken, nil); err != nil {
		t.Fatalf("ExecuteMerge with relationships failed: %v", err)
	}

	// Verify town A relationships under harbor_app.
	if err := f.store.WithTenantTx(ctx, f.tenantA, func(q *gen.Queries) error {
		// Zero references to deleted sUserA remain anywhere.
		var dangling int
		if err := f.superPool.QueryRow(ctx, `
			SELECT count(*) FROM relationships
			WHERE tenant_id = $1
			  AND (subject_id = $2 OR object_id = $2 OR recorded_by_user_id = $2 OR ended_by_user_id = $2)`,
			f.tenantA, sUserA).Scan(&dangling); err != nil || dangling != 0 {
			t.Fatalf("dangling secondary user refs in relationships: count=%d err=%v", dangling, err)
		}

		// Solo vessel1 moved to P.
		v1Rows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "vessel", ObjectID: vessel1, Status: "all",
		})
		if err != nil || len(v1Rows) != 1 || v1Rows[0].SubjectID != pUserA || !v1Rows[0].RecordedByUserID.Valid || uuid.UUID(v1Rows[0].RecordedByUserID.Bytes) != pUserA {
			t.Fatalf("vessel1 link: %+v err=%v", v1Rows, err)
		}

		// Adjacent otrA1 intervals both kept on P (no collapse of non-overlapping history).
		o1Rows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "organization", ObjectID: otrA1, Status: "all",
		})
		if err != nil || len(o1Rows) != 2 || o1Rows[0].SubjectID != pUserA || o1Rows[1].SubjectID != pUserA {
			t.Fatalf("otrA1 adjacent links: %+v err=%v", o1Rows, err)
		}

		// Duplicate active vessel2 coalesced to single active [t1, NULL) inheriting context='captain'.
		v2Rows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "vessel", ObjectID: vessel2, Status: "all",
		})
		if err != nil || len(v2Rows) != 1 || v2Rows[0].SubjectID != pUserA || v2Rows[0].EndAt.Valid || !v2Rows[0].StartAt.Time.Equal(t1) || v2Rows[0].ContextKind != "captain" {
			t.Fatalf("vessel2 coalesced active: %+v err=%v", v2Rows, err)
		}

		// Overlapping ended + active mooringA coalesced to single active [t0, NULL) with cleared ended_recorded_at.
		mRows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "mooring", ObjectID: mooringA, Status: "all",
		})
		if err != nil || len(mRows) != 1 || mRows[0].SubjectID != pUserA || mRows[0].EndAt.Valid || mRows[0].EndedRecordedAt.Valid || !mRows[0].StartAt.Time.Equal(t0) {
			t.Fatalf("mooringA coalesced active: %+v err=%v", mRows, err)
		}

		// Overlapping ended otrA2 coalesced to single ended [t0, t3) with actor user remapped to P.
		o2Rows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "organization", ObjectID: otrA2, Status: "all",
		})
		if err != nil || len(o2Rows) != 1 || !o2Rows[0].StartAt.Time.Equal(t0) || !o2Rows[0].EndAt.Valid || !o2Rows[0].EndAt.Time.Equal(t3) || !o2Rows[0].EndedByUserID.Valid || uuid.UUID(o2Rows[0].EndedByUserID.Bytes) != pUserA {
			t.Fatalf("otrA2 coalesced ended: %+v err=%v", o2Rows, err)
		}

		// Incoming person links (object_id=P): C coalesced to [t0, NULL) with emergency context, D moved to P.
		inRows, err := q.ListRelationshipsByObject(ctx, gen.ListRelationshipsByObjectParams{
			ObjectKind: "person", ObjectID: pUserA, Status: "all",
		})
		if err != nil || len(inRows) != 2 {
			t.Fatalf("incoming person links: len=%d rows=%+v err=%v", len(inRows), inRows, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("town A post-merge check: %v", err)
	}

	// Verify town B relationship & organization provenance transferred to primaryIdentity.
	var orgCreator uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT created_by_identity_id FROM organizations WHERE id = $1`, org1ID).Scan(&orgCreator); err != nil || orgCreator != p.IdentityID {
		t.Fatalf("organizations.created_by_identity_id = %s (err=%v), want %s", orgCreator, err, p.IdentityID)
	}
	var otrACreatorUser, otrACreatorIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT created_by_user_id, created_by_identity_id FROM organization_town_records WHERE id = $1`, otrA1).Scan(&otrACreatorUser, &otrACreatorIdent); err != nil || otrACreatorUser != pUserA || otrACreatorIdent != p.IdentityID {
		t.Fatalf("otrA1 creator = (%s, %s) err=%v, want (%s, %s)", otrACreatorUser, otrACreatorIdent, err, pUserA, p.IdentityID)
	}
	var relBActorIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_identity_id FROM relationships WHERE tenant_id = $1 AND subject_id = $2`, f.tenantB, sUserB).Scan(&relBActorIdent); err != nil || relBActorIdent != p.IdentityID {
		t.Fatalf("town B relationship recorded_by_identity_id = %s (err=%v), want %s", relBActorIdent, err, p.IdentityID)
	}
}


func TestMerge_MooringPhotoDraftsAndOverlappingIdempotency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	pIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "mprimary@x.test", "correcthorse1", "Same Name")
	if err != nil {
		t.Fatal(err)
	}
	sIdent, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "msecondary@x.test", "correcthorse1", "Same Name")
	if err != nil {
		t.Fatal(err)
	}

	var pUserID, sUserID uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'mprimary@x.test', 'user', 'active') RETURNING id`, f.tenantA, pIdent.IdentityID).Scan(&pUserID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'msecondary@x.test', 'user', 'active') RETURNING id`, f.tenantA, sIdent.IdentityID).Scan(&sUserID); err != nil {
		t.Fatal(err)
	}

	var mooringID, pThreadID, sThreadID, pMsgID, sCollideMsgID, sKeepMsgID, photoID uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, label, geom, status, owner_user_id)
		VALUES ($1, 'M-MERGE', ST_SetSRID(ST_MakePoint(-70.16, 42.03), 4326), 'assigned', $2)
		RETURNING id`, f.tenantA, pUserID).Scan(&mooringID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id)
		VALUES ($1, $2, $3) RETURNING id`, f.tenantA, mooringID, pUserID).Scan(&pThreadID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id)
		VALUES ($1, $2, $3) RETURNING id`, f.tenantA, mooringID, sUserID).Scan(&sThreadID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, author_name, body, idempotency_key)
		VALUES ($1, $2, 'holder', $3, $4, 'Same Name', 'Primary msg', 'shared-key')
		RETURNING id`, f.tenantA, pThreadID, pUserID, pIdent.IdentityID).Scan(&pMsgID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, author_name, body, idempotency_key)
		VALUES ($1, $2, 'holder', $3, $4, 'Same Name', 'Secondary colliding msg', 'shared-key')
		RETURNING id`, f.tenantA, sThreadID, sUserID, sIdent.IdentityID).Scan(&sCollideMsgID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_messages (tenant_id, thread_id, author_role, author_user_id, author_identity_id, author_name, body, idempotency_key)
		VALUES ($1, $2, 'holder', $3, $4, 'Same Name', 'Secondary unique msg', 'unique-sec-key')
		RETURNING id`, f.tenantA, sThreadID, sUserID, sIdent.IdentityID).Scan(&sKeepMsgID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_photos (tenant_id, mooring_id, kind, uploader_identity_id, uploader_user_id, storage_key, thumb_storage_key, content_type, size_bytes, width, height)
		VALUES ($1, $2, 'message', $3, $4, 'mooring-photo-drafts/a/msg-photo', 'mooring-photo-drafts/a/msg-photo.thumb.jpg', 'image/jpeg', 120, 16, 16)
		RETURNING id`, f.tenantA, mooringID, sIdent.IdentityID, sUserID).Scan(&photoID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position)
		VALUES ($1, $2, $3, 0)`, f.tenantA, sCollideMsgID, photoID); err != nil {
		t.Fatal(err)
	}
	draftID := uuid.New()
	draftKey := "mooring-photo-drafts/" + f.tenantA.String() + "/" + sIdent.IdentityID.String() + "/" + draftID.String() + "/obj1"
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO mooring_photo_drafts (
			id, tenant_id, mooring_id, uploader_identity_id, uploader_user_id, source,
			storage_key, thumb_storage_key, content_hash, content_type, size_bytes, width, height, ready_at
		)
		VALUES ($1, $2, $3, $4, $5, 'holder', $6, $7, $8, 'image/jpeg', 120, 16, 16, now())`,
		draftID, f.tenantA, mooringID, sIdent.IdentityID, sUserID,
		draftKey, draftKey+".thumb.jpg", strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	st, err := f.svc.StartMerge(ctx, pIdent.IdentityID, &f.tenantA, "msecondary@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	ver, err := f.svc.VerifyMerge(ctx, pIdent.IdentityID, st.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExecuteMerge(ctx, pIdent.IdentityID, ver.MergeToken, nil); err != nil {
		t.Fatalf("execute merge with mooring photo drafts and colliding idempotency key: %v", err)
	}

	// Verify mooring_photo_drafts reassigned both uploader_identity_id and uploader_user_id.
	var gotDraftIdent, gotDraftUser uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT uploader_identity_id, uploader_user_id FROM mooring_photo_drafts WHERE id = $1`, draftID).Scan(&gotDraftIdent, &gotDraftUser); err != nil {
		t.Fatalf("read merged mooring_photo_draft: %v", err)
	}
	if gotDraftIdent != pIdent.IdentityID || gotDraftUser != pUserID {
		t.Fatalf("mooring_photo_drafts not reassigned: ident=%v want=%v user=%v want=%v", gotDraftIdent, pIdent.IdentityID, gotDraftUser, pUserID)
	}

	// Verify all 3 messages live on primary thread, colliding key cleared, non-colliding key kept, and photo link intact.
	var msgCount, linkedPhotos int
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_messages WHERE thread_id = $1`, pThreadID).Scan(&msgCount); err != nil || msgCount != 3 {
		t.Fatalf("expected 3 messages in primary thread, got %d err=%v", msgCount, err)
	}
	var pKey, sCollideKey, sKeepKey *string
	if err := f.superPool.QueryRow(ctx, `SELECT idempotency_key FROM mooring_messages WHERE id = $1`, pMsgID).Scan(&pKey); err != nil || pKey == nil || *pKey != "shared-key" {
		t.Fatalf("primary message key mismatch: %v err=%v", pKey, err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT idempotency_key FROM mooring_messages WHERE id = $1`, sCollideMsgID).Scan(&sCollideKey); err != nil || sCollideKey != nil {
		t.Fatalf("colliding secondary key should be NULL, got %v err=%v", sCollideKey, err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT idempotency_key FROM mooring_messages WHERE id = $1`, sKeepMsgID).Scan(&sKeepKey); err != nil || sKeepKey == nil || *sKeepKey != "unique-sec-key" {
		t.Fatalf("non-colliding secondary key should remain intact, got %v err=%v", sKeepKey, err)
	}
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM mooring_message_photos WHERE message_id = $1 AND photo_id = $2`, sCollideMsgID, photoID).Scan(&linkedPhotos); err != nil || linkedPhotos != 1 {
		t.Fatalf("mooring_message_photos link lost on merge: count=%d err=%v", linkedPhotos, err)
	}
}


func TestMerge_PreservesMooringTackleHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newMergeFixture(t)

	primary, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "tackle-primary@x.test", "correcthorse1", "Primary Owner")
	if err != nil {
		t.Fatal(err)
	}
	secondary, err := f.svc.Register(ctx, &f.tenantA, "http://harbor.app/ptown", "tackle-secondary@x.test", "correcthorse1", "Secondary Owner")
	if err != nil {
		t.Fatal(err)
	}
	primaryUserA, err := f.svc.GetOrCreateMembership(ctx, f.tenantA, "tackle-primary@x.test", "Primary Owner")
	if err != nil {
		t.Fatal(err)
	}
	secondaryUserA, err := f.svc.GetOrCreateMembership(ctx, f.tenantA, "tackle-secondary@x.test", "Secondary Owner")
	if err != nil {
		t.Fatal(err)
	}
	// Give secondary a membership in tenantB too (Case A: primary is not in tenantB).
	var secUserB uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'tackle-secondary@x.test', 'user', 'active')
		RETURNING id`, f.tenantB, secondary.IdentityID).Scan(&secUserB); err != nil {
		t.Fatal(err)
	}

	var mooringA, mooringB uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-T1')
		RETURNING id`, f.tenantA).Scan(&mooringA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.20, 42.06), 4326), 'available', 'set_in_service', 'M-T2')
		RETURNING id`, f.tenantB).Scan(&mooringB); err != nil {
		t.Fatal(err)
	}

	// Seed tackle items, revisions, placements, and ownerships referencing secondary user and identity in tenantA,
	// plus actor identity refs in tenantB.
	var itemA, revA, placementA, ownershipA, itemB, placementB uuid.UUID
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_items (tenant_id, anchor_type, anchor_weight, anchor_weight_unit, recorded_by_user_id, recorded_by_identity_id)
		VALUES ($1, 'Mushroom', 400, 'lb', $2, $3)
		RETURNING id`, f.tenantA, secondaryUserA, secondary.IdentityID).Scan(&itemA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_revisions (tenant_id, tackle_item_id, version, anchor_type, recorded_by_user_id, recorded_by_identity_id)
		VALUES ($1, $2, 1, 'Mushroom', $3, $4)
		RETURNING id`, f.tenantA, itemA, secondaryUserA, secondary.IdentityID).Scan(&revA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_placements (
			tenant_id, tackle_item_id, mooring_id, ended_recorded_at, end_reason,
			recorded_by_user_id, recorded_by_identity_id, ended_by_user_id, ended_by_identity_id
		)
		VALUES ($1, $2, $3, now(), 'removed', $4, $5, $4, $5)
		RETURNING id`, f.tenantA, itemA, mooringA, secondaryUserA, secondary.IdentityID).Scan(&placementA); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_ownerships (
			tenant_id, tackle_item_id, owner_kind, owner_user_id,
			ended_recorded_at, end_reason,
			recorded_by_user_id, recorded_by_identity_id, ended_by_user_id, ended_by_identity_id
		)
		VALUES ($1, $2, 'person', $3, now(), 'sold', $3, $4, $3, $4)
		RETURNING id`, f.tenantA, itemA, secondaryUserA, secondary.IdentityID).Scan(&ownershipA); err != nil {
		t.Fatal(err)
	}
	if _, err := f.superPool.Exec(ctx, `
		INSERT INTO mooring_tackle_ownerships (
			tenant_id, tackle_item_id, owner_kind, owner_user_id,
			recorded_by_user_id, recorded_by_identity_id
		)
		VALUES ($1, $2, 'person', $3, $3, $4)`, f.tenantA, itemA, secondaryUserA, secondary.IdentityID); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_items (tenant_id, recorded_by_user_id, recorded_by_identity_id)
		VALUES ($1, $2, $3)
		RETURNING id`, f.tenantB, secUserB, secondary.IdentityID).Scan(&itemB); err != nil {
		t.Fatal(err)
	}
	if err := f.superPool.QueryRow(ctx, `
		INSERT INTO mooring_tackle_placements (tenant_id, tackle_item_id, mooring_id, recorded_by_user_id, recorded_by_identity_id)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`, f.tenantB, itemB, mooringB, secUserB, secondary.IdentityID).Scan(&placementB); err != nil {
		t.Fatal(err)
	}

	// Execute account merge: primary absorbs secondary.
	st, err := f.svc.StartMerge(ctx, primary.IdentityID, &f.tenantA, "tackle-secondary@x.test", "email")
	if err != nil {
		t.Fatalf("StartMerge: %v", err)
	}
	ver, err := f.svc.VerifyMerge(ctx, primary.IdentityID, st.ChallengeToken, extractMergeCode(f.mailer.last().TextBody))
	if err != nil {
		t.Fatalf("VerifyMerge: %v", err)
	}
	if _, err := f.svc.ExecuteMerge(ctx, primary.IdentityID, ver.MergeToken, map[string]string{"full_name": "primary"}); err != nil {
		t.Fatalf("ExecuteMerge: %v", err)
	}

	// Verify secondaryUserA was deleted cleanly without violating ON DELETE NO ACTION.
	var secRemaining int
	if err := f.superPool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = $1`, secondaryUserA).Scan(&secRemaining); err != nil {
		t.Fatal(err)
	}
	if secRemaining != 0 {
		t.Fatalf("expected secondaryUserA to be deleted, found %d", secRemaining)
	}

	// Verify all tenantA user and identity FKs moved to primary, and both ownership intervals survived.
	var itemRecUser, itemRecIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_user_id, recorded_by_identity_id FROM mooring_tackle_items WHERE id = $1`, itemA).Scan(&itemRecUser, &itemRecIdent); err != nil {
		t.Fatal(err)
	}
	if itemRecUser != primaryUserA || itemRecIdent != primary.IdentityID {
		t.Fatalf("itemA actors = (%s, %s), want (%s, %s)", itemRecUser, itemRecIdent, primaryUserA, primary.IdentityID)
	}

	var revRecUser, revRecIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_user_id, recorded_by_identity_id FROM mooring_tackle_revisions WHERE id = $1`, revA).Scan(&revRecUser, &revRecIdent); err != nil {
		t.Fatal(err)
	}
	if revRecUser != primaryUserA || revRecIdent != primary.IdentityID {
		t.Fatalf("revA actors = (%s, %s), want (%s, %s)", revRecUser, revRecIdent, primaryUserA, primary.IdentityID)
	}

	var plRecU, plEndU, plRecI, plEndI uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_user_id, ended_by_user_id, recorded_by_identity_id, ended_by_identity_id FROM mooring_tackle_placements WHERE id = $1`, placementA).Scan(&plRecU, &plEndU, &plRecI, &plEndI); err != nil {
		t.Fatal(err)
	}
	if plRecU != primaryUserA || plEndU != primaryUserA || plRecI != primary.IdentityID || plEndI != primary.IdentityID {
		t.Fatalf("placementA actors mismatch: %s %s %s %s", plRecU, plEndU, plRecI, plEndI)
	}

	var ownCount int
	if err := f.superPool.QueryRow(ctx, `
		SELECT count(*) FROM mooring_tackle_ownerships
		WHERE tackle_item_id = $1 AND owner_user_id = $2 AND recorded_by_user_id = $2 AND recorded_by_identity_id = $3`,
		itemA, primaryUserA, primary.IdentityID).Scan(&ownCount); err != nil {
		t.Fatal(err)
	}
	if ownCount != 2 {
		t.Fatalf("expected both ownership intervals reassigned to primary user/identity, got %d", ownCount)
	}
	var endedOwnU, endedOwnI uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT ended_by_user_id, ended_by_identity_id FROM mooring_tackle_ownerships WHERE id = $1`, ownershipA).Scan(&endedOwnU, &endedOwnI); err != nil {
		t.Fatal(err)
	}
	if endedOwnU != primaryUserA || endedOwnI != primary.IdentityID {
		t.Fatalf("ownershipA ended actors = (%s, %s), want (%s, %s)", endedOwnU, endedOwnI, primaryUserA, primary.IdentityID)
	}

	// Verify tenantB identity refs also moved to primaryIdentity while preserving secUserB.
	var itemBUser, itemBIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_user_id, recorded_by_identity_id FROM mooring_tackle_items WHERE id = $1`, itemB).Scan(&itemBUser, &itemBIdent); err != nil {
		t.Fatal(err)
	}
	if itemBUser != secUserB || itemBIdent != primary.IdentityID {
		t.Fatalf("itemB actors = (%s, %s), want (%s, %s)", itemBUser, itemBIdent, secUserB, primary.IdentityID)
	}
	var plBUser, plBIdent uuid.UUID
	if err := f.superPool.QueryRow(ctx, `SELECT recorded_by_user_id, recorded_by_identity_id FROM mooring_tackle_placements WHERE id = $1`, placementB).Scan(&plBUser, &plBIdent); err != nil {
		t.Fatal(err)
	}
	if plBUser != secUserB || plBIdent != primary.IdentityID {
		t.Fatalf("placementB actors = (%s, %s), want (%s, %s)", plBUser, plBIdent, secUserB, primary.IdentityID)
	}
}
