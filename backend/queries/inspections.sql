-- Mooring inspections, observed position checks, and mooring photos (#195, migration 0138).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the tenant.

-- ── Mooring inspections ───────────────────────────────────────────────────────

-- name: InsertMooringInspection :one
INSERT INTO mooring_inspections (
  tenant_id, mooring_id, inspected_at, inspector_name, result,
  notes, report_document_id, recorded_by_user_id, recorded_by_identity_id
)
VALUES (
  sqlc.arg(tenant_id), sqlc.arg(mooring_id), sqlc.arg(inspected_at),
  sqlc.arg(inspector_name), sqlc.arg(result), sqlc.arg(notes),
  sqlc.narg(report_document_id), sqlc.narg(recorded_by_user_id), sqlc.narg(recorded_by_identity_id)
)
RETURNING *;

-- name: GetMooringInspection :one
SELECT * FROM mooring_inspections WHERE id = $1;

-- name: GetMooringInspectionForUpdate :one
SELECT * FROM mooring_inspections WHERE id = $1 FOR UPDATE;

-- name: SupersedeMooringInspection :one
UPDATE mooring_inspections
SET superseded_at = sqlc.arg(superseded_at),
    superseded_by_id = sqlc.arg(superseded_by_id),
    updated_at = now()
WHERE id = sqlc.arg(id) AND superseded_at IS NULL
RETURNING *;

-- name: ListMooringInspections :many
SELECT * FROM mooring_inspections
WHERE mooring_id = sqlc.arg(mooring_id)
  AND (sqlc.arg(include_superseded)::boolean OR superseded_at IS NULL)
ORDER BY inspected_at DESC, created_at DESC, id DESC;

-- name: GetLatestActiveMooringInspection :one
SELECT * FROM mooring_inspections
WHERE mooring_id = $1 AND superseded_at IS NULL
ORDER BY inspected_at DESC, created_at DESC, id DESC
LIMIT 1;

-- ── Mooring position checks ───────────────────────────────────────────────────

-- name: InsertMooringPositionCheck :one
WITH pt AS (
  SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(observed_geom)), 4326) AS geom
),
dist AS (
  SELECT ST_Distance(pt.geom::geography, m.geom::geography)::float8 AS distance_m
  FROM moorings m, pt
  WHERE m.id = sqlc.arg(mooring_id)
)
INSERT INTO mooring_position_checks (
  tenant_id, mooring_id, inspection_id, observed_geom, accuracy_m,
  observed_at, source, distance_m, tolerance_m, off_position,
  recorded_by_user_id, recorded_by_identity_id, notes
)
SELECT
  sqlc.arg(tenant_id), sqlc.arg(mooring_id), sqlc.narg(inspection_id), pt.geom,
  sqlc.narg(accuracy_m), sqlc.arg(observed_at), sqlc.arg(source),
  dist.distance_m, sqlc.arg(tolerance_m), (dist.distance_m > sqlc.arg(tolerance_m)::float8),
  sqlc.narg(recorded_by_user_id), sqlc.narg(recorded_by_identity_id), sqlc.arg(notes)
FROM pt, dist
RETURNING id, tenant_id, mooring_id, inspection_id,
          ST_AsGeoJSON(observed_geom)::text AS observed_geom_json,
          accuracy_m, observed_at, source, distance_m, tolerance_m, off_position,
          adopted_at, adopted_by_user_id, adopted_by_identity_id,
          recorded_by_user_id, recorded_by_identity_id, notes, created_at;

-- name: GetMooringPositionCheck :one
SELECT id, tenant_id, mooring_id, inspection_id,
       ST_AsGeoJSON(observed_geom)::text AS observed_geom_json,
       accuracy_m, observed_at, source, distance_m, tolerance_m, off_position,
       adopted_at, adopted_by_user_id, adopted_by_identity_id,
       recorded_by_user_id, recorded_by_identity_id, notes, created_at
FROM mooring_position_checks
WHERE id = $1;

-- name: GetMooringPositionCheckForUpdate :one
SELECT id, tenant_id, mooring_id, inspection_id,
       ST_AsGeoJSON(observed_geom)::text AS observed_geom_json,
       accuracy_m, observed_at, source, distance_m, tolerance_m, off_position,
       adopted_at, adopted_by_user_id, adopted_by_identity_id,
       recorded_by_user_id, recorded_by_identity_id, notes, created_at
