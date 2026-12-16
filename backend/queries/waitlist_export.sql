-- Waitlists directory CSV export query (#238). Run inside WithTenantTx (RLS-scoped).
-- Computes full-queue FIFO rank and queue size before filtering or selectedIds.

-- name: ExportWaitlistDirectory :many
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
  WHERE (
    sqlc.arg(has_selected_ids)::boolean = true
    AND r.id = ANY(sqlc.arg(selected_ids)::uuid[])
  ) OR (
    sqlc.arg(has_selected_ids)::boolean = false
    AND (sqlc.narg(queue_id)::uuid IS NULL OR r.permit_type_id = sqlc.narg(queue_id)::uuid)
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
    AND (
      sqlc.arg(view_name)::text = 'all'
      OR r.status = sqlc.arg(view_name)::text
    )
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
  id ASC;
