# How work moves and is verified

Work moves from an idea to production in eight board columns. GitHub Issues (`Town-of-Provincetown/pierkeeper`) hold the full text, and the tracker (`/console/tracker`) mirrors the board. Move work by its column in the tracker or by its `status: <column>` label on GitHub; both stay the same. Do not use "HMDB Kanban".

**Independent verification rule:** The session that builds a change does not verify it. The same agent can refine an issue and build it, but a different session checks the build. A person can do any step when an agent is not available.

## Board stages and column ownership

| Stage | Owner | What happens | Column after |
|---|---|---|---|
| 1. Idea | Anyone | Files an idea or feedback in the tracker, or opens a GitHub issue in the short form ([issues.md](issues.md)). | **backlog** |
| 2. Context | A person, or a design agent | Adds missing context. For a UI page, creates the design and puts screens in `docs/designs/<feature>/` ([design-handoff.md](design-handoff.md)). | **refinement** |
| 3. Refine | An agent | Checks the issue against `staging`. Rewrites the body in the short form, adds the **Plan**, and splits large work ([issues.md](issues.md)). | **refinement review** |
| 4. Approve refinement | A person | Reviews the refined issue and its Plan. Approves it, or sends it back to **refinement** or **backlog**. | **ready to build** |
| 5. Build | Building agent | Takes an issue from **ready to build** that a person names. Follows and updates the Plan, writes tests, runs `scripts/check.sh --staging` (never full `scripts/check.sh`), merges a PR into `staging`, and comments with the merged commit ([git-and-release.md](git-and-release.md)). | **in progress**, then **staging review** |
| 6. Verify | Independent verifying agent | Checks on `staging` (or at the GitHub commit for docs-only changes) that the build matches the issue. Posts one verification comment. | **ready to promote**, or back to **in progress** |
| 7. Release | Account with release access in GitHub | Confirms required CI checks and fast-forwards `prod` to the verified commit on `staging` ([git-and-release.md](git-and-release.md)). | **done** |

## Board rules

- **Build only from `ready to build`.** An issue enters **ready to build** only when it uses the short form, has a Plan, and is one block of work.
- **A person picks the work.** An agent does not choose its own next issue, and does not take issues from **refinement review** by itself.
- **Column reflects deployment:**
  - **staging review** = merged into `staging`, not on `prod`. Keep the issue open and remove its priority label (`P1`, `P2`, or `P3`).
  - **ready to promote** = verified on `staging`, waiting for promotion to `prod`.
  - **done** = deployed to production (`prod`). Only then close the issue. Check unpromoted work with `git log origin/prod..origin/staging`.
- **Priority and area labels:** Every issue in **backlog**, **refinement**, **refinement review**, or **ready to build** has one priority (`P1` needed to launch, `P2` soon after launch, `P3` nice to have) and at least one area label (`security`, `data`, `billing`, `permits`, `maps`, `messaging`, `vessels`, `inventory`, `accounts`, `mobile`, `platform`). Sort **backlog**, **refinement**, **refinement review**, and **ready to build** by priority, then issue number.
- **Source of truth:** Until an issue reaches **done**, the issue is the specification. After that, the code is the source of truth.
- **Small fixes:** A bug fix or text change needs no design. The person or agent who files it in the short form can move it to **ready to build**.
- **Promotions:** A promotion lists every issue it moves to **done**. Each listed issue must be in **ready to promote**, or the promotion must explain why not.
- **Triage as you go:** Before filing or starting an issue, check `staging`. Close already-built work if it is on `prod`, or move it to **staging review** if it is only on `staging`. Mark partly built work with `partly built` and narrow the issue to what remains.

## Verification

Verify after the change reaches `origin/staging` and the issue is in **staging review**:

- **Deployed changes (application, API, schema, or assets):** Verify on `https://staging.pierkeeper.com` after Railway deploys, or on a PR review environment before merge. Never sign in to production for verification.
- **Documentation-only changes (`docs/`, `*.md`, `.github/`):** Railway skips these commits (`watchPatterns` in `.railway/railway.ts`). Verify directly at the merged GitHub commit on `origin/staging`.

### Steps for deployed changes

