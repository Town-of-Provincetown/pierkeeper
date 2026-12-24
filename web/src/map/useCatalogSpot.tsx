import { useEffect, useState, type RefObject } from "react";
import type * as maplibregl from "maplibre-gl";
import { addCatalogLayer, catalogFacts, catalogHitIds, catalogLayerOf, firstMinZoom, removeCatalogLayer, type CatalogLayer } from "./catalogLayers";

export type SpotFact = { key: string; title: string; text: string };

const HIT_PX = 5;
const NONE: CatalogLayer[] = [];

// useCatalogSpot says what the catalog layers have where an admin places a mooring.
// It reads every chosen vector layer, also the ones that are off, through an invisible copy.
// `at` is the pin or the pointer. `waiting` loads the tiles before there is a point.
// null = not known yet (no point, the point is out of view, or the map is too far out for the tiles).
export function useCatalogSpot(opts: {
  mapRef: RefObject<maplibregl.Map | null>;
  ready: boolean;
  enabled: boolean;
  layers: CatalogLayer[] | undefined;
  at: { lng: number; lat: number } | null | undefined;
  waiting?: boolean;
  prefix: string;
}): SpotFact[] | null {
  const { mapRef, ready, enabled, at, waiting, prefix } = opts;
  const [facts, setFacts] = useState<SpotFact[] | null>(null);
  const layers = opts.layers ?? NONE;
  const active = ready && enabled && (!!at || !!waiting) && layers.some((l) => l.kind === "vector");
  const lng = at?.lng;
  const lat = at?.lat;

  useEffect(() => {
    const map = mapRef.current;
    if (!map || !active) return;
    const vector = layers.filter((l) => l.kind === "vector");
    for (const l of vector) addCatalogLayer(map, l, prefix, "probe");
    return () => {
      try {
        for (const l of vector) removeCatalogLayer(map, l, "probe");
      } catch {
        // The map is already removed (the page closed): its layers went with it.
      }
    };
  }, [mapRef, active, layers, prefix]);

  useEffect(() => {
    const map = mapRef.current;
    if (!map || !active || lng === undefined || lat === undefined) {
      setFacts(null);
      return;
    }
    const read = () => {
      const inView = map.getBounds().contains([lng, lat]);
      if (!inView || layers.every((l) => l.kind !== "vector" || map.getZoom() < firstMinZoom(l))) {
        setFacts(null);
        return;
      }
      const ids = catalogHitIds(map, layers, "probe");
      const p = map.project([lng, lat]);
      const hits = ids.length > 0 ? map.queryRenderedFeatures([[p.x - HIT_PX, p.y - HIT_PX], [p.x + HIT_PX, p.y + HIT_PX]], { layers: ids }) : [];
      const out = new Map<string, SpotFact>();
      for (const h of hits) {
        const l = catalogLayerOf(layers, h.layer.id);
        if (!l) continue;
        const text = catalogFacts(l, h.properties ?? {}).slice(0, 3).map((f) => `${f.label} ${f.value}`).join(" · ");
        const key = `${l.catalogId}:${l.id}:${text}`;
        if (out.size < 5) out.set(key, { key, title: l.title, text });
      }
      setFacts([...out.values()]);
    };
    read();
    // The tiles can arrive after the point does.
    map.on("idle", read);
    return () => {
      map.off("idle", read);
    };
  }, [mapRef, active, layers, lng, lat]);

  return active && at ? facts : null;
}

// CatalogSpot shows the answer below the depth readout.
export function CatalogSpot({ facts, where, compact }: { facts: SpotFact[]; where: "pin" | "pointer"; compact: boolean }) {
  return (
    <div
      role={where === "pin" ? "status" : "note"}
      aria-label={`Catalog data at the ${where}`}
      className={`absolute z-20 max-w-[calc(100%-4.5rem)] rounded-xl bg-white/90 shadow-sm text-xs text-slate-600 pointer-events-none ${
        compact ? "bottom-8 left-2 px-2.5 py-1" : "top-4 md:top-[4.5rem] left-3 md:left-1/2 md:-translate-x-1/2 px-3.5 py-2"
      }`}
    >
      {facts.length === 0 ? (
        <span>No catalog data at the {where}</span>
      ) : (
        <>
          <span className="font-medium text-slate-800">At the {where}</span>
          <ul>
            {facts.map((f) => (
              <li key={f.key}>
                <span className="font-medium text-slate-700">{f.title}</span>
                {f.text && ` · ${f.text}`}
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  );
}
