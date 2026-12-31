# Local development, testing and the toolchain

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Local setup reference (only when explicitly requested)

The optional `dev.local/` directory is ignored by Git. It contains this Mac's setup and local tools.

- Inspect services: `./dev.local/dev status`.
- Start services: `./dev.local/dev start`. Keep that terminal session open.
- Stop API and frontend: `./dev.local/dev stop`.
- Read logs: `./dev.local/dev logs`.
- Frontend tests: `./dev.local/dev test-web`.
- Backend tests: `./dev.local/dev test-api`.
- Frontend build: `./dev.local/dev build`.
- Apply migrations: `./dev.local/dev migrate`.
- Regenerate API and SQL code: `./dev.local/dev generate`.

Reuse healthy services. Do not start duplicate servers or reset the database to begin a new chat.
Open `http://localhost:5173/gloucester/admin/permits?tab=queue` for the local admin interface.
The local setup uses demo data. See `dev.local/README.md` for accounts and service details.

## Local development

**One command for everything** (DB → migrate → seed → API + web):

```bash
harbor start        # Ctrl-C stops API + web; DB stays up. (or: ./harbor start)
```

`harbor` subcommands (self-locating script at repo root; symlink onto PATH for global use):

| Command | Does |
|---------|------|
| `harbor start`  | DB (Docker, :5544) → migrate → seed → API (:8080) + web (:5173) |
| `harbor stop`   | Stop API + web (leaves the DB running) |
| `harbor down`   | Stop API + web **and** the DB container |
| `harbor reset`  | Destroy the DB volume, recreate, then start |
| `harbor logs`   | Tail API + web logs |
| `harbor status` | Show what's running |

Demo tenants: http://localhost:5173/provincetown (blue) · http://localhost:5173/gloucester (green) · http://localhost:5173/truro (amber) · http://localhost:5173/wellfleet (violet).
The root, `http://localhost:5173`, has sign-in, the chooser and the platform console.
`harbor start` sets `PLATFORM_HOST=localhost:5173` and `ALLOWED_ORIGINS=http://localhost:5173`.
The demo seed (`backend/seed/seed.sql`) names the towns `provincetown` and `gloucester`.

Manual equivalents (also available as `make` targets):

```bash
make db-up                       # docker compose postgis on localhost:5544
DATABASE_URL=postgres://postgres:postgres@localhost:5544/harbor?sslmode=disable make migrate
DATABASE_URL=... make seed       # four demo tenants

# Backend (connects as the non-superuser app role)
APP_DATABASE_URL=postgres://harbor_app:harbor_app_dev_pw@localhost:5544/harbor?sslmode=disable \
  PLATFORM_HOST=localhost:5173 ALLOWED_ORIGINS=http://localhost:5173 make dev-api

make dev-web                     # Vite proxies /api and /<slug>/api → :8080, preserving Host
make generate                    # regenerate Go + TS from the OpenAPI spec
make schema                      # rewrite backend/internal/db/schema.sql and the Schema page diagram after a migration (needs PostGIS)
pnpm --filter web schema-map     # rewrite only the Schema page diagram, after a change to web/schema-map/words.json
```

> **Links in emails:** set `PLATFORM_HOST=localhost:5173` for local development. Every link
> that leaves the app (emails, Stripe return URLs) uses `PLATFORM_HOST`, never the request's
> Host header. With this value, the links open the Vite server, over plain http.

> **Docker note:** if a local Docker daemon is unavailable, integration tests fall
> back to an external PostgreSQL+PostGIS via `HARBOR_TEST_DATABASE_URL`
> (each test gets a throwaway database). Requires PostGIS available on that server.

## Testing

```bash
cd backend && go test ./... -timeout 1500s     # unit + integration
# Integration tests use internal/testutil: testcontainers by default, or an
# external DB when HARBOR_TEST_DATABASE_URL is set.
```

### How the backend tests get a database (since December 7, 2026)

Each test has its own database. The test does not run the migrations to get it.

- **`testutil.MigratedPostgis(t)`** gives a database with every migration applied. Use it in
  every test, except a test of the migrations themselves. The first test of a run migrates one
  template database with `db.RunMigrations`. Each test then gets a copy of the template. A copy
  takes about 0.1 seconds. The migrations take 4 to 30 seconds.
- **`testutil.RequirePostgis(t)`** gives a database with no migration applied. Use it only to
  test a migration. The database already has the `postgis` extension, because
  `CREATE EXTENSION postgis` is the slowest statement of the migrations.
- Do not write `RequirePostgis` and then `db.RunMigrations` in a new test. That is the slow
  form that `MigratedPostgis` replaced.
- The name of the template holds a hash of the migration files. A changed migration thus gets
  a new template. The helper removes a template, or a test database that a killed run left,
  when it is more than one day old.
- Without `HARBOR_TEST_DATABASE_URL`, each test process starts one container, not one
  container for each test.

### Parallel tests

A database test waits on the database most of the time, so the tests of `internal/api` and
`internal/db` run in parallel (`t.Parallel()`).

