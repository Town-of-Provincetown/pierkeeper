package compliance

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/auth"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/email"
)

// Automatic monitoring (201 CMR 17.04(4), decided November 2, 2026): instead of a person
// reading the Logbook, a daily check looks for patterns of misuse. Nobody is emailed when it
// finds nothing; the server records a monthly evidence entry by itself. A finding emails the
// super users and stays open on the Overview until one of them reviews it.

// The thresholds. A starting point: change them here.
const (
	BulkDocumentsPerDay   = 25 // one staff member opens more documents than this in a day
	BulkDocumentsPerMonth = 100
	RepeatedLocks         = 3  // the same account is locked this often within 30 days
	ManyLocksPerDay       = 10 // account locks across all municipalities in one day
	lookBackDays          = 35
)

// MonitoringEvidenceBy marks the monthly evidence entries that the server records.
const MonitoringEvidenceBy = "automatic monitoring"

type newFinding struct {
	key, kind, summary string
	on                 time.Time // when the activity happened
}

func longDay(d time.Time) string { return d.Format("January 2, 2006") }

// RunMonitoring checks every municipality's Logbook, stores the new findings and emails them,
// and records last month's evidence entry once. Returns the number of new findings.
func (s *Service) RunMonitoring(ctx context.Context) (int, error) {
	today := s.Today()
	since := today.AddDate(0, 0, -lookBackDays)
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		return 0, err
	}
	var found []newFinding
	lockEvents := map[string]lockEvent{}
	// The platform audit rows come first: every lock writes one, with or without a town record.
	audited, err := s.store.Queries().MonitoringPlatformLocks(ctx, pgTime(since))
	if err != nil {
		return 0, err
	}
	for i := len(audited) - 1; i >= 0; i-- {
		l := audited[i]
		addLock(lockEvents, l.LockKey, l.SubjectKey, l.SubjectName, *dayOf(l.Day))
	}
	for _, t := range tenants {
		err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
			days, err := q.MonitoringBulkDocumentDays(ctx, gen.MonitoringBulkDocumentDaysParams{Since: pgTime(since), LimitPerDay: BulkDocumentsPerDay})
			if err != nil {
				return err
			}
			for _, d := range days {
				on := dayOf(d.Day)
				found = append(found, newFinding{
					key: fmt.Sprintf("bulk_documents_day:%s:%s:%s", t.ID, d.ActorKey, on.Format("2006-01-02")), kind: "bulk_documents_day",
					summary: fmt.Sprintf("%s opened %d documents at %s on %s", orSomeone(d.ActorName), d.N, t.Name, longDay(*on)),
					on:      *on,
				})
			}
			months, err := q.MonitoringBulkDocumentMonths(ctx, gen.MonitoringBulkDocumentMonthsParams{Since: pgTime(since), LimitPerMonth: BulkDocumentsPerMonth})
			if err != nil {
				return err
			}
			for _, m := range months {
				monthEnd := today
				if start, err := time.Parse("2006-01", m.Month); err == nil && start.AddDate(0, 1, -1).Before(today) {
					monthEnd = start.AddDate(0, 1, -1)
				}
				found = append(found, newFinding{
					on:  monthEnd,
					key: fmt.Sprintf("bulk_documents_month:%s:%s:%s", t.ID, m.ActorKey, m.Month), kind: "bulk_documents_month",
					summary: fmt.Sprintf("%s opened %d documents at %s in %s", orSomeone(m.ActorName), m.N, t.Name, monthName(m.Month)),
				})
			}
			locks, err := q.MonitoringLocks(ctx, pgTime(since))
			if err != nil {
				return err
			}
			for _, l := range locks {
				addLock(lockEvents, l.LockKey, l.SubjectKey, l.SubjectName, *dayOf(l.Day))
			}
			return nil
		})
		if err != nil {
			return 0, fmt.Errorf("monitoring %s: %w", t.Name, err)
		}
	}
	found = append(found, lockFindings(lockEvents, today)...)
	q := s.store.Queries()
	var fresh []gen.ComplianceMonitoringFinding
	for _, f := range found {
		on := f.on
		row, err := q.InsertMonitoringFinding(ctx, gen.InsertMonitoringFindingParams{Key: f.key, Kind: f.kind, Summary: f.summary, FoundOn: pgDay(&today), EventOn: pgDay(&on)})
		if errors.Is(err, pgx.ErrNoRows) {
			continue // reported before
		} else if err != nil {
			return 0, err
		}
		fresh = append(fresh, row)
	}
	if len(fresh) > 0 {
		s.emailFindings(ctx, fresh)
	}
	if err := s.recordMonth(ctx, tenants, today); err != nil {
		return len(fresh), err
	}
	return len(fresh), nil
}

