-- name: ExportPeopleDirectory :many
-- Export People directory rows for POST /admin/people/directory/export (#235).
-- Runs inside WithTenantTx with forced RLS on tenant tables.
-- Counts non-removed global vessels owned by the identity without exposing vessel details.
WITH base AS (
  SELECT
    u.id,
    u.identity_id,
    COALESCE(ie.email, '')::text AS email,
    ie.verified_at AS email_verified_at,
    COALESCE(i.phone, '')::text AS phone,
    i.display_name,
    COALESCE(i.profile_values->'mailing_address', '{}'::jsonb)::jsonb AS mailing_address_json,
    (i.password_hash IS NOT NULL)::bool AS has_account,
    u.role,
    u.status,
    u.created_at,
    (
      SELECT count(*)::int
      FROM vessels v
      WHERE v.identity_id = u.identity_id AND v.removed_at IS NULL
    ) AS vessel_count,
    COALESCE((
      SELECT SUM(c.amount_cents)
      FROM charges c
      WHERE c.holder_user_id = u.id AND c.status = 'owed'
    ), 0)::int AS balance_cents,
    EXISTS (
      SELECT 1 FROM charges c
      WHERE c.holder_user_id = u.id
    ) AS has_billing_history,
    EXISTS (
      SELECT 1 FROM permits pm
      WHERE pm.holder_user_id = u.id AND pm.status = 'active'
    ) AS has_active_permit,
    EXISTS (
      SELECT 1 FROM permit_applications pa
      WHERE pa.user_id = u.id AND pa.status IN ('waitlisted', 'offered')
    ) AS has_waitlist,
    COALESCE(NULLIF(i.display_name, ''), NULLIF(COALESCE(ie.email, ''), ''), NULLIF(i.phone, ''), '')::text AS sort_label
  FROM users u
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  WHERE
    (
      sqlc.arg(has_selected_ids)::boolean
      AND u.id = ANY(sqlc.arg(selected_ids)::uuid[])
    )
    OR (
      NOT sqlc.arg(has_selected_ids)::boolean
      AND (
        sqlc.arg(pattern)::text = ''
        OR i.display_name ILIKE sqlc.arg(pattern)::text ESCAPE '\'
        OR (i.profile_values->>'full_name') ILIKE sqlc.arg(pattern)::text ESCAPE '\'
        OR COALESCE(ie.email, '') ILIKE sqlc.arg(pattern)::text ESCAPE '\'
        OR i.phone ILIKE sqlc.arg(pattern)::text ESCAPE '\'
        OR (sqlc.arg(phone_digits)::text <> '' AND regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(phone_digits)::text || '%')
        OR EXISTS (
          SELECT 1 FROM identity_emails ie_s
          WHERE ie_s.identity_id = i.id AND ie_s.email ILIKE sqlc.arg(pattern)::text ESCAPE '\'
        )
      )
      AND (sqlc.arg(kind_filter)::text = '' OR sqlc.arg(kind_filter)::text = 'individual')
      AND (sqlc.arg(residency_filter)::text = '' OR sqlc.arg(residency_filter)::text = 'unknown')
      AND (
        sqlc.arg(account_filter)::text = ''
        OR (sqlc.arg(account_filter)::text = 'active' AND u.status = 'active')
        OR (sqlc.arg(account_filter)::text = 'deactivated' AND u.status = 'deactivated')
        OR (sqlc.arg(account_filter)::text = 'no_account' AND i.password_hash IS NULL)
        OR (sqlc.arg(account_filter)::text = 'staff' AND u.role = 'admin')
      )
    )
)
SELECT
  id,
  identity_id,
  email,
  email_verified_at,
  phone,
  display_name,
  mailing_address_json,
  has_account,
  role,
  status,
  created_at,
  vessel_count,
  balance_cents,
  has_billing_history
FROM base
WHERE
  sqlc.arg(has_selected_ids)::boolean
  OR (
    (
      sqlc.arg(holds_filter)::text = ''
      OR (sqlc.arg(holds_filter)::text = 'any' AND (has_active_permit OR has_waitlist))
      OR (sqlc.arg(holds_filter)::text = 'active_permit' AND has_active_permit)
      OR (sqlc.arg(holds_filter)::text = 'waitlisted' AND has_waitlist)
      OR (sqlc.arg(holds_filter)::text = 'none' AND NOT has_active_permit AND NOT has_waitlist)
    )
    AND (
      sqlc.arg(view_name)::text = 'all'
      OR (sqlc.arg(view_name)::text = 'holders' AND has_active_permit)
      OR (sqlc.arg(view_name)::text = 'waiting' AND has_waitlist)
      OR (sqlc.arg(view_name)::text = 'balance_due' AND balance_cents > 0)
      OR (sqlc.arg(view_name)::text = 'no_account' AND NOT has_account)
      OR (sqlc.arg(view_name)::text = 'organizations' AND FALSE)
    )
  )
ORDER BY
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN lower(sort_label) END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN lower(sort_label) END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'asc' THEN sort_label END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'name' AND sqlc.arg(sort_dir)::text = 'desc' THEN sort_label END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessels' AND sqlc.arg(sort_dir)::text = 'asc' THEN vessel_count END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'vessels' AND sqlc.arg(sort_dir)::text = 'desc' THEN vessel_count END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'balance' AND sqlc.arg(sort_dir)::text = 'asc' THEN balance_cents END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'balance' AND sqlc.arg(sort_dir)::text = 'desc' THEN balance_cents END DESC,
  CASE WHEN sqlc.arg(sort_key)::text = 'customerSince' AND sqlc.arg(sort_dir)::text = 'asc' THEN created_at END ASC,
  CASE WHEN sqlc.arg(sort_key)::text = 'customerSince' AND sqlc.arg(sort_dir)::text = 'desc' THEN created_at END DESC,
  CASE WHEN sqlc.arg(sort_dir)::text = 'asc' THEN id END ASC,
  CASE WHEN sqlc.arg(sort_dir)::text = 'desc' THEN id END DESC;
