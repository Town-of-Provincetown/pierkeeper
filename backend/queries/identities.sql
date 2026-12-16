-- queries/identities.sql — the global identity (non-RLS; run via store.Queries()/WithTx).
-- An identity is one account per email across the whole platform: it owns the credential, the
-- super-admin capability, and the global applicant-profile values. The identity_auth_tokens
-- (claim/reset/verify) here are also non-RLS — a claim link covers every municipality at once.

-- name: GetIdentityByEmail :one
SELECT i.id, COALESCE(pe.email, ie_m.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.password_hash, pe.verified_at AS email_verified_at, i.display_name, i.status, i.is_platform_admin
FROM identity_emails ie_m
JOIN identities i ON i.id = ie_m.identity_id
LEFT JOIN identity_emails pe ON pe.identity_id = i.id AND pe.is_primary
WHERE ie_m.email = lower(sqlc.arg('email')::text);

-- name: GetIdentityForLogin :one
-- Lock the credential and its limit for the entire authentication transaction.
SELECT i.id, i.password_hash, i.status, i.failed_login_attempts, i.login_window_started_at, i.login_locked_until
FROM identity_emails ie
JOIN identities i ON i.id = ie.identity_id
WHERE ie.email = lower(sqlc.arg('email')::text)
FOR UPDATE OF i;

-- name: SetIdentityLoginAttempts :exec
UPDATE identities
SET failed_login_attempts = $2, login_window_started_at = $3, login_locked_until = $4
WHERE id = $1;

-- name: GetIdentityByID :one
SELECT i.id, COALESCE(ie.email, '')::text AS email, COALESCE(i.phone, '')::text AS phone, i.password_hash, ie.verified_at AS email_verified_at, i.display_name, i.status, i.is_platform_admin, i.photo_updated_at, i.admin_navigation_order, i.login_locked_until
FROM identities i
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE i.id = $1;

-- name: CreateIdentity :one
-- email and phone are both optional; email is normalized into identity_emails when non-empty.
-- The caller passes a normalized E.164 phone.
WITH ins AS (
    INSERT INTO identities (phone, password_hash, display_name)
    VALUES (sqlc.narg('phone'), sqlc.arg('password_hash'), sqlc.arg('display_name'))
    RETURNING id, phone, password_hash, display_name, status, is_platform_admin, created_at
),
ins_email AS (
    INSERT INTO identity_emails (identity_id, email, is_primary, verified_at, created_at)
    SELECT ins.id, lower(trim(sqlc.narg('email')::text)), true, NULL, ins.created_at
    FROM ins
    WHERE NULLIF(trim(sqlc.narg('email')::text), '') IS NOT NULL
    RETURNING identity_id, email, verified_at
)
SELECT ins.id, COALESCE(ie.email, '')::text AS email, COALESCE(ins.phone, '')::text AS phone, ins.password_hash, ie.verified_at AS email_verified_at, ins.display_name, ins.status, ins.is_platform_admin
FROM ins
LEFT JOIN ins_email ie ON ie.identity_id = ins.id;

-- name: SetIdentityPassword :exec
WITH upd AS (
    UPDATE identities i
    SET password_hash = $2, failed_login_attempts = 0, login_window_started_at = NULL, login_locked_until = NULL
    WHERE i.id = $1
    RETURNING i.id
)
UPDATE identity_emails ie
SET verified_at = COALESCE(ie.verified_at, now())
FROM upd
WHERE ie.identity_id = upd.id AND ie.is_primary;

-- name: SetIdentityVerified :exec
UPDATE identity_emails SET verified_at = now() WHERE identity_id = $1 AND is_primary;

-- name: SetIdentityPhone :exec
UPDATE identities SET phone = $2 WHERE id = $1;

-- name: SetIdentityEmail :execrows
-- Adds an email to an account that has none. Never changes an existing email.
INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
SELECT sqlc.arg('id')::uuid, lower(trim(sqlc.narg('email')::text)), true, NULL
WHERE NULLIF(trim(sqlc.narg('email')::text), '') IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM identity_emails WHERE identity_id = sqlc.arg('id')::uuid);

-- name: ListIdentityEmails :many
SELECT id, identity_id, email, is_primary, verified_at, created_at
FROM identity_emails
WHERE identity_id = $1
ORDER BY is_primary DESC, created_at ASC;

-- name: GetIdentityEmailMatch :one
SELECT identity_id, email, is_primary, verified_at
FROM identity_emails
WHERE email = lower(sqlc.arg('email')::text);

-- name: GetIdentityByPhoneInTown :many
-- Records in the current town with this phone. Run inside WithTenantTx: RLS limits it to the town.
SELECT u.id, COALESCE(i.display_name, '')::text AS name, u.identity_id
FROM users u JOIN identities i ON i.id = u.identity_id
WHERE i.phone = $1;

