// layerIds names every source and layer of a harbor drawn on a map (map/harborLayers.ts). It
// imports nothing, so harborLayers.ts and layerToggles.ts can both use it.

// The names of the harbor sources and layers. A name is not an id: layerId(prefix, name) makes
// the id. The vector names are drawn for the town's own harbor and for another town on the root
// map; the raster names only for the town's own harbor (prefix "").
export const HARBOR_SOURCE_NAMES = ["approved", "harbors", "restricted", "mooring-field", "permit-areas", "moorings", "mooring-circles", "patons", "eelgrass", "mooring-blocks", "structures", "inventory-groups", "inventory-units", "inventory-unit-areas", "inventory-unit-area-labels"] as const;
export const HARBOR_LAYER_NAMES = ["approved-fill", "harbor-line", "restricted-fill", "restricted-line", "mooring-field-fill", "mooring-field-line", "permit-areas-fill", "permit-areas-line", "permit-areas-pt", "permit-areas-label", "moorings-selected", "moorings-pt", "moorings-label", "mooring-circles-fill", "mooring-circles-line", "patons-pt", "patons-label", "eelgrass-line", "mooring-blocks-pt", "structures-line", "structures-3d", "inventory-groups-pt", "inventory-groups-label", "inventory-units-pt", "inventory-units-label", "inventory-unit-areas-fill", "inventory-unit-areas-line", "inventory-unit-areas-label"] as const;
export const HARBOR_RASTER_SOURCE_NAMES = ["depth-tiles", "sonar-tiles"] as const;
export const HARBOR_RASTER_LAYER_NAMES = ["depth-raster", "sonar-raster"] as const;
export type HarborSourceName = (typeof HARBOR_SOURCE_NAMES)[number] | (typeof HARBOR_RASTER_SOURCE_NAMES)[number];
export type HarborLayerName = (typeof HARBOR_LAYER_NAMES)[number] | (typeof HARBOR_RASTER_LAYER_NAMES)[number];

// The prefix of the town's own harbor. Its ids are the plain names.
export const OWN_PREFIX = "";

// layerId is the ONLY place that builds a harbor source or layer id. The prefix "" gives the
// plain names; the root map draws another town with the prefix "t:<slug>:" (map/regionClick.ts).
// The name is typed, so a misspelled name does not compile.
export function layerId(prefix: string, name: HarborLayerName | HarborSourceName): string {
  return prefix + name;
}
