# Deployment (Railway)

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Deployment (Railway)

**One service serves the SPA + API** on the same origin (so Host-based tenancy works
for both). Project **Harbor Master** (the Railway project keeps its old name) = service `web` + a `harbor-db` PostGIS service,
in TWO environments: **production** (verify the source is `main`) and **staging**
(deploys the `staging` branch — see "Staging environment" below).

### Rotating every secret in Railway (runbook; first used 2026-10-22)

On 2026-10-21 Railway reported that a third party may have read customer environment
variables. Every value in a Railway variable is then compromised and must be reissued. This
is the order that keeps the site up. Do it per environment; production and staging share
nothing.

1. **Inventory.** `railway variable list --environment <env> --service web --json` and the same
   for `harbor-db`. The secrets are: `DATABASE_URL` (the Postgres superuser), `APP_DATABASE_URL`
   + `HARBOR_APP_DB_PASSWORD` (the `harbor_app` role), the bucket keys (`ACCESS_KEY_ID` /
   `SECRET_ACCESS_KEY` on `web`, `WAL_ARCHIVE_KEY` / `WAL_ARCHIVE_SECRET` on the production
   `harbor-db`), `POSTMARK_API_TOKEN`, `POSTMARK_WEBHOOK_SECRET`, `ANTHROPIC_API_KEY`, `STRIPE_SECRET_KEY`,
   `STRIPE_WEBHOOK_SECRET` and `STRIPE_V2_WEBHOOK_SECRET`, `GITHUB_APP_PRIVATE_KEY`, and
   `GITHUB_WEBHOOK_SECRET`. `STRIPE_PUBLISHABLE_KEY`, `GITHUB_APP_ID`, `GITHUB_APP_INSTALLATION_ID`,
   and `GITHUB_REPO` are not secret.
2. **Audit before you rotate** (read-only): the deployment list (who triggered each), the
   `web` deploy logs (`logRefusals` lines), the database (`pg_roles`, `identities WHERE
   is_platform_admin`, new identities, new `tenants` rows, `platform_audit_log`,
   `admin_audit_log`, `pg_stat_activity`, `pg_extension`, SECURITY DEFINER functions). The
   databases have NO public port (staging's proxy was removed on 2026-10-25); read them with
   `railway ssh --service harbor-db --environment <env> -- psql -h /var/run/postgresql -U
   postgres -d harbor`.
3. **Bucket keys**: `railway bucket credentials` / the `reset-bucket-credentials` MCP tool.
   The bucket variables on `web` and `harbor-db` are Railway-managed references, so they
   carry the new key at once; the RUNNING container keeps the old key until a redeploy.
4. **Database passwords.** Generate two values (letters and digits only, so the URL needs no
   escaping). Set, with `--skip-deploys`: on `web` `DATABASE_URL` (new superuser password),
   `APP_DATABASE_URL` + `HARBOR_APP_DB_PASSWORD` (new app password); on `harbor-db`
   `POSTGRES_PASSWORD` (and in production `PGPASSWORD` + its `DATABASE_URL`). Then run
   `ALTER USER postgres PASSWORD '<new>'` in the database over `railway ssh` (both
   environments). **Test it over the network, not localhost:** the image's `pg_hba.conf`
   trusts every connection from 127.0.0.1, so any password "works" there. Connect to
   `harbor-db.railway.internal` with the new, the old and a wrong password, and expect
   accepted / refused / refused. The running server is unaffected: it uses
   `harbor_app`, whose password changes only when `/migrate` runs at the next deploy
   (`rotated harbor_app password from HARBOR_APP_DB_PASSWORD` in the deploy log). The
   `harbor-db` service needs no restart: `POSTGRES_PASSWORD` is read only at `initdb`.
   **A restart does NOT read new variables** (`restart-service` reuses the deployment's
   variable snapshot; only a deploy reads them), and the deploy that first used this
   runbook found it the hard way: with the `harbor_app` password already changed in the
   database, a restart brought staging up on the OLD password and `/health` went
   `degraded` until a deploy landed. Change `harbor_app` only through `/migrate`, and never
   restart to "pick up" a secret.
5. **Postmark.** The server token is rotated in the Postmark UI (Servers → API Tokens), not
   through the API. Set a new `POSTMARK_WEBHOOK_SECRET`, redeploy, THEN update the webhook's
   `HttpAuth.Password` (`PUT /webhooks/{id}`, production 24647455, staging 25900945):
   Postmark verifies the endpoint live and refuses the change (422, error 1364) while the
   server still holds the old secret.
6. **Stripe.** See "Rotating the Stripe secrets (runbook)" under Finance. Nothing here can be
   done from the CLI; it is the Dashboard.
   **Claude:** with workload identity federation there is no key to rotate: the signing key
   lives only in the server's memory, and the federation IDs are not secrets. Only on the
   API-key fallback: create a new service account key, set `ANTHROPIC_API_KEY`, redeploy,
   then delete the old key.
7. **One redeploy per environment** (`railway redeploy` or the MCP `redeploy`; it reuses the
   build). On 2026-10-22, while Railway was recovering from its incident, every redeploy of
   an OLDER build FAILED at `BUILD_IMAGE` with no log at all. What worked was a FRESH build:
   a push to the branch, or `railway up --detach --environment <env> --service web` from a
   clean checkout of that environment's branch (for production, a detached worktree of
   `origin/main`, never the staging tree); when that fresh build pushed its image and then
   failed with no deploy log, a `redeploy` of THAT deployment's build succeeded. Verify: `/api/v1/health` is 200 on the custom domain, the deploy log shows the
   rotation line, the old superuser password is refused, and a Postmark webhook update now
   verifies.
