import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { RequireAdmin } from "../auth/guards";
import type { MapData } from "../map/useMapData";
import { resetRegionCache } from "../map/useRegionTowns";
import MooringPage from "../moorings/MooringPage";
import Harbor from "../pages/Harbor";
import PermitRecord from "../record/PermitRecord";
import { resetTownCache } from "../tenant/townCache";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { AppLayout } from "./AppLayout";

const FIELD_DEFS = [
  {
    id: "def-tackle",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "tackle_note",
    label: "Tackle note",
    fieldType: "text" as const,
    required: false,
    options: [],
    sortOrder: 1,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
];

function buildMapData(m114Geom: [number, number], m115Geom: [number, number]): MapData {
  return {
    settings: {
      centerLng: -70.1845,
      centerLat: 42.048,
      defaultZoom: 13,
      defaultReservedRadiusM: 15,
      mooringSwingAllowanceM: 5,
      ownershipVisibility: "occupancy_only",
      hasDepthSurvey: true,
      depthRange: { minM: 0.8, maxM: 12.3 },
    },
    harbors: { type: "FeatureCollection", features: [] },
    restrictedAreas: { type: "FeatureCollection", features: [] },
    mooringFields: { type: "FeatureCollection", features: [] },
    moorings: {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          geometry: { type: "Point", coordinates: m114Geom },
          properties: {
            id: "m-114",
            label: "M-114",
            status: "available",
            reservedRadiusM: 15,
          },
        },
        {
          type: "Feature",
          geometry: { type: "Point", coordinates: m115Geom },
          properties: {
            id: "m-115",
            label: "M-115",
            status: "assigned",
            reservedRadiusM: 15,
          },
        },
      ],
    },
  };
}

function mountConsoleApp(route: string) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<Harbor />} />
        <Route
          path="/console/moorings"
          element={
            <RequireAdmin>
              <main>
                <h1>Moorings index</h1>
              </main>
            </RequireAdmin>
          }
        />
        <Route
          path="/console/moorings/:id"
          element={
            <RequireAdmin>
              <MooringPage />
            </RequireAdmin>
          }
        />
        <Route
          path="/console/applications/:id"
          element={
            <RequireAdmin>
              <PermitRecord mode="admin" />
            </RequireAdmin>
          }
        />
      </Route>
    </Routes>,
    { route },
  );
}

async function selectGripPosition(user: ReturnType<typeof userEvent.setup>, label: string) {
  const grip = document.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
  await user.click(grip);
  const menu = screen.getByRole("region", { name: "Console positions" });
  await user.click(within(menu).getByRole("button", { name: label }));
}

