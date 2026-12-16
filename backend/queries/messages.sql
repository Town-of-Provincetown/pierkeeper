-- Messages to customers ("broadcasts") + admin permissions (tenant-scoped, RLS — run via
-- WithTenantTx).

-- name: GetMemberPermissions :one
SELECT id, role, status, permissions FROM users WHERE id = $1;

-- name: LockMemberForRole :one
SELECT id, identity_id, role, status FROM users WHERE id = $1 FOR UPDATE;

-- name: LockOtherActiveAdmins :many
-- The other active admins, locked, so two demotions cannot remove the last admin together.
SELECT id FROM users WHERE role = 'admin' AND status = 'active' AND id <> $1 FOR UPDATE;

-- name: SetMemberRole :exec
-- A member who stops being an admin loses their permissions (only an admin holds one).
UPDATE users SET
  role = sqlc.arg(role)::text,
  permissions = CASE WHEN sqlc.arg(role)::text = 'admin' THEN permissions ELSE '{}'::text[] END
WHERE id = sqlc.arg(id);

-- name: SetMemberPermissions :one
-- Only an admin membership holds permissions; a resident's row is never changed.
UPDATE users SET permissions = sqlc.arg(permissions)::text[]
WHERE id = sqlc.arg(id) AND role = 'admin'
RETURNING id;

-- name: InsertAdminAudit :exec
INSERT INTO admin_audit_log (tenant_id, actor_user_id, actor_identity_id, actor_email, action, target_user_id, detail)
VALUES (sqlc.arg(tenant_id), sqlc.narg(actor_user_id), sqlc.narg(actor_identity_id), sqlc.arg(actor_email), sqlc.arg(action),
        sqlc.narg(target_user_id), sqlc.arg(detail));

