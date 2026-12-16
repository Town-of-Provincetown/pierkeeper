-- Direct person threads and tenure-scoped mooring threads (migration 0136).
-- Every query runs inside WithTenantTx (RLS).

-- ── Person threads ────────────────────────────────────────────────────────────

-- name: GetPersonMemberForThread :one
SELECT u.id, u.identity_id, u.status AS user_status, i.status AS identity_status,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS name
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id = $1;

-- name: GetPersonThreadByUser :one
SELECT id, tenant_id, user_id, awaiting_person, last_message_at, created_at
FROM person_threads
WHERE user_id = $1;

-- name: UpsertPersonThread :one
INSERT INTO person_threads (tenant_id, user_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(user_id))
ON CONFLICT (tenant_id, user_id) DO UPDATE SET user_id = EXCLUDED.user_id
RETURNING id, tenant_id, user_id, awaiting_person, last_message_at, created_at;

-- name: InsertPersonMessage :one
INSERT INTO person_messages (
    tenant_id, thread_id, author_role, author_user_id, author_identity_id, author_name, body, asks_reply
)
VALUES (
    sqlc.arg(tenant_id), sqlc.arg(thread_id), sqlc.arg(author_role), sqlc.narg(author_user_id),
    sqlc.narg(author_identity_id), sqlc.arg(author_name), sqlc.arg(body), sqlc.arg(asks_reply)
)
RETURNING id, created_at;

-- name: TouchPersonThread :exec
UPDATE person_threads
SET last_message_at = now(), awaiting_person = sqlc.arg(awaiting_person)
WHERE id = sqlc.arg(id);

-- name: TouchPersonThreadKeepAwaiting :exec
UPDATE person_threads
SET last_message_at = now()
WHERE id = $1;

-- name: MarkPersonThreadRead :exec
INSERT INTO person_message_reads (tenant_id, user_id, thread_id, read_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(user_id), sqlc.arg(thread_id), now())
ON CONFLICT (user_id, thread_id) DO UPDATE SET read_at = now();

-- name: GetPersonThreadRead :one
SELECT read_at
FROM person_message_reads
WHERE user_id = sqlc.arg(user_id) AND thread_id = sqlc.arg(thread_id);

-- name: ListPersonThreadMessages :many
SELECT id, author_role, author_user_id, author_identity_id, author_name, body, asks_reply,
       email_requested, email_status, created_at
FROM person_messages
WHERE thread_id = $1
ORDER BY created_at, id;

-- ── Mooring threads ───────────────────────────────────────────────────────────

-- name: GetMooringForThread :one
SELECT id, label, status, physical_state, removed_at, owner_user_id
FROM moorings
WHERE id = $1;

-- name: ListActiveMooringPermitHolders :many
SELECT DISTINCT holder_user_id
FROM permits
WHERE mooring_id = $1 AND status = 'active'
ORDER BY holder_user_id;

-- name: GetMooringThreadByMooringAndHolder :one
SELECT id, tenant_id, mooring_id, holder_user_id, awaiting_holder, last_message_at, created_at
FROM mooring_threads
WHERE mooring_id = sqlc.arg(mooring_id) AND holder_user_id = sqlc.arg(holder_user_id);

-- name: ListMooringThreadsByMooring :many
SELECT th.id, th.tenant_id, th.mooring_id, th.holder_user_id, th.awaiting_holder,
       th.last_message_at, th.created_at,
       u.status AS holder_user_status,
       COALESCE(i.status, '')::text AS holder_identity_status,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email
FROM mooring_threads th
JOIN users u ON u.id = th.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE th.mooring_id = $1
ORDER BY th.last_message_at DESC, th.created_at DESC, th.id;

-- name: UpsertMooringThread :one
INSERT INTO mooring_threads (tenant_id, mooring_id, holder_user_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(mooring_id), sqlc.arg(holder_user_id))
ON CONFLICT (tenant_id, mooring_id, holder_user_id) DO UPDATE SET holder_user_id = EXCLUDED.holder_user_id
RETURNING id, tenant_id, mooring_id, holder_user_id, awaiting_holder, last_message_at, created_at;

