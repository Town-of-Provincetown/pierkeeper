# Logbook feed

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Logbook feed (built; migration 0083, `internal/feed`, `web/src/activity/`)

The harbormaster opens one page and sees everything that happens, live: applications,
decisions, messages, payments and refunds, counter sales, vessels (their photos too) and documents, sign-ins,
emails delivered and opened, staff setup changes, and system actions. Rule: convention #21.

- **`activity_feed`** (tenant-scoped, RLS ENABLE+FORCE): one row per interaction — `id`
  (bigserial: order and the `before` paging cursor), `occurred_at` (shown and filtered),
  `recorded_at` (`clock_timestamp()` at insert: the live window), `kind`, `category`
  (applications, permits, messages, payments, sales, vessels, people, email, setup, system),
  `prominence` (`major|minor`), `actor_kind` (resident|staff|system), actor and subject
  (composite FKs `(tenant_id, …) → users (tenant_id, id) ON DELETE SET NULL (col)`, plus name
  snapshots), vessel id + name, application/permit/invoice ids, `summary` (the sentence,
  saved when it happens), `link` (an ADMIN URL), `detail` jsonb. Kept forever. 0083 grants
  the id sequence to `harbor_app` (0005's default privileges cover tables only) and backfills
  history from application events, messages, payments, partial refunds, sales, broadcasts,
  emails and the admin audit log, each row with `recorded_at = occurred_at` so history is not
  in the live window. A full refund shows once (the payment row), and `sale.record` /
  `sale.bill_accounts` audit rows are not backfilled (the `sales` table covers them).
- **Writing (`internal/feed`).** `feed.Record(ctx, q, tid, Event)` writes in the CALLER's
  tenant transaction, so the row commits with the action. **A feed write never blocks or
  rolls back the action it records:** the insert runs inside a SAVEPOINT (`feed.Guard`; the
  `FeedSavepoint` / `FeedRollbackToSavepoint` / `FeedReleaseSavepoint` queries). Any failure
  — an unknown kind, a bad actor kind, an empty summary, a refused insert — rolls back to the
  savepoint, is logged with `slog.Error` (kind + error) and is dropped; `Record` returns nil.
  The site helpers (`recordAppEvent`, `RecordPermit`, `RecordActing`, `recordPayment`, the
  billing, sales, auth, messaging, inventory and profile helpers) run their reads inside
  `feed.Guard` too. Text goes through `strings.ToValidUTF8` (and NUL bytes are removed)
  before the insert, and every sentence helper changes the first RUNE, never the first
  byte (`capitalize`): cutting a multibyte letter ("Élise") once made Postgres refuse the
  row (SQLSTATE 22021) and rolled back the resident's whole apply. `feed.OnDrop(fn)` is
  told about each dropped row; `internal/testutil` sets it so that a dropped row FAILS every
  test that uses a database (a test that drops a row on purpose swaps the hook for that
  step). `feed.MemberAndName` is `MemberHere` + `Name` in one read. A system.stripe_account
  row is written in ONE place, `finance.persistAccount`, which locks the account row
  (`LockStripeAccount`), compares the stored state before and after the update, and records
  only a change — so the settings page refresh and the v2 webhook never both record, and
  never both miss. `invoice.emailed` (`RecordInvoiceEmailed`) is written after the email was
  sent and only logs a failure (no 500, no stopped batch). Block and unblock (`member.deactivated`, `member.reactivated`, sentences "X blocked Y" and "X unblocked Y") write a
  row in each town they change, and only when the status changed (`:execrows`). A `refund.failed` webhook for a payment
  that is still paid writes `refund.failed` once per refund id (`recordRefundFailedOnce`).
  Missing names are filled from the town record (then the identity, then the email); a
  system actor is "System". `feed.Service.RecordNow` opens its own tenant tx and only logs a
  failure; it is for sign-in (`Login` and `/auth/accept`; a sign-in at the root goes to each
  town where the person has an active record, a platform admin with no record writes none;
  Sign-up (`person.signed_up`) writes no row any more: it makes no town record.
  `SetPassword` writes `person.claimed` on a first password, and the web's login call after
  it writes the sign-in) and the global vessel, insurance and document writes, which go to
  the REQUEST's tenant (`api/feed_people.go`).
  **Monitoring access to personal information (201 CMR 17.04(4), #10).** Two kinds let staff
  review access: `document.downloaded` (a harbormaster opened a person's document,
  `recordStaffDownload` in `api/document_handlers.go`; the owner's own download stays exempt)
  and `person.locked_out` (5 wrong passwords locked an account; written only where the person
  has a record. The platform total of the monitoring also counts the platform audit row of each
  lock, see `docs/architecture/auth.md`). Both are best-effort.
  **The actor comes from the request:** the `feedActor` middleware (`api/feed_actor.go`,
  after `auth.LoadIdentity`) puts the signed-in person in the context (`feed.WithActor`);
  `feed.Acting(ctx, q)` / `feed.RecordActing` read it (checked against this municipality) and
  give the system when there is no request actor (a webhook, a worker). So a service needs
  no actor parameter, and a platform super user with no record shows their real name
  with a null actor id. `feed.Actor` marks `staff` only for `role == admin`: a super user with no
  grant in the town is a `resident`. The platform console's routes run `platformFeedActor`
  after `RequireSuperAdmin`: console work that a town's Logbook records (for example the start
  view of the harbor map) is `staff`, with the super user's name and a null actor id. During
  super user impersonation (`feed.WithImpersonator`), non-system rows record the super user id in
  `actor_identity_id`, keep `actor_user_id` null, format the summary as
  `"Superuser on behalf of Customer"`, and save impersonation details in `detail`.
  The admin audit helpers map their action through `feed.AuditKind` and record in the same
  tx, so an audited site makes no second call. Helpers in `subjects.go` (`MemberHere` drops
  an id that has no record here, `Money`, `Excerpt`, `LoadApplication/Permit/Invoice` with
  their admin `Link()`). Application events are written by `applications/feed.go`
  `recordAppEvent`, which writes the event row and its feed row together; invoices by
  `billing/feed.go` from `CreateInvoiceTx` (so every invoice, whatever made it, is in the feed).
- **Reading.** `GET /admin/activity` (`RequireAdmin`; apex 404): `since` + `sinceKey` (the live
  window, ordered by `(recorded_at, id)`, pages of 500, `nextSinceKey` = `"<recorded_at>|<id>"`
  while more rows remain), `before` (paging; with `order=oldest` it continues forward),
  `from`/`to`, `person` (actor, subject, or `person` tag), `vessel`, `mooring` (direct rows,
  `mooring` tags, and tenure-bounded holder rows), `permit`,
  `categories`, `q` (≤ 100, ILIKE with `% _ \` escaped), `minor`, `order`, `limit` (1–200) →
  `ActivityFeed {items, latestRecordedAt, nextBefore?, nextSinceKey?}` where each `ActivityItem`
  also exposes `mooringId` and tagged `subjects`. `latestRecordedAt` is the DATABASE clock at
  the read, so the next live window is right even for a filtered or empty page.
  `GET /admin/activity/counts` → `{counts}` for every category (the chips; categories filter
  ignored). Refusals are `ErrorResponse` with `field`.
  `GET /admin/activity/vessels?person=` → the vessel choices for one person's Logbook (#826):
  the person's own vessels used at this municipality, and each vessel in the person's stories.
- **CSV export (#26).** `POST /admin/activity/export`
  ([`export_logbook.go`](../../backend/internal/api/export_logbook.go)) takes the same filters in
  `filters.criteria` and gives every row that matches. `feed.Export` reads 500 rows at a time. The
  columns hold the note and the place of a staff entry. The Export button is in the title row of the
  Logbook page (`ExportLogbook.tsx`), not on a phone. Every CSV export writes a minor
  `records.exported` row.
- **Live polling.** Rows commit out of id order, so the page polls every 5 s with
  `since = latestRecordedAt − 5 minutes`, pages through `nextSinceKey`, and drops ids it has.
  A transaction longer than 5 minutes can be missed live and shows on reload.
- **One row for each staff entry (migration `0181`).** `activity_feed.log_entry_id` points to the current version of a
  staff entry. An edit, a correction, a new file or a new incident link updates that row
  ([`feed/log_entries.go`](../../backend/internal/feed/log_entries.go)): the row keeps its `id`, and its `recorded_at`
  rises, so the live window sends it again. The audit log still has a row for each action. `ActivityItem.entry` holds the
  full entry: the note, the place, the links, the files and the incidents. `actorName` is the person who wrote the entry
  first. `entry.authorName` is the person who wrote the current version. The text search reads the full note and place.
- **Current entries.** A correction follows the versions back to the same feed row. Before filtering or exporting, the server checks each entry for an earlier version or a tag for a closed account. It refreshes those rows and their tags from the current entries. If the update fails, the read returns an error. The saved correction stays in the Logbook.
- **Web (`/console/activity`, "Logbook", first in Helm Station).** One hook reads the feed for each view:
  `activity/useActivityFeed.ts` (first page, polling, held rows, paging). `activity/feedState.ts` is pure and tested
  (categories, groups, window, URL ↔ filters, ranges, merge, replace, folding, day groups, name linking).
  "● Live" shows while the page polls. New rows wait while the page is scrolled down. A row that changed is replaced in place.
  A live read stops after 15 seconds. If the connection breaks or the read times out, the next poll starts from the last successful read. The live view also checks for changes when the browser comes online.
  A hidden tab stops polling. A past range or oldest first is a paused reading view.
  With a filter, the poll also reads the changes without the filter, because the filtered answer does not name an entry that stopped matching. That
  entry then leaves the page. This second read starts after the page has a staff entry. A ticked entry always has its newest text, also when the
  filter hides it. **Correct**, **Share** and **Add to incident** read the changes again first.
  A change of filters does not move the start of the read without the filter (`allReadRef`), so a change during a paused view is not lost. If the read
  fails, **Share** says that the text can be old and offers **Try again**.
  A correction stays on the version that the person read. If another person saves a newer version, the dialog shows it and saves nothing until the
  person chooses **Correct the newer version**. The person's text stays.
  - **The main page:** `LogbookPage` → `LogbookTimeline`. The entry box (`incidents/LogEntryComposer`) is always at the top.
    `TimelineFilters` has the search, the dates and one row of groups (`ACTIVITY_GROUPS`). Filters stay in the URL.
    An old address with one category, a person or a vessel still works; the page names the filter and can remove it.
    Rows sort by event time. Two or more routine rows in sequence fold into one line. A search or a filter shows each row.
  - **Ticks:** each staff entry has a checkbox. One ticked entry offers Correct, Share and Add to incident. More than one
    offers Share and Add to incident. Ticks stay through a search or a filter (`entryActions.ts`, `EntryDialogs.tsx`).
    Share gives plain text to copy. It sends nothing. The note and the list of links use the plain name of each linked person. If only an email or phone is on file, both show "No name on file".
    Share uses the same `@` links as the staff view. It keeps text outside those links, including contacts that staff type. If a record changes, an old label can stay in the note as plain text. Check the text before you copy it.
  - **Record pages:** `Logbook` is the reusable admin feed with a fixed `person`, `vessel`, `mooring` or `permit` scope and
    `ActivityFilters`. Scope applies to initial reads, counts, polling and paging. The locked picker is hidden.
    With a `person` scope, the vessel picker offers only the vessels linked to that person. It is blank when there are none.
    Embedded filters stay local and do not change the detail URL or page title.
  - `ActivityRow` shows an activity. When the row has an `entry`, it shows `StaffEntry`, the full entry, on every page.
  `ActivityRow`, `VesselHistory`, and `RecordHistory` share `SubjectPills`.
  `SubjectPills` shows authorized links outside the active scope and omits hidden records.
  Resident pages do not render the admin feed. The existing vessel conversation and timeline remain separate.
- **Typed evidence events (issue #229):** [`backend/internal/documents/evidence.go`](../../backend/internal/documents/evidence.go) records four `major` kinds in category `vessels` inside `feed.Guard`: `evidence.added`, `evidence.checked`, `evidence.updated`, and `evidence.replaced`.
  Each row populates the matching subject columns (`subject_user_id`, `vessel_id`, `mooring_id`, `application_id`, `permit_id`).
  `activity_subject_tags` then shows evidence history in Person, Vessel, Mooring, and Permit Logbook views.
  `TestActivityFeedE2E` and `evidence_e2e_test.go` verify all four kinds.
- **Tests:** [`db/migrate_activity_feed_test.go`](../../backend/internal/db/migrate_activity_feed_test.go), [`db/migrate_0136_test.go`](../../backend/internal/db/migrate_0136_test.go), [`db/migrate_0164_test.go`](../../backend/internal/db/migrate_0164_test.go), [`db/migrate_0181_test.go`](../../backend/internal/db/migrate_0181_test.go), [`db/migrate_0182_test.go`](../../backend/internal/db/migrate_0182_test.go), [`feed/*_test.go`](../../backend/internal/feed/feed_test.go) (a bad row is dropped and the action commits), [`feed/mooring_tenure_scope_test.go`](../../backend/internal/feed/mooring_tenure_scope_test.go) (tenure-bounded mooring inheritance and privacy), `api/feed_multibyte_e2e_test.go` ("Élise Dupont" applies),
  `api/activity_entries_e2e_test.go` (one row for each entry, the full note in the search),
  `api/activity_feed_read_e2e_test.go` (filters, paging, out-of-order commit, > 500 burst, mooring tenure inheritance),
  `api/activity_feed_core_e2e_test.go`, `api/activity_feed_e2e_test.go` (the walk-through and
  the coverage test: every kind in `feed.Kinds` must be written by a test or be listed in
  `notCovered` with a reason — today only `system.survey_ingest`, which needs GDAL and a
  GeoTIFF), web `activity/{feedState,LogbookPage}.test.*`, `people/PersonPage.*.test.tsx` and `vessels/VesselPage.*.test.tsx`.

## Subject tags, temporal history, and security (`#163`, `#175`, migrations `0136`, `0164`)

### Subject tags and mooring scope

- **Schema (`0136_threads_and_feed_mooring`):** `moorings` has `UNIQUE (tenant_id, id)`. `activity_feed` adds a nullable `mooring_id` column, a composite foreign key to `moorings (tenant_id, id) ON DELETE SET NULL (mooring_id)`, and a partial index (`idx_activity_feed_mooring` where `mooring_id IS NOT NULL`).
- **Multi-subject tag table (`0164_activity_subject_tags`):** `activity_feed` adds `UNIQUE (tenant_id, id)`. `activity_subject_tags` stores tenant-scoped links with `UNIQUE (activity_id, subject_kind, subject_id)`, a composite foreign key `(tenant_id, activity_id)` to `activity_feed (tenant_id, id) ON DELETE CASCADE`, and forced RLS (`tenant_isolation`). Allowed `subject_kind` values are `person`, `vessel`, `mooring`, `application`, `permit`, and `invoice`. Organization events (`organization.created` in category `people`, `#226`) store `organizationRecordId` and `organizationId` in `detail` and link to `/console/organizations/{id}`. They omit `activity_subject_tags` rows until a later migration adds an `organization` subject kind.
- **Backfill:** Migration `0164` and [`BackfillActivitySubjectTags`](../../backend/queries/activity.sql) copy only provable links from existing `activity_feed` columns (`subject_user_id`, `vessel_id` via `tenant_vessel_usage`, `mooring_id`, `application_id`, `permit_id`, `invoice_id`) and keep existing `activity_feed` IDs and row order intact.
- **Writing subject tags (`#175`):** `feed.Event.Subjects`, `feed.WriteSubjectTags`, and `feed.RecordSubjectTags` validate every explicit tag against the current tenant (`FeedSubjectExists`) and reject cross-tenant or unknown targets (`ErrSubjectNotFound`, `ErrUnknownSubjectKind`, `ErrInvalidSubjectID`). When `feed.Record` or `feed.RecordSubjectTags` fails inside `feed.Guard`, only the savepoint rolls back and the main transaction stays committed.
- **Link provenance:** The server sets every subject link from authoritative records inside the action's transaction ([`FeedApplication`](../../backend/queries/activity.sql), [`FeedPermit`](../../backend/queries/activity.sql), [`FeedMooring`](../../backend/queries/activity.sql), [`FeedInvoice`](../../backend/queries/activity.sql)).
- **Client tags versus inherited links:** Write paths never accept raw client subject tags. Inherited links (such as a permit's `vessel_id` and `mooring_id`) copy onto the row at write time, so later edits do not erase history.
- **Duplicate prevention:** `activity_subject_tags` enforces `UNIQUE (activity_id, subject_kind, subject_id)` and deduplicates tags on write (`ON CONFLICT DO NOTHING`), so one `activity_feed` row links to multiple subjects without duplicating the event row.
- **Read filters (`#194`, `#244`):** `Filter.Person` matches `actor_user_id`, `subject_user_id`, or `person` tags in `activity_subject_tags`. `Filter.Vessel` and `Filter.Permit` match direct foreign keys (`vessel_id`, `permit_id`) and `activity_subject_tags` without returning duplicate rows. `Service.List` batch-loads `Page.Subjects` (`ListSubjectTagsByIDs`) inside the same `WithTenantTx` read. `ActivityItem` exposes `mooringId` and `subjects` (`kind`, `id`, `link`).
- **Mooring inheritance (`#244`):** `Filter.Mooring` always includes direct `mooring_id` rows and explicit `mooring` tags for any date, including unoccupied gaps. Inherited holder rows join to `mooring_tenure_history` on inclusive `occurred_at` bounds: from `COALESCE(started_at, recorded_at)` to `COALESCE(ended_at, ended_recorded_at)`. Active tenures (`ended_recorded_at IS NULL`) stay open at the end. When `started_at` is `NULL`, the query uses `recorded_at` and never invents an earlier start date.
- **Inherited privacy and scope guards:** Inherited mooring reads exclude `messages`, `setup`, and `system` rows. They also exclude rows for personal staff preferences (`person.navigation_updated`, `person.table_preferences_updated`, `person.table_preferences_reset`). For `email` rows, inherited reads exclude conversation notifications (`person_message`, `vessel_message`, `hm_message`, `info_requested`, `mooring_message`). Inherited reads also exclude rows linked to another mooring, permit, application, or vessel.
- **Query parity:** [`ListActivityNewest`](../../backend/queries/activity.sql), [`ListActivityOldest`](../../backend/queries/activity.sql), [`ListActivitySince`](../../backend/queries/activity.sql), and [`CountActivityByCategory`](../../backend/queries/activity.sql) share the same `EXISTS` predicate and return no duplicate rows. Live polling keeps the `(recorded_at, id)` cursor, so backdated in-tenure rows still arrive live.

### Temporal history and date boundaries

- **Inclusive boundaries:** Date filters apply `occurred_at >= from` and `occurred_at <= to`. Both endpoints are inclusive.
- **Event time versus recorded time:** `occurred_at` records when the event happened in the harbor. `recorded_at` (`clock_timestamp()`) records when the database inserted the row.
- **Query clocks:** History views and `from`/`to` filters use `occurred_at`. The live polling window (`since` and `sinceKey`) uses `(recorded_at, id)`.
- **Unknown dates:** Events without a supplied `occurred_at` default to `now()`. Backfills keep source timestamps or `recorded_at` and never invent an earlier event date.
- **Backdated inspections:** A backdated inspection sets `occurred_at` to the inspection date and leaves `recorded_at` at `clock_timestamp()`. Date filters place the row on the inspection date, and live polling still receives it.
- **Removed vessels:** Removing a vessel sets `vessels.removed_at` and leaves all `activity_feed` rows (`vessel_id` and `vessel_name`) visible to town staff.
- **Mooring handoffs:** When a mooring moves from Holder A to Holder B, direct physical rows (`mooring_id`) remain visible to town staff. Each holder's inherited Logbook events appear only during that holder's tenure dates. Handoffs never expose private conversations from `person_threads`, `vessel_threads`, `application_messages`, or other moorings.

### Staff-only security

- **Admin restriction:** All `activity_feed` reads, counts, `before` paging, `since` live polling, and CSV exports require `RequireAdmin` (`401` signed out, `403` non-admin, `404` on the apex).
- **Tenant isolation:** Every query runs inside [`db.Store.WithTenantTx`](../../backend/internal/db/db.go) with forced row-level security (`tenant_isolation`).
- **Resident boundary:** Resident pages never query or display `activity_feed` rows.

## Staff harbor log entries, incidents, and cross-municipality shares (`#63`, migration `0175`)

Staff record daily harbor patrols, assists, enforcement actions, and photo-only observations in the Logbook without opening an incident.

- **Log entries (`log_entries`, `log_entry_subjects`):** Staff create entries from the Logbook or from a Customer, vessel, mooring, or permit page. Author, recorded time, and active record fill automatically. The types are patrol, assist, enforcement, maintenance and customer. An entry with no type is an `observation`, and the pages show no type for it. Staff can adjust event time (`occurred_at`), location text or coordinates, and linked records. Recording a correction inserts a new entry pointing to the original via `corrects_entry_id` and marks the original superseded (`superseded_at`, `superseded_by_id`). The new entry takes over the incident links and the files, and it keeps the map point when the request sends no coordinates. Each file keeps its id, so selected files, custody records and filed versions still point to it. The original address of a file still opens it. A file can have any type and can be 100 MB (`attachments.MaxFileBytes`). One entry can hold 10 files when staff create it. Staff can choose files or drop them on the entry box and on the edit dialog (`web/src/ui/useFileDrop.ts`). A dashed drop area always shows in the entry box, and it lights up while files are over the page (`web/src/incidents/ChosenFiles.tsx`). Before the upload, staff can draw on a JPEG, PNG or WebP photo with `web/src/feedback/ImageAnnotator.tsx`, the same tool as the feedback form. The original then uploads with a second file, `<name> (marked).png`, so the drawing never replaces the evidence. The marked copy counts in the 10 files. The server streams each file and never holds it in memory, except an image of at most 20 MB that it decodes to make a small picture. Only that image is a `photo`. Every other file is a `document`. JPEG, PNG and WebP open in the browser. Every other type downloads, and HTML, SVG and unknown types are sent as `application/octet-stream`, so an uploaded page never runs. A replaced entry accepts no edit, file or correction (409), and linking one to an incident links its current version. In a note, staff can type `@` and a name to link a person or a vessel (`web/src/ui/MentionTextarea.tsx`, `web/src/lib/mentions.ts`). The note keeps the plain name, such as `@Sea Breeze`, and the link is an ordinary subject, so search, copies and reports need no change. The page finds the name in the note and shows it as a link. Two records never look the same: `internal/recordname` adds the first known number (state registration, USCG documentation, hull ID, manufacturer serial), or else the owner, to a vessel name that another vessel here has, and the email or the phone to a shared name of a person. The search and each subject give that name as `label`, and a subject also gives the plain `name`. After a person or vessel gets a new name, the old name in the note stays plain and the link shows below the note. Linking a Customer never sends an email or exposes the row in the Customer account.
- **`@` names in other staff texts (`record_mentions`, migration `0184`):** Staff can link a person or a vessel in each long
  text that only staff read: the incident narrative, the custody notes, the notes of a mooring inspection (one or many),
  a position check and a PATON check, and the long text fields that a municipality adds to its moorings.
  - `web/src/ui/StaffTextarea.tsx` is the text box and `web/src/ui/MentionText.tsx` shows the saved text. Use both for a new staff text. No other change is necessary.
  - The text keeps the plain name. `POST /admin/record-mentions` keeps which record a name means in the municipality,
    and `POST /admin/record-mentions/find` finds the names in a text. The name stays after the record gets a new name.
    When one name means two records, the page shows no link.
  - Do not use them where a customer, another municipality or the public reads the text: messages, broadcasts, invoice and
    sale notes, special conditions, photo captions, share notes, public descriptions and the tracker. A name there can give away who is a customer.
  - The action also shows in the Logbook of each person and vessel that its text names, and its sentence ends with
    "(mentions Sea Breeze MS1234)". A write site gives the text in `feed.Event.Texts`, and `feed.Record` finds the names
    with `recordname.InTexts` and adds the subjects. An edit of an incident adds only the names that the narrative did not
    have before. It writes a row for them also inside a run of edits. The long fields of a mooring do not do this.
  - A filed report shows the links on the page, but a shared report shows plain names. The recipient's copy also leaves out the email or
    the phone that a label adds to the name of a person (`showPlainNames` in `internal/incidents/shared_names.go`). A person with no name shows as
    "No name on file". A phone or an email that staff enter for a person involved stays. In a text, only a contact directly after an `@` name goes out.
    Issue [#890](https://github.com/Town-of-Provincetown/pierkeeper/issues/890) holds the open decision about names in the texts of a filed report.
- **The place on Chart (`web/src/nav/chartPick.tsx`):** The **Place** box of an entry has a pin icon (`web/src/incidents/PlaceInput.tsx`). It moves the
  focus to Chart. The person moves Chart, clicks or drags a pin, then **Use this place**. The Console stays as it is. Only Full covers Chart, so from Full the
  Console moves to Left side with the form in view, and goes back to Full after the choice. On a phone it moves to Half down, because Left side
  leaves no room. **Log it** during the choice takes the place of the pin. The point goes to `locationLat` and `locationLng`,
  and the text stays the person's own. A click on a mooring takes the point of the mooring, and its name when the box is empty. Escape and a move
  to another page cancel the choice. After a choice, Chart stays at the place. A saved entry with a point shows a pin icon beside its place, and a click shows the point on Chart.
  Another form can use `useChartPick()` in the same way.
- **The `@` list:** The first focus of a text box reads every person and vessel of the municipality one time
  (`GET /admin/record-mentions`, `web/src/ui/useLinkableRecords.ts`), so a key sends no request. A new focus or a new `@` reads
  the list again after 5 seconds, and the old list stays until then. `web/src/lib/bestMatch.ts` ranks the names in the browser: people and vessels
  together, best match first. It looks at the name, the numbers, the owner, the email and the phone. It accepts words in any
  order, missing spaces and accents, and one or two typing errors in a word of the name with four letters or more. A number must be correct.
- **Evidence files (`attachments`):** Photo uploads (`image/jpeg`, `image/png`, `image/webp`) generate thumbnails. Document uploads allow `application/pdf`, `text/plain`, and `text/csv`. Server byte inspection rejects HTML, SVG, and spoofed headers. Each file stores collector identity, collection time, location, and optional tag metadata.
- **Incidents (`incidents`, `incident_entries`):** Admins combine one or more log entries from multiple staff members into an incident numbered `INC-YYYY-NNN` using per-year `incident_counters`. An incident is `draft` until a report is filed, then `filed` (migration `0180`). No request can set the status. Incident timelines sort linked observations chronologically by event time (`occurred_at ASC`). Unlinking an entry from an incident keeps the original observation in the Logbook. The narrative holds the full account. Migration `0182` removed the findings, actions taken, outcome and follow-up fields from incidents and filed reports. The incident page shows the narrative first, then the associated entries. People come from a PierKeeper record (`userId`) or from a typed name. The responsible person must be an admin of the town. The vessels on the page come from the links of the entries.
- **Incident list (`/console/incidents`, `IncidentsPage.tsx`):** A List Page (`IndexPage`) with the tabs All, Draft and Filed, and a **List** and **Kanban** switch (`?mode=kanban`). The server does the search and the type filter and returns at most 200 incidents. The page says so when it reaches that number. `localDirectory` does the status, the counts, the sort and the pages. `?tab=shared` shows the reports from other Authorities in the same kind of list.
- **Chain of custody (`evidence_custody_transfers`):** Admins log custodian handoffs for physical items or attached files, recording source custodian, receiving custodian, transfer time, location, and notes.
- **Immutable filed reports (`incident_reports`):** The server locks the current versions of the linked entries until filing ends. It uses the same entries for the timeline and the evidence. Filing a report freezes a JSON snapshot of incident facts, involved people, chronological timeline, selected evidence, custody transfers, author, and filing time. Database trigger `reject_incident_report_update()` blocks `UPDATE` mutations on filed rows. Later edits or supplemental filings (`version_number >= 2`, `report_kind = 'supplemental'`) leave earlier filed versions unchanged.
- **Cross-municipality shares (`incident_report_shares`):** Any Admin of the originating Authority approves or revokes sharing one filed report version and a chosen subset of its evidence with another Authority. Recipient Admins read approved versions exclusively through `SECURITY DEFINER` SQL functions (`list_shared_incident_reports_for_recipient`, `get_shared_incident_report_for_recipient`, `get_shared_incident_attachment_for_recipient`). Recipients see only the approved report version and selected attachments, never originating internal links, source Logbook entries, unselected files, or later versions. Revocation ends access immediately.
- **Feed and audit integration:** Staff entries use category `harbor`. Incident rows use category `incidents` (migration `0181`). Each save of an incident writes an audit row, but one `incident.updated` feed row covers a run of edits: the same person, the same incident, no pause of 30 minutes, and no report filed in between (`IncidentEditRunOpen`). The first edit writes the row, so the live window needs no change. Creation of an entry, incident actions, custody transfers, report filings, share approvals, and share revocations record rows in both `admin_audit_log` and `activity_feed`. An edit, a correction or a file on an entry writes an audit row and updates the row of the entry. Recipient downloads of shared evidence record `incident.shared_evidence_downloaded` in the recipient Authority's audit log and feed (`201 CMR 17.04(4)`).
- **Person invitations (`#169`):** `POST /admin/users/{id}/invite` writes `member.invited` (`major`, category `people`, summary `"<Actor> sent an invitation to <Person>"`) through `auditMember` and `feed.Guard`. [`backend/internal/api/activity_feed_e2e_test.go`](../../backend/internal/api/activity_feed_e2e_test.go) covers this kind.
