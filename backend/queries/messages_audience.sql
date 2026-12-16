-- Selected-record audience resolution across all seven admin directories (#179).
-- Every query runs inside WithTenantTx so forced RLS scopes tenant tables to the path tenant.
-- Global tables (vessels, identities, identity_emails) are always joined through RLS-scoped
-- town records or tenant_vessel_usage UNION permit_vessels.

-- name: ResolveUsersByIDs :many
-- Resolves town users by ID inside WithTenantTx, returning active and unclaimed flags so the
-- messaging service can separate blocked accounts, unclaimed email-only contacts, and missing
-- contacts.
SELECT
  u.id,
  COALESCE(ie.email, '')::text AS email,
  u.role,
  COALESCE(i.display_name, '')::text AS name,
  COALESCE(i.phone, i.profile_values->>'phone', '')::text AS phone,
  (u.status = 'active' AND i.status = 'active')::bool AS active,
  (i.password_hash IS NULL OR i.password_hash = '')::bool AS unclaimed
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id = ANY(sqlc.arg(user_ids)::uuid[]);

-- name: ResolveSelectedPermitTargets :many
-- Matches selected Permits directory IDs against both permits.id and permit_applications.id.
-- For an application row, uses the latest granted permit holder when present, else the applicant.
SELECT
  pm.id AS target_id,
  pm.holder_user_id AS holder_user_id
FROM permits pm
WHERE pm.id = ANY(sqlc.arg(selected_ids)::uuid[])
UNION ALL
SELECT
  a.id AS target_id,
  COALESCE(lp.holder_user_id, a.user_id) AS holder_user_id
FROM permit_applications a
LEFT JOIN LATERAL (
  SELECT p.holder_user_id
  FROM permits p
  WHERE p.application_id = a.id
  ORDER BY p.created_at DESC, p.id DESC
  LIMIT 1
) lp ON true
WHERE a.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ResolveSelectedWaitlistTargets :many
-- Matches selected Waitlists directory IDs against permit_applications.id.
-- Only waitlisted and offered applications are eligible; other in-tenant statuses are blocked.
SELECT
  a.id AS target_id,
  a.user_id AS holder_user_id,
  (a.status IN ('waitlisted', 'offered'))::bool AS eligible
FROM permit_applications a
WHERE a.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ResolveSelectedInventoryNodes :many
-- Matches selected Inventory directory IDs against inventory_nodes.id.
-- Only non-removed units are eligible; removed nodes and groups are blocked.
SELECT
  n.id AS node_id,
  (n.kind = 'unit' AND n.removed_at IS NULL)::bool AS eligible
FROM inventory_nodes n
WHERE n.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ListActivePermitHoldersForInventoryUnits :many
-- Returns every active permit holder assigned to each eligible inventory unit.
-- Supports shared units with multiple active permits.
SELECT DISTINCT
  p.inventory_unit_id AS unit_id,
  p.holder_user_id
FROM permits p
WHERE p.inventory_unit_id = ANY(sqlc.arg(unit_ids)::uuid[])
  AND p.inventory_unit_id IS NOT NULL
  AND p.status = 'active';

-- name: ResolveSelectedVessels :many
-- Matches selected Vessels directory IDs strictly through tenant_vessel_usage UNION
-- permit_vessels inside WithTenantTx so foreign-town vessels are never disclosed.
WITH usage_vessels AS (
  SELECT vessel_id FROM tenant_vessel_usage
  UNION
  SELECT pv.vessel_id FROM permit_vessels pv
)
SELECT
  v.id AS vessel_id,
  (v.removed_at IS NOT NULL)::bool AS removed,
  (v.identity_id IS NOT NULL)::bool AS has_owner_identity,
  u.id AS owner_user_id
FROM vessels v
JOIN usage_vessels uv ON uv.vessel_id = v.id
LEFT JOIN users u ON u.identity_id = v.identity_id
WHERE v.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ResolveSelectedMoorings :many
-- Matches selected Moorings directory IDs inside WithTenantTx.
SELECT
  m.id AS mooring_id,
  (m.removed_at IS NOT NULL OR m.status = 'removed' OR m.physical_state = 'removed')::bool AS removed
FROM moorings m
WHERE m.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ListCurrentMooringHolders :many
-- Resolves current holders for non-removed moorings from active mooring tenures, active permits,
-- and legacy owner_user_id (only when status is assigned and no tenure or permit history exists).
SELECT DISTINCT x.mooring_id, x.holder_user_id
FROM (
  SELECT mth.mooring_id, mth.holder_user_id
  FROM mooring_tenure_history mth
  WHERE mth.mooring_id = ANY(sqlc.arg(mooring_ids)::uuid[])
    AND mth.ended_recorded_at IS NULL
  UNION
  SELECT p.mooring_id, p.holder_user_id
  FROM permits p
  WHERE p.mooring_id = ANY(sqlc.arg(mooring_ids)::uuid[])
    AND p.status = 'active'
    AND p.mooring_id IS NOT NULL
  UNION
  SELECT m.id AS mooring_id, m.owner_user_id AS holder_user_id
  FROM moorings m
  WHERE m.id = ANY(sqlc.arg(mooring_ids)::uuid[])
    AND m.removed_at IS NULL
    AND m.status = 'assigned'
    AND m.physical_state <> 'removed'
    AND m.owner_user_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.mooring_id = m.id)
    AND NOT EXISTS (SELECT 1 FROM permits p WHERE p.mooring_id = m.id)
) x;

