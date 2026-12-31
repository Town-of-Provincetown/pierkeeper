# Architecture overview

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Architecture

```
openapi/openapi.yaml   API contract — SOURCE OF TRUTH, versioned (/api/v1)
backend/               Go module (chi, pgx, sqlc, golang-migrate)
  cmd/server           HTTP server entrypoint
  cmd/migrate          applies embedded migrations
  cmd/diffcover        CI: the share of added lines that tests cover (internal/diffcover)
  internal/tenancy     injectable Resolver, request-context, middleware
  internal/db          pgx pool, WithTenantTx, sqlc output (gen/), migrations runner
  internal/api         oapi-codegen output (gen.go) + handlers + chi router
  internal/config      env config
  internal/testutil    integration-test DB setup (testcontainers | external DB)
  internal/slug        shared slug helpers (Valid / Slugify)
  internal/pgerr       Postgres error helpers (IsUniqueViolation)
  internal/alerts      production alert emails: health monitor, 5xx spike, browser-error spike
  internal/ratelimit   in-memory token bucket per key (the client-error endpoint)
  internal/ingest      async raster-ingest job Service + background Worker (windowed sonar ingest)
  internal/storage     durable upload staging (filesystem | S3) behind a Store interface
  internal/previewdb   loads the demo seed into a Railway PR environment (run by cmd/migrate)
  internal/towns       every New England town: the embedded Census file and its import (run by cmd/migrate)
  internal/raster      GDAL CLI wrapper (gdalinfo / gdal_translate windowing)
  internal/inventory   inventory trees (places a permit sells): pure tree helpers + service
  internal/insurance   reading a certificate of insurance into the policy form (Claude; limits; the pending row)
  internal/workloadid  the server's own OIDC issuer: Claude workload identity federation, no API key
  internal/sales       products, counter sales, customer accounts, billing the accounts
  internal/feed        the live activity feed: the kind catalog, Record/RecordNow, the read
  internal/csv         shared authorized CSV export streaming, formula safety, and column allowlists
  migrations/          ordered golang-migrate *.sql (embedded)
  queries/             raw SQL for sqlc
packages/core/         shared TS: generated OpenAPI types + typed api client
tools/codegen/         runs openapi-typescript on the TypeScript 6 compatibility package (make generate)
web/                   React + Vite + TS + React Router + Tailwind
  src/ui               shared UI primitives (PageShell, TextField, Button, Card)
  src/nav              the app navigation: AppLayout + the resident and admin bars (convention #20)
  src/inventory        the inventory browser, tree picker and admin builder parts
  src/lib              shared helpers (format, geojson+geo(), apiCall, slugify, formErrors)
  src/test             Vitest+RTL+MSW harness (renderWithProviders + MSW server)
docs/design-system/    the design system: brand book, tokens, component guides (convention #22)
docs/designs/          design briefs, one folder per page or feature (README, mockup.html, screens/)
e2e/                   Playwright smoke tests against a deployed site (.github/workflows/smoke.yml)
.github/               CI, security scans, AI review, PR hygiene, smoke tests, Dependabot
```

`packages/core` is the framework-agnostic shared layer (generated types + client +
validation). The web app consumes it today; a future Expo app could too. **No
web-specific UI goes in `packages/core`.** Native (Expo) is deferred until a real
need; do not share the UI layer.

## Multi-tenancy mechanics (the spine)

- Non-tenant-scoped (non-RLS) tables: `tenants` (read before a tenant exists),
  `tenant_slug_aliases` (prior municipality slugs, migration 0131),
  **`identities`** (the global account), **`identity_auth_tokens`**,
  `platform_audit_log`, and the global identity-owned `documents` + `insurance_extractions`. The non-RLS identity tables are read via `store.Queries()`/`WithTx`; a
  cross-tenant `users` read (the chooser at the root) goes through the SECURITY DEFINER
  `identity_memberships()` function (the app role is NOBYPASSRLS). See **Auth (built)**.
- `users` is **tenant-scoped (RLS) AND identity-linked** — the internal per-town person record
  (`identity_id` → `identities`), created when the person first acts in the town. It is not an account.
- **A request never needs a town record.** A signed-in person has an `Identity` with `TenantID`
  set in every town. `HasTownRecord()` is true only when an active `users` row exists. A
  reader or an item route answers a person with no record as a person with nothing there: an
  empty list, a zero balance, or the 404 or 403 that a non-owner gets. 401 means only "no
  session". Only an action that needs a record creates it, through `auth.EnsureTownRecordTx`.
