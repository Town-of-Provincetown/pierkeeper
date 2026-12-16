-- Inventory Records CSV export query (#234).
-- Runs inside WithTenantTx so forced RLS scopes every table to the tenant.

-- name: ExportInventoryRecords :many
WITH raw_units AS (
  SELECT
    u.id,
    u.tenant_id,
    u.root_id,
    u.path,
    u.name,
    u.code,
    COALESCE(NULLIF(btrim(u.code), ''), u.name)::text AS unit_title,
    COALESCE((
      SELECT string_agg(COALESCE(NULLIF(btrim(a.code), ''), a.name), ' › ' ORDER BY ord.pos)
      FROM unnest(u.path) WITH ORDINALITY AS ord(aid, pos)
      JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
      WHERE ord.aid <> u.root_id
        AND ord.aid <> u.id
    ), '')::text AS path_label,
    u.active,
    EXISTS (
      SELECT 1
      FROM inventory_nodes a
      WHERE a.id = ANY(u.path)
        AND a.id <> u.id
        AND (NOT a.active OR a.removed_at IS NOT NULL)
    )::boolean AS ancestor_retired,
    u.capacity,
    (u.capacity IS NULL)::boolean AS unlimited,
    (u.capacity IS NULL OR u.capacity > 1)::boolean AS is_shared,
    COALESCE(u.capacity, 0)::int AS unit_capacity,
    (SELECT count(*)::int FROM permits h WHERE h.tenant_id = u.tenant_id AND h.inventory_unit_id = u.id AND h.status = 'active') AS held_count,
    COALESCE(u.traits, '{}'::jsonb)::jsonb AS traits,
    COALESCE((
      SELECT array_agg(DISTINCT pt.id)
      FROM permit_type_inventory pti
      JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
      WHERE pti.node_id = ANY(u.path)
    ), '{}'::uuid[])::uuid[] AS permit_type_ids,
    COALESCE((
      SELECT string_agg(s.name, ', ' ORDER BY s.name ASC, s.id ASC)
      FROM (
        SELECT DISTINCT pt.id, pt.name
        FROM permit_type_inventory pti
        JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
        WHERE pti.node_id = ANY(u.path)
      ) s
    ), '')::text AS permit_types_text
  FROM inventory_nodes u
  WHERE u.root_id = sqlc.arg(root_id)::uuid
    AND u.kind = 'unit'
    AND u.removed_at IS NULL
),
enriched AS (
  SELECT
    ru.id,
    ru.tenant_id,
    ru.path,
    ru.name,
    ru.code,
    ru.unit_title,
    ru.path_label,
    (ru.active AND ru.ancestor_retired)::boolean AS retired_by_ancestor,
    CASE
      WHEN NOT (ru.active AND NOT ru.ancestor_retired) THEN 'retired'
      WHEN ru.unlimited THEN 'open'
      WHEN ru.held_count < COALESCE(ru.capacity, 0) THEN 'open'
      ELSE 'taken'
    END::text AS derived_status,
    ru.unit_capacity,
    ru.unlimited,
    ru.is_shared,
    ru.held_count,
    ru.traits,
    ru.permit_type_ids,
    ru.permit_types_text,
    ap.permit_id,
    COALESCE(ap.permit_number, '')::text AS permit_number,
    hu.id AS holder_user_id,
    CASE WHEN ap.permit_id IS NOT NULL THEN COALESCE(NULLIF(hi.display_name, ''), NULLIF(hi.phone, ''), COALESCE(ie.email, ''), '') ELSE '' END::text AS holder_name,
    CASE WHEN ap.permit_id IS NOT NULL THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
    ap.period_start,
    ap.period_end,
    v.id AS vessel_id,
    COALESCE(v.name, '')::text AS vessel_name,
    v.length_ft AS vessel_length_ft
  FROM raw_units ru
  LEFT JOIN LATERAL (
    SELECT
      p.id AS permit_id,
      p.permit_number,
      p.holder_user_id,
      p.application_id,
      p.period_start,
      p.period_end
    FROM permits p
    WHERE p.tenant_id = ru.tenant_id
      AND p.inventory_unit_id = ru.id
      AND p.status = 'active'
    ORDER BY p.created_at ASC, p.id ASC
    LIMIT 1
  ) ap ON true
  LEFT JOIN users hu ON hu.tenant_id = ru.tenant_id AND hu.id = ap.holder_user_id
  LEFT JOIN identities hi ON hi.id = hu.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = hi.id AND ie.is_primary
  LEFT JOIN permit_applications pa
    ON pa.tenant_id = ru.tenant_id
   AND pa.id = ap.application_id
   AND ru.capacity = 1
  LEFT JOIN LATERAL (
    SELECT pv.vessel_id
    FROM permit_vessels pv
    WHERE pv.tenant_id = ru.tenant_id
      AND pv.permit_id = ap.permit_id
      AND pv.status = 'approved'
      AND pv.removed_at IS NULL
    ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
    LIMIT 1
  ) pvl ON ap.permit_id IS NOT NULL AND ru.capacity = 1
  LEFT JOIN vessels v
    ON ru.capacity = 1
   AND v.id = COALESCE(pvl.vessel_id, pa.vessel_id)
   AND v.removed_at IS NULL
   AND (
     EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = ru.tenant_id AND tvu.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_vessels pv2 WHERE pv2.tenant_id = ru.tenant_id AND pv2.vessel_id = v.id AND pv2.removed_at IS NULL)
     OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = ru.tenant_id AND pa2.vessel_id = v.id)
   )
),
selected_or_filtered AS (
  SELECT *
  FROM enriched e
  WHERE (
    sqlc.arg(has_selected_ids)::boolean
    AND e.id = ANY(sqlc.arg(selected_ids)::uuid[])
  )
  OR (
    NOT sqlc.arg(has_selected_ids)::boolean
    AND (
      sqlc.arg(q_pattern)::text = ''
      OR e.unit_title ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.code ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.path_label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR e.permit_types_text ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR EXISTS (
        SELECT 1
        FROM permits ps
        JOIN users psu ON psu.tenant_id = e.tenant_id AND psu.id = ps.holder_user_id
        JOIN identities psi ON psi.id = psu.identity_id
        LEFT JOIN identity_emails psie ON psie.identity_id = psi.id AND psie.is_primary
        WHERE ps.tenant_id = e.tenant_id
          AND ps.inventory_unit_id = e.id
          AND ps.status = 'active'
          AND (
            ps.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
            OR psi.display_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
            OR psi.phone ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
            OR COALESCE(psie.email, '') ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
          )
      )
    )
    AND (sqlc.narg(site_id)::uuid IS NULL OR sqlc.narg(site_id)::uuid = ANY(e.path))
    AND (sqlc.narg(permit_type_id)::uuid IS NULL OR sqlc.narg(permit_type_id)::uuid = ANY(e.permit_type_ids))
    AND (sqlc.arg(status_filter)::text = '' OR e.derived_status = sqlc.arg(status_filter)::text)
    AND (
      sqlc.arg(view_name)::text = 'all'
      OR (sqlc.arg(view_name)::text = 'open' AND e.derived_status = 'open')
      OR (sqlc.arg(view_name)::text = 'shared' AND e.is_shared)
      OR (sqlc.arg(view_name)::text = 'retired' AND e.derived_status = 'retired')
    )
  )
)
SELECT
  id,
  unit_title,
  path_label,
  retired_by_ancestor,
  derived_status,
  unit_capacity,
  unlimited,
  is_shared,
  held_count,
  traits,
  permit_types_text,
  (permit_id IS NOT NULL)::boolean AS has_permit_id,
  permit_number,
  (holder_user_id IS NOT NULL)::boolean AS has_holder_user_id,
  holder_name,
  holder_email,
  (period_start IS NOT NULL)::boolean AS has_period_start,
  COALESCE(period_start, '1970-01-01'::date)::date AS period_start,
  (period_end IS NOT NULL)::boolean AS has_period_end,
  COALESCE(period_end, '1970-01-01'::date)::date AS period_end,
  (vessel_id IS NOT NULL)::boolean AS has_vessel_id,
  vessel_name,
  (vessel_length_ft IS NOT NULL)::boolean AS has_vessel_length_ft,
  COALESCE(vessel_length_ft, 0)::float8 AS vessel_length_ft
FROM selected_or_filtered
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(unit_title, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(path_label, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'asc' THEN unit_title END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(unit_title, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(path_label, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'place' AND sqlc.arg(sort_dir)::text = 'desc' THEN unit_title END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(holder_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'asc' THEN NULLIF(holder_name, '') END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(holder_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'desc' THEN NULLIF(holder_name, '') END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'term' AND sqlc.arg(sort_dir)::text = 'asc' THEN period_end END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'term' AND sqlc.arg(sort_dir)::text = 'desc' THEN period_end END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text <> 'place' THEN LOWER(NULLIF(unit_title, '')) END ASC NULLS LAST,
  id ASC;
