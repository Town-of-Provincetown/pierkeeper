-- Mooring tackle items, specification revisions, placement intervals, ownership intervals,
-- and mutation idempotency keys (tenant-scoped; run inside WithTenantTx so forced RLS applies).
-- Tackle ownership stays separate from permits and mooring_tenure_history.

-- name: CreateMooringTackleItem :one
INSERT INTO mooring_tackle_items (
    tenant_id,
    anchor_type,
    anchor_weight,
    anchor_weight_unit,
    buoy_type,
    buoy_size,
    buoy_size_unit,
    buoy_color,
    bottom_chain_size,
    bottom_chain_size_unit,
    bottom_chain_length,
    bottom_chain_length_unit,
    top_chain_size,
    top_chain_size_unit,
    top_chain_length,
    top_chain_length_unit,
    pennant_material,
    pennant_size,
    pennant_size_unit,
    pennant_length,
    pennant_length_unit,
    swivel_size,
    swivel_size_unit,
    swivel_spec,
    report_document_id,
    notes,
    effective_at,
    recorded_at,
    recorded_by_user_id,
    recorded_by_identity_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.narg(anchor_type),
    sqlc.narg(anchor_weight),
    sqlc.narg(anchor_weight_unit),
    sqlc.narg(buoy_type),
    sqlc.narg(buoy_size),
    sqlc.narg(buoy_size_unit),
    sqlc.narg(buoy_color),
    sqlc.narg(bottom_chain_size),
    sqlc.narg(bottom_chain_size_unit),
    sqlc.narg(bottom_chain_length),
    sqlc.narg(bottom_chain_length_unit),
    sqlc.narg(top_chain_size),
    sqlc.narg(top_chain_size_unit),
    sqlc.narg(top_chain_length),
    sqlc.narg(top_chain_length_unit),
    sqlc.narg(pennant_material),
    sqlc.narg(pennant_size),
    sqlc.narg(pennant_size_unit),
    sqlc.narg(pennant_length),
    sqlc.narg(pennant_length_unit),
    sqlc.narg(swivel_size),
    sqlc.narg(swivel_size_unit),
    sqlc.narg(swivel_spec),
    sqlc.narg(report_document_id),
    sqlc.arg(notes),
    sqlc.narg(effective_at),
    COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    sqlc.narg(recorded_by_user_id),
    sqlc.narg(recorded_by_identity_id)
)
RETURNING *;

-- name: GetMooringTackleItem :one
SELECT *
FROM mooring_tackle_items
WHERE id = sqlc.arg(id);

-- name: LockMooringTackleItemForUpdate :one
SELECT *
FROM mooring_tackle_items
WHERE id = sqlc.arg(id)
FOR UPDATE;

-- name: UpdateMooringTackleItemSpecs :one
UPDATE mooring_tackle_items
SET anchor_type              = sqlc.narg(anchor_type),
    anchor_weight            = sqlc.narg(anchor_weight),
    anchor_weight_unit       = sqlc.narg(anchor_weight_unit),
    buoy_type                = sqlc.narg(buoy_type),
    buoy_size                = sqlc.narg(buoy_size),
    buoy_size_unit           = sqlc.narg(buoy_size_unit),
    buoy_color               = sqlc.narg(buoy_color),
    bottom_chain_size        = sqlc.narg(bottom_chain_size),
    bottom_chain_size_unit   = sqlc.narg(bottom_chain_size_unit),
    bottom_chain_length      = sqlc.narg(bottom_chain_length),
    bottom_chain_length_unit = sqlc.narg(bottom_chain_length_unit),
    top_chain_size           = sqlc.narg(top_chain_size),
    top_chain_size_unit      = sqlc.narg(top_chain_size_unit),
    top_chain_length         = sqlc.narg(top_chain_length),
    top_chain_length_unit    = sqlc.narg(top_chain_length_unit),
    pennant_material         = sqlc.narg(pennant_material),
    pennant_size             = sqlc.narg(pennant_size),
    pennant_size_unit        = sqlc.narg(pennant_size_unit),
    pennant_length           = sqlc.narg(pennant_length),
    pennant_length_unit      = sqlc.narg(pennant_length_unit),
    swivel_size              = sqlc.narg(swivel_size),
    swivel_size_unit         = sqlc.narg(swivel_size_unit),
    swivel_spec              = sqlc.narg(swivel_spec),
    report_document_id       = sqlc.narg(report_document_id),
    notes                    = sqlc.arg(notes),
    effective_at             = sqlc.narg(effective_at),
    recorded_at              = COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    recorded_by_user_id      = sqlc.narg(recorded_by_user_id),
    recorded_by_identity_id  = sqlc.narg(recorded_by_identity_id),
    version                  = version + 1,
    updated_at               = now()
