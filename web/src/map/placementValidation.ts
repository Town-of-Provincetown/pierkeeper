import { api } from "../auth/csrf";
import { distanceMeters } from "../lib/circle";
import { geo, type Point } from "../lib/geojson";

export interface PlacementValidationOutcome {
  valid: boolean;
  reasons: string[];
  message: string | null;
  radiusM: number | null;
  minDepthM: number | null;
}

const HAZARD_LABELS: Record<string, string> = {
  outside_mooring_field: "Point is outside any mooring field.",
  in_restricted_area: "Inside restricted area.",
  too_close_to_mooring: "Too close to another mooring.",
  too_shallow: "Too shallow for this vessel.",
};

/**
 * Formats spatial validation failures for the live-chart placement bar and forms.
 */
export function formatPlacementHazards(
  reasons: readonly string[],
  serverMessage?: string | null,
): string {
  const trimmed = serverMessage?.trim();
  if (trimmed) return trimmed;
  if (reasons.length === 0) return "Location is not allowed.";
  return reasons.map((code) => HAZARD_LABELS[code] ?? code.replace(/_/g, " ")).join(" ");
}

/**
 * Returns IDs of active moorings whose swing circle overlaps a candidate point and radius.
 */
export function findOverlappingMooringIds(
  point: readonly [number, number] | { lng: number; lat: number } | null | undefined,
  radiusM: number | null | undefined,
  moorings: GeoJSON.FeatureCollection | readonly GeoJSON.Feature[] | unknown,
  defaultRadiusM: number,
  excludeMooringId?: string | null,
): string[] {
  if (!point || !moorings || !(radiusM && radiusM > 0)) return [];
  const features: readonly GeoJSON.Feature[] = Array.isArray(moorings)
    ? (moorings as readonly GeoJSON.Feature[])
    : typeof moorings === "object" &&
        moorings !== null &&
        "features" in moorings &&
        Array.isArray((moorings as { features?: unknown }).features)
      ? (moorings as GeoJSON.FeatureCollection).features
      : [];
  if (features.length === 0) return [];

  const [lng, lat] = Array.isArray(point)
    ? point
    : [(point as { lng: number; lat: number }).lng, (point as { lng: number; lat: number }).lat];
  if (!Number.isFinite(lng) || !Number.isFinite(lat)) return [];

  const overlapping: string[] = [];
  for (const f of features) {
    if (f.geometry?.type !== "Point") continue;
    const props = (f.properties ?? {}) as Record<string, unknown>;
    const mooringId = typeof props.id === "string" ? props.id : String(props.id ?? "");
    if (!mooringId || (excludeMooringId && mooringId === excludeMooringId)) continue;
    if (props.status === "removed") continue;
    const coords = f.geometry.coordinates;
    if (!Array.isArray(coords) || coords.length < 2) continue;
    const otherRadius =
      typeof props.reservedRadiusM === "number" && props.reservedRadiusM > 0
        ? props.reservedRadiusM
        : defaultRadiusM;
    if (distanceMeters(lng, lat, coords[0], coords[1]) <= (radiusM + otherRadius) * 1.005) {
      overlapping.push(mooringId);
    }
  }
  return overlapping;
}

/**
 * Calls POST /moorings/validate to check spatial placement rules for one candidate point.
 */
export async function validatePlacementPoint(params: {
  lng: number;
  lat: number;
  radiusM?: number | null;
  excludeMooringId?: string | null;
  vesselLoaFt?: number | null;
}): Promise<PlacementValidationOutcome | null> {
  const point: Point = { type: "Point", coordinates: [params.lng, params.lat] };
  const body: {
    point: ReturnType<typeof geo>;
    radiusM?: number | null;
    excludeMooringId?: string | null;
    vesselLoaFt?: number | null;
  } = {
    point: geo(point),
  };
  if (params.radiusM != null && params.radiusM > 0) body.radiusM = params.radiusM;
  if (params.excludeMooringId) body.excludeMooringId = params.excludeMooringId;
  if (params.vesselLoaFt != null && params.vesselLoaFt > 0) body.vesselLoaFt = params.vesselLoaFt;

  const { data, response } = await api.POST("/moorings/validate", { body });
  if (!response.ok || !data) return null;
  return {
    valid: Boolean(data.valid),
    reasons: Array.isArray(data.reasons) ? data.reasons : [],
    message: typeof data.message === "string" ? data.message : null,
    radiusM: typeof data.radiusM === "number" ? data.radiusM : null,
    minDepthM: typeof data.minDepthM === "number" ? data.minDepthM : null,
  };
}
