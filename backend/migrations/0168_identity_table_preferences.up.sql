-- 0168: Personal versioned table preferences (#170 / GH151-U02).
-- Global identity-owned table (no RLS; scope_key separates platform and municipality scopes),
-- alongside identities.admin_navigation_order. Relies on 0005 ALTER DEFAULT PRIVILEGES for harbor_app.
CREATE TABLE identity_table_preferences (
  identity_id    uuid NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
  list_key       text NOT NULL CHECK (char_length(list_key) BETWEEN 1 AND 64),
  tenant_id      uuid REFERENCES tenants(id) ON DELETE CASCADE,
  scope_key      uuid GENERATED ALWAYS AS (COALESCE(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid)) STORED,
  schema_version integer NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
  preferences    jsonb NOT NULL CHECK (jsonb_typeof(preferences) = 'object' AND octet_length(preferences::text) <= 16384),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (identity_id, list_key, scope_key)
);

CREATE INDEX idx_identity_table_preferences_tenant ON identity_table_preferences (tenant_id) WHERE tenant_id IS NOT NULL;
