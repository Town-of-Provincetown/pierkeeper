-- Paged Areas directory and synced map queries (#185, #204).
-- Strict D1 (C) scope: mooring_fields and restricted_areas only (excluding harbors and permit areas).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the path-resolved tenant.

-- name: CountAreasDirectoryViews :one
WITH areas_raw AS (
  SELECT
    mf.id,
    'mooring_field'::text AS kind,
    mf.name,
    mf.geom,
    (mf.geom IS NOT NULL AND NOT ST_IsEmpty(mf.geom))::boolean AS has_geometry,
    (mf.removed_at IS NOT NULL)::boolean AS archived,
    mf.waitlist_open::boolean AS waitlist_open
  FROM mooring_fields mf
  UNION ALL
  SELECT
    ra.id,
    'restricted_area'::text AS kind,
    ra.name,
    ra.geom,
    (ra.geom IS NOT NULL AND NOT ST_IsEmpty(ra.geom))::boolean AS has_geometry,
    (ra.removed_at IS NOT NULL)::boolean AS archived,
    NULL::boolean AS waitlist_open
  FROM restricted_areas ra
),
areas_enriched AS (
  SELECT
    a.id,
    a.kind,
    a.name,
    a.has_geometry,
    a.archived,
    a.waitlist_open,
    COALESCE(hb.harbor_name, '')::text AS harbor_name
  FROM areas_raw a
  LEFT JOIN LATERAL (
    SELECT COALESCE(NULLIF(btrim(h.name), ''), '')::text AS harbor_name
    FROM harbors h
    WHERE a.has_geometry
      AND h.removed_at IS NULL
      AND h.geom IS NOT NULL
      AND NOT ST_IsEmpty(h.geom)
      AND ST_Intersects(h.geom, a.geom)
    ORDER BY h.created_at ASC, h.id ASC
    LIMIT 1
  ) hb ON true
),
filtered_scope AS (
  SELECT *
  FROM areas_enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.harbor_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (sqlc.arg(kind_filter)::text = '' OR e.kind = sqlc.arg(kind_filter)::text)
    AND (
      sqlc.arg(waitlist_filter)::text = ''
      OR (sqlc.arg(waitlist_filter)::text = 'open' AND e.kind = 'mooring_field' AND e.waitlist_open IS TRUE)
      OR (sqlc.arg(waitlist_filter)::text = 'closed' AND e.kind = 'mooring_field' AND e.waitlist_open IS NOT TRUE)
    )
    AND (
      sqlc.arg(geometry_filter)::text = ''
      OR (sqlc.arg(geometry_filter)::text = 'has_geometry' AND e.has_geometry)
      OR (sqlc.arg(geometry_filter)::text = 'missing' AND NOT e.has_geometry)
    )
),
view_filtered AS (
  SELECT *
  FROM filtered_scope
  WHERE (sqlc.arg(view_name)::text = 'all' AND NOT archived)
     OR (sqlc.arg(view_name)::text = 'mooring_fields' AND NOT archived AND kind = 'mooring_field')
     OR (sqlc.arg(view_name)::text = 'restricted' AND NOT archived AND kind = 'restricted_area')
     OR (sqlc.arg(view_name)::text = 'archived' AND archived)
)
SELECT
  (SELECT COALESCE(COUNT(*) FILTER (WHERE NOT archived), 0)::bigint FROM filtered_scope) AS all_count,
  (SELECT COALESCE(COUNT(*) FILTER (WHERE NOT archived AND kind = 'mooring_field'), 0)::bigint FROM filtered_scope) AS mooring_fields_count,
  (SELECT COALESCE(COUNT(*) FILTER (WHERE NOT archived AND kind = 'restricted_area'), 0)::bigint FROM filtered_scope) AS restricted_count,
  (SELECT COALESCE(COUNT(*) FILTER (WHERE archived), 0)::bigint FROM filtered_scope) AS archived_count,
  COALESCE(COUNT(*), 0)::bigint AS filtered_total,
  COALESCE(COUNT(*) FILTER (WHERE has_geometry), 0)::bigint AS mapped_count,
  COALESCE(COUNT(*) FILTER (WHERE NOT has_geometry), 0)::bigint AS missing_geometry_count
FROM view_filtered;

-- name: ListAreasDirectoryPage :many
WITH active_sv AS (
  SELECT id, source_srid, low_water_offset_m, extent
  FROM depth_surveys
  WHERE removed_at IS NULL
  ORDER BY created_at DESC, id DESC
  LIMIT 1
),
mooring_states AS (
  SELECT
    m.id,
    m.geom,
    (CASE
      WHEN EXISTS (
        SELECT 1 FROM mooring_tenure_history mth
        WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id AND mth.ended_recorded_at IS NULL
      ) OR EXISTS (
        SELECT 1 FROM permits p
        WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'active'
      ) THEN 'assigned'
      WHEN EXISTS (
        SELECT 1 FROM permit_applications pa
        WHERE pa.tenant_id = m.tenant_id AND pa.mooring_id = m.id
          AND pa.status IN ('submitted', 'under_review', 'approved', 'offered')
      ) THEN 'applied_for'
      WHEN m.status IN ('assigned', 'applied_for') AND (
        EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id)
        OR EXISTS (SELECT 1 FROM permits p WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id)
      ) THEN CASE
        WHEN EXISTS (
          SELECT 1 FROM permits p
          WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'expired'
        ) THEN 'expired'
        ELSE 'available'
      END
      ELSE m.status
    END)::text AS derived_tenure
  FROM moorings m
  WHERE m.removed_at IS NULL
    AND m.geom IS NOT NULL
    AND NOT ST_IsEmpty(m.geom)
),
areas_raw AS (
  SELECT
    mf.id,
    'mooring_field'::text AS kind,
    mf.name,
    mf.geom,
    (mf.geom IS NOT NULL AND NOT ST_IsEmpty(mf.geom))::boolean AS has_geometry,
    (mf.removed_at IS NOT NULL)::boolean AS archived,
    mf.removed_at,
    mf.created_at,
    mf.waitlist_open::boolean AS waitlist_open
  FROM mooring_fields mf
  UNION ALL
  SELECT
    ra.id,
    'restricted_area'::text AS kind,
    ra.name,
    ra.geom,
    (ra.geom IS NOT NULL AND NOT ST_IsEmpty(ra.geom))::boolean AS has_geometry,
    (ra.removed_at IS NOT NULL)::boolean AS archived,
    ra.removed_at,
    ra.created_at,
    NULL::boolean AS waitlist_open
  FROM restricted_areas ra
),
areas_enriched AS (
  SELECT
    a.id,
    a.kind,
    a.name,
    a.geom,
    a.has_geometry,
    a.archived,
    a.removed_at,
    a.created_at,
    a.waitlist_open,
    COALESCE(hb.harbor_name, '')::text AS harbor_name,
    CASE WHEN a.has_geometry THEN ST_Area(a.geom::geography)::float8 ELSE NULL::float8 END AS area_sq_m,
    CASE WHEN a.has_geometry THEN ST_X(ST_PointOnSurface(a.geom))::float8 ELSE NULL::float8 END AS centroid_lng,
    CASE WHEN a.has_geometry THEN ST_Y(ST_PointOnSurface(a.geom))::float8 ELSE NULL::float8 END AS centroid_lat,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.mooring_count ELSE NULL::int END AS mooring_count,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.assigned_mooring_count ELSE NULL::int END AS assigned_mooring_count,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.available_mooring_count ELSE NULL::int END AS available_mooring_count,
    CASE WHEN a.kind = 'mooring_field' THEN wc.waiting_count ELSE NULL::int END AS waiting_count
  FROM areas_raw a
  LEFT JOIN LATERAL (
    SELECT COALESCE(NULLIF(btrim(h.name), ''), '')::text AS harbor_name
    FROM harbors h
    WHERE a.has_geometry
      AND h.removed_at IS NULL
      AND h.geom IS NOT NULL
      AND NOT ST_IsEmpty(h.geom)
      AND ST_Intersects(h.geom, a.geom)
    ORDER BY h.created_at ASC, h.id ASC
    LIMIT 1
  ) hb ON true
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(COUNT(*), 0)::int AS mooring_count,
      COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'assigned'), 0)::int AS assigned_mooring_count,
      COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'available'), 0)::int AS available_mooring_count
    FROM mooring_states ms
    WHERE a.kind = 'mooring_field'
      AND a.has_geometry
      AND ST_Covers(a.geom, ms.geom)
  ) mc ON true
  LEFT JOIN LATERAL (
    SELECT COALESCE(COUNT(*), 0)::int AS waiting_count
    FROM permit_applications pa
    WHERE a.kind = 'mooring_field'
      AND pa.mooring_field_id = a.id
      AND pa.status IN ('waitlisted', 'offered')
  ) wc ON true
),
filtered_scope AS (
  SELECT *
  FROM areas_enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.harbor_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (sqlc.arg(kind_filter)::text = '' OR e.kind = sqlc.arg(kind_filter)::text)
    AND (
      sqlc.arg(waitlist_filter)::text = ''
      OR (sqlc.arg(waitlist_filter)::text = 'open' AND e.kind = 'mooring_field' AND e.waitlist_open IS TRUE)
      OR (sqlc.arg(waitlist_filter)::text = 'closed' AND e.kind = 'mooring_field' AND e.waitlist_open IS NOT TRUE)
    )
    AND (
      sqlc.arg(geometry_filter)::text = ''
      OR (sqlc.arg(geometry_filter)::text = 'has_geometry' AND e.has_geometry)
      OR (sqlc.arg(geometry_filter)::text = 'missing' AND NOT e.has_geometry)
    )
),
view_filtered AS (
  SELECT *
  FROM filtered_scope
  WHERE (sqlc.arg(view_name)::text = 'all' AND NOT archived)
     OR (sqlc.arg(view_name)::text = 'mooring_fields' AND NOT archived AND kind = 'mooring_field')
     OR (sqlc.arg(view_name)::text = 'restricted' AND NOT archived AND kind = 'restricted_area')
     OR (sqlc.arg(view_name)::text = 'archived' AND archived)
),
paged AS (
  SELECT
    row_number() OVER () AS rn,
    vf.*
  FROM (
    SELECT *
    FROM view_filtered
    ORDER BY
      CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(btrim(name), '')) END ASC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN name END ASC,
      CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(btrim(name), '')) END DESC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN name END DESC,
      CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'asc' THEN kind END ASC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(btrim(name), '')) END ASC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'desc' THEN kind END DESC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(btrim(name), '')) END DESC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'moorings' AND sqlc.arg(sort_dir)::text = 'asc' THEN mooring_count END ASC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'moorings' AND sqlc.arg(sort_dir)::text = 'desc' THEN mooring_count END DESC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'waiting' AND sqlc.arg(sort_dir)::text = 'asc' THEN waiting_count END ASC NULLS LAST,
      CASE WHEN sqlc.arg(sort_key)::text = 'waiting' AND sqlc.arg(sort_dir)::text = 'desc' THEN waiting_count END DESC NULLS LAST,
      LOWER(NULLIF(btrim(name), '')) ASC NULLS LAST,
      id ASC
    LIMIT sqlc.arg(limit_rows) OFFSET sqlc.arg(offset_rows)
  ) vf
)
SELECT
  p.id,
  p.kind,
  p.name,
  p.harbor_name,
  p.has_geometry,
  (p.area_sq_m IS NOT NULL)::boolean AS has_area_sq_m,
  COALESCE(p.area_sq_m, 0)::float8 AS area_sq_m,
  (p.centroid_lng IS NOT NULL)::boolean AS has_centroid_lng,
  COALESCE(p.centroid_lng, 0)::float8 AS centroid_lng,
  (p.centroid_lat IS NOT NULL)::boolean AS has_centroid_lat,
  COALESCE(p.centroid_lat, 0)::float8 AS centroid_lat,
  p.archived,
  p.removed_at,
  p.created_at,
  (p.mooring_count IS NOT NULL)::boolean AS has_mooring_count,
  COALESCE(p.mooring_count, 0)::int AS mooring_count,
  (p.assigned_mooring_count IS NOT NULL)::boolean AS has_assigned_mooring_count,
  COALESCE(p.assigned_mooring_count, 0)::int AS assigned_mooring_count,
  (p.available_mooring_count IS NOT NULL)::boolean AS has_available_mooring_count,
  COALESCE(p.available_mooring_count, 0)::int AS available_mooring_count,
  (p.waitlist_open IS NOT NULL)::boolean AS has_waitlist_open,
  COALESCE(p.waitlist_open, false)::boolean AS waitlist_open,
  (p.waiting_count IS NOT NULL)::boolean AS has_waiting_count,
  COALESCE(p.waiting_count, 0)::int AS waiting_count,
  (depth_agg.min_depth_m IS NOT NULL)::boolean AS has_min_depth_m,
  COALESCE(depth_agg.min_depth_m, 0)::float8 AS min_depth_m,
  (depth_agg.max_depth_m IS NOT NULL)::boolean AS has_max_depth_m,
  COALESCE(depth_agg.max_depth_m, 0)::float8 AS max_depth_m
