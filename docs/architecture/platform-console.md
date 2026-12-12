# Platform console

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Platform console (built)

Super-admin management of municipalities, at the root of the platform host, — replaces the SQL bootstrap for tenant
creation (`internal/platform`).

- **Super-admin only.** Platform endpoints are guarded by `auth.RequireSuperAdmin` (any host). Inside a town, a Superuser also has standing town-admin access (`IsAdminHere()` and `Can(perm)`) without needing a `users` row, and mutations record `*_identity_id` (migration 0129). The unified console UI lives under `/console/*` and `/<slug>/console/*` (with `/admin/*` redirecting to `/console/*`), while API endpoints stay at `/api/v1/admin/*`. The shared routes `/admin/navigation`, `/admin/roles` and `/admin/users` (GET, POST) use `RequireStaffOrPlatform`; `targetTenant` checks `tenantSlug` first for Superusers so cross-town management works even from inside another town's console.
- **Non-tenant tables, no RLS.** `tenants`/`platform_audit_log` are
  platform-level, so the service uses `store.Queries()` / new `store.WithTx` (plain tx) —
  **never** `WithTenantTx`. A municipality's *admins* live in the RLS'd `users` table, so
  the detail view reads them via the auth service (`WithTenantTx`). Cross-tenant counts on
  RLS'd tables would return 0 as `harbor_app`, so the list intentionally avoids them.
- **Endpoints:** `GET /admin/authorities` returns every New England town with its Authority state
  (without geometry columns, ordered active first, visible towns next, hidden towns last).
  `POST /admin/authorities/activate` (`{ townGeoid, primaryColor? }`) creates an Authority from
  an unlinked town in one transaction: it uses the town name, sets the slug from
  `suggestedSlug`, applies `primaryColor` (default `#0ea5e9`), links `town_geoid`, unhides a
  hidden town, sets the start view in `harbor_settings` from `ST_Envelope(towns.geom)`, writes
  `platform_audit_log` (`tenant.activate`) and `activity_feed` (`setup.municipality`, link
  `/console/harbor`), and seeds the default permit type, vessel types, and profile fields.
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
  The console has no domains
  section: migration 0106 dropped `tenant_domains` on 2026-11-05.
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
  `Authority`, `max-w-none` full-width list of all towns with search, optional brand color
  picker, and one-click Activate) and `pages/Municipality.tsx` (`/console/authorities/{slug}`,
  title `Authority`, `max-w-none`, branding + **town on the map** (`pages/MunicipalityTown.tsx`:
  search, link, and town website; no unlink button) + **harbor location** + admins; fetched by
  slug; branding, town website, and harbor location autosave with `SaveStatus`). Legacy `/console/municipalities*` routes redirect to `/console/authorities*`, and
  saved navigation entries normalize `/console/municipalities` to `/console/authorities`. Both
  routes work at the apex and inside `/<slug>/console/*`, and the sidebar shows `Platform`
  (with `Authority` and `Accounts`), `Compliance`, and `Tracker` for Superusers everywhere. The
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
- **Accounts (`/console/platform/people`, #315).** The page "Super users" became "Accounts" (the
  menu link and the title). It lists every account, 50 to a page, with the search (email, name
  or phone) and one filter: super users, blocked, locked, no password, email not verified. The
  search, the filter and the page live in the address. `GET /admin/platform/people?q=&filter=&page=`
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
  - Each row shows one "Manage" button (December 5, 2026). It opens a panel under the row with
    two groups: "Sign-in help" (password email, set password, unlock, sign out everywhere) and
    "Access" (super user role, block). Each action has one line that says what it does.
  - The actions work on every account, other super users included.