-- name: InsertMooringMessage :one
INSERT INTO mooring_messages (
    tenant_id, thread_id, author_role, author_user_id, author_identity_id,
    author_name, body, asks_reply, email_requested, email_status, idempotency_key
)
VALUES (
    sqlc.arg(tenant_id), sqlc.arg(thread_id), sqlc.arg(author_role), sqlc.narg(author_user_id),
    sqlc.narg(author_identity_id), sqlc.arg(author_name), sqlc.arg(body), sqlc.arg(asks_reply),
    sqlc.narg(email_requested), sqlc.narg(email_status), sqlc.narg(idempotency_key)
)
RETURNING id, created_at;

-- name: TouchMooringThread :exec
UPDATE mooring_threads
SET last_message_at = now(), awaiting_holder = sqlc.arg(awaiting_holder)
WHERE id = sqlc.arg(id);

-- name: TouchMooringThreadKeepAwaiting :exec
UPDATE mooring_threads
SET last_message_at = now()
WHERE id = $1;

-- name: MarkMooringThreadRead :exec
INSERT INTO mooring_message_reads (tenant_id, user_id, thread_id, read_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(user_id), sqlc.arg(thread_id), now())
ON CONFLICT (user_id, thread_id) DO UPDATE SET read_at = now();

-- name: GetMooringThreadRead :one
SELECT read_at
FROM mooring_message_reads
WHERE user_id = sqlc.arg(user_id) AND thread_id = sqlc.arg(thread_id);

-- name: ListMooringThreadMessages :many
SELECT id, author_role, author_user_id, author_identity_id, author_name, body, asks_reply,
       email_requested, email_status, created_at
FROM mooring_messages
WHERE thread_id = $1
ORDER BY created_at, id;

-- name: ListMooringThreadMessagesForHolder :many
-- Tenure-scoped read: a holder only reads messages in threads keyed to (tenant, mooring, holder_user_id).
SELECT m.id, m.thread_id, m.author_role, m.author_user_id, m.author_identity_id, m.author_name,
       m.body, m.asks_reply, m.email_requested, m.email_status, m.created_at
FROM mooring_messages m
JOIN mooring_threads th ON th.id = m.thread_id
WHERE th.mooring_id = sqlc.arg(mooring_id) AND th.holder_user_id = sqlc.arg(holder_user_id)
ORDER BY m.created_at, m.id;

-- name: ListAllMooringMessagesForAdmin :many
-- Admin-only read across all tenure threads for a mooring.
SELECT m.id, m.thread_id, th.holder_user_id,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email,
       m.author_role, m.author_user_id, m.author_identity_id, m.author_name,
       m.body, m.asks_reply, m.email_requested, m.email_status, m.created_at
FROM mooring_messages m
JOIN mooring_threads th ON th.id = m.thread_id
JOIN users u ON u.id = th.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE th.mooring_id = $1
ORDER BY m.created_at, m.id;

-- ── Mooring message photos, email delivery, and idempotency (migration 0178) ─

-- name: LockMooringMessageWriter :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- name: GetMooringMessageByIdempotencyKey :one
SELECT id, thread_id, author_role, author_user_id, author_identity_id, author_name,
       body, asks_reply, email_requested, email_status, created_at
FROM mooring_messages
WHERE thread_id = sqlc.arg(thread_id)
  AND author_role = sqlc.arg(author_role)
  AND idempotency_key = sqlc.arg(idempotency_key);

-- name: GetStaffMooringMessageByIdempotencyKey :one
SELECT m.id, m.thread_id, th.holder_user_id, th.awaiting_holder,
       COALESCE(NULLIF(i.display_name, ''), ie.email, i.phone, '')::text AS holder_name,
       COALESCE(ie.email, '')::text AS holder_email,
       m.author_role, m.author_user_id, m.author_identity_id, m.author_name,
       m.body, m.asks_reply, m.email_requested, m.email_status, m.created_at
