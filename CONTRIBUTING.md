# Contributing to PierKeeper

Start with [the project rules](AGENTS.md) and the [issue workflow](docs/process/lifecycle.md). Check existing work on `development` and open pull requests. Coordinate with the contributor if the work overlaps.

## Start a task

Follow the [Town standard](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md) and the [Alpha release procedure](docs/process/git-and-release.md) before choosing a branch. Use one branch and one worktree per task. This example assumes that `origin` points to the Town repository.

```sh
git fetch origin
git worktree add ../pierkeeper-invoice-fee -b your-name/invoice-fee origin/development
cd ../pierkeeper-invoice-fee
```

Replace `your-name` and `invoice-fee` with your name and topic. Make small commits. Use `Refs #N` with the issue number.

## Test the change locally

Run focused tests for each code change. For a bug, first show that the test fails. Run it again after the fix. Choose tests that cover the affected behavior. An invoice change might need both tests below.

```sh
(cd backend && go test ./internal/billing)
pnpm --filter web exec vitest run src/invoice/InvoicePage.test.tsx
```

See the [development guide](docs/architecture/development.md) for dependencies and isolated database tests. Use `scripts/check.sh` on a clean commit when you need the full local suite for troubleshooting.

For documentation alone, check the diff and links. Verify the rendered files on GitHub.

## Submit and verify the change

Target `development` for task pull requests. Describe the change and record the tests and results. Follow the [verification procedure](docs/process/lifecycle.md#verification) for independent review.

A pull request does not guarantee access to a [review environment](docs/architecture/deployment.md#pr-review-environments-internalpreviewdb). If a required check needs access you lack, ask a maintainer to arrange a review of the exact commit. Keep the change on its task branch until the reviewer records the result.

Full GitHub CI runs on request during Alpha. **Finance changes require a passing run on the exact candidate commit and human validation before integration.** Follow the [finance checklist](docs/prod-launch-checklist.md#finance-changes-during-alpha).

1. Push the task branch. Open the [CI workflow](https://github.com/Town-of-Provincetown/pierkeeper/actions/workflows/ci.yml).
2. Select **Run workflow** and choose the task branch. Ask a maintainer to run it if you lack access.
3. Match the run’s commit ID to the candidate. Check the test, build, coverage and security results. Link the run in the review record.
4. Stop if a required check fails or lacks a result. A skipped check does not count. Fix the problem and repeat CI on the final commit. A rebase that changes the commit ID also requires a fresh run.

Only integrate completed work through the [release procedure](docs/process/git-and-release.md). An application change on `development` can reach production automatically. Never push directly to `staging` or `production`.
