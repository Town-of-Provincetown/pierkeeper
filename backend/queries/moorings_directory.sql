-- Paged Moorings directory and synced map queries (#247).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the tenant.
-- Fallback inspection cadence matches spatial.DefaultMooringInspectionIntervalMonths = 12.

-- name: CountMooringsDirectoryViews :one
WITH raw_moorings AS (
  SELECT
    m.id,
    m.tenant_id,
    m.geom,
    m.label,
    m.permit_number AS legacy_permit_number,
    m.holder_name AS legacy_holder_name,
    m.vessel_name AS legacy_vessel_name,
    m.physical_state,
    m.owner_user_id,
    m.use_class,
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
),
enriched AS (
  SELECT
    rm.id,
    rm.label,
    mf.id AS field_id,
    COALESCE(mf.name, '')::text AS field_name,
    rm.derived_tenure,
    rm.physical_state,
    NULLIF(btrim(COALESCE(rm.use_class, '')), '')::text AS use_class,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ap.permit_number, rm.legacy_permit_number, '') ELSE '' END::text AS permit_number,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(i.display_name, ''), NULLIF(i.phone, ''), NULLIF(ie.email, ''), NULLIF(rm.legacy_holder_name, ''), '') ELSE '' END::text AS holder_name,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(v.name, ''), NULLIF(rm.legacy_vessel_name, ''), '') ELSE '' END::text AS vessel_name,
    li.id AS latest_inspection_id,
    li.result AS latest_inspection_result,
    CASE WHEN li.inspected_at IS NOT NULL THEN li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12)) ELSE NULL END AS next_inspection_due_at,
    CASE
      WHEN li.id IS NULL THEN 'uninspected'
      WHEN li.result = 'fail' THEN 'failed'
      WHEN li.result = 'needs_work' THEN 'needs_work'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= now() THEN 'overdue'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= (now() + interval '30 days') THEN 'due'
      ELSE 'passed'
    END::text AS inspection_state,
    COALESCE(pc.off_position AND pc.adopted_at IS NULL, false)::boolean AS is_off_position
  FROM raw_moorings rm
  LEFT JOIN harbor_settings hs ON hs.tenant_id = rm.tenant_id
  LEFT JOIN LATERAL (
    SELECT f.id, f.name
    FROM mooring_fields f
    WHERE f.removed_at IS NULL
      AND ST_Covers(f.geom, rm.geom)
    ORDER BY f.created_at ASC, f.id ASC
    LIMIT 1
  ) mf ON true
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
   AND (
     EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = rm.tenant_id AND tvu.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = rm.tenant_id AND pv.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = rm.tenant_id AND pa2.vessel_id = v.id)
   )
  LEFT JOIN LATERAL (
    SELECT mi.id, mi.inspected_at, mi.result
    FROM mooring_inspections mi
    WHERE mi.mooring_id = rm.id
      AND mi.superseded_at IS NULL
    ORDER BY mi.inspected_at DESC, mi.created_at DESC, mi.id DESC
    LIMIT 1
  ) li ON true
  LEFT JOIN LATERAL (
    SELECT c.off_position, c.adopted_at
    FROM mooring_position_checks c
    WHERE c.mooring_id = rm.id
    ORDER BY c.observed_at DESC, c.created_at DESC, c.id DESC
    LIMIT 1
  ) pc ON true
),
filtered_scope AS (
  SELECT *
  FROM enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.field_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (
      sqlc.arg(field_filter)::text = ''
      OR (sqlc.arg(field_filter)::text = 'outside' AND e.field_id IS NULL)
      OR (sqlc.arg(field_filter)::text = 'id' AND e.field_id = sqlc.narg(field_id)::uuid)
    )
    AND (
      sqlc.arg(use_class_filter)::text = ''
      OR (sqlc.arg(use_class_filter)::text = 'unknown' AND e.use_class IS NULL)
      OR (LOWER(COALESCE(e.use_class, '')) = LOWER(sqlc.arg(use_class_filter)::text))
    )
    AND (sqlc.arg(status_filter)::text = '' OR e.derived_tenure = sqlc.arg(status_filter)::text)
    AND (sqlc.arg(physical_state_filter)::text = '' OR e.physical_state = sqlc.arg(physical_state_filter)::text)
    AND (sqlc.arg(inspection_filter)::text = '' OR e.inspection_state = sqlc.arg(inspection_filter)::text)
)
SELECT
  COUNT(*)::bigint AS all_count,
  COUNT(*) FILTER (WHERE derived_tenure = 'assigned')::bigint AS assigned_count,
  COUNT(*) FILTER (WHERE derived_tenure = 'available')::bigint AS available_count,
  COUNT(*) FILTER (WHERE latest_inspection_id IS NULL OR latest_inspection_result <> 'pass' OR (next_inspection_due_at IS NOT NULL AND next_inspection_due_at <= now()))::bigint AS inspection_due_count,
  COUNT(*) FILTER (WHERE is_off_position)::bigint AS off_position_count,
  COUNT(*) FILTER (
    WHERE sqlc.arg(view_name)::text = 'all'
       OR (sqlc.arg(view_name)::text = 'assigned' AND derived_tenure = 'assigned')
       OR (sqlc.arg(view_name)::text = 'available' AND derived_tenure = 'available')
       OR (sqlc.arg(view_name)::text = 'inspection_due' AND (latest_inspection_id IS NULL OR latest_inspection_result <> 'pass' OR (next_inspection_due_at IS NOT NULL AND next_inspection_due_at <= now())))
       OR (sqlc.arg(view_name)::text = 'off_position' AND is_off_position)
  )::bigint AS filtered_total
