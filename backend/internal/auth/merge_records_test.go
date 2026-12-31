package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// mergedPeople is a signed-in person and the second account that the person merges. Both have a
// record in tenant A. Only the second account has one in tenant B.
type mergedPeople struct {
	*mergeFixture
	primary, secondary           uuid.UUID // identities
	primaryUserA, secondaryUserA uuid.UUID
	secondaryUserB               uuid.UUID
}

func newMergedPeople(t *testing.T) *mergedPeople {
	t.Helper()
	ctx := t.Context()
	p := &mergedPeople{mergeFixture: newMergeFixture(t)}
	for _, a := range []struct {
		email, name    string
		identity, user *uuid.UUID
	}{
		{"first@x.test", "Ash Lee", &p.primary, &p.primaryUserA},
		{"second@x.test", "A. Lee", &p.secondary, &p.secondaryUserA},
	} {
		account, err := p.svc.Register(ctx, &p.tenantA, "http://harbor.app/ptown", a.email, "correcthorse1", a.name)
		if err != nil {
			t.Fatal(err)
		}
		*a.identity = account.IdentityID
		if *a.user, err = p.svc.GetOrCreateMembership(ctx, p.tenantA, a.email, a.name); err != nil {
			t.Fatal(err)
		}
	}
	p.secondaryUserB = p.insert(t, `INSERT INTO users (tenant_id, identity_id, email, role, status)
		VALUES ($1, $2, 'second@x.test', 'user', 'active') RETURNING id`, p.tenantB, p.secondary)
	return p
}

