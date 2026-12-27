# How to work on an issue

Use the **Status** field in the [PierKeeper GitHub project](https://github.com/orgs/Town-of-Provincetown/projects/3) for each [issue](https://github.com/Town-of-Provincetown/pierkeeper/issues).
The issue describes the work. Its open or closed state is a separate decision.
Priority and area labels describe the work. They do not set its status.
The [console tracker](../architecture/platform-console.md) mirrors project statuses. Moving a GitHub card writes the same project field.

## When the user directs an agent

Start the requested work at any status, including Backlog and Done.
A missing status, plan, design, or prior review does not prevent work.
The user chooses the issue and the scope. The agent does not select its own next issue. Follow that request even if it covers several steps.

| GitHub Status | What it means |
|---|---|
| **Backlog** | An idea, request, or problem needs more detail. |
| **Ready** | The request is clear enough to start. |
| **In progress** | Someone is working on the request. |
| **In review** | The work is ready for review, someone is reviewing it, or it merged and does not meet the conditions for Done yet. |
| **Done** | The work that resolves the issue meets the [conditions for Done](#when-work-is-done). |

For **Backlog**, add useful details to the issue as you work toward **Ready**.
Include the expected result, examples, acceptance criteria, a design link, or a short [plan](issues.md#the-plan) as appropriate.
Record open questions. If the user asks for implementation, continue through implementation.

Keep priority and area information when the status changes. Use P1 for launch, P2 for soon after launch, and P3 for later.
Check existing work on `development` and coordinate with other contributors to avoid duplicate changes.

## After the work and review

1. Summarize the work, the review result, and what remains.
2. Recommend a status that fits the result. Usually this is one step forward.
3. Confirm the final status with the user. Include whether to leave the issue open, close it, or reopen it.
4. Until the user confirms, leave the status and issue state unchanged.
5. Apply the confirmed decision in GitHub and check the result.

The user can keep the status, move it back, or skip steps.
For example, after a Backlog review, ask “Move this to Ready and keep it open?”
If the user requested a full implementation from Backlog, propose Done once the complete change meets the [conditions for Done](#when-work-is-done).
A partial change, a design mockup for a feature, or an open pull request does not complete that feature.

Check the merged commit on `development` before setting **Done**.
If the deployment or a check fails, fix or revert the change in a new pull request ([release guide](git-and-release.md#if-a-change-breaks-development)). The issue stays **In review** or moves back.
Record the [deployment results](git-and-release.md) of staging and production separately. They do not determine issue status.
Use `Refs #N` in commits and pull requests to avoid closing an issue before the user decides.

### When work is Done

An ordinary change is **Done** when all of these are true:

1. A person tried it on the temporary site of its pull request and said that the work is done. This is the same approval that lets an agent merge it.
   If the site cannot show the change, the person decides from the pull request.
2. The complete change merged into `development`.
3. The deployment to development is healthy: **Verify development** passed. A change that Railway skips, such as documentation, needs no deployment.

A [risky change](#agent-review-of-risky-changes) needs one more check. After the merge, a second agent session or a person checks it on development against the issue.
The session that built the change does not do this check.

These conditions apply to work that starts after this rule merged. Do not reopen or check older work because of them.

## Verification

The builder runs focused tests and tests the change before the merge. For a risky change, a separate session or a person also verifies it against the issue,
on development, after the merge. The user can ask for this check on any other change.
Review can start at any status. Report the result to the user before changing the status.

- **Application, API, schema, or asset changes** — Check the temporary site of the pull request before the merge. Sign in there as each role that the change affects. Check [development](https://dev.pierkeeper.com) after the merge, when Railway deploys the change. Never sign in to production for verification.
- **Documentation only** — Inspect the exact commit on `development`. The [Release workflow](../../.github/workflows/release.yml) skips changes confined to `docs/`, Markdown, or `.github/`.

### Agent review of risky changes

Three kinds of change need an agent review before they join the merge queue:

- database migrations
- payments and finance: fees, invoices, refunds and Stripe
- sign-in, permissions and the separation of town data

1. Start a new agent session. The session that wrote the change does not review it.
2. The new session reads the code and posts its findings on the pull request.
3. The author fixes or answers each finding. Then the pull request can join the queue. No person has to approve it.

This repository is public. Do not describe a security problem in live code on the pull request. Tell a maintainer privately.
A plain revert does not need this review. The [check on development](#when-work-is-done) after the merge stays.
The review does not replace the check of the whole release by the person who approves it.
A person still checks finance changes on staging before production ([checklist](../prod-launch-checklist.md)).

### Steps for deployed changes

1. Read the issue. If it names a design folder, read its `README.md` and open every picture in `screens/`.
2. List one check for each behavior the issue describes (or each reproduction step for a bug).
3. Open each named page on the site that you check (for example `https://dev.pierkeeper.com/provincetown/console/vessels/<id>`).
4. Run every check. Check changed pages at `1440 px` and `390 px`, and capture screenshots.
5. Check the browser console and record any errors.
6. Run smoke tests by hand if the change touches core routes, auth, or release readiness ([git-and-release.md](git-and-release.md)).
7. Record one verification report. Include each failure and the evidence for it.

### Steps for documentation-only changes

1. Read the issue and inspect the merged commit on `origin/development`.
2. Check the diff against the request and follow the changed links.
3. Record the result. Documentation alone requires no staging visit or smoke test.

### Verification rules and comment format

- Read only on staging unless a check requires a test record; put `(test)` in any test record name and list it in the comment.
- Never post screenshots showing real personal data.
- Describe failures clearly (page, width, expected design or issue rule, and what you saw).
- Check only what the issue specifies; file unrelated bugs separately. If the issue or design is wrong and the build is right, ask the person responsible for the issue to resolve the discrepancy.
- Do not commit screenshots to the repository; save them in `designs/<feature>/verification/<date>/` on the shared drive when available.

```markdown
## Verification (review environment, staging, or GitHub commit)

Commit: `<sha>` · Date: <date> · Checked by: <the agent and the person who ran it>
Scope: <review URL, staging URL, or GitHub commit>
Design: `docs/designs/<feature>/`, or none

| Check | Result | What I saw |
|---|---|---|
| The admin adds a vessel photo | Pass | |
| The facts come first on a phone | Fail | At 390 px the Logbook is above the facts. `screens/main-phone.png` shows the facts first. |

Console errors: none (or "not applicable — docs only").
Test records: none.
Screenshots: <the folder, or "not saved" / "not applicable — docs only">

Result: Failed
```

Use `Passed`, `Failed`, or `Blocked` for the review result. Explain any blocked checks.
For a failure, describe the correction and verify the updated work again.
Follow [After the work and review](#after-the-work-and-review) for the status decision.

## GitHub commands

Read the issue and check the `pierkeeper` entry in `projectItems`. Replace `123` with the issue number.

```sh
repo=Town-of-Provincetown/pierkeeper
number=123
gh issue view "$number" --repo "$repo" --json title,body,comments,state,projectItems
```

List Ready issues in the project.

```sh
gh issue list --repo "$repo" --state all --limit 1000 --json number,title,projectItems --jq '
  .[] | select(any(.projectItems[]?; .title == "pierkeeper" and .status.name == "Ready"))
  | "#\(.number) \(.title)"'
```

After the user confirms, set **Status** in [project 3](https://github.com/orgs/Town-of-Provincetown/projects/3) or use the command below.
Replace `Ready` with the confirmed status. Check the project and issue state afterwards.

```sh
gh project item-edit 3 --owner Town-of-Provincetown \
  --url "https://github.com/$repo/issues/$number" --field Status --value "Ready"
gh issue view "$number" --repo "$repo" --json state,projectItems
```

If the project item is missing or inaccessible, report that to the user and continue the requested work.
Do not substitute a label for a missing status.

### Tracker ideas and feedback (agent API)

Create one `tracker`-scoped key per person and tool on `/console/tracker/api-keys`. Set `TRACKER_API_KEY` and `TRACKER_BASE` (for example `https://staging.pierkeeper.com`):

```sh
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" "$TRACKER_BASE/api/v1/tracker/items?source=other"
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" "$TRACKER_BASE/api/v1/tracker/items/<number>"
curl -fsS -X POST -H "Authorization: Bearer $TRACKER_API_KEY" -H "Content-Type: application/json" \
  -d '{"body":"Your comment."}' "$TRACKER_BASE/api/v1/tracker/items/<number>/comments"
```

GitHub is public. Never copy the name, the email or a picture of the person who sent feedback
to an issue, a pull request or a commit. Give the tracker number instead.

## Example requests

- “Add acceptance criteria to this Backlog issue and suggest the next status.”
- “Build issue #N and open a pull request into `development`.”
- “The work on issue #N is done. Merge it into `development`.”
- “Verify issue #N on staging and recommend a status.”
