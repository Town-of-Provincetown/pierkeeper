# Git and release workflow

`AGENTS.md`, "How we work", has the short form. This file has the detail. Update it in the
same change as the code it describes (convention #12).

## Branches

- **`staging`** is the integration branch. It deploys to Railway's `staging` environment.
  A commit on `staging` is reviewable work, not approval for production.
- **`prod`** is the production branch. It deploys to Railway's `production` environment.
- Use a task branch and a separate worktree. Start application changes from `origin/staging`.
- A shared checkout can hold the work of a different session. Never stage, stash or discard
  files you did not change. Stage your own paths by name, never `git add -A` or
  `git commit -a`.

## Written guides only

Start a task branch from the latest `origin/prod`. Check the diff and the links.
Before fast-forwarding `prod` to the documentation commit, confirm that the account has access
and that the change meets GitHub’s active rulesets and required checks.
No application tests or staging deployment are necessary for these edits.
Use the application process if any file changes runtime behavior, configuration or automation.

## Application changes to staging

1. **Start from the latest:** `git fetch origin`, then branch from `origin/staging`.
2. **Commit** small, focused commits, with `Fixes #N` (or `Refs #N`) in the message.
3. **Run `scripts/check.sh`** on the clean tree (below).
4. **Rebase before you push:** `git fetch origin && git rebase origin/staging`. Run
   `scripts/check.sh` again after the rebase. Never force-push a shared branch.
5. **Open and merge the pull request into `staging`.** Fill in `.github/pull_request_template.md`.
   Do not assign anyone. Do not request reviewers. After `scripts/check.sh` passes on the
   rebased head commit, merge the pull request into `staging` yourself. Share the link.
6. **Move the issue to staging review.** After the pull request merges into `staging`, move
   each issue to **staging review**, remove its priority label, and add a comment that names
   the merged commit. Say in the issue what production still needs, for example a missing
   variable.

A pull request names its issue (`Fixes #N` or `Refs #N`, else the label `no-issue`) and
changes at most about 1,000 lines, not counting generated code, lockfiles and docs (else the
label `large-change`, with the reason). A promotion pull request is exempt from both.

## Automatic CI and branch protections

GitHub Actions runs CI on pushes and pull requests targeting `dev`, `staging` and `prod`.
Keep Railway's Wait for CI enabled for all three. A workflow dispatch runs the full suite.
A repository administrator applies [.github/permanent-branches.json](../../.github/permanent-branches.json)
as an active ruleset. Verify the effective rules for each branch in GitHub. The required
`Release checks` job must come from GitHub Actions. It rejects failed or cancelled jobs
and requires successful change detection and security scans. Keep the local checks below.
Other workflows retain their own triggers.

- **`scripts/check.sh`** runs the full local checks including `make generate` with no diff, `go vet`, the
  backend suite against PostGIS with its coverage floor, the web type checks, the web suite
  with its coverage floors, the production build, and the diff coverage of the added lines.
  When all pass, it records the commit in `.git/harbor-checked/<sha>`. The backend tests need
  PostGIS with raster: Docker (testcontainers), or a server in `HARBOR_TEST_DATABASE_URL`.
- Enable the hooks once per clone with `git config core.hooksPath .githooks`.
  The hooks block direct commits on `prod` and require a checked fast-forward from staging.
  They also protect the legacy `master` branch. The hooks apply only to local Git operations.
- Never skip the hook (`--no-verify`). Never write the record by hand.
- The security scans (gitleaks, govulncheck, gosec, `pnpm audit`) and the smoke tests are not
  in `scripts/check.sh`. Run the CI workflow by hand before a promotion to `prod`.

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

## Release: staging to prod

**Release access.** GitHub determines who can update `prod` from the permissions of the
account performing the action and the active branch rulesets. This applies to people and
automation alike. Check the [repository rulesets](https://github.com/Town-of-Provincetown/pierkeeper/rules)
and the pull request for required reviews, deployments and CI checks. These instructions
describe the workflow and grant no access.

Record the release scope and the exact checked commit in the promotion pull request.
Use the following process for application releases.

1. **Finish on staging.** Every commit of the release is on `origin/staging`, deployed to
   staging, and `scripts/check.sh` passed on the head commit.
2. **Validate on staging** with the matching sections of `docs/prod-launch-checklist.md`.
   The release of the account model (#263) also needs the data checks and
   the town admin grants of section A0.
3. **Open the promotion pull request:**
   `gh pr create --base prod --head staging --title "Release: <summary>"`. Its body lists
   the commits (`git log --oneline origin/prod..origin/staging`), the issues that move to
   **done** (each in **ready to promote**, or the reason why not), and every production step
   (variables, migrations, manual checks). Run the CI workflow by hand for the security scans.
4. **Fast-forward:** `git push origin <checked staging sha>:prod`. GitHub then marks the
   pull request as merged. **Never use GitHub's merge button for a promotion:** it makes a new
   commit that was not checked, and it breaks the next fast-forward.
5. **Verify production** (`/api/v1/health`, the deploy log). Move each issue whose commits are
   on `prod` to **done** and close it, with a comment that names the commit.
   `git log origin/prod..origin/staging` lists the work that is not on production.

Other rules:

- **Never rewrite pushed history** of `prod` or `staging`: no force push, no reset, no
  rebase of pushed commits. Fix a mistake with `git revert` on `staging`.
- **Urgent hotfix:** the same path, only faster. When `staging` holds work that is not
  approved for production, `git revert` that work on `staging` first (checked), then promote
  the head of `origin/staging`. Never cherry-pick onto `prod`.
- **Rollback:** to stop the damage at once, redeploy the previous production deployment in
  Railway. Then fix forward or revert on `staging`, and promote, so `prod` again matches
  what runs.
- **`staging` always contains `prod`.** If `prod` has a commit that `staging` lacks,
  merge `prod` into `staging` first.
- **Keep staging and production separate:** databases, buckets, credentials, Stripe modes
  and variables are never interchangeable.

## Automated checks

These checks run without anyone asking, so each change is tested, scanned and read before
production. Each one says in plain words what is wrong. Do not turn a check off to make a
change pass. Fix the change. GitHub runs CI automatically.

| Check | Where | Blocks? |
|---|---|---|
| Tests, coverage floors, contract | `ci.yml` jobs backend, web, contract | yes |
| Diff coverage: at least `DIFF_COVERAGE_MIN` (80) % of the executable lines a change adds | `ci.yml` job diff-coverage (`backend/cmd/diffcover`) | yes |
| Secrets in the whole history (gitleaks) | `ci.yml` job security | yes |
| Known vulnerabilities the Go code reaches (govulncheck) | same | yes |
| Go security lint (gosec, `G115` off) | same | yes |
| npm packages with a high or critical advisory (`pnpm audit`; a transitive fix the parent has not shipped is an `overrides` entry in `pnpm-workspace.yaml`) | same | yes |
| AI review of tests and security | `ai-review.yml` | no (a comment) |
| The pull request names its issue and stays small; prod pull requests come from staging | `pr-hygiene.yml` + the template | yes |
| Smoke tests in a real browser on the deployed site | `smoke.yml` + `e2e/` | no (fix forward or roll back) |
| Dependency updates | `.github/dependabot.yml`, weekly pull requests into `staging` | n/a |
| Production alerts | `internal/alerts` (`docs/architecture/observability.md`) | n/a |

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
  `/api/v1/health`, the harbor map, `/apply`, `/login` and the platform site. On staging and
  review environments they also sign in with a **staging-only** test account (secrets
  `SMOKE_EMAIL` / `SMOKE_PASSWORD`). That account never exists on production. The tests only
  read. Run them by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a prod page, add it to `e2e/tests/`.
- **Dependabot** opens grouped minor and patch pull requests into `staging` each Monday, and
  security updates at once. Each one takes the normal path.

## Speed notes

- **CI runs only what changed** (`scripts/ci-changes.sh`, tested by
  `scripts/ci-changes_test.sh`). It compares the commit with the newest green ancestor:
  `backend/` runs the backend jobs, `web/` or `e2e/` the web job, and the contract,
  `packages/`, lockfiles, workflows, scripts or any unknown path run everything. `docs/` and
  `*.md` run only gitleaks. To test everything, run CI by hand; a "Re-run" of a green run tests
  nothing. The backend suite runs as 4 shards (`scripts/backend-test-shard.sh`), and the job
  "Coverage floor and the changed lines" joins them. A `prod` run is never cancelled.
- **Railway** keeps the Go and pnpm caches in cache mounts, and builds Go and the web app at
  the same time. A push that changes only `docs/`, `*.md` or `.github/` does not deploy.
  **A secret change needs no CI:** set the variable with `--skip-deploys`, then run
  `railway redeploy` (it reuses the image).
