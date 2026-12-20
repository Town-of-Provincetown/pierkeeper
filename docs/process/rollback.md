# Production rollback

PierKeeper is open source software owned by the Town of Provincetown ([docs/architecture/ownership.md](../architecture/ownership.md)).
This runbook describes automatic production rollback, database compatibility gates, decisions for manual database restore, and post-rollback reconciliation.

## How automatic production rollback works

Before promotion, [`release_production`](../../scripts/rollback.sh) checks the `production` branch tip against the Railway deployment SHA and `/api/v1/health`.
It creates `refs/tags/production-hold` on the candidate commit before it advances `production`.
If the candidate passes `/api/v1/health`, the workflow deletes `refs/tags/production-hold`.

If a health check fails, the workflow checks the same release again. A healthy candidate keeps its commit. Missing deployment evidence keeps the hold. A second confirmed failure starts [`recover_production`](../../scripts/rollback.sh).
Even when recovery succeeds, `release_production` exits non-zero so GitHub Actions marks the run failed and keeps `refs/tags/production-hold` locked.

## Compatibility rules

Automatic rollback runs only when both Git and database checks allow it.

### Source check (`compatible_source`)

The function [`compatible_source`](../../scripts/rollback.sh) enforces two rules between the previous commit and the failed commit:

1. `git diff --quiet "$previous" "$failed" -- backend .github/workflows` must report zero changes.
2. `git show "$previous:backend/cmd/migrate/release-mode"` must equal `release`.

If either rule fails, `recover_production` prints `Database compatibility unknown. Production held for review.` and stops.
In that state, `production` remains on the failed commit and `refs/tags/production-hold` stays locked.

### Database gate (`db.CheckRollback`)

When `compatible_source` passes, [`recovery_tree`](../../scripts/rollback.sh) writes a new commit on top of the failed commit.
That commit keeps the tree of the previous verified commit, except [`backend/cmd/migrate/release-mode`](../../backend/cmd/migrate/release-mode) changes to `rollback\n`.

On Railway, [`backend/cmd/migrate/main.go`](../../backend/cmd/migrate/main.go) embeds `release-mode` at build time.
When the embedded value is `rollback\n`, `/migrate` calls [`db.CheckRollback`](../../backend/internal/db/rollback.go) and exits without writing to the database.
It applies zero migrations, skips town imports, skips preview seeding, and skips `harbor_app` password rotation.

`db.CheckRollback` stops the deployment unless all five conditions are true:

1. `schema_migrations.dirty` is `false`.
2. `schema_migrations.version` equals the newest embedded migration version.
3. The row count in `schema_migration_ledger` equals the count of embedded up migrations.
4. `refuseSkipped` confirms that every embedded migration at or below `version` appears in `schema_migration_ledger`.
5. `checkSchema` confirms that the live `public` schema matches [`backend/internal/db/schema.sql`](../../backend/internal/db/schema.sql).

PierKeeper never reverses database migrations automatically during a release.

## Decision table: application rollback vs. database restore

Use this table to choose between an application rollback, a forward fix, and a database restore.

| Incident condition | Automatic rollback result | Required operator action |
|---|---|---|
| Web or UI regression (`backend/` and `.github/workflows/` unchanged) | `recover_production` restores the previous tree with `release-mode` set to `rollback\n` | Verify `/api/v1/health`, then run post-rollback reconciliation |
| Backend code defect with an expand-only migration | `compatible_source` refuses automatic rollback | Ship a forward fix on `development` or review compatibility before restoring older code |
| Breaking migration, dropped column, or schema drift (`checkSchema` fails) | `compatible_source` and `db.CheckRollback` refuse rollback | Restore the database from backup or deploy a forward repair migration |
| Failed migration (`schema_migrations.dirty` is `true`) | `db.CheckRollback` and `RunMigrations` stop deployment | Inspect the partial migration, repair or restore the database, then deploy |
| Data corruption or accidental row deletion | Application rollback does not restore lost rows | Restore the database and matching object storage from backup |

### Expand-and-contract migrations for overlapping versions

When a schema change must support both the previous release and the next release, use the expand-and-contract pattern:

1. **Expand:** Add new nullable columns, tables, or indexes in a migration while existing code continues to run.
2. **Migrate:** Deploy application code that reads and writes the expanded schema.
3. **Contract:** Remove deprecated columns or constraints in a later release after the new code proves stable.

Avoid destructive column drops in the same release as application behavior changes.

## Post-rollback reconciliation

After `recover_production` or a failed promotion leaves `refs/tags/production-hold` in place, follow these steps:

