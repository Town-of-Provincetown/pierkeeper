-- Waitlist offer-cycle queries (Slice 2 / Task B2). Run inside WithTenantTx (RLS-scoped).
-- FIFO ordering is by waitlisted_at; status IN ('waitlisted','offered') = "still in line"
-- (an offered application keeps its place so a decline-to-stay preserves position).

-- name: WaitlistPosition :one
-- The FIFO position (1-based, by waitlisted_at, NULLS LAST) of an application within its
-- queue (permit type + optional mooring field), plus the queue size. Only meaningful for
-- waitlisted/offered apps. Position matches rank() OVER in ListWaitlistForType: dated rows
-- come first, and missing historical waitlisted_at timestamps sort last instead of #1.
SELECT
  (SELECT count(*)::int FROM permit_applications b
     WHERE b.permit_type_id = a.permit_type_id
       AND b.mooring_field_id IS NOT DISTINCT FROM a.mooring_field_id
       AND b.status IN ('waitlisted','offered')
       AND ((a.waitlisted_at IS NOT NULL AND b.waitlisted_at < a.waitlisted_at)
            OR (a.waitlisted_at IS NULL AND b.waitlisted_at IS NOT NULL))) + 1 AS pos,
  (SELECT count(*)::int FROM permit_applications c
     WHERE c.permit_type_id = a.permit_type_id
       AND c.mooring_field_id IS NOT DISTINCT FROM a.mooring_field_id
       AND c.status IN ('waitlisted','offered')) AS sz
FROM permit_applications a
WHERE a.id = $1;

-- name: NextWaitlisted :one
-- The top *waitlisted* (NOT already offered) application for a permit type — the next in
-- line for auto-advance. FOR UPDATE SKIP LOCKED serializes concurrent advances.
SELECT id FROM permit_applications
WHERE permit_type_id = $1 AND status = 'waitlisted'
ORDER BY waitlisted_at ASC NULLS LAST, id ASC
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: NextWaitlistedForField :one
-- The top waitlisted application scoped to a specific mooring field.
SELECT id FROM permit_applications
WHERE permit_type_id = $1 AND mooring_field_id = $2 AND status = 'waitlisted'
ORDER BY waitlisted_at ASC NULLS LAST, id ASC
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: NextWaitlistedUnscoped :one
-- The top waitlisted application for a permit type that is not scoped to a mooring field.
SELECT id FROM permit_applications
WHERE permit_type_id = $1 AND mooring_field_id IS NULL AND status = 'waitlisted'
ORDER BY waitlisted_at ASC NULLS LAST, id ASC
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: NextWaitlistedNonFieldWaitlist :one
-- The top waitlisted application for a permit type that did not target a specific field
-- waitlist. Used as a fallback only when a freed mooring sits outside all mooring fields.
SELECT id FROM permit_applications
WHERE permit_type_id = $1 AND kind IS DISTINCT FROM 'field_waitlist' AND status = 'waitlisted'
ORDER BY waitlisted_at ASC NULLS LAST, id ASC
LIMIT 1
FOR UPDATE SKIP LOCKED;

