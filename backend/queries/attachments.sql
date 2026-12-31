-- queries/attachments.sql — tenant-scoped attachments (FORCE RLS; run inside WithTenantTx).

-- name: CreateAttachment :one
INSERT INTO attachments (
    id, tenant_id, entity_type, entity_id, scope, caption,
    storage_key, thumb_storage_key, content_type, size_bytes, width, height, uploaded_by_identity_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag;

-- name: GetAttachment :one
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE id = $1 AND removed_at IS NULL;

-- name: GetArchivedAttachment :one
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE id = $1 AND removed_at IS NOT NULL;

-- name: ListAttachmentsForEntity :many
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE entity_type = $1 AND entity_id = $2 AND removed_at IS NULL
ORDER BY created_at ASC, id ASC;

-- name: ListArchivedAttachmentsForEntity :many
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE entity_type = $1 AND entity_id = $2 AND removed_at IS NOT NULL
ORDER BY removed_at DESC, id DESC;

-- name: ListAttachmentsByEntityType :many
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE entity_type = $1 AND removed_at IS NULL
ORDER BY created_at ASC, id ASC;

-- name: UpdateAttachmentMeta :one
UPDATE attachments
SET scope = COALESCE(sqlc.narg(scope)::text, scope),
    caption = COALESCE(sqlc.narg(caption)::text, caption)
WHERE id = sqlc.arg(id) AND removed_at IS NULL
RETURNING id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag;

-- name: DeleteAttachment :one
UPDATE attachments
SET removed_at = now()
WHERE id = $1 AND removed_at IS NULL
RETURNING id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag;

-- name: RestoreAttachment :one
UPDATE attachments
SET removed_at = NULL
WHERE id = $1 AND removed_at IS NOT NULL
RETURNING id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag;

-- name: CreateEvidenceAttachment :one
INSERT INTO attachments (
    id, tenant_id, entity_type, entity_id, scope, caption,
    storage_key, thumb_storage_key, content_type, size_bytes, width, height, uploaded_by_identity_id,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
)
VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11, $12, $13,
    $14, $15, $16, $17, $18,
    $19, $20, $21
)
RETURNING id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag;

-- name: GetEvidenceAttachment :one
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE id = $1 AND removed_at IS NULL;

-- name: ListEvidenceAttachmentsForEntities :many
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE entity_type = sqlc.arg(entity_type)
  AND entity_id = ANY(sqlc.arg(entity_ids)::uuid[])
  AND removed_at IS NULL
ORDER BY created_at ASC, id ASC;

-- name: ListEvidenceAttachmentsByIDs :many
SELECT id, tenant_id, entity_type, entity_id, scope, caption, storage_key, thumb_storage_key,
    content_type, size_bytes, width, height, uploaded_by_identity_id, created_at, removed_at,
    original_filename, kind, collected_by_user_id, collected_by_identity_id, collected_by_name,
    collected_at, collected_location, evidence_tag
FROM attachments
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND removed_at IS NULL
ORDER BY created_at ASC, id ASC;

-- name: MoveAttachmentsToEntity :exec
UPDATE attachments
SET entity_id = sqlc.arg(to_entity_id)
WHERE entity_type = sqlc.arg(entity_type) AND entity_id = sqlc.arg(from_entity_id);
