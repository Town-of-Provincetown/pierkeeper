# Non-negotiable conventions (full text)

> Moved from `AGENTS.md` on October 26, 2026, without changes except one: convention #12 now also names these files. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Non-negotiable conventions

1. **OpenAPI spec first.** Change `openapi/openapi.yaml`, then regenerate BOTH ends
   (`make generate`). The contract never drifts. Go: oapi-codegen → `internal/api/gen.go`.
   TS: openapi-typescript → `packages/core/src/generated/schema.ts`, run from `tools/codegen`
   (it needs the TypeScript 6 compiler API; see "Toolchain versions").
   The `go:generate` line in `internal/api/doc.go` and CI pin the version of oapi-codegen. It must match the runtime dependency (`github.com/oapi-codegen/runtime` in `go.mod`); move them together. See "Toolchain versions" in [development.md](development.md#toolchain-versions).
2. **sqlc is the DB boundary.** Write raw SQL in `queries/`, run `sqlc generate`. No
   ad-hoc stringly-typed SQL in handlers.
   `make schema` also redraws the Schema page (`/console/schema`, Engine Room). The script
   `web/schema-map/schemaMap.ts` reads `backend/internal/db/schema.sql` and
   `web/schema-map/words.json`, and writes `web/src/schema/diagram.json`. The words say which box
   each table is in, and the verb of each line. A new table, or a new link between two boxes,
   stops the script until it has words: give it a box, or put it in `notShown` with a reason.
   Put a table in a box only when people can use it on a screen. A line without `main` shows in
   the words of a box and not in the diagram. `web/src/schema/schemaMap.test.ts` checks this.
   The `counts` of a box name the numbers from `GET /admin/schema/counts`
   (`backend/queries/schema_counts.sql`). Each number follows the rule of its list page, for the
   authority in the address only. When a list page changes what it counts, change that query too.
   The script also writes `platformDiagram.json` for Superusers (`/console/platform/schema`). In
   `words.json`, `platform`, `platformBoxes` and `platformLines` hold what is different there.
3. **Every tenant-scoped table carries `tenant_id`** and has RLS enabled + forced.
   Treat any unscoped tenant access as a defect.
4. **The tenant comes from the resolved URL path only.** Never from a client-supplied id,
   header or body. `tenancy.PathResolver` reads the first path segment (`/<slug>/...`), finds
   the tenant with that slug, and strips the segment. `tenancy.Middleware` runs it once and
   puts the tenant in the request context. A segment in `tenancy.Reserved` (mirrored in
   `web/src/tenant/reserved.ts`) is never a slug. Handlers read the tenant with
   `tenancy.FromContext`. They MUST NOT read the `Host` header or the URL path. For a link,
   use `tenancy.LinkBaseFromContext` (built from `PLATFORM_HOST`, never from the request).
5. **Two-layer scoping.** App-layer queries run inside `db.Store.WithTenantTx`, which
   sets a transaction-local `app.current_tenant_id`; Postgres RLS is the backstop.
   The runtime DB role (`harbor_app`) is **non-superuser / NOBYPASSRLS** — never run
   the app as a superuser, or RLS is silently bypassed.
   **A request never needs a town record.** A person is signed in or out. The internal
   per-town record (`users`) is created when the person first acts in a town. A missing record
   gives an empty answer or creates the record; it is never a 401. 401 means no session. A
   Superuser has standing town-admin access inside any town without a `users` row, and each change
   records `*_identity_id` for the audit and activity trails (`IsAdminHere`, test
   `auth/identity_test.go`). Guard test: `auth/no_record_refusal_test.go`. A query that shows or sends an email reads
   `identities.email`, never `users.email` (guard test `db/users_email_guard_test.go`).
6. **Server is the source of truth** for spatial validation, authorization, and money.
   The client may preview/optimize UX but never decides these.
7. **Explicit state machines** for lifecycles (applications, payments) — no boolean soup.
8. **Security:** strict CORS, API key for programmatic access, validate/sanitize all
   input, permitted params only.
9. **Verbose and checkable beats clever and implicit.** A refusal must say WHAT was
   wrong: endpoints that validate a body return **`ErrorResponse { message, field }`** on
   400 (see `inputError`/`fieldPtr` in `internal/api/permit_handlers.go`), and
   `web/src/lib/apiCall.ts` prefers the server's message over the generic
   "Something went wrong" — `serverMessage`/`serverField` pin it to the named input.
   `apiCall` passes the **error** body to `onError` (openapi-fetch parses a non-2xx body
   into `error`, not `data`) and surfaces a **plain-text** body too. Returning a bare bool
   from a validator collapses every distinct rejection into one useless sentence; don't.
   **The generated strict-handler wrapper has its OWN error paths** — `NewStrictHandler(
   server, nil)` defaulted both to `http.Error(w, err.Error(), …)`: plain text, no log. A
   body that wouldn't bind (400) or any handler error (500) therefore reached the browser
   unparseable AND left no server-side trace, making every 500 in the whole API
   undiagnosable. `router.go` now uses **`NewStrictHandlerWithOptions`** with
   `RequestErrorHandlerFunc`/`ResponseErrorHandlerFunc` (plus the path/query
   `ErrorHandlerFunc`) that **log method + path + cause** and answer with the same
   `ErrorResponse` envelope via `writeAPIError`. Binding failures echo the rejected input
   (it's the caller's own); handler errors log detail but return a generic message so
   internals don't leak.
   See **"Error reporting + observability"** for the full framework — extend it rather than
   adding a parallel mechanism.
   **`GET /api/v1/health` checks its dependencies** — a trivial DB query AND
   `postgis_version()` — and returns **503** `{status, database, postgis, detail}` (plus a
   server log) when either fails. It used to return a hardcoded `"ok"`, which let a total
   PostGIS outage look green for hours while every map/permit/application read 500'd. A
   check that touches nothing verifies nothing. Railway checks this path before a new version
   gets traffic (`healthcheckPath` in `.railway/railway.ts`). A 503 stops the deployment, and the
   previous version stays online. Optimize for compile-time and
   query-time verification (strict Go, type-safe SQL, typed contract).
10. **Branding is data, never code.** Per-tenant name/colors/logo come from tenant
    config; no tenant identity is hardcoded in a component.
11. **Audit admin mutations** from the start (municipal/government product).
12. **Keep the instructions current.** Read the [guide for the area](../../AGENTS.md#where-everything-else-is) before editing. If the request, guide and code disagree, flag the conflict. Check the tests and recorded decisions. Ask the user if the intent remains unclear.
    - Update the existing guide with changes to behavior, architecture, conventions, commands, migrations, schema, API, environment, configuration or roadmap. Correct other stale guidance in that area when the evidence is clear. Consolidate duplicate instructions in the existing guide. Update the [README](../../README.md) when setup or commands change for users.
    - Include these updates in the same change. For a [rule file](../process/git-and-release.md#rule-files), open a linked pull request with the code pull request. Both must merge before the work is Done.
    - Preserve past decisions, reviews and incident reports. When a decision changes, record the new decision and link it to the one it replaces.
13. **Every page sets a title.** New web pages MUST call `usePageTitle("…")`
    (`web/src/usePageTitle.ts`) as their first hook — it sets `document.title`,
    suffixed with the municipality name on a tenant host (else "PierKeeper"). A page
    without a title is unfinished. Link-preview decoration (favicon + Open Graph /
    Twitter `<meta>` + the `og-image.png`) lives in `web/index.html` + `web/public/`;
    the Go SPA handler (`internal/webui`) rewrites the title/description **per host** and
    **per path** so a shared link previews *where it leads*. It maps `r.URL.Path` to a
    page title + description via a `routeMeta` table (in `internal/webui/embed.go`)
    mirroring `web/src/App.tsx`'s routes — titles are the pages' `usePageTitle` strings,
    and dynamic `:id`/`:slug` detail routes collapse to their list title (static, no DB
    lookup) — so e.g. `/account/vessels` previews as "My vessels · Provincetown". The
    **root** `/` keeps the per-host marketing title ("Provincetown Harbor — moorings &
    permits"); **unknown paths** fall back to it; the **apex** (no tenant) uses
    `· PierKeeper`; `og:url` is the actual deep link (rebased to the request origin).
    **Maintenance:** when web routes are added/renamed, update `internal/webui`'s
    `routeTable` to keep it in sync with `App.tsx` + `usePageTitle`.
    The `og:image` itself is **generated per municipality** (name + brand color) at
    request time by `internal/webui/ogimage.go` (pure-Go `fogleman/gg` + embedded Go
    fonts — works in the distroless image), cached in-memory; the apex serves the static
    `og-image.png`.
14. **Transient feedback uses the flash system; persistent states stay inline.** Web pages
    surface *transient action results* (saved / couldn't save / load failed) via
    `useFlash()` (`web/src/flash/FlashProvider.tsx` — a portal-mounted top-center stack;
    success/info auto-dismiss ~4s, errors persist, click/× to dismiss; `FlashProvider`
    wraps the app in `App.tsx`). **Persistent/terminal states stay inline** — confirmations
    that replace a form, not-found bodies, **drawing instructions** (`AdminHarbor`'s `hint`),
    missing-token/verify states (the auth `Notice` component), and placement `reasons`. Forms
    show **field-level** errors via `web/src/lib/formErrors.tsx` (`useFormErrors()` +
    `fieldBorder()` + `<FieldError>`) — a red border + message per input, scroll-to-first
    on submit, plus a summary flash (see `AdminPermitTypes` as the reference). The permit-types
    editor has a **"Permit types / {name}" breadcrumb** for single ↔ all navigation.
15. **Reuse existing rules.** Find where the application makes the same decision. For example, a list and its export must agree on which records match a filter. Keep similar calculations separate when they follow different rules.

    Reuse the implementation when the rules agree. You may extract a shared rule within the task. Test the existing behavior before you refactor. Test both uses afterwards. Avoid abstractions for possible future uses.

    You may simplify code you already need to change. Examples include clearer names, less duplication and shared test setup. Preserve behavior and every test case and assertion. Verify each improvement separately. Propose larger cleanup separately if it would make the feature harder to review.

    Use the shared shell for pages. Reuse components from [`web/src/ui`](../../web/src/ui) such as `PageShell`, `TextField`, `Button`, `Card`, `SaveStatus` and form sections. Use existing helpers for repeated logic. Examples include `format` for money and dates, `slugify`, `apiCall` and `useAutosave` in [`web/src/lib`](../../web/src/lib). The backend has [`internal/slug`](../../backend/internal/slug) and [`internal/pgerr`](../../backend/internal/pgerr). **Use the generated API types** from [`@harbor/core`](../../packages/core) in the web app. Never redefine them or cast request bodies with `as never`. Both bypass the API contract.
    **CRUD list→detail pages** use the shared master-detail convention, defined once:
    **`web/src/lib/useListDetail.ts`** (`{ key, isOpen, open, returnToList }` keyed on the route
    param) + **`web/src/ui/RowLink.tsx`** (whole-row click → the detail URL; `actions` sit outside
    the link). The convention: a row click opens the item (edit for editable entities, a **view** for
    non-editable ones like users); every detail has back-to-list nav (`PageShell.backLink` or a
    breadcrumb); a **single-form Save returns to the list** (`returnToList()`), while **multi-section
    detail pages save in place** (Municipality's branding/domains/invite). Reference: `AdminPermitTypes`
    (edit), `PersonPage` (view). Map workspaces + boater views are exempt.
    **One view per kind of data, in both contexts.** A person's data (profile, vessel,
    insurance) renders through **`web/src/people/`** — `ProfileForm` (one form: no `userId` →
    `PUT /me/profile`; with `userId` → an admin's `PUT /admin/users/{id}/profile`),
    `ProfileSummary`, `VesselCard`, `InsuranceSummary`/`InsuranceCard`, and the pure
    `display.ts` formatters — plus the shared `ui/DetailRow`. The personal pages, the user admin
    page and the permit record all use them; do not write a second vessel or profile view.
    **A record's facts use `ui/DetailGrid` + `DetailItem`** (a label ABOVE its value, two
    columns from `sm` up, an optional quieter `sub` line), not label-left/value-right rows,
    which force the eye across the card for every line. Dates show as "Sep 29, 2026" via
    `formatDay`/`formatPeriod` (`lib/format.ts`; read as a calendar day, never shifted by the
    time zone), never as raw ISO or with seconds.
16. **Sensitive data is never stored in the clear.** Passwords are **argon2id**
    (`internal/auth/password.go`); set-password/reset tokens are persisted as `token_hash` via
    `HashToken` (`internal/auth/tokens.go`) — the raw token only ever lives in the emailed link,
    never the DB (there's a test asserting this). Session cookies are opaque, host-scoped, and
    Postgres-backed (`scs`). Any new secret/credential/token follows the same rule: hash (or, when
    reversibility is genuinely required, encrypt) — never plaintext. Secrets live only in env/Railway
    vars, never git.
17. **All code ships with tests.** Every change — front and back end — includes tests as part of the
    same change; untested code isn't done. **Backend:** Go tests (`go test ./...`), integration tests
    against a real PostGIS via `internal/testutil` (the cross-tenant isolation test is the gate); new
    migrations get a down-reversibility test. **Frontend:** **integration tests**, not component unit
    tests — render a page with its real providers (`renderWithProviders`), mock the API with **MSW**,
    and assert on accessible roles/text with **React Testing Library** (RTL nudges accessible markup).
    Runner is **Vitest** (`pnpm --filter web test`). Use the `waitFor` pattern: wait for content to
    appear (spinner gone) before interacting or asserting. Unit-testing individual components is
    discouraged (low value, high maintenance). Run `go test ./...`, `pnpm --filter web test` and `pnpm --filter web build` for the full check.

    **Test the result where people use it.** Check the [other uses of a record](#other-uses-of-a-record) with realistic, invented data. Use the actual interfaces where possible. Check that any mock matches the server response. Extend the nearest test for the most consequential interaction. For example, file a report and then correct an entry. The Logbook must show the correction. The filed report must keep the original text.

    **Show that the test detects the mistake.** For a bug, run the regression test before the fix. For other [risky behavior](../process/lifecycle.md#agent-review-of-risky-changes), reproduce a plausible mistake in a disposable copy. Use an earlier revision only if the test can exercise that behavior. Confirm that the expected assertion fails. A missing feature or a build failure proves nothing about the assertion. Run the same test on the correct code. Report both results. Keep [sensitive findings private](../process/lifecycle.md#agent-review-of-risky-changes). If you cannot show the failure, tell the maintainer what blocked the check.

    **The wait budget is set centrally, and 1000ms is not enough.** Testing Library's default
    `findBy*` timeout is 1s, but these are INTEGRATION tests: each mounts a page with its real
    providers and waits on an MSW round-trip, so on a quiet machine the median test already runs
    ~680ms with a p90 of ~1.4s. The suite therefore sat ON the default, and any load — a second
    suite, a database, a busy laptop — pushed a RANDOM subset over it. That produced failures
    that moved between files run to run (AdminFinances, Municipalities, PermitRecord, InvoicePage,
    Harbor nav) and passed when run alone, which is the signature of too tight a budget, NOT of
    broken pages. `src/test/setup.ts` sets `configure({ asyncUtilTimeout: 5000 })` and
    `vitest.config.ts` sets `testTimeout`/`hookTimeout` to 15000 (a test must outlive the longest
    wait inside it, or it dies before the useful "Unable to find X" + DOM dump is printed).
    This hides nothing: a wait ends the moment the element appears, so a passing test costs no
    extra time, and an element that never renders still never renders. **Do not "fix" a moving
    failure by retrying it or by adding a sleep** — measure the durations first.
    **Changed lines are measured too.** CI's diff-coverage step (`backend/cmd/diffcover`) fails a push or pull request when less than 80% of the executable lines it adds are covered by tests. The total floors stop coverage from falling; this stops new code from shipping untested while old code carries the total.
18. **A saved form must show it, not only flash it.** A flash disappears, and it leaves
    the form looking exactly as it did before, so the person cannot tell later whether the
    change was kept. Every form therefore changes state on success, by kind:
    - **Edit panels** (all edit-in-place forms and map editors, including `AdminHarbor`, `InventoryShapeEditor`,
      `InventoryNodePanel`, `InventoryTraitsEditor`, `AdminFinances`, `AdminProducts` edit mode,
      `CustomerAccountSection`, `AdminMenu`, `AdminPermitTypes` edit mode, `AdminVesselTypes` edit mode,
      `AdminProfileFields`, `ProfileForm`, `PersonContactSection`, `VesselForm` edit mode, `PolicyForm`
      edit mode, `VesselPhotos` captions, `Municipality`, `MunicipalityTown`, `TrackerItemPage`, `Timeline`
      comment edits, `ProgramPage`, and `OffboardingPage`): use `useAutosave` (`web/src/lib/useAutosave.ts`)
      and `SaveStatus` (`web/src/ui/SaveStatus.tsx`). Text, URL, date, and number fields save after 800 ms
      or on blur. Selects, checkboxes, radios, color pickers, map pins, and dragged map shapes save at once.
      `SaveStatus` shows `Changes waiting to be saved`, `Saving…`, `Saved ✓`, or an inline error with `Retry`.
      Clicking `Done` flushes pending edits before closing the panel. If validation or the save fails,
      the panel stays open and shows the error.
    - **Add, create, or consequential actions** (New invoice, Add a policy, Add a boat, Record the review):
      use an explicit action button that names the action, never `Save`. Add or create forms collapse and
      show the new item in the list.
    - **Single-form detail page**: return to the list (`returnToList()`, convention #15).
    Do not leave a form unchanged after a successful save.
19. **Never nest a `<form>` inside another `<form>`.** HTML forbids it: a real browser's
    parser DROPS the inner form, so its `onSubmit` never fires and its submit button posts
    the OUTER form instead. React renders the nesting happily and **jsdom does not
    reproduce the parser fixup**, so clicking through in a unit test passes while the
    feature is broken in production — the inline vessel form inside the Apply form looked
    like it saved a boat while actually submitting the application, and `PolicyForm` inside
    `VesselForm` had the same latent defect. A form component that can be embedded takes an
    **`embedded`** prop and renders through **`web/src/ui/FormShell.tsx`** (a `<div>` when
    embedded, the submit button switching to `type="button"` + `onClick`); `VesselForm` and
    `PolicyForm` both do. Because jsdom can't catch the nesting by behavior, assert the
    structure directly — `expect(document.querySelectorAll("form form")).toHaveLength(0)` —
    which is the ONLY form of this check that fails on the bug.
20. **Navigation lives in one place: `web/src/nav/`, in two separate areas.** `AppLayout` is
    the layout route that frames EVERY page (`App.tsx`). The **resident area** has a sea-green
    top bar (`ResidentBar`): the municipality name (→ the map), **Map · Available · Apply · My permits**,
    a **balance button** (what the person owes here, → `/account/payments`; see "Payments page"), and an account menu (**My account · Payments · Messages · My profile · My vessels · My insurance · Sign out**). A visitor
    sees **Sign in · Create account**. An admin also sees a dark **Manage harbor** button
    with the open-applications count; it is the only door into the admin area. The **admin
    area** (every `/console/*` path) has an ocean blue bar (`AdminBar`, "{municipality} · Management Panel",
    **← Exit admin** back to the map, or to the chooser at `/towns` in the platform console, Sign out) and a side menu (`AdminSidebar`, a drawer on
    a phone) grouped **Helm Station** (Logbook first, Issue a permit, Sell a Product [requires `sales.record`],
    Review Applications [the combined queue/waitlist/permit destination], Send Messages [every admin reads conversations;
    sending to groups requires `messages.send`]), **Manifest** (one named record index per inventory tree,
    Accounting, People, Vessels), and **Engine Room** (Harbor settings, Finances, Permits,
    Manage Products, Set up Vessels, Edit Applications, Schema), plus **Platform**
    (Municipalities) for a platform super-admin at the root. The Management Panel chip and side menu identify the admin area.
    `OceanBar` shares decorative waves between both bars, with styles in `AdminNav.css`.
    The resident bar uses a sea-green gradient. The Management Panel keeps its ocean blue gradient.
    Resident links and the account button use light text. The active link has a translucent white background.
    Below 1024px, the resident links and account actions move into a labeled mobile menu.
    Decorative inline SVG waves scale across the 56px top row and ignore pointer input.
    The waves remain static and stay outside the accessibility tree. The header keeps notification menus visible.
    On phones, the Admin badge sits below the municipality name. Notifications anchor to the bar to stay inside the screen.
    The links are data in **`nav/navLinks.ts`** (`RESIDENT_LINKS`, `ACCOUNT_LINKS`,
    `ADMIN_GROUPS`, `PLATFORM_GROUP`); add a page's link there, never in a page.
    **The URL decides the context, never who the viewer is.** If you are in the admin area
    you get admin data; if you are in your personal area you get your own data; a click
    never moves you between them by surprise. `navAreaForPath` picks the area from the path
    (`/console/*`, and the old `/admin/*`, = admin), and the only override is **`useNavArea("none")`** (`Landing`, which
    has its own header; the layout keeps the page at one position in the tree, so hiding the
    bar never remounts it — a test asserts this). A record reachable from both sides has TWO
    URLs: `/permits/:key` + `/invoices/:id` (personal) and **`/console/permits/:key`** +
    **`/console/invoices/:id`** (admin; `<PermitRecord mode="admin">` / `<InvoicePage mode="admin">`). Admin
    pages link to admin URLs, personal pages to personal URLs. At a personal URL, an admin who
    is not the holder gets a notice ("This record belongs to …") and an explicit **"Open it in
    the admin view →"** link, never the admin data. The admin invoice view has no payment
    controls; it shows the shared harbormaster actions (`InvoiceAdminActions`). **Mail follows the same rule:**
    a harbormaster's email links to an admin URL (e.g. the failed-bank-payment notice →
    `/admin/invoices/{id}` via `adminInvoiceLink`, which redirects to `/console/invoices/{id}`), the holder's to the personal one. Pages do not render "Back to map" or "Home" links any more;
    `PageShell.backLink` is only for a real parent (a detail page back to its list). The
    map page (`Harbor.tsx`) fills the space under the bar (`absolute inset-0` inside the
    layout's `relative flex-1` content box); its floating panel keeps only the map actions.
    Older sections below that say "the Harbor admin overlay" or "the boater overlay" now
    mean the admin side menu and the resident bar. Test: `nav/AppLayout.test.tsx`.
    Admins select **Arrange menu** in the side menu footer to reorder all visible links across sections.
    `nav/AdminMenu.tsx` supports mouse and touch dragging, arrow keys, Home/End, Done, and Restore default.
    Arrange menu and the editing controls share a fixed footer. The links scroll above the footer.
    Moves and Restore default save at once to the current global identity through `PUT /admin/navigation`, and show `SaveStatus`.
    Helm Station, Manifest, Engine Room and Platform headings remain visible in saved layouts and during arrangement.
    Each heading has a drag handle that moves the entire section. Links can move within or between sections.
    Empty sections remain as drop targets. Arrow keys and Home/End move headings and links.
    `nav/adminMenuLayout.ts` reads and writes the layout. Section markers precede their links.
    `section:work` and `section:setup` keep their stored identities after the heading renames; `section:cargo` remains the stable marker for Manifest (formerly Cargo Hold).
    Migration 0095 raises the preference bound to 4096 entries for dynamic trees and four headings.
    The API accepts four-marker layouts, legacy three-marker layouts and legacy link-only orders.
    Existing customization retains placement; missing sections and destinations receive application defaults.
    Helm Station uses navy briefcase icons; Engine Room uses teal sliders; Manifest uses teal list icons;
    Platform uses purple building icons and a divider. Moved links retain their original section description and icon.
    Saving changes only `identities.admin_navigation_order` for the current identity; it cannot alter application defaults.
    Empty restores defaults. `/auth/me` returns the layout, shared across sign-ins and municipalities.
    Tree entries use `inventory:<municipality slug>:<root UUID>`, preserving placement through tree name and slug edits.
    Only current municipality tree links render. Other municipalities' saved entries stay hidden and retain placement.
    Saving validates current tree roots inside `WithTenantTx`; foreign tree entries may only be retained from this identity's stored order.
    Removed current trees disappear and are pruned on the next layout save. New trees appear in Manifest by default.
    `AdminSidebar` refreshes roots on route changes, window focus and successful inventory mutations through the shared API client.
    Failed root reads retain known links, explain the failure, and disable arrangement until a successful refresh.
    The one Permits entry in Engine Room opens the permits and, on its Locations tab, every location (issue #279); it is there also when no location exists. Existing permission filters and notification badges apply.
    Changes write an audit entry and `person.navigation_updated` feed activity in the current municipality.
    Apex changes write the platform audit log. The API requires an admin session and CSRF.
    **One page per kind of record, with a `mode`.** The permit record is ONE page,
    **`web/src/record/PermitRecord.tsx`** (`mode="personal" | "admin"`), not a boater page
    plus an admin page: routes `/permits/:key` (personal), `/console/permits/:key` and
    `/console/applications/:id` (admin). It reads `GET /permits/view/{key}` in both modes; the
    admin mode also reads `/admin/applications/{id}`, `/admin/permit-types`,
    `/admin/profile-fields` (and `/map` for a mooring). Shared sections render once
    (`RecordHeader`, `RecordDetails`, `OutstandingRequirements` — editable only for the holder,
    and **`RecordHistory`**); each mode adds its own: personal → `ReviewYourInfo`,
    `LocationMap` (a `HarborMap` thumb), `RenewPanel`, `RecordCost`; admin → `AdminReview` (decision + placement
    map), `RecordPermitPanel` (permit number, revoke/refund, invoices), `ApplicantCard`
    (profile via the shared `people/ProfileForm`), `VesselCard`.
    **`RecordHistory` is ONE section for the correspondence, the activity and the email
    delivery** (they were three: `RecordThread`, `ActivityList`, `EmailActivity`). It renders
    `PermitView.activity` as one conversation, **oldest first**, with the reply box
    (`ThreadComposer`: personal → reply; admin → Send / Request info) at the bottom. A message
    shows in full; status/payment/refund/email entries are one line each. The server composes
    it: `composeActivity` takes the messages too, and **a message and the email that delivered
    it are ONE entry** (`kind=message`, `body`, and — admin only — the email's `EmailRecord` on
    `email`, drawn with `EmailStatusTimeline`); that email is not listed again. An email with
    no message is its own entry (admin: its `email` record + timeline). The admin view adds
    filter chips (All · Messages · Status · Payments · Emails; Emails also shows a message an
    email delivered). The holder reads no delivery records and no filters. `RecordThread` is
    now only the compact thread under an application card on `MyApplications`.
    `AdminApplicationDetail.messages`/`emailActivity` are still served but no page reads them.
    The old `PermitShow`, `ApplicationWorkspace` and `account/ApplicationThread` were deleted;
    older text that names them means the matching mode of `PermitRecord`. Tests:
    `record/PermitRecord.personal.test.tsx`, `record/PermitRecord.admin.test.tsx`.
    **A person follows the same pattern:** ONE page, **`web/src/people/PersonPage.tsx`**
    (`mode="personal" | "admin"`): **`/account`** ("My account", first in the account menu) and
    **`/console/users/:id`** (it replaced `AdminUserDetail`). Both render a header
    (`PersonHeader`: name, email, and three figures — active permits, in progress, balance due),
    **Permits & applications** (the shared `RecordCard`, type-first), **Invoices**, **Profile**,
    **Vessels**, **Insurance**. Admin adds ONLY admin detail: role / account status /
    verification badges, Deactivate/Reactivate, the profile edited in place (`ProfileForm`
    with `userId`), the invoice rows WITH their actions (`InvoiceRow`), and admin links on
    every card (`buildRecords` → `/console/permits/…`). Personal links to the person's own pages
    (`/permits/…`, `/invoices/…`, `/account/profile`, `/account/vessels`, `/account/insurance`;
    paying and replying stay on My permits). The admin mode reads ONE customer through optional
    filters: `GET /admin/applications?userId=`, `GET /admin/permits?holderUserId=`,
    `GET /admin/invoices?holderUserId=` (`sqlc.narg`; unset = the whole municipality, so the
    console and the action items are unchanged). The admin `GET /admin/charges` also carries
    `holderUserId`/`holderEmail`/`holderName`, so the Payments tab names (and links) whose
    charge each line is. **Tabs** (the shared `ui/Tabs`, with counts): records → **Pending**
    (an application in progress, or a permit with money owed / no number / a conditional
    profile / a failed payment) · **Active** · **Expired** (expired or revoked permits, rejected
    or withdrawn applications) — a record can be in two (an active permit with money owed is
    Active AND Pending); the page opens on Pending when anything is pending. Invoices → **Due** ·
    **Paid** · **All**, opening on Due when something is due, plus an **issued From / To** date
    filter that narrows every tab. **Year fields** (four digits; shorter keeps everything):
    **Permit year** keeps records whose term touches that year (`recordInYear`: a Sep 2026 –
    Mar 2027 permit is in 2026 AND 2027, no expiry = every year from its start, an application
    with no term uses its reference year; `HMRecord` carries the raw `periodStart`/`periodEnd`
    for it); **Invoice year** is a shortcut that fills the From/To dates with Jan 1 – Dec 31
    (`yearRange`), which stay visible and editable. Tab counts follow the filters. The rules are
    pure in `lib/personFilters.ts` (tested).
    charge each line is. Tests: `people/PersonPage.{admin,personal}.test.tsx`,
    `internal/api/person_filters_e2e_test.go`.
    **The invoice follows the same pattern** in **`web/src/invoice/`**: ONE page,
    `InvoicePage` (`mode="personal" | "admin"`; `/invoices/:id` and `/console/invoices/:id`) —
    personal pays (card or bank, whole or part), admin shows `InvoiceAdminActions` (record a
    payment, void, resend, refund) and no payment controls. `InvoiceRow` (the Payments tab and
    the permit record's invoices) links to `/console/invoices/:id` and renders the SAME
    `InvoiceAdminActions`, so an invoice is managed one way everywhere. `InvoiceStatusBadge`
    lives there too. The old `pages/InvoiceShow.tsx` was renamed to `invoice/InvoicePage.tsx`.

21. **Every interaction goes in the live feed.** The harbormaster's Logbook page
    (`/console/activity`) shows everything that happens in the municipality as it happens. A
    change that adds a NEW kind of interaction (a new action by a resident, a staff member or
    the system: for example, a deputy uploading photos of vessels before a storm) MUST, in the
    same change: add the kind to `feed.Kinds` (`internal/feed/kinds.go`, with its category and
    `major`/`minor` prominence), call `feed.Record(ctx, q, tid, feed.Event{…})` inside the
    action's own tenant transaction (or `feed.Service.RecordNow` ONLY where the action has no
    transaction for the request's municipality, see "Logbook feed"), and cover it in the
    feed e2e tests — the coverage test fails on a kind that no test writes. People acting are
    `major`; system actions, email status and sign-ins are `minor` (muted, still listed). An
    interaction that is not in the feed is unfinished. **The row commits with the action, but
    a feed write NEVER fails the action:** `feed.Record` runs inside a savepoint
    (`feed.Guard`), and a failed row is logged and dropped. Put the reads that only the row
    needs inside `feed.Guard` too. In tests a dropped row fails the test (the hook in
    `internal/testutil`).
22. **The design system follows the UI.** `docs/design-system/` records how PierKeeper
    looks, reads and behaves: `README.md` (the rules), `information-architecture.md` (the nouns, the areas and the
    navigation, proposed vs actual), `tokens.json` (every color, type
    style, spacing step, radius, shadow and size, each with a usage note) and
    `components/<Name>/README.md` (when to use each shared control). Read the README before
    you change UI. The code is the source of truth: the folder copies values from
    `web/src/ui/`, `web/src/nav/`, `web/src/auth/ui.tsx`, `web/src/map/featureStyles.ts` and
    `web/src/pages/Landing.css`. A change to how one of those looks (a color, a size, a new
    shared control, new copy rules) updates the matching token, component README or rule in
    the SAME change.
23. **Every email uses the shared email design.** `backend/internal/email` (`email.Render`)
    renders every message: a 600px table layout with inline styles (the only layout that
    renders the same in Gmail, Outlook and Apple Mail), the brand name and color, a heading,
    paragraphs, at most one button, and a plaintext part that keeps the button's address.
    Municipal mail uses the municipality's brand; platform mail (alerts, the compliance
    emails) uses `email.DefaultBrand`. Never write an email's HTML by hand.
    `email/template_guard_test.go` fails when a backend file sets `HTMLBody` without calling
    `email.Render` (added November 2, 2026, after the first compliance emails skipped it).

24. **Every error goes to Sentry.** Backend code reports an error that it cannot handle with
    `slog.ErrorContext(ctx, "<area>: <what failed>", "err", err)`. The default logger
    (`internal/errorreport`) writes the line and makes a Sentry issue from it. Never discard
    such an error, and never report it only with `log.Printf` (that reaches Sentry Logs, but
    makes no issue). Stop the process with `errorreport.Fatal`, never `log.Fatal`. An expected
    refusal (a 400, a 403, a 409) is not an error. The browser
    reports through `web/src/lib/sentry.ts`. A test that needs to see the issue uses
    `sentry.MockTransport` (`internal/errorreport/errorreport_test.go`). Details:
    `docs/architecture/observability.md`, item 9 (added December 5, 2026).

25. **A block offers the fix in the same place.** When the server refuses an action because
    of a state that the user can change, the page lets the user change that state in the same
    step. Do not send the user to another page first. The server takes the extra input on the
    same request and makes both changes in one transaction. Without that input, its refusal
    names the input in `field`, so the page knows what to ask. The page shows a refusal on
    that field inline, under the input. Example: the super user page asks for the new backup
    when you remove the program's backup (`replacementId`, `docs/architecture/platform-console.md`).
    A refusal that the user cannot fix (for example "You cannot remove your own role") still
    says why and what to do.

26. **CSV exports use the shared backend writer.** Every CSV index export uses `POST` with the
    [`CsvExportRequest`](../../openapi/openapi.yaml) JSON body and [`internal/csv`](../../backend/internal/csv/export.go).
    The helper checks admin permissions and resolves the town with `tenancy.FromContext`. It runs
    queries inside `WithTenantTx` and validates columns against an allowlist of visible UI columns.
    Unknown columns return `400` `ErrorResponse { message, field }`. The writer streams rows
    without a hard row cap. It writes a UTF-8 BOM, applies RFC 4180 quoting, and prefixes
    leading `=`, `+`, `-`, `@`, `\t`, and `\r` cells. Error logs and Sentry events never include
    customer records. An error after the first row breaks the connection, so the browser never
    saves a short file.
    - **Record.** Before the first row, `csv.Serve` writes one `admin_audit_log` row
      (`records.exported`: the export, the columns, the view, the filter names and the number of
      requested rows) and one minor Logbook row. It never stores the search text. When the
      record fails, the server exports nothing. Set `Records` in `csv.Config` to name the
      records in the Logbook sentence.
    - **Time zone.** The request can hold `timeZone` (an IANA name). A new export formats its
      dates with `Request.Location()`. The web always sends it.
    - **Web.** Give `IndexPage` the `exportCsv` prop. It shows the Export button, **Export
      selected** and the column chooser (`web/src/export/ExportDialog.tsx`). The column keys of the
      list are the keys of the server. Give `filters` (`directoryExportFilters`) when the server
      filters the list, or `matchingIds` when `localDirectory` does.
    - **Background.** `ExportProvider` is above the router (`tenant/ContextShell.tsx`), so an
      export goes on when the person opens another page or town. Closing the tab stops it, so
      the browser asks first. There is no queue on the server.
    - **Full archive.** Harbor settings has a "Full data archive" section. Its button has no
      action yet: a person asks PierKeeper administration (#26).

### Other uses of a record

Before you edit, search for the record’s table, type and endpoint. Follow the reads and writes you find. Use these questions to find connections that the names alone can miss. Skip questions that do not apply.

| When this changes | What to check |
|---|---|
| A link to a person | After an [account merge](../../backend/internal/auth/merge.go), which links should follow the person? Which facts must remain as recorded? Check the [merge queries](../../backend/queries/merge.sql). |
| Removal or restoration | Do [search results](../../backend/internal/search), counts and exports agree on which records to include? |
| A correction | Which version do [linked entries](activity.md), attachments and open forms use? |
| A filed or copied record | Which facts must a [filed report](activity.md) or [invoice](finance.md) keep after a later edit? |
| A list or filter | Does the export contain the same records? Does the action appear in the Logbook when required? See conventions 21 and 26. |
| A view for another role | What can the account holder see? What can staff see? Check both views. |
| A [shared report](../../backend/internal/incidents) | Which text, links and files may the recipient see in another town? |
| An open page or background task | What happens to [live updates](../../web/src/activity/useActivityFeed.ts) or a [pending export](../../web/src/export/ExportProvider.tsx) after another edit, a town change or sign-out? |
