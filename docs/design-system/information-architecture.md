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
  The root is the public page (signed out) or the map of the towns (signed in), sign-in,
  the list of municipalities (`/towns`) and the platform console. The root never redirects:
  the landing by role applies only at sign-in.
  Each municipality is a path under it (`pierkeeper.com/provincetown`). The first path
  segment alone decides the municipality.
- **Links between the root and a town.** The chooser shows a plain link to each town
  (`/<slug>`). The platform console shows each town's **Address** line,
  `<host>/<slug>`, as a link to the town.
- **Areas.** In a municipality, `/<slug>/console/*` is the **console (admin) area** (the harbormaster acts for
  the municipality; legacy `/admin/*` paths redirect to `/console/*`). Every other path is the **resident area** (a person acts for themselves).
  The URL decides the area, never who the viewer is.
- **Doors.** "Manage `<Authority>`" needs an admin grant in the town (`users.role = 'admin'`) or Superuser access (`is_platform_admin = true`; Superusers have standing town-admin access in any town). Use the [Tideline Console](components/Console/README.md) to open the workspace and retract it to return to the chart. Keep personal and Authority actions distinct.

## 3. The nouns

**Role words (decided Dec 7, 2026).** User-facing text uses four role words: **Superuser**
(PierKeeper staff member), **Admin** (control over an Authority), **Customer** (person with an
account who interacts with Authorities), and **Visitor** (non-logged-in user who views data).

### Things

**Person** — anyone who can hold a permit, own a vessel, pay or be contacted: an individual or
an organization. A login and a staff role are things an individual *has*, not kinds of person.
Links between people (emergency contact, agent) are recorded as Events.
Pages: `/account` · `/console/users/:id` (`PersonPage`).
**Actual:** The database stores individuals (`identities`, `identity_emails`, `users`) and global organizations (`organizations`, `organization_town_records`, migration `0176`). Migration `0177` adds tenant-scoped dated `relationships` with `manager` and `associate` roles. Staff can create individuals without an email address. Organization creation, directory rows, and relationship endpoints wait for `#206`, `#224`, `#225`, `#226`, `#242`, and `#475`.

**Vehicle/Vessel** — a craft that can be recognised over time, identified by its HIN or VIN.
Name and registration can change. Ownership is recorded as Events, so the current owners (one
or more) are derived.
Pages: `/account/vessels/:id` · `/console/vessels/:id` (`VesselPage`).
**Actual:** Global `vessels` accept one individual `identity_id`, one organization `owner_organization_id` (migration `0177`), or an unknown owner. Dated `vessel_tender_links` (migration `0151`) and `relationships` (migration `0177`) record craft links. The HIN is a type field, not the craft identity.

**Location** — a place the harbor manages, in one tree, with optional geometry. Its type sets
one behaviour: an **Area** (context and rules, never assigned), a **Unit** (one permit at a
time) or a **Pool** (a count of spaces). The map shows locations with geometry; Inventory shows
Units and Pools.
Pages: `/console/harbor` (map) · `/console/inventory/:slug` · `/inventory/:slug` and `/available`.
**Actual:** two systems. Harbor map features (harbors, fields, restricted areas, moorings with an
`owner_user_id`) and inventory trees (groups and units) are separate. No Pools.

**Item** — a physical object kept at a Location with its own life, first mooring tackle. The
Location stays when the Item is removed.
**Actual:** `moorings` separates physical state (`physical_state`: `unknown`, `planned`,
`set_in_service`, `out_of_water`, `damaged`, `derelict`, `removed`) from permit tenure (`status`)
and stores hybrid attributes (`use_class`, `season`, `rated_capacity_ft`, `transient_use`,
`field_values jsonb`). Migration `0179` (`#207`) adds town-scoped tackle storage separate from
permit tenure. It stores items, specification revisions with explicit units, placement intervals,
and ownership intervals across `mooring_tackle_*` tables. The tackle API (`#227`) and the
`TackleBox` card (`#251`) remain open.

### Agreements

**Permit** — the town's grant of a Location (or a share of a Pool), from application to expiry,
as one record with one number. It has a holder, a type, a term, a rate class, and dated
assignments to a Location and to vessels. A renewal is a new permit, linked to the old one.
Waitlist and payment state are not on it.
Pages: `/permits/:key` · `/console/permits/:key` (`PermitRecord`); the queue at `/console/permits`.
**Actual:** two tables (`permit_applications`, `permits`) shown as one record. Its status list
includes waitlisted, offered and payment states. The harbormaster types the number; a mooring's
map label copies it. A renewal extends the same permit and clears its number.

