<!--
Write in plain words: a harbormaster or a treasurer may read this. Keep the change small and
about ONE issue. Delete the help text in each section.
-->

## What changes for the person using it

<!-- One to three sentences. What can someone do now that they could not do before, or what is fixed? -->

## Issue

<!-- Link the issue with Refs. After review, confirm the project status and any closure with the user. -->
<!-- Done: a person approved the change on the temporary site, it merged into development, and the deployment there is healthy. A risky change also needs a second check there. -->

Refs #

## How it was tested

<!-- Name the tests you added or changed. Every change ships with tests (AGENTS.md, convention #17). -->

- [ ] List the checks run and results. For a promotion, list the changes that people reviewed on the source site.
- [ ] Pull request into `production`? The description has a release note on its own line (`docs/process/git-and-release.md`, "Release note").
- [ ] New or changed behavior has tests (backend: `go test ./...`; web: `pnpm --filter web test`)
- [ ] Deployed changes are checked on development, staging or the PR review environment (link below), or documentation-only changes are verified at the GitHub commit
- [ ] A person tried this on the temporary site, or decided from the pull request, and said that the work is done. Name:
- [ ] Risky change (database migration, payments or finance, sign-in, permissions or town data)? A new agent session reviewed it before the merge. Link the findings, or write "not risky". After the merge, a second session or a person checks it on development:
- [ ] I listed each page, role or behavior that I did not test:

Review environment:

## Checklist

- [ ] This pull request links a GitHub issue (`Refs #N`) and stays small (under about 1,000 changed lines, not counting generated code, lockfiles, and docs). Otherwise add the label `large-change` and say why it cannot be split.
- [ ] I pulled the latest `development` before I started.
- [ ] A change to a rule file (`docs/process/git-and-release.md`, "Rule files") is in its own pull request. If this change needs one, its link is here:
- [ ] API change? I edited `openapi/openapi.yaml` first and ran `make generate`.
- [ ] New database migration? It has an up-and-down test.
- [ ] New table holding municipality data? It has `tenant_id` and forced row-level security.
- [ ] No secrets, passwords, tokens or real personal data are in the code, tests or fixtures.
- [ ] `AGENTS.md` and the matching file under `docs/` still match how the code works (convention #12).
