package feed

import "strings"

// The catalog of activity kinds. Every kind of interaction that goes in the feed has an
// entry here: its category (a filter chip) and its prominence. Record refuses a kind that
// is not in the catalog. Rule (AGENTS.md convention #21): a new kind of interaction calls
// Record and adds its kind here in the same change.

// The categories (the CHECK on activity_feed.category).
const (
	CategoryApplications = "applications"
	CategoryPermits      = "permits"
	CategoryMessages     = "messages"
	CategoryPayments     = "payments"
	CategorySales        = "sales"
	CategoryVessels      = "vessels"
	CategoryPeople       = "people"
	CategoryEmail        = "email"
	CategorySetup        = "setup"
	CategorySystem       = "system"
	CategoryHarbor       = "harbor"    // the log entries of staff
	CategoryIncidents    = "incidents" // incidents, their reports and their shares
)

// Categories lists every category, in the order the page shows the chips.
var Categories = []string{
	CategoryApplications, CategoryPermits, CategoryMessages, CategoryPayments, CategorySales,
	CategoryVessels, CategoryPeople, CategoryEmail, CategorySetup, CategorySystem, CategoryHarbor, CategoryIncidents,
}

// Prominence: major is what a person does; minor uses muted text.
const (
	Major = "major"
	Minor = "minor"
)

// Actor kinds (the CHECK on activity_feed.actor_kind).
const (
	ActorResident = "resident"
	ActorStaff    = "staff"
	ActorSystem   = "system"
)

// Kind is the fixed category and prominence of one kind of activity.
type Kind struct {
	Category   string
	Prominence string
}

func major(c string) Kind { return Kind{Category: c, Prominence: Major} }
func minor(c string) Kind { return Kind{Category: c, Prominence: Minor} }