**License** — the town's permission to do something, not to keep something somewhere. The same
shape as a Permit, usually with no Location. Contracts take the same shape.
**Actual:** none. A permit type with no location stands in.

**Waitlist entry and Offer** — a person's place in an ordered queue for a kind of permit, with a
priority date. An Offer is the right to apply for one Location, with a deadline; accepting it
starts a Permit.
Pages: the Waitlists tab of `/console/permits`; the resident's card on `/applications`.
**Actual:** statuses on the application (`waitlisted`, `offered`), ordered by the date it joined.
One waitlist per permit type.

### Happenings

**Event** — one stream of facts about the harbor, from staff, integrations and the system. Each
Event is about any number of subjects. Audit records (sign-ins, field changes) are kept apart.
Pages: Logbook at `/console/activity`, with scoped Logbook sections on admin vessel and user details; record histories and vessel timelines.
**Actual:** several stores. The Logbook feed (with minor rows for sign-ins and email),
the application events, the admin audit log, and timelines put together at read time. Staff
write Events as Logbook entries. There are no sensor Events.

**Message** — a written communication in a Thread, about any number of subjects, to people or to
an Audience. Sending one also records an Event.
Pages: `/account/messages` · `/console/messages`.
**Actual:** separate application threads, vessel threads and group messages, put together in one
inbox when read.

**Charge, Payment, Refund, Adjustment** — the ledger for each person. A Charge is a product at a
price with its GL code. A Payment applies to charges, wholly or in part. A void or a credit is
an Adjustment; a charge is never deleted.
Pages: `/account/payments`; the Payments tab of `/console/permits`; `/console/accounting`.
**Actual:** close. A void is a charge status, not an Adjustment. Payouts are not recorded.

**Invoice** — a document that asks for payment of a set of charges. It has its own number.
Pages: `/invoices/:id` · `/console/invoices/:id` (`InvoicePage`).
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
Pages: `/console/permit-types/:slug`.
**Actual:** it also holds the price, the pricing mode, the GL code, a capacity setting and the
waitlist fee.

**Product and Price** — anything the town charges for (a permit fee, a waitlist fee, a
pump-out, ice). A Price is per season and per rate class (Resident, Non-resident, Commercial),
with a unit, a minimum and a GL code.
Pages: `/console/products`; `/console/sell`.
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
Account menu: My account · Payments · Messages · My profile · My vessels · My insurance · My documents.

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

