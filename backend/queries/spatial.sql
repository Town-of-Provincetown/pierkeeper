-- Spatial queries. Geometry NEVER crosses the sqlc boundary as a Go type:
-- reads use ST_AsGeoJSON(geom)::text, writes use ST_GeomFromGeoJSON(sqlc.arg(...)).
-- All run inside WithTenantTx, so RLS scopes them to the current tenant.

-- name: GetHarborSettings :one
SELECT default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom,
       mooring_swing_allowance_m, depth_safety_margin_m, depth_unit, description, season, vhf_channel,
       mooring_inspection_interval_months, mooring_off_position_tolerance_m
FROM harbor_settings WHERE tenant_id = $1;

-- name: UpdateHarborInspectionSettings :exec
INSERT INTO harbor_settings (tenant_id, mooring_inspection_interval_months, mooring_off_position_tolerance_m, updated_at)
VALUES ($1, sqlc.arg(mooring_inspection_interval_months), sqlc.arg(mooring_off_position_tolerance_m), now())
ON CONFLICT (tenant_id) DO UPDATE SET
  mooring_inspection_interval_months = EXCLUDED.mooring_inspection_interval_months,
  mooring_off_position_tolerance_m   = EXCLUDED.mooring_off_position_tolerance_m,
  updated_at = now();

-- name: UpsertHarborSettings :exec
INSERT INTO harbor_settings (tenant_id, default_reserved_radius_m, ownership_visibility, center_lng, center_lat, default_zoom, mooring_swing_allowance_m, depth_safety_margin_m, depth_unit, description, season, vhf_channel, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.arg(mooring_swing_allowance_m), sqlc.arg(depth_safety_margin_m), sqlc.arg(depth_unit), sqlc.arg(description), sqlc.arg(season), sqlc.arg(vhf_channel), now())
ON CONFLICT (tenant_id) DO UPDATE SET
  default_reserved_radius_m = EXCLUDED.default_reserved_radius_m,
  ownership_visibility      = EXCLUDED.ownership_visibility,
  center_lng = EXCLUDED.center_lng, center_lat = EXCLUDED.center_lat,
  default_zoom = EXCLUDED.default_zoom,
  mooring_swing_allowance_m = EXCLUDED.mooring_swing_allowance_m,
  depth_safety_margin_m = EXCLUDED.depth_safety_margin_m,
  depth_unit = EXCLUDED.depth_unit,
  description = EXCLUDED.description,
  season = EXCLUDED.season,
  vhf_channel = EXCLUDED.vhf_channel, updated_at = now();

-- name: CountWaitlistedApplications :one
SELECT count(*)::int FROM permit_applications WHERE status IN ('waitlisted', 'offered');

-- name: ListHarbors :many
SELECT id, name, ST_AsGeoJSON(geom)::text AS geom_json FROM harbors WHERE removed_at IS NULL ORDER BY created_at;

-- name: ListArchivedHarbors :many
SELECT id, name, ST_AsGeoJSON(geom)::text AS geom_json, removed_at FROM harbors
WHERE removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at;

-- name: CreateHarbor :one
INSERT INTO harbors (tenant_id, name, geom)
VALUES ($1, $2, ST_Multi(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326)))
RETURNING id, name, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: UpdateHarbor :execrows
UPDATE harbors SET
  name = COALESCE(sqlc.narg(name), name),
  geom = CASE WHEN sqlc.narg(geom)::text IS NULL THEN geom
              ELSE ST_Multi(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(geom)), 4326)) END
WHERE id = $1 AND removed_at IS NULL;

-- name: DeleteHarbor :one
UPDATE harbors SET removed_at = now() WHERE id = $1 AND removed_at IS NULL RETURNING id, name;

-- name: GetHarborForRestore :one
SELECT id, name FROM harbors WHERE id = $1 AND removed_at IS NOT NULL FOR UPDATE;

-- name: ActiveHarborNameExists :one
SELECT EXISTS (
  SELECT 1 FROM harbors
  WHERE removed_at IS NULL AND id <> sqlc.arg(id)
    AND btrim(name) <> '' AND lower(btrim(name)) = lower(btrim(sqlc.arg(name)))
)::bool;

-- name: RestoreHarbor :one
UPDATE harbors SET
  removed_at = NULL,
  name       = COALESCE(sqlc.narg(name), name)
WHERE id = sqlc.arg(id) AND removed_at IS NOT NULL
RETURNING id, name, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: GetApprovedWatersGeoJSON :one
SELECT COALESCE(ST_AsGeoJSON(
  CASE WHEN (SELECT count(*) FROM restricted_areas WHERE removed_at IS NULL) = 0
       THEN (SELECT ST_Union(geom) FROM harbors WHERE removed_at IS NULL)
       ELSE ST_Difference((SELECT ST_Union(geom) FROM harbors WHERE removed_at IS NULL), (SELECT ST_Union(geom) FROM restricted_areas WHERE removed_at IS NULL))
  END)::text, '')::text AS geom_json;

-- name: ListRestrictedAreas :many
SELECT id, name, ST_AsGeoJSON(geom)::text AS geom_json FROM restricted_areas WHERE removed_at IS NULL ORDER BY created_at;

-- name: ListArchivedRestrictedAreas :many
SELECT id, name, ST_AsGeoJSON(geom)::text AS geom_json, removed_at FROM restricted_areas
WHERE removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at;

-- name: CreateRestrictedArea :one
INSERT INTO restricted_areas (tenant_id, name, geom)
VALUES ($1, $2, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326))
RETURNING id, name, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: UpdateRestrictedArea :execrows
UPDATE restricted_areas SET
  name = COALESCE(sqlc.narg(name), name),
  geom = COALESCE(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(geom)::text), 4326), geom)
