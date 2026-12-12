# Information architecture

This file says what the nouns of PierKeeper are, how they connect, and where each one
appears in the app.

**How to read it.** The main text is the **proposed** model. An **Actual:** line says where the
code differs today. No Actual line means the code matches. When a change ships, delete its
Actual line. The code is the source of truth for what is built: routes in `web/src/App.tsx`,
menus in `web/src/nav/navLinks.ts`.

## 1. Principles

1. **Five Concepts.** Every record is a **Thing** (it exists and endures, such as a vessel or a person), an **Agreement**
   ( a list of conditions that the municipality is a party to, along with other People), a **Happening** (a fact with a time, never edited, such as Person A become the Owner of a Vessel), **Evidence**
   (it proves something, such as a Document or a Report) or a **Rule** (the town's configuration).
2. **Things do not point at each other.** Agreements and Happenings connect them, with dates.
   A mooring has no static owner field; it has a history of permits.
3. **Facts are stored; state is derived.** Balances, availability, compliance and current
   owners are computed, not kept as status fields.
4. **Every Happening has a recorded-at time** set by the system, plus additional dates its type needs.

## 2. Paths and areas

- **One host, towns by path.** All municipalities share one host (`pierkeeper.com`).
  The root is the marketing page (signed out) or the map of the towns (signed in), sign-in,
  the list of municipalities (`/towns`) and the platform console. The root never redirects:
  the landing by role applies only at sign-in.
  Each municipality is a path under it (`pierkeeper.com/provincetown`). The first path
  segment alone decides the municipality.
- **Links between the root and a town.** The chooser shows a plain link to each town
  (`/<slug>`). The platform console shows each town's **Address** line,
  `<host>/<slug>`, as a link to the town.
- **Areas.** In a municipality, `/<slug>/admin/*` is the **admin area** (the harbormaster acts for
  the municipality). Every other path is the **resident area** (a person acts for themselves).
  The URL decides the area, never who the viewer is.
- **Doors.** "Manage harbor" needs an admin grant in the town (a super user without one does not see it). It goes from the resident area to the admin area; "← Exit admin" goes
  back. No other link crosses. Email follows the same rule.

## 3. The nouns

**Role words (decided Dec 7, 2026).** User-facing text uses four role words: **Superuser**
(PierKeeper staff member), **Admin** (control over an Authority), **Customer** (person with an
account who interacts with Authorities), and **Visitor** (non-logged-in user who views data).

### Things

**Person** — anyone who can hold a permit, own a vessel, pay or be contacted: an individual or
an organization. A login and a staff role are things an individual *has*, not kinds of person.
Links between people (emergency contact, agent) are recorded as Events.
Pages: `/account` · `/admin/users/:id` (`PersonPage`).
**Actual:** individuals only. A global identity (one per email, possibly with no password yet)
plus a membership per municipality with a role (Customer, Admin) and permissions. No
organizations, no people without an email, no links between people.

**Vehicle/Vessel** — a craft that can be recognised over time, identified by its HIN or VIN.
Name and registration can change. Ownership is recorded as Events, so the current owners (one
or more) are derived.
Pages: `/account/vessels/:id` · `/admin/vessels/:id` (`VesselPage`).
**Actual:** vessels only, each owned by one identity (a field). The HIN is a type field, not the
identity. No tender links.

**Location** — a place the harbor manages, in one tree, with optional geometry. Its type sets
one behaviour: an **Area** (context and rules, never assigned), a **Unit** (one permit at a
time) or a **Pool** (a count of spaces). The map shows locations with geometry; Inventory shows
Units and Pools.
Pages: `/admin/harbor` (map) · `/admin/inventory/:slug` · `/inventory/:slug` and `/available`.
**Actual:** two systems. Harbor map features (harbors, fields, restricted areas, moorings with an
`owner_user_id`) and inventory trees (groups and units) are separate. No Pools.

**Item** — a physical object kept at a Location with its own life, first mooring tackle. The
Location stays when the Item is removed.
**Actual:** not modelled.

### Agreements

**Permit** — the town's grant of a Location (or a share of a Pool), from application to expiry,
as one record with one number. It has a holder, a type, a term, a rate class, and dated
assignments to a Location and to vessels. A renewal is a new permit, linked to the old one.
Waitlist and payment state are not on it.
Pages: `/permits/:key` · `/admin/permits/:key` (`PermitRecord`); the queue at `/admin/permits`.
**Actual:** two tables (`permit_applications`, `permits`) shown as one record. Its status list
includes waitlisted, offered and payment states. The harbormaster types the number; a mooring's
map label copies it. A renewal extends the same permit and clears its number.

**License** — the town's permission to do something, not to keep something somewhere. The same
shape as a Permit, usually with no Location. Contracts take the same shape.
**Actual:** none. A permit type with no location stands in.

**Waitlist entry and Offer** — a person's place in an ordered queue for a kind of permit, with a
priority date. An Offer is the right to apply for one Location, with a deadline; accepting it
starts a Permit.
Pages: the Waitlists tab of `/admin/permits`; the resident's card on `/applications`.
**Actual:** statuses on the application (`waitlisted`, `offered`), ordered by the date it joined.
One waitlist per permit type.

### Happenings

**Event** — one stream of facts about the harbor, from staff, integrations and the system. Each
Event is about any number of subjects. Audit records (sign-ins, field changes) are kept apart.
Pages: Logbook at `/admin/activity`, with scoped Logbook sections on admin vessel and user details; record histories and vessel timelines.
**Actual:** several stores. The Logbook feed (with minor rows for sign-ins and email),
the application events, the admin audit log, and timelines put together at read time. No
staff-recorded or sensor Events.

**Message** — a written communication in a Thread, about any number of subjects, to people or to
an Audience. Sending one also records an Event.
Pages: `/account/messages` · `/admin/messages`.
**Actual:** separate application threads, vessel threads and group messages, put together in one
inbox when read.

**Charge, Payment, Refund, Adjustment** — the ledger for each person. A Charge is a product at a
price with its GL code. A Payment applies to charges, wholly or in part. A void or a credit is
an Adjustment; a charge is never deleted.
Pages: `/account/payments`; the Payments tab of `/admin/permits`; `/admin/accounting`.
**Actual:** close. A void is a charge status, not an Adjustment. Payouts are not recorded.

**Invoice** — a document that asks for payment of a set of charges. It has its own number.
Pages: `/invoices/:id` · `/admin/invoices/:id` (`InvoicePage`).
**Actual:** its own sequence, but shown as `YYYY-NNNN`, the same format as an application.

### Evidence

**Document** — proof with an issuer and a validity period: insurance, registration, residency,
an inspection report. It covers a Person, a Vessel or an Event.
**Actual:** uploads stored for document fields; insurance is its own record with a linked
certificate. Registration is a vessel field.

### Rules

**Season** — a named span of time: permit year, in-water season, fiscal year. Terms, prices and
waitlist renewals hang off it.
**Actual:** none. Each permit type has a billing period and an expiry rule.

**Permit type** — the definition of a kind of permit or license: what it grants, who may hold
it, what it requires, what it asks, its term rule, and which products it charges. Capacity comes
from its Locations.
Pages: `/admin/permit-types/:slug`.
**Actual:** it also holds the price, the pricing mode, the GL code, a capacity setting and the
waitlist fee.

**Product and Price** — anything the town charges for (a permit fee, a waitlist fee, a
pump-out, ice). A Price is per season and per rate class (Resident, Non-resident, Commercial),
with a unit, a minimum and a GL code.
Pages: `/admin/products`; `/admin/sell`.
**Actual:** products are counter and online items with one price each. Permit and waitlist fees
are on the permit type; the processing fee is in Finances. No seasons or rate classes.

**Requirement** — something that must be true for a subject to be in good standing (insurance,
an inspection, a complete profile). Documents, Events or fields satisfy it; compliance is
computed.
**Actual:** field requirement levels (required to submit, required to approve), the conditional
permit, and the insurance rule on a vessel type.

**Types and fields** — one engine gives every noun a configurable type with fields.
**Actual:** four configurations that share one validator and one field control: vessel types,
applicant fields, permit-type fields and inventory traits.

## 4. Navigation

### Resident

**Proposed.** Bar: Map · Available · Apply · My permits. Account menu: My permits, licenses and
waitlists · My vessels · My documents · Messages · Billing.

**Actual.** Bar: Map · Available · Apply · My permits, plus the bell and the balance button.
Account menu: My account · Payments · Messages · My profile · My vessels · My insurance.

### Admin

**Proposed.** Grouped by noun. The bar keeps "+ Issue a permit" and "+ Sell".
- **Harbor:** map, locations, harbor notices
- **People**
- **Vehicles and vessels**
- **Permits and licenses:** queue, all, waitlists
- **Log:** activity, messages
- **Money:** transactions, invoices, accounting
- **Setup:** locations, permit and license types, seasons, products and prices, requirements,
  types and fields, finance, staff and roles
- **Platform:** municipalities (apex, super-admins)

**Actual.** Grouped by purpose. An admin can save a personal arrangement without changing these application defaults.
- **Helm Station:** Logbook · Issue a permit · Sell a Product · Review Applications · Send Messages
- **Manifest:** one named entry per municipality inventory tree · Accounting · People · Vessels
- **Engine Room:** Harbor settings · Finances · Permits · Manage Products · Set up Vessels · Edit Applications
- **Platform:** Municipalities · Accounts (a super user, at the root only; a town admin menu never shows it, also for a super user who administers that town)
- **Compliance:** Overview · Program · Evidence · Providers · Devices · Training · Offboarding · Incidents and drills · Monitoring (a super user, at the root only; never in a town menu; the security program, #266)
- **Tracker:** Items (a super user, at the root only; never in a town menu; the bugs and feature requests about PierKeeper, #301). An item opens at `/admin/tracker/<number>`; its comments and history close the page (#303).

Inventory tree entries open `/admin/inventory-records/:rootId`, listing all units, including nested and retired items.
The location editor is on the Locations tab of each permit, and under Permits → Locations. Stable root UUIDs keep personal placement through tree name and slug changes.
Other municipalities' entries stay hidden and retain their saved placement. New trees join Manifest by default.

## 5. Open questions

1. Does the town print the mooring number as the permit number?
2. One mooring waitlist, or one per rate class? Does a person keep their place after declining?
3. When does the mooring permit year run, and should reports use the fiscal year?
4. Who owns mooring tackle, and what happens to it when a permit ends?
5. Can a trust, an LLC or two people hold a permit together?
6. Which Event types may a holder see on their own records?