-- name: ListWaitlistForType :many
-- The ordered waitlist for a permit type (optionally scoped to a mooring field), for the admin view.
SELECT a.id, a.status, a.waitlisted_at,
       a.mooring_field_id,
       COALESCE(mf.name, '')::text AS mooring_field_name,
       rank() OVER (PARTITION BY a.permit_type_id, a.mooring_field_id ORDER BY a.waitlisted_at NULLS LAST) AS position,
       COALESCE(ie.email, '')::text AS email,
       COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), '')::text AS display_name,
       COALESCE(NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
       COALESCE(a.vessel_loa_ft, v.length_ft, 0)::float8 AS vessel_loa_ft,
       a.public_waitlist_details
FROM permit_applications a
  JOIN users u ON u.id = a.user_id AND u.tenant_id = a.tenant_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN vessels v ON v.id = a.vessel_id
  LEFT JOIN mooring_fields mf ON mf.id = a.mooring_field_id AND mf.tenant_id = a.tenant_id
WHERE a.permit_type_id = $1
  AND a.status IN ('waitlisted','offered')
  AND (sqlc.narg(mooring_field_id)::uuid IS NULL OR a.mooring_field_id = sqlc.narg(mooring_field_id)::uuid)
ORDER BY a.waitlisted_at NULLS LAST, a.id;

-- name: SetWaitlisted :exec
-- Move an application onto the waitlist, (re)stamping waitlisted_at = now() so it joins the
-- back of the line. Used by the HM Waitlist action — NOT by decline-to-stay (which must
-- preserve the original waitlisted_at to keep position).
UPDATE permit_applications
SET status = 'waitlisted', waitlisted_at = now(), updated_at = now()
WHERE id = $1;

-- name: OpenWaitlistForApplication :exec
-- Set the permit type an application belongs to to waitlist_mode='always', so subsequent new
-- applications for that type auto-waitlist (capacity-driven submit).
UPDATE permit_types SET waitlist_mode = 'always'
WHERE permit_types.id = (SELECT pa.permit_type_id FROM permit_applications pa WHERE pa.id = $1);

-- name: ListWaitlistQueues :many
-- Active waitlist-enabled permit types and any closed permit types that still hold queued entries (#184).
SELECT
  pt.id,
  pt.name,
  pt.slug,
  pt.waitlist_mode,
  pt.active,
  COUNT(a.id)::int AS total_count,
  COUNT(*) FILTER (WHERE a.status = 'waitlisted')::int AS waitlisted_count,
  COUNT(*) FILTER (WHERE a.status = 'offered')::int AS offered_count
FROM permit_types pt
LEFT JOIN permit_applications a
  ON a.permit_type_id = pt.id
 AND a.status IN ('waitlisted', 'offered')
WHERE (pt.removed_at IS NULL AND pt.waitlist_mode <> 'none')
   OR a.id IS NOT NULL
GROUP BY pt.id, pt.name, pt.slug, pt.waitlist_mode, pt.active
ORDER BY pt.name ASC, pt.id ASC;

-- name: GetWaitlistDirectoryCounts :one
-- Counts matching queue/publicVisibility/search for view tabs and filtered page totals (#184).
WITH ranked AS (
  SELECT
    a.id,
    a.status,
    a.permit_type_id,
    a.mooring_field_id,
    pt.name AS permit_type_name,
    (EXTRACT(YEAR FROM a.created_at AT TIME ZONE 'UTC')::int::text || '-' || lpad(a.application_number::text, 4, '0'))::text AS reference_str,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), COALESCE(ie.email, ''), '')::text AS applicant_name,
    COALESCE(ie.email, '')::text AS applicant_email,
    COALESCE(NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
    CASE
      WHEN om.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(om.label), ''), 'Mooring')
      WHEN m.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(m.label), ''), 'Mooring')
      WHEN inv.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(inv.code), ''), NULLIF(BTRIM(inv.name), ''), 'Spot')
      WHEN mf.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(mf.name), ''), 'Mooring field')
      ELSE ''
    END::text AS location_label,
    a.public_waitlist_details
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  JOIN users u ON u.id = a.user_id AND u.tenant_id = a.tenant_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN vessels v ON v.id = a.vessel_id AND v.removed_at IS NULL
  LEFT JOIN moorings om ON om.id = a.offered_mooring_id AND om.tenant_id = a.tenant_id
  LEFT JOIN moorings m ON m.id = a.mooring_id AND m.tenant_id = a.tenant_id
  LEFT JOIN mooring_fields mf ON mf.id = a.mooring_field_id AND mf.tenant_id = a.tenant_id
  LEFT JOIN inventory_nodes inv ON inv.id = a.inventory_unit_id AND inv.tenant_id = a.tenant_id AND inv.removed_at IS NULL
  WHERE a.status IN ('waitlisted', 'offered')
),
filtered_scope AS (
  SELECT r.*
  FROM ranked r
  WHERE (sqlc.narg(queue_id)::uuid IS NULL OR r.permit_type_id = sqlc.narg(queue_id)::uuid)
    AND (sqlc.narg(mooring_field_id)::uuid IS NULL OR r.mooring_field_id = sqlc.narg(mooring_field_id)::uuid)
    AND (
      sqlc.arg(public_visibility)::text = ''
      OR (
        sqlc.arg(public_visibility)::text = 'suppressed'
        AND (NOT (r.public_waitlist_details ? 'suppressed') OR COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = true)
      )
      OR (
        sqlc.arg(public_visibility)::text = 'visible'
        AND (r.public_waitlist_details ? 'suppressed')
        AND COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = false
        AND jsonb_array_length(COALESCE(r.public_waitlist_details->'redactedFields', '[]'::jsonb)) = 0
      )
      OR (
        sqlc.arg(public_visibility)::text = 'redacted'
        AND (r.public_waitlist_details ? 'suppressed')
        AND COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = false
        AND jsonb_array_length(COALESCE(r.public_waitlist_details->'redactedFields', '[]'::jsonb)) > 0
      )
    )
    AND (
      sqlc.arg(q_pattern)::text = ''
      OR r.applicant_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.applicant_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.reference_str ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.permit_type_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.location_label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    )
)
SELECT
  COUNT(*)::bigint AS all_count,
  COUNT(*) FILTER (WHERE status = 'waitlisted')::bigint AS waitlisted_count,
  COUNT(*) FILTER (WHERE status = 'offered')::bigint AS offered_count,
  COUNT(*) FILTER (
    WHERE sqlc.arg(view_name)::text = 'all'
       OR status = sqlc.arg(view_name)::text
  )::bigint AS filtered_total
