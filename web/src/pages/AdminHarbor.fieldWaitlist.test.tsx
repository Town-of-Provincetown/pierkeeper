import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import AdminHarbor from "./AdminHarbor";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { parsePointText, parseRingText, pointToText, ringToText, firstRing } from "../map/geomText";
import { mapMock } from "../test/maplibreMock";
import type { Geometry, Point } from "../lib/geojson";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

let editorTarget: { kind: string; id: string } | null = null;
let editorCoordText = "";
let editorGeom: Geometry | null = null;
let capturedFeatures: Record<
  string,
  { geometry: "point" | "polygon"; onCreate?: (geom: Geometry) => Promise<void>; onUpdate: (id: string, geom: Geometry) => Promise<void> }
> = {};
const subscribers = new Set<() => void>();
function notify() {
  subscribers.forEach((fn) => fn());
}

vi.mock("../map/useMapEditor", async () => {
  const { useState, useEffect } = await import("react");
  return {
    useMapEditor: (opts: { features: typeof capturedFeatures }) => {
      capturedFeatures = opts.features;
      const [, force] = useState(0);
      useEffect(() => {
        const fn = () => force((n) => n + 1);
        subscribers.add(fn);
        return () => {
          subscribers.delete(fn);
        };
      }, []);
      return {
        target: editorTarget,
        coordText: editorCoordText,
        setCoordText: (t: string) => {
          editorCoordText = t;
          notify();
        },
        startDraw: () => {},
        startEdit: (kind: string, id: string, geom: Geometry) => {
          editorTarget = { kind, id };
          editorGeom = geom;
          editorCoordText =
            geom.type === "Point"
              ? pointToText(geom as Point)
              : ringToText(firstRing(geom as unknown as { type: string; coordinates: unknown }));
          notify();
        },
        exitEdit: () => {
          editorTarget = null;
          editorGeom = null;
          editorCoordText = "";
          notify();
        },
        draggedGeometry: () => editorGeom,
        parseCoordText: (text?: string) => {
          if (!editorTarget) return null;
          const feat = capturedFeatures[editorTarget.kind];
          const raw = text ?? editorCoordText;
          return feat?.geometry === "point" ? parsePointText(raw) : parseRingText(raw);
        },
        setFeatureGeometry: (geom: Geometry) => {
          editorGeom = geom;
          return true;
        },
        saveDragged: async () => true,
        applyCoordText: async () => true,
        editingPolygon: editorTarget !== null && capturedFeatures[editorTarget.kind]?.geometry === "polygon",
      };
    },
  };
});

function buildMapData(northOpen: boolean) {
  return {
    settings: {
      centerLng: -70.2,
      centerLat: 42.05,
      defaultZoom: 13,
      defaultReservedRadiusM: 15,
      ownershipVisibility: "occupancy_only",
      mooringSwingAllowanceM: 5,
      depthSafetyMarginM: 0.5,
      hasDepthSurvey: false,
      hasSonarSurvey: false,
    },
    harbors: { type: "FeatureCollection", features: [] },
    restrictedAreas: { type: "FeatureCollection", features: [] },
    mooringFields: {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          geometry: { type: "Polygon", coordinates: [[[-70.22, 42.05], [-70.21, 42.05], [-70.21, 42.06], [-70.22, 42.05]]] },
          properties: { id: "mf1", name: "North field", waitlistOpen: northOpen, waitingCount: 2 },
        },
        {
          type: "Feature",
          geometry: { type: "Polygon", coordinates: [[[-70.20, 42.05], [-70.19, 42.05], [-70.19, 42.06], [-70.20, 42.05]]] },
          properties: { id: "mf2", name: "South field", waitlistOpen: true, waitingCount: 0 },
        },
      ],
    },
    moorings: { type: "FeatureCollection", features: [] },
    eelgrass: { type: "FeatureCollection", features: [] },
    mooringBlocks: { type: "FeatureCollection", features: [] },
    structures: { type: "FeatureCollection", features: [] },
    patons: { type: "FeatureCollection", features: [] },
    permitAreas: [],
    waitlistCount: 2,
  };
}

describe("AdminHarbor — mooring field waitlists", () => {
  beforeEach(() => {
    mapMock.reset();
    editorTarget = null;
    editorCoordText = "";
    editorGeom = null;
    capturedFeatures = {};
    server.use(
      http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/harbors", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/structures", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/patons", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/depth-survey", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/sonar-survey", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/sonar-survey/job", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/survey-layer/:kind", () => new HttpResponse(null, { status: 404 })),
      http.post("*/api/v1/moorings/validate", () => HttpResponse.json({ valid: true, reasons: [] })),
    );
  });

  it("shows waitlist badges in the sidebar and saves Field waitlist open on PUT", async () => {
    let northOpen = false;
    let putBody: Record<string, unknown> | null = null;
    let putId = "";
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(buildMapData(northOpen))),
      http.put("*/api/v1/admin/mooring-fields/:id", async ({ request, params }) => {
        putId = String(params.id);
        putBody = (await request.json()) as Record<string, unknown>;
        northOpen = Boolean(putBody.waitlistOpen);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);

    const heading = await screen.findByText(/Mooring fields \(2\)/);
    const listSection = heading.parentElement!;
    const northRow = within(listSection).getByText("North field").closest("li")!;
    const southRow = within(listSection).getByText("South field").closest("li")!;

    expect(within(northRow).getByText("Waitlist closed")).toBeInTheDocument();
    expect(within(southRow).getByText("Waitlist open")).toBeInTheDocument();

    await user.click(within(northRow).getByRole("button", { name: /^edit$/i }));

    const checkbox = await screen.findByLabelText("Field waitlist open");
    expect(checkbox).not.toBeChecked();
    await user.click(checkbox);

    await waitFor(() => expect(putBody).not.toBeNull());
    expect(putId).toBe("mf1");
    expect(putBody).toMatchObject({ name: "North field", waitlistOpen: true });
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    await waitFor(() => {
      const updatedNorthRow = within(listSection).getByText("North field").closest("li")!;
      expect(within(updatedNorthRow).getByText("Waitlist open")).toBeInTheDocument();
    });
  });

  it("sends waitlistOpen on POST when creating a mooring field with open waitlist checked", async () => {
    let postBody: Record<string, unknown> | null = null;
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(buildMapData(false))),
      http.post("*/api/v1/admin/mooring-fields", async ({ request }) => {
        postBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ id: "mf3", name: postBody.name, geom: postBody.geom, waitlistOpen: postBody.waitlistOpen });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    await screen.findByText(/Mooring fields \(2\)/);

    await user.click(screen.getByRole("button", { name: "Mooring field" }));
    const openCheckbox = screen.getByLabelText("Open waitlist for this field");
    await user.click(openCheckbox);

    const poly: Geometry = {
      type: "Polygon",
      coordinates: [[[-70.18, 42.04], [-70.17, 42.04], [-70.17, 42.05], [-70.18, 42.04]]],
    };
    await capturedFeatures["mooring-field"].onCreate!(poly);

    await waitFor(() => expect(postBody).not.toBeNull());
    expect(postBody).toMatchObject({ waitlistOpen: true, geom: poly });
  });
});