FROM paged p
LEFT JOIN active_sv sv ON true
LEFT JOIN LATERAL (
  SELECT
    (sv.low_water_offset_m - MAX((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(p.geom, sv.source_srid)))).max))::float8 AS min_depth_m,
    (sv.low_water_offset_m - MIN((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(p.geom, sv.source_srid)))).min))::float8 AS max_depth_m
  FROM depth_raster_tiles t
  WHERE sv.id IS NOT NULL
    AND p.has_geometry
    AND (sv.extent IS NULL OR ST_Intersects(sv.extent, p.geom))
    AND t.survey_id = sv.id
    AND ST_Intersects(t.rast, ST_Transform(p.geom, sv.source_srid))
) depth_agg ON true
ORDER BY p.rn ASC;

-- name: ListAreasDirectoryMap :many
WITH mooring_states AS (
  SELECT
    m.id,
    m.geom,
    (CASE
      WHEN EXISTS (
        SELECT 1 FROM mooring_tenure_history mth
        WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id AND mth.ended_recorded_at IS NULL
      ) OR EXISTS (
        SELECT 1 FROM permits p
        WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'active'
      ) THEN 'assigned'
      WHEN EXISTS (
        SELECT 1 FROM permit_applications pa
        WHERE pa.tenant_id = m.tenant_id AND pa.mooring_id = m.id
          AND pa.status IN ('submitted', 'under_review', 'approved', 'offered')
      ) THEN 'applied_for'
      WHEN m.status IN ('assigned', 'applied_for') AND (
        EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id)
        OR EXISTS (SELECT 1 FROM permits p WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id)
      ) THEN CASE
        WHEN EXISTS (
          SELECT 1 FROM permits p
          WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'expired'
        ) THEN 'expired'
        ELSE 'available'
      END
      ELSE m.status
    END)::text AS derived_tenure
  FROM moorings m
  WHERE m.removed_at IS NULL
    AND m.geom IS NOT NULL
    AND NOT ST_IsEmpty(m.geom)
),
areas_raw AS (
  SELECT
    mf.id,
    'mooring_field'::text AS kind,
    mf.name,
    mf.geom,
    (mf.geom IS NOT NULL AND NOT ST_IsEmpty(mf.geom))::boolean AS has_geometry,
    (mf.removed_at IS NOT NULL)::boolean AS archived,
    mf.waitlist_open::boolean AS waitlist_open
  FROM mooring_fields mf
  UNION ALL
  SELECT
    ra.id,
    'restricted_area'::text AS kind,
    ra.name,
    ra.geom,
    (ra.geom IS NOT NULL AND NOT ST_IsEmpty(ra.geom))::boolean AS has_geometry,
    (ra.removed_at IS NOT NULL)::boolean AS archived,
    NULL::boolean AS waitlist_open
  FROM restricted_areas ra
),
areas_enriched AS (
  SELECT
    a.id,
    a.kind,
    a.name,
    a.geom,
    a.has_geometry,
    a.archived,
    a.waitlist_open,
    COALESCE(hb.harbor_name, '')::text AS harbor_name,
    CASE WHEN a.has_geometry THEN ST_AsGeoJSON(a.geom)::text ELSE '' END::text AS geom_json,
    CASE WHEN a.has_geometry THEN ST_Area(a.geom::geography)::float8 ELSE NULL::float8 END AS area_sq_m,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.mooring_count ELSE NULL::int END AS mooring_count,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.assigned_mooring_count ELSE NULL::int END AS assigned_mooring_count,
    CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN mc.available_mooring_count ELSE NULL::int END AS available_mooring_count,
    CASE WHEN a.kind = 'mooring_field' THEN wc.waiting_count ELSE NULL::int END AS waiting_count
  FROM areas_raw a
  LEFT JOIN LATERAL (
    SELECT COALESCE(NULLIF(btrim(h.name), ''), '')::text AS harbor_name
    FROM harbors h
    WHERE a.has_geometry
      AND h.removed_at IS NULL
      AND h.geom IS NOT NULL
      AND NOT ST_IsEmpty(h.geom)
      AND ST_Intersects(h.geom, a.geom)
    ORDER BY h.created_at ASC, h.id ASC
    LIMIT 1
  ) hb ON true
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(COUNT(*), 0)::int AS mooring_count,
      COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'assigned'), 0)::int AS assigned_mooring_count,
      COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'available'), 0)::int AS available_mooring_count
    FROM mooring_states ms
    WHERE a.kind = 'mooring_field'
      AND a.has_geometry
      AND ST_Covers(a.geom, ms.geom)
  ) mc ON true
  LEFT JOIN LATERAL (
    SELECT COALESCE(COUNT(*), 0)::int AS waiting_count
    FROM permit_applications pa
    WHERE a.kind = 'mooring_field'
      AND pa.mooring_field_id = a.id
      AND pa.status IN ('waitlisted', 'offered')
  ) wc ON true
),
filtered_scope AS (
  SELECT *
  FROM areas_enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.harbor_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (sqlc.arg(kind_filter)::text = '' OR e.kind = sqlc.arg(kind_filter)::text)
    AND (
      sqlc.arg(waitlist_filter)::text = ''
      OR (sqlc.arg(waitlist_filter)::text = 'open' AND e.kind = 'mooring_field' AND e.waitlist_open IS TRUE)
      OR (sqlc.arg(waitlist_filter)::text = 'closed' AND e.kind = 'mooring_field' AND e.waitlist_open IS NOT TRUE)
    )
    AND (
      sqlc.arg(geometry_filter)::text = ''
      OR (sqlc.arg(geometry_filter)::text = 'has_geometry' AND e.has_geometry)
      OR (sqlc.arg(geometry_filter)::text = 'missing' AND NOT e.has_geometry)
    )
),
view_filtered AS (
  SELECT *
  FROM filtered_scope
  WHERE (sqlc.arg(view_name)::text = 'all' AND NOT archived)
     OR (sqlc.arg(view_name)::text = 'mooring_fields' AND NOT archived AND kind = 'mooring_field')
     OR (sqlc.arg(view_name)::text = 'restricted' AND NOT archived AND kind = 'restricted_area')
     OR (sqlc.arg(view_name)::text = 'archived' AND archived)
)
SELECT
  id,
  kind,
  name,
  harbor_name,
  geom_json,
  archived,
  (area_sq_m IS NOT NULL)::boolean AS has_area_sq_m,
  COALESCE(area_sq_m, 0)::float8 AS area_sq_m,
  (mooring_count IS NOT NULL)::boolean AS has_mooring_count,
  COALESCE(mooring_count, 0)::int AS mooring_count,
  (assigned_mooring_count IS NOT NULL)::boolean AS has_assigned_mooring_count,
  COALESCE(assigned_mooring_count, 0)::int AS assigned_mooring_count,
  (available_mooring_count IS NOT NULL)::boolean AS has_available_mooring_count,
  COALESCE(available_mooring_count, 0)::int AS available_mooring_count,
  (waitlist_open IS NOT NULL)::boolean AS has_waitlist_open,
  COALESCE(waitlist_open, false)::boolean AS waitlist_open,
  (waiting_count IS NOT NULL)::boolean AS has_waiting_count,
  COALESCE(waiting_count, 0)::int AS waiting_count
