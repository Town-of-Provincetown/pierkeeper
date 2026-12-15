-- Paged Inventory Records ("Places") directory queries (#183).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the tenant.

-- name: GetInventoryDirectoryRoot :one
SELECT id, name, slug, active
FROM inventory_nodes
WHERE id = sqlc.arg(root_id)::uuid
  AND parent_id IS NULL
  AND removed_at IS NULL;

-- name: ListInventoryDirectorySites :many
SELECT
  g.id,
  g.name,
  COALESCE((
    SELECT string_agg(COALESCE(NULLIF(btrim(a.code), ''), a.name), ' › ' ORDER BY ord.pos)
    FROM unnest(g.path) WITH ORDINALITY AS ord(aid, pos)
    JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
    WHERE ord.aid <> g.root_id
  ), g.name)::text AS label,
  (g.active AND NOT EXISTS (
    SELECT 1
    FROM inventory_nodes a
    WHERE a.id = ANY(g.path)
      AND (NOT a.active OR a.removed_at IS NOT NULL)
  ))::boolean AS active
FROM inventory_nodes g
WHERE g.root_id = sqlc.arg(root_id)::uuid
  AND g.parent_id IS NOT NULL
  AND g.kind = 'group'
  AND g.removed_at IS NULL
ORDER BY label ASC, g.position ASC, g.id ASC;

-- name: ListInventoryDirectoryPermitTypes :many
SELECT DISTINCT pt.id, pt.name, pt.slug
FROM permit_type_inventory pti
JOIN inventory_nodes n ON n.id = pti.node_id AND n.removed_at IS NULL
JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
WHERE n.root_id = sqlc.arg(root_id)::uuid
ORDER BY pt.name ASC, pt.id ASC;

-- name: CountInventoryRecordsViews :one
WITH raw_units AS (
  SELECT
    u.id,
    u.tenant_id,
    u.root_id,
    u.parent_id,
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
    (SELECT count(*)::int FROM permits h WHERE h.inventory_unit_id = u.id AND h.status = 'active') AS held_count,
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
    ru.is_shared,
    ru.permit_type_ids,
    ru.permit_types_text,
    (ru.active AND NOT ru.ancestor_retired)::boolean AS effective_active,
    CASE
      WHEN NOT (ru.active AND NOT ru.ancestor_retired) THEN 'retired'
      WHEN ru.unlimited THEN 'open'
      WHEN ru.held_count < COALESCE(ru.capacity, 0) THEN 'open'
      ELSE 'taken'
    END::text AS derived_status,
    COALESCE(ap.permit_number, '')::text AS permit_number,
    CASE WHEN ap.permit_id IS NOT NULL THEN COALESCE(NULLIF(hi.display_name, ''), NULLIF(hi.phone, ''), COALESCE(ie.email, ''), '') ELSE '' END::text AS holder_name,
    CASE WHEN ap.permit_id IS NOT NULL THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
    COALESCE(v.name, '')::text AS vessel_name
  FROM raw_units ru
  LEFT JOIN LATERAL (
    SELECT
      p.id AS permit_id,
      p.permit_number,
      p.holder_user_id,
      p.application_id
    FROM permits p
    WHERE p.inventory_unit_id = ru.id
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
filtered_scope AS (
  SELECT *
  FROM enriched e
  WHERE (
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
)
SELECT
  COUNT(*)::bigint AS all_count,
  COUNT(*) FILTER (WHERE derived_status = 'open')::bigint AS open_count,
  COUNT(*) FILTER (WHERE is_shared)::bigint AS shared_count,
  COUNT(*) FILTER (WHERE derived_status = 'retired')::bigint AS retired_count,
  COUNT(*) FILTER (
    WHERE sqlc.arg(view_name)::text = 'all'
       OR (sqlc.arg(view_name)::text = 'open' AND derived_status = 'open')
       OR (sqlc.arg(view_name)::text = 'shared' AND is_shared)
       OR (sqlc.arg(view_name)::text = 'retired' AND derived_status = 'retired')
  )::bigint AS filtered_total
FROM filtered_scope;

-- name: ListInventoryRecords :many
WITH raw_units AS (
  SELECT
    u.id,
    u.tenant_id,
    u.root_id,
    u.parent_id,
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
    CASE WHEN u.parent_id IS NOT NULL AND u.parent_id <> u.root_id THEN pg.id ELSE NULL END AS site_id,
    CASE WHEN u.parent_id IS NOT NULL AND u.parent_id <> u.root_id THEN COALESCE(pg.name, '') ELSE '' END::text AS site_name,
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
    (SELECT count(*)::int FROM permits h WHERE h.inventory_unit_id = u.id AND h.status = 'active') AS held_count,
    u.geom,
    COALESCE(u.traits, '{}'::jsonb)::jsonb AS traits,
    COALESCE((
      SELECT array_agg(DISTINCT pt.id)
      FROM permit_type_inventory pti
      JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
      WHERE pti.node_id = ANY(u.path)
    ), '{}'::uuid[])::uuid[] AS permit_type_ids,
    COALESCE((
      SELECT jsonb_agg(jsonb_build_object('id', s.id, 'name', s.name, 'slug', s.slug) ORDER BY s.name ASC, s.id ASC)
      FROM (
        SELECT DISTINCT pt.id, pt.name, pt.slug
        FROM permit_type_inventory pti
        JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
        WHERE pti.node_id = ANY(u.path)
      ) s
    ), '[]'::jsonb)::jsonb AS permit_types_json,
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
  LEFT JOIN inventory_nodes pg ON pg.id = u.parent_id AND pg.removed_at IS NULL
  WHERE u.root_id = sqlc.arg(root_id)::uuid
    AND u.kind = 'unit'
    AND u.removed_at IS NULL
),
enriched AS (
  SELECT
    ru.id,
    ru.tenant_id,
    ru.parent_id,
    ru.root_id,
    ru.path,
    ru.name,
    ru.code,
    ru.unit_title,
    ru.path_label,
    ru.site_id,
    ru.site_name,
    ru.active,
    (ru.active AND NOT ru.ancestor_retired)::boolean AS effective_active,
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
    CASE
      WHEN NOT (ru.active AND NOT ru.ancestor_retired) THEN 0
      WHEN ru.unlimited THEN 0
      ELSE GREATEST(COALESCE(ru.capacity, 0) - ru.held_count, 0)
    END::int AS available_count,
    CASE
      WHEN ru.geom IS NOT NULL THEN 'own'
      WHEN inh.lng IS NOT NULL THEN 'inherited'
      ELSE 'none'
    END::text AS gps_source,
    (ru.geom IS NULL AND inh.lng IS NULL)::boolean AS gps_missing,
    (ru.geom IS NOT NULL OR inh.lng IS NOT NULL)::boolean AS has_marker,
    CASE
      WHEN ru.geom IS NOT NULL THEN ST_X(ST_PointOnSurface(ST_MakeValid(ru.geom)))::float8
      ELSE COALESCE(inh.lng, 0)::float8
    END AS marker_lng,
    CASE
      WHEN ru.geom IS NOT NULL THEN ST_Y(ST_PointOnSurface(ST_MakeValid(ru.geom)))::float8
      ELSE COALESCE(inh.lat, 0)::float8
    END AS marker_lat,
    ru.traits,
    ru.permit_type_ids,
    ru.permit_types_json,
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
      ST_X(ST_PointOnSurface(ST_MakeValid(a.geom)))::float8 AS lng,
      ST_Y(ST_PointOnSurface(ST_MakeValid(a.geom)))::float8 AS lat
    FROM unnest(ru.path) WITH ORDINALITY AS ord(aid, pos)
    JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
    WHERE ord.aid <> ru.id
      AND a.shares_location
      AND a.geom IS NOT NULL
    ORDER BY ord.pos DESC
    LIMIT 1
  ) inh ON ru.geom IS NULL
  LEFT JOIN LATERAL (
    SELECT
      p.id AS permit_id,
      p.permit_number,
      p.holder_user_id,
      p.application_id,
      p.period_start,
      p.period_end
    FROM permits p
    WHERE p.inventory_unit_id = ru.id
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
filtered_scope AS (
  SELECT *
  FROM enriched e
  WHERE (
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
)
SELECT
  id,
  (parent_id IS NOT NULL)::boolean AS has_parent_id,
  COALESCE(parent_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS parent_id,
  root_id,
  name,
  code,
  unit_title,
  path_label,
  (site_id IS NOT NULL)::boolean AS has_site_id,
  COALESCE(site_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS site_id,
  site_name,
  active,
  effective_active,
  retired_by_ancestor,
  derived_status,
  unit_capacity,
  unlimited,
  is_shared,
  held_count,
  available_count,
  gps_source,
  gps_missing,
  has_marker,
  marker_lng,
  marker_lat,
  traits,
  permit_types_json,
  (permit_id IS NOT NULL)::boolean AS has_permit_id,
  COALESCE(permit_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
  permit_number,
  (holder_user_id IS NOT NULL)::boolean AS has_holder_user_id,
  COALESCE(holder_user_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS holder_user_id,
  holder_name,
  holder_email,
  (period_start IS NOT NULL)::boolean AS has_period_start,
  COALESCE(period_start, '1970-01-01'::date)::date AS period_start,
  (period_end IS NOT NULL)::boolean AS has_period_end,
  COALESCE(period_end, '1970-01-01'::date)::date AS period_end,
  (vessel_id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(vessel_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  vessel_name,
  (vessel_length_ft IS NOT NULL)::boolean AS has_vessel_length_ft,
  COALESCE(vessel_length_ft, 0)::float8 AS vessel_length_ft
FROM filtered_scope
WHERE sqlc.arg(view_name)::text = 'all'
   OR (sqlc.arg(view_name)::text = 'open' AND derived_status = 'open')
   OR (sqlc.arg(view_name)::text = 'shared' AND is_shared)
   OR (sqlc.arg(view_name)::text = 'retired' AND derived_status = 'retired')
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
  id ASC
LIMIT sqlc.arg(limit_rows) OFFSET sqlc.arg(offset_rows);

-- name: GetInventoryPlaceDetailNode :one
WITH target_unit AS (
  SELECT
    u.id,
    u.tenant_id,
    u.parent_id,
    u.root_id,
    u.path,
    u.kind,
    u.name,
    u.code,
    COALESCE(NULLIF(btrim(u.code), ''), u.name)::text AS unit_title,
    r.name AS root_name,
    r.slug AS root_slug,
    r.active AS root_active,
    u.active,
    u.capacity,
    (u.capacity IS NULL)::boolean AS unlimited,
    COALESCE(u.capacity, 0)::int AS unit_capacity,
    (SELECT count(*)::int FROM permits h WHERE h.inventory_unit_id = u.id AND h.status = 'active') AS held_count,
    u.geom,
    COALESCE(ST_AsGeoJSON(u.geom), '')::text AS geom_json,
    COALESCE(u.traits, '{}'::jsonb)::jsonb AS traits,
    COALESCE((
      SELECT string_agg(COALESCE(NULLIF(btrim(a.code), ''), a.name), ' › ' ORDER BY ord.pos)
      FROM unnest(u.path) WITH ORDINALITY AS ord(aid, pos)
      JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
    ), COALESCE(NULLIF(btrim(u.code), ''), u.name))::text AS full_path_label,
    COALESCE((
      SELECT jsonb_agg(
        jsonb_build_object(
          'id', a.id,
          'name', a.name,
          'code', a.code,
          'active', a.active,
          'sharesLocation', a.shares_location
        ) ORDER BY ord.pos ASC
      )
      FROM unnest(u.path) WITH ORDINALITY AS ord(aid, pos)
      JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
    ), '[]'::jsonb)::jsonb AS ancestors_json,
    (
      SELECT a.name
      FROM unnest(u.path) WITH ORDINALITY AS ord(aid, pos)
      JOIN inventory_nodes a ON a.id = ord.aid
      WHERE ord.aid <> u.id
        AND (NOT a.active OR a.removed_at IS NOT NULL)
      ORDER BY ord.pos DESC
      LIMIT 1
    ) AS retired_ancestor_name_raw,
    COALESCE((
      SELECT jsonb_agg(jsonb_build_object('id', s.id, 'name', s.name, 'slug', s.slug) ORDER BY s.name ASC, s.id ASC)
      FROM (
        SELECT DISTINCT pt.id, pt.name, pt.slug
        FROM permit_type_inventory pti
        JOIN permit_types pt ON pt.id = pti.permit_type_id AND pt.removed_at IS NULL
        WHERE pti.node_id = ANY(u.path)
      ) s
    ), '[]'::jsonb)::jsonb AS permit_types_json
  FROM inventory_nodes u
  JOIN inventory_nodes r ON r.id = u.root_id AND r.removed_at IS NULL
  WHERE u.id = sqlc.arg(node_id)::uuid
    AND u.kind = 'unit'
    AND u.removed_at IS NULL
)
SELECT
  tu.id,
  (tu.parent_id IS NOT NULL)::boolean AS has_parent_id,
  COALESCE(tu.parent_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS parent_id,
  tu.root_id,
  tu.root_name,
  tu.root_slug,
  tu.root_active,
  tu.kind,
  tu.name,
  tu.code,
  tu.unit_title,
  tu.full_path_label,
  tu.ancestors_json,
  tu.active,
  (tu.active AND tu.retired_ancestor_name_raw IS NULL)::boolean AS effective_active,
  (tu.active AND tu.retired_ancestor_name_raw IS NOT NULL)::boolean AS retired_by_ancestor,
  COALESCE(tu.retired_ancestor_name_raw, '')::text AS retired_ancestor_name,
  CASE
    WHEN NOT (tu.active AND tu.retired_ancestor_name_raw IS NULL) THEN 'retired'
    WHEN tu.unlimited THEN 'open'
    WHEN tu.held_count < tu.unit_capacity THEN 'open'
    ELSE 'taken'
  END::text AS derived_status,
  tu.unit_capacity,
  tu.unlimited,
  tu.held_count,
  CASE
    WHEN NOT (tu.active AND tu.retired_ancestor_name_raw IS NULL) THEN 0
    WHEN tu.unlimited THEN 0
    ELSE GREATEST(tu.unit_capacity - tu.held_count, 0)
  END::int AS available_count,
  CASE
    WHEN tu.geom IS NOT NULL THEN 'own'
    WHEN inh.lng IS NOT NULL THEN 'inherited'
    ELSE 'none'
  END::text AS gps_source,
  (tu.geom IS NULL AND inh.lng IS NULL)::boolean AS gps_missing,
  COALESCE(inh.from_name, '')::text AS inherited_from_name,
  (tu.geom IS NOT NULL OR inh.lng IS NOT NULL)::boolean AS has_marker,
  CASE
    WHEN tu.geom IS NOT NULL THEN ST_X(ST_PointOnSurface(ST_MakeValid(tu.geom)))::float8
    ELSE COALESCE(inh.lng, 0)::float8
  END AS marker_lng,
  CASE
    WHEN tu.geom IS NOT NULL THEN ST_Y(ST_PointOnSurface(ST_MakeValid(tu.geom)))::float8
    ELSE COALESCE(inh.lat, 0)::float8
  END AS marker_lat,
  tu.geom_json,
  tu.traits,
  tu.permit_types_json
FROM target_unit tu
LEFT JOIN LATERAL (
  SELECT
    a.name AS from_name,
    ST_X(ST_PointOnSurface(ST_MakeValid(a.geom)))::float8 AS lng,
    ST_Y(ST_PointOnSurface(ST_MakeValid(a.geom)))::float8 AS lat
  FROM unnest(tu.path) WITH ORDINALITY AS ord(aid, pos)
  JOIN inventory_nodes a ON a.id = ord.aid AND a.removed_at IS NULL
  WHERE ord.aid <> tu.id
    AND a.shares_location
    AND a.geom IS NOT NULL
  ORDER BY ord.pos DESC
  LIMIT 1
) inh ON tu.geom IS NULL;

-- name: ListInventoryPlacePermits :many
SELECT
  p.id AS permit_id,
  p.permit_number,
  p.permit_type_id,
  pt.name AS permit_type_name,
  p.status,
  p.conditional,
  p.holder_user_id,
  COALESCE(NULLIF(hi.display_name, ''), NULLIF(hi.phone, ''), COALESCE(ie.email, ''), '')::text AS holder_name,
  COALESCE(ie.email, '')::text AS holder_email,
  COALESCE(hi.phone, '')::text AS holder_phone,
  (p.period_start IS NOT NULL)::boolean AS has_period_start,
  COALESCE(p.period_start, '1970-01-01'::date)::date AS period_start,
  (p.period_end IS NOT NULL)::boolean AS has_period_end,
  COALESCE(p.period_end, '1970-01-01'::date)::date AS period_end,
  (v.id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(v.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  COALESCE(v.name, '')::text AS vessel_name,
  COALESCE(v.vessel_type_name, '')::text AS vessel_type_name,
  (v.id IS NOT NULL)::boolean AS has_vessel_length_ft,
  COALESCE(v.length_ft, 0)::float8 AS vessel_length_ft
FROM permits p
JOIN permit_types pt ON pt.id = p.permit_type_id
LEFT JOIN users hu ON hu.tenant_id = p.tenant_id AND hu.id = p.holder_user_id
LEFT JOIN identities hi ON hi.id = hu.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = hi.id AND ie.is_primary
LEFT JOIN permit_applications pa ON pa.tenant_id = p.tenant_id AND pa.id = p.application_id
LEFT JOIN LATERAL (
  SELECT pv.vessel_id
  FROM permit_vessels pv
  WHERE pv.tenant_id = p.tenant_id
    AND pv.permit_id = p.id
    AND pv.status = 'approved'
    AND pv.removed_at IS NULL
  ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
  LIMIT 1
) pvl ON true
LEFT JOIN vessels v
  ON v.id = COALESCE(pvl.vessel_id, pa.vessel_id)
 AND v.removed_at IS NULL
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = p.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_vessels pv2 WHERE pv2.tenant_id = p.tenant_id AND pv2.vessel_id = v.id AND pv2.removed_at IS NULL)
   OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = p.tenant_id AND pa2.vessel_id = v.id)
 )
WHERE p.inventory_unit_id = sqlc.arg(unit_id)::uuid
ORDER BY (p.status = 'active') DESC, p.created_at ASC, p.id ASC
LIMIT 100;

-- name: ListInventoryPlacePendingApplications :many
SELECT
  pa.id AS application_id,
  pa.application_number::int AS application_number,
  pa.status,
  pa.permit_type_id,
  pt.name AS permit_type_name,
  pa.user_id AS applicant_user_id,
  COALESCE(NULLIF(ai.display_name, ''), NULLIF(ai.phone, ''), COALESCE(ie.email, ''), '')::text AS applicant_name,
  COALESCE(ie.email, '')::text AS applicant_email,
  pa.created_at,
  (v.id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(v.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  COALESCE(v.name, '')::text AS vessel_name
FROM permit_applications pa
JOIN permit_types pt ON pt.id = pa.permit_type_id
LEFT JOIN users au ON au.tenant_id = pa.tenant_id AND au.id = pa.user_id
LEFT JOIN identities ai ON ai.id = au.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = ai.id AND ie.is_primary
LEFT JOIN vessels v
  ON v.id = pa.vessel_id
 AND v.removed_at IS NULL
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = pa.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = pa.tenant_id AND pa2.vessel_id = v.id)
 )
WHERE pa.inventory_unit_id = sqlc.arg(unit_id)::uuid
  AND pa.status IN ('submitted', 'under_review', 'awaiting_applicant', 'proposed', 'approved', 'waitlisted', 'offered')
ORDER BY pa.created_at DESC, pa.id DESC
LIMIT 50;

-- name: ListInventoryPlaceActivity :many
SELECT
  af.id,
  af.kind,
  af.category,
  af.actor_name,
  af.summary,
  af.recorded_at,
  (af.permit_id IS NOT NULL)::boolean AS has_permit_id,
  COALESCE(af.permit_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
  (af.application_id IS NOT NULL)::boolean AS has_application_id,
  COALESCE(af.application_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS application_id
FROM activity_feed af
WHERE (
  af.permit_id IN (SELECT p.id FROM permits p WHERE p.inventory_unit_id = sqlc.arg(unit_id)::uuid)
  OR af.application_id IN (SELECT pa.id FROM permit_applications pa WHERE pa.inventory_unit_id = sqlc.arg(unit_id)::uuid)
  OR (
    af.kind = 'setup.inventory'
    AND (
      af.detail->>'id' = sqlc.arg(unit_id)::uuid::text
      OR af.detail->>'nodeId' = sqlc.arg(unit_id)::uuid::text
      OR af.detail->>'node_id' = sqlc.arg(unit_id)::uuid::text
    )
  )
)
ORDER BY af.recorded_at DESC, af.id DESC
LIMIT 50;