// lockEvent is one account lock. One lock can have several rows (a platform row and one in each
// town of the person). They share the lock id, so the map holds the lock once.
type lockEvent struct {
	subjectKey, subjectName string
	day                     time.Time
}

// addLock stores a lock once. The first row of a lock wins.
func addLock(events map[string]lockEvent, lock, subjectKey, subjectName string, day time.Time) {
	if _, seen := events[lock]; !seen {
		events[lock] = lockEvent{subjectKey: subjectKey, subjectName: subjectName, day: day}
	}
}

// lockFindings finds an account locked RepeatedLocks times in 30 days, and ManyLocksPerDay locks
// in one day across all municipalities. Each lock counts once.
func lockFindings(events map[string]lockEvent, today time.Time) []newFinding {
	var found []newFinding
	perDay := map[string]int{}
	bySubject := map[string][]lockEvent{}
	for _, e := range events {
		perDay[e.day.Format("2006-01-02")]++
		if !today.AddDate(0, 0, -30).After(e.day) {
			bySubject[e.subjectKey] = append(bySubject[e.subjectKey], e)
		}
	}
	for key, ls := range bySubject {
		if len(ls) < RepeatedLocks {
			continue
		}
		latest := ls[0]
		for _, e := range ls {
			if e.day.After(latest.day) {
				latest = e
			}
		}
		found = append(found, newFinding{
			key: fmt.Sprintf("repeated_locks:%s:%s", key, latest.day.Format("2006-01-02")), kind: "repeated_locks",
			summary: fmt.Sprintf("%s's account was locked %d times in 30 days, last on %s", orSomeone(latest.subjectName), len(ls), longDay(latest.day)),
			on:      latest.day,
		})
	}
	for d, n := range perDay {
		if n >= ManyLocksPerDay {
			on, _ := time.Parse("2006-01-02", d)
			found = append(found, newFinding{key: "many_locks:" + d, kind: "many_locks", on: on,
				summary: fmt.Sprintf("%d accounts were locked on %s, across all municipalities", n, longDay(on))})
		}
	}
	return found
}

func orSomeone(name string) string {
	if strings.TrimSpace(name) == "" {
		return "Someone"
	}
	return name
}

func monthName(yyyymm string) string {
	t, err := time.Parse("2006-01", yyyymm)
	if err != nil {
		return yyyymm
	}
	return t.Format("January 2006")
}

// PlatformLocks counts the account locks from `from` to `to`, each lock once. Every lock writes
// one platform audit row (`auth.account_locked`), whether or not the person has a town record.
// Town feed rows from before that row existed are counted too. A lock at the root writes one
// town row in each town where the person is a member. All rows of one lock share the id
// detail->>'lock', so the count is the number of distinct lock ids. Each town is read in its own
// WithTenantTx, as the town counts are.
func (s *Service) PlatformLocks(ctx context.Context, from, to time.Time) (int, error) {
	tenants, err := s.store.Queries().ListTenants(ctx)
	if err != nil {
		return 0, err
	}
	return s.platformLocks(ctx, tenants, from, to)
}

func (s *Service) platformLocks(ctx context.Context, tenants []gen.Tenant, from, to time.Time) (int, error) {
	keys := map[string]struct{}{}
	audited, err := s.store.Queries().MonitoringPlatformLockKeys(ctx, gen.MonitoringPlatformLockKeysParams{FromAt: pgTime(from), ToAt: pgTime(to)})
	if err != nil {
		return 0, err
	}
	for _, k := range audited {
		keys[k] = struct{}{}
	}
	for _, t := range tenants {
		err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
			ks, err := q.MonitoringMonthLockKeys(ctx, gen.MonitoringMonthLockKeysParams{FromAt: pgTime(from), ToAt: pgTime(to)})
			for _, k := range ks {
				keys[k] = struct{}{}
			}
			return err
		})
		if err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// recordMonth records last month's monitoring as an evidence entry (17.04(4)), once.