- **Compliance (`/console/compliance/*`, #266).** Super users track the security program in the console.
  [Migration 0101](../../backend/migrations/0101_compliance.up.sql) sets initial contacts and grants super user access when a stored email address matches.
  Review the operating entity, contacts and administrator access before using a new installation.
  The Overview page uses `Evaluate` in
  `compliance/status.go` to show the status of each requirement. Other pages include Program
  (the legal entity, the two people, adoption, and settings that autosave with `SaveStatus`, plus the yearly review recorded with `Record the review`),
  Evidence (the register; files in the bucket under `compliance/`, at most 25 MB, PDF,
  PNG, JPEG or text, sniffed), Providers (each provider's purpose, data, certifications,
  security terms, incident terms, open actions and https links; recording a review via `Record the review` sets the
  next review within a year; the name does not change), Devices (each computer that can
  reach personal information: owner (an active super user), disk encryption, automatic
  updates, firewall, malware protection; a failed check is an open action on the
  Overview). Migration 0102 imports historical provider, device and access records. Verify them before relying on them. Training (the briefing
  text is `web/src/compliance/briefing.ts`; each super user confirms it once a year; a
  confirmation records `BriefingVersion`, which must match in `compliance/people.go`, and a
  web test checks that), Offboarding (nine steps, each open, done or not applicable, and notes that autosave with `SaveStatus`; the
  record is complete when none is open; an open record is an Overview item), Incidents and drills (a drill is due once a year; a real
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
  mirrors them (#353) while also holding console ideas and feedback. The later parts: comments,
  history and emails (#303),
  attachments (#304), the import from GitHub and the agent API key (#305), and the feedback
  button (#25). `internal/tracker`, migration 0118. Platform data, no RLS, no `tenant_id`:
  the service uses `store.Queries()` and `store.WithTx`. Rules:
  - `tracker_items`: a permanent `number` (a sequence; the pages and the API use it, never the
    id), `kind` bug or feature, a title (at most 200 characters), the two parts of a feature
    (`what_it_does` is required) or the three parts of a bug (`what_happened` is required),
    `status` (the seven columns of the board: `backlog`, `refinement`, `ready`, `in_progress`, `staging_review`, `ready_to_promote`, `done`, then `will_not_do` and `duplicate`), an optional
    priority (P1, P2, P3), `areas` (the area labels of the repository, kept in their list
    order), `verified`, `partly_built`, an optional municipality and page address, the
    reporter (account and a name snapshot), and `source` (`console`, `feedback` for #25,
    `import` for #305, with `github_issue_number` unique so a second import skips the issue).
  - `duplicate` needs `duplicateOf`, the number of another item that exists; any other status
    clears it. `closed_at` is set when the item reaches done, will not do or duplicate, keeps
    the first time, and clears when the item opens again.
  - `tracker_item_links`: the GitHub pull requests and commits of an item. The server accepts
    only `https://github.com/<owner>/<repo>/pull/<n>` or `/commit/<sha>`, drops a query, a
    fragment or a tab such as `/files`, and keeps one copy of each address.
  - Endpoints (`RequireSuperAdmin`, and `trackerActor` again): `GET/POST /admin/tracker/items`
    (filters `kind`, `status` (a status, `open` or `closed`), `priority`, `area`, `q` (the
    tracker number, the GitHub issue number, the title or the text; `%` and `_` match only themselves); last changed first, at
    most 1000), `GET/PUT /admin/tracker/items/{number}`, `POST /admin/tracker/items/{number}/links`,
    `DELETE /admin/tracker/items/{number}/links/{linkId}`. A refusal is a 400 with the field.
  - Audit: `tracker.item.create`, `tracker.item.update` (`detail.changes` names each changed
    field with `from` and `to`; a save that changes nothing writes nothing),
    `tracker.item.link.add`, `tracker.item.link.remove`. The tracker writes no Logbook row: the
    Logbook belongs to a municipality, and the tracker belongs to none.
  - Web: `tracker/TrackerList.tsx` (the filters live in the address; open items by default),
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
    one message box (at most 5000 characters), clipboard paste, and an "Add image" button. A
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
    sender as the actor. The person sees the flash "Thank you. We got your message." and never sees
    the tracker.
  - **API keys for agents (#305, migration 0121).** A super user creates a key on
    `/console/tracker/api-keys` (the "API keys" button on the tracker list,
    `tracker/TrackerApiKeys.tsx`). The page shows the key one time; `tracker_api_keys` keeps
    only its SHA-256 hash (`auth.HashToken`) and its last 4 characters. A key starts with `pkt_`.
    Create one key for each person and each tool, in each instance.
    Store it in `TRACKER_API_KEY`.
    `GET/POST /admin/tracker/api-keys` and `POST /admin/tracker/api-keys/{id}/revoke`
    (`RequireSuperAdmin`). A revoked key stops at once. A key works only while the super user
    who made it is an active super user.
  - **The agent API (#305).** `GET /api/v1/tracker/items` (top first: P1, P2, P3, no priority,
    then the lowest number; open items when there is no `status`; `status=all` lists every
    item), `GET /api/v1/tracker/items/{number}` (the item and its timeline),
    `POST /api/v1/tracker/items/{number}/comments`, `PUT /api/v1/tracker/items/{number}/status`
    (`status`, `duplicateOf` for a duplicate, and an optional `verified`; every other field
    stays), and `GET /api/v1/tracker/export` and `POST /api/v1/tracker/import` (the same file
    and the same rules as the console's export and import, #333, so an agent can run a release
    copy). The key goes in `Authorization: Bearer pkt_…`. `requireTrackerKey` (in
    `api/tracker_agent_handlers.go`) answers 401 without a key that works and 404 in a town.
    The routes never read the session, so `auth.CSRF` exempts `/api/v1/tracker/`. The key opens
    no other route. The actor is "<name of the key> (API key)": the history, the comments and the
    emails show that name. Each change writes its usual audit row with `detail.apiKey`. Audit of
    the keys: `tracker.apikey.create`, `tracker.apikey.revoke`.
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
- **GitHub mirror of the tracker (#353, migration 0123):** every issue and pull request of the
  GitHub repository (`Town-of-Provincetown/pierkeeper`, set `GITHUB_REPO` explicitly) appears in the
  tracker alongside ideas and feedback (`source` `github`, with `github_state`, `github_assignees`,
  and `github_url` on `tracker_items`, plus `tracker_github_pull_requests` and
  `tracker_github_sync_state`). The tracker is the board for all work while GitHub Issues hold
  the full text. Move work in the tracker or by its `status: <column>` label on GitHub; both
  stay the same. "HMDB Kanban" is no longer used, and `backend/cmd/github-to-tracker` (#334)
  was removed in #335 because the mirror loads GitHub issues directly.
  - A GitHub App installation (`GITHUB_APP_ID`, `GITHUB_APP_INSTALLATION_ID`,
    `GITHUB_APP_PRIVATE_KEY`) signs short-lived JWTs to mint installation tokens (`tracker/github_client.go`).
  - `POST /admin/tracker/github/sync` loads every issue and pull request from GitHub and upgrades any
    prior `#334` import matching `github_issue_number` to `source = 'github'`.
  - `POST /api/v1/webhooks/github` (exempt from CSRF and host redirects under `/api/v1/webhooks/`)
    verifies `X-Hub-Signature-256` with `GITHUB_WEBHOOK_SECRET` (503 when unset, 401 on mismatch)
    and updates issues and pull requests on `issues` and `pull_request` events. An `issues`
    webhook with no `status:` label keeps the current column of an existing item, and inserts a
    new item in `backlog`. A webhook older than the item's `updated_at` in the mirror does not
    change a `github` item.
  - `PUT /admin/tracker/items/{number}/column` moves an item across the seven board columns (`backlog`,
    `refinement`, `ready`, `in_progress`, `staging_review`, `ready_to_promote`, `done`). For a GitHub item, the server replaces the `status: <column>` label on
    GitHub in one `PUT .../labels` call first, and leaves Postgres unchanged if GitHub fails.
    A move to `done` then closes the GitHub issue as completed, and a move out of `done` opens a
    closed issue again (`SetIssueClosed`, since December 8, 2026). An issue that was closed in
    another column stays closed. If GitHub cannot close or open the issue, the server answers 502
    and the column does not change.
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
    `PullRequestCard`, one open pull request on the board or in the list), and per-item column moves; `TrackerItemPage.tsx`
    shows the GitHub link, open/closed state, assignees, pull requests, and board column autosave panel for
    GitHub items.
  - The board and the pull requests (December 7, 2026). The board uses the full page width
    (#386). It has seven columns (#413). On every screen, each column keeps a minimum width of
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
    form with `status: backlog`, `bug` or `enhancement`, priority, and area labels, mirrors it into
    `tracker_items`, links it, and records `github_issue_created` in history (`tracker.item.github_issue.create`).
  - `POST /admin/tracker/items/{number}/github-issues` links an existing GitHub issue by number
    (looking it up on GitHub if not yet in the mirror) and records `github_issue_linked`;
    `DELETE /admin/tracker/items/{number}/github-issues/{issueNumber}` unlinks it and records
    `github_issue_unlinked`.
  - `TrackerItem.githubIssues` returns live status, assignees, and pull requests from the mirror.
  - Web: `TrackerItemPage.tsx` renders the "GitHub issues" section on non-GitHub items with
    "Create GitHub issue", the linked issue list with live progress, and "Link a GitHub issue".
    `Timeline.tsx` renders `github_issue_created`, `github_issue_linked`, and `github_issue_unlinked`.
