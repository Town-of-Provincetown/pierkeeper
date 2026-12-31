package api_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/applications"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/billing"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/incidents"
)

// A staff member can save an incident after a person in it merges two accounts. The page sends the
// people that it read, and the server refuses a person that the municipality does not have.
func TestIncidentAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	const path = "/api/v1/admin/incidents"
	type incident struct {
		ID             string           `json:"id"`
		InvolvedPeople []map[string]any `json:"involvedPeople"`
	}
	var created incident
	decode(t, admin.post(path, obj("title", "Loose float", "involvedPeople", []any{
		obj("userId", secondary, "name", "Ash Lee", "role", "Owner"),
	})), &created)
	if created.ID == "" {
		t.Fatal("expected an incident")
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatal(err)
	}

	var read incident
	decode(t, admin.get(path+"/"+created.ID), &read)
	if len(read.InvolvedPeople) != 1 || read.InvolvedPeople[0]["userId"] != primary.String() || read.InvolvedPeople[0]["role"] != "Owner" {
		t.Errorf("people involved after the merge: %v, want %s", read.InvolvedPeople, primary)
	}
	admin.mustPatch("save the incident after the merge", path+"/"+created.ID, 200,
		obj("narrative", "The float came loose.", "involvedPeople", read.InvolvedPeople))
}

// The mooring page and the page of the person keep the past holder after the person merges two accounts.
func TestMooringHistoryAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	var mooring uuid.UUID
	if err := e.superPool.QueryRow(t.Context(), `INSERT INTO moorings (tenant_id, geom, status, physical_state, label)
		VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'set_in_service', 'M-900') RETURNING id`, e.tenantID).Scan(&mooring); err != nil {
		t.Fatal(err)
	}
	if _, err := e.superPool.Exec(t.Context(), `INSERT INTO mooring_tenure_history (tenant_id, mooring_id, holder_user_id, started_at, ended_at, ended_recorded_at, end_reason)
		VALUES ($1, $2, $3, now() - interval '3 years', now() - interval '1 year', now() - interval '1 year', 'released')`, e.tenantID, mooring, secondary); err != nil {
		t.Fatal(err)
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatal(err)
	}

	var history struct {
		History []struct {
			Holder struct {
				UserID string `json:"userId"`
			} `json:"holder"`
		} `json:"history"`
	}
	decode(t, admin.get("/api/v1/admin/moorings/"+mooring.String()+"/tenures"), &history)
	if len(history.History) != 1 || history.History[0].Holder.UserID != primary.String() {
		t.Errorf("past holders after the merge: %+v, want %s", history.History, primary)
	}
}

// A staff member who filed a report can merge a second account. The filed report keeps every fact,
// also the name that the staff member had on the day.
func TestFiledReportAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "admin")
	_, staff := createIncidentTestAdmin(t, e, "ptown", "Provincetown", "second@x.test", "A. Lee")
	var incident testIncidentDetail
	decode(t, staff.post("/api/v1/admin/incidents", obj("title", "Loose float", "narrative", "The float came loose.")), &incident)
	path := "/api/v1/admin/incidents/" + incident.ID
	staff.mustPost("file the report", path+"/reports", 201, obj())
	type filed struct {
		Reports []map[string]any `json:"reports"`
	}
	var before, after filed
	decode(t, staff.get(path), &before)
	// The staff member uses the full name now, so the two accounts agree on it.
	if _, err := e.superPool.Exec(t.Context(), `UPDATE identities SET display_name = 'Ash Lee' WHERE display_name = 'A. Lee'`); err != nil {
		t.Fatal(err)
	}

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatalf("merge the account that filed a report: %v", err)
	}

	decode(t, incidentAdmin(t, e).get(path), &after)
	if len(before.Reports) != 1 || len(after.Reports) != 1 {
		t.Fatalf("filed reports: %d before, %d after", len(before.Reports), len(after.Reports))
	}
	if got := after.Reports[0]["filedByUserId"]; got != primary.String() {
		t.Errorf("the report opens person %v, want %s", got, primary)
	}
	for _, r := range []map[string]any{before.Reports[0], after.Reports[0]} {
		delete(r, "filedByUserId")
		delete(r, "filedByIdentityId")
	}
	if before.Reports[0]["filedByName"] != "A. Lee" || !reflect.DeepEqual(before.Reports[0], after.Reports[0]) {
		t.Errorf("the filed report changed:\nbefore %v\nafter  %v", before.Reports[0], after.Reports[0])
	}
}

// A document that staff checked for the second account, such as a proof of residency, stays in the
// list of the surviving person, and staff can still open it.
func TestCheckedDocumentAfterAccountMerge(t *testing.T) {
	e := setupMapAPI(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	var doc struct {
		ID string `json:"id"`
	}
	decodeStatus(t, uploadTo(admin, "/api/v1/admin/users/"+secondary.String()+"/documents", "application/pdf", "tax-bill.pdf", []byte("%PDF-1.4 tax"), nil), 200, &doc)
	admin.mustPost("check the document", "/api/v1/admin/evidence", 201, obj("evidenceKind", "residency", "subjectKind", "person",
		"subjectId", secondary, "documentId", doc.ID, "issuer", "Town Clerk", "markChecked", true))

	if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
		t.Fatal(err)
	}

	var documents []map[string]any
	decodeStatus(t, admin.get("/api/v1/admin/users/"+primary.String()+"/documents"), 200, &documents)
	if len(documents) != 1 || documents[0]["id"] != doc.ID {
		t.Errorf("documents of the surviving person: %v, want %s", documents, doc.ID)
	}
	admin.mustGet("open the document", "/api/v1/admin/documents/"+doc.ID, 200)
}