FROM filtered_scope;

-- name: ListWaitlistDirectoryPage :many
-- Computes full-queue FIFO rank and size BEFORE filtering, sorting, and paging (#184).
WITH ranked AS (
  SELECT
    a.id,
    a.application_number,
    a.created_at,
    (EXTRACT(YEAR FROM a.created_at AT TIME ZONE 'UTC')::int::text || '-' || lpad(a.application_number::text, 4, '0'))::text AS reference_str,
    a.status,
    a.permit_type_id,
    a.mooring_field_id,
    pt.name AS permit_type_name,
    a.user_id AS applicant_user_id,
    a.waitlisted_at,
    COALESCE(a.rejected_mooring_offers, 0)::int AS rejected_offers,
    rank() OVER (PARTITION BY a.permit_type_id, a.mooring_field_id ORDER BY a.waitlisted_at ASC NULLS LAST)::int AS position,
    COUNT(*) OVER (PARTITION BY a.permit_type_id, a.mooring_field_id)::int AS queue_size,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), COALESCE(ie.email, ''), '')::text AS applicant_name,
    COALESCE(ie.email, '')::text AS applicant_email,
    v.id AS real_vessel_id,
    COALESCE(NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
    COALESCE(NULLIF(BTRIM(v.vessel_type_name), ''), NULLIF(BTRIM(a.vessel_type), ''), '')::text AS vessel_type_name,
    COALESCE(a.vessel_loa_ft, v.length_ft) AS raw_vessel_length_ft,
    CASE
      WHEN om.id IS NOT NULL THEN 'mooring'
      WHEN m.id IS NOT NULL THEN 'mooring'
      WHEN inv.id IS NOT NULL THEN 'inventory_unit'
      WHEN mf.id IS NOT NULL THEN 'mooring_field'
      ELSE 'none'
    END::text AS location_kind,
    COALESCE(om.id, m.id, inv.id, mf.id) AS location_id,
    CASE
      WHEN om.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(om.label), ''), 'Mooring')
      WHEN m.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(m.label), ''), 'Mooring')
      WHEN inv.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(inv.code), ''), NULLIF(BTRIM(inv.name), ''), 'Spot')
      WHEN mf.id IS NOT NULL THEN COALESCE(NULLIF(BTRIM(mf.name), ''), 'Mooring field')
      ELSE ''
    END::text AS location_label,
    (om.id IS NOT NULL)::boolean AS is_offered_location,
    a.public_waitlist_details
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  JOIN users u ON u.id = a.user_id AND u.tenant_id = a.tenant_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN vessels v ON v.id = a.vessel_id AND v.removed_at IS NULL
  LEFT JOIN moorings om ON om.id = a.offered_mooring_id AND om.tenant_id = a.tenant_id
  LEFT JOIN moorings m ON m.id = a.mooring_id AND m.tenant_id = a.tenant_id
  LEFT JOIN mooring_fields mf ON mf.id = a.mooring_field_id AND mf.tenant_id = a.tenant_id
  LEFT JOIN inventory_nodes inv ON inv.id = a.inventory_unit_id AND inv.tenant_id = a.tenant_id AND inv.removed_at IS NULL
  WHERE a.status IN ('waitlisted', 'offered')
),
filtered_scope AS (
  SELECT r.*
  FROM ranked r
  WHERE (sqlc.narg(queue_id)::uuid IS NULL OR r.permit_type_id = sqlc.narg(queue_id)::uuid)
    AND (sqlc.narg(mooring_field_id)::uuid IS NULL OR r.mooring_field_id = sqlc.narg(mooring_field_id)::uuid)
    AND (
      sqlc.arg(public_visibility)::text = ''
      OR (
        sqlc.arg(public_visibility)::text = 'suppressed'
        AND (NOT (r.public_waitlist_details ? 'suppressed') OR COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = true)
      )
      OR (
        sqlc.arg(public_visibility)::text = 'visible'
        AND (r.public_waitlist_details ? 'suppressed')
        AND COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = false
        AND jsonb_array_length(COALESCE(r.public_waitlist_details->'redactedFields', '[]'::jsonb)) = 0
      )
      OR (
        sqlc.arg(public_visibility)::text = 'redacted'
        AND (r.public_waitlist_details ? 'suppressed')
        AND COALESCE((r.public_waitlist_details->>'suppressed')::boolean, true) = false
        AND jsonb_array_length(COALESCE(r.public_waitlist_details->'redactedFields', '[]'::jsonb)) > 0
      )
    )
    AND (
      sqlc.arg(q_pattern)::text = ''
      OR r.applicant_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.applicant_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.reference_str ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.permit_type_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
      OR r.location_label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    )
)
SELECT
  id,
  application_number,
  created_at,
  reference_str,
  status,
  permit_type_id,
  permit_type_name,
  applicant_user_id,
  (waitlisted_at IS NOT NULL)::boolean AS has_waitlisted_at,
  COALESCE(waitlisted_at, '1970-01-01T00:00:00Z'::timestamptz)::timestamptz AS waitlisted_at,
  rejected_offers,
  position,
  queue_size,
  applicant_name,
  applicant_email,
  (real_vessel_id IS NOT NULL)::boolean AS has_vessel_id,
  COALESCE(real_vessel_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
  vessel_name,
  vessel_type_name,
  (raw_vessel_length_ft IS NOT NULL)::boolean AS has_vessel_length_ft,
  COALESCE(raw_vessel_length_ft, 0)::float8 AS vessel_length_ft,
  location_kind,
  (location_id IS NOT NULL)::boolean AS has_location_id,
  COALESCE(location_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS location_id,
  location_label,
  is_offered_location,
  public_waitlist_details
FROM filtered_scope fs
WHERE sqlc.arg(view_name)::text = 'all'
   OR status = sqlc.arg(view_name)::text
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'rank' AND sqlc.arg(sort_dir)::text = 'asc' THEN position END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'rank' AND sqlc.arg(sort_dir)::text = 'desc' THEN position END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'waitingSince' AND sqlc.arg(sort_dir)::text = 'asc' THEN fs.waitlisted_at END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'waitingSince' AND sqlc.arg(sort_dir)::text = 'desc' THEN fs.waitlisted_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'applicant' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(applicant_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'applicant' AND sqlc.arg(sort_dir)::text = 'asc' THEN applicant_name END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'applicant' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(applicant_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'applicant' AND sqlc.arg(sort_dir)::text = 'desc' THEN applicant_name END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(vessel_name, '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'asc' THEN vessel_name END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(vessel_name, '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessel' AND sqlc.arg(sort_dir)::text = 'desc' THEN vessel_name END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'queue' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(permit_type_name) END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'queue' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(permit_type_name) END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'status' AND sqlc.arg(sort_dir)::text = 'asc' THEN status END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'status' AND sqlc.arg(sort_dir)::text = 'desc' THEN status END DESC,
  position ASC,
  fs.waitlisted_at ASC NULLS LAST,
  permit_type_name ASC,
  id ASC
OFFSET sqlc.arg(offset_rows)::int
LIMIT sqlc.arg(limit_rows)::int;