FROM view_filtered
WHERE has_geometry
ORDER BY LOWER(NULLIF(btrim(name), '')) ASC NULLS LAST, name ASC, id ASC
LIMIT sqlc.arg(cap_limit);

-- Area Details queries (#223).
-- Strictly mooring_fields and restricted_areas (#185 D1 C).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the path-resolved tenant.

-- name: GetAreaDetailRecord :one
WITH active_sv AS (
  SELECT id, source_srid, low_water_offset_m, extent
  FROM depth_surveys
  WHERE removed_at IS NULL
  ORDER BY created_at DESC, id DESC
  LIMIT 1
),
mooring_states AS (
  SELECT
    m.id,
    m.geom,
    (CASE
      WHEN EXISTS (
        SELECT 1 FROM mooring_tenure_history mth
        WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id AND mth.ended_recorded_at IS NULL
      ) OR EXISTS (
        SELECT 1 FROM permits p
        WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'active'
      ) THEN 'assigned'
      WHEN EXISTS (
        SELECT 1 FROM permit_applications pa
        WHERE pa.tenant_id = m.tenant_id AND pa.mooring_id = m.id
          AND pa.status IN ('submitted', 'under_review', 'approved', 'offered')
      ) THEN 'applied_for'
      WHEN m.status IN ('assigned', 'applied_for') AND (
        EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id)
        OR EXISTS (SELECT 1 FROM permits p WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id)
      ) THEN CASE
        WHEN EXISTS (
          SELECT 1 FROM permits p
          WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'expired'
        ) THEN 'expired'
        ELSE 'available'
      END
      ELSE m.status
    END)::text AS derived_tenure
  FROM moorings m
  WHERE m.removed_at IS NULL
    AND m.geom IS NOT NULL
    AND NOT ST_IsEmpty(m.geom)
),
areas_raw AS (
  SELECT
    mf.id,
    'mooring_field'::text AS kind,
    mf.name,
    mf.geom,
    (mf.geom IS NOT NULL AND NOT ST_IsEmpty(mf.geom))::boolean AS has_geometry,
    (mf.removed_at IS NOT NULL)::boolean AS archived,
    mf.removed_at,
    mf.created_at,
    mf.waitlist_open::boolean AS waitlist_open
  FROM mooring_fields mf
  WHERE sqlc.arg(area_kind)::text = 'mooring_field'
    AND mf.id = sqlc.arg(area_id)::uuid
  UNION ALL
  SELECT
    ra.id,
    'restricted_area'::text AS kind,
    ra.name,
    ra.geom,
    (ra.geom IS NOT NULL AND NOT ST_IsEmpty(ra.geom))::boolean AS has_geometry,
    (ra.removed_at IS NOT NULL)::boolean AS archived,
    ra.removed_at,
    ra.created_at,
    NULL::boolean AS waitlist_open
  FROM restricted_areas ra
  WHERE sqlc.arg(area_kind)::text = 'restricted_area'
    AND ra.id = sqlc.arg(area_id)::uuid
)
SELECT
  a.id,
  a.kind,
  a.name,
  COALESCE(hb.harbor_name, '')::text AS harbor_name,
  a.archived,
  a.removed_at,
  a.created_at,
  a.has_geometry,
  CASE WHEN a.has_geometry THEN ST_AsGeoJSON(a.geom)::text ELSE '' END::text AS geom_json,
  a.has_geometry::boolean AS has_bbox,
  CASE WHEN a.has_geometry THEN ST_XMin(a.geom)::float8 ELSE 0::float8 END AS bbox_west,
  CASE WHEN a.has_geometry THEN ST_YMin(a.geom)::float8 ELSE 0::float8 END AS bbox_south,
  CASE WHEN a.has_geometry THEN ST_XMax(a.geom)::float8 ELSE 0::float8 END AS bbox_east,
  CASE WHEN a.has_geometry THEN ST_YMax(a.geom)::float8 ELSE 0::float8 END AS bbox_north,
  a.has_geometry::boolean AS has_centroid,
  CASE WHEN a.has_geometry THEN ST_X(ST_PointOnSurface(a.geom))::float8 ELSE 0::float8 END AS centroid_lng,
  CASE WHEN a.has_geometry THEN ST_Y(ST_PointOnSurface(a.geom))::float8 ELSE 0::float8 END AS centroid_lat,
  a.has_geometry::boolean AS has_area_sq_m,
  CASE WHEN a.has_geometry THEN ST_Area(a.geom::geography)::float8 ELSE 0::float8 END AS area_sq_m,
  (depth_agg.min_depth_m IS NOT NULL)::boolean AS has_min_depth_m,
  COALESCE(depth_agg.min_depth_m, 0)::float8 AS min_depth_m,
  (depth_agg.max_depth_m IS NOT NULL)::boolean AS has_max_depth_m,
  COALESCE(depth_agg.max_depth_m, 0)::float8 AS max_depth_m,
  (a.kind = 'mooring_field')::boolean AS has_waitlist_open,
  COALESCE(a.waitlist_open, false)::boolean AS waitlist_open,
  (a.kind = 'mooring_field')::boolean AS has_waiting_count,
  CASE WHEN a.kind = 'mooring_field' THEN COALESCE(wc.waiting_count, 0) ELSE 0 END::int AS waiting_count,
  (a.kind = 'mooring_field' AND a.has_geometry)::boolean AS has_mooring_counts,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.total_moorings, 0) ELSE 0 END::int AS total_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.assigned_moorings, 0) ELSE 0 END::int AS assigned_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.available_moorings, 0) ELSE 0 END::int AS available_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.applied_for_moorings, 0) ELSE 0 END::int AS applied_for_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.expired_moorings, 0) ELSE 0 END::int AS expired_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.inactive_moorings, 0) ELSE 0 END::int AS inactive_moorings,
  CASE WHEN a.kind = 'mooring_field' AND a.has_geometry THEN COALESCE(mc.other_moorings, 0) ELSE 0 END::int AS other_moorings
