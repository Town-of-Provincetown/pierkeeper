# Town handoff and recovery

Record evidence in restricted Town storage. Keep secrets, backup files and personal data out of GitHub.

## Before transferring the Railway project

1. Record each service, deployed commit, domain, branch, volume, bucket and last successful backup in the dashboard.
2. Confirm that two Town administrators can recover access. Record the release approver and the billing owner.
3. Preserve each environment's TWO_FACTOR_ENCRYPTION_KEY separately in the Town vault. Test access from a second administrator account.
4. Pause writes during the export. Record the migration version and counts for depth_raster_tiles and sonar_raster_tiles.
5. From a trusted private connection, run `pg_dump -Fc -f harbor.dump` using the production administrator's libpq settings.
   Use an encrypted directory outside the repository. Save the SHA-256 digest separately.
6. Copy the archive to independent encrypted Town storage. Retrieve it and verify its digest.
7. Prepare an isolated empty PostgreSQL 16 cluster with matching PostGIS and raster packages.
   Recreate the source roles without passwords. Give harbor_app NOSUPERUSER and NOBYPASSRLS.
   Run `createdb -T template0 drill` and `pg_restore --exit-on-error -d drill harbor.dump` there.
8. Compare migration versions, both raster counts and sample pixel values. Test tenant isolation as harbor_app.
   Record elapsed time and the newest recovered transaction. Stop the transfer if a check fails.
9. Obtain the former owner's private file copies. Verify paths, checksums and counts against independent manifests.
   The handoff inventory lists two production files and 48 staging files. Resolve differences before retiring any copies.
10. Confirm volume and backup transfer coverage with Railway. Transfer only the project. Restore each bucket separately.

## Connect the Town repository

Use the Town installation of the Railway app. Run `node --test scripts/railway.test.mjs` first.
Inspect each plan for unexpected replacements, deletions and changes to secrets. Stop on any unexpected change.
Provision dev with an independent volume, database, bucket, secrets, fictional records and restricted access.
Use sandbox payments and an explicit mail allowlist. Keep the tracker disconnected on dev.
Verify the deployed commit, secure cookies, map, photo retrieval and upload on each site.
Check the tracker against an existing issue before enabling writes. Verify no duplicate records appear.
Test both new administrators before retiring previous access. Follow the [rotation procedure](deployment.md).
Keep legacy webhook domains until replacement delivery succeeds. Reconcile DNS, mail, payment and legal ownership with
[the handoff inventory](https://github.com/Town-of-Provincetown/pierkeeper/issues/650).

## Continuous recovery

Run `scripts/recovery-drill.sh` to test a synthetic dump and a named recovery point in an isolated Docker container.
This drill uses no hosted data. It does not enable backups.
Run `scripts/recovery-verify.sh` locally to test recovery rehearsals without hosted data.
- `--mode synthetic-mock` checks synthetic `harbor_app` RLS metadata, restores three distinct synthetic objects by SHA-256, and checks rehearsal thresholds (`900s` RTO and `3600s` RPO pending Town approval).
- `--mode postgis-drill` requires Docker, runs `scripts/recovery-drill.sh` with synthetic container RLS queries, and marks unmeasured transaction lag and upload retrieval as unverified or skipped.
- `--mode auto` runs `postgis-drill` when Docker is available and falls back to `synthetic-mock` when Docker is unavailable.
See [the operations and recovery runbook](../process/operations-runbook.md) for owner roles, multi-replica blockers, and availability decisions.
Continuous `pgBackRest` WAL archiving ([issue #9](https://github.com/Town-of-Provincetown/pierkeeper/issues/9)) stays deferred and is not provisioned in [issue #773](https://github.com/Town-of-Provincetown/pierkeeper/issues/773).

Keep volume snapshots. Do not enable Railway recovery that replaces PostGIS.
Test pgBackRest in a matching PostGIS image on a disposable clone first.
Use a separate encrypted repository outside Railway for each environment.
Set archive_mode=on, archive_command='pgbackrest --stanza=harbor archive-push %p' and archive_timeout=60s.
Use repo1-retention-full-type=time and repo1-retention-full=35. Keep WAL from the oldest retained full backup.
Schedule weekly full and daily differential backups. Run stanza-create, check and an initial full backup before relying on the schedule.
Alert on failed uploads, archive gaps, disk pressure and overdue backups. Monitor the archive from outside Railway.
Version uploaded files independently for at least the same period. Keep encryption keys separately recoverable.

Restore into a new isolated cluster after deployment and monthly thereafter.
Test recent recovery and a target 30 days old once sufficient history exists.
Compare survey samples, tenant permissions, uploads and transaction timestamps.
Record the actual data loss interval and recovery duration. Keep the previous backup chain until both tests pass.
