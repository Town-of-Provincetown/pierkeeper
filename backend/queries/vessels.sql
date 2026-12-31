-- name: ListVesselTypes :many
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required
FROM vessel_types WHERE removed_at IS NULL ORDER BY position, created_at;

-- name: ListArchivedVesselTypes :many
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required, removed_at
FROM vessel_types WHERE removed_at IS NOT NULL ORDER BY removed_at DESC, position, created_at;

-- name: ListActiveVesselTypes :many
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required
FROM vessel_types WHERE active AND removed_at IS NULL ORDER BY position, created_at;

-- name: GetVesselType :one
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required
FROM vessel_types WHERE id = $1 AND removed_at IS NULL;

-- name: ListVesselTypeFields :many
SELECT id, vessel_type_id, field_key, label, field_type, show, requirement, options, config, required_commercial_only, position, built_in
FROM vessel_type_fields ORDER BY vessel_type_id, position;

-- name: ListFieldsForVesselType :many
SELECT id, vessel_type_id, field_key, label, field_type, show, requirement, options, config, required_commercial_only, position, built_in
FROM vessel_type_fields WHERE vessel_type_id = $1 ORDER BY position;

-- name: CountVesselTypes :one
SELECT count(*) FROM vessel_types WHERE removed_at IS NULL;

-- name: InsertVesselType :one
INSERT INTO vessel_types (tenant_id, name, slug, position, built_in, active, insurance_show, insurance_required)
VALUES (sqlc.arg(tenant_id), sqlc.arg(name), sqlc.arg(slug), sqlc.arg(position), sqlc.arg(built_in), true, sqlc.arg(insurance_show), sqlc.arg(insurance_required))
RETURNING id;

-- name: InsertVesselTypeField :exec
INSERT INTO vessel_type_fields (tenant_id, vessel_type_id, field_key, label, field_type, show, requirement, options, config, required_commercial_only, position, built_in)
VALUES (sqlc.arg(tenant_id), sqlc.arg(vessel_type_id), sqlc.arg(field_key), sqlc.arg(label), sqlc.arg(field_type), sqlc.arg(show), sqlc.arg(requirement), sqlc.arg(options), sqlc.arg(config), sqlc.arg(required_commercial_only), sqlc.arg(position), sqlc.arg(built_in));

-- name: GetVesselTypeBySlug :one
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required
FROM vessel_types WHERE slug = $1 AND removed_at IS NULL;

-- name: UpdateVesselType :exec
UPDATE vessel_types SET
  name               = COALESCE(sqlc.narg(name), name),
  slug               = COALESCE(sqlc.narg(slug), slug),
  position           = COALESCE(sqlc.narg(position), position),
  active             = COALESCE(sqlc.narg(active), active),
  insurance_show     = COALESCE(sqlc.narg(insurance_show), insurance_show),
  insurance_required = COALESCE(sqlc.narg(insurance_required), insurance_required)
WHERE id = sqlc.arg(id) AND removed_at IS NULL;

-- name: DeleteVesselType :execrows
UPDATE vessel_types SET removed_at = now() WHERE id = $1 AND removed_at IS NULL;

-- name: GetVesselTypeForRestore :one
SELECT id, name, slug, position, built_in, active, insurance_show, insurance_required, removed_at
FROM vessel_types WHERE id = $1 AND removed_at IS NOT NULL FOR UPDATE;

-- name: RestoreVesselType :one
UPDATE vessel_types SET
  removed_at = NULL,
  name       = COALESCE(sqlc.narg(name), name),
  slug       = COALESCE(sqlc.narg(slug), slug)
WHERE id = sqlc.arg(id) AND removed_at IS NOT NULL
RETURNING id, name, slug, position, built_in, active, insurance_show, insurance_required;

-- name: DeleteVesselTypeFields :exec
DELETE FROM vessel_type_fields WHERE vessel_type_id = $1;

-- name: CountVesselsForType :one
SELECT count(*) FROM vessels WHERE vessel_type_id = $1;