-- name: ResolveSelectedAreas :many
-- Matches selected Areas directory IDs against mooring_fields and restricted_areas.
SELECT
  mf.id AS area_id,
  'mooring_field'::text AS area_kind,
  (mf.removed_at IS NOT NULL)::bool AS archived,
  (mf.geom IS NOT NULL AND NOT ST_IsEmpty(mf.geom))::bool AS has_geometry
FROM mooring_fields mf
WHERE mf.id = ANY(sqlc.arg(selected_ids)::uuid[])
UNION ALL
SELECT
  ra.id AS area_id,
  'restricted_area'::text AS area_kind,
  (ra.removed_at IS NOT NULL)::bool AS archived,
  (ra.geom IS NOT NULL AND NOT ST_IsEmpty(ra.geom))::bool AS has_geometry
FROM restricted_areas ra
WHERE ra.id = ANY(sqlc.arg(selected_ids)::uuid[]);

-- name: ListAreaSpatialTargets :many
-- Uses PostGIS inside WithTenantTx to resolve active holders, non-removed moorings, and active
-- linked vessels inside the given active mooring_fields and restricted_areas across four paths:
--   1. Non-removed moorings inside the area (ST_Covers)
--   2. Non-removed inventory units (own geom or nearest shares_location ancestor, ST_Intersects)
--   3. Active permit_types with spatial_mode = 'area' (ST_Intersects)
--   4. Active permits with mooring_id IS NULL whose application point is covered (ST_Covers)
WITH selected_areas AS (
  SELECT mf.id AS area_id, ST_MakeValid(mf.geom) AS geom
  FROM mooring_fields mf
  WHERE mf.id = ANY(sqlc.arg(area_ids)::uuid[])
    AND mf.removed_at IS NULL
    AND mf.geom IS NOT NULL
    AND NOT ST_IsEmpty(mf.geom)
  UNION ALL
  SELECT ra.id AS area_id, ST_MakeValid(ra.geom) AS geom
  FROM restricted_areas ra
  WHERE ra.id = ANY(sqlc.arg(area_ids)::uuid[])
    AND ra.removed_at IS NULL
    AND ra.geom IS NOT NULL
    AND NOT ST_IsEmpty(ra.geom)
),
usage_vessels AS (
  SELECT vessel_id FROM tenant_vessel_usage
  UNION
  SELECT pv.vessel_id FROM permit_vessels pv
),
matched_moorings AS (
  SELECT sa.area_id, m.id AS mooring_id
  FROM selected_areas sa
  JOIN moorings m
    ON m.removed_at IS NULL
   AND m.status <> 'removed'
   AND m.physical_state <> 'removed'
   AND m.geom IS NOT NULL
   AND NOT ST_IsEmpty(m.geom)
   AND ST_Covers(sa.geom, m.geom)
),
inventory_unit_geoms AS (
  SELECT
    u.id AS unit_id,
    COALESCE(
      CASE WHEN u.geom IS NOT NULL AND NOT ST_IsEmpty(u.geom) THEN u.geom ELSE NULL END,
      inh.geom
    ) AS eff_geom
  FROM inventory_nodes u
  LEFT JOIN LATERAL (
    SELECT a.geom
    FROM unnest(u.path) WITH ORDINALITY AS ord(aid, pos)
    JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
    WHERE ord.aid <> u.id
      AND a.shares_location
      AND a.geom IS NOT NULL
      AND NOT ST_IsEmpty(a.geom)
    ORDER BY ord.pos DESC
    LIMIT 1
  ) inh ON (u.geom IS NULL OR ST_IsEmpty(u.geom))
  WHERE u.kind = 'unit'
    AND u.removed_at IS NULL
),
matched_inventory_permits AS (
  SELECT sa.area_id, p.id AS permit_id, p.holder_user_id, p.application_id
  FROM selected_areas sa
  JOIN inventory_unit_geoms iug
    ON iug.eff_geom IS NOT NULL
   AND ST_Intersects(sa.geom, ST_MakeValid(iug.eff_geom))
  JOIN permits p
    ON p.inventory_unit_id = iug.unit_id
   AND p.status = 'active'
),
matched_area_type_permits AS (
  SELECT sa.area_id, p.id AS permit_id, p.holder_user_id, p.application_id
  FROM selected_areas sa
  JOIN permit_types pt
    ON pt.removed_at IS NULL
   AND pt.spatial_mode = 'area'
   AND pt.area_geom IS NOT NULL
   AND NOT ST_IsEmpty(pt.area_geom)
   AND ST_Intersects(sa.geom, ST_MakeValid(pt.area_geom))
  JOIN permits p
    ON p.permit_type_id = pt.id
   AND p.status = 'active'
),
matched_point_permits AS (
  SELECT sa.area_id, p.id AS permit_id, p.holder_user_id, p.application_id
  FROM selected_areas sa
  JOIN permit_applications pa
    ON COALESCE(pa.proposed_point, pa.requested_point) IS NOT NULL
   AND NOT ST_IsEmpty(COALESCE(pa.proposed_point, pa.requested_point))
   AND ST_Covers(sa.geom, COALESCE(pa.proposed_point, pa.requested_point))
  JOIN permits p
    ON p.application_id = pa.id
   AND p.status = 'active'
   AND p.mooring_id IS NULL
),
matched_mooring_permits AS (
  SELECT mm.area_id, p.id AS permit_id, p.holder_user_id, p.application_id
  FROM matched_moorings mm
  JOIN permits p
    ON p.mooring_id = mm.mooring_id
   AND p.status = 'active'
),
all_matched_permits AS (
  SELECT area_id, permit_id, holder_user_id, application_id FROM matched_mooring_permits
  UNION
  SELECT area_id, permit_id, holder_user_id, application_id FROM matched_inventory_permits
  UNION
  SELECT area_id, permit_id, holder_user_id, application_id FROM matched_area_type_permits
  UNION
  SELECT area_id, permit_id, holder_user_id, application_id FROM matched_point_permits
),
matched_vessels AS (
  SELECT mm.area_id, mth.vessel_id
  FROM matched_moorings mm
  JOIN mooring_tenure_history mth
    ON mth.mooring_id = mm.mooring_id
   AND mth.ended_recorded_at IS NULL
   AND mth.vessel_id IS NOT NULL
  UNION
  SELECT amp.area_id, pa.vessel_id
  FROM all_matched_permits amp
  JOIN permit_applications pa
    ON pa.id = amp.application_id
   AND pa.vessel_id IS NOT NULL
  UNION
  SELECT amp.area_id, pv.vessel_id
  FROM all_matched_permits amp
  JOIN permit_vessels pv
    ON pv.permit_id = amp.permit_id
   AND pv.status = 'approved'
   AND pv.removed_at IS NULL
)
SELECT
  mm.area_id,
  'mooring'::text AS target_kind,
  '00000000-0000-0000-0000-000000000000'::uuid AS user_id,
  mm.mooring_id AS mooring_id,
  '00000000-0000-0000-0000-000000000000'::uuid AS vessel_id,
  false::bool AS has_owner_identity
