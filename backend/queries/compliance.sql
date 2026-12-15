-- The town's security program (#10, #266). Platform tables (no RLS): run on the plain
-- pool or db.WithTx, never WithTenantTx. Only RequireSuperAdmin routes reach them.

-- ---------- super users and accounts ----------

-- name: ListPlatformAccounts :many
-- Every account, in pages (#315). pattern is an ILIKE pattern the caller escaped; '' matches
-- every account. filter is '' or one of super_users, blocked, locked, no_password, unverified.
-- now is the clock of the service, so "locked" agrees with the sign-in check.
SELECT i.id, COALESCE(ie.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.display_name, i.status, i.is_platform_admin, i.created_at,
       (i.password_hash IS NOT NULL)::bool AS has_password, ie.verified_at AS email_verified_at, i.login_locked_until
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE (sqlc.arg('pattern')::text = '' OR ie.email ILIKE sqlc.arg('pattern') OR i.display_name ILIKE sqlc.arg('pattern')
        OR i.phone ILIKE sqlc.arg('pattern')
        OR EXISTS (SELECT 1 FROM identity_emails ie_s WHERE ie_s.identity_id = i.id AND ie_s.email ILIKE sqlc.arg('pattern')))
  AND (sqlc.arg('filter')::text = ''
    OR (sqlc.arg('filter')::text = 'super_users' AND i.is_platform_admin)
    OR (sqlc.arg('filter')::text = 'blocked' AND i.status = 'deactivated')
    OR (sqlc.arg('filter')::text = 'locked' AND i.login_locked_until > sqlc.arg('now')::timestamptz)
    OR (sqlc.arg('filter')::text = 'no_password' AND i.password_hash IS NULL)
    OR (sqlc.arg('filter')::text = 'unverified' AND ie.email IS NOT NULL AND ie.verified_at IS NULL))
ORDER BY i.is_platform_admin DESC, COALESCE(ie.email, i.phone), i.id
LIMIT sqlc.arg('page_size')::int OFFSET sqlc.arg('page_offset')::int;

-- name: CountPlatformAccounts :one
-- The number of accounts that ListPlatformAccounts pages through (the same conditions).
SELECT count(*)::int
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE (sqlc.arg('pattern')::text = '' OR ie.email ILIKE sqlc.arg('pattern') OR i.display_name ILIKE sqlc.arg('pattern')
        OR i.phone ILIKE sqlc.arg('pattern')
        OR EXISTS (SELECT 1 FROM identity_emails ie_s WHERE ie_s.identity_id = i.id AND ie_s.email ILIKE sqlc.arg('pattern')))
  AND (sqlc.arg('filter')::text = ''
    OR (sqlc.arg('filter')::text = 'super_users' AND i.is_platform_admin)
    OR (sqlc.arg('filter')::text = 'blocked' AND i.status = 'deactivated')
    OR (sqlc.arg('filter')::text = 'locked' AND i.login_locked_until > sqlc.arg('now')::timestamptz)
    OR (sqlc.arg('filter')::text = 'no_password' AND i.password_hash IS NULL)
    OR (sqlc.arg('filter')::text = 'unverified' AND ie.email IS NOT NULL AND ie.verified_at IS NULL));

-- name: GetPlatformPerson :one
SELECT i.id, COALESCE(ie.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.display_name, i.status, i.is_platform_admin, i.created_at,
       (i.password_hash IS NOT NULL)::bool AS has_password, ie.verified_at AS email_verified_at, i.login_locked_until
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id = $1;

-- name: LockPlatformPerson :one
-- GetPlatformPerson with a row lock, for an account action (#315).
SELECT i.id, COALESCE(ie.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.display_name, i.status, i.is_platform_admin, i.created_at,
       (i.password_hash IS NOT NULL)::bool AS has_password, ie.verified_at AS email_verified_at, i.login_locked_until
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id = $1 FOR UPDATE OF i;

-- name: SetIdentityPasswordBySuperUser :exec
-- A super user sets the password (#315). It clears the lock after failed sign-ins. It does not
-- verify the email: the person did not prove that they own the address.
UPDATE identities SET password_hash = $2, failed_login_attempts = 0, login_window_started_at = NULL, login_locked_until = NULL
WHERE id = $1;

-- name: UnlockIdentity :exec
UPDATE identities SET failed_login_attempts = 0, login_window_started_at = NULL, login_locked_until = NULL
WHERE id = $1;

-- name: LockActiveSuperUsers :many
-- Locks the active super users, so two changes cannot both remove "the last one".
SELECT id FROM identities WHERE is_platform_admin AND status = 'active' ORDER BY id FOR UPDATE;

-- name: ListActiveSuperUsers :many
SELECT i.id, COALESCE(ie.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.display_name
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.is_platform_admin AND i.status = 'active' ORDER BY ie.email;

-- name: SetIdentityPlatformAdmin :execrows
UPDATE identities SET is_platform_admin = $2 WHERE id = $1;

-- name: SetIdentityStatus :execrows
UPDATE identities SET status = $2 WHERE id = $1;

-- ---------- program and reviews ----------

-- name: GetComplianceProgram :one
SELECT * FROM compliance_program WHERE id = 1;

-- name: EnsureComplianceProgram :exec
INSERT INTO compliance_program (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- name: UpdateComplianceProgram :one
UPDATE compliance_program SET
  legal_entity = $1, responsible_identity_id = sqlc.narg('responsible_identity_id'),
  backup_identity_id = sqlc.narg('backup_identity_id'), adopted_on = sqlc.narg('adopted_on'),
  adopted_by_identity_id = sqlc.narg('adopted_by_identity_id'), next_review_on = sqlc.narg('next_review_on'),
  legal_confirmed_on = sqlc.narg('legal_confirmed_on'), legal_confirmed_by = sqlc.arg('legal_confirmed_by'),
  legal_notes = sqlc.arg('legal_notes'), backup_contact = sqlc.arg('backup_contact'),
  counsel_contact = sqlc.arg('counsel_contact'), municipal_contacts = sqlc.arg('municipal_contacts'),
  updated_at = now()
WHERE id = 1
RETURNING *;

-- name: ReplaceComplianceProgramPerson :exec
-- Names new_id in each program role that old_id holds (the responsible person or the backup).
UPDATE compliance_program SET
  responsible_identity_id = CASE WHEN responsible_identity_id = sqlc.arg('old_id')::uuid THEN sqlc.arg('new_id')::uuid ELSE responsible_identity_id END,
  backup_identity_id = CASE WHEN backup_identity_id = sqlc.arg('old_id')::uuid THEN sqlc.arg('new_id')::uuid ELSE backup_identity_id END,
  updated_at = now()
WHERE id = 1;

-- name: SetComplianceProgramNextReview :exec
UPDATE compliance_program SET next_review_on = $1, updated_at = now() WHERE id = 1;

-- name: InsertComplianceReview :one
INSERT INTO compliance_reviews (reviewed_on, reviewer_identity_id, reviewer_email, checklist, notes, next_review_on)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListComplianceReviews :many
SELECT * FROM compliance_reviews ORDER BY reviewed_on DESC, created_at DESC LIMIT 50;

-- ---------- evidence ----------

-- name: ListComplianceEvidence :many
SELECT * FROM compliance_evidence ORDER BY recorded_on DESC, created_at DESC;

-- name: GetComplianceEvidence :one
SELECT * FROM compliance_evidence WHERE id = $1;

-- name: InsertComplianceEvidence :one
INSERT INTO compliance_evidence (requirement, title, notes, recorded_on, recorded_by_identity_id, recorded_by_email,
  next_review_on, storage_key, filename, content_type, size_bytes)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.narg('next_review_on'), $7, $8, $9, $10)
RETURNING *;

-- name: DeleteComplianceEvidence :one
DELETE FROM compliance_evidence WHERE id = $1 RETURNING storage_key;

-- ---------- providers ----------

-- name: ListComplianceProviders :many
SELECT * FROM compliance_providers ORDER BY name;

-- name: UpdateComplianceProvider :one
UPDATE compliance_providers SET
  purpose = $2, data_shared = $3, certifications = $4, terms_state = $5, terms_notes = $6,
  incident_terms = $7, actions = $8, links = $9, reviewed_on = sqlc.narg('reviewed_on'),
  next_review_on = sqlc.narg('next_review_on'), updated_at = now()
WHERE id = $1
RETURNING *;

-- name: InsertComplianceProvider :one
INSERT INTO compliance_providers (name, purpose, data_shared, certifications, terms_state, terms_notes,
  incident_terms, actions, links, reviewed_on, next_review_on)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, sqlc.narg('reviewed_on'), sqlc.narg('next_review_on'))
RETURNING *;

-- ---------- devices ----------

-- name: ListComplianceDevices :many
SELECT d.*, COALESCE(ie.email, '')::text AS owner_email, COALESCE(i.display_name, '')::text AS owner_name
FROM compliance_devices d
LEFT JOIN identities i ON i.id = d.owner_identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
ORDER BY d.name;

-- name: InsertComplianceDevice :one
INSERT INTO compliance_devices (owner_identity_id, name, operating_system, disk_encrypted, automatic_updates,
  firewall_on, malware_protection, notes, checked_on, next_check_on)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: UpdateComplianceDevice :one
UPDATE compliance_devices SET owner_identity_id = $2, name = $3, operating_system = $4, disk_encrypted = $5,
  automatic_updates = $6, firewall_on = $7, malware_protection = $8, notes = $9, checked_on = $10,
  next_check_on = $11, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: DeleteComplianceDevice :execrows
DELETE FROM compliance_devices WHERE id = $1;

-- ---------- training ----------

-- name: InsertComplianceTraining :one
INSERT INTO compliance_training (identity_id, briefing_version) VALUES ($1, $2) RETURNING *;

-- name: LatestComplianceTraining :many
-- The last confirmation of each active super user (none = a null confirmed_at).
SELECT i.id AS identity_id, COALESCE(ie.email, '')::text AS email, COALESCE(i.display_name, '')::text AS display_name,
       t.confirmed_at, COALESCE(t.briefing_version, '')::text AS briefing_version
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT confirmed_at, briefing_version FROM compliance_training
  WHERE identity_id = i.id ORDER BY confirmed_at DESC LIMIT 1
) t ON true
WHERE i.is_platform_admin AND i.status = 'active'
ORDER BY ie.email;

-- ---------- offboarding ----------

-- name: ListComplianceOffboarding :many
SELECT * FROM compliance_offboarding ORDER BY started_on DESC, created_at DESC;

-- name: InsertComplianceOffboarding :one
INSERT INTO compliance_offboarding (person_name, person_email, steps, notes, started_on, recorded_by_email)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: UpdateComplianceOffboarding :one
UPDATE compliance_offboarding SET steps = $2, notes = $3, completed_on = sqlc.narg('completed_on')
WHERE id = $1 RETURNING *;

-- ---------- incidents and drills ----------

-- name: ListComplianceIncidents :many
SELECT * FROM compliance_incidents ORDER BY occurred_on DESC, created_at DESC;

-- name: InsertComplianceIncident :one
INSERT INTO compliance_incidents (kind, occurred_on, title, summary, participants, actions,
  personal_info_involved, notices, follow_up, recorded_by_email)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: LastComplianceDrill :one
SELECT COALESCE(max(occurred_on), '0001-01-01')::date FROM compliance_incidents WHERE kind = 'drill';

-- ---------- reminders ----------

-- name: MarkComplianceReminderSent :execrows
-- 1 = this reminder is new (send it); 0 = it was sent before.
INSERT INTO compliance_reminders_sent (item_key, due_on, stage) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: UnmarkComplianceReminderSent :exec
-- A send that failed: forget the mark, so the next run tries again.
DELETE FROM compliance_reminders_sent WHERE item_key = $1 AND due_on = $2 AND stage = $3;

-- ---------- automatic monitoring (17.04(4)) ----------
-- The Logbook is tenant-scoped (RLS): these run inside WithTenantTx for each municipality.

-- name: MonitoringBulkDocumentDays :many
-- Staff who opened more than $2 documents in one New York day since $1.
SELECT COALESCE(COALESCE(actor_user_id, actor_identity_id)::text, actor_name)::text AS actor_key, actor_name,
       (occurred_at AT TIME ZONE 'America/New_York')::date AS day, count(*)::int AS n
FROM activity_feed
WHERE kind = 'document.downloaded' AND occurred_at >= sqlc.arg('since')
GROUP BY 1, 2, 3 HAVING count(*) > sqlc.arg('limit_per_day')::int;

-- name: MonitoringBulkDocumentMonths :many
-- Staff who opened more than $2 documents in one New York month since $1.
SELECT COALESCE(COALESCE(actor_user_id, actor_identity_id)::text, actor_name)::text AS actor_key, actor_name,
       to_char(occurred_at AT TIME ZONE 'America/New_York', 'YYYY-MM')::text AS month, count(*)::int AS n
FROM activity_feed
WHERE kind = 'document.downloaded' AND occurred_at >= sqlc.arg('since')
GROUP BY 1, 2, 3 HAVING count(*) > sqlc.arg('limit_per_month')::int;

-- name: MonitoringLocks :many
-- Each account lock written in this town's Logbook since $1, newest first. lock_key is the lock id
-- that all rows of one lock share (a row with no id counts by its row id). subject_key is the
-- identity of the person when the town knows it, so one account has one key in every town.
SELECT COALESCE(a.detail->>'lock', 'row:' || a.id::text)::text AS lock_key,
       COALESCE(u.identity_id::text, a.subject_user_id::text, a.subject_name)::text AS subject_key,
       a.subject_name,
       (a.occurred_at AT TIME ZONE 'America/New_York')::date AS day
FROM activity_feed a LEFT JOIN users u ON u.id = a.subject_user_id
WHERE a.kind = 'person.locked_out' AND a.occurred_at >= sqlc.arg('since')
ORDER BY a.occurred_at DESC;

-- name: MonitoringPlatformLocks :many
-- Each account lock since $1 from the platform audit rows, newest first. Every lock writes one,
-- whether or not the person has a town record.
SELECT (detail->>'lock')::text AS lock_key,
       COALESCE(detail->>'identity', actor_email)::text AS subject_key,
       actor_email::text AS subject_name,
       (created_at AT TIME ZONE 'America/New_York')::date AS day
FROM platform_audit_log
WHERE action = 'auth.account_locked' AND detail ? 'lock' AND created_at >= sqlc.arg('since')
ORDER BY created_at DESC;

-- name: MonitoringMonthCounts :one
-- The counts for the monthly record: documents opened by staff, the staff who opened them, locks.
SELECT count(*) FILTER (WHERE kind = 'document.downloaded')::int AS downloads,
       count(DISTINCT COALESCE(actor_user_id, actor_identity_id)) FILTER (WHERE kind = 'document.downloaded')::int AS staff,
       count(*) FILTER (WHERE kind = 'person.locked_out')::int AS locks
FROM activity_feed
WHERE occurred_at >= sqlc.arg('from_at') AND occurred_at < sqlc.arg('to_at');

-- name: MonitoringMonthLockKeys :many
-- One key for each lock in the period, for the platform total. The rows written for one lock
-- (one in each member town) share detail->>'lock'. A row with no lock id counts by its row id.
SELECT DISTINCT COALESCE(detail->>'lock', 'row:' || id::text)::text AS lock_key
FROM activity_feed
WHERE kind = 'person.locked_out' AND occurred_at >= sqlc.arg('from_at') AND occurred_at < sqlc.arg('to_at');

-- name: InsertMonitoringFinding :one
-- Returns the row only when the finding is new.
INSERT INTO compliance_monitoring_findings (key, kind, summary, found_on, event_on) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (key) DO NOTHING
RETURNING *;

-- name: ListMonitoringFindings :many
SELECT * FROM compliance_monitoring_findings ORDER BY (reviewed_on IS NULL) DESC, found_on DESC, created_at DESC LIMIT 200;

-- name: ReviewMonitoringFinding :one
UPDATE compliance_monitoring_findings SET reviewed_on = $2, reviewed_by_email = $3, review_note = $4
WHERE id = $1 RETURNING *;

-- name: HasEvidenceTitle :one
SELECT EXISTS (SELECT 1 FROM compliance_evidence WHERE requirement = $1 AND title = $2);

-- name: MonitoringPlatformLockKeys :many
-- One key for each lock in the period, from the platform audit row that every lock writes. It
-- does not depend on a town record. The key is the lock id that the town rows share.
SELECT DISTINCT (detail->>'lock')::text AS lock_key
FROM platform_audit_log
WHERE action = 'auth.account_locked' AND detail ? 'lock'
  AND created_at >= sqlc.arg('from_at') AND created_at < sqlc.arg('to_at');

-- name: SetComplianceEmailsEnabled :exec
INSERT INTO compliance_program (id, emails_enabled) VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET emails_enabled = EXCLUDED.emails_enabled, updated_at = now();

-- name: ComplianceEmailsEnabled :one
-- False when the program has no row yet.
SELECT COALESCE((SELECT emails_enabled FROM compliance_program WHERE id = 1), false)::boolean AS enabled;
