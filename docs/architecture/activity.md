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
  view of the harbor map) is `staff`, with the super user's name and a null actor id.
  The admin audit helpers map their action through `feed.AuditKind` and record in the same
  tx, so an audited site makes no second call. Helpers in `subjects.go` (`MemberHere` drops
  an id that has no record here, `Money`, `Excerpt`, `LoadApplication/Permit/Invoice` with
  their admin `Link()`). Application events are written by `applications/feed.go`
  `recordAppEvent`, which writes the event row and its feed row together; invoices by
  `billing/feed.go` from `CreateInvoiceTx` (so every invoice, whatever made it, is in the feed).
- **Reading.** `GET /admin/activity` (`RequireAdmin`; apex 404): `since` + `sinceKey` (the live
  window, ordered by `(recorded_at, id)`, pages of 500, `nextSinceKey` = `"<recorded_at>|<id>"`
  while more rows remain), `before` (paging; with `order=oldest` it continues forward),
  `from`/`to`, `person` (actor OR subject), `vessel`, `categories`, `q` (≤ 100, ILIKE with
  `% _ \` escaped), `minor`, `order`, `limit` (1–200) → `ActivityFeed {items,
  latestRecordedAt, nextBefore?, nextSinceKey?}`. `latestRecordedAt` is the DATABASE clock at
  the read, so the next live window is right even for a filtered or empty page.
  `GET /admin/activity/counts` → `{counts}` for every category (the chips; categories filter
  ignored). Refusals are `ErrorResponse` with `field`.
- **Live polling.** Rows commit out of id order, so the page polls every 5 s with
  `since = latestRecordedAt − 5 minutes`, pages through `nextSinceKey`, and drops ids it has.
  A transaction longer than 5 minutes can be missed live and shows on reload.
- **Web (`/admin/activity`, "Logbook", first in Helm Station).** `activity/feedState.ts`
  (pure, tested: categories, window, URL ↔ filters, ranges, merge, day groups, name linking),
  `ActivityFilters`, `ActivityRow`, `Logbook`, `LogbookPage`. "● Live" while polling; scrolled down →
  new rows wait ("Paused — N new · Show"); a hidden tab stops polling; a past range or oldest
  first is a paused reading view. Range All (default) · Today · Yesterday · Last 7 days ·
  Custom; category chips with counts; person (`CustomerSearch`); vessel (picker + click a
  vessel name in a row); text search; Hide minor; newest/oldest; Load older. All activity rows use the same text size. Minor rows use a slightly lighter text color.
  The main page keeps filters in the URL. `Logbook` is the reusable admin feed.
  Admin vessel and user details embed it with a fixed `vessel` or `person` scope.
  Scope applies to initial reads, counts, polling and paging. The locked picker is hidden.
  Embedded filters stay local and do not change the detail URL or page title.
  Resident pages do not render the admin feed. The existing vessel conversation and timeline remain separate.
- **Tests:** `db/migrate_activity_feed_test.go`, `feed/*_test.go` (a bad row is dropped and the action commits), `api/feed_multibyte_e2e_test.go` ("Élise Dupont" applies),
  `api/activity_feed_read_e2e_test.go` (filters, paging, out-of-order commit, > 500 burst),
  `api/activity_feed_core_e2e_test.go`, `api/activity_feed_e2e_test.go` (the walk-through and
  the coverage test: every kind in `feed.Kinds` must be written by a test or be listed in
  `notCovered` with a reason — today only `system.survey_ingest`, which needs GDAL and a
  GeoTIFF), web `activity/{feedState,LogbookPage}.test.*`, `people/PersonPage.*.test.tsx` and `vessels/VesselPage.*.test.tsx`.
