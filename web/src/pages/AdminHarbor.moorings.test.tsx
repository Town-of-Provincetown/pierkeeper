import { describe, it, expect, beforeEach, vi } from "vitest";
import { act } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import AdminHarbor from "./AdminHarbor";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { parsePointText, parseRingText, pointToText, ringToText, firstRing } from "../map/geomText";
import { mapMock } from "../test/maplibreMock";
import type { Geometry, Point } from "../lib/geojson";

// MapLibre + Terra Draw can't run in jsdom (convention #17's documented carve-out). We stub the
// map module, and replace useMapEditor with a stateful fake that captures per-feature callbacks
// and exercises coordText + setFeatureGeometry + select-mode drag updates.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

let editorTarget: { kind: string; id: string } | null = null;
let editorCoordText = "";
let editorGeom: Geometry | null = null;
let lastSetFeatureGeom: Geometry | null = null;
let capturedFeatures: Record<string, { geometry: "point" | "polygon"; onUpdate: (id: string, geom: Geometry) => Promise<void>; onChange?: (id: string, geom: Geometry) => void }> = {};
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
        return () => { subscribers.delete(fn); };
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
          editorCoordText = geom.type === "Point"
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
          lastSetFeatureGeom = geom;
          return true;
        },
        saveDragged: async () => true,
        applyCoordText: async () => true,
        editingPolygon: editorTarget !== null && capturedFeatures[editorTarget.kind]?.geometry === "polygon",
      };
    },
  };
});

const mapData = {
  settings: {
    centerLng: -70.2, centerLat: 41.05, defaultZoom: 13, defaultReservedRadiusM: 15,
    ownershipVisibility: "occupancy_only", mooringSwingAllowanceM: 5, depthSafetyMarginM: 0.5, hasDepthSurvey: false,
  },
  harbors: { type: "FeatureCollection", features: [] },
  restrictedAreas: {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Polygon", coordinates: [[[-70.2, 42.05], [-70.19, 42.05], [-70.19, 42.06], [-70.2, 42.05]]] },
        properties: { id: "r1", name: "Swim zone" },
      },
    ],
  },
  mooringFields: {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Polygon", coordinates: [[[-70.22, 42.05], [-70.21, 42.05], [-70.21, 42.06], [-70.22, 42.05]]] },
        properties: { id: "mf1", name: "North field" },
      },
    ],
  },
  moorings: {
    type: "FeatureCollection",
    features: [
      { type: "Feature", geometry: { type: "Point", coordinates: [-70.18, 42.05] }, properties: { id: "m1", label: "Mooring 1", status: "expired" } },
    ],
  },
};

function baseHandlers() {
  server.use(
    http.get("*/api/v1/map", () => HttpResponse.json(mapData)),
    http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/harbors", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/depth-survey", () => new HttpResponse(null, { status: 404 })),
    http.get("*/api/v1/admin/survey-layer/:kind", () => new HttpResponse(null, { status: 404 })),
    http.post("*/api/v1/moorings/validate", () => HttpResponse.json({ valid: true, reasons: [] })),
  );
}

