import { describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import {
  findOverlappingMooringIds,
  formatPlacementHazards,
  validatePlacementPoint,
} from "./placementValidation";
import { server } from "../test/server";

const MOORING_FIXTURES: GeoJSON.FeatureCollection = {
  type: "FeatureCollection",
  features: [
    {
      type: "Feature",
      geometry: { type: "Point", coordinates: [-70.1845, 42.0584] },
      properties: { id: "m-1", status: "assigned", reservedRadiusM: 15 },
    },
    {
      type: "Feature",
      geometry: { type: "Point", coordinates: [-70.18455, 42.05845] },
      properties: { id: "m-2", status: "available" },
    },
    {
      type: "Feature",
      geometry: { type: "Point", coordinates: [-70.1845, 42.0584] },
      properties: { id: "m-removed", status: "removed", reservedRadiusM: 20 },
    },
    {
      type: "Feature",
      geometry: { type: "Point", coordinates: [-70.195, 42.065] },
      properties: { id: "m-far", status: "assigned", reservedRadiusM: 15 },
    },
  ],
};

describe("placementValidation", () => {
  it("formats server messages and placement hazard codes cleanly", () => {
    expect(formatPlacementHazards(["too_shallow"], "  Server says shallow  ")).toBe(
      "Server says shallow",
    );
    expect(
      formatPlacementHazards([
        "outside_mooring_field",
        "in_restricted_area",
        "too_close_to_mooring",
        "too_shallow",
      ]),
    ).toBe(
      "Point is outside any mooring field. Inside restricted area. Too close to another mooring. Too shallow for this vessel.",
    );
    expect(formatPlacementHazards(["custom_rule_code"])).toBe("custom rule code");
    expect(formatPlacementHazards([], "")).toBe("Location is not allowed.");
  });

  it("finds overlapping non-removed moorings from either FeatureCollection or Feature[]", () => {
    expect(findOverlappingMooringIds(null, 15, MOORING_FIXTURES, 15)).toEqual([]);
    expect(findOverlappingMooringIds([-70.1845, 42.0584], 0, MOORING_FIXTURES, 15)).toEqual([]);
    expect(findOverlappingMooringIds({ lng: Number.NaN, lat: 42.05 }, 15, MOORING_FIXTURES, 15)).toEqual([]);

    expect(
      findOverlappingMooringIds({ lng: -70.1845, lat: 42.0584 }, 15, MOORING_FIXTURES, 15),
    ).toEqual(["m-1", "m-2"]);

    expect(
      findOverlappingMooringIds([-70.1845, 42.0584], 15, MOORING_FIXTURES.features, 15, "m-1"),
    ).toEqual(["m-2"]);
  });

  it("validates points via POST /moorings/validate and handles hazard and HTTP failures", async () => {
    let lastBody: unknown = null;
    server.use(
      http.post("*/api/v1/moorings/validate", async ({ request }) => {
        lastBody = await request.json();
        return HttpResponse.json({
          valid: false,
          reasons: ["too_close_to_mooring", "in_restricted_area"],
          message: "Inside restricted channel.",
          radiusM: 18,
          minDepthM: 1.5,
        });
      }),
    );

    const hazardResult = await validatePlacementPoint({
      lng: -70.1845,
      lat: 42.0584,
      radiusM: 18,
      excludeMooringId: "m-1",
      vesselLoaFt: 32,
    });
    expect(lastBody).toEqual({
      point: { type: "Point", coordinates: [-70.1845, 42.0584] },
      radiusM: 18,
      excludeMooringId: "m-1",
      vesselLoaFt: 32,
    });
    expect(hazardResult).toEqual({
      valid: false,
      reasons: ["too_close_to_mooring", "in_restricted_area"],
      message: "Inside restricted channel.",
      radiusM: 18,
      minDepthM: 1.5,
    });

    server.use(
      http.post("*/api/v1/moorings/validate", () => new HttpResponse(null, { status: 500 })),
    );
    expect(await validatePlacementPoint({ lng: -70.18, lat: 42.05 })).toBeNull();
  });
});
