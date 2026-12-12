# Issues

How work moves from an idea to production is in [lifecycle.md](lifecycle.md). This file
says how to write an issue and how the board works.

## What an issue holds

An issue holds only what a person needs to understand the request. An issue is a feature or
a bug report. Write it in plain words (`AGENTS.md`, "How to write").

### A feature

Template "Feature" (`.github/ISSUE_TEMPLATE/feature.md`):
`gh issue create --template "Feature"`.

| Section | What it says |
|---|---|
| What it does | What the feature does for the person who uses it. |
| How it does it | How the feature works for that person: the page, the steps, the rules and the result. When a design exists, name its folder: `docs/designs/<feature>/`. |

### A bug report

Template "Bug report" (`.github/ISSUE_TEMPLATE/bug-report.md`):
`gh issue create --template "Bug report"`.

| Section | What it says |
|---|---|
| What happened | What the person saw. Give the page and the exact words of an error. |
| What should have happened | The correct result. |
| Steps to recreate | Numbered steps that make the bug occur again. Name the page and the kind of account. |

### The Plan

At refinement, an agent, usually with a person, adds a **Plan** section to the issue: the
steps to build it, in order, in plain words. It can name the main files. An issue moves to
**ready to build** only when it has a Plan. The builder follows the Plan. When the work shows that the
Plan is wrong, the builder updates the Plan in the issue and says why in one comment.

### What does not go in an issue

- No code. A Plan is added only at refinement ("The Plan" below).
- No history of the request and no text copied from `docs/`.
- No section that the template does not have.
- Never put real personal data in an issue.

Give the issue a short title that names the feature or the bug.

A comment follows the same rule. Write a comment only for a fact that the reader needs: the
commit that deployed, the result of a verification, or a question for a person. Keep it to
a few lines.

### One issue is one block of work

- An issue is small enough that one session builds it in one pull request of work.
- Break a large idea into smaller issues before the work starts. Each smaller issue
  describes one thing that a person can use by itself, and it can deploy by itself.
- Rewrite the large issue as the first part. File one new issue for each other part.
- When one issue must come before a different issue, say so in one line: "After #12".

### Old issues

Issues filed before November 10, 2026 can have a long form with a plan and acceptance
criteria. An agent that refines such an issue rewrites its body in the short form. GitHub
keeps the old text in the edit history of the issue.

## Move the issue as the work moves

- Move the issue to **in progress** when you start it.
- Move it to **staging review** when its pull request merges and deploys to staging. Add one comment that names the
  commit.
- Move it to **done** when the work deploys to production.

The detail is in "The board" below. The command is in [lifecycle.md](lifecycle.md),
"The commands".

## Verification before promotion

A session that did not build the change checks on staging that the build does what the
issue says ([verifying.md](verifying.md)). It moves the issue to **ready to promote** when every check
passes. A promotion lists each issue that it moves to **done**. Each issue is in
**ready to promote**, or the promotion says why not.

## The board

The **tracker** (`/admin/tracker`) is the board for all work and takes in ideas and feedback.
[GitHub Issues](https://github.com/Town-of-Provincetown/pierkeeper/issues) holds the full text of each issue.
Use plain language so municipal staff and contributors can follow the work.

- **Columns** are the column in the tracker and the `status: <column>` label on GitHub; both
  stay the same:
  - **backlog**: an idea that needs a person to add context.
  - **refinement**: enough context that an agent can check it against the code, write it in
    the short form and break it into smaller issues.
  - **ready to build**: a clear issue in the short form, small enough for one block of work. Build
    only from here.
  - **in progress**: a branch or pull request in work, not on `staging` yet.
  - **staging review**: deployed to staging, waiting for review.
  - **ready to promote**: reviewed on staging, ready for `main`.
  - **done**: deployed to production.
  Who does each step: [lifecycle.md](lifecycle.md).
  An issue moves to
  **ready to build** only when it has the short form and is one block of work (see "What an issue
  holds" above). Give each new GitHub issue a `status: <column>` label (default
  `status: backlog`). The tracker mirrors it, and moving a column in either place keeps both
  the same. Close the issue on GitHub when it deploys to production (`status: done`).
- **The column says where the work is deployed. All contributors follow this rule:**
  - **staging review** = deployed to the staging environment, NOT on production. The issue stays
    OPEN. Move it to **staging review** as soon as the merge into `staging` is deployed,
    then to **ready to promote** after review.
  - **done** = deployed to production (promoted to `main`). Only then close the issue.
  - Never put work that is only on staging in **done**. To check, compare the branches:
    `git log origin/main..origin/staging` lists the work that is not on production.
- **Priority is a label**, judged by what a town needs at launch:
  - `P1` **Needed to launch**: data safety, security and compliance, and the gaps a town
    hits in its first season (for example renewal notices, moving its existing records in).
  - `P2` **Soon after launch**: real work for the harbormaster that has a workaround today.
  - `P3` **Nice to have**.
  Every issue in **backlog**, **refinement** or **ready to build** has exactly one priority
  label; work in **staging review** or **done** has none.
- **Area labels** say what part of the product an issue touches (one or more): `security`,
  `data`, `billing`, `permits`, `maps`, `messaging`, `vessels`, `inventory`, `accounts`,
  `mobile`, `platform` (the super-user console and the tracker). Add one to each new issue.
- **The backlog, refinement and ready columns are sorted by priority** (P1 at the top, then P2,
  then P3; inside a priority by issue number). Put a new issue in its place. A person decides what to work on.
- **Triage as you go.** When you create or pick up an issue, check the request against the
  code on `staging` before you file or start it. Then:
  - Already built → say in a comment what does it (the page or the feature name). If it
    is on production, close it (**done**). If it is only on staging, keep it open in
    **staging review**.
  - Partly built → keep it open, add the `partly built` label, and rewrite the issue so that
    it describes only what is left.
  - Not built → **backlog** (or **refinement** when it has enough context), with a priority label, an area label, and any useful fact (for
    example a privacy concern).
  Merge duplicates into one issue and quote every original wording in it.
- **Keep the board current with the work.** Move an issue to **in progress** when
  you start.
  Write **`Fixes #12`** in the commit message:
  `main` is the default branch, so GitHub closes the issue only when the commit reaches
  `main`, which moves it to **done** at the right time. When the work deploys to
  staging, move the issue to **staging review** by hand. Say in the issue if a production step is still open
  (for example a missing variable).