**Actual.** Grouped by purpose under `/<slug>/console/*` (for town admins and Superusers) and `/console/*` (root platform console for Superusers only via `RequireSuperAdmin`). An admin can save a personal arrangement without changing these application defaults.
- **Helm Station:** Logbook (`/console/activity`, with in-page sub-navigation to Incidents `/console/incidents`, incident detail `/console/incidents/:id`, and Shared with us `/console/incidents?tab=shared` / `/console/incidents/shared/:shareId`) · Needs you (`/console/desk`) · Issue a permit (`/console/issue`) · Sell a Product (`/console/sell`) · Review Applications (`/console/permits?tab=queue`) · Send Messages (`/console/messages`)
- **Manifest:** one named entry per municipality inventory tree (`/console/inventory-records/:rootId`) · Accounting (`/console/accounting`) · People (`/console/users`) · Vessels (`/console/vessels`) · Moorings (`/console/moorings`) · Fields & areas (`/console/areas`) · Waitlists (`/console/waitlists`) · Permits & applications (`/console/permits?tab=permits`) · PATONs (`/console/patons`)
- **Engine Room:** Harbor settings (`/console/harbor`) · Sign-in security (`/console/security`) · Finances (`/console/finances`) · Permits (`/console/permit-types`) · Manage Products (`/console/products`) · Set up Vessels (`/console/vessel-types`) · Edit Applications (`/console/profile-fields`) · Schema (`/console/schema`, the diagram of how the parts work together)
- **Platform:** Authority (`/console/authorities`) · Schema (`/console/platform/schema`) · User Accounts (`/console/platform/people`) · Two-factor sign-in (`/console/platform/two-factor`) (Superuser only, at the root `/console/*` and inside a town console; hidden from regular town admins)
- **Compliance:** Overview · Program · Evidence · Providers · Devices · Training · Offboarding · Incidents and drills · Monitoring (Superuser only, at the root `/console/compliance/*`; never in a town menu; the town's security program, #266)
- **Tracker:** Items (Superuser only, at the root `/console/tracker/*`; never in a town menu; the bugs and feature requests about PierKeeper, #301). An item opens at `/console/tracker/<number>`; its comments and history close the page (#303).

Inventory tree entries open `/console/inventory-records/:rootId`, listing all units, including nested and retired items.
The location editor is on the Locations tab of each permit, and under Permits → Locations. Stable root UUIDs keep personal placement through tree name and slug changes.
Other municipalities' entries stay hidden and retain their saved placement. New trees join Manifest by default.

## 5. Record indexes and data boundaries ([`#160`](https://github.com/arelplane/harbormaster/issues/160))

The Admin area provides seven record directories. These directories are `People`, `Vessels`, `Moorings`, `Racks, slips and dock boxes`, `Permits and licenses`, `Waitlists`, and `Mooring fields and areas`. All seven follow the bounded contract in [`docs/designs/details-pages/README.md`](../designs/details-pages/README.md#bounded-index-data-sources-and-bulk-action-contracts-160-gh151-i00).

- **Shared layout ([`#417`](https://github.com/arelplane/harbormaster/issues/417), [`#177`](https://github.com/arelplane/harbormaster/issues/177)):** Desktop directories (`1440 px`) use the shared [`#417`](https://github.com/arelplane/harbormaster/issues/417) Tideline sortable table with `25`-row server paging and deterministic `id` tie-breaks. Phone views (`390 px`) render stacked cards without desktop bulk or column controls.
- **Unbuilt fields wait for schema:** Unbuilt fields wait for schema before shipping. These fields include `Season` (`I37`), `Rate class` (`I38`), `Residency` (`I39`), and seasonal waitlist renewals (`I40`, [`#53`](https://github.com/arelplane/harbormaster/issues/53)). They also include area `Rules` (`I41`), first-class `HIN` craft identity (`I42`), and pending `Depth` projections (`I42`). Servers and clients never guess values from free text.
- **Global vessel count on `People` ([`#180`](https://github.com/arelplane/harbormaster/issues/180)):** The `People` directory counts all global `vessels` owned by each identity, rather than only municipality usage. Issue [`#180`](https://github.com/arelplane/harbormaster/issues/180) adds the `removed_at IS NULL` filter. The query runs inside `WithTenantTx` with forced row-level security (`RLS`) and returns only the integer count.
- **Usage-rooted vessels and typed evidence:** The `Vessels` directory reads only vessels linked through `tenant_vessel_usage` ([`docs/architecture/vessels.md`](../architecture/vessels.md)). `Residency` (`I39`) reads only configured fields or verified [`evidence_records`](../../backend/internal/db/schema.sql) ([`#193`](https://github.com/arelplane/harbormaster/issues/193)). It keeps `false` and `0` distinct from `unknown` (`—`).
- **Waitlists and areas (`I40`, `I41`):** Waitlists compute full-queue rank by `waitlisted_at` before filtering or paging ([`docs/architecture/applications.md`](../architecture/applications.md)). Area `Waiting` counts wait for per-field queues in [`#4`](https://github.com/arelplane/harbormaster/issues/4) and never copy permit-wide waitlist counts.
- **Bulk actions and review gates (`I29`, `I33`):** The server resolves recipients, invoices, and mooring permissions inside `WithTenantTx` from selected IDs or active filters. Bulk invoice sends (`I29`, [`#218`](https://github.com/arelplane/harbormaster/issues/218), [`#239`](https://github.com/arelplane/harbormaster/issues/239)) require an explicit review step before saving. Bulk inspection logs (`I33`, [`#249`](https://github.com/arelplane/harbormaster/issues/249), [`#255`](https://github.com/arelplane/harbormaster/issues/255)) also require review before saving.

See [`schema.sql`](../../backend/internal/db/schema.sql), [`docs/architecture/people.md`](../architecture/people.md), [`docs/architecture/maps.md`](../architecture/maps.md), and [`docs/architecture/inventory.md`](../architecture/inventory.md) for the verified tables and query boundaries.

## 6. Open questions

1. Does the town print the mooring number as the permit number?
2. One mooring waitlist, or one per rate class? Does a person keep their place after declining?
3. When does the mooring permit year run, and should reports use the fiscal year?
4. Who owns mooring tackle, and what happens to it when a permit ends? *(Settled in `#159`: the former permit holder keeps owning the tackle until someone sells or removes it. Ending a permit never transfers tackle ownership automatically.)*
5. Can a trust, an LLC or two people hold a permit together?
6. Which Event types may a holder see on their own records?