FROM areas_raw a
LEFT JOIN active_sv sv ON true
LEFT JOIN LATERAL (
  SELECT COALESCE(NULLIF(btrim(h.name), ''), '')::text AS harbor_name
  FROM harbors h
  WHERE a.has_geometry
    AND h.removed_at IS NULL
    AND h.geom IS NOT NULL
    AND NOT ST_IsEmpty(h.geom)
    AND ST_Intersects(h.geom, a.geom)
  ORDER BY h.created_at ASC, h.id ASC
  LIMIT 1
) hb ON true
LEFT JOIN LATERAL (
  SELECT
    COALESCE(COUNT(*), 0)::int AS total_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'assigned'), 0)::int AS assigned_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'available'), 0)::int AS available_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'applied_for'), 0)::int AS applied_for_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'expired'), 0)::int AS expired_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure = 'inactive'), 0)::int AS inactive_moorings,
    COALESCE(COUNT(*) FILTER (WHERE ms.derived_tenure NOT IN ('assigned', 'available', 'applied_for', 'expired', 'inactive')), 0)::int AS other_moorings
  FROM mooring_states ms
  WHERE a.kind = 'mooring_field'
    AND a.has_geometry
    AND ST_Covers(a.geom, ms.geom)
) mc ON true
LEFT JOIN LATERAL (
  SELECT COALESCE(COUNT(*), 0)::int AS waiting_count
  FROM permit_applications pa
  WHERE a.kind = 'mooring_field'
    AND pa.mooring_field_id = a.id
    AND pa.status IN ('waitlisted', 'offered')
) wc ON true
LEFT JOIN LATERAL (
  SELECT
    (sv.low_water_offset_m - MAX((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(a.geom, sv.source_srid)))).max))::float8 AS min_depth_m,
    (sv.low_water_offset_m - MIN((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(a.geom, sv.source_srid)))).min))::float8 AS max_depth_m
  FROM depth_raster_tiles t
  WHERE sv.id IS NOT NULL
    AND a.has_geometry
    AND (sv.extent IS NULL OR ST_Intersects(sv.extent, a.geom))
    AND t.survey_id = sv.id
    AND ST_Intersects(t.rast, ST_Transform(a.geom, sv.source_srid))
) depth_agg ON true
LIMIT 1;

