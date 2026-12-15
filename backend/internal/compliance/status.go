// Package compliance holds the town's security program (201 CMR 17.00, #10, #266): the
// program and its reviews, the evidence register, providers, devices, training, offboarding,
// incidents and drills, and the reminder emails to the super users. Platform tables (no RLS):
// everything runs on the plain pool or db.WithTx, never WithTenantTx.
package compliance

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// State is how one requirement stands today.
type State string

const (
	StateOK      State = "ok"
	StateDueSoon State = "due_soon" // due within 30 days, or today
	StateLate    State = "late"     // the due date has passed
	StateMissing State = "missing"  // never done, or an open action
)

// soonDays is how far ahead an item is "due soon", and when the first reminder goes out.
const soonDays = 30

// Item is one requirement on the Overview and in the reminder email.
type Item struct {
	Key    string // stable: "program.review", "training.<identity id>"
	Area   string // the page: program, providers, devices, training, incidents, evidence
	Title  string // what the requirement is
	Action string // what a super user must do now (empty when OK)
	Link   string // the console page that fixes it
	State  State
	DueOn  *time.Time // nil: no date yet
}

// Person is an active super user.
type Person struct {
	ID   uuid.UUID
	Name string
}

type Provider struct {
	Key           string
	Name          string
	NextReviewOn  *time.Time
	TermsAccepted bool
	Actions       string
}

type Device struct {
	Key                                                            string
	Name                                                           string
	OwnerID                                                        *uuid.UUID
	DiskEncrypted, AutomaticUpdates, FirewallOn, MalwareProtection bool
	NextCheckOn                                                    *time.Time
}

type Training struct {
	PersonID    uuid.UUID
	Name        string
	ConfirmedOn *time.Time
}

// Coverage is a requirement that no page covers: it needs an evidence entry each year.
type Coverage struct {
	Code, Label string
	LatestOn    *time.Time // the newest evidence for it; nil: none
}

// Finding is an unusual pattern of the automatic monitoring that no one has reviewed yet.
type Finding struct {
	Key, Summary string
}

// monitoringDays: the monthly record is due this long after the last one.
const monitoringDays = 35

// Offboarding is a record of a person who left, complete when every step is done.
type Offboarding struct {
	Key      string
	Name     string
	Complete bool
}

type Evidence struct {
	Key          string
	Title        string
	NextReviewOn *time.Time
}

// Inputs is what Evaluate reads. Dates are calendar days (UTC midnight).
type Inputs struct {
	Today          time.Time
	SuperUsers     []Person
	ResponsibleID  *uuid.UUID
	BackupID       *uuid.UUID
	AdoptedOn      *time.Time
	NextReviewOn   *time.Time
	Providers      []Provider
	Devices        []Device
	Trainings      []Training
	LastDrill      *time.Time
	EvidenceReview []Evidence // only entries with a next review date
	Offboardings   []Offboarding

	LegalConfirmedOn *time.Time // a lawyer confirmed what applies
	ContactsComplete bool       // the backup, counsel and municipal contacts are recorded
	Coverage         []Coverage
	MonitoringLastOn *time.Time // the last monthly record of the automatic monitoring
	OpenFindings     []Finding
}

func stateFor(today time.Time, due *time.Time) State {
	switch {
	case due == nil:
		return StateMissing
	case today.After(*due):
		return StateLate
	case !today.Before(due.AddDate(0, 0, -soonDays)):
		return StateDueSoon
	}
	return StateOK
}

func yearAfter(d *time.Time) *time.Time {
	if d == nil {
		return nil
	}
	n := d.AddDate(1, 0, 0)
	return &n
}