describe("AdminHarbor — edit panel autosave", () => {
  beforeEach(() => {
    mapMock.reset();
    editorTarget = null;
    editorCoordText = "";
    editorGeom = null;
    lastSetFeatureGeom = null;
    capturedFeatures = {};
    baseHandlers();
  });

  it("renders read-only Status, saves Physical state changes at once, omits status from PUT, and closes on Done", async () => {
    let putBody: Record<string, unknown> | null = null;
    server.use(
      http.put("*/api/v1/admin/moorings/:id", async ({ request, params }) => {
        putBody = (await request.json()) as Record<string, unknown>;
        (putBody as Record<string, unknown>).__id = params.id;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);

    const moorings = await screen.findByText(/Moorings \(1\)/);
    const list = moorings.parentElement!;
    await user.click(within(list).getByRole("button", { name: /^edit$/i }));

    expect(screen.queryByRole("button", { name: /^save$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /apply coords/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^cancel$/i })).not.toBeInTheDocument();

    expect(screen.queryByLabelText(/^Status$/i)).not.toBeInTheDocument();
    expect(screen.getByText(/Derived from permits/i)).toBeInTheDocument();

    const select = await screen.findByLabelText(/^Physical state$/i);
    await user.selectOptions(select, "damaged");

    await waitFor(() => expect(putBody).not.toBeNull());
    expect(putBody).toMatchObject({ __id: "m1", physicalState: "damaged" });
    expect(putBody).not.toHaveProperty("status");
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    await waitFor(() => expect(screen.queryByRole("button", { name: /^Done$/i })).not.toBeInTheDocument());
  });

  it("saves dragged features at once and recovers from PUT failure via Retry", async () => {
    let failNext = true;
    const puts: Array<Record<string, unknown>> = [];
    server.use(
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        if (failNext) {
          return HttpResponse.json({ message: "Mooring outside harbor boundary." }, { status: 400 });
        }
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(1\)/);
    await user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));

    const moved = { type: "Point" as const, coordinates: [-70.21, 42.07] as [number, number] };
    await act(async () => {
      await capturedFeatures.mooring.onUpdate("m1", moved);
    });

    expect(await screen.findByText("Mooring outside harbor boundary.")).toBeInTheDocument();
    expect(puts).toHaveLength(1);

    // Clicking Done while failed keeps the panel open.
    failNext = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(puts).toHaveLength(2);
    expect(puts[1]).toMatchObject({ geom: moved });
  });

  it("validates radius and coordinates inline, updates map geometry, and flushes on blur", async () => {
    const puts: Array<Record<string, unknown>> = [];
    server.use(
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        puts.push((await request.json()) as Record<string, unknown>);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(1\)/);
    await user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));

    // Invalid radius shows inline error and skips PUT even on Done.
    const radiusInput = screen.getByLabelText(/Reserved radius/i);
    await user.type(radiusInput, "-5");
    expect(screen.getByText("Enter a number that is 0 or more.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    expect(puts).toHaveLength(0);
    expect(screen.getByLabelText(/Reserved radius/i)).toBeInTheDocument();

    // Fix radius and blur -> flushes cleanly.
    await user.clear(radiusInput);
    await user.type(radiusInput, "32.81");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Invalid coordinates show inline error and pause autosave.
    const textarea = document.querySelector("textarea")!;
    await user.clear(textarea);
    await user.type(textarea, "not-a-coord");
    expect(screen.getByText("Enter one coordinate pair as lat, lng.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    expect(puts).toHaveLength(1);

    // Valid coordinates update feature geometry in place and save without closing panel.
    await user.clear(textarea);
    await user.type(textarea, "42.12, -70.34");
    expect(lastSetFeatureGeom).toEqual({ type: "Point", coordinates: [-70.34, 42.12] });
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[1]).toMatchObject({ geom: { type: "Point", coordinates: [-70.34, 42.12] } });
    expect(screen.getByRole("button", { name: /^Done$/i })).toBeInTheDocument();
  });

  it("resets autosave error when switching to another feature", async () => {
    server.use(
      http.put("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({ message: "Save failed." }, { status: 500 }),
      ),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(1\)/);
    await user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));

    await act(async () => {
      await capturedFeatures.mooring.onUpdate("m1", { type: "Point", coordinates: [-70.2, 42.05] });
    });
    expect(await screen.findByText("Save failed.")).toBeInTheDocument();

    const restricted = screen.getByText(/Restricted areas \(1\)/);
    await user.click(within(restricted.parentElement!).getByRole("button", { name: /^edit$/i }));

    expect(screen.queryByText("Save failed.")).not.toBeInTheDocument();
    expect(await screen.findByDisplayValue("Swim zone")).toBeInTheDocument();
  });

  it("edits harbor, restricted area, and mooring field names and polygon coordinates via autosave", async () => {
    const puts: Array<{ path: string; body: Record<string, unknown> }> = [];
    server.use(
      http.get("*/api/v1/admin/harbors", () =>
        HttpResponse.json([
          {
            id: "h1",
            name: "Main Harbor",
            geom: { type: "Polygon", coordinates: [[[-70.2, 42.05], [-70.19, 42.05], [-70.19, 42.06], [-70.2, 42.05]]] },
          },
        ]),
      ),
      http.put("*/api/v1/admin/harbors/:id", async ({ request, params }) => {
        puts.push({ path: `harbors/${params.id}`, body: (await request.json()) as Record<string, unknown> });
        return new HttpResponse(null, { status: 204 });
      }),
      http.put("*/api/v1/admin/restricted-areas/:id", async ({ request, params }) => {
        puts.push({ path: `restricted/${params.id}`, body: (await request.json()) as Record<string, unknown> });
        return new HttpResponse(null, { status: 204 });
      }),
      http.put("*/api/v1/admin/mooring-fields/:id", async ({ request, params }) => {
        puts.push({ path: `fields/${params.id}`, body: (await request.json()) as Record<string, unknown> });
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);

    const harbors = await screen.findByText(/Harbors \(1\)/);
    await user.click(within(harbors.parentElement!).getByRole("button", { name: /^edit$/i }));
    const nameInput = await screen.findByDisplayValue("Main Harbor");
    await user.clear(nameInput);
    await user.type(nameInput, "Outer Harbor");
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    await waitFor(() => expect(puts[0]).toMatchObject({ path: "harbors/h1", body: { name: "Outer Harbor" } }));

    const restricted = screen.getByText(/Restricted areas \(1\)/);
    await user.click(within(restricted.parentElement!).getByRole("button", { name: /^edit$/i }));
    const rName = await screen.findByDisplayValue("Swim zone");
    await user.clear(rName);
    await user.type(rName, "No wake");
    const textarea = document.querySelector("textarea")!;
    await user.clear(textarea);
    await user.type(textarea, "42.05, -70.2\n42.05, -70.19");
    expect(screen.getByText("Enter at least 3 lines as lat, lng.")).toBeInTheDocument();
    await user.type(textarea, "\n42.06, -70.19");
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    await waitFor(() => expect(puts.some((p) => p.path === "restricted/r1" && p.body.name === "No wake")).toBe(true));

    const fields = screen.getByText(/Mooring fields \(1\)/);
    await user.click(within(fields.parentElement!).getByRole("button", { name: /^edit$/i }));
    const fName = await screen.findByDisplayValue("North field");
    await user.clear(fName);
    await user.type(fName, "South field");
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    await waitFor(() => expect(puts.some((p) => p.path === "fields/mf1" && p.body.name === "South field")).toBe(true));
  });
});

describe("AdminHarbor — responsive mobile layout", () => {
  beforeEach(() => {
    mapMock.reset();
    editorTarget = null;
    editorCoordText = "";
    editorGeom = null;
    lastSetFeatureGeom = null;
    capturedFeatures = {};
    baseHandlers();
    server.use(
      http.get("*/api/v1/admin/survey-layer/:kind", ({ params }) => {
        if (params.kind === "eelgrass") {
          return HttpResponse.json({
            type: "FeatureCollection",
            features: [{ type: "Feature", geometry: null, properties: {} }],
          });
        }
        return new HttpResponse(null, { status: 404 });
      }),
    );
  });

  it("stacks map above full-width sidebar on mobile and wraps controls without overflow", async () => {
    renderWithProviders(<AdminHarbor />);

    const mapRegion = await screen.findByRole("region", { name: "Harbor editor map" });
    const mapWrapper = mapRegion.parentElement!;
    const layoutRoot = mapWrapper.parentElement!;
    const aside = screen.getByRole("complementary");

    expect(layoutRoot).toHaveClass("flex", "flex-col", "md:absolute", "md:inset-0", "md:flex-row");
    expect(mapWrapper).toHaveClass("relative", "h-[45vh]", "min-h-[260px]", "shrink-0", "md:h-auto", "md:flex-1");
    expect(aside).toHaveClass(
      "w-full",
      "min-w-0",
      "pb-24",
      "md:w-80",
      "md:max-w-[40vw]",
      "md:h-full",
      "md:overflow-y-auto",
      "md:border-l",
      "md:pb-4",
    );

    const targetLabels = ["Restricted", "Mooring field", "Mooring", "PATON"];
    const targetRow = screen.getByRole("button", { name: "Restricted" }).parentElement!;
    expect(targetRow).toHaveClass("flex", "flex-wrap");
    for (const label of targetLabels) {
      expect(within(targetRow).getByRole("button", { name: label })).toHaveClass("min-w-0", "whitespace-normal");
    }

    const eelgrassTitle = await screen.findByText("Eelgrass beds");
    const eelgrassHeader = eelgrassTitle.parentElement!;
    expect(eelgrassHeader).toHaveClass("flex", "flex-wrap");
    expect(eelgrassTitle).toHaveClass("min-w-0");
    expect(await within(eelgrassHeader).findByRole("button", { name: "Remove" })).toBeInTheDocument();
    expect(screen.getByLabelText("Eelgrass beds GeoJSON")).toHaveClass("w-full", "min-w-0", "max-w-full");

    const startViewBtn = screen.getByRole("button", { name: "Set map start view" });
    expect(startViewBtn.parentElement).toHaveClass("flex", "flex-wrap");
    expect(startViewBtn).toHaveClass("max-w-full", "whitespace-normal");

    expect(screen.getByLabelText(/Swing allowance/)).toHaveClass("w-full");
  });

  it("handles new harbor name, mooring lat/lng add, vertical datum, and survey/sonar removal inside the mobile sidebar", async () => {
    let createdMooring: Record<string, unknown> | null = null;
    let deletedDepth = false;
    let deletedSonar = false;

    server.use(
      http.post("*/api/v1/admin/moorings", async ({ request }) => {
        createdMooring = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ id: "m2" });
      }),
      http.get("*/api/v1/admin/depth-survey", () =>
        HttpResponse.json({
          id: "ds1",
          name: "Harbor depth",
          srid: 26919,
          verticalDatum: "NAVD88",
          lowWaterOffsetM: -1.45,
          pixelSizeM: 1,
          minDepthM: 0.5,
          maxDepthM: 10.2,
          createdAt: "2026-01-01T00:00:00Z",
        }),
      ),
      http.delete("*/api/v1/admin/depth-survey", () => {
        deletedDepth = true;
        return new HttpResponse(null, { status: 204 });
      }),
      http.get("*/api/v1/admin/sonar-survey", () =>
        HttpResponse.json({
          id: "ss1",
          name: "Harbor sonar",
          sourceSrid: 26919,
          createdAt: "2026-01-01T00:00:00Z",
        }),
      ),
      http.delete("*/api/v1/admin/sonar-survey", () => {
        deletedSonar = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);

    const harborNameInput = await screen.findByPlaceholderText(/New harbor name/i);
    await user.type(harborNameInput, "West Neck");
    expect(harborNameInput).toHaveValue("West Neck");

    await user.type(screen.getByLabelText(/^Lat$/), "42.06");
    await user.type(screen.getByLabelText(/^Lng$/), "-70.19");
    await user.click(screen.getByRole("button", { name: /^Add$/ }));
    await waitFor(() =>
      expect(createdMooring).toMatchObject({
        geom: { type: "Point", coordinates: [-70.19, 42.06] },
      }),
    );

    const datumInput = screen.getByLabelText(/Vertical datum/i);
    await user.clear(datumInput);
    await user.type(datumInput, "MLLW");
    expect(datumInput).toHaveValue("MLLW");

    await user.click(await screen.findByRole("button", { name: /Remove survey/i }));
    await waitFor(() => expect(deletedDepth).toBe(true));

    await user.click(await screen.findByRole("button", { name: /Remove sonar/i }));
    await waitFor(() => expect(deletedSonar).toBe(true));
  });

  it("shows pointer coordinates, copies on right-click, and turns off copy while editing a polygon", async () => {
    const { user } = renderWithProviders(<AdminHarbor />);
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    const restricted = await screen.findByText(/Restricted areas \(1\)/);
    await waitFor(() => expect(mapMock.last().handlers.some((h) => h.event === "mousemove")).toBe(true));

    const map = mapMock.last();
    act(() => map.fire("mousemove", { lngLat: { lng: -70.18456, lat: 42.05123 } }));
    expect(screen.getByText("42.05123, -70.18456")).toBeInTheDocument();
    expect(screen.getByText("42° 03.074' N, 70° 11.074' W")).toBeInTheDocument();

    const preventIdle = vi.fn();
    await act(async () => {
      map.fire("contextmenu", {
        lngLat: { lng: -70.18456, lat: 42.05123 },
        preventDefault: preventIdle,
        originalEvent: { preventDefault: preventIdle },
      });
      await Promise.resolve();
    });
    expect(preventIdle).toHaveBeenCalled();
    expect(writeText).toHaveBeenCalledWith("42.05123, -70.18456\n42° 03.074' N, 70° 11.074' W");
    expect(screen.getByText("Copied coordinates ✓")).toBeInTheDocument();

    // Editing a polygon disables right-click copy so vertex deletion still works.
    await user.click(within(restricted.parentElement!).getByRole("button", { name: /^edit$/i }));
    const preventPolygon = vi.fn();
    await act(async () => {
      map.fire("contextmenu", {
        lngLat: { lng: -70.19, lat: 42.05 },
        preventDefault: preventPolygon,
        originalEvent: { preventDefault: preventPolygon },
      });
      await Promise.resolve();
    });
    expect(preventPolygon).not.toHaveBeenCalled();
    expect(writeText).toHaveBeenCalledTimes(1);

    // Editing a point keeps right-click copy enabled.
    const moorings = screen.getByText(/Moorings \(1\)/);
    await user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));
    await act(async () => {
      map.fire("contextmenu", {
        lngLat: { lng: -70.18, lat: 42.05 },
        preventDefault: vi.fn(),
        originalEvent: { preventDefault: vi.fn() },
      });
      await Promise.resolve();
    });
    expect(writeText).toHaveBeenCalledTimes(2);
  });
});