- Tenant-scoped tables: `tenant_id uuid NOT NULL REFERENCES tenants(id)`, plus
  `ENABLE` + `FORCE ROW LEVEL SECURITY` and a `tenant_isolation` policy using
  `current_setting('app.current_tenant_id', true)::uuid` (missing → NULL → 0 rows,
  fail-closed).
- **One host, towns by path (since 2026-11-05).** All towns share one host, `PLATFORM_HOST`.
  A town lives at `/<slug>`, and its API at `/<slug>/api/v1`. The root of the host is the
  platform context (no tenant): sign-in, the chooser and the console.
- Resolution is injectable behind `tenancy.Resolver`. Today: `tenancy.PathResolver`. It reads
  the first path segment, looks up a tenant with that slug or a `tenant_slug_aliases` match, sets the tenant, and strips the
  segment, so the router sees `/api/v1/...` and the page path. It caches each answer for 60
  seconds, keeps at most 4096 entries, and ignores a segment longer than 80 characters.
  When the matched slug is an alias, the middleware answers `308 Permanent Redirect` to the canonical slug path and keeps the sub-path and query string.
  A future native app gets a different resolver, same interface.
- **Reserved first segments.** `tenancy.Reserved` lists the segments that can never be a slug
  (`api`, `login`, `admin`, and others). `web/src/tenant/reserved.ts` holds the same list.
  Two tests keep the lists equal. The platform console refuses a reserved slug.
- **Unknown towns.** `/<unknown>/api/...` answers 404 JSON (`No such municipality.`). For an
  unknown page path, the resolver sets no tenant and the web app decides what to show.
- **The redirect.** Every other host redirects to `PLATFORM_HOST` (301 for GET and HEAD, 308
  for other methods). The server logs each non-GET redirect. Development hosts (`localhost`,
  `*.localhost`, `127.0.0.1`, `*.railway.internal`) and `/api/v1/health` do not redirect.
- **The request base and the link base.** `tenancy.Middleware` stores three values in the
  context: the raw host, the request base (from the request's Host) and the link base
  (`tenancy.BaseURL(PLATFORM_HOST, slug)`). Emailed links, Stripe return URLs and invites use
  the link base (`LinkBaseFromContext`), never the request's Host. A caller controls the Host
  header, so a link built from it could send a token to a host of the caller's choice.
- **The web context.** `web/src/tenant/context.ts` holds the context (the root or one town).
  Code reads it at call time with `currentSlug()` and `currentBasePath()`. The shared `api`
  client picks the client of the current context at each call (`auth/csrf.ts`, `clientFor`).
  Two guard tests in `web/src/lib/appBase.test.ts` keep it so. `main.tsx` renders
  `tenant/ContextShell.tsx`: `FlashProvider`, then `ExportProvider` (the CSV exports in progress, which the end of the session stops through `onSessionEnd` in `auth/csrf.ts`), then `FrameMapProvider` (the one map), then a
  `BrowserRouter` keyed by the town, then `App` (`TenantThemeProvider` → `AuthProvider` → the
  routes). `switchContext(href, opts)`
  pushes the address and sends `popstate`; `contextHref(slug, path)` builds the address. A
  change of town is a client move, not a document load: the router, the theme and
  `AuthProvider` remount (it reads `/auth/me` for the new town and ends the old town's Stripe
  Connect sessions). Both providers start from the last answers of the town
  (`tenant/townCache.ts`) and then read again, so the page does not flash. The flash, the CSRF
  token and the one map stay. The one map
  (`web/src/map/MapFrame.tsx`) is above the router, so a town switch keeps its map, its view and
  its layers: the old town fades, the new town brightens.   `pages/Region.tsx` create no map; they hand their options to the frame with `useFrameMap`
  (`docs/architecture/maps.md`, "One map"). Back and Forward across towns use the
  same `popstate` path. With no shell mounted, `switchContext` loads the document.
  Every move to another context uses it: the root map's town click, `goNext` after sign-in,
  `LeaveFor` (it replaces the history entry) and `tenant/ContextLink.tsx`, the anchor for a
  link to another context (the chooser, the console's town address, the sign-in doors, "No
  such municipality"). A `ContextLink` is a real anchor: a modified click opens a new tab. A
  guard test in `web/src/lib/appBase.test.ts` refuses a plain `<a>` to a root-relative address.
  `TenantThemeProvider` compares `data.slug` from `GET /tenant` with the path slug. When they differ, `syncCanonicalSlug` updates the browser address to the canonical slug and stores the alias so `goNext` rewrites later moves.
- **No dev header override** — that would let the client influence tenant selection. Local
  development uses the towns' paths on `localhost:5173`.
