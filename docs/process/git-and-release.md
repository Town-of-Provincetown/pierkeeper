# Git and release workflow

`AGENTS.md`, "How we work", has the short form. This file has the detail. Update it in the
same change as the code it describes (convention #12).

## Branches

- **`dev`** integrates experiments for developers.
- **`staging`** holds the selected candidate. It deploys to Railway's `staging` environment.
  A commit on `staging` is reviewable work, not approval for production.
- **`main`** is the production branch. It deploys to Railway's `production` environment.
- **Each task has its own branch and worktree,** made from `origin/staging`
  (`git worktree add <folder> -b <agent>/<topic> origin/staging`). Nobody commits on
  `main` or directly on `staging`. The pre-commit hook refuses a commit while `main` is
  checked out.
- A shared checkout can hold the work of a different session. Never stage, stash or discard
  files you did not change. Stage your own paths by name, never `git add -A` or
  `git commit -a`.

## Select features for review

1. Fetch all three branches. Start each independent feature from the stable staging tip.
2. Commit the feature with tests and a reference to its issue. Run `scripts/check.sh --staging`.
3. Open a pull request into dev. Require **Release checks**. Keep the original branch after merge.
   Record the pull request number and head SHA. If GitHub deletes the branch, fetch `refs/pull/<number>/head` and verify that SHA.
4. Verify the dev deployment, town path and commit. Keep the issue in progress.
5. Record a person's selections. Merge only those original branches into a new candidate from staging.
   Include approved prerequisites. Never merge all of dev into staging.
6. Run the combined checks. Obtain review on the candidate pull request into staging.
   Repeat review after any change. Verify the deployed staging SHA before moving the issues to staging review.
7. Revert discarded experiments in dev. Merge staging back into dev regularly.
   Run `scripts/promotion-drill.sh` to rehearse these steps without a remote.

Reserve a unique next migration number before integrating a feature. Check migration order against staging again before selection.
Renumber unpublished conflicts. Never edit a migration that staging or production applied.
Reset disposable dev if a discarded migration prevents an independent selection.
Use additive migrations during overlap. Remove old columns in a later release.

## Checks

CI runs on pushes and pull requests for dev, staging and main. Enable Railway wait for CI only after the corresponding workflow runs.
Use the [activation procedure](../architecture/sites.md). Smoke tests and AI review remain manual.

- **`scripts/check.sh`** runs what CI ran: `make generate` with no diff, `go vet`, the
  backend suite against PostGIS with its coverage floor, the web type checks, the web suite
  with its coverage floors, the production build, and the diff coverage of the added lines.
  When all pass, it records a full pass in `.git/harbor-checked/<sha>`. Run full
  `scripts/check.sh` **only for promotions to `main`**, never for deploys to `staging`. The
  backend tests need PostGIS with raster: Docker (testcontainers), or a server in
  `HARBOR_TEST_DATABASE_URL`.
- **`scripts/check.sh --staging`** runs a fast check of only the areas changed since
  `origin/staging`, without coverage floors or diff coverage. It skips code checks when only
  documentation changed. When all pass, it records a staging pass in
  `.git/harbor-checked/<sha>.staging`. This is **the only check command to run for every deploy
  to `staging`**.
- Enable hooks with `git config core.hooksPath .githooks`. Direct pushes to dev or staging require a checked commit.
  Main requires the full check and the exact current staging tip. Never bypass the hook or create records by hand.
  A local hook cannot protect a GitHub merge. Verify the repository rules separately.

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

## Release: staging to main

**No change goes directly onto `main`. Only `staging` is promoted into `main`.** This
has no exceptions: features, fixes, urgent hotfixes, docs, configuration, dependency updates
and reverts all take the same path. A change that reaches `main` another way is a defect.

**Arel approves and promotes.** Pete's work needs Arel's approval. Arel's own work needs no
other approval. An agent never promotes without that approval.

1. **Finish on staging.** Every commit of the release is on `origin/staging`, deployed to
   staging, and `scripts/check.sh` (full mode) passed on the head commit.
2. **Validate on staging** with the matching sections of `docs/prod-launch-checklist.md`, and
   get the approval. For documentation-only changes, verify the merged GitHub commit
   (`docs/process/lifecycle.md#verification`).
3. **Open the promotion pull request:**
   `gh pr create --base main --head staging --title "Release: <summary>"`. Its body lists
   the commits (`git log --oneline origin/main..origin/staging`), the issues that move to
   **done** (each in **ready to promote**, or the reason why not), and every production step
   (variables, migrations, manual checks). Run the CI workflow by hand for the security scans.
4. **Fast-forward:** `git push origin <checked staging sha>:main`. GitHub then marks the
   pull request as merged. **Never use GitHub's merge button for a promotion:** it makes a new
   commit that was not checked, and it breaks the next fast-forward.
5. **Verify production** (`/api/v1/health`, the deploy log). Move each issue whose commits are
   on `main` to **done** and close it, with a comment that names the commit.
   `git log origin/main..origin/staging` lists the work that is not on production.

Other rules:

- **Never rewrite pushed history** of `main` or `staging`: no force push, no reset, no
  rebase of pushed commits. Fix a mistake with `git revert` on `staging`.
- **Urgent hotfix:** the same path, only faster. When `staging` holds work that is not
  approved for production, `git revert` that work on `staging` first (checked), then promote
  the head of `origin/staging`. Never cherry-pick onto `main`.
- **Rollback:** to stop the damage at once, redeploy the previous production deployment in
  Railway. Then fix forward or revert on `staging`, and promote, so `main` again matches
  what runs.
- **`staging` always contains `main`.** If `main` has a commit that `staging` lacks,
  merge `main` into `staging` first.
- **Keep staging and production separate:** databases, buckets, credentials, Stripe modes
  and variables are never interchangeable.

## Automated checks

These checks run without anyone asking, so each change is tested, scanned and read before
production. Each one says in plain words what is wrong. Do not turn a check off to make a
change pass. Fix the change.

| Check | Where | Blocks? |
|---|---|---|
| Tests, coverage floors, contract | `ci.yml` jobs backend, web, contract | yes |
| Diff coverage: at least `DIFF_COVERAGE_MIN` (80) % of the executable lines a change adds | `ci.yml` job diff-coverage (`backend/cmd/diffcover`) | yes |
| Secrets in the whole history (gitleaks) | `ci.yml` job security | yes |
| Known vulnerabilities the Go code reaches (govulncheck) | same | yes |
| Go security lint (gosec, `G115` off) | same | yes |
| npm packages with a high or critical advisory (`pnpm audit`; a transitive fix the parent has not shipped is an `overrides` entry in `pnpm-workspace.yaml`) | same | yes |
| AI review of tests and security | `ai-review.yml` | no (a comment) |
| Every repository change names its issue and stays small; main pull requests come from staging | `.github/pull_request_template.md` (manual checklist) | yes |
| Smoke tests in a real browser on the deployed site | `smoke.yml` + `e2e/` | no (fix forward or roll back) |
| Dependency updates | `.github/dependabot.yml`, weekly pull requests into `dev` | n/a |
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
  read. Run `smoke.yml` manually (Actions →
  Smoke tests → Run workflow, or the command below) after a staging or production deploy that
  changes application behavior, auth, or routes, and before promoting a release to `main`.
  Documentation-only commits do not deploy and need no smoke test. Run by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a main page, add it to `e2e/tests/`.
- **Dependabot** opens grouped minor and patch pull requests into `dev` each Monday, and
  security updates at once. Each one takes the normal path.

## Speed notes

- **CI runs only what changed** (`scripts/ci-changes.sh`, tested by
  `scripts/ci-changes_test.sh`). It compares the commit with the newest green ancestor:
  `backend/` runs the backend jobs, `web/` or `e2e/` the web job, and the contract,
  `packages/`, lockfiles, workflows, scripts or any unknown path run everything. `docs/` and
  `*.md` run only gitleaks. To test everything, run CI by hand; a "Re-run" of a green run tests
  nothing. The backend suite runs as 4 shards (`scripts/backend-test-shard.sh`), and the job
  "Coverage floor and the changed lines" joins them. A `main` run is never cancelled.
- **Railway** keeps the Go and pnpm caches in cache mounts, and builds Go and the web app at
  the same time. A push that changes only `docs/`, `*.md` or `.github/` does not deploy.
  **A secret change needs no CI:** set the variable with `--skip-deploys`, then run
  `railway redeploy` (it reuses the image).
