# Vessels and insurance

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Vessels (built — Phase 1a + 1b + 2)

First-class **vessels** owned by global identities (an admin can own vessels the same way),
or recorded by staff with an unknown owner. A user owns many; each has a **type** (kayak, powerboat, …) that drives an
**intelligent expanding form** — pick the type + flip a per-vessel **`commercial`** flag and
the right fields show/become-required. Code lives in `internal/vessels` (the catalog/CRUD +
the Phase 1b HM reads; the Phase 2 configurator).

> **GLOBAL (identity-owned) since migration 0053 (unified identity, Phase C):** `vessels` and
> `insurance_policies` are **NOT tenant-scoped** — no `tenant_id`, no `user_id`, no RLS. They are
> owned by the global **`identity_id`** and shared across every municipality the person uses.
> Since migration **0093**, a discovered vessel can have a null owner identity; insurance stays identity-owned. An HM
> sees them ONLY through a **usage link** — a vessel/policy referenced by an application/permit or an explicit vessel registration at
> the HM's tenant (`ListVesselsUsedAtTenant` / `…ForIdentity` + the insurance variant, rooted in the
> RLS-scoped `permit_applications`/`permits`). There is NO `tenant_id` backstop: every HM read MUST
> go through the usage join. `vessel_types`/`vessel_type_fields` STAY tenant-scoped (RLS) — the
> per-municipality catalog. Self-service is keyed by identity; vessel reads use the **denormalized
> `vessel_type_name`/`vessel_type_slug`** (no RLS join), and the vessel keeps **`origin_tenant_id`**
> (the catalog whose schema validates an owner edit — NOT an isolation column).
> **`documents` (migration 0059) follows the SAME global identity-owned pattern** — non-RLS,
> `identity_id`-owned, HM-visible only via the usage-link (`DocumentReferencedInTenant`). See
> "Document requirements (built)".

- **Tables:**
  - `vessel_types` / `vessel_type_fields` — the per-municipality catalog (tenant-scoped, RLS
    `ENABLE`+`FORCE`, `tenant_isolation` policy — migration **0032**). `vessel_types`: `name,
    slug UNIQUE(tenant_id,slug), position, built_in, active, insurance_show
    (never|always|commercial), insurance_required (optional|required|required_if_commercial)` (the
    `insurance_*` columns are the **type-level** insurance-picker policy, not a schema field).
    `vessel_type_fields`: `vessel_type_id, field_key, label, field_type
    (text|number|date|select|boolean), show (always|commercial), requirement
    (optional|required|required_if_commercial), options jsonb, position, built_in`,
    `UNIQUE(tenant_id, vessel_type_id, field_key)` — the `show`/`requirement` knobs drive the
    "intelligent expand" (effective-visible/required are pure functions of `(field, commercial)`).
  - `insurance_policies` — **GLOBAL, reusable**, identity-scoped (a fleet's business policy entered
    once, linked by many vessels): `identity_id, insured_name, provider, policy_number,
    effective_date, expiry_date` (migration 0053 dropped `tenant_id`/`user_id`/RLS) + the 0087 certificate and coverage columns (see "Insurance certificate reading").
  - `vessels` — **GLOBAL**, identity-owned: `identity_id, origin_tenant_id, vessel_type_id,
    vessel_type_name, vessel_type_slug, name, length_ft (CHECK > 0), commercial,
    insurance_policy_id (FK, ON DELETE SET NULL), field_values jsonb` (migration 0053 dropped
    `tenant_id`/`user_id`/RLS; `tenant_id`→`origin_tenant_id`; 0047 added the denorm type +
    `identity_id`). Core columns = name/length/commercial/insurance + the type FK; **everything else
    lives in `field_values` keyed by `field_key`** (NOT a row UUID — unlike applications, which key
    by the field UUID), driven by the type's schema.
- **Seeded smart defaults:** `vessels.SeedDefaults` (`seed.go`, idempotent per-tenant — no-op
  if any vessel type exists, RLS-scoped via `WithTenantTx`) inserts **7 built-in types**
  (Kayak/Canoe/Paddleboard, Dinghy/Tender, Powerboat, Sailboat, Personal watercraft,
  Commercial/working vessel, Other) + their default field schemas from the built-in field
  catalog (`catalog.go`). Wired into **`platform.Service.Create`** (post-commit, exactly like
  `permits.SeedMooringType` — separate connection needs the tenant row visible) so every
  super-admin-created municipality gets them automatically; the dev/prod seed SQL
  (`backend/seed/*.sql`) seeds the demo tenants the same way. Municipality-scoped (RLS) — one
  HM's types never touch another's.
- **Vessel numbers:** each type, also a new custom type, can have four optional numbers:
  `documentation_number` (USCG documentation), `registration_number` (state registration),
  `hull_id` (HIN) and `serial_number` (manufacturer serial). None is required by default, because
  the person who adds the vessel may not have them at hand. Migration `0183` adds them to the
  types that exist. The vessel page, list, export, search, staff emails and `internal/recordname` use them.
