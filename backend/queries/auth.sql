-- Tenant memberships (users) run inside WithTenantTx, so RLS scopes them to the current tenant.
-- The credential, verification, display_name + global profile live on the joined identity
-- (migration 0054 dropped the dead users credential/profile columns).

-- name: GetUserByID :one
-- A membership + the identity-owned display_name/email_verified + invite eligibility fields.
SELECT u.id, u.tenant_id, u.identity_id, COALESCE(ie.email, '')::text AS email, u.role, u.status,
       COALESCE(i.phone, '')::text AS phone, ie.verified_at AS email_verified_at, i.display_name, i.photo_updated_at,
       i.status AS identity_status, (COALESCE(i.password_hash, '') <> '')::bool AS has_password, i.login_locked_until,
       last_invite.created_at AS last_invite_sent_at
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT t.created_at
  FROM identity_auth_tokens t
  WHERE t.identity_id = i.id AND t.kind = 'set_password'
  ORDER BY t.created_at DESC
  LIMIT 1
) last_invite ON true
WHERE u.id = $1;

-- name: GetUserForInvite :one
-- Locks the identity row so parallel invite requests serialize before checking the 15-minute cooldown.
-- Runs inside WithTenantTx so RLS confines u.id to the current town.
SELECT u.id, u.tenant_id, u.identity_id, COALESCE(ie.email, '')::text AS email, u.role, u.status,
       i.display_name, i.status AS identity_status, (COALESCE(i.password_hash, '') <> '')::bool AS has_password, i.login_locked_until
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.id = $1
FOR UPDATE OF i;

-- name: CreateMembership :one
-- The unified-identity membership insert: links a global identity to a tenant. email is
-- denormalized from the identity; NULL for a person with no email. Runs inside WithTenantTx (users is RLS-forced).
INSERT INTO users (tenant_id, identity_id, email, role, status)
VALUES ($1, $2, $3, $4, 'active')
RETURNING id, tenant_id, identity_id, COALESCE(email, '')::text AS email, role, status;

-- name: PromoteToAdmin :one
-- Makes an existing record an active admin (a grant to a person who already has a record).
UPDATE users SET role = 'admin', status = 'active' WHERE id = $1
RETURNING id, tenant_id, identity_id, role, status;

-- name: DeactivateUser :execrows
-- 0 rows: no such member, or already deactivated (no change, so no feed row).
UPDATE users SET status = 'deactivated' WHERE id = $1 AND status <> 'deactivated';

-- name: ReactivateUser :execrows
-- 0 rows: no such member, or already active (no change, so no feed row).
UPDATE users SET status = 'active' WHERE id = $1 AND status <> 'active';

-- name: ListTenantAdmins :many
SELECT u.id, COALESCE(ie.email, '')::text AS email, u.role, u.status, ie.verified_at AS email_verified_at, i.display_name, u.created_at,
       i.status AS identity_status, (COALESCE(i.password_hash, '') <> '')::bool AS has_password, i.login_locked_until,
       last_invite.created_at AS last_invite_sent_at
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN LATERAL (
  SELECT t.created_at
  FROM identity_auth_tokens t
  WHERE t.identity_id = i.id AND t.kind = 'set_password'
  ORDER BY t.created_at DESC
  LIMIT 1
) last_invite ON true
WHERE u.role = 'admin' ORDER BY u.created_at;

-- name: ListTenantUsers :many
-- All tenant users (RLS-scoped), optionally filtered by role, with a global vessel count.
-- role: 'all' (no filter), 'admin', or 'user'. display_name/email_verified come from the
-- identity; the vessel count is the person's identity's (global) vessels.
SELECT u.id, COALESCE(ie.email, '')::text AS email, u.role, u.status, ie.verified_at AS email_verified_at, i.display_name, i.photo_updated_at, u.created_at,
       COALESCE(i.phone, '')::text AS phone,
       COALESCE(vc.cnt, 0)::int AS vessel_count,
       i.status AS identity_status, (COALESCE(i.password_hash, '') <> '')::bool AS has_password, i.login_locked_until,
       last_invite.created_at AS last_invite_sent_at
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
LEFT JOIN (SELECT identity_id, count(*) AS cnt FROM vessels GROUP BY identity_id) vc ON vc.identity_id = u.identity_id
LEFT JOIN LATERAL (
  SELECT t.created_at
  FROM identity_auth_tokens t
  WHERE t.identity_id = i.id AND t.kind = 'set_password'
  ORDER BY t.created_at DESC
  LIMIT 1
) last_invite ON true
WHERE (sqlc.arg(role)::text = 'all' OR u.role = sqlc.arg(role)::text)
ORDER BY u.created_at;