1. Read the issue. If it names a design folder, read its `README.md` and open every picture in `screens/`.
2. List one check for each behavior the issue describes (or each reproduction step for a bug).
3. Open each named page on staging (for example `https://staging.pierkeeper.com/provincetown/console/vessels/<id>`).
4. Run every check. Check changed pages at `1440 px` and `390 px`, and capture screenshots.
5. Check the browser console and record any errors.
6. Run smoke tests by hand if the change touches core routes, auth, or release readiness ([git-and-release.md](git-and-release.md)).
7. Post one comment on the issue in the verification format below, then move the issue to **ready to promote** (all pass) or **in progress** (any fail).

### Steps for documentation-only changes

1. Read the issue and inspect the merged commit on `origin/staging`.
2. Confirm the pull request links its issue and touches only documentation or supporting files (no application code).
3. Check each item in the issue against the exact commit diff, and verify every changed link resolves.
4. Do not open staging or run smoke tests.
5. Post one comment on the issue in the verification format below, then move the issue to **ready to promote** or **in progress**.

### Verification rules and comment format

- Read only on staging unless a check requires a test record; put `(test)` in any test record name and list it in the comment.
- Never post screenshots showing real personal data.
- Describe failures clearly (page, width, expected design or issue rule, and what you saw).
- Check only what the issue specifies; file unrelated bugs separately. If the issue or design is wrong and the build is right, ask the person responsible for the issue to resolve the discrepancy.
- Do not commit screenshots to the repository; save them in `designs/<feature>/verification/<date>/` on the shared drive when available.

```markdown
## Verification (staging or GitHub commit)

Commit: `<sha>` · Date: <date> · Checked by: <the agent and the person who ran it>
Scope: staging (`https://staging.pierkeeper.com`) or documentation at GitHub commit
Design: `docs/designs/<feature>/`, or none

| Check | Result | What I saw |
|---|---|---|
| The admin adds a vessel photo | Pass | |
| The facts come first on a phone | Fail | At 390 px the Logbook is above the facts. `screens/main-phone.png` shows the facts first. |

Console errors: none (or "not applicable — docs only").
Test records: none.
Screenshots: <the folder, or "not saved" / "not applicable — docs only">

Result: ready to promote
```

The last line is `Result: ready to promote` or `Result: back to in progress`.

### When a check fails

1. The verifying agent posts each failed check with what it saw and moves the issue back to **in progress**.
2. The building session fixes the build in a new pull request, and the verifying agent checks again.

## Commands

### GitHub issues

List issues in one column, sorted by priority (`--limit` is required because `gh` defaults to 30):

```sh
gh issue list --repo Town-of-Provincetown/pierkeeper --state open --label "status: refinement" --limit 300 --json number,title,labels --jq '
  map({n: .number, t: .title,
       p: ((.labels // []) | map(.name | select(test("^P[123]$"))) | first // "none")})
  | sort_by(.p, .n)[] | "\(.p) #\(.n) \(.t)"'
```

Read one issue: `gh issue view <n> --repo Town-of-Provincetown/pierkeeper --json body,labels,comments`.

Move one issue to a column (for example `board_move 56 "in progress"`):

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

Create one `tracker`-scoped key per person and tool on `/console/tracker/api-keys`. Set `TRACKER_API_KEY` and `TRACKER_BASE` (for example `https://staging.pierkeeper.com`):

```sh
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" "$TRACKER_BASE/api/v1/tracker/items?source=other"
curl -fsS -H "Authorization: Bearer $TRACKER_API_KEY" "$TRACKER_BASE/api/v1/tracker/items/<number>"
curl -fsS -X POST -H "Authorization: Bearer $TRACKER_API_KEY" -H "Content-Type: application/json" \
  -d '{"body":"Your comment."}' "$TRACKER_BASE/api/v1/tracker/items/<number>/comments"
```

## Prompts that start each step

- **Step 1:** "File an issue for <the idea>. Follow `docs/process/issues.md`."
- **Step 3:** "Refine issue #N. Follow `docs/process/issues.md`."
- **Step 4:** "Build issue #N. Before you start, open every picture in @docs/designs/<feature>/screens/."
- **Step 5 (in a session that did not build it):** "Verify issue #N on staging. Follow `docs/process/lifecycle.md#verification`."