WHERE id = $1 AND removed_at IS NULL;

-- name: DeleteRestrictedArea :one
UPDATE restricted_areas SET removed_at = now() WHERE id = $1 AND removed_at IS NULL RETURNING id, name;

-- name: GetRestrictedAreaForRestore :one
SELECT id, name FROM restricted_areas WHERE id = $1 AND removed_at IS NOT NULL FOR UPDATE;

-- name: ActiveRestrictedAreaNameExists :one
SELECT EXISTS (
  SELECT 1 FROM restricted_areas
  WHERE removed_at IS NULL AND id <> sqlc.arg(id)
    AND btrim(name) <> '' AND lower(btrim(name)) = lower(btrim(sqlc.arg(name)))
)::bool;

-- name: RestoreRestrictedArea :one
UPDATE restricted_areas SET
  removed_at = NULL,
  name       = COALESCE(sqlc.narg(name), name)
WHERE id = sqlc.arg(id) AND removed_at IS NOT NULL
RETURNING id, name, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: ListMooringFields :many
SELECT id, name, waitlist_open, ST_AsGeoJSON(geom)::text AS geom_json FROM mooring_fields WHERE removed_at IS NULL ORDER BY created_at;

-- name: ListArchivedMooringFields :many
SELECT id, name, waitlist_open, ST_AsGeoJSON(geom)::text AS geom_json, removed_at FROM mooring_fields
WHERE removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at;

-- name: CreateMooringField :one
INSERT INTO mooring_fields (tenant_id, name, geom, waitlist_open)
VALUES ($1, $2, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326), sqlc.arg(waitlist_open)::boolean)
RETURNING id, name, waitlist_open, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: UpdateMooringField :execrows
UPDATE mooring_fields SET
  name = COALESCE(sqlc.narg(name), name),
  geom = COALESCE(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(geom)::text), 4326), geom),
  waitlist_open = COALESCE(sqlc.narg(waitlist_open)::boolean, waitlist_open)
WHERE id = $1 AND removed_at IS NULL;

-- name: DeleteMooringField :one
UPDATE mooring_fields SET removed_at = now() WHERE id = $1 AND removed_at IS NULL RETURNING id, name;

-- name: GetMooringFieldForRestore :one
SELECT id, name FROM mooring_fields WHERE id = $1 AND removed_at IS NOT NULL FOR UPDATE;

-- name: ActiveMooringFieldNameExists :one
SELECT EXISTS (
  SELECT 1 FROM mooring_fields
  WHERE removed_at IS NULL AND id <> sqlc.arg(id)
    AND btrim(name) <> '' AND lower(btrim(name)) = lower(btrim(sqlc.arg(name)))
)::bool;

-- name: RestoreMooringField :one
UPDATE mooring_fields SET
  removed_at = NULL,
  name       = COALESCE(sqlc.narg(name), name)
WHERE id = sqlc.arg(id) AND removed_at IS NOT NULL
RETURNING id, name, waitlist_open, ST_AsGeoJSON(geom)::text AS geom_json;

-- name: GetActiveMooringField :one
SELECT id, name, waitlist_open FROM mooring_fields WHERE id = $1 AND removed_at IS NULL;

-- name: FieldContainingMooring :one
SELECT f.id
FROM mooring_fields f
JOIN moorings m ON m.id = $1 AND m.tenant_id = f.tenant_id
WHERE f.removed_at IS NULL AND ST_Covers(f.geom, m.geom)
ORDER BY f.created_at
LIMIT 1;

-- name: CountWaitingByMooringField :many
SELECT mooring_field_id, COUNT(*)::int AS waiting_count
FROM permit_applications
WHERE status IN ('waitlisted', 'offered') AND mooring_field_id IS NOT NULL
GROUP BY mooring_field_id;

-- name: ListMoorings :many
-- Active moorings across all tenure statuses and physical states. Used by the admin harbor
-- editor and admin /map reads.
SELECT m.id, ST_AsGeoJSON(m.geom)::text AS geom_json, m.reserved_radius_m, m.status,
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
       END)::text AS derived_tenure,
       m.physical_state, m.owner_user_id, m.label, m.permit_number, m.holder_name,
       m.vessel_name, m.vessel_type, m.vessel_loa_ft,
       m.use_class, m.season, m.rated_capacity_ft,
       m.transient_use, m.measured_depth_m, m.shallowest_swing_depth_m, m.field_values,
       COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name, ie.email AS owner_email
FROM moorings m
  LEFT JOIN users u ON u.id = m.owner_user_id
  LEFT JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.removed_at IS NULL
ORDER BY m.created_at;

-- name: ListArchivedMoorings :many
SELECT m.id, ST_AsGeoJSON(m.geom)::text AS geom_json, m.reserved_radius_m, m.status,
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
       END)::text AS derived_tenure,
       m.physical_state, m.owner_user_id, m.label, m.permit_number, m.holder_name,
       m.vessel_name, m.vessel_type, m.vessel_loa_ft,
       m.use_class, m.season, m.rated_capacity_ft,
       m.transient_use, m.measured_depth_m, m.shallowest_swing_depth_m, m.field_values,
       m.removed_at
FROM moorings m
WHERE m.removed_at IS NOT NULL
ORDER BY m.removed_at DESC, m.created_at;

-- name: GetMooring :one
SELECT m.id, ST_AsGeoJSON(m.geom)::text AS geom_json, m.reserved_radius_m, m.status,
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
       END)::text AS derived_tenure,
       m.physical_state, m.owner_user_id, m.label, m.permit_number, m.holder_name,
       m.vessel_name, m.vessel_type, m.vessel_loa_ft,
       m.use_class, m.season, m.rated_capacity_ft,
       m.transient_use, m.measured_depth_m, m.shallowest_swing_depth_m, m.field_values,
       COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name, ie.email AS owner_email