// Kinds is the catalog: kind key → category + prominence.
var Kinds = map[string]Kind{
	"waitlist.publication.updated": major(CategoryApplications),
	"waitlist.settings.updated":    major(CategorySetup),
	"two_factor.policy_updated":    major(CategorySetup), // a town requires two-factor sign-in (#634)
	// applications
	"application.submitted": major(CategoryApplications), // incl. straight onto the waitlist
	"application.issued":    major(CategoryApplications), // in person, by staff
	"application.status":    major(CategoryApplications), // every other status change

	// messages
	"message.from_staff":    major(CategoryMessages),
	"message.from_resident": major(CategoryMessages),
	"broadcast.sent":        major(CategoryMessages),
	// a vessel conversation (migration 0086); a "shared N photos" system entry has no row
	// of its own (the vessel.photo_* row covers it)
	"vessel.message_from_staff": major(CategoryMessages),
	"vessel.message_from_owner": major(CategoryMessages),

	// permits
	"permit.revoked":             major(CategoryPermits),
	"permit.renewed":             major(CategoryPermits),
	"permit.number_assigned":     major(CategoryPermits),
	"permit.vessel_requested":    major(CategoryPermits),
	"permit.vessel_approved":     major(CategoryPermits),
	"permit.vessel_rejected":     major(CategoryPermits),
	"permit.vessel_removed":      major(CategoryPermits),
	"permit.expired":             minor(CategoryPermits), // the system
	"permit.conditional_cleared": minor(CategoryPermits), // the system

	// payments
	"payment.started":      minor(CategoryPayments),
	"checkout.cancelled":   minor(CategoryPayments),
	"payment.received":     major(CategoryPayments),
	"payment.bank_cleared": minor(CategoryPayments), // the system
	"payment.bank_failed":  major(CategoryPayments),
	"refund.issued":        major(CategoryPayments),
	"refund.failed":        minor(CategoryPayments),
	"invoice.created":      major(CategoryPayments),
	"invoice.voided":       major(CategoryPayments),
	"invoice.emailed":      major(CategoryPayments),
	"charge.voided":        major(CategoryPayments),

	// sales
	"sale.recorded":           major(CategorySales),
	"sale.line_voided":        major(CategorySales),
	"sale.accounts_billed":    major(CategorySales),
	"sale.purchased_online":   major(CategorySales), // a person buys products from the home page
	"sale.purchase_abandoned": minor(CategorySales), // the sweep voids an unpaid online purchase

	// vessels, insurance and documents (global; recorded in the request's municipality)
	"vessel.added":               major(CategoryVessels),
	"vessel.updated":             major(CategoryVessels),
	"vessel.removed":             major(CategoryVessels),
	"vessel.photo_added":         major(CategoryVessels),
	"vessel.photo_removed":       minor(CategoryVessels),
	"vessel.photo_restored":      minor(CategoryVessels),
	"vessel.photo_updated":       minor(CategoryVessels), // a caption change
	"vessel.photo_shared":        minor(CategoryVessels), // the harbormaster shares or unshares
	"vessel.hero_set":            minor(CategoryVessels), // the owner picks the profile photo
	"vessel.tender_link_added":   major(CategoryVessels), // staff links a tender to a parent vessel
	"vessel.tender_link_ended":   major(CategoryVessels), // staff ends a tender link (preserves history)
	"insurance.added":            major(CategoryVessels),
	"insurance.updated":          major(CategoryVessels),
	"insurance.removed":          major(CategoryVessels),
	"insurance.restored":         major(CategoryVessels),
	"insurance.certificate_read": minor(CategoryVessels), // a certificate was uploaded and read
	"document.uploaded":          major(CategoryVessels),
	"document.removed":           major(CategoryVessels),
	"document.restored":          major(CategoryVessels),
	"document.downloaded":        major(CategoryVessels), // staff opened a person's document (201 CMR 17.04(4), #10)
	"evidence.added":             major(CategoryVessels),
	"evidence.checked":           major(CategoryVessels),
	"evidence.updated":           major(CategoryVessels),
	"evidence.replaced":          major(CategoryVessels),

	// people
	"person.signed_in":          minor(CategoryPeople),
	"person.locked_out":         major(CategoryPeople), // 5 wrong passwords locked the account (201 CMR 17.04(4), #10)
	"person.signed_up":          major(CategoryPeople),
	"person.account_created":    major(CategoryPeople), // an unclaimed account
	"person.claimed":            major(CategoryPeople), // password set
	"person.profile_updated":    major(CategoryPeople),
	"person.accounts_merged":    major(CategoryPeople),
	"person.navigation_updated":        major(CategoryPeople), // personal admin menu preferences
	"person.table_preferences_updated": major(CategoryPeople), // personal table preferences saved (#190)
	"person.table_preferences_reset":   major(CategoryPeople), // personal table preferences reset (#190)
	"person.photo_updated":      minor(CategoryPeople), // their profile photo set or removed
	"person.two_factor_removed": major(CategoryPeople), // a super user removed every second factor (#635)
	"member.created":            major(CategoryPeople),
	"member.role":               major(CategoryPeople),
	"member.permissions":        major(CategoryPeople),
	"member.account":            major(CategoryPeople),
	"member.contact":            major(CategoryPeople), // an admin added an email or changed the phone of a person
	"member.invited":            major(CategoryPeople), // an admin sent a password setup invitation (#169)
	"member.deactivated":        major(CategoryPeople),
	"member.reactivated":        major(CategoryPeople),
	"organization.created":      major(CategoryPeople),

	// email delivery (all minor)
	"email.sent":           minor(CategoryEmail),
	"email.delivered":      minor(CategoryEmail),
	"email.opened":         minor(CategoryEmail),
	"email.clicked":        minor(CategoryEmail),
	"email.bounced":        minor(CategoryEmail),
	"email.spam_complaint": minor(CategoryEmail),

	// setup: staff changes to how the municipality is set up
	"setup.product":        major(CategorySetup),
	"setup.inventory":      major(CategorySetup),
	"setup.permit_type":    major(CategorySetup),
	"setup.gl_code":        major(CategorySetup),
	"setup.finance":        major(CategorySetup),
	"setup.stripe":         major(CategorySetup),
	"setup.harbor":         major(CategorySetup), // moorings, areas, fields, harbors, settings
	"setup.survey":         major(CategorySetup), // depth, sonar, survey layers
	"setup.map_layer":      major(CategorySetup), // a data catalog layer on the map
	"setup.vessel_type":    major(CategorySetup),
	"setup.profile_fields": major(CategorySetup),
	"setup.municipality":   major(CategorySetup), // a platform super-admin's change
	"authority.research_requested": major(CategorySetup), // a super-admin clicked Research again on an Authority
	"authority.fact_approved":      major(CategorySetup), // a super-admin approved, added, or bulk-approved a researched fact
	"authority.fact_edited":        major(CategorySetup), // a super-admin edited or reordered approved facts
	"authority.fact_removed":       major(CategorySetup), // a super-admin rejected or removed a researched fact
	"authority.field_reviewed":     major(CategorySetup), // a super-admin approved or rejected a proposed field
	"authority.logo_updated":       major(CategorySetup), // a super-admin uploaded or approved an Authority logo
	"authority.logo_removed":       major(CategorySetup), // a super-admin removed or rejected an Authority logo

	// moorings: physical inspections, position checks, and photos (#195)
	"mooring.inspection_recorded":  major(CategorySetup),
	"mooring.inspection_corrected": major(CategorySetup),
	"mooring.position_checked":     major(CategorySetup),
	"mooring.position_adopted":     major(CategorySetup),
	"mooring.photo_added":          major(CategorySetup),
	"mooring.photo_updated":        minor(CategorySetup),
	"mooring.photo_removed":        minor(CategorySetup),
	"mooring.photo_restored":       minor(CategorySetup),

	// patons: private aids to navigation (#131)
	"paton.created":        major(CategorySetup),
	"paton.updated":        major(CategorySetup),
	"paton.deleted":        major(CategorySetup),
	"paton.restored":       major(CategorySetup),
	"paton.check_recorded": major(CategorySetup),
	"paton.photo_deleted":  major(CategorySetup),
	"paton.photo_restored": major(CategorySetup),

	// harbor log entries and incident reports (#63)
	"log_entry.created":                  major(CategoryHarbor), // one row for each entry (feed.UpdateLogEntry)
	"incident.created":                   major(CategoryIncidents),
	"incident.updated":                   major(CategoryIncidents),
	"incident.entry_linked":              major(CategoryIncidents),
	"incident.entry_unlinked":            major(CategoryIncidents),
	"incident.evidence_added":            major(CategoryIncidents),
	"incident.custody_recorded":          major(CategoryIncidents),
	"incident.report_filed":              major(CategoryIncidents),
	"incident.share_approved":            major(CategoryIncidents),
	"incident.share_revoked":             major(CategoryIncidents),
	"incident.shared_evidence_downloaded": major(CategoryIncidents),

	// system (all minor)
	"system.waitlist_offer": minor(CategorySystem),
	"system.expiry_sweep":   minor(CategorySystem), // one row per sweep that changed something
	"system.stripe_account": minor(CategorySystem), // from the v2 webhook
	"records.exported":      minor(CategorySystem), // staff downloaded a CSV file of records (#26)
	"system.survey_ingest":  minor(CategorySystem), // finished or failed
}