WHERE id = sqlc.arg(id)
  AND version = sqlc.arg(expected_version)
RETURNING *;

-- name: BumpMooringTackleItemVersion :one
UPDATE mooring_tackle_items
SET version    = version + 1,
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND version = sqlc.arg(expected_version)
RETURNING *;

-- name: InsertMooringTackleRevision :one
INSERT INTO mooring_tackle_revisions (
    tenant_id,
    tackle_item_id,
    version,
    anchor_type,
    anchor_weight,
    anchor_weight_unit,
    buoy_type,
    buoy_size,
    buoy_size_unit,
    buoy_color,
    bottom_chain_size,
    bottom_chain_size_unit,
    bottom_chain_length,
    bottom_chain_length_unit,
    top_chain_size,
    top_chain_size_unit,
    top_chain_length,
    top_chain_length_unit,
    pennant_material,
    pennant_size,
    pennant_size_unit,
    pennant_length,
    pennant_length_unit,
    swivel_size,
    swivel_size_unit,
    swivel_spec,
    report_document_id,
    notes,
    source_kind,
    source_ref,
    effective_at,
    recorded_at,
    recorded_by_user_id,
    recorded_by_identity_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(tackle_item_id),
    sqlc.arg(version),
    sqlc.narg(anchor_type),
    sqlc.narg(anchor_weight),
    sqlc.narg(anchor_weight_unit),
    sqlc.narg(buoy_type),
    sqlc.narg(buoy_size),
    sqlc.narg(buoy_size_unit),
    sqlc.narg(buoy_color),
    sqlc.narg(bottom_chain_size),
    sqlc.narg(bottom_chain_size_unit),
    sqlc.narg(bottom_chain_length),
    sqlc.narg(bottom_chain_length_unit),
    sqlc.narg(top_chain_size),
    sqlc.narg(top_chain_size_unit),
    sqlc.narg(top_chain_length),
    sqlc.narg(top_chain_length_unit),
    sqlc.narg(pennant_material),
    sqlc.narg(pennant_size),
    sqlc.narg(pennant_size_unit),
    sqlc.narg(pennant_length),
    sqlc.narg(pennant_length_unit),
    sqlc.narg(swivel_size),
    sqlc.narg(swivel_size_unit),
    sqlc.narg(swivel_spec),
    sqlc.narg(report_document_id),
    sqlc.arg(notes),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(effective_at),
    COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    sqlc.narg(recorded_by_user_id),
    sqlc.narg(recorded_by_identity_id)
)
RETURNING *;