FROM moorings m
  LEFT JOIN users u ON u.id = m.owner_user_id
  LEFT JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.id = $1 AND m.removed_at IS NULL;

-- name: ListPublicMoorings :many
-- The public-map mooring read: keeps expired, removed, and derelict moorings visible on the
-- visitor map alongside active and available moorings (while hiding soft-deleted records).
SELECT m.id, ST_AsGeoJSON(m.geom)::text AS geom_json, m.reserved_radius_m, m.status,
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
       END)::text AS derived_tenure,
       m.physical_state, m.owner_user_id, m.label, m.permit_number, m.holder_name,
       m.vessel_name, m.vessel_type, m.vessel_loa_ft,
       m.use_class, m.season, m.rated_capacity_ft,
       m.transient_use, m.measured_depth_m, m.shallowest_swing_depth_m, m.field_values,
       COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name, ie.email AS owner_email
FROM moorings m
  LEFT JOIN users u ON u.id = m.owner_user_id
  LEFT JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE m.removed_at IS NULL
ORDER BY m.created_at;

-- name: CreateMooring :one
INSERT INTO moorings (
  tenant_id, geom, reserved_radius_m, status, physical_state, owner_user_id, label,
  use_class, season, rated_capacity_ft, transient_use, measured_depth_m, shallowest_swing_depth_m, field_values
)
VALUES (
  $1, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326), $2, $3,
  COALESCE(NULLIF(sqlc.arg(physical_state)::text, ''), 'unknown'),
  $4, $5,
  sqlc.narg(use_class),
  sqlc.narg(season),
  sqlc.narg(rated_capacity_ft),
  sqlc.narg(transient_use),
  sqlc.narg(measured_depth_m),
  sqlc.narg(shallowest_swing_depth_m),
  COALESCE(sqlc.narg(field_values)::jsonb, '{}'::jsonb)
)
RETURNING id, ST_AsGeoJSON(geom)::text AS geom_json, reserved_radius_m, status, physical_state,
          owner_user_id, label, use_class, season, rated_capacity_ft,
          transient_use, measured_depth_m, shallowest_swing_depth_m, field_values;

-- name: UpdateMooring :execrows
UPDATE moorings SET
  geom                     = COALESCE(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(geom)::text), 4326), geom),
  reserved_radius_m        = CASE WHEN sqlc.arg(clear_reserved_radius_m)::boolean THEN NULL ELSE COALESCE(sqlc.narg(reserved_radius_m), reserved_radius_m) END,
  physical_state           = COALESCE(sqlc.narg(physical_state), physical_state),
  owner_user_id            = COALESCE(sqlc.narg(owner_user_id), owner_user_id),
  label                    = COALESCE(sqlc.narg(label), label),
  use_class                = CASE WHEN sqlc.arg(clear_use_class)::boolean THEN NULL ELSE COALESCE(sqlc.narg(use_class), use_class) END,
  season                   = CASE WHEN sqlc.arg(clear_season)::boolean THEN NULL ELSE COALESCE(sqlc.narg(season), season) END,
  rated_capacity_ft        = CASE WHEN sqlc.arg(clear_rated_capacity_ft)::boolean THEN NULL ELSE COALESCE(sqlc.narg(rated_capacity_ft), rated_capacity_ft) END,
  transient_use            = CASE WHEN sqlc.arg(clear_transient_use)::boolean THEN NULL ELSE COALESCE(sqlc.narg(transient_use), transient_use) END,
  measured_depth_m         = CASE WHEN sqlc.arg(clear_measured_depth_m)::boolean THEN NULL ELSE COALESCE(sqlc.narg(measured_depth_m), measured_depth_m) END,
  shallowest_swing_depth_m = CASE WHEN sqlc.arg(clear_shallowest_swing_depth_m)::boolean THEN NULL ELSE COALESCE(sqlc.narg(shallowest_swing_depth_m), shallowest_swing_depth_m) END,
  field_values             = COALESCE(sqlc.narg(field_values)::jsonb, field_values)
WHERE id = $1 AND removed_at IS NULL;

-- name: SetMooringMeasuredDepth :execrows
UPDATE moorings
SET measured_depth_m = sqlc.narg(measured_depth_m)
WHERE id = sqlc.arg(id) AND removed_at IS NULL;

-- name: DeleteMooring :one
UPDATE moorings SET removed_at = now() WHERE id = $1 AND removed_at IS NULL RETURNING id, label;

-- name: GetMooringForRestore :one
SELECT id, label FROM moorings WHERE id = $1 AND removed_at IS NOT NULL FOR UPDATE;

-- name: ActiveMooringLabelExists :one
SELECT EXISTS (
  SELECT 1 FROM moorings
  WHERE removed_at IS NULL AND id <> sqlc.arg(id)
    AND btrim(label) <> '' AND lower(btrim(label)) = lower(btrim(sqlc.arg(label)))
)::bool;

-- name: RestoreMooring :one
UPDATE moorings SET
  removed_at = NULL,
  status     = CASE WHEN status = 'applied_for' THEN 'available' ELSE status END,
  label      = COALESCE(sqlc.narg(label), label)
WHERE id = sqlc.arg(id) AND removed_at IS NOT NULL
RETURNING id, ST_AsGeoJSON(geom)::text AS geom_json, reserved_radius_m, status, physical_state,
          owner_user_id, label, use_class, season, rated_capacity_ft,
          transient_use, measured_depth_m, shallowest_swing_depth_m, field_values;

