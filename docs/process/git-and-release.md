# Alpha releases

PierKeeper is pre-release. Only a person can approve a change of level.
Keep all three environments separate, including their databases, credentials and storage.

| Environment | Current branch | Release check |
| --- | --- | --- |
| Development | `development` | Railway build, migration and health check |
| Staging | `staging` | Railway build, migration and health check |
| Production | `production` | Same verified commit, Railway build, migration and health check |

The `development` branch deploys to the existing Railway environment named `dev`.
Keep the isolated development sign-in settings in development.

Only the PierKeeper release app can advance staging and production. The [Town controller](https://github.com/Town-of-Provincetown/.github/tree/production/release) checks the running promotion, the exact Railway deployment and the current branch tips. Eligible rollbacks use the same app to advance production to a recovery commit. A failed release keeps the production hold for review.

## Before choosing a branch

Read the [Town standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md), [project rules](../../AGENTS.md), [README](../../README.md) and this procedure. Compare visible active Town repositories with the [release inventory](https://github.com/Town-of-Provincetown/.github/blob/production/release/repositories.json). The Town tracks `.github` separately. Report missing entries to the maintainer.

Record the standard revision, affected components, level and release route. Fetch the branches. Check for unpromoted work, pending releases, failed checks and a production hold. Resolve missing or conflicting instructions with the maintainer before releasing.

## Daily work

1. Enable the hooks once per clone with `git config core.hooksPath .githooks`.
2. Use a task worktree. Commit only your files and run focused tests.
3. Target `development` for task pull requests. Leave the work on the task branch until you have permission to integrate it. For an authorized Alpha push, rebase ordinary task work on `origin/development`. For [recovery work](rollback.md#post-rollback-reconciliation), preserve the production history. Repeat applicable checks on the final commit. Before any push or merge, recheck the Town standard and the candidate and target revisions. Push completed work only to `development`.
4. Watch **Promote Alpha**. It waits for the Railway app to report success for the exact commit and environment.
5. Record the actual revisions, checks and deployment results separately from the [issue status](lifecycle.md). A skipped job provides no evidence of deployment.

**Done** means the complete change merged into `development`.
After review, confirm the status and any issue closure with the user.
The release workflow runs independently of these decisions.

## Automatic promotion

The workflow checks database and PostGIS health before each fast-forward. Railway builds each environment from the same commit because the frontend includes environment settings.
Development uses `https://dev.pierkeeper.com` for the platform host and allowed origin.
The first job probes Railway’s generated health URL. The release job checks each canonical hostname directly at its Railway origin, preserving HTTPS certificate and Host checks.
If a domain is recreated, update its Railway CNAME target in `scripts/promote-alpha.sh` and its test.
Separately verify public DNS and Cloudflare routing with `curl -fsS https://<host>/api/v1/health` for each site.
Only the isolated development environment accepts the shared demo account.
A failed deployment, newer development tip or unmerged target change stops promotion.
Before retrying, resolve any [production hold](rollback.md#post-rollback-reconciliation). After correcting a transient failure, confirm the candidate still heads `development` and has a successful Railway development deployment. Rerun [Promote Alpha](../../.github/workflows/alpha.yml) for that commit on `development`. Verify each deployment again. A retry accepts an already promoted commit. Stop if the candidate changed or a required deployment is missing.
Changes confined to Markdown, `docs/` or `.github/` do not trigger Railway. For documentation alone, [verify the merged commit and links](lifecycle.md#steps-for-documentation-only-changes). Check configuration changes separately. For mixed changes, verify the documentation and the deployment.
Coordinate workflow edits across all three branches. The release bot cannot change GitHub workflows.
Use `scripts/promote-alpha_test.sh` to exercise the promotion rules with a local remote.

## Failed deployments

On production failure, record the failure, preserve the hold and alert the maintainer. Follow the [rollback procedure](rollback.md). If the previous version still serves traffic, verify its Railway revision and health. A health response alone cannot identify the serving commit.

Otherwise, automatic recovery requires a verified previous release, compatibility with current data and schema, and confirmation that the failed release remains current. Stop and escalate if any condition is uncertain or recovery fails. Never reverse migrations or restore backups automatically. Verify the restored revision and health. Keep the failed run marked failed.

## On-demand checks

Use `scripts/check.sh --staging` for changed areas or `scripts/check.sh` for the full local suite. A passing local check never authorizes a direct push to staging or production.
GitHub Actions offers manual CI, browser smoke tests and AI review. CI includes security scans and coverage checks.
These checks report failures independently of Alpha releases. Fix defects and keep the coverage floors.

## Tests

Convention #17 has the detail.

- **Every change ships its tests in the same pull request.** New behavior gets tests. A bug
  fix gets a test that fails before the fix and passes after it. An endpoint, query or
  migration gets a backend test against PostGIS (a migration also gets its down test). A page
  gets an integration test (RTL + MSW). A change to documentation or comments only needs no
  new test.
- **Coverage never goes down.** The floors are `BACKEND_COVERAGE_MIN` in
  `.github/workflows/ci.yml` and `thresholds` in `web/vitest.config.ts`. Raise a floor when
  coverage rises. Never lower a floor, skip a test (`t.Skip`, `.skip`, `.only`) or delete a
  test to make a change pass. The only allowed skips are the existing environment gates (for
  example the live model test that needs a credential).
- **A test that fails at random is a defect to fix,** not to retry. Find the race and fix it.
- **A failing check on `staging` is fixed before any other work.**

- **Diff coverage** measures the lines added since the base. Only executable lines count:
  comments, blank lines, types and test files do not.
- **A gosec finding** is fixed, or annotated on its line:
  `// #nosec G204 -- <why this is safe>`. The reason is required. **A gitleaks false
  positive** goes in `.gitleaksignore` by its fingerprint (`gitleaks git --redact` prints it).
  **A real secret is NEVER ignored:** rotate it ("Rotating every secret in Railway" in
  `docs/architecture/deployment.md`), then remove it from the code.
- **AI review sign-in:** workload identity federation is preferred (repository variables
  `ANTHROPIC_FEDERATION_RULE_ID` and `ANTHROPIC_ORGANIZATION_ID`, plus
  `ANTHROPIC_SERVICE_ACCOUNT_ID` / `ANTHROPIC_WORKSPACE_ID` when the rule needs them). The
  fallback is the secret `ANTHROPIC_API_KEY`. With neither, the job says so and passes. The
  agent has read-only tools and writes `review.md`, and a plain step posts it. Model:
  `claude-opus-5-5`.
- **Smoke tests** (`e2e/`, Playwright, `pnpm --filter @harbor/e2e smoke`) check
  `/api/v1/health`, the harbor map, `/apply`, `/login`, and the platform site.
  Run the [workflow](../../.github/workflows/smoke.yml) manually. Select staging for signed-in tests. Use a staging-only account. Check the test results because missing credentials cause the signed-in tests to skip. Production checks use public pages only.
  Documentation-only commits do not deploy and need no smoke test. Run by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a main page, add it to `e2e/tests/`.
- **Dependabot** targets `development` for all four [scheduled version checks](../../.github/dependabot.yml). It checks Go and npm on Mondays and GitHub Actions and Docker monthly. Review the resulting pull requests through the normal release process.
