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
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/finance"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/incidents"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/messaging"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/recordname"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/sales"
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

// Staff or a payment provider change the money records of a customer, or staff approve an
// application, at the moment that the customer merges two accounts. The merge locks the same records
// in the same order, so one waits for the other. The merge must not lose a permit or a payment.
func TestMoneyAndApprovalDuringAccountMerge(t *testing.T) {
	const stripeAccount, intent = "acct_merge", "pi_merge"
	for _, action := range []string{"approve", "pay an invoice", "pay a charge", "bill purchases", "settle a card payment", "refund"} {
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
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			account := one(`SELECT id FROM gl_codes WHERE tenant_id = $1 LIMIT 1`, e.tenantID)
			money := billing.NewService(e.store)
			cards := finance.NewService(e.store, e.fakeStripe)
			invoice := func() uuid.UUID {
				t.Helper()
				inv, err := money.CreateManualInvoice(t.Context(), e.tenantID, secondary, []billing.ManualLine{{Description: "Dues", AmountCents: 4000, GLCodeID: account}}, "", officer.MembershipID)
				must(err)
				return inv.ID
			}
			payInvoice := func(id uuid.UUID) error {
				return money.RecordInvoicePayment(t.Context(), e.tenantID, id, "check", "#1", officer.MembershipID, 0)
			}
			purchase := func() uuid.UUID {
				t.Helper()
				product := one(`INSERT INTO products (tenant_id, name, unit, price_cents, gl_code_id) VALUES ($1, 'Ice', 'bag', 500, $2) RETURNING id`, e.tenantID, account)
				return one(`INSERT INTO charges (tenant_id, holder_user_id, gl_code, kind, amount_cents, description, status, product_id, quantity, unit_price_cents, on_account)
					SELECT $1, $2, code, 'product', 500, 'Ice', 'owed', $3, 1, 500, true FROM gl_codes WHERE id = $4 RETURNING id`, e.tenantID, secondary, product, account)
			}

			var run func() error
			saved := `SELECT holder_user_id FROM payments WHERE status = 'succeeded'`
			switch action {
			case "approve":
				saved = `SELECT holder_user_id FROM permits`
				permitType := one(`INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id) VALUES ($1, 'Slip', 'slip', 5000, $2) RETURNING id`, e.tenantID, account)
				application := one(`INSERT INTO permit_applications (tenant_id, user_id, permit_type_id, application_number, status)
					VALUES ($1, $2, $3, 7001, 'under_review') RETURNING id`, e.tenantID, secondary, permitType)
				run = func() error {
					return applications.NewService(e.store, e.mail, func(string) string { return "http://harbor.app/ptown" }, money).
						Assign(t.Context(), e.tenantID, application, officer.MembershipID, "http://harbor.app/ptown", "", applications.AssignOpts{Conditional: true, PermitNumber: "S-1"})
				}
			case "pay an invoice":
				id := invoice()
				run = func() error { return payInvoice(id) }
			case "pay a charge":
				id := purchase()
				run = func() error {
					return money.RecordPayment(t.Context(), e.tenantID, id, "check", "#1", officer.MembershipID)
				}
			case "bill purchases":
				saved = `SELECT holder_user_id FROM invoices`
				purchase()
				run = func() error {
					_, err := sales.NewService(e.store).BillAccounts(t.Context(), e.tenantID, sales.Actor{UserID: &officer.MembershipID, IdentityID: &officer.IdentityID, Email: "officer@x.test"},
						sales.BillAccountsInput{ThroughDay: time.Now().AddDate(0, 0, 1), Location: time.UTC})
					return err
				}
			case "settle a card payment":
				_, err := e.superPool.Exec(t.Context(), `INSERT INTO tenant_stripe_accounts (tenant_id, stripe_account_id, card_payments_status, payouts_status)
					VALUES ($1, $2, 'active', 'active')`, e.tenantID, stripeAccount)
				must(err)
				id := invoice()
				start, err := cards.StartInvoiceCheckout(t.Context(), e.tenantID, id, secondary, "second@x.test", "http://harbor.app/ptown", finance.MethodCard, 0)
				must(err)
				run = func() error {
					return cards.SettleCheckout(t.Context(), e.tenantID, stripeAccount, start.SessionID, intent, uuid.Nil, id, 4000, "usd", "paid")
				}
			case "refund":
				saved = `SELECT holder_user_id FROM payments WHERE status = 'refunded'`
				must(payInvoice(invoice()))
				payment := one(`SELECT id FROM payments`)
				run = func() error {
					return cards.RefundPayment(t.Context(), e.tenantID, payment, officer.MembershipID)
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

// A person replies to the office from one account while the merge of the two accounts runs. The reply
// holds the thread and waits for the person. The merge holds the person and needs the thread, so it
// must give way. No ordered lock protects this action: the test is for the retry.
func TestReplyDuringAccountMerge(t *testing.T) {
	e := setupMapAPISerial(t)
	primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
	secondary, secondIdentity := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
	messages := messaging.NewService(e.store, nil, nil)
	reply := func(body string) error {
		_, err := messages.ReplyPersonMessageFromPerson(t.Context(), e.tenantID, secondary, &secondIdentity, body)
		return err
	}
	if err := reply("Is the float ready?"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	merge := mergeWithPause(t, e, identity, "MergeLockTownUsers", func(pid uint32) {
		go func() { done <- reply("I can come today.") }()
		waitUntilBlocked(t, e, pid)
	})
	if err := merge(); err != nil {
		t.Errorf("merge: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("reply: %v", err)
	}
	var kept int
	if err := e.superPool.QueryRow(t.Context(), `SELECT count(*) FROM person_messages m JOIN person_threads p ON p.id = m.thread_id
		WHERE p.user_id = $1 AND m.author_user_id = $1`, primary).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 2 {
		t.Errorf("the surviving person has %d messages, want 2", kept)
	}
}

// Another request holds a record for longer than the merge waits. The person gets a clear message,
// nothing changes, and the same confirmation works later.
func TestAccountMergeGivesUpAndCanRunAgain(t *testing.T) {
	for _, held := range []string{"identity_merge_challenges", "users"} {
		t.Run(held, func(t *testing.T) {
			e := setupMapAPISerial(t)
			_, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
			secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
			merge := prepareLogbookMerge(t, t.Context(), e, identity)
			other, err := e.superPool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer other.Rollback(t.Context()) //nolint:errcheck
			if _, err := other.Exec(t.Context(), "SELECT FROM "+held+" FOR UPDATE"); err != nil {
				t.Fatal(err)
			}
			var refused *auth.MergeError
			if err := merge(); !errors.As(err, &refused) || refused.Status != 409 || refused.Message != "Your records are in use. Try again in a moment." {
				t.Fatalf("merge while a record is held: %v", err)
			}
			if err := other.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			remains := func() (exists bool) {
				t.Helper()
				if err := e.superPool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM users WHERE id = $1)`, secondary).Scan(&exists); err != nil {
					t.Fatal(err)
				}
				return exists
			}
			if !remains() {
				t.Error("the refused merge removed the second account")
			}
			if err := merge(); err != nil {
				t.Fatalf("merge again: %v", err)
			}
			if remains() {
				t.Error("the second account is still there after the merge")
			}
		})
	}
}

// Another request holds a record that the merge needs only for the Logbook. A failed Logbook write is
// usually dropped, but the merge must start again, or the row is lost or names the deleted person.
func TestLogbookKeepsRowsWhenAccountMergeWaits(t *testing.T) {
	for _, held := range []string{"activity_feed", "moorings"} {
		t.Run(held, func(t *testing.T) {
			e := setupMapAPISerial(t)
			primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
			secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
			if _, err := incidents.NewService(e.store, nil).CreateEntry(t.Context(), e.tenantID, seedOfficer(t, e), incidents.CreateEntryInput{
				Note: "East dock.", Subjects: []incidents.SubjectInput{{Kind: "person", ID: secondary}},
			}); err != nil {
				t.Fatal(err)
			}
			// With no required profile field, the profile is complete. Then the merge writes "no longer
			// conditional" for this permit, and the row links to the mooring.
			if _, err := e.superPool.Exec(t.Context(), `DELETE FROM profile_fields WHERE tenant_id = $1`, e.tenantID); err != nil {
				t.Fatal(err)
			}
			if _, err := e.superPool.Exec(t.Context(), `WITH kind AS (
					INSERT INTO permit_types (tenant_id, name, slug, price_cents, gl_code_id)
					SELECT $1, 'Mooring', 'mooring-merge', 5000, id FROM gl_codes WHERE tenant_id = $1 LIMIT 1 RETURNING id
				), place AS (
					INSERT INTO moorings (tenant_id, geom, status, label)
					VALUES ($1, ST_SetSRID(ST_MakePoint(-70.18, 42.05), 4326), 'available', 'M-1') RETURNING id
				)
				INSERT INTO permits (tenant_id, permit_type_id, holder_user_id, mooring_id, permit_number, status, conditional)
				SELECT $1, kind.id, $2, place.id, 'M-1', 'active', true FROM kind, place`, e.tenantID, primary); err != nil {
				t.Fatal(err)
			}

			merge := prepareLogbookMerge(t, t.Context(), e, identity)
			other, err := e.superPool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer other.Rollback(t.Context()) //nolint:errcheck
			pid := other.Conn().PgConn().PID()
			if _, err := other.Exec(t.Context(), "SELECT FROM "+held+" FOR UPDATE"); err != nil {
				t.Fatal(err)
			}
			merged := make(chan error, 1)
			go func() { merged <- merge() }()
			waitUntilBlocked(t, e, pid)
			time.Sleep(400 * time.Millisecond) // longer than one wait of the merge, shorter than all its attempts
			if err := other.Rollback(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-merged; err != nil {
				t.Fatalf("merge: %v", err)
			}

			var moved, left, cleared int
			if err := e.superPool.QueryRow(t.Context(), `SELECT
				(SELECT count(*) FROM activity_subject_tags WHERE subject_id = $1),
				(SELECT count(*) FROM activity_subject_tags WHERE subject_id = $2),
				(SELECT count(*) FROM activity_feed WHERE kind = 'permit.conditional_cleared')`, primary, secondary).Scan(&moved, &left, &cleared); err != nil {
				t.Fatal(err)
			}
			if moved == 0 || left != 0 {
				t.Errorf("Logbook links: %d to the surviving person, %d to the deleted person", moved, left)
			}
			if cleared != 1 {
				t.Errorf("got %d Logbook rows for the permit, want 1", cleared)
			}
		})
	}
}

// Staff can finish a change after the merge reads the towns but before it locks the two members.
func TestSpendingLimitDuringAccountMerge(t *testing.T) {
	for _, side := range []string{"primary", "secondary"} {
		t.Run(side, func(t *testing.T) {
			e := setupMapAPISerial(t)
			primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
			secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
			member := primary
			if side == "secondary" {
				member = secondary
			}
			officer := seedOfficer(t, e)
			actor := sales.Actor{UserID: &officer.MembershipID, IdentityID: &officer.IdentityID, Email: "staff@x.test"}
			service := sales.NewService(e.store)
			setLimit := func(limit int) {
				t.Helper()
				if _, err := service.SetAccount(t.Context(), e.tenantID, member, actor, true, &limit); err != nil {
					t.Fatal(err)
				}
			}
			setLimit(50000)
			merge := mergeWithPause(t, e, identity, "MergeLockCharges", func(_ uint32) { setLimit(2000) })
			if err := merge(); err != nil {
				t.Fatal(err)
			}
			account, err := service.GetAccount(t.Context(), e.tenantID, primary)
			if err != nil {
				t.Fatal(err)
			}
			if !account.Allowed || account.LimitCents == nil {
				t.Fatal("expected a spending limit")
			}
			if *account.LimitCents != 2000 {
				t.Errorf("limit after the merge = %d, want 2000", *account.LimitCents)
			}
		})
	}
}

func TestPersonMentionDuringAccountMerge(t *testing.T) {
	for _, first := range []string{"mention", "merge"} {
		t.Run(first+" first", func(t *testing.T) {
			e := setupMapAPISerial(t)
			admin := incidentAdmin(t, e)
			primary, identity := seedApiMember(t, e, e.tenantID, "primary@x.test", "Ash Lee", "user")
			secondary, _ := seedApiMember(t, e, e.tenantID, "second@x.test", "Ash Lee", "user")
			const path = "/api/v1/admin/record-mentions"
			mention := obj("name", "Ash Lee", "kind", "person", "id", secondary)
			if first == "mention" {
				admin.mustPost("link the person", path, 204, mention)
				if err := prepareLogbookMerge(t, t.Context(), e, identity)(); err != nil {
					t.Fatal(err)
				}
			} else {
				// Start the save after the merge has moved the names. The insert has no foreign key.
				var done chan error
				merge := mergeWithPause(t, e, identity, "MergeRecordMentions", func(pid uint32) {
					done = make(chan error, 1)
					go func() {
						done <- e.store.WithTenantTx(t.Context(), e.tenantID, func(q *gen.Queries) error {
							return recordname.SaveMention(t.Context(), q, e.tenantID, recordname.Mention{Name: "Ash Lee", Kind: "person", ID: secondary})
						})
					}()
					waitUntilBlocked(t, e, pid)
				})
				if err := merge(); err != nil {
					t.Fatal(err)
				}
				if done == nil {
					t.Fatal("the merge did not move the linked names")
				}
				if err := <-done; !errors.Is(err, recordname.ErrNotFound) {
					t.Fatalf("save for the closed account: %v, want a missing person", err)
				}
				admin.mustPost("refuse the closed account", path, 404, mention)
				admin.mustPost("link the surviving person", path, 204, obj("name", "Ash Lee", "kind", "person", "id", primary))
			}
			var found []map[string]any
			decodeStatus(t, admin.post(path+"/find", obj("texts", []string{"Ash Lee"})), 200, &found)
			if len(found) != 1 || found[0]["id"] != primary.String() {
				t.Errorf("linked names after merge: %v, want %s", found, primary)
			}
		})
	}
}