func (p *mergedPeople) insert(t *testing.T, sql string, args ...any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := p.superPool.QueryRow(t.Context(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
	return id
}

func (p *mergedPeople) merge(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	start, err := p.svc.StartMerge(ctx, p.primary, &p.tenantA, "second@x.test", "email")
	if err != nil {
		t.Fatal(err)
	}
	verified, err := p.svc.VerifyMerge(ctx, p.primary, start.ChallengeToken, extractMergeCode(p.mailer.last().TextBody))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.svc.ExecuteMerge(ctx, p.primary, verified.MergeToken, map[string]string{"full_name": "primary"}); err != nil {
		t.Fatalf("merge: %v", err)
	}
}

// The deletion of the second account removes or blanks each link that the merge does not move.
func TestMerge_KeepsWhoHeldAndRecordedEachRecord(t *testing.T) {
	t.Parallel()
	p := newMergedPeople(t)

	type link struct {
		table, column string
		id            uuid.UUID
		want          uuid.UUID
	}
	var links []link
	for _, town := range []struct {
		tenant, before, after uuid.UUID
	}{
		{p.tenantA, p.secondaryUserA, p.primaryUserA},
		{p.tenantB, p.secondaryUserB, p.secondaryUserB},
	} {
		// check expects each "<prefix>_user_id" and "<prefix>_identity_id" on the surviving person.
		check := func(table string, id uuid.UUID, prefixes ...string) {
			for _, prefix := range prefixes {
				links = append(links,
					link{table, prefix + "_user_id", id, town.after},
					link{table, prefix + "_identity_id", id, p.primary})
			}
		}

		mooring := p.insert(t, `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
			VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-1') RETURNING id`, town.tenant)
		for _, ended := range []string{"NULL, NULL, NULL, NULL", "now() - interval '1 year', 'released', $3, $4"} {
			tenure := p.insert(t, `INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, recorded_by_user_id,
				recorded_by_identity_id, ended_recorded_at, end_reason, ended_by_user_id, ended_by_identity_id)
				VALUES ($1, $2, $3, $3, $4, `+ended+`) RETURNING id`, town.tenant, mooring, town.before, p.secondary)
			links = append(links, link{"mooring_tenure_history", "holder_user_id", tenure, town.after})
			check("mooring_tenure_history", tenure, "recorded_by")
			if !strings.HasPrefix(ended, "NULL") {
				check("mooring_tenure_history", tenure, "ended_by")
			}
		}

		entry := p.insert(t, `INSERT INTO log_entries (tenant_id, author_user_id, author_identity_id, author_name, note)
			VALUES ($1, $2, $3, 'A. Lee', 'Checked the float.') RETURNING id`, town.tenant, town.before, p.secondary)
		check("log_entries", entry, "author")
		check("attachments", p.insert(t, `INSERT INTO attachments (tenant_id, entity_type, entity_id, storage_key, content_type, size_bytes,
			collected_by_user_id, collected_by_identity_id, collected_by_name)
			VALUES ($1, 'log_entry', $2, 'a/photo.jpg', 'image/jpeg', 10, $3, $4, 'A. Lee') RETURNING id`, town.tenant, entry, town.before, p.secondary), "collected_by")

		incident := p.insert(t, `INSERT INTO incidents (tenant_id, incident_number, title, created_by_user_id, created_by_identity_id,
			responsible_user_id, responsible_identity_id, responsible_name)
			VALUES ($1, 'INC-2026-001', 'Loose float', $2, $3, $2, $3, 'A. Lee') RETURNING id`, town.tenant, town.before, p.secondary)
		check("incidents", incident, "created_by", "responsible")
		check("incident_entries", p.insert(t, `INSERT INTO incident_entries (tenant_id, incident_id, log_entry_id, added_by_user_id, added_by_identity_id)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, town.tenant, incident, entry, town.before, p.secondary), "added_by")
		check("evidence_custody_transfers", p.insert(t, `INSERT INTO evidence_custody_transfers (tenant_id, incident_id, item_label, from_custodian,
			to_custodian, recorded_by_user_id, recorded_by_identity_id)
			VALUES ($1, $2, 'Float', 'A. Lee', 'Evidence room', $3, $4) RETURNING id`, town.tenant, incident, town.before, p.secondary), "recorded_by")

		// The second account filed this report, and approved and stopped its share.
		report := p.insert(t, `INSERT INTO incident_reports (tenant_id, incident_id, version_number, report_kind, title, incident_number, incident_type,
			status_at_filing, occurred_at, narrative, filed_by_user_id, filed_by_identity_id, filed_by_name)
			VALUES ($1, $2, 1, 'initial', 'Loose float', 'INC-2026-001', 'other', 'filed', now(), 'The float came loose.', $3, $4, 'A. Lee') RETURNING id`, town.tenant, incident, town.before, p.secondary)
		check("incident_reports", report, "filed_by")
		recipient := p.insert(t, `INSERT INTO tenants (slug, name) VALUES ($1, 'Neighbor') RETURNING id`, "n-"+town.tenant.String()[:8])
		check("incident_report_shares", p.insert(t, `INSERT INTO incident_report_shares (tenant_id, incident_id, report_id, recipient_tenant_id, status,
			approved_by_user_id, approved_by_identity_id, revoked_at, revoked_by_user_id, revoked_by_identity_id)
			VALUES ($1, $2, $3, $4, 'revoked', $5, $6, now(), $5, $6) RETURNING id`, town.tenant, incident, report, recipient, town.before, p.secondary), "approved_by", "revoked_by")

		account := p.insert(t, `INSERT INTO gl_codes (tenant_id, code) VALUES ($1, '4100') RETURNING id`, town.tenant)
		permitType := p.insert(t, `INSERT INTO permit_types (tenant_id, slug, name, price_cents, gl_code_id)
			VALUES ($1, 'mooring-test', 'Mooring', 0, $2) RETURNING id`, town.tenant, account)
		permit := p.insert(t, `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
			VALUES ($1, $2, $3, 'P-1', 'active') RETURNING id`, town.tenant, permitType, town.before)
		vesselType := p.insert(t, `INSERT INTO vessel_types (tenant_id, slug, name) VALUES ($1, 'test-type', 'Test type') RETURNING id`, town.tenant)
		vessel := p.insert(t, `INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, name, length_ft)
			VALUES ($1, $2, $3, 'Sea Breeze', 22) RETURNING id`, p.secondary, town.tenant, vesselType)
		check("permit_vessels", p.insert(t, `INSERT INTO permit_vessels (tenant_id, permit_id, vessel_id, status, requested_by_user_id,
			requested_by_identity_id, reviewed_by_user_id, reviewed_by_identity_id)
			VALUES ($1, $2, $3, 'approved', $4, $5, $4, $5) RETURNING id`, town.tenant, permit, vessel, town.before, p.secondary), "requested_by", "reviewed_by")
	}
	links = append(links, link{"platform_audit_log", "actor_admin_id", p.insert(t, `INSERT INTO platform_audit_log (actor_admin_id, actor_email, action)
		VALUES ($1, 'second@x.test', 'auth.account_merged') RETURNING id`, p.secondary), p.primary})

	p.merge(t)

	for _, l := range links {
		var got *uuid.UUID
		err := p.superPool.QueryRow(t.Context(), fmt.Sprintf(`SELECT %s FROM %s WHERE id = $1`, l.column, l.table), l.id).Scan(&got)
		switch {
		case err != nil:
			t.Errorf("%s.%s: %v", l.table, l.column, err)
		case got == nil:
			t.Errorf("%s.%s is empty after the merge", l.table, l.column)
		case *got != l.want:
			t.Errorf("%s.%s = %s, want %s", l.table, l.column, *got, l.want)
		}
	}
	// The name that staff saw on the day stays as it was.
	var names []string
	if err := p.superPool.QueryRow(t.Context(), `SELECT array_agg(DISTINCT author_name) FROM log_entries`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"A. Lee"}) {
		t.Errorf("author names after the merge: %q", names)
	}
}

// A Superuser can file a report in a town without a town record. Keep that link empty.
func TestMerge_FilerWithoutTownRecord(t *testing.T) {
	t.Parallel()
	p := newMergedPeople(t)
	town := p.insert(t, `INSERT INTO tenants (slug, name) VALUES ('neighbor', 'Neighbor') RETURNING id`)
	incident := p.insert(t, `INSERT INTO incidents (tenant_id, incident_number, title, status)
		VALUES ($1, 'INC-1', 'Loose float', 'filed') RETURNING id`, town)
	report := p.insert(t, `INSERT INTO incident_reports (tenant_id, incident_id, version_number, report_kind, title,
		incident_number, incident_type, status_at_filing, occurred_at, narrative, filed_by_identity_id, filed_by_name)
		VALUES ($1, $2, 1, 'initial', 'Loose float', 'INC-1', 'other', 'filed', now(), 'Loose float.', $3, 'A. Lee') RETURNING id`,
		town, incident, p.secondary)
	p.merge(t)

	var user *uuid.UUID
	var identity uuid.UUID
	if err := p.superPool.QueryRow(t.Context(), `SELECT filed_by_user_id, filed_by_identity_id FROM incident_reports WHERE id=$1`, report).Scan(&user, &identity); err != nil {
		t.Fatal(err)
	}
	if user != nil || identity != p.primary {
		t.Errorf("filer = %v, %v, want no town user and identity %s", user, identity, p.primary)
	}
}

// A linked name has no foreign key, so nothing in the database reports a link to a closed account.
func TestMerge_LinkedNamesOpenTheSurvivingPerson(t *testing.T) {
	t.Parallel()
	p := newMergedPeople(t)
	ctx := t.Context()
	other := uuid.New()
	if _, err := p.superPool.Exec(ctx, `INSERT INTO record_mentions (tenant_id, name, subject_kind, subject_id) VALUES
		($1, 'A. Lee', 'person', $2), ($1, 'Ash Lee', 'person', $2), ($1, 'Ash Lee', 'person', $3), ($1, 'Sea Breeze', 'vessel', $4)`,
		p.tenantA, p.secondaryUserA, p.primaryUserA, other); err != nil {
		t.Fatal(err)
	}
	incident := p.insert(t, `INSERT INTO incidents (tenant_id, incident_number, title, involved_people)
		VALUES ($1, 'INC-2026-001', 'Loose float', jsonb_build_array(
			jsonb_build_object('name', 'Sam Roe', 'role', 'Witness'),
			jsonb_build_object('userId', $2::uuid, 'name', 'A. Lee', 'role', 'Owner', 'phone', '555-0100'),
			jsonb_build_object('userId', $3::uuid, 'name', 'Pat Doe', 'role', 'Crew'))) RETURNING id`, p.tenantA, p.secondaryUserA, other)

	p.merge(t)

	rows, err := p.superPool.Query(ctx, `SELECT name || ' ' || subject_id FROM record_mentions ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var mentions []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		mentions = append(mentions, m)
	}
	want := []string{"A. Lee " + p.primaryUserA.String(), "Ash Lee " + p.primaryUserA.String(), "Sea Breeze " + other.String()}
	if !slices.Equal(mentions, want) {
		t.Errorf("linked names = %q, want %q", mentions, want)
	}

	var raw []byte
	if err := p.superPool.QueryRow(ctx, `SELECT involved_people FROM incidents WHERE id = $1`, incident).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var people []map[string]string
	if err := json.Unmarshal(raw, &people); err != nil {
		t.Fatal(err)
	}
	if len(people) != 3 || people[0]["name"] != "Sam Roe" || people[0]["userId"] != "" ||
		people[1]["userId"] != p.primaryUserA.String() || people[1]["name"] != "A. Lee" || people[1]["phone"] != "555-0100" ||
		people[2]["userId"] != other.String() {
		t.Errorf("people involved after the merge: %v", people)
	}
}

// personLinksThatEndWithTheAccount lists the links that the merge leaves on purpose.
var personLinksThatEndWithTheAccount = map[string]string{
	"email_change_tokens.identity_id":                 "an unused email change ends with the account",
	"identity_auth_tokens.identity_id":                "sign-in links end with the account (MergeDeleteIdentityAuthTokens)",
	"identity_email_codes.identity_id":                "sign-in codes end with the account",
	"identity_factor_attempts.identity_id":            "a merge refuses a second account with two-factor sign-in",
	"identity_factors.identity_id":                    "a merge refuses a second account with two-factor sign-in",
	"identity_recovery_codes.identity_id":             "a merge refuses a second account with two-factor sign-in",
	"identity_merge_challenges.primary_identity_id":   "a merge that the second account started ends with it",
	"identity_merge_challenges.secondary_identity_id": "a used or replaced merge code ends with the account",
	"identity_table_preferences.identity_id":          "the surviving account keeps its own table columns",
}

// The merge deletes the second account, and the database then deletes or blanks each link that the
// merge did not move. It reports no error, so a new column needs an update in merge.sql or a reason above.
func TestMerge_MovesEveryLinkToAPerson(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	schema, queries, merge := read("../db/schema.sql"), read("../../queries/merge.sql"), read("merge.go")

	// moved holds "table.column" for each link that a merge query writes. A query that only reads
	// a column, such as a count of permits, does not count.
	moved := map[string]bool{}
	update := regexp.MustCompile(`(?is)\bUPDATE\s+(\w+)(?:\s+\w+)?\s+SET\s+(.*?)(?:\sFROM\s|\sWHERE\s|;)`)
	assigned := regexp.MustCompile(`(\w+)\s*=\s*(?:\$2|CASE\b|sqlc\.arg\((?:primary|subject_id))`)
	insertSubject := regexp.MustCompile(`(?is)\bINSERT\s+INTO\s+(\w+)\s*\([^)]*\bsubject_id\b`)
	comment := regexp.MustCompile(`(?m)--.*$`)
	for _, q := range strings.Split(queries, "-- name: ")[1:] {
		name, body, _ := strings.Cut(q, " ")
		body = comment.ReplaceAllString(body, "")
		if !strings.Contains(merge, "."+name+"(") {
			if update.MatchString(body) || insertSubject.MatchString(body) {
				t.Errorf("merge.go does not call the query %s", name)
			}
			continue
		}
		for _, m := range insertSubject.FindAllStringSubmatch(body, -1) {
			moved[m[1]+".subject_id"] = true
		}
		for _, u := range update.FindAllStringSubmatch(body, -1) {
			for _, a := range assigned.FindAllStringSubmatch(u[2], -1) {
				moved[u[1]+"."+a[1]] = true
			}
		}
	}

	links := map[string]bool{}
	key := regexp.MustCompile(`(?m)^table (\w+) constraint \S+ FOREIGN KEY \(([^)]+)\) REFERENCES (?:users|identities)\(`)
	for _, m := range key.FindAllStringSubmatch(schema, -1) {
		for _, column := range strings.Split(m[2], ", ") {
			if column != "tenant_id" {
				links[m[1]+"."+column] = true
			}
		}
	}
	if len(links) < 100 {
		t.Fatalf("found only %d links to a person: did the format of schema.sql change?", len(links))
	}
	var missing []string
	for l := range links {
		if !moved[l] && personLinksThatEndWithTheAccount[l] == "" {
			missing = append(missing, l)
		}
	}
	// These columns hold a person or another record, so they have no foreign key. The merge assigns
	// subject_id, or it deletes the row and inserts it again with another one.
	for _, m := range regexp.MustCompile(`(?m)^table (\w+) column subject_id uuid`).FindAllStringSubmatch(schema, -1) {
		if !moved[m[1]+".subject_id"] {
			missing = append(missing, m[1]+".subject_id")
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Errorf("the merge loses %d links to a person:\n  %s", len(missing), strings.Join(missing, "\n  "))
	}
	for l := range personLinksThatEndWithTheAccount {
		if !links[l] {
			t.Errorf("personLinksThatEndWithTheAccount names %s, which is not in schema.sql", l)
		}
	}
}