describe("AdminHarbor — unclaimed mooring boat size and live drag validation", () => {
  beforeEach(() => {
    mapMock.reset();
    editorTarget = null;
    editorCoordText = "";
    editorGeom = null;
    lastSetFeatureGeom = null;
    capturedFeatures = {};
    baseHandlers();
  });

  it("computes reserved radius from target boat LOA when adding an unclaimed mooring and saves ratedCapacityFt", async () => {
    let createdBody: Record<string, unknown> | null = null;
    server.use(
      http.post("*/api/v1/admin/moorings", async ({ request }) => {
        createdBody = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ id: "m-new", ...createdBody });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const loaInput = await screen.findByLabelText(/Target boat LOA/i);
    await user.type(loaInput, "30");

    // 30 ft * 0.3048 + 5 m = 14.144 m = 46.4 ft (default depthUnit = ft).
    const radiusInput = screen.getByLabelText(/Reserved radius/i) as HTMLInputElement;
    expect(Number(radiusInput.value)).toBeCloseTo(46.4, 1);

    await user.type(screen.getByLabelText(/^Lat$/), "42.055");
    await user.type(screen.getByLabelText(/^Lng$/), "-70.215");
    await user.click(screen.getByRole("button", { name: /^Add$/ }));

    await waitFor(() => expect(createdBody).not.toBeNull());
    const saved = createdBody!;
    expect(saved.ratedCapacityFt).toBe(30);
    expect(Number(saved.reservedRadiusM)).toBeCloseTo(14.144, 1);
  });

  it("updates swing circle live while dragging, ignores stale validate responses, highlights overlap and shallow water, and clears size on edit", async () => {
    const richMapData = {
      ...mapData,
      settings: { ...mapData.settings, hasDepthSurvey: true },
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.215, 42.055] },
            properties: { id: "m1", label: "Mooring 1", status: "available", ratedCapacityFt: 25, reservedRadiusM: 12.62 },
          },
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.215, 42.0552] },
            properties: { id: "m2", label: "Mooring 2", status: "available", reservedRadiusM: 15 },
          },
        ],
      },
    };
    const validateBodies: Array<Record<string, unknown>> = [];
    const puts: Array<Record<string, unknown>> = [];
    let resolveSlow!: (v: Response) => void;
    let callCount = 0;

    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(richMapData)),
      http.post("*/api/v1/moorings/validate", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        validateBodies.push(body);
        callCount++;
        if (callCount === 2) {
          // Stale slow response that resolves AFTER callCount === 3 with valid=true.
          return await new Promise<Response>((resolve) => {
            resolveSlow = resolve;
          });
        }
        if (callCount >= 3) {
          return HttpResponse.json({
            valid: false,
            reasons: ["too_close_to_mooring", "too_shallow"],
            radiusM: 14.144,
            minDepthM: 0.55,
          });
        }
        return HttpResponse.json({ valid: true, reasons: [], radiusM: 12.62, minDepthM: 4.5 });
      }),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        puts.push((await request.json()) as Record<string, unknown>);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(2\)/);
    await user.click(within(moorings.parentElement!).getAllByRole("button", { name: /^edit$/i })[0]);

    // Initial edit loads ratedCapacityFt=25 and runs validate with excludeMooringId=m1.
    const loaInput = await screen.findByLabelText(/Target boat LOA/i);
    expect(loaInput).toHaveValue(25);
    await waitFor(() => expect(validateBodies.length).toBeGreaterThanOrEqual(1));
    expect(validateBodies[0]).toMatchObject({ excludeMooringId: "m1", vesselLoaFt: 25 });

    // Trigger first drag frame (callCount=2, slow) and second drag frame (callCount=3, fast hazard).
    await act(async () => {
      capturedFeatures.mooring.onChange?.("m1", { type: "Point", coordinates: [-70.215, 42.0551] });
    });
    // Wait for throttled second call to issue, then trigger another drag frame past throttle.
    await new Promise((r) => setTimeout(r, 140));
    await act(async () => {
      capturedFeatures.mooring.onChange?.("m1", { type: "Point", coordinates: [-70.215, 42.05515] });
    });

    await waitFor(() => expect(screen.getByText(/Overlaps a neighboring mooring swing circle/i)).toBeInTheDocument());
    expect(screen.getByText(/Too shallow for this boat/i)).toBeInTheDocument();
    expect(screen.getByText(/Shallowest depth: 1.8 ft/i)).toBeInTheDocument();

    // Verify map pin-circle updated to red and neighbor mooring m2 highlighted as overlap.
    const map = mapMock.last();
    expect((map.getLayer("pin-circle-line")?.paint as Record<string, unknown>)["line-color"]).toBe("#dc2626");
    const circleSrc = map.getSource("mooring-circles")?.data as GeoJSON.FeatureCollection;
    const m2Circle = circleSrc.features.find((f) => f.properties?.id === "m2");
    expect(m2Circle?.properties?.overlap).toBe(true);

    // Resolve the stale slow response (valid=true) — must be ignored!
    await act(async () => {
      resolveSlow(HttpResponse.json({ valid: true, reasons: [], radiusM: 12.62, minDepthM: 5.0 }));
      await Promise.resolve();
    });
    expect(screen.getByText(/Overlaps a neighboring mooring swing circle/i)).toBeInTheDocument();

    // Enter draft override -> sends draftFt on validate.
    const draftInput = screen.getByLabelText(/Draft override/i);
    await user.type(draftInput, "7.5");
    await waitFor(() => expect(validateBodies.some((b) => b.draftFt === 7.5)).toBe(true));

    // Clear target LOA -> clears auto-synced reservedRadiusM and sends clearRatedCapacityFt + clearReservedRadiusM on Done.
    await user.clear(loaInput);
    await user.click(screen.getByRole("button", { name: /^Done$/i }));
    await waitFor(() =>
      expect(puts.some((p) => p.clearRatedCapacityFt === true && p.clearReservedRadiusM === true)).toBe(true),
    );
  });

  it("skips drag validation on assigned or empty-radius moorings and preserves assigned saves even if hidden capacity was invalid", async () => {
    const validateBodies: Array<Record<string, unknown>> = [];
    const puts: Array<Record<string, unknown>> = [];
    const customMap = {
      ...mapData,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.215, 42.055] },
            properties: { id: "m-empty", label: "Mooring Empty", status: "available" },
          },
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.216, 42.056] },
            properties: { id: "m-assigned", label: "Mooring Assigned", status: "assigned", ownerUserId: "u1", ratedCapacityFt: 0 },
          },
        ],
      },
    };
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(customMap)),
      http.post("*/api/v1/moorings/validate", async ({ request }) => {
        validateBodies.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.json({ valid: true, reasons: [] });
      }),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        puts.push((await request.json()) as Record<string, unknown>);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(2\)/);
    const editBtns = within(moorings.parentElement!).getAllByRole("button", { name: /^edit$/i });

    // Edit empty-radius available mooring and drag it -> must NOT call /moorings/validate.
    await user.click(editBtns[0]);
    await act(async () => {
      capturedFeatures.mooring.onChange?.("m-empty", { type: "Point", coordinates: [-70.2155, 42.0555] });
    });
    await new Promise((r) => setTimeout(r, 140));
    expect(validateBodies).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: /^Done$/i }));

    // Edit assigned mooring with ratedCapacityFt=0 -> must NOT call /moorings/validate on drag and MUST save on Done.
    const moorings2 = await screen.findByText(/Moorings \(2\)/);
    await user.click(within(moorings2.parentElement!).getAllByRole("button", { name: /^edit$/i })[1]);
    await act(async () => {
      capturedFeatures.mooring.onChange?.("m-assigned", { type: "Point", coordinates: [-70.2165, 42.0565] });
    });
    await new Promise((r) => setTimeout(r, 140));
    expect(validateBodies).toHaveLength(0);

    await act(async () => {
      await capturedFeatures.mooring.onUpdate("m-assigned", { type: "Point", coordinates: [-70.2165, 42.0565] });
    });
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]).not.toHaveProperty("ratedCapacityFt");
    expect(puts[0]).not.toHaveProperty("clearRatedCapacityFt");
  });

  it("cancels stale new-mooring validation on target switch, refreshes after neighbor delete, and preserves lat/lng when create validation fails", async () => {
    const validateBodies: Array<Record<string, unknown>> = [];
    const createdBodies: Array<Record<string, unknown>> = [];
    let currentMap = {
      ...mapData,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.215, 42.055] },
            properties: { id: "m1", label: "Mooring 1", status: "available", reservedRadiusM: 15 },
          },
        ],
      },
    };
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(currentMap)),
      http.post("*/api/v1/moorings/validate", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        validateBodies.push(body);
        const hasNeighbor = currentMap.moorings.features.length > 0;
        return HttpResponse.json(
          hasNeighbor
            ? { valid: false, reasons: ["too_close_to_mooring"], radiusM: 14.144 }
            : { valid: true, reasons: [], radiusM: 14.144 },
        );
      }),
      http.delete("*/api/v1/admin/moorings/:id", () => {
        currentMap = { ...currentMap, moorings: { type: "FeatureCollection", features: [] } };
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/admin/moorings", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        createdBodies.push(body);
        return HttpResponse.json({ id: "m-new", ...body });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const loaInput = await screen.findByLabelText(/Target boat LOA/i);
    const latInput = screen.getByLabelText(/^Lat$/) as HTMLInputElement;
    const lngInput = screen.getByLabelText(/^Lng$/) as HTMLInputElement;

    // Invalid LOA -> Add keeps lat/lng intact and does not POST.
    await user.type(loaInput, "2000");
    await user.type(latInput, "42.055");
    await user.type(lngInput, "-70.215");
    await user.click(screen.getByRole("button", { name: /^Add$/ }));
    expect(createdBodies).toHaveLength(0);
    expect(latInput.value).toBe("42.055");
    expect(lngInput.value).toBe("-70.215");
    expect(screen.getByText(/Enter a boat length greater than 0 and at most 1000 ft/i)).toBeInTheDocument();

    // Fix LOA -> shows live overlap warning for neighbor m1.
    await user.clear(loaInput);
    await user.type(loaInput, "30");
    await waitFor(() => expect(screen.getByText(/Overlaps a neighboring mooring swing circle/i)).toBeInTheDocument());

    // Delete neighbor m1 -> map refetch updates `data` and refreshes new-mooring validation to clear!
    const mooringsList = screen.getByText(/Moorings \(1\)/).parentElement!;
    await user.click(within(mooringsList).getByRole("button", { name: /^delete$/i }));
    await waitFor(() => expect(screen.getByText(/Clear of neighboring moorings/i)).toBeInTheDocument());

    // Switching target within throttle window cancels pending new validation cleanly.
    const countBeforeSwitch = validateBodies.length;
    await user.type(latInput, "1");
    await user.click(screen.getByRole("button", { name: "Restricted" }));
    await new Promise((r) => setTimeout(r, 140));
    expect(validateBodies).toHaveLength(countBeforeSwitch);
  });

  it("renders a keyboard-accessible Details link for each active mooring", async () => {
    const { user } = renderWithProviders(<AdminHarbor />);
    const moorings = await screen.findByText(/Moorings \(1\)/);
    const list = moorings.parentElement!;
    const detailsLink = within(list).getByRole("link", { name: "Details" });
    expect(detailsLink).toHaveAttribute("href", "/console/moorings/m1");
    detailsLink.focus();
    expect(detailsLink).toHaveFocus();
    await user.tab();
    expect(within(list).getByRole("button", { name: /^edit$/i })).toHaveFocus();
  });

  it("adds physicalState selector to mooring create and edit panels with inline ErrorResponse handling at 1440 px and 390 px", async () => {
    const createdBodies: Array<Record<string, unknown>> = [];
    const putBodies: Array<Record<string, unknown>> = [];
    let failCreate = true;
    let failEdit = true;

    const richMap = {
      ...mapData,
      moorings: {
        type: "FeatureCollection",
        features: [
          {
            type: "Feature",
            geometry: { type: "Point", coordinates: [-70.18, 42.05] },
            properties: {
              id: "m1",
              label: "Mooring 1",
              status: "available",
              physicalState: "set_in_service",
            },
          },
        ],
      },
    };

    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(richMap)),
      http.post("*/api/v1/admin/moorings", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        createdBodies.push(body);
        if (failCreate) {
          return HttpResponse.json(
            { message: "Choose a valid physical state.", field: "physicalState" },
            { status: 400 },
          );
        }
        return HttpResponse.json({ id: "m-new", ...body });
      }),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        putBodies.push(body);
        if (failEdit) {
          return HttpResponse.json(
            { message: "Invalid physical state for mooring.", field: "physicalState" },
            { status: 400 },
          );
        }
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        failCreate = true;
        failEdit = true;
        createdBodies.length = 0;
        putBodies.length = 0;
        editorTarget = null;
        editorCoordText = "";
        editorGeom = null;

        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<AdminHarbor />);

        const createSelect = (await screen.findByLabelText("Physical state")) as HTMLSelectElement;
        expect(createSelect).toHaveValue("unknown");
        const createOptions = within(createSelect).getAllByRole("option").map((o) => o.textContent);
        expect(createOptions).toEqual([
          "Unknown",
          "Planned",
          "Set in service",
          "Out of water",
          "Damaged",
          "Derelict",
          "Removed",
        ]);

        await view.user.selectOptions(createSelect, "planned");
        await view.user.type(screen.getByLabelText(/^Lat$/), "42.06");
        await view.user.type(screen.getByLabelText(/^Lng$/), "-70.19");
        await view.user.click(screen.getByRole("button", { name: /^Add$/ }));

        const aside = screen.getByRole("complementary");
        expect(await within(aside).findByText("Choose a valid physical state.")).toBeInTheDocument();
        expect(createSelect).toHaveAttribute("aria-invalid", "true");
        expect(createSelect).toHaveValue("planned");
        expect(createdBodies[0]).toMatchObject({ physicalState: "planned" });

        failCreate = false;
        await view.user.selectOptions(createSelect, "set_in_service");
        expect(within(aside).queryByText("Choose a valid physical state.")).not.toBeInTheDocument();
        await view.user.click(screen.getByRole("button", { name: /^Add$/ }));
        await waitFor(() => expect(createdBodies).toHaveLength(2));
        expect(createdBodies[1]).toMatchObject({ physicalState: "set_in_service" });

        const moorings = await screen.findByText(/Moorings \(1\)/);
        await view.user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));

        const editSelect = (await screen.findByLabelText("Physical state")) as HTMLSelectElement;
        expect(editSelect).toHaveValue("set_in_service");

        await view.user.selectOptions(editSelect, "damaged");
        expect(await screen.findByText("Invalid physical state for mooring.")).toBeInTheDocument();
        expect(editSelect).toHaveAttribute("aria-invalid", "true");
        expect(editSelect).toHaveValue("damaged");
        expect(putBodies[0]).toMatchObject({ physicalState: "damaged" });

        failEdit = false;
        await view.user.click(screen.getByRole("button", { name: "Retry" }));
        expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
        expect(screen.queryByText("Invalid physical state for mooring.")).not.toBeInTheDocument();
        expect(putBodies[1]).toMatchObject({ physicalState: "damaged" });

        expect(document.querySelectorAll("form form")).toHaveLength(0);
        await view.user.click(screen.getByRole("button", { name: /^Done$/i }));
        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });

  it("prompts for manual MLLW pin and shallowest swing depths when unsurveyed, validates, saves, and clears them", async () => {
    const createdBodies: Array<Record<string, unknown>> = [];
    const putBodies: Array<Record<string, unknown>> = [];
    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          settings: {
            defaultReservedRadiusM: 15,
            mooringSwingAllowanceM: 5,
            depthSafetyMarginM: 0.5,
            depthUnit: "m",
            hasDepthSurvey: false,
            hasSonarSurvey: false,
          },
          moorings: {
            type: "FeatureCollection",
            features: [
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.18, 42.05] },
                properties: {
                  id: "m1",
                  label: "M-1",
                  status: "available",
                  physicalState: "unknown",
                  measuredDepthM: 4.5,
                  shallowestSwingDepthM: 3.2,
                },
              },
            ],
          },
          harbors: { type: "FeatureCollection", features: [] },
          restrictedAreas: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.post("*/api/v1/admin/moorings", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        createdBodies.push(body);
        return HttpResponse.json({ id: "m-new", geom: body.geom, status: "available", physicalState: "unknown", fieldValues: {} });
      }),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        putBodies.push((await request.json()) as Record<string, unknown>);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    const pinInput = await screen.findByLabelText(/Pin depth \(MLLW, m, optional\)/i);
    const swingInput = screen.getByLabelText(/Shallowest swing depth \(MLLW, m, optional\)/i);

    await user.type(pinInput, "-1");
    expect(screen.getByText("Enter a number that is 0 or more.")).toBeInTheDocument();
    await user.clear(pinInput);
    await user.type(pinInput, "5.2");
    await user.type(swingInput, "4.1");
    await user.type(screen.getByLabelText(/^Lat$/), "42.06");
    await user.type(screen.getByLabelText(/^Lng$/), "-70.19");
    await user.click(screen.getByRole("button", { name: /^Add$/ }));

    await waitFor(() => expect(createdBodies).toHaveLength(1));
    expect(createdBodies[0]).toMatchObject({
      measuredDepthM: 5.2,
      shallowestSwingDepthM: 4.1,
    });

    const moorings = await screen.findByText(/Moorings \(1\)/);
    await user.click(within(moorings.parentElement!).getByRole("button", { name: /^edit$/i }));

    const editPin = await screen.findByDisplayValue("4.5");
    const editSwing = screen.getByDisplayValue("3.2");
    await user.clear(editPin);
    await user.clear(editSwing);
    await user.click(screen.getByRole("button", { name: /^Done$/i }));

    await waitFor(() => {
      expect(putBodies.some((b) => b.clearMeasuredDepthM === true)).toBe(true);
      expect(putBodies.some((b) => b.clearShallowestSwingDepthM === true)).toBe(true);
    });
  });
});
