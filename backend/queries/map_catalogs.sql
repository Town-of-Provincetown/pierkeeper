-- Public data catalogs and the layers that each municipality shows (0185).

-- name: ListMapCatalogs :many
SELECT * FROM map_catalogs ORDER BY title, id;

-- name: InsertMapCatalog :one
INSERT INTO map_catalogs (url, title, layers) VALUES ($1, $2, $3) RETURNING *;

-- name: DeleteMapCatalog :one
DELETE FROM map_catalogs WHERE id = $1 RETURNING *;

-- name: ClaimStaleMapCatalogs :many
-- One server replica takes each catalog that is due, so two replicas do not read it twice.
UPDATE map_catalogs SET checked_at = now()
WHERE checked_at < sqlc.arg(before)::timestamptz
RETURNING *;

-- name: SaveMapCatalogRead :exec
UPDATE map_catalogs SET title = $2, layers = $3, checked_at = now(), check_error = '' WHERE id = $1;

-- name: SaveMapCatalogError :exec
UPDATE map_catalogs SET check_error = $2 WHERE id = $1;

-- name: ListTenantCatalogLayers :many
SELECT catalog_id, layer_id FROM tenant_catalog_layers WHERE tenant_id = $1;

-- name: AddTenantCatalogLayer :execrows
INSERT INTO tenant_catalog_layers (tenant_id, catalog_id, layer_id) VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: RemoveTenantCatalogLayer :execrows
DELETE FROM tenant_catalog_layers WHERE tenant_id = $1 AND catalog_id = $2 AND layer_id = $3;
