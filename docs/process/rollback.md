# Production recovery

PierKeeper is open source software owned by the Town of Provincetown ([docs/architecture/ownership.md](../architecture/ownership.md)).
A person decides how to recover production. No workflow rolls production back.

## First steps

1. Pause promotions and tell the other maintainers. Preserve the failed run.
2. Read the public response with `curl -sS --max-time 15 -i https://pierkeeper.com/api/v1/health`. Record the status, the `X-PierKeeper-Revision` header and the dependency results. HTTP 503 can also identify the build.
3. Compare the revision with the intended release, the previous verified release and the Railway deployment serving production. Record the deployment ID. A failed deployment can leave the previous version online. A timeout alone does not prove a failure.
4. Check the expected commit at the Railway origin with `scripts/release.sh verify production <sha>`. Use the full commit ID. This command verifies a known candidate. It can fail when a newer deployment failed and an older build still serves traffic.
5. If the evidence conflicts or remains incomplete, keep the release on hold and alert the maintainer. Check for a newer deployment before any repair.

Follow the [Town recovery procedure](https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md#verification-and-recovery). If the authorized candidate is healthy, confirm the artifact, data versions, staging results and approvals. Complete missing records without redeploying it. If the previous version is healthy, verify it in place and record the unsuccessful promotion. Check schema compatibility after any migration. A person decides how to recover an unhealthy version. Record the resolution separately. Resume promotion only when live production and the release records agree.

## Choose a recovery

| Incident | What to do |
|---|---|
| The new version did not start, and the previous version is healthy | Fix on `development`, then promote |
| A web or UI defect, with no change under `backend/` | A person can redeploy the previous version in Railway. Then revert on `development` and promote |
| A backend defect, or any migration since the previous version | Fix forward on `development`, then promote. Older code can refuse or damage newer data |
| A failed migration (`schema_migrations.dirty` is `true`) | Inspect the partial migration. Repair or restore the database, then deploy |
| Lost or damaged records | Restore the database and the matching object storage from backup |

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
