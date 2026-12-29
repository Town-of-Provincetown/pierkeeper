# Releases

PierKeeper is pre-release at CI/CD level 1 (Alpha), with one exception in the
[Town CI/CD standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md#promotion):
people move changes to staging and production. Only a person can approve a change of level.

| Environment | Branch | How a change gets there | Checks |
| --- | --- | --- | --- |
| [Development](https://dev.pierkeeper.com) | `development` | Anyone merges a pull request with finished work. Railway deploys it at once. | Full CI, then Railway build, migration and health check |
| [Staging](https://staging.pierkeeper.com) | `staging` | A person opens and merges a pull request from `development` | Full CI, and development must serve the change |
| [Production](https://pierkeeper.com) | `production` | A person opens and merges a pull request from `staging` | Full CI, and staging must serve the change |

Full CI runs the tests for the parts that a change touches. For a file move, [CI checks both the old and new paths](../../scripts/ci-changes.sh). A change to documents only skips the backend and web tests.

Keep all three environments separate, including their databases, credentials and storage.
The Railway environment for `development` is named `dev`. Only it accepts the shared demo account.

## Daily work: a pull request into development

Development holds finished work, so that people can check that the changes work together.
Keep an experiment on its own pull request. Test it on the [temporary site](../architecture/deployment.md#pr-review-environments-internalpreviewdb) that Railway makes for the pull request.
Close the pull request if nobody wants the experiment.

1. Enable the hooks once per clone with `git config core.hooksPath .githooks`.
2. Use a task worktree. Commit only your files and run focused tests.
3. Rebase the task branch on `origin/development`. Push the task branch and open a pull request into `development`.
4. [Verify the change](review.md#verification) on the preview. For changes that do not deploy, inspect the proposed files instead. Get the [independent review](review.md#agent-review-of-risky-changes) when required. Address its findings.
5. Wait for **Release checks**. This usually takes 4 to 6 minutes and can take 12. Check that any required review covers the current changes. Follow [Rule files](#rule-files) for approval. An agent queues the pull request only after the user confirms the implementation is done. The one exception to user confirmation is a [revert of its own change](#if-a-change-breaks-development). Auto-merge can queue the change with `gh pr merge --auto`.
6. The queue runs all the tests with the latest `development` and the pull requests ahead of yours. This usually takes 6 more minutes. Then it merges your pull request.
   If the tests fail, the queue removes your pull request. Bring in the latest `development`, fix the problem and repeat steps 4 and 5.
7. For deployed changes, watch **Verify development** in the **Release** workflow. Record the result or explain why the deployment does not apply.
8. [Verify the merged change](review.md#verification). Check the [conditions for Done](lifecycle.md#when-work-is-done) and confirm any status change or closure with the user.

### Rule files

Rule files tell agents what to do, or control what GitHub checks. [`.github/CODEOWNERS`](../../.github/CODEOWNERS) lists them:
`AGENTS.md`, `CLAUDE.md`, agent settings, `docs/process/`, `docs/architecture/conventions.md`, `.githooks/`, `.github/`,
the scripts that CI runs, the coverage tool and its settings, and `.gitleaksignore`.

- Put a change to a rule file in its own pull request, so that other work does not wait for the approval.
- If a code change needs a rule file change, open both pull requests together and link them. Use one pull request only if you cannot split them.
  For example, an upgrade of a code generator changes a CI workflow and the generated code together.
- The other maintainer must approve the pull request before it merges. GitHub refuses the merge without this approval. The only exception is an urgent change (below).
- An agent must not approve a pull request on its own.

**Urgent changes.** If the other maintainer is away and a delay would cause harm, a maintainer can merge a change to a rule file without the approval.
For example, a wrong rule stops everyone's work. Only a person can decide this and do these steps. An agent can prepare the pull request.

1. Write on the pull request why it cannot wait.
2. Wait for **Release checks**. The tests and the merge queue still apply.
3. Check that no other change to a rule file waits with auto-merge on, because it can merge too.
4. In the GitHub settings, turn off only the approval rule for `development`. Add the pull request to the queue. When it merges, turn the rule on again at once.
5. Tell the other maintainer, who reviews the change when they are back.

### If a change breaks development

Development is broken if the tests fail, the site does not start, or something that people rely on stops.
Revert the change first. Then fix it in a new pull request.

- An agent can revert its own change without asking, and then tells its user. For the change of another person, it asks its user first.
- Use a normal pull request for the revert. Say what broke. Recommend a [status](lifecycle.md#after-the-work-and-review) and wait for user confirmation.
- Do not revert a database migration that ran on development. Fix it with a new migration.
- A small defect, such as a typo or a layout problem, gets a normal fix.

## Prepare the release summary

Give the release owner advice. Do not open, approve or merge a promotion, start a workflow, deploy or roll back.

1. Read [Promotion](#promotion-people-open-the-pull-requests) and the [Town standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md). Record the source and target commits.
2. List every change that would move, including linked rule changes. Refresh the summary if either branch moves.
3. Link the [evidence for Done](lifecycle.md#when-work-is-done) for each change. Flag missing or outdated reviews and failed checks.
4. Check the source deployment evidence. For migrations, identify incompatible versions and [recovery limits](rollback.md#choose-a-recovery).
5. For finance, list the [checks a person runs on staging](../prod-launch-checklist.md) before production. Use the promotion route below.

Return the commits, changes, evidence, gaps and next decision. Include a draft [release note](#release-note) for production. Keep sensitive details [private](review.md#private-reporting).

## Promotion: people open the pull requests

**Agents stop at `development`.** An agent can prepare the summary, report check results and
fix problems on `development`. A person opens and merges each promotion pull request.

1. Agree on the release with the other maintainers. A pull request moves everything on its source branch.
   Confirm that each change meets the [conditions for Done](lifecycle.md#when-work-is-done). Do not promote a risky change that nobody checked on development.
2. Open a [pull request from `development` into `staging`](https://github.com/Town-of-Provincetown/pierkeeper/compare/staging...development).
   Tell people to hold merges into `development`, or accept that a new merge joins the pull request and starts the checks again.
3. Wait for **Release checks** and **staging promotion**. Merge with a merge commit.
4. Wait for **Verify staging**, then review the change on staging.
5. Open a [pull request from `staging` into `production`](https://github.com/Town-of-Provincetown/pierkeeper/compare/production...staging). Put a [release note](#release-note) in its description.
6. Wait for **Release checks** and **production promotion**. Merge with a merge commit.
7. Wait for **Verify production**, then check the main pages.

GitHub refuses direct pushes on all three branches. It also refuses squash merges and rebase merges on `staging` and `production`.
Those merges would make the branches drift apart. Fix a problem on `development` and promote it the same way.
GitHub cannot tell a person from an agent that uses that person's account, so agents must follow this rule.

`scripts/release.sh` makes the deployment checks. It calls each canonical hostname at its Railway origin.
If a domain is recreated, update its Railway target there and in `scripts/release_test.sh`.
Separately verify public DNS and Cloudflare routing with `curl -fsS https://<host>/api/v1/health` for each site.
Railway skips changes confined to Markdown, `docs/` or `.github/`, so they need no deployment.

### Release note

Each pull request into `production` needs a public release note, also for an urgent fix. This is a rule of the [Town standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md#release-notes).
The Town shows the note under **Recent updates** on WoodBlock, its list of tools. Put one of these lines in the description of the pull request:

```text
Release note (pierkeeper): Harbor staff can export the list of permits to a spreadsheet.
No public impact: Only tests and documents changed.
```

- Write one plain sentence of 12 to 200 characters. Say what people can now do. The first section of each pull request in the release can help.
- If the release has many changes, choose the most useful one. WoodBlock shows only the newest note for each tool.
- Start the line at the left edge, without a bullet, a checkbox or a quotation mark. If not, WoodBlock does not find it.
- An agent can write a draft. The person who opens the pull request checks it, because WoodBlock publishes it about an hour after the release and nobody reviews it again.
- Do not describe a security problem or name a person.
- If the note is missing after the merge, add it to the description of the merged pull request.

## Urgent fixes to production

An urgent fix uses the normal route. There is no direct route to production.

1. If only the web pages broke and nothing under `backend/` changed, a person can first redeploy the previous version in Railway ([recovery](rollback.md)).
2. Make the fix as a small pull request into `development`. The tests must pass.
3. A person checks what else is on `development` and `staging`, because it goes live with the fix.
4. A person opens the promotion to staging, checks the fix there, and then opens the promotion to production.

## Failed deployments

Railway keeps the previous version online when a new one fails its build, migration or health check.
Nothing rolls back or moves forward by itself. A person decides. See [recovery](rollback.md).

## On-demand checks

Use `scripts/check.sh --staging` for changed areas or `scripts/check.sh` for the full local suite.
CI runs on each pull request into the three branches. It includes security scans and coverage checks.
Run CI on `development` by hand to find failures before a promotion: `gh workflow run ci.yml --ref development`.
Browser smoke tests and AI review are manual. Fix defects and keep the coverage floors.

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
  fallback is the secret `ANTHROPIC_API_KEY`. With neither, the job says so and passes. The agent writes a local report. Only the prompt limits writes to that file. A workflow step publishes `review.md`. The model is `claude-opus-5-5`. See [review limits](review.md#agent-review-of-risky-changes).
- **Smoke tests** (`e2e/`, Playwright, `pnpm --filter @harbor/e2e smoke`) check
  `/api/v1/health`, the harbor map, `/apply`, `/login`, and the platform site. On staging and
  review environments they also sign in with a **staging-only** test account (secrets
  `SMOKE_EMAIL` / `SMOKE_PASSWORD`). That account never exists on production. The tests only
  read. Staging also needs the invitation (secrets `SMOKE_INVITE_USER` / `SMOKE_INVITE_PASSWORD`). Start the workflow from Actions → Smoke tests → Run workflow.
  Documentation-only commits do not deploy and need no smoke test. Run by hand with
  `SMOKE_TENANT_URL=https://staging.pierkeeper.com/provincetown SMOKE_APEX_URL=https://staging.pierkeeper.com pnpm --filter @harbor/e2e smoke`.
  When you add a main page, add it to `e2e/tests/`.
- **Dependabot** opens grouped minor and patch pull requests into `development` each Monday, and
  security updates at once. Each one takes the normal path.
