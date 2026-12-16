-- CSV export query for the Areas directory (#233).
-- Strict D1 (C) scope: mooring_fields and restricted_areas only.
-- Runs inside WithTenantTx so forced RLS scopes every table to the path-resolved tenant.

-- name: ExportAreasDirectory :many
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
matched AS (
  SELECT e.*
  FROM areas_enriched e
  WHERE (
    sqlc.arg(has_selected_ids)::boolean
    AND e.id = ANY(sqlc.arg(selected_ids)::uuid[])
  ) OR (
    NOT sqlc.arg(has_selected_ids)::boolean
    AND (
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
    AND (
      (sqlc.arg(view_name)::text = 'all' AND NOT e.archived)
      OR (sqlc.arg(view_name)::text = 'mooring_fields' AND NOT e.archived AND e.kind = 'mooring_field')
      OR (sqlc.arg(view_name)::text = 'restricted' AND NOT e.archived AND e.kind = 'restricted_area')
      OR (sqlc.arg(view_name)::text = 'archived' AND e.archived)
    )
  )
)
SELECT
  m.id,
  m.kind,
  m.name,
  m.harbor_name,
  m.has_geometry,
  (m.area_sq_m IS NOT NULL)::boolean AS has_area_sq_m,
  COALESCE(m.area_sq_m, 0)::float8 AS area_sq_m,
  m.archived,
  (m.mooring_count IS NOT NULL)::boolean AS has_mooring_count,
  COALESCE(m.mooring_count, 0)::int AS mooring_count,
  (m.assigned_mooring_count IS NOT NULL)::boolean AS has_assigned_mooring_count,
  COALESCE(m.assigned_mooring_count, 0)::int AS assigned_mooring_count,
  (m.available_mooring_count IS NOT NULL)::boolean AS has_available_mooring_count,
  COALESCE(m.available_mooring_count, 0)::int AS available_mooring_count,
  (m.waitlist_open IS NOT NULL)::boolean AS has_waitlist_open,
  COALESCE(m.waitlist_open, false)::boolean AS waitlist_open,
  (m.waiting_count IS NOT NULL)::boolean AS has_waiting_count,
  COALESCE(m.waiting_count, 0)::int AS waiting_count,
  (depth_agg.min_depth_m IS NOT NULL)::boolean AS has_min_depth_m,
  COALESCE(depth_agg.min_depth_m, 0)::float8 AS min_depth_m,
  (depth_agg.max_depth_m IS NOT NULL)::boolean AS has_max_depth_m,
  COALESCE(depth_agg.max_depth_m, 0)::float8 AS max_depth_m
FROM matched m
LEFT JOIN active_sv sv ON true
LEFT JOIN LATERAL (
  SELECT
    (sv.low_water_offset_m - MAX((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(m.geom, sv.source_srid)))).max))::float8 AS min_depth_m,
    (sv.low_water_offset_m - MIN((ST_SummaryStats(ST_Clip(t.rast, ST_Transform(m.geom, sv.source_srid)))).min))::float8 AS max_depth_m
  FROM depth_raster_tiles t
  WHERE sv.id IS NOT NULL
    AND m.has_geometry
    AND (sv.extent IS NULL OR ST_Intersects(sv.extent, m.geom))
    AND t.survey_id = sv.id
    AND ST_Intersects(t.rast, ST_Transform(m.geom, sv.source_srid))
) depth_agg ON true
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(btrim(m.name), '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN m.name END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(btrim(m.name), '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN m.name END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'asc' THEN m.kind END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(btrim(m.name), '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'desc' THEN m.kind END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'kind' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(btrim(m.name), '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'moorings' AND sqlc.arg(sort_dir)::text = 'asc' THEN m.mooring_count END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'moorings' AND sqlc.arg(sort_dir)::text = 'desc' THEN m.mooring_count END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'waiting' AND sqlc.arg(sort_dir)::text = 'asc' THEN m.waiting_count END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'waiting' AND sqlc.arg(sort_dir)::text = 'desc' THEN m.waiting_count END DESC NULLS LAST,
  LOWER(NULLIF(btrim(m.name), '')) ASC NULLS LAST,
  m.id ASC;