-- name: CountMoorings :one
SELECT COUNT(*) FROM moorings WHERE removed_at IS NULL;

-- name: ValidateMooringPoint :one
-- Authoritative placement check. The MOORING FIELD is the placement gate: a point is
-- placeable iff inside some field, the block (and, when sized, its swing circle) clears
-- every restricted area, the candidate's swing circle doesn't overlap any existing
-- mooring's circle, and the swing circle isn't too shallow for the candidate's draft.
-- candidate_radius is the applicant's swing radius in meters (0 = the legacy point-only
-- check; passing 0 is bit-identical to the pre-swing-circle behavior — the restricted
-- check keeps the planar ST_Intersects gate and only OR-s the geography circle term when
-- radius>0). candidate_draft_m is the candidate vessel's draft in meters (0 = no draft
-- check). exclude_mooring_id (nullable) is excluded from the too_close term — at grant/propose
-- the application's OWN applied_for mooring sits at the point, so it must not self-conflict;
-- NULL excludes nothing (every other caller passes NULL). RLS scopes all tables to the tenant.
--
-- DEPTH (safety-critical): the raster stores NAVD88 elevations (negative-down).
-- Conservative low-water depth = low_water_offset_m − elevation. The boat sweeps a swing
-- circle of radius candidate_radius; the SHALLOWEST water it sweeps = the MAX elevation
-- over the circle, so min_depth_m = low_water_offset_m − max_elevation_over_circle and
-- too_shallow := (candidate_draft_m + depth_safety_margin_m) > min_depth_m. INVARIANT: at
-- candidate_radius=0 OR no survey, the `shallow` CTE yields no rows ⇒ max_elev NULL ⇒
-- too_shallow=false + min_depth_m=NULL with NO raster work, so existing draft-0 callers are
-- bit-identical and the other 3 booleans are unchanged.
WITH p AS (SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(point)), 4326) AS geom),
     s AS (SELECT COALESCE(MAX(default_reserved_radius_m), 15) AS def,
                  COALESCE(MAX(depth_safety_margin_m), 0.5) AS def_margin FROM harbor_settings),
     sv AS (SELECT id, source_srid, low_water_offset_m FROM depth_surveys WHERE removed_at IS NULL ORDER BY created_at DESC LIMIT 1),
     shallow AS (
       SELECT (ST_SummaryStats(ST_Union(ST_Clip(t.rast,
                 ST_Buffer(ST_Transform(p.geom, (SELECT source_srid FROM sv)), sqlc.arg(candidate_radius)::float8))))).max AS max_elev
       FROM depth_raster_tiles t, p
       WHERE EXISTS (SELECT 1 FROM sv)
         AND sqlc.arg(candidate_radius)::float8 > 0
         AND t.survey_id = (SELECT id FROM sv)
         AND ST_Intersects(t.rast, ST_Buffer(ST_Transform(p.geom, (SELECT source_srid FROM sv)), sqlc.arg(candidate_radius)::float8))
     ),
     depth AS (
       SELECT (sv.low_water_offset_m - shallow.max_elev)::float8 AS min_depth_m
       FROM sv, shallow WHERE shallow.max_elev IS NOT NULL
     )
SELECT
  COALESCE((SELECT bool_or(ST_Covers(f.geom, p.geom)) FROM mooring_fields f, p WHERE f.removed_at IS NULL), false)::boolean AS in_mooring_field,
  COALESCE((SELECT bool_or(
      ST_Intersects(r.geom, p.geom)
      OR (sqlc.arg(candidate_radius)::float8 > 0
          AND ST_DWithin(r.geom::geography, p.geom::geography, sqlc.arg(candidate_radius)::float8))
    ) FROM restricted_areas r, p WHERE r.removed_at IS NULL), false)::boolean AS in_restricted,
  COALESCE((SELECT bool_or(ST_DWithin(m.geom::geography, p.geom::geography,
            sqlc.arg(candidate_radius)::float8 + COALESCE(m.reserved_radius_m, (SELECT def FROM s))))
            FROM moorings m, p
            WHERE m.removed_at IS NULL
              AND (sqlc.narg(exclude_mooring_id)::uuid IS NULL
                   OR m.id <> sqlc.narg(exclude_mooring_id)::uuid)), false)::boolean AS too_close,
  CASE WHEN sqlc.arg(candidate_draft_m)::float8 > 0 AND depth.min_depth_m IS NOT NULL
      THEN ((SELECT def_margin FROM s) + sqlc.arg(candidate_draft_m)::float8) > depth.min_depth_m
      ELSE false END::boolean AS too_shallow,
  depth.min_depth_m AS min_depth_m
FROM (SELECT 1) AS _one
LEFT JOIN depth ON true;

-- name: FieldContainingPoint :one
-- The mooring field that contains the point (oldest wins on overlap), or no row when the
-- point is outside every field. Run together with ValidateMooringPoint so Submit/grant can
-- store the resolved field id on the application. RLS scopes mooring_fields to the tenant.
SELECT id FROM mooring_fields
WHERE removed_at IS NULL
  AND ST_Covers(geom, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(point)), 4326))
ORDER BY created_at LIMIT 1;

