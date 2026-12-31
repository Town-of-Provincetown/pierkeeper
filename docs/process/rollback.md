# Production recovery

PierKeeper is open source software owned by the Town of Provincetown ([docs/architecture/ownership.md](../architecture/ownership.md)).
A person decides how to recover production. No workflow rolls production back.

## First steps

1. Check `https://pierkeeper.com/api/v1/health` and the failed **Verify production** run.
2. Find which commit production serves: `scripts/release.sh verify production <sha>`.
3. Tell the other maintainers. Do not merge another promotion until production is healthy.

Railway keeps the previous version online when a build, `/migrate` or the health check fails.
In that case the site still works. Fix the cause on `development` and promote it.

## Choose a recovery

| Incident | What to do |
|---|---|
| The new version did not start, and the previous version is healthy | Fix on `development`, then promote |
| A web or UI defect, with no change under `backend/` | A person can redeploy the previous version in Railway. Then revert on `development` and promote |
| A backend defect, or any migration since the previous version | Fix forward on `development`, then promote. Older code can refuse or damage newer data |
| A failed migration (`schema_migrations.dirty` is `true`) | Inspect the partial migration. Repair or restore the database, then deploy |
| Lost or damaged records | Restore the database and the matching object storage from backup |

If the fix cannot wait for a full promotion, use a [hotfix](git-and-release.md#urgent-fixes-to-production). It cannot contain a migration.

Never reverse database migrations automatically. Older code does not restore lost rows.
A Railway redeploy does not move the `production` branch. The next promotion replaces it, so
revert the defect on `development` first.

### Expand-and-contract migrations for overlapping versions

When a schema change must support both the previous release and the next release, use the expand-and-contract pattern:

1. **Expand:** Add new nullable columns, tables, or indexes in a migration while existing code continues to run.
2. **Migrate:** Deploy application code that reads and writes the expanded schema.
3. **Contract:** Remove deprecated columns or constraints in a later release after the new code proves stable.

Avoid destructive column drops in the same release as application behavior changes.

## The read-only migration mode

When [`backend/cmd/migrate/release-mode`](../../backend/cmd/migrate/release-mode) contains `rollback`, `/migrate`
runs [`db.CheckRollback`](../../backend/internal/db/rollback.go) and writes nothing. It stops the deployment unless
the database matches the code's migrations and `schema.sql` exactly. The normal value is `release`.
The earlier automatic promotion used this mode. A person can still use it in a recovery commit.

## Open operational decisions

The release owner and the Town of Provincetown must confirm these policies before town onboarding ([#773](https://github.com/Town-of-Provincetown/pierkeeper/issues/773)):

1. **Restore approval owner:** Name who approves a database restore.
2. **Database restore targets:** Confirm the maximum data loss and recovery time.
3. **Soak window for contract migrations:** Set the minimum time in production before a migration drops old columns.
