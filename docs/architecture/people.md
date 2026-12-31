# Applicant profile

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Who is in a town's list

A person who only signed up has an account (an identity) and no town record. The town People
list shows town records only, so it does not show that person. The record comes with the first
application, purchase or invoice in the town (`auth.EnsureTownRecordTx`). Profile values belong
to the identity and follow the person into every town.

Staff can also create a record with no application: a town admin adds a person with a phone
number or an email (`POST /admin/people`, `docs/architecture/auth.md`, "Creating a person").
That person has no sign-in until an email is added. The People page shows the phone when the
person has no email (`personLabel`, `web/src/people/display.ts`) and the form is
`web/src/people/NewPersonForm.tsx`. When the email already belongs to a customer in this town, the
form says so and links to that person's page; it does not change the account.

A person with no email: the person page (admin) says "No email. This person cannot sign in." and
shows "Add email". It also shows the phone, formatted, with "Edit phone". Both call
`PUT /admin/users/{id}/contact` (`docs/architecture/auth.md`, "Phone and email of a person").
A town admin can change the contact details only of a person who has no record in another town
and no password yet. For any other person the card hides both actions and shows why.

## Applicant profile (built — `internal/profile` + `internal/applications` + web)

A per-tenant HM-configurable **applicant profile-field schema** (mirrors the vessel-type field
schema), **GLOBAL identity-owned profile values**, the completeness helper, **progressive capture
at apply**, and **conditional grant**. Phase 1 is the schema + seed + reads + `ProfileComplete`;
**Phase 2 (built)** wires apply-time enforcement + conditional grant + auto-clear (see "Phase 2"
below). Web (Phases 3/4) built.

> **Profile VALUES are GLOBAL (identity-owned) since the unified-identity work (migrations 0045 +
> 0054).** A person fills their profile ONCE; it lives on `identities.profile_values` (keyed by
> `field_key`) and follows them to every municipality. The profile-field SCHEMA stays per-tenant
> (`profile_fields`, RLS) — each municipality renders ITS schema against the person's global
> answers, so a new municipality asks only for any field IT requires that isn't already filled. The
> `profile.Service` (GetProfile/SaveProfile/GetProfileForUser) + `applications.Submit` + the
> conditional-grant/waitlist/detail reads all key by **identity**; admin paths resolve
> town record → identity (`resolveMemberIdentity`). full_name syncs to `identities.display_name`. The
> conditional-permit clear stays **tenant-scoped** (per-tenant schema), evaluated against the
> current tenant's town record. (Migration 0054 dropped the old `users.profile_values`/`display_name`.)
> **The first application creates the internal record:** a logged-in identity applying at a
> municipality where it has no `users` record yet gets one (role `user`, through
> `auth.EnsureTownRecordTx`). The record gates nothing. The person reuses their global identity
> (vessel + profile) — never a duplicate account, never re-entering data. Proven by
> `internal/api/cross_municipality_apply_e2e_test.go`.

- **New `address` field type** (`internal/fields`): `ValidateFieldValues` gained a
  `case "address"` — the value must be a JSON object; a **required** address requires non-empty
  `street`/`city`/`state`/`zip` (`street2` optional); an optional address may be absent/empty but
  a present value must be a well-formed object. It does its OWN required check (the generic
  `isEmpty` returns false for `{}`, so it would wrongly pass). `fields.AddressComplete(v)` is the
  exported pure helper (reused by `ProfileComplete`).