-- name: DepthAtPoint :one
-- Surveyed depth-below-MLLW (meters) at a single 4326 point, for the live hover readout.
-- Same safety-critical convention as ValidateMooringPoint: depth = low_water_offset_m −
-- elevation (the raster stores NAVD88 elevations, negative-down). The point is transformed
-- into the survey's native CRS and sampled with ST_Value over the covering tile
-- (exclude_nodata_value defaults true → NODATA returns NULL). Returns no row when there's no
-- survey, and depth_m NULL when the point is off-coverage / NODATA. RLS scopes both tables.
-- STRUCTURE (do not "simplify" to `FROM sv, p LEFT JOIN tiles t ON … sv … p …`): the comma
-- (implicit CROSS JOIN) puts sv/p out of scope in the explicit LEFT JOIN's ON clause (Postgres
-- "invalid reference to FROM-clause entry"), and folding the sample into a single non-LEFT-JOIN
-- select makes sqlc infer depth_m as NON-nullable (breaking the off-coverage NULL scan). The `d`
-- CTE (explicit CROSS JOIN, then LEFT JOIN to tiles) keeps sv/p in scope AND yields a nullable
-- depth_m; the outer `sv LEFT JOIN d` reduces to ErrNoRows when sv is empty (no survey).
WITH p AS (SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(point)), 4326) AS geom),
     sv AS (SELECT id, source_srid, low_water_offset_m FROM depth_surveys WHERE removed_at IS NULL ORDER BY created_at DESC LIMIT 1),
     d AS (
       SELECT (sv.low_water_offset_m - ST_Value(t.rast,
                 ST_Transform(p.geom, sv.source_srid)))::float8 AS depth_m
       FROM (sv CROSS JOIN p)
       LEFT JOIN depth_raster_tiles t
         ON t.survey_id = sv.id
         AND ST_Intersects(t.rast, ST_Transform(p.geom, sv.source_srid))
       LIMIT 1
     )
SELECT d.depth_m AS depth_m FROM sv LEFT JOIN d ON true LIMIT 1;

-- name: ListTenantUsersForPicker :many
SELECT u.id, COALESCE(ie.email, '')::text AS email, i.display_name FROM users u
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.status = 'active' ORDER BY ie.email;

-- ---------- depth surveys (in-DB GeoTIFF ingest via postgis_raster / GDAL) ----------
-- The raster never crosses the sqlc boundary as a Go type: uploaded GeoTIFF bytes go IN as
-- bytea, and only scalars/text come OUT (every returned column is explicitly cast). All
-- ST_FromGDALRaster work happens in the DB (GDAL lives in the DB, not the Go server).

-- name: SetDepthIngestTimeout :exec
SET LOCAL statement_timeout = '120s';

-- name: GdalRasterMeta :one
-- Metadata of the uploaded raster: SRID, dimensions, and (square) pixel size in CRS units.
SELECT ST_SRID(r)::int                          AS srid,
       ST_Width(r)::int                          AS width,
       ST_Height(r)::int                         AS height,
       abs((ST_MetaData(r)).scalex)::float8      AS pixel_size
FROM ST_FromGDALRaster(sqlc.arg(data)::bytea) r;

-- name: GdalRasterSummary :one
-- Min/max valid-pixel value (NAVD88 elevations, negative-down) of the uploaded raster.
SELECT (ss).min::float8 AS min_elev, (ss).max::float8 AS max_elev
FROM (SELECT ST_SummaryStats(r) ss FROM ST_FromGDALRaster(sqlc.arg(data)::bytea) r) t;

-- name: GdalRasterExtentGeoJSON :one
-- Extent of the uploaded raster as a 4326 GeoJSON polygon.
SELECT ST_AsGeoJSON(ST_Transform(ST_Envelope(r), 4326))::text AS geom_json
FROM ST_FromGDALRaster(sqlc.arg(data)::bytea) r;

-- name: DeleteDepthSurveysForTenant :exec
-- One active survey per tenant: soft-delete any active survey (preserving tiles for restore).
UPDATE depth_surveys SET removed_at = now() WHERE tenant_id = $1 AND removed_at IS NULL;

-- name: SoftDeleteOtherDepthSurveysForTenant :exec
UPDATE depth_surveys SET removed_at = now() WHERE tenant_id = $1 AND removed_at IS NULL AND id <> $2;

-- name: InsertDepthSurvey :one
INSERT INTO depth_surveys (
  tenant_id, name, source_srid, vertical_datum, low_water_offset_m,
  pixel_size_m, min_depth_m, max_depth_m, extent
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8,
  ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(extent)), 4326)
)
RETURNING id, created_at;

-- name: TileDepthSurvey :exec
-- Tile the uploaded raster into 128x128 chunks under the survey (all in the DB).
INSERT INTO depth_raster_tiles (tenant_id, survey_id, rast)
SELECT $1, $2, ST_Tile(ST_FromGDALRaster(sqlc.arg(data)::bytea), 128, 128);

-- name: GetDepthSurveyForTenant :one
SELECT id, name, source_srid, vertical_datum, low_water_offset_m,
       pixel_size_m, min_depth_m, max_depth_m,
       COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, created_at
FROM depth_surveys WHERE tenant_id = $1 AND removed_at IS NULL
ORDER BY created_at DESC LIMIT 1;

-- name: ListArchivedDepthSurveys :many
SELECT id, name, source_srid, vertical_datum, low_water_offset_m,
       pixel_size_m, min_depth_m, max_depth_m,
       COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, created_at, removed_at
FROM depth_surveys WHERE tenant_id = $1 AND removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at DESC, id;

-- name: RestoreDepthSurvey :one
UPDATE depth_surveys SET removed_at = NULL
WHERE id = $1 AND tenant_id = $2 AND removed_at IS NOT NULL
RETURNING id, name, source_srid, vertical_datum, low_water_offset_m,
          pixel_size_m, min_depth_m, max_depth_m,
          COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, created_at;

