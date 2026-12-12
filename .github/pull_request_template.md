<!--
Write in plain words: a harbormaster or a treasurer may read this. Keep the change small and
about ONE issue. Delete the help text in each section.
-->

## What changes for the person using it

<!-- One to three sentences. What can someone do now that they could not do before, or what is fixed? -->

## Issue

<!-- Required for every repository change, including documentation, design assets, configuration, and supporting files. Write "Fixes #123" (closes the issue on main) or "Refs #123". -->

Fixes #

## How it was tested

<!-- Name the tests you added or changed. Every change ships with tests (AGENTS.md, convention #17). -->

- [ ] `scripts/check.sh --staging` passed on the clean, rebased pull request head commit (never run full `scripts/check.sh` for a `staging` deploy; full `scripts/check.sh` is only for `main` promotions)
- [ ] New or changed behavior has tests (backend: `go test ./...`; web: `pnpm --filter web test`)
- [ ] Deployed changes are checked on dev, staging or the PR review environment (link below), or documentation-only changes are verified at the GitHub commit
- [ ] A session that did not build this verifies it against the issue (`docs/process/lifecycle.md#verification`). Link the verification comment when there is one:

Review environment:

## Checklist

- [ ] This pull request links a GitHub issue (`Fixes #N` or `Refs #N`) and stays small (under about 1,000 changed lines, not counting generated code, lockfiles, and docs). Otherwise add the label `large-change` and say why it cannot be split.
- [ ] I pulled the latest `staging` before I started.
- [ ] API change? I edited `openapi/openapi.yaml` first and ran `make generate`.
- [ ] New database migration? It has an up-and-down test.
- [ ] New table holding municipality data? It has `tenant_id` and forced row-level security.
- [ ] No secrets, passwords, tokens or real personal data are in the code, tests or fixtures.
- [ ] `AGENTS.md` and the matching file under `docs/` still match how the code works (convention #12).