-- name: SetIdentityDisplayName :exec
UPDATE identities SET display_name = $2 WHERE id = $1;

-- name: GetIdentityProfileValues :one
-- The profile key "phone" is the account's phone: identities.phone wins over a legacy text value
-- left in profile_values.
SELECT (CASE WHEN phone IS NULL THEN profile_values
             ELSE profile_values || jsonb_build_object('phone', phone) END)::jsonb AS profile_values
FROM identities WHERE id = $1;

-- name: UpdateIdentityProfileValues :exec
UPDATE identities SET profile_values = $2 WHERE id = $1;

-- NOTE: the cross-tenant membership read for the apex chooser does NOT live here — `users` is
-- FORCE RLS and sqlc's analyzer can't infer columns from the SECURITY DEFINER identity_memberships()
-- table-function (and Postgres rejects a column-def list for a RETURNS TABLE function). It is a
-- hand-written pgx query in internal/auth (Service.ListMemberships) calling identity_memberships($1).

-- name: GetMembership :one
-- The membership (if any) for an identity at a tenant. Filters on tenant_id too so it is
-- correct whether or not it runs inside WithTenantTx.
SELECT u.id, u.tenant_id, u.identity_id, COALESCE(ie.email, '')::text AS email, u.role, u.status, u.permissions
FROM users u
JOIN identities i ON i.id = u.identity_id
LEFT JOIN identity_emails ie ON ie.identity_id = i.id AND ie.is_primary
WHERE u.identity_id = $1 AND u.tenant_id = $2;

-- name: InsertIdentityAuthToken :exec
INSERT INTO identity_auth_tokens (identity_id, kind, token_hash, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5);

-- name: GetLatestSetPasswordToken :one
SELECT id, created_at
FROM identity_auth_tokens
WHERE identity_id = $1 AND kind = 'set_password'
ORDER BY created_at DESC
LIMIT 1;

-- name: ConsumeIdentityAuthToken :one
UPDATE identity_auth_tokens SET consumed_at = now()
WHERE token_hash = $1 AND kind = $2 AND consumed_at IS NULL AND expires_at > now()
RETURNING identity_id;

-- The person's profile photo (migration 0085): the keys of the original and the thumbnail in
-- the object store, and when it was last set (the ETag / cache-busting value).
-- name: GetIdentityPhoto :one
SELECT photo_key, photo_thumb_key, photo_content_type, photo_updated_at FROM identities WHERE id = $1;

-- name: SetIdentityPhoto :one
UPDATE identities SET photo_key = $2, photo_thumb_key = $3, photo_content_type = $4, photo_updated_at = now()
WHERE id = $1 RETURNING photo_updated_at;

-- name: ClearIdentityPhoto :exec
UPDATE identities SET photo_key = '', photo_thumb_key = '', photo_content_type = '', photo_updated_at = NULL
WHERE id = $1;

-- name: SetIdentityAdminNavigation :execrows
UPDATE identities SET admin_navigation_order = $2
WHERE id = $1 AND admin_navigation_order IS DISTINCT FROM $2;

-- name: IdentityInOtherTowns :one
-- True when the identity has a record in a town other than the current one. users is FORCE RLS,
-- so the answer comes from a SECURITY DEFINER function (migration 0114).
SELECT identity_in_other_towns(sqlc.arg(identity_id)::uuid, sqlc.arg(tenant_id)::uuid)::boolean AS in_other_towns;

-- name: GetPendingEmailChange :one
SELECT id, identity_id, new_email, expires_at, created_at
FROM email_change_tokens
WHERE identity_id = $1 AND used_at IS NULL AND expires_at > now()
ORDER BY created_at DESC
LIMIT 1;

-- name: InvalidatePendingEmailChanges :exec
UPDATE email_change_tokens
SET used_at = now()
WHERE identity_id = $1 AND used_at IS NULL;

-- name: InsertEmailChangeToken :one
INSERT INTO email_change_tokens (identity_id, new_email, token_hash, expires_at)
VALUES ($1, lower(trim(sqlc.arg('new_email')::text)), $2, $3)
RETURNING id, identity_id, new_email, expires_at, created_at;

-- name: ConsumeEmailChangeToken :one
UPDATE email_change_tokens
SET used_at = now()
WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now()
RETURNING id, identity_id, new_email;

-- name: DeleteIdentityEmailAlias :exec
DELETE FROM identity_emails
WHERE identity_id = $1 AND email = lower(trim(sqlc.arg('email')::text)) AND NOT is_primary;

-- name: UpsertIdentityPrimaryEmail :exec
INSERT INTO identity_emails (identity_id, email, is_primary, verified_at)
VALUES ($1, lower(trim(sqlc.arg('email')::text)), true, now())
ON CONFLICT (identity_id) WHERE is_primary
DO UPDATE SET email = EXCLUDED.email, verified_at = EXCLUDED.verified_at;