-- name: DepthTileHasContent :one
-- Cheap guard: does ANY of the active survey's raster tiles intersect this 3857 tile envelope
-- (after transforming it into the survey's native CRS)? The renderer skips ST_AsPNG when false
-- (the clip would be NULL ⇒ ST_AsPNG errors), returning a 204.
WITH env AS (SELECT ST_TileEnvelope(sqlc.arg(z)::int, sqlc.arg(x)::int, sqlc.arg(y)::int) AS e3857),
     env_native AS (SELECT ST_Transform((SELECT e3857 FROM env), sqlc.arg(srid)::int) AS en)
SELECT EXISTS(
         SELECT 1 FROM depth_raster_tiles t
         JOIN depth_surveys s ON s.id = t.survey_id AND s.removed_at IS NULL
         WHERE t.survey_id = sqlc.arg(survey_id)
           AND ST_Intersects(t.rast, (SELECT en FROM env_native))
       )::bool AS has_content;

-- NOTE: depth tiles are no longer rendered in SQL. The DB does geospatial-only work and Go
-- composites the styling (non-linear color ramp + hillshade + intertidal crosshatch). The
-- elevation grid is dumped by the raw depthElevationDumpSQL in internal/spatial/service.go
-- (ST_DumpValues returns a double precision[][] that sqlc can't model). DepthTileHasContent
-- (above) still guards the 204 case.

-- ---------- sonar imagery (display-only RGB backdrop) ----------
-- A per-tenant uploaded side-scan sonar mosaic (3-band RGB), rendered as a map backdrop. Parallel
-- to the depth survey but display-only (no colormap, no depth range, doesn't feed validation). The
-- shared GdalRasterMeta/GdalRasterExtentGeoJSON/SetDepthIngestTimeout queries are reused by ingest.

-- name: SonarNoData :one
-- Band-1 NODATA of the uploaded raster (NULL when the source declares none). Diagnostic at ingest;
-- the render recomputes transparency from coverage, so this value is not persisted.
SELECT ST_BandNoDataValue(ST_FromGDALRaster(sqlc.arg(data)::bytea), 1)::float8 AS nodata;

-- name: DeleteSonarSurveysForTenant :exec
-- One active sonar survey per tenant: soft-delete any active one (preserving tiles for restore).
UPDATE sonar_surveys SET removed_at = now() WHERE tenant_id = $1 AND active AND removed_at IS NULL;

-- name: SoftDeleteOtherSonarSurveysForTenant :exec
UPDATE sonar_surveys SET removed_at = now() WHERE tenant_id = $1 AND active AND removed_at IS NULL AND id <> $2;

-- name: InsertSonarSurvey :one
INSERT INTO sonar_surveys (tenant_id, name, source_srid, extent)
VALUES ($1, $2, $3, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(extent)), 4326))
RETURNING id, created_at;

-- name: DeleteInactiveSonarSurveys :exec
-- Clear any leftover inactive survey (from a prior failed/interrupted async ingest) before
-- starting a new one. The current ACTIVE survey stays visible during the new windowed ingest.
DELETE FROM sonar_surveys WHERE active = false;

-- name: InsertSonarSurveyInactive :one
-- Create a survey hidden from the map; the windowed ingest tiles into it, then flips it active.
-- base_pixel_size_m is the full-res source pixel size (drives overview selection at render).
INSERT INTO sonar_surveys (tenant_id, name, source_srid, extent, base_pixel_size_m, active)
VALUES ($1, $2, $3, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(extent)), 4326), sqlc.arg(base_pixel_size_m), false)
RETURNING id, created_at;

-- name: DeleteSonarSurveysExcept :exec
-- On successful windowed ingest: soft-delete every active survey except the freshly-built one.
UPDATE sonar_surveys SET removed_at = now() WHERE id <> $1 AND active AND removed_at IS NULL;

-- name: ActivateSonarSurvey :exec
UPDATE sonar_surveys SET active = true WHERE id = $1;

-- name: DeleteSonarSurveyByID :exec
DELETE FROM sonar_surveys WHERE id = $1;

-- name: TileSonarSurvey :exec
-- Tile a (possibly downsampled) RGB raster into 128x128 chunks under the survey at the given
-- overview factor (1 = full res; 4/16/64 = coarser pyramid levels), native CRS, all in DB.
INSERT INTO sonar_raster_tiles (tenant_id, survey_id, rast, overview)
SELECT $1, $2, ST_Tile(ST_FromGDALRaster(sqlc.arg(data)::bytea), 128, 128), sqlc.arg(overview);

-- name: GetSonarSurveyForTenant :one
-- The tenant's ACTIVE sonar survey (an inactive or archived one must stay hidden).
SELECT id, name, source_srid,
       COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, base_pixel_size_m, created_at
FROM sonar_surveys WHERE tenant_id = $1 AND active AND removed_at IS NULL
ORDER BY created_at DESC LIMIT 1;

-- name: ListArchivedSonarSurveys :many
SELECT id, name, source_srid,
       COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, base_pixel_size_m, created_at, removed_at
FROM sonar_surveys WHERE tenant_id = $1 AND active AND removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at DESC, id;

-- name: RestoreSonarSurvey :one
UPDATE sonar_surveys SET removed_at = NULL
WHERE id = $1 AND tenant_id = $2 AND active AND removed_at IS NOT NULL
RETURNING id, name, source_srid,
          COALESCE(ST_AsGeoJSON(extent)::text, '')::text AS extent_json, base_pixel_size_m, created_at;

-- name: ListSonarOverviews :many
-- The overview factors actually present for the tenant's ACTIVE survey (so render selection
-- clamps to what was ingested — e.g. a sync/test ingest has only level 1). Ascending.
SELECT DISTINCT t.overview FROM sonar_raster_tiles t
  JOIN sonar_surveys s ON s.id = t.survey_id AND s.active AND s.removed_at IS NULL
