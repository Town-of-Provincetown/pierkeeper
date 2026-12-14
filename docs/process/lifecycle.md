# How work moves

Work goes from an idea to production in six steps. Each step has one owner. The tracker is
the board for all work and takes in ideas and feedback. GitHub Issues hold the full text of
the work, and people and agents build and merge on GitHub. Move work by its column in the
tracker, or by the `status: <column>` label on GitHub; both stay the same. Do not use
"HMDB Kanban".

Each developer uses the AI they like. A step names a role, never a tool. One rule:
**the session that builds a change does not verify it.** The same agent can refine an issue
and build it. A different session checks the build on staging.
A person can do any step when an agent is not available.

| Step | Who | What they do | The column after the step |
|---|---|---|---|
| 1. Idea | Anyone | Files an idea or feedback in the tracker (or with the Feedback button), or files a GitHub issue in the short form ([issues.md](issues.md)). | **backlog** |
| 2. Context | A person, or an agent for a design | Adds what is missing, so that the issue is clear. For a page, makes the design in Claude Design and copies it to `docs/designs/<feature>/`, with a picture of each screen ([design-handoff.md](design-handoff.md)). | **refinement** |
| 3. Refine | An agent, usually with a person | Checks the issue against the code on `staging`. Writes the body in the short form and adds the Plan. Breaks a large issue into smaller issues ([issues.md](issues.md)). | **ready to build** |
| 4. Build | An agent | Takes the issue in **ready to build** that a person names. Follows the Plan in the issue, and updates the Plan when it changes. Writes tests for what the issue describes. Opens a pull request into `staging`, merges it into `staging`, and moves the issue to **staging review** ([git-and-release.md](git-and-release.md)). | **in progress**, then **staging review** |
| 5. Verify | An agent that did not build it | Checks on staging that the build does what the issue says. Posts one comment with the result ([verifying.md](verifying.md)). | **ready to promote**, or back to **in progress** |
| 6. Release | Account with release access in GitHub | Confirms required CI checks and fast-forwards `prod` to the verified commit on `staging` ([git-and-release.md](git-and-release.md)). | **done** |

## Rules

- Build only from **ready to build**. An issue moves to **ready to build** only when it is clear, has the
  short form and is small enough for one block of work.
- A person decides what each agent works on. An agent does not pick its own next issue.
- An issue holds only what [issues.md](issues.md) allows. Refinement adds the Plan. An issue
  moves to **ready to build** only when it has a Plan.
- Until the issue is in **done**, the issue is the specification. After that, the code is
  the source of truth for that page.
- A small change has no design, for example a bug fix or a change to words. The person or
  agent that files it in the short form can move it to **ready to build**. Its verification is the
  tests, plus a check on staging when a page changes.
- A promotion lists each issue that it moves to **done**. Each issue is in
  **ready to promote**, or the promotion says why not.

## The commands

### GitHub issues

Columns are `status: <column>` labels on GitHub and columns in the tracker. Moving work in
either place keeps both the same.

List the issues in one column, by priority. Write the column name in lower case. Change
`refinement` to the column that you work:

```sh
gh issue list --repo Town-of-Provincetown/pierkeeper --state open --label "status: refinement" --limit 300 --json number,title,labels --jq '
  map({n: .number, t: .title,
       p: ((.labels // []) | map(.name | select(test("^P[123]$"))) | first // "none")})
  | sort_by(.p, .n)[] | "\(.p) #\(.n) \(.t)"'
```

Always give `--limit`. Without it, `gh` lists only 30 items.

Read one issue: `gh issue view <n> --repo Town-of-Provincetown/pierkeeper --json body,labels,comments`.

Move one issue to a column. Define the function once in the shell, then run it, for example
`board_move 56 "in progress"`. It replaces any existing `status: ` label.

```sh
board_move() {
  cur=$(gh issue view "$1" --repo Town-of-Provincetown/pierkeeper --json labels \
    --jq '[.labels[].name | select(startswith("status: "))] | join(",")')
  if [ -n "$cur" ]; then
    gh issue edit "$1" --repo Town-of-Provincetown/pierkeeper --remove-label "$cur" --add-label "status: $2"
  else
    gh issue edit "$1" --repo Town-of-Provincetown/pierkeeper --add-label "status: $2"
  fi
}
```

### Tracker ideas and feedback (agent API)

Create one key for each person and each tool, in each instance (`staging.pierkeeper.com` and
`pierkeeper.com`), on `/admin/tracker/api-keys`. Name each key for its user and tool.
Put the key in `TRACKER_API_KEY` and set `TRACKER_BASE` (for example
`https://staging.pierkeeper.com`).

List open ideas and feedback (`source=other`; leave out `source=other` to include mirrored
GitHub issues):

```sh
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" \
  "$TRACKER_BASE/api/v1/tracker/items?source=other"
```

Read one tracker item (with links, comments, and history):

```sh
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" \
  "$TRACKER_BASE/api/v1/tracker/items/<number>"
```

Add a comment to a tracker item:

```sh
curl -fsS -X POST -H "Authorization: Bearer $TRACKER_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"body":"Your comment."}' \
  "$TRACKER_BASE/api/v1/tracker/items/<number>/comments"
```

## When a check fails

1. The verifying agent posts each failed check, with what it saw.
2. It moves the issue back to **in progress**.
3. The building session fixes the build in a new pull request. The verifying agent checks again.

Sometimes the issue or the design is wrong, not the build: it cannot be built, or the build
is better. Then the Town decides. Change the issue, and the design when necessary, and say what
changed in a comment on the issue. Do not accept a difference without a decision.

## Prompts that start each step

Use these prompts as they are, or change the names in them. They work with any agent.

- **Step 1:** "File an issue for <the idea>. Follow `docs/process/issues.md`."
- **Step 3:** "Refine issue #N. Follow `docs/process/issues.md`."
- **Step 4:** "Build issue #N. Before you start, open every picture in
  @docs/designs/<feature>/screens/." Some agents do not open a picture from a path by
  themselves, so name the pictures in the prompt with `@`.
- **Step 5, in a session that did not build it:** "Verify issue #N on staging. Follow
  `docs/process/verifying.md`."
