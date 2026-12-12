# PierKeeper

The Town of Provincetown owns PierKeeper and publishes the code in its
[public repository](https://github.com/Town-of-Provincetown/pierkeeper).
Towns use PierKeeper to manage their harbors. Each town has its own data
and a separate path on the shared site, such as [Provincetown](https://pierkeeper.com/provincetown).

PierKeeper is **live in production** at `pierkeeper.com`. A staging
environment runs at `staging.pierkeeper.com`.

It covers auth and identity, the harbor map and its survey layers, applications and
permits, inventory and vessels. It also covers invoices, Stripe payments, counter
sales, messages to customers, and the accounting reports.

See [AGENTS.md](AGENTS.md) for the architecture, the conventions, and what each area
does. See the [architecture guides](docs/architecture/) for details about the current software.

## Stack

- **Backend:** Go 1.27 · chi · pgx · sqlc · golang-migrate
- **Database:** PostgreSQL 16 + PostGIS (SRID 4326)
- **Contract:** OpenAPI (spec-first) → Go types (oapi-codegen) + TS client (openapi-typescript/openapi-fetch)
- **Frontend:** React 19 + Vite 8 + TypeScript 7 + React Router 8 + Tailwind
- **Monorepo:** pnpm 12 workspaces (`web`, `packages/core`, `e2e`, `tools/codegen`)
- **Deploy:** Railway

## Prerequisites

- Go ≥ 1.27 (`backend/go.mod`)
- Docker (for the local database and hermetic integration tests)
- Node ≥ 20 and pnpm ≥ 8
- `sqlc` and `oapi-codegen` (for regenerating from SQL / the OpenAPI spec):
  ```bash
  brew install sqlc
  go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@latest
  ```

## Quick start

One command brings up the whole stack (database → migrate → seed → API + web):

```bash
./harbor start        # Ctrl-C stops the API + web; the DB keeps running
```

Optionally put it on your `PATH` so you can run `harbor start` from anywhere:

```bash
ln -sf "$PWD/harbor" /opt/homebrew/bin/harbor   # macOS/Homebrew
```

`harbor` subcommands:

| Command | Does |
|---------|------|
| `harbor start` | DB (Docker) → migrate → seed → API (:8080) + web (:5173) |
| `harbor stop` | Stop API + web (leaves the DB up for a fast restart) |
| `harbor down` | Stop API + web **and** the database container |
| `harbor reset` | Destroy the DB volume, recreate from scratch, then start |
| `harbor logs` | Tail the API + web logs |
| `harbor status` | Show what's running |

### Manual steps (equivalent to `harbor start`)

```bash
# 1. Database (PostGIS) + schema + demo tenants
make db-up
export DATABASE_URL='postgres://postgres:postgres@localhost:5544/harbor?sslmode=disable'
make migrate
make seed        # seeds the towns provincetown, gloucester, truro and wellfleet

# 2. Backend API (connects as the non-superuser app role)
export APP_DATABASE_URL='postgres://harbor_app:harbor_app_dev_pw@localhost:5544/harbor?sslmode=disable'
export PLATFORM_HOST='localhost:5173'   # the one host; emailed links use it
export ALLOWED_ORIGINS='http://localhost:5173'
make dev-api     # http://localhost:8080

# 3. Web app
pnpm install
make dev-web      # http://localhost:5173
```

Then open the four demo tenants — same code, different data and branding:

- http://localhost:5173/provincetown (blue)
- http://localhost:5173/gloucester (green)
- http://localhost:5173/truro (amber)
- http://localhost:5173/wellfleet (violet)

Each town is a path under the one host. The root, `http://localhost:5173`, has sign-in, the
municipality chooser and the platform console. The Vite proxy forwards `/api` and
`/<slug>/api` to the API.

## Accounts & auth

- **One global identity per email.** A person signs in once with a single credential that
  works in every town; at the root they get a **municipality chooser** (a sole destination is
  seamless), and their profile/vessels/insurance are visible to each municipality they use.
  `users` is a per-municipality **membership** linking a global `identities` row to a tenant
  with a role (`admin`/`user`). One session covers the root and every town. Sign-in is at
  the root; a town sends its visitor to `/login?next=/<slug>/...`.
- **Insurance certificate reading** in the policy form needs `ANTHROPIC_API_KEY` (a service account key from the Claude Console). Without it the form has no picker.
- **Email** (verification, claim, password reset) is sent via **Postmark** when
  `POSTMARK_API_TOKEN` is set. Otherwise delivery is disabled and logs omit message contents.
  Deployed tests use approved recipients. Automated tests capture synthetic mail in memory.
  Local development can opt into `EMAIL_CAPTURE_ENDPOINT=http://127.0.0.1:PORT/email` with no provider token.
  It requires `ENVIRONMENT=development` and rejects Railway deployments, remote targets, URL credentials, and redirects.
  A separately started capture service must implement the Postmark HTTP JSON contract; SMTP is not supported.
  Do not retrieve reset or verification links from service logs. Applicant notices carry **open/click
  tracking** so the harbormaster can audit delivery (a dispute trail); Postmark posts events
  to `POST /api/v1/webhooks/postmark`, guarded by `POSTMARK_WEBHOOK_SECRET` (prod only).
- **Online payments (Stripe Connect)** use Accounts v2 for connected-account creation,
  capability state and requirements; embedded Account Sessions handle bank setup.
  Invoice payments use Checkout Sessions with the Payment Element (`ui_mode=elements`),
  so checkout and onboarding stay inside PierKeeper. Stripe authentication may use a popup.
  The SDK is stripe-go v86.4.2 / API `2026-08-26.dahlia`. They are enabled by
  `STRIPE_PUBLISHABLE_KEY` (the same platform and test/live mode as the secret key),
  `STRIPE_SECRET_KEY` (an `sk_` or restricted `rk_` key with Accounts v2 read/write,
  Account Sessions write, Checkout Sessions read/write, and Refunds write),
  `STRIPE_WEBHOOK_SECRET` (the connected-account v1 payment/refund destination at
  `POST /api/v1/webhooks/stripe`), and `STRIPE_V2_WEBHOOK_SECRET` (the Accounts v2 thin
  event destination at `POST /api/v1/webhooks/stripe-v2`). Leave either API key unset in dev
  and the Finances page reports payments as not configured — offline flows still work.
  For local payment-event testing use the sandbox key plus the Stripe CLI:
  `stripe listen --forward-connect-to localhost:8080/api/v1/webhooks/stripe --forward-to localhost:8080/api/v1/webhooks/stripe`
  (the CLI prints the v1 `whsec_…`). In Stripe, the v1 destination listens on
  **Connected accounts** for `checkout.session.completed`, `checkout.session.expired`,
  `checkout.session.async_payment_succeeded`, `checkout.session.async_payment_failed`,
  `refund.created`, `refund.updated`, `refund.failed`, and `charge.refunded`; the separate v2 destination uses
  **Your account**, thin payloads, and the account capability/requirements events listed
  in `docs/prod-launch-checklist.md`.
- **Invoices** are generated automatically whenever fees arise (grant, renewal, waitlist)
  and emailed with a "View invoice" link; the harbormaster can also create ad-hoc
  invoices, resend, void, or record offline payments from the console's Payments tab.
  On staging, test delivery uses the configured provider and approved recipients. Logs omit message contents.
- **First super-admin** is a global identity flagged `is_platform_admin`, created directly
  in the DB, then claims a password at the root:
  ```sql
  INSERT INTO identities (email, is_platform_admin, status)
  VALUES ('you@example.com', true, 'active');
  ```
  Then open `<your platform host>/reset`, request a link, and set a password through the approved recipient's inbox.
  A provider must be configured; logs omit the link. A super-admin then creates each
  municipality's first admin, who manages their own admins from the "Manage admins"
  page.
- **The platform host in dev.** `harbor start` sets `PLATFORM_HOST` to `localhost:5173`, so
  emailed links open the Vite server over plain http. Set `HARBOR_PLATFORM_HOST` to change it.

## Harbor map

The town's root (e.g. `http://localhost:5173/provincetown`) is a full-bleed
interactive map of the town's waters. It shows the harbor boundaries, the restricted
areas, the mooring fields, and each mooring with its status and swing circle. A
municipality can add a depth survey and sonar imagery as further layers. The map is
public, so a visitor sees the harbor before they sign up.

The harbormaster defines the harbor at `/admin/harbor` ("Harbor Settings", admin
only): draw the harbor boundaries, the restricted areas, the mooring fields and the
moorings on the map or by lat/long. A change shows on the public map on reload. The
seeded demo towns (Provincetown, Gloucester, Truro, Wellfleet) come with real-ish geometry.

## Applying for a mooring

A person applies at `/apply`, or from the side box on the harbor map. With a mooring
permit chosen, the map itself is the picker: click an available mooring to claim it,
or click open water to place a new one. The server checks the placement live against
the harbor rules, and sizes the swing circle from the chosen boat.

A visitor can apply with only an email. The app creates an account for them and sends
a link to set a password.

The harbormaster reviews the queue in the admin console at
`/admin/permits?tab=queue`. **Approve** grants the permit in one step: it places or
assigns the mooring, puts the permit number on it, and raises the fee as an
invoice.

## My vessels

A signed-in person manages their boats at **`/account/vessels`** (in the account
menu). Pick a vessel **type** (kayak, powerboat, sailboat, …) and a smart form shows
exactly the right fields. The form expands when you flag the vessel **commercial**:
it then asks for the commercial-use details and insurance. Insurance policies are
reusable records, so you enter a fleet's business policy once and link it from many
vessels.

A vessel belongs to the person, not to one municipality, so it follows them to every
municipality they use. A harbormaster sees a vessel only where an application or a
permit in that municipality refers to it. Each municipality seeds its own vessel
types.

## Testing

```bash
cd backend && go test ./... -timeout 1500s   # unit + integration
pnpm --filter web test                       # web integration tests (Vitest)
pnpm --filter web build                      # the web type-check and build
```

Do not shorten the Go timeout: the `api` package alone runs more than ten minutes of
container-backed end-to-end tests.

Before every push to `staging` or `main`, commit, then run `scripts/check.sh` on the
clean tree. It runs the complete set of checks. The pre-push hook refuses the push unless
the check passed on that commit. Enable the hooks once per clone with
`git config core.hooksPath .githooks`.

The web tests run in two Vitest projects. The `town` project runs each page at
`/provincetown/`. The `root` project runs at `/`. Add a test of a root page (sign-in, the
chooser, the platform console) to `ROOT_TESTS` in `web/vitest.config.ts`.

Integration tests run against real PostgreSQL+PostGIS via testcontainers (Docker
required). If Docker is unavailable, point them at an external server:

```bash
HARBOR_TEST_DATABASE_URL='postgres://user@localhost:5432/postgres?sslmode=disable' \
  go test ./... -timeout 1500s
```

The cross-tenant isolation test (`backend/internal/db/isolation_test.go`) is the
gate: it proves Row-Level Security prevents any cross-tenant read or write even when
a query forgets to scope by tenant.

`scripts/check.sh` also checks that tests cover at least 80% of the lines a change adds.
GitHub Actions CI (`.github/workflows/ci.yml`) runs only when started by hand. Run it before
a promotion to `main` for the four security scans: gitleaks, govulncheck, gosec and
`pnpm audit`.
After each deploy, smoke tests open the live site in a real browser:

```bash
pnpm --filter @harbor/e2e exec playwright install chromium   # once
SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke
```

`docs/process/git-and-release.md` ("Automated checks") lists every check.

## Regenerating from the contract

The OpenAPI spec (`openapi/openapi.yaml`) is the source of truth. After editing it:

```bash
make generate    # regenerates Go server types + the TS client/types
```

## Project layout

See [AGENTS.md](AGENTS.md).

The optional test-user picker stays disabled by default. It requires a reviewed nonproduction Railway environment and a reviewer access code.
See [test sign-in deployment](docs/architecture/deployment.md#enable-test-sign-in-on-a-reviewed-nonproduction-branch) before enabling it on a non-`main` branch.