-- name: ListMooringTackleRevisions :many
SELECT r.id, r.tenant_id, r.tackle_item_id, r.version,
       r.anchor_type, r.anchor_weight, r.anchor_weight_unit,
       r.buoy_type, r.buoy_size, r.buoy_size_unit, r.buoy_color,
       r.bottom_chain_size, r.bottom_chain_size_unit,
       r.bottom_chain_length, r.bottom_chain_length_unit,
       r.top_chain_size, r.top_chain_size_unit,
       r.top_chain_length, r.top_chain_length_unit,
       r.pennant_material, r.pennant_size, r.pennant_size_unit,
       r.pennant_length, r.pennant_length_unit,
       r.swivel_size, r.swivel_size_unit, r.swivel_spec,
       r.report_document_id, r.notes, r.source_kind, r.source_ref,
       r.effective_at, r.recorded_at,
       r.recorded_by_user_id, r.recorded_by_identity_id, r.created_at,
       d.original_filename AS report_document_filename,
       d.content_type AS report_document_content_type,
       d.removed_at AS report_document_removed_at,
       d.identity_id AS report_document_identity_id,
       d.tenant_id AS report_document_tenant_id,
       COALESCE(NULLIF(ri.display_name, ''), ri.phone, '')::text AS recorded_by_name,
       COALESCE(rie.email, '')::text AS recorded_by_email
FROM mooring_tackle_revisions r
LEFT JOIN documents d ON d.id = r.report_document_id
LEFT JOIN identities ri ON ri.id = r.recorded_by_identity_id
LEFT JOIN identity_emails rie ON rie.identity_id = ri.id AND rie.is_primary
WHERE r.tackle_item_id = sqlc.arg(tackle_item_id)
ORDER BY r.version DESC, r.recorded_at DESC, r.id DESC;

-- name: CreateMooringTacklePlacement :one
INSERT INTO mooring_tackle_placements (
    tenant_id,
    tackle_item_id,
    mooring_id,
    started_at,
    ended_at,
    recorded_at,
    ended_recorded_at,
    source_kind,
    source_ref,
    end_reason,
    report_document_id,
    notes,
    recorded_by_user_id,
    recorded_by_identity_id,
    ended_by_user_id,
    ended_by_identity_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(tackle_item_id),
    sqlc.arg(mooring_id),
    sqlc.narg(started_at),
    sqlc.narg(ended_at),
    COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    sqlc.narg(ended_recorded_at),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(end_reason),
    sqlc.narg(report_document_id),
    sqlc.arg(notes),
    sqlc.narg(recorded_by_user_id),
    sqlc.narg(recorded_by_identity_id),
    sqlc.narg(ended_by_user_id),
    sqlc.narg(ended_by_identity_id)
)
RETURNING *;

-- name: GetActivePlacementByMooring :one
SELECT *
FROM mooring_tackle_placements
WHERE mooring_id = sqlc.arg(mooring_id)
  AND ended_recorded_at IS NULL;

-- name: GetActivePlacementByTackleItem :one
SELECT *
FROM mooring_tackle_placements
WHERE tackle_item_id = sqlc.arg(tackle_item_id)
  AND ended_recorded_at IS NULL;

-- name: CloseActivePlacementByTackleItem :execrows
UPDATE mooring_tackle_placements
SET ended_at             = sqlc.narg(ended_at),
    ended_recorded_at    = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    end_reason           = sqlc.narg(end_reason),
    report_document_id   = COALESCE(sqlc.narg(report_document_id), report_document_id),
    ended_by_user_id     = sqlc.narg(ended_by_user_id),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    notes                = CASE
        WHEN sqlc.arg(notes)::text <> '' THEN sqlc.arg(notes)
        ELSE notes
    END,
    updated_at           = now()
WHERE tackle_item_id = sqlc.arg(tackle_item_id)
  AND ended_recorded_at IS NULL;

-- name: ListPlacementsByMooring :many
SELECT p.id, p.tenant_id, p.tackle_item_id, p.mooring_id,
       p.started_at, p.ended_at, p.recorded_at, p.ended_recorded_at,
       p.source_kind, p.source_ref, p.end_reason,
       p.report_document_id, p.notes,
       p.recorded_by_user_id, p.recorded_by_identity_id,
       p.ended_by_user_id, p.ended_by_identity_id,
       p.created_at, p.updated_at,
       m.label AS mooring_label,
       d.original_filename AS report_document_filename,
       d.content_type AS report_document_content_type,
       d.removed_at AS report_document_removed_at,
       d.identity_id AS report_document_identity_id,
       d.tenant_id AS report_document_tenant_id
