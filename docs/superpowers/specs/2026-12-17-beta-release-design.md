# Proposed Beta releases for PierKeeper

**Proposal only.** PierKeeper remains at Level 1 (Alpha). Follow the [Alpha release procedure](../../process/git-and-release.md) until the Town approves Level 2 (Beta) and the new controls take effect.

This proposal follows the [Town standard at 254d9311](https://github.com/Town-of-Provincetown/.github/blob/254d9311dbfbb85ebca122212c7dde254df65996/CI-CD-standard.md). PierKeeper adds a manual start and human approval for production.

## 1. Contribute through a task branch

When Beta takes effect, change the default branch on GitHub from `production` to `development`. Verify that GitHub selects `development` as the base for a new task pull request.

1. Fetch the latest branches. Start each task in a separate worktree on a branch from `origin/development`.
2. Make small commits. Push the task branch and open a pull request against `development`.
3. Run the build, lint, type checks, relevant tests, API contract checks and secret detection before merge.
4. Allow authorized contributors to squash merge their own pull requests after the required checks pass.

Contributors cannot push directly to any shared branch. Squash each task once. Preserve history during promotion so reviewers can trace each release to its tasks.

### 1.1 Keep documentation current

1. **Contributor.** In each task pull request, link the documentation you updated or explain why it remains accurate. For example, a bug fix may restore the behavior that the guide already describes.
2. **GitHub checks.** Block the merge if the contributor omits this decision. Check known relationships between code and documentation. For example, flag a database migration or API change that lacks an update to the relevant guide. When a rule requires an update, identify the missing document and block the merge until the contributor updates it.
3. **AI review.** Compare the change with the relevant documentation. Report discrepancies with links to the code and text. A person evaluates these findings. An AI finding alone does not block a merge.

For promotion pull requests, automation includes the documentation decisions from the task pull requests.

For documentation alone, check the changed files and links. A documentation check provides no evidence of a deployment.

## 2. Promote automatically to staging

1. After integration, automation opens a promotion pull request from `development` to `staging`.
2. Repeat the fast checks. Run the full automated suite, enforce existing coverage thresholds and run full security scans.
3. Automation merges the current candidate only after all required checks pass.
4. Verify the exact staging deployment, application health, database and PostGIS. Run browser tests for critical user tasks on staging.
5. Run the same read-only smoke tests for critical public features that production will run. Record the staging commit and each result.

All required staging checks must pass on the current candidate before a maintainer can start a production release. If a check fails, skips or returns no result, notify the maintainer and stop. Production stays unchanged. Resolve the problem and rerun the checks on the current candidate.

## 3. Start production releases manually

1. A maintainer starts a release for the current verified staging commit.
2. Automation opens a promotion pull request from `staging` to `production`. It generates a release summary in the pull request before requesting approval.

   - Identify the current production commit and the verified staging commit. Summarize the changes between them.
   - Link the related pull requests and issues. List the contributors and any database migrations.
   - Link the automated test results for this candidate. Distinguish passed, failed, skipped and pending checks.
   - List required manual checks, including applicable finance checks. Show recorded results and flag missing evidence.

3. One designated human approver authorizes the release before the production branch advances. The approver can start the release and contribute changes to it. Agents cannot approve.
4. Immediately before merge, check the approved candidate, production target, required checks and release hold again.
5. Merge only the approved candidate. Railway deploys on merge. Verify the live revision and health. Repeat the critical public smoke tests from staging before clearing the release hold.

Cancel a pending release when staging advances. Invalidate approval if the source, target or proposed merge changes. Generate a new summary for the revised candidate. Require fresh checks and approval. Never transfer approval to another revision.

### 3.1 Test critical public features

Automation runs the same critical public tasks first on staging and again after deployment to production. These tests never sign in or change records. For example, open a town’s public page and verify that visitors can view the available permit types. Record the live revision and each result.

If a critical public task fails in production, mark the release as failed and start automatic recovery under section 4. This applies even when the application, database and PostGIS health checks pass.

If the test runner cannot complete a production check, keep the hold and alert the maintainer. Leave the release unverified until the check runs. A missing result alone does not establish that the public feature failed.

## 4. Recover from a production failure

Pause releases and alert the maintainer. A hold blocks further releases. A rollback restores the previous version and leaves the hold in place. If the previous release still serves traffic, verify it in place. Otherwise restore it automatically without waiting for approval only when all three conditions hold.

1. The previous release has a recorded passing verification.
2. It can safely use the current schema, data and stored files, including any applicable telemetry formats, dataset pointers and checksums.
3. A final check immediately before recovery confirms that the failed release is still current.

If any condition fails or remains uncertain, stop automatic recovery and escalate. Never reverse migrations or restore backups automatically.

Repeat the health checks and critical public smoke tests after recovery. Record the restored revision and results. Keep the failed run marked as failed. Follow the [rollback procedure](../../process/rollback.md). Keep the hold until a maintainer reviews the incident, reconciles the branches and verifies production.

## 5. Decisions before activation

- Name the production approvers. Confirm how GitHub distinguishes human approval from an agent using the same account.
- Verify how promotion preserves the tested revision. Test cancellation when either branch changes during approval.
- Identify which documentation rules GitHub can enforce reliably. Test both a required update and a justified decision to leave documentation unchanged. Confirm the checks for workflow changes. Demonstrate that no skipped job counts as deployment evidence.
- Identify the critical public tasks and the expected result for each. Verify that a staging failure blocks production. Rehearse a production task failure with passing health checks and a separate test runner failure.
- Rehearse recovery and hold removal before switching the release workflow.
