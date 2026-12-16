# Applications and permits

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Applications / lifecycle (built)

Boater apply-for-a-mooring + the review lifecycle (`internal/applications`).

- **Tables** (tenant-scoped, RLS forced): `permit_applications` (was `mooring_applications`,
  renamed in migration 0025; kind `point`/`claim_existing` (nullable; migration 0030 collapsed
  the old `claim_box` kind into `point`),
  status, requested_point, mooring_field_id (renamed from `claim_box_id` in 0030), mooring_id, note, **+ intake fields:
  applicant_phone, vessel_name, vessel_type, vessel_loa_ft** — migration 0019) +
  `permit_application_events` (was `mooring_application_events`; status history + audit).
- **Human-readable reference numbers (migration 0039):** every application carries
  `permit_applications.application_number integer NOT NULL` — a **per-tenant monotonic** sequence
  (NOT reset per year), `UNIQUE(tenant_id, application_number)`. Displayed as the `reference`
  string **`{submission_year}-{NNNN}`** (e.g. `2026-0001`, `2026-0002`, … `2027-0003`) via the
  pure `applicationReference(createdAt, n)` helper (`internal/applications`). **Assigned at submit**
  (`Submit` calls the RLS-scoped `NextApplicationNumber` = `MAX(application_number)+1` inside the
  same `WithTenantTx`; the UNIQUE constraint is the backstop against a low-volume submit race — a
  documented accepted limitation, no locking, like the burst-apply race) and **backfilled** for
  existing apps (0039 `ROW_NUMBER() OVER (PARTITION BY tenant_id ORDER BY created_at, id)`). The
  `reference` rides on the **`Application`/`QueueApplication`/`AdminApplicationDetail`** DTOs +
  OpenAPI schemas and is shown on the HM queue (`AdminApplications`), the application detail header
  (`PermitRecord`, "Application 2026-0001"), and the boater "My applications"
  (`MyApplications`). **Display-only — the UUID stays the routing key** (no lookup-by-number).
