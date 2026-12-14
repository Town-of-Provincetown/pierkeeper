# Git and release workflow

`AGENTS.md`, "How we work", has the short form. This file has the detail. Update it in the
same change as the code it describes (convention #12).

## Branches

- **`staging`** is the integration branch. It deploys to Railway's `staging` environment.
  A commit on `staging` is reviewable work, not approval for production.
- **`prod`** is the production branch. It deploys to Railway's `production` environment.
- **Each task has its own branch and worktree,** made from `origin/staging`
  (`git worktree add <folder> -b <agent>/<topic> origin/staging`). Nobody commits on
  `prod` or directly on `staging`. The pre-commit hook refuses a commit while `prod` is
  checked out.
- A shared checkout can hold the work of a different session. Never stage, stash or discard
  files you did not change. Stage your own paths by name, never `git add -A` or
  `git commit -a`.

## From a change to staging

1. **Start from the latest:** `git fetch origin`, then branch from `origin/staging`.
2. **Commit** small, focused commits, with `Fixes #N` (or `Refs #N`) in the message.
3. **Run `scripts/check.sh --staging`** on the clean, rebased pull request head commit (below).
   Never run `scripts/check.sh` without `--staging` when deploying to `staging`.
4. **Rebase before you push:** `git fetch origin && git rebase origin/staging`. Run
   `scripts/check.sh --staging` again after the rebase so the check record matches the reviewed
   pull request head commit. Never force-push a shared branch.
5. **Open and merge the pull request into `staging`.** Fill in `.github/pull_request_template.md`
   and record that `scripts/check.sh --staging` passed on the reviewed head commit. Do not assign
   anyone. Do not request reviewers. GitHub merges pull requests on the server. The contributor owns running and recording
   `scripts/check.sh --staging` on the reviewed pull request head before merging into `staging`.
   Share the pull request link.
6. **Move the issue to staging review.** After the pull request merges into `staging`, move
   each issue to **staging review**, remove its priority label, and add a comment that names
   the merged commit. Say in the issue what production still needs, for example a missing
   variable.

Every repository change requires a GitHub issue, including documentation, design assets,
configuration, and other supporting files. Link the issue in the pull request description
(`Fixes #N` or `Refs #N`). There is no `no-issue` exception. Keep a pull request under about
1,000 changed lines, not counting generated code, lockfiles, and docs (else add the label
`large-change` and state the reason). Use `.github/pull_request_template.md` for manual
hygiene checks. A promotion pull request (`staging` → `prod`)
is exempt from the single-issue and size rules.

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
  When all pass, it records a full pass in `.git/harbor-checked/<sha>`. Run full
  `scripts/check.sh` **only for promotions to `prod`**, never for deploys to `staging`. The
  backend tests need PostGIS with raster: Docker (testcontainers), or a server in
  `HARBOR_TEST_DATABASE_URL`.
- **`scripts/check.sh --staging`** runs a fast check of only the areas changed since
  `origin/staging`, without coverage floors or diff coverage. It skips code checks when only
  documentation changed. When all pass, it records a staging pass in
  `.git/harbor-checked/<sha>.staging`. This is **the only check command to run for every deploy
  to `staging`**.
- **`.githooks/pre-push`** checks direct local pushes to `staging`, `prod` and legacy branches `main` and `master`. It accepts
  either a staging pass or a full pass for `staging`, and requires a full pass for `prod`.
  It refreshes `origin/staging` even in single-branch clones and checks that the proposed
  commit is on staging. It rejects deletions and non-fast-forward updates on all four branches.
  It does not check feature-branch
  pushes. Contributors must run `scripts/check.sh --staging` (never
  full `scripts/check.sh` for a `staging` deploy) on the clean, rebased pull request head commit
  and record the result in the pull request before merging. Promotions to `prod` always
  require `scripts/check.sh` (full mode). Enable the hooks once per clone:
  `git config core.hooksPath .githooks`.
- Never skip the hook (`--no-verify`). Never write the record by hand.
- The security scans (gitleaks, govulncheck, gosec, `pnpm audit`) and the smoke tests are not
  in `scripts/check.sh`. Run the CI workflow by hand before a promotion to `prod`. Run smoke
  tests by hand after a staging or production deploy that changes application behavior, auth,
  or routes (not for documentation-only commits).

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

**No change goes directly onto `prod`. Only `staging` is promoted into `prod`.** This
has no exceptions: features, fixes, urgent hotfixes, docs, configuration, dependency updates
and reverts all take the same path. A change that reaches `prod` another way is a defect.

**Release access.** GitHub determines who can update `prod` from the permissions of the
account performing the action and the active branch rulesets. This applies to people and
automation alike. Check the [repository rulesets](https://github.com/Town-of-Provincetown/pierkeeper/rules)
and the pull request for required reviews, deployments and CI checks. These instructions
describe the workflow and grant no access.

1. **Finish on staging.** Every commit of the release is on `origin/staging`, deployed to
   staging, and `scripts/check.sh` (full mode) passed on the head commit.
2. **Validate on staging** with the matching sections of `docs/prod-launch-checklist.md`. For documentation-only changes, verify the merged GitHub commit
   (`docs/process/lifecycle.md#verification`).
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
- **Before promotion**, confirm that the exact commit passed `Release checks` and staging verification.
  Verify the effective rules on `prod` in GitHub, including any applicable exceptions.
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
| Every repository change names its issue and stays small; prod pull requests come from staging | `.github/pull_request_template.md` (manual checklist) | yes |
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
  `/api/v1/health`, the harbor map, `/apply`, `/login`, and the platform site. On staging and
  review environments they also sign in with a **staging-only** test account (secrets
  `SMOKE_EMAIL` / `SMOKE_PASSWORD`). That account never exists on production. The tests only
  read. Because `smoke.yml` runs only by hand, run it manually (Actions →
  Smoke tests → Run workflow, or the command below) after a staging or production deploy that
  changes application behavior, auth, or routes, and before promoting a release to `prod`.
  Documentation-only commits do not deploy and need no smoke test. Run by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a main page, add it to `e2e/tests/`.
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
