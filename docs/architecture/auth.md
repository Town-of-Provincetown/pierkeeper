# Auth and permissions

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Auth (built — unified cross-municipality identity)

Self-hosted sessions (`alexedwards/scs`, Postgres-backed, opaque cookie for the one host)
+ argon2id passwords. **One global identity per email across the whole platform** owns
the credential, the super-admin capability, and globally-shared profile values; a person
logs in once. A person is signed in or out. A person does not belong to a town.

- **`identities`** (non-RLS, migration 0045): the global account — `password_hash` (nullable ⇒ unclaimed),
  `display_name`, `status`, **`is_platform_admin`** (folds the former super-admin realm), and
  global `profile_values jsonb`.
  **`identity_emails`** (non-RLS, migration 0155) replaces the dropped `identities.email` and
  `identities.email_verified_at` columns. Each account holds at most one primary row (`is_primary = true`)
  and zero or more verified alias rows (`verified_at IS NOT NULL`). A unique index enforces one
  email owner across the whole platform.
  **Email is optional (migration 0112).** An account can have a phone number and no `identity_emails`
  row. `phone` holds an E.164 number (`identities_phone_check`). A phone is **not** unique,
  because a household can share one phone. A person with no email cannot sign in, and the server
  sends no email to that person: every mailer refuses an empty recipient with
  `auth.ErrNoRecipient`, and the caller logs and skips. `users.email` is also nullable.
  **The COALESCE rule:** a query that joins `identity_emails` for output writes
  `COALESCE(ie.email, '')::text AS email`, so the Go type stays `string` and "empty means none".
  A column reached by `LEFT JOIN` stays a pointer. The guard test
  `db/identities_email_guard_test.go` refuses any read of `identities.email` or bare select.
- **`users` is the internal per-town person record** (`identity_id` FK + a copy of `email`,
  migration 0046): roles `admin` and `user`. The first action of a person in a town creates the
  record (see below). A person can have a record in many towns (one `users` row each), all
  sharing one identity. The copy of `email` is not read to show or send an email: the queries
  read `identities.email` (guard test `db/users_email_guard_test.go`). (The dead credential columns on `users`
  — `password_hash`/`email_verified_at` etc. — are slated for removal once the admin/detail
  reads repoint to `identities`.)
