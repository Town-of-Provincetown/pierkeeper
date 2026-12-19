# AGENTS.md — PierKeeper

Before choosing a branch or editing, read the [Town CI/CD standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md) on `production`. Follow the [preparation steps](docs/process/git-and-release.md#before-choosing-a-branch). Record the standard revision, applicable level and release route. Recheck before pushing or merging. Stop the release if the standard is unavailable or conflicts with local instructions.

The one instructions file for every agent (Antigravity, Claude Code, Codex, Grok Build) and
every person. `CLAUDE.md` only imports it. Edit this file, never `CLAUDE.md`. Keep it short:
put a new rule here in one line, and its detail in the matching file under `docs/`.

PierKeeper is open source software for municipal harbor management. The Town of Provincetown
owns the code. The Town publishes it in its public repository `Town-of-Provincetown/pierkeeper`.
PierKeeper is not a private company, a vendor or a subscription business. Never describe it
as one, in code, docs, issues or chat. See the [ownership guide](docs/architecture/ownership.md).
PierKeeper is a multi-tenant web application. All towns share one host,
`pierkeeper.com`. Each town is a path, such as `pierkeeper.com/provincetown`. The root is the
platform: sign-in, the town chooser and the console. "The harbormaster" is the staff role.
Code identifiers keep the old name (`@harbor/core`, `harbor_app`). The Go module path is `github.com/Town-of-Provincetown/pierkeeper/backend`.
Production is `pierkeeper.com`. Staging is `staging.pierkeeper.com`.

## How we work

1. **One task, one branch, one worktree.** Check merged work, open pull requests and branches for the issue number. Coordinate overlapping work. Run `git fetch origin`, then
   `git worktree add <your-folder> -b <agent>/<topic> origin/development`. Never work on `production`
   or directly on `staging`. Leave other worktrees alone. Edit only files in scope. Preserve other contributors’ changes.
2. **Small, focused commits.** Stage your own paths by name, never `git add -A`. Link the issue
   with `Refs #N` to leave closure to the user. Every change ships its tests ("Tests" below).
3. **Alpha.** Run focused tests before pushing. Full CI runs on request. Alpha can reach production without human review or a full test run.
   For finance changes, complete the [human review and finance checks](docs/prod-launch-checklist.md#finance-changes-during-alpha) before a push or merge into `development`.
4. **Submit work to `development`.** Follow the [contributor guide](CONTRIBUTING.md). Keep work under review on its task branch. Only authorized contributors integrate completed work through the [Alpha procedure](docs/process/git-and-release.md#daily-work). Never force-push a shared branch. Never use `--no-verify`.
5. **Watch Promote Alpha.** Railway builds the same application commit separately for development, staging and production. Automation verifies the exact deployment, application, database and PostGIS before each promotion. Only the release app advances staging and production. Never bypass a stopped promotion.
6. **Verify the result.** Record the issue, revisions and checks. For documentation alone, [verify the merged commit and links](docs/process/lifecycle.md#steps-for-documentation-only-changes). On production failure, alert the maintainer and follow the [rollback procedure](docs/process/rollback.md).

Review application changes in a [PR preview](docs/architecture/deployment.md#pr-review-environments-internalpreviewdb) or on [staging](https://staging.pierkeeper.com). Start the local application only at the user’s request. [Isolated PostGIS tests](docs/architecture/development.md#testing) can run without starting the application. Keep demo administrator access in development. Use individually authorized reviewer accounts for previews. Never sign in to production for verification. Check UI changes on staging at 1440 px and 390 px. Follow the [verification rules](docs/process/lifecycle.md#verification) for screenshots and console checks. Never post screenshots with personal data. Update the relevant documentation in the same change when architecture, conventions, commands or behavior change.

**Tests.** A bug fix gets a test that fails before the fix. Coverage never goes down: never
lower a floor, skip a test or delete a test to make a change pass. A test that fails at random
is a defect to fix. Enable the production build check once per clone with
`git config core.hooksPath .githooks`. Only a person can approve a change of CI/CD level.

**Secrets.** A real secret is never ignored: rotate it, then remove it. A gitleaks false
positive goes in `.gitleaksignore` by its fingerprint. Fix a gosec finding, or annotate it
`// #nosec G<nnn> -- <why this is safe>`. Staging and production never share databases,
buckets, credentials, Stripe modes or variables.

See the [release procedure](docs/process/git-and-release.md) for checks, promotion and recovery.

## Issues and the board

Use **Status** in the [PierKeeper GitHub project](https://github.com/orgs/Town-of-Provincetown/projects/3).
**Backlog → Ready → In progress → In review → Done**. **Done** means the work merged into `development`.

- Follow the user’s direction on any issue, regardless of status, missing information, or previous review.
- For Backlog, add useful detail toward Ready and do the work the user requested.
- After work and review, recommend the next status, usually one step forward. Confirm the status and any closure with the user before changing either.
- A separate session verifies the build. See the [issue workflow](docs/process/lifecycle.md) for GitHub commands. See [issue writing](docs/process/issues.md) for templates and plans.

## Where the design rules are

Read `docs/design-system/README.md` before you change UI. Update it when the look changes.
Read `docs/design-system/brief.md` (Tideline) before a new design. A design or mockup for one page or feature goes
in `docs/designs/<feature>/` (`docs/process/design-handoff.md`), and every related issue names that folder.

## Main code paths

See the [architecture overview](docs/architecture/overview.md) for selected paths and town isolation.

- `web/src/` pages and features. `web/src/nav/` navigation. `web/src/ui/` and `web/src/lib/` shared controls and helpers.
- `packages/core/` generated API types and client. `openapi/openapi.yaml` the API contract.
- `backend/internal/` Go services. `backend/queries/` and `backend/migrations/` SQL and schema.

## How to write (Simplified Technical English)

Write all chat replies, commit messages, code comments, and documentation in **Simplified
Technical English (ASD-STE100)**. Apply the rules below when writing for municipal staff and engineers.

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

Read the relevant [full conventions](docs/architecture/conventions.md) before changing code. The numbers below match that guide.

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
5. **Keep each town’s data separate.**
   - **5.1** Run town queries inside `db.Store.WithTenantTx`. Enforce Postgres row security. Never give `harbor_app` superuser or `BYPASSRLS` privileges.
   - **5.2** A missing town membership does not mean a missing session. A Superuser has administrator access inside each town without a `users` row. Record `*_identity_id` for audit and activity.
   - **5.3** Read email addresses from `identities.email`.
6. **Server is the source of truth** for spatial validation, authorization, and money.
7. **Use explicit state machines** for applications and payments. Avoid combinations of flags.
8. **Security:** strict CORS, API key for programmatic access, validate and sanitize all
   input, permitted params only.
9. **Verbose and checkable beats clever and implicit.** A refusal says WHAT was wrong: a 400
   returns `ErrorResponse { message, field }`. A 500 logs the detail and returns a generic
   message, so internals don't leak. Extend the [error reporting framework](docs/architecture/observability.md). Do not add a parallel mechanism.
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
15. **Reuse shared code.** Use the shared shell, `web/src/ui` controls (`SaveStatus`), and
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
    in the same change. The code is the source of truth.
23. **Every email uses the shared email design** (`email.Render` in `backend/internal/email`).
    Never write an email's HTML by hand. A guard test enforces it.
24. **Report unexpected failures to Sentry.** Use `slog.ErrorContext` on the server and [the browser reporter](web/src/lib/sentry.ts) in the browser. Exclude expected refusals and personal data. Follow the [reporting rules](docs/architecture/observability.md).
25. **A block offers the fix in the same place.** When the server refuses an action because of
    a state the user can change, the page lets the user change it in the same step. The refusal
    names the input in `field`. Never send the user to another page first.

26. **Use the [shared writer](backend/internal/csv/export.go) for CSV index exports.** Follow rule 26 in the [full conventions](docs/architecture/conventions.md) for permissions, columns and cell safety.

## Where everything else is

Read the file for an area before you change that area.

| File | What it holds |
|---|---|
| [`docs/process/lifecycle.md`](docs/process/lifecycle.md) | GitHub issue statuses, user confirmation, independent verification, and commands |
| [`docs/process/issues.md`](docs/process/issues.md) | What an issue holds (feature, bug report, Plan) and how to split work |
| [`docs/process/design-handoff.md`](docs/process/design-handoff.md) | The design folder: `README.md`, `mockup.html`, `screens/` |
| [`docs/process/git-and-release.md`](docs/process/git-and-release.md) | Branches, promotion, hotfix, rollback, CI, and deployment checks |
| [`docs/process/operations-runbook.md`](docs/process/operations-runbook.md) | Recovery verification, multi-replica readiness audit, owners, and availability decisions |
| [`docs/architecture/ownership.md`](docs/architecture/ownership.md) | Who owns PierKeeper, who builds it, and the words to use and to avoid |
| [`docs/architecture/overview.md`](docs/architecture/overview.md) | Selected source paths and town isolation |
| [`docs/architecture/conventions.md`](docs/architecture/conventions.md) | Each convention in full, with its reasons |
| [`docs/architecture/development.md`](docs/architecture/development.md) | Local setup, the test commands, toolchain versions |
| [`docs/architecture/deployment.md`](docs/architecture/deployment.md) | Railway, the staging environment, PR review environments, secret rotation |
| [`docs/architecture/observability.md`](docs/architecture/observability.md) | Errors, logs, alerts, Sentry and the health check |
| [`docs/architecture/auth.md`](docs/architecture/auth.md) | Identity, sessions, email delivery, roles and permissions, workload identity |
| [`docs/architecture/maps.md`](docs/architecture/maps.md) | Harbors, mooring fields, moorings, the harbor map, depth and sonar |
| [`docs/architecture/applications.md`](docs/architecture/applications.md) | Applications, waitlists, permits, issuing in person, the notification bells |
| [`docs/architecture/permit-types.md`](docs/architecture/permit-types.md) | The permit-type builder and document requirements |
| [`docs/architecture/inventory.md`](docs/architecture/inventory.md) | Inventory trees |
| [`docs/architecture/vessels.md`](docs/architecture/vessels.md) | Vessels, vessel photos, reading insurance certificates |
| [`docs/architecture/people.md`](docs/architecture/people.md) | The applicant profile |
| [`docs/architecture/messaging.md`](docs/architecture/messaging.md) | Messages, vessel conversations, the inbox, the vessel timeline |
| [`docs/architecture/activity.md`](docs/architecture/activity.md) | The Logbook (the live activity feed) |
| [`docs/architecture/finance.md`](docs/architecture/finance.md) | GL registry, Stripe Connect, invoices, online payment, the charges ledger, the payments page, accounting reports |
| [`docs/architecture/sales.md`](docs/architecture/sales.md) | Products, counter sales, products sold online |
| [`docs/architecture/platform-console.md`](docs/architecture/platform-console.md) | The platform super-admin console: municipalities, super users, the compliance section, the tracker |
| [`docs/architecture/authority-research.md`](docs/architecture/authority-research.md) | Authority facts: open, typed fields with sources, rate math, and personal-data rules |
| [`docs/roadmap.md`](docs/roadmap.md) | What is not built yet |
| [`docs/design-system/`](docs/design-system/) | How the UI looks, reads and behaves |
| [`docs/designs/<feature>/`](docs/designs/) | One design brief for each page or feature |
| [`docs/superpowers/`](docs/superpowers/) | Specs and plans |
| [Finance launch checklist](docs/prod-launch-checklist.md) | Human validation before integration and finance checks after deployment |
| [`docs/security/`](docs/security/) | Security program draft, control assessment and incident procedure; adoption and evidence remain open |
