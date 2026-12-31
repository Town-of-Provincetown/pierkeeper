-- 0185: Map layers from public data catalogs.
--
-- A super user approves a catalog: the address of a published map layer list. The server reads
-- the list again every few minutes and keeps the last good copy, so a map always shows the
-- latest data and still works when the catalog does not answer. The admins of each municipality
-- choose which layers their map offers.
CREATE TABLE map_catalogs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    url         text NOT NULL UNIQUE CHECK (char_length(url) BETWEEN 1 AND 2000),
    title       text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 400),
    -- The drawable layers, with the address of the latest file of each one (mapcatalogs.Layer).
    layers      jsonb NOT NULL CHECK (jsonb_typeof(layers) = 'array'),
    checked_at  timestamptz NOT NULL DEFAULT now(),
    -- The reason the last read failed. Empty after a good read.
    check_error text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

GRANT SELECT, INSERT, UPDATE, DELETE ON map_catalogs TO harbor_app;

-- A choice stays when the catalog stops listing the layer, so the layer comes back by itself.
CREATE TABLE tenant_catalog_layers (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    catalog_id uuid NOT NULL REFERENCES map_catalogs (id) ON DELETE CASCADE,
    layer_id   text NOT NULL CHECK (char_length(layer_id) BETWEEN 1 AND 80),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, catalog_id, layer_id)
);
CREATE INDEX tenant_catalog_layers_catalog_idx ON tenant_catalog_layers (catalog_id);

ALTER TABLE tenant_catalog_layers ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_catalog_layers FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON tenant_catalog_layers
    USING      (tenant_id = current_setting('app.current_tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('app.current_tenant_id', true)::uuid);

GRANT SELECT, INSERT, UPDATE, DELETE ON tenant_catalog_layers TO harbor_app;
