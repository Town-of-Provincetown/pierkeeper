# Platform console

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

For Top Nav, position controls, motion and layout, follow the [Tideline Console brief](../design-system/components/Console/README.md).

## Platform console (built)

Super-admin management of municipalities, at the root of the platform host, — replaces the SQL bootstrap for tenant
creation (`internal/platform`).

- **Super-admin only.** Platform endpoints are guarded by `auth.RequireSuperAdmin` (any host). Inside a town, a Superuser also has standing town-admin access (`IsAdminHere()` and `Can(perm)`) without needing a `users` row, and mutations record `*_identity_id` (migration 0129). The unified console UI lives under `/console/*` and `/<slug>/console/*` (with `/admin/*` redirecting to `/console/*`), while API endpoints stay at `/api/v1/admin/*`. The shared routes `/admin/navigation`, `/admin/roles` and `/admin/users` (GET, POST) use `RequireStaffOrPlatform`; `targetTenant` checks `tenantSlug` first for Superusers so cross-town management works even from inside another town's console.
- **Non-tenant tables, no RLS.** `tenants`/`platform_audit_log` are
  platform-level, so the service uses `store.Queries()` / new `store.WithTx` (plain tx) —
  **never** `WithTenantTx`. A municipality's *admins* live in the RLS'd `users` table, so
  the detail view reads them via the auth service (`WithTenantTx`). Cross-tenant counts on
  RLS'd tables would return 0 as `harbor_app`, so the list intentionally avoids them.
- **Endpoints:** `GET /admin/authorities` (`?researchStatus=`) returns every New England town with its Authority state, `coastal`, `researchStatus`, and `needsReviewCount`
  (without geometry columns, ordered active first, visible towns next, hidden towns last).
  `GET /admin/authorities/compare` (`?field=`, `lengthFt=`, `vesselType=`, `taxpayer=`, `use=`,
  `state=`, `includeHidden=`) returns all `approved` comparable fields and evaluates `approved` facts
  across towns. For `rate` fields, it calculates the lowest matching rate for the reference vessel
  (default `25` ft, `taxpayer = false`, `use = recreational`) and reports `matchCount`, `matched`,
  `no_matching_rate`, or `missing`. Hidden towns stay excluded unless `includeHidden = true`.
  `POST /admin/authorities/activate` (`{ townGeoid, primaryColor? }`) creates an Authority from
  an unlinked town in one transaction: it uses the town name, sets the slug from
  `suggestedSlug`, applies `primaryColor` (default `#0ea5e9`), links `town_geoid`, unhides a
  hidden town, sets the start view in `harbor_settings` from `ST_Envelope(towns.geom)`, writes
  `platform_audit_log` (`tenant.activate`) and `activity_feed` (`setup.municipality`, link
  `/console/harbor`), and seeds the default permit type, vessel types, and profile fields.
  Activation enables permits without a signed Subscription Agreement.