- **Tokens** (non-RLS, migration 0049): `identity_auth_tokens` (identity-wide claim/reset/verify
  — one link covers every municipality, unlike the old tenant-scoped `auth_tokens`).
  Migration 0106 dropped `auth_handoff_tokens` on 2026-11-05.
  Migration 0163 added `email_change_tokens` (non-RLS) for pending primary email changes (#34):
  `POST /me/email-change` checks the current password with argon2id, rejects duplicate active
  emails with 409, stores a hashed expiring token, emails a `/verify-email-change` link to the
  new address, and emails a security alert to the old address. The old email stays active until
  `POST /auth/confirm-email-change` consumes the token, updates `identity_emails`, and writes an
  `auth.email_changed` row to `platform_audit_log`. `POST /me/email-change/resend` issues a fresh
  token, and `DELETE /me/email-change` cancels the pending change. `GET /auth/me` includes
  `pendingEmail`.
- The legacy `platform_admins` / `platform_auth_tokens` / tenant-scoped `auth_tokens` tables
  were **dropped in migration 0052** (folded into identities + identity_auth_tokens).

The account model (decided on 2026-11-09, issue #263):
- A person is signed in or out. There is no town membership. The person has one account for
  the whole platform, created at the root.
- Admin is a grant for one town (`users.role = 'admin'`). A Superuser (`is_platform_admin = true`) has standing town-admin access inside every town without needing a `users` row, and records `*_identity_id` (with `*_user_id = NULL`) on mutations (Option A, migration 0129). The console can still create an explicit town admin grant ("Add me as admin"), which writes `platform.town_admin.grant`.
- The internal record in `users` is created when the person first acts in a town: an
  application, a purchase, or a staff message about a vessel of the person.
- A block follows who blocks (see "Blocking a person"). A town admin blocks in the towns where
  the admin has a grant. The console blocks a person from the whole service.
- There is no "delete account" action. A person cannot leave, and a town cannot remove a person
  record: its history (charges, messages) stays. This is a gap to decide, not a rule.
- `vessels.origin_tenant_id` and `vessel_photos.tenant_id` record where the data was first made.
  They do not decide who owns the data and they do not limit access.
- The emails of sign-up, verification and password reset have the brand of the page where the
  request began, and the platform brand at the root. An email about a permit has the brand of
  the town that issued it.
- The town People list shows only the people with a record in that town. A person who only
  signed up is not in it.
- Names that still say "membership" in the code (`Membership`, `/auth/memberships`,
  `GetMembership`, `MembershipID`, `identity_memberships()`, the `member.*` feed kinds) are
  internal. People never see them. Rename them only when the API changes next.

Key mechanics (`backend/internal/auth`):
- **The internal town record.** `users` holds one internal record for each person and town. It
  gates nothing. `EnsureTownRecordTx` and `Service.EnsureTownRecord` (`town_record.go`) create it
  with role `user` on the first action that needs it (apply, buy). They return
  `ErrRecordDeactivated` for a deactivated record and never grant a role.
  `Identity.TenantID` is set in every town. `Identity.HasTownRecord()` says whether a record
  exists.
- **Super user impersonation (#316).** A super user can sign in as a non-super-user account for
  one hour (`auth.StartImpersonation`). The session rotates its token, stores the super user id in
  `impersonator_id`, and caps the deadline at one hour. During impersonation, `IsPlatformAdmin`
  is false so super user privileges do not apply. `Identity.RealIdentityID()` returns the super
  user id for audit and activity rows. Deactivated non-super-users and phone-only accounts are
  allowed. If the super user loses active super user status, or the one-hour limit passes, the
  middleware destroys the session. `POST /auth/impersonation/stop` restores the super user session.
- **One global credential, one session for the root and every town** (`Service.LoginIdentity`).
  The session carries only `identity_id`. The cookie `harbor_session` has no `Domain` and
  `Path=/`, so on the one host it covers the root and every town. On each request
  `resolvePrincipal` loads the identity **plus the town record for the request's town, if one
  exists** (`Identity{IdentityID, IsPlatformAdmin, + per-town TenantID/MembershipID/Role}`). At the
  root the principal has no town record. In a town without a record, the visitor is signed in but
  has no role. A missing record is never a 401: 401 means no session. Row-level security keeps
  the towns apart. The guard test `no_record_refusal_test.go` fails when an API handler
  answers 401 in a branch that tests `HasTownRecord()`.
- **Sign-in lives at the root.** `/login`, `/register`, `/set-password`, `/reset`,
  `/verify-email`, and `/verify-email-change` exist only at the root. A town's copy, such as `/provincetown/login`,
  redirects to `/login?next=/provincetown`. The redirect (`LeaveFor`) moves with
  `switchContext` and replaces the history entry, so Back does not return to a page that only
  redirects. After sign-in, the root page goes to `next` (`goNext`). `next` carries the town's
  path. A `next` in another context is a move with `switchContext`, with no page load. A `next`
  in the same context is a router move. The **Sign in** and **Create account** doors of a town's
  top bar are `ContextLink`s to the root sign-in pages, so they do not load the page either.
  An account belongs to no town. The root `/register` always shows its form and posts to the
  root API (`/api/v1/auth/register`, issue #281). `POST /auth/register` also works in a town.
  It creates only the identity (with the password) and the verification token, and it starts the
  session. It creates no town record and no town feed row: the record comes with the first
  application or purchase in a town (`EnsureTownRecordTx`). A new person is signed in with no
  role anywhere. After sign-up the page goes to `next`, or else to the landing by role
  (`landingFor`). The verification email has the brand of the town of the request, and the
  default brand at the root. The town People list does not show a person who only signed up. The
  event `person.signed_up` is not written any more: the Logbook is per town and the person has
  no town yet. Old rows keep their text. Sign-up creates only a NEW account: when the email already has an
  account (in any town, with or without a password), it answers 409 and starts no session. The
  owner signs in; a guest account with no password is claimed through the emailed link. Before
  2026-11-09, sign-up in a town where the owner had no record reused the owner's account and
  signed the caller in as the owner (an account takeover). The other root calls (`request-password-reset`,
  `resend-verification`, `verify-email`, `set-password`, `login`) are identity-wide.
- **Viewer memberships and Console entry:** `GET /auth/memberships` returns the signed-in person's Authorities with `slug`, `role`, and `hasActivity`. `FrameMapProvider` caches this response once per `me.id` in `ViewerMembershipsCtx` (skipping Visitors and clearing on sign-out). `activityBounds` uses it to frame both Admin towns and active Customer towns on the root chart. `TownSheet` uses it (together with `me.isPlatformAdmin`) to show **Manage `<Authority>`** linking to `/<slug>/console/permits?tab=queue` for Admins of that Authority and Superusers. On `/<slug>/`, the harbor card shows **Manage `<Authority>`** via `isTownAdmin(me)`. The `/towns` page and `GET /auth/known-municipalities` were removed in #414: visiting `/towns` redirects to `/`, and **← Exit admin** in `AdminBar` navigates to `/` in both a town and the platform console.
- **The landing at sign-in (only there).** When the sign-in link has no `next`, the login page reads `GET /auth/memberships` and sends the person by role (`web/src/auth/landing.ts`): a Superuser goes to `/console/authorities`; an Admin of one town goes to `/<slug>/console/permits?tab=queue`; an Admin of two or more towns goes to `/`; a Customer with activity in one town goes to `/<slug>`; everyone else goes to `/`. When the read fails, the person goes to `/`. A `next` always wins. Opening `/` never redirects anyone: a signed-in person sees the map of the towns (`web/src/pages/Region.tsx`), and a Visitor sees the public page. The cross-host handoff (`POST /auth/handoff`, `GET /auth/accept`) was removed on 2026-11-05. The cross-tenant read of the town records goes through the **SECURITY DEFINER `identity_memberships()`** function (migration 0051) — the NOBYPASSRLS app role cannot read `users` cross-tenant otherwise. Migration 0110 added the `has_activity` column. Migration 0111 made a purchase, an invoice, and a charge count too. It reads `permits`, `permit_applications`, `sales`, `invoices`, and `charges` for the passed identity only.
- Guards: `RequireAuth`, **`RequireAuthOrPurchaseToken`** (a session, or a guest's `X-Purchase-Token` for ONE invoice — see "Products sold online"), `RequireAdmin` (`IsAdminHere()` = `Role == admin || (IsPlatformAdmin && TenantID != uuid.Nil)`),
  `RequireStaffOrPlatform` (a town admin or a super user; `/admin/navigation`, `/admin/roles` and `/admin/users` GET and POST, where the handler decides the town),
  `RequireSuperAdmin` (`IsPlatformAdmin`: the platform console routes). Authorization is server-side on every route.
  The web follows the same rule with one helper, `isTownAdmin(me)` (`web/src/auth/permissions.ts`): `me.role === "admin" || (me.isPlatformAdmin && me.realm !== "platform")`. It drives `RequireAdmin`, `RequirePermission` and `can`, the **Manage `<Authority>`** link on `/<slug>/`, the console bar, the side menu, the notification bells, and the map and record pages that show owner details. All console browser pages live under `/console/*` (and `/<slug>/console/*`), with `/admin/*` redirecting to `/console/*`. `AdminUsers` reads the town context (`useTenant()`), not `me.realm`. `ResidentBar` shows no **Manage harbor** or **Platform admin** buttons.
  At a town without a `users` row, `/auth/me` returns `role: ""`, `isPlatformAdmin: true`, and `realm: "tenant"`; at the root, `realm: "platform"`.
  The web guards (`web/src/auth/guards.tsx`) redirect an unauthenticated visitor to
  **`/login?next=<intended path>`**; `Login` returns them there after sign-in (`safeNext` rejects
  open/protocol-relative redirects) — so an emailed deep link survives the login detour.
- **CSRF:** session-bound token from `GET /auth/csrf`, required in `X-CSRF-Token` on
  unsafe methods. The SPA client (`web/src/auth/csrf.ts`) attaches it automatically.
- **Accounts can be passwordless ("unclaimed").** `Service.GetOrCreateMembership` mints an
  unclaimed global identity + a town record (seamless apply calls it); the person **claims** it
  later by setting a password via an emailed link. The same `set_password` token flow serves both
  claim and forgot-password; tokens are single-use, expiring, **identity-wide** (consumable at any
  host), and never issued for deactivated identities.
- **Email** goes through a `Mailer` interface: `PostmarkMailer` when configured,
  `LogMailer` (records disabled delivery without content) when `POSTMARK_API_TOKEN` is empty. **`AllowlistMailer`
  (`internal/auth/allowlist.go`) wraps whichever one is chosen** and bounds who this
  deployment may email: **`EMAIL_ALLOWLIST`** is a comma-separated list of addresses
  (`dockmaster@town.example.gov`) or domains (`@harbormaster.boats`, or the bare domain).
  A domain entry is an exact-domain suffix match, so it does **NOT** cover subdomains —
  `@harbormaster.boats` permits `arel@harbormaster.boats` but not
  `x@staging.harbormaster.boats`, and the lookalike `x@notharbormaster.boats` is rejected
  too (the leading `@` is what stops it). List a subdomain separately if you need it.
  **Empty ⇒ no restriction and no wrapper**, which is production's setting, so production
  behavior is unchanged. A blocked message records only a safe diagnostic and returns
  `"", nil`. Its contents, recipient, subject, and token links never enter the mail log.
  Mail remains best-effort. Tests use an in-memory capture with synthetic data.
  Deployed claim/reset tests use an approved recipient and the configured provider.
  Do not retrieve tokens from service logs. **Any public non-production deployment MUST set
  it:** the anonymous apply form emails whatever address a visitor types, so an unguarded
  staging site lets a stranger send mail from our sending domain and spend the reputation
  the municipalities' real mail depends on. All transactional mail is
  rendered by **`internal/email`** (`email.Render(Message)` → branded, inline-styled,
  email-client-safe HTML + a plaintext alternative that keeps link URLs). The package has
  no auth/applications deps (no import cycle). **Every email uses this design, without
  exception:** `email/template_guard_test.go` fails when a backend file sets `HTMLBody`
  without calling `email.Render`. Platform mail (alerts, the compliance emails) uses
  `email.DefaultBrand`. **Branding is per-municipality:** auth mail
  brands by tenant id (a town flow → tenant name/color; a root flow → default PierKeeper), and its
  links are a base URL plus a page path (`LinkBuilder(base, path, token)`). The base is the link
  base, built from `PLATFORM_HOST` (`tenancy.BaseURL`), never from the request's Host; application
  mail brands by tenant (`brandForTenant` via `GetTenantByID`). `EMAIL_FROM` must be on the
  Postmark-verified domain (prod: `no-reply@pierkeeper.com`). **`Mailer.Send` returns the
  provider `MessageID`** (the open/click correlation key; `""` for `LogMailer`), and `auth.Email`
  carries a **`Track`** flag enabling provider open + link-click tracking per message — set ONLY for
  applicant-facing application emails (see "Email delivery tracking"), NEVER for single-use-token
  auth mail (claim/reset), because click-tracking rewrites links and inbox security scanners
  pre-click them, which would consume the token.

### Email delivery tracking (open/click audit — migration 0057, `internal/applications` + webhook)

An audit trail the harbormaster uses to **defend decisions** (e.g. reassigning a non-renewed
mooring: "the notices were delivered, opened, and the link clicked, but the holder never acted").
Tenant-scoped + RLS forced (it's evidence). Provider = Postmark; events arrive via a webhook.

- **Tables** (migration 0057, RLS `ENABLE`+`FORCE`, `tenant_isolation`): **`email_messages`** —
  one row per applicant-facing email sent: `provider_message_id` (Postmark MessageID, the webhook
  correlation key, partial-UNIQUE; null for the dev LogMailer), `kind` (`hm_message`/
  `info_requested`/`status_granted`/`status_offered`/`waitlisted`/`application_received`/
  `invoice`/`refund`/…),
  `subject`, `recipient_email`, nullable `recipient_user_id`/`application_id`/`permit_id`/
  **`invoice_id`** (migration 0077 — see "Emailing invoices") /
  **`application_message_id`** (links a thread email to its exact message for inline status;
  `ListEmailMessagesForRecord`, by permit id OR application id, feeds the permit page's
  activity record), plus
  denormalized **rollups** (`delivered_at`, `first/last_opened_at`, `open_count`,
  `first/last_clicked_at`, `click_count`, `bounced_at`). **`email_events`** — one row per raw
  webhook event: `type` (`delivered|opened|clicked|bounced|spam_complaint`), `occurred_at`,
  `clicked_url`, `client_info` jsonb (IP/user-agent/mail-client — the evidence). 0057 also adds a
  **SECURITY DEFINER `email_message_for_provider(text)`** resolver (the webhook arrives with only a
  MessageID and no tenant/host; the NOBYPASSRLS app role can't read `email_messages` cross-tenant —
  mirrors `identity_memberships()`, the function that reads the town records across towns), read via the hand-written `db.Store.EmailMessageTenant`.
- **Recording (`internal/applications/tracking.go`):** the applicant send chokepoint `sendRendered`
  sends with `Track:true`, captures the provider id, and records an `email_messages` row
  (best-effort, own tenant tx) via an `emailMeta{Kind, RecipientUserID, ApplicationID, PermitID,
  ApplicationMessageID}` threaded from every applicant send site (submit/waitlisted/status/offer/
  grant/message/request-info). HM-facing admin notices (`notifyAdmins*`) are untracked.
- **Webhook** `POST /api/v1/webhooks/postmark` (`internal/api/email_webhook_handler.go`,
  hand-mounted at the `/api/v1` top level — resolved by MessageID, NOT by the town, so it's outside
  the tenant groups AND **exempt from CSRF** by the `/api/v1/webhooks/` prefix in `auth.CSRF`).
  **Secret-guarded:** basic-auth password must equal **`POSTMARK_WEBHOOK_SECRET`** (empty ⇒ the
  endpoint 503s, never accepts unauthenticated writes). Dispatches on Postmark `RecordType`
  (Delivery/Open/Click/Bounce/SpamComplaint) → `applications.Service.RecordProviderEmailEvent`
  (resolve tenant → RLS tx → `InsertEmailEvent` + the matching rollup update). Always 200-acks a
  well-formed authorized request (even an unknown MessageID) so Postmark doesn't retry-storm.
- **HM read/UI:** `AdminApplicationDetail.emailActivity` (`GetDetail` → `loadEmailActivity`, the
  per-application `email_messages` + grouped `email_events`) on `GET /admin/applications/{id}`.
  `record/PermitRecord.tsx` renders each sent email's lifecycle as a **vertical dots-and-line
  timeline** (`EmailStatusTimeline`) — Sent → Delivered → Opened → Clicked (or Sent → Bounced);
  stages that happened are colored + dated, pending stages muted. **Collapsed by default** to a
  one-line summary of the furthest stage reached + an **expand caret** (an `aria-expanded` button);
  expanding shows the full timeline. It sits **beside each thread message** (matched by
  `applicationMessageId`; since the History merge, the server attaches it to the message's
  history entry). Every tracked email of the record (incl. automated notices) is in the admin's
  History, and its **Emails** filter is the old "Email activity" list. HM-view only. Note shown to the HM: open tracking can be
  blocked by some mail apps, so "not opened" isn't proof it wasn't read.
- **Prod setup:** **ONE Postmark webhook at the root `https://harbormaster.boats/api/v1/webhooks/postmark`
  covers EVERY town** — the handler resolves events by Postmark MessageID, not by Host, so the
  apex URL is host-agnostic and there's no per-subdomain webhook to maintain. Configured via the Postmark
  **Webhooks API** (one webhook, id 24647455, `MessageStream:"outbound"`, all triggers Open/Click/Delivery/
  Bounce/SpamComplaint, `HttpAuth` basic-auth Username `postmark` / Password = `POSTMARK_WEBHOOK_SECRET`).
  Open + Link tracking are enabled on the server. To rotate the secret: reset `POSTMARK_WEBHOOK_SECRET` on
  the Railway web service AND update the webhook's `HttpAuth.Password` via `PUT /webhooks/24647455`.
  Tracking only produces data in prod (the dev LogMailer returns no MessageID). **Holder renewal/
  expiration NOTICES themselves are a follow-up** (Phase 2) — the engine doesn't yet email the
  current holder before/at expiry; tracking is wired for every email that DOES send today.
- **Tests:** migration 0057 up/down (`migrate_email_tracking_test.go`); the record→webhook-ingest→
  read service loop (`applications/tracking_test.go`); the HTTP webhook e2e (auth 401 + SECURITY
  DEFINER resolve + rollup, `api/email_webhook_e2e_test.go`); `PostmarkMailer` MessageID-parse +
  Track-flag (`auth/postmark_test.go`); and the web `record/PermitRecord.admin.test.tsx` activity/inline UI.

### Bootstrapping the first super-admin (terminal SQL, no CLI)

```sql
-- 1. Insert the super-admin as a global identity (no password yet):
INSERT INTO identities (email, is_platform_admin, status)
VALUES ('you@example.com', true, 'active');
```
2. Visit `https://<apex>/reset`, request a link for that email, and set a password.
   Use a configured provider and an approved recipient. Logs do not contain the link.

Once in, a super-admin creates a municipality's first **admin** (`POST /admin/users`
with `tenantSlug` — this mints/links a global identity and creates or promotes the town record
as `admin`; the super user may grant himself with **Add me as admin**; every grant by a super
user is audited as `platform.town_admin.grant`; see `platform-console.md`). Deactivating the last
active admin of a town answers 409. That admin then
manages other admins in their municipality via
the "Manage admins" UI — a list (`/console/users`) of clickable rows → a per-admin **view**
(`/console/users/:id`, `people/PersonPage.tsx` in admin mode). Admin-user endpoints (API paths stay `/api/v1/admin/users`): `GET/POST /admin/users` (list/create),
`GET /admin/users/{id}` (one admin), `POST /admin/users/{id}/{deactivate,reactivate}` (status
toggle).

## Permissions (built; migration 0078, `internal/auth/permissions.go`)

The role says a person works for the municipality (`admin`); a **permission** says which
sensitive things that admin may do. `users.permissions text[]` holds them on the town record of the admin. The catalog is code (`auth.Permissions`); today it has TWO entries,
**`messages.send`** ("Send messages to customers") and **`sales.record`** ("Record counter
sales", see "Products and counter sales"). Add a new one there and gate its routes
with **`auth.RequirePermission(key)`** (401 anonymous, 403 otherwise).

- **`Identity.Can(perm)`**: a Superuser inside a town (`IsPlatformAdmin && TenantID != uuid.Nil`) holds every permission; a town admin holds the permissions granted in `users.permissions`. `resolveIdentity` loads `permissions` with the town record (`GetMembership`). **`/auth/me` returns `permissions`**; the web reads it through `can(me, perm)` (`web/src/auth/permissions.ts`), which grants every permission when `isTownAdmin(me) && me.isPlatformAdmin`. It hides a `NavItem` with a `permission` it lacks and guards pages with `<RequirePermission>`.
- **A permission spreads only from a holder.** `PUT /admin/users/{id}/permissions
  {permissions}` (admin) replaces the set of an admin; the actor may add or remove only a
  permission they hold (else **403** `ErrorResponse`), the target must be an admin (a
  resident → 400), an unknown key → 400. `GET` returns the catalog with `granted` and
  `canChange` per entry. Every change writes **`admin_audit_log`** (migration 0078; the
  tenant's own audit log, RLS forced; `action='member.permissions'`, added/removed in
  `detail`) — convention #11. Use this table for any new tenant admin audit.
- **Who holds it:** 0078 granted `messages.send` to every admin that existed, and 0082
  granted `sales.record` the same way. An admin a
  **super-admin** creates (`POST /admin/users`, usually a municipality's first) gets every
  permission (`GrantAllPermissions`); an admin a tenant admin creates gets none until a
  holder grants it.
- **Roles are a catalog too** (`internal/auth/roles.go`, `auth.Roles`): `user` (shown as
  **Customer**) and `admin` (**Admin**). The stored key never changes; the label is what people
  read. To add a role: add it to `auth.Roles` AND widen `users_role_check` in a migration.
  `GET /admin/roles` returns the catalog; **`PUT /admin/users/{id}/role {role}`** (admin) →
  `{id, role}` changes the role of a person. Refusals are `ErrorResponse` with `field: role`: an
  unknown role → 400; **your own role → 409** (you could lock yourself out); **the last active
  admin → 409** (the other active admins are locked `FOR UPDATE`, so two demotions cannot race
  past it); unknown person → 404 ("We did not find this person in this town."). A person who stops being an admin **loses their
  permissions** (`SetMemberRole` clears them), so they do not come back with a later
  promotion. Every change writes `admin_audit_log` (`action='member.role'`, `{from, to}`).
  The role is read on every request, so it applies on the next request of the person. **Web:**
  each row of `/console/users` has a **role dropdown** (disabled on your own row), and the
  filter reads All / Admins / **Customers**. Test: `api/member_role_e2e_test.go`.
- **Web:** the admin person page (`PersonPage`, admin mode) shows a **Permissions** section
  for an admin (`people/MemberPermissions.tsx`): one checkbox per permission, saved
  on change, read-only with a reason when the viewer lacks it.

## Claude workload identity federation (built; migration 0094, `internal/workloadid`)

The server calls the Claude API with short-lived tokens and holds no API key. Railway issues
no workload identity token to a running service, so **the server is its own OIDC issuer**:

- **The signing key lives only in memory.** At start each server makes an ECDSA P-256 key
  (`workloadid.Issuer.Rotate`); the private half is never written to the environment, the
  database or a file. Only the PUBLIC key goes into **`oidc_signing_keys`** (migration 0094;
  a platform table, no RLS: `kid`, `public_jwk`, `expires_at`). A leaked Railway variable or
  a copy of the database therefore gives no way to call Claude.
- **The issuer URL is `WORKLOAD_ISSUER_URL`, or `https://<PLATFORM_HOST>/oidc` when that
  variable is empty.** Production sets `https://harbormaster.boats/oidc` and staging sets
  `https://staging.harbormaster.boats/oidc`: the old host, which the Console knows. The
  redirect to the platform host exempts `/oidc/*`. The
  router serves `GET /oidc/.well-known/openid-configuration` and `GET /oidc/jwks.json` (every
  live public key, from all running servers) at the top level, before the SPA
  (`api/oidc_handlers.go`). The issuer always runs (so the Console can read it before the IDs are set); only a failed start leaves both routes at 404.
- **Tokens:** `Issuer.IdentityToken` signs a 5-minute ES256 JWT: `iss` = the issuer URL,
  `sub` = **`harbor-master-web`**, `aud` = **`https://api.anthropic.com`**, `iat`/`nbf`/`exp`,
  and a fresh `jti` (Anthropic refuses a replayed one). The SDK calls it on each exchange
  (`option.WithFederationTokenProvider`) and caches the 1-hour access token.
- **Rotation:** a new key every 12 hours (`RotateEvery`); a public key stays in the JWKS for
  48 hours (`KeyLifetime`). A new key signs only after it has been published for 75 s
  (`Warmup`; Anthropic caches the JWKS up to a minute); until then the previous key signs.
  **Anthropic downloads the key list only when a token names a key id it does not know,
  and it refuses that first exchange** (`jwks_unavailable` in the Console's Authentication
  events; its fetch of the JWKS arrives about 3 s later). Found on staging on 2026-10-26:
  the 75 s warm-up alone did not help, because Anthropic fetches nothing until a token
  arrives. So `insurance.WarmAfter` makes one cheap call (`Warm`: list one model) 80 s after
  start and **tries again** after a failure (4 tries, 20 s apart). After each scheduled
  rotation the issuer calls its hook (`Issuer.SetOnRotate`), and
  `insurance.RewarmOnNewKey` warms a FRESH reader (the old one holds a cached access token
  and would not exchange), so Anthropic learns the new key before a certificate read needs
  it. The log says "insurance: the Claude credential works credential=federation attempt=N",
  or names the error.
- **Configuration** (non-secret IDs from the Claude Console): `ANTHROPIC_FEDERATION_RULE_ID`,
  `ANTHROPIC_ORGANIZATION_ID`, `ANTHROPIC_SERVICE_ACCOUNT_ID`, optional
  `ANTHROPIC_WORKSPACE_ID` (`config.ClaudeFederation`). All set ⇒ federation; else the
  `ANTHROPIC_API_KEY` fallback.
- **One-time Console setup, per environment** (Settings → Workload identity federation):
  1. An **issuer** with the issuer URL above and JWKS mode **discovery**.
  2. A **rule** on that issuer: match `subject_prefix` exactly `harbor-master-web` and
     `audience` `https://api.anthropic.com`; target the environment's service account and
     workspace; scope **`workspace:developer`** (the Console offers only this and `org:admin`; never choose `org:admin`); token lifetime 3600 s.
  3. Set the four IDs on the `web` service in that environment, then delete
     `ANTHROPIC_API_KEY` there and revoke the key in the Console.
- **Review environments** inherit staging's IDs and `PLATFORM_HOST`, but their keys are in
  their own database copy, not in staging's JWKS, so Anthropic refuses their exchanges. So
  `applyPreview` (`cmd/server`) clears the federation IDs in a preview, and certificate
  reading is off there. That is intended: a preview never holds a usable Claude credential.
  Before December 5, 2026 a preview tried the exchange at each start, and Sentry got a false
  error ("the Claude credential does not work") from each preview.
- **Tests:** `workloadid/issuer_test.go` (signature against the published JWK, claims, unique
  `jti`, warm-up, rotation, expiry), `db/migrate_oidc_signing_keys_test.go` (0094 up/down, the
  key store, the app role's rights), `api/oidc_federation_test.go` (end to end: a fake
  Anthropic reads the discovery document and JWKS over HTTP, verifies the token, mints an
  access token, and the SDK calls the API with it, once).

## Security program and 201 CMR 17.00

The written security program is `docs/security/wisp.md`. The control review and open risks are in
`docs/security/201-cmr-17-assessment.md`. The incident procedure is in
`docs/security/incident-response.md`. Issue #10 closed when the Compliance console shipped on
production (`0d62290`, November 2, 2026). Track all remaining security adoption, reviews, and
operational evidence in the platform console's **Compliance Overview** (`/console/compliance`).
Closing issue #10 is not a compliance claim. Management must adopt the program, name responsible
employees, and complete every Compliance Overview item with counsel's agreement.

`auth.Hash` enforces the API's 10-character minimum when creating or resetting passwords.
It counts Unicode characters. Verification still accepts existing credentials.
Registration and password reset return structured 400 errors for short passwords.
The router sets `Referrer-Policy: strict-origin` and `X-Content-Type-Options: nosniff`.
Origin-only referrers identify browser map requests without exposing paths or query tokens, including on same-origin requests.
This policy also covers token pages, so client-side navigation back to the map keeps tiles working.
Auth API responses retain `Referrer-Policy: no-referrer`.
Auth API responses, `/set-password`, `/reset`, and `/verify-email` use `Cache-Control: no-store`,
including early refusals and canonical redirects. Public asset caching still applies.

Migration `0097_identity_login_limits` stores failure counts and lock deadlines on each global identity.
Five failed password attempts within 15 minutes lock that identity for 15 minutes.
A transaction locks the identity row, so concurrent requests and different hosts share the limit.
Blocked requests do not extend the lock. A successful login or verified password reset clears it.
The attempt that causes the lock returns `auth.LockedOutError`. It is an `ErrInvalidCredentials`, so the response stays the same 401.
`Login` records it as `person.locked_out` in the Logbook (`recordLockout`, `api/feed_people.go`), only in a municipality where the person has a town record.
In another municipality, the server writes only a log line with the identity id (201 CMR 17.04(4), #10).
At the root (no town in the path, where the web app signs in), the server writes the row in each municipality where the person has an active town record.
The read uses `auth.Service.ListMemberships`. A sign-in at the root (`person.signed_in`) goes to the same municipalities.
The town rows are for the Logbook. They are not the only trace: a new account has no record in any town.
So `LoginIdentity` also writes one row in `platform_audit_log` for every lock, in the same transaction as the lock.
Its action is `auth.account_locked`. Its detail holds the lock id (`lock`) and the identity id.
The daily monitoring and the platform total of the monthly record (`compliance.PlatformLocks`) count the distinct lock ids of the platform audit rows and of the town rows.
The platform audit row and the town rows of one lock share the id `detail.lock`, so the total counts one lock once. A person with no record in any town still counts.
Login failures keep the generic 401 response. Unknown emails create no limit rows.
These account limits do not replace controls for broad request floods or reset-email abuse.

The company's designated employee owns its WISP. Municipal contacts have separate service responsibilities.
Names remain unassigned. `LogMailer` and blocked `AllowlistMailer` messages log only a safe event.
They omit recipients, subjects, bodies, token links, and attachment details.
Tests capture synthetic mail in memory. Deployed email tests need a configured provider and an approved recipient.
For local capture, set `EMAIL_CAPTURE_ENDPOINT=http://127.0.0.1:PORT/email` or the equivalent `[::1]` URL.
It requires `ENVIRONMENT=development`, no `POSTMARK_API_TOKEN`, and no Railway deployment markers.
Only literal loopback HTTP targets with an explicit port and `/email` path are accepted.
Credentials, queries, fragments, hostnames, and redirects are refused. Invalid capture configuration stops startup.
Capture uses the Postmark HTTP JSON contract and needs no provider credential. Existing recipient allowlists still apply.
The environment setup owns the separate capture service. Application logs still omit message contents.
Known gaps include historical log handling, verified infrastructure encryption, provider contracts,
and evidence for staff and device controls.
Public-record disclosure policy is a separate review. This program does not select public
waitlist fields or change their publication policy.

## Preview sign-in (pull request previews only)

The sign-in page of a pull request preview shows four choices: **Visitor**, **Customer**, **Admin** and **Superuser**.
No choice needs a password. **Visitor** signs out. The other choices call `POST /auth/preview-sign-in` with a role.
The server signs in as the demo person of that role (`previewdb/people.go`). A request cannot name another account.
The preview banner has a **Switch user** link to the sign-in page. **Use email and password** keeps the normal form.

Everyone who has the address of a preview can sign in to it, also as Superuser. Never put real data in a preview.
A preview has its own database with demo data. It has no GitHub write access, and `EMAIL_ALLOWLIST` limits its email.

No environment variable turns this on. `applyPreview` (`cmd/server`) turns it on when both checks pass (`previewdb.OpenSignIn`):

- The Railway environment name is the name of a pull request preview.
- The platform host ends with `.up.railway.app`.

Development, staging and production fail both checks. There the endpoint answers 404, and no demo person exists.

## Test sign-in (issue #262; disabled by default)

An operator can enable a user picker at `/login` on an approved nonproduction Railway deployment.
Any known non-`master` branch is eligible. The branch does not authorize access by itself.
The server requires provider-injected branch, environment name, and environment UUID.
`TEST_LOGIN_ENVIRONMENT_ID` must pin that deployment's approved nonproduction UUID.
Production names, `master`, missing identity, and contradictory identity stop startup when the flag is enabled.
`ENVIRONMENT=production` continues to select Secure cookies and HTTPS behavior on staging too.
It does not authorize the picker. Cookie security settings remain unchanged.

A reviewer enters a deployment access code before either listing accounts or creating test sessions.
The operator stores only its SHA-256 digest in `TEST_LOGIN_REVIEWER_KEY_SHA256`.
Generate the code from at least 32 random bytes and share it through a private channel.
Never store a real code or digest in git, browser configuration, URLs, or application logs.
Unlock requires CSRF and rotates the session token. Five unlock attempts per minute are allowed across one server process.
Multiple replicas have separate rate limits. The random code provides the primary resistance to guessing.
The shared code identifies an authorized browser, not a named reviewer.

The gate lasts one hour and remains in the HttpOnly session.
The picker is on the sign-in page at the root. It takes its town from `next`.
When `next` starts with a known slug, the picker lists and selects through `/<slug>/api/v1/auth/test-login/users` and `/select`.
Otherwise it uses the root endpoints. To reach a town's picker, open the town first, for example `/provincetown/admin`.
A town lists all active, claimed identities with an active record in that municipality.
It also lists the people with no record in any town ("person" group): sign-up makes this state, so a tester must be able to sign in as it.
Accounts with a current password lock do not appear. Unclaimed and deactivated identities do not appear.
A separate test-account marker is not required because this deployment contains only reviewed nonproduction data.
The root lists claimed, active platform admins ("platformAdmin") and the people with no record in any town ("person").
Every other host redirects to `PLATFORM_HOST`.
Tenant lists include platform admins only when they have an active record there, listed by their role in the town.
The groups are "person", "admin" and "platformAdmin". Selecting a person with no record is allowed at a town and at the root.
The person then has no role. The group "platformAdmin" exists only at the root.
The lists use `identity_memberships()` (a security definer function) only to learn that a person has no record anywhere.
No cross-tenant directory or RLS bypass is added. Duplicate names remain distinguishable by email.

Selection requires CSRF and rechecks both gates and the account's current eligibility.
The server ignores client role, permission, and tenant claims. It resolves the identity through normal authentication code.
Selection rotates the session token and returns the normal `Me` representation.
The web refreshes identity-dependent state and preserves the existing safe `next` navigation.
**Use email and password** retains normal login, reset, registration, and claim flows.
Loading, empty, and error states remain inline. All sign-in choices are disabled during a selection.

Test sessions store a deployment grant and the original gate deadline.
Their absolute session expiry is at most one hour after unlock.
The platform audit records authorized selections as `auth.test_login`; municipal sign-in feed entries include `method: test_login`.
Neither record includes the access code, its digest, or session tokens.
An audit failure prevents creation of the new test session.
The grant and the deadline live in the one session, so they apply at the root and in every town.
Migration `0100_test_login_handoff` once carried them in handoff records. Migration 0106 dropped those records on 2026-11-05.

Disable `TEST_LOGIN_ENABLED` and restart every replica to refuse new picker requests.
Every subsequent request rejects marked sessions on that replica.
The middleware destroys revoked sessions before resolving an authenticated identity.
Rotating the reviewer key, changing the deployment identity, or reaching the original deadline also revokes access.
Ordinary credential sessions remain valid. A successful credential login clears the test marker.
Sign-out destroys the reviewer grant too. Enter the reviewer code again to choose another account after sign-out.
Disable the feature and revoke test access before rolling back to a server version without these controls.

## Blocking a person (2026-11-09)

A block follows who blocks. A person is signed in or out. There is no town membership.

- **A town admin blocks in the admin's own towns.** `POST /admin/users/{id}/deactivate` calls
  `Service.BlockPerson`. It blocks the person's record in the town of the request, and in every
  other town where the signed-in admin holds an active admin grant. A super user has no grant
  unless a grant exists, so a super user blocks in the request town only. The web says
  "Block in my towns" and "Unblock". `UnblockPerson` follows the same rule.
- **A town where the person has no record gets a blocked record.** If it did not, the person
  could start a new active record there with the first application or purchase. Unblock creates
  no record.
- **Each town writes its own admin audit row and Logbook row** (`member.deactivated`,
  `member.reactivated`), and only when the status changes. The Logbook says "X blocked Y".
- **The last-admin refusal stays.** The server checks every town first. If the person is the
  last active admin of any of them, it answers 409 and changes nothing.
- **A super user blocks from the whole service** with
  `PUT /admin/platform/people/{id}/status` (`compliance.Service.SetStatus`). The identity
  becomes `deactivated`. `resolveIdentity` returns nothing for it, so open sessions end at once.
  Sign-in answers 401 and sign-up with the email answers 409. A super user cannot block himself.
  The change goes to `platform_audit_log`. The console says "Block from PierKeeper" and "Unblock".

## Creating a person (issue #15)

A town admin or Superuser (`RequireAdmin`, which now includes a Superuser inside a town) adds a person with a name and a phone number, an email, or both:
`POST /admin/people` (`createPerson`). A customer gets 403 and an anonymous caller gets 401.

- **One transaction** (`Service.CreatePerson`, `auth/person.go`): find the account by email or
  create it, create the town record (`EnsureTownRecordTx`), run the account hook for a new
  record, write the `member.created` audit row and its Logbook row ("X added Y as a customer").
  Any failure rolls all of it back. A feed failure never fails the action.
- **No password, no sign-in.** The person cannot sign in until an email is added and claimed.
  No text message is sent (issue #284). With an email and `sendSetPasswordLink`, the server
  emails a set-password link after the commit, only for a new record and an account with no
  password.
- **An email that already has an account in another town is reused.** The stored name and
  phone never change, and a phone is set only when the account has none. `existingAccount` is
  true. The record in this town is new, so the response echoes what the admin typed. No data of
  another town comes back.
- **An email that already has a record in this town answers 409** on the field `email`: "<name>
  is already a customer here. Open their page to change the account." The body (`CreatePersonConflict`)
  carries `existingPersonId`. Nothing changes, not even the account settings of the form. The form
  shows the message and a link to the person page.
- **A phone is not unique.** Another record in this town with the same phone answers 409 on
  the field `phone` and names that person. `allowDuplicatePhone` adds the person anyway. The
  check reads the current town only (RLS).
- **A blocked record** answers 409 "This person is blocked in this town. Unblock them first."
- **Account settings** come from `sales.SetAccountTx`, the same code as
  `PUT /admin/users/{id}/account`, inside the same transaction. It also writes `member.account`.
  A request that is not "may buy on account" writes none. A record that already exists keeps
  its account settings.
- **Account emails** (`RequestSetPassword`, `ResendVerification`, `ClaimLink`) answer as usual
  and send nothing for a blank email or a person with no email.

### Creating an organization and cross-town lookup (issue #226)

A town admin or Superuser (`RequireAdmin`) adds an organization through `POST /admin/people` with `kind: "organization"` ([`Service.CreateOrganization`](../../backend/internal/auth/organization.go)). They search global organizations through `GET /admin/organizations/lookup` ([`Service.LookupGlobalOrganizations`](../../backend/internal/auth/organization.go)).

- **No credentials or staff access.** The server rejects `sendSetPasswordLink: true` with `400` on `sendSetPasswordLink` and rejects `email` with `400` on `email`. It never writes to `identities`, `identity_emails`, `users`, or `identity_auth_tokens` and never grants a staff role.
- **One transaction with race recovery.** The server validates `legalName`, `state`, `entityKind`, optional `phone`, optional `contactEmail`, optional `mailingAddress`, and `accountLimitCents`. Inside `WithTenantTx`, it reuses exact active global matches by `organizationId`, `(state, lower(registration_number))`, or `(normalized_name, state)`, then links `organization_town_records`. Savepoints recover from concurrent unique-index races without `500` errors.
- **Duplicate warnings and conflicts.** When `state` is empty and active global organizations share `normalized_name`, the server returns `409` with safe `candidates` unless `allowDuplicateName` is `true`. When `(normalized_name, state)` matches an organization with a different registration number, the server returns `409` on `registrationNumber` with safe `candidates`. When this town already holds a record for the organization, the server returns `409` with `existingId` (`organization_town_records.id`) and changes nothing. Missing or deactivated `organizationId` targets return `404`.
- **Cross-town lookup privacy.** `GET /admin/organizations/lookup` returns only `id`, `legalName`, `state`, `entityKind`, `registrationNumber`, `alreadyInThisTown`, and `localRecordId`. The server sets `localRecordId` only when `alreadyInThisTown` is `true`. Blank queries return an empty list.
- **Audit and Logbook.** Each create or link writes `organization.created` or `organization.linked` to `admin_audit_log` with `target_user_id = NULL`. It also writes `organization.created` to `activity_feed` inside `feed.Guard`.

### Phone and email of a person (issue #15)

`PUT /admin/users/{id}/contact` (`setPersonContact`, `Service.SetPersonContact`,
`auth/person_contact.go`) is admin-only. The body has `email`, `phone`, or both. It answers with
the `AdminUser`.

- **Add an email.** Only while the account has no email: `SetIdentityEmail` runs
  `UPDATE ... WHERE email IS NULL`, so it never changes an email. The email is stored in lower
  case and is not verified. The server sends ONE set-password email to it after the commit.
  The person sets a password and can then sign in. Changing an existing email is out of scope
  (it could hand an account to someone else): a person with an email gets 400 on `email`, even
  for the same value.
- **An email of another account** answers 409 on `email`, "That email already belongs to an
  account. Ask the person to sign in with it. Accounts are not merged." Nothing changes and no
  email goes out. A race on the unique key gives the same answer.
- **The phone** is normalized to E.164 (`internal/phone`). An empty string removes it. Removing
  the phone of a person with no email answers 400 on `phone`. Setting the same value writes
  nothing. `identities.phone` belongs to the account, so the change shows in every town of the
  account. `users.email` is a dead copy and is not updated.
- **One phone value.** The applicant profile field `phone` reads and writes this same column
  (migration 0113; `docs/architecture/people.md`). The profile form, the Contact card, the
  People list, the customer search and the broadcast texts show and edit one number.
- **Who may change it.** A town admin adds an email, or edits or clears the phone, only when the
  account has **no record in any other town and no password yet**. Otherwise the answer is 409
  with a sentence that says why: "This person also uses PierKeeper in other towns, so only they
  can change their contact details." or "This person has already set a password, so only they can
  change their contact details." Nobody bypasses it, a super user included. The check
  (`contactLockReason`) runs first in `SetPersonContact`. `users` is FORCE RLS, so the other-town
  check calls the SECURITY DEFINER function `identity_in_other_towns(identity, town)` (migration
  0114; any status counts, a deactivated record too). It returns only yes or no. The same rule
  guards the profile form: `PUT /admin/users/{id}/profile` answers 409 when the values change the
  phone of a locked account, and a harbormaster who issues a permit never changes the phone an
  account already has. `AdminUser.contactLockedReason` carries the sentence on the single read
  (`GET /admin/users/{id}`) and on `setPersonContact`; the Contact card then hides "Add email"
  and "Edit phone" and shows the sentence.
- **Audit and Logbook.** Each change writes a `member.contact` audit row (`field` is `email` or
  `phone`) and a Logbook row ("X added an email for Y", "X changed the phone of Y").
- The person page (`web/src/people/PersonContactSection.tsx`) shows the phone, edits it in
  place with `useAutosave` and `SaveStatus`, and shows "Add email" (`AddEmailForm`) for a person with no email.

### Inviting an eligible person (issue #169)

`POST /admin/users/{id}/invite` (`InviteAdminUser`, `Service.InvitePerson` in [`backend/internal/auth/person_invite.go`](../../backend/internal/auth/person_invite.go)) requires `RequireAdmin` and runs inside `WithTenantTx`.

- **Server eligibility checks:** The server locks the `identities` row with `GetUserForInvite` (`FOR UPDATE OF i`). It verifies that the person exists in the current town and that `users.status` and `identities.status` are `active`. It also checks that `login_locked_until` is not active, a primary email exists in `identity_emails`, and `password_hash` is `NULL`.
- **Cross-town unclaimed emails:** The server allows an eligible unclaimed email that appears in another town. Contact locks (`contactLockedReason`) do not block invitations.
- **15-minute cooldown:** The server checks `GetLatestSetPasswordToken` after acquiring the row lock. A repeat request within 15 minutes returns `429` (`InviteCooldownResponse`) with `cooldownUntil`. Concurrent requests wait on the row lock so the server sends only one email.
- **Token and mail safety:** The server issues a `set_password` token in `identity_auth_tokens` and sends the email through `email.Render` with `Track: false`. The response and logs never expose the token or reset URL, and the call never changes roles.
- **Failure rollback:** When mail delivery fails, the server logs with `slog.ErrorContext` (without recipient or token) and rolls back the transaction. The database keeps no token, cooldown, audit row, or Logbook row.
- **Audit and Logbook:** Each sent invitation writes `member.invited` to `admin_audit_log` and `activity_feed` (inside `feed.Guard`).

## Agent API keys (issues #305, #423)

External agents use scoped bearer keys (`pkt_…`) in `Authorization: Bearer <token>` at the platform root only.

- **Storage:** `tracker_api_keys` (platform table, no RLS, migrations 0121 and 0139) stores only the SHA-256 hash (`auth.HashToken`), the last 4 characters (`hint`), and `scope` (`tracker` or `research`, default `tracker`).
- **Scope enforcement:** `Server.requireAgentKey(scope)` (`backend/internal/api/tracker_agent_handlers.go`) calls `tracker.Service.Authenticate(ctx, token, scope)` (`backend/internal/tracker/apikeys.go`).
  - Missing, malformed, or revoked keys, or keys created by a deactivated or non-superuser account, answer `401`.
  - A valid key with a different `scope` answers `403` naming both scopes and leaves `last_used_at` unchanged.
  - Requests in a town context answer `404`.
  - `/api/v1/tracker/*` mounts `requireAgentKey(tracker.KeyScopeTracker)`; `requireAgentKey(tracker.KeyScopeResearch)` protects research agent routes.
- **Audit:** Creating or revoking a key writes `tracker.apikey.create` or `tracker.apikey.revoke` to `platform_audit_log` with `scope` in `detail` (no `activity_feed` row).
## Two-factor sign-in (issue #632)

Design: `docs/superpowers/specs/2026-12-10-two-factor-design.md`. Code: `internal/auth/two_factor*.go`,
`internal/api/two_factor_handlers.go`, `web/src/account/TwoFactorCard.tsx`, `web/src/auth/TwoFactorCodeForm.tsx`.

- **Factors (migration 0166):** `identity_factors` holds each second factor of a person: `totp`
  (an authenticator app), `email` (a 6-digit code to the primary email; at most one), and
  `passkey` (#633). A person can have many. The tables are global, like `identities`.
- **Strength:** an authenticator app, a passkey and a recovery code are **strong**. An email code
  is **weak**, because the same inbox can reset the password.
- **Sign-in:** a correct password for a person with a factor answers `202` with
  `TwoFactorChallenge { methods }` and keeps a pending sign-in in the session for 5 minutes. The
  session is not signed in, and a person who was signed in before in that browser is signed out.
  `POST /auth/two-factor/sign-in { method, code }` signs in. `POST /auth/two-factor/email-code`
  sends an email code. A password reset or a factor change ends a pending sign-in too.
- **Session strength:** the session stores the strength of its sign-in (`none`, `weak`, `strong`)
  and of its last check. `POST /me/two-factor/check` raises it. Test login counts as strong.
- **Changes need a recent check:** to add or remove a factor or to make recovery codes, the
  session needs a check in the last 10 minutes at the strength of the strongest factor of the
  person. A person with no factor confirms the password (`POST /me/two-factor/password-check`).
  Otherwise the server answers `403` with `field: "recentCheck"`, and the card asks in place.
  An impersonation session cannot change factors, and it sees the kinds of factor without labels.
  The code of a new authenticator counts as a strong check only for a first factor.
- **Email change:** a person with a factor needs the same recent check before
  `POST /me/email-change`, because email codes and the password reset follow the primary email.
  The email card asks in place (`web/src/account/RecentCheck.tsx`).
- **Limits:** 5 failed checks (codes or the password check), across all sessions, lock the
  person for 15 minutes; even a correct code fails then. Each check reserves its attempt in one
  statement before it runs, so parallel requests get no extra checks. Email codes: at most 1 each
  minute and 5 each hour (one transaction with an advisory lock); only the newest code works;
  10 minutes. An authenticator code works once: the server
  stores the last accepted 30-second step and accepts only a newer step (compare-and-set).
- **Secrets:** authenticator secrets are encrypted with AES-256-GCM under
  `TWO_FACTOR_ENCRYPTION_KEY`, bound to the person (associated data), with `key_version`. The
  setup secret waits in the session, sealed the same way, for 10 minutes. Email codes are stored
  as SHA-256 hashes. Recovery codes are stored as HMAC-SHA256 with a key made from
  `TWO_FACTOR_ENCRYPTION_KEY`, so a copy of the database alone cannot test guesses. A new key
  makes the old recovery codes stop working.
- **Recovery codes:** the first strong factor makes 10 one-time codes. The server shows them
  once. Removing the last factor deletes them.
- **After a change:** the other sessions of the person are signed out, and the person gets a
  security email (`email.Render`).
- **Audit:** `platform_audit_log` gets `auth.two_factor_added`, `auth.two_factor_removed`,
  `auth.two_factor_failed`, `auth.two_factor_locked`, `auth.recovery_codes_created` and
  `auth.recovery_code_used`.
- **Account merge** refuses to close an account that has a factor.

### Two-factor policies (issue #634)

- **Town policy (migration 0167):** `tenants.two_factor_employees` and
  `tenants.two_factor_customers`, both off by default. A town admin or a super user sets them on
  "Sign-in security" (`/console/security`; `GET`/`PUT /admin/two-factor/policy`). Each change
  writes `admin_audit_log` and a Logbook entry (`two_factor.policy_updated`).
- **The need of a request** (`auth.NeedFor`): a super user needs **strong** everywhere, with no
  switch. An impersonation session needs strong. In a town, a person with an admin grant needs
  strong when employees is on. Every other signed-in person in the town needs weak (email codes
  are enough) when customers is on. Anything else needs nothing.
- **Enforcement** (`requireTwoFactor` in `internal/api/two_factor_policy.go`, after CSRF): an API
  request of a signed-in person whose session strength is below the need answers `403` with
  `field: "two_factor"`. The server reads the policy from the database on each request, never from
  the resolver cache. A failed read refuses the request. Exempt: every `/auth/` route (sign-in,
  sign-out, `GET /auth/me`, the CSRF token, impersonation stop), every `/me/two-factor` route, and
  `GET /tenant`. Visitors, agent keys and purchase tokens are never asked.
- **The web step:** `Me.twoFactor { required, session }` and `TwoFactorStatus.requiredStrength`
  tell the page the need. `TwoFactorGate` shows the check or the setup in place of the page. A
  `403 two_factor` from any request reads `/auth/me` again, so a policy change shows the step.
- **Keep a factor:** removing a factor answers `400` with `field: "factor"` when the factors that
  stay are weaker than the need here. A person adds another factor first.
- **Super users after a deploy:** each super user sets up an authenticator app at the next request.
  A super user who loses every factor needs another super user (issue #635).
- **Tests:** the API tests give the seeded super user a strong password sign-in through
  `SuperUsersSignInStrong` in `two_factor_export_test.go`, which only the test build contains. The
  tests of the rule turn it off with `RealSignInStrength`.

### Two-factor visibility and recovery by a super user (issue #635)

- **Who has which factor:** `AdminUser.twoFactorKinds` (the town people list) and
  `PlatformPerson.twoFactorKinds` (the console) list the kinds (`passkey`, `totp`, `email`). They
  never show a label, a date or a secret. The town list reads `ListTownFactorKinds` inside the
  town transaction, so RLS keeps it to the town.
- **Remove every factor** (`POST /admin/platform/people/{id}/two-factor/remove { reason }`,
  `compliance.RemoveAllFactors`): for a person who lost every factor. The super user confirms who
  the person is outside the app first and writes how (5 to 500 characters, else `400` on
  `reason`). Never the own account (`403`). A person with no factor answers `409`. One transaction
  removes the factors, the recovery codes, the email codes and the failed attempts. It writes
  `platform.account.two_factor_removed` to `platform_audit_log` with the reason and the kinds, and
  `person.two_factor_removed` to the Logbook of each town of the person, without the reason. Then
  every session of the person ends and the person gets an email.
- **Policies from the console** (`/console/platform/two-factor`; `GET /admin/platform/two-factor`,
  `PUT /admin/platform/two-factor/{tenantId}`): the same two switches as the town page. A change
  writes the town's `admin_audit_log`, `platform_audit_log` and the town's Logbook in one
  transaction (`saveTwoFactorPolicy`, shared with the town route).

### Passkeys (issue #633)

Code: `internal/auth/two_factor_passkey.go`, `internal/api/passkey_handlers.go`,
`web/src/auth/passkey.ts`. The library `github.com/go-webauthn/webauthn` does every check of a
ceremony (challenge, origin, RP ID hash, signature, flags). The browser uses
`@simplewebauthn/browser`. No migration: `identity_factors` already has the passkey columns.

- **Passkey domain:** the RP ID is the host name of `PLATFORM_HOST` (`pierkeeper.com` on
  production, `staging.pierkeeper.com` on staging, the preview host on a PR environment). It is
  never a parent domain, so a staging passkey never works on production. The only origin is
  `https://<PLATFORM_HOST>`. Outside Railway, a `localhost` host also allows `http://` for local
  development. A Railway deployment never allows `http://`. A bad `PLATFORM_HOST` stops the
  server at start (`auth.SetPasskeys`). There is no new variable.
- **Every ceremony requires user verification** (face, fingerprint or device PIN). The server
  also checks the UV flag itself. Registration asks for a discoverable credential
  (`residentKey: required`) and excludes the passkeys of the person. No attestation.
- **Ceremony data** stays in the server session (`tf_passkey`) for 5 minutes. It names its use
  (add, second step, sign-in, check) and the person, and the server removes it at the first
  finish, also when the finish fails. A new sign-in clears it.
- **Routes:**
  - Add (My profile, behind the same gate as other factor changes: a recent check, no
    impersonation, CSRF): `POST /me/two-factor/passkey/setup`, then
    `POST /me/two-factor/passkey { credential, label? }`. The same rules as an authenticator:
    security email, the other sessions sign out, the first strong factor makes recovery codes,
    and only a first factor counts as a strong check.
  - Second step after the password: `POST /auth/two-factor/passkey/options` (only the passkeys
    of the pending person), then `POST /auth/two-factor/passkey { credential }`. `passkey` is the
    first method in `TwoFactorChallenge.methods` and in `checkMethods`. The code route refuses
    `method: passkey` before an attempt counts.
  - Sign in with only a passkey: `POST /auth/passkey/options` (no allowed list), then
    `POST /auth/passkey { credential }`. The server finds the person by the credential id, and
    the user handle (the 16 bytes of the identity id) must name the same person. A passkey of no
    person, or of an account that is not active, answers `401` with `field: "passkey"`.
  - Recent check: `POST /me/two-factor/passkey/check/options`, then
    `POST /me/two-factor/passkey/check { credential }`. It raises the session to a strong check.
  - Remove: the shared `DELETE /me/two-factor/factors/{factorId}`.
- **Strength:** each passkey success gives a **strong** session or check.
- **Lockout:** a failed check of a known person counts toward the shared lockout (5 failures,
  15 minutes). For a sign-in with only a passkey, the server counts only when the credential id
  belongs to an active person; an unknown passkey counts toward nothing.
- **Signature count:** the server saves the count and `last_used_at` with a compare-and-set. A
  count that does not go up (when the stored or the new count is not 0) is refused as a possible
  copy of the key, logged with `slog.ErrorContext`, and counted as a failure. Synced passkeys
  send 0 and are not checked.
- **A password reset removes every passkey.** A password set with the emailed set-password
  token (`auth.Service.SetPasswordFor`, `POST /auth/set-password`, for a reset and for a
  console "send password email") removes all passkeys of the person in the same transaction.
  Reason: a passkey signs in alone, and a person with no factor can add one with only the
  password. The other factors stay; when no factor is left, the recovery codes go too. The
  server writes `auth.passkeys_removed_on_reset` with the count and sends a security email.
  The email about a new passkey tells the person to reset the password if they did not add it.
  A super user who types a password in the console (`compliance.Service.SetPassword`) does not
  remove passkeys: the super user acts after a check outside the app, and the removal of
  factors by a super user is a separate action.
- **User handle first:** for a sign-in with only a passkey, the server checks that the user
  handle names the owner of the credential, and that the account is active, before an attempt
  counts. A stranger who knows a credential id cannot lock the person out.
- **Known limit:** the server removes the ceremony data at the first finish, but scs saves the
  session at the end of each request. Two parallel requests on the same cookie can both finish
  one ceremony. This needs the cookie and a valid signature, and it gives no new access. If it
  is ever needed, the fix is a single-use challenge in the database.
- **Refusals:** each refusal is `ErrorResponse { message, field }` with `field: "passkey"`,
  `"label"`, `"method"` or `"recentCheck"`.
- **Web:** the sign-in page has "Sign in with a passkey", and the second step and the
  "Confirm it is you" step offer `Passkey`. My profile has "Add a passkey" with an optional name.
  When `window.PublicKeyCredential` is missing, the pages hide every passkey control.

## Self-service account merge (issue #55)

A signed-in person can merge a second account into their active account on `/account/profile` (`web/src/account/MergeAccountPanel.tsx`).

- **Email storage (`migration 0155`):** `identity_emails` stores each primary email and verified alias. `GET /auth/emails` returns these addresses for the signed-in account. Any verified address resolves sign-in and password resets to the surviving identity.
- **Start (`POST /auth/merge/start`):** The user enters the other account's email address or phone number. The server sends a 6-digit code via `email.Render` or `auth.SMSSender` and stores SHA-256 hashes in `identity_merge_challenges`. When SMS is unconfigured, phone requests return `400` on `identifier`.
- **Verify (`POST /auth/merge/verify`):** The server checks the 6-digit code with a 5-attempt limit. It returns a 15-minute merge token, town summaries, record counts, and profile conflicts.
- **Execute (`POST /auth/merge/execute`):** One atomic transaction locks both `identities` rows in UUID order, applies conflict choices, and moves emails as verified aliases. It moves global vessels, policies, documents, and per-town `users` records across all towns under RLS, clears conditional permits when complete, and deletes the second identity.
- **Logbook links.** In each town with both accounts, the merge transfers person links and activity tags to the account that stays open. If both accounts have a link to one entry, the merge keeps one link. It keeps the role of the primary account when both links have a role. Logbook writes and account merges lock the affected identities in the same order before they change person links.
- **Audit and Logbook:** Each merge writes `auth.account_merged` to `platform_audit_log` and records `person.accounts_merged` in each active town's Logbook.
- **Session safety:** The server destroys all sessions of the closed account after commit and rejects merges during impersonation (`403`).