8. **Railway itself.** Railway invalidated every API token in the incident. Sign in again
   (`railway login`), and remove any account or project token that other tooling held.

### Staging environment (Railway env `staging`, since 2026-09-18)

A full duplicate of production (its own `web`, its own empty `harbor-db` + volume, its
own bucket with its own credentials) used to validate committed work and share it with
non-technical reviewers before production approval. **Application work lands on `staging`
first; promotion flow: push `staging` → validate + approve there → promote to `main`
→ production.**
The per-slice validation items live in **`docs/prod-launch-checklist.md`** — every finance
slice adds its checklist entries there in the same change (convention #12 applies).

- **No production data, ever.** The staging DB was migrated from scratch and seeded only
  with `backend/seed/prod_ptown.sql` (the Provincetown demo tenant, slug `provincetown`) + a staging-only admin
  identity. Each deploy also adds the demo municipalities of `seed.sql` that are missing
  ("PR review environments" below, "Staging gets the demo municipalities too"). Prod identities/credentials don't exist there, so no real user can log into
  staging with their production password (fresh accounts only).
- **Hosts (one host, towns by path, since 2026-11-05):** `PLATFORM_HOST` =
  **`staging.pierkeeper.com`**, and each town is a path under it, e.g.
  **`staging.pierkeeper.com/provincetown`**. Production has the same shape:
  `pierkeeper.com/provincetown`. Each environment has ONE custom domain on its web
  service and no wildcard domain. Adding a municipality needs no DNS work and no Railway
  change: create it in the platform console and it serves at `/<slug>`.
  **Keep the slug identical to production and change only the host**, so every
  per-environment difference is one substitution (`pierkeeper.com` ↔
  `staging.pierkeeper.com`).
  **There is NO staging-specific code, and none is needed** — the only environment branch
  in the whole codebase is `Config.IsProduction()`, which picks the URL scheme and the
  session-cookie `Secure` flag. Tenancy resolves a town from the first path segment of the
  URL, so towns are DATA (`tenants.slug`). Keep it that way: when something must differ per
  deployment, make it a config VALUE (`EMAIL_ALLOWLIST` is the model — a general capability
  that is simply empty in production), never a branch on the environment's name.
- **Stripe = TEST MODE:** `STRIPE_SECRET_KEY` is a sandbox restricted key `rk_test_…` with
  the same permissions as production's (see the Stripe rotation runbook; the standard
  `sk_test_…` was rolled on 2026-10-25 and nothing uses it). The v1 payments destination
  is pinned to API version `2026-08-26.dahlia` in both environments (an endpoint's version
  cannot change, so staging's was recreated), and both environments' destinations listen
  to the same events. The code calls the API at `2026-09-30.endive` (stripe-go v87, Stripe.js
  10) since 2026-10-26, and the destinations stay at dahlia on purpose: the v1 handler
  verifies with `IgnoreAPIVersionMismatch` and reads only fields that are the same in both
  versions (session id, payment status, amount, currency, metadata, refund objects), so no
  Dashboard change was needed. To move a destination later, create a second one at the new
  version on the same URL, switch `STRIPE_WEBHOOK_SECRET`, then delete the old one (the
  rotation runbook; duplicates are safe);
  `STRIPE_PUBLISHABLE_KEY` is the matching platform sandbox `pk_test_…`;
  `STRIPE_WEBHOOK_SECRET` is from the dedicated v1 Connected-accounts destination pointed
  at `https://staging.harbormaster.boats/api/v1/webhooks/stripe`, while
  `STRIPE_V2_WEBHOOK_SECRET` is from a separate Accounts v2 **Your account / thin payload**
  destination pointed at `/api/v1/webhooks/stripe-v2`. Connect onboarding creates TEST
  Accounts v2 merchants with full Stripe Dashboard access (fake bank/identity data per
  Stripe test docs). Every key and signing secret is staging-only.
- **Email ON, but bounded by the allowlist (since 2026-09-28).** Staging sends through its
  **own Postmark server** ("HBDB Staging", id 21043734) with its own `POSTMARK_API_TOKEN`,
  its **own webhook** (id **25900945** → `https://staging.harbormaster.boats/api/v1/webhooks/postmark`, `MessageStream:"outbound"`, all five triggers, basic auth `postmark` /
  `POSTMARK_WEBHOOK_SECRET`; open + link tracking enabled on the server), and the sender
  **`no-reply@staging.pierkeeper.com`** in `EMAIL_FROM` — never production's server,
  token or sender, because sender signatures are per Postmark ACCOUNT, so a staging bounce
  would otherwise land on the reputation production's municipal mail depends on.
  **Order matters when setting this up:** the webhook endpoint answers **503 while
  `POSTMARK_WEBHOOK_SECRET` is empty**, so set the secret and let staging redeploy BEFORE
  creating the webhook, or Postmark cannot verify the endpoint.
  **`EMAIL_ALLOWLIST` must stay set on staging** (see the allowlist under Auth → Email):
  staging is reachable by anyone and its anonymous apply form emails whatever address a
  visitor types. Anything off the list is not sent and records only a safe diagnostic.
  Claim/reset links and message contents do not appear in deploy logs.
  Use approved recipient addresses for deployed tests and synthetic in-memory capture for automated tests.
  An empty `POSTMARK_API_TOKEN` disables delivery; it does not expose links through `LogMailer`.
- **DB access:** no public port in either environment. The staging TCP proxy
  (`altaria.proxy.rlwy.net:32689`) was removed on 2026-10-25, because it made the
  superuser password usable from the internet. Use
  `railway ssh --environment <env> --service harbor-db -- psql -h /var/run/postgresql -U postgres -d harbor`
  (the socket path matters: inside the container, `PGHOST`/`PGPASSWORD` are the values
  from the container's last start, which go stale after a password rotation). The
  passwords were rotated on 2026-10-22 (staging) and 2026-10-25 (production) after the
  Railway breach; current values live only in each environment's variables.
- **Caveat:** connecting a branch via the API can fan a deploy out to BOTH
  environments' services; after any source/branch change, check `railway deployment
  list` in each environment and cancel strays (this bit us on setup day — an
  accidental prod build of the staging branch was canceled before it went live).

- **Build:** `backend/Dockerfile` is multi-stage — `node` builds the SPA
  (`pnpm --filter web build`); the `golang` stage copies `web/dist` into
  `internal/webui/public/`, `go:embed`s it (`internal/webui/embed.go`), and builds
  `cmd/server` + `cmd/migrate`. The final runtime stage is **`debian:13-slim` + `gdal-bin` +
  `ca-certificates`** (NOT distroless-static): the async raster-ingest worker shells out to the
  **GDAL CLI** (`gdalinfo`/`gdal_translate`) to window the large sonar mosaic, so the runtime needs
  those binaries on PATH; `ca-certificates` replaces the CA bundle distroless provided (Postmark/S3
  HTTPS). The builder image is **`golang:1.27-alpine`**; `backend/go.mod` sets `go 1.27.0` and `toolchain go1.27.3` (pdfcpu needs at least Go 1.26). Keep the image on the go.mod minor version. The Go binaries are static (`CGO_ENABLED=0`). Deploy config is
  **Infrastructure as Code: `.railway/railway.ts`** (migrated from the deprecated
  `railway.json` on 2026-09-18; the `railway` npm package is a root devDep so
  `railway config plan` can evaluate it): a `partial = "web"` managing ONLY the `web`
  service — builder DOCKERFILE + `dockerfilePath backend/Dockerfile`,
  `watchPatterns ["**", "!docs/**", "!**/*.md", "!.github/**"]` (Railway's monorepo auto-detect once stored `/web/**`, silently
  skipping backend-only pushes), `preDeploy /migrate`, `start /server`, the **branch per
  environment** (check the repository and branch before applying the configuration), and every env var as
  `preserve()` (values live only in Railway — NEVER let a plan delete them: an IaC service
  that omits `env`/`source` CLAIMS them, and the first migration dry-run planned "16 to
  destroy"; always `railway config plan` and read the destroy count before `apply`).
  Config changes: edit the file → `railway config plan` (per environment via
  `railway link --environment …`) → `railway config apply` for BOTH `production` and
  `staging`.
- **Database:** the `postgis/postgis` image as a Railway service (managed Postgres lacks
  PostGIS). **The image MUST stay a PostGIS one — `postgis/postgis:16-3.4` matches the
  registered extension 3.4.3.** On 2026-09-24 opting into Railway's **point-in-time
  recovery** silently switched `harbor-db` to `ghcr.io/railwayapp-templates/postgres-ssl:16`
  (PITR requires Railway's own image), which has **no PostGIS**: the volume kept the
  extension's catalog rows but the `postgis-3` library was gone, so every spatial query
  failed with `could not access file "$libdir/postgis-3"` (SQLSTATE 58P01) in BOTH
  environments — a silent production outage, because `/health` didn't touch the DB.
  **PITR and PostGIS are mutually exclusive on the stock images**; daily volume backups are
  independent and unaffected. The PITR attempt left behind an archive setting
  (`conf.d/pgbackrest.conf`: `archive_mode=on`, a `pgbackrest` archive command the PostGIS
  image does not have) and six `WAL_ARCHIVE_*` variables. Every archive attempt then failed,
  so Postgres kept every WAL file: 5.6 GB by 2026-10-25. That day the file was rewritten to
  `archive_mode = off` / `archive_command = '/bin/true'` (the old one is kept as
  `pgbackrest.conf.bak-2026-10-25`), the variables and the `Postgres-PITR` bucket were
  deleted, and the database was restarted. **Backups are Railway's volume backups only**
  (daily 6 days, weekly 27 days, monthly 89 days). If WAL grows again, check
  `pg_stat_archiver` and `pg_ls_waldir()` first. Restoring the image fixes it without touching the volume
  (data survives). Two aftereffects to watch: the round-trip leaves a **collation version
  mismatch** (catalog glibc 2.41 vs library 2.31 — remediate with `REINDEX DATABASE harbor;`
  then `ALTER DATABASE harbor REFRESH COLLATION VERSION;`, and note unique text indexes such
  as `identities.email` are in scope), and `postgis/postgis:16-3.4` is Postgres **16.4**
  while postgres-ssl was 16.15 (`16-3.5` is current but would need `ALTER EXTENSION postgis
  UPDATE`). **`PGDATA=/var/lib/postgresql/data/pgdata`** — a subdir of the mounted
  volume, because Postgres refuses to `initdb` into a non-empty volume root
  (`lost+found`). Reached privately at `harbor-db.railway.internal:5432`.
- **Migrate on release:** `preDeployCommand=/migrate` runs with the superuser
  `DATABASE_URL`; it applies migrations (postgis + schema + the `harbor_app` role) and
  **rotates `harbor_app`'s password from `HARBOR_APP_DB_PASSWORD`** so migration 0005's
  dev literal never ships. Note: this needs the DB reachable — if the DB service is
  still booting, the deploy fails the pre-deploy step; just redeploy once it's up.
- **`/migrate` also imports the towns** (`internal/towns`, since phase a of the town map).
  The file `new-england.geojson.gz` is embedded in the `migrate` binary. After the migrations,
  `/migrate` compares the SHA-256 of the file with `towns_import`. It imports the file only when
  the hash changed (1,603 towns, a few seconds). The log line is `towns: imported ...` or
  `towns: the data file did not change`. A failed import calls `log.Fatalf`, and that stops the
  deploy. No variable and no manual step: staging, production and each PR environment get the
  towns at their next deploy. The file is 1.7 MB. Only the `migrate` binary embeds it, so the
  server binary does not grow.
- **A new Census year:** change `year` in `scripts/towns/build.sh` and run the script. Check the
  counts that it prints. Then build the test fixture again with the recipe in the header of the
  script. Commit both files. The next deploy imports the new towns.
- **RLS invariant:** the server connects as **`harbor_app`** via `APP_DATABASE_URL`
  (non-superuser) — never the DB superuser, or RLS is bypassed.
- **Env (web service):** `ENVIRONMENT=production`, `DATABASE_URL` (superuser),
  `APP_DATABASE_URL` (harbor_app), `HARBOR_APP_DB_PASSWORD`, `PLATFORM_HOST`,
  `ALLOWED_ORIGINS`, `EMAIL_FROM` (+ `POSTMARK_API_TOKEN` for real email; unset → dev
  LogMailer), `POSTMARK_WEBHOOK_SECRET` (basic-auth password for the open/click webhook; unset →
  the webhook 503s / tracking ingest disabled — see "Email delivery tracking"),
  **`EMAIL_ALLOWLIST`** (bounds who this deployment may email; EMPTY in production, REQUIRED
  on any public non-production deployment — see the allowlist under Auth → Email),
  **`ANTHROPIC_FEDERATION_RULE_ID`**, **`ANTHROPIC_ORGANIZATION_ID`**,
  **`ANTHROPIC_SERVICE_ACCOUNT_ID`**, `ANTHROPIC_WORKSPACE_ID` (Claude workload identity
  federation; non-secret IDs; all empty ⇒ the `ANTHROPIC_API_KEY` fallback, else certificate
  reading is off), `ANTHROPIC_MODEL`,
  `INSURANCE_EXTRACTION_DAILY_CAP` (see "Insurance certificate reading"),
  `FEEDBACK_PER_HOUR` (how many messages one person can send with the feedback button in one
  hour; 100 when not set, in every environment),
  **`GITHUB_APP_ID`**, **`GITHUB_APP_INSTALLATION_ID`**, **`GITHUB_APP_PRIVATE_KEY`**,
  **`GITHUB_WEBHOOK_SECRET`**, and `GITHUB_REPO` (set this to `Town-of-Provincetown/pierkeeper`; see
  "GitHub mirror of the tracker" in `platform-console.md`; unset webhook secret → 503 on
  `/api/v1/webhooks/github`),
  **`ENVIRONMENT_BANNER`** (names this deployment in a red bar on every page; EMPTY in
  production. The server injects it as the first element in `<body>` (`webui.injectBanner`), a
  normal block that pushes the app down, and sets `--env-banner-h`, which `AppLayout` subtracts
  from the screen height), **`ALERT_EMAILS`** (comma-separated addresses that get the production alerts, see
  "Error reporting + observability"; empty ⇒ the alerts are logged only, never emailed. On
  staging the `EMAIL_ALLOWLIST` still bounds it, so list only allowed addresses there). The
  alert subject names the deployment from `RAILWAY_ENVIRONMENT_NAME` (Railway sets it), else
  `ENVIRONMENT`. **`SENTRY_DSN`** (the DSN of the Sentry project `pierkeeper-server`; empty ⇒
  the server sends nothing to Sentry) and **`SENTRY_FRONTEND_DSN`** (the DSN of
  `pierkeeper-frontend`; a build argument, so a change takes effect at the next build; empty ⇒
  the browser sends nothing to Sentry). Both DSNs are public values, not secrets.
  Before setting `SENTRY_AUTH_TOKEN`, verify the destination in the [web build configuration](../../web/vite.config.ts).
  The build uses that token to upload source maps and create a release.
  In each environment, the event names its environment from `RAILWAY_ENVIRONMENT_NAME` and
  its release from `RAILWAY_GIT_COMMIT_SHA` (see "Error reporting + observability"). `PORT` is
  Railway-injected. Secrets live only in Railway vars, never git.
  **Async-ingest staging (sonar):** with a **Railway Storage Bucket** connected to the `web`
  service (its native `BUCKET`/`ENDPOINT`/`ACCESS_KEY_ID`/`SECRET_ACCESS_KEY`/`REGION` vars — the
  app reads them directly, no renaming, or our own `S3_*` aliases), the upload **streams to the
  bucket** — required in prod since the large mosaic would otherwise exhaust the container's
  ephemeral disk. With **no** bucket configured it falls back to the local filesystem store under
  `INGEST_STAGING_DIR` (default `$TMPDIR/harbor-ingest`), fine for dev/small files on the single
  `web` instance. A staged upload only needs to outlive the seconds-to-minutes between the HTTP
  upload and the worker draining it. See "Async raster ingest" under Geospatial. (Verified against
  the live bucket via a Put/Get/Delete round-trip with `railway run`.)
- **One host and the redirect (since 2026-11-05):** **`PLATFORM_HOST` is the one host,
  `pierkeeper.com`** in production. The root is the platform (sign-in, the chooser, the
  console, the marketing page). Each town is `/<slug>` under it. The Postmark webhook and
  `EMAIL_FROM` use the same domain. `PLATFORM_HOST` has three uses:
  - **The redirect.** `redirectToPlatformHost` (`api/canonical_host.go`) runs FIRST in the
    chain, ahead of CORS and tenancy. Every other host redirects to `PLATFORM_HOST` with the
    same path and query: **301 for GET/HEAD, 308 for other methods**. The server logs each
    non-GET redirect, because a webhook on an old host does not follow redirects. Exempt:
    the development hosts (`localhost`, `*.localhost`, `127.0.0.1`, `*.railway.internal`),
    `/api/v1/health`, which Railway calls with its own Host, `/api/v1/webhooks/*` and
    `/oidc/*` (see "The move to pierkeeper.com" below). The old hosts (`harbormaster.boats`,
    `www.harbormaster.boats`, the old town subdomains) redirect while their DNS records still
    point at the service.
- **The move to pierkeeper.com (December 1, 2026):** `PLATFORM_HOST` is `pierkeeper.com` in
  production and `staging.pierkeeper.com` on staging. `EMAIL_FROM` is `no-reply@` at the same
  host. The old hosts stay attached in Railway, so an old link redirects and does not break.
  Two things stay on the old host, and no dashboard changed:
  - **The webhooks.** Stripe and Postmark still call
    `https://harbormaster.boats/api/v1/webhooks/...` (staging:
    `https://staging.harbormaster.boats/...`). These callers do not follow a redirect, so the
    redirect exempts `/api/v1/webhooks/*` on every host.
  - **The OIDC issuer.** `WORKLOAD_ISSUER_URL` holds the issuer URL that the Claude Console
    knows (`https://harbormaster.boats/oidc`, staging `https://staging.harbormaster.boats/oidc`).
    The redirect exempts `/oidc/*`, so the discovery document and the key list answer there.
    When the variable is empty, the issuer URL is `https://<PLATFORM_HOST>/oidc`. A PR review
    environment ignores the variable.
  - **Do not remove** the custom domains `harbormaster.boats` and `staging.harbormaster.boats`
    from Railway, or their DNS records, while a webhook or the issuer uses them.
  - **The link base.** Emailed links, Stripe return URLs and invites use
    `tenancy.BaseURL(PLATFORM_HOST, slug)`, never the request's Host.
  - **The test sign-in.** Only the root of `PLATFORM_HOST` lists platform admins.
  Gloucester (`pierkeeper.com/gloucester`) is reserved but **not yet set up** in prod.
- **Verifying a deploy (live URLs):** check the **custom domain**, never the Railway-generated
  host. On staging and production, the Railway-generated `*.up.railway.app` host redirects to
  the custom domain on every path except `/api/v1/health`. Do not test on it. Use:
  `curl https://pierkeeper.com/api/v1/health` → 200; tenant-scoped endpoints (e.g.
  `apply/permit-types/by-slug/…`) return 200/401 under a **town**
  (`https://pierkeeper.com/provincetown/api/v1/...`) and 404 at the root (no tenant). Pushing `main` deploys
  cleanly with no manual step. The **`use-railway`** agent skill (installed) can query real
  deploy status/logs/domains directly (needs `railway login`).
- **First super-admin + first municipality are created via SQL** (no tenant-CRUD console
  yet): `INSERT INTO identities (email,is_platform_admin,status) VALUES (...,true,'active')`, then
  `INSERT INTO tenants(...)` (the slug is the town's path); the super-admin
  sets a password via `<platform host>/reset` (link logged to Railway logs when Postmark is unset).
  The platform console now does this without SQL (`platform-console.md`).
- **Single service:** only `web` + `harbor-db` exist. Railway's monorepo auto-detection
  also spawned a `@harbor/core` Railpack service (always failed); it was deleted — `web`
  (Dockerfile) is the only app service.
- **Deploy trigger:** pushing `main` (GitHub-connected) builds + deploys; `railway up`
  uploads + deploys the working tree directly (an *ephemeral* override — it does not persist
  builder/watch to the service, so prefer pushing `main`).

- **A migration number lower than the database's version is skipped** (golang-migrate is
  linear). On November 2, 2026 staging was at 0103 without 0097 and 0098: a feature branch
  had deployed 0099 to staging before those two existed, so sign-in and password reset
  failed (`column "failed_login_attempts" does not exist`) since about October 27. Migration
  0104 restores the missing objects where they are absent.
- **`/migrate` now refuses a skipped migration** (`db.RunMigrations`). It records each
  migration that ran in `schema_migration_ledger` (the first run on an existing database
  records the versions up to its version as `baseline`). Before it applies anything, it
  stops when a migration at or below the database's version never ran, and names it: the
  pre-deploy step fails, and Railway keeps the previous deployment. To fix it, renumber the
  new migration above the database's version, or write a repair migration like 0104.
- **`/migrate` then compares the database with `backend/internal/db/schema.sql`** (`db/schema.go`).
  The file lists every fact of the public schema (tables, columns, constraints, indexes, RLS,
  policies, triggers, functions, the app role's grants, extensions), read from the catalog,
  so PostgreSQL 16 (Railway) and 17 give the same text; PostGIS's own objects are left out,
  and extra extensions are allowed. A difference stops the deploy and names each fact. A
  migration without its `make schema` update fails every database test, and so
  `scripts/check.sh`. Live staging matched the first file (1,423 facts) on November 2, 2026.

### Release steps for one host, towns by path (issue #263)

**Staging first.** The first push of this change to `staging` runs migration 0106 on the
staging database too, and 0106 drops `tenant_domains` there.

- Before that push, save the staging hostnames. Run
  `SELECT tenant_id, hostname, is_primary FROM tenant_domains;` on the staging database and
  keep the output. If you do not save them, you can rebuild them from the slugs: each staging
  town was `<slug>.staging.harbormaster.boats`, with `is_primary` true.
- Town requests fail for a short time between the pre-deploy migration and the time the new
  instance is healthy. This is true on staging and in production.

List these steps in the promotion pull request. Do them in this order.

0. Before the promotion, save the production hostnames. Run
   `SELECT tenant_id, hostname, is_primary FROM tenant_domains;` and keep the output with the
   pull request. Migration 0106 drops that table.
   - **Rollback note.** The down migration of 0106 recreates `tenant_domains` empty. A rollback
     to the previous image also needs the down migration and a re-insert of the saved rows.
     If you do not re-insert them, every town request fails.
   - After 0106 commits, the old instance cannot resolve hosts until the new one is healthy.
     Deploy at a quiet hour.
1. Promote `staging` to `main` (fast-forward; `docs/process/git-and-release.md`).
2. Confirm that `https://harbormaster.boats/provincetown` serves.
3. Confirm that `https://provincetown.harbormaster.boats/` answers `301` to `https://harbormaster.boats/`.
4. In Railway, remove the custom domains `*.harbormaster.boats` and `*.staging.harbormaster.boats`.
5. In Railway, remove every per-town custom domain. Keep `harbormaster.boats` and `staging.harbormaster.boats`.
6. In DNS, remove the wildcard records.
7. Remove the variables `CANONICAL_HOST_ALIASES` and `PREVIEW_TENANT_SLUG` from Railway.
8. The Postmark webhook and the Stripe webhooks already use the root. Do not change them.

When step 4 to step 6 are done, the old town subdomains stop working and do not redirect.

### PR review environments (`internal/previewdb`)

Railway makes a temporary environment for each pull request (Project Settings →
Environments → PR Environments; base environment `staging`; bot PRs such as Dependabot are
OFF, so they do not each create a database). The PR environment gets its own `web` service
and its own `harbor-db` service with a NEW EMPTY volume, and it inherits the variables of
staging. Staging's `DATABASE_URL` uses the private host `harbor-db.railway.internal`; inside
the PR environment that name is the PR's own database.

- **Two settings keep PR environments working** (found on PR 146, October 26, 2026):
  - **Focused PR Environments must stay OFF** (project setting). When on, Railway deploys
    only the services whose files the PR changes. `harbor-db` is an image with no files in
    the repository, so it never started, and `/migrate` failed with `lookup
    harbor-db.railway.internal: no such host`.
  - **Wait for CI must stay off while CI is off** (`checkSuites: false`; a PR environment
    copies staging's settings). With it on, a check that failed once (the PR hygiene check
    ran before the `large-change` label was added) made Railway SKIP the deploy, and Railway
    never tried again.
- **To start a skipped or failed PR environment by hand:** deploy `harbor-db` first, then
  `web` at the PR's head commit (`railway api` mutation `serviceInstanceDeployV2(serviceId,
  environmentId, commitSha)`). Check `https://web-harbormaster-pr-<N>.up.railway.app/api/v1/health`.

- **A preview gets demo data, never another environment's data.** `/migrate` runs the
  migrations of the PR branch, rotates the `harbor_app` password, imports the towns, then calls
  `previewdb.Seed`. The seed links the four demo municipalities to their towns. On a database with no municipality, Seed loads the demo seed
  (`backend/seed/seed.sql`, embedded as `seed.DemoSQL`; the same file `make seed` and
  `harbor start` use) in ONE transaction: the Provincetown (`provincetown`), Gloucester
  (`gloucester`), Truro (`truro`) and Wellfleet (`wellfleet`) demo
  municipalities with their mooring permit type, vessel types, profile fields and harbor
  geometry. A failed seed commits nothing and stops the deploy; the next deploy tries again.
  Truro (Pamet Harbor, 5 moorings in one line, map zoom 16) and Wellfleet (9 moorings in 3
  rows, map zoom 15) are neighbors of Provincetown, so a reviewer can compare adjacent towns
  on the map.
- **A preview that already has municipalities gets only the missing demo municipalities.**
  On such a database, Seed runs the same file in one transaction with the setting
  `seed.new_only = 'on'`. Each statement of `seed.sql` reads the municipalities from the
  temporary table `seed_tenants`. With that setting, the table holds only the demo
  municipalities that the run adds. Thus a preview from an older seed gets a demo
  municipality that a later seed added (for example Truro and Wellfleet), with its full data.
  Seed writes nothing to a municipality that was there before, so a reviewer's changes
  stay and a row that a reviewer removed stays removed. When no demo municipality is missing,
  the run changes nothing. **A new statement in `seed.sql` must read from `seed_tenants`, not
  from `tenants`**; `TestSeedAddsAMissingDemoTown` fails when one does not. Without the
  setting (`make seed`, `harbor start`, an empty preview database), `seed_tenants` holds every
  municipality, and each statement adds only what is missing. It replaced a design that copied staging's database through its public TCP proxy;
  that proxy was removed on 2026-10-25, and a preview cannot reach staging over the private
  network. **Keep `seed.sql` working against the latest migrations:** every preview
  depends on it.
- **The guards.** Seed does nothing (it logs one line) when `RAILWAY_ENVIRONMENT_NAME` is
  not a PR name (`previewdb.IsPreview`: the name contains `-pr-` or starts with `pr-`;
  `staging` and `production` never are) and not `staging`. It refuses a target
  (`DATABASE_URL`) that is not `*.railway.internal`, `localhost` or `127.0.0.1`.
  Production gets nothing.
- **Staging gets the demo municipalities too** (`previewdb.IsStaging`, since 2026-11-10), so
  a reviewer can click from one harbor to the next on the map. At each staging deploy Seed
  adds the demo municipalities that are missing (Gloucester and Truro on the first run). It
  links Provincetown and Wellfleet, which staging made by hand, to their Census towns
  (`stagingLink`). It gives Wellfleet nine demo moorings (`D-1` to `D-9`) inside its own
  mooring field when it has no mooring (`stagingFill`, `fillMooringsSQL`). It changes nothing
  else in a municipality that was there before, it adds no reviewer account, and it never
  loads into an empty staging database. A demo municipality that someone deletes from
  staging comes back at the next deploy.
- **The preview host.** A preview's platform host is `RAILWAY_PUBLIC_DOMAIN`, the generated
  host of the PR `web` service (`previewdb.PlatformHostFor`, called in `cmd/server`). The
  towns are paths under it, e.g. `https://web-harbormaster-pr-<N>.up.railway.app/provincetown`.
  Every link and redirect names that host. When the variable is missing or not a host name,
  the server logs one line and keeps the inherited `PLATFORM_HOST`.
- **Reviewers.** `PREVIEW_ADMIN_EMAILS` (comma-separated, set on staging, which ignores it)
  gives each address a platform admin identity with no password, on every deploy. The
  reviewer sets a password at `/reset`. The email reaches them only when the inherited
  `EMAIL_ALLOWLIST` allows the address; otherwise the link is in the deploy log. An existing
  identity keeps its password.
- **What differs from the inherited staging variables.** The server names the preview in
  the banner ("Preview · harbor-master-pr-12", `previewdb.Banner`) instead of staging's
  `ENVIRONMENT_BANNER`. `cmd/server` turns `STORAGE_DELETE_DISABLED` on, because a preview
  reads and writes staging's bucket with staging's keys (`storage.NoDelete`; writes still go
  through with random, unique keys). The rest is inherited as it is: email is bounded by
  staging's `EMAIL_ALLOWLIST`; Stripe uses staging's TEST keys, but the Stripe and Postmark
  webhooks still call staging, so a card payment that settles by webhook does not settle in
  a preview and email open/click events do not reach it; Claude certificate reading is off
  (the preview's signing keys are not in staging's key list, which is intended);
  `ALLOWED_ORIGINS` names staging, which does not matter because the web app calls the API
  on its own host, same origin.
- **Tests:** `previewdb/previewdb_test.go` (the guards, the banner, the admin list, the platform host),
  `previewdb/seed_integration_test.go` (the demo data of each of the four municipalities, the
  town links against the embedded towns file, Truro and Wellfleet inside their town
  boundaries, the reviewer, RLS for `harbor_app`, a second Seed is a no-op, Seed adds a
  missing demo municipality and changes no other, a failed seed leaves no municipality).

### Enable test sign-in on a reviewed nonproduction branch

Issue #262 adds an optional reviewer picker. The feature stays off until an operator enables it.
Keep `TEST_LOGIN_ENABLED` absent or `false` in production and in inherited preview defaults.
Before enabling it, review the deployment's synthetic accounts, tenant boundaries, email allowlist, and test integrations.
The account eligibility and one-hour session policy are in [auth.md](auth.md#test-sign-in-issue-262-disabled-by-default).

Set these variables only in the approved nonproduction environment:

- `TEST_LOGIN_ENABLED=true`.
- `TEST_LOGIN_ENVIRONMENT_ID`: that environment's exact Railway UUID.
- `TEST_LOGIN_REVIEWER_KEY_SHA256`: the lowercase SHA-256 hex digest of a privately shared random access code.

Railway must inject `RAILWAY_GIT_BRANCH`, `RAILWAY_ENVIRONMENT_ID`, and `RAILWAY_ENVIRONMENT_NAME`.
Do not supply a fallback branch name. Missing or contradictory evidence fails closed.
The environment UUID pin requires explicit review for each preview; it must not inherit staging's approval.
Only the root of `PLATFORM_HOST` can list platform admins.
Existing Secure cookie and HTTPS settings remain required on public deployments.
The IaC file preserves the three operator variables. No values or provider variables are added to browser configuration.
Do not apply IaC or modify production variables as part of this feature's development.

To disable the feature, set the flag to false and restart every replica.
New picker requests fail, and marked sessions lose access on their next request.
Also rotate the reviewer code when its distribution changes. Ordinary credential sessions remain valid.
Run the synthetic integration and migration tests before deployment. Independent review must then check 1440 px and 390 px layouts.
No production identities, data, live payments, or external messages are needed for these checks.