// Exempt lists the interactions that do NOT go in the feed, with the reason.
var Exempt = []string{
	"announcement.read",  // a resident reads a message to customers: too frequent, no action
	"broadcast.delivery", // one per recipient; the broadcast.sent row carries the counts
	"document.download",  // the owner reads their own document (staff reads are document.downloaded)
	"document.check",     // automatic post-upload advisory check (document.uploaded records the upload)
}

// AuditKind maps an admin_audit_log action to its feed kind. ok is false for an action that
// has no feed row of its own (sale.record and sale.bill_accounts: the sale code records
// sale.recorded and sale.accounts_billed itself).
func AuditKind(action string) (kind string, ok bool) {
	switch action {
	case "sale.record", "sale.bill_accounts":
		return "", false
	case "sale.void_line":
		return "sale.line_voided", true
	case "member.created", "member.role", "member.permissions", "member.account", "member.contact", "member.invited", "member.deactivated", "member.reactivated":
		return action, true
	case "organization.created", "organization.linked":
		return "organization.created", true
	case "gl_code.delete", "gl_code.restore":
		return "setup.gl_code", true
	}
	switch {
	case strings.HasPrefix(action, "product."):
		return "setup.product", true
	case strings.HasPrefix(action, "inventory."):
		return "setup.inventory", true
	}
	return "", false
}
