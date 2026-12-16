import type * as maplibregl from "maplibre-gl";
import { apiUrl } from "../lib/appBase";
import { layerId, OWN_PREFIX, type HarborLayerName, type HarborSourceName } from "./layerIds";

export const SONAR_RASTER_OPACITY = 0.85;

// Place sonar-raster below depth-raster so depth colors read over sonar imagery.
const SONAR_BELOW_LAYERS = [
  "depth-raster",
  "approved-fill",
  "harbor-line",
  "restricted-fill",
  "mooring-field-fill",
  "permit-areas-fill",
  "permit-areas-pt",
  "eelgrass-line",
  "mooring-blocks-pt",
  "moorings-pt",
] as const satisfies readonly HarborLayerName[];

// addSonarRaster adds the sonar tile source and raster layer when the user turns Sonar on.
export function addSonarRaster(map: maplibregl.Map, prefix: string = OWN_PREFIX, strength = 1): void {
  const id = (n: HarborLayerName | HarborSourceName) => layerId(prefix, n);
  if (!map.getSource(id("sonar-tiles"))) {
    map.addSource(id("sonar-tiles"), {
      type: "raster",
      tiles: [apiUrl("/map/sonar-tiles/{z}/{x}/{y}.png")],
      tileSize: 256,
    });
  }
  if (!map.getLayer(id("sonar-raster"))) {
    const below = SONAR_BELOW_LAYERS.map(id).find((x) => map.getLayer(x));
    map.addLayer(
      {
        id: id("sonar-raster"),
        type: "raster",
        source: id("sonar-tiles"),
        paint: { "raster-opacity": SONAR_RASTER_OPACITY * strength },
      },
      below,
    );
  }
}

// removeSonarRaster removes the sonar raster layer and tile source when the user turns Sonar off.
export function removeSonarRaster(map: maplibregl.Map, prefix: string = OWN_PREFIX): void {
  const id = (n: HarborLayerName | HarborSourceName) => layerId(prefix, n);
  if (map.getLayer(id("sonar-raster"))) map.removeLayer(id("sonar-raster"));
  if (map.getSource(id("sonar-tiles"))) map.removeSource(id("sonar-tiles"));
}