FROM filtered_scope;

-- name: ListMooringsDirectory :many
WITH active_sv AS (
  SELECT id, source_srid, low_water_offset_m
  FROM depth_surveys
  WHERE removed_at IS NULL
  ORDER BY created_at DESC
  LIMIT 1
),
raw_moorings AS (
  SELECT
    m.id,
    m.tenant_id,
    m.geom,
    ST_AsGeoJSON(m.geom)::text AS geom_json,
    m.reserved_radius_m,
    m.label,
    m.permit_number AS legacy_permit_number,
    m.holder_name AS legacy_holder_name,
    m.vessel_name AS legacy_vessel_name,
    m.vessel_loa_ft AS legacy_vessel_loa_ft,
    m.physical_state,
    m.owner_user_id,
    m.use_class,
    m.season,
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
  WHERE m.removed_at IS NULL
),
enriched AS (
  SELECT
    rm.id,
    rm.label,
    rm.geom_json,
    rm.reserved_radius_m,
    mf.id AS field_id,
    COALESCE(mf.name, '')::text AS field_name,
    rm.derived_tenure,
    rm.physical_state,
    NULLIF(btrim(COALESCE(rm.use_class, '')), '')::text AS use_class,
    NULLIF(btrim(COALESCE(rm.season, '')), '')::text AS season,
    CASE WHEN rm.derived_tenure = 'assigned' THEN u.id ELSE NULL END AS holder_user_id,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(i.display_name, ''), NULLIF(i.phone, ''), NULLIF(ie.email, ''), NULLIF(rm.legacy_holder_name, ''), '') ELSE '' END::text AS holder_name,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(at.permit_id, ap.permit_id) ELSE NULL END AS permit_id,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ap.permit_number, rm.legacy_permit_number, '') ELSE '' END::text AS permit_number,
    CASE WHEN rm.derived_tenure = 'assigned' THEN v.id ELSE NULL END AS vessel_id,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(v.name, ''), NULLIF(rm.legacy_vessel_name, ''), '') ELSE '' END::text AS vessel_name,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(v.length_ft, rm.legacy_vessel_loa_ft) ELSE NULL END AS vessel_loa_ft,
    li.id AS latest_inspection_id,
    li.result AS latest_inspection_result,
    li.inspected_at AS last_inspected_at,
    CASE WHEN li.inspected_at IS NOT NULL THEN li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12)) ELSE NULL END AS next_inspection_due_at,
    (li.id IS NULL OR (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= now())::boolean AS inspection_overdue,
    CASE
      WHEN li.id IS NULL THEN 'uninspected'
      WHEN li.result = 'fail' THEN 'failed'
      WHEN li.result = 'needs_work' THEN 'needs_work'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= now() THEN 'overdue'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= (now() + interval '30 days') THEN 'due'
      ELSE 'passed'
    END::text AS inspection_state,
    COALESCE(pc.off_position AND pc.adopted_at IS NULL, false)::boolean AS is_off_position,
    pc.distance_m AS latest_position_distance_m,
    pc.observed_at AS latest_position_observed_at,
    sd.depth_m AS survey_depth_m,
    rm.measured_depth_m,
    rm.rated_capacity_ft
  FROM raw_moorings rm
  LEFT JOIN harbor_settings hs ON hs.tenant_id = rm.tenant_id
  LEFT JOIN active_sv ON true
  LEFT JOIN LATERAL (
    SELECT (active_sv.low_water_offset_m - ST_Value(t.rast, ST_Transform(rm.geom, active_sv.source_srid)))::float8 AS depth_m
    FROM depth_raster_tiles t
    WHERE t.survey_id = active_sv.id
      AND ST_Intersects(t.rast, ST_Transform(rm.geom, active_sv.source_srid))
    LIMIT 1
  ) sd ON active_sv.id IS NOT NULL
  LEFT JOIN LATERAL (
    SELECT f.id, f.name
    FROM mooring_fields f
    WHERE f.removed_at IS NULL
      AND ST_Covers(f.geom, rm.geom)
    ORDER BY f.created_at ASC, f.id ASC
    LIMIT 1
  ) mf ON true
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
   AND (
     EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = rm.tenant_id AND tvu.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = rm.tenant_id AND pv.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = rm.tenant_id AND pa2.vessel_id = v.id)
   )
  LEFT JOIN LATERAL (
    SELECT mi.id, mi.inspected_at, mi.result
    FROM mooring_inspections mi
    WHERE mi.mooring_id = rm.id
      AND mi.superseded_at IS NULL
    ORDER BY mi.inspected_at DESC, mi.created_at DESC, mi.id DESC
    LIMIT 1
  ) li ON true
  LEFT JOIN LATERAL (
    SELECT c.off_position, c.adopted_at, c.distance_m, c.observed_at
    FROM mooring_position_checks c
    WHERE c.mooring_id = rm.id
    ORDER BY c.observed_at DESC, c.created_at DESC, c.id DESC
    LIMIT 1
  ) pc ON true
),
filtered_scope AS (
  SELECT *
  FROM enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.field_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (
      sqlc.arg(field_filter)::text = ''
      OR (sqlc.arg(field_filter)::text = 'outside' AND e.field_id IS NULL)
      OR (sqlc.arg(field_filter)::text = 'id' AND e.field_id = sqlc.narg(field_id)::uuid)
    )
    AND (
      sqlc.arg(use_class_filter)::text = ''
      OR (sqlc.arg(use_class_filter)::text = 'unknown' AND e.use_class IS NULL)
      OR (LOWER(COALESCE(e.use_class, '')) = LOWER(sqlc.arg(use_class_filter)::text))
    )
    AND (sqlc.arg(status_filter)::text = '' OR e.derived_tenure = sqlc.arg(status_filter)::text)
    AND (sqlc.arg(physical_state_filter)::text = '' OR e.physical_state = sqlc.arg(physical_state_filter)::text)
    AND (sqlc.arg(inspection_filter)::text = '' OR e.inspection_state = sqlc.arg(inspection_filter)::text)
)
SELECT
  id,
  label,
  geom_json,
  reserved_radius_m,
  (field_id IS NOT NULL)::boolean AS has_field_id,
  COALESCE(field_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS field_id,
  field_name,
  derived_tenure,
  physical_state,
  COALESCE(use_class, '')::text AS use_class,
  COALESCE(season, '')::text AS season,
  (holder_user_id IS NOT NULL)::boolean AS has_holder_user_id,
  COALESCE(holder_user_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS holder_user_id,
  holder_name,
  holder_email,
  (permit_id IS NOT NULL)::boolean AS has_permit_id,
  COALESCE(permit_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
  permit_number,
  (vessel_id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(vessel_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  vessel_name,
  (vessel_loa_ft IS NOT NULL)::boolean AS has_vessel_loa_ft,
  COALESCE(vessel_loa_ft, 0)::float8 AS vessel_loa_ft,
  inspection_state,
  last_inspected_at,
  (next_inspection_due_at IS NOT NULL)::boolean AS has_next_inspection_due_at,
  COALESCE(next_inspection_due_at, 'epoch'::timestamptz)::timestamptz AS next_inspection_due_at,
  inspection_overdue,
  is_off_position,
  (latest_position_distance_m IS NOT NULL)::boolean AS has_latest_position_distance_m,
  COALESCE(latest_position_distance_m, 0)::float8 AS latest_position_distance_m,
  latest_position_observed_at,
  (survey_depth_m IS NOT NULL)::boolean AS has_survey_depth_m,
  COALESCE(survey_depth_m, 0)::float8 AS survey_depth_m,
  measured_depth_m,
  rated_capacity_ft
FROM filtered_scope
WHERE sqlc.arg(view_name)::text = 'all'
   OR (sqlc.arg(view_name)::text = 'assigned' AND derived_tenure = 'assigned')
   OR (sqlc.arg(view_name)::text = 'available' AND derived_tenure = 'available')
   OR (sqlc.arg(view_name)::text = 'inspection_due' AND (latest_inspection_id IS NULL OR latest_inspection_result <> 'pass' OR (next_inspection_due_at IS NOT NULL AND next_inspection_due_at <= now())))
   OR (sqlc.arg(view_name)::text = 'off_position' AND is_off_position)
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'label' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(label, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'label' AND sqlc.arg(sort_dir)::text = 'asc' THEN label END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'label' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(label, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'label' AND sqlc.arg(sort_dir)::text = 'desc' THEN label END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(holder_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'asc' THEN NULLIF(holder_name, '') END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(holder_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'desc' THEN NULLIF(holder_name, '') END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(vessel_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'asc' THEN NULLIF(vessel_name, '') END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(vessel_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'desc' THEN NULLIF(vessel_name, '') END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'nextInspection' AND sqlc.arg(sort_dir)::text = 'asc' THEN next_inspection_due_at END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'nextInspection' AND sqlc.arg(sort_dir)::text = 'desc' THEN next_inspection_due_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'depth' AND sqlc.arg(sort_dir)::text = 'asc' THEN COALESCE(survey_depth_m, measured_depth_m) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'depth' AND sqlc.arg(sort_dir)::text = 'desc' THEN COALESCE(survey_depth_m, measured_depth_m) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'ratedCapacity' AND sqlc.arg(sort_dir)::text = 'asc' THEN rated_capacity_ft END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'ratedCapacity' AND sqlc.arg(sort_dir)::text = 'desc' THEN rated_capacity_ft END DESC NULLS LAST,
  id ASC
LIMIT sqlc.arg(limit_rows) OFFSET sqlc.arg(offset_rows);

-- name: ListMooringsDirectoryMap :many
WITH active_sv AS (
  SELECT id, source_srid, low_water_offset_m
  FROM depth_surveys
  WHERE removed_at IS NULL
  ORDER BY created_at DESC
  LIMIT 1
),
raw_moorings AS (
  SELECT
    m.id,
    m.tenant_id,
    m.geom,
    ST_AsGeoJSON(m.geom)::text AS geom_json,
    m.reserved_radius_m,
    m.label,
    m.permit_number AS legacy_permit_number,
    m.holder_name AS legacy_holder_name,
    m.vessel_name AS legacy_vessel_name,
    m.vessel_loa_ft AS legacy_vessel_loa_ft,
    m.physical_state,
    m.owner_user_id,
    m.use_class,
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
  WHERE m.removed_at IS NULL
),
enriched AS (
  SELECT
    rm.id,
    rm.label,
    rm.geom_json,
    rm.reserved_radius_m,
    mf.id AS field_id,
    COALESCE(mf.name, '')::text AS field_name,
    rm.derived_tenure,
    rm.physical_state,
    NULLIF(btrim(COALESCE(rm.use_class, '')), '')::text AS use_class,
    CASE WHEN rm.derived_tenure = 'assigned' THEN u.id ELSE NULL END AS holder_user_id,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(i.display_name, ''), NULLIF(i.phone, ''), NULLIF(ie.email, ''), NULLIF(rm.legacy_holder_name, ''), '') ELSE '' END::text AS holder_name,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ie.email, '') ELSE '' END::text AS holder_email,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(ap.permit_number, rm.legacy_permit_number, '') ELSE '' END::text AS permit_number,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(NULLIF(v.name, ''), NULLIF(rm.legacy_vessel_name, ''), '') ELSE '' END::text AS vessel_name,
    CASE WHEN rm.derived_tenure = 'assigned' THEN COALESCE(v.length_ft, rm.legacy_vessel_loa_ft) ELSE NULL END AS vessel_loa_ft,
    li.id AS latest_inspection_id,
    li.result AS latest_inspection_result,
    CASE WHEN li.inspected_at IS NOT NULL THEN li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12)) ELSE NULL END AS next_inspection_due_at,
    (li.id IS NULL OR (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= now())::boolean AS inspection_overdue,
    CASE
      WHEN li.id IS NULL THEN 'uninspected'
      WHEN li.result = 'fail' THEN 'failed'
      WHEN li.result = 'needs_work' THEN 'needs_work'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= now() THEN 'overdue'
      WHEN (li.inspected_at + make_interval(months => COALESCE(hs.mooring_inspection_interval_months, 12))) <= (now() + interval '30 days') THEN 'due'
      ELSE 'passed'
    END::text AS inspection_state,
    COALESCE(pc.off_position AND pc.adopted_at IS NULL, false)::boolean AS is_off_position,
    sd.depth_m AS survey_depth_m,
    rm.measured_depth_m,
    rm.rated_capacity_ft
  FROM raw_moorings rm
  LEFT JOIN harbor_settings hs ON hs.tenant_id = rm.tenant_id
  LEFT JOIN active_sv ON true
  LEFT JOIN LATERAL (
    SELECT (active_sv.low_water_offset_m - ST_Value(t.rast, ST_Transform(rm.geom, active_sv.source_srid)))::float8 AS depth_m
    FROM depth_raster_tiles t
    WHERE t.survey_id = active_sv.id
      AND ST_Intersects(t.rast, ST_Transform(rm.geom, active_sv.source_srid))
    LIMIT 1
  ) sd ON active_sv.id IS NOT NULL
  LEFT JOIN LATERAL (
    SELECT f.id, f.name
    FROM mooring_fields f
    WHERE f.removed_at IS NULL
      AND ST_Covers(f.geom, rm.geom)
    ORDER BY f.created_at ASC, f.id ASC
    LIMIT 1
  ) mf ON true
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
   AND (
     EXISTS (SELECT 1 FROM tenant_vessel_usage tvu WHERE tvu.tenant_id = rm.tenant_id AND tvu.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_vessels pv WHERE pv.tenant_id = rm.tenant_id AND pv.vessel_id = v.id)
     OR EXISTS (SELECT 1 FROM permit_applications pa2 WHERE pa2.tenant_id = rm.tenant_id AND pa2.vessel_id = v.id)
   )
  LEFT JOIN LATERAL (
    SELECT mi.id, mi.inspected_at, mi.result
    FROM mooring_inspections mi
    WHERE mi.mooring_id = rm.id
      AND mi.superseded_at IS NULL
    ORDER BY mi.inspected_at DESC, mi.created_at DESC, mi.id DESC
    LIMIT 1
  ) li ON true
  LEFT JOIN LATERAL (
    SELECT c.off_position, c.adopted_at
    FROM mooring_position_checks c
    WHERE c.mooring_id = rm.id
    ORDER BY c.observed_at DESC, c.created_at DESC, c.id DESC
    LIMIT 1
  ) pc ON true
),
filtered_scope AS (
  SELECT *
  FROM enriched e
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR e.label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR e.field_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (
      sqlc.arg(field_filter)::text = ''
      OR (sqlc.arg(field_filter)::text = 'outside' AND e.field_id IS NULL)
      OR (sqlc.arg(field_filter)::text = 'id' AND e.field_id = sqlc.narg(field_id)::uuid)
    )
    AND (
      sqlc.arg(use_class_filter)::text = ''
      OR (sqlc.arg(use_class_filter)::text = 'unknown' AND e.use_class IS NULL)
      OR (LOWER(COALESCE(e.use_class, '')) = LOWER(sqlc.arg(use_class_filter)::text))
    )
    AND (sqlc.arg(status_filter)::text = '' OR e.derived_tenure = sqlc.arg(status_filter)::text)
    AND (sqlc.arg(physical_state_filter)::text = '' OR e.physical_state = sqlc.arg(physical_state_filter)::text)
    AND (sqlc.arg(inspection_filter)::text = '' OR e.inspection_state = sqlc.arg(inspection_filter)::text)
),
view_filtered AS (
  SELECT *
  FROM filtered_scope
  WHERE sqlc.arg(view_name)::text = 'all'
     OR (sqlc.arg(view_name)::text = 'assigned' AND derived_tenure = 'assigned')
     OR (sqlc.arg(view_name)::text = 'available' AND derived_tenure = 'available')
     OR (sqlc.arg(view_name)::text = 'inspection_due' AND (latest_inspection_id IS NULL OR latest_inspection_result <> 'pass' OR (next_inspection_due_at IS NOT NULL AND next_inspection_due_at <= now())))
     OR (sqlc.arg(view_name)::text = 'off_position' AND is_off_position)
)
SELECT
  id,
  label,
  geom_json,
  reserved_radius_m,
  (field_id IS NOT NULL)::boolean AS has_field_id,
  COALESCE(field_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS field_id,
  field_name,
  derived_tenure,
  physical_state,
  COALESCE(use_class, '')::text AS use_class,
  (holder_user_id IS NOT NULL)::boolean AS has_holder_user_id,
  COALESCE(holder_user_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS holder_user_id,
  holder_name,
  holder_email,
  permit_number,
  vessel_name,
  (vessel_loa_ft IS NOT NULL)::boolean AS has_vessel_loa_ft,
  COALESCE(vessel_loa_ft, 0)::float8 AS vessel_loa_ft,
  inspection_state,
  (next_inspection_due_at IS NOT NULL)::boolean AS has_next_inspection_due_at,
  COALESCE(next_inspection_due_at, 'epoch'::timestamptz)::timestamptz AS next_inspection_due_at,
  inspection_overdue,
  is_off_position,
  (survey_depth_m IS NOT NULL)::boolean AS has_survey_depth_m,
  COALESCE(survey_depth_m, 0)::float8 AS survey_depth_m,
  measured_depth_m,
  rated_capacity_ft,
  COUNT(*) OVER()::bigint AS total_count
FROM view_filtered
ORDER BY LOWER(NULLIF(label, '')) ASC NULLS LAST, label ASC, id ASC
LIMIT sqlc.arg(cap_limit);

-- name: ListMooringsDirectoryUseClasses :many
SELECT DISTINCT btrim(use_class)::text AS use_class
FROM moorings
WHERE removed_at IS NULL
  AND use_class IS NOT NULL
  AND btrim(use_class) <> ''
ORDER BY use_class ASC;
