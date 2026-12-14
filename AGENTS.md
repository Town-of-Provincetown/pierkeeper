# AGENTS.md — PierKeeper

The one instructions file for every agent (Antigravity, Claude Code, Codex, Grok Build) and
every person. `CLAUDE.md` only imports it. Edit this file, never `CLAUDE.md`. Keep it short:
put a new rule here in one line, and its detail in the matching file under `docs/`.

The Town of Provincetown owns PierKeeper. See [project ownership](docs/architecture/ownership.md).
PierKeeper is a multi-tenant web application for municipal harbor management. All towns share one host,
`pierkeeper.com`. Each town is a path, such as `pierkeeper.com/provincetown`. The root is the
platform: sign-in, the town chooser and the console. "The harbormaster" is the staff role.
Code identifiers keep the old name (`@harbor/core`, `harbor_app`).
Production is `pierkeeper.com`. Staging is `staging.pierkeeper.com`.

## Documentation only

For changes to written guides only, start a task branch from `origin/prod`.
Review the diff and check the links. A Town repository administrator can authorize a fast-forward to `prod`.
These edits do not require application tests, integration tests or a staging deployment.

## Application changes

1. **One task, one branch, one worktree.** Run `git fetch origin`, then
   `git worktree add <your-folder> -b <agent>/<topic> origin/staging`. Never work on `prod`
   or directly on `staging`. Never touch another agent's worktree, or files you did not change.
2. **Small, focused commits.** Stage your own paths by name, never `git add -A`. Write
   `Fixes #N` in the message. Every change ships its tests ("Tests" below).
3. **Run `scripts/check.sh`** on the committed, clean tree. It must pass.
4. **Rebase on `origin/staging` before you push** (`git fetch origin && git rebase origin/staging`),
   then run `scripts/check.sh` again. Never force-push a shared branch. Never use `--no-verify`.
5. **Open and merge the pull request into `staging`, never `prod`.** Fill in the template.
   Do not assign anyone. Do not request reviewers. After `scripts/check.sh` passes on the
   rebased head commit, merge the pull request into `staging` yourself. Share the link.
6. **Move the issue to staging review.** After the pull request merges into `staging`, move the
   issue to **staging review**, remove its priority label, and add a comment that names the
   merged commit.
7. **Releases:** a repository administrator for the Town of Provincetown approves releases to `prod`.
   Only promote the checked commit that the administrator approves. See [the release procedure](docs/process/git-and-release.md).

Test and review on https://staging.pierkeeper.com. Do not start a local environment unless
the user asks (`docs/architecture/development.md`). Check UI changes on staging at 1440 px and
390 px. When architecture, conventions, commands or behavior change, update this file or the
area's file under `docs/` in the same change.

**Tests.** A bug fix gets a test that fails before the fix. Coverage never goes down: never
lower a floor, skip a test or delete a test to make a change pass. A test that fails at random
is a defect to fix. Require the GitHub Actions job `Release checks`. `scripts/check.sh` and `.githooks/pre-push` are
the gate (enable the hooks once per clone: `git config core.hooksPath .githooks`).

**Secrets.** A real secret is never ignored: rotate it, then remove it. A gitleaks false
positive goes in `.gitleaksignore` by its fingerprint. Fix a gosec finding, or annotate it
`// #nosec G<nnn> -- <why this is safe>`. Staging and production never share databases,
buckets, credentials, Stripe modes or variables.

Detail: `docs/process/git-and-release.md` (checks, promotion, hotfix, rollback).

## Issues and the board