ORDER BY t.overview;

-- name: SonarTileHasContent :one
-- Cheap guard: does ANY of the tenant's ACTIVE sonar tiles AT THE CHOSEN OVERVIEW intersect this
-- 3857 tile envelope (after transforming it into the survey's native CRS)? The renderer skips
-- ST_AsPNG when false (the clip would be NULL ⇒ ST_AsPNG errors), returning a 204. Joins
-- sonar_surveys so a survey still being built (inactive) or archived never renders.
WITH env AS (SELECT ST_TileEnvelope(sqlc.arg(z)::int, sqlc.arg(x)::int, sqlc.arg(y)::int) AS e3857),
     env_native AS (SELECT ST_Transform((SELECT e3857 FROM env), sqlc.arg(srid)::int) AS en)
SELECT EXISTS(
         SELECT 1 FROM sonar_raster_tiles t
         JOIN sonar_surveys s ON s.id = t.survey_id AND s.active AND s.removed_at IS NULL
         WHERE t.overview = sqlc.arg(overview)
           AND ST_Intersects(t.rast, (SELECT en FROM env_native))
       )::bool AS has_content;

-- name: RenderSonarTile :one
-- Render one RGBA XYZ PNG tile (z/x/y, web-mercator) from the tenant's sonar raster tiles. Like
-- the depth render's clip→reproject→resample→FIRST-extent scaffolding, but emits raw RGB + a
-- coverage alpha instead of a colormap: clip+union all 3 bands of the native tiles intersecting the
-- tile envelope, reproject to 3857, resample onto a 256x256 grid aligned to the tile, expand each
-- band onto a full-tile all-nodata reference (extenttype 'FIRST', nodata1expr '[rast2]' so COVERED
-- cells pass through and UNCOVERED cells → 0/black, hidden by alpha), build a binary alpha band
-- (255 covered / 0 uncovered) straight from coverage, and ST_AsPNG the resulting RGBA. The clip is
-- NULL when no tiles intersect; ST_AsPNG would error on NULL, so the service guards that case BEFORE
-- calling this query (SonarTileHasContent) and the HAVING returns 0 rows → pgx.ErrNoRows otherwise.
WITH env AS (
       SELECT ST_TileEnvelope(sqlc.arg(z)::int, sqlc.arg(x)::int, sqlc.arg(y)::int) AS e3857
     ),
     bounds AS (
       SELECT ST_XMin(e3857) AS xmin, ST_YMin(e3857) AS ymin,
              ST_XMax(e3857) AS xmax, ST_YMax(e3857) AS ymax, e3857
       FROM env
     ),
     ref AS (
       SELECT ST_AddBand(
                ST_MakeEmptyRaster(256, 256, b.xmin, b.ymax,
                                   (b.xmax - b.xmin) / 256.0, -((b.ymax - b.ymin) / 256.0),
                                   0, 0, 3857),
                ARRAY[ROW(1,'8BUI',0,0)::addbandarg, ROW(2,'8BUI',0,0)::addbandarg, ROW(3,'8BUI',0,0)::addbandarg]
              ) AS rast
       FROM bounds b
     ),
     env_native AS (
       SELECT ST_Transform((SELECT e3857 FROM bounds), sqlc.arg(srid)::int) AS en
     ),
     clipped AS (
       SELECT ST_Union(t.rast, ARRAY[ROW(1,'LAST')::unionarg, ROW(2,'LAST')::unionarg, ROW(3,'LAST')::unionarg]) AS rast
       FROM sonar_raster_tiles t
       JOIN sonar_surveys s ON s.id = t.survey_id AND s.active AND s.removed_at IS NULL
       WHERE t.overview = sqlc.arg(overview)
         AND ST_Intersects(t.rast, (SELECT en FROM env_native))
       HAVING ST_Union(t.rast, ARRAY[ROW(1,'LAST')::unionarg]) IS NOT NULL
     ),
     aligned AS (
       SELECT ST_Resample(ST_Transform((SELECT rast FROM clipped), 3857), (SELECT rast FROM ref)) AS rast
     ),
     rgb AS (
       SELECT ST_AddBand(ST_AddBand(
                ST_MapAlgebra((SELECT rast FROM ref),1,(SELECT rast FROM aligned),1,'[rast2]'::text,'8BUI'::text,'FIRST'::text,'[rast2]'::text,'0'::text,0::float8),
                ST_MapAlgebra((SELECT rast FROM ref),2,(SELECT rast FROM aligned),2,'[rast2]'::text,'8BUI'::text,'FIRST'::text,'[rast2]'::text,'0'::text,0::float8)),
                ST_MapAlgebra((SELECT rast FROM ref),3,(SELECT rast FROM aligned),3,'[rast2]'::text,'8BUI'::text,'FIRST'::text,'[rast2]'::text,'0'::text,0::float8)) AS rast
     ),
     alpha AS (
       SELECT ST_MapAlgebra((SELECT rast FROM ref),1,(SELECT rast FROM aligned),1,'255'::text,'8BUI'::text,'FIRST'::text,'255'::text,'0'::text,0::float8) AS a
     )
SELECT ST_AsPNG(ST_AddBand((SELECT rast FROM rgb), (SELECT a FROM alpha)))::bytea AS png;

-- ---------- survey vector display layers (eelgrass / mooring blocks) ----------
-- Display-only GeoJSON imported from a GIS survey (NOT placement gates). A FeatureCollection
-- from a GIS export may carry a native CRS (e.g. EPSG:6348 UTM metres); ST_GeomFromGeoJSON sets
-- the SRID from the crs member, so the ingest reprojects to 4326 rather than RELABELING UTM
-- metres as degrees (which would dump features near 0,0). When no crs member is present,
-- ST_GeomFromGeoJSON defaults to 4326 (GeoJSON is WGS84 by spec); a raw geometry with no SRID
-- (srid 0) is labeled 4326 as-is.

-- name: InsertSurveyFeature :exec
INSERT INTO survey_vector_features (tenant_id, kind, geom, properties)
VALUES ($1, sqlc.arg(kind),
  CASE ST_SRID(ST_GeomFromGeoJSON(sqlc.arg(geom)))
    WHEN 0    THEN ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326)
    WHEN 4326 THEN ST_GeomFromGeoJSON(sqlc.arg(geom))
    ELSE           ST_Transform(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326)
  END,
  sqlc.arg(properties)::jsonb);