FROM mooring_messages m
JOIN mooring_threads th ON th.id = m.thread_id
JOIN users u ON u.id = th.holder_user_id
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE th.mooring_id = sqlc.arg(mooring_id)
  AND m.author_role = 'staff'
  AND m.idempotency_key = sqlc.arg(idempotency_key)
ORDER BY m.created_at, m.id
LIMIT 1;

-- name: SetMooringMessageEmailResult :exec
UPDATE mooring_messages
SET email_status = sqlc.arg(email_status)
WHERE id = sqlc.arg(id)
  AND email_requested IS TRUE
  AND email_status = 'pending';

-- name: InsertMooringMessagePhoto :exec
INSERT INTO mooring_message_photos (tenant_id, message_id, photo_id, position)
VALUES (sqlc.arg(tenant_id), sqlc.arg(message_id), sqlc.arg(photo_id), sqlc.arg(position));

-- name: ListMooringPhotosByIDsForMessage :many
SELECT p.id, p.mooring_id, p.kind, p.storage_key, p.thumb_storage_key,
       p.content_type, p.size_bytes, p.width, p.height, p.caption, p.created_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_photos p
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE p.mooring_id = sqlc.arg(mooring_id)
  AND p.id = ANY(sqlc.arg(ids)::uuid[])
  AND p.removed_at IS NULL;

-- name: ListMooringThreadMessagePhotos :many
SELECT mp.message_id, mp.position,
       p.id, p.mooring_id, p.kind, p.storage_key, p.thumb_storage_key,
       p.content_type, p.size_bytes, p.width, p.height, p.caption, p.created_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_message_photos mp
JOIN mooring_messages m ON m.id = mp.message_id
JOIN mooring_photos p ON p.id = mp.photo_id
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE m.thread_id = sqlc.arg(thread_id)
  AND p.removed_at IS NULL
ORDER BY mp.message_id, mp.position, mp.photo_id;

-- name: ListMooringMessagePhotosByMessageID :many
SELECT mp.position,
       p.id, p.mooring_id, p.kind, p.storage_key, p.thumb_storage_key,
       p.content_type, p.size_bytes, p.width, p.height, p.caption, p.created_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_message_photos mp
JOIN mooring_photos p ON p.id = mp.photo_id
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE mp.message_id = sqlc.arg(message_id)
  AND p.removed_at IS NULL
ORDER BY mp.position, mp.photo_id;

-- name: GetMooringPhotoForEmail :one
SELECT p.storage_key, p.content_type
FROM mooring_photos p
JOIN mooring_message_photos mp ON mp.photo_id = p.id
WHERE p.id = sqlc.arg(id)
  AND p.mooring_id = sqlc.arg(mooring_id)
  AND p.removed_at IS NULL
  AND mp.message_id = sqlc.arg(message_id);

-- name: GetMooringMessagePhotoForAdmin :one
SELECT p.id, p.mooring_id, p.kind, p.storage_key, p.thumb_storage_key, p.content_type
FROM mooring_photos p
WHERE p.id = sqlc.arg(id)
  AND p.mooring_id = sqlc.arg(mooring_id)
  AND p.removed_at IS NULL;

-- name: GetMooringMessagePhotoForHolder :one
SELECT p.id, p.mooring_id, p.kind, p.storage_key, p.thumb_storage_key, p.content_type
FROM mooring_photos p
WHERE p.id = sqlc.arg(id)
  AND p.mooring_id = sqlc.arg(mooring_id)
  AND p.removed_at IS NULL
  AND EXISTS (
    SELECT 1
    FROM mooring_message_photos mp
    JOIN mooring_messages m ON m.id = mp.message_id
    JOIN mooring_threads th ON th.id = m.thread_id
    WHERE mp.photo_id = p.id
      AND th.mooring_id = sqlc.arg(mooring_id)
      AND th.holder_user_id = sqlc.arg(holder_user_id)
  );