- **`internal/fields`** — the neutral pure field-validation package (`FieldDef`,
  `ValidateFieldValues`, `DecodeOptions`, `MarshalFieldValues`) **extracted from
  `internal/applications`** so `vessels` reuses the typing/required rules without
  cross-importing the domain package (layering / cycle risk). Both `applications` and `vessels`
  import it (convention #15).
- **Validation** (`validate.go`, pure `ValidateVessel` — server is the source of truth):
  `length_ft > 0`; builds the **effective** `[]fields.FieldDef` from only the visible fields
  (`show=always` or `commercial`+checked), marks effective-required
  (`requirement=required`, or `required_if_commercial`+`commercial`), reuses
  `fields.ValidateFieldValues`; **rejects unknown `field_values` keys** (→ 400); enforces the
  **type-level insurance** rule (effectively-visible + required ⇒ a policy must be linked →
  `ErrInsuranceRequired`). Sentinels: `ErrBadRequest`/`ErrInsuranceRequired`/`ErrInvalidInsurance`
  → 400, `ErrVesselTypeUnknown` → 404, `ErrNotOwner` → 403. The service additionally verifies a
  linked policy **belongs to the acting user** (RLS-scoped). All `Service` methods
  (`ListTypes`, `ListMine`/`Get`/`Create`/`Update`/`Delete`, insurance CRUD) run in
  `WithTenantTx`, holder-scoped.
- **OpenAPI/endpoints:** the old application-intake `Vessel` schema (`{name,type,loaFt}`) was
  renamed `VesselIntake`, freeing `Vessel` for the first-class entity (new
  `Vessel`/`VesselType`/`VesselTypeField`/`VesselInput`/`InsurancePolicy`/`InsurancePolicyInput`).
  Schema-read (tenant required, auth-optional → 404 at the apex): `GET /vessel-types` (active
  types + schema + `insurance_*` settings). Self-service (`RequireTenant`+`RequireAuth`,
  holder-scoped to `user_id = me`): `GET /vessels/mine`, `POST /vessels`,
  `GET/PUT/DELETE /vessels/{id}` (DELETE is a SOFT remove since 0084 — see "Vessel photos, the
  vessel page, and vessel removal"), `GET /insurance-policies/mine` (`?archived=true` returns soft-deleted policies),
  `POST /insurance-policies`, `PUT/DELETE /insurance-policies/{id}`, and `POST /insurance-policies/{id}/restore`.
  Since migration `0159_soft_delete_insurance`, `DELETE /insurance-policies/{id}` sets `removed_at` instead of
  deleting the row. Active policy lists, pickers, and vessel links hide or reject removed policies while
  historical permit and vessel reads keep their linked policies. Feed kind: `insurance.restored`. Handlers in `internal/api/vessel_handlers.go`.
- **Verified `Manager` roles on vessel reads (`#191`):** `Vessel` and `AdminVessel` responses include `roles` (`[]VesselRoleEntry`, with `VesselRole` values `Manager` and `Associate`, and never `Owner`). Every vessel with a non-null `vessels.identity_id` projects a verified `Manager` entry on `/vessels/mine`, `/vessels/{id}`, `/admin/users/{id}/vessels`, `/admin/vessels`, and `/admin/vessels/{id}`. Unknown-owner vessels (`identity_id IS NULL`) return an empty `roles` array. Customer reads enforce `identity_id` ownership and hide removed vessels, while harbormaster reads enforce `tenant_vessel_usage` inside `WithTenantTx` and keep removed vessels visible.
- **Web:** the shared **`web/src/ui/DynamicField.tsx`** (the per-field text/number/date/
  select/boolean render switch, **extracted from `Apply.tsx`** and parameterized on the
  value-map key — Apply keys by field UUID, the vessel form by `field_key`; consumed by both,
  convention #15). **`web/src/pages/MyVessels.tsx`** (`/account/vessels`, `RequireAuth`) — a
  list + a smart **`VesselForm`** where the chosen type + the `commercial` checkbox drive which
  fields render/are-required (re-evaluated live), always-present name/length, and a reusable
  **insurance-policy picker** (select existing or add inline) gated by the type's `insurance_*`
  settings. Linked from the boater overlay on `Harbor.tsx`. The **policy sub-form** is the
  shared **`web/src/account/PolicyForm.tsx`** (convention #15) — insured name (required) +
  provider + policy number + effective/expiry dates, handling BOTH create (POST) and edit
  (PUT) via an optional `editing` prop + `onSaved(policy)` callback; it validates insured-name
  presence and (when both dates are set) effective ≤ expiry. **`web/src/pages/MyInsurance.tsx`**
  (`/account/insurance`, `RequireAuth`) is the boater's reusable-policies CRUD page (list ↔
  form master-detail mirroring `MyVessels`): list with an **"Expired"** badge when
  `expiryDate` is past, Active and Archived tabs (`?archived=true` with a Restore action), add/edit via `PolicyForm`, per-row delete (`window.confirm` →
  `DELETE /insurance-policies/{id}`). Both `MyVessels` (inline "Add a policy") and
  `MyInsurance` consume `PolicyForm`. Linked from the boater overlay on `Harbor.tsx`
  ("My insurance") and from the vessel form's picker ("Manage policies").
- **HM read surfaces (usage-link scoped over the GLOBAL vessels — migration 0053):** the
  harbormaster sees a person's global vessels/insurance ONLY where they are USED at the HM's tenant.
  - **`GET /admin/vessels`** (`vessels.Service.ListForTenant` → **`ListVesselsUsedAtTenant`**) —
    vessels referenced by an application/permit at this tenant, with the owner (email/name from
    `identities`) as `AdminVessel` rows (`userId` = the owner identity); tenant-admin only. A vessel
    with no usage link here is invisible. Migration 0092 also admits vessels explicitly registered here by staff.
  - **Broadened `GET /admin/users`** — a new **`ListTenantUsers`** query
    (`backend/queries/auth.sql`: role filter via `sqlc.arg(role)` ∈ {all,admin,user} + a
    `LEFT JOIN` vessel count **by identity_id**, a global count) → `auth.Service.ListTenantUsers` →
    the rewired `ListAdmins` handler (keeps `operationId: listAdmins`; additive **`?role`** param
    [default `all`] + maps **`vesselCount`** onto `AdminUser`). **`ListTenantAdmins`/`auth.ListAdmins`
    is UNTOUCHED** — the platform console (`platform_handlers.go` municipality detail) still uses the
    admins-only read.
  - **`GET /admin/users/{id}/vessels`** (`vessels.Service.ListForUser` → **`ListVesselsUsedAtTenantForIdentity`**)
    — the vessels of the person USED at this tenant. The handler resolves the id of the town record → its
    `identity_id` first (`resolveMemberIdentity`: town record → identity).
  - **`GET /admin/users/{id}/insurance`** (`vessels.Service.ListPoliciesForUser` →
    **`ListInsuranceUsedAtTenantForIdentity`**) — the policies of the person linked to a vessel used at
    this tenant, read-only.
  - **`GET /admin/users/{id}/profile`** (operationId `getAdminUserProfile`, handler
    `GetAdminUserProfile` in `profile_handlers.go`) — any tenant user's applicant profile
    (schema + values) as `MyProfile` (`{fields, values}`), read-only. Backed by
    `profile.Service.GetProfileForUser(tid, userID)` (combines `ListProfileFields` +
    `GetUserProfileValues` in one `WithTenantTx`; RLS scopes to the tenant — mirrors
    `vessels.ListPoliciesForUser`). Gate: extends `profile_e2e_test.go` (admin 200 with the
    fields + the user's values incl. the address; non-admin → 403).
  - All five are realm-restricted (tenant admin only — `RoleAdmin` at the host, else 403; vessels/insurance reads are usage-link-scoped, profile is RLS-scoped).
    Handlers in `internal/api/{admin_handlers,vessel_handlers,profile_handlers}.go`; routes wired
    under the `RequireAdmin` group (`router.go`). Gate: `admin_vessels_e2e_test.go` (directory +
    counts + all-vessels + role filter + per-user insurance + 403/401).
  - **Web:** `pages/AdminVessels.tsx` (`/admin/vessels`) — a flat all-vessels table (owner ·
    type · name · LOA · commercial badge · registration/town-permit). `AdminUsers.tsx`
    broadened from "Manage admins" to a **users directory** (heading/title "Users";
    All/Admins/Boaters filter via `?role` + per-row vessel counts; re-pointed to the generated
    `AdminUser` type). The user page (now `people/PersonPage.tsx`, admin mode; convention #20) shows the account header (**Email ·
    Role · Display name · Status · Email verified · Vessels** count), a read-only **"Profile"**
    section via `GET /admin/users/{id}/profile` (each schema field's label → value, addresses
    comma-joined, empties as "—", "No profile information." when the schema is empty), and the
    user's vessels + insurance as **click-to-expand cards** (each card is an `aria-expanded`
    toggle button): a vessel expands to its full details (type/length/commercial + every
    `fieldValues` entry with a humanized title-cased key + the linked insurance policy inline)
    via `GET /admin/users/{id}/vessels`; an insurance policy expands to all fields (insured
    name/provider/policy #/effective/expiry/status) via `GET /admin/users/{id}/insurance`. Both
    keep the collapsed summary (vessel cross-references its linked policy → "Insurance:
    {insuredName}" / "No insurance"; policy shows a red "Expired" pill when past expiry). The
    Harbor admin overlay gains an **"All vessels"** link and renames "Manage admins" → **"Users"**.
- **Vessel-type configurator (Phase 2 — no migration; reads/writes Phase-1a's tables):** the HM
  edits the per-municipality catalog (the per-type field schema + custom fields/types + the
  insurance policy + per-field Show/Required knobs). Code: `internal/vessels/types_admin.go`
  (`ListAllTypes`/`GetTypeBySlug`/`BuiltInFields`/`CreateType`/`UpdateType`/`DeleteType`) +
  `internal/api/vessel_type_handlers.go` + `router.go`. **Endpoints** (`auth.RequireAdmin`,
  `RoleAdmin` at the host, RLS-scoped): `GET /admin/vessel-types` → an `AdminVesselTypeCatalog`
  (`{types, builtInFields}` — ALL types incl. inactive as `AdminVesselType` rows [each with its
  full field schema + `vesselCount`], plus the built-in field menu `builtInFields` as
  `BuiltInVesselField`s); `GET /admin/vessel-types/by-slug/{slug}` (→ one `AdminVesselType`,
  unknown → 404); `POST /admin/vessel-types`; `PUT /admin/vessel-types/{id}`;
  `DELETE /admin/vessel-types/{id}` (since migration `0156_soft_delete_config`, sets `removed_at` instead of removing the row); `GET /admin/vessel-types?archived=true`; `POST /admin/vessel-types/{id}/restore` (`{name?, slug?}`, 400 `slug` field error on conflict). Partial unique index `vessel_types_tenant_id_slug_key` (`WHERE removed_at IS NULL`) lets staff reuse archived slugs.
  - **Atomic field-set replace** mirrors the permit-type builder: `UpdateType` runs
    `DeleteVesselTypeFields` + `writeTypeFields` in ONE `WithTenantTx` (`Fields != nil` ⇒
    replace), core columns COALESCE-partial (`sqlc.narg`).
  - **Server-enforced built-in integrity** (server is the source of truth): `prepareFields`
    **derives** a built-in field's label/type/options from the catalog (`catalogLookup`),
    overriding client input; a built-in **type's slug is immutable** (a slug change is silently
    dropped, not an error) and it **cannot be deleted** (`ErrBuiltInType` → 409); a custom type
    **in use** by a vessel can't be deleted (`CountVesselsForType > 0` → `ErrTypeInUse` → 409). The
    per-field Show (`always`/`commercial`) + Required (`optional`/`required`/
    `required_if_commercial`) knobs and the type-level `insurance_show`/`insurance_required` are all
    editable. Slug: malformed → `ErrInvalidSlug` (400), per-tenant duplicate → `ErrDuplicateSlug`
    (409); unknown id/slug → `ErrTypeNotFound` (404). **`builtIn` is additive-optional on the
    `VesselTypeField` OpenAPI schema** — the boater `GET /vessel-types` read ignores it.
  - **Web:** `web/src/pages/AdminVesselTypes.tsx` (`/admin/vessel-types` + `/:slug`) — the builder
    mirroring `AdminPermitTypes`: per-field Show/Required selectors, the type-level insurance
    settings, "add built-in field" (from the catalog menu) + "add custom field", built-in guards
    (slug read-only, no delete, built-in field label/type read-only). Creating a custom type uses **Create vessel type**;
    editing an existing type autosaves through `useAutosave` and `SaveStatus`, with **Done** to flush and return to the list. The Harbor
    admin overlay (`Harbor.tsx`) gains a **"Vessel types"** link. **Phase 1a's boater form picks up
    schema edits automatically** (it renders from `GET /vessel-types`).
- **Mooring-application integration (built):** the apply flow + `/moorings/validate` resolve the
  chosen vessel **by the acting global identity** (`AuthedIdentityID` / `GetVesselForIdentity`) to
  size the reserved radius from `length_ft` and snapshot the vessel onto the application — see the
  swing-circle section. Vessels being global means a boater's vessel is reusable across every
  municipality they apply at.

### Add a vessel for a customer or unknown owner (issue #14; migrations 0092–0093)

- **Web:** `/admin/vessels` has **Add vessel** → `/admin/vessels/new` (`vessels/AdminVesselCreate`).
  Choose an active existing customer using `people/CustomerPicker`, or select **Owner unknown**, then reuse `account/VesselForm`.
  Save returns to the list, where the vessel links to its existing admin detail page.
  Changing customers clears the vessel form and insurance selection. Creating customers is outside this flow.
- **API:** `POST /admin/vessels` takes `AdminVesselInput` (`VesselInput` plus either `customerUserId`, the town record HERE, or explicit `ownerUnknown: true`).
  Requires a tenant admin and CSRF. `vessels.CreateForAdmin` resolves the active town record with RLS,
  validates the current town's active type, and uses the same `createTx`/`validateWrite` as personal creation.
  The customer owns the global vessel. No application, permit, charge, invoice or welcome email is created.
  Invalid fields return `ErrorResponse {message, field}`. Document references must belong to the owner on personal writes too.
- **Unknown owners (0093):** `vessels.identity_id` is nullable; no identity or placeholder person is created.
  `AdminVessel.userId` is null; owner email is empty and owner record/name are null. Lists and detail use LEFT JOIN identities.
  The town registration remains mandatory for staff visibility. Personal account reads/writes reject the null owner.
  Discovery skips owner-document and insurance requirements, and rejects supplied references. Other vessel requirements still apply.
  Staff can add private photos; single/batch uploads and share edits refuse owner sharing on the server.
  The timeline remains readable; the composer and photo-share toggles are hidden. No owner email or thread is created.
  Owner assignment after discovery is not part of this change. Rollback 0093 refuses while null owners exist; never fabricate owners or delete records to roll back.
- **Visibility:** `tenant_vessel_registrations` has `(tenant_id, vessel_id)` as its primary key and forced RLS.
  The `tenant_vessel_usage` view combines application references and explicit registrations with
  **`security_invoker=true`**. Every underlying read applies the caller's RLS, including when the view owner is a superuser.
  Admin vessel lists, customer vessels, detail/photos/conversations, insurance and certificate authorization use this root.
  It does not expose the customer's other vessels or policies. Merely having an origin tenant or a town record grants no visibility.
  Existing permit references still work without any backfill. A removed vessel stays visible to its town as before.
- **Insurance:** the admin form only offers the customer's policies already visible through this town's usage root.
  The service enforces both visibility and ownership. It cannot create a new policy or reach staff's personal insurance.
  If a type requires a policy and none is available, the customer must first share the required policy through the existing flow.
- **Documents:** `POST /admin/users/{id}/documents` uploads for an active customer HERE, with the existing size/type checks.
  It is documented in OpenAPI but hand-mounted for multipart streaming (excluded from Go strict-handler generation).
  `DocumentField` takes the selected customer in admin mode; uploaded documents belong to that customer's identity.
  Admin vessel creation accepts only that customer's uploads from this municipality.
  Unlinking or cancelling leaves the uploaded file in the customer's account. Owner deletion is unchanged.
  Staff download access begins once the document is referenced by a visible vessel; the query also checks document ownership.
- **Audit:** creation, town registration, `vessel.create` admin audit and the existing `vessel.added` feed event commit together.
  Customer uploads write `document.upload` audit and `document.uploaded` activity; an audit failure compensates the upload.
- **Verification:** `AdminVesselCreate.test.tsx` covers creation, validation, server errors, customer changes, cancel,
  document references, upload-in-progress protection and load retry. `TestAdminVesselCreateE2E` covers ownership, no permit/fee side effects,
  auth/CSRF, inactive/foreign customers and types, private insurance, documents, audit/feed, and cross-town detail access.
  `TestTenantVesselRegistrationsMigration` checks RLS on the table and security-invoker view, plus down/up.
  Migration down preserves vessels but drops the explicit town links;
  export registrations before a rollback if those links must be restored later.

### Vessel photos, the vessel page, and vessel removal (built; migration 0084, `internal/vessels/photos.go`, `web/src/vessels/`)

**Vessel details redesign (#134).** The decisions and acceptance details live in
`docs/designs/vessel-details/README.md`.
The shared owner/admin page uses facts left and history right on desktop; facts come first on phones.
`VesselHeader` supplies the photo, identifiers, owner contacts, policy/permit summaries and a single distinct permitted location.
`VesselFacts` renders configured field labels through `FieldsBox` (`Unknown · Add` inline `FormShell` autosave for owners, read-only display for staff). Owners open `VesselForm` with Edit vessel details; Done returns to facts.
Staff have no new global vessel or policy write. Removed vessels show a dated banner and a message refusal.
`VesselPeople` reads only the accessible owner's municipal profile and the linked policy's agent.
`GET /[admin/]vessels/{id}/records` validates vessel access, then uses tenant-scoped record keys and existing permit/billing reads.
It returns each granted permit or ungranted application, including historical applications, with the ledger's payment state.
Several active permits and locations have explicit count summaries; the map never becomes a vessel Location field.
Issue a permit presets the authorized customer and vessel. Invalid presets never silently choose another vessel.
The issue endpoint retains its ownership validation. A validated return link opens the vessel after cancellation or issuance.
One `VesselHistory` combines conversation entries, authorized photos and the scoped admin Logbook's activity rows.
It uses source identities, newest-first local-day groups and All/Photos/Messages filters with distinct photo counts.
The activity component retains paging, polling and pause behavior. Vessel history keeps date/search/minor/order controls and its own three facets.
Main and person Logbooks retain their activity categories and person selection. Owners never mount that admin component.
`VesselPhotos` manages uploads and photo actions without a separate gallery. Header and history thumbnails open `VesselPhotoViewer`.
Header Add photos and the owner's `VesselHeaderPhoto` camera open one upload modal, without inserting a panel above the Logbook.
The camera preselects the profile-photo option. File selection does not upload until Add photos is confirmed.
Cancel resets the draft; a refusal retains captions and unsaved files. Partial-upload retries skip saved photos.
Uploads and the viewer share `ui/Dialog` for focus containment, an inert background, scroll lock and focus return.
Closing is disabled while uploads run. Message-composer attachments remain separate and retain their existing visibility rules.
`ui/PhotoDropzone` supplies visible Drop photos here targets in the upload modal and a compact composer variant.
It validates JPEG/PNG/WebP and the 20 MiB file limit for both picker and drops, tracks nested drag entry/leave,
blocks file navigation while mounted, and ignores disabled/busy drops. Invalid selections preserve the prior files and caption.
The viewer retains caption/share/profile/delete permissions, contains keyboard focus, closes with Escape and restores focus.
`MessageComposer` supplies shared UI to vessel, permit and general-message adapters without nested forms.
Permit Ask for a reply retains request-info transitions. General messages retain audience preview and confirmation.
Migration 0096 adds nullable `vessel_messages.email_requested/email_status`; historical messages acquire no inferred delivery evidence.
Staff vessel messages accept optional `notifyEmail`. Omission preserves notification behavior; false saves in app without an owner email.
`VesselThread.emailAvailable` supplies capability. Explicit email requests fail when unavailable. SMS remains outside this conversation API.
Email status records pending, provider acceptance, failure or unavailable confirmation. A sent badge does not claim delivery.
The migration down refuses recorded choices. API, SQL and generated clients change together.

A person uploads photos of
their vessel and picks a **profile photo** that shows beside the vessel everywhere it is listed.
The harbormaster adds photos too (damage, tackle, the state before a storm), **shared with the
owner or not**. A person **removes** a vessel from their account; the harbormaster still sees it.

- **Tables (0084, 0160).** `vessel_photos` is GLOBAL (no tenant key, no RLS — like `vessels` and
  `documents`): `vessel_id` (CASCADE), `source` (`owner|harbormaster`), `tenant_id` (the
  municipality of a harbormaster photo; NULL for an owner photo), `uploader_identity_id` /
  `uploader_user_id`, `shared_with_owner`, `storage_key` + `thumb_storage_key` (in
  `storage.Store`, `vessel-photos/<vesselId>/<photoId>[.thumb.jpg]`), `content_type`,
  `size_bytes`, `width`/`height` (oriented), `caption` (≤ 300), `created_at`, and `removed_at`
  (migration `0160_soft_delete_media`); a CHECK ties the
  source to the tenant and the sharing (an owner photo is always shared). `vessels` gains
  **`removed_at`** (set by the owner's remove, never cleared) and **`hero_photo_id`** (FK →
  `vessel_photos ON DELETE SET NULL`). Removing a hero vessel photo clears `hero_photo_id` inside
  the same transaction. The 0084 down refuses while a photo exists or a vessel is removed; the
  0160 down refuses while any soft-deleted `vessel_photos`, `mooring_photos`, or `attachments` row
  exists.
- **ONE visibility rule**, in SQL (`ListVesselPhotosForOwner` / `ListVesselPhotosForTenant`)
  and in Go (`photoVisibleTo`, pure): the **owner** sees owner photos and SHARED harbormaster
  photos; **a harbormaster at municipality T** sees owner photos and T's own photos — never
  another municipality's, shared or not. The owner may caption/delete only their own photos;
  a harbormaster only the municipality's (else 403 `ErrPhotoNotYours`). **The profile photo is
  the owner's choice** (`PUT /vessels/{id}/hero {photoId|null}`; a photo the owner cannot see →
  400 `field: photoId`); a harbormaster has no hero route. The feed's hero kind is `vessel.hero_set`.
- **Who reaches a vessel.** The owner: `vessels.Service.Get` reads the UNSCOPED `GetVessel`
  (as `Update` does): a different owner → `ErrNotOwner` (403, the same as an unknown id, so
  ids never leak); `removed_at` set → **`ErrRemoved` → 404** on every owner route. The
  owner-scoped `GetVesselForIdentity` gains `removed_at IS NULL`, so apply, issue and
  `/moorings/validate` refuse a removed `vesselId` with no code change; `ListVesselsByIdentity`
  excludes removed vessels. The harbormaster: the usage-link — `VesselUsedAtTenant(id)` (an
  application or a permit here, removed or not) then `GetVesselForTenant` (inside
  `WithTenantTx`; `owner_member_id` = the town record of the owner HERE via a LEFT JOIN on `users`,
  which RLS narrows to this municipality, null when the owner has no record yet; the first staff message or photo share creates it, see `ensureOwnerRecordTx`). Not used here → 404, never 403.
- **Upload (`image.go`, pure + tested).** JPEG, PNG, WebP only (HEIC → 415 "Use a JPEG or
  PNG photo."; Safari on an iPhone converts HEIC to JPEG when the input accepts
  `image/jpeg,image/png,image/webp`), ≤ **20 MB**, ≤ **1000 photos per vessel per source** (the
  owner; each municipality; raised from 50 in issue `#486`), > **40 megapixels** → 400 (`image.DecodeConfig` before any decode).
  `Thumbnail` applies a JPEG's EXIF orientation (`exifOrientation`, a small APP1/IFD0 parser —
  no dependency) and scales the longest side to **480 px** (`golang.org/x/image/draw`,
  JPEG q85). **The original is stored as uploaded** (a damage photo is evidence). Order: the
  original, the thumbnail, the row; a failed insert deletes both objects; deleting a photo sets
  `removed_at = now()` and preserves both objects in `storage.Store`. `vessels.Service.SetBlob(store)` gives the
  service the object store (`main.go` and `map_e2e_test.go`); without it the photo routes 503.
- **Routes.** Owner (`RequireAuth`): `GET /vessels/{id}/photos` (`?archived=true` lists archived
  photos), `PATCH … /{photoId} {caption}`, `DELETE … /{photoId}`, `POST … /{photoId}/restore`,
  `PUT /vessels/{id}/hero`; harbormaster (`RequireAdmin`):
  `GET /admin/vessels/{id}` (`AdminVessel` + `insurance`, + `ownerMemberId`), `GET … /photos`
  (`?archived=true` lists archived photos), `PATCH … /{photoId} {caption?, sharedWithOwner?}`,
  `DELETE … /{photoId}`, `POST … /{photoId}/restore`. Active queries, hero checks, and
  conversation attachments exclude rows where `removed_at IS NOT NULL`. Mutating or selecting an
  archived photo as the profile photo returns `404` or `400`. `GET /admin/vessels`
  lists removed vessels too (`removedAt`). The multipart **`POST …/photos`** (`file`,
  `caption`, admin `shared`) and the binary **`GET …/photos/{photoId}/image?size=thumb|full`**
  (with optional `&archived=true` for authorized viewers)
  are **hand-mounted and NOT in the OpenAPI spec**, like `/documents`
  (`vessel_photo_handlers.go`; `readPhotoUpload`, `streamPhoto`). The image routes send
  `ETag "<photoId>-<size>"` + `Cache-Control: private, no-cache` and answer **304** to a
  matching `If-None-Match` AFTER the visibility check, so an unshared photo stops showing for
  the owner at once. `GET /vessels/{id}/photos` and `GET /admin/vessels/{id}/photos` accept
  optional `limit` (1 to 200) and `offset` (0 or more) query parameters. Both endpoints return
  `X-Total-Count` and `X-Has-More` headers while keeping the `VesselPhoto[]` response array. Refusals are `ErrorResponse` with `field` (`photoRefusal`;
  `writeAPIErrorField`/`writeJSON` in `router.go`). `Vessel`, `AdminVessel` and `VesselDetail`
  carry `heroPhotoId` + `removedAt` (null on an owner read; a null is omitted from the JSON).
- **Audit + feed.** A harbormaster photo mutation runs in ONE `WithTenantTx`: the usage-link
  check, the photo row (global, written in the tenant tx), the `admin_audit_log` row
  (`vessel.photo.add|update|delete|restore`; `target_user_id` = the town record of the owner here;
  `detail` = `{vesselId, vesselName, photoId, shared?, caption?}`) and the feed row through
  `feed.RecordActing` (`auditPhoto`; `feed.AuditKind` returns false for `vessel.photo.*`,
  because one audit action maps to two kinds). Owner photo writes are global (`store.Queries()`)
  and record through `recordPersonal` after the write. Kinds (convention #21, `CategoryVessels`):
  `vessel.photo_added` (major), `vessel.photo_removed`, `vessel.photo_restored`,
  `vessel.photo_updated` (a caption),
  `vessel.photo_shared` (shares or unshares; the sentence says which), `vessel.hero_set` (all
  minor); `vessel.removed` is unchanged. The admin rows link to `/admin/vessels/{id}`.
- **The person's profile photo (migration 0085, `internal/people`, `internal/images`).** One
  picture per PERSON (the identity is global, so the photo is): `identities.photo_key`,
  `photo_thumb_key`, `photo_content_type`, `photo_updated_at` (the down refuses while a photo
  is set). **`internal/images`** is the shared thumbnail code (`Thumbnail`, EXIF orientation,
  `ErrTooManyPixels`; moved out of `vessels`): both photo kinds use it. `people.PhotoService`
  (`Set` writes the new objects, then the keys, then deletes the old objects; `Clear`; `Open`;
  `Stamp`/`ETag`) is given to the server with `SetPeoplePhotos` (`main.go`, `map_e2e_test.go`).
  Routes, hand-mounted (multipart + binary, not in the spec): `POST /me/photo` (`file`) → 200
  `{photoUpdatedAt}`, `DELETE /me/photo` (404 when none), `GET /me/photo/image?size=`, and
  `GET /admin/users/{id}/photo/image` (the person's, through `resolveMemberIdentity`; a
  person with no record here → 404). The ETag is the identity + `photo_updated_at` + size, so a replaced photo
  is never served from the old cache; **`Me.photoUpdatedAt`** and **`AdminUser.photoUpdatedAt`**
  (null = none) tell the web whether to draw a photo and bust its URL (`?v=`). Feed:
  `person.photo_updated` (minor; set, replaced or removed). Web: **`ui/PhotoPicker`** is the
  generic overlay button (a picture + the camera button + the hidden file input; the vessel
  `ProfilePhotoPicker` and `people/PersonPhotoPicker` wrap it); **`people/PersonAvatar`** is THE
  picture of a person (the photo, else initials on the brand color; `personPhotoUrl(mode,
  memberId, photoUpdatedAt)`), used by `PersonHeader` (an `avatar` slot), the account menu
  trigger (`ResidentBar`), the admin person page and the users list (`AdminUsers`: the name
  leads, the email is the quieter second line, since admins look people up by name); **`PersonPhotoPicker`** (+
  `RemovePersonPhotoButton`) uploads and then `refresh()`es the signed-in state so every
  avatar follows: on My profile (a "Profile photo" card) and in the My account header. The
  harbormaster never sets another person's photo. Tests: `db/migrate_identity_photo_test.go`,
  `images/image_test.go`, `api/person_photo_e2e_test.go`, the feed step, web
  `pages/MyProfile.test.tsx`, `people/PersonPage.admin.test.tsx`.
- **The owner is told through the vessel conversation** (it replaced the one-way
  `OwnerNotice` → `NotifyMember` announcement; see "Vessel conversations, the inbox and the
  vessel timeline"). A harbormaster photo that becomes visible to the owner (added shared, or
  shared later) writes ONE system entry in the vessel thread per request ("The harbormaster
  shared 2 photos."), unread for the owner, a bell item, and an email with the photos inline.
  A caption change, an unshare or a delete tells the owner nothing. The share creates the town record of the owner when there is none. Skipped for a blocked
  owner, an unknown owner or a removed vessel. `messaging.NotifyMember` still exists but photos do not use it.
- **Web (`web/src/vessels/`).** `photoUrl.ts` (pure: `vesselPhotoUrl(mode, …)`,
  `vesselPagePath(mode, id)` — the viewer's OWN area, convention #20). **`VesselAvatar` is
  THE vessel picture** (the profile thumbnail, or a boat placeholder with `role="img"`
  "No photo of {name}"; `sm`/`md`/`lg`); nothing else renders a vessel image. **`ProfilePhotoPicker`** is the owner's avatar with an overlay button ("Add a profile
  photo" / "Change profile photo"): one click opens the file picker, the file is uploaded as a
  photo and made the profile photo in one go (`uploadVesselPhoto` + `PUT /vessels/{id}/hero`),
  then `onChanged(heroPhotoId)` tells the parent. Personal area only (the harbormaster cannot
  set the profile photo): `VesselCard` (My account passes
  `onHeroChanged`) use it; the admin area draws the plain `VesselAvatar`. The avatar sits
  BESIDE the card's expand button, never inside it (a button in a button is invalid HTML).
  **`uploadPhoto.ts`** (`uploadVesselPhoto`, `uploadAdminVesselPhotos`, `commitAdminVesselPhotoDrafts`) handles single uploads, 2–10 file multipart batches, and 11–50 file draft commits (`VESSEL_PHOTO_BATCH_MAX = 50`). It returns the server's message on a refusal. `VesselPhotos` is
  the photo manager in both modes (upload with a caption and, admin, "Share these with the owner";
  the source line: "Added by the {municipality} harbormaster" for the owner, "Shared with the
  owner" / "Not shared with the owner · {name}" for the admin; a dialog with the full image,
  caption autosave field (`SaveStatus`), **Make profile photo** (personal only), the share checkbox (admin, own
  photos), Delete (click twice); a 4xx shows the server's message in a `role="alert"`).
  **`VesselPage`** (`mode`): `/account/vessels/:id` (`RequireAuth`: the header with the `lg`
  avatar, facts with an in-place `VesselForm` editor, the combined Logbook,
  and **Remove this vessel** in two clicks) and `/admin/vessels/:id` (`RequireAdmin`:
  the owner as a link to `/admin/users/{ownerMemberId}` when set, "Removed by the owner on
  {date}", read-only facts, contacts, permits, insurance and the combined Logbook). `MyVessels` rows are `RowLink`s with the
  `sm` avatar (Edit/Delete moved to the page); "Add a vessel" opens the new vessel's page on
  save. `AdminVessels` (`web/src/pages/AdminVessels.tsx`) uses `IndexPage` (`listKey: "vessels"`,
  #190 preferences, and `useIndexUrlState`), reading `GET /api/v1/admin/vessels/directory` (#181,
  #200). `GET /api/v1/admin/vessels` stays unpaged for `Logbook`, `PermitVesselsPanel`, `VesselsBox`,
  and `VesselForm`. Each `AdminVessels` row shows a **Removed** badge when `removedAt` is set and
  shows `Owner unknown` when no identity is linked. `VesselCard` takes `mode`, shows the
  avatar, an **Open →** link and the Removed badge (`VesselLike` gains `id`, `heroPhotoId?`,
  `removedAt?`); `PersonPage` and `PermitRecord` pass their mode. `VesselForm` now passes each
  field's `config` to `DynamicField` (a document-type vessel field's accepted types and
  instructions were ignored before). The webui `routeTable` has both `/…/vessels/:id` rows.
- **Tests:** `db/migrate_vessel_photos_test.go` (0084 up, the CHECKs, the hero FK, down and
  its refusals), `vessels/image_test.go` (the eight orientations, thumbnail sizes, the
  megapixel guard), `vessels/photos_test.go` (the visibility rule, the sentences, the upload
  checks), `api/vessel_photos_e2e_test.go` (the whole walk-through: limits, thumbnail,
  ETag/304, hero, the usage-link, private vs shared, a second municipality, the 50 limit, the
  removed vessel on every route and on apply), `api/directory_vessels_e2e_test.go` (paged
  directory counts, insurance statuses, locations, sorting, isolation, and unknown owners), the
  five kinds in `activity_feed_e2e_test.go`, `api/vessels_e2e_test.go` (the removed contract);
  web `vessels/photoUrl.test.ts`, `vessels/AdminVesselCreate.test.tsx`,
  `vessels/VesselPage.{personal,admin}.test.tsx`, `pages/{MyVessels,AdminVessels}.test.tsx`.
- **Vessels CSV export (issue #237):** `POST /admin/vessels/directory/export` (`exportVesselsDirectoryCsv`) streams a UTF-8 BOM CSV attachment for the Vessels directory.
  [`router.go`](../../backend/internal/api/router.go) mounts the route inside `auth.RequireAdmin`.
  [`export_vessels.go`](../../backend/internal/api/export_vessels.go) uses [`internal/csv.Serve`](../../backend/internal/csv/export.go) with `CsvExportRequest` and no row cap.
  [`ExportVesselsDirectory`](../../backend/queries/vessels_export.sql) runs inside `WithTenantTx` and joins `tenant_vessel_usage` and `permit_vessels`.
  Global vessels without town usage never export, even when `selectedIds` lists their IDs.
  The endpoint allows only the 11 visible columns (`vessel`, `owner`, `loa`, `registration`, `location`, `insurance`, `hullId`, `documentation`, `serial`, `draft`, `makeModel`).
  Unknown columns return `400` (`field: "columns"`).
  The handler prints `ft` units, keeps `0 ft` distinct from blank, shows `Commercial` or `Recreational`, and writes `Owner unknown` when no owner exists.
  It loads active locations in batches through `ListVesselsDirectoryLocations` and never prints raw `field_values` JSON.
  Each export writes one audit row and one Logbook row ([conventions](conventions.md), number 26).
  Tests live in [`api/export_vessels_e2e_test.go`](../../backend/internal/api/export_vessels_e2e_test.go).

## Insurance certificate reading (built; migration 0087, `internal/insurance`, `web/src/account/`)

A boater uploads their certificate of insurance (a PDF, or a photo of the card) and the
server reads the policy details with Claude into the policy form. The boater checks the
values and saves. The certificate stays linked to the policy.

- **Credentials: workload identity federation, with the server as its own OIDC issuer —
  no API key, and nothing that expires** (see "Claude workload identity federation" below).
  With the four federation IDs set, `main.go` uses `insurance.NewFederatedClaudeReader`; the
  SDK exchanges the server's own identity token for a 1-hour access token and renews it.
  Fallback only: with no federation IDs, `insurance.NewClaudeReader` lets the SDK read
  `ANTHROPIC_API_KEY` (a service account key, which expires and must be renewed by hand).
  Careful: the Go SDK adds `ANTHROPIC_API_KEY` from the environment as a header, and its
  federation middleware does nothing when a request already has one, so a leftover key
  would silently replace federation. The federated reader removes both key headers
  (`insurance/setup_test.go` checks the headers sent). The choice lives in
  `insurance.ChooseReader` (federation, else the key, else off) and `insurance.WarmAfter`;
  `main.go` only calls them. Delete the key once federation works. `config.ClaudeConfigured()`
  only checks that a variable is set; it never reads a value. No credential ⇒ `main.go` does not build the service, the
  route answers **503** and `Me.features.insuranceExtraction` is false, so the web hides the
  picker. `ANTHROPIC_MODEL` (default `claude-opus-5-5`) is the model: effort `low`,
  `max_tokens` 4096, structured outputs (a strict JSON schema, every field nullable, the
  `required` list sorted so the request is byte-stable), no beta header, no citations
  (incompatible with the schema). The system prompt is frozen (no dates or ids) and tells the
  model the document is data, which liability figure to copy (the P&I each-occurrence limit,
  never hull value, medical, towing, spill or pollution liability), and to add warnings.
- **Cost and limits.** At most the first **4 pages** go to the model (`pdfcpu`, stateless configuration, counts and
  trims under a cooperative 10 s timeout — pdfcpu checks the context only on reads, so a hostile PDF can run longer; a panic inside it is recovered and the row finished as `failed`; the stored file is whole). One read is a few thousand input
  tokens per page and a few hundred output tokens — a few cents (the live fixture test prints
  the exact counts). **`insurance_extractions`** (global, identity-owned, non-RLS like
  `documents`) holds one row per reading: `pending` → `ok` | `failed`, the model, tokens,
  duration and a cut error text (never the answer). **The slot is reserved before the model
  call:** `Service.reserve` runs one tx with `pg_advisory_xact_lock(hashtext(identity))`,
  counts this person's rows in 24 h and 30 days and everyone's in 24 h, refuses with a
  `*LimitError` (→ **429** `ErrorResponse`, field `file`, the sentence from `LimitMessage`),
  else inserts the `pending` row; `finish` updates it afterwards under
  `context.WithoutCancel` + 5 s, so a client that disconnects mid-call still pays its slot. A
  crashed server can leave a `pending` row, which counts for 24 h (accepted). Limits: **5 per
  person per day, 15 per 30 days, 200 per deployment per day** (`INSURANCE_EXTRACTION_DAILY_CAP`,
  0 or less = none) — the deployment cap is the spending ceiling (a global advisory lock after the person lock makes it exact). A request refused before
  the call (type, size, a limit) writes no row and stores no file.
- **The route** `POST /insurance-policies/extract` is IN the OpenAPI spec (`extractInsurance`)
  but **hand-mounted** (multipart) like `/admin/depth-survey`; a stub `ExtractInsurance`
  satisfies the strict interface. `RequireTenant` + `RequireAuth`; the session is checked
  before the 503. The handler buffers the `file` part (≤ 10 MB, `insurance.MaxUploadBytes`)
  and passes only the bytes: **the service detects the type from the bytes**
  (`http.DetectContentType`, plus `%PDF-` anywhere in the first 1 KB) — PDF, JPEG, PNG, WebP
  — and ignores the browser's header; anything else → **415** "Use a PDF, JPEG or PNG."
  (HEIC on purpose: the web's `accept` list makes an iPhone send JPEG). The file is stored
  through `documents.Service.Upload` as the boater's document (deletable until finalized; an
  abandoned or failed read leaves it, the owner's delete is the only cleanup). The answer is
  **200 `InsuranceExtraction {documentId, readable, fields, notes}`**; a field that was not
  found is OMITTED from the JSON (treat absent and null alike). A failed read (a PDF pdfcpu
  cannot open, a timeout, an API error, a refusal, an answer cut at `max_tokens`, bad JSON,
  "not a certificate") is `readable: false` with one note and the document kept — never a
  500. `Normalize` (pure) trims, bounds to 200 runes, parses seven date prints to
  `YYYY-MM-DD`, converts dollars to cents (≤ 1e12, else dropped with a note), adds the
  reversed-dates and expired notes, and keeps at most 5 of the model's warnings. **Nothing is
  saved by the read**: the boater's Save goes through the normal policy routes.
- **Schema (0087).** `insurance_policies` gains `document_id` (→ `documents`, SET NULL),
  `liability_limit_cents`, `vessel_name`, `hull_id`, `agent_name`, `agent_phone`,
  `agent_email`; `InsurancePolicy`/`InsurancePolicyInput` and `PermitInsurance` carry them
  (strings ≤ 200 characters, counted in runes, `policyFieldRefusal`). `documentId` must be a
  document the caller owns (`policyInputRefusal` → 400 `field: documentId`; a DB error there
  is a logged 500, never a user error); absent or null = no certificate. The harbormaster
  opens a certificate through the document usage-link, which gained the branch "the
  certificate of a policy linked to a vessel used at this municipality"
  (`DocumentReferencedInTenant`); another municipality gets 404. The 0087 down refuses while
  any extraction row exists.
- **Web.** `PolicyForm` shows **"Fill from your insurance certificate"** (`CertificatePicker`)
  only when `me.features.insuranceExtraction`; the file input is visually hidden with the
  label "Choose your insurance certificate" and accepts multiple files through a bounded queue (`CONCURRENCY = 2`). `readCertificate` (`account/certificate.ts`)
  posts through the shared **`lib/postForm.ts`** (moved out of `vessels/uploadPhoto.ts`; a
  network or JSON failure is `{ok:false, message}`, never a throw). The picker shows each uploaded certificate with a remove button and merges found fields into the policy form. The form keeps the primary certificate `documentId` and tags each filled input "From your certificate" until the person edits it; the notes are a
  persistent list; an existing policy's certificate is a "View certificate" link and the
  button reads "Replace certificate". New inputs: liability limit (dollars, `step 0.01`),
  vessel name, hull ID, agent name/phone/email. `InsuranceSummary`/`InsuranceCard` take a
  REQUIRED `mode` and build the certificate link for the viewer's area
  (`certificateUrl`: personal → `/api/v1/documents/{id}`, admin → `/api/v1/admin/documents/{id}`).
- **Feed:** `insurance.certificate_read` (minor, `CategoryVessels`, `recordPersonal`, detail
  `{documentId, readable}`); `insurance.added`/`updated` detail carries `documentId`.
- **Tests:** `db/migrate_insurance_certificates_test.go`; `insurance/*_test.go` (normalizer,
  the trim proving pages 1–4 are kept, limits, the Claude request against a fake HTTP server,
  the service incl. 10 parallel calls → exactly 5 rows and a canceled request that still
  finishes its row); `api/insurance_extract_e2e_test.go` (the fake reader: refusals, the
  draft, a failed read, saving with the certificate, foreign/unknown `documentId` on POST and
  PUT, the owner/admin/second-municipality document access, the limits, 401/403, the off
  state); `api/policy_input_test.go`; web `account/PolicyForm.test.tsx`, the PersonPage
  cases. **`insurance/live_test.go` runs only with `HARBOR_CLAUDE_LIVE_TEST=1`** and a
  credential, reads the fixtures in `docs/superpowers/specs/fixtures/coi/` (real personal
  data, in `.gitignore`: **never commit them**), and prints the token counts.

## Private Logbook attachment uploads (migration 0099)

The composer creates local thumbnails and uploads two attachments at a time to uploader-private
`vessel_photo_drafts`. They stay outside photo lists, image routes, history and notifications.
PUT/GET/DELETE `/[admin/]vessels/{id}/photo-drafts/{draftId}` reserve immutable file identities,
report status and cancel unpublished drafts. Tenant RLS, uploader identity, vessel and owner/staff
context all apply. Only explicit message Send promotes `photoDraftIds` in the message transaction.
The existing `photoIds` contract remains available. Cancellation cannot delete committed photos.

The browser reports actual XHR byte progress, then Processing photo and Ready to send. It retains
text and previews on failure, supports per-file cancel/remove/retry and reuses ready drafts after a
lost response. Unmount revokes local URLs and discards unpublished drafts. An expiry sweep every
ten minutes cleans private objects after 24 hours (cancelled drafts sooner), with a grace period
beyond the maximum upload duration. Failed deletion retains metadata; preview NoDelete still applies.
The standalone Add photos dialog keeps its explicit publication action.

Design and lifecycle details: `docs/designs/vessel-details/background-photo-uploads.md`.

## Document evidence projections (issue #174)

Three endpoints list authorized files without changing storage tables:

- `GET /documents/mine` returns `DocumentEvidenceItem` rows for the signed-in person. It reads active (`removed_at IS NULL`) owned `documents` and references in `identities.profile_values`, non-removed `vessels`, `insurance_policies`, and current-town `permit_applications` and `permits`. Pass `?archived=true` to list soft-deleted documents owned by the caller, and `POST /documents/{id}/restore` to restore one.
- `GET /admin/users/{id}/documents` runs inside `WithTenantTx` for one town `users` record. It returns `404` when the record does not exist in the town. It gathers references from `identities.profile_values`, town `permit_applications` and `permits`, `vessels` in `tenant_vessel_usage`, and linked `insurance_policies`.
- `GET /admin/vessels/{id}/documents` runs inside `WithTenantTx` for one vessel in `tenant_vessel_usage`. It returns `404` when the town does not use the vessel. It gathers references from `vessels.field_values`, the linked `insurance_policies` row, and town `permit_applications` and `permits`.

Each projection deduplicates rows by document ID and collects every authorized source label. Plain-text fields never match document rows. Linked `insurance_policies` metadata appears only when the caller can access that policy. `DocumentReferencedInTenant` joins `identities` through `users` inside `WithTenantTx` so the harbormaster can open profile documents via `GET /admin/documents/{id}` without reading non-member profiles.

## Typed evidence metadata (issue #193; migration 0137)

The [`evidence_records`](../../backend/migrations/0137_typed_evidence.up.sql) table stores typed evidence metadata inside each town.
Forced row-level security isolates every row to one `tenant_id` through `WithTenantTx`.
The service lives in [`backend/internal/documents/evidence.go`](../../backend/internal/documents/evidence.go) and [`backend/queries/evidence.sql`](../../backend/queries/evidence.sql).

- **Evidence kinds:** The table supports four kinds: `insurance`, `registration`, `residency`, and `inspection_report`.
- **Subject kinds:** Each row links to one subject: `person`, `vessel`, `mooring`, `permit`, or `application`.
- **Sources and dates:** Each row requires a `document_id` or an `insurance_policy_id`.
  Only `insurance` evidence accepts an `insurance_policy_id`.
  Each row records optional `issuer`, `effective_on`, `expires_on`, and `notes` fields.
  When both dates exist, `effective_on` must be on or before `expires_on`.
- **Verification states and roles:**
  - `Customer` submissions start as `unverified`.
    The server rejects any `Customer` attempt to mark evidence `checked` with `ErrEvidenceCheckForbidden`.
  - Town `Admin` users and `Superuser` accounts in a town can mark any of the four kinds `checked`.
  - Mooring Servicers use the `RoleServicer` and `ServicerAssignmentChecker` seam for issue `#44`.
    An assigned Servicer can verify `inspection_report` evidence only for an assigned mooring.
    The server rejects Servicer checks on unassigned moorings and on `insurance`, `registration`, or `residency`.
- **Metadata updates and supersession history:**
  - `UpdateEvidenceMetadata` edits only active `evidence_records` rows and never changes `documents` or `insurance_policies` rows.
    A `Customer` cannot edit a `checked` row directly and must replace it instead.
  - `ReplaceEvidence` creates the replacement row and sets `superseded_at` and `superseded_by_id` on the prior row in one transaction.
    Superseded rows stay read-only history.
    The server rejects edits, verification, or another replacement on a superseded row with `ErrEvidenceSuperseded`.
- **Non-destructive backfill rules:**
  - Migration `0137` leaves existing `documents` and `insurance_policies` rows untouched so current certificates and policies remain usable.
  - Ambiguous legacy uploads stay `unverified` until town staff reviews them instead of claiming validity automatically.
- **Strict binary authorization:**
  - Creating or replacing evidence verifies source ownership or town authorization for `document_id` and `insurance_policy_id`.
  - `DocumentReferencedInTenant` in [`backend/queries/documents.sql`](../../backend/queries/documents.sql) checks subject or staff authorization and requires `documents.removed_at IS NULL` on `evidence_records` branches before serving document bytes.

### Combined evidence reads and verification API (issue #229)

- **Combined projections:** `GET /documents/mine`, `GET /admin/users/{id}/documents`, and `GET /admin/vessels/{id}/documents` merge `#174` projections with `evidence_records` in one `WithTenantTx`.
  Each `DocumentEvidenceItem` keeps one entry per document ID.
  It adds optional `verificationState` (`checked` when an active linked row is checked, else `unverified`) and `evidence` (`EvidenceRecord[]`).
  `DocumentEvidenceSource.kind` adds `evidence`, and each projection accepts optional `?includeSuperseded=true` for linked history.
- **Typed evidence routes:** [`evidence_handlers.go`](../../backend/internal/api/evidence_handlers.go) exposes `/admin/evidence*` (`RequireAdmin`) and `/evidence*` (`RequireTenant` and `RequireAuth`).
  These routes support list, create, read, check, partial `PATCH` metadata updates, and superseding replacements.
  Policy-only evidence without a document file stays on `/admin/evidence` and `/evidence`.
  Document projections never emit rows without a file.
- **Atomic file locking and finalization:** Write paths lock referenced `documents` rows (including policy certificates) with `GetDocumentForUpdate` and reject missing, soft-deleted, empty, or unauthorized files.
  Marking evidence `checked` calls `FinalizeDocuments` in the same `WithTenantTx` and pins any policy certificate to `evidence_records.document_id`.
  Later policy edits never transfer `checked` status onto an unreviewed file.
  `POST /admin/evidence/{id}/check` and `POST /evidence/{id}/check` return `409` when a linked document, policy, or policy certificate is no longer active.
- **Audit, Logbook, and compliance separation:** Staff and assigned Servicer mutations write `admin_audit_log` (`evidence.create`, `evidence.check`, `evidence.update`, `evidence.replace`).
  All mutations write `activity_feed` (`evidence.added`, `evidence.checked`, `evidence.updated`, `evidence.replaced`) inside `feed.Guard`.
  Evidence verification never mutates `permits.status`, `permits.conditional`, or `permit_applications.status`.
- **Issue `#210` backfill skipped:** Dynamic `#174` projections default unbacked legacy files to `unverified`.
  `POST /admin/evidence` materializes an `evidence_records` row lazily when staff checks or corrects a legacy file or policy.
  PierKeeper does not require a legacy backfill migration.

## Photo gallery scaling and file picker rules (issue #486)

- **Gallery pagination and raised caps:**
  - `MaxPhotosPerSource` is `1000`, and `MaxPhotoDrafts` is `200` (`SweepPhotoDrafts` cleans expired drafts in batches of `100` until empty).
  - Per-request batch limits stay bounded: `MaxBatchPhotos` is `10`, `MaxDraftBatch` is `50`, and `MaxMessagePhotos` is `50`.
  - `VesselPhotos` and `VesselHistory` request pages of `50` photos (`limit=50&offset=0`) and render **Load more photos** when `X-Has-More` is `true`.
- **Single-file and multi-file picker rules:**
  - [`CertificatePicker`](../../web/src/account/CertificatePicker.tsx) and [`EvidencePage`](../../web/src/compliance/EvidencePage.tsx) accept multiple files through bounded upload queues.
  - [`PhotoPicker`](../../web/src/ui/PhotoPicker.tsx), [`AdminHarbor`](../../web/src/pages/AdminHarbor.tsx), and [`AdminInventoryImport`](../../web/src/pages/AdminInventoryImport.tsx) accept only one file (`multiple` stays false).
  - [`FeedbackButton`](../../web/src/feedback/FeedbackButton.tsx) keeps its `5`-image limit.

## Vessel tender links (issue #209; migration 0151)

The [`vessel_tender_links`](../../backend/migrations/0151_vessel_tender_links.up.sql) table stores dated vessel-to-vessel tender links inside each town.
Forced row-level security isolates rows to one `tenant_id` through `WithTenantTx`.
The service lives in [`backend/internal/vessels/tender_links.go`](../../backend/internal/vessels/tender_links.go), and the queries live in [`backend/queries/tender_links.sql`](../../backend/queries/tender_links.sql).

- **General DAG (`D1: B`):** One tender vessel can serve multiple active parent vessels at the same time.
  The database enforces `parent_vessel_id <> tender_vessel_id`, `end_at IS NULL OR end_at >= start_at`, and unique active `(tenant_id, parent_vessel_id, tender_vessel_id) WHERE end_at IS NULL`.
  The service acquires a per-tenant transaction advisory lock and runs `TenderLinkPathExists` to reject direct and indirect cycles across active links in that town.
- **Town authorization:** Read and write endpoints (`GET /admin/vessels/{id}/tender-links`, `POST /admin/vessels/{id}/tender-links`, and `POST /admin/vessels/{id}/tender-links/{linkId}/end`) require `RequireAdmin` and authorize both vessels through `tenant_vessel_usage` inside `WithTenantTx`.
- **History and boundaries:** Ending a link sets `end_at` and keeps the row for historical queries (`status=active|historical|all`, optional `asOf`).
  Adding a tender link does not issue a permit, change vessel ownership, add a `Manager`, or bypass single-vessel permit rules.
- **Audit and feed:** Creating or ending a link writes `admin_audit_log` (`vessel.tender_link.add`, `vessel.tender_link.end`) and `feed.RecordActing` (`vessel.tender_link_added`, `vessel.tender_link_ended`) in the same transaction.
- **Web (`web/src/tideline/VesselsBox.tsx`, `web/src/people/VesselCard.tsx`):** Person (`/account`, `/console/users/:id`) and Vessel (`/account/vessels/:id`, `/console/vessels/:id`) views render verified `Manager` and `Associate` role badges (never `Owner`). Admin views load `GET /admin/vessels/{id}/tender-links?status=all`, show `Tender to <Parent>` badges and active or ended `StateGlyph` rows, omit links for ended links or removed or denied target vessels, and create or end links inside `FormShell` without nested forms. Customer views never call `/admin/*` endpoints.

## Organization vessel and insurance policy holders (issue #188; migration 0177)

Migration [`0177_dated_relationships_and_org_vessels.up.sql`](../../backend/migrations/0177_dated_relationships_and_org_vessels.up.sql) adds organization holder columns to global `vessels` and `insurance_policies`.

- **Organization-held vessels:** `vessels.owner_organization_id` references `organizations(id)` with `ON DELETE SET NULL` and uses partial index `idx_vessels_owner_organization`. Constraint `vessels_single_owner_holder_check` prevents setting both `identity_id` and `owner_organization_id` on one vessel. Constraint `vessels_unknown_owner_no_insurance` requires either `identity_id` or `owner_organization_id` when `insurance_policy_id` is present.
- **Organization-held insurance policies:** `insurance_policies.owner_organization_id` references `organizations(id)` with `ON DELETE RESTRICT` and uses partial index `idx_insurance_policies_owner_organization`. Column `insurance_policies.identity_id` is nullable. Constraint `insurance_policies_holder_xor_check` requires every policy to reference either `identity_id` or `owner_organization_id`.
- **Rollback safety:** Migration [`0177_dated_relationships_and_org_vessels.down.sql`](../../backend/migrations/0177_dated_relationships_and_org_vessels.down.sql) refuses rollback while any organization-owned vessel or organization-held insurance policy exists.

