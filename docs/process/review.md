# How to review a change

There are two review jobs. Each section says who does the job.

| Your job | When | Section |
|---|---|---|
| Review the code of a risky change | Before it joins the merge queue | [Agent review of risky changes](#agent-review-of-risky-changes) |
| Check a change against its issue | On its temporary site, or on development after the merge | [Verification](#verification) |

The [issue workflow](lifecycle.md) says when work is **Done** and how to change its status.

## Agent review of risky changes

Three kinds of change need an agent review before they join the merge queue:

- database migrations
- payments and finance: fees, invoices, refunds and Stripe
- sign-in, permissions and the separation of town data

1. Start a new agent session. The session that wrote the change does not review it.
2. The new session reads the code, answers the [questions](#what-to-look-for) and posts its [findings](#what-to-report) on the pull request.
3. The author fixes or answers each finding. Then the pull request can join the queue. No person has to approve it.

This repository is public. Do not describe a security problem in live code on the pull request. Tell a maintainer privately.
A plain revert does not need this review. The [check on development](lifecycle.md#when-work-is-done) after the merge stays.
The review does not replace the check of the whole release by the person who approves it.
A person still checks finance changes on staging before production ([checklist](../prod-launch-checklist.md)).

### What to look for

Answer the questions for each kind of change in the pull request. Read the code around the change, not only the diff.

**Database migrations**

1. Does the server that runs now still work after the migration? Railway changes the database before it starts the new server.
   The old server answers requests until the new server is healthy. If the old server cannot work, split the change into two releases
   ([expand and contract](rollback.md#expand-and-contract-migrations-for-overlapping-versions)).
2. Does the migration delete or overwrite data that people entered, or change a record that must stay as it was, such as a filed report?
   If it does, the pull request must say what is lost or changed and name the person who agreed.
3. Does each new table with town data have `tenant_id`, and row-level security that is enabled and forced?

**Payments and finance**

1. What happens if the same request or Stripe event arrives two times? The second one must not charge, refund or send an email again.
2. Does the server calculate or check each amount? It must not trust an amount from the browser.
3. What happens if Stripe fails or does not answer? The system must be able to finish or correct the payment later.

**Sign-in, permissions and town data**

1. Can a person in one town read or change the data of another town? The town must come from the URL path, and each query for town data must run
   inside `db.Store.WithTenantTx`.
2. Does the server check the permission on each new or changed route? A hidden button is not a check.
3. Does a test show that the server refuses a person without the permission, and a person from another town?

### What to report

- Report a problem only if you followed it through the code and can say how it fails. If you cannot confirm it, write it under "Not checked".
- Do not report style, names, or a problem that **Release checks** already finds.
- Do not change the code. The author does that.
- If you find no problem, say so.

```markdown
## Agent review

Commit: `<sha>` · Reviewed by: <the agent and the person who started it>
Kind of change: <migration, finance, or sign-in, permissions and town data>

Findings, the most serious first (or "none"):

1. `<file>:<line>`: <what is wrong>. How it fails: <an example>. Correction: <what to do>.

Not checked: <what you could not confirm, and why> (or "nothing")
```

## Verification

The builder runs focused tests and tests the change before the merge. For a risky change, a separate session or a person also verifies it against the issue,
on development, after the merge. The user can ask for this check on any other change.
Review can start at any status. Report the result to the user before changing the status.

- **Application, API, schema, or asset changes** — Check the temporary site of the pull request before the merge. Sign in there as each role that the change affects. Check [development](https://dev.pierkeeper.com) after the merge, when Railway deploys the change. Never sign in to production for verification.
- **Documentation only** — Inspect the exact commit on `development`. The [Release workflow](../../.github/workflows/release.yml) skips changes confined to `docs/`, Markdown, or `.github/`.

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
Follow [After the work and review](lifecycle.md#after-the-work-and-review) for the status decision.