-- name: ListAreaDetailMoorings :many
WITH active_sv AS (
  SELECT id, source_srid, low_water_offset_m
  FROM depth_surveys
  WHERE removed_at IS NULL
  ORDER BY created_at DESC, id DESC
  LIMIT 1
),
target_field AS (
  SELECT id, geom
  FROM mooring_fields
  WHERE id = sqlc.arg(area_id)::uuid
    AND geom IS NOT NULL
    AND NOT ST_IsEmpty(geom)
),
raw_moorings AS (
  SELECT
    m.id,
    m.tenant_id,
    m.label,
    m.status AS raw_status,
    m.physical_state,
    m.geom,
    m.owner_user_id,
    m.holder_name AS legacy_holder_name,
    m.permit_number AS legacy_permit_number,
    m.vessel_name AS legacy_vessel_name,
    m.vessel_loa_ft AS legacy_vessel_loa_ft,
    m.measured_depth_m,
    m.rated_capacity_ft,
    (CASE
      WHEN EXISTS (
        SELECT 1 FROM mooring_tenure_history mth
        WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id AND mth.ended_recorded_at IS NULL
      ) OR EXISTS (
        SELECT 1 FROM permits p
        WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'active'
      ) THEN 'assigned'
      WHEN EXISTS (
        SELECT 1 FROM permit_applications pa
        WHERE pa.tenant_id = m.tenant_id AND pa.mooring_id = m.id
          AND pa.status IN ('submitted', 'under_review', 'approved', 'offered')
      ) THEN 'applied_for'
      WHEN m.status IN ('assigned', 'applied_for') AND (
        EXISTS (SELECT 1 FROM mooring_tenure_history mth WHERE mth.tenant_id = m.tenant_id AND mth.mooring_id = m.id)
        OR EXISTS (SELECT 1 FROM permits p WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id)
      ) THEN CASE
        WHEN EXISTS (
          SELECT 1 FROM permits p
          WHERE p.tenant_id = m.tenant_id AND p.mooring_id = m.id AND p.status = 'expired'
        ) THEN 'expired'
        ELSE 'available'
      END
      ELSE m.status
    END)::text AS derived_tenure
  FROM moorings m
  JOIN target_field tf ON ST_Covers(tf.geom, m.geom)
  WHERE m.removed_at IS NULL
    AND m.geom IS NOT NULL
    AND NOT ST_IsEmpty(m.geom)
)
SELECT
  rm.id,
  rm.label,
  rm.derived_tenure AS status,
  rm.physical_state,
  (rm.derived_tenure = 'assigned' AND u.id IS NOT NULL)::boolean AS has_holder_user_id,
  COALESCE(u.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS holder_user_id,
  CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), NULLIF(BTRIM(rm.legacy_holder_name), ''), COALESCE(ie.email, ''), '') ELSE '' END::text AS holder_name,
  CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
  (rm.derived_tenure = 'assigned' AND COALESCE(at.permit_id, ap.permit_id) IS NOT NULL)::boolean AS has_permit_id,
  COALESCE(at.permit_id, ap.permit_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
  CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ap.permit_number, rm.legacy_permit_number, '') ELSE '' END::text AS permit_number,
  (rm.derived_tenure = 'assigned' AND v.id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(v.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(rm.legacy_vessel_name), ''), '') ELSE '' END::text AS vessel_name,
  (rm.derived_tenure = 'assigned' AND COALESCE(v.length_ft, rm.legacy_vessel_loa_ft) IS NOT NULL)::boolean AS has_vessel_length_ft,
  COALESCE(CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(v.length_ft, rm.legacy_vessel_loa_ft) ELSE NULL END, 0)::float8 AS vessel_length_ft,
  (sd.depth_m IS NOT NULL)::boolean AS has_survey_depth_m,
  COALESCE(sd.depth_m, 0)::float8 AS survey_depth_m,
  (rm.measured_depth_m IS NOT NULL)::boolean AS has_measured_depth_m,
  COALESCE(rm.measured_depth_m, 0)::float8 AS measured_depth_m,
  (rm.rated_capacity_ft IS NOT NULL)::boolean AS has_rated_capacity_ft,
  COALESCE(rm.rated_capacity_ft::float8, 0)::float8 AS rated_capacity_ft,
  COALESCE(pc.off_position AND pc.adopted_at IS NULL, false)::boolean AS is_off_position