describe("Console V2 Milestone 3: live placement and per-record draft isolation", () => {
  let m114Coords: [number, number] = [-70.18568, 42.0486];
  let m115Coords: [number, number] = [-70.1824, 42.04801];
  let appStatus = "under_review";
  let validateResponder: (body: {
    point?: { coordinates?: [number, number] };
    excludeMooringId?: string;
    vesselLoaFt?: number;
  }) => { valid: boolean; reasons: string[]; message?: string };

  beforeEach(() => {
    mapMock.reset();
    resetRegionCache();
    resetTownCache();
    localStorage.clear();
    m114Coords = [-70.18568, 42.0486];
    m115Coords = [-70.1824, 42.04801];
    appStatus = "under_review";
    validateResponder = () => ({ valid: true, reasons: [] });

    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json(buildMapData(m114Coords, m115Coords))),
      http.get("*/api/v1/admin/mooring-field-definitions", () => HttpResponse.json(FIELD_DEFS)),
      http.get("*/api/v1/admin/moorings/:id", ({ params }) => {
        const id = String(params.id);
        if (id === "m-114") {
          return HttpResponse.json({
            id: "m-114",
            geom: { type: "Point", coordinates: m114Coords },
            reservedRadiusM: 15,
            status: "available",
            physicalState: "set_in_service",
            ownerUserId: null,
            label: "M-114",
            useClass: "Recreational",
            season: "May 1 – Oct 15",
            ratedCapacityFt: 32,
            transientUse: false,
            fieldValues: { tackle_note: "500 lb mushroom, 3/4 in chain" },
            removedAt: null,
          });
        }
        return HttpResponse.json({
          id: "m-115",
          geom: { type: "Point", coordinates: m115Coords },
          reservedRadiusM: 15,
          status: "assigned",
          physicalState: "set_in_service",
          ownerUserId: null,
          label: "M-115",
          useClass: "Recreational",
          season: "May 1 – Oct 15",
          ratedCapacityFt: 28,
          transientUse: false,
          fieldValues: { tackle_note: "750 lb mushroom, inspected 2026" },
          removedAt: null,
        });
      }),
      http.get("*/api/v1/admin/moorings/:id/inspections", () =>
        HttpResponse.json({
          summary: { latest: null, passed: false, overdue: true, status: "uninspected" },
          inspections: [],
        }),
      ),
      http.get("*/api/v1/admin/moorings/:id/position-checks", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/moorings/:id/photos", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/moorings/:id/tenures", () =>
        HttpResponse.json({ current: null, history: [] }),
      ),
      http.get("*/api/v1/activity", () => HttpResponse.json({ items: [], nextBefore: null })),
      http.post("*/api/v1/moorings/validate", async ({ request }) => {
        const body = (await request.json()) as {
          point?: { coordinates?: [number, number] };
          excludeMooringId?: string;
          vesselLoaFt?: number;
        };
        return HttpResponse.json(validateResponder(body));
      }),
      http.get("*/api/v1/admin/permit-types", () =>
        HttpResponse.json([
          {
            id: "pt-mooring",
            name: "Private mooring",
            fields: [
              { id: "hm-chain", label: "Chain grade", type: "text", requirement: "optional", hmAssigned: true },
            ],
          },
        ]),
      ),
      http.get("*/api/v1/admin/profile-fields", () =>
        HttpResponse.json({ fields: [], builtInFields: [] }),
      ),
      http.get("*/api/v1/admin/applications/app-1", () =>
        HttpResponse.json({
          id: "app-1",
          kind: "point",
          status: appStatus,
          reference: "2026-0041",
          note: "Requesting outer harbor spot",
          createdAt: "2026-05-01T12:00:00Z",
          permitTypeName: "Private mooring",
          permitNumber: appStatus === "granted" ? "M-2026-041" : "",
          fieldValues: {},
          point: JSON.stringify({ type: "Point", coordinates: [-70.184, 42.049] }),
          applicant: {
            userId: "u-1",
            displayName: "Jane Boater",
            email: "jane@example.com",
            phone: "555-1212",
            profileComplete: true,
            accountStatus: "active",
            emailVerified: true,
            createdAt: "2026-01-01T00:00:00Z",
          },
          vessel: {
            id: "v-1",
            name: "Blue Heron",
            typeName: "Sloop",
            lengthFt: 28,
            commercial: false,
            fieldValues: {},
          },
          vesselSnapshot: { name: "Blue Heron", type: "Sloop", loaFt: 28, draftFt: 4 },
          events: [],
          messages: [],
          emailActivity: [],
        }),
      ),
      http.get("*/api/v1/permits/view/app-1", () =>
        HttpResponse.json({
          phase: "application",
          applicationId: "app-1",
          permitTypeName: "Private mooring",
          status: appStatus,
          fieldValues: {},
          charges: [],
          balanceCents: 0,
          paymentState: "unbilled",
          estimatedFeeCents: 15000,
          activity: [],
        }),
      ),
    );
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("handles Move mooring live preview, hazards, overlap highlights, Visor non-retraction, 422 recovery, and Confirm", async () => {
    const user = userEvent.setup();
    let validateCalls = 0;
    let lastValidateBody: Record<string, unknown> | null = null;
    validateResponder = (body) => {
      validateCalls += 1;
      lastValidateBody = body;
      const lng = body.point?.coordinates?.[0] ?? 0;
      const lat = body.point?.coordinates?.[1] ?? 0;
      if (Math.abs(lng - -70.1824) < 0.0003 && Math.abs(lat - 42.048) < 0.0003) {
        return {
          valid: false,
          reasons: ["too_close_to_mooring"],
          message: "Too close to another mooring.",
        };
      }
      return { valid: true, reasons: [] };
    };

    let putAttempts = 0;
    let committedCoords: [number, number] | null = null;
    server.use(
      http.put("*/api/v1/admin/moorings/m-114", async ({ request }) => {
        putAttempts += 1;
        const body = (await request.json()) as { geom?: { coordinates?: [number, number] } };
        if (putAttempts === 1) {
          return HttpResponse.json(
            {
              message: "That location isn't allowed — move the pin to valid water.",
              field: "geom",
            },
            { status: 422 },
          );
        }
        if (body.geom?.coordinates) {
          m114Coords = body.geom.coordinates;
          committedCoords = body.geom.coordinates;
        }
        return HttpResponse.json({ ok: true });
      }),
    );

    const { container } = mountConsoleApp("/console/moorings/m-114");
    await waitFor(() => expect(mapMock.maps.length).toBeGreaterThan(0));
    const map = mapMock.last();

    const moveBtn = await screen.findByRole("button", { name: "Move mooring" });
    expect(document.querySelectorAll("form form").length).toBe(0);
    await user.click(moveBtn);

    const bar = await screen.findByRole("region", { name: /Chart placement for Move mooring M-114/i });
    expect(bar).toHaveTextContent("Click water on the chart to set position");
    const confirmBtn = within(bar).getByRole("button", { name: "Confirm" });
    expect(confirmBtn).toBeDisabled();

    // Water click previews marker and validates with excludeMooringId.
    map.queryRenderedFeatures = (() => []) as never;
    act(() => map.fire("click", { point: { x: 40, y: 40 }, lngLat: { lng: -70.18586, lat: 42.04711 } }));

    await waitFor(() => expect(validateCalls).toBe(1));
    expect(lastValidateBody).toMatchObject({ excludeMooringId: "m-114" });
    await waitFor(() => expect(confirmBtn).toBeEnabled());
    expect(bar).toHaveTextContent("42.04711, -70.18586");
    expect(bar).toHaveTextContent("Valid location");
    const draggableMarker = mapMock.markers.find((m) => m.draggable && m.onMap);
    expect(draggableMarker).toBeDefined();

    // Switch to Visor: water clicks during active placement keep Visor open and preview the new point.
    await selectGripPosition(user, "Visor");
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "visor");

    // Click near M-115 -> hazard & overlap highlight on mooring-circles source.
    act(() => map.fire("click", { point: { x: 60, y: 60 }, lngLat: { lng: -70.1824, lat: 42.048 } }));
    await waitFor(() => expect(bar).toHaveTextContent("Too close to another mooring."));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(confirmBtn).toBeDisabled();

    const circleSrcId = Array.from(map.sources.keys()).find((k) => k.endsWith("mooring-circles"));
    expect(circleSrcId).toBeDefined();
    await waitFor(() => {
      const circleFc = map.sources.get(circleSrcId!)?.data as GeoJSON.FeatureCollection | undefined;
      const m115Circle = circleFc?.features.find((f) => f.properties?.id === "m-115");
      expect(m115Circle?.properties?.overlap).toBe(true);
    });

    // Move back to clean open water via marker drag simulation.
    act(() => {
      draggableMarker!.setLngLat([-70.18252, 42.04698]);
      draggableMarker!.handlers.find((h) => h.event === "dragend")?.fn();
    });
    await waitFor(() => expect(bar).toHaveTextContent("42.04698, -70.18252"));
    await waitFor(() => expect(bar).toHaveTextContent("Valid location"));
    expect(confirmBtn).toBeEnabled();

    await selectGripPosition(user, "Half down");

    // First Confirm hits 422 and keeps placement draft alive for recovery.
    await user.click(confirmBtn);
    await waitFor(() => expect(putAttempts).toBe(1));
    await waitFor(() =>
      expect(within(bar).getByRole("alert")).toHaveTextContent(
        "That location isn't allowed — move the pin to valid water.",
      ),
    );
    expect(bar).toBeInTheDocument();

    // Retry Confirm succeeds, clears bar, and refreshes MooringPage coordinates.
    await user.click(confirmBtn);
    await waitFor(() => expect(putAttempts).toBe(2));
    expect(committedCoords).toEqual([-70.18252, 42.04698]);
    await waitFor(() =>
      expect(container.querySelector('[data-chart-placement-bar="true"]')).toBeNull(),
    );
    expect(
      await within(screen.getByRole("banner", { name: "Mooring overview" })).findByText(
        "42.04698, -70.18252",
      ),
    ).toBeInTheDocument();
  });

  it("isolates placement drafts, MooringFields edits, and InspectionForm drafts between M-114 and M-115", async () => {
    const user = userEvent.setup();
    let mooringPutCalls = 0;
    server.use(
      http.put("*/api/v1/admin/moorings/:id", () => {
        mooringPutCalls += 1;
        return HttpResponse.json(
          { message: "Hold unsaved field draft", field: "tackle_note" },
          { status: 422 },
        );
      }),
    );

    const { container } = mountConsoleApp("/console/moorings/m-114");
    await waitFor(() => expect(mapMock.maps.length).toBeGreaterThan(0));
    const map = mapMock.last();
    let ptLayerId = "";
    await waitFor(() => {
      ptLayerId = Array.from(map.layers.keys()).find((k) => k.endsWith("moorings-pt")) ?? "";
      expect(ptLayerId).not.toBe("");
    });

    // Start M-114 placement, Custom fields edit, and Log inspection draft.
    await user.click(await screen.findByRole("button", { name: "Move mooring" }));
    map.queryRenderedFeatures = (() => []) as never;
    act(() => map.fire("click", { point: { x: 40, y: 40 }, lngLat: { lng: -70.18586, lat: 42.04711 } }));
    const bar = await screen.findByRole("region", { name: /Chart placement for Move mooring M-114/i });
    await waitFor(() => expect(within(bar).getByRole("button", { name: "Confirm" })).toBeEnabled());

    const customRegion = screen.getByRole("region", { name: "Custom fields" });
    await user.click(within(customRegion).getByRole("button", { name: "Edit" }));
    const tackleInput = customRegion.querySelector('input[type="text"]') as HTMLInputElement;
    await user.clear(tackleInput);
    await user.type(tackleInput, "M-114 custom draft");

    await user.click(screen.getByRole("button", { name: "Log inspection" }));
    const inspNotes = document.querySelector("#inspection-notes") as HTMLTextAreaElement;
    await user.type(inspNotes, "Insp draft 114");
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Survive Retracted (unmounts Outlet children) -> Left side -> Half down.
    await selectGripPosition(user, "Retracted");
    expect(document.querySelector("#inspection-notes")).toBeNull();
    await selectGripPosition(user, "Left side");
    expect(await screen.findByDisplayValue("Insp draft 114")).toBeInTheDocument();
    await selectGripPosition(user, "Half down");
    expect(await screen.findByDisplayValue("M-114 custom draft")).toBeInTheDocument();
    expect(screen.getByDisplayValue("Insp draft 114")).toBeInTheDocument();
    expect(container.querySelector('[data-chart-placement-bar="true"]')).toHaveTextContent("42.04711");

    // Click M-115 on chart -> swaps cleanly with zero M-114 leakage.
    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-115", label: "M-115", status: "assigned" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 50, y: 50 }, lngLat: { lng: -70.1824, lat: 42.04801 } }));

    await waitFor(() => expect(screen.getByText("750 lb mushroom, inspected 2026")).toBeInTheDocument());
    expect(container.querySelector('[data-chart-placement-bar="true"]')).toBeNull();
    expect(document.querySelector("#inspection-notes")).toBeNull();

    // Start Move mooring on M-115, place candidate, then Cancel M-115 without affecting M-114.
    const moveCountBeforeCancel = mooringPutCalls;
    await user.click(screen.getByRole("button", { name: "Move mooring" }));
    map.queryRenderedFeatures = (() => []) as never;
    act(() => map.fire("click", { point: { x: 55, y: 55 }, lngLat: { lng: -70.18252, lat: 42.04698 } }));
    const m115Bar = await screen.findByRole("region", { name: /Chart placement for Move mooring M-115/i });
    await user.click(within(m115Bar).getByRole("button", { name: "Cancel" }));
    expect(container.querySelector('[data-chart-placement-bar="true"]')).toBeNull();
    expect(mooringPutCalls).toBe(moveCountBeforeCancel);

    // Return to M-114 -> M-114 placement, Custom field draft, and Inspection draft return intact.
    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-114", label: "M-114", status: "available" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 40, y: 40 }, lngLat: { lng: -70.18568, lat: 42.0486 } }));
    await waitFor(() => expect(screen.getByDisplayValue("M-114 custom draft")).toBeInTheDocument());
    expect(screen.getByDisplayValue("Insp draft 114")).toBeInTheDocument();
    expect(container.querySelector('[data-chart-placement-bar="true"]')).toHaveTextContent("42.04711");
  });

  it("wires AdminReview live-chart placement, persists review drafts across positions, and clears draft on grant", async () => {
    const user = userEvent.setup();
    let grantedBody: Record<string, unknown> | null = null;
    server.use(
      http.post("*/api/v1/admin/applications/app-1/grant", async ({ request }) => {
        grantedBody = (await request.json()) as Record<string, unknown>;
        appStatus = "granted";
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { container } = mountConsoleApp("/console/applications/app-1");
    await waitFor(() => expect(mapMock.maps.length).toBeGreaterThan(0));

    // Embedded HarborMap is hidden in Console mode; Place on chart button renders instead.
    const reviewSection = await screen.findByRole("region", { name: "Placement" });
    expect(within(reviewSection).queryByLabelText("Harbor map")).toBeNull();
    expect(mapMock.maps).toHaveLength(1);

    const permitInput = screen.getByLabelText(/Permit number/i);
    const condInput = document.querySelector("#grant-specialConditions") as HTMLTextAreaElement;
    const hmChainInput = screen.getByLabelText(/Chain grade/i);
    await user.type(permitInput, "M-2026-041");
    await user.type(condInput, "Check storm pennant");
    await user.type(hmChainInput, "3/4 in galvanized");

    await user.click(within(reviewSection).getByRole("button", { name: "Place on chart" }));
    const bar = await screen.findByRole("region", { name: /Chart placement for Place application mooring/i });

    const map = mapMock.last();
    map.queryRenderedFeatures = (() => []) as never;
    act(() => map.fire("click", { point: { x: 42, y: 42 }, lngLat: { lng: -70.18586, lat: 42.04711 } }));
    await waitFor(() => expect(bar).toHaveTextContent("42.04711, -70.18586"));
    await waitFor(() => expect(within(bar).getByRole("button", { name: "Confirm" })).toBeEnabled());

    // Survive Retracted -> Visor -> Half down before confirming.
    await selectGripPosition(user, "Retracted");
    await selectGripPosition(user, "Visor");
    await selectGripPosition(user, "Half down");

    expect(screen.getByLabelText(/Permit number/i)).toHaveValue("M-2026-041");
    expect(document.querySelector("#grant-specialConditions")).toHaveValue("Check storm pennant");
    expect(screen.getByLabelText(/Chain grade/i)).toHaveValue("3/4 in galvanized");

    // Confirm updates the Placement card coordinates and clears only placement bar.
    await user.click(within(screen.getByRole("region", { name: /Chart placement/i })).getByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(container.querySelector('[data-chart-placement-bar="true"]')).toBeNull(),
    );
    expect(
      await within(screen.getByRole("region", { name: "Placement" })).findByText(
        "42.04711, -70.18586",
      ),
    ).toBeInTheDocument();

    // Grant submits updated coordinates + permit + hmValues + specialConditions and clears draft.
    await user.click(screen.getByRole("button", { name: "Approve & place mooring" }));
    await waitFor(() => expect(grantedBody).not.toBeNull());
    expect(grantedBody).toMatchObject({
      permitNumber: "M-2026-041",
      specialConditions: "Check storm pennant",
      fieldValues: { "hm-chain": "3/4 in galvanized" },
      point: { type: "Point", coordinates: [-70.18586, 42.04711] },
    });
    expect(document.querySelectorAll("form form").length).toBe(0);
  });
});
