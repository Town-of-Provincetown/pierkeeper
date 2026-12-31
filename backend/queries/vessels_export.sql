-- Vessels CSV export query (#237).
-- Mirrors ListVesselsDirectory without LIMIT or OFFSET.
-- Roots every row in current-town usage (tenant_vessel_usage UNION permit_vessels) inside WithTenantTx.
-- Global vessels without town usage never export, even when selectedIds contains their UUID.

-- name: ExportVesselsDirectory :many
WITH usage_vessels AS (
  SELECT vessel_id FROM tenant_vessel_usage
  UNION
  SELECT pv.vessel_id FROM permit_vessels pv
),
active_locations AS (
  SELECT DISTINCT av_map.vessel_id
  FROM permits pm
  JOIN (
    SELECT pm2.id AS permit_id, pa.vessel_id
    FROM permits pm2
    JOIN permit_applications pa ON pa.id = pm2.application_id
    WHERE pa.vessel_id IS NOT NULL
    UNION
    SELECT pv.permit_id, pv.vessel_id
    FROM permit_vessels pv
    WHERE pv.status = 'approved'
  ) av_map ON av_map.permit_id = pm.id
  WHERE pm.status = 'active'
    AND (
      (pm.mooring_id IS NOT NULL AND EXISTS (SELECT 1 FROM moorings m WHERE m.id = pm.mooring_id AND m.removed_at IS NULL))
      OR (pm.inventory_unit_id IS NOT NULL AND EXISTS (SELECT 1 FROM inventory_nodes n WHERE n.id = pm.inventory_unit_id AND n.removed_at IS NULL))
    )
),
base AS (
  SELECT
    v.id,
    v.identity_id,
    COALESCE(NULLIF(i.display_name, ''), NULLIF(ie.email, ''), NULLIF(i.phone, ''))::text AS owner_name,
    COALESCE(ie.email, '')::text AS owner_email,
    COALESCE(i.phone, '')::text AS owner_phone,
    v.vessel_type_id,
    COALESCE(NULLIF(vt.name, ''), v.vessel_type_name)::text AS type_name,
    v.name,
    v.length_ft,
    v.commercial,
    NULLIF(TRIM(COALESCE(v.field_values->>'registration_number', '')), '')::text AS registration_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'town_permit_number', '')), '')::text AS town_permit_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'hull_id', '')), '')::text AS hull_id,
    NULLIF(TRIM(COALESCE(v.field_values->>'documentation_number', '')), '')::text AS documentation_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'serial_number', '')), '')::text AS serial_number,
    CASE
      WHEN (v.field_values->>'draft_ft') ~ '^-?[0-9]+(\.[0-9]+)?$'
      THEN (v.field_values->>'draft_ft')::double precision
      ELSE NULL
    END AS draft_ft,
    NULLIF(TRIM(CONCAT_WS(' ', NULLIF(TRIM(COALESCE(v.field_values->>'make', '')), ''), NULLIF(TRIM(COALESCE(v.field_values->>'model', '')), ''))), '')::text AS make_model,
    COALESCE(vt.insurance_required = 'required' OR (vt.insurance_required = 'required_if_commercial' AND v.commercial), false) AS insurance_needed,
    CASE
      WHEN ip.id IS NOT NULL AND ip.expiry_date IS NOT NULL AND ip.expiry_date < CURRENT_DATE THEN 'expired'
      WHEN ip.id IS NOT NULL AND ip.expiry_date IS NOT NULL AND ip.expiry_date <= (CURRENT_DATE + INTERVAL '30 days')::date THEN 'expiring'
      WHEN ip.id IS NOT NULL THEN 'valid'
      WHEN COALESCE(vt.insurance_required = 'required' OR (vt.insurance_required = 'required_if_commercial' AND v.commercial), false) THEN 'missing'
      ELSE 'not_needed'
    END::text AS insurance_status,
    ip.expiry_date AS insurance_expiry_date,
    v.removed_at,
    (al.vessel_id IS NOT NULL) AS has_active_location
  FROM vessels v
  JOIN usage_vessels uv ON uv.vessel_id = v.id
  LEFT JOIN vessel_types vt ON vt.id = v.vessel_type_id
  LEFT JOIN identities i ON i.id = v.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN insurance_policies ip ON ip.id = v.insurance_policy_id AND ip.removed_at IS NULL
  LEFT JOIN active_locations al ON al.vessel_id = v.id
),
scoped AS (
  SELECT *
  FROM base b
  WHERE (
    sqlc.arg(has_selected_ids)::boolean
    AND b.id = ANY(sqlc.arg(selected_ids)::uuid[])
  )
  OR (
    NOT sqlc.arg(has_selected_ids)::boolean
    AND (
      sqlc.arg(q_pattern)::text = ''
      OR b.name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.registration_number, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.town_permit_number, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.hull_id, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.documentation_number, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.serial_number, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR COALESCE(b.owner_name, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR b.owner_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR b.owner_phone ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR b.type_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    )
    AND (sqlc.narg(vessel_type_id)::uuid IS NULL OR b.vessel_type_id = sqlc.narg(vessel_type_id)::uuid)
    AND (sqlc.arg(insurance_filter)::text = '' OR b.insurance_status = sqlc.arg(insurance_filter)::text)
    AND (
      sqlc.arg(location_filter)::text = ''
      OR (sqlc.arg(location_filter)::text = 'on_location' AND b.has_active_location)
      OR (sqlc.arg(location_filter)::text = 'not_on_location' AND NOT b.has_active_location)
    )
    AND (
      sqlc.arg(commercial_filter)::text = ''
      OR (sqlc.arg(commercial_filter)::text = 'true' AND b.commercial)
      OR (sqlc.arg(commercial_filter)::text = 'false' AND NOT b.commercial)
    )
    AND (
      sqlc.arg(view_name)::text = 'all'
      OR (sqlc.arg(view_name)::text = 'on_location' AND b.has_active_location)
      OR (sqlc.arg(view_name)::text = 'insurance_needed' AND b.removed_at IS NULL AND b.insurance_needed AND b.insurance_status IN ('missing', 'expired'))
      OR (sqlc.arg(view_name)::text = 'removed' AND b.removed_at IS NOT NULL)
    )
  )
)
SELECT
  id,
  identity_id,
  COALESCE(owner_name, '')::text AS owner_name,
  owner_email,
  type_name,
  name,
  length_ft,
  commercial,
  COALESCE(registration_number, '')::text AS registration_number,
  COALESCE(town_permit_number, '')::text AS town_permit_number,
  COALESCE(hull_id, '')::text AS hull_id,
  COALESCE(documentation_number, '')::text AS documentation_number,
  COALESCE(serial_number, '')::text AS serial_number,
  draft_ft,
  COALESCE(make_model, '')::text AS make_model,
  insurance_status,
  insurance_expiry_date,
  removed_at
FROM scoped
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(name) END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN name END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(name) END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN name END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'owner' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(owner_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'owner' AND sqlc.arg(sort_dir)::text = 'asc' THEN NULLIF(owner_name, '') END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'owner' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(owner_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'owner' AND sqlc.arg(sort_dir)::text = 'desc' THEN NULLIF(owner_name, '') END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'loa' AND sqlc.arg(sort_dir)::text = 'asc' THEN length_ft END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'loa' AND sqlc.arg(sort_dir)::text = 'desc' THEN length_ft END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'registration' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(registration_number, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'registration' AND sqlc.arg(sort_dir)::text = 'asc' THEN NULLIF(registration_number, '') END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'registration' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(registration_number, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'registration' AND sqlc.arg(sort_dir)::text = 'desc' THEN NULLIF(registration_number, '') END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'draft' AND sqlc.arg(sort_dir)::text = 'asc' THEN draft_ft END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'draft' AND sqlc.arg(sort_dir)::text = 'desc' THEN draft_ft END DESC NULLS LAST,
  id ASC;