-- Vessels + insurance are GLOBAL (identity-owned, non-RLS) — see migration 0053. Self-service
-- reads scope by identity_id and use the denormalized vessel_type_name/slug (so they never join
-- the RLS-scoped vessel_types). An HM sees them ONLY through the usage-link reads below, rooted
-- in the tenant-scoped permit_applications/permits — never a tenant_id on vessels.

-- name: ListVesselsByIdentity :many
SELECT v.id, v.identity_id, v.vessel_type_id, v.vessel_type_name AS type_name, v.name, v.length_ft,
       v.commercial, v.insurance_policy_id, v.field_values, v.created_at, v.hero_photo_id, v.removed_at,
       COALESCE(ie.email, '')::text AS owner_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE v.identity_id = $1 AND v.removed_at IS NULL ORDER BY v.created_at DESC;

-- name: ListVesselsUsedAtTenant :many
-- HM all-vessels view = vessels referenced by an application/permit at THIS tenant. Run inside
-- WithTenantTx: RLS on permit_applications/permits roots the visibility; vessels/identities are
-- global but only reachable through those tenant-scoped ids. THE load-bearing usage invariant —
-- no HM read may select a global vessel without going through this usage root.
SELECT DISTINCT v.id, v.identity_id, v.vessel_type_id, v.vessel_type_name AS type_name,
       v.name, v.length_ft, v.commercial, v.insurance_policy_id, v.field_values, v.created_at,
       v.hero_photo_id, v.removed_at,
       COALESCE(ie.email, '')::text AS owner_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name,
       u.id AS owner_member_id
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN users u ON u.identity_id = v.identity_id
WHERE v.id IN (
  SELECT vessel_id FROM tenant_vessel_usage
)
ORDER BY owner_name;