- **Unification (in progress, migration 0025):** mooring applications are generalizing into
  a generic permit-application system. 0025 renamed the tables, added `permit_type_id`
  (**NOT NULL** — every application references a permit type), `field_values jsonb`, and
  `permit_spot_id`, relaxed `kind` to nullable, and migrated status `assigned → granted`.
  **Moorings are the built-in "Mooring permit type"** (`permit_types.spatial_mode='mooring'`,
  GL code `4000-MOORING`, seasonal): 0025 seeds one per existing tenant + backfills existing
  applications; `permits.Service.SeedMooringType` (idempotent, RLS-scoped via `WithTenantTx`)
  seeds one for every newly-created tenant — `platform.Service.Create` calls it **after** the
  tenant tx commits (separate connection ⇒ FK needs the tenant row visible; a seed failure
  doesn't roll back tenant creation). `applications.Service.Submit` looks up the tenant's
  Mooring type (`GetMooringPermitTypeID`) to populate `permit_type_id`. The dev/prod seeds
  (`backend/seed/*.sql`) also seed the Mooring type for the directly-inserted demo tenants.
- **Granted permit instances (`permits` table, migration 0025 steps 7–8; tenant-scoped, RLS
  forced):** the granted outcome of an application — `id, tenant_id, permit_type_id,
  application_id (nullable, ON DELETE SET NULL), holder_user_id (NOT NULL), permit_number,
  status (active|expired|revoked), period_start/period_end (date, nullable), field_values
  jsonb, mooring_id (nullable), inventory_unit_id (nullable; was `permit_spot_id` until 0079), created_at`. 0025 **backfills one
  active permit per already-granted, owned mooring** (`moorings.status='assigned' AND
  owner_user_id IS NOT NULL`; holder = the owner, mooring_id = the mooring). Queries live in
  `queries/granted_permits.sql` (`CreatePermit`, `ListPermitsByHolder`, `ListPermitsForTenant`
  — both JOIN the type name + the unit's path label; `UnitHasActivePermit` since 0079). **B2 wires the
  write side: granting an application creates one `permits` row** (see "Grant creates a permit
  instance" below); the read side (`/permits/mine`) is B3. Migration backfill is covered by
  `TestMigrationBackfillsGrantedPermits` (`internal/platform/seed_mooring_test.go`).
- **Permit conditions (migration 0146, issue #490):** `permits` stores `standard_conditions` and `special_conditions` (`text NOT NULL DEFAULT ''`, at most 5000 characters each), separate from `permits.conditional`. Granting (`Assign` or waitlist offer-accept) or issuing (`IssueForCustomer`) snapshots `permit_types.standard_conditions` onto `permits.standard_conditions` in the grant transaction and stores optional `specialConditions` on `permits.special_conditions`. Grant and welcome emails include non-empty conditions via `email.Render`. [`PermitRecord.tsx`](../../web/src/record/PermitRecord.tsx) shows non-empty conditions via `RecordConditions` for both customers and admins, and hides empty blocks. [`AdminReview.tsx`](../../web/src/record/AdminReview.tsx) and [`IssuePermitPage.tsx`](../../web/src/issue/IssuePermitPage.tsx) collect optional `specialConditions`.
- **Required intake (Slice 1):** every application requires name, email, phone, vessel
  name, vessel type, and LOA (ft). `Service.Submit` enforces presence (→ 400); phone +
  vessel are per-application snapshots, name/email live on the `users` account. The apply
  form (`ApplyPanel`) collects them; the admin queue (`GET /admin/applications` →
  `AdminApplications`) shows them. *(Roadmap: this is slice 1 of the mooring-application
  expansion — next: HM approval workspace w/ map + permit #, mooring info popups, counter-proposal + notifications.)*
- **State machine** (`statemachine.go`, single source of truth): `submitted →
  under_review → approved → granted`, with `rejected`/`withdrawn` off-ramps; illegal
  transitions are 409. Every transition writes an event. **Single terminal Approve = grant
  (no approve-then-grant two-step, no required Start review).** `submitted → granted`,
  `under_review → granted`, and `approved → granted` are all allowed — the HM grants
  **directly from `submitted`** (the only grant gate is `CanTransition`; nothing in the grant
  path assumes `approved`). The HM's choices on a pending app are **(1) Approve as-is, (2)
  Propose changes (moorings), (3) move the pin then Approve** — all terminal except Propose.
  **Approve** is the one button: a mooring places/assigns the mooring at the current pin
  (requested point, or the HM-dragged "approve with changes" point); a non-mooring issues the
  permit with an optional permit number. The `approve` endpoint + the `approved` status are
  **retained only as the waitlist offer-accept landing state** (a mooring offer-accept routes
  to `approved`, from which the HM Approves→grants); `under_review` still exists (a declined
  proposal returns there) but is no longer a forced step.
### Public waitlists (issue #36)

`/waitlists` is an unauthenticated municipality page. It uses `/public/waitlists` and
`/public/waitlist?permitTypeId=…`. Both routes require an enabled `public_waitlist_settings`
row for the resolved municipality (`false` by default until staff turn it on in
`/console/permits?tab=waitlists` via `GET`/`PUT /admin/waitlist/settings`). Setting
`PUBLIC_WAITLIST_ENABLED=false` turns the routes off server-wide as a kill switch.

Queries use `WithTenantTx`, explicit tenant predicates, and RLS. The response projects
`position`, `applicantName` (from `identities.display_name`, never email), `vesselName`,
`vesselLengthFt`, and `waitingSince` (UTC RFC3339). It never includes email, phone, street
address, profile JSON, or application/person identifiers.

Migration `0148_public_waitlist_defaults` sets the default `suppressed` flag to `false` so
waitlisted entries publish without applicant opt-in when `/waitlists` is active. Staff
can suppress whole rows or redact individual fields (`applicantName`, `vesselName`,
`vesselLengthFt`, `waitingSince`) from `/console/permits?tab=waitlists` via the audited
`PUT /admin/applications/{id}/public-waitlist` endpoint. Suppressed entries keep their
FIFO queue positions; the public queue can have gaps. Closed permit types with queued
entries remain discoverable.

Town policy and rollout details are recorded in [`docs/public-waitlist-rollout.md`](../public-waitlist-rollout.md).

### Capacity-driven waitlists

Per-permit-type capacity + waitlist policy on `permit_types` (two independent axes), the
auto-waitlist routing in `Submit`, the FIFO offer cycle, revoke-to-free-a-slot, and the
boater/HM availability reads. Schema landed across migrations 0026/0028; the legacy
`waitlist_open` boolean was **dropped in migration 0029** — `waitlist_mode` is the source of truth.

- **Statuses (migration 0026):** two application statuses beyond the base lifecycle —
  `waitlisted` (queued on a permit type) and `offered` (a spot opened; accept/decline window).
  Transitions: `submitted`/`under_review` → `waitlisted`; `waitlisted` →
  `offered`/`under_review`/`rejected`/`withdrawn`; `offered` → `granted` (non-mooring accept) /
  `approved` (mooring accept) / `waitlisted` (decline-stay) / `withdrawn` (decline-leave). 0026
  also adds `permit_applications.waitlisted_at timestamptz` (FIFO ordering, indexed by
  `(permit_type_id, waitlisted_at)`); `moorings.status='assigned'` is a separate enum, untouched.
- **Per-type policy (migration 0028):** the catalog carries two independent axes plus an
  auto-offer flag and a waitlist fee, all `NOT NULL` with defaults, all threaded through
  `ListPermitTypes`/`CreatePermitType`/`UpdatePermitType` (Create plain values, Update `sqlc.narg`
  COALESCE partials), the `PermitType` DTO + `CreateInput`/`UpdateInput`, and the `PermitType` +
  `PermitTypeInput` OpenAPI schemas (output always-present; input optional with server defaults):
  - **`capacity_mode`** (`unlimited|fixed|inventory`) + **`capacity`** (int ≥ 0): how many can be
    sold. `unlimited` → never full; `fixed` → at most `capacity` active permits; `inventory` →
    the quantity of the places under the type's linked inventory nodes (requires
    `spatial_mode='inventory'`; see "Inventory", "The quantity of a place"). **A type with
    `spatial_mode='inventory'` always has `capacity_mode='inventory'`** (the server sets it on
    save; migration 0115 set it on the existing types), so a type and its places never give two
    quantities. **"Sold" = active permits only** (`InventoryCapacityForType`).
  - **`waitlist_mode`** (`none|always|when_full`): the waitlist policy. `none` → no waitlist
    (full ⇒ sold out); `always` → every new application queues; `when_full` → queue only once at
    capacity. (This replaced the old `waitlist_open` boolean: `always` is the old "open"
    behavior.)
  - **`waitlist_auto_offer`** (bool): when a slot/spot frees (e.g. a revoke), automatically offer
    it to the next in line.
  - **`waitlist_fee_cents`** (migration 0027): fee charged when an application auto-joins the
    waitlist (0 = none; see "Configurable waitlist fee").
  - Create/update **validation** (400): `when_full` requires `capacity_mode ∈ {fixed,inventory}`;
    `inventory` requires `spatial_mode='inventory'`; `fixed` requires `capacity ≥ 1`; `waitlistFeeCents ≥ 0`.
- **Auto-waitlist routing (in `Submit`):** `Submit` resolves the type's
  `waitlist_mode`/`capacity_mode`/`capacity` (via `GetActivePermitType` / `GetMooringPermitTypeID`,
  both select the policy columns) and decides whether the NEW application sells or queues. Compute
  `full := permitTypeFull(...)` — `unlimited`→never; `fixed`→ active permits
  (`CountActivePermitsForType`) ≥ `capacity`; `inventory`→ taken units (`CountTakenUnitsForType`) ≥
  active units under the linked nodes (`CountUnitsForType`). Then by `waitlist_mode`: `always` → waitlist; `when_full` →
  waitlist iff `full`; `none` → if `full` return the **`ErrSoldOut`** sentinel (→ **409**, the same
  apply-handler arm as spot/mooring-unavailable), else sell normally. A waitlisted application is
  created at `status='waitlisted'` + `waitlisted_at=now()` with the INITIAL event written directly
  as `NULL → waitlisted` (not a `submitted→waitlisted` hop). Field + spatial validation STILL run
  (a waitlisted mooring app validates its requested point) and a **waitlisted inventory application is
  allowed a nil `inventoryUnitId`** (the type is full — the unit is assigned at grant); but a
  waitlisted `claim_existing` does **NOT** reserve the target mooring (`ClaimMooringIfAvailable` is
  skipped) — multiple boaters may waitlist the same spot; placement/reservation happens when a spot
  is offered. The applicant gets a waitlist-confirmation email (`sendWaitlisted`); admins are NOT
  notified. The HM **Waitlist** action (`OpenWaitlistForApplication`) sets the type's
  `waitlist_mode='always'`. A burst-apply race beyond capacity is an accepted, documented
  limitation (no reservation locking). Covered by `capacity_e2e_test.go` (none/fixed sold-out 409;
  when_full waitlists after grant; always always waitlists; unlimited/none never full; inventory
  units waitlist/sold-out).
- **Offer cycle (`internal/applications/waitlist.go`, `queries/waitlist.sql`):**
  FIFO position + the HM offer → applicant accept/decline → auto-advance loop. All methods run in
  one `WithTenantTx`, each transition writes an event.
  - **Position** is by `waitlisted_at` (status ∈ {waitlisted, offered} = "in line"). `WaitlistPosition`
    returns 1-based `pos` + `sz`; the `Application`/`QueueApplication`/`PermitView` DTOs carry
    `waitlistPosition`/`waitlistSize`, populated (via `waitlistInfo`) only for in-line statuses, null
    otherwise (wired into `ListMine`/`Queue`/`Get`/`GetPermitRecord`). On `ListMine` and `Queue`, `Application` and
    `QueueApplication` also return nullable `waitlistedAt` when status is `waitlisted` or
    `offered` and `waitlisted_at` is set; missing timestamps remain `null`.
  - **HM actions** (`auth.RequireAdmin`): `POST /admin/applications/{id}/waitlist` (`Waitlist`:
    submitted|under_review → waitlisted, restamps `waitlisted_at=now()`, sets the type's
    `waitlist_mode='always'`; NO retroactive sweep),
    `POST /admin/applications/{id}/offer` (`Offer`:
    waitlisted → offered, emails the applicant), `POST /admin/permit-types/{id}/offer-next`
    (`OfferNext`: offers the top **waitlisted** app via `NextWaitlisted` …`FOR UPDATE SKIP LOCKED`;
    no-op if empty), `GET /admin/waitlist?permitTypeId=…` (`ListWaitlist` → ordered `WaitlistEntry`s).
  - **Applicant actions** (`RequireTenant`+`RequireAuth`, `requireOwner`→403): `POST
    /applications/{id}/accept-offer` (`AcceptOffer`: mooring type → `approved` so the HM finalizes
    placement+permit in the workspace, else → `granted` which mints the permit) and `POST
    /applications/{id}/decline-offer {stay}` (`DeclineOffer`: `stay:true` → back to `waitlisted` via a
    **status-only** `SetApplicationStatus` that does NOT touch `waitlisted_at`, so FIFO position is
    preserved; `stay:false` → `withdrawn`). These are **distinct** from the counter-proposal
    `/accept`+`/decline` routes.
  - **Auto-advance:** any decline (stay or leave) offers the next-in-line in the SAME tx — selected
    **before** the declining app is flipped (so a decline-to-stay can't re-offer itself), with a
    **system** actor (`actor_user_id` NULL, `actor_kind='system'`; the offer event is written by
    `offerTx`, not the `transition` helper which requires a real admin id).
  - **Mooring-release gating:** `reservedMooring(status, kind)` gates `ReleaseMooring` in
    `Withdraw`/`transition`(reject) — a `claim_existing` leaving from **waitlisted/offered** never
    reserved the target (the waitlist path defers the reservation), so it must NOT release (that
    would free a different app's legit reservation). Only non-waitlist-flow claim_existing apps release.
- **Configurable waitlist fee (`internal/permits`):** the catalog
  carries `waitlistFeeCents` on the `PermitType` DTO + `PermitTypeInput` (threaded through
  `Create`/`Update` exactly like `priceCents` — Create takes an int, Update a `*int` COALESCE
  partial-update; `ListPermitTypes`/`CreatePermitType`/`UpdatePermitType` all carry it). Create/
  update validate `waitlistFeeCents >= 0` (negative → 400). This is the HM-facing way to set
  `permit_types.waitlist_fee_cents` (migration 0027) that the auto-waitlist `waitlist_fee`
  charge reads via `GetPermitTypeWaitlistFee` — the builder field drives the charge. **Web:**
  the permit-type builder (`pages/AdminPermitTypes.tsx`) has a **Waitlist fee (USD)** input
  (dollars↔cents, mirrors Price) that round-trips via create/update.
- **Status emails (Slice 2):** `sendStatus` (`internal/applications/email.go`) emails the applicant
  on `waitlisted` (HM waitlist action) and `offered` (offer/auto-advance) — best-effort, branded
  per-municipality, like the other status arms. *(Forward note: the recurring **waitlist-maintenance
  fee is Slice 3** — still out of scope / future work.)*
- **Counter-proposal (Slice 4a):** the HM can **propose** a different location (→ `proposed`,
  storing `proposed_point` + `proposed_permit_number`, migration 0022); the applicant
  **accepts** (→ `granted` at the proposed point, snapshotting vessel/holder/permit) or
  **declines** (→ back to `under_review`). Endpoints: admin `POST …/propose {point,permitNumber?}`;
  applicant `POST /applications/{id}/{accept|decline}` (own application; `ErrNotOwner`→403).
  Grant's snapshot + permit-creation logic is shared (accept reuses it). Applicant sees the proposal on
  `/applications` (`proposedPoint` on the DTO) with Accept/Decline.
- **Atomic submit:** `Service.Submit` runs resolve/create-applicant + placement
  validation (reusing the `spatial` `ValidateMooringPoint` query) + insert + the
  conditional `available→applied_for` flip — all in ONE `WithTenantTx`, so
  double-claims are guarded (a racing second `claim_existing` → 409). The flip is gated on
  the non-waitlisted path (see "Auto-waitlist routing" above).
- **Generic permit submit (B1):** `Submit` works for ANY permit type, not just moorings.
  The request may carry `permitTypeId` + `fieldValues` (custom-field values keyed by the
  field's UUID) + `inventoryUnitId` (was `permitSpotId` until 0079). **Back-compat:** no `permitTypeId` → the tenant's built-in
  Mooring type (the existing map "Get a mooring" flow is unchanged and sends none). The
  resolved type's `spatial_mode` drives spatial handling: `mooring` → the existing
  point/claim_existing `kind` switch (+ the mooring-only phone/vessel intake
  requirement, gated on this mode); `inventory` → a required `inventoryUnitId` that the type
  must sell (`UnitSoldByType`: an active unit with no retired ancestor, under a linked node;
  else `ErrUnitNotSold`, 400 `field: inventoryUnitId`) and that has no active permit
  (`UnitHasActivePermit`) else `ErrSpotUnavailable` (409 "That spot was just taken. Choose
  another.", `field: inventoryUnitId`);
  `none`/`area` → no spatial selection stored. **Field values** are validated by
  `ValidateFieldValues(defs, values)` (`internal/fields/fields.go`: required present,
  select∈options, numeric/date/boolean/address/document checks — invalid → `400 ErrorResponse`
  with `field: "custom.<id>"` or `"hm.<id>"`) and stored on
  `permit_applications.field_values` (jsonb). Missing or invalid email, profile (`profile.<key>`),
  vessel (`vesselId`, `vesselName`, `vesselType`, `vesselLoaFt`), and mooring (`point`,
  `mooringId`, `kind`) inputs also return structured `400 ErrorResponse { message, field }`.
  Placement failures return `422 ValidationResult` with `message` and `field: "point"`
  (or `"inventoryUnitId"` for `no_available_spot`). Sentinels: `ErrInvalidPermitType` (400),
  `ErrUnitNotSold` (400), `ErrSpotUnavailable` (409).
- **Grant creates a permit instance (B2):** granting an application (`POST
  /admin/applications/{id}/grant`, renamed from `…/assign`) inserts one `permits` row inside
  the same grant `WithTenantTx` (atomic with the status flip + side-effects). `transition`
  loads the type's `spatial_mode` + `billing_period` (`GetPermitTypeGrantInfo`) and branches:
  `mooring` → the existing create/assign mooring logic runs unchanged, capturing the new
  mooring id; `inventory` → re-checks `UnitSoldByType` (the unit may be retired or unlinked
  since submit → `ErrUnitNotSold` 400) and the **authoritative double-grant guard**
  `UnitHasActivePermit` *inside the tx* (two pending apps for one unit: first grant wins, second
  → `ErrSpotUnavailable` 409). The partial unique index `permits_active_unit_key` is the
  backstop: `mapCreatePermitErr` maps its violation to `ErrSpotUnavailable` too; `none`/`area` → permit only. `permits.go`'s `grantPermit` then writes the row: holder =
  applicant, `permit_type_id`, `application_id`, snapshotted `field_values`, status `active`,
  `period_start = today`, `period_end = addPeriod(today, billing_period)` (one_time → NULL;
  daily/weekly/monthly +1d/7d/1mo; seasonal +6mo; annual +1yr — pure `time.AddDate`), and the
  `mooring_id` (mooring) or `inventory_unit_id` (inventory) target. Covered by `TestPermitApplyE2E`
  (none-grant creates an active permit; two apps for one unit → first 204, second 409). The handler
  maps `ErrSpotUnavailable` → 409 (same as illegal transition).
- **Granted-permit reads (B3):** boaters list their permits at authed `GET /permits/mine`
  (holder-scoped: RLS to the tenant + `holder_user_id = me`), the HM lists the tenant's
  permits at admin `GET /admin/permits`. Both return `[Permit]` (`permitTypeName`, status,
  `permitNumber`, `periodStart`/`periodEnd` as `YYYY-MM-DD` or null, `fieldValues` object,
  nullable `spotLabel`/`mooringId`) via `ListPermitsByHolder`/`ListPermitsForTenant` (JOIN
  permit_types; `spotLabel` = the unit's path label, "Town Beach › Rack 3 › Slot 7"). Service: `Service.ListMyPermits`/`ListTenantPermits`
  in `applications/permits_read.go`. The **admin** read (`ListPermitsForTenant` only — it
  `LEFT JOIN users`) additionally carries the holder's identity + the source application:
  optional `holderUserId`/`holderEmail`/`holderName` (nullable) + nullable `applicationId` on
  the `Permit` schema (ADDITIVE — `permitToAPI` populates them only when present, so the
  holder-scoped `/permits/mine` path omits them). Covered by `TestPermitApplyE2E` (holder A sees
  both grants active; user B sees none; admin sees the tenant's two **with holder/application
  ids**, `/permits/mine` omits them; non-admin → 403).
- **Boater permit detail read (`GET /permits/{id}`):** holder-scoped single-permit read
  (`RequireTenant`+`RequireAuth`) → a **`PermitDetail`** schema = the `Permit` fields **plus**
  the permit type's `priceCents` + `billingPeriod` and the source application's vessel snapshot
  (`vesselName`/`vesselType`/`vesselLoaFt`, nullable). Backed by `GetPermitForHolder`
  (`queries/granted_permits.sql`, `WHERE pm.id=$1 AND pm.holder_user_id=$2` + `JOIN permit_types`
  + the unit's path label + `LEFT JOIN permit_applications`) → `applications.Service.GetMyPermit`
  (`permits_read.go`, `WithTenantTx`; `pgx.ErrNoRows` → `ErrNotFound` → **404** when the id isn't
  the caller's). Handler `GetMyPermit` (`internal/api/application_handlers.go`, `permitDetailToAPI`).
  Powers the boater permit page. Covered by `TestPermitApplyE2E` (holder gets the detail incl.
  permit #, period, spot, type price/period; another user → 404; unknown id → 404; unauth → 401).
- **A person with no record in the town (issue #263).** The personal reads answer empty for a
  signed-in person who has nothing in the town: `GET /applications/mine`, `/permits/mine`,
  `/invoices/mine` and `/charges/mine` return an empty list, and `GET /me/account` returns the
  zero account. An item route (`/permits/{id}`, `/permits/view/{key}`, renew, the application
  messages and read mark, the invoice payment routes, the checkout routes) answers 404. The
  owner actions (withdraw, accept and decline a proposal or an offer) answer 403. 401 means
  only "no session". These calls never create a record. The first application creates it.
  Test: `no_record_e2e_test.go`.
- **Permit show page (`web/src/record/PermitRecord.tsx`, `/permits/:key`, "Permit", `RequireAuth`):**
  the **one canonical, read-only** record page for a permit, reachable from anywhere a permit or
  permit number appears — it **replaced the boater-only `MyPermit.tsx`**. Served by **`GET
  /permits/view/{key}`** (`tenancy.RequireTenant`+`auth.RequireAuth`; handler `GetPermitView` +
  `applications.Service.GetPermitRecord` in `permit_view.go`, mapper `permitRecordToAPI`).
  **`:key` resolves a permit NUMBER first, then a UUID** (a permit id, a granted permit's source
  application id, or — if still ungranted — the in-progress application itself), so **the page
  spans the application→permit lifecycle as ONE record** (`phase` = `application` | `granted`;
  granted = immutable). **Authorization:** a tenant admin (`IsAdminHere`) sees ANY record in the
  tenant; otherwise the viewer must be the holder/applicant — unknown key OR unauthorized → **404
  (no leak)**. The `PermitView` DTO carries `phase`, `permitId`/`applicationId`, `reference`
  (application phase), permit number, status, conditional, period, **`location`** (`{kind:
  mooring|spot|none, label, point}`; a granted spot's `point` is on the unit's own shape, else on
  the nearest group above it with a shape, else ""), vessel snapshot, holder name + **email (holder/admin)**,
  **`approvedByName`** (best-effort — the admin actor on the grant event, `GetGrantApprover`),
  labeled `fieldValues`, the record's **`charges`** + **`balanceCents`** (composed via
  `billing.Service.ListForPermitRecord`, matched by permit id OR application id), and the
  **renewal state** (`renewable`/`renewableNow`/`renewalGraceDays`, granted phase) that drives the
  holder **Renew** button (`POST /permits/{id}/renew`). **Enrichments (built):** the DTO also carries
  **`appliedAt`** (the original application date/time — the 3 `GetPermitViewBy*` queries alias
  `a.created_at`, the application phase uses its own `created_at`), the permit type's
  **`priceCents`/`billingPeriod`** (the expected cost, shown as a permit-fee / estimated-cost line —
  granted JOINs `pt.price_cents`; the application phase loads it via `GetPermitTypeGrantInfo`), the
  **`insurance`** policy linked to the application's vessel (`PermitInsurance` — granted LEFT JOINs
  `vessels`→`insurance_policies`; the application phase loads it via the new `GetVesselInsurance`;
  rendered as an Insurance section with an **Expired** badge), and (application phase only)
  **`outstanding`** — the required-to-approve applicant-profile fields not yet satisfied (e.g. an
  insurance document), computed in `enrichApplicationView` over the profile schema/values, and
  **`waitlistPosition`/`waitlistSize`** (populated in `enrichApplicationView` when the status is
  `waitlisted` or `offered`, and shown in `RecordDetails.tsx` as `Waitlist position: #X of Y` for
  both customers and staff). The page
  renders an amber **"Outstanding requirements"** section that the **holder** fixes **inline** (a
  shared `DynamicField` per item → `PUT /me/profile` → refetch); for an admin viewing someone else's
  application it's a **read-only** list (editing would touch the admin's own profile). The page shows
  a **read-only locator map** (`LocationMap`, a `HarborMap` thumb) for a granted permit with a
  location point — a mooring, or an inventory spot with a shape on its path (the jsdom
  carve-out; test `api/permit_spot_point_e2e_test.go`). Before 2026-10-24 a spot sent no point,
  so no inventory permit showed the map. **Apply hand-off:** a logged-in boater placing a mooring on the map (`ApplyPanel`)
  **redirects to `/permits/{applicationId}`** on submit (instead of an inline toast) — so they land on
  this page to verify info, see cost, and finish any `outstanding` requirements; anonymous applicants
  keep the email-confirmation flow (no session yet). The map step stays minimal (spot + vessel +
  only-still-missing required-to-submit profile fields); required-to-approve items (insurance, etc.)
  surface on this page. **Reachability:**
  `MyApplications`' "My permits" rows, the HM `AdminPermits` permit number, and the granted-status
  email CTA (`permitLink` → `/permits/{id}`) all point here; the legacy **`/account/permits/:id`
  redirects to `/permits/:id`** (a `RedirectPermit` route, keeps old email links working). The
  webui `routeTable` carries `/permits/:key` ("Permit"). The holder-scoped `GET /permits/{id}`
  (`PermitDetail`) is retained but unused by the page. The page also renders the **correspondence
  thread** (`RecordThread`) whenever the record has a linked application, so a message/
  request-info email CTA lands somewhere the applicant can read AND reply. The page also
  renders an **Activity** section: `PermitView.activity` is a read-only composition of
  `permit_application_events` (status + audit), `payments` (`succeeded`, `refunded`,
  `processing`, and failed bank payments with `ach_failed_at`), `payment_refunds` and
  `email_messages` **and the messages** (`application_messages`), **oldest first** — one
  conversation, rendered by `RecordHistory` (convention #20) — one plain sentence each
  (`applications.ListPermitActivity` → the pure `composeActivity` in `activity.go`; queries
  `ListPaymentsForPermitRecord`/`ListRefundsForPermitRecord`/`ListEmailMessagesForRecord`,
  matched by permit id OR application id like the charges; a failed bank payment also matches
  through its `checkout_invoice_id`, because a later payment takes its re-owed lines). Nothing
  is written. **"The applicant paid" vs "the harbormaster recorded" is decided by `channel`**
  (`online` vs `offline`), never by `method == "card"` — a bank payment is the applicant's.
  **Bank payments:** processing → "Paid $X by Bank •••• 6789 (clearing)"; cleared → "Paid $X
  by Bank •••• 6789"; returned → TWO lines: the original "Paid …" at its time, and "Bank
  payment of $X failed" (system, at `ach_failed_at`, detail "The fee is due again. The permit
  stays active."). `CardLabel` names `us_bank_account` "Bank" (web `cardLabel` mirrors it). **A card
  refund is recorded twice and must show once:** the payment row's `status='refunded'` is
  the authority, so a `succeeded` `payment_refunds` row on an already-refunded payment is
  skipped; an in-flight row reads "in progress", a succeeded component on a not-yet-refunded
  payment is a partial (timed by `created_at`, because a re-delivered webhook bumps
  `updated_at`), failed/canceled rows are omitted, and several partials that add up to a
  full refund fold into one "Refunded" line. Actors are `applicant | harbormaster | system`
  (the events table says `admin`; a resident reads "harbormaster"). **What only an admin
  sees:** the handler passes `IsAdminHere()` as `forAdmin`. That flag adds email delivery
  telemetry ("Delivered · Opened ×2 · Link clicked"). It also adds the harbormaster's
  free-text notes on status transitions, and a harbormaster name that is only an email
  address. Gate on the ACTION, not the actor. The audit actions (revoke, renew, assign
  number) write their notes in code, and those notes belong to the holder. But a renewal is
  stamped with the applicant actor, and an assigned number with the admin actor. The web
  (`PermitRecord`) renders the sentences as an `<ol aria-labelledby>` list with a dot per kind;
  `actorLabel` says "You" for the holder's own actions, and the page has ONE
  `viewerIsHolder` check (`me.email === view.holderEmail`, which the server sends to every
  viewer it lets in). Test:
  `record/PermitRecord.personal.test.tsx` (MSW + RTL — granted/application phases, owner-email gating, pending
  number, Renew, the correspondence thread + reply box, the activity list, 404).
- **Admin console — one tabbed hub for the permit lifecycle (`web/src/pages/AdminConsole.tsx`,
  `/admin/permits`, "Permits & applications", `RequireAdmin`).** The former separate
  `/admin/applications` (review queue) and `/admin/permits` (registry) pages were **merged into one
  console** with four tabs (URL `?tab=`, default `queue`): **Queue** (applications awaiting a
  decision — the QueueRow list + Approve/Waitlist/Reject) · **Permits** (the registry, see below) ·
  **Waitlists** (per-type offer-to-next) · **Payments** (the charges ledger). Tab badges: Queue =
  apps awaiting review, Permits = permits pending a number (`/admin/permits/pending-count`). The
  **admin side menu has ONE nav entry** "Review Applications" → `/admin/permits?tab=queue`
  (open-count badge) — the old separate "Review applications"/"Payments"/"Permits" links are gone.
  **Legacy `/admin/applications` redirects** to `/admin/permits?tab=queue` (preserves older
  bookmarks; `notifyAdmins` now links directly to `/admin/permits/{applicationId}`, and
  `PermitRecord` back/after-action nav points at the console too). The queue tab + the registry/waitlists/payments are the same code as before, just
  composed as tabs (the duplicate "Granted permits" list that used to live on the queue page was
  removed — it's the Permits tab now). **One record, one card, one page.** An application is a permit that is not
  approved yet: the same record changes state, gets a permit number when approved, and carries
  its payments. The console loads `GET /admin/applications` + `GET /admin/permits` once and
  builds one **`HMRecord`** per record (`web/src/lib/records.ts`, `buildRecords`, pure +
  unit-tested; a permit with no source application — a pre-0025 backfill — becomes its own
  record). Both tabs render the shared **`RecordCard`** (`web/src/ui/RecordCard.tsx`): who, type,
  reference, permit number, period, spot, a status badge (the permit's status once granted,
  else the application's), "Pending #", "Conditional", a **payment badge** (`PaymentBadge`: Not
  billed / $X due / Paid / Refunded / Cancelled) and a **"Next:"** line (brand color when the
  harbormaster must act). **The whole card is one link** (a stretched `absolute inset-0`
  `<Link>` whose `aria-label` names the type, number or reference, and person) to the record's
  **admin** URL **`/admin/permits/{permit number, else application id}`** (always the admin record
  page, even for the admin's own permit — see the record page below); `RecordActions` (Approve with an
  inline permit number, Waitlist, Reject, Assign #, Revoke) sit above it (`relative z-10`).
  **The Queue tab is three columns by who acts next** (`web/src/lib/queueLane.ts`, pure +
  unit-tested): **Needs your action** (submitted/under_review/approved → "Decide…", an ACTIVE
  permit whose bank payment failed → "Payment failed: follow up or cancel" [checked FIRST, before
  the number and payment cases], and an ACTIVE permit with no number → "Assign a permit
  number"), **Payment required** (an issued
  permit with money owed → "Payment required: $X due ($Y paid)" — a permit CAN be issued before
  it is paid; it stays valid and sits here), and **Waiting on others** (awaiting_applicant,
  proposed, offered, waitlisted). A finished record leaves the queue. The Queue badge counts
  only the first column. **Each card states the money at a glance** (`FeeLine` in
  `RecordCard`): "Fee $720.00 · $200.00 paid · $520.00 due", or "Estimated fee $720.00" before
  billing. `QueueApplication.feeCents` is the billed fee (owed + paid lines, card fees
  excluded) or, before billing, the estimate from `billing.PermitFeeCents` over the type's
  pricing and the vessel (`feeEstimated`); `paidCents` is what is paid toward it.
  `QueueApplication` carries `permitNumber`/`permitStatus` (null before a grant) plus
  `paymentState` + `balanceCents`, computed by `ListApplicationsForQueue` (LATERAL joins to the
  latest permit and the record's charges, matched by application id OR permit id) through
  `billing.StatusForLines` — the same precedence as the permit page, so a refunded permit is
  never "Paid". **`QueueApplication.paymentFailed`** is true when the record has an OWED line
  whose `payment_id` names a payment with `ach_failed_at` (a returned bank debit keeps that
  link); a later payment overwrites `payment_id`, which clears it. `HMRecord.paymentFailed`
  carries it, and the registry has a **"Payment failed"** facet. Test: `AdminConsole.test.tsx` (queue actions, the card link, the two columns
  with payment badges and the badge count, tab switch to the registry).
- **The Permits tab lists one joined record per application and permit (`RecordsRegistry`, `web/src/pages/AdminPermits.tsx`).**
  Applications in review, waitlisted, rejected, and withdrawn records sit beside active, expired, and
  revoked permits (including backfilled permits without an application). `GET /api/v1/admin/permits/directory`
  ([directory_permits.go](../../backend/internal/api/directory_permits.go),
  [permits_directory.sql](../../backend/queries/permits_directory.sql)) joins each application with
  its granted permit inside `WithTenantTx` before searching, filtering (`type`, `stage`, `year`),
  computing view counts (`Needs your action`, `Payment due`, `Active`, `Ending in 30 days`, `All`),
  and paging in `25`-row pages without exposing private charges arrays or application questionnaire answers.
  `RecordsRegistry` uses `IndexPage`, `useIndexUrlState`, server filter metadata, `390 px` phone cards,
  inline quick actions, and table preferences under list key `"permits"`
  ([table_preferences.go](../../backend/internal/api/table_preferences.go)). Existing unpaged endpoints
  `GET /admin/applications` and `GET /admin/permits` stay intact. Test: `AdminPermits.test.tsx` and
  `directory_permits_e2e_test.go`.
  `POST /api/v1/admin/permits/directory/export` ([export_permits.go](../../backend/internal/api/export_permits.go),
  [permits_export.sql](../../backend/queries/permits_export.sql)) streams matching or selected permits rows through
  [`internal/csv.Serve`](../../backend/internal/csv/export.go) inside `WithTenantTx`. The export uses the same
  unified identity, search, filter, view, and sort rules without pagination. When the caller sends `selectedIds`,
  the query matches both `application_id` and `permit_id` on the unified set, so each linked record appears once
  and bypasses the default `needs_action` view. The allowlist includes only the ten data columns (`record`,
  `holder`, `type`, `stage`, `payment`, `term`, `location`, `vessel`, `season`, `rateClass`) and rejects `actions`
  or unknown keys with `400`. `season` and `rateClass` stay blank until those schemas exist. The export never
  writes audit or feed entries and excludes private application answers, notes, and raw ledger line charges.
  Test: `export_permits_e2e_test.go`.
- **The harbormaster's record page (`record/PermitRecord.tsx`).** One page for a record at every
  stage, reached at `/admin/applications/:id` AND at **`/admin/permits/:key`**, where
  `PermitRecord` resolves the key (permit number, else a UUID) through the same holder-or-admin
  scoped read (`RequireAdmin`, `<PermitRecord asAdmin />`): it always
  renders `PermitRecord` for the record's application, the admin's own record included.
  `/permits/:key` is the personal URL: the holder's own page (an admin holder included, who also
  gets an "Open the admin view of this record →" link); an admin who is not the holder gets a
  notice with a link to the admin URL, never the admin data (convention #20). The admin console
  links to the admin URL; My permits to the personal one. Anyone else gets 404. The page adds
  **`RecordPermitPanel`** ("Permit & payments"): the permit number (or an inline **Assign #**),
  status, period, **Revoke permit**, the payment badge, and every invoice as the shared
  **`InvoiceRow`** (`invoice/InvoiceRow.tsx`, with `InvoiceAdminActions`: record a payment, void, resend, refund). Before
  approval it says the record is not a permit yet and shows the estimated fee. The old
  History card is now **`RecordHistory`** (`web/src/record/RecordHistory.tsx`, the same section
  the boater reads), which carries the admin-only detail. Approve and Reject stay on the
  record and reload it (they used to jump back to the queue). The record is read with the same
  `GET /permits/view/{key}` the boater's page uses.
- **Revoke + grant auto-assign (`internal/applications/revoke.go`):**
  the HM revokes an active permit to free its slot/spot via admin `POST /admin/permits/{id}/revoke`
  (`auth.RequireAdmin`, **200 + `RevokeResult {refundedCount, refundedCents}`**; unknown → 404,
  non-active → 409 `ErrorResponse`, non-admin → 403). **Revoke with or without refund:** the
  body `{refund: true}` also refunds, in full, every succeeded payment that paid for the permit
  (`ListRefundablePaymentsForPermit`). The handler checks them first
  (`finance.PaymentsForPermitRefund`: a card payment needs a configured provider → 503, a card
  payment with a partial dashboard refund → 409), so a refusal changes nothing. It then revokes,
  THEN refunds each payment. Revoking first keeps the fee refunded, because the ledger re-owes a
  fee only for a permit that is still active. If a refund fails after the revoke, it answers 409
  "The permit is revoked, but N of M refunds failed" and the refund can be retried from the
  invoice. Without `refund` the payments stand. **`POST /admin/permits/{id}/refund
  {cancelPermit}`** is the same sequence from the money's side: it refunds every payment on the
  permit (409 when nothing paid is standing) and, with `cancelPermit`, revokes first. Both
  endpoints run ONE handler helper, `revokeOrRefundPermit`. **The web offers Refund and Revoke
  side by side through ONE control, `PermitActions` (`web/src/ui/PermitActions.tsx`)**, on the
  record card and the record page. Both open the shared **`ActionMenu`**
  (`web/src/ui/ActionMenu.tsx`), which the invoice's per-payment `RefundMenu` also uses, so
  every consequential money-and-permit choice looks and behaves the same. Refund: "Refund only"
  (the permit stays active and goes back to unpaid) / "Refund and cancel the permit". Revoke:
  "Revoke and refund" (only when something paid is standing) / "Revoke without refund". **The
  menu opens IN the page flow** (`basis-full` in the card's wrapping action row) and pushes the
  card taller. It is never a floating popover: the first version was, and a neighboring card's
  `relative z-10` action row drew over it. `Service.RevokePermit`
  runs in one `WithTenantTx`: `GetPermitForRevoke` (404 if absent) → guard `status='active'` (else
  `ErrIllegalTransition`/409) → `RevokePermit` (`status='active'`-guarded flip to `revoked`, freeing
  the slot so `CountActivePermitsForType`/`UnitHasActivePermit` drop) → **void any still-owed
  charges on the permit** (`VoidOwedChargesForPermit` — a revoked permit carries no outstanding
  balance; already-paid charges stand, refunds out of scope) → write an audit
  `permit_revoked` event. If the type's
  `waitlist_auto_offer` is true (`GetPermitTypeWaitlistAutoOffer`), the freed slot is **auto-offered**
  to the top waitlisted applicant in the SAME tx (`NextWaitlisted` + `offerTx`, system actor; no-op on
  an empty waitlist); false → the HM offers manually. **Grant auto-assigns a unit:** a waitlisted
  `spatial_mode='inventory'` application carries no chosen unit (none was free at submit), so granting it
  (the `transition` `inventory` branch) calls `NextAvailableUnit(permitTypeID)` (tree order: the positions of the
  ancestors along the path, root first, then the root name, then `created_at` — so every slot of
  Rack 1 comes before Rack 2; active, not taken, under the linked nodes) — found → that unit is used; none →
  `ErrInvalidPlacement` (422). `grantPermit` takes a `spotID *uuid.UUID` param (defaults to the
  app's own `inventory_unit_id`; the auto-assigned unit overrides it) so the chosen unit reaches
  `CreatePermit`. Apps that picked a unit at submit are unchanged. Covered by
  `TestRevokePermitE2E` (revoke frees a fixed-1 slot; auto_offer true→offered / false→waitlisted;
  grant of a waitlisted inventory app auto-assigns the freed unit; re-revoke 409, unknown 404, non-admin 403;
  revoking a priced permit voids its owed charge).
- **Permit expiration engine (slice 3a, `internal/applications/expiration.go`):** a **daily sweep**
  expires lapsed permits, drives mooring statuses through grace→expired, and hands a freed mooring to
  the next waitlisted applicant. **Migration 0042** widens the moorings `status` CHECK with four new
  statuses — **`expired_reserved`** (permit in its renewal grace window; mooring still reserved),
  **`expired`** (permit fully lapsed, no taker; visible on visitor and admin maps), and **`removed`/`derelict`**
  (set by HM buttons in slice 3b, not the sweep) — and adds **`permit_applications.offered_mooring_id`**
  (`uuid REFERENCES moorings(id) ON DELETE SET NULL`): the exact freed mooring handed to a waitlisted
  applicant. (Down: rewrite new-status moorings → `inactive` before narrowing the CHECK, mirroring 0026/0037.)
  - **`ProcessExpirations(ctx, tenantID, today)`** runs in ONE `WithTenantTx` (RLS), **idempotent**, and
    is pure-`today`-driven (injectable for tests). `ListExpiringPermits` = active permits with a non-null
    `period_end` joined to their type's `renewable`/`renewal_grace_days`/`spatial_mode` (+ `mooring_id`/
    `inventory_unit_id`/`permit_type_id`). For each: `graceEnd = period_end + (renewable ? grace_days : 0)`.
    **today ≤ period_end** (still valid / just renewed) → an `expired_reserved` mooring goes back to
    **`assigned`** (`SetMooringStatus`; via `GetMooringStatus` guard, idempotent), and if the
    permit is renewable and within `renewalLeadDays` (30 days) of `period_end` with a holder email,
    queues one tracked `renewal_notice` email. **period_end < today ≤
    graceEnd** (in grace) → an `assigned` mooring → **`expired_reserved`**; the permit stays `active`,
    and if the holder has an email, queues one tracked `renewal_warning` email. Both renewal emails
    render post-commit through `email.Render` with a Chart magenta (`#C8197C`) button linking to
    `/permits/<id>` and record rows in `email_messages` (checked per term via `HasPermitEmailForTerm`
    so repeated sweeps send no duplicates). **today > graceEnd** (lapsed) → **`ExpirePermit`** (`status='active'`-guarded flip to `expired`), then
    free the spot: a **mooring** permit → `offerFreedMooring` (offered → mooring `applied_for`; no taker →
    mooring **`expired`**); an **inventory** permit → `offerTopWaitlisted` (the unit auto-assigns at grant); a
    **none/area** permit → `offerTopWaitlisted`. Returns the processed count.
  - **`SweepAllTenants(ctx, today)`** lists tenants via the non-RLS `store.Queries().ListTenants` and runs
    `ProcessExpirations` per tenant (best-effort: log + continue on error). A **daily ticker** in
    `cmd/server/main.go` (a goroutine: run once on startup, then a 24h `time.Ticker`; non-blocking;
    errors logged) drives it. The ticker is untested-by-design (the tested logic lives in the service).
  - **Manual run:** `POST /admin/permits/run-expiration-sweep` (`auth.RequireAdmin`) → `{processed}` runs
    `ProcessExpirations` for the current tenant (`time.Now().UTC()`); non-admin → 403.
  - **Exact-spot hand-off (`offerFreedMooring` in `waitlist.go`):** offers the EXACT freed mooring to the
    next `NextWaitlisted` applicant — stamps `offered_mooring_id` + flips to `offered` (`OfferFreedMooring`),
    sets the mooring `applied_for`, writes a **system** offer event (`actor_kind='system'`), emails the
    applicant; empty waitlist → no-op. **`AcceptOffer`** branches: when the offered app has
    `offered_mooring_id` (an exact-spot offer) it grants **directly at that mooring** (`acceptFreedMooringOffer`):
    `AssignExistingMooring` (→ `assigned`, owner = applicant, **empty `permit_number` ⇒ pending**), mint the
    permit with `mooring_id = offered_mooring_id` + empty number + the conditional-profile gate, point the
    app at the inherited mooring, `ClearOfferedMooring`, status → `granted`, and `notifyAdminsPermitNeedsNumber`
    so the HM assigns the new number. The non-exact-spot mooring accept (→ `approved`) and non-mooring accept
    (→ `granted`) paths are unchanged. **`DeclineOffer`** with an `offered_mooring_id` **re-offers that same
    freed mooring** to the next in line (`offerFreedMooring`); no taker → mooring `expired`; the declining
    app's pointer is cleared (`stay` → waitlisted preserving FIFO, `leave` → withdrawn).
  - **Visitor-map visibility (updated in issue `#159`):** Both **`ListPublicMoorings`** and
    **`ListMoorings`** return all mooring statuses (`available`, `applied_for`, `assigned`,
    `inactive`, `expired_reserved`, `expired`, `removed`, `derelict`) so visitor maps show
    `expired`, `removed`, and `derelict` moorings instead of hiding them.
  - **Tests:** migration 0042 up/down reversibility (`internal/db/migrate_expiration_test.go`); the sweep
    e2e (`internal/api/expiration_sweep_e2e_test.go`, injected `today`): grace→`expired_reserved`+renew→
    `assigned`; lapsed-no-waitlist→permit `expired`+mooring `expired` (visible on public `/map`); lapsed+
    waitlist→exact-spot `offered` (mooring `applied_for`)→accept grants at it with a pending number→decline-
    stay re-offers the same mooring to the next; idempotent re-runs; non-mooring lapsed+waitlist→
    `offerTopWaitlisted`; plus the manual endpoint (200 + processed count + actually expires; non-admin 403).
### Mooring state, tenure, and tackle lifecycle (issue `#159`)

PierKeeper separates a mooring's physical state from its permit tenure and keeps tackle ownership explicit.

- **Physical state (`moorings.physical_state`):** Stores one of `unknown`, `planned`, `set_in_service`,
  `out_of_water`, `damaged`, `derelict`, or `removed`. New moorings default to `unknown`. Migration `0135`
  leaves uncertain legacy `moorings.status` rows as `unknown` instead of inventing installed tackle, and
  maps only `derelict` and `removed`.
- **Tackle ownership:** When a permit expires or is revoked, the former permit holder keeps owning the
  tackle until someone sells or removes it. Ending a permit never transfers tackle ownership automatically.
- **Visitor map visibility:** `ListPublicMoorings` (`GET /api/v1/map`) and the frontend map layers keep
  `expired`, `removed`, and `derelict` moorings visible with distinct shape and color cues.
- **Hybrid mooring fields:** `moorings` stores queryable attributes as nullable fixed columns
  (`use_class`, `season`, `rated_capacity_ft`, `transient_use`) and town-defined fields (such as `bottom`)
  in `field_values jsonb` validated by `backend/internal/fields/fields.go`.

| Lifecycle event | Permit tenure (`moorings.status` / `permits.status`) | Physical state (`moorings.physical_state`) | Tackle ownership | Visitor map visibility |
|---|---|---|---|---|
| `applied_for` placeholder | `moorings.status` is `applied_for`; application is pending | `planned` or `unknown` until set in the water | No tackle installed yet | Visible as amber dot |
| `available` mooring | `moorings.status` is `available`; no active permit | `unknown`, `planned`, `set_in_service`, or `out_of_water` | Town or seller keeps owning existing tackle until sold or removed | Visible as green open ring |
| `assigned` mooring | `moorings.status` is `assigned`; `permits.status` is `active` | Typically `set_in_service` (or `unknown` for legacy rows) | Current permit holder owns tackle (unless municipal tackle) | Visible as blue dot with vessel and permit summary |
| Renewal | `moorings.status` moves from `expired_reserved` back to `assigned`; `permits.status` stays `active` | Unchanged by renewal (`set_in_service` or `unknown`) | Holder keeps owning tackle | Visible (`expired_reserved` orange or `assigned` blue) |
| Revocation | `permits.status` becomes `revoked`; spot frees per Admin action | Unchanged by revocation | Former holder keeps owning tackle until sold or removed | Visible with updated status cue |
| Expiration | `permits.status` becomes `expired`; `moorings.status` becomes `expired` or `applied_for` (if offered) | Unchanged by expiration (stays as recorded) | Former holder keeps owning tackle until sold or removed | Visible (`expired` gray ring or `applied_for` amber dot) |
| Moved tackle | Tenure follows the permit and mooring record (`assigned` or `available`) | Updated by Admin or inspection (`set_in_service`, `out_of_water`, `removed`, `derelict`) | Owner keeps tackle unless sold or removed | Visible with updated point and status/shape cue |

- **Dated mooring tenure (`mooring_tenure_history`, migration `0169`, `internal/applications/tenure.go`, `queries/mooring_tenure.sql`):**
  Every mooring grant, counter issue (`counter_issue`), waitlist exact-spot offer acceptance (`offer_accept`), renewal (`renewed` / `renewal`), expiration sweep (`expired`), and revocation (`revoked`) writes or closes a dated row in `mooring_tenure_history` inside the same `WithTenantTx` transaction without changing `moorings.physical_state`.
  - **Concurrency guard:** `ClaimMooringIfAvailable`, `AssignExistingMooring`, `AssignPointMooring`, `ReleaseMooring`, and `DeleteAppliedForMooring` check that no active tenure row (`ended_recorded_at IS NULL`) exists. The partial unique index `idx_mooring_tenure_active_mooring` prevents concurrent active tenures; `RenewPermit` maps a tenure conflict to `ErrNotRenewable` (`409`).
  - **Idempotency and clamping:** Repeated `ProcessExpirations` sweeps skip already expired permits, check `HasActiveMooringTenure` before offering a freed mooring, and write no duplicate tenure rows or Logbook events. `CloseActiveMooringTenureForPermit` clamps `ended_at` to `started_at` when a permit `period_end` predates `started_at`.
  - **Actor attribution:** `resolveTenureActor` records the town `users.id` and `identity_id` for a town member, leaves `*_user_id` as `NULL` and records the Superuser's `identity_id` when a platform Superuser acts without a town record or impersonates a town member (`feed.WithImpersonator`), and leaves both `NULL` for system sweeps.
  - **Tests:** `internal/applications/tenure_test.go` and `internal/applications/mooring_tenure_lifecycle_test.go`.

- **Pending the HM's permit number (`internal/applications/assign_number.go`):** the HM assigns a permit
  number at grant, but **boater-driven grants** — a boater accepting a waitlist **offer** (non-mooring →
  granted directly) or a counter-proposal the HM left without a number — happen with the HM absent, so they
  grant with an **empty `permit_number`**. An **empty `permit_number` on an active permit = "pending a
  number"** (DISTINCT from `permits.conditional`, the profile flag — no new column). When `transition`'s
  grant arm resolves `permit == ""` AND `actorKind != "admin"` (the HM-grant requirement stays
  `actorKind=="admin"` only), it flags `needsNumber` and, **post-commit** (best-effort, like the other
  emails), calls `notifyAdminsPermitNeedsNumber(ctx, tenantID, holderName, typeName)`
  (`internal/applications/email.go`, mirrors `notifyAdminsReplied` — emails the municipality's active
  admins, no button). The permit stays `active` and counts toward capacity. The HM finalizes via admin
  `POST /admin/permits/{id}/assign-number {permitNumber}` (`auth.RequireAdmin`, 204; empty → 400; already
  numbered / unknown → 409 — the guarded update fills only an empty number). `Service.AssignPermitNumber`
  (one `WithTenantTx`): `AssignPermitNumber` (`UPDATE permits SET permit_number=$2 WHERE id=$1 AND
  permit_number='' RETURNING mooring_id, application_id`; 0 rows → `ErrIllegalTransition`/409); when the
  permit targets a mooring, **mirrors the number onto the mooring's `permit_number` + map `label`**
  (`SetMooringPermitNumber` — the permit number IS the mooring's name); audits `permit_number_assigned`
  on the source application (convention #11). The **`GET /admin/permits/pending-count`** endpoint
  (`auth.RequireAdmin`, `{count}`, mirrors `open-count`; `CountPendingPermitNumber` =
  `status='active' AND permit_number=''`) feeds the **Permits** nav-link badge. Covered by
  `TestPendingPermitNumberE2E` (boater offer-accept on a none-mode type → numberless active permit;
  pending-count ≥1; assign → 204 + number set + count drops; empty → 400; already-numbered → 409;
  non-admin → 403) + `TestAssignPermitNumberMooringE2E` (numberless mooring grant via a numberless
  proposal → assign also sets the mooring `permit_number`+`label`).
  **Web:** `AdminPermits.tsx` renders a **"Pending #"** amber badge + an inline **Assign #** input/button
  (`POST …/assign-number` → refetch) for a numberless active permit; `Harbor.tsx`'s Permits nav link gets
  a pending-count badge (the `badge` field generalized to `"open" | "pendingPermits"` so both nav badges
  coexist); `MyApplications.tsx`'s granted-permit row shows **"Permit # pending"** (muted) until the HM
  assigns it (auto-appears on refetch). The webui `routeMeta` is unaffected (no new pages).
- **Generalized application DTOs (B3):** `Application` + `QueueApplication` now also carry
  `permitTypeName` + `fieldValues` (the `ListMyApplications`/`ListApplicationsForQueue`/
  `GetApplicationForAdmin` queries JOIN `permit_types` for the name; `field_values` jsonb →
  JSON object), so the unified UI can render any permit type's submitted answers.
- **Submit confirmation goes to every applicant:** anonymous, auto-joined, and a logged-in
  resident alike get the "application received" email (asserted in `permit_activity_e2e_test.go`).
- **Seamless apply:** anonymous applicants supply an email → unclaimed account
  (`GetUserByEmail`/`CreateUserAccount`); the confirmation email points them at
  `/reset` to claim. Authenticated tenant users skip the email step.
- **Mooring-status interplay:** BOTH mooring kinds reserve a mooring at submit (non-waitlist
  path) so the pending spot is **visible to everyone on the map** (amber `applied_for` + swing
  circle) and the placement validator blocks conflicting nearby applications (the `too_close`
  term considers ALL moorings regardless of status). `claim_existing` submit flips the target to
  `applied_for`; **`point` submit CREATES a placeholder `applied_for` mooring** at the requested
  point (`CreateAppliedForMooring`, sized from the vessel LOA, auto-labeled), linked via
  `mooring_id`. **grant**: `point` flips that same mooring to `assigned` **in place** (moving its
  geom to the HM's final point — `AssignPointMooring`; no second row) when one was reserved, else
  (a waitlisted point app reserved nothing) creates one (`CreateAssignedMooring`); `claim_existing`
  assigns the target (owner = applicant). **reject/withdraw**: a `point` placeholder is **deleted**
  (`DeleteAppliedForMooring`, guarded `status='applied_for'`) so the spot frees; a `claim_existing`
  target is **released** to `available` (`ReleaseMooring`). Helpers: `reservedMooring` (claim_existing)
  + `pointReserved` (point), both false for waitlisted/offered. **Self-exclusion:** `ValidateMooringPoint`
  takes a nullable `exclude_mooring_id` (the app's own placeholder) so grant/propose re-validation of a
  point doesn't report `too_close` against itself; all other callers pass NULL (no exclusion).
- **Permit number = the mooring's name (built):** the HM **must** assign a `permitNumber` at grant for
  EVERY type incl. moorings — the workspace shows a **required** permit-number input for all types and
  the queue's quick-**Approve** reveals an inline permit-number input → Grant. Server-enforced: the
  grant arm rejects an empty number with **`ErrPermitNumberRequired` → 400**, but ONLY on the HM grant
  (`actorKind=="admin"`) — boater-driven grants (accepting a counter-proposal / waitlist offer) carry
  the number the HM set earlier (`proposed_permit_number`) or none and are NOT blocked. For moorings the
  grant sets the mooring's **`label` = the permit number** (so it's the mooring's name on the map marker
  — `AssignPointMooring`/`AssignExistingMooring` `label = CASE WHEN $3<>'' THEN $3 ELSE label END`;
  `CreateAssignedMooring` uses the permit number as the label, falling back to "Mooring N"). The
  applied-for placeholder keeps its "Mooring N" label until grant. **Permit numbers are unique per
  tenant** — **migration 0058** adds a **partial unique index** `permits_tenant_number_key` on
  `(tenant_id, permit_number) WHERE permit_number <> ''` (pending/blank numbers exempt; the
  migration pre-checks for existing non-blank duplicates), so a permit number addresses exactly one
  permit (the `/permits/{number}` show-page key). A duplicate number at **grant** → **`ErrPermitNumberTaken`
  → 409** (`grantPermit` maps the unique violation via `pgerr.IsUniqueViolation`); at **assign-number**
  a collision updates 0 rows → the existing `ErrIllegalTransition` → 409.
- **Approval workspace (Slice 2):** **grant** accepts an optional moved `point` (the HM's
  final location, re-validated → 422) + a `permitNumber`; the mooring snapshots the
  applicant's vessel (name/type/LOA), holder name, and permit number (moorings columns,
  migration **0021**).
- **Consolidated HM application view (built):** `GET /admin/applications/{id}` returns a rich
  **`AdminApplicationDetail`** (NOT the queue's `QueueApplication`) — assembled by
  `applications.Service.GetDetail` in one `WithTenantTx`: the application + the **applicant
  account** (`userId, displayName, email, phone, accountStatus, emailVerified, createdAt`) + the
  **full linked vessel** (via `permit_applications.vessel_id`, read holder-agnostically by
  `GetVesselForAdmin` — `GetVesselForUser` minus the `user_id` filter; tenant RLS is the boundary)
  **incl. its insurance policy** + the frozen `vesselSnapshot` + the **event/audit history**
  (`ListApplicationEvents`, the `permit_application_events` timeline finally surfaced) + the
  **message thread**. The web **`/admin/applications/:id`** page (`record/PermitRecord.tsx`,
  default export `PermitRecord`) is now **one consolidated page for ALL permit types** (the
  mooring map is a panel shown only for mooring kinds; non-mooring apps grant on this page — the
  queue's inline-grant was removed). Sections: header (type · `StatusBadge` · submitted date),
  status/type-aware action bar, applicant (+ a **View user →** link to `/admin/users/{userId}`),
  full vessel + insurance (Expired badge), application + **labeled** custom answers (resolved via
  the permit-type fields map — never a raw UUID), placement (map), correspondence, history. The
  queue (the console Queue tab, `AdminConsole.tsx`) links every row to the detail page.
- **HM↔applicant message thread + request-info + `awaiting_applicant` status (built):**
  `application_messages` (tenant-scoped, RLS forced — migration **0037**: `author_role ∈
  {hm,applicant,system}`, `body`, FK `ON DELETE CASCADE`). The HM posts a plain message (`POST
  /admin/applications/{id}/messages`, emails the applicant) or **requests info** (`POST
  /admin/applications/{id}/request-info {body}` — one tx: posts the message + transitions to the
  new **`awaiting_applicant`** status + emails the applicant). The message + request-info emails
  **deep-link to the EXACT application** — `applicationLink(host, meta.ApplicationID)` →
  `/permits/{applicationID}` (the permit show page resolves the application UUID), NOT the
  `/applications` list, so the CTA lands on the record's correspondence thread. The applicant
  reads/replies **owner-scoped** (`GET`/`POST /applications/{id}/messages` — `requireOwner` → 403)
  via the shared **`web/src/record/RecordThread.tsx`** (the message thread + reply box,
  extracted from `MyApplications` and reused on the permit show page — convention #15); shown on
  `MyApplications.tsx` (with an amber "the harbormaster requested more information" highlight) **and
  on `PermitRecord`** whenever the record has a linked application; an
  applicant reply on an `awaiting_applicant` app **auto-bounces it to `under_review`** (recorded
  with `actor_kind='system'`, like the waitlist auto-advance). **EVERY applicant message emails the
  active admins** — a reply to a request-for-info uses `notifyAdminsReplied` ("replied … back under
  review"); a PROACTIVE message (any other status, no bounce) uses `notifyAdminsApplicantMessage`
  ("new message") — so the HM is never left unnotified (previously only the request-info reply
  emailed). Both go through the shared `emailActiveAdmins` helper (the de-duplicated
  list-active-admins → render → send path behind every `notifyAdmins*`). `awaiting_applicant`
  was added to the `statemachine.go` `allowed` map (submitted/under_review → awaiting_applicant;
  awaiting_applicant → under_review/approved/rejected/waitlisted/withdrawn) and to the
  `permit_applications_status_check` (0037 up widens it; **the down rewrites orphaned rows to
  under_review before narrowing** — mirrors 0026). It is **not** added to
  `CountOpenApplications` (it reads as "waiting on the boater," not needs-action). All mail is
  best-effort (a failure never rolls back the tx).
- **Email** (Postmark via `Mailer`) on submit/approve/reject/grant/propose; best-effort.
  The **granted** status email carries a **"View your permit" CTA** linking straight to the
  holder's permit page — `transition` captures the minted `grantedPermitID` and threads it +
  the request `base` into `sendStatus`, which builds `<base>/permits/<id>` via the
  `permitLink(base, permitID)` helper (sibling of `resetLink`; the permit show page resolves the
  UUID). The base is the town's base URL, for example `https://pierkeeper.com/provincetown`.
  A handler passes the request base (`baseFrom(ctx)`). Code with no request (a webhook, a worker)
  uses `tenantBase(ctx, tenantID)`, which builds from `tenancy.BaseURL`. `base` is threaded through the
  transition methods (`Approve`/`Reject`/`StartReview`/`Accept`/`Decline`/`Assign`/`AcceptOffer`,
  via `adminAppTransition` passing `baseFrom(ctx)`); non-grant arms pass `base=""`/`uuid.Nil` so
  the button is omitted. Asserted by `transition_test.go` (`capMailer` captures the granted
  email's HTML + text both containing `/account/permits/`).
  Transactional copy **names the permit type** (e.g. "Your Kayak rack application…", "New
  Kayak rack application") rather than hardcoding "mooring" — `Submit` captures the type name
  (from `GetActivePermitType`/`GetMooringPermitTypeID`, both now select `name`) and the
  transition/propose flows read it off the loaded application (`permit_type_name`); empty →
  "permit" (`typeNameOr` in `applications/email.go`).
- **Boater Apply read (B4):** public `GET /apply/permit-types` (`tenancy.RequireTenant`,
  auth optional → 404 at the apex) lists **all active** permit types — including the built-in
  `mooring` type (the web Apply page renders that as "apply via the map") — each with its
  custom `fields` and, for `spatial_mode='inventory'` types, the **`inventory`** tree (the
  linked subtrees, active nodes only, with open/total counts; units carry `status open|taken`,
  traits and geom; never a holder — `inventory.LoadSnapshot` reads ONE `Snapshot` per request and
  `Snapshot.ForType` builds each type's tree from it). Served by `permits.ListApplyPermitTypes`
  (one `WithTenantTx`, per-row via the shared `assembleApplyPermitType` helper). Schema:
  `ApplyPermitType` (reuses `PermitField`; carries `slug` for deep-linking — see the by-slug
  reads in "Permit types"). A single active type is also fetchable at
  `GET /apply/permit-types/by-slug/{slug}`.
- **Availability on the Apply read (B2, capacity-waitlists):** each `ApplyPermitType` also
  carries **live availability** (read-only, computed under the same tenant tx): `waitlistMode`/
  `capacityMode` (passthrough), `available` (remaining count ≥ 0; **null = unlimited/unbounded**),
  `soldOut` (true iff at capacity — sold = active permits only), and `state` (`open | waitlist |
  closed`). `state` maps the waitlist policy to the boater action: `always` → always `waitlist`
  (everyone queues, matching capacity-aware Submit); `when_full` → `waitlist` when full else
  `open`; `none` → `closed` when full else `open` (`soldOut`/`available` are set from the
  capacity snapshot independent of policy). The admin catalog read (`GET /admin/permit-types` →
  `PermitType`) gains the matching HM-facing counts: `sold` (active permits for fixed/unlimited,
  taken units for inventory), `capacityTotal` (the "X of N" denominator — `capacity` for fixed,
  active units under the linked nodes for inventory, **null for unlimited**), and `waitlistCount` (applications in line —
  `waitlisted` or `offered`). Both reads use a shared `computeCapacity`/`availabilityState`
  helper in `internal/permits` (sold = active-permit semantics matching Submit's `permitTypeFull`)
  over `CountActivePermitsForType` + `Count{Units,TakenUnits}ForType` (0079) + a new `CountWaitlistedForType`
  count query (N small counts per type, acceptable for catalog sizes). No behavior change.
- **HM notifications (Slice 4b):** every new submission also emails the municipality's
  active admins (branded, links to the review queue); `GET /admin/applications/open-count`
  returns the count of open applications (submitted/under_review/proposed) for the in-app
  badge on the admin's "Review applications" link (`Harbor.tsx`).
- **Endpoints:** public `POST /applications` (`tenancy.RequireTenant`, auth optional),
  authed `GET /applications/mine` + `GET /permits/mine` + `GET /permits/{id}` (holder-scoped
  `PermitDetail`) + **`GET /permits/view/{key}`** (the read-only permit show record — by number
  or UUID, holder-or-admin scoped; see "Permit show page") + `POST /applications/{id}/withdraw` +
  `POST /applications/{id}/{accept-offer|decline-offer}` (waitlist offer responses, B2) +
  **`GET`/`POST /applications/{id}/messages`** (owner-scoped thread read/reply),
  admin `GET /admin/applications` + `GET /admin/applications/{id}` (the rich `AdminApplicationDetail`) +
  `GET /admin/permits` + `GET /admin/permits/pending-count` (active permits awaiting an HM number) +
  `POST /admin/permits/{id}/revoke` (frees a slot + optional auto-offer) +
  `POST /admin/permits/run-expiration-sweep` (manual expiration sweep → `{processed}`) +
  `POST /admin/permits/{id}/assign-number` (fills a numberless/pending permit + mirrors the mooring label) +
  `GET /admin/waitlist?permitTypeId=…` +
  `POST /admin/applications/{id}/{start-review|approve|reject|grant|waitlist|offer}` +
  **`POST /admin/applications/{id}/messages`** (plain HM message) + **`POST
  /admin/applications/{id}/request-info`** (`{body}` → `awaiting_applicant` + email) +
  `POST /admin/permit-types/{id}/offer-next` (B2) (grant body:
  `{point?, permitNumber?, note?}`; grant also creates the `permits` row — see "Grant creates
  a permit instance").
- **Web:** the map's **"Get a mooring"** activates apply mode — click inside a **green mooring
  field** to place a new mooring at a validated `point`, or click an existing mooring to
  `claim_existing` it (the old `claim_box` kind was collapsed into `point` in migration 0030;
  the contract no longer carries `claimBoxId`). **Swing-circle apply (built):** every harbor map
  renders **every existing mooring's faint swing circle** (a `mooring-circles` Turf-polygon layer
  beneath `moorings-pt`, drawn by `renderHarborLayers`, sized by each mooring's `reservedRadiusM ??
  defaultReservedRadiusM`) so the field looks "full of boats." A new mooring is **the one pin**
  (`HarborMap`'s `pin` + `onPinMove`, `useMapPin`): a draggable marker + live swing circle,
  sized by the server-returned `radiusM` (a local `loaFt×0.3048+5` preview shows before the
  response) and **recolored green/red** from the two-sided `valid`. The HM **`PermitRecord`**
  proposed pin (`AdminReview`) is the same pin, sized from the application's `vessel.loaFt` +
  `settings.mooringSwingAllowanceM`. The admin **harbor-settings** panel (`AdminHarbor`) has a
  **"Swing allowance"** input that round-trips `mooringSwingAllowanceM` through
  `PUT /admin/harbor/settings`. Circle geometry is a pure `web/src/lib/circle.ts`
  `circlePolygon(lng,lat,radiusM)` (`@turf/circle`, unit-tested). **Placing:** with `onPick` set the
  canvas shows a **crosshair cursor**; **dragging is live**: the circle redraws every frame and
  `onPinMove` is called throttled (`web/src/lib/throttle.ts` `trailingThrottle`, 120 ms) so
  validity/radius/depth re-check continuously, then once more with the exact position on drop.
  A **live depth readout** (`DepthReadout`, top-center) shows the surveyed depth under the
  pointer whenever `settings.hasDepthSurvey`: `useDepthProbe` throttles `mousemove` and reads
  `GET /map/depth-at` itself (latest wins; a failure → null), and a tap or a pin drag reads it
  too; "No depth data" off-coverage. (MapLibre cursor/drag/hover wiring is the jsdom carve-out;
  `trailingThrottle` is unit-tested and the `DepthReadout`/`DepthLegend` rendering is
  RTL-tested in `map/HarborMap.test.tsx`.) `/applications`
  (`pages/MyApplications.tsx`, the boater's **single lifecycle view "My permits & applications"** —
  ONE place to follow a permit from apply → review/Q&A → fees → granted → expired/revoked. It fetches
  `GET /applications/mine` + `GET /permits/mine` + `GET /charges/mine` and renders, top to bottom:
  a **balance-due banner** (when `balanceCents > 0`), the conditional-profile prompt, an **"In
  progress"** section (in-flight applications — non-terminal: a granted app is excluded since it has
  become a permit; each card carries the status-specific UI + the message thread + its fees), then
  **permits grouped by status into per-state sections** (`permitGroups` → "Active/Expired/Revoked
  permits", each a whole-row `Link` to `/permits/{number||id}`), then an **"Other charges"**
  catch-all (fees not tied to a shown item, linkified), else a single empty state →
  `/apply`. **Every application and permit is its own `RecordCard`** (the admin console's card,
  `mode="personal"`: the heading is the permit type, not the person; spaced cards, not one
  bordered list), built by `web/src/lib/myRecords.ts` (`myApplicationRecord`/`myPermitRecord`,
  pure + unit-tested) from the record's own charges: one **payment badge** + a **fee line**
  (part-payments summed; the card processing fee and refunded/void lines excluded;
  `paymentStateForCharges` mirrors the server's `billing.StatusForLines`), a **"next" line in the
  holder's words** (brand-colored when they must act), and a **Make payment** button that opens
  the payment panel in the card when something is owed. Offer/proposal Accept/Decline sit in the card's `actions`, the thread in
  its `footer` (both above the whole-card link). The per-line fee list is gone from these cards —
  the record page and the invoice hold the detail; `ChargeLines` now renders only "Other charges"
  (fees not tied to a shown item).
  Each in-progress application card shows its `permitTypeName` (any permit type), status, and the
  counter-proposal accept/decline UI; the whole card links to `/permits/{id}`. **Waitlist UI (Slice 2, C1 — built):**
  a `waitlisted` app shows a violet "Waitlisted — #{waitlistPosition} of {waitlistSize}"
  line; an `offered` app renders a highlighted emerald offer card with three actions —
  **Accept** (`POST /applications/{id}/accept-offer`; message branches on `kind`: mooring →
  "harbormaster will finalize", else "permit has been granted"), **Decline (stay on the list)**
  and **Decline (remove me)** (`POST /applications/{id}/decline-offer {stay}`), all via a
  `respondOffer` helper distinct from the `proposed`-flow `respond`). **The HM review queue (`/admin/applications`,
  the console Queue tab in `pages/AdminConsole.tsx`) is unified across ALL permit types**, not just moorings: each
  row shows `permitTypeName`, applicant + status, and the submitted `fieldValues` rendered with
  human labels (resolved via a flat `Map<fieldId,{label,type}>` built by flattening every
  `GET /admin/permit-types` type's globally-unique `fields`). **Single terminal Approve = grant:
  the queue's per-row Approve action GRANTS directly** (empty-body `POST
  /admin/applications/{id}/grant`, NOT `/approve`) — grants as-is at the requested point for
  moorings / issues the permit for non-mooring types; a **409** (incomplete applicant profile or
  spot race) flashes "Open the application to grant conditionally or complete the applicant's
  profile." and doesn't change status. There is **no Start-review** action and **no separate
  approved→Grant link** (the old "Grant on map →"/"Open to grant →" block was removed). Per-status
  queue actions: `submitted`/`under_review` → **Approve / Waitlist / Reject**, `approved` →
  **Approve / Reject**. The row still links to the detail/workspace for review-then-(approve /
  propose changes / move the pin). **An application is a mooring app iff its `kind` is non-empty** —
  mooring apps keep the map workspace (`/admin/applications/{id}` → `record/PermitRecord.tsx`:
  map + all submitted info + a draggable "proposed" pin with live validity); the workspace action
  bar is the single terminal **Approve** (mooring → "Approve & place mooring" at the current pin;
  non-mooring → "Approve & issue permit" with an inline optional permit-number field), plus
  **Propose changes** (moorings), **Reject**, **Waitlist**, and **Grant conditionally** when the
  profile is incomplete. The queue page also shows a lightweight **"Granted permits"** list from
  `GET /admin/permits` (type name,
  permit #, status badge, period, spot label). **HM waitlist controls (Slice 2, C2 — built):**
  the `submitted`/`under_review` action rows add a **Waitlist** button (`POST
  /admin/applications/{id}/waitlist`); a `waitlisted` row shows "#{waitlistPosition} of
  {waitlistSize}" and an `offered` row shows "awaiting applicant response". Below the queue a
  **"Waitlists"** section lists every permit type whose `waitlistMode !== "none"` (from `GET
  /admin/permit-types`) and, for each, the ordered entries from `GET
  /admin/waitlist?permitTypeId={id}` (position · displayName/email · status badge) with an
  **Offer to next** button (`POST /admin/permit-types/{id}/offer-next`, disabled when empty);
  all waitlist fetches fold into the page's `load()` and every action refreshes. A type's
  waitlist policy is set on the **permit-type builder** (`pages/AdminPermitTypes.tsx`) via its
  **Capacity & Waitlist** form (`waitlistMode` none/always/when_full + `capacityMode`/`capacity`
  + `waitlistAutoOffer`), round-tripped through create/update — there is no separate toggle endpoint.
- **Apply — ONE quick form, shared with "Issue a permit" (`web/src/permitform/`).** The person's
  apply form and the harbormaster's issue form are the same choice UI: **`usePermitChoice`** (the
  state: type, an existing mooring or spot, a NEW mooring placed and checked live via
  `/moorings/validate`, the boat, the answers; `missing()` names the first gap, including a
  required answer; `selection()` sends numbers as numbers and drops empty answers) +
  **`PermitChoice`** (the UI, `mode` admin|personal; `compact` for a side box; `hostMap` when the
  page's own map places the mooring). **`ApplyQuickForm`** wraps it for the person: step 1 What
  and where, step 2 You (email for a visitor + the still-missing required profile fields via
  `ProfileCapture`), the **estimated fee** from public **`GET /apply/permit-types/{id}/quote?loaFt=`**
  (→ `FeeQuote{feeCents}`, `applications.QuoteFee` = `billing.PermitFeeCents`, the grant's own
  rule; unknown/inactive → 404), and "Submit application" / "Join the waitlist" (disabled with
  the gap in words). It posts `ApplyRequest` (`claim_existing`+`mooringId` or `point`; a saved
  boat as `vesselId` only). A signed-in person lands on `/permits/{applicationId}`; a visitor
  sees a confirmation in place. A visitor types a boat only for a mooring; any other boat permit
  asks them to sign in. **Two homes:** `pages/Apply.tsx` (`/apply`, `/apply/:slug` preselects the
  type; an unknown slug says so) and the **harbor map's side box** (`pages/Harbor.tsx`, compact +
  `hostMap`): with a mooring permit chosen, the big map is the picker — click a green mooring to
  claim it (a taken one flashes why), click the water to place a new one (draggable pin + swing
  circle, green/red). The old card-list Apply page, the "Get a mooring" apply mode, `ApplyPanel`
  and the old harbor page's auto-dropped pin are gone. Tests: `pages/Apply.test.tsx`,
  `pages/Harbor.test.tsx`, the public quote in `issue_e2e_test.go`.

## Issue a permit in person (built; `internal/applications/issue.go`, `web/src/issue/`)

The harbormaster signs a walk-in up at the counter — customer, permit, payment — on ONE page
(`/admin/issue`, "Issue a permit") and ONE request. It is a **top-level admin action**: the first
item in the admin menu, a **"+ Issue a permit"** button in the dark admin bar, an **"Issue a
permit"** button on a customer's page (`?customer=` pre-fills them), and a link from a mooring in
the harbor editor (`?mooring=` pre-selects it and the mooring type).

- **It is the ONLY way an admin issues a permit for someone**, and it merges what was scattered:
  it creates the customer (`POST /admin/users` creates *admins* only), charges them (the manual
  invoice form stays, for charges that are not permits), and **replaces the harbor editor's bare
  mooring "Owner" picker**, which set `moorings.owner_user_id` with no permit, invoice or record
  (the editor now shows the holder read-only, with "Assign it with Issue a permit →").
- **`POST /admin/permits/issue`** (`RequireAdmin`; `IssueRequest` → `IssueResult`) →
  `applications.Service.IssueForCustomer`, which reuses the ONE apply + grant path, so an
  in-person permit is the same record as any other (application, events, permit, invoice, emails):
  1. **`Submit` with `IssuedBy`** (the admin): the customer is `customerUserId`, or found/created
     from `email` (+ `name`, `phone` into the global profile) exactly like a seamless applicant;
     the required-profile gate does NOT refuse (the grant is then **conditional** — the customer
     finishes their profile later); the waitlist is skipped but a **full type is still refused**
     (`ErrSoldOut` → 409); a mooring type takes an existing **available** mooring
     (`claim_existing`); the vessel is one of the customer's (`vesselId`) or created inline through
     `VesselForm` (`POST /admin/vessels`) and linked by `vesselId`; no "application received" / admin-review email; the first event's
     actor is the admin ("Issued in person by the harbormaster").
  2. **`Assign`** with the permit number, the harbormaster-assigned field values and
     `Conditional: true` (ignored when the profile is complete) — the normal grant (fee, invoice,
     "granted" email). **`AssignOpts.SkipInvoiceEmail`** suppresses the "invoice due" email when
     the fee is settled at the counter.
  3. **Settle the fee** (`payment`): `paid` → `billing.RecordInvoicePayment` (cash/check/other +
     reference); `invoice` → left open, emailed, payable online (whole or part); `waive` →
     `billing.VoidInvoice`. A failure here returns **200 with `payment: failed` + `message`**
     (the permit IS issued; settle it from the invoice).
  Refusals are `ErrorResponse` with the `field` (convention #9): permit number used (409),
  missing number / customer / payment method / boat (400), type full, spot or mooring taken (409),
  placement (422).
- **Where it goes — the ONE harbor map, `web/src/map/HarborMap.tsx`** (`size="panel"`, see
  "One harbor map"), drawn over the harbor's own layers, for anything with a specific location:
  `places` + `onSelect` picks an existing one (a mooring, a dock spot, a kayak-rack slot; taken
  ones gray; a place may carry a polygon or a count pill), and `onPick` + `pin` places a NEW one
  (click, drag the pin; with `radiusM` it draws the swing circle colored by `valid`, checked
  while dragged). The issue page uses it for a mooring (**Existing mooring** — list + map, in
  sync — or **New location**, validated live by `POST /moorings/validate`; a click on an
  available mooring while placing chooses that mooring). An inventory type uses the shared
  `InventoryBrowser` (`mode="admin"`, which draws through `HarborMap`) and sends
  `IssueRequest.inventoryUnitId`; a taken unit → 409 `field: inventoryUnitId`.
  `IssueRequest.point` issues a NEW mooring there: `Submit` runs the `point` kind (validated
  like an application: inside a mooring field → else **422** with the reason), and the grant
  creates the mooring, assigned and named by the permit number. Extend `HarborMap` for any
  future location choice; do not write another map.
- **A welcome email, for anyone with no password yet** (new here, or signed up and never
  claimed — `customerUnclaimed`): ONE email instead of the granted and invoice emails, whose
  links would stop at a sign-in page they cannot pass (`AssignOpts.SkipStatusEmail` +
  `SkipInvoiceEmail`). `sendWelcome` says what was done (the permit and number), how the fee
  stands (`welcomeLines`, pure + tested: paid by cash/check, due, or waived; conditional → finish
  the profile), and carries **"Set your password"** (or **"Set your password and pay"**): a link
  from **`auth.Service.ClaimLink`** (injected via `applications.Service.SetClaimLinker`) to
  `/set-password?token=…&email=…&next=/permits/{number}` (the permit page, which also takes the fee). NOT tracked (a single-use
  token; click-tracking would let inbox scanners spend it). **`SetPassword`** signs the person
  in with that email and opens `next` (`safeNext`), so a customer at the counter sets a password
  and lands on their invoice, signed in, on their phone. A plain reset link still goes to sign-in.
- **"Pay online now"** is the payment option that emails the invoice so the customer pays on
  their phone right there. The result panel then **watches the invoice** (`InvoiceWatch`: reads it
  every 3 s for ~10 min) and says "Waiting for payment…", "Bank payment started…", or **"Paid ✓"**;
  an existing customer can be sent the invoice email again from there.
- **`GET /admin/permits/issue/quote?permitTypeId=&loaFt=`** → `{feeCents, suggestedPermitNumber}`:
  the fee from the ONE pricing rule (`billing.PermitFeeCents`, per-foot uses the boat length) and
  the next number after the type's newest (`NextPermitNumber`: trailing digits + 1, width kept —
  "K-009" → "K-010"; only a suggestion, the unique index is the guard).
- **A new customer uses the shared "New person" form** (`web/src/people/NewPersonForm.tsx`,
  `embedded`, without "May buy on account"), prefilled with the phone or the email typed in the
  search (`CustomerSearch` `onNew({email?, phone?})`). It calls `POST /admin/people`, the page
  chooses the new person, and the permit issues with `customerUserId`. The page no longer sends
  `email`, `name` or `phone`. The `IssueRequest` fields stay in the contract for the old path; a
  `phone` there must be a real phone number (400 otherwise, because the profile phone is the
  account phone).
- **A customer with no email** (a phone-only person) gets no email at all: the person has no
  password, so the welcome, granted and invoice emails are skipped (`sendWelcome` returns on an
  empty address; the mailer refuses an empty recipient). The page offers "Paid now" and
  "No charge" only: "Pay online now" emails the invoice, so it is not offered (Arel, 2026-11-09),
  and an earlier choice goes back to "Paid now". The server still accepts "invoice" (the invoice
  is created, not emailed). The result panel says "No email was sent. The customer has no email
  address." and hides "Resend the invoice email".
- **Web (`IssuePermitPage`)**, built for few keystrokes: the customer search is autofocused; Enter
  picks the only match, or starts a new customer from a typed email or phone ("+ New customer: …"); the
  type is one click (a radio row); the fee and the next permit number fill themselves in; a
  customer's saved boat is pre-selected; payment defaults to **Paid now · Cash**, and the button
  says what happens ("Issue permit · collect $40.00"). The result panel links to the permit, the
  customer and the invoice, and offers "Another permit for {them}" or "New customer".
- **Tests:** `internal/api/issue_e2e_test.go` (walk-in paid by check → conditional permit, paid
  invoice, granted email but no invoice email, the HM field on the permit; the next-number
  suggestion; the same customer invoiced; waived → void; refusals; admin only),
  `applications/issue_test.go` (`NextPermitNumber`), web `issue/IssuePermitPage.test.tsx` and the
  nav entry points in `nav/AppLayout.test.tsx`.

## Action items — the notification bells (built; migration 0076, `internal/applications/action_items.go`)

A person must see what needs them, click one item, and act. Each bar has a **bell with a red
count** (`web/src/nav/NotificationBell.tsx`): the resident bar lists the person's OWN items
(`GET /me/action-items`, personal URLs), the admin bar lists the municipality's
(`GET /admin/action-items`, admin URLs) — convention #20, the two never mix. The list is a
drop-down; each item is a link to where the person acts.

- **Derived, not stored.** Every item is computed at read time from the data that records it,
  so it clears on its own when the person acts; there is nothing to dismiss and nothing to go
  stale. Resident (`ActionItemsForHolder`): `info_requested` (application `awaiting_applicant`),
  `message` (an unread harbormaster message; skipped when the record already has an
  info_requested item), `payment_due` (an open invoice with a balance → `/invoices/{id}`),
  `offer` / `proposal` (→ `/applications`, where accept/decline live), `profile` (one item for
  any conditional permit → `/account/profile`), `renewal` (a renewable active permit whose term
  ends within 30 days and whose grace window is open, `ListRenewalsDueForHolder`). Admin
  (`ActionItemsForAdmin`): `review` (submitted / under_review / approved), `payment_failed`
  (checked before the number), `assign_number` (incl. numberless permits with no application,
  `ListNumberlessOrphanPermits`), and `message` (an unread applicant message) — the same rules
  as the console's "Needs your action" lane (`web/src/lib/queueLane.ts`). Newest first, at most
  50 in the list; `count` is the full number.
- **The one stored fact is "read" for a thread:** `application_message_reads` (tenant-scoped,
  RLS forced; PK `(user_id, application_id)`, `read_at`). A message from the OTHER party newer
  than your `read_at` is unread; each admin's reads are their own. The record page marks it read
  when it opens (`POST /applications/{id}/read` — the applicant only, else 404 — or
  `POST /admin/applications/{id}/read`), then dispatches `harbor:action-items-changed` so the
  bell updates at once (`nav/useActionItems.ts`; the bell also re-reads on navigation and on
  window focus; `InvoicePage` dispatches it after a payment). 0076 backfills every existing
  thread as read for its applicant and every admin, so launch day does not open with the whole
  history in the bell. A platform super-admin with no town record has no read record (the admin
  bell skips unread messages for them).
- **The harbormasters' message emails carry a "View and reply" button** to the admin record
  (`adminRecordButton` → `/admin/permits/{applicationId}` on the tenant's primary domain):
  "New message — {type} application" (`notifyAdminsApplicantMessage`) and "Applicant replied —
  …" (`notifyAdminsReplied`).
- **Tests:** `internal/db/migrate_message_reads_test.go` (RLS + round-trip);
  `internal/api/action_items_e2e_test.go` (review → request-info → reply → read → message →
  grant → pay, each bell at each step; another person cannot mark read; the admin bell is
  admin-only; both admin emails link to the admin record); web `nav/NotificationBell.test.tsx`
  and the mark-read cases in the two `record/PermitRecord.*.test.tsx`.

### Typed evidence metadata and verification API (issues #193 and #229; migration 0137)

Typed evidence attaches provenance, dates, and verification states to `person`, `vessel`, `mooring`, `permit`, and `application` records.
See [Typed evidence metadata](./vessels.md#typed-evidence-metadata-issue-193-migration-0137) for the full contract in [`evidence_records`](../../backend/migrations/0137_typed_evidence.up.sql), [`backend/internal/documents/evidence.go`](../../backend/internal/documents/evidence.go), and [`backend/internal/api/evidence_handlers.go`](../../backend/internal/api/evidence_handlers.go).

- **Roles:** Town `Admin` users and `Superuser` accounts verify all four kinds (`insurance`, `registration`, `residency`, and `inspection_report`).
  Assigned Mooring Servicers (`RoleServicer` / `ServicerAssignmentChecker` seam for `#44`) verify only `inspection_report` rows on assigned moorings through `/evidence*`.
  `Customer` submissions default to `unverified` and cannot mark evidence `checked`.
- **HTTP endpoints and compliance separation:** `/admin/evidence*` (`RequireAdmin`) and `/evidence*` (`RequireTenant` and `RequireAuth`) expose list, create, read, check, partial metadata updates, and replacements.
  Verifying or updating evidence on a `permit` or `application` never changes `permits.status`, `permits.conditional`, or `permit_applications.status`.
- **Read-only history:** `ReplaceEvidence` links a new row via `superseded_at` and `superseded_by_id` inside one `WithTenantTx`.
  Superseded rows reject further edits, verification, and replacement (`409` / `ErrEvidenceSuperseded`).
- **No `#210` backfill needed:** Migration `0137` keeps existing `documents` and `insurance_policies` rows intact.
  Combined projections (`#229`) surface unbacked legacy uploads as `unverified`, and `POST /admin/evidence` materializes a row lazily when staff checks or corrects one.
  Referencing a `document_id` respects owner, town, and active-file authorization in [`DocumentReferencedInTenant`](../../backend/queries/documents.sql), and checking evidence finalizes active linked documents atomically.

### Admin waitlists directory (issue #184, issue #203)

Staff view queued applicants at `/console/waitlists` (`web/src/pages/AdminWaitlists.tsx` on `IndexPage`, registered in `webui/embed.go` `routeTable` and `App.tsx`). `/console/permits?tab=waitlists` (`AdminConsole.tsx`) mounts `<AdminWaitlists embedded />` so existing bookmarks keep working.

- **Server paging and full-queue rank:** `GET /api/v1/admin/waitlist/directory` (`directory_waitlist.go`, `queries/waitlist.sql`) computes FIFO rank (`rank() OVER (PARTITION BY permit_type_id ORDER BY waitlisted_at ASC NULLS LAST)`) and queue size across every `waitlisted` and `offered` entry inside `WithTenantTx` before applying search, queue tabs, visibility filters, sorting, or pagination. Ties share the same rank and use deterministic tie-breakers for stable page order.
- **Unpaged endpoints stay intact:** `GET /api/v1/admin/waitlist` stays available for existing callers, and `GET /api/v1/public/waitlists` never exposes emails, private identifiers, or foreign-municipality rows.
- **Table preferences and UI placeholders:** Staff column visibility and density persist under `listKey = "waitlists"` (`backend/internal/api/table_preferences.go`). Inline `Suppress row` and `Redact` checkboxes save via `PUT /admin/applications/{id}/public-waitlist`, and `Offer to next` refreshes directory counts and queue ranks. Columns for `Rate class`, `This season`, and `Offer history` display `— · Schema pending` until `#160` lands.
- **CSV export (issue #238):** `POST /api/v1/admin/waitlist/directory/export` (`export_waitlist.go`, `queries/waitlist_export.sql`) streams matching or selected waitlist rows through `internal/csv.Serve` inside `WithTenantTx`. The handler checks `tenant.AllowsWaitlists()` first and returns `403` with `field: "waitlists"` when waitlists are off. The query computes full-queue FIFO rank and queue size per `(permit_type_id, mooring_field_id)` before applying search, filters, or `selectedIds`. Only the 11 visible directory columns are allowed; `rateClass`, `thisSeason`, and `offerHistory` stay blank and never infer seasonal renewal from `updated_at` or `charges`.
- **Tests:** `api/directory_waitlist_e2e_test.go` (`TestWaitlistDirectoryPreDBGuards`, `TestWaitlistDirectoryE2E`), `api/export_waitlist_e2e_test.go` (`TestExportWaitlistDirectoryPreDBGuards`, `TestExportWaitlistDirectoryE2E`), `web/src/pages/AdminWaitlists.test.tsx`, and `web/src/pages/AdminConsole.test.tsx`.

### Waitlist entry details (issue #222)

Staff open single waitlist entries from `/console/waitlists` at `/console/waitlists/:id` (`PermitRecord` with `WaitlistEntryAdapter` and `returnTo` query preservation, registered in `webui/embed.go` `routeTable` and `App.tsx`). Customers view their own waitlist entries at `/permits/:key`.

- **Server waitlist fields on record reads:** `GET /api/v1/permits/view/{key}` (`applications/permit_view.go`, `api/application_handlers.go`) returns `waitlistPosition`, `waitlistSize`, `waitlistedAt` (`null` when unknown), `rejectedOffers`, and plain-English `offerHistory` composed from application status transitions (`applications/activity.go`). `offeredMooringId` is populated only for authorized town administrators.
- **Admin detail fields:** `GET /api/v1/admin/applications/{id}` (`applications/detail.go`) returns `waitlistedAt`, `rejectedOffers`, `offeredMooringId`, `publicWaitlistSuppressed` (fail-closed `true` by default), and `publicWaitlistRedactedFields`.
- **View boundaries and non-linking public views:** Staff can click `Offer spot` (`POST /admin/applications/{id}/offer`) and edit inline `Public waitlist` controls (`PUT /admin/applications/{id}/public-waitlist`). Customers see `Accept offer`, `Decline (stay on list)`, and `Decline (remove me)` without internal notes, email telemetry, public waitlist controls, or `/console/moorings/:id` links. Public `/waitlists` never links to private entry identifiers.
- **Unbuilt schema placeholders:** `Rate class` and `This season` display `— · Schema pending` until `#160` lands.

### Per-mooring-field waitlists (issue #4; migration 0172)

Town Admins open or close the waitlist on each mooring field in `/console/harbor` (`PUT /api/v1/admin/mooring-fields/{id}` and `POST /api/v1/admin/mooring-fields` with `waitlistOpen`). Migration [`0172_mooring_field_waitlists.up.sql`](../../backend/migrations/0172_mooring_field_waitlists.up.sql) adds `waitlist_open` on `mooring_fields`, allows `kind = 'field_waitlist'` in `permit_applications`, and indexes active field waitlist queues in `idx_permit_applications_field_waitlist`.

- **Applying to a field waitlist:** On `/apply` (`Apply.tsx` and `PermitChoice.tsx`), applicants choose `Field waitlist` and select an open field to send `POST /api/v1/applications` with `kind: "field_waitlist"` and `mooringFieldId`. The server validates an active field inside `WithTenantTx` and rejects closed fields with `409 ErrorResponse` naming `mooringFieldId`.
- **Per-field queues and offers:** `WaitlistPosition`, `ListWaitlistForType`, and `ListWaitlistDirectoryPage` (`queries/waitlist.sql`) compute FIFO rank per `(permit_type_id, mooring_field_id)`. When a mooring expires or its permit is revoked with auto-offer enabled, `offerFreedMooring` and `RevokePermit` resolve the freed mooring's containing field first and fall back only to unscoped (`mooring_field_id IS NULL`) entries. Declining an offer advances within the same field and never crosses into another field's queue.
- **Scoped admin reads and actions:** `GET /api/v1/admin/waitlist`, `GET /api/v1/admin/waitlist/directory`, and `POST /api/v1/admin/permit-types/{id}/offer-next` accept optional `mooringFieldId`.

- **Tests:** `applications/activity_test.go`, `api/permit_view_e2e_test.go` (`TestPermitViewWaitlistEntryDetailsE2E`), `web/src/waitlists/WaitlistEntryDetails.test.tsx`, and `web/src/pages/PublicWaitlist.test.tsx`.

