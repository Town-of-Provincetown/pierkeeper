-- queries/table_preferences.sql — personal versioned table preferences (#170 / GH151-U02).
-- Non-RLS identity-owned table; run via store.WithTx or store.Queries.

-- name: ListIdentityTablePreferences :many
SELECT identity_id, list_key, tenant_id, scope_key, schema_version, preferences, updated_at
FROM identity_table_preferences
WHERE identity_id = $1
  AND scope_key = COALESCE(sqlc.narg(tenant_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
ORDER BY list_key;

-- name: GetIdentityTablePreference :one
SELECT identity_id, list_key, tenant_id, scope_key, schema_version, preferences, updated_at
FROM identity_table_preferences
WHERE identity_id = $1
  AND list_key = $2
  AND scope_key = COALESCE(sqlc.narg(tenant_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid);

-- name: UpsertIdentityTablePreference :one
INSERT INTO identity_table_preferences (
  identity_id,
  list_key,
  tenant_id,
  schema_version,
  preferences
)
VALUES ($1, $2, sqlc.narg(tenant_id)::uuid, $3, $4)
ON CONFLICT (identity_id, list_key, scope_key) DO UPDATE
SET schema_version = EXCLUDED.schema_version,
    preferences = EXCLUDED.preferences,
    updated_at = now()
RETURNING identity_id, list_key, tenant_id, scope_key, schema_version, preferences, updated_at;

-- name: DeleteIdentityTablePreference :execrows
DELETE FROM identity_table_preferences
WHERE identity_id = $1
  AND list_key = $2
  AND scope_key = COALESCE(sqlc.narg(tenant_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid);