FROM mooring_tackle_placements p
JOIN moorings m ON m.tenant_id = p.tenant_id AND m.id = p.mooring_id
LEFT JOIN documents d ON d.id = p.report_document_id
WHERE p.mooring_id = sqlc.arg(mooring_id)
ORDER BY p.ended_recorded_at IS NULL DESC,
         COALESCE(p.started_at, p.recorded_at) DESC,
         p.recorded_at DESC,
         p.id DESC;

-- name: ListPlacementsByTackleItem :many
SELECT p.id, p.tenant_id, p.tackle_item_id, p.mooring_id,
       p.started_at, p.ended_at, p.recorded_at, p.ended_recorded_at,
       p.source_kind, p.source_ref, p.end_reason,
       p.report_document_id, p.notes,
       p.recorded_by_user_id, p.recorded_by_identity_id,
       p.ended_by_user_id, p.ended_by_identity_id,
       p.created_at, p.updated_at,
       m.label AS mooring_label,
       d.original_filename AS report_document_filename,
       d.content_type AS report_document_content_type,
       d.removed_at AS report_document_removed_at,
       d.identity_id AS report_document_identity_id,
       d.tenant_id AS report_document_tenant_id
FROM mooring_tackle_placements p
JOIN moorings m ON m.tenant_id = p.tenant_id AND m.id = p.mooring_id
LEFT JOIN documents d ON d.id = p.report_document_id
WHERE p.tackle_item_id = sqlc.arg(tackle_item_id)
ORDER BY p.ended_recorded_at IS NULL DESC,
         COALESCE(p.started_at, p.recorded_at) DESC,
         p.recorded_at DESC,
         p.id DESC;

-- name: CreateMooringTackleOwnership :one
INSERT INTO mooring_tackle_ownerships (
    tenant_id,
    tackle_item_id,
    owner_kind,
    owner_user_id,
    owner_organization_record_id,
    started_at,
    ended_at,
    recorded_at,
    ended_recorded_at,
    source_kind,
    source_ref,
    end_reason,
    report_document_id,
    notes,
    recorded_by_user_id,
    recorded_by_identity_id,
    ended_by_user_id,
    ended_by_identity_id
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(tackle_item_id),
    sqlc.arg(owner_kind),
    sqlc.narg(owner_user_id),
    sqlc.narg(owner_organization_record_id),
    sqlc.narg(started_at),
    sqlc.narg(ended_at),
    COALESCE(sqlc.narg(recorded_at)::timestamptz, now()),
    sqlc.narg(ended_recorded_at),
    sqlc.arg(source_kind),
    sqlc.narg(source_ref),
    sqlc.narg(end_reason),
    sqlc.narg(report_document_id),
    sqlc.arg(notes),
    sqlc.narg(recorded_by_user_id),
    sqlc.narg(recorded_by_identity_id),
    sqlc.narg(ended_by_user_id),
    sqlc.narg(ended_by_identity_id)
)
RETURNING *;

-- name: GetActiveOwnershipByTackleItem :one
SELECT *
FROM mooring_tackle_ownerships
WHERE tackle_item_id = sqlc.arg(tackle_item_id)
  AND ended_recorded_at IS NULL;

-- name: CloseActiveOwnershipByTackleItem :execrows
UPDATE mooring_tackle_ownerships
SET ended_at             = sqlc.narg(ended_at),
    ended_recorded_at    = COALESCE(sqlc.narg(ended_recorded_at)::timestamptz, now()),
    end_reason           = sqlc.narg(end_reason),
    report_document_id   = COALESCE(sqlc.narg(report_document_id), report_document_id),
    ended_by_user_id     = sqlc.narg(ended_by_user_id),
    ended_by_identity_id = sqlc.narg(ended_by_identity_id),
    notes                = CASE
        WHEN sqlc.arg(notes)::text <> '' THEN sqlc.arg(notes)
        ELSE notes
    END,
    updated_at           = now()