1. Inspect the failed GitHub Actions logs, Railway deploy logs, and Sentry events.
2. Record the commit SHA of `refs/tags/production-hold` and the current `production` tip.
3. Fetch the current branches. Create a recovery task branch and worktree from `origin/development`.
4. Merge `origin/production` into the task branch if it contains recovery commits missing from the candidate. Preserve those commits through integration. A squash or ordinary rebase can remove the ancestry that [promotion requires](../../scripts/promote-alpha.sh).
5. Check that [the migration mode](../../backend/cmd/migrate/release-mode) contains `release` with a trailing newline. Restore that value on the task branch if necessary.
6. Commit the incident fix on the task branch. Run the local test suite. Confirm that the current production tip is an ancestor of the proposed commit.
7. Follow the [authorized integration procedure](git-and-release.md#daily-work) for the corrected commit. Keep the hold in place while development and staging deploy.
8. Review the incident and reconcile the recovery commits. Verify the current production revision and health. If Railway serves a different revision, stop and reconcile it with the maintainer.
9. Confirm that `development` and `staging` both point to the reviewed candidate. Verify successful Railway deployments and health for that exact commit in both environments. Confirm that the candidate still includes the production tip.
10. Identify the eligible [Promote Alpha run](../../.github/workflows/alpha.yml) for that commit before clearing the hold. Stop if a release is pending, the hold changed or any required evidence is missing. A documentation-only commit can lack a deployment.
11. Clear only the reviewed `refs/tags/production-hold`. Clearing a tag does not start promotion. Follow the [retry procedure](git-and-release.md#automatic-promotion) for the reconciled candidate. Never retry a stale candidate.
12. Verify the production deployment revision and [health](https://pierkeeper.com/api/v1/health). Record the result separately from the original failure.

## Local rehearsal and verification commands

Run these commands under `/bin/bash` to verify rollback logic without touching live GitHub, Railway, or production hosts:

- Full local rehearsal across all four scenarios (`healthy`, `unhealthy`, `incompatible`, `hold-release`):
  ```bash
  /bin/bash scripts/rollback-rehearsal.sh --scenario all
  ```
- Rehearsal test suite plus existing rollback and promotion regression tests:
  ```bash
  /bin/bash scripts/rollback-rehearsal_test.sh
  ```
- Individual existing release script tests:
  ```bash
  /bin/bash scripts/rollback_test.sh
  /bin/bash scripts/promote-alpha_test.sh
  ```
- Go database rollback gate test (requires Docker or `HARBOR_TEST_DATABASE_URL` with PostGIS):
  ```bash
  (cd backend && go test ./internal/db -run TestRollbackCompatibility -count=1)
  ```

## Verified locally vs. verification gaps

| Item | Current status | Notes |
|---|---|---|
| Healthy release clears `production-hold` | Verified locally | Tested by [`scripts/rollback-rehearsal.sh`](../../scripts/rollback-rehearsal.sh) with a local remote and loopback mock |
| Unhealthy compatible release creates `rollback\n` recovery commit | Verified locally | Tested for `release-mode=rollback`, `recovery-pending/*` cleanup, and retained hold tag |
| Incompatible `backend/` change refuses automatic rollback | Verified locally | Tested for `compatible_source` refusal and locked `production-hold` |
| Hold tag blocks next release until reconciliation | Verified locally | Tested by `hold-release` scenario in [`scripts/rollback-rehearsal.sh`](../../scripts/rollback-rehearsal.sh) |
| Live Railway `/migrate` pre-deploy run in `rollback\n` mode | Verification gap | Not executed on live Railway infrastructure during `#773` |
| Go `TestRollbackCompatibility` against PostGIS | Verification gap | Requires a live PostGIS container (`docker` unavailable in the local test environment) |
| Live Town controller `recover` dispatch | Verification gap | Mocked locally; requires the live GitHub App in [Town-of-Provincetown/.github](https://github.com/Town-of-Provincetown/.github/tree/production/release) |

## Open operational decisions

The Release Owner and the Town of Provincetown must confirm these operational policies before town onboarding:

1. **Restore approval owner:** Name who approves a manual database restore vs. a forward repair commit when `compatible_source` refuses rollback.
2. **Hold escalation SLA:** Set the maximum time `refs/tags/production-hold` may stay locked before formal escalation.
3. **Database restore targets:** Confirm target RPO and RTO for breaking-migration restores (continuous WAL archiving in `#9` remains deferred).
4. **Soak window for contract migrations:** Set the minimum production soak period before dropping deprecated columns in Phase 3 migrations.