- In `internal/api`, `setupAPI`, `setupAPIOn` and `setupMapAPI` make the test parallel.
- A test that changes state of the whole process must stay serial: the output of the `log`
  package, `slog.SetDefault`, the environment (`t.Setenv`), `feed.OnDrop`. Such a test does
  not call those three helpers. It uses `setupMapAPISerial`, or `testutil.MigratedPostgis`
  directly. Go runs the serial tests first and the parallel tests after them, so the two
  kinds never run together.
- A new migration test in `internal/db` starts with `t.Parallel()`.
- `internal/db` runs 4 tests at a time (`TestMain` in `main_test.go`). A migration test makes
  the database server work, so more tests at a time make the other packages slow.
- An external server needs about 50 connections for the full run (`max_connections` is 100 by
  default).

### What makes the run slow on a Mac

One query from macOS to a database in Docker Desktop takes about 1.3 milliseconds of network
time, and one API test sends thousands of queries. A PostgreSQL that runs on the Mac itself
(Homebrew, with PostGIS) answers many times faster. Give Docker Desktop more than 4 processors
when the Mac has them: the database is the limit of the run.

The web tests (`pnpm --filter web test`) run in two Vitest projects, each with its own jsdom
URL. The `town` project runs at `http://localhost/provincetown/`, so a page test runs inside a
town. The `root` project runs at `http://localhost/`. `ROOT_TESTS` in `web/vitest.config.ts`
lists the files of the `root` project. Add a test of a root page (sign-in, the chooser, the
platform console) to that list. Each file runs in one project only.

The Console V2 Playwright suite (`e2e/console-v2/`) tests the built `web/dist` bundle offline with Chromium SwiftShader WebGL2.
Build `web` first (`pnpm --filter web build`), then run `pnpm --filter @harbor/e2e exec playwright test --config=playwright.console.config.ts`.
Typecheck the isolated suite with `pnpm --filter @harbor/e2e exec tsc -p tsconfig.console.json --noEmit`.

## Toolchain versions

- **Go 1.27.** `backend/go.mod` sets `go 1.27.0` and `toolchain go1.27.4`; the go command
  downloads that toolchain when the installed Go is older. The Docker builder is
  `golang:1.27-alpine` (keep it on the go.mod minor version). Go 1.27 runs `encoding/json`
  on the v2 implementation: invalid UTF-8 and duplicate object keys in a request body are
  now refused. After a Go upgrade, run `go fix ./...` twice (the second pass inlines the
  helpers the first pass marked with `//go:fix inline`), then `make generate` to check that
  the generated code did not change.
- **oapi-codegen 2.9.0** (since December 8, 2026; `go:generate` in `backend/internal/api/doc.go`,
  `scripts/check.sh` and CI name the version). Since 2.9.0, a nullable optional field gets no
  `omitempty`, so the API would send `"field": null` where it leaves the field out. A `json`
  template in `backend/oapi-codegen.yaml` (`struct-tags`) keeps the old rule: every optional
  field has `omitempty`. Do not remove the template without a change to the API contract.
- **TypeScript 7** (the native compiler) in `web`, `packages/core`, `e2e` and the root: about
  7 times faster (`web` type-checks in 1.5 s; TypeScript 5 took 11 s). TypeScript 7 ships no
  compiler API, so `tools/codegen` alone uses `@typescript/typescript6` under the name
  `typescript` for openapi-typescript. A peer dependency resolves from the package that
  declares it, which is why this is a separate workspace package: pnpm `overrides` and
  `packageExtensions` do not change a declared peer. Remove the package when openapi-typescript
  supports the TypeScript 7.1 API. TypeScript 7 forces `esModuleInterop` and
  `allowSyntheticDefaultImports` on, defaults `types` to `[]` (list global types such as
  `vitest/globals` explicitly), and turns on `noUncheckedSideEffectImports`. Editor: install
  the VS Code extension **"TypeScript 7"** (`TypeScriptTeam.native-preview`).
- **Vite 8 + Vitest 5.** Vite 8 builds with Rolldown and Oxc (the `esbuild` and
  `build.rollupOptions` options are now `oxc` and `build.rolldownOptions`) and targets
  Chrome 111, Firefox 114 and Safari 16.4 or newer. Vitest 5 clears mocks between tests
  (`clearMocks: true`), fails an async assertion that is not awaited, and measures coverage
  with AST-aware v8 remapping: it counts executable statements only, so the web floors in
  `web/vitest.config.ts` were re-based on 2026-10-25 (see the comment there).
- **React 19.** A context renders as `<Ctx value={…}>` (no `.Provider`); `ref` is an
  ordinary prop (no `forwardRef`); the global `JSX` namespace is gone (use `React.JSX`).
  React 19 commits some updates later than React 18, which exposed two real bugs, now
  fixed: the permit-type and vessel-type builders closed a "New" form when the list loaded
  after the click (`lib/useChangeTracker.ts` now limits the close to a change of URL), and
  the admin menu remounted when `/auth/me` arrived after it was drawn, losing an
  arrangement in progress (`AdminSidebar` now draws the menu only once the person is known).
  Tests must wait for content that arrives in a separate request (`findBy…`), not read it
  right after an unrelated element appears.
