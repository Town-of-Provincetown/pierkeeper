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

<!-- Use one short example for changed behavior. Keep security and privacy findings and links to private reviews out of this public pull request. -->

- [ ] List the checks run and results. For a promotion, list the changes that people reviewed on the source site.
- [ ] Pull request into `production`? The description has a release note on its own line (`docs/process/git-and-release.md`, "Release note").
- [ ] Changed behavior? Name the test and the result. For a record, give one example of an [affected use](https://github.com/Town-of-Provincetown/pierkeeper/blob/development/docs/architecture/conventions.md#other-uses-of-a-record) and what changed between steps. For fixes and risky behavior, show how the test failed and then passed.
- [ ] Deployed changes are checked on development, staging or the PR review environment (link below), or documentation-only changes are verified at the GitHub commit
- [ ] A person tried this on the temporary site, or decided from the pull request, and said that the work is done. Name:
- [ ] [Risky change](https://github.com/Town-of-Provincetown/pierkeeper/blob/development/docs/process/lifecycle.md#agent-review-of-risky-changes)? Give the commit and the independent reviewer’s scenario, result, corrections and remaining uncertainty. Link only public evidence. If review does not apply, say why. After a risky change merges, a separate session or a person checks it on development.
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