FROM raw_moorings rm
LEFT JOIN active_sv ON true
LEFT JOIN LATERAL (
  SELECT (active_sv.low_water_offset_m - ST_Value(t.rast, ST_Transform(rm.geom, active_sv.source_srid)))::float8 AS depth_m
  FROM depth_raster_tiles t
  WHERE t.survey_id = active_sv.id
    AND ST_Intersects(t.rast, ST_Transform(rm.geom, active_sv.source_srid))
  LIMIT 1
) sd ON active_sv.id IS NOT NULL
LEFT JOIN LATERAL (
  SELECT mth.holder_user_id, mth.permit_id, mth.vessel_id
  FROM mooring_tenure_history mth
  WHERE mth.mooring_id = rm.id
    AND mth.ended_recorded_at IS NULL
  LIMIT 1
) at ON true
LEFT JOIN LATERAL (
  SELECT p.id AS permit_id, p.holder_user_id, p.permit_number, pa.vessel_id AS app_vessel_id
  FROM permits p
  LEFT JOIN permit_applications pa ON pa.tenant_id = p.tenant_id AND pa.id = p.application_id
  WHERE p.tenant_id = rm.tenant_id
    AND p.mooring_id = rm.id
    AND p.status = 'active'
  ORDER BY p.created_at DESC, p.id DESC
  LIMIT 1
) ap ON true
LEFT JOIN users u
  ON u.tenant_id = rm.tenant_id
 AND u.id = COALESCE(at.holder_user_id, ap.holder_user_id, CASE WHEN rm.derived_tenure = 'assigned' THEN rm.owner_user_id ELSE NULL END)