-- name: CountMooringPhotos :one
SELECT count(*)
FROM mooring_photos
WHERE mooring_id = sqlc.arg(mooring_id)
  AND removed_at IS NULL;

-- ── Private mooring photo drafts (migration 0178) ────────────────────────────

-- name: GetMooringPhotoDraftForUploader :one
SELECT * FROM mooring_photo_drafts
WHERE id = sqlc.arg(id)
  AND mooring_id = sqlc.arg(mooring_id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND source = sqlc.arg(source);

-- name: LockMooringPhotoDraftForUploader :one
SELECT * FROM mooring_photo_drafts
WHERE id = sqlc.arg(id)
  AND mooring_id = sqlc.arg(mooring_id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND source = sqlc.arg(source)
FOR UPDATE;

-- name: CountMooringPhotoDraftsForUploader :one
SELECT count(*) FROM mooring_photo_drafts
WHERE uploader_identity_id = $1
  AND committed_at IS NULL
  AND expires_at > now();

-- name: ReserveMooringPhotoDraft :one
INSERT INTO mooring_photo_drafts (
    id, tenant_id, mooring_id, uploader_identity_id, uploader_user_id, source,
    storage_key, thumb_storage_key, content_hash, content_type, size_bytes, width, height
)
VALUES (
    sqlc.arg(id), sqlc.arg(tenant_id), sqlc.arg(mooring_id), sqlc.arg(uploader_identity_id),
    sqlc.narg(uploader_user_id), sqlc.arg(source),
    sqlc.arg(storage_key), sqlc.arg(thumb_storage_key), sqlc.arg(content_hash),
    sqlc.arg(content_type), sqlc.arg(size_bytes), sqlc.arg(width), sqlc.arg(height)
)
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- name: InsertMooringPhotoDraftCancellation :exec
INSERT INTO mooring_photo_drafts (
    id, tenant_id, mooring_id, uploader_identity_id, source, cancelled_at, expires_at
)
VALUES ($1, $2, $3, $4, $5, now(), now() + interval '10 minutes')
ON CONFLICT (id) DO NOTHING;

-- name: MarkMooringPhotoDraftReady :execrows
UPDATE mooring_photo_drafts
SET ready_at = now()
WHERE id = sqlc.arg(id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND cancelled_at IS NULL
  AND committed_at IS NULL
  AND expires_at > now();

-- name: CancelMooringPhotoDraft :one
UPDATE mooring_photo_drafts
SET cancelled_at = COALESCE(cancelled_at, now()),
    expires_at = LEAST(expires_at, now() + interval '10 minutes')
WHERE id = sqlc.arg(id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND committed_at IS NULL
RETURNING *;

-- name: LockMooringPhotoDraftsToPromote :many
SELECT * FROM mooring_photo_drafts
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND mooring_id = sqlc.arg(mooring_id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND source = sqlc.arg(source)
ORDER BY id
FOR UPDATE;

-- name: CommitMooringPhotoDraft :execrows
UPDATE mooring_photo_drafts
SET committed_at = now()
WHERE id = sqlc.arg(id)
  AND uploader_identity_id = sqlc.arg(uploader_identity_id)
  AND ready_at IS NOT NULL
  AND cancelled_at IS NULL
  AND committed_at IS NULL
  AND expires_at > now();

-- name: ListExpiredMooringPhotoDrafts :many
SELECT * FROM mooring_photo_drafts
WHERE committed_at IS NULL
  AND expires_at <= sqlc.arg(cutoff)::timestamptz
ORDER BY expires_at
LIMIT 100
FOR UPDATE SKIP LOCKED;

-- name: DeleteExpiredMooringPhotoDraft :execrows
DELETE FROM mooring_photo_drafts
WHERE id = sqlc.arg(id)
  AND committed_at IS NULL
  AND expires_at <= sqlc.arg(cutoff)::timestamptz;