- **Tables** (migration **0038**): `profile_fields` (tenant-scoped, RLS `ENABLE`+`FORCE`,
  `tenant_isolation` policy, `UNIQUE(tenant_id,field_key)`): `field_key, label, field_type
  (text|number|date|select|boolean|**address**), requirement (optional|required), options jsonb,
  position, built_in`. Plus `users.profile_values jsonb` (0038; **moved to `identities.profile_values`
  and dropped from `users` in migration 0054 — profile is global now**) and
  `permits.conditional boolean NOT NULL DEFAULT false`. 0038 **backfills the 4 default built-in
  profile fields** for every existing tenant (idempotent per-tenant `DO` block, mirrors 0033):
  `full_name` (text, required), `mailing_address` (address, required), `phone` (text, optional),
  `seasonal_address` (address, optional). **The profile `phone` is the phone of the account**
  (migration 0113, issue #15): one value in `identities.phone`, in E.164. `GetProfile` and
  `GetIdentityProfileValues` return the column as `phone`. `SaveProfile` and the apply `Submit`
  call `profile.SyncPhone`: a typed phone must normalize (else 400, "Phone: Enter a 10-digit
  phone number ..."), goes to the column, and stays out of `profile_values`. A blank phone never
  erases the number. A legacy text value that is not a phone ("call after 5") stays in
  `profile_values` and shows until a valid number replaces it. The web shows the number as
  `(508) 555-0142` in the profile card and form. Added to `sqlc.yaml`'s schema list. Down:
  `DELETE FROM profile_fields` + drop the two columns + drop the table.
- **Service** (`internal/profile`): `Service{store}` + `NewService(store)`; a `ProfileField` DTO
  + the built-in catalog (`catalog.go`). All methods in `WithTenantTx` (RLS):
  - `GetSchema(ctx,tid) (fields, builtIns, err)`.
  - `SaveSchema(ctx,tid,[]ProfileField) ([]ProfileField,error)` — atomic replace (delete all +
    re-insert positioned). **Built-in integrity** (server is the source of truth): a field whose
    key is in the catalog derives its label/type from the catalog (client override dropped) +
    forced `built_in=true`; every catalog built-in is guaranteed present (re-added if the client
    dropped it, preserving a client-supplied requirement else the default) — built-ins can't be
    deleted but their **requirement is editable**; custom fields are editable; `select` needs ≥1
    option; duplicate key / bad enum → `ErrBadRequest` (400).
  - `SeedDefaults(ctx,tid)` — idempotent (no-op if any `profile_fields` exist); for NEW tenants
    (the migration backfill covers existing ones). Mirrors `vessels.SeedDefaults`.
  - `GetProfile(ctx,tid,userID) map[string]any` / `SaveProfile(ctx,tid,userID,values)` — Save
    validates against the schema (`fields.ValidateFieldValues`, required enforced → `ErrBadRequest`),
    **merge-not-blanks** the incoming values into the stored `profile_values` (a key is only
    overwritten when the incoming value is non-empty), **syncs `full_name` → `users.display_name`**,
    and — once `ProfileComplete` — runs `ClearConditionalForHolder` (`UPDATE permits SET
    conditional=false WHERE holder_user_id=$1 AND conditional`). All in one tx.
  - **`ProfileComplete(schema,values) bool`** — EXPORTED pure helper (all `required` fields
    present+non-empty; addresses via `fields.AddressComplete`). Used by Phase 2.
  - Queries `queries/profile.sql`: `ListProfileFields`, `InsertProfileField`, `DeleteProfileFields`,
    `CountProfileFields`, `GetUserProfileValues`, `UpdateUserProfile` (profile_values + display_name),
    `ClearConditionalForHolder`.
- **Endpoints** (handlers `internal/api/profile_handlers.go`): admin (`RoleAdmin` at the host,
  else 403) `GET/PUT /admin/profile-fields` (→ `ProfileSchema {fields, builtInFields}`); **public**
  `GET /profile-fields` (`tenancy.RequireTenant`, auth optional → 404 at apex; the apply form
  renders required fields); self-service (`RequireAuth`) `GET/PUT /me/profile` (→ `MyProfile
  {fields, values}`); admin `PUT /admin/users/{id}/profile` (writes a user's profile, RLS-scoped,
  204). OpenAPI schemas: `ProfileField`/`ProfileFieldInput`/`ProfileSchema`/`MyProfile`/`Address`
  (documentary).
- **Wiring:** `profile.Service` added to the API `Server` (`NewServer` last arg) and to
  `platform.NewService`; `platform.Service.Create` calls `profile.SeedDefaults` **post-commit**
  (after the mooring + vessel seeds, same separate-connection rationale). The dev/prod seed SQL
  (`backend/seed/{seed,prod_ptown}.sql`) seed the 4 built-ins for the directly-inserted demo tenants.
- **Tests:** the `address` field-type unit tests (`fields_test.go`), migration 0038 (table+RLS,
  columns+defaults, backfill, down-reversibility — `internal/db/migrate_profile_test.go`),
  `ProfileComplete` + `prepareFields` built-in-integrity unit tests, a DB-backed
  seed/schema/SaveProfile test (`internal/profile`), and the endpoint e2e
  (`internal/api/profile_e2e_test.go`: admin save w/ editable built-in requirement + dup-key 400 +
  non-admin 403; public read 200/apex 404; `/me/profile` required-validation 400 + display_name
  sync + merge-not-blank; admin profile write 403/204).
- **Phase 2 (built — `internal/applications`):** progressive-capture apply enforcement, conditional
  grant, and auto-clear. **No new migration** (reuses 0038); reads/writes inside the existing
  application/grant `WithTenantTx` use the shared tx-scoped gen queries (`ListProfileFields`,
  `GetUserProfileValues`, `UpdateUserProfile`) + the pure `profile.ProfileComplete` — **never** a
  nested `profile.Service` tx. Helpers live in `internal/applications/profile.go` (`loadProfileSchema`/
  `loadProfileValues`/`mergeProfileNotBlank`/`missingRequiredProfile`/`profileNameValue`).
  - **Apply (`Submit`, Task 2.1):** `SubmitInput.Profile map[string]any` (← `ApplyRequest.profile`).
    Inside the tx, after resolving the applicant: merge the incoming profile onto the user's stored
    `profile_values` (**merge-not-blank** — never blanks a present value), persist it, sync
    `full_name → display_name`, then enforce the tenant's **REQUIRED** profile fields **tenant-wide
    (for EVERY permit type)** via `ProfileComplete` over the required subset — incomplete →
    `ErrBadRequest` (400, listing the missing labels). This **subsumes** the old anonymous-name gate
    (full_name is required by default) and the hardcoded mooring **phone** gate (phone is now a
    profile field, not an apply gate — the mooring intake block still requires **vessel** name/type/LOA).
    A **seamless anonymous account's `display_name` is sourced from the merged profile's `full_name`**
    (falling back to the legacy `applicant.displayName`). The profile write + enforcement precede the
    capacity/spatial checks, so any later failure (422/409) rolls the whole tx back atomically.
  - **Grant (`transition` grant arm, Task 2.2):** `AssignOpts.Conditional` (← `AssignRequest.conditional`).
    Before minting the permit, load the holder's profile_values + schema → `ProfileComplete`. If
    **incomplete AND !conditional → `ErrProfileIncomplete`** (handler → **409**, same arm as illegal
    transition / spot-unavailable); incomplete AND conditional → `grantPermit(..., conditional=true)`;
    **complete → conditional=false** (a stray `conditional:true` is ignored). A conditional permit is
    still `status='active'`, so it **counts toward capacity** (`CountActivePermitsForType`) and the
    **`permit_fee` charge is still raised**. `grantPermit`/`CreatePermit` gained a `conditional bool`
    param; `permits` reads (`ListPermitsByHolder`/`ListPermitsForTenant`), the `Permit` DTO, and the
    `Permit` OpenAPI schema all surface `conditional`.
  - **Auto-clear (Phase-1 `SaveProfile`, verified e2e):** the holder completing their required profile
    via `PUT /me/profile` flips their conditional permits to `conditional=false` (`ClearConditionalForHolder`).
  - **HM detail:** `AdminApplicationDetail.ApplicantSummary` gains `profileValues` (object) +
    `profileComplete` (bool), computed in `GetDetail`; OpenAPI `ApplicantSummary` carries both.
  - **Tests (e2e):** `internal/api/applicant_profile_phase2_e2e_test.go` — apply enforcement
    (required missing → 400; complete → stored; anonymous display_name from full_name; mooring vessel
    still required, phone NOT) + conditional grant (incomplete+no-conditional → 409; conditional permit
    counts for a fixed-1 capacity; complete → false; charge raised; auto-clear flips it; detail surfaces
    profileValues/profileComplete). Existing apply e2e tests now attach a complete profile (anonymous:
    `reqProfile()`; logged-in: `completeProfile()` helper) to clear the new tenant-wide gate.
- **Web (Phase 3+4, built):** the shared **`DynamicField`** gained an **`address`** case (a street /
  street2 / city / state / ZIP sub-form; value = the nested object; each sub-input carries
  **section-scoped `autoComplete`** tokens — `section-{idPrefix} address-line1/address-line2/
  address-level2/address-level1/postal-code` + a matching `name` — so browsers offer native
  address autofill and two addresses on one form [mailing vs seasonal] never cross-fill) +
  `web/src/lib/profile.ts` (the address-aware `missingRequired`/`coerceProfileValues` helpers,
  reused everywhere — convention #15).
  - **HM configurator** `pages/AdminProfileFields.tsx` (`/admin/profile-fields`, "Applicant info" —
    linked from the Harbor admin overlay) — the single tenant-wide schema (no list→detail): add built-in
    (catalog menu) / add custom, per-field **Required** selector (editable for all incl. built-in),
    reorder, and autosave through `useAutosave` and `SaveStatus` (`PUT /admin/profile-fields`); built-in guards (key/label/type read-only, no
    delete).
  - **Boater profile** `pages/MyProfile.tsx` (`/account/profile`, "My profile" — Harbor boater overlay)
    — renders the schema via `DynamicField` (incl. address), required validation, `GET/PUT /me/profile`, and the inline account merge panel (`web/src/account/MergeAccountPanel.tsx`).
    The merge panel loads `GET /auth/emails`, steps through `POST /auth/merge/start`, `POST /auth/merge/verify`, and `POST /auth/merge/execute`, and increments `profileVersion` to refresh `ProfileForm` with merged values.
  - **Apply capture** — a shared `ProfileCapture` (`pages/ProfileCapture.tsx`) used by `Apply.tsx` +
    `ApplyPanel.tsx`: anonymous fetches the public `GET /profile-fields`, logged-in fetches `GET
    /me/profile` and asks **only the still-missing required fields** ("Using your saved profile" when
    complete); submit includes `ApplyRequest.profile`. ApplyPanel's hardcoded phone input was removed
    (phone is a profile field now). A "finish your profile later" pointer to `/account/profile`.
  - **Review page** (`record/PermitRecord.tsx`): the Applicant section shows a **completeness indicator**
    (from `applicant.profileComplete`, cross-referencing the schema) + an **Edit** form that PUTs
    `/admin/users/{id}/profile` (the HM fills it in); the grant action offers **"Grant conditionally"**
    when incomplete and handles the **409** (`ErrProfileIncomplete`) by prompting the conditional choice
    or the edit. `MyApplications.tsx` shows a **"Complete your profile to finalize your permit"** prompt +
    a **"Conditional"** badge for a held conditional permit (auto-clears on profile completion).
  - The webui `routeTable` gains `/admin/profile-fields` ("Applicant info") + `/account/profile`
    ("My profile") for link previews.

## Words for people (2026-11-09)

There is no town membership in the screens. The role label of `user` is "Customer" (the role
catalog in `auth/roles.go`, the badge on the person page, the "Customers" filter in the user list,
"Customer since" on the applicant card). The role label of `admin` is "Admin". The word "member" is
not shown to people.

A town admin blocks a person with "Block in my towns" and reverses it with "Unblock". The block
covers every town where the admin holds an admin grant. A confirmation comes first. It names those towns (from `GET /auth/memberships`, role `admin`) and says what a block does. See "Blocking a person" in `auth.md`.

## Authorized document projections and combined evidence (issues #174 and #229)

`GET /documents/mine` and `GET /admin/users/{id}/documents` return `DocumentEvidenceItem` lists from existing tables (`documents`, `identities.profile_values`, `vessels`, `insurance_policies`, `permit_applications`, `permits`, and `evidence_records`).

- `GET /documents/mine` returns active files owned by the caller's identity with deduplicated source labels, derived `verificationState`, and linked `evidence` rows. `GET /documents/mine?archived=true` returns soft-deleted files owned by the caller's identity, and `POST /documents/{id}/restore` restores an archived file.
- `GET /admin/users/{id}/documents` checks that `users.id` belongs to the current town inside `WithTenantTx`, or returns `404`. It merges active `evidence_records` rows (or full history with `?includeSuperseded=true`) onto deduplicated files and excludes unreferenced uploads and records from other towns.
- Staff verify or correct legacy projected files through `POST /admin/evidence`, `POST /admin/evidence/{id}/check`, `PATCH /admin/evidence/{id}`, and `POST /admin/evidence/{id}/replace` without a `#210` backfill migration.
- `DocumentReferencedInTenant` joins `identities` through RLS-forced `users` and requires `documents.removed_at IS NULL` on `evidence_records` branches. `GET /admin/documents/{id}` serves only active authorized files for the current town.

## Waitlist positions on Person Details (issue #189)

`PersonHeader` shows one linked `#N of M` pill for each active `waitlisted` or `offered` application from `GET /applications/mine` or `GET /admin/applications?userId=`.

- Each pill and permit row links to `/console/permits/:key` in the admin view or `/permits/:key` in the personal view.
- `PersonPage` shows `Waiting since <date>` on each waitlist row when `waitlistedAt` exists, and omits the line when `waitlistedAt` is missing.
- Client year and tab filters do not change the header pills or the server-computed waitlist ranks.

## Contact, organization, and credential boundaries (issues #158, #168, and #226)

The Architecture Decision Record for contacts, organizations, credentials, and relationship roles lives in [`docs/superpowers/specs/2026-12-09-contact-organization-credential-adr.md`](../superpowers/specs/2026-12-09-contact-organization-credential-adr.md).

- **Global organizations (`d1`, migration `0176`):** One global `organizations` table (`rls=false`) serves `#280` and `#168` with normalized names and active unique indexes on `(normalized_name, state)` and `(state, lower(registration_number))`. Tenant-scoped `organization_town_records` (`rls=true`, `FORCE`) link organizations to each town with provenance fields and zero role or permission columns.
- **Create or link organizations (`#226`, `POST /api/v1/admin/people`):** A town admin or Superuser sends `kind: "organization"` to [`POST /api/v1/admin/people`](../../openapi/openapi.yaml). When `kind` is absent or `"individual"`, the server keeps the `#15` individual flow unchanged. Inside `WithTenantTx`, [`Service.CreateOrganization`](../../backend/internal/auth/organization.go) validates all fields and reuses exact active global matches by `organizationId`, `(state, lower(registration_number))`, or `(normalized_name, state)`. Savepoints recover from concurrent unique-index races. When `state` is empty and active global organizations share `normalized_name`, the server returns `409` with safe candidates unless `allowDuplicateName` is `true`. When `(normalized_name, state)` matches an organization with a different registration number, the server returns `409` on `registrationNumber` with safe candidates. When this town already holds a record for the organization, the server returns `409` with `existingId` (`organization_town_records.id`, never `users.id`). Responses set `recordKind: "organization"` and return `organization` (`OrganizationRecordSummary`) without `person`.
- **Cross-town lookup (`d2`, `#226`, `GET /api/v1/admin/organizations/lookup`):** [`LookupGlobalOrganizations`](../../backend/internal/api/people_handlers.go) runs [`SearchGlobalOrganizations`](../../backend/queries/organizations.sql) inside `WithTenantTx` behind `auth.RequireAdmin`. It searches active organizations by normalized name (`q`), optional two-letter `state`, or exact `registrationNumber`. When both `q` and `registrationNumber` are blank, it returns an empty list. Each item returns only seven fields: `id`, `legalName`, `state`, `entityKind`, `registrationNumber`, `alreadyInThisTown`, and `localRecordId`. The server sets `localRecordId` only when `alreadyInThisTown` is `true`. The endpoint never exposes `contactEmail`, `phone`, `mailingAddress`, other towns, or linked people.
- **Individual credentials and admin email guards:** Only `identities` rows with an email row in `identity_emails` can sign in or hold `users.role = 'admin'`. Organization requests never write to `identities`, `identity_emails`, `users`, or `identity_auth_tokens`, never grant staff roles, and reject `sendSetPasswordLink: true` with `400`. Migration `0176` enforces email-less admin blocks in PostgreSQL with `SECURITY DEFINER`, `DEFERRABLE INITIALLY DEFERRED` constraint triggers (`users_admin_requires_email` and `identity_emails_admin_requires_email`). In Go, `SetMemberRole` (`400` on `role`), `CreateTenantAdmin`, and `resolveIdentityWithOpts` enforce the same rule.
- **Deferred work:** `record_migration_flags` waits for a later migration-review slice; organization creation UI moves to `#475`; People directory wiring and Organization Details move to `#242`. HTTP relationship read and write endpoints move to `#206` and `#224`.
- **Two relationship roles:** Dated relationships (`#188`) use `start_at`, `end_at`, provenance fields, and only `Manager` (full edit and billing authority, replacing `Owner`) or `Associate` (no edit or billing rights).
- **Safe migration:** Legacy ambiguous matches (corporate names on `identities`, shared phones, plain-text holder or agent names, joint names) stay unmerged until a human review slice handles them.

## Dated relationships (issue #188; migration 0177)

The [`relationships`](../../backend/migrations/0177_dated_relationships_and_org_vessels.up.sql) table stores dated links inside each town.
Forced row-level security isolates every row to one `tenant_id` through `WithTenantTx`.
The domain service lives in [`backend/internal/relationships/service.go`](../../backend/internal/relationships/service.go), and the queries live in [`backend/queries/relationships.sql`](../../backend/queries/relationships.sql).

- **Endpoints:** Each row links two town-authorized records across four kinds: `person` (`users.id`), `organization` (`organization_town_records.id`), `vessel` (`vessels.id` via `tenant_vessel_usage` or `permit_vessels`), and `mooring` (`moorings.id`). The database rejects self-links with `relationships_no_self_link_check`.
- **Authority and context:** The `role` column accepts only `manager` and `associate` (never `owner`). Descriptive context stays separate in `context_kind` (`emergency`, `household`, `agent`, `crew`, `servicer`, `captain`, `billing`, `other`, or empty) and `notes`. Relationships never grant login credentials or staff roles.
- **Effective dates and overlaps:** Each row stores `start_at` and nullable `end_at` with `end_at IS NULL OR end_at >= start_at`. Queries evaluate active links over the half-open window `[start_at, end_at)`. A partial unique index blocks duplicate active links. The `relationships_no_overlap` trigger uses a per-tuple advisory lock to reject overlapping intervals. It allows handoffs where the prior `end_at` equals the next `start_at`. Ending a link sets `end_at`, `ended_by_identity_id`, `ended_by_user_id`, and `ended_recorded_at` without deleting the row.
- **Provenance:** Each row stores `source_kind` (`staff_entry`, `application`, `document_evidence`, `import_migration`, or `self_service`), nullable `source_ref`, `recorded_by_identity_id`, `recorded_by_user_id`, and `recorded_at`. Read helpers derive reciprocal labels without duplicate rows.
- **Account merge:** [`backend/internal/auth/merge.go`](../../backend/internal/auth/merge.go) and [`backend/queries/merge.sql`](../../backend/queries/merge.sql) move person relationships during account merge. The merge removes direct links between the two merged records and keeps non-overlapping history intact. It also coalesces overlapping intervals and updates actor and organization provenance references.
- **Account merge, all records:** The merge deletes the second account, and the database then deletes or empties each link to that person that the merge did not move. It reports no error. A new column that links to a person needs an update in `merge.sql` and a step in `merge.go`.
  - `TestMerge_MovesEveryLinkToAPerson` checks that the merge calls a query that writes each link in `schema.sql`. Test the result with real records too. This check cannot tell if a query moves the right rows. A link that ends with the account on purpose goes in `personLinksThatEndWithTheAccount` with its reason.
  - The test cannot see a person in a JSON column. Search for these by hand. The merge moves `incidents.involved_people`, because an incident with a deleted person cannot be saved.
  - The saved names, such as `author_name`, stay as they were on the day.
  - When both accounts have a record in the same town, the merge locks both records. It uses the role, status, permissions and spending settings it reads under that lock. This keeps changes that staff saved while the merge waited.
  - A foreign key to the person makes a new record wait for the merge. A link without a foreign key needs its own lock. For example, `SaveMention` locks the person before it checks the name. If the merge closed the account, the server refuses the link.
  - The merge gives way to other requests. When it waits too long for a lock, it rolls back and starts again. After five attempts, it answers `409` and changes nothing, and the person can try again. For this reason, `executeMergeOnce` must not send an email or call another service before the commit. A Logbook write in the merge reports a lock conflict (`feed.WithLockConflictsReturned`). Usually, a failed Logbook write is dropped, and then the merge would not start again.
  - The merge also takes its first locks in the same order as the usual staff actions: the accounts, the applications, the payments, the invoices, the charges, then the town records of both people. An incident action locks its people and the person who acts with `lockIncidentPeople` before it locks the incident. This order only prevents some retries. The retry is the protection, so a new feature does not need a new lock here.
- **Scope boundary:** HTTP read and write endpoints stay in `#206` and `#224`.

## Paged People directory (issues #180 and #199)

The town `People` page at `/console/users` (`web/src/pages/AdminUsers.tsx`, `TenantPeopleDirectory`) uses the shared `IndexPage` shell, `useIndexUrlState`, `#190` server table preferences (`listKey: "people"`), and `GET /api/v1/admin/people/directory`.

- **Endpoint (`backend/internal/api/directory_people.go`, `backend/queries/auth.sql`):** Resolves the municipality via `tenancy.FromContext` and runs inside `WithTenantDirectoryTx` (`WithTenantTx` + forced RLS). Non-admin callers receive `403`.
- **Views, filters, search, and sorting:** Supports views `all`, `holders`, `waiting`, `balance_due`, `no_account`, and `organizations`; filters `holds`, `account`, `kind`, and `residency`; search across display name, profile `full_name`, primary or secondary `identity_emails`, and phone digits; and deterministic sorting by `name`, `vessels`, `balance`, or `customerSince` with `id` tie-breaks.
- **Email and schema-pending invariants:** Directory queries read emails from coalesced `identity_emails` (never `users.email` or `identities.email`). Unpaged `GET /api/v1/admin/users` stays unchanged for customer and audience pickers. `residency`, `preferredContact`, and `organizations` remain empty-safe schema-pending placeholders until `#168` lands.
- **Tests:** `backend/internal/api/directory_people_e2e_test.go` and `web/src/pages/AdminUsers.test.tsx`.

### People CSV export (issue #235)

The server exports People directory rows through `POST /api/v1/admin/people/directory/export` (`backend/internal/api/export_people.go` and `backend/queries/people_export.sql`).

- **Authorization and scoping:** The router mounts the route under `auth.RequireAdmin`. The handler calls `internal/csv.Serve` with `CsvExportRequest` and runs inside `WithTenantTx` with forced RLS. Each export writes one audit row and one Logbook row ([conventions](conventions.md), number 26).
- **Rows and filters:** When `selectedIds` is non-empty, the query exports only matching town records and skips view, search, and criteria filters. When `selectedIds` is empty, the query applies the same view, search, phone-digit, secondary-email, criteria, and sort rules as `GET /api/v1/admin/people/directory` with no row limit.
- **Columns and privacy:** The allowlist accepts only the 11 visible People data columns (`name`, `residency`, `contact`, `holds`, `vessels`, `balance`, `account`, `twoFactor`, `customerSince`, `mailingAddress`, `preferredContact`) and rejects `actions` or unknown keys with `400` on `field: "columns"`. The export leaves `residency` and `preferredContact` blank, formats `mailingAddress` without raw JSON, exports global non-removed vessel counts without foreign vessel details, and supports people with no email. The query never selects credentials, secrets, or private notes.
- **Tests:** `backend/internal/api/export_people_e2e_test.go`.

## Password setup invitations (issue #169)

An Admin sends a password setup invitation from Person Details (`web/src/people/PersonPage.tsx`) to an eligible unclaimed person.

- **Contract (`openapi/openapi.yaml`):** `AdminUser` exposes `canInvite`, optional `inviteBlockedReason`, and optional `inviteCooldownUntil`. `POST /api/v1/admin/users/{id}/invite` sends the email and returns `{ sent, cooldownUntil }`.
- **Banner states:** The `No account` banner (`web/src/tideline/StateBanner.tsx`) shows `Send an invitation` when `canInvite` is `true`. It shows inline `Add email` (`web/src/people/AddEmailForm.tsx`) when the person has no email address.
- **Ineligible states:** The banner explains cooldown waits, town blocks, deactivated accounts, and login locks inline. Claimed accounts do not show the `No account` banner. Organizations never use `/admin/users/{id}/invite`.
- **Feedback:** After a send succeeds, the page shows the 15-minute cooldown state immediately and refreshes the embedded Logbook. When a send fails, the page shows an inline alert with `Retry`.
- **Tests:** [`backend/internal/auth/person_invite_test.go`](../../backend/internal/auth/person_invite_test.go), [`backend/internal/api/person_invite_e2e_test.go`](../../backend/internal/api/person_invite_e2e_test.go), and [`web/src/people/PersonPage.admin.test.tsx`](../../web/src/people/PersonPage.admin.test.tsx).
