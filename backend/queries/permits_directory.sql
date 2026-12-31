-- Unified paged permits and applications directory queries (#182, #201).
-- One joined row per linked application + permit pair, plus backfilled permits (application_id IS NULL).
-- All queries run inside WithTenantTx so forced RLS scopes every table to the path-resolved tenant.
-- Excludes private charges rows and applicant questionnaire field_values / note per #182.

-- name: CountPermitsDirectoryViews :one
WITH app_records AS (
  SELECT
    a.id AS sort_id,
    a.id AS application_id,
    pm.id AS permit_id,
    (EXTRACT(YEAR FROM (a.created_at AT TIME ZONE 'UTC'))::int::text || '-' || lpad(a.application_number::text, 4, '0'))::text AS reference_str,
    COALESCE(pm.permit_number, '')::text AS permit_number,
    COALESCE(pm.holder_user_id, a.user_id) AS holder_user_id,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), NULLIF(BTRIM(i.phone), ''), COALESCE(ie.email, ''), '')::text AS holder_name,
    COALESCE(ie.email, '')::text AS holder_email,
    a.permit_type_id,
    pt.name AS permit_type_name,
    CASE WHEN pm.id IS NOT NULL THEN 'permit' ELSE 'application' END::text AS status_kind,
    CASE WHEN pm.id IS NOT NULL THEN pm.status ELSE a.status END::text AS status,
    COALESCE(pm.conditional, false)::boolean AS conditional,
    CASE
      WHEN ch.charge_count = 0 THEN 'unbilled'
      WHEN NOT EXISTS (SELECT 1 FROM unnest(ch.charge_statuses) s WHERE s <> 'void') THEN 'void'
      WHEN 'owed' = ANY(ch.charge_statuses) THEN 'open'
      WHEN 'paid' = ANY(ch.charge_statuses) THEN 'paid'
      WHEN 'refunded' = ANY(ch.charge_statuses) THEN 'refunded'
      ELSE 'open'
    END::text AS payment_state,
    ch.payment_failed::boolean AS payment_failed,
    COALESCE(
      EXTRACT(YEAR FROM COALESCE(pm.period_start, pm.period_end))::int,
      EXTRACT(YEAR FROM (a.created_at AT TIME ZONE 'UTC'))::int
    )::int AS record_year,
    pm.period_end,
    COALESCE(ul.label, NULLIF(BTRIM(m.label), ''), NULLIF(BTRIM(mf.name), ''), '')::text AS spot_label,
    COALESCE(NULLIF(BTRIM(pv_vessel.name), ''), NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
    COALESCE(pm.created_at, a.created_at) AS sort_created_at
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  LEFT JOIN LATERAL (
    SELECT p.id, p.permit_number, p.status, p.holder_user_id, p.period_start, p.period_end,
           p.conditional, p.inventory_unit_id, p.mooring_id, p.created_at
    FROM permits p
    WHERE p.application_id = a.id
    ORDER BY p.created_at DESC, p.id DESC
    LIMIT 1
  ) pm ON true
  JOIN users u ON u.id = COALESCE(pm.holder_user_id, a.user_id)
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN LATERAL (
    SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id))::text AS label
    FROM inventory_nodes u2
    JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
    WHERE u2.id = COALESCE(pm.inventory_unit_id, a.inventory_unit_id)
  ) ul ON true
  LEFT JOIN moorings m ON m.id = COALESCE(pm.mooring_id, a.offered_mooring_id, a.mooring_id) AND m.removed_at IS NULL
  LEFT JOIN mooring_fields mf ON mf.id = a.mooring_field_id
  LEFT JOIN LATERAL (
    SELECT v2.name
    FROM permit_vessels pv
    JOIN vessels v2 ON v2.id = pv.vessel_id AND v2.removed_at IS NULL
    WHERE pm.id IS NOT NULL
      AND pv.permit_id = pm.id
      AND pv.status = 'approved'
      AND pv.removed_at IS NULL
    ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
    LIMIT 1
  ) pv_vessel ON true
  LEFT JOIN vessels v ON v.id = a.vessel_id AND v.removed_at IS NULL
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(array_agg(c.status ORDER BY c.created_at), '{}'::text[]) AS charge_statuses,
      COALESCE(COUNT(*), 0)::int AS charge_count,
      COALESCE(bool_or(c.status = 'owed' AND fp.ach_failed_at IS NOT NULL), false)::boolean AS payment_failed
    FROM charges c
    LEFT JOIN payments fp ON fp.id = c.payment_id
    WHERE c.application_id = a.id OR (pm.id IS NOT NULL AND c.permit_id = pm.id)
  ) ch ON true
),
backfilled_records AS (
  SELECT
    pm.id AS sort_id,
    NULL::uuid AS application_id,
    pm.id AS permit_id,
    ''::text AS reference_str,
    pm.permit_number,
    pm.holder_user_id,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), NULLIF(BTRIM(i.phone), ''), COALESCE(ie.email, ''), '')::text AS holder_name,
    COALESCE(ie.email, '')::text AS holder_email,
    pm.permit_type_id,
    pt.name AS permit_type_name,
    'permit'::text AS status_kind,
    pm.status,
    pm.conditional,
    CASE
      WHEN ch.charge_count = 0 THEN NULL::text
      WHEN NOT EXISTS (SELECT 1 FROM unnest(ch.charge_statuses) s WHERE s <> 'void') THEN 'void'
      WHEN 'owed' = ANY(ch.charge_statuses) THEN 'open'
      WHEN 'paid' = ANY(ch.charge_statuses) THEN 'paid'
      WHEN 'refunded' = ANY(ch.charge_statuses) THEN 'refunded'
      ELSE 'open'
    END::text AS payment_state,
    ch.payment_failed::boolean AS payment_failed,
    EXTRACT(YEAR FROM COALESCE(pm.period_start, pm.period_end))::int AS record_year,
    pm.period_end,
    COALESCE(ul.label, NULLIF(BTRIM(m.label), ''), '')::text AS spot_label,
    COALESCE(NULLIF(BTRIM(pv_vessel.name), ''), '')::text AS vessel_name,
    pm.created_at AS sort_created_at
  FROM permits pm
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  JOIN users u ON u.id = pm.holder_user_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN LATERAL (
    SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id))::text AS label
    FROM inventory_nodes u2
    JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
    WHERE u2.id = pm.inventory_unit_id
  ) ul ON true
  LEFT JOIN moorings m ON m.id = pm.mooring_id AND m.removed_at IS NULL
  LEFT JOIN LATERAL (
    SELECT v2.name
    FROM permit_vessels pv
    JOIN vessels v2 ON v2.id = pv.vessel_id AND v2.removed_at IS NULL
    WHERE pv.permit_id = pm.id
      AND pv.status = 'approved'
      AND pv.removed_at IS NULL
    ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
    LIMIT 1
  ) pv_vessel ON true
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(array_agg(c.status ORDER BY c.created_at), '{}'::text[]) AS charge_statuses,
      COALESCE(COUNT(*), 0)::int AS charge_count,
      COALESCE(bool_or(c.status = 'owed' AND fp.ach_failed_at IS NOT NULL), false)::boolean AS payment_failed
    FROM charges c
    LEFT JOIN payments fp ON fp.id = c.payment_id
    WHERE c.permit_id = pm.id
  ) ch ON true
  WHERE pm.application_id IS NULL
),
unified AS (
  SELECT * FROM app_records
  UNION ALL
  SELECT * FROM backfilled_records
),
filtered_scope AS (
  SELECT *
  FROM unified r
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR r.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.reference_str ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.permit_type_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.spot_label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (sqlc.narg(type_id)::uuid IS NULL OR r.permit_type_id = sqlc.narg(type_id)::uuid)
    AND (sqlc.narg(year_filter)::int IS NULL OR r.record_year = sqlc.narg(year_filter)::int)
    AND (
      sqlc.arg(stage_filter)::text = ''
      OR (sqlc.arg(stage_filter)::text = 'in_review' AND r.status_kind = 'application' AND r.status IN ('submitted', 'under_review', 'approved', 'awaiting_applicant', 'proposed'))
      OR (sqlc.arg(stage_filter)::text = 'waitlisted' AND r.status_kind = 'application' AND r.status IN ('waitlisted', 'offered'))
      OR (sqlc.arg(stage_filter)::text = 'active' AND r.status_kind = 'permit' AND r.status = 'active')
      OR (sqlc.arg(stage_filter)::text = 'pending_number' AND r.status_kind = 'permit' AND r.status = 'active' AND r.permit_number = '')
      OR (sqlc.arg(stage_filter)::text = 'payment_required' AND r.payment_state = 'open')
      OR (sqlc.arg(stage_filter)::text = 'payment_failed' AND r.payment_failed IS TRUE)
      OR (sqlc.arg(stage_filter)::text = 'conditional' AND r.conditional IS TRUE)
      OR (sqlc.arg(stage_filter)::text = 'expired' AND r.status_kind = 'permit' AND r.status = 'expired')
      OR (sqlc.arg(stage_filter)::text = 'revoked' AND r.status_kind = 'permit' AND r.status = 'revoked')
      OR (sqlc.arg(stage_filter)::text = 'rejected' AND r.status = 'rejected')
      OR (sqlc.arg(stage_filter)::text = 'withdrawn' AND r.status = 'withdrawn')
    )
),
view_scoped AS (
  SELECT *,
    (
      (status_kind = 'application' AND status IN ('submitted', 'under_review', 'approved'))
      OR (status_kind = 'permit' AND status = 'active' AND (payment_failed IS TRUE OR permit_number = ''))
    )::boolean AS is_needs_action,
    (payment_state = 'open' OR payment_failed IS TRUE)::boolean AS is_payment_due,
    (status_kind = 'permit' AND status = 'active')::boolean AS is_active,
    (status_kind = 'permit' AND status = 'active' AND period_end IS NOT NULL AND period_end >= CURRENT_DATE AND period_end <= (CURRENT_DATE + 30))::boolean AS is_ending_soon
  FROM filtered_scope
)
SELECT
  COALESCE(COUNT(*) FILTER (WHERE is_needs_action), 0)::bigint AS needs_action_count,
  COALESCE(COUNT(*) FILTER (WHERE is_payment_due), 0)::bigint AS payment_due_count,
  COALESCE(COUNT(*) FILTER (WHERE is_active), 0)::bigint AS active_count,
  COALESCE(COUNT(*) FILTER (WHERE is_ending_soon), 0)::bigint AS ending_soon_count,
  COALESCE(COUNT(*), 0)::bigint AS all_count,
  COALESCE(COUNT(*) FILTER (
    WHERE (sqlc.arg(view_name)::text = 'needs_action' AND is_needs_action)
       OR (sqlc.arg(view_name)::text = 'payment_due' AND is_payment_due)
       OR (sqlc.arg(view_name)::text = 'active' AND is_active)
       OR (sqlc.arg(view_name)::text = 'ending_soon' AND is_ending_soon)
       OR (sqlc.arg(view_name)::text = 'all')
  ), 0)::bigint AS filtered_total