// Evaluate lists every requirement and its state, worst first. Pure.
func Evaluate(in Inputs) []Item {
	var items []Item
	add := func(it Item, action string) {
		if it.State != StateOK {
			it.Action = action
		}
		items = append(items, it)
	}
	isSuper := map[uuid.UUID]bool{}
	for _, p := range in.SuperUsers {
		isSuper[p.ID] = true
	}

	people := Item{Key: "program.people", Area: "program", Title: "Responsible person and backup", Link: "/admin/compliance/program", State: StateOK}
	if in.ResponsibleID == nil || in.BackupID == nil || !isSuper[*in.ResponsibleID] || !isSuper[*in.BackupID] || *in.ResponsibleID == *in.BackupID {
		people.State = StateMissing
	}
	add(people, "Name two super users: the responsible person and the backup.")

	adopted := Item{Key: "program.adopted", Area: "program", Title: "Program adopted", Link: "/admin/compliance/program", State: StateOK}
	if in.AdoptedOn == nil {
		adopted.State = StateMissing
	}
	add(adopted, "Adopt the program: record who approved it and the date.")

	review := Item{Key: "program.review", Area: "program", Title: "Yearly program review", Link: "/admin/compliance/program", DueOn: in.NextReviewOn}
	review.State = stateFor(in.Today, in.NextReviewOn)
	add(review, "Review the program and record the review.")

	legal := Item{Key: "program.legal", Area: "program", Title: "Legal applicability confirmed", Link: "/admin/compliance/program", State: StateOK}
	if in.LegalConfirmedOn == nil {
		legal.State = StateMissing
	}
	add(legal, "Ask a lawyer to confirm that 201 CMR 17.00 applies and what data it covers, then record it.")

	contacts := Item{Key: "program.contacts", Area: "program", Title: "Incident contacts", Link: "/admin/compliance/program", State: StateOK}
	if !in.ContactsComplete {
		contacts.State = StateMissing
	}
	add(contacts, "Record how to reach the backup, the lawyer, and each municipality's security contact.")

	for _, c := range in.Coverage {
		due := yearAfter(c.LatestOn)
		it := Item{Key: "coverage." + c.Code, Area: "evidence", Title: c.Label, Link: "/admin/compliance/evidence", DueOn: due}
		it.State = stateFor(in.Today, due)
		ref := c.Code
		if c.Code == "backup" {
			ref = "the program"
		}
		add(it, "Add evidence for "+strings.ToLower(c.Label[:1])+c.Label[1:]+" ("+ref+").")
	}

	var monitoringDue *time.Time
	if in.MonitoringLastOn != nil {
		d := in.MonitoringLastOn.AddDate(0, 0, monitoringDays)
		monitoringDue = &d
	}
	monitoring := Item{Key: "monitoring.monthly", Area: "monitoring", Title: "Automatic monitoring (monthly record)", Link: "/admin/compliance/monitoring", DueOn: monitoringDue}
	monitoring.State = stateFor(in.Today, monitoringDue)
	if monitoring.State == StateDueSoon {
		monitoring.State = StateOK // the server records it by itself: no reminder before it is late
	}
	add(monitoring, "The monthly record of the automatic monitoring is missing: check that the server's daily job runs.")
	for _, f := range in.OpenFindings {
		add(Item{Key: "monitoring.finding." + f.Key, Area: "monitoring", Title: "Unusual activity", Link: "/admin/compliance/monitoring", State: StateMissing},
			"Review the finding: "+f.Summary+".")
	}

	if len(in.Providers) == 0 {
		add(Item{Key: "providers", Area: "providers", Title: "Providers", Link: "/admin/compliance/providers", State: StateMissing},
			"Add each provider that receives personal information.")
	}
	for _, p := range in.Providers {
		it := Item{Key: "provider." + p.Key, Area: "providers", Title: p.Name + ": security terms", Link: "/admin/compliance/providers", DueOn: p.NextReviewOn}
		it.State = stateFor(in.Today, p.NextReviewOn)
		action := "Review " + p.Name + "'s security terms and reports."
		if !p.TermsAccepted && it.State != StateLate {
			it.State = StateMissing
			action = strings.TrimSpace("Finish the open actions for " + p.Name + ": " + p.Actions)
		}
		add(it, action)
	}

	owns := map[uuid.UUID]bool{}
	for _, d := range in.Devices {
		if d.OwnerID != nil {
			owns[*d.OwnerID] = true
		}
		it := Item{Key: "device." + d.Key, Area: "devices", Title: d.Name + ": device check", Link: "/admin/compliance/devices", DueOn: d.NextCheckOn}
		it.State = stateFor(in.Today, d.NextCheckOn)
		var fix []string
		if !d.DiskEncrypted {
			fix = append(fix, "turn on disk encryption")
		}
		if !d.AutomaticUpdates {
			fix = append(fix, "turn on automatic updates")
		}
		if !d.FirewallOn {
			fix = append(fix, "turn on the firewall")
		}
		if !d.MalwareProtection {
			fix = append(fix, "turn on malware protection")
		}
		action := "Check " + d.Name + " again and record the result."
		if len(fix) > 0 && it.State != StateLate {
			it.State = StateMissing
			action = "Fix " + d.Name + ": " + strings.Join(fix, ", ") + "."
		}
		add(it, action)
	}
	for _, p := range in.SuperUsers {
		if !owns[p.ID] {
			add(Item{Key: "device.owner." + p.ID.String(), Area: "devices", Title: p.Name + "'s computer", Link: "/admin/compliance/devices", State: StateMissing},
				"Record the check of "+p.Name+"'s computer.")
		}
	}

	for _, tr := range in.Trainings {
		due := yearAfter(tr.ConfirmedOn)
		it := Item{Key: "training." + tr.PersonID.String(), Area: "training", Title: tr.Name + ": security briefing", Link: "/admin/compliance/training", DueOn: due}
		it.State = stateFor(in.Today, due)
		add(it, tr.Name+" reads the security briefing and confirms it.")
	}

	drillDue := yearAfter(in.LastDrill)
	drill := Item{Key: "drill", Area: "incidents", Title: "Yearly incident drill", Link: "/admin/compliance/incidents", DueOn: drillDue}
	drill.State = stateFor(in.Today, drillDue)
	add(drill, "Run a practice incident drill and record it.")

	for _, o := range in.Offboardings {
		if !o.Complete {
			add(Item{Key: "offboarding." + o.Key, Area: "offboarding", Title: o.Name + ": access removal", Link: "/admin/compliance/offboarding", State: StateMissing},
				"Finish removing "+o.Name+"'s access.")
		}
	}

	for _, e := range in.EvidenceReview {
		it := Item{Key: "evidence." + e.Key, Area: "evidence", Title: e.Title, Link: "/admin/compliance/evidence", DueOn: e.NextReviewOn}
		it.State = stateFor(in.Today, e.NextReviewOn)
		add(it, "Review the evidence \""+e.Title+"\" and record a new entry.")
	}

	sort.SliceStable(items, func(i, j int) bool { return rank(items[i].State) < rank(items[j].State) })
	return items
}

func rank(s State) int {
	switch s {
	case StateLate:
		return 0
	case StateMissing:
		return 1
	case StateDueSoon:
		return 2
	}
	return 3
}

// Stage gives the reminder an item triggers today, and the date that keys it: "30d" from 30
// days before the due date, "due" in the week from the due date, then "late-<n>" each week.
// A missing item gives "missing" once per week, keyed by that week's Monday. "" = no reminder.
// Each (item, key date, stage) is sent once (compliance_reminders_sent).
func Stage(today time.Time, it Item) (string, time.Time) {
	switch it.State {
	case StateOK:
		return "", time.Time{}
	case StateMissing:
		if it.DueOn == nil || !today.After(*it.DueOn) {
			offset := (int(today.Weekday()) + 6) % 7 // days since Monday
			return "missing", today.AddDate(0, 0, -offset)
		}
	}
	if it.DueOn == nil {
		return "", time.Time{}
	}
	due := *it.DueOn
	switch days := int(today.Sub(due).Hours() / 24); {
	case days < -soonDays:
		return "", time.Time{}
	case days < 0:
		return "30d", due
	case days < 7:
		return "due", due
	default:
		return "late-" + itoa(days/7), due
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