- **React Router 8** (`react-router`; `react-router-dom` is gone, so import from
  `react-router`). We use declarative mode only (`BrowserRouter`, `Routes`, hooks). It needs
  React 19.2.7+ and Node 22.22+.
- **Tailwind 4**, through the `@tailwindcss/vite` plugin. There is no `tailwind.config.js`
  and no PostCSS (Tailwind 4 adds the browser prefixes itself); the CSS entry is
  `@import 'tailwindcss'` in `web/src/index.css`, which also keeps three Tailwind 3 defaults
  (gray-200 borders, the pointer cursor on buttons, gray-400 placeholders). Tailwind 4
  renamed classes: `rounded` → `rounded-sm`, `shadow-sm` → `shadow-xs`, `shadow` →
  `shadow-sm`, `outline-none` → `outline-hidden`, `ring` → `ring-3`, `break-words` →
  `wrap-break-word`. The values did not change. It targets Safari 16.4, Chrome 111 and
  Firefox 128 or newer.
- **MSW 3** (3.0.9, interceptors 0.45.15, since December 8, 2026). An earlier MSW 3 failed
  at random with `SocketError: closed` (mswjs/interceptors#881). That error did not show in
  five full runs of this version. `src/test/setup.ts` uses `onUnhandledFrame`, and it gives
  jsdom's `Blob` a `stream()` method: without it Node's fetch sends an uploaded file empty.
  MSW 3 answers at different moments than MSW 2. A test must wait for what the page shows
  after an answer, for example with `findBy` or `waitFor`, and never for a control that is
  still disabled (`arrangeButton` in `nav/AppLayout.test.tsx`).
  No request in a test ever reaches the network: the test server's LAST handler
  (`src/test/server.ts`, a catch-all reading `src/test/testState.ts`) answers every request
  no other handler takes, with a 500 that names the missing handler during a test and a 503
  after it (`src/test/catchAll.test.ts`). A handler that matches and returns
  nothing sends the request on to the network, where it failed at random, so the catch-all
  never returns nothing. The server is never closed (Vitest gives each file a fresh worker).
  A test must find an element again inside `waitFor` when the page can re-render it
  (`adminMenuLink` in `nav/AppLayout.test.tsx`).
- **Node 26** (`.nvmrc`; `engines` `>=26.0.0` in the root `package.json`), the newest
  release; it becomes the LTS line on 2026-10-28. CI, the smoke tests and the Docker image
  (`node:26-alpine`) run it. Node 22 and 24 are in maintenance. jsdom 30/31 and undici 8 need
  Node ^22.22.2, ^24.15 or 26+, so an odd-numbered Node (23, 25) cannot run the web tests:
  undici 8 needs zstd, which Node 23.6 lacks, and every test worker fails to start.
- **The runtime image is Debian 13** (`debian:13-slim`) with GDAL 3.10 from Debian. It has no
  PostgreSQL client programs (the PR previews load the demo seed through pgx).
- **Dependabot** opens pull requests into `development`; they are exempt from the PR hygiene issue
  and size rules. `.github/dependabot.yml` skips, with the reason beside each: the Stripe
  majors (each one is an API version move, reviewed by hand; endive was done on 2026-10-26) and `scs/postgresstore` (Dependabot
  misreads it). A failed Dependabot job is a check on the `production` commit, and a failed check
  makes Railway skip the production deploy, so a Dependabot failure is fixed at its cause.
  **Dependabot reads `.github/dependabot.yml` from the default branch (`production`)**, so a new
  ignore rule works only after it is promoted. Until then a job can still fail on the staging
  head; promote a later commit that has no failed check (found 2026-10-26).
- **Stripe at API `2026-09-30.endive`** (2026-10-26): stripe-go v87, `@stripe/stripe-js` 10,
  `@stripe/react-stripe-js` 8. We never used `payment_method_types` (removed in endive).
  Checkout now narrows with endive's **`allowed_payment_method_types`** (a closed list,
  `allowedMethodsFor`: card → `card`, `link`; bank → `us_bank_account`) instead of the open
  `excluded_payment_method_types` denylist. The new Accounts
  v2 capability state `rejected` is stored as `restricted` (`normalizeCapabilityStatus`): it
  fails closed and the Finances page says to contact Stripe.
- **pnpm 12.26.0**, declared as `packageManager` in the root `package.json` (Dependabot reads
  it; without it Dependabot guessed pnpm 10).

The **cross-tenant isolation test** (`internal/db/isolation_test.go`) is the gate:
unscoped SELECT returns only the current tenant's rows; `WITH CHECK` rejects
cross-tenant writes. Keep it green.

**Backend tests with Colima:** testcontainers looks for `/var/run/docker.sock` and reports
"rootless Docker not found" when Docker runs in Colima. Point it at the active context:
`DOCKER_HOST=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock go test ./...`.

**Web tests under Node 26:** Node 26 defines its own global `localStorage`/`sessionStorage`,
which are undefined unless Node starts with `--localstorage-file`. Vitest does not copy jsdom's
storage over a global that exists, so `src/test/setup.ts` puts jsdom's storage back. Node prints
an `ExperimentalWarning` about it on each worker; the warning is harmless.
