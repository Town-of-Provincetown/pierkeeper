# Combined feature integration review

This branch integrates three existing feature histories into staging. It adds no new product feature.
The source branches and PR review states remain unchanged. Issues remain open.
GH150, GH161 and unrelated changes are outside this integration.

## Source commits

The integration starts at staging `164207f40a0204fe700850d16419eae0a9dc7de7`.
The source heads were fetched and checked on October 27, 2026:

| PR | Source commit | Scope |
| --- | --- | --- |
| [#145](https://github.com/Town-of-Provincetown/pierkeeper/pull/145) | `f41b7bc2d034164672c7ce9685f91ac8bec598ca` | Gated public waitlists; 0098 |
| [#146](https://github.com/Town-of-Provincetown/pierkeeper/pull/146) | `e74a9e1c25ffd68f48c3194c23b674f21442c4ce` | Vessel Logbook and photo workflows; 0096 and 0099 |
| [#147](https://github.com/Town-of-Provincetown/pierkeeper/pull/147) | `b360f5ff9f0471bcd9dd6dc9d5e61d17a5190eb6` | Authentication and security safeguards; 0097 |

Merge commits preserve each source history. Use those commits when reconciling the original PRs after an approved integration merge.

## Integration resolutions

- Keep staging's short `AGENTS.md`. Transfer the source security and waitlist notes into the matching architecture files.
- Keep every source migration in sqlc's schema list, in numerical order. Regenerate the combined API and SQL contracts.
- Match migration tests to the complete sequence. Verify rollback refusals inside rolled-back transactions, without forcing migration versions.
- Add clean-install and 0095-upgrade tests through the normal `Up()` path. Check all feature schemas and forced tenant RLS.
- Add the public waitlist route to server metadata. Check its shared security headers alongside the existing public-field projection test.

The integration preserves publication defaults, explicit public fields, owner/staff authorization, private drafts, upload progress and staff batches.
It also preserves password limits, token headers, safe mail logging and capture restrictions.
Source regression suites cover these behaviors against the combined tree.

## Shared database gate

Railway runs `/migrate` before deployment. The command uses golang-migrate `Up()`.
The migrator advances to the next available version. It does not fill missing lower versions after advancing.

The combined deployment must include all four migrations:

1. `0096_vessel_message_email`
2. `0097_identity_login_limits`
3. `0098_public_waitlist`
4. `0099_vessel_photo_drafts`

Only disposable synthetic PostGIS databases are used for integration tests.
These tests do not establish the migration state of any shared environment.
No shared database access, migration execution, version forcing or guard disabling is part of preparation.

Before any merge that can trigger a shared rollout, obtain a separately authorized read-only database check:

1. Confirm the database belongs to the intended environment.
2. Read `schema_migrations.version` and `schema_migrations.dirty`.
3. Inspect the actual presence and definitions of all four feature schemas, constraints, grants and RLS policies.
4. Compare the version and schema with the expected complete chain.
5. Stop if the database is dirty or has advanced past an absent lower migration.

Do not repair a gap by forcing a version or disabling a guard.
An inconsistent database needs a separately reviewed recovery plan before rollout.
Rollback guards protect recorded email choices and unpublished photo drafts. Resolve those records through approved workflows before rollback.

Keep `PUBLIC_WAITLIST_ENABLED` off and municipal publication disabled until separately approved.
Keep `EMAIL_CAPTURE_ENDPOINT` unset on Railway and production.
Do not use service logs to obtain reset or claim tokens.

## Remaining acceptance gates

Required CI and hygiene checks must pass on the integration head before merge approval.
If GitHub cannot start a runner, record the annotation and leave the draft blocked. Do not bypass checks.
Do not treat a stale PR preview as acceptance evidence for the integration head.
After automatic isolated preview deployment, confirm its commit and review the combined flows with synthetic data.
Phone and desktop acceptance, Safari/iOS coverage, and independent design verification remain separate gates.
Publication policy and the operational security program also require separate approval.
Preparation authorizes neither merge nor manual deployment.
