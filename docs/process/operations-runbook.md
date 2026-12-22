# PierKeeper Operations and Recovery Runbook

This runbook defines recovery steps, multi-replica readiness, and availability choices for PierKeeper.
Read [ownership rules](../architecture/ownership.md) and [handoff and recovery](../architecture/handoff-recovery.md) before you edit this file.
PierKeeper is open-source software owned by the Town of Provincetown.

## 1. Owners and Drill Schedule

Assign every role before a town starts live municipal operations.

| Role | Assigned Owner | Backup Owner | Responsibility |
|---|---|---|---|
| Release Owner | TBD (owner assignment required before town onboarding) | TBD | Approves releases, rollbacks, and availability targets |
| Primary Responder | TBD (owner assignment required before town onboarding) | TBD | Investigates alerts and leads outage recovery |
| Backup Responder | TBD (owner assignment required before town onboarding) | TBD | Leads recovery when the Primary Responder is away |
| Database and Storage Owner | TBD (owner assignment required before town onboarding) | TBD | Manages backups, isolated restores, and bucket checks |

- **Next Scheduled Drill Date:** `TBD (owner assignment required before town onboarding)`

## 2. Backup Scope and Issue #9 Deferral

Issue [#773](https://github.com/Town-of-Provincetown/pierkeeper/issues/773) verifies recovery readiness without live backup provisioning.
Issue [#9](https://github.com/Town-of-Provincetown/pierkeeper/issues/9) tracks continuous 30-day `pgBackRest` WAL archiving and stays out of scope.
Do not provision `pgBackRest`, S3 buckets for WAL archives, or new paid services under this runbook.

Current Railway coverage for `harbor-db` (`postgis/postgis:16-3.4`) documented in [the deployment guide](../architecture/deployment.md) (not verified live here):

- Existing documentation records Railway volume backups as daily backups retained `6` days, weekly backups retained `27` days, and monthly backups retained `89` days.
- Stock Railway PostgreSQL images make continuous PITR and PostGIS mutually exclusive ([deployment guide](../architecture/deployment.md)).
- Uploaded files and sonar staging objects live in the Railway Storage Bucket (`BUCKET` / `S3_BUCKET`).

## 3. Isolated Restore and Boundary Verification Procedure

Never restore production data into staging, preview environments, or the Git repository.
Keep credentials, backup dumps, and personal data out of GitHub and verification reports.

1. Connect to `harbor-db` over `railway ssh` on a trusted private link.
2. Export the database with `pg_dump -Fc` into an encrypted local directory outside the repository.
3. Record the SHA-256 digest of the dump file and the migration version.
4. Record row counts for `depth_raster_tiles` and `sonar_raster_tiles` from the source database.
5. Copy matching objects from the Railway Storage Bucket into an isolated temporary directory.
6. Record the SHA-256 digest for each copied bucket object.
7. Start an isolated PostgreSQL `16` container (`postgis/postgis:16-3.4`) with `postgis` and `postgis_raster` enabled and no network access.
8. Recreate the `harbor_app` role with `NOSUPERUSER` and `NOBYPASSRLS` privileges.
9. Run `createdb -T template0` in the isolated container.
10. Run `pg_restore --exit-on-error` into the new isolated database.
11. Confirm that the restored migration version, `depth_raster_tiles` count, and `sonar_raster_tiles` count match the source records.
12. Query `ST_Value` on sample raster tiles as `harbor_app` and verify that row-level security blocks cross-tenant rows.
13. Retrieve a restored vessel photo, permit document, and sonar survey tile manifest and verify their SHA-256 digests.
14. Record the elapsed recovery time (`rto_seconds` with `rto_source`), the transaction lag (`newest_tx_utc`, `rpo_seconds`, and `rpo_source`), and whether each threshold passed (`rto_threshold_status`, `rpo_threshold_status`, and `complete_recovery_verification`).
15. Scan all generated reports and logs to confirm zero credentials, private keys, or personal data appear.

## 4. Worker, Payment, and Messaging Multi-Replica Audit

This audit reflects code inspection of [`backend/cmd/server/main.go`](../../backend/cmd/server/main.go) and each subsystem package.
Keep the Railway `web` service at `1` replica until the team resolves every blocker below.

| Subsystem | Source Location | Current Behavior | Multi-Replica Status |
|---|---|---|---|
| Sessions (`auth.NewSessionManager`) | [`backend/cmd/server/main.go`](../../backend/cmd/server/main.go) | Uses Postgres-backed `scs/postgresstore` | Safe |
| Object Storage (`storage.New`) | [`backend/internal/storage/store.go`](../../backend/internal/storage/store.go) | `s3Store` is shared; local `fsStore` stays on one host | Safe with `S3_BUCKET` |
| Sonar Ingest (`ingest.Worker`) | [`backend/internal/ingest/worker.go`](../../backend/internal/ingest/worker.go) | `ResetStuckIngestJobs` fails all `running` jobs on boot; `tileCache` stays in RAM | **Blocker (>1 replica)** |
| Broadcast Messaging (`messaging.Worker`) | [`backend/queries/messages.sql`](../../backend/queries/messages.sql) | `ResetSendingDeliveries` resets all `sending` rows to `pending` on boot | **Blocker (>1 replica)** |
| Permit Expiration (`SweepAllTenants`) | [`backend/internal/applications/expiration.go`](../../backend/internal/applications/expiration.go) | Runs at boot and every `24h` without an advisory lock | **Blocker (>1 replica)** |
| Source Checker & GitHub Mirror | [`backend/internal/authorityfacts/source_checker.go`](../../backend/internal/authorityfacts/source_checker.go) | Both acquire `pg_try_advisory_lock` in Postgres | Safe |
| Compliance (`RunMonitoring`, `SendReminders`) | [`backend/internal/compliance/monitoring.go`](../../backend/internal/compliance/monitoring.go) | Deduplicates findings and reminders with `ON CONFLICT DO NOTHING` | Safe (minor unmark race) |
| Finance (`checkout`, `refunds`, `SweepBankFailures`) | [`backend/internal/finance/bank_failure.go`](../../backend/internal/finance/bank_failure.go) | Uses `FOR UPDATE` locks, `attemptID` idempotency keys, and row gates | Safe |
| Sales & Photo Draft Sweeps | [`backend/internal/sales/sales.go`](../../backend/internal/sales/sales.go) | Uses `FOR UPDATE` checks; photo draft S3 cleanup lacks advisory lock | Mostly safe |
| Rate Limit & Alert Counters | [`backend/internal/api/server.go`](../../backend/internal/api/server.go) | `ratelimit.Limiter`, `alerts.Monitor`, and `alerts.Spike` store state in RAM | **Blocker (>1 replica)** |
| Graceful HTTP Shutdown | [`backend/cmd/server/main.go`](../../backend/cmd/server/main.go) | Calls `srv.ListenAndServe()` without `SIGTERM` handling or `srv.Shutdown` | **Blocker (>1 replica)** |

### Blockers Required Before Running Multiple `web` Replicas

1. Replace global boot resets in `ResetStuckIngestJobs` and `ResetSendingDeliveries` with per-worker leases or stale heartbeats.
2. Invalidate or version-key `Server.tileCache` (`128 MiB` LRU) across instances when `ClearSonarTileCache` runs.
3. Acquire a Postgres advisory lock around `applications.SweepAllTenants` before `HasPermitEmailForTerm` checks run.
4. Move `ratelimit.Limiter` and `alerts.Spike` / `alerts.Monitor` state to Postgres or a single leader lock.
5. Handle `SIGTERM` and `SIGINT` with `srv.Shutdown(ctx)` in [`backend/cmd/server/main.go`](../../backend/cmd/server/main.go).

## 5. Redundancy, Failover, Cost, and Availability Target Decision Matrix

The Town and Release Owner must select the production availability target and topology before town onboarding.

| Target SLO | Monthly Downtime Budget | Annual Downtime Budget | Notes |
|---|---|---|---|
| `99.9%` | `43.8` minutes | `8.76` hours | Fits single-database restarts and a fast recovery by a person |
| `99.95%` | `21.9` minutes | `4.38` hours | Requires managed HA PostGIS failover and multi-replica `web` |

| Topology Option | Database SPOF | Web Compute SPOF | Illustrative Monthly Cost | Current Readiness |
|---|---|---|---|---|
| Baseline: `1` `web` replica + single Railway `harbor-db` | Yes | Yes | `$50–$145/mo` baseline | Active today |
| Multi-web: `2` `web` replicas + single Railway `harbor-db` | Yes | No | Baseline + extra compute | Blocked by Section 4 |
| Managed HA PostGIS + `2` `web` replicas | No | No | Baseline + HA database delta | Needs provider quote and `#9` |

### Pending Operational Sign-Off

| Operational Decision | Options to Choose From | Current Default | Town and Release Owner Sign-Off |
|---|---|---|---|
| Availability SLO target | `99.9%` vs `99.95%` | Unselected | TBD |
| Maximum RTO and RPO | `900s` RTO / `3600s` RPO rehearsal defaults vs tighter `#9` WAL RPO | `900s` / `3600s` (rehearsal defaults pending Town approval) | TBD |
| Database redundancy | Single Railway `harbor-db` vs managed HA PostGIS | Single Railway `harbor-db` | TBD |
| Web replica count | `1` replica vs `2` replicas (after Section 4 fixes) | `1` replica | TBD |
| Monthly budget ceiling | `$50–$145/mo` vs HA cost delta | `$50–$145/mo` illustrative | TBD |

## 6. Verification Gaps and Exact Local Commands

### What Is Verified Locally

- [`scripts/recovery-verify_test.sh`](../../scripts/recovery-verify_test.sh) verifies synthetic fixture restore, distinct required-object checks, path and symlink confinement, threshold checks, leak-guard checks, and mocked Docker `postgis-drill` and `auto` behavior offline.
- [`scripts/recovery-verify.sh`](../../scripts/recovery-verify.sh) (`--mode synthetic-mock`) verifies synthetic `harbor_app` RLS metadata flags (`rls_boundary_check=passed (synthetic_fixture_metadata)`), SHA-256 restore of the three distinct fixture objects (`uploads/vessels/vessel-photo.jpg`, `uploads/permits/permit-doc.pdf`, `uploads/sonar/sonar-tiles.json`), sonar tile manifest JSON validation, and rehearsal thresholds (`900s` RTO / `3600s` RPO pending Town approval). It reports `status=synthetic_rehearsal_passed` and `complete_recovery_verification=unverified`.
- [`scripts/recovery-verify.sh`](../../scripts/recovery-verify.sh) (`--mode postgis-drill`) requires Docker, runs [`scripts/recovery-drill.sh`](../../scripts/recovery-drill.sh) to execute real SQL and `harbor_app` RLS queries inside an isolated container (`rls_boundary_check=passed (synthetic_container_query)`), and reports `status=component_drill_passed`. It marks unmeasured transaction lag (`rpo_seconds=unverified`, `rpo_threshold_status=not_evaluated`) and unperformed upload checks (`map_tile_manifest_check=skipped`, `file_retrieval_check=skipped`) as unverified or skipped.
- Only `--mode auto` falls back to `synthetic-mock` when Docker is unavailable. Explicit `--mode postgis-drill` requires Docker and fails if Docker is unavailable. Standalone [`scripts/recovery-drill.sh`](../../scripts/recovery-drill.sh) invokes Docker directly.

### Remaining Verification Gaps

- No operator has executed an isolated restore of a live production `harbor-db` dump or Railway volume snapshot here.
- No operator has executed a checksum verification against a live production Railway Storage Bucket here.
- Live database RLS queries and real transaction lag measurements remain unverified until an operator runs a real isolated restore against production-like backups.
- Operators must measure database failover timing in an isolated test before relying on any future HA setup.

### Exact Local Commands

```bash
/bin/bash scripts/recovery-verify_test.sh
/bin/bash scripts/recovery-verify.sh --mode synthetic-mock
/bin/bash scripts/recovery-verify.sh --mode auto
/bin/bash scripts/recovery-drill.sh
```
