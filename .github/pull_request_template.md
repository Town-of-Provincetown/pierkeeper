<!--
Write in plain words: a harbormaster or a treasurer may read this. Keep the change small and
about ONE issue. Delete the help text in each section.
-->

## What changes for the person using it

<!-- One to three sentences. What can someone do now that they could not do before, or what is fixed? -->

## Issue

<!-- Link the issue with Refs. After review, confirm the project status and any closure with the user. -->
<!-- Use docs/process/lifecycle.md, “When work is Done”, before recommending Done. -->

Refs #

## How it was tested

<!-- Name the tests you added or changed. Every change ships with tests (AGENTS.md, convention #17). -->

- [ ] List the checks run and results. For a promotion, list the changes that people reviewed on the source site.
- [ ] Pull request into `production`? The description has a release note on its own line (`docs/process/git-and-release.md`, "Release note").
- [ ] New or changed behavior has tests (backend: `go test ./...`; web: `pnpm --filter web test`)
- [ ] I checked the preview or, for changes that do not deploy, the proposed files. Evidence:
- [ ] A person tried this on the temporary site, or decided from the pull request, and said that the work is done. Name:
- [ ] I listed each page, role or behavior that I did not test:

[Independent review](https://github.com/Town-of-Provincetown/pierkeeper/blob/development/docs/process/review.md#agent-review-of-risky-changes) for a pull request into `development`:

- Reviewed commit and public report link, or reason the review does not apply:
- After merge, link the development or commit check here or on the issue. Include independent verification when required.

<!-- Keep security findings and sensitive evidence private. -->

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
