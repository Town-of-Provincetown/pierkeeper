# Activate the three Railway sites

Keep the current production service running. Apply each plan only after checking its target, resources and changes to stored secrets.
The repository describes desired settings. Verify the actual settings in Railway.

| Site | Branch | Host | Data |
|---|---|---|---|
| dev | dev | dev.pierkeeper.com | Disposable fictional records |
| staging | staging | staging.pierkeeper.com | Persistent review cases |
| production | main | pierkeeper.com | Approved records |

## Evidence on 12 December 2026

GitHub reported successful deployments in project `pierkeeper` for staging at `120f7af7` and production at `8a530a0b`.
Both public health checks returned 200 with database and PostGIS true. Both resolved Provincetown to `/provincetown-ma`.
Staging served its home page without an invitation. No dev deployment appeared in the recent records.
The dev probe received 403 from the network. That does not establish site health.
The branch API reported three unprotected tips. The active ruleset targeted master.
The GitHub integration denied ruleset creation. Railway required sign-in.

The isolated trials passed. The dev seed created 500 cases and kept edits after another seed.
The reset preserved staging and production markers and retained the previous dev database.
The release drill rejected an unhealthy candidate and stale approval, promoted three features and restored the previous checkout.
The recovery drill verified a base backup, logical restore and point-in-time recovery with raster data and row security.
These trials used synthetic data. Live rollback, backup retention, restore, replica failover and alert delivery remain unverified.

## Connect dev first

1. Confirm project ID `7efb186d-1004-4879-a914-22643e348b73` from the GitHub deployment records.
   Record the Railway source, branch, SHA, domain, volume, bucket, backup and service settings for each site.
2. Create an empty dev environment. Never clone production volumes or shared secrets.
   Use the separate [data plan](../../.railway/dev-data.ts) with the Railway CLI configuration file option.
   Set a fresh POSTGRES_PASSWORD on harbor-db. Confirm the new volume has no parent data.
   Verify PostGIS and raster. Keep the database private.
3. Use a distinct random password for HARBOR_APP_DB_PASSWORD. Set DATABASE_URL for postgres and APP_DATABASE_URL for harbor_app.
   Both dev URLs use harbor-db.railway.internal on port 5432 and database pierkeeper_dev.
   Reference the dev bucket's BUCKET, ACCESS_KEY_ID, SECRET_ACCESS_KEY, ENDPOINT and REGION on web.
   Set a separate base64 TWO_FACTOR_ENCRYPTION_KEY from 32 random bytes for every site.
4. Set PLATFORM_HOST to the hostname above. Use the same HTTPS origin for links and callbacks.
   Dev has no site password. Set SITE_ACCESS_SHA256 on staging only. Use comma-separated entries of the form `username:hex-digest`.
   Generate a separate random 32-byte invitation per person per site. Hash the printable token with SHA-256 without a trailing newline.
   Deliver tokens privately. Remove a person's entry and redeploy to revoke access. Staging users still need separate application accounts.
   Keep TEST_LOGIN_ENABLED off. In Dev only, set DEV_SHARED_ADMIN=true and PREVIEW_ADMIN_EMAILS=shared-dev@example.invalid.
   Anyone with the URL can read, edit and delete demo records as this passwordless platform administrator.
   All actions share one audit identity. Use fictional data only. The server checks the Dev Railway environment ID,
   branch, host, private database and disabled payment and email credentials. CSRF checks still apply.
   Disable DEV_SHARED_ADMIN and redeploy to restore regular application sign-in. The demo grants no reusable session.
5. Leave nonproduction Stripe keys empty until dedicated sandbox keys and signed webhook destinations exist.
   Use only individual addresses in EMAIL_ALLOWLIST before enabling Postmark. Leave GitHub credentials off dev.
   Disable staging tracker writes by omitting GitHub credentials until the owner authorizes synchronization.
   Leave AI credentials unset outside production. Use separate Sentry environments.
6. Confirm CI runs on the selected branch before applying the [web plan](../../.railway/railway.ts).
   Inspect the plan for unexpected deletes. Preserve PR previews and their own empty databases.
   Disable sleeping on all databases. Verify the health path, overlap and draining in Railway.
   Connect the custom domain with Railway's DNS records. Check the TLS certificate before using an invitation.
7. Verify anonymous visits return 200 on dev and 401 on staging, both with noindex. Check the public health JSON and each provider's signed callback.
   Open the Dev console in a fresh browser without credentials. On staging, sign in separately on desktop and phone. Check host-only Secure cookies and HTTPS email links.
   Check the Authority page for the correct branch, SHA, database, process start and payment mode.
   Compare the deployment timestamp separately in Railway. Upload and retrieve a distinct file per site.
   Verify each site's database and storage credentials cannot access the other sites.
8. Run Dev smoke tests anonymously. Configure STAGING_SITE_USER and STAGING_SITE_KEY in GitHub for staging.
   Run the smoke workflow on each approved site. Only staging receives SMOKE_EMAIL and SMOKE_PASSWORD.
   Enable [branch rules](../../.github/permanent-branches.json) with repository administrator access.
   Require Release checks on pull requests. Require a reviewer for staging and restrict main updates to the release owner.
   Preserve fast-forward releases. Test the rules with a rejected change before relying on them.

## Reset and recovery

Stop dev web and workers. Use a private maintenance job with psql and the dev owner password in PGPASSWORD.
Run `scripts/reset-dev.sh reset-dev-<environment UUID>` from dev. It archives the database under a timestamped name.
Switch to a fresh dev bucket. Redeploy to migrate and seed. Verify the other sites' sentinel records and files.
If creation fails, rename the archived database back before restarting. Retire old dev archives only after review.
Run `scripts/reset-dev-test.sh` for a network-isolated rehearsal.

Keep one replica until worker ownership and retry deduplication pass a two-instance trial.
Test sessions and uploads across replicas. Stop one instance during a request and verify one payment, message and job per event.
Compare Railway volume recovery with a managed PostGIS standby that supports raster, automatic failover and archived WAL.
Use the [restore procedure](handoff-recovery.md) and time an isolated restore before promising recovery.
On a failed release, keep the healthy service. Redeploy the prior image only if its schema remains compatible.
Otherwise pause writes, restore to an isolated database, reconcile new transactions and files, then switch after verification.

The scheduled GitHub probe activates on main. Test failure notifications outside Railway.
Use [observability](observability.md) for errors, latency and jobs. Verify storage, payment and backup alarms separately.
Proposed targets for owner review are 99.9% monthly availability, 24 hours maximum data loss with daily backups,
four hours to recover and $50–$145 per month during alpha. Measure actual use and recovery before approval.

## Dev before DNS activation

Only the Dev environment can use its assigned host `web-dev-f1fff8a3.up.railway.app` as PLATFORM_HOST.
Use this name until Railway verifies the CNAME and certificate for dev.pierkeeper.com.
Then change PLATFORM_HOST and ALLOWED_ORIGINS together and redeploy. Verify sign-in at the new host.
Host-only cookies and passkeys stay on the host that issued them.