-- name: ListVesselsUsedAtTenantForIdentity :many
-- The same usage root, narrowed to one identity (the HM viewing a specific user's vessels).
SELECT DISTINCT v.id, v.identity_id, v.vessel_type_id, v.vessel_type_name AS type_name, v.name, v.length_ft,
       v.commercial, v.insurance_policy_id, v.field_values, v.created_at, v.hero_photo_id, v.removed_at,
       COALESCE(ie.email, '')::text AS owner_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name,
       u.id AS owner_member_id
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN users u ON u.identity_id = v.identity_id
WHERE v.identity_id = sqlc.arg(identity_id) AND v.id IN (
  SELECT vessel_id FROM tenant_vessel_usage
)
ORDER BY v.created_at DESC;

-- name: GetVessel :one
SELECT v.id, v.identity_id, v.owner_organization_id, v.origin_tenant_id, v.vessel_type_id, v.vessel_type_name, v.name, v.length_ft,
       v.commercial, v.insurance_policy_id, v.field_values, v.created_at, v.hero_photo_id, v.removed_at,
       COALESCE(ie.email, '')::text AS owner_email, COALESCE(NULLIF(i.display_name, ''), i.phone) AS owner_name
FROM vessels v
LEFT JOIN identities i ON i.id = v.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE v.id = $1;

-- name: GetVesselForIdentity :one
-- Holder-scoped read: a vessel is readable only by its owning identity. Used by the apply flow
-- to resolve the chosen vessel's LOA + type name (so one identity can't apply with another's).
-- A removed vessel is not found, so apply, issue and validate refuse it like a stranger's.
SELECT v.id, v.identity_id, v.vessel_type_id, v.vessel_type_name AS type_name,
       v.name, v.length_ft, v.commercial, v.insurance_policy_id, v.field_values, v.created_at,
       v.hero_photo_id, v.removed_at
FROM vessels v WHERE v.id = sqlc.arg(id) AND v.identity_id = sqlc.arg(identity_id) AND v.removed_at IS NULL;

-- name: GetVesselForAdmin :one
-- Global read by id — the HM reaches it through the application's vessel_id (tenant-rooted), so
-- the usage root is the caller's tenant-scoped application, not a tenant_id on vessels.
SELECT v.id, v.vessel_type_id, v.vessel_type_name AS type_name,
       v.name, v.length_ft, v.commercial, v.insurance_policy_id, v.field_values, v.created_at,
       v.hero_photo_id, v.removed_at
FROM vessels v WHERE v.id = $1;

-- name: CreateVessel :one
INSERT INTO vessels (identity_id, origin_tenant_id, vessel_type_id, vessel_type_name, vessel_type_slug, name, length_ft, commercial, insurance_policy_id, field_values)
VALUES (sqlc.arg(identity_id), sqlc.arg(origin_tenant_id), sqlc.arg(vessel_type_id), sqlc.arg(vessel_type_name), sqlc.arg(vessel_type_slug), sqlc.arg(name), sqlc.arg(length_ft), sqlc.arg(commercial), sqlc.narg(insurance_policy_id), sqlc.arg(field_values))
RETURNING id;

-- name: UpdateVessel :exec
UPDATE vessels SET vessel_type_id = sqlc.arg(vessel_type_id), vessel_type_name = sqlc.arg(vessel_type_name),
  vessel_type_slug = sqlc.arg(vessel_type_slug), name = sqlc.arg(name), length_ft = sqlc.arg(length_ft),
  commercial = sqlc.arg(commercial), insurance_policy_id = sqlc.narg(insurance_policy_id),
  field_values = sqlc.arg(field_values), updated_at = now()
WHERE id = sqlc.arg(id) AND identity_id = sqlc.arg(identity_id);

-- name: ListInsuranceByIdentity :many
SELECT id, insured_name, provider, policy_number, effective_date, expiry_date, created_at,
       document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email,
       removed_at
FROM insurance_policies
WHERE identity_id = $1 AND removed_at IS NULL
ORDER BY created_at DESC;

-- name: ListArchivedInsuranceByIdentity :many
SELECT id, insured_name, provider, policy_number, effective_date, expiry_date, created_at,
       document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email,
       removed_at
FROM insurance_policies
WHERE identity_id = $1 AND removed_at IS NOT NULL
ORDER BY removed_at DESC, created_at DESC;

-- name: ListInsuranceUsedAtTenantForIdentity :many
-- HM view of one user's insurance = the identity's policies LINKED to a vessel used at this
-- tenant (same usage root). Run inside WithTenantTx.
SELECT DISTINCT ip.id, ip.insured_name, ip.provider, ip.policy_number, ip.effective_date, ip.expiry_date, ip.created_at,
       ip.document_id, ip.liability_limit_cents, ip.vessel_name, ip.hull_id, ip.agent_name, ip.agent_phone, ip.agent_email,
       ip.removed_at
FROM insurance_policies ip
JOIN vessels v ON v.insurance_policy_id = ip.id
WHERE ip.identity_id = sqlc.arg(identity_id) AND v.id IN (
  SELECT vessel_id FROM tenant_vessel_usage
)
ORDER BY ip.created_at DESC;

-- name: GetInsurancePolicy :one
SELECT id, identity_id, owner_organization_id, insured_name, provider, policy_number, effective_date, expiry_date,
       document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email,
       removed_at
FROM insurance_policies WHERE id = $1;

-- name: CreateInsurancePolicy :one
INSERT INTO insurance_policies (identity_id, insured_name, provider, policy_number, effective_date, expiry_date,
  document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email)
VALUES (sqlc.arg(identity_id), sqlc.arg(insured_name), sqlc.arg(provider), sqlc.arg(policy_number), sqlc.narg(effective_date), sqlc.narg(expiry_date),
  sqlc.narg(document_id), sqlc.narg(liability_limit_cents), sqlc.arg(vessel_name), sqlc.arg(hull_id), sqlc.arg(agent_name), sqlc.arg(agent_phone), sqlc.arg(agent_email))
RETURNING id;

-- name: UpdateInsurancePolicy :execrows
UPDATE insurance_policies SET insured_name = sqlc.arg(insured_name), provider = sqlc.arg(provider),
  policy_number = sqlc.arg(policy_number), effective_date = sqlc.narg(effective_date), expiry_date = sqlc.narg(expiry_date),
  document_id = sqlc.narg(document_id), liability_limit_cents = sqlc.narg(liability_limit_cents),
  vessel_name = sqlc.arg(vessel_name), hull_id = sqlc.arg(hull_id),
  agent_name = sqlc.arg(agent_name), agent_phone = sqlc.arg(agent_phone), agent_email = sqlc.arg(agent_email),
  updated_at = now()
WHERE id = sqlc.arg(id) AND identity_id = sqlc.arg(identity_id) AND removed_at IS NULL;

-- name: DeleteInsurancePolicy :execrows
UPDATE insurance_policies
SET removed_at = now(), updated_at = now()
WHERE id = $1 AND identity_id = $2 AND removed_at IS NULL;

-- name: RestoreInsurancePolicy :one
UPDATE insurance_policies
SET removed_at = NULL, updated_at = now()
WHERE id = $1 AND identity_id = $2 AND removed_at IS NOT NULL
RETURNING id, insured_name, provider, policy_number, effective_date, expiry_date, created_at,
          document_id, liability_limit_cents, vessel_name, hull_id, agent_name, agent_phone, agent_email,
          removed_at;

-- name: GetVesselInsurance :one
-- The insurance policy linked to a vessel, for the permit show page. vessels + insurance_policies
-- are global (non-RLS). No rows when the vessel has no linked policy.
SELECT ip.insured_name, ip.provider, ip.policy_number, ip.effective_date, ip.expiry_date,
       ip.document_id, ip.liability_limit_cents, ip.vessel_name, ip.hull_id
FROM vessels v JOIN insurance_policies ip ON ip.id = v.insurance_policy_id
WHERE v.id = $1;

-- name: RegisterVesselAtTenant :exec
INSERT INTO tenant_vessel_registrations (tenant_id, vessel_id)
VALUES (sqlc.arg(tenant_id), sqlc.arg(vessel_id));

-- name: CountVesselsDirectoryViews :one
-- Paged Vessels directory counts and filtered total (#181). Runs inside WithTenantTx so RLS
-- roots every row through tenant_vessel_usage UNION permit_vessels; never exposes unlinked
-- global vessels or uncoalesced emails.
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
    v.commercial,
    NULLIF(TRIM(COALESCE(v.field_values->>'registration_number', '')), '')::text AS registration_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'town_permit_number', '')), '')::text AS town_permit_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'hull_id', '')), '')::text AS hull_id,
    NULLIF(TRIM(COALESCE(v.field_values->>'documentation_number', '')), '')::text AS documentation_number,
    NULLIF(TRIM(COALESCE(v.field_values->>'serial_number', '')), '')::text AS serial_number,
    COALESCE(vt.insurance_required = 'required' OR (vt.insurance_required = 'required_if_commercial' AND v.commercial), false) AS insurance_needed,
    CASE
      WHEN ip.id IS NOT NULL AND ip.expiry_date IS NOT NULL AND ip.expiry_date < CURRENT_DATE THEN 'expired'
      WHEN ip.id IS NOT NULL AND ip.expiry_date IS NOT NULL AND ip.expiry_date <= (CURRENT_DATE + INTERVAL '30 days')::date THEN 'expiring'
      WHEN ip.id IS NOT NULL THEN 'valid'
      WHEN COALESCE(vt.insurance_required = 'required' OR (vt.insurance_required = 'required_if_commercial' AND v.commercial), false) THEN 'missing'
      ELSE 'not_needed'
    END::text AS insurance_status,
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
filtered_scope AS (
  SELECT *
  FROM base b
  WHERE (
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
)
SELECT
  COUNT(*)::bigint AS all_count,
  COUNT(*) FILTER (WHERE has_active_location)::bigint AS on_location_count,
  COUNT(*) FILTER (WHERE removed_at IS NULL AND insurance_needed AND insurance_status IN ('missing', 'expired'))::bigint AS insurance_needed_count,
  COUNT(*) FILTER (WHERE removed_at IS NOT NULL)::bigint AS removed_count,
  COUNT(*) FILTER (
    WHERE sqlc.arg(view_name)::text = 'all'
       OR (sqlc.arg(view_name)::text = 'on_location' AND has_active_location)
       OR (sqlc.arg(view_name)::text = 'insurance_needed' AND removed_at IS NULL AND insurance_needed AND insurance_status IN ('missing', 'expired'))
       OR (sqlc.arg(view_name)::text = 'removed' AND removed_at IS NOT NULL)
  )::bigint AS filtered_total
FROM filtered_scope;

-- name: ListVesselsDirectory :many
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
    u.id AS owner_member_id,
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
    ip.id AS insurance_policy_id,
    v.hero_photo_id,
    v.removed_at,
    v.field_values,
    (al.vessel_id IS NOT NULL) AS has_active_location
  FROM vessels v
  JOIN usage_vessels uv ON uv.vessel_id = v.id
  LEFT JOIN vessel_types vt ON vt.id = v.vessel_type_id
  LEFT JOIN identities i ON i.id = v.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN users u ON u.identity_id = v.identity_id
  LEFT JOIN insurance_policies ip ON ip.id = v.insurance_policy_id AND ip.removed_at IS NULL
  LEFT JOIN active_locations al ON al.vessel_id = v.id
),
filtered_scope AS (
  SELECT *
  FROM base b
  WHERE (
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
)
SELECT
  id,
  identity_id,
  owner_member_id,
  COALESCE(owner_name, '')::text AS owner_name,
  owner_email,
  vessel_type_id,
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
  insurance_policy_id,
  hero_photo_id,
  removed_at,
  field_values
FROM filtered_scope
WHERE sqlc.arg(view_name)::text = 'all'
   OR (sqlc.arg(view_name)::text = 'on_location' AND has_active_location)
   OR (sqlc.arg(view_name)::text = 'insurance_needed' AND removed_at IS NULL AND insurance_needed AND insurance_status IN ('missing', 'expired'))
   OR (sqlc.arg(view_name)::text = 'removed' AND removed_at IS NOT NULL)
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
  id ASC
LIMIT sqlc.arg(limit_rows) OFFSET sqlc.arg(offset_rows);

-- name: ListVesselsDirectoryLocations :many
SELECT DISTINCT
  av_map.vessel_id,
  pm.id AS permit_id,
  pm.permit_number,
  pm.mooring_id,
  COALESCE(m.label, '')::text AS mooring_label,
  pm.inventory_unit_id,
  COALESCE(ul.label, '')::text AS unit_label
FROM permits pm
JOIN (
  SELECT pm2.id AS permit_id, pa.vessel_id
  FROM permits pm2
  JOIN permit_applications pa ON pa.id = pm2.application_id
  WHERE pa.vessel_id = ANY(sqlc.arg(vessel_ids)::uuid[])
  UNION
  SELECT pv.permit_id, pv.vessel_id
  FROM permit_vessels pv
  WHERE pv.vessel_id = ANY(sqlc.arg(vessel_ids)::uuid[])
    AND pv.status = 'approved'
) av_map ON av_map.permit_id = pm.id
LEFT JOIN moorings m ON m.id = pm.mooring_id AND m.removed_at IS NULL
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2 JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id AND u2.removed_at IS NULL
) ul ON true
WHERE pm.status = 'active'
  AND (
    (pm.mooring_id IS NOT NULL AND m.id IS NOT NULL)
    OR (pm.inventory_unit_id IS NOT NULL AND COALESCE(ul.label, '') <> '')
  )
ORDER BY pm.permit_number ASC, pm.id ASC;
