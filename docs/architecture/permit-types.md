# Permit types and document requirements

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Permit types — the HM's catalog builder (built)

What a municipality issues/charges for (mooring permit, kayak rack, dock slip, fees). The HM
builds a **permit type** with pricing, a billing frequency, a typed custom-field schema, and
an optional spatial designation. This is the evolution of the old "products" catalog
(migration 0023's `products` table was **renamed** to `permit_types` in 0024). **Boater apply
→ grant is delivered** (migration 0025, Slice 1): moorings are now the built-in **Mooring**
permit type (`spatial_mode='mooring'`) and flow through the same application→grant lifecycle
as every other type — see `docs/architecture/applications.md`.
Code lives in `internal/permits` (the catalog; invoicing lives in `internal/billing`).

- **Tables** (tenant-scoped, RLS forced — migration 0024):
  - `permit_types` (was `products`): `name, description, price_cents int CHECK(>=0),
    gl_code_id` (**an FK into the `gl_codes` registry since migration 0061** — the old
    free-text `gl_code` column is gone; reads JOIN the registry and expose both `glCodeId`
    + the resolved `glCode` text, writes take `glCodeId`; see "Finance — GL registry +
    Stripe Connect"; an ACTIVE type needs an active, non-placeholder GL code, else 400
    field `glCodeId` — the town's rule, see that section),
    active` **plus** `slug text` (migration 0031; `UNIQUE(tenant_id, slug)` — a URL slug for
    deep linking, mirroring the tenant slug; 0031 backfills it from the name — dedup loop on
    collision: `permit`/`permit-2`/… — and the built-in Mooring type → `mooring-permit`),
    `billing_period` (`one_time|daily|weekly|monthly|seasonal|annual`;
    price = "$X per period"), `spatial_mode` (`none|area|inventory|mooring`; `inventory` replaced `spots` in 0079 — see "Inventory"; `mooring` is the
    built-in reserved mode added in 0025 — see Applications/unification — seeded **exactly once
    per tenant**, **never offered when creating a NEW type** in the builder but **visible +
    editable + locked** for the seeded one — see "Built-in mooring type in the builder" below),
    and `area_geom
    geometry(Geometry,4326)` (the single designated place for `area` mode — a point *or* a
    polygon). GL code is still the accounting category, snapshotted onto invoice lines at
    purchase (later).
  - `permit_type_fields`: the typed custom-field schema — `label, field_type
    (text|number|date|select|boolean), required, options jsonb (dropdown choices),
    **hm_assigned** (migration 0040, default false), position`.
- **Vessel requirement + per-foot pricing (migration 0066).** `permit_types` carries
  **`requires_vessel`** (bool), **`pricing_mode`** (`flat|per_foot`) and
  **`minimum_charge_cents`**.
  - **`requires_vessel` is independent of `spatial_mode`.** Vessel intake used to be
    hardcoded to `spatial_mode='mooring'`, which conflated "is about a boat" with "is
    placed on the harbor map". Kayak rack, dry storage, dock space and dinghy dock all
    name a boat without being map features. 0066 **backfills `true` for mooring types**
    (and the Go seeder + both seed SQL files set it, since seeds run after the migration),
    so behavior is unchanged — the rule just moved out of code onto the row.
  - **`pricing_mode` reinterprets `price_cents`:** `flat` → the whole fee (default,
    every existing type); `per_foot` → the rate PER FOOT of the vessel's LOA.
    `minimum_charge_cents` is the municipal floor ("$8/ft, minimum $200"; 0 = none) and
    applies to `per_foot` only — a **flat type ignores it**, because a flat fee IS the
    price and quietly raising it to a "minimum" would misprice every existing type.
  - **`per_foot` requires `requires_vessel`** — rejected at create/update (400), because
    otherwise there is no length and every applicant is silently charged the minimum. A
    `spatial_mode='mooring'` type forces `requires_vessel` true regardless of input.
  - **`billing.PermitFeeCents(mode, priceCents, loaFt, minimumCents)`** (pure,
    `internal/billing/pricing.go`) is the single source of truth, called by BOTH the grant
    (`service.go` grant arm) and renewal (`renewal.go`) paths so a renewal can never price
    differently from its grant. Half-up at the cent. **An unknown/zero LOA yields the
    minimum, not a guess** — better to visibly under-charge and have the HM correct it than
    invent a length and bill a resident for it.
  - **Grant** prices off the LOA snapshotted onto the application at submit
    (`permit_applications.vessel_loa_ft`); **renewal re-reads the CURRENT vessel length**
    (`GetPermitForRenewal` joins application → `vessels.length_ft`, falling back to the
    snapshot via `COALESCE(v.length_ft, a.vessel_loa_ft, 0)` — the trailing `0` matters:
    a backfilled permit has neither, sqlc infers COALESCE as NOT NULL, and scanning NULL
    into `float64` would break renewal outright). So a bigger boat reprices next term.
  - Invoice lines spell the arithmetic out — `Mooring permit (32 ft @ $8.00/ft)` — so a
    holder can check the bill against their own boat.
  - **`UpdatePermitType` MUST thread `requiresVessel`/`pricingMode`/`minimumChargeCents`.**
    It once parsed and validated them and then left them out of `UpdateInput`, so the
    query's `COALESCE(sqlc.narg(...), existing)` kept the old columns and a type stayed
    `flat` however the builder was set. The built-in mooring type is SEEDED and only ever
    edited, never created, so a mooring permit could not be priced per foot at all. Covered
    by `permit_type_pricing_e2e_test.go` (update round-trip + re-read, and the mooring type
    specifically) — the create-only tests could not see it.
  - **Never render `priceCents` as the cost.** On a per-foot type it is the RATE: a 90 ft
    boat on an $8/ft mooring showed "$8.00" for a $720 permit. `PermitView` carries
    **`estimatedFeeCents`**, computed server-side by `setEstimatedFee` (`permit_view.go`)
    via the same pure `billing.PermitFeeCents` the grant bills from, so the applicant can
    never be shown a different number from the one they owe. It runs ONCE on the way out for
    BOTH phases — the granted and application phases load pricing from different queries,
    and computing it in each is how they drift. `PermitRecord` renders it with the rate
    beneath as the explanation; the Apply card says "per foot" (it cannot know the boat yet,
    so it must not present a rate as a price).
  - **A zero balance has FOUR meanings, and the page must not confuse them.** `PermitView`
    carries **`paymentState`** (`unbilled|open|paid|refunded|void`), derived server-side by
    **`billing.StatusForLines`** — the exported `invoiceStatusFor`, so a page that SHOWS a
    set of charges describes them with exactly the precedence the ledger uses. Never infer
    payment state from `balanceCents`: unbilled, refunded and void all leave a zero balance
    and NONE of them is paid. A refunded $720 mooring fee read "Paid up — $0.00" in green
    above a line marked refunded, because the page read the balance. `PermitRecord` maps the
    state through `BALANCE_LABEL`/`BALANCE_VALUE`/`BALANCE_COLOR`.
  - **(superseded, kept for the reasoning) A zero balance has TWO meanings, and the page must not confuse them.** Charges are
    raised at GRANT, so a submitted application has none: zero there means "not billed yet",
    not "settled". `PermitRecord` therefore branches on `charges.length`, not on the balance
    alone — balance > 0 → "Balance due" (amber); zero WITH charges → "Paid up — $0.00"
    (green); zero with NO charges → "Nothing due yet" (slate) plus "The harbormaster raises
    this fee when your application is approved." It previously said "Paid up" in green for an
    application the harbormaster had not even seen.
  - **`CreatePermitType` normalizes an empty `pricing_mode` to `flat`**
    (`COALESCE(NULLIF(...,''),'flat')`): the mooring seeder omits it, and an empty string
    overrides the column default and trips the CHECK, which broke tenant creation entirely.
  - **Web:** the builder has a **Requires a vessel** checkbox (locked on for moorings), a
    **How it's priced** select (disabled until a vessel is required), a **Minimum charge**
    input shown only for per-foot, and the price field re-labels to **"Rate (USD per
    foot)"**. Unchecking the vessel requirement drops pricing back to flat so the form can
    never compose the pairing the server rejects.
  - **Apply collects the vessel (built).** `Submit` gates vessel intake on the TYPE's
    `requires_vessel` (a mooring still always requires it), not on `spatial_mode` — the
    vessel *resolution* already ran for every type, only the requirement check was
    hardcoded. `GetActivePermitType`/`GetMooringPermitTypeID` now select `requires_vessel`.
    **The boater read DERIVES it as `requires_vessel OR spatial_mode='mooring'`** — exactly
    how `Submit` gates it — so the form and the server can never disagree about whether a
    boat is needed. Reading the column alone let a mooring row that predates 0066's
    backfill (or one inserted by direct SQL, e.g. the seed files and the map e2e fixture)
    report false while `Submit` still rejected the application. `ApplyPermitType` must
    carry `requiresVessel`/`pricingMode`/`minimumChargeCents` through the **permits DTO,
    BOTH `assembleApplyPermitType` call sites, AND `applyPermitTypeToAPI`** — adding the
    field to the OpenAPI schema and the admin mapper alone left the boater read returning
    null, which silently disabled the Apply vessel picker.
  - **Web — the shared vessel picker.** `VesselForm` was extracted out of `MyVessels` into
    **`web/src/account/VesselForm.tsx`** (exported, along with the `effVisible`/`effRequired`
    helpers; `onSaved` now hands back the saved vessel) and **`web/src/account/VesselPicker.tsx`**
    wraps it: pick a saved boat OR add one **inline**. A single saved boat is auto-selected
    (no decision to make), no saved boats opens the add form straight away, and a boat added
    inline is selected automatically — the applicant never leaves a half-filled application
    to go create a vessel. `Apply.tsx` renders it for `requiresVessel` types and submits
    **only `vesselId`**; the server re-reads the vessel holder-scoped and snapshots
    name/type/length, so a client can never supply the length that sets its own price.
    **Anonymous applicants** are asked to sign in instead of getting free-text vessel fields
    (a self-reported LOA would set their own bill on a per-foot type, and a saved vessel is
    reusable across municipalities) — the mooring map flow's anonymous free-text path is
    unchanged.
- **HM-assigned fields (migration 0040):** a custom field can be flagged **`hm_assigned`** — the
  applicant does NOT fill it; the **harbormaster fills it when granting** the permit, and the
  applicant sees the value afterward on their granted permit (e.g. a "Sticker color" / "Slip
  letter"). Distinct from the dedicated, universal **permit number**. `hmAssigned` is on
  `PermitField` (used for both `PermitType` reads and `PermitTypeInput` writes — the builder
  round-trips it). It is **excluded from apply** — `Submit`'s `fieldDefs` skips `hm_assigned`
  (a required HM-assigned field never blocks submit, and the stored application `field_values`
  carries only applicant values), and the Apply form renders it as a **read-only note**
  ("{label}: assigned by the harbormaster"), not an input. It is **filled at grant** via
  `AssignRequest.fieldValues` (→ `AssignOpts.FieldValues`): the grant tx validates the supplied
  values against the type's **hm_assigned subset** (`hmAssignedDefs` + `fields.ValidateFieldValues`;
  required missing/invalid → 400) and **merges** them onto the application's stored `field_values`
  (`mergeHMFieldValues`, hm-keys only), so applicant + HM values both land on `permits.field_values`.
  The HM workspace (`PermitRecord`) renders a `DynamicField` input per hm_assigned field
  (keyed by field id) alongside the permit-number input; granted-permit label resolution surfaces
  the values automatically (no extra display work).
  - `permit_type_inventory` (migration 0079): the inventory nodes an `inventory` type sells
    from (it sells every active unit under them). It replaced `permit_spots` (dropped in 0079;
    the spots moved into inventory trees with the same ids).
- **Service** (`internal/permits/service.go`): a `PermitType` **aggregate** (core + fields +
  inventory links + area). `Create`/`Update` write the core row and **replace** the field set
  and the inventory links (`writeInventoryLinks`: an `inventory` type needs ≥1 node →
  `ErrInventoryRequired` 400; an unknown node → `ErrInventoryNodeUnknown` 400; only links
  change, never the nodes; any other mode keeps no links)
  **atomically** in one `WithTenantTx`; core columns use COALESCE (`sqlc.narg`) partial
  update; `area_geom` is kept consistent with the resolved `spatial_mode` (cleared when not
  `area`). Geometry follows the house rule (`ST_AsGeoJSON` read / `ST_GeomFromGeoJSON` write;
  area reads wrap `COALESCE(...,'')` since the column is nullable).
- **Permit-type expiration & renewal policy (slice 2a — config + per-grant expiry; migration
  0041):** `permit_types` carries how its granted permits expire + whether they renew —
  `expiration_mode` (`billing_period`|`none`|`interval`|`calendar_year_end`),
  `expiration_interval_months` (int, for `interval`), `renewable` (bool), `renewal_grace_days`
  (int — days past expiry a holder may still renew; **used by later slices**). All `NOT NULL`
  with defaults (`billing_period`/0/false/0), so existing + newly-seeded types are **UNCHANGED**
  until edited. Threaded through `PermitType`/`CreateInput`/`UpdateInput`, the `PermitType` +
  `PermitTypeInput` OpenAPI schemas (output always-present; input optional w/ defaults), and
  `CreatePermitType`/`UpdatePermitType`/`ListPermitTypes`/`GetPermitTypeBySlug` (Create plain
  values, Update `sqlc.narg` COALESCE partials). **Validation** (400): `interval` requires
  `expirationIntervalMonths >= 1`; `renewalGraceDays >= 0`; `expirationIntervalMonths >= 0`.
  **Expiry computed at grant:** `applications.permitExpiry(today, mode, intervalMonths,
  billingPeriod) (time.Time, bool)` (pure, no `time.Now()` inside — `internal/applications/permits.go`)
  drives the granted permit's `period_end`: `billing_period` → `addPeriod` (legacy behavior);
  `none` → NULL (never expires); `interval` → `today + intervalMonths` (NULL if < 1); `calendar_year_end`
  → Dec 31 of the grant year. `grantPermit` reads the policy from the extended `GetPermitTypeGrantInfo`
  (now also selects `expiration_mode`/`expiration_interval_months`; `billing_period` still drives
  pricing). The HM builder (`AdminPermitTypes`) has an **"Expiration & renewal"** section: an
  **Expires** select (billing-period end / Never / Every N… / End of calendar year), a number +
  **years/months** unit toggle for `interval` (stored as months — years×12), a **Renewable**
  checkbox, and a **Renewal grace period (days)** input.
- **Boater self-renewal (slice 2b — boater renews, HM issues the new number; no migration,
  reuses 0041 + the assign-number flow):** during the renewal window the holder clicks **Renew**;
  the permit's term extends, its **permit number clears (→ pending)**, a renewal `permit_fee`
  charge is raised, and the HM is notified to assign the new number. **Endpoint:** boater
  `POST /permits/{id}/renew` (`RequireTenant`+`RequireAuth`, holder-scoped) → **204**; **404** when
  not the caller's permit; **409** (`ErrNotRenewable`) when the type isn't renewable / the permit
  has no expiry / the window is closed / **the permit is not active** (revoked or expired). The
  service refuses a non-active permit, and the `RenewPermit` query is guarded by
  `status='active'` too (0 rows → `ErrNotRenewable`). Before this guard, renewing a revoked
  permit made it active again; on an inventory unit that was sold again, that broke
  `permits_active_unit_key` (a raw 500). An expired permit is past its grace window (the sweep
  expires only after the grace end), so `active` is the correct rule. `mapRenewPermitErr` maps a
  `permits_active_unit_key` violation to `ErrNotRenewable` as a backstop. The reads
  (`renewableNow` on `PermitDetail`/`PermitView`) also say false for a non-active permit.
  **Pure helpers** (`internal/applications/renewal.go`,
  unit-tested `renewal_test.go`): `renewExpiry(currentEnd, mode, intervalMonths, billingPeriod)
  (time.Time, bool)` — the NEXT term's end **chained off the current `period_end`** (not today):
  `interval` → `currentEnd + N months`; `calendar_year_end` → Dec 31 of `currentEnd.Year()+1`;
  `billing_period` → `addPeriod(currentEnd, …)`; `none` → (zero,false); and
  `renewableNow(renewable, periodEnd*, graceDays, today) bool` — true iff `renewable && periodEnd
  != nil && today <= periodEnd + graceDays` (early renewal allowed; grace end inclusive).
  **Service** `RenewPermit(ctx, tid, holder, permitID)` runs in one `WithTenantTx`: loads the
  permit + its type's expiration/renewal/price policy (`GetPermitForRenewal`, holder-scoped),
  guards `renewableNow(...)` against `time.Now().UTC()` (helpers stay pure; today injected at the
  edge) → else `ErrNotRenewable`; computes the new term (`period_start = old period_end`,
  `period_end = renewExpiry(...)`); the **`RenewPermit` query** sets `status='active'`, the new
  period, and **`permit_number=''`**; raises a renewal `permit_fee` charge (reuses `CreateCharge`,
  type price + GL, `owed`, $0 → none); audits `permit_renewed` on the source application; then
  **best-effort post-commit calls `notifyAdminsPermitNeedsNumber`** (the same admin email + pending
  badge as a boater-driven grant). The HM finalizes via the existing
  `POST /admin/permits/{id}/assign-number` (which still mirrors the number → the mooring's
  `permit_number`/`label` for a mooring permit). **Read additions:** `GetPermitForHolder` /
  `PermitDetail` (the `GET /permits/{id}` response) carry **`renewable`** (the type flag) +
  **`renewableNow`** (computed in `GetMyPermit` via `renewableNow(...)`) + **`renewalGraceDays`**.
  **Web (`MyPermit.tsx`):** an **Expires** card shows `period_end` (or "No expiry") and, when
  `renewable`, a **Renew** button enabled only when `renewableNow` (else muted "Renewal window
  closed"/"Renewal opens near expiry") + a "Renew by {period_end + grace} to keep your spot." hint;
  clicking POSTs `/renew`, flashes "Renewed — your harbormaster will assign your new permit
  number.", refetches (page then shows the new period + "Permit # pending"), and handles 409.
  Gate: `permit_renewal_e2e_test.go` (renew extends the term, clears the number → pending-count ≥1,
  raises a renewal charge, HM assign-number sets it; non-holder → 404; non-renewable → 409) +
  `MyPermit.test.tsx`.
- **Endpoints** (`auth.RequireAdmin`): `GET/POST /admin/permit-types`,
  `PUT/DELETE /admin/permit-types/{id}`. POST and **PUT both return 200 + the full
  `PermitType`** (PUT was 204 before 0031). **DELETE is guarded:** `permits.permit_type_id`
  and `permit_applications.permit_type_id` are RESTRICT FKs, so `Service.Delete`
  pre-counts (`CountPermitsForType` + `CountApplicationsForType`) and returns **`ErrTypeInUse`
  → 409** when a type still has any permit/application (rather than a raw FK 500); it **also
  blocks deleting the built-in `spatial_mode='mooring'` type** (loads it via
  `GetPermitTypeGrantInfo` inside the tx → `ErrTypeInUse`/409). Since migration `0156_soft_delete_config`, `DELETE /admin/permit-types/{id}` sets `removed_at` instead of removing the row. Partial unique index `permit_types_tenant_slug_key` (`WHERE removed_at IS NULL`) lets staff reuse archived slugs. `GET /admin/permit-types?archived=true` lists archived permit types, and `POST /admin/permit-types/{id}/restore` (`{name?, slug?}`) restores a permit type with a 400 `slug` field error on conflict (and clears `active` if its GL code is archived or inactive). The builder
  surfaces a "deactivate (uncheck Active) instead" flash. **Built-in mooring type in the builder:**
  `PermitTypeInput.spatialMode` enum now includes `mooring` (so the seeded type can be **edited** —
  PUT round-trips `spatialMode:"mooring"` unchanged); **`CreatePermitType` rejects a NEW type with
  `spatialMode:"mooring"` → 400** (only the one seeded type exists). `PermitType.spatialMode` (read)
  enum gained `mooring` too. The POST/PUT body is the **whole permit type**
  (`PermitTypeInput`: core + optional `slug` + `fields[]` + `inventoryNodeIds[]` + `areaGeom`; `PermitType` returns `inventoryNodeIds`). Server
  validates (source of truth): name+glCode required, price≥0, enums valid, `select` fields
  need ≥1 option, `area` mode requires `areaGeom`. **Slug** (auto-suggested from the name,
  editable, **stable on rename**): optional on input. A supplied slug is normalized
  (lower/trim) + format-checked against `slugRe` (`^[a-z0-9]+(?:-[a-z0-9]+)*$`, malformed →
  **400** `ErrInvalidSlug`); a per-tenant duplicate → **409** `ErrDuplicateSlug` (the DB
  `UNIQUE(tenant_id, slug)` constraint is the only collision check — a row never conflicts
  with itself, so no exclude-self pre-check is needed). **On create**, an omitted slug is
  derived from the name (`slugify`). **On update**, an omitted slug is left untouched
  (COALESCE) — so renaming a type's name never moves its slug; the slug only changes when the
  HM edits it explicitly. Non-admin → 403 (gates: `permit_types_e2e_test.go`,
  `TestPermitTypeSlugE2E`).
- **By-slug reads (A2; mirror `GET /admin/tenants/by-slug/{slug}`):** admin
  `GET /admin/permit-types/by-slug/{slug}` (`auth.RequireAdmin`) resolves the slug to its id
  (`GetPermitTypeBySlug` query, RLS-scoped via `WithTenantTx`) then **reuses `permitByID`** to
  return the full `PermitType` aggregate (no shape drift); unknown slug → **404**, non-admin →
  403. Public `GET /apply/permit-types/by-slug/{slug}` (`tenancy.RequireTenant`, auth optional)
  returns one **active** type as an `ApplyPermitType` (fields + the `inventory` tree + live
  availability via the shared `assembleApplyPermitType` helper, which `ListApplyPermitTypes`
  now also calls per row); unknown/inactive slug → **404** (`ErrPermitTypeNotFound`), apex/no
  tenant → 404. **`ApplyPermitType` now carries `slug`** so the Apply cards can deep-link to
  `/apply/{slug}`. Gates: `TestPermitTypeBySlugAdminE2E`, `TestApplyPermitTypeBySlugE2E`.
- **Web (tenant admin):** `pages/AdminPermitTypes.tsx` (`/admin/permit-types`, `RequireAdmin`)
  — list + a full builder: identity/price/GL/active, frequency, a **custom-fields editor**
  (add/remove/reorder; label, type, required, dropdown options), and a **spatial-mode**
  selector. The `area` map uses `map/PermitMapEditor.tsx` (one marker or zone over the harbor,
  drawn with the shared `useMapEditor` and `keepOnlyLatest`; it reads the shared
  `useMapData()`; its spots mode is gone). An `inventory` type shows **"Places from inventory"**: the
  **Since November 10, 2026 the page is titled "Permits", a saved permit has the tabs Settings and Locations, and the option reads "Locations and spots"** (see "One concept for the admin" in `inventory.md`).
  **Sells from** checkbox tree (`inventory/InventoryTreePicker.tsx`; a node under a checked node
  shows checked + locked). Unchecking a saved node that holds permits warns that those permits
  stay valid and new sales stop; a saved id whose node no longer exists is listed with
  **Remove**. Creating a new permit type uses **Create permit**; editing an existing permit type
  autosaves through `useAutosave` and `SaveStatus`, and **Done** flushes pending edits before returning to the list.
  Linked as **"Permit types"** from the harbor map admin overlay (`Harbor.tsx`). The builder
  has a **Link / slug** field (auto-fills from the name for a NEW untouched draft via
  `lib/slugify`; an existing type's slug stays put once loaded). **Deep linking (B1):** the
  builder is routed at `/admin/permit-types/:slug` — opening a type reflects its slug in the
  URL (`navigate`), and a direct/stale link resolves via `GET /admin/permit-types/by-slug/{slug}`;
  the bare `/admin/permit-types` keeps the builder closed until "New"/edit. **Built-in mooring
  type:** the seeded `spatialMode:"mooring"` type shows a **"Built-in · placed on the harbor map"**
  badge + **no delete button** in the list, and in the builder its **spatial section is locked**
  (no none/area/inventory radios / no `PermitMapEditor` — just an explanatory note that moorings are
  placed via Manage harbor → moorings); everything else (name/price/GL/billing/fields/waitlist/
  capacity/Active) stays editable and Save round-trips `spatialMode:"mooring"` unchanged. NEW
  types still only offer none/area/inventory.
- **Boater apply deep link (B1):** `pages/Apply.tsx` is routed at both `/apply` (the card list)
  and `/apply/:slug`. A `/apply/:slug` fetches just that type (`GET /apply/permit-types/by-slug/{slug}`)
  and opens its form directly (mooring type → hands off to the map apply flow, `navigate("/",
  {state:{apply:true}})`); an unknown/inactive slug shows a not-found state with a link back to
  the full list. Each Apply card deep-links to `/apply/{slug}` via the `ApplyPermitType.slug`.

- **Standard conditions (migration 0146).** `permit_types.standard_conditions` (`text NOT NULL DEFAULT ''`, at most 5000 characters) stores standard permit terms on the permit type. The admin edits it in [`AdminPermitTypes.tsx`](../../web/src/pages/AdminPermitTypes.tsx). [`PermitChoice.tsx`](../../web/src/permitform/PermitChoice.tsx) shows non-empty standard conditions during application and in-person issuance. Granting or issuing snapshots `permit_types.standard_conditions` onto `permits.standard_conditions`, so later permit-type edits do not change existing permits.

- **Fee-sheet import (issue #54, built).** Admins import permit types from a fee sheet in [`AdminPermitTypes.tsx`](../../web/src/pages/AdminPermitTypes.tsx) via [`FeeSheetImportPanel.tsx`](../../web/src/permits/FeeSheetImportPanel.tsx).
  - **Template (`GET /admin/permit-types/fee-sheet-template`):** Streams a sanitized CSV template via [`WriteFeeSheetTemplateCSV`](../../backend/internal/permits/fee_sheet_template.go) and [`internal/csv`](../../backend/internal/csv/writer.go).
  - **Upload & preview (`POST /admin/permit-types/fee-sheet/preview`):** Accepts CSV, Excel (`.xlsx`), PDF, PNG, JPEG, or WebP up to 10 MB. [`DetectFeeSheetUpload`](../../backend/internal/permits/fee_sheet_parse.go) enforces size and magic bytes and refuses invalid files with `400 ErrorResponse { message, field: "file" }`. CSV and `.xlsx` files parse on the server using bounded ZIP/XML reads without external XML entity expansion. PDFs and photos call the injected [`FeeSheetExtractor`](../../backend/internal/permits/fee_sheet_ai.go) (`ClaudeFeeSheetExtractor` in [`cmd/server/main.go`](../../backend/cmd/server/main.go), or `503` with field `"file"` when unconfigured). [`PreviewFeeSheet`](../../backend/internal/permits/fee_sheet_service.go) matches existing `permit_types` (`slug` or case-insensitive `name`), suggests active `gl_codes` and `spatialMode`/`inventoryRootId`, and flags warnings and updates for confirmation.
  - **Atomic commit (`POST /admin/permit-types/fee-sheet/commit`):** [`CommitFeeSheet`](../../backend/internal/permits/fee_sheet_service.go) validates every row (GL code ownership, active GL usability, `inventoryRootId` when `spatialMode === "inventory"`, `per_foot` vessel requirement, and `updateConfirmed` for updates) inside one `WithTenantTx` transaction. Any failure rolls back the full batch with `400 ErrorResponse { message, field }`. Successful commits record `setup.permit_type` feed events and a `permit_type.fee_sheet_import` audit entry.
  - **Tests:** [`fee_sheet_test.go`](../../backend/internal/permits/fee_sheet_test.go), [`permit_fee_sheet_e2e_test.go`](../../backend/internal/api/permit_fee_sheet_e2e_test.go), and [`AdminPermitTypes.test.tsx`](../../web/src/pages/AdminPermitTypes.test.tsx).

## Document requirements (built — `internal/documents` + the unified field-requirement model)

The HM can require **file uploads** (driver's license, insurance, boat photo, …) on any custom-field
form — permit-type, vessel-type, or applicant-profile — and decide per field whether each upload is
optional, required before the form can be **submitted**, or required before the permit can be
**approved**. Verification is **presence-is-enough** (no accept/reject). Uploads are **owner-owned**
and reusable; the owner can delete one until it becomes part of an **approved** (granted) record,
then it's **finalized** (locked).

- **Unified requirement model (migration 0060).** The three field tables
  (`permit_type_fields`/`vessel_type_fields`/`profile_fields`) share ONE `requirement` enum —
  **`optional` | `required_to_submit` | `required_to_approve`** — plus a per-field **`config jsonb`**
  (document options) and, on `vessel_type_fields` only, **`required_commercial_only`** (the migrated
  `required_if_commercial` modifier). All three `field_type` CHECKs gained **`document`**. 0060
  backfills `required`→`required_to_submit` and `required_if_commercial`→`required_to_submit` +
  `required_commercial_only=true`. The pure helpers live in **`internal/fields/requirement.go`**
  (`RequiredAtSubmit`/`RequiredAtApprove`/`IsRequired`/`DocumentIDs`); `fields.ValidateFieldValues`
  gained a `document` case (a required document field needs ≥1 doc-id). The web mirror is
  **`web/src/lib/fieldRequirement.ts`** (`requiredAtSubmit`/`requiredAtApprove`/`isRequired`); the
  three HM builders render a 3-level requirement `<select>`; the **insurance** policy requirement on
  vessel types stays a SEPARATE enum (`optional|required|required_if_commercial`).
- **`documents` table (migration 0059, NON-RLS, identity-owned)** — like vessels/insurance (0053):
  `id, identity_id NOT NULL → identities, tenant_id (nullable), storage_key, original_filename,
  content_type, size_bytes, expiry_date, finalized_at, created_at, removed_at` (migration `0157_soft_delete_documents`). A document is **global** (a
  person uploads once, reuses across municipalities); an HM sees it only via a **usage-link**.
  Stored bytes live in **`storage.Store`** (S3 in prod / filesystem in dev — the same Store as the
  raster-ingest staging). Queries (`queries/documents.sql`): `InsertDocument`, `GetDocument`, `GetDocumentForUpdate`,
  `DeleteDocumentOwned` (owner-scoped soft delete setting `removed_at` with `finalized_at IS NULL AND removed_at IS NULL`, `:execrows`),
  `RestoreDocumentOwned` (owner-scoped restore clearing `removed_at`),
  `FinalizeDocuments` (lock by id-array; called on permit grant and when staff checks typed evidence in `#229`), `ListDocumentsByOwner` (active only), `ListMyDocumentEvidence` (active only, merged with `evidence_records`), `ListMyArchivedDocumentEvidence` (archived only), and **`DocumentReferencedInTenant`**
  (the HM usage-link: true iff the doc-id is a value — single or in a multi-file array — in any of
  the tenant's `permit_applications`/`permits` `field_values`, OR is the certificate of a policy linked to a vessel used at the tenant [0087, see "Insurance certificate reading"], OR is an active file linked by an authorized `evidence_records` row in the town; RLS-scoped, no cross-tenant leak).
- **Service (`internal/documents/service.go`):** `Upload` (25 MB cap → `ErrTooLarge`/413; content-type
  allowlist pdf/jpeg/png/heic/webp → `ErrUnsupported`/415; stages into the Store + inserts the row),
  `Open`/`Meta` (read), `Delete` (owner + not-finalized → sets `removed_at`, keeps blob intact, `ErrFinalized`/409), `Restore` (owner + archived → clears `removed_at`), `Finalize`,
  `ReferencedInTenant` (RLS usage-link). Non-RLS reads via `store.Queries()`/`WithTx`; the usage-link
  via `WithTenantTx`.
- **Endpoints:** boater (`RequireAuth`)
  `POST /documents` (multipart `file` + optional `expiryDate` → `Document` JSON; streamed via
  `MultipartReader`+`MaxBytesReader`), `GET /documents/mine` (`?archived=true` returns archived owner documents; `?includeSuperseded=true` includes superseded evidence history), `POST /documents/{id}/restore` (owner restores archived document → `Document`), `GET /documents/{id}` (owner-only stream of active documents, 404 when archived / 403 stranger / 401
  anon), `DELETE /documents/{id}` (owner soft-deletes until finalized → 204/403/404/409, records `document.removed` / `document.restored` in Logbook). HM (`RequireAdmin`)
  **`GET /admin/documents/{id}`** — streams a document the HM may review **via the usage-link**
  (404, not 403, when unknown OR not referenced at their tenant — never leaks another municipality's
  files). Typed evidence actions live under `/admin/evidence*` (`RequireAdmin`) and `/evidence*` (`RequireTenant` and `RequireAuth`) and keep binary downloads separately authorized. The `Document` OpenAPI schema is documentary; the field value stored in `field_values` is a
  **doc-id reference** (a single id, or an array when the field allows multiple).
- **Grant gate + finalize (`internal/applications`, Slice 2 — `grant_documents.go`).** The grant tx
  now refuses unless the holder's submit-required profile is complete AND every **required_to_approve**
  field (permit-type applicant fields + profile, documents included) is satisfied
  (`approveRequirementsMet`) — overridable via **conditional grant** (the existing `AssignRequest.
  conditional` → a conditional permit that auto-clears). On grant, every document the application
  relied on (its permit-type document fields + the holder's profile document fields,
  `collectGrantDocumentIDs`) is **finalized** (`q.FinalizeDocuments`) — locked from owner deletion as
  part of the approved record. (Vessel-document finalize/usage-link is a follow-up — the vessel row
  isn't loaded in the grant tx.) Pure helpers unit-tested; the HM-review endpoint + the gate/finalize
  are e2e-covered (`documents_e2e_test.go`, `grant_documents_test.go`).
- **Web.** The shared **`DocumentField`** (`web/src/ui/DocumentField.tsx`, wired into `DynamicField`'s
  `document` case) is the upload control: a file picker (accept narrowed by the HM's accepted types) +
  optional expiry input, uploaded files shown as download links with a remove ✕ (disabled/explained
  once finalized → 409). When `config.multiple` is true, `DocumentField` accepts multiple files in
  one selection and uploads two files at a time. It keeps valid uploads if a file fails and clears
  the shared expiry date after the batch finishes. The HM builders render the shared **`DocumentConfigEditor`** (accepted types
  · expiry · multiple · instructions → the field's `config`) when a field's type is `document`. The
  apply/profile/vessel forms upload through `DocumentField`; the submit gate skips the string-presence
  check for documents (the server validates). The HM **`PermitRecord`** renders an applicant's
  document field values as **`DocumentLinks`** (downloads via `/api/v1/admin/documents/{id}`). Web
  fixtures + builders migrated to the 3-level requirement; full web suite + build green.
- **Document readability and match check (`internal/documents/check.go`).** After `DocumentField` uploads a file, it calls `POST /documents/{id}/check` with the field label and instructions. The endpoint runs inside the strict OpenAPI server (`RequireTenant`, `RequireAuth`). It checks that the caller owns the document or is an admin for a municipality where the document belongs (`WithTenantTx`). `ClaudeChecker` inspects PDFs (up to 4 pages) and images (JPEG, PNG, WebP) and returns `ok`, `warning`, or `skipped`. When Claude credentials are absent, when the file is HEIC or over 10 MB, or when the AI call fails, the server returns `skipped` and does not block the upload. On `DocumentField`, the file picker defaults `accept` to `image/*,application/pdf` without forcing `capture`, so phones offer both the camera and the file picker. When the server returns `warning`, `DocumentField` shows a dismissible inline warning banner with suggested fixes while keeping the uploaded document ID.
- **Seed.** `backend/seed/{seed,prod_ptown}.sql` map the seeded vessel/profile field requirements to
  the unified model (`required`→`required_to_submit`; `required_if_commercial`→`required_to_submit` +
  `required_commercial_only`). *(Future: a metadata-only document endpoint so pre-existing ids show
  their filename on reload; vessel-document finalization at grant; server-side per-field `acceptedTypes` enforcement; per-file expiry on multi-file
  fields; expiry-driven "document expired" enforcement and badges.)*