- **Authority tiers, transaction fees, and feature flags (#269).** Migration `0149_authority_tiers` adds `tier` (`free`, `standard`, or `custom`), `transaction_fee_cents` (default `100`, i.e., `$1.00`), and `features` (`chart`, `townSheet`, `messaging`, `waitlists`, `permits`) on `tenants`. Activated Authorities start on the `free` tier with a `$1.00` fee per transaction and all five features enabled. Non-activated listed towns report `tier: "free"`, `transactionFeeCents: 100`, `chart: true`, `townSheet: true`, and `permits: false` on `GET /admin/authorities` and `GET /admin/authorities/{slug}/research`. Superusers edit tier, fee, and feature flags in the **Authority details** section via `PATCH /admin/tenants/{id}`, which validates non-negative fees (`400 ErrorResponse { message, field }`), writes `platform_audit_log` (`tenant.tier.update`), and appends `activity_feed` (`setup.municipality`). Disabled features reject requests with `403 ErrorResponse` (`permits` on permit types, fee-sheet commits, vessel types, applications, offers, counter issue, and permits; `waitlists` on waitlist views, settings, offers, declines, and waitlist submissions; `messaging` on broadcasts, chats, and info requests; `chart` on `/map`, `/moorings/validate`, and `/map/depth-at`; `townSheet` on `/towns/{geoid}/facts`) and emit `permitsDisabled` and `townSheetDisabled` on `GET /towns` and `GET /admin/towns/geojson` so `TownSheet` and `Harbor` hide disabled actions.
  `POST /admin/authorities/{slug}/research-again` sets `research_requested_at` in
  `authority_research_state`, writes `platform_audit_log` (`authority.research_again`), and
  records `activity_feed` (`authority.research_requested`) when an active tenant exists (`409`
  when the Authority has no linked town). `GET /admin/authorities/{slug}/sources` returns the
  Authority research state and distinct tracked source URLs with format, status, error count,
  and last checked time.
  Console research review (#427) adds `GET /admin/authorities/{slug}/research` (unified header,
  approved facts, proposed facts with `replacesFact`, field registry, proposed fields,
  `research_settings`, `platform_audit_log`, and `MunicipalityDetail` when active),
  `POST /admin/authorities/{slug}/research/facts` (manual add as `approved`),
  `PATCH /admin/authorities/{slug}/research/facts/{id}` (edit an `approved` fact in place),
  `PUT /admin/authorities/{slug}/research/facts/order` (reorder `approved` facts in a group),
  `POST /admin/authorities/{slug}/research/facts/{id}/decision` (`approve`, `edit_and_approve`, or `reject`/unpublish),
  `POST /admin/authorities/{slug}/research/facts/bulk-approve`,
  `POST /admin/authorities/{slug}/research/fields/{id}/decision` (`approve` or `reject`), and
  `GET`/`PUT /admin/research/settings`. Every research review mutation writes `platform_audit_log`,
  and writes `activity_feed` (`authority.fact_approved`, `authority.fact_edited`, `authority.fact_removed`,
  `authority.field_reviewed`) when the Authority has an active `tenant_id`.
  Authority logos (#445) add `GET /admin/authorities/{slug}/logo`, `POST /admin/authorities/{slug}/logo`
  (direct super-admin upload as `approved`), `POST /admin/authorities/{slug}/logo/decision`
  (`approve`, `reject`, or `remove`), `DELETE /admin/authorities/{slug}/logo`, and
  `GET /admin/authorities/{slug}/logos/{id}/file` (private preview). Console logo mutations
  write `platform_audit_log`, keep `tenants.logo_url` synchronized for linked tenants, and write
  `activity_feed` (`authority.logo_updated`, `authority.logo_removed`) when an active `tenant_id` exists.
  `AuthorityBottomDrawer` replaces the manual `Logo URL (optional)` text input with the
  **Authority Logo** card (`AuthorityLogoCard.tsx`) for both customer and non-customer Authorities.
  `GET/POST /admin/tenants` (`POST` accepts optional `townGeoid` to link and unhide a town in the
  same transaction; 409 on `slug` or `townGeoid`), `GET/PATCH /admin/tenants/{id}` (slug is
  **immutable**), `PUT /admin/tenants/{id}/location` (sets the harbor
  map start view — center+zoom — in that tenant's `harbor_settings` via `WithTenantTx`,
  preserving radius/visibility). First-admin invite **reuses** `POST /admin/users`
  with `tenantSlug`. `GET /admin/tenants/by-slug/{slug}` fetches detail by the slug or a prior slug alias so the console can use slug URLs. The slug is the town's address: the town serves at
  `<platform host>/<slug>`. The server validates the slug `^[a-z0-9-]+$`, at most 80
  characters (`tenancy.TownShaped`), and refuses a longer slug or a slug in
  `tenancy.Reserved` with a 400 on the `slug` field ("This slug is reserved or invalid.");
  duplicate slug or prior alias in `tenant_slug_aliases` → 409 (`slug` field), unknown id/slug → 404.
  `GET /admin/towns?q=` searches the New England towns by name and state (at least 2
  characters, at most 20 rows, each with `suggestedSlug`, `hidden`, and the slug of the
  municipality that uses it).
  `GET /admin/towns/geojson` returns every New England town as GeoJSON including `suggestedSlug`
  and hidden towns.
  `PUT /admin/towns/{geoid}/hidden` (`{ hidden }`) hides or shows an unlinked town on the public
  map (linked town → 409 on `hidden`). Audited: `town.hide`, `town.unhide`. `TownRef` also
  carries `suggestedSlug` (computed by `internal/towns` in `name-st` form, with Census kind or
  GEOID suffixes on collisions).
  `PUT /admin/tenants/{id}/town` (`{ townGeoid, website }`) links the Authority to one town
  (linking requires a `townGeoid`; the API does not unlink while `tenants.town_geoid` stays
  nullable in SQL for private marinas; another Authority's town → 409 on `townGeoid`; an
  unknown town → 400 on `townGeoid`) and sets the town website (absent or null keeps it, `""`
  clears it, else an http or https address → 400 on `website`). Linking a hidden town unhides
  it. Audited: `tenant.town`.
  The detail records `previousTownGeoid` when the change removes or replaces a link.
  `MunicipalityDetail.town` carries the linked town. See "Towns of New England" in `maps.md`.
- **Audit (convention #11):** every platform mutation writes a `platform_audit_log` row
  (migration 0018; no RLS): actor admin id + email snapshot, action, tenant_id, jsonb
  detail. `harbor_app` is auto-granted via 0005's `ALTER DEFAULT PRIVILEGES`. No audit
  *viewer* UI yet — that belongs to the dedicated audit-log deliverable.
- **Town admins (#263).** `POST /admin/users` with `tenantSlug` gives admin access. It creates
  the town record of the person as an admin, or promotes (and reactivates) the existing record.
  It answers 409 when the person is already an active admin. A super user may name himself:
  the **Add me as admin** button on `pages/Municipality.tsx` posts his own email. Every grant by
  a super user writes the platform audit action `platform.town_admin.grant` (town, actor,
  target email, `self`) in the same transaction, and a feed row (`member.created` or
  `member.role`). `GET /admin/users?tenantSlug=` returns the admins of that town only, whatever
  the `role` filter says, so the console never reads customer data. A town cannot lose its last
  active admin: a block (`POST /admin/users/{id}/deactivate`) answers 409 `A town needs at least one
  admin.` (field `role`).
- **Web (`RequireSuperAdmin`):** `pages/Municipalities.tsx` (`/console/authorities`, title
  `Authority`, `max-w-none` full-width list of all towns with search, `Research status` filter, `Research` column, optional brand color
  picker, `Compare facts` action link, and one-click Activate), `pages/AuthorityCompare.tsx`
  (`/console/authorities/compare`, title `Compare authorities`, `max-w-none` table comparing one
  `approved` comparable fact across towns with URL-synced field picker, conditional reference-vessel
  inputs for `rate` fields, state/empty/hidden filters, and true-type column sorting that keeps empty
  and non-matching rows last), and `pages/Municipality.tsx` (`/console/authorities/{slug}` and `/console/authorities/{slug}/research`, title
  `Authority`, `max-w-none`): compact header (`Approve N at or above X`, `Research again`, `Activate Authority` or `Open town chart →`),
  three-column Town-Sheet-centered research review workspace (left `Moorings, slips & transient` rail with `Proposed new fields`, center live Town Sheet preview with `Desktop` / `390 px` toggle, `+ Add fact`, inline `FormShell` row editor, drag-to-approve/reorder/remove, and right `Office, ramp & links` rail with `Changed only` toggle), plus a 4-panel collapsible bottom drawer (**Authority details** with tier, per-transaction fee, and feature controls, **Tracked sources**, **Auto-approve settings**, and **Audit log**). Legacy `/console/municipalities*` routes redirect to `/console/authorities*`, and
  saved navigation entries normalize `/console/municipalities` to `/console/authorities`. Both
  routes work at the apex and inside `/<slug>/console/*`, and the sidebar shows `Platform`
  (with `Authority`, `User Accounts`, `Two-factor sign-in` and `Map catalogs`), `Compliance`, and `Tracker` for Superusers everywhere. The
  list and the detail page show each town's address, `<platform host>/<slug>`, as a link to
  `/<slug>` (the **Address** line). The detail screen uses the reusable
  `map/LocationPicker.tsx` (a `HarborMap` with `layers="none"` + a fixed center pin →
  center+zoom). **Root behavior:** logged-out → the marketing `Landing`; a signed-in person at
  `/` sees `Region`. At sign-in (`landingFor`), a super-admin goes to `/console/authorities`. A
  town's root, `/<slug>`, is the map.
- **MapLibre maps are created ONCE** (`map/useBaseMap.ts`, used only by `HarborMap`): the map is
  created the first time its start view is known, never again, and handlers read live values via
  refs — recreating a map on every edit/refetch reset the view to its start position.
- **Super users (`/console/platform/people`, #266).** Search accounts by email, name or phone (an account may have a phone and no email: the row shows the phone, and the name falls back to the phone); give
  or remove the super user role; block or unblock an account from the whole service ("Block from PierKeeper", "Unblock")
  (`internal/compliance`, `SetSuperUser`, `SetStatus`). Rules, checked in one transaction
  that locks the active super users: not your own role or account; not the last active super
  user; not a deactivated account; not an
  account with no email (a super user signs in and gets the security emails). A new
  super user gets an email. Every change writes `platform_audit_log`
  (`platform.super_user.grant|revoke`, `platform.account.deactivate|reactivate`).
  **The program's responsible person or backup (December 5, 2026).** The list shows each
  person's `programRole` ("Program backup"). When you remove or block that person, the confirm
  step asks for the new person: another active super user with no program role. The request
  sends `replacementId`, and `replaceInProgram` names the new person and makes the change in
  the same transaction (audit `compliance.program.replace`). Without `replacementId`, the
  server answers 409 with the field `replacementId`. You never have to go to the Program page first.
- **Schema (`/console/platform/schema`).** The Schema page of the Engine Room for the whole platform.
  `GET /admin/platform/schema/counts` counts each town in its own `WithTenantTx` and adds the numbers.
  People, organizations and vessels come from their platform tables, so a person whom two towns know
  counts one time. A box without a page at the root says that each Authority has the records in its own Console.
- **Two-factor sign-in (`/console/platform/two-factor`, #635).** One row for each town with the
  switches "Staff" and "Customers" and a `SaveStatus` for each row. The rules are in
  `docs/architecture/auth.md` ("Two-factor visibility and recovery by a super user").
  User Accounts shows each person's kinds of factor and the action "Remove two-factor".
- **Map catalogs (`/console/platform/map-catalogs`).** A Superuser approves a data catalog with the
  address of its layer list, or removes it. Each row shows the layers, the last read and the reason
  when the last read failed. Each change writes `platform_audit_log`. The rules are in
  `docs/architecture/maps.md` ("Catalog layers").
- **User Accounts (`/console/platform/people`, #315, #418).** The page "Accounts" became "User Accounts" (the
  menu link, document title, and page heading). It renders inside a full-width Tideline `.tideline-surface`
  `SortableTable` with saved views (`All`, `Superusers`, `Blocked`, `Locked`, `No password`, and
  `Email not verified`), columns (`Name`, `Email`, `Phone`, `Authorities`, `Role`, `Program role`,
  `Status` with `StateGlyph` badges, and `Created` in `.tideline-tabular`), and `390 px` mobile cards.
  It lists every account, 50 to a page, with URL-synced search, saved view filter, and page. `GET /admin/platform/people?q=&filter=&page=`
  answers `PlatformPeoplePage { accounts, total, page, pageSize }`. Each `PlatformPerson` carries
  `hasPassword`, `emailVerified`, `locked`, `lockedUntil` and `municipalities` (the towns where the
  person has an active record, read through `identity_memberships`, no migration). The actions
  (`compliance/accounts.go`), each after a confirmation, each with a platform audit row
  (`detail`: `identityId`, `email`, `self`; never a password):
  - `POST …/{id}/password-email` (`platform.account.password_email`): the normal set-password
    email of the auth service (`RequestSetPassword`, the root brand). 409 when the account has no
    email or is blocked.
  - `PUT …/{id}/password { password, confirmPassword }` (`platform.account.password_set`): 400 on
    `confirmPassword` when the entries differ, 400 on `password` under 10 characters, 409 when the
    account is blocked. It clears the lock, does not verify the email, ends every other session of
    the person, and emails the person "Your PierKeeper password changed" (never the password; it tells the person to reset the password if they did not expect the change). A
    super user may set their own password here; the session of the request stays open.
  - `POST …/{id}/unlock` (`platform.account.unlock`): clears the lock after five failed sign-ins.
    409 when the account is not locked.
  - `POST …/{id}/sign-out` (`platform.account.sign_out`): ends every session of the person
    (`auth.InvalidateOtherSessions`); on the super user's own account it keeps this session.
  - `POST …/{id}/impersonate` (`platform.account.impersonate_start`): signs the super user in as
    a non-super-user account for up to one hour. Active, deactivated, and phone-only accounts are
    allowed; targeting any super user or self returns 403. When the account has an email, the
    server sends a notice with `email.Render`. `POST /auth/impersonation/stop`
    (`platform.account.impersonate_end`) ends impersonation and restores the super user session.
  - Clicking a row (`onRowOpen`) toggles the inline management panel (no per-row "Manage" button) with
    two groups: "Sign-in help" (password email, set password, unlock, sign out everywhere, sign in as)
    and "Access" (super user role, block). Each action has one line that says what it does. Primary
    confirmation actions use Chart magenta (`#C8197C`).
  - Sign-in help actions work on every account, except "Sign in as", which only works on non-super-user
    accounts. The reset of a second factor comes with multi-factor authentication (#11).
- **Compliance (`/console/compliance/*`, #266).** The town's security program (201 CMR
  17.00), its own section in the left bar (`COMPLIANCE_GROUP`, marker `section:compliance`).
  Migration 0101
  adds the platform tables (no RLS). Migration 0174 sets the legal entity to the
  Town of Provincetown when the former operator name is still stored. Pages: Overview (`Evaluate` in
  `compliance/status.go` gives each requirement OK, due soon, late or not done), Program
  (the legal entity, the two people, adoption, and settings that autosave with `SaveStatus`, plus the yearly review recorded with `Record the review`),
  Evidence (the register; files in the bucket under `compliance/`, at most 25 MB, PDF,
  PNG, JPEG or text, sniffed), Providers (each provider's purpose, data, certifications,
  security terms, incident terms, open actions and https links; recording a review via `Record the review` sets the
  next review within a year; the name does not change), Devices (each computer that can
  reach personal information: owner (an active super user), disk encryption, automatic
  updates, firewall, malware protection; a failed check is an open action on the
  Overview). Migration 0102 adds the providers reviewed on November 2, 2026, the check of
  Arel's Mac, and the record of who can reach production data. Training (the briefing
  text is `web/src/compliance/briefing.ts`; each super user confirms it once a year; a
  confirmation records `BriefingVersion`, which must match in `compliance/people.go`, and a
  web test checks that), Offboarding (nine steps, each open, done or not applicable, and notes that autosave with `SaveStatus`; the
  record is complete when none is open; an open record is an Overview item; migration 0103
  adds Seth Webster's record), Incidents and drills (a drill is due once a year; a real
  incident with personal information shows the chapter 93H notice duties). Every email
  uses `email.Render` (convention #23). Monitoring (17.04(4), `compliance/monitoring.go`): the daily
  job runs `RunMonitoring` before the reminders. Per municipality (`WithTenantTx`), it reads the
  Logbook for bulk document access (more than 25 a day or 100 a month by one staff member) and
  repeated locks (3 in 30 days), and across municipalities for many locks (10 in a day). Each
  finding has a key, so it is reported once; new findings email the super users and stay open
  on the Overview until a super user records a review. On the first run of a month it records
  last month's evidence entry (`recorded_by_email = 'automatic monitoring'`), counted by when the
  activity happened. The lock total of that entry counts the platform audit rows `auth.account_locked`
  (one for each lock, with or without a town record) and the older town rows, each lock once.
  The daily findings "repeated locks" and "many locks in a day" use the same set: the distinct lock ids (`detail.lock`) of the platform audit rows and the town rows. An account with no town record counts, and a lock written in several towns counts once. The repeated-locks finding names the account, not a town. The Program page also holds the legal applicability (a lawyer's
  confirmation) and the incident contacts. Coverage: the requirements no page covers
  (`compliance.CoverageRequirements`, including the yearly backup restore test) each need an
  evidence entry every year. Reminders: a daily job in `cmd/server/main.go`
  (`SendReminders`) emails every active super user when an item is 30 days from due, due,
  each week while late, or each week while not done. `compliance_reminders_sent` keeps each
  stage to one email; a failed send is unmarked and retried the next day.
- **The switch of the compliance emails (migration 0117):** `compliance_program.emails_enabled`,
  false until a super user turns it on. The Program page has the section "Compliance emails"
  with one button (`PUT /admin/compliance/emails { enabled }`, audited as
  `compliance.emails.update`). While it is off, `SendReminders` sends nothing and marks no
  stage, and `RunMonitoring` stores each finding but sends no email. The Overview does not
  change. The notice "You are now a PierKeeper super user" is not a compliance email and is
  always sent.
- **Tracker (`/console/tracker`, #301).** The bugs and the feature requests about PierKeeper itself,
  its own section in the left bar below Compliance (`TRACKER_GROUP`, marker `section:tracker`;
  `validAdminNavigation` accepts the sixth heading). Issues live in GitHub, and the tracker
  mirrors them (#353) while also holding console ideas, feedback, comments, history and emails (#303),
  attachments (#304), GitHub import and agent API keys (#305), and the feedback
  button (#25). `internal/tracker`, migration 0118. Platform data, no RLS, no `tenant_id`:
  the service uses `store.Queries()` and `store.WithTx`. Rules:
  - `tracker_items`: a permanent `number` (a sequence; the pages and the API use it, never the
    id), `kind` bug or feature, a title (at most 200 characters), the two parts of a feature
    (`what_it_does` is required) or the three parts of a bug (`what_happened` is required),
    `status` (the five project statuses `backlog`, `ready`, `in_progress`, `in_review`, and `done`, plus local resolutions `will_not_do` and `duplicate`), an optional
    priority (P1, P2, P3), `areas` (the area labels of the repository, kept in their list
    order), `verified`, `partly_built`, an optional municipality and page address, the
    reporter (account and a name snapshot), and `source` (`console`, `feedback` for #25,
    `import` for #305, with `github_issue_number` unique so a second import skips the issue).
  - `duplicate` needs `duplicateOf`, the number of another item that exists; any other status
    clears it. Local items close at Done, Will not do, or Duplicate. GitHub issues keep their own open or closed state.
  - `tracker_item_links`: the GitHub pull requests and commits of an item. The server accepts
    only `https://github.com/<owner>/<repo>/pull/<n>` or `/commit/<sha>`, drops a query, a
    fragment or a tab such as `/files`, and keeps one copy of each address.
  - Endpoints (`RequireSuperAdmin`, and `trackerActor` again): `GET/POST /admin/tracker/items`
    (filters `kind`, `status` (a status, `open` or `closed`), `priority`, `area`, `q` (the
    tracker number, the GitHub issue number, the title, the item text, or `github_body`; `%` and
    `_` match only themselves); last changed first, at most 1000), `GET/PUT
    /admin/tracker/items/{number}`, `POST /admin/tracker/items/{number}/links`,
    `DELETE /admin/tracker/items/{number}/links/{linkId}`. A refusal is a 400 with the field.
  - Audit: `tracker.item.create`, `tracker.item.update` (`detail.changes` names each changed
    field with `from` and `to`; a save that changes nothing writes nothing),
    `tracker.item.link.add`, `tracker.item.link.remove`. The tracker writes no Logbook row: the
    Logbook belongs to a municipality, and the tracker belongs to none.
  - Web: `tracker/TrackerList.tsx` (the filters live in the address; open items by default.
    The browser remembers the last filters and the List or Board view in `localStorage`, but not the search text.
    An address with no parameters opens them. An address with parameters always wins),
    `tracker/TrackerNew.tsx` (opens the new item after the save), `tracker/TrackerItemPage.tsx`
    (the item fields and GitHub board column autosave with `SaveStatus`, then separate forms for GitHub issues, files, and links),
    and `tracker/TrackerApiKeys.tsx` all use full-width responsive layouts (`max-w-none`).
    `TrackerItemPage.tsx` arranges sections in two columns from `lg`, and three columns for
    local items from `1800px`.
  - **Comments, history and emails (#303, migration 0119).** `tracker_comments`: the text (at
    most 20000 characters), the author (account and a name snapshot), `edited_at`. Only the
    author edits a comment (a 403 for anyone else), and nobody deletes one.
    `tracker_item_events`: the history (`created`, `changed`, `link_added`, `link_removed`)
    with `changes`, a list of `{field, from, to}` as text (a duplicate is the number of the other
    item, a municipality is its name, a label is `true` or `false`). Each change of
    `tracker.Service` writes its event in the same transaction as its audit row. The migration
    gives each older item its `created` event. `GET /admin/tracker/items/{number}/timeline`
    merges the events and the comments by time (an event first at the same time) and marks the
    viewer's own comments (`mine`). `POST .../comments` and `PUT .../comments/{commentId}`
    give the timeline back. A new comment changes `updated_at` of the item; an edit does not.
  - Emails: after `Create` and `AddComment` commit, every active super user with an email gets
    one email (`NewItemEmail`, `NewCommentEmail`, the shared design), except the actor and the
    super users in `tracker_email_opt_outs`. A failed send is logged and never fails the request.
    An edit of a comment or of an item sends no email. `GET/PUT /admin/tracker/email-settings`
    reads and sets `emailsEnabled` for the caller's own account (on by default). The service
    gets its mailer with `SetMail` (`cmd/server`). A feedback item (#25) calls `event` and
    `emailNewItem` the same way.
  - Audit (#303): `tracker.comment.create` (with the text), `tracker.comment.edit` (`from`
    and `to`; the same text writes nothing), `tracker.emails.set` (since #387).
  - Web (#303): `tracker/Timeline.tsx` at the bottom of the item page (an event is one line,
    a long text change opens "Show the change"; a comment is a card with Edit for its author that autosaves with `SaveStatus` and closes with `Done`;
    the form "Add a comment" is last). `tracker/EmailSetting.tsx` is the check box on the list.
  - **The emails by kind, and the unsubscribe link (#387, migration 0126).** A super user turns
    the emails about new items and the emails about new comments on or off one by one: two
    check boxes on the list. `tracker_email_opt_outs` has `new_items_off` and
    `new_comments_off`; a row with both on is deleted. `GET/PUT /admin/tracker/email-settings`
    returns `newItems`, `newComments` and `emailsEnabled` (at least one on). The body of the
    `PUT` takes `emailsEnabled` (both kinds), or `newItems` and `newComments` (one kind each).
    - Each email has its own link. The server makes a random token for each person and each
      email, and keeps only its SHA-256 hash in `tracker_email_unsubscribe_tokens`, with the kind.
      A link older than one year no longer works; the next send deletes it.
    - The footer of the email links to the page `/unsubscribe?token=…`. Opening the page changes
      nothing, because mail scanners open links. Its button sends
      `POST /api/v1/tracker/email-unsubscribe?token=…`. The email also has the headers
      `List-Unsubscribe` (the same address) and `List-Unsubscribe-Post:
      List-Unsubscribe=One-Click` (RFC 8058), so the mail program can show its own button. That
      request needs no session and no CSRF token (exempt under `/api/v1/tracker/`): the token is
      the proof. It turns off the kind of the email, answers `{ kind }`, and an unknown or old
      token answers 404.
    - Audit: `tracker.emails.set` with `newItems` and `newComments`, for a setting and for an
      unsubscribe (the actor is the person of the token). It replaces `tracker.emails.on` and
      `tracker.emails.off`.
    - `unsubscribe` is a reserved first segment (`tenancy/reserved.go`, `web/src/tenant/reserved.ts`).
      The page answers `Cache-Control: no-store`, like the other pages with a token.
  - **Attachments (#304, migration 0120).** A super user attaches files to an item and to a
    comment. `tracker_attachments`: the item, the comment (NULL for a file of the item), the key
    in the bucket, the name, the type, the size and who added it. The files go in the storage
    bucket under `tracker/`, apart from the municipality files. The server accepts PDF, PNG, JPEG
    and text files of at most 25 MB each. It finds the type in the bytes
    (`http.DetectContentType`), never in the word of the browser, and refuses another type with
    `field` `file`. `POST /admin/tracker/items/{number}/attachments` (hand-mounted multipart:
    one `file` and an optional `commentId`; the page sends one file per request) gives the
    item. `DELETE .../attachments/{attachmentId}` removes the row, then the file in the bucket.
    `GET .../attachments/{attachmentId}/file` (hand-mounted stream) sends the file with the
    stored type, `nosniff` and `private, no-store`; `?download=1` makes it a download. Only a
    super user reaches these routes. `TrackerItem.attachments` lists the files of the item and
    of its comments. Each add and removal writes `tracker.attachment.add` or
    `tracker.attachment.remove` and a history line (`file_added`, `file_removed`). Comments
    are never deleted, so a file of a comment goes only by "Remove".
  - Web (#304): `tracker/Attachments.tsx`. `FilePicker` is the "Add file" control of the new
    item form, the comment form and the "Files" section of the item page. The form saves first,
    then sends the files; a refused file does not undo the item or the comment, and the flash
    names the file. `AttachmentList` shows an image as a small picture that opens full size,
    and another file as a link, each with "Remove".
  - **Feedback button (#25, #434).** `feedback/FeedbackButton.tsx`, in `nav/AppLayout.tsx`: a small
    "Feedback" button in the lower right corner of every page, for a signed-in person only (a
    resident, a town admin or a super user). It opens a `Dialog` with "A problem" or "An idea",
    one message box (at most 5000 characters), clipboard paste, and an "Add image" button.
    The click also takes a picture of the visible part of the page (`feedback/capturePage.ts`) and
    attaches it as the first image. "Draw on it" opens the drawing tool, and "Remove" leaves the
    picture out. `html2canvas-pro`, loaded on the first use, draws the page again from its
    elements, so the browser asks for no permission. Small details can differ from the screen,
    such as the arrow of a select. Each map registers in `map/mapSnapshots.ts`, because a
    WebGL canvas is empty when another script reads it. The picture never holds the dialog, a
    password, a one-time code or a frame from another site. Put `data-screenshot-hide` on any
    other element that shows a secret (an API key, a recovery code). When the capture fails or
    takes more than 10 seconds, the form says so and still sends. A
    person can attach up to 5 PNG or JPEG images, each at most 10 MB. Pasting or adding one image
    opens `feedback/ImageAnnotator.tsx`, which lets the person draw with a pen, arrow, or
    rectangle, choose a color and thickness, undo, clear, and save a flattened PNG.
    `POST /api/v1/feedback` (`auth.RequireAuth`, hand-mounted in `api/feedback_handlers.go`)
    accepts JSON or `multipart/form-data` up to 55 MB and sends the message, `window.location.href`,
    the browser, the size of the window, and any images. `tracker.Service.SendFeedback`
    (`tracker/feedback.go`, queries in `queries/tracker_feedback.sql`) files a backlog item with
    `source` `feedback`: a problem is a bug (the text in `what_happened`), an idea is a feature
    (the text in `what_it_does`). The title is the first line of the message, at most 80
    characters. The text ends with "Sent with the feedback button." and the browser and the window.
    The municipality comes from the resolved path (`tenancy.FromContext`), never from the body. The
    server drops the query, the fragment and any user name from the page address, because a query
    can hold a token. The reporter is the sender's email, else the display name. A person can send
    at most 100 messages in one hour (`FEEDBACK_PER_HOUR` changes it). When images are present, the
    server checks the real PNG or JPEG bytes and the hourly limit before uploading blobs under
    `tracker/`, writes `tracker_attachments` rows in the item transaction, and deletes uploaded
    blobs if the transaction fails. Audit: `tracker.item.create` with `source` `feedback` and the
    sender as the actor. The item page shows a super user the card "Sent by" (`TrackerItem.sender`):
    the name, the email and the role of the account as it is now, and the municipality. The agent
    API leaves the card out. The sender never saw the optional parts of the template (`whatShouldHaveHappened`,
    `stepsToRecreate`, `howItDoesIt`), so the item page keeps the empty ones behind "Add details"
    (`ItemFields` `tuckEmpty`). The person sees the flash "Thank you. We got your message." and never sees
    the tracker.
  - **API keys for agents (#305, #423, migrations 0121 and 0139).** A super user creates a key on
    `/console/tracker/api-keys` (the "API keys" button on the tracker list,
    `tracker/TrackerApiKeys.tsx`, title `Agent API keys`). Each key has a `scope`: `tracker`
    (default) or `research`. The page shows the key one time, with the matching API base
    (`/api/v1/tracker/items` for `tracker`; `/api/v1/research/` for `research`).
    `tracker_api_keys` keeps only its SHA-256 hash (`auth.HashToken`), its `scope`, and its
    last 4 characters. A key starts with `pkt_`. Create one key for each person and each tool, in
    each instance, named like `"Pete, Claude Code"`, and store it in `TRACKER_API_KEY` or
    the research agent variable.
    `GET/POST /admin/tracker/api-keys` (`POST` accepts optional `scope`, default `tracker`;
    unknown values answer `400` on `scope`) and `POST /admin/tracker/api-keys/{id}/revoke`
    (`RequireSuperAdmin`). A revoked key stops at once. A key works only while the super user
    who made it is an active super user.
  - **The agent API (#305, #423).** `GET /api/v1/tracker/items` (top first: P1, P2, P3, no priority,
    then the lowest number; open items when there is no `status`; `status=all` lists every
    item), `GET /api/v1/tracker/items/{number}` (the item and its timeline),
    `POST /api/v1/tracker/items/{number}/comments`, `PUT /api/v1/tracker/items/{number}/status`
    (`status`, `duplicateOf` for a duplicate, and an optional `verified`; every other field
    stays), and `GET /api/v1/tracker/export` and `POST /api/v1/tracker/import` (the same file
    and the same rules as the console's export and import, #333, so an agent can run a release
    copy). The key goes in `Authorization: Bearer pkt_…`. `requireAgentKey(scope)` (in
    `api/tracker_agent_handlers.go`) answers `401` without a key that works, `403` when the key
    holds a different scope (naming both scopes without updating `last_used_at`), and `404` in a
    town. `/api/v1/tracker/*` requires `tracker.KeyScopeTracker`.
    The routes never read the session, so `auth.CSRF` exempts `/api/v1/tracker/`. The key opens
    no other route. The actor is "<name of the key> (API key)": the history, the comments and the
    emails show that name. Each change writes its usual audit row with `detail.apiKey`. Audit of
    the keys: `tracker.apikey.create`, `tracker.apikey.revoke` (each includes `scope` in
    `detail`, and writes no `activity_feed` row).
  - **Export and import between instances (#333, migration 0122).** The tracker list has the
    buttons Export and Import (`tracker/Transfer.tsx`). `GET /admin/tracker/export` (the filters
    of the list) gives a JSON file (`format` `pierkeeper-tracker`, `version` 1) with the items,
    their links and their comments. An item that duplicates a different item brings that item.
    `POST /admin/tracker/import` takes the same file. A release exports its items from staging
    and imports the file into production; the two instances share no database and no
    credentials. `tracker_instance` holds one row, the id of the instance. Each item and comment
    in a file has a `key`: `<instance id>#<number>`, `<instance id>/comment/<id>`, or the
    `origin_key` that it came with. An import matches an item by its own key, by `origin_key`,
    then by `github_issue_number`. It updates the item it finds (history `changed`) and else adds
    one with a new number (`source` `import`, history `imported` with the place it came from, at
    the time it was filed). It adds only the comments and links that the item does not have. One
    item that is not correct refuses the whole file (400, field `file`, the item named). An
    import sends no email. Audit: `tracker.export`, `tracker.import` (the numbers added, updated
    and unchanged).
- **Reachability needs no operations:** a new municipality serves at `/<slug>` as soon as the
  console creates it. It needs no DNS record and no Railway custom domain.
- **GitHub mirror of the tracker (#353, #441, #460, migrations 0123, 0132, and 0133):** every issue and pull
  request of the GitHub repository (`Town-of-Provincetown/pierkeeper`, configurable via `GITHUB_REPO`)
  appears in the tracker alongside ideas and feedback (`source` `github`, with `github_state`,
  `github_assignees`, `github_url`, and `github_body` on `tracker_items`, plus
  `tracker_github_pull_requests` and `tracker_github_sync_state`). The mirror saves `github_body`
  (capped at 65,536 characters) on full sync, `issues` webhooks, and create or link calls. The
  tracker shows the board and a read-only copy of the issue description while GitHub holds edits
  and issue comments. [Project 3](https://github.com/orgs/Town-of-Provincetown/projects/3) supplies the **Status** field.
  Use the [issue workflow](../process/lifecycle.md) to confirm a move. See [GitHub project access](#github-project-access).
  - A GitHub App installation (`GITHUB_APP_ID`, `GITHUB_APP_INSTALLATION_ID`,
    `GITHUB_APP_PRIVATE_KEY`) signs short-lived JWTs to mint installation tokens (`tracker/github_client.go`).
  - **Read-only sync on dev:** each visitor to `dev.pierkeeper.com` is a super user, so dev never gets a GitHub key.
    `Config.GitHubPublicRead` selects `GitHubPublicClient` (`tracker/github_public.go`), which sends no key and no write.
    It cannot read project 3, which is not public. An open issue shows Backlog and a closed issue shows Done.
    It does not load issue events. GitHub allows 60 requests in one hour without a key.
    The server waits 15 minutes between syncs and about one hour between scheduled syncs, also after a restart.
    A column move or a new GitHub issue returns 503. `GET /admin/tracker/github/status` returns `readOnly`.
  - `POST /admin/tracker/github/sync` loads every issue and pull request from GitHub and upgrades any
    prior `#334` import matching `github_issue_number` to `source = 'github'`.
  - **Scheduled recovery sync (#409):** When GitHub App credentials are set, `cmd/server` starts
    `tracker.GitHubRecoveryRunner`. It acquires the `tracker_github_sync` Postgres advisory lock and
    runs `SyncGitHub` every 15 minutes with the `system` actor. Preview environments and
    `GITHUB_SYNC_DISABLED=true` turn it off. On failure, existing mirror rows and `last_synced_at`
    stay unchanged, and the runner logs the error with `slog.ErrorContext`.
  - **Transition history (#460, migration 0133):** `tracker_item_transitions` stores chronological
    `{ at, status, priority }` rows per item with an idempotent `origin_key`. During
    `POST /admin/tracker/github/sync` and unmirrored issue linking, `GitHubAppClient.ListIssueEvents`
    fetches `labeled`, `unlabeled`, `closed`, and `reopened` events per issue. The mirror
    reconstructs priority changes, withdrawals, and reopenings. It dates the current project status from the field update.
    GitHub issue events do not contain earlier project statuses. The tracker preserves its recorded history.
    The server inserts backfilled rows with `ON CONFLICT (origin_key) DO NOTHING`, so repeat syncs
    add no duplicates. Live item creation, feedback, updates, imports, column moves, and `issues`
    webhooks record new transition rows when status or priority changes.
  - `POST /api/v1/webhooks/github` (exempt from CSRF and host redirects under `/api/v1/webhooks/`)
    verifies `X-Hub-Signature-256` with `GITHUB_WEBHOOK_SECRET` (503 when unset, 401 on mismatch)
    and updates issues and pull requests on `issues` and `pull_request` events. Issue webhooks preserve the current project status.
    New issues without a project status start in Backlog locally.
    A signed `projects_v2_item` webhook triggers a fresh lookup for the configured repository and project.
    Scheduled and manual syncs also read the project. They keep the last local status when the field is absent.
  - `PUT /admin/tracker/items/{number}/column` updates the GitHub project first for mirrored issues.
    The server checks the current value and adds a missing item on an explicit move.
    A failed write returns 502 and leaves the local status unchanged. Sync before trying again.
    The tracker never closes or reopens a GitHub issue when its status changes.
    Full-form `PUT /admin/tracker/items/{number}` refuses body edits on GitHub items.
  - The sync indicator shows one glyph and a short word: a filled dot "Synced 3m ago", a
    magenta ring "Not synced" (or a stale mirror: no webhook and more than 24 hours since the
    last sync), and a dashed ring "GitHub off". A click opens the repository, the counts, the
    webhook state and the "Sync GitHub" button. `PageShell` takes `actions` for this slot.
  - `GET /admin/tracker/items` and `GET /api/v1/tracker/items` accept `source=all|github|other`.
    `GET /admin/tracker/github/status` returns sync status, and
    `GET /admin/tracker/github/pull-requests` lists pull requests grouped by target branch (`staging`
    first, then `master`).
  - Web: `TrackerList.tsx` adds the `Source` filter, the `List` / `Board` switch, `GitHubPanel.tsx`
    (`GitHubSyncStatus`, a small indicator at the top right of the page header, and
    `PullRequestCard`, one open pull request on the board or in the list), and per-item column moves.
    While visible, `TrackerList.tsx` refreshes items, pull requests, GitHub status, and summary charts every 30 seconds and on `focus` or `visibilitychange` restore (#385).
    Background refreshes skip active drags, keep filters, search text, and scroll position, and show a dismissible Tideline notice when visible results change.
    `TrackerItemPage.tsx`
    shows the read-only Markdown description (`web/src/tracker/Markdown.tsx`, no raw HTML, only
    `http` and `https` links), related local tracker items (`TrackerItem.sourceItems`), the GitHub
    link, open/closed state, assignees, pull requests, and board column autosave panel for GitHub
    items.
  - The board and the pull requests (December 7, 2026). The board uses the full page width
    (#386). It has five columns (#413). On every screen, each column keeps a minimum width of
    15rem. When the columns do not fit, the board scrolls sideways (#371). A phone shows one column
    at a time, and the columns never stack. A pull request label on a card wraps cleanly inside narrow
    cards and shortens long branch names with an ellipsis; its title gives the full text. A user drags
    a card to another column to move it. The column select on each card does the same from the
    keyboard. An open pull request is always in progress: it shows as a card in the In progress
    column (on the board) or as a row (in the list), with its target branch ("Waiting for
    staging", "Waiting for master"). It cannot move. The Source filter "Pull requests" (`pulls`)
    shows only the pull requests. The web handles this value: it never goes to the items
    endpoint. A filter for kind, priority or area, or a status other than open, all or in
    progress, hides the pull requests. The search matches their title or number.
- **Create and link GitHub issues from an idea (#354, migration 0124):** `tracker_item_github_issues`
  links a tracker idea or feedback item to one or more GitHub issues (`github_issue_number`).
  - `POST /admin/tracker/items/{number}/github-issues/create` creates the issue on GitHub in short
    form. The repository is public, so the issue holds the title, the text, the municipality, the page and the
    tracker number, and never the sender or the files. It sets the project status from the local item, with Backlog as the default for local resolutions.
    It keeps kind, priority, and area labels. If the project write fails, the tracker keeps the link and reports the issue number.
    Set the status in GitHub and sync to recover. Do not create the issue again. It mirrors the issue into `tracker_items`, links it, and records
    `github_issue_created` (`tracker.item.github_issue.create`). After a successful project write it closes an open local item as
    a duplicate of the new mirror item (`tracker.item.update` audit and `changed` event, #435).
  - `POST /admin/tracker/items/{number}/github-issues` links an existing GitHub issue by number
    (looking it up on GitHub if not yet in the mirror) and records `github_issue_linked`;
    `DELETE /admin/tracker/items/{number}/github-issues/{issueNumber}` unlinks it and records
    `github_issue_unlinked`.
  - `TrackerItem.githubIssues` returns live status, assignees, and pull requests from the mirror.
    `TrackerItem.sourceItems` returns local items linked to a mirrored GitHub issue via
    `tracker_item_github_issues`.
  - Web: `TrackerItemPage.tsx` renders the "GitHub issues" section on non-GitHub items with
    "Create GitHub issue", the linked issue list with live progress, and "Link a GitHub issue".
    After "Create GitHub issue" succeeds, the page opens the new GitHub mirror item at
    `/console/tracker/{trackerNumber}` (#435).
    `Timeline.tsx` renders `github_issue_created`, `github_issue_linked`, and `github_issue_unlinked`.
- **Charts API (#489):** `GET /admin/tracker/charts` (`RequireSuperAdmin` and `s.trackerActor`) returns daily UTC series and live column ages from `tracker_item_transitions`.
  - Query parameters: all `GET /admin/tracker/items` filters (`kind`, `status`, `priority`, `area`, `source`, `q`), `range` (`30d`, `90d`, `6m`, `all`, default `90d`), `scope` (`P1`, `P1+P2`, `all`, default `P1`), and `keepEffectivePriority` (default `true`).
  - **Effective priority:** when `keepEffectivePriority` is `true`, each item keeps its last priority held before priority removal (`tracker/charts.go`). The server applies the `priority` filter against this effective priority.
  - **Launch burnup:** returns daily UTC `scope`, `reviewPlus`, and `done` counts, plus a summary with `inReview`, `remainingToBuild`, `remainingToMerge`, `doneLast28Days`, `weeklyPace`, and `forecastDate`. Items closed as `will_not_do` or `duplicate` leave `scope` on their close day.
  - **Column aging:** returns `count`, `medianDays`, `oldestDays`, and up to `50` `oldestItems` for each of the five board columns and for `done14d` (items that entered `done` in the last 14 UTC days).
  - **Cumulative flow:** returns daily UTC counts for the five board columns and `doneInRange` (`done` above the first day of the window).
- **Progress page and compact summary strip (#491):** `TRACKER_GROUP` in `web/src/nav/navLinks.ts` holds `Items` (`/console/tracker`, excluding `/console/tracker/progress` from its active match) and `Progress` (`/console/tracker/progress`). `adminNavigationLinks` (`api/admin_navigation.go`) and `routeTable` (`internal/webui/embed.go`) include `/console/tracker/progress`.
  - `TrackerList.tsx` keeps only the `List | Board` switch and renders a compact launch summary strip above the list and board from `GET /admin/tracker/charts`. The strip shows `P1` launch progress, `In review` and `In progress` counts with oldest ages, Chart magenta (`#C8197C`) rings when stale, column filter actions, and `Open progress →`. The board also highlights stale columns and cards in Chart magenta.
  - `TrackerProgress.tsx` (`/console/tracker/progress`, title `Progress`) reads `GET /admin/tracker/charts`, syncs filters (`q`, `source`, `kind`, `priority`, `area`, `range`, `scope`, `keepEffectivePriority`) in URL parameters, and stores custom alert age limits for `In review` (default `2` days) and `In progress` (default `5` days) in URL parameters and `localStorage`. It renders Launch burnup, five Live column aging cards (each linking to `/console/tracker` filtered to that column), Waiting longest stale items, and Cumulative flow with Tideline colors, shape plus color, tabular numerals, and responsive `1440 px` and `390 px` charts.

## GitHub project access

The tracker uses organization [project 3](https://github.com/orgs/Town-of-Provincetown/projects/3) under the owner of `GITHUB_REPO`.
Install the tracker GitHub App with organization **Projects** read and write access.
Keep repository Issues read and write access and Pull requests read access.
Subscribe to project item, issue, and pull request events. Point the signed webhook at `/api/v1/webhooks/github`.
See [GitHub’s project API guide](https://docs.github.com/en/issues/planning-and-tracking-with-projects/automating-your-project/using-the-api-to-manage-projects).

Use **Sync GitHub** and compare a mirrored issue with its project status.
The app resolves field and option IDs by name. It ignores pull requests and issues from other repositories in the project.
Check access if sync fails. The app cannot use labels as a fallback.

Migration 0173 maps both former refinement steps to Backlog and both release review steps to In review.
It keeps transition dates, priorities and local resolutions. A rollback maps In review to the previous staging review step.
It cannot reconstruct distinctions between old steps that merged.
