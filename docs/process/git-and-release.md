# Alpha releases

PierKeeper is pre-release. Only a person can approve a change of level.
Keep all three environments separate, including their databases, credentials and storage.

| Environment | Current branch | Release check |
| --- | --- | --- |
| Development | `development` | Railway build, migration and health check |
| Staging | `staging` | Railway build, migration and health check |
| Production | `production` | Local production build before push, then the same Railway checks |

The `development` branch deploys to the existing Railway environment named `dev`.
Keep the isolated development sign-in settings in development.

## Daily work

1. Enable the hooks once per clone with `git config core.hooksPath .githooks`.
2. Use a task worktree. Commit only your files and run focused tests.
3. Push to development or staging. Agents can deploy without approval.
4. For tracked work, link the issue in the staging PR. Follow [the board process](lifecycle.md).
5. Check the deployed revision in Railway and verify `/api/v1/health`.

Railway ignores changes confined to documentation, Markdown and GitHub configuration.
The app image uses `backend/Dockerfile`. Railway runs `/migrate` before starting the server.
Keep Wait for CI off for all three environments.

## Selective promotion

Keep each experiment on its own task branch. Merge only selected changes into staging.
Never merge the development branch wholesale. Use `scripts/promotion-drill.sh` for a local rehearsal.

Reserve a unique next migration number before integrating a feature. Check migration order against staging again before selection.
Renumber unpublished conflicts. Never edit a migration that staging or production applied.
Reset disposable dev if a discarded migration prevents an independent selection.
Use additive migrations during overlap. Remove old columns in a later release.

## Production

Practice promotion through staging when practical. Alpha also allows direct pushes without a PR or human approval.

1. Review the commits between `origin/production` and the candidate. Confirm that all belong in the release.
2. Run `scripts/build-alpha.sh <sha>`. It builds the web bundle and both Linux binaries from committed files.
3. Push that exact commit with `git push origin <sha>:production`. Rebuild if the commit changes.
4. Confirm the live revision and health. Record the result with the deployment.

The local hook rejects missing build records, deletions and rewinds. It cannot check server-side merges.
Never rewrite a shared branch. Keep staging current after a direct production push.

## Failed deployments

If the previous version still serves traffic, check its health. Otherwise confirm the failed deployment is still current.
Agents must restore the previous verified release automatically only when it supports the current schema and data.
Check the restored revision and health. Stop promotions and alert the maintainer if safety is uncertain or recovery fails.
Never reverse database changes automatically.

## On-demand checks

Use `scripts/check.sh --staging` for changed areas or `scripts/check.sh` for the full local suite.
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
  `/api/v1/health`, the harbor map, `/apply`, `/login`, and the platform site. On staging and
  review environments they also sign in with a **staging-only** test account (secrets
  `SMOKE_EMAIL` / `SMOKE_PASSWORD`). That account never exists on production. The tests only
  read. Start the workflow from Actions → Smoke tests → Run workflow.
  Documentation-only commits do not deploy and need no smoke test. Run by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a main page, add it to `e2e/tests/`.
- **Dependabot** opens grouped minor and patch pull requests into `staging` each Monday, and
  security updates at once. Each one takes the normal path.
