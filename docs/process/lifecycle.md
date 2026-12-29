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

A [risky change](review.md#agent-review-of-risky-changes) needs one more check. After the merge, a second agent session or a person checks it on development against the issue.
The session that built the change does not do this check.

These conditions apply to work that starts after this rule merged. Do not reopen or check older work because of them.

## Review and verification

The [review guide](review.md) holds the two review jobs: the [agent review of a risky change](review.md#agent-review-of-risky-changes)
before the merge, and the [verification](review.md#verification) of a change against its issue.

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