-- name: CountPeopleDirectoryViews :one
-- Server viewCounts and filtered total for GET /admin/people/directory (#180).
-- Runs inside WithTenantTx so RLS scopes users, permits, permit_applications, and charges.
WITH base AS (
  SELECT
    u.id,
    (i.password_hash IS NOT NULL)::bool AS has_account,
    EXISTS (
      SELECT 1 FROM permits pm
      WHERE pm.holder_user_id = u.id AND pm.status = 'active'
    ) AS has_active_permit,
    EXISTS (
      SELECT 1 FROM permit_applications pa
      WHERE pa.user_id = u.id AND pa.status IN ('waitlisted', 'offered')
    ) AS has_waitlist,
    COALESCE((
      SELECT SUM(c.amount_cents)
      FROM charges c
      WHERE c.holder_user_id = u.id AND c.status = 'owed'
    ), 0)::int AS balance_cents
  FROM users u
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  WHERE
    (
      sqlc.arg(pattern)::text = ''
      OR i.display_name ILIKE sqlc.arg(pattern)
      OR (i.profile_values->>'full_name') ILIKE sqlc.arg(pattern)
      OR ie.email ILIKE sqlc.arg(pattern)
      OR i.phone ILIKE sqlc.arg(pattern)
      OR (sqlc.arg(phone_digits)::text <> '' AND regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(phone_digits)::text || '%')
      OR EXISTS (
        SELECT 1 FROM identity_emails ie_s
        WHERE ie_s.identity_id = i.id AND ie_s.email ILIKE sqlc.arg(pattern)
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
),
filtered AS (
  SELECT * FROM base
  WHERE (
    sqlc.arg(holds_filter)::text = ''
    OR (sqlc.arg(holds_filter)::text = 'any' AND (has_active_permit OR has_waitlist))
    OR (sqlc.arg(holds_filter)::text = 'active_permit' AND has_active_permit)
    OR (sqlc.arg(holds_filter)::text = 'waitlisted' AND has_waitlist)
    OR (sqlc.arg(holds_filter)::text = 'none' AND NOT has_active_permit AND NOT has_waitlist)
  )
)
SELECT
  COUNT(*)::int AS all_count,
  COUNT(*) FILTER (WHERE has_active_permit)::int AS holders_count,
  COUNT(*) FILTER (WHERE has_waitlist)::int AS waiting_count,
  COUNT(*) FILTER (WHERE balance_cents > 0)::int AS balance_due_count,
  COUNT(*) FILTER (WHERE NOT has_account)::int AS no_account_count,
  0::int AS organizations_count
FROM filtered;

-- name: ListPeopleDirectory :many
-- Paged People directory rows for GET /admin/people/directory (#180).
-- Runs inside WithTenantTx (RLS on users, permits, permit_applications, charges).
-- vessel_count counts all non-removed global vessels owned by the identity (integer only).
WITH base AS (
  SELECT
    u.id,
    u.identity_id,
    COALESCE(ie.email, '')::text AS email,
    ie.verified_at AS email_verified_at,
    COALESCE(i.phone, '')::text AS phone,
    i.display_name,
    i.photo_updated_at,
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
    COALESCE(NULLIF(i.display_name, ''), NULLIF(ie.email, ''), NULLIF(i.phone, ''), '')::text AS sort_label
  FROM users u
  JOIN identities i ON i.id = u.identity_id
  LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
  WHERE
    (
      sqlc.arg(pattern)::text = ''
      OR i.display_name ILIKE sqlc.arg(pattern)
      OR (i.profile_values->>'full_name') ILIKE sqlc.arg(pattern)
      OR ie.email ILIKE sqlc.arg(pattern)
      OR i.phone ILIKE sqlc.arg(pattern)
      OR (sqlc.arg(phone_digits)::text <> '' AND regexp_replace(COALESCE(i.phone, ''), '\D', '', 'g') LIKE '%' || sqlc.arg(phone_digits)::text || '%')
      OR EXISTS (
        SELECT 1 FROM identity_emails ie_s
        WHERE ie_s.identity_id = i.id AND ie_s.email ILIKE sqlc.arg(pattern)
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
SELECT
  id,
  identity_id,
  email,
  email_verified_at,
  phone,
  display_name,
  photo_updated_at,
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
  CASE WHEN sqlc.arg(sort_dir)::text = 'desc' THEN id END DESC
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::int;

-- name: ListPeopleDirectoryActivePermits :many
SELECT
  pm.id,
  pm.holder_user_id,
  pm.permit_number,
  pt.name AS permit_type_name,
  COALESCE(m.label, ul.label, '')::text AS location_label,
  pm.mooring_id
FROM permits pm
JOIN permit_types pt ON pt.id = pm.permit_type_id
LEFT JOIN moorings m ON m.id = pm.mooring_id
LEFT JOIN LATERAL (
  SELECT string_agg(CASE WHEN a2.kind = 'unit' AND a2.code <> '' THEN a2.code ELSE a2.name END, ' › ' ORDER BY array_position(u2.path, a2.id)) AS label
  FROM inventory_nodes u2
  JOIN inventory_nodes a2 ON a2.id = ANY(u2.path)
  WHERE u2.id = pm.inventory_unit_id
) ul ON true
WHERE pm.holder_user_id = ANY(sqlc.arg(user_ids)::uuid[])
  AND pm.status = 'active'
ORDER BY pm.created_at DESC, pm.id;

-- name: ListPeopleDirectoryWaitlists :many
SELECT
  pa.id,
  pa.user_id,
  pa.status,
  pa.application_number,
  pa.created_at,
  pt.name AS permit_type_name,
  COALESCE(m.label, '')::text AS location_label,
  pa.offered_mooring_id AS mooring_id
FROM permit_applications pa
JOIN permit_types pt ON pt.id = pa.permit_type_id
LEFT JOIN moorings m ON m.id = pa.offered_mooring_id
WHERE pa.user_id = ANY(sqlc.arg(user_ids)::uuid[])
  AND pa.status IN ('waitlisted', 'offered')
ORDER BY pa.waitlisted_at ASC NULLS LAST, pa.created_at ASC, pa.id;

-- name: ListPeopleDirectoryFactorKinds :many
SELECT u.id AS user_id, array_agg(DISTINCT f.kind ORDER BY f.kind)::text[] AS kinds
FROM users u
JOIN identity_factors f ON f.identity_id = u.identity_id
WHERE u.id = ANY(sqlc.arg(user_ids)::uuid[])
GROUP BY u.id;
