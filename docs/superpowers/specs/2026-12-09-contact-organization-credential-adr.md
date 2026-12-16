# Architecture Decision Record: Contact, organization, and credential boundaries

**Date:** 2026-12-09
**Status:** Accepted
**Issue:** [#158](https://github.com/arelplane/harbormaster/issues/158) (`GH151-D03`)
**Parent:** [#154](https://github.com/arelplane/harbormaster/issues/154)
**Unblocks:** `#168`, `#188`, `#191`, `#206`, `#209`, `#224`, `#225`, `#226`, `#228`, `#280`, `#462`, `#475`

## 1. Context

PierKeeper stores one global account per person in `identities` and one town record per person and town in `users`. Issue `#15` lets a town `Admin` add an individual without an email address. Issue `#280` adds Corporations, and issue `#154` adds organizations, dated relationships, and vessel roles.

Before `#168` (`GH151-P01`) changes the database schema, the team settled the rules that separate individual credentials, global organizations, town records, and relationship roles.

## 2. Settled product rules and refinement decisions

### Pass 2 product rules

1. **Global organizations:** `#280` (Corporations) and `#168` (`GH151-P01`) share one global organization model. PierKeeper does not create town-only corporation tables.
2. **Individual credentials:** Each Person holds one personal sign-in credential on `identities`. Organizations and contacts without an email address never sign in and never gain staff access.
3. **Two relationship roles only:** Ship `Manager` and `Associate` only. Do not create an `Owner` role. `Manager` holds full edit and billing authority, and all owners map to `Manager`. `Associate` holds no edit rights and no billing authority.

### Refinement decisions

- **`d1` (`opt_a`):** Create a dedicated global `organizations` table (`rls=false`). Create tenant-scoped `organization_town_records` and `users` links (`rls=true` and `FORCE`). Do not store organizations inside `identities`.
- **`d2` (`opt_b`):** Allow `Admin` users to look up global `organizations` by name and state across towns. Cross-town lookup prevents duplicate organizations and exposes zero private town details.

## 3. Exact entity and key map

| Entity | Scope and RLS | Primary key | Natural and unique keys | Duplicate rule | Provenance and temporal fields |
|---|---|---|---|---|---|
| `identities` | Global (`rls=false`) | `id` (`uuid`) | `identity_emails.email` (`UNIQUE`, lowercase); `identities.phone` (nullable E.164, non-unique) | Reject duplicate email in `identity_emails`. Warn on matching `phone` inside a town (`allowDuplicatePhone` overrides). | `created_at`; migration `0155` moved emails to `identity_emails` and dropped `identities_contact_check`. |
| `organizations` | Global (`rls=false`) | `id` (`uuid`) | Active `(normalized_name, state)` when `state <> ''`; active `(state, lower(registration_number))` when both are non-empty | Normalize name before insert. Reject or reuse exact `(normalized_name, state)` match. Warn when `state` is empty and names match. | `created_at`, `updated_at`, `created_by_identity_id`, `source_kind`, `source_ref`. |
| `organization_town_records` | Town (`rls=true`, `FORCE`) | `id` (`uuid`), `UNIQUE (tenant_id, id)` | `UNIQUE (tenant_id, organization_id)` | Allow at most one town record per organization in each town. Return `409` with `ExistingID` when already linked. | `created_at`, `updated_at`, `created_by_identity_id`, `created_by_user_id`, `source_kind`, `source_ref`. |
| `users` | Town (`rls=true`, `FORCE`) | `id` (`uuid`), `UNIQUE (tenant_id, id)` | `UNIQUE (tenant_id, identity_id)`; `UNIQUE (tenant_id, email)` (legacy copy) | Allow at most one town record per person in each town. Return `409` with `ExistingID` on duplicate email. | `created_at`. Links only to `identities(id)`, never to `organizations(id)`. `role = 'admin'` requires a row in `identity_emails`. |
| `relationships` (`#188`, migration `0177`) | Town (`rls=true`, `FORCE`) | `id` (`uuid`), `UNIQUE (tenant_id, id)` | Active partial index on `(tenant_id, subject_kind, subject_id, object_kind, object_id, role)` where `end_at IS NULL` | Reject self-links, invalid date windows, cross-town targets, duplicate active links, and overlapping intervals (`relationships_no_overlap` trigger). | `start_at`, `end_at`, `context_kind`, `notes`, `source_kind`, `source_ref`, `recorded_by_identity_id`, `recorded_by_user_id`, `recorded_at`, `ended_by_identity_id`, `ended_by_user_id`, `ended_recorded_at`, `updated_at`. |
| `identities.profile_values` | Global (`identities` row) | `identity_id` (`identities.id`) | JSONB keys matching `profile_fields.field_key` | Merge non-blank keys (`mergeProfileNotBlank`). `phone` syncs to `identities.phone`; `full_name` syncs to `identities.display_name`. | Applies only to individual `identities`. Organizations store profile data on `organizations`, never in `profile_values`. |
| `vessels` | Global (`rls=false`, `FORCE`) | `id` (`uuid`) | `identity_id` (nullable FK to `identities.id`) or `owner_organization_id` (nullable FK to `organizations.id`, migration `0177`, mutually exclusive) | No automatic deduplication across towns. Town `Admin` reads require a row in `tenant_vessel_usage` inside `WithTenantTx`. | `origin_tenant_id` (creation origin only, never an access gate), `created_at`, `updated_at`, `removed_at`. |
| `insurance_policies` | Global (`rls=false`, `FORCE`) | `id` (`uuid`) | `identity_id` (nullable FK to `identities.id`) XOR `owner_organization_id` (nullable FK to `organizations.id`, `ON DELETE RESTRICT`, migration `0177`) | Reusable across vessels of the holder. Town `Admin` reads require a usage join through `tenant_vessel_usage`. | `created_at`, `updated_at`. `agent_name`, `agent_email`, and `agent_phone` stay text metadata only. |

### 3.1 `organizations` schema contract

The `organizations` table stores shared legal and contact facts for businesses, corporations, trusts, nonprofits, and municipal entities:

- **Keys:** `id` (`uuid` primary key), `legal_name` (`text`, non-empty), `normalized_name` (`text`, non-empty), `state` (`text`, uppercase two-letter postal or jurisdiction code, `''` when unknown), `registration_number` (`text`, `''` when unknown), and `entity_kind` (`corporation` | `llc` | `nonprofit` | `trust` | `municipal` | `other`).
- **Contact fields:** `mailing_address` (`jsonb`), `phone` (nullable E.164 matching `identities_phone_check`), and `contact_email` (nullable lowercased `text` used only for notices and invoices).
- **Status:** `status` (`active` | `deactivated`), `created_at`, and `updated_at`.
- **Name normalization:** `normalized_name` trims outer spaces, collapses inner spaces to one space, converts text to lowercase, and strips trailing punctuation.
- **Duplicate prevention:** A partial unique index enforces unique `(normalized_name, state)` when `state <> ''` and `status = 'active'`. When `registration_number <> ''` and `state <> ''`, a partial unique index also enforces unique `(state, lower(registration_number))`.
- **No credential columns:** `organizations` holds no `password_hash`, no `email_verified_at`, no `is_platform_admin`, and no login-lock columns.

### 3.2 `organization_town_records` schema contract

The `organization_town_records` table connects a global organization to one town under row-level security (`ENABLE` and `FORCE`):

- **Keys:** `id` (`uuid` primary key), `tenant_id` (`tenants.id`), `organization_id` (`organizations.id`), `UNIQUE (tenant_id, organization_id)`, and `UNIQUE (tenant_id, id)`.
- **Town fields:** `local_display_name` (nullable `text` override; falls back to `organizations.legal_name`), `status` (`active` | `deactivated`), `account_allowed` (`boolean`), and `account_limit_cents` (nullable `integer >= 0`).
- **No staff role:** `organization_town_records` holds no `role` and no `permissions` column. An organization cannot act as a town `Admin`.
- **Town People list:** A town's People index lists `users` (individuals) and `organization_town_records` (organizations) for that town only.

### 3.3 Relationship roles, effective dates (`start_at` / `end_at`), and provenance

Issue `#188` implements dated relationships inside `WithTenantTx` (`tenant_id` with forced row-level security):

- **Allowed authority roles:** `manager` (`Manager`) and `associate` (`Associate`). No `owner` role exists in database constraints, OpenAPI schemas, or UI labels.
- **`Manager` authority:** Holds full edit and billing authority for the linked organization town record or vessel in that town. All former owners (individual owners, co-owners, and corporate owners) project and store as `Manager`.
- **`Associate` authority:** Holds read-only visibility and contact status (such as emergency contact, household contact, or crew contact). `Associate` holds zero edit rights and zero billing authority.
- **Effective dates (`start_at` and `end_at`):**
  - `start_at` is `timestamptz NOT NULL DEFAULT now()`.
  - `end_at` is nullable `timestamptz` (`NULL` means active with no planned end).
  - Database constraint enforces `end_at IS NULL OR end_at >= start_at`.
  - Queries evaluate an active window as half-open `[start_at, end_at)`: `start_at <= as_of AND (end_at IS NULL OR end_at > as_of)`. A handoff at timestamp `T` ends the old link at `T` and starts the new link at `T` without overlap or gap.
  - Ending a relationship sets `end_at` and keeps the row for historical queries (`#163`, `#188`, `#209`). Never delete historical relationship rows.
- **Link integrity:**
  - Reject self-links with `CHECK (NOT (subject_kind = object_kind AND subject_id = object_id))`.
  - Reject duplicate active links for the same `(tenant_id, subject_kind, subject_id, object_kind, object_id, role)` where `end_at IS NULL`.
  - Reject overlapping active intervals for the same tuple when staff record backdated intervals.
  - Authorize both endpoints inside `WithTenantTx` (`users`, `organization_town_records`, or `vessels` via `tenant_vessel_usage`).
- **Provenance:** Every organization link, town record, relationship, and tender link stores:
  - `source_kind` (`staff_entry` | `application` | `document_evidence` | `import_migration` | `self_service`).
  - `source_ref` (nullable `text` holding the application ID, document ID, or import reference).
  - `recorded_by_identity_id` (`identities.id`, nullable only for automated migration).
  - `recorded_by_user_id` (`users.id`, nullable for Superuser Option A actions or automated migration).
  - `recorded_at` (`timestamptz NOT NULL DEFAULT now()`).
  - Reading a linked source record requires independent authorization in the current town; provenance labels never leak restricted targets.

### 3.4 Vessels and insurance policies

- **`vessels.identity_id` mapping (`#191`):** Existing rows with `vessels.identity_id` project as `Manager` (never `Owner`) on Person and Vessel reads. Staff-recorded vessels with an unknown owner keep `identity_id = NULL` and `insurance_policy_id = NULL`.
- **Organization vessel holders (`#168` / `#188`):** When an organization holds a vessel, an optional `owner_organization_id` (`organizations.id`) links the vessel to that organization alongside `Manager` relationships. The unknown-owner constraint stays strict: `(identity_id IS NOT NULL OR owner_organization_id IS NOT NULL) OR insurance_policy_id IS NULL`.
- **Tender links (`#209`):** Tender links sit in a dedicated vessel-to-vessel table with `start_at`, `end_at`, and provenance. Adding a tender never grants `Manager` authority, never adds an owner, and never bypasses single-vessel permit rules.
- **Insurance agent fields:** `insurance_policies.agent_name`, `agent_email`, and `agent_phone` remain descriptive fields on the policy. They never create `identities` accounts, `users` records, or `Manager` / `Associate` relationships automatically.

## 4. Cross-town lookup limits (`d2: opt_b`)

Town `Admin` users and in-town `Superuser` accounts can search global `organizations` across towns to prevent duplicate entities.

### 4.1 Who can search

1. Require an authenticated session (`RequireAuth`).
2. Require an active `Admin` grant in the current town or an active `Superuser` session (`RequireAdmin`).
3. Reject `Customer` users, role-less visitors, and anonymous callers with `403` or `401`.
4. Do not expose a cross-town lookup endpoint for individual `identities`. Individuals still link silently by exact lowercased email through `POST /admin/people`.

### 4.2 Allowed inputs and outputs

- **Search inputs:** Name text (matched against `normalized_name`) and optional `state` (uppercase two-letter code) or exact `registration_number`.
- **Returned fields per match:**
  - `id` (`organizations.id`)
  - `legalName`
  - `state`
  - `entityKind`
  - `registrationNumber`
  - `alreadyInThisTown` (`boolean`, checked only against the caller's `tenant_id` inside `WithTenantTx`)
  - `localRecordId` (`organization_town_records.id`, included only when `alreadyInThisTown` is `true`)

### 4.3 Forbidden leaks

Cross-town lookup responses MUST NOT return:

- Names, slugs, IDs, or counts of other towns that hold an `organization_town_records` row.
- Another town's `local_display_name`, permits, waitlists, applications, moorings, vessels, invoices, balances, or `account_allowed` settings.
- Linked `users`, `Manager`, or `Associate` identities, emails, or phone numbers from any other town.
- Global `contact_email`, `phone`, or `mailing_address` before the caller's town links the organization into `organization_town_records`.

## 5. Blocking authentication and staff access

Organizations and contacts without an email row in `identity_emails` MUST NOT authenticate or hold staff roles. (Migration `0155_identity_emails_and_account_merge` moved email addresses from `identities.email` into `identity_emails`.) Every layer enforces this boundary:

1. **Database layer:**
   - `organizations` has no credential, session, token, or platform-admin columns.
   - `organization_town_records` has no `role` or `permissions` columns.
   - `users.identity_id` references `identities(id)` only.
   - Enforce that `users.role = 'admin'` cannot exist without a matching row in `identity_emails`: migration `0176_organizations_foundation` adds `SECURITY DEFINER`, `DEFERRABLE INITIALLY DEFERRED` constraint triggers `users_admin_requires_email` (on `users`) and `identity_emails_admin_requires_email` (on `identity_emails`).
2. **Authentication layer (`internal/auth`):**
   - `LoginIdentity` looks up `identities` by non-null lowercased email in `identity_emails`. Empty email returns `auth.ErrInvalidCredentials` (`401`).
   - `IssueIdentityToken` (`set_password` and `email_verification`) rejects any identity without a primary email and returns `auth.ErrNoRecipient`.
   - `TestLogin` and `StartImpersonation` query `identities` only; organizations and email-less contacts never appear in test-login lists or active sessions.
3. **Authorization layer (`resolvePrincipal`, `SetMemberRole`, `CreateTenantAdmin`):**
   - `SetMemberRole` (`PUT /admin/users/{id}/role`) and `CreateTenantAdmin` reject `role = 'admin'` when `identity_emails` has no primary email (`auth.ErrAdminRequiresEmail`). `SetMemberRole` returns `400` `ErrorResponse { field: "role", message: "Add an email address before granting Admin access." }`.
   - `resolveIdentityWithOpts` builds principals from `identities` only and checks `ident.Email != ""` before honoring an `admin` role or `permissions`.
4. **API and UI creation layer (`#226`, `#475`):**
   - `POST /admin/people` with `kind = 'organization'` never writes to `identities` or `users`, never issues `identity_auth_tokens`, and rejects `sendSetPasswordLink: true` with `400`.
   - Creating a contact without an email writes zero `identity_emails` rows and `password_hash = NULL`, skips all email delivery (`auth.ErrNoRecipient`), and forces `users.role = 'user'`.
   - The People creation form hides `Send a link to set a password` for organizations and for individuals without an email address.

## 6. Legacy migration rules

Migrations in `#168`, `#188`, and `#210` MUST NOT guess links silently from ambiguous plain text.

### 6.1 Safe deterministic actions and `#168` scope boundary

- Keep all existing `identities`, `users`, `vessels`, and `insurance_policies` rows intact when `#168` (migration `0176_organizations_foundation`) adds `organizations` and `organization_town_records`.
- `#168` (migration `0176_organizations_foundation`) ships the `organizations` and `organization_town_records` schema, `sqlc` queries, cross-town lookup query, and `identity_emails` admin guards. `#188` (migration `0177_dated_relationships_and_org_vessels`) ships the tenant-scoped `relationships` table and overlap trigger, `backend/queries/relationships.sql`, `backend/internal/relationships`, account-merge reconciliation, `vessels.owner_organization_id`, and organization-held `insurance_policies`. `record_migration_flags` waits for a later migration-review slice, and HTTP endpoints and UI move to `#206`, `#224`, `#225`, `#226`, `#242`, and `#475`.
- Auto-link only on exact, unambiguous keys:
  - Existing unified email matches (already collapsed in migration `0045` and moved to `identity_emails` in migration `0155`).
  - Clean structured organization imports where `(normalized_name, state)` matches one active `organizations` row with zero conflicting registration numbers.

### 6.2 Ambiguous cases flagged for human review

Write uncertain legacy candidates to an explicit review queue such as `record_migration_flags`. Each flag stores `tenant_id`, `source_table`, `source_id`, `candidate_kind`, `candidate_ids`, `reason`, `status` (`pending_review` | `resolved` | `dismissed`), `reviewed_by_identity_id`, and `reviewed_at`:

1. **Corporate names stored as `identities`:** Flag any `identities` row whose `display_name` ends with a corporate suffix (`LLC`, `Inc`, `Corp`, `Ltd`, `Trust`, `Marina`, `Yacht Club`). An `Admin` can move that row into `organizations` with an individual `Manager`.
2. **Shared phone numbers:** Never merge two `identities` rows that share one `phone`. Households share phones; flag only when name and address also conflict.
3. **Plain-text vessel or insurance names:** Never auto-link `moorings.holder_name`, `insurance_policies.insured_name`, or `insurance_policies.agent_name` to `identities` or `organizations` by text similarity alone. Flag mismatches against the holder name for staff review.
4. **Joint names:** Flag `display_name` values that contain joint markers (`&`, `and`, `/`), such as `"Alice & Bob Smith"`. Staff can keep one `Manager` and add the second person as a dated `Manager` or `Associate`.
5. **Cross-state or punctuation collisions:** An import may match an organization name with a missing or different `state`. Do not merge the rows automatically; flag the pair for `Superuser` review.

Until a human reviewer resolves or dismisses a flag, the application keeps the legacy record readable without altering credentials, town links, or permit ownership.

## 7. Concrete verification examples

### Example 1: Global organization across two towns

1. Provincetown `Admin` searches global organizations for `"Menantic Marine"` in `"MA"` and finds zero matches.
2. Staff create **Menantic Marine Services LLC** (`state: "MA"`, `entity_kind: "llc"`, `normalized_name: "menantic marine services llc"`). The server inserts one `organizations` row (`id: org-1`) and one Provincetown `organization_town_records` row (`id: otr-ptown-1`).
3. Later, a Chatham `Admin` searches global organizations for `"Menantic Marine"` in `"MA"`.
4. The lookup returns `{ id: "org-1", legalName: "Menantic Marine Services LLC", state: "MA", entityKind: "llc", alreadyInThisTown: false }`. It reveals zero Provincetown records, permits, or managers.
5. Chatham links `org-1`, creating one Chatham `organization_town_records` row (`id: otr-chat-1`). Both towns share `org-1` while their invoices and `Manager` links stay isolated by `tenant_id`.

### Example 2: `Manager` and `Associate` roles (no `Owner` role)

1. In **Provincetown**, **Elena Vance** (`elena@menanticmarine.example`) receives a dated link to `otr-ptown-1`. The link sets `role: "manager"`, `start_at: "2026-01-01T00:00:00Z"`, `end_at: null`, and `source_kind: "staff_entry"`.
2. **Elena Vance** also holds `role: "manager"` on commercial vessel **R/V Gull** (replacing any legacy `Owner` label). She can edit vessel fields, upload insurance, and pay Provincetown invoices for the organization.
3. **Marcus Cole** (`marcus@menanticmarine.example`) receives a dated link to `otr-ptown-1` and **R/V Gull** with `role: "associate"`, `start_at: "2026-03-01T00:00:00Z"`, `end_at: null`, `source_kind: "application"`.
4. **Marcus Cole** appears in `RelatedPeopleBox` as `Associate`. He cannot edit **R/V Gull**, cannot edit organization billing settings, and cannot pay or manage invoices on behalf of the organization.
5. When **Marcus Cole** leaves the crew on `"2026-09-15T00:00:00Z"`, staff set `end_at = "2026-09-15T00:00:00Z"`. Historical queries for `"2026-06-01T00:00:00Z"` still show his `Associate` link.

### Example 3: Contact without an email address

1. Provincetown `Admin` creates **Walter Reed** via `POST /admin/people` with `displayName: "Walter Reed"`, `phone: "+15085550199"`, and no `email`.
2. The server inserts one `identities` row (`email: NULL`, `phone: "+15085550199"`, `password_hash: NULL`) and one Provincetown `users` row (`role: "user"`).
3. Staff link **Walter Reed** as an `Associate` (emergency contact) for **Elena Vance** and her sailboat **S/V Heron**.
4. **Walter Reed** cannot sign in at `/login` (`LoginIdentity` rejects empty emails) and cannot receive emails (`auth.ErrNoRecipient`). `SetMemberRole` also rejects promoting him to `Admin` (`400` on `role`) while `email IS NULL`.

### Example 4: One identity across two towns

1. **Elena Vance** (`elena@menanticmarine.example`) signs in once at `/login` using her single `identities` password.
2. In **Provincetown**, she holds `users.role = "user"` and a `Manager` link to `otr-ptown-1`. She sees her personal vessels, her Provincetown permits, and Provincetown records where she is `Manager`.
3. In **Wellfleet**, she holds `users.role = "admin"` with `permissions: ["messages.send", "sales.record"]`. She administers Wellfleet permits and people, but holds zero admin access in Provincetown and zero visibility into `otr-ptown-1`.
4. When **Elena Vance** applies for a Wellfleet mooring with **S/V Heron**, `tenant_vessel_usage` exposes **S/V Heron** to Wellfleet `Admin` users inside `WithTenantTx`. Her Provincetown permits and **Menantic Marine Services LLC** links stay hidden from Wellfleet.