// mergeWithPause prepares a merge that calls during after the named query, while its locks are held.
func mergeWithPause(t *testing.T, e *mapEnv, identity uuid.UUID, query string, during func(pid uint32)) func() error {
	t.Helper()
	cfg := e.store.Pool().Config()
	cfg.ConnConfig.Tracer = &entryReadTrace{query: query, afterRead: during}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	paused := *e
	paused.store = db.NewStore(pool)
	return prepareLogbookMerge(t, t.Context(), &paused, identity)
}

// waitUntilBlocked returns when another request waits for the connection pid.
func waitUntilBlocked(t *testing.T, e *mapEnv, pid uint32) {
	t.Helper()
	for range 500 {
		var waiting bool
		if err := e.superPool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM pg_stat_activity
			WHERE datname = current_database() AND $1 = ANY(pg_blocking_pids(pid)))`, int32(pid)).Scan(&waiting); err != nil {
			t.Error(err)
			return
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no request waited")
}

func seedOfficer(t *testing.T, e *mapEnv) *auth.Identity {
	t.Helper()
	user, identity := seedApiMember(t, e, e.tenantID, "staff@x.test", "Pat Bell", "admin")
	return &auth.Identity{TenantID: e.tenantID, MembershipID: user, IdentityID: identity, Role: auth.RoleAdmin}
}

// Staff add a person to an incident at the moment that the person merges two accounts.
func TestIncidentSavedDuringAccountMerge(t *testing.T) {
	e := setupMapAPISerial(t)
	admin := incidentAdmin(t, e)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	officer := seedOfficer(t, e)
	const path = "/api/v1/admin/incidents"
	var incident struct {
		ID             string           `json:"id"`
		InvolvedPeople []map[string]any `json:"involvedPeople"`
	}
	decode(t, admin.post(path, obj("title", "Loose float")), &incident)
	merge, merged := prepareLogbookMerge(t, t.Context(), e, identity), make(chan error, 1)
	service := afterEntryRead(t, e, "FeedSubjectExists", func(pid uint32) {
		go func() { merged <- merge() }()
		waitUntilBlocked(t, e, pid)
	})
	people := []incidents.IncidentPerson{{UserID: &secondary, Name: "Ash Lee", Role: "Owner"}}
	if _, err := service.UpdateIncident(t.Context(), e.tenantID, officer, uuid.MustParse(incident.ID), incidents.UpdateIncidentInput{InvolvedPeople: &people}); err != nil {
		t.Fatal(err)
	}
	if err := <-merged; err != nil {
		t.Fatal(err)
	}

	decode(t, admin.get(path+"/"+incident.ID), &incident)
	if len(incident.InvolvedPeople) != 1 || incident.InvolvedPeople[0]["userId"] != primary.String() {
		t.Errorf("people involved: %v, want %s", incident.InvolvedPeople, primary)
	}
	admin.mustPatch("save the incident again", path+"/"+incident.ID, 200, obj("involvedPeople", incident.InvolvedPeople))
}

// Staff add an entry to an incident at the moment that the person in both merges two accounts.
// The merge and the staff page lock the same records, so a different order stops one of them.
func TestEntryLinkedDuringAccountMerge(t *testing.T) {
	e := setupMapAPISerial(t)
	admin := incidentAdmin(t, e)
	_, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	officer := seedOfficer(t, e)
	var entry testLogEntry
	decode(t, admin.post("/api/v1/admin/log-entries", obj("note", "East dock.", "subjects", []any{obj("kind", "person", "id", secondary)})), &entry)
	var incident testIncidentDetail
	decode(t, admin.post("/api/v1/admin/incidents", obj("title", "Loose float", "involvedPeople", []any{
		obj("userId", secondary, "name", "Ash Lee", "role", "Owner"),
	})), &incident)

	linked := make(chan error, 1)
	merge := mergeWithPause(t, e, identity, "MergeMoveActivityFeedUsers", func(pid uint32) {
		go func() {
			_, err := incidents.NewService(e.store, nil).LinkEntries(t.Context(), e.tenantID, officer, uuid.MustParse(incident.ID), []uuid.UUID{uuid.MustParse(entry.ID)})
			linked <- err
		}()
		waitUntilBlocked(t, e, pid)
	})
	if err := merge(); err != nil {
		t.Errorf("merge: %v", err)
	}
	if err := <-linked; err != nil {
		t.Errorf("link the entry: %v", err)
	}
}

// Staff approve an application, or record a payment, at the moment that the customer merges two
// accounts. The merge and the staff action lock the same records, so one waits for the other. The
// merge must not lose the permit or the payment.
func TestStaffActionDuringAccountMerge(t *testing.T) {
	for _, action := range []string{"approve", "pay"} {
		t.Run(action, func(t *testing.T) {
			e := setupMapAPISerial(t)
			primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
			secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
			officer := seedOfficer(t, e)
			one := func(sql string, args ...any) uuid.UUID {
				t.Helper()
				var id uuid.UUID
				if err := e.superPool.QueryRow(t.Context(), sql, args...).Scan(&id); err != nil {
					t.Fatalf("%v\n%s", err, sql)
				}
				return id
			}
			account := one(`SELECT id FROM gl_codes WHERE tenant_id = $1 LIMIT 1`, e.tenantID)
			permitType := one(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Slip', 'slip', 5000, $2) RETURNING id`, e.tenantID, account)
			money := billing.NewService(e.store)

			var run func() error
			saved := `SELECT holder_user_id FROM payments`
			if action == "approve" {
				saved = `SELECT holder_user_id FROM permits`
				application := one(`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
					VALUES ($1, $2, $3, 7001, 'under_review') RETURNING id`, e.tenantID, secondary, permitType)
				run = func() error {
					return applications.NewService(e.store, e.mail, func(string) string { return "http://harbor.app/ptown" }, money).
						Assign(t.Context(), e.tenantID, application, officer.MembershipID, "http://harbor.app/ptown", "", applications.AssignOpts{Conditional: true, PermitNumber: "S-1"})
				}
			} else {
				invoice, err := money.CreateManualInvoice(t.Context(), e.tenantID, secondary, []billing.ManualLine{{Description: "Dues", AmountCents: 4000, GLCodeID: account}}, "", officer.MembershipID)
				if err != nil {
					t.Fatal(err)
				}
				run = func() error {
					return money.RecordInvoicePayment(t.Context(), e.tenantID, invoice.ID, "check", "#1", officer.MembershipID, 0)
				}
			}

			done := make(chan error, 1)
			merge := mergeWithPause(t, e, identity, "MergeLockTownUsers", func(pid uint32) {
				go func() { done <- run() }()
				waitUntilBlocked(t, e, pid)
			})
			if err := merge(); err != nil {
				t.Errorf("merge: %v", err)
			}
			// The invoice has a new holder now, so the waiting payment can ask the officer to try again.
			err := <-done
			if errors.Is(err, billing.ErrInvoiceNotFound) {
				err = run()
			}
			if err != nil {
				t.Fatalf("%s: %v", action, err)
			}
			if holder := one(saved); holder != primary {
				t.Errorf("%s: the record belongs to %s, want %s", action, holder, primary)
			}
		})
	}
}

