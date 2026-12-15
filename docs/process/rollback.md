# Production rollback

The development workflow rechecks the current production SHA against Railway and live application, database and PostGIS health before promotion. It sets the production-hold tag before advancing. The release stays failed and Actions reports the incident even if recovery succeeds.

For a failed release still current on both GitHub and Railway, unchanged backend and workflow trees permit a forward recovery commit of the verified source. Railway's /migrate runs in rollback mode. It checks the live migration version, dirty flag, full ledger and schema and exits without writes. A mismatch stops deployment. Changes to backend code or migrations need manual compatibility review. Never reverse migrations here.

After investigating, reconcile production into development including any recovery commit. Restore backend/cmd/migrate/release-mode to release with a trailing newline for normal operation. Verify the live release and health, review the hold target and delete only that production-hold tag to resume. If Railway stayed on an earlier revision after a failed build, first reconcile production to a healthy verified revision.

Run bash scripts/rollback_test.sh and the Go TestRollbackCompatibility test with disposable PostGIS.