LEFT JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN vessels v
  ON v.id = COALESCE(at.vessel_id, ap.app_vessel_id)
 AND v.removed_at IS NULL
 AND (
   EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = rm.tenant_id AND tvu.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = rm.tenant_id AND pv.vessel_id = v.id)
   OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = rm.tenant_id AND pa2.vessel_id = v.id)
 )
LEFT JOIN LATERAL (
  SELECT c.off_position, c.adopted_at
  FROM mooring_position_checks c
  WHERE c.mooring_id = rm.id
  ORDER BY c.observed_at DESC, c.created_at DESC, c.id DESC
  LIMIT 1
) pc ON true
ORDER BY LOWER(NULLIF(BTRIM(rm.label), '')) ASC NULLS LAST, rm.label ASC, rm.id ASC
LIMIT 500;

-- name: ListAreaDetailWaitlistEntries :many
WITH ranked AS (
  SELECT
    a.id AS application_id,
    a.application_number::int AS application_number,
    (EXTRACT(YEAR FROM a.created_at AT TIME ZONE 'UTC')::int::text || '-' || lpad(a.application_number::text, 4, '0'))::text AS reference_str,
    a.status,
    rank() OVER (PARTITION BY a.permit_type_id, a.mooring_field_id ORDER BY a.waitlisted_at ASC NULLS LAST)::int AS position,
    COUNT(*) OVER (PARTITION BY a.permit_type_id, a.mooring_field_id)::int AS queue_size,
    a.permit_type_id,
    pt.name AS permit_type_name,
    a.mooring_field_id,
    a.user_id AS applicant_user_id,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), COALESCE(ie.email, ''), '')::text AS applicant_name,
    COALESCE(ie.email, '')::text AS applicant_email,
    (v.id IS NOT NULL)::boolean AS has_vessel_id,
    COALESCE(v.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
    COALESCE(NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
    (COALESCE(a.vessel_loa_ft, v.length_ft) IS NOT NULL)::boolean AS has_vessel_length_ft,
    COALESCE(a.vessel_loa_ft, v.length_ft, 0)::float8 AS vessel_length_ft,
    a.waitlisted_at,
    a.created_at
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  JOIN users u ON u.id = a.user_id AND u.tenant_id = a.tenant_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN vessels v ON v.id = a.vessel_id AND v.removed_at IS NULL
  WHERE a.status IN ('waitlisted', 'offered')
)
SELECT
  application_id,
  application_number,
  reference_str,
  status,
  position,
  queue_size,
  permit_type_id,
  permit_type_name,
  applicant_user_id,
  applicant_name,
  applicant_email,
  has_vessel_id,
  vessel_id,
  vessel_name,
  has_vessel_length_ft,
  vessel_length_ft,
  waitlisted_at,
  created_at
FROM ranked
WHERE mooring_field_id = sqlc.arg(area_id)::uuid
ORDER BY permit_type_name ASC, position ASC, created_at ASC, application_id ASC
LIMIT 200;

-- name: ListAreaDetailActivity :many
SELECT
  af.id,
  af.occurred_at,
  af.recorded_at,
  af.kind,
  af.category,
  af.prominence,
  af.actor_kind,
  (af.actor_user_id IS NOT NULL)::boolean AS has_actor_user_id,
  COALESCE(af.actor_user_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS actor_user_id,
  af.actor_name,
  (af.subject_user_id IS NOT NULL)::boolean AS has_subject_user_id,
  COALESCE(af.subject_user_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS subject_user_id,
  af.subject_name,
  (af.vessel_id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(af.vessel_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  af.vessel_name,
  (af.mooring_id IS NOT NULL)::boolean AS has_mooring_id,
  COALESCE(af.mooring_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS mooring_id,
  (af.application_id IS NOT NULL)::boolean AS has_application_id,
  COALESCE(af.application_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS application_id,
  (af.permit_id IS NOT NULL)::boolean AS has_permit_id,
  COALESCE(af.permit_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
  (af.invoice_id IS NOT NULL)::boolean AS has_invoice_id,
  COALESCE(af.invoice_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS invoice_id,
  af.summary,
  af.link,
  af.detail
FROM activity_feed af
WHERE (
  (sqlc.arg(area_kind)::text = 'mooring_field' AND af.detail->>'fieldId' = sqlc.arg(area_id)::uuid::text)
  OR (sqlc.arg(area_kind)::text = 'restricted_area' AND af.detail->>'areaId' = sqlc.arg(area_id)::uuid::text)
  OR (
    sqlc.arg(area_kind)::text = 'mooring_field'
    AND af.application_id IN (
      SELECT pa.id FROM permit_applications pa WHERE pa.mooring_field_id = sqlc.arg(area_id)::uuid
    )
  )
  OR (
    sqlc.arg(area_kind)::text = 'mooring_field'
    AND af.mooring_id IN (
      SELECT m.id
      FROM moorings m
      JOIN mooring_fields mf ON mf.id = sqlc.arg(area_id)::uuid
      WHERE m.removed_at IS NULL
        AND m.geom IS NOT NULL
        AND NOT ST_IsEmpty(m.geom)
        AND mf.geom IS NOT NULL
        AND NOT ST_IsEmpty(mf.geom)
        AND ST_Covers(mf.geom, m.geom)
    )
  )
)
ORDER BY af.recorded_at DESC, af.id DESC
LIMIT 50;
