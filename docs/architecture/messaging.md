# Messages, vessel conversations and the inbox

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Messages to customers (built; migration 0078, `internal/messaging`, `web/src/messages/`)

The harbormaster sends ONE message to a group of customers — a storm warning to every boat
owner, a reminder to everyone who owes money, a note to one person — by **email**, **in the
app**, and (later) **text**. Gated by the `messages.send` permission (above).

- **Audience** (`messaging.Audience`, OpenAPI `Audience`): `everyone`, OR filters where
  **every filter that is set must match**: `permitTypeIds` (none = any type), `holderStatuses`
  (holds a permit: active/expired/revoked), `applicantStatuses` (has an application in a
  status; with holderStatuses, either matches), `owesMoney` (an `owed` charge), `hasVessel`
  (a boat on an application, or a mooring permit), `roles`. **`userIds` are always added**
  (people picked by hand). A permit type with no status means holders of an ACTIVE permit;
  an audience with nothing chosen is refused (400, `field: audience`). One SQL query
  resolves it (`ResolveAudience`, the town records of active identities only).
  `Audience.Summary` says it in words ("Holders of an active Mooring permit · who owe
  money · plus 2 people picked by hand"), stored on the message.
- **Endpoints** (all `RequirePermission(messages.send)`): `GET /admin/messages/channels`
  (each channel + `available`), `POST /admin/messages/preview {audience}` → count, how many
  have a phone, the first 25 people, the summary; `POST /admin/messages {subject, body,
  channels, audience}` → **202** + the queued `Broadcast`; `GET /admin/messages` (newest
  first, with delivery counts); `GET /admin/messages/{id}` (each recipient's delivery per
  channel, with the email's delivered/opened/bounced from the tracking tables). Refusals are
  `ErrorResponse` with `field` (subject/body/channels/audience). Limits: subject 200, body
  10,000, a text 640 (subject + body).
- **Tables (0078, RLS forced):** `broadcasts` (sender, subject, body, channels, the
  audience JSON + summary, count) · `broadcast_recipients` (who, with email/name/phone as
  sent, and `read_at` for in-app) · `broadcast_deliveries` (one per recipient per channel:
  `pending → sending → sent | failed`, or `skipped` with the reason — no phone, no email;
  `email_message_id` links the tracked email).
- **Sending is in the background.** `Send` writes everything in one tenant tx (in-app is
  `sent` at once — recording it IS the delivery) and pokes the worker. **`messaging.Worker`**
  (started in `cmd/server/main.go`) claims pending deliveries in batches with `FOR UPDATE
  SKIP LOCKED` (`ClaimPendingDeliveries`) and sends them one at a time; at start it resets
  `sending` rows to `pending` (a stopped server can resend one message — a duplicate storm
  warning beats a missing one), then drains on a poke or a 30 s tick. Email goes through the
  normal `Mailer` (so `EMAIL_ALLOWLIST` bounds staging), tracked, recorded in
  `email_messages` as kind `broadcast`; the body is plain text split on blank lines
  (`messaging.Paragraphs`), with a "Read it in your account" button when it was also sent in
  the app. Tests do not run the worker: they call `DeliverPending`.
- **Adding texting:** implement `messaging.SMSSender` (`Send(ctx, to, body)`) for a
  provider and call `SetSMSSender` in `main.go`. The channel then reports `available`, the
  composer enables it, recipients with no profile `phone` are `skipped`, and the 640-
  character limit applies. Nothing else changes. Note: bulk email may need a Postmark
  broadcast stream and an unsubscribe line if it is used for non-urgent news.
- **Resident side:** an unread in-app message is an **`announcement`** bell item
  (`ActionItemsForHolder`, → `/account/messages/{id}`). `GET /me/messages` (their in-app
  messages, newest first) and `POST /me/messages/{id}/read` (only a message sent to them,
  else 404). Pages: **`/account/messages`** ("Messages", in the account menu) and
  **`/account/messages/:id`**, which marks it read and updates the bell.
- **Web (admin):** `/admin/messages` (list), **`/admin/messages/new`** (compose: 1 Who —
  `AudienceBuilder`, with a live count from the preview; 2 How — channels, text shown as "Not
  set up yet"; 3 What — subject + message; then "Send to N people" asks once more in words,
  because a message cannot be taken back), `/admin/messages/:id` (the record; it reads again
  every 3 s while deliveries are pending). The admin person page (`web/src/people/PersonPage.tsx`)
  embeds `PersonComposer` over `MessageComposer` and sends through `POST /admin/messages`.
- **Tests:** `api/messaging_e2e_test.go` (gating + grant rules + audit, every filter, AND
  combination, by hand, sms refused, send → deliver → tracked email, the bell, read, 404 for
  another person), `messaging/audience_test.go`, `db/migrate_broadcasts_test.go`, web
  `messages/Messages.test.tsx` + `messageText.test.ts`.

### Selected-record directory audiences (`#179`, [`resolve.go`](../../backend/internal/messaging/resolve.go), [`messages_audience.sql`](../../backend/queries/messages_audience.sql))

Staff can preview and send a broadcast to people resolved from selected rows in any of the seven admin directories.

- **Audience input (`Audience.recordKind`, `Audience.selectedIds`):** `recordKind` accepts `people`, `permits`, `waitlists`, `inventory`, `vessels`, `moorings`, and `areas`. `Audience.Normalize` validates the kind, rejects empty or nil UUIDs, deduplicates IDs, and limits one batch to `2000` records. The server rejects any payload that mixes `recordKind` or `selectedIds` with `everyone`, filters, or `userIds` (`400`, `field: audience`).
- **Directory resolution inside `WithTenantTx`:** Both `PreviewMessageAudience` and `SendBroadcast` call `resolveAudienceTx` inside `WithTenantTx` with forced row-level security.
  - `people`: Resolves town `users.id` rows in the current municipality.
  - `permits`: Matches both `permits.id` and `permit_applications.id`. For an application row, the server selects the latest permit holder or falls back to `permit_applications.user_id`.
  - `waitlists`: Matches `permit_applications.id` where `status` is `waitlisted` or `offered`. Other statuses in the municipality count as `blocked`.
  - `inventory`: Matches non-removed `inventory_nodes` rows where `kind = 'unit'`. The server resolves all active permits on each unit to support shared capacity.
  - `vessels`: Joins global `vessels` strictly through `tenant_vessel_usage UNION permit_vessels`. Removed vessels count as `blocked`. Unknown owners count as `unknownHolder`. Owners without a town record count as `unavailable`.
  - `moorings`: Matches `moorings.id` and marks removed moorings as `blocked`. Active moorings union active `mooring_tenure_history` rows, active `permits`, and legacy `moorings.owner_user_id` (only when `status = 'assigned'` and no tenure or permit history exists).
  - `areas`: Matches `mooring_fields` and `restricted_areas` and marks archived areas as `blocked`. Active areas use PostGIS (`ST_Covers` and `ST_Intersects` with `ST_MakeValid`) across four spatial paths: non-removed moorings, non-removed inventory units (including `shares_location` ancestors), active `permit_types.area_geom` (`spatial_mode = 'area'`), and active permits without a mooring whose `proposed_point` or `requested_point` lies inside the area. The server also resolves linked active vessels inside `tenant_vessel_usage UNION permit_vessels`. Unknown-owner vessels without related users and empty active areas count in `unknownHolder`.
- **Related people hook (`RelatedPeopleResolver`):** `messaging.Service.SetRelatedPeopleResolver` plugs in dated `Manager` and `Associate` relationships (`#206`) for selected `vessels`, selected `moorings`, and spatially matched active moorings and vessels in `areas` before unknown-holder checks and deduplication.
- **Unclaimed contacts (email only):** Active identities with no password (`password_hash IS NULL`) and a primary email can receive email only. `initialStatus` marks `in_app` and `sms` deliveries as `skipped` (`"Account not claimed yet"`). `BroadcastEmail` omits the account link button when `in_app` is not `sent`, and resident inbox and bell queries require `broadcast_deliveries.status = 'sent'`. Selected-record resolution excludes unclaimed contacts with no email into `exclusions.missingContact`, and refuses `SendBroadcast` (`400`, `field: channels`) when every chosen channel skips every recipient.
- **Exclusions and privacy (`AudienceExclusions`):** `AudiencePreview` returns `withEmail`, `withInApp`, `emailOnlyCount`, `selectedCount`, `exclusions` (`unknownHolder`, `blocked`, `missingContact`, `unavailable`, `total`), the normalized `audience`, and `resolvedFingerprint`. Foreign-town IDs and nonexistent IDs both increment `unavailable` with no cross-town disclosure.
- **Send-time revalidation (`expectedFingerprint`):** `SendBroadcast` resolves the complete audience and never truncates to the 25-row preview sample. When `expectedFingerprint` does not match the current `resolvedFingerprint`, `SendBroadcast` returns `409 Conflict` (`field: audience`) and writes no broadcast rows.
- **Tests:** [`messaging/audience_test.go`](../../backend/internal/messaging/audience_test.go), [`api/messaging_selected_e2e_test.go`](../../backend/internal/api/messaging_selected_e2e_test.go).

## Vessel conversations, the inbox and the vessel timeline (built; migration 0086, `internal/vessels/{chat,timeline}.go`, `internal/inbox`)

The harbormaster photographs a boat, writes a note or a question, and sends it to the owner.
The owner gets it by email with the photos inline, under the bell and in ONE inbox, and
replies with text and photos. Each vessel has ONE timeline that both sides see.

- **Tables (0086, tenant-scoped, RLS forced, uuid ids):** `vessel_threads` (one per vessel per
  municipality, `UNIQUE (tenant_id, vessel_id)`; the town record of the owner; `awaiting_owner`,
  `last_message_at`), `vessel_messages` (`author_role` staff|owner|system, author + name
  snapshot, `body` ≤ 5000, `asks_reply`), `vessel_message_photos` (→ the GLOBAL
  `vessel_photos` ON DELETE CASCADE: a deleted photo leaves the message) and
  `vessel_message_reads` (per person, like `application_message_reads`). Children use
  composite FKs on `(tenant_id, …)`; `ON DELETE SET NULL (author_user_id)` names its column.
- **Sending (`vessels.Service`).** `SendFromStaff` (one tenant tx): the usage-link, the
  removed vessel (409 "The owner removed this vessel."), the town record of the owner (created in the same transaction when the owner has none; a blocked record → 409
  "The owner of this vessel is blocked in this town."), each photo must be this municipality's
  harbormaster photo of THIS vessel (400 `field: photoIds`; ≤ 50 combined with `photoDraftIds`) and becomes shared, the
  message + links, `awaiting_owner = asksReply`, read for a sender with a town record, audit
  `vessel.message.send` `{vesselId, vesselName, photoIds, asksReply}`, feed
  `vessel.message_from_staff`. Empty body and no photos → 400 `field: body`.
  `ReplyFromOwner`: the owner (`Get`: 403 / removed 404), the usage-link (404), the town record
  (created when missing; a blocked record → 409); the owner's own photos only; clears `awaiting_owner`; feed
  `vessel.message_from_owner`. The web uploads the photos FIRST through the existing
  multipart routes (the admin composer sends `shared=false` explicitly) and then sends the ids.
- **Emails, after the commit, OFF the request (best-effort, logged).** `goChat` runs them in a
  goroutine with `context.WithoutCancel(ctx)`; at most 2 image resizes run at once
  (`emailResizeSem`); tests wait with `vessels.Service.WaitChatEmails()` (the e2e capture
  mailer calls it before reading mail). Each upload also stores a 1200 px email rendition
  (`vessel-photos/<vesselId>/<photoId>.email.jpg`, best-effort; deleted with the photo); an
  older photo without one is resized from the original under the semaphore. The email reads
  each photo again at send time (`GetVesselPhotoForEmail`: owner or still shared), so a photo
  unshared in between is not sent. `vessels.ChatNotifier` is set with
  `SetChatNotifier(applications.Service)` in `main.go` and the e2e env.
  `applications.SendVesselMessageEmail` (kind `vessel_message`, tracked, recorded with the
  owner): "{Town} harbormaster: a message about {Vessel}" / "… asked about {Vessel}" / "…
  shared photos of {Vessel}"; up to 5 photos INLINE (the email renditions, CID `p1…p5`), "There are N more photos on your vessel page.";
  button "View and reply" → `/account/vessels/{id}` (an owner with no password gets "Set your
  password and reply", a claim link, untracked but recorded). `NotifyAdminsVesselReply`:
  "{Owner} replied about {Vessel}" → `/admin/vessels/{id}` through `emailActiveAdmins`.
  The email includes the full message text without truncation, the owner's email and phone when
  present, and the vessel facts. Application admin notices (`notifyAdmins`, `notifyAdminsReplied`,
  `notifyAdminsApplicantMessage`) also render through `email.Render` and include the full message
  text, applicant contact details, vessel facts, permit details, and non-sensitive submitted
  answers, with a direct link to `/admin/permits/{applicationId}`.
  **Inline images are general:** `auth.Email.Inline []InlineImage{ContentID, Name,
  ContentType, Data}` (Postmark `Attachments` with `ContentID: "cid:<id>"`, ≤ 10 MB in total;
  LogMailer logs them; AllowlistMailer keeps them), `email.Message.Images []email.Image`
  rendered as `src="cid:{{.ContentID}}"` (the `cid:` is literal in the template, or
  html/template would replace the URL), and `applications.sendMessageInline`.
- **Bells.** Resident `vessel_message`: an unread staff/system message, or an
  `awaiting_owner` thread (it stays after it is read, until the owner replies): "The
  harbormaster asked about Sea Breeze (1 photo)" / "New message about Sea Breeze" →
  `/account/vessels/{id}`. Admin `vessel_message`: an unread owner message → `/admin/vessels/{id}`.
- **Routes.** Owner: `GET/POST /vessels/{id}/messages`, `POST /vessels/{id}/messages/read`,
  `GET /vessels/{id}/timeline`. Admin: the same under `/admin/vessels/{id}` (`asksReply` on the
  POST). `VesselThread` carries `canSend` + `cannotSendReason`. Message photos are only the
  ones the viewer may see; the web builds their URLs with `photoUrl.ts`.
- **The timeline** (`Timeline`, pure `timelineVisibleTo`): messages with their photos, photos
  added outside a message (admin: private ones too, `sharedWithOwner: false`), and the
  vessel's applications and permits here (applied, granted, renewed, revoked and later application states, including withdrawal;
  expired from `permits.status`, dated at `period_end`; a permit reaches a vessel only through
  its application), each linked to the VIEWER's own record URL.
- **The inbox (`internal/inbox`, a read model, no table).** `GET /me/inbox` (the inbox of the person:
  application threads, vessel threads and in-app announcements at this municipality; a
  removed vessel's thread is left out) and `GET /admin/inbox` (every application and vessel
  thread; announcements stay under Sent to groups), filters `kind`, `vessel`, `application` /
  `person`, `unread`, `q`, paging `before` (an opaque cursor); sorted unread first, then the
  newest. `Conversation {kind, id, title, lastAt, lastSnippet, lastFromRole, lastFromName,
  unread, needsReply, link, vesselId?, …, counterpart…}`; `needsReply` = `awaiting_applicant` /
  `awaiting_owner` for the resident, an unread resident message for the admin. Unread is per
  person; a platform super-admin with no town record has none. `GET /me/inbox/count` and
  `GET /admin/inbox/count` → `{unread, capped}` for the menu badges (dedicated count queries,
  capped at 1000: `capped` true → the badge shows "999+", `CountBadge`). The `before` cursor
  can repeat or skip a conversation that changes between pages; reading again from the first
  page fixes it.
- **The owner never sees a staff email address:** `feed.PublicStaffName` shows "The
  harbormaster" for an empty name or one with "@" in the owner's thread, inbox and emails, and
  owner reads omit `authorUserId` on staff and system messages. A message with no body and no
  photo the viewer may see is hidden. The owner's timeline shows only this municipality's
  harbormaster photos (and the owner's own).
- **Sharing several photos at once:**
  - `POST /admin/vessels/{id}/photos/batch` (hand-mounted multipart, NOT in the spec: repeated `file` parts, 1–10; one `caption`; `shared`, default true) adds up to 10 files in one request.
  - `POST /admin/vessels/{id}/photos/commit` (`CommitAdminVesselPhotoDrafts`, JSON: `photoDraftIds` 1–50, `caption`, `sharedWithOwner`, default true) promotes up to 50 staged gallery drafts (`PUT /admin/vessels/{id}/photo-drafts/{draftId}?purpose=gallery`) in one transaction.
  - Both paths return `201 {photos}` and run in one tenant transaction. Both write one audit row, one feed row, and (when shared) one system entry (`"The harbormaster shared N photos."`) and at most one owner email.
  - The owner email displays up to 5 inline photos (`MaxInlinePhotos = 5`) and states how many more photos appear on the vessel page.
  - In `VesselPhotos.tsx`, staff upload 2–10 files with `uploadAdminVesselPhotos`. Staff upload 11–50 files through bounded concurrent drafts (`CONCURRENCY = 2`) and one `commitAdminVesselPhotoDrafts` call so server memory stays bounded per request. A single file uses `uploadVesselPhoto`.
- **Web.** The vessel page has one **Logbook**, with the shared composer above its history.
  `VesselTimelineEntry` supplies message/photo/lifecycle rows; `VesselHistory` combines them with authorized activity.
  Photo thumbnails open the shared viewer. System entries stay muted; links use the viewer's own area.
  The composer adapter (`VesselComposer.tsx`, a plain block, not a `<form>`): admin — text, "Add
  photos to the message" (drop or choose; files stay local until Send). Send first uploads with `shared=false`,
  then posts the message. Remove discards a queued file, or removes an uploaded attachment while leaving it private.
  Failed upload/send attempts retain text, selections and saved photo IDs; retries skip saved files.
  "Ask the owner to reply", "Send to {owner}", replaced with
  `cannotSendReason`; personal — text, photos, "Send reply". Opening the page marks the thread
  read and sends `actionItemsChanged()`. **Resident inbox** `/account/messages`
  (`messages/Inbox.tsx`, `useConversations`, `ConversationRow`/`ConversationList`): chips All ·
  Permits · Vessels · Announcements, search, Unread only, vessel and permit selects, rows with
  the unread dot, who wrote last, the snippet and "Needs your reply", Load more; an
  announcement still opens `/account/messages/:id`. **Admin** `/admin/messages`
  (`AdminMessages.tsx`) has tabs **Conversations** and **Sent to groups** (`?tab=groups`, only
  with `messages.send`); the route is `RequireAdmin`, `/new` and `/:id` keep the permission.
  Both "Messages" menu items show the unread count (`nav/useInboxCount.ts`). Tests:
  `vessels/VesselConversation.test.tsx`, `messages/{Inbox,Messages}.test.tsx`,
  `vessels/VesselPage.admin.test.tsx` (the batch upload), `nav/AppLayout.test.tsx` (badges,
  999+).
- **Tests:** `db/migrate_vessel_conversations_test.go`, `vessels/{chat,timeline}_test.go`,
  `inbox/inbox_test.go`, `applications/vessel_email_test.go`,
  `api/vessel_conversations_e2e_test.go` (the whole walk-through incl. the inline CID email,
  privacy on both sides, a second municipality), `api/inbox_e2e_test.go`,
  `api/vessel_photos_e2e_test.go` (the system entry + its email, no announcement).

## Direct person threads, mooring threads, and recipient rules (`#163`, migration `0136`)

### Thread tables (migration `0136`, [`threads.sql`](../../backend/queries/threads.sql), [`threads.go`](../../backend/internal/messaging/threads.go))

- **Person threads (`person_threads`, `person_messages`, `person_message_reads`):** Tenant-scoped with forced row-level security (`tenant_isolation`). Each row stores one thread per `(tenant_id, user_id)` with composite foreign keys to `users (tenant_id, id)`. `person_messages` records `author_role` (`staff`, `person`, `system`), `author_user_id`, `author_identity_id`, `author_name`, `body` (`<= 5000` characters), `asks_reply`, and email delivery columns.
- **Mooring threads (`mooring_threads`, `mooring_messages`, `mooring_message_reads`):** Tenant-scoped with forced row-level security (`tenant_isolation`). Each row is keyed by `UNIQUE (tenant_id, mooring_id, holder_user_id)` with composite foreign keys to `moorings (tenant_id, id)` and `users (tenant_id, id)`. `mooring_messages` records `author_role` (`staff`, `holder`, `system`), `author_user_id`, `author_identity_id`, `author_name`, `body` (`<= 5000` characters), `asks_reply`, and email delivery columns.

### Mooring handoff isolation and privacy

- **Tenure scoping:** When a mooring moves from Holder A to Holder B, staff correspondence with Holder A stays in `(tenant_id, mooring_id, A)` and correspondence with Holder B goes into `(tenant_id, mooring_id, B)`.
- **Holder read boundary:** `MooringThreadForHolder` queries only `(tenant_id, mooring_id, holder_user_id)`. Holder B never sees prior staff messages with Holder A.
- **Holder reply boundary:** `ReplyMooringMessageFromHolder` verifies active mooring tenure (`moorings.owner_user_id` or an active permit on that mooring). Former Holder A cannot reply after handoff (`ErrNotMooringHolder`).
- **Admin visibility:** Town Admins see every tenure thread and message for the mooring (`ListMooringThreadsForAdmin`), and physical history in `activity_feed` remains visible.
- **Staff privacy:** Resident-facing reads (`PersonThreadForPerson` and `MooringThreadForHolder`) pass staff and system names through `feed.PublicStaffName` and set `AuthorUserID` and `AuthorIdentityID` to `nil`.

### Recipient selection rules

- **Person context:** The server locks the recipient to `user_id` inside `WithTenantTx` and refuses missing or blocked accounts (`ErrThreadRecipientFound`, `ErrThreadRecipientBlocked`).
- **Vessel context:** The server resolves `vessels.identity_id` through `tenant_vessel_usage`, creates an active town record when needed, and refuses unknown, blocked, or removed vessels.
- **Mooring context:** `ResolveMooringRecipient` checks `moorings.owner_user_id` and active permit holders on that mooring. If zero or multiple active holders exist, the server refuses (`ErrMooringHolderRequired`, `ErrMooringHolderAmbiguous`) and asks staff to choose one recipient explicitly.
- **Permit context:** The server locks the recipient to `permits.holder_user_id` (or `permit_applications.user_id` for an ungranted application) inside `WithTenantTx`.
- **Multi-subject messages:** Every recipient resolution runs on the server inside `WithTenantTx` and resolves one valid active account or prompts staff explicitly before writing any thread or message.

- **Tests:** [`db/migrate_0136_test.go`](../../backend/internal/db/migrate_0136_test.go), [`messaging/threads_test.go`](../../backend/internal/messaging/threads_test.go).

### Mooring message photos and email delivery tracking ([#245](https://github.com/Town-of-Provincetown/pierkeeper/issues/245), migration `0178`)

- **Tables and constraints (migration `0178`, [`threads.sql`](../../backend/queries/threads.sql), [`mooring_photo_drafts.go`](../../backend/internal/messaging/mooring_photo_drafts.go)):**
  - `mooring_photos.kind` now accepts `'inspection'`, `'hardware'`, and `'message'`. Gallery queries in [`inspections.sql`](../../backend/queries/inspections.sql) return only `'inspection'` and `'hardware'` photos.
  - `mooring_message_photos` links `mooring_messages` and `mooring_photos` with tenant-scoped composite foreign keys, `position` order, and forced row-level security.
  - `mooring_photo_drafts` stores private, uploader-bound drafts (`source` in `'holder'` or `'staff'`, `mooring-photo-drafts/%` keys, forced row-level security). Account merge in [`merge.go`](../../backend/internal/auth/merge.go) reassigns both `uploader_user_id` and `uploader_identity_id`.
  - `mooring_messages.idempotency_key` carries a partial unique index on `(tenant_id, thread_id, author_role, idempotency_key)` where the key is not null.
- **Photo linking and draft promotion ([`threads.go`](../../backend/internal/messaging/threads.go)):**
  - `SendMooringMessageFromStaffWithOptions` accepts up to 50 combined photos and drafts, plus photo-only messages. Existing `PhotoIDs` must belong to the same mooring, stay active (`removed_at IS NULL`), and have kind `'inspection'` or `'hardware'`.
  - The server promotes private drafts into `mooring_photos` (`kind = 'message'`) only inside the send transaction. A failed send rolls back and keeps each draft private and uncommitted.
  - `GetMooringMessagePhotoForHolder` serves only active photos linked to a message in that holder's own thread. A mooring handoff never exposes earlier private photos to the next holder.
  - Thread reads hide any message that has no body text and zero active photos. `SweepAllMooringPhotoDrafts` runs every 10 minutes in [`main.go`](../../backend/cmd/server/main.go) to remove expired uncommitted drafts.
- **Email delivery, inline images, and retries:**
  - Staff messages record `email_requested` and `email_status` (`NULL` for in-app only, `'unavailable'` when email cannot send, or `'pending'` then `'sent'`, `'failed'`, or `'unavailable'`).
  - Off-request delivery uses `email.Render` and sends up to 5 inline CID photos (`p1` to `p5`). It records `kind = 'mooring_message'` in `email_messages` and uses an untracked claim link when the holder has no password.
  - At send time, the server rechecks the mooring, thread holder, active email, and active photos. A handoff never sends Holder A's private message to Holder B.
  - Holder replies alert active town admins through `email.Render` with a link to `/console/moorings/{id}`. Activity feed entries for mooring messages run inside `feed.Guard` and link to `/console/moorings/{id}`.
  - Retried sends and replies with the same `IdempotencyKey` return the original message. They create no duplicate rows, draft promotions, audit logs, feed entries, or emails.
- **Tests:** [`db/migrate_0178_test.go`](../../backend/internal/db/migrate_0178_test.go), [`messaging/mooring_photos_email_test.go`](../../backend/internal/messaging/mooring_photos_email_test.go), [`auth/merge_test.go`](../../backend/internal/auth/merge_test.go).

### Resident-to-office thread (`#30`)

- **Endpoints:**
  - Resident: `GET /me/office-thread`, `POST /me/office-thread/messages`, `POST /me/office-thread/read`. On first send, `ReplyPersonMessageFromIdentity` creates an active town `users` record through `auth.EnsureTownRecordTx` when the resident has none.
  - Admin: `GET /admin/users/{id}/thread`, `POST /admin/users/{id}/thread/messages`, `POST /admin/users/{id}/thread/read`.
- **Inbox and bells:** `backend/internal/inbox` (`ListInboxForMember`, `ListInboxForAdmin`, `CountUnreadInboxForMember`, `CountUnreadInboxForAdmin`) includes `person_threads` as kind `office`. `ActionItemsForHolder` and `ActionItemsForAdmin` emit `office_message` bell items.
- **Emails:** `messaging.Service` sends `email.Render` alerts after commit: staff messages email the resident (tracked, kind `person_message`, button to `/account/messages/office`), and resident messages email active town admins (button to `/console/messages/people/{userId}`).
- **Web:** `Messages` appears in `RESIDENT_SIGNED_IN_LINKS` (`web/src/nav/navLinks.ts`, `web/src/nav/ResidentBar.tsx`) with an unread badge on desktop and at the top of the mobile menu. `/account/messages` (`Inbox.tsx`) pins a `Harbormaster Office` card and adds an `Office` filter chip. `/account/messages/office` (`OfficeThreadPage.tsx`) and `/console/messages/people/:userId` (`AdminPersonThreadPage.tsx`) use `MessageComposer`.
- **Tests:** `api/person_thread_e2e_test.go`, `inbox/inbox_test.go`, `web/src/messages/OfficeThread.test.tsx`.