The tracker (`/console/tracker`) and the `status: <column>` labels on GitHub
([Town-of-Provincetown/pierkeeper](https://github.com/Town-of-Provincetown/pierkeeper)) are one board: **backlog → refinement → ready to build → in progress → staging review
(on staging) → ready to promote (reviewed) → done (on production)**. A person decides what to work on. Build
only from **ready to build**. The session that builds a change does not
verify it (`docs/process/verifying.md`).

- **A feature** says what it does and how it does it.
- **A bug report** says what happened, what should have happened, and the steps to recreate it.
- **Refinement adds a Plan** (an agent with a person): the steps to build it. The builder follows
  the plan, and updates it in the issue when the plan changes.
- An issue can add **Background** and **Acceptance criteria** when they help. No code, and never
  real personal data. One issue is one block of work. Labels: one priority (`P1` to `P3`)
  and one or more areas.

Detail and commands: `docs/process/issues.md` and `docs/process/lifecycle.md`.

## Where the design rules are

Read `docs/design-system/README.md` before you change UI. Update it when the look changes.
Read `docs/design-system/brief.md` (Tideline) before a new design. A design for one page goes
in `docs/designs/<feature>/` (`docs/process/design-handoff.md`).

## Main code paths (the full tree: `docs/architecture/overview.md`)

- `web/src/` pages and features. `web/src/nav/` navigation. `web/src/ui/` and `web/src/lib/` shared controls and helpers.
- `packages/core/` generated API types and client. `openapi/openapi.yaml` the API contract.
- `backend/internal/` Go services. `backend/queries/` and `backend/migrations/` SQL and schema.

## How to write (Simplified Technical English)

Write all chat replies, commit messages, code comments, and documentation in **Simplified
Technical English (ASD-STE100)**. The readers are municipal staff, not only engineers.

Rules:

- Write short sentences. Use a maximum of 20 words in a procedure. Use a maximum of 25
  words in a description.
- Write one instruction in one sentence.
- Use the active voice. Write "the server rejects the request", not "the request is
  rejected".
- Use the simple present tense when you can.
- Use one word for one meaning. Do not change "vessel" to "boat" in the same document.
- Do not use idioms, metaphors, or slang. Write "we did not find the cause", not "we drew
  a blank".
- Do not use more than three nouns together. Write "the status of the Stripe account", not
  "the Stripe account status value".
- Keep the articles. Write "the harbormaster", not "harbormaster".
- Write numbers and identifiers exactly. Do not abbreviate them.
- Make every linkable reference clickable in chat and Markdown, such as a GitHub issue or
  a local file path.

This rule applies to new text. Do not rewrite old text only to change the style.

## Non-negotiable conventions

The full text of each convention, with its reasons and examples, is in
`docs/architecture/conventions.md`. Read it before you change code in that area.

1. **OpenAPI spec first.** Change `openapi/openapi.yaml`, then run `make generate` for both
   ends. The contract never drifts.
2. **sqlc is the DB boundary.** Write raw SQL in `backend/queries/` and run `sqlc generate`.
   No SQL strings in handlers. **Change the schema only with a migration**, then run
   `make schema` and commit `backend/internal/db/schema.sql`. A deploy stops when a database
   differs from that file, or when an older migration never ran.
3. **Every tenant-scoped table carries `tenant_id`** and has RLS enabled and forced. Treat
   any unscoped tenant access as a defect.
4. **The tenant comes from the resolved URL path only.** Never from a client id, header or
   body. Handlers use `tenancy.FromContext`; they MUST NOT read the `Host` header or the URL path.
5. **Two-layer scoping.** Queries run inside `db.Store.WithTenantTx`; Postgres RLS is the
   backstop. The app role `harbor_app` is never a superuser and never has BYPASSRLS, or RLS
   is silently bypassed. A request never needs a town record: 401 means no session. A
   Superuser has standing town-admin access inside any town without a `users` row and
   records `*_identity_id` for audit and activity trails. A query shows an email from `identities`.
6. **Server is the source of truth** for spatial validation, authorization, and money.
7. **Explicit state machines** for lifecycles (applications, payments). No boolean soup.
8. **Security:** strict CORS, API key for programmatic access, validate and sanitize all
   input, permitted params only.
9. **Verbose and checkable beats clever and implicit.** A refusal says WHAT was wrong: a 400
   returns `ErrorResponse { message, field }`. A 500 logs the detail and returns a generic
   message, so internals don't leak. Extend the error-reporting framework
   (`docs/architecture/observability.md`); do not add a parallel mechanism.
10. **Branding is data, never code.** Name, colors and logo come from tenant config.
11. **Audit admin mutations** from the start.
12. **Keep the instructions current.** A change to architecture, conventions, commands,
    schema/migrations, the API contract, env/config, or the roadmap updates this file or the
    matching file under `docs/` ("Where everything else is") in the *same* change. Update the README too when
    user-facing setup or commands change.
13. **Every page sets a title** with `usePageTitle("…")` as its first hook. When routes
    change, update `routeTable` in `internal/webui`.
14. **Transient feedback uses the flash system; persistent states stay inline.** Forms show
    field-level errors with `web/src/lib/formErrors.tsx`.
15. **DRY — build for reuse from the start.** Use the shared shell, `web/src/ui` controls (`SaveStatus`), and
    `web/src/lib` helpers (`useAutosave`). Consume the generated `@harbor/core` types. List → detail pages use
    `useListDetail` and `RowLink`. One view per kind of data (`web/src/people/`).
16. **Sensitive data is never stored in the clear.** Passwords are argon2id. Tokens are
    stored as hashes. Secrets live only in env/Railway vars, never in git.
17. **All code ships with tests.** Go tests against a real PostGIS, a down test for each
    migration, and page integration tests (Vitest + RTL + MSW), not component unit tests.
18. **A saved form must show it, not only flash it.** Edit panels save automatically with `useAutosave` and
    `SaveStatus` to show pending, saving, saved (`Saved ✓`), and error states with `Retry`. Add collapses the
    form and shows the new item, and uses an action button not named `Save`. A single-form detail page
    returns to the list.
19. **Never nest a `<form>` inside another `<form>`.** Embeddable forms take `embedded` and
    render through `FormShell`. Test with `document.querySelectorAll("form form")`.
20. **Navigation lives in one place: `web/src/nav/`.** Links are data in `nav/navLinks.ts`.
    The URL decides the context (admin or personal), never who the viewer is.
21. **Every interaction goes in the live feed.** A new kind of interaction adds a
    `feed.Kinds` entry, a `feed.Record` call in the action's transaction, and a feed test.
    A feed write never fails the action: `feed.Record` runs inside `feed.Guard`, and the reads
    that only the row needs go inside it too. Use `feed.Service.RecordNow` only where the
    action has no transaction for the request's municipality.
22. **The design system follows the UI.** A change to the look updates `docs/design-system/`
    in the same change. The code is the source of truth. Never import
    `docs/design-system/components/*/preview.html` or `components/bundle.*` into `web/`.
23. **Every email uses the shared email design** (`email.Render` in `backend/internal/email`).
    Never write an email's HTML by hand. A guard test enforces it.
24. **Every error goes to Sentry.** Report an error with `slog.ErrorContext(ctx, "<area>: …",
    "err", err)`; the default logger makes a Sentry issue from it. Never discard an error.
    The browser uses `web/src/lib/sentry.ts` (`docs/architecture/observability.md`).
25. **A block offers the fix in the same place.** When the server refuses an action because of
    a state the user can change, the page lets the user change it in the same step. The refusal
    names the input in `field`. Never send the user to another page first.

## Where everything else is

Read the file for an area before you change that area.

| File | What it holds |
|---|---|
| `docs/process/lifecycle.md` | How work moves, step by step, who works each column, and the prompts for one issue or one column |
| `docs/process/issues.md` | What an issue holds (a feature, a bug report), how to break up a large idea, the board in full |
| `docs/process/design-handoff.md` | The design folder: `README.md`, `screens/`, `canvas/` |
| `docs/process/verifying.md` | Checking a build on staging against its issue |
| `docs/process/git-and-release.md` | Branches, promotion, hotfix, rollback, CI, every automated check, the board after a push |
| `docs/architecture/overview.md` | The full source tree and the tenancy mechanics |
| `docs/architecture/conventions.md` | Each convention in full, with its reasons |
| `docs/architecture/development.md` | Local setup, the test commands, toolchain versions |
| `docs/architecture/deployment.md` | Railway, the staging environment, PR review environments, secret rotation |
| `docs/architecture/observability.md` | Errors, logs, alerts, Sentry and the health check |
| `docs/architecture/auth.md` | Identity, sessions, email delivery, roles and permissions, workload identity |
| `docs/architecture/maps.md` | Harbors, mooring fields, moorings, the harbor map, depth and sonar |
| `docs/architecture/applications.md` | Applications, waitlists, permits, issuing in person, the notification bells |
| `docs/architecture/permit-types.md` | The permit-type builder and document requirements |
| `docs/architecture/inventory.md` | Inventory trees |
| `docs/architecture/vessels.md` | Vessels, vessel photos, reading insurance certificates |
| `docs/architecture/people.md` | The applicant profile |
| `docs/architecture/messaging.md` | Messages, vessel conversations, the inbox, the vessel timeline |
| `docs/architecture/activity.md` | The Logbook (the live activity feed) |
| `docs/architecture/finance.md` | GL registry, Stripe Connect, invoices, online payment, the charges ledger, the payments page, accounting reports |
| `docs/architecture/sales.md` | Products, counter sales, products sold online |
| `docs/architecture/platform-console.md` | The platform super-admin console: municipalities, super users, the compliance section, the tracker |
| `docs/roadmap.md` | What is not built yet |
| `docs/design-system/` | How the UI looks, reads and behaves |
| `docs/designs/<feature>/` | One design brief for each page or feature |
| [Ownership](docs/architecture/ownership.md) | Who owns PierKeeper and how to describe it |
| `docs/prod-launch-checklist.md` | The checks before a release |
| `docs/security/` | Security program draft, control assessment and incident procedure; adoption and evidence remain open |
