# AGENTS.md — PierKeeper

Before choosing a branch or editing, read the [Town CI/CD standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md) on `production`. State the standard revision, applicable level and release route. Recheck before pushing or merging. Stop the release if the standard is unavailable or conflicts with local instructions.

**When the user confirms the implementation is done, the builder follows [daily work](docs/process/git-and-release.md#daily-work-a-pull-request-into-development). Merge through a pull request, verify on `development` and stop.**
Humans alone decide when to promote from `development` to `staging` and from `staging` to `production`.
Agents must never push to either target, open, approve or merge promotion PRs, or trigger deployments to either environment.

The one instructions file for every agent (Antigravity, Claude Code, Codex, Grok Build) and
every person. `CLAUDE.md` only imports it. Edit this file, never `CLAUDE.md`. Keep it short:
put a new rule here in one line, and its detail in the matching file under `docs/`.

PierKeeper is open source software for municipal harbor management. The Town of Provincetown
owns the code. The Town publishes it in its public repository `Town-of-Provincetown/pierkeeper`.
PierKeeper is not a private company, a vendor or a subscription business. Never describe it
as one, in code, docs, issues or chat (`docs/architecture/ownership.md`).
PierKeeper is a multi-tenant web application. All towns share one host,
`pierkeeper.com`. Each town is a path, such as `pierkeeper.com/provincetown`. The root is the
platform: sign-in, the town chooser and the console. "The harbormaster" is the staff role.
Code identifiers keep the old name (`@harbor/core`, `harbor_app`). The Go module path is `github.com/Town-of-Provincetown/pierkeeper/backend`.
Production is `pierkeeper.com`. Staging is `staging.pierkeeper.com`.

## Start with your job

If you suspect exposure, stop public reporting and tell a maintainer [in private](docs/process/review.md#private-reporting). For a production failure, preserve evidence and follow [recovery](docs/process/rollback.md). A person decides how to recover production.

Read the guide for the requested job. Shared limits apply to all jobs. Advice and checks alone give no permission to edit, publish, queue, merge or change status. For other jobs, use the [area index](#where-everything-else-is). Ask if the scope is unclear.

| Your job | Read first | Give the user |
|---|---|---|
| Triage a bug or plan work | [Issues](docs/process/issues.md) and [issue workflow](docs/process/lifecycle.md) | Reproduction steps or a plan, acceptance checks and open questions |
| Design or assess a screen | [Tideline](docs/design-system/README.md) and [design handoff](docs/process/design-handoff.md) | Proposed states, decisions and gaps |
| Build or fix a change | [How we work](#how-we-work), then [daily work](docs/process/git-and-release.md#daily-work-a-pull-request-into-development) | Pull request, tests and untested cases |
| Review a pull request | [Code review](docs/process/review.md#review-a-pull-request) | Findings and gaps for the reviewed commit |
| Verify a change | [Verification](docs/process/review.md#verification) | Results for one site or commit |
| Prepare a release review | [Release summary](docs/process/git-and-release.md#prepare-the-release-summary) | Candidate commits, evidence and decisions for a person |

## How we work

1. **One task, one branch, one worktree.** Run `git fetch origin`, then
   `git worktree add <your-folder> -b <agent>/<topic> origin/development`. Never work directly on
   `development`, `staging` or `production`. Never touch another agent's worktree, or files you did not change.
2. **Small, focused commits.** Stage your own paths by name, never `git add -A`. Link the issue
   with `Refs #N` to leave closure to the user. Every change ships its tests ("Tests" below).
3. **Alpha.** Run focused tests for your change. Full CI runs on each pull request. It runs the tests for the parts that the change touches.
4. **Merge into development through a pull request.** Follow [daily work](docs/process/git-and-release.md#daily-work-a-pull-request-into-development) for the review, user confirmation, checks and merge queue.
   Do not update the branch by hand just to catch up with `development` unless it conflicts. Keep unfinished work on its own pull request.
   Put a change to a rule file in its own pull request. If a code change needs it, open both pull requests together and link them.
   Use one pull request only if you cannot split them. The other maintainer must approve a change to a rule file. Do not approve it on your own
   ([rule files](docs/process/git-and-release.md#rule-files)).
   Never force-push a shared branch. Never use `--no-verify`. Never bypass a failed check.
5. **Verify development and stop.** Confirm the remote commit and report the applicable checks and development deployment result.
   See the [release procedure](docs/process/git-and-release.md).

Follow [verification](docs/process/review.md#verification) before and after the merge. Anyone with the preview address can sign in. Never put real data there. Ask before starting a [local environment](docs/architecture/development.md). Follow convention 12 when behavior or instructions change.

**Risky changes.** Check [when a separate review is required](docs/process/review.md#agent-review-of-risky-changes) before queueing. Link the report for the reviewed commit or explain why the review does not apply.

**Tests.** A bug fix gets a test that fails before the fix. Coverage never goes down: never
lower a floor, skip a test or delete a test to make a change pass. A test that fails at random
is a defect to fix. Enable the push checks once per clone with
`git config core.hooksPath .githooks`. Only a person can approve a change of CI/CD level.

**Secrets.** A real secret is never ignored: rotate it, then remove it. A gitleaks false
positive goes in `.gitleaksignore` by its fingerprint. Fix a gosec finding, or annotate it
`// #nosec G<nnn> -- <why this is safe>`. Staging and production never share databases,
buckets, credentials, Stripe modes or variables.

Detail: `docs/process/git-and-release.md` (checks, promotion, urgent fixes, rollback).

## Issues and the board

Use **Status** in the [PierKeeper GitHub project](https://github.com/orgs/Town-of-Provincetown/projects/3).
**Backlog → Ready → In progress → In review → Done**. Keep merged work **In review** until it meets the [conditions for Done](docs/process/lifecycle.md#when-work-is-done).

- Follow the user’s direction on any issue, regardless of status, missing information, or previous review.
- For Backlog, add useful detail toward Ready and do the work the user requested.
- After work and review, recommend the next status, usually one step forward. Confirm the status and any closure with the user before changing either.
- See the [issue workflow](docs/process/lifecycle.md) for GitHub commands. See [issue writing](docs/process/issues.md) for templates and plans.

## Where the design rules are

Read `docs/design-system/README.md` before you change UI. Update it when the look changes.
Read `docs/design-system/brief.md` (Tideline) before a new design. A design or mockup for one page or feature goes
in `docs/designs/<feature>/` (`docs/process/design-handoff.md`), and every related issue names that folder.

## Main code paths (the full tree: `docs/architecture/overview.md`)

- `web/src/` pages and features. `web/src/nav/` navigation. `web/src/ui/` and `web/src/lib/` shared controls and helpers.
- `packages/core/` generated API types and client. `openapi/openapi.yaml` the API contract.
- `backend/internal/` Go services. `backend/queries/` and `backend/migrations/` SQL and schema.

## How to write (Simplified Technical English)

Write documents, issues, pull requests, commit messages, code comments and the text in the app in **Simplified
Technical English (ASD-STE100)**. The readers are municipal staff, not only engineers.
For chat replies, follow the instructions of the person you work with. If there are none, use these rules.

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
   `make schema` and commit `backend/internal/db/schema.sql` and `web/src/schema/diagram.json`. A deploy stops when a database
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
12. **Keep the instructions current.** A change to behavior, architecture, conventions, commands,
    schema/migrations, the API contract, env/config, or the roadmap updates this file or the
    matching file under `docs/` ("Where everything else is") in the *same* change. If the file is a
    rule file, change it in a linked pull request. The work is not Done until both merge. Update the README too when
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
    in the same change. The code is the source of truth.
23. **Every email uses the shared email design** (`email.Render` in `backend/internal/email`).
    Never write an email's HTML by hand. A guard test enforces it.
24. **Every error goes to Sentry.** Report an error with `slog.ErrorContext(ctx, "<area>: …",
    "err", err)`; the default logger makes a Sentry issue from it. Never discard an error.
    The browser uses `web/src/lib/sentry.ts` (`docs/architecture/observability.md`).
25. **A block offers the fix in the same place.** When the server refuses an action because of
    a state the user can change, the page lets the user change it in the same step. The refusal
    names the input in `field`. Never send the user to another page first.
26. **CSV exports use the shared backend writer** (`internal/csv`): a `POST` with `CsvExportRequest`,
    columns from an allowlist, and an audit row for each export.

## Where everything else is

Read the file for an area before you change that area.

| File | What it holds |
|---|---|
| `docs/process/lifecycle.md` | GitHub issue statuses, user confirmation, and commands |
| `docs/process/review.md` | Pull request review, private reporting and verification |
| `docs/process/issues.md` | What an issue holds (feature, bug report, Plan) and how to split work |
| `docs/process/design-handoff.md` | The design folder: `README.md`, `mockup.html`, `screens/` |
| `docs/process/git-and-release.md` | Branches, promotion, urgent fixes, rollback, CI, and deployment checks |
| `docs/process/operations-runbook.md` | Recovery verification, multi-replica readiness audit, owners, and availability decisions |
| `docs/architecture/ownership.md` | Who owns PierKeeper, who builds it, and the words to use and to avoid |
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
| `docs/architecture/authority-research.md` | Authority facts: open, typed fields with sources, rate math, and personal-data rules |
| `docs/roadmap.md` | What is not built yet |
| `docs/design-system/` | How the UI looks, reads and behaves |
| `docs/designs/<feature>/` | One design brief for each page or feature |
| `docs/superpowers/` | Specs and plans |
| `docs/prod-launch-checklist.md` | Finance checks only. Follow the release guide for promotion |
| `docs/security/` | Security program draft, control assessment and incident procedure; adoption and evidence remain open |
