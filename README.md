# PierKeeper

Open source, multi-tenant software for municipal harbor management. The Town of Provincetown owns the code and publishes it in [`Town-of-Provincetown/pierkeeper`](https://github.com/Town-of-Provincetown/pierkeeper). All municipalities share one host (`pierkeeper.com`) and are served by path (for example `pierkeeper.com/provincetown`) with isolated data and branding. Production runs at `pierkeeper.com`; staging runs at `staging.pierkeeper.com`.

See [AGENTS.md](AGENTS.md) for standing rules, conventions, and the documentation index.

## Design

[Tideline](docs/design-system/README.md) is PierKeeper’s single design system. Start there for every screen, control, interaction and transition. The [Console V2 brief](docs/design-system/components/Console/README.md) and [motion study](docs/designs/console-on-chart/mockup.html) show how the workspace opens from the Top Nav.

## Stack and prerequisites

Pinned toolchain versions live in [package.json](package.json) (`node`, `pnpm`, `typescript`) and [backend/go.mod](backend/go.mod) (`go`).

- **Backend:** Go (`backend/go.mod`) · chi · pgx · sqlc · golang-migrate
- **Database:** PostgreSQL 16 + PostGIS (SRID 4326)
- **Contract:** OpenAPI (`openapi/openapi.yaml`) → Go (`oapi-codegen`) + TypeScript (`openapi-typescript` / `openapi-fetch`)
- **Frontend:** React 19 · Vite 8 · TypeScript (`package.json`) · React Router · Tailwind
- **Monorepo:** pnpm workspaces (`package.json`: `web`, `packages/core`, `e2e`, `tools/codegen`)
- **Deploy:** Railway

Additional tools for local development and codegen:

- Docker (for local PostGIS and hermetic integration tests)
- `sqlc` and `oapi-codegen`:
  ```bash
  brew install sqlc
  go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@latest
  ```

## Quick start

Test a change on the temporary site of its pull request before you merge it. A draft pull request also gets one. After the merge, check it on `https://dev.pierkeeper.com`. Review releases on `https://staging.pierkeeper.com`, which needs an invitation. Agents start a local environment only when the user asks (`docs/architecture/development.md`).

When local development is needed, `./harbor start` brings up PostGIS, migrations, seed data, the API (`:8080`), and the web app (`:5173`):

| Command | Does |
|---|---|
| `./harbor start` | DB (Docker) → migrate → seed → API (`:8080`) + web (`:5173`) |
| `./harbor stop` | Stop API + web (leaves DB running) |
| `./harbor down` | Stop API + web and DB container |
| `./harbor reset` | Recreate DB from scratch and start |
| `./harbor logs` | Tail API + web logs |
| `./harbor status` | Show running services |

Demo tenants at `http://localhost:5173`: `/provincetown`, `/gloucester`, `/truro`, `/wellfleet`.

## Issue status

Use [PierKeeper project 3](https://github.com/orgs/Town-of-Provincetown/projects/3) for issue status.
**Done** means merged into `development`. See the [issue workflow](docs/process/lifecycle.md).
The tracker uses the GitHub App to read and write the project’s Status field.
See [GitHub setup](docs/architecture/platform-console.md#github-project-access).

## Verification and architecture

- **CI/CD level 1 (Alpha).** PierKeeper is in active development before release and has no customers. Merge a pull request into `development` and Railway deploys it at once. People open the pull requests that move changes to staging and then to production. See [Releases](docs/process/git-and-release.md).
- Area architecture, auth, billing, email, and deployment details live under `docs/architecture/` (indexed in [AGENTS.md](AGENTS.md)).

Each pull request into `development` needs the full CI suite. Each promotion pull request needs the full CI suite and a healthy deployment of the same change on the site before it. See [recovery](docs/process/rollback.md).