FROM mooring_position_checks
WHERE id = $1
FOR UPDATE;

-- name: AdoptMooringPositionCheck :one
UPDATE mooring_position_checks
SET adopted_at = sqlc.arg(adopted_at),
    adopted_by_user_id = sqlc.narg(adopted_by_user_id),
    adopted_by_identity_id = sqlc.narg(adopted_by_identity_id)
WHERE id = sqlc.arg(id) AND adopted_at IS NULL
RETURNING id, tenant_id, mooring_id, inspection_id,
          ST_AsGeoJSON(observed_geom)::text AS observed_geom_json,
          accuracy_m, observed_at, source, distance_m, tolerance_m, off_position,
          adopted_at, adopted_by_user_id, adopted_by_identity_id,
          recorded_by_user_id, recorded_by_identity_id, notes, created_at;

-- name: AdoptMooringGeomFromCheck :exec
UPDATE moorings m
SET geom = c.observed_geom
FROM mooring_position_checks c
WHERE m.id = c.mooring_id AND c.id = sqlc.arg(check_id) AND m.removed_at IS NULL;

-- name: ListMooringPositionChecks :many
SELECT id, tenant_id, mooring_id, inspection_id,
       ST_AsGeoJSON(observed_geom)::text AS observed_geom_json,
       accuracy_m, observed_at, source, distance_m, tolerance_m, off_position,
       adopted_at, adopted_by_user_id, adopted_by_identity_id,
       recorded_by_user_id, recorded_by_identity_id, notes, created_at
FROM mooring_position_checks
WHERE mooring_id = $1
ORDER BY observed_at DESC, created_at DESC, id DESC;

-- ── Mooring access & holder helpers ───────────────────────────────────────────

-- name: BulkInspectionSavepoint :exec
SAVEPOINT bulk_inspection_item;

-- name: BulkInspectionRollbackToSavepoint :exec
ROLLBACK TO SAVEPOINT bulk_inspection_item;

-- name: BulkInspectionReleaseSavepoint :exec
RELEASE SAVEPOINT bulk_inspection_item;

-- name: GetMooringAccessContext :one
SELECT m.id, m.label, m.status, m.physical_state, m.removed_at, m.owner_user_id, u.identity_id AS owner_identity_id,
       COALESCE(pm_act.holder_user_id::text, '')::text AS active_holder_user_id,
       COALESCE(pm_act.holder_identity_id::text, '')::text AS active_holder_identity_id,
       pm_act.vessel_draft_ft AS active_vessel_draft_ft
FROM moorings m
LEFT JOIN users u ON u.id = m.owner_user_id
LEFT JOIN LATERAL (
  SELECT pm.holder_user_id, hu.identity_id AS holder_identity_id, pa.vessel_draft_ft
  FROM permits pm
  JOIN users hu ON hu.id = pm.holder_user_id
  LEFT JOIN permit_applications pa ON pa.id = pm.application_id
  WHERE pm.mooring_id = m.id AND pm.status = 'active'
  ORDER BY pm.created_at DESC
  LIMIT 1
) pm_act ON true
WHERE m.id = $1;

-- name: LockMooringForUpdate :one
SELECT id FROM moorings WHERE id = $1 AND removed_at IS NULL FOR UPDATE;

-- name: GetActiveTenantUserIDByIdentity :one
SELECT id FROM users
WHERE identity_id = $1 AND status = 'active';

-- name: IsCurrentMooringHolder :one
SELECT EXISTS (
  SELECT 1 FROM permits pm
  WHERE pm.mooring_id = sqlc.arg(mooring_id)
    AND pm.status = 'active'
    AND pm.holder_user_id = sqlc.arg(holder_user_id)
)::boolean AS is_holder;

-- ── Mooring photos ────────────────────────────────────────────────────────────

-- name: InsertMooringPhoto :one
INSERT INTO mooring_photos (
  tenant_id, mooring_id, inspection_id, kind,
  uploader_identity_id, uploader_user_id,
  storage_key, thumb_storage_key, content_type,
  size_bytes, width, height, caption
)
VALUES (
  sqlc.arg(tenant_id), sqlc.arg(mooring_id), sqlc.narg(inspection_id), sqlc.arg(kind),
  sqlc.narg(uploader_identity_id), sqlc.narg(uploader_user_id),
  sqlc.arg(storage_key), sqlc.arg(thumb_storage_key), sqlc.arg(content_type),
  sqlc.arg(size_bytes), sqlc.arg(width), sqlc.arg(height), sqlc.arg(caption)
)
RETURNING *;