-- name: DeleteSurveyFeaturesByKind :exec
UPDATE survey_vector_features SET removed_at = now()
WHERE tenant_id = $1 AND kind = sqlc.arg(kind) AND removed_at IS NULL;

-- name: ListSurveyFeaturesByKind :many
SELECT id, ST_AsGeoJSON(geom)::text AS geom_json, properties
FROM survey_vector_features
WHERE kind = sqlc.arg(kind) AND removed_at IS NULL
ORDER BY created_at;

-- name: ListArchivedSurveyLayers :many
SELECT kind, count(*)::int AS feature_count, removed_at
FROM survey_vector_features
WHERE tenant_id = $1 AND removed_at IS NOT NULL
GROUP BY kind, removed_at
ORDER BY removed_at DESC, kind;

-- name: LatestArchivedSurveyLayerTime :one
SELECT removed_at
FROM survey_vector_features
WHERE tenant_id = $1 AND kind = sqlc.arg(kind) AND removed_at IS NOT NULL
ORDER BY removed_at DESC
LIMIT 1;

-- name: CountArchivedSurveyLayerAt :one
SELECT count(*)::int
FROM survey_vector_features
WHERE tenant_id = $1 AND kind = sqlc.arg(kind) AND removed_at = sqlc.arg(removed_at);

-- name: RestoreSurveyLayerAt :execrows
UPDATE survey_vector_features
SET removed_at = NULL
WHERE tenant_id = $1 AND kind = sqlc.arg(kind) AND removed_at = sqlc.arg(removed_at);

-- ---------- 3D waterfront structures (display-only) ----------

-- name: ListWaterfrontStructures :many
SELECT id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
       base_elevation_m, top_elevation_m, color
FROM waterfront_structures
WHERE removed_at IS NULL
ORDER BY structure_group, name, created_at, id;

-- name: ListArchivedWaterfrontStructures :many
SELECT id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
       base_elevation_m, top_elevation_m, color, removed_at
FROM waterfront_structures
WHERE removed_at IS NOT NULL
ORDER BY removed_at DESC, structure_group, name, id;

-- name: GetWaterfrontStructure :one
SELECT id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
       base_elevation_m, top_elevation_m, color
FROM waterfront_structures
WHERE id = $1 AND removed_at IS NULL;

-- name: InsertWaterfrontStructure :one
INSERT INTO waterfront_structures (
  tenant_id, name, structure_group, kind, geom, base_elevation_m, top_elevation_m, color
) VALUES (
  $1, $2, $3, $4, ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326), $5, $6, $7
)
RETURNING id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
          base_elevation_m, top_elevation_m, color;

-- name: UpdateWaterfrontStructure :one
UPDATE waterfront_structures SET
  name             = $2,
  structure_group  = $3,
  kind             = $4,
  geom             = ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geom)), 4326),
  base_elevation_m = $5,
  top_elevation_m  = $6,
  color            = $7,
  updated_at       = now()
WHERE id = $1 AND removed_at IS NULL
RETURNING id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
          base_elevation_m, top_elevation_m, color;

-- name: DeleteWaterfrontStructure :one
UPDATE waterfront_structures
SET removed_at = now(), updated_at = now()
WHERE id = $1 AND removed_at IS NULL
RETURNING id, name, structure_group, kind;

-- name: RestoreWaterfrontStructure :one
UPDATE waterfront_structures
SET removed_at = NULL, updated_at = now()
WHERE id = $1 AND removed_at IS NOT NULL
RETURNING id, name, structure_group, kind, ST_AsGeoJSON(geom)::text AS geom_json,
          base_elevation_m, top_elevation_m, color;

-- ---------- public chart search ----------

-- name: SearchPublicHarbors :many
SELECT id, name,
       ST_X(ST_PointOnSurface(geom))::double precision AS lng,
       ST_Y(ST_PointOnSurface(geom))::double precision AS lat
FROM harbors
WHERE removed_at IS NULL
  AND NOT ST_IsEmpty(geom)
  AND name ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
ORDER BY CASE WHEN lower(name) LIKE lower(sqlc.arg(pattern)::text) || '%' ESCAPE '\' THEN 0 ELSE 1 END,
         lower(name), id
LIMIT sqlc.arg(max_rows);

-- name: SearchPublicMoorings :many
SELECT id, label, status,
       ST_X(geom)::double precision AS lng,
       ST_Y(geom)::double precision AS lat
FROM moorings
WHERE removed_at IS NULL
  AND status NOT IN ('expired', 'removed', 'derelict')
  AND label <> ''
  AND label ILIKE '%' || sqlc.arg(pattern)::text || '%' ESCAPE '\'
ORDER BY CASE WHEN lower(label) LIKE lower(sqlc.arg(pattern)::text) || '%' ESCAPE '\' THEN 0 ELSE 1 END,
         lower(label), id
LIMIT sqlc.arg(max_rows);
