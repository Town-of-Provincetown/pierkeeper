# Issues

Use the [GitHub issue workflow](lifecycle.md) for status changes and review.
When the user directs an agent, work can start at any status.
For **Backlog**, add the missing information that would make the issue **Ready**.
After the work and review, recommend the next status and confirm the decision with the user.

## What an issue holds

An issue holds only what a person needs to understand the request. Write it in plain words (`AGENTS.md`, "How to write").

### A feature

Template "Feature" (`.github/ISSUE_TEMPLATE/feature.md`): `gh issue create --template "Feature"`.

| Section | What it says |
|---|---|
| What it does | What the feature does for the person who uses it. |
| How it does it | How the feature works for that person: the page, the steps, the rules, and the result. When a design or mockup exists, name its folder: `docs/designs/<feature>/`. |

### A bug report

Template "Bug report" (`.github/ISSUE_TEMPLATE/bug-report.md`): `gh issue create --template "Bug report"`.

| Section | What it says |
|---|---|
| What happened | What the person saw. Give the page and the exact words of an error. |
| What should have happened | The correct result. |
| Steps to recreate | Numbered steps that make the bug occur again. Name the page and the kind of account. |

### The Plan

Add a short **Plan** when it helps. List the steps in order and name the main files if useful.
Update the plan as the work changes. A missing plan does not block a user request.

### What does not go in an issue

- Keep implementation code in the repository.
- No history of the request and no text copied from `docs/`.
- No section that the template does not have.
- Never put real personal data in an issue.

Give the issue a short title that names the feature or the bug. Keep comments short and factual (the commit that deployed, the verification result, or a question for a person).

### One issue is one block of work

- Size an issue so one session can build it in one pull request.
- Suggest smaller changes when a large request has parts that can ship independently.
- Agree with the user on any split and record the remaining work.
- Name dependencies in one line: "After #12".

### Old issues

Issues filed before November 10, 2026 can have a long form. Keep useful details when you update an older issue. GitHub keeps the old text in the edit history.