-- name: ListMooringPhotosForAdmin :many
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.uploader_identity_id, p.uploader_user_id,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_photos p
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE p.mooring_id = $1 AND p.removed_at IS NULL AND p.kind IN ('inspection', 'hardware')
ORDER BY p.created_at DESC, p.id DESC;

-- name: ListArchivedMooringPhotosForAdmin :many
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.uploader_identity_id, p.uploader_user_id,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at, p.removed_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_photos p
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE p.mooring_id = $1 AND p.removed_at IS NOT NULL AND p.kind IN ('inspection', 'hardware')
ORDER BY p.removed_at DESC, p.id DESC;

-- name: GetMooringPhotoForAdmin :one
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.uploader_identity_id, p.uploader_user_id,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_photos p
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE p.id = sqlc.arg(id) AND p.mooring_id = sqlc.arg(mooring_id) AND p.removed_at IS NULL;

-- name: GetArchivedMooringPhotoForAdmin :one
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.uploader_identity_id, p.uploader_user_id,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at, p.removed_at,
       COALESCE(NULLIF(ui.display_name, ''), ui_e.email, ui.phone, '')::text AS uploaded_by_name
FROM mooring_photos p
LEFT JOIN users u ON u.id = p.uploader_user_id
LEFT JOIN identities ui ON ui.id = COALESCE(p.uploader_identity_id, u.identity_id)
LEFT JOIN identity_emails ui_e ON ui_e.identity_id = ui.id AND ui_e.is_primary
WHERE p.id = sqlc.arg(id) AND p.mooring_id = sqlc.arg(mooring_id) AND p.removed_at IS NOT NULL;

-- name: ListMooringPhotosForCurrentHolder :many
-- Mooring inspection and hardware photos are always visible to the current permit holder
-- and strictly hidden from non-holders and other municipalities (WithTenantTx + forced RLS).
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at
FROM mooring_photos p
WHERE p.mooring_id = sqlc.arg(mooring_id)
  AND p.removed_at IS NULL
  AND p.kind IN ('inspection', 'hardware')
  AND EXISTS (
    SELECT 1 FROM permits pm
    WHERE pm.mooring_id = p.mooring_id
      AND pm.status = 'active'
      AND pm.holder_user_id = sqlc.arg(holder_user_id)
  )
ORDER BY p.created_at DESC, p.id DESC;

-- name: GetMooringPhotoForCurrentHolder :one
SELECT p.id, p.tenant_id, p.mooring_id, p.inspection_id, p.kind,
       p.storage_key, p.thumb_storage_key, p.content_type,
       p.size_bytes, p.width, p.height, p.caption, p.created_at
FROM mooring_photos p
WHERE p.id = sqlc.arg(id)
  AND p.mooring_id = sqlc.arg(mooring_id)
  AND p.removed_at IS NULL
  AND p.kind IN ('inspection', 'hardware')
  AND EXISTS (
    SELECT 1 FROM permits pm
    WHERE pm.mooring_id = p.mooring_id
      AND pm.status = 'active'
      AND pm.holder_user_id = sqlc.arg(holder_user_id)
  );

-- name: DeleteMooringPhoto :one
UPDATE mooring_photos
SET removed_at = now()
WHERE id = sqlc.arg(id) AND mooring_id = sqlc.arg(mooring_id) AND removed_at IS NULL
RETURNING storage_key, thumb_storage_key;

-- name: UpdateMooringPhotoCaption :one
UPDATE mooring_photos
SET caption = sqlc.arg(caption)
WHERE id = sqlc.arg(id) AND mooring_id = sqlc.arg(mooring_id) AND removed_at IS NULL
RETURNING *;

-- name: RestoreMooringPhoto :one
UPDATE mooring_photos
SET removed_at = NULL
WHERE id = sqlc.arg(id) AND mooring_id = sqlc.arg(mooring_id) AND removed_at IS NOT NULL
RETURNING *;
