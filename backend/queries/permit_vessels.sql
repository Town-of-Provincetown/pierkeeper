-- name: ListPermitVessels :many
SELECT pv.id, pv.permit_id, pv.vessel_id, pv.status, pv.is_primary,
       pv.requested_by_user_id, pv.requested_by_identity_id,
       pv.reviewed_by_user_id, pv.reviewed_by_identity_id,
       pv.review_note, pv.created_at, pv.reviewed_at, pv.removed_at,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type, v.length_ft AS vessel_loa_ft
FROM permit_vessels pv
JOIN vessels v ON v.id = pv.vessel_id
WHERE pv.permit_id = $1
ORDER BY pv.is_primary DESC, pv.created_at ASC;

-- name: GetPermitVessel :one
SELECT pv.id, pv.permit_id, pv.vessel_id, pv.status, pv.is_primary,
       pv.requested_by_user_id, pv.requested_by_identity_id,
       pv.reviewed_by_user_id, pv.reviewed_by_identity_id,
       pv.review_note, pv.created_at, pv.reviewed_at, pv.removed_at,
       v.name AS vessel_name, v.vessel_type_name AS vessel_type, v.length_ft AS vessel_loa_ft
FROM permit_vessels pv
JOIN vessels v ON v.id = pv.vessel_id
WHERE pv.id = $1 AND pv.permit_id = $2;

-- name: CreatePermitVessel :one
INSERT INTO permit_vessels (
  tenant_id, permit_id, vessel_id, status, is_primary,
  requested_by_user_id, requested_by_identity_id, reviewed_at
)
VALUES (
  $1, $2, $3, $4, $5, $6, $7,
  CASE WHEN $4 = 'approved' THEN now() ELSE NULL END
)
RETURNING id, permit_id, vessel_id, status, is_primary, review_note, created_at, reviewed_at;

-- name: ApprovePermitVessel :one
UPDATE permit_vessels
SET status = 'approved',
    reviewed_by_user_id = $3,
    reviewed_by_identity_id = $4,
    review_note = $5,
    reviewed_at = now()
WHERE id = $1 AND permit_id = $2 AND status = 'pending_approval'
RETURNING id, permit_id, vessel_id, status, is_primary, review_note, created_at, reviewed_at;

-- name: RejectPermitVessel :one
UPDATE permit_vessels
SET status = 'rejected',
    reviewed_by_user_id = $3,
    reviewed_by_identity_id = $4,
    review_note = $5,
    reviewed_at = now()
WHERE id = $1 AND permit_id = $2 AND status = 'pending_approval'
RETURNING id, permit_id, vessel_id, status, is_primary, review_note, created_at, reviewed_at;

-- name: RemovePermitVessel :one
UPDATE permit_vessels
SET status = 'removed',
    removed_at = now()
WHERE id = $1 AND permit_id = $2 AND status = 'approved'
RETURNING id, permit_id, vessel_id, status, is_primary, review_note, created_at, reviewed_at, removed_at;

-- name: GetPermitForVesselChange :one
SELECT pm.id, pm.tenant_id, pm.holder_user_id, pm.status, pm.mooring_id, pm.application_id,
       pt.name AS permit_type_name, pt.spatial_mode, pt.pricing_mode, pt.price_cents, pt.minimum_charge_cents,
       COALESCE(ST_AsGeoJSON(m.geom), '')::text AS mooring_geom_json
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN moorings m ON m.id = pm.mooring_id AND m.removed_at IS NULL
WHERE pm.id = $1;

-- name: GetPermitApprovedMaxVessel :one
SELECT COALESCE(MAX(v.length_ft), 0)::float8 AS max_loa_ft,
       COUNT(*)::int AS approved_count
FROM permit_vessels pv
JOIN vessels v ON v.id = pv.vessel_id
WHERE pv.permit_id = $1 AND pv.status = 'approved';

-- name: GetLargestApprovedPermitVessel :one
SELECT v.name, v.vessel_type_name AS vessel_type, v.length_ft
FROM permit_vessels pv
JOIN vessels v ON v.id = pv.vessel_id
WHERE pv.permit_id = $1 AND pv.status = 'approved'
ORDER BY v.length_ft DESC NULLS LAST, pv.is_primary DESC, pv.created_at ASC
LIMIT 1;

-- name: UpdateMooringForPermitVessels :exec
UPDATE moorings
SET reserved_radius_m = $2,
    vessel_loa_ft = $3,
    vessel_name = $4,
    vessel_type = $5
WHERE id = $1 AND removed_at IS NULL;