FROM matched_moorings mm
UNION ALL
SELECT
  h.area_id,
  'holder'::text AS target_kind,
  h.user_id AS user_id,
  '00000000-0000-0000-0000-000000000000'::uuid AS mooring_id,
  '00000000-0000-0000-0000-000000000000'::uuid AS vessel_id,
  false::bool AS has_owner_identity
FROM (
  SELECT mm.area_id, mth.holder_user_id AS user_id
  FROM matched_moorings mm
  JOIN mooring_tenure_history mth
    ON mth.mooring_id = mm.mooring_id
   AND mth.ended_recorded_at IS NULL
  UNION
  SELECT mm.area_id, m.owner_user_id AS user_id
  FROM matched_moorings mm
  JOIN moorings m ON m.id = mm.mooring_id
  WHERE m.status = 'assigned'
    AND m.owner_user_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.mooring_id = m.id)
    AND NOT EXISTS (SELECT 1 FROM permits p WHERE p.mooring_id = m.id)
  UNION
  SELECT amp.area_id, amp.holder_user_id AS user_id
  FROM all_matched_permits amp
) h
UNION ALL
SELECT
  mv.area_id,
  'vessel'::text AS target_kind,
  COALESCE(u.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS user_id,
  '00000000-0000-0000-0000-000000000000'::uuid AS mooring_id,
  v.id AS vessel_id,
  (v.identity_id IS NOT NULL)::bool AS has_owner_identity
FROM matched_vessels mv
JOIN usage_vessels uv ON uv.vessel_id = mv.vessel_id
JOIN vessels v ON v.id = mv.vessel_id AND v.removed_at IS NULL
LEFT JOIN users u ON u.identity_id = v.identity_id;
