package applications_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
)

func adminEmailsFor(m *capMailer, to string) []auth.Email {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []auth.Email
	for _, e := range m.all {
		if e.To == to {
			out = append(out, e)
		}
	}
	return out
}

func TestAdminNotificationEmailsPostGIS(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	// Seed profile fields (built-in + custom + document), custom permit type fields (incl. document),
	// a vessel type, an applicant identity/account, and a linked vessel with registration + hull ID.
	var permitTypeID, fieldTextID, fieldBoolID, fieldDocID uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	must(f.superPool.QueryRow(ctx, `SELECT id FROM permit_types WHERE tenant_id = $1 AND spatial_mode = 'mooring' LIMIT 1`, f.tenant).Scan(&permitTypeID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, position)
		 VALUES ($1, $2, 'Dinghy storage', 'boolean', 'optional', 0) RETURNING id`,
		f.tenant, permitTypeID).Scan(&fieldBoolID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, position)
		 VALUES ($1, $2, 'Harbor preference', 'text', 'optional', 1) RETURNING id`,
		f.tenant, permitTypeID).Scan(&fieldTextID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO permit_type_fields (tenant_id, permit_type_id, label, field_type, requirement, position)
		 VALUES ($1, $2, 'Secret document', 'document', 'optional', 2) RETURNING id`,
		f.tenant, permitTypeID).Scan(&fieldDocID))

	_, err := f.superPool.Exec(ctx,
		`INSERT INTO profile_fields (tenant_id, field_key, label, field_type, requirement, position, built_in)
		 VALUES
		   ($1, 'full_name', 'Full name', 'text', 'optional', 0, true),
		   ($1, 'mailing_address', 'Mailing address', 'address', 'optional', 1, true),
		   ($1, 'phone', 'Phone', 'text', 'optional', 2, true),
		   ($1, 'residency', 'Residency', 'select', 'optional', 3, false),
		   ($1, 'license_doc', 'Driver license', 'document', 'optional', 4, false)`,
		f.tenant)
	must(err)

	var identID, userID, vesselTypeID, vesselID uuid.UUID
	must(f.superPool.QueryRow(ctx,
		`WITH i AS (
		   INSERT INTO identities (phone, display_name, status, profile_values)
		   VALUES ('+15085550188', 'Skipper & Crew <script>alert(1)</script>', 'active',
		           '{"mailing_address":{"street":"12 Harbor Way","city":"Provincetown","state":"MA","zip":"02657"},"residency":"Year-round","license_doc":"doc-secret-999"}'::jsonb)
		   RETURNING id
		 ), e AS (
		   INSERT INTO identity_emails (identity_id, email, is_primary)
		   SELECT id, 'skipper@app.test', true FROM i
		 )
		 SELECT id FROM i`).Scan(&identID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO users (tenant_id, identity_id, email, role, status)
		 VALUES ($1, $2, 'skipper@app.test', 'user', 'active') RETURNING id`,
		f.tenant, identID).Scan(&userID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active)
		 VALUES ($1, 'Sailboat', 'sailboat', 0, true, true) RETURNING id`,
		f.tenant).Scan(&vesselTypeID))
	must(f.superPool.QueryRow(ctx,
		`INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, field_values)
		 VALUES ($1, $2, $3, 'Sailboat', 'sailboat', 'Morning Star', 31.5, false,
		         '{"registration_number":"MA-7711-ZZ","hull_id":"HIN-4242"}'::jsonb)
		 RETURNING id`,
		identID, f.tenant, vesselTypeID).Scan(&vesselID))

	// Add a second tenant + admin to verify cross-tenant isolation in email notifications.
	var otherTenant uuid.UUID
	must(f.superPool.QueryRow(ctx, `INSERT INTO tenants (slug, name) VALUES ('other-town', 'Other Town') RETURNING id`).Scan(&otherTenant))
	_, err = f.superPool.Exec(ctx,
		`WITH i AS (INSERT INTO identities (status) VALUES ('active') RETURNING id),
		      e AS (INSERT INTO identity_emails (identity_id, email, is_primary) SELECT id, 'other-admin@app.test', true FROM i)
		 INSERT INTO users (tenant_id, identity_id, email, role, status) SELECT $1, id, 'other-admin@app.test', 'admin', 'active' FROM i`,
		otherTenant)
	must(err)

	const base = "http://harbor.app/app"
	p := pt(-70.178, 42.046)
	secretDocUUID := uuid.New().String()
	appID, _, err := f.svc.Submit(ctx, f.tenant, applications.SubmitInput{
		Kind:             applications.KindPoint,
		Point:            &p,
		PermitTypeID:     &permitTypeID,
		AuthedUserID:     &userID,
		AuthedIdentityID: &identID,
		VesselID:         &vesselID,
		Note:             "Arrival in May & need <script>x</script> inspection.",
		FieldValues: map[string]any{
			fieldBoolID.String(): true,
			fieldTextID.String(): "East Mooring Field",
			fieldDocID.String():  secretDocUUID,
		},
		Base: base,
	})
	must(err)

	// 1. Verify submission admin notification email.
	adminMails := adminEmailsFor(f.mailer, "admin@app.test")
	if len(adminMails) != 1 {
		t.Fatalf("expected 1 admin email on submit, got %d", len(adminMails))
	}
	subMail := adminMails[0]
	if got := adminEmailsFor(f.mailer, "other-admin@app.test"); len(got) != 0 {
		t.Fatalf("cross-tenant leak: other tenant admin got %d emails", len(got))
	}

	wantRecordURL := base + "/admin/permits/" + appID.String()
	for _, want := range []string{
		"Permit type: Mooring permit",
		"Application: 2026-0001",
		"Email: skipper@app.test",
		"Vessel: Morning Star · Sailboat · 31.5 ft",
		"State registration #: MA-7711-ZZ",
		"Hull ID: HIN-4242",
		"Dinghy storage: Yes",
		"Harbor preference: East Mooring Field",
		"Mailing address: 12 Harbor Way, Provincetown, MA, 02657",
		"Residency: Year-round",
		wantRecordURL,
	} {
		if !strings.Contains(subMail.TextBody, want) {
			t.Fatalf("submit admin email TextBody missing %q:\n%s", want, subMail.TextBody)
		}
		if !strings.Contains(subMail.HTMLBody, want) {
			t.Fatalf("submit admin email HTMLBody missing %q:\n%s", want, subMail.HTMLBody)
		}
	}
	if !strings.Contains(subMail.TextBody, "Phone: +15085550188") || !strings.Contains(subMail.HTMLBody, "Phone: &#43;15085550188") {
		t.Fatalf("submit admin email missing phone:\nHTML=%s\nTEXT=%s", subMail.HTMLBody, subMail.TextBody)
	}
	if strings.Contains(subMail.HTMLBody, "<script>") {
		t.Fatalf("submit admin email HTMLBody was not escaped:\n%s", subMail.HTMLBody)
	}
	if !strings.Contains(subMail.HTMLBody, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("submit admin email HTMLBody missing escaped applicant name:\n%s", subMail.HTMLBody)
	}
	if strings.Contains(subMail.HTMLBody, secretDocUUID) || strings.Contains(subMail.TextBody, secretDocUUID) ||
		strings.Contains(subMail.HTMLBody, "doc-secret-999") || strings.Contains(subMail.TextBody, "Secret document") {
		t.Fatalf("submit admin email must omit document field IDs:\nHTML=%s\nTEXT=%s", subMail.HTMLBody, subMail.TextBody)
	}

	// 2. HM requests info -> applicant replies with long multi-paragraph message -> verify notifyAdminsReplied.
	must(f.svc.RequestInfo(ctx, f.tenant, appID, f.adminID, "Please share boat details.", base))
	replyMsg := strings.Repeat("Updating mooring chain and pennant length. ", 10) + "\n\nAlso note <script>bad()</script> & extra line."
	_, err = f.svc.PostApplicantMessage(ctx, f.tenant, appID, userID, replyMsg)
	must(err)

	adminMails = adminEmailsFor(f.mailer, "admin@app.test")
	if len(adminMails) != 2 {
		t.Fatalf("expected 2 admin emails after reply, got %d", len(adminMails))
	}
	replyMail := adminMails[1]
	if !strings.HasPrefix(replyMail.Subject, "Applicant replied") {
		t.Fatalf("unexpected reply subject: %q", replyMail.Subject)
	}
	for _, want := range []string{
		strings.TrimSpace(strings.Repeat("Updating mooring chain and pennant length. ", 10)),
		"Email: skipper@app.test",
		"Vessel: Morning Star · Sailboat · 31.5 ft",
		"State registration #: MA-7711-ZZ",
		"Hull ID: HIN-4242",
		"Permit type: Mooring permit",
		"Application: 2026-0001",
		wantRecordURL,
	} {
		if !strings.Contains(replyMail.TextBody, want) {
			t.Fatalf("reply admin email TextBody missing %q:\n%s", want, replyMail.TextBody)
		}
		if !strings.Contains(replyMail.HTMLBody, want) {
			t.Fatalf("reply admin email HTMLBody missing %q:\n%s", want, replyMail.HTMLBody)
		}
	}
	if !strings.Contains(replyMail.TextBody, "Phone: +15085550188") || !strings.Contains(replyMail.HTMLBody, "Phone: &#43;15085550188") {
		t.Fatalf("reply admin email missing phone:\nHTML=%s\nTEXT=%s", replyMail.HTMLBody, replyMail.TextBody)
	}
	if strings.Contains(replyMail.HTMLBody, "<script>") || !strings.Contains(replyMail.HTMLBody, "&lt;script&gt;bad()&lt;/script&gt; &amp; extra line.") {
		t.Fatalf("reply admin email HTML escaping failed:\n%s", replyMail.HTMLBody)
	}

	// 3. Proactive applicant message -> verify notifyAdminsApplicantMessage.
	proactiveMsg := "First line of proactive message.\n\nSecond paragraph & <img src=x> check."
	_, err = f.svc.PostApplicantMessage(ctx, f.tenant, appID, userID, proactiveMsg)
	must(err)

	adminMails = adminEmailsFor(f.mailer, "admin@app.test")
	if len(adminMails) != 3 {
		t.Fatalf("expected 3 admin emails after proactive message, got %d", len(adminMails))
	}
	proMail := adminMails[2]
	if !strings.HasPrefix(proMail.Subject, "New message") {
		t.Fatalf("unexpected proactive subject: %q", proMail.Subject)
	}
	for _, want := range []string{
		"First line of proactive message.",
		"Email: skipper@app.test",
		"Vessel: Morning Star · Sailboat · 31.5 ft",
		"Permit type: Mooring permit",
		"Application: 2026-0001",
		wantRecordURL,
	} {
		if !strings.Contains(proMail.TextBody, want) || !strings.Contains(proMail.HTMLBody, want) {
			t.Fatalf("proactive admin email missing %q:\nHTML=%s\nTEXT=%s", want, proMail.HTMLBody, proMail.TextBody)
		}
	}
	if !strings.Contains(proMail.TextBody, "Phone: +15085550188") || !strings.Contains(proMail.HTMLBody, "Phone: &#43;15085550188") {
		t.Fatalf("proactive admin email missing phone:\nHTML=%s\nTEXT=%s", proMail.HTMLBody, proMail.TextBody)
	}
	if strings.Contains(proMail.HTMLBody, "<img src=x>") || !strings.Contains(proMail.HTMLBody, "Second paragraph &amp; &lt;img src=x&gt; check.") {
		t.Fatalf("proactive admin email HTML escaping failed:\n%s", proMail.HTMLBody)
	}
}