FROM view_scoped;

-- name: ListPermitsDirectoryPage :many
WITH wl_ranks AS (
  SELECT
    a.id,
    rank() OVER (PARTITION BY a.permit_type_id, a.mooring_field_id ORDER BY a.waitlisted_at ASC NULLS LAST)::int AS pos,
    COUNT(*) OVER (PARTITION BY a.permit_type_id, a.mooring_field_id)::int AS sz
  FROM permit_applications a
  WHERE a.status IN ('waitlisted', 'offered')
),
app_records AS (
  SELECT
    a.id AS sort_id,
    true::boolean AS has_application_id,
    a.id AS application_id,
    (pm.id IS NOT NULL)::boolean AS has_permit_id,
    COALESCE(pm.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS permit_id,
    (EXTRACT(YEAR FROM (a.created_at AT TIME ZONE 'UTC'))::int::text || '-' || lpad(a.application_number::text, 4, '0'))::text AS reference_str,
    COALESCE(pm.permit_number, '')::text AS permit_number,
    true::boolean AS has_holder_user_id,
    COALESCE(pm.holder_user_id, a.user_id) AS holder_user_id,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), NULLIF(BTRIM(i.phone), ''), COALESCE(ie.email, ''), '')::text AS holder_name,
    COALESCE(ie.email, '')::text AS holder_email,
    a.permit_type_id,
    pt.name AS permit_type_name,
    pt.price_cents::int AS type_price_cents,
    pt.pricing_mode,
    pt.minimum_charge_cents::int AS type_minimum_charge_cents,
    (a.kind IS NOT NULL AND a.kind <> '')::boolean AS is_mooring,
    CASE WHEN pm.id IS NOT NULL THEN 'permit' ELSE 'application' END::text AS status_kind,
    CASE WHEN pm.id IS NOT NULL THEN pm.status ELSE a.status END::text AS status,
    true::boolean AS has_application_status,
    a.status AS application_status,
    COALESCE(pm.conditional, false)::boolean AS conditional,
    true::boolean AS has_payment_state,
    CASE
      WHEN ch.charge_count = 0 THEN 'unbilled'
      WHEN NOT EXISTS (SELECT 1 FROM unnest(ch.charge_statuses) s WHERE s <> 'void') THEN 'void'
      WHEN 'owed' = ANY(ch.charge_statuses) THEN 'open'
      WHEN 'paid' = ANY(ch.charge_statuses) THEN 'paid'
      WHEN 'refunded' = ANY(ch.charge_statuses) THEN 'refunded'
      ELSE 'open'
    END::text AS payment_state,
    ch.charge_count::int AS charge_count,
    ch.balance_cents::int AS balance_cents,
    ch.paid_cents::int AS paid_cents,
    ch.billed_cents::int AS billed_cents,
    ch.payment_failed::boolean AS payment_failed,
    true::boolean AS has_record_year,
    COALESCE(
      EXTRACT(YEAR FROM COALESCE(pm.period_start, pm.period_end))::int,
      EXTRACT(YEAR FROM (a.created_at AT TIME ZONE 'UTC'))::int
    )::int AS record_year,
    pm.period_start,
    pm.period_end,
    COALESCE(ul.label, NULLIF(BTRIM(m.label), ''), NULLIF(BTRIM(mf.name), ''), '')::text AS spot_label,
    (m.id IS NOT NULL)::boolean AS has_mooring_id,
    COALESCE(m.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS mooring_id,
    (mf.id IS NOT NULL)::boolean AS has_mooring_field_id,
    COALESCE(mf.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS mooring_field_id,
    (COALESCE(pv_vessel.id, v.id) IS NOT NULL)::boolean AS has_vessel_id,
    COALESCE(pv_vessel.id, v.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
    COALESCE(NULLIF(BTRIM(pv_vessel.name), ''), NULLIF(BTRIM(v.name), ''), NULLIF(BTRIM(a.vessel_name), ''), '')::text AS vessel_name,
    (COALESCE(pv_vessel.length_ft, v.length_ft, a.vessel_loa_ft) IS NOT NULL)::boolean AS has_vessel_length_ft,
    COALESCE(pv_vessel.length_ft, v.length_ft, a.vessel_loa_ft, 0)::float8 AS vessel_length_ft,
    (wl.pos IS NOT NULL AND pm.id IS NULL)::boolean AS has_waitlist_pos,
    COALESCE(wl.pos, 0)::int AS waitlist_pos,
    COALESCE(wl.sz, 0)::int AS waitlist_sz,
    COALESCE(pm.created_at, a.created_at) AS sort_created_at
  FROM permit_applications a
  JOIN permit_types pt ON pt.id = a.permit_type_id
  LEFT JOIN LATERAL (
    SELECT p.id, p.permit_number, p.status, p.holder_user_id, p.period_start, p.period_end,
           p.conditional, p.inventory_unit_id, p.mooring_id, p.created_at
    FROM permits p
    WHERE p.application_id = a.id
    ORDER BY p.created_at DESC, p.id DESC
    LIMIT 1
  ) pm ON true
  JOIN users u ON u.id = COALESCE(pm.holder_user_id, a.user_id)
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN wl_ranks wl ON wl.id = a.id
  LEFT JOIN LATERAL (
    SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id))::text AS label
    FROM inventory_nodes u2
    JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
    WHERE u2.id = COALESCE(pm.inventory_unit_id, a.inventory_unit_id)
  ) ul ON true
  LEFT JOIN moorings m ON m.id = COALESCE(pm.mooring_id, a.offered_mooring_id, a.mooring_id) AND m.removed_at IS NULL
  LEFT JOIN mooring_fields mf ON mf.id = a.mooring_field_id
  LEFT JOIN LATERAL (
    SELECT v2.id, v2.name, v2.length_ft
    FROM permit_vessels pv
    JOIN vessels v2 ON v2.id = pv.vessel_id AND v2.removed_at IS NULL
    WHERE pm.id IS NOT NULL
      AND pv.permit_id = pm.id
      AND pv.status = 'approved'
      AND pv.removed_at IS NULL
    ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
    LIMIT 1
  ) pv_vessel ON true
  LEFT JOIN vessels v ON v.id = a.vessel_id AND v.removed_at IS NULL
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(array_agg(c.status ORDER BY c.created_at), '{}'::text[]) AS charge_statuses,
      COALESCE(COUNT(*), 0)::int AS charge_count,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'owed'), 0)::int AS balance_cents,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'paid' AND c.kind = 'permit_fee'), 0)::int AS paid_cents,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status IN ('owed', 'paid') AND c.kind = 'permit_fee'), 0)::int AS billed_cents,
      COALESCE(bool_or(c.status = 'owed' AND fp.ach_failed_at IS NOT NULL), false)::boolean AS payment_failed
    FROM charges c
    LEFT JOIN payments fp ON fp.id = c.payment_id
    WHERE c.application_id = a.id OR (pm.id IS NOT NULL AND c.permit_id = pm.id)
  ) ch ON true
),
backfilled_records AS (
  SELECT
    pm.id AS sort_id,
    false::boolean AS has_application_id,
    '00000000-0000-0000-0000-000000000000'::uuid AS application_id,
    true::boolean AS has_permit_id,
    pm.id AS permit_id,
    ''::text AS reference_str,
    pm.permit_number,
    true::boolean AS has_holder_user_id,
    pm.holder_user_id,
    COALESCE(NULLIF(BTRIM(i.display_name), ''), NULLIF(BTRIM(i.profile_values->>'full_name'), ''), NULLIF(BTRIM(i.phone), ''), COALESCE(ie.email, ''), '')::text AS holder_name,
    COALESCE(ie.email, '')::text AS holder_email,
    pm.permit_type_id,
    pt.name AS permit_type_name,
    pt.price_cents::int AS type_price_cents,
    pt.pricing_mode,
    pt.minimum_charge_cents::int AS type_minimum_charge_cents,
    (pm.mooring_id IS NOT NULL OR pt.spatial_mode = 'mooring')::boolean AS is_mooring,
    'permit'::text AS status_kind,
    pm.status,
    false::boolean AS has_application_status,
    ''::text AS application_status,
    pm.conditional,
    (ch.charge_count > 0)::boolean AS has_payment_state,
    CASE
      WHEN ch.charge_count = 0 THEN ''
      WHEN NOT EXISTS (SELECT 1 FROM unnest(ch.charge_statuses) s WHERE s <> 'void') THEN 'void'
      WHEN 'owed' = ANY(ch.charge_statuses) THEN 'open'
      WHEN 'paid' = ANY(ch.charge_statuses) THEN 'paid'
      WHEN 'refunded' = ANY(ch.charge_statuses) THEN 'refunded'
      ELSE 'open'
    END::text AS payment_state,
    ch.charge_count::int AS charge_count,
    ch.balance_cents::int AS balance_cents,
    ch.paid_cents::int AS paid_cents,
    ch.billed_cents::int AS billed_cents,
    ch.payment_failed::boolean AS payment_failed,
    (COALESCE(pm.period_start, pm.period_end) IS NOT NULL)::boolean AS has_record_year,
    COALESCE(EXTRACT(YEAR FROM COALESCE(pm.period_start, pm.period_end))::int, 0)::int AS record_year,
    pm.period_start,
    pm.period_end,
    COALESCE(ul.label, NULLIF(BTRIM(m.label), ''), '')::text AS spot_label,
    (m.id IS NOT NULL)::boolean AS has_mooring_id,
    COALESCE(m.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS mooring_id,
    false::boolean AS has_mooring_field_id,
    '00000000-0000-0000-0000-000000000000'::uuid AS mooring_field_id,
    (pv_vessel.id IS NOT NULL)::boolean AS has_vessel_id,
    COALESCE(pv_vessel.id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS vessel_id,
    COALESCE(NULLIF(BTRIM(pv_vessel.name), ''), '')::text AS vessel_name,
    (pv_vessel.length_ft IS NOT NULL)::boolean AS has_vessel_length_ft,
    COALESCE(pv_vessel.length_ft, 0)::float8 AS vessel_length_ft,
    false::boolean AS has_waitlist_pos,
    0::int AS waitlist_pos,
    0::int AS waitlist_sz,
    pm.created_at AS sort_created_at
  FROM permits pm
  JOIN permit_types pt ON pt.id = pm.permit_type_id
  JOIN users u ON u.id = pm.holder_user_id
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  LEFT JOIN LATERAL (
    SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id))::text AS label
    FROM inventory_nodes u2
    JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
    WHERE u2.id = pm.inventory_unit_id
  ) ul ON true
  LEFT JOIN moorings m ON m.id = pm.mooring_id AND m.removed_at IS NULL
  LEFT JOIN LATERAL (
    SELECT v2.id, v2.name, v2.length_ft
    FROM permit_vessels pv
    JOIN vessels v2 ON v2.id = pv.vessel_id AND v2.removed_at IS NULL
    WHERE pv.permit_id = pm.id
      AND pv.status = 'approved'
      AND pv.removed_at IS NULL
    ORDER BY pv.is_primary DESC, pv.created_at ASC, pv.id ASC
    LIMIT 1
  ) pv_vessel ON true
  LEFT JOIN LATERAL (
    SELECT
      COALESCE(array_agg(c.status ORDER BY c.created_at), '{}'::text[]) AS charge_statuses,
      COALESCE(COUNT(*), 0)::int AS charge_count,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'owed'), 0)::int AS balance_cents,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status = 'paid' AND c.kind = 'permit_fee'), 0)::int AS paid_cents,
      COALESCE(sum(c.amount_cents) FILTER (WHERE c.status IN ('owed', 'paid') AND c.kind = 'permit_fee'), 0)::int AS billed_cents,
      COALESCE(bool_or(c.status = 'owed' AND fp.ach_failed_at IS NOT NULL), false)::boolean AS payment_failed
    FROM charges c
    LEFT JOIN payments fp ON fp.id = c.payment_id
    WHERE c.permit_id = pm.id
  ) ch ON true
  WHERE pm.application_id IS NULL
),
unified AS (
  SELECT * FROM app_records
  UNION ALL
  SELECT * FROM backfilled_records
),
filtered AS (
  SELECT *
  FROM unified r
  WHERE (
    sqlc.arg(q_pattern)::text = ''
    OR r.permit_number ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.reference_str ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.holder_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.holder_email ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.permit_type_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.spot_label ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
    OR r.vessel_name ILIKE sqlc.arg(q_pattern)::text ESCAPE '\'
  )
    AND (sqlc.narg(type_id)::uuid IS NULL OR r.permit_type_id = sqlc.narg(type_id)::uuid)
    AND (sqlc.narg(year_filter)::int IS NULL OR (r.has_record_year AND r.record_year = sqlc.narg(year_filter)::int))
    AND (
      sqlc.arg(stage_filter)::text = ''
      OR (sqlc.arg(stage_filter)::text = 'in_review' AND r.status_kind = 'application' AND r.status IN ('submitted', 'under_review', 'approved', 'awaiting_applicant', 'proposed'))
      OR (sqlc.arg(stage_filter)::text = 'waitlisted' AND r.status_kind = 'application' AND r.status IN ('waitlisted', 'offered'))
      OR (sqlc.arg(stage_filter)::text = 'active' AND r.status_kind = 'permit' AND r.status = 'active')
      OR (sqlc.arg(stage_filter)::text = 'pending_number' AND r.status_kind = 'permit' AND r.status = 'active' AND r.permit_number = '')
      OR (sqlc.arg(stage_filter)::text = 'payment_required' AND r.has_payment_state AND r.payment_state = 'open')
      OR (sqlc.arg(stage_filter)::text = 'payment_failed' AND r.payment_failed IS TRUE)
      OR (sqlc.arg(stage_filter)::text = 'conditional' AND r.conditional IS TRUE)
      OR (sqlc.arg(stage_filter)::text = 'expired' AND r.status_kind = 'permit' AND r.status = 'expired')
      OR (sqlc.arg(stage_filter)::text = 'revoked' AND r.status_kind = 'permit' AND r.status = 'revoked')
      OR (sqlc.arg(stage_filter)::text = 'rejected' AND r.status = 'rejected')
      OR (sqlc.arg(stage_filter)::text = 'withdrawn' AND r.status = 'withdrawn')
    )
    AND (
      (sqlc.arg(view_name)::text = 'needs_action' AND (
        (r.status_kind = 'application' AND r.status IN ('submitted', 'under_review', 'approved'))
        OR (r.status_kind = 'permit' AND r.status = 'active' AND (r.payment_failed IS TRUE OR r.permit_number = ''))
      ))
      OR (sqlc.arg(view_name)::text = 'payment_due' AND ((r.has_payment_state AND r.payment_state = 'open') OR r.payment_failed IS TRUE))
      OR (sqlc.arg(view_name)::text = 'active' AND r.status_kind = 'permit' AND r.status = 'active')
      OR (sqlc.arg(view_name)::text = 'ending_soon' AND r.status_kind = 'permit' AND r.status = 'active' AND r.period_end IS NOT NULL AND r.period_end >= CURRENT_DATE AND r.period_end <= (CURRENT_DATE + 30))
      OR (sqlc.arg(view_name)::text = 'all')
    )
)
SELECT
  sort_id,
  has_application_id,
  application_id,
  has_permit_id,
  permit_id,
  reference_str,
  permit_number,
  has_holder_user_id,
  holder_user_id,
  holder_name,
  holder_email,
  permit_type_id,
  permit_type_name,
  type_price_cents,
  pricing_mode,
  type_minimum_charge_cents,
  is_mooring,
  status_kind,
  status,
  has_application_status,
  application_status,
  conditional,
  has_payment_state,
  payment_state,
  charge_count,
  balance_cents,
  paid_cents,
  billed_cents,
  payment_failed,
  has_record_year,
  record_year,
  period_start,
  period_end,
  spot_label,
  has_mooring_id,
  mooring_id,
  has_mooring_field_id,
  mooring_field_id,
  has_vessel_id,
  vessel_id,
  vessel_name,
  has_vessel_length_ft,
  vessel_length_ft,
  has_waitlist_pos,
  waitlist_pos,
  waitlist_sz,
  sort_created_at