func (s *Service) recordMonth(ctx context.Context, tenants []gen.Tenant, today time.Time) error {
	first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, newYork)
	from := first.AddDate(0, -1, 0)
	title := "Automatic monitoring: " + from.Format("January 2006")
	q := s.store.Queries()
	exists, err := q.HasEvidenceTitle(ctx, gen.HasEvidenceTitleParams{Requirement: "17.04(4)", Title: title})
	if err != nil || exists {
		return err
	}
	var downloads, staff, locks int32
	var lines []string
	for _, t := range tenants {
		err := s.store.WithTenantTx(ctx, t.ID, func(q *gen.Queries) error {
			c, err := q.MonitoringMonthCounts(ctx, gen.MonitoringMonthCountsParams{FromAt: pgTime(from), ToAt: pgTime(first)})
			if err != nil {
				return err
			}
			downloads, staff, locks = downloads+c.Downloads, staff+c.Staff, locks+c.Locks
			lines = append(lines, fmt.Sprintf("%s: %d document download(s) by %d staff member(s), %d account lock(s).", t.Name, c.Downloads, c.Staff, c.Locks))
			return nil
		})
		if err != nil {
			return err
		}
	}
	// The platform total counts each lock once. The town lines above keep each town's count.
	total, err := s.platformLocks(ctx, tenants, from, first)
	if err != nil {
		return err
	}
	locks = int32(total)
	findings, err := q.ListMonitoringFindings(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, f := range findings {
		// By when the activity happened: the first run after a deploy finds older activity.
		// Compare calendar days (UTC midnight), not New York instants.
		fromDay := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC)
		if on := dayOf(f.EventOn); on != nil && !on.Before(fromDay) && on.Before(fromDay.AddDate(0, 1, 0)) {
			n++
		}
	}
	result := "Nothing unusual."
	if n > 0 {
		result = fmt.Sprintf("%d finding(s): see the Monitoring page.", n)
	}
	notes := fmt.Sprintf("The daily check looked for bulk document access (more than %d a day or %d a month by one staff member), "+
		"repeated locks of one account (%d in 30 days) and many locks in one day (%d). In total: %d download(s) by %d staff member(s), %d lock(s). %s\n%s",
		BulkDocumentsPerDay, BulkDocumentsPerMonth, RepeatedLocks, ManyLocksPerDay, downloads, staff, locks, result, strings.Join(lines, "\n"))
	_, err = q.InsertComplianceEvidence(ctx, gen.InsertComplianceEvidenceParams{
		Requirement: "17.04(4)", Title: title, Notes: notes, RecordedOn: pgDay(&today), RecordedByEmail: MonitoringEvidenceBy,
	})
	return err
}

func (s *Service) emailFindings(ctx context.Context, fresh []gen.ComplianceMonitoringFinding) {
	if s.mailer == nil {
		return
	}
	// The findings are stored and stay on the Overview. Only the email depends on the switch.
	// A read that fails counts as off: the next statement reports the fault.
	if on, _ := s.store.Queries().ComplianceEmailsEnabled(ctx); !on {
		return
	}
	supers, err := s.store.Queries().ListActiveSuperUsers(ctx)
	if err != nil {
		slog.Error("compliance: finding email: no recipients", "err", err)
		return
	}
	body := []string{"The automatic monitoring found activity that a super user must look at:"}
	for _, f := range fresh {
		body = append(body, f.Summary+".")
	}
	body = append(body, "Open each finding, decide whether it was expected, and record your review. If it was not expected, follow the incident procedure.")
	htmlBody, text := email.Render(email.Message{
		Brand:     email.DefaultBrand,
		Preheader: fmt.Sprintf("%d new finding(s) of the security monitoring.", len(fresh)),
		Heading:   "Unusual activity found",
		Body:      body,
		Button:    &email.Button{Text: "Review the findings", URL: s.baseURL + "/admin/compliance/monitoring"},
	})
	subject := fmt.Sprintf("PierKeeper security: %d finding(s) to review", len(fresh))
	for _, p := range supers {
		if _, err := s.mailer.Send(ctx, auth.Email{To: p.Email, Subject: subject, TextBody: text, HTMLBody: htmlBody}); err != nil {
			slog.Warn("compliance: finding email failed", "identity", p.ID, "err", err)
		}
	}
}

func (s *Service) ListFindings(ctx context.Context) ([]gen.ComplianceMonitoringFinding, error) {
	return s.store.Queries().ListMonitoringFindings(ctx)
}

// ReviewFinding records a super user's review of a finding. A note is required: it says
// whether the activity was expected and what was done.
func (s *Service) ReviewFinding(ctx context.Context, actor Actor, id uuid.UUID, note string) (gen.ComplianceMonitoringFinding, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return gen.ComplianceMonitoringFinding{}, bad("note", "Say whether the activity was expected, and what you did.")
	}
	if err := checkText("note", note, maxText); err != nil {
		return gen.ComplianceMonitoringFinding{}, err
	}
	today := s.Today()
	var row gen.ComplianceMonitoringFinding
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		var err error
		row, err = q.ReviewMonitoringFinding(ctx, gen.ReviewMonitoringFindingParams{ID: id, ReviewedOn: pgDay(&today), ReviewedByEmail: actor.Email, ReviewNote: note})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return audit(ctx, q, actor, "compliance.monitoring.review", map[string]any{"findingId": id})
	})
	return row, err
}