// A permit that another request saves for the second account during the merge is refused. Without
// the lock it is saved, and then the merge deletes it with the account.
func TestPermitGrantedDuringAccountMerge(t *testing.T) {
	e := setupMapAPISerial(t)
	_, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	granted := make(chan error, 1)
	merge := mergeWithPause(t, e, identity, "MergeRecordMentions", func(pid uint32) {
		saved := make(chan struct{})
		go func() {
			_, err := e.superPool.Exec(t.Context(), `INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, permit_number, status)
				SELECT $1, id, $2, 'P-77', 'active' FROM permit_types WHERE tenant_id = $1 LIMIT 1`, e.tenantID, secondary)
			granted <- err
			close(saved)
		}()
		select {
		case <-saved:
		case <-time.After(time.Second):
		}
	})
	if err := merge(); err != nil {
		t.Fatal(err)
	}
	grantErr := <-granted
	var permits int
	if err := e.superPool.QueryRow(t.Context(), `SELECT count(*) FROM permits WHERE permit_number = 'P-77'`).Scan(&permits); err != nil {
		t.Fatal(err)
	}
	if grantErr == nil && permits == 0 {
		t.Error("the permit was saved, and then the merge deleted it")
	}
}

// The person who merges two accounts also works on an incident in another tab.
func TestOwnIncidentWorkDuringAccountMerge(t *testing.T) {
	e := setupMapAPISerial(t)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "admin")
	secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	actor := &auth.Identity{TenantID: e.tenantID, MembershipID: primary, IdentityID: identity, Role: auth.RoleAdmin}
	service := incidents.NewService(e.store, nil)
	incident, err := service.CreateIncident(t.Context(), e.tenantID, actor, incidents.CreateIncidentInput{
		Title: "Loose float", Narrative: "The float came loose.", InvolvedPeople: []incidents.IncidentPerson{{UserID: &secondary, Name: "Ash Lee", Role: "Owner"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	filed := make(chan error, 1)
	merge := mergeWithPause(t, e, identity, "MergeLockTownUsers", func(pid uint32) {
		go func() {
			_, err := service.FileReport(t.Context(), e.tenantID, actor, incident.ID, nil)
			filed <- err
		}()
		waitUntilBlocked(t, e, pid)
	})
	if err := merge(); err != nil {
		t.Errorf("merge: %v", err)
	}
	if err := <-filed; err != nil {
		t.Errorf("file the report: %v", err)
	}
}