FROM filtered
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'createdAt' AND sqlc.arg(sort_dir)::text = 'asc' THEN sort_created_at END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'createdAt' AND sqlc.arg(sort_dir)::text = 'desc' THEN sort_created_at END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(NULLIF(BTRIM(holder_name), '')) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'holder' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(NULLIF(BTRIM(holder_name), '')) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'type' AND sqlc.arg(sort_dir)::text = 'asc' THEN LOWER(permit_type_name) END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'type' AND sqlc.arg(sort_dir)::text = 'desc' THEN LOWER(permit_type_name) END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'status' AND sqlc.arg(sort_dir)::text = 'asc' THEN status END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'status' AND sqlc.arg(sort_dir)::text = 'desc' THEN status END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'permitNumber' AND sqlc.arg(sort_dir)::text = 'asc' THEN COALESCE(NULLIF(BTRIM(permit_number), ''), reference_str) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'permitNumber' AND sqlc.arg(sort_dir)::text = 'desc' THEN COALESCE(NULLIF(BTRIM(permit_number), ''), reference_str) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'balance' AND sqlc.arg(sort_dir)::text = 'asc' THEN balance_cents END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'balance' AND sqlc.arg(sort_dir)::text = 'desc' THEN balance_cents END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'periodEnd' AND sqlc.arg(sort_dir)::text = 'asc' THEN period_end END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort_key)::text = 'periodEnd' AND sqlc.arg(sort_dir)::text = 'desc' THEN period_end END DESC NULLS LAST,
  sort_created_at DESC,
  sort_id ASC
LIMIT sqlc.arg(limit_rows) OFFSET sqlc.arg(offset_rows);

-- name: ListPermitsDirectoryTypeOptions :many
SELECT id, name
FROM permit_types
ORDER BY LOWER(name) ASC, name ASC, id ASC;

-- name: ListPermitsDirectoryYears :many
SELECT DISTINCT y::int AS record_year
FROM (
  SELECT EXTRACT(YEAR FROM (created_at AT TIME ZONE 'UTC'))::int AS y FROM permit_applications
  UNION
  SELECT EXTRACT(YEAR FROM COALESCE(period_start, period_end))::int AS y
  FROM permits
  WHERE COALESCE(period_start, period_end) IS NOT NULL
) years
ORDER BY record_year DESC;