WHERE tackle_item_id = sqlc.arg(tackle_item_id)
  AND ended_recorded_at IS NULL;

-- name: ListOwnershipsByTackleItem :many
SELECT o.id, o.tenant_id, o.tackle_item_id, o.owner_kind,
       o.owner_user_id, o.owner_organization_record_id,
       o.started_at, o.ended_at, o.recorded_at, o.ended_recorded_at,
       o.source_kind, o.source_ref, o.end_reason,
       o.report_document_id, o.notes,
       o.recorded_by_user_id, o.recorded_by_identity_id,
       o.ended_by_user_id, o.ended_by_identity_id,
       o.created_at, o.updated_at,
       COALESCE(NULLIF(oi.display_name, ''), oi.phone, '')::text AS owner_person_name,
       COALESCE(oie.email, '')::text AS owner_person_email,
       ou.identity_id AS owner_person_identity_id,
       COALESCE(otr.local_display_name, org.legal_name, '')::text AS owner_organization_name,
       org.id AS owner_organization_id,
       d.original_filename AS report_document_filename,
       d.content_type AS report_document_content_type,
       d.removed_at AS report_document_removed_at,
       d.identity_id AS report_document_identity_id,
       d.tenant_id AS report_document_tenant_id
FROM mooring_tackle_ownerships o
LEFT JOIN users ou ON ou.tenant_id = o.tenant_id AND ou.id = o.owner_user_id
LEFT JOIN identities oi ON oi.id = ou.identity_id
LEFT JOIN identity_emails oie ON oie.identity_id = oi.id AND oie.is_primary
LEFT JOIN organization_town_records otr ON otr.tenant_id = o.tenant_id AND otr.id = o.owner_organization_record_id
LEFT JOIN organizations org ON org.id = otr.organization_id
LEFT JOIN documents d ON d.id = o.report_document_id
WHERE o.tackle_item_id = sqlc.arg(tackle_item_id)
ORDER BY o.ended_recorded_at IS NULL DESC,
         COALESCE(o.started_at, o.recorded_at) DESC,
         o.recorded_at DESC,
         o.id DESC;

-- name: LockMooringsForUpdateByIDs :many
SELECT id, label, owner_user_id, removed_at
FROM moorings
WHERE id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY id ASC
FOR UPDATE;

-- name: GetTenantUserIdentityForTackle :one
SELECT u.id, u.identity_id, u.status,
       COALESCE(NULLIF(i.display_name, ''), i.phone, '')::text AS display_name
FROM users u
JOIN identities i ON i.id = u.identity_id
WHERE u.id = sqlc.arg(id);

-- name: GetTenantOrgRecordForTackle :one
SELECT otr.id, otr.organization_id, otr.status,
       COALESCE(otr.local_display_name, o.legal_name)::text AS display_name
FROM organization_town_records otr
JOIN organizations o ON o.id = otr.organization_id
WHERE otr.id = sqlc.arg(id);

-- name: GetTackleIdempotencyKey :one
SELECT *
FROM mooring_tackle_idempotency_keys
WHERE idempotency_key = sqlc.arg(idempotency_key)
FOR UPDATE;

-- name: InsertTackleIdempotencyKey :one
INSERT INTO mooring_tackle_idempotency_keys (
    tenant_id,
    operation,
    idempotency_key,
    request_hash,
    tackle_item_id,
    mooring_id,
    result_version
)
VALUES (
    sqlc.arg(tenant_id),
    sqlc.arg(operation),
    sqlc.arg(idempotency_key),
    sqlc.arg(request_hash),
    sqlc.arg(tackle_item_id),
    sqlc.narg(mooring_id),
    sqlc.arg(result_version)
)
RETURNING *;