-- name: ResolveAudience :many
-- The active members a message reaches. Every filter that is set must match (AND); a NULL
-- filter is not applied. use_filters=false leaves only the hand-picked user_ids. The people in
-- user_ids are always added.
--   permit_filter: the person holds a permit with a status in holder_statuses, OR has an
--   application with a status in applicant_statuses — of one of permit_type_ids when given.
--   has_vessel: a boat is on record at this harbor (on an application, or a mooring permit).
WITH matched AS (
    SELECT u.id FROM users u
    WHERE sqlc.arg(use_filters)::bool
      AND (sqlc.narg(roles)::text[] IS NULL OR u.role = ANY(sqlc.narg(roles)::text[]))
      AND (NOT sqlc.arg(permit_filter)::bool OR
           (sqlc.narg(holder_statuses)::text[] IS NOT NULL AND EXISTS (
                SELECT 1 FROM permits pm
                WHERE pm.holder_user_id = u.id AND pm.status = ANY(sqlc.narg(holder_statuses)::text[])
                  AND (sqlc.narg(permit_type_ids)::uuid[] IS NULL OR pm.permit_type_id = ANY(sqlc.narg(permit_type_ids)::uuid[]))))
        OR (sqlc.narg(applicant_statuses)::text[] IS NOT NULL AND EXISTS (
                SELECT 1 FROM permit_applications a
                WHERE a.user_id = u.id AND a.status = ANY(sqlc.narg(applicant_statuses)::text[])
                  AND (sqlc.narg(permit_type_ids)::uuid[] IS NULL OR a.permit_type_id = ANY(sqlc.narg(permit_type_ids)::uuid[])))))
      AND (NOT sqlc.arg(owes_money)::bool OR EXISTS (
                SELECT 1 FROM charges c WHERE c.holder_user_id = u.id AND c.status = 'owed'))
      AND (NOT sqlc.arg(has_vessel)::bool
           OR EXISTS (SELECT 1 FROM permit_applications a
                      WHERE a.user_id = u.id AND (a.vessel_id IS NOT NULL OR a.vessel_name <> ''))
           OR EXISTS (SELECT 1 FROM permits pm WHERE pm.holder_user_id = u.id AND pm.mooring_id IS NOT NULL))
    UNION
    SELECT u.id FROM users u WHERE u.id = ANY(sqlc.arg(user_ids)::uuid[])
)
SELECT u.id, COALESCE(ie.email, '')::text AS email, u.role, COALESCE(i.display_name, '')::text AS name,
       COALESCE(i.phone, i.profile_values->>'phone', '')::text AS phone,
       (i.password_hash IS NULL OR i.password_hash = '')::bool AS unclaimed
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id IN (SELECT id FROM matched) AND u.status = 'active' AND i.status = 'active'
ORDER BY lower(COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')), u.id;

-- name: InsertBroadcast :one
INSERT INTO broadcasts (tenant_id, sender_user_id, sender_identity_id, sender_email, subject, body, channels, audience, audience_summary, recipient_count)
VALUES (sqlc.arg(tenant_id), sqlc.narg(sender_user_id), sqlc.narg(sender_identity_id), sqlc.arg(sender_email), sqlc.arg(subject), sqlc.arg(body),
        sqlc.arg(channels)::text[], sqlc.arg(audience), sqlc.arg(audience_summary), sqlc.arg(recipient_count))
RETURNING id, created_at;

-- name: InsertBroadcastRecipient :one
INSERT INTO broadcast_recipients (tenant_id, broadcast_id, user_id, email, name, phone)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id;

-- name: InsertBroadcastDelivery :exec
INSERT INTO broadcast_deliveries (tenant_id, broadcast_id, recipient_id, channel, status, detail, attempted_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(broadcast_id), sqlc.arg(recipient_id), sqlc.arg(channel), sqlc.arg(status),
        sqlc.arg(detail), CASE WHEN sqlc.arg(status)::text = 'pending' THEN NULL ELSE now() END);

-- name: ListBroadcasts :many
-- The sent messages, newest first, with each channel's delivery counts.
SELECT b.id, b.sender_email, b.subject, b.body, b.channels, b.audience_summary, b.recipient_count, b.created_at,
       COUNT(d.id) FILTER (WHERE d.status IN ('pending', 'sending'))::int AS pending_count,
       COUNT(d.id) FILTER (WHERE d.status = 'sent')::int AS sent_count,
       COUNT(d.id) FILTER (WHERE d.status = 'failed')::int AS failed_count,
       COUNT(d.id) FILTER (WHERE d.status = 'skipped')::int AS skipped_count
FROM broadcasts b
LEFT JOIN broadcast_deliveries d ON d.broadcast_id = b.id
GROUP BY b.id
ORDER BY b.created_at DESC
LIMIT 200;

-- name: GetBroadcast :one
SELECT id, sender_email, subject, body, channels, audience, audience_summary, recipient_count, created_at
FROM broadcasts WHERE id = $1;

-- name: ListBroadcastDeliveries :many
-- Each recipient's delivery on each channel, with the email's tracked state when there is one.
SELECT r.id AS recipient_id, r.user_id, r.email, r.name, r.phone, r.read_at,
       d.channel, d.status, d.detail, d.attempted_at,
       em.delivered_at, em.first_opened_at, em.bounced_at
FROM broadcast_recipients r
JOIN broadcast_deliveries d ON d.recipient_id = r.id
LEFT JOIN email_messages em ON em.id = d.email_message_id
WHERE r.broadcast_id = $1
ORDER BY lower(COALESCE(NULLIF(r.name, ''), r.email)), r.id, d.channel;

-- name: ClaimPendingDeliveries :many
-- Take a batch of pending deliveries for sending. SKIP LOCKED lets two senders run at once
-- without sending one delivery twice.
UPDATE broadcast_deliveries d SET status = 'sending', attempted_at = now()
FROM broadcast_recipients r, broadcasts b
WHERE d.id IN (SELECT id FROM broadcast_deliveries WHERE status = 'pending'
               ORDER BY created_at LIMIT sqlc.arg(batch) FOR UPDATE SKIP LOCKED)
  AND r.id = d.recipient_id AND b.id = d.broadcast_id
RETURNING d.id, d.channel, d.broadcast_id, r.user_id, r.email, r.name, r.phone, b.subject, b.body, b.channels,
          EXISTS (SELECT 1 FROM broadcast_deliveries d2 WHERE d2.recipient_id = r.id AND d2.channel = 'in_app' AND d2.status = 'sent')::bool AS has_in_app;

-- name: FinishDelivery :exec
UPDATE broadcast_deliveries SET status = sqlc.arg(status), detail = sqlc.arg(detail),
       email_message_id = sqlc.narg(email_message_id)
WHERE id = sqlc.arg(id);

-- name: ResetSendingDeliveries :execrows
-- At start: a delivery left 'sending' by a stopped server goes back to 'pending'. The person
-- may get that one message twice; for a storm warning a duplicate is better than nothing.
UPDATE broadcast_deliveries SET status = 'pending' WHERE status = 'sending';

-- name: ListMyBroadcasts :many
-- The messages a person received in the app, newest first.
SELECT b.id, b.subject, b.body, b.created_at, r.read_at
FROM broadcast_recipients r
JOIN broadcasts b ON b.id = r.broadcast_id
WHERE r.user_id = $1
  AND EXISTS (SELECT 1 FROM broadcast_deliveries d WHERE d.recipient_id = r.id AND d.channel = 'in_app' AND d.status = 'sent')
ORDER BY b.created_at DESC
LIMIT 200;

-- name: MarkBroadcastRead :execrows
UPDATE broadcast_recipients r SET read_at = now()
WHERE r.broadcast_id = $1 AND r.user_id = $2 AND r.read_at IS NULL
  AND EXISTS (SELECT 1 FROM broadcast_deliveries d WHERE d.recipient_id = r.id AND d.channel = 'in_app' AND d.status = 'sent');
