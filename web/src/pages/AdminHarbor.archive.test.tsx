import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import AdminHarbor from "./AdminHarbor";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);
vi.mock("../map/useMapEditor", () => ({
  useMapEditor: () => ({
    target: null,
    coordText: "",
    setCoordText: () => {},
    startDraw: () => {},
    startEdit: () => {},
    exitEdit: () => {},
    saveDragged: async () => true,
    applyCoordText: async () => true,
    draggedGeometry: () => null,
    parseCoordText: () => null,
    setFeatureGeometry: () => true,
    editingPolygon: false,
  }),
}));

const baseSettings = {
  centerLng: -70.2,
  centerLat: 41.05,
  defaultZoom: 13,
  defaultReservedRadiusM: 15,
  ownershipVisibility: "occupancy_only",
  mooringSwingAllowanceM: 5,
  depthSafetyMarginM: 0.5,
  hasDepthSurvey: false,
  hasSonarSurvey: false,
};

describe("AdminHarbor — archive and restore", () => {
  beforeEach(() => {
    server.use(
      http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/depth-survey", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/sonar-survey", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/sonar-survey/job", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/survey-layer/:kind", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/patons", () => HttpResponse.json([])),
      http.post("*/api/v1/moorings/validate", () => HttpResponse.json({ valid: true, reasons: [] })),
    );
  });

  it("offers the contact for a full data archive", async () => {
    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          settings: baseSettings,
          harbors: { type: "FeatureCollection", features: [] },
          restrictedAreas: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/api/v1/admin/harbors", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/moorings", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/restricted-areas", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/mooring-fields", () => HttpResponse.json([])),
    );
    renderWithProviders(<AdminHarbor />);
    const section = await screen.findByRole("region", { name: "Full data archive" });
    expect(within(section).getByRole("button", { name: "Contact PierKeeper administration" })).toBeInTheDocument();
  });

  it("shows archived spatial items and restores cleanly or via inline rename dialog on conflict", async () => {
    let activeHarbors = [
      {
        id: "h-active",
        name: "West Neck",
        geom: { type: "MultiPolygon", coordinates: [[[[-70.2, 42.04], [-70.18, 42.04], [-70.18, 42.06], [-70.2, 42.04]]]] },
      },
    ];
    let archivedHarbors = [
      {
        id: "h-arch",
        name: "West Neck",
        geom: activeHarbors[0].geom,
        removedAt: "2026-12-09T12:00:00Z",
      },
    ];
    let activeMoorings = [
      {
        id: "m-active",
        geom: { type: "Point", coordinates: [-70.18, 42.05] },
        status: "available",
        physicalState: "unknown",
        label: "M-1",
        fieldValues: {},
      },
    ];
    let archivedMoorings = [
      {
        id: "m-arch-clean",
        geom: { type: "Point", coordinates: [-70.181, 42.051] },
        status: "available",
        physicalState: "unknown",
        label: "M-2",
        fieldValues: {},
        removedAt: "2026-12-09T11:00:00Z",
      },
      {
        id: "m-arch-conflict",
        geom: { type: "Point", coordinates: [-70.182, 42.052] },
        status: "available",
        physicalState: "unknown",
        label: "M-1",
        fieldValues: {},
        removedAt: "2026-12-09T10:00:00Z",
      },
    ];
    let archivedRestricted = [
      {
        id: "r-arch",
        name: "Old Swim Zone",
        geom: { type: "Polygon", coordinates: [[[-70.2, 42.05], [-70.19, 42.05], [-70.19, 42.06], [-70.2, 42.05]]] },
        removedAt: "2026-12-09T09:00:00Z",
      },
    ];
    let archivedFields = [
      {
        id: "f-arch",
        name: "Old North Field",
        geom: { type: "Polygon", coordinates: [[[-70.22, 42.05], [-70.21, 42.05], [-70.21, 42.06], [-70.22, 42.05]]] },
        removedAt: "2026-12-09T08:00:00Z",
      },
    ];

    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          settings: baseSettings,
          harbors: {
            type: "FeatureCollection",
            features: activeHarbors.map((h) => ({
              type: "Feature",
              geometry: h.geom,
              properties: { id: h.id, name: h.name },
            })),
          },
          restrictedAreas: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
          moorings: {
            type: "FeatureCollection",
            features: activeMoorings.map((m) => ({
              type: "Feature",
              geometry: m.geom,
              properties: { id: m.id, label: m.label, status: m.status, physicalState: m.physicalState },
            })),
          },
        }),
      ),
      http.get("*/api/v1/admin/harbors", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json(url.searchParams.get("archived") === "true" ? archivedHarbors : activeHarbors);
      }),
      http.get("*/api/v1/admin/moorings", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json(url.searchParams.get("archived") === "true" ? archivedMoorings : activeMoorings);
      }),
      http.get("*/api/v1/admin/restricted-areas", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json(url.searchParams.get("archived") === "true" ? archivedRestricted : []);
      }),
      http.get("*/api/v1/admin/mooring-fields", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json(url.searchParams.get("archived") === "true" ? archivedFields : []);
      }),
      http.post("*/api/v1/admin/harbors/:id/restore", async ({ params, request }) => {
        let body: { name?: string } = {};
        try { body = (await request.json()) as { name?: string }; } catch { body = {}; }
        const item = archivedHarbors.find((h) => h.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        const nextName = body.name ?? item.name;
        if (activeHarbors.some((h) => h.name.toLowerCase() === nextName.toLowerCase())) {
          return HttpResponse.json(
            { message: `An active harbor named "${nextName}" already exists. Enter a new name to restore this one.`, field: "name" },
            { status: 400 },
          );
        }
        const restored = { ...item, name: nextName, removedAt: null };
        archivedHarbors = archivedHarbors.filter((h) => h.id !== item.id);
        activeHarbors = [...activeHarbors, restored];
        return HttpResponse.json(restored);
      }),
      http.post("*/api/v1/admin/moorings/:id/restore", async ({ params, request }) => {
        let body: { label?: string } = {};
        try { body = (await request.json()) as { label?: string }; } catch { body = {}; }
        const item = archivedMoorings.find((m) => m.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        const nextLabel = body.label ?? item.label;
        if (activeMoorings.some((m) => m.label.toLowerCase() === nextLabel.toLowerCase())) {
          return HttpResponse.json(
            { message: `An active mooring labeled "${nextLabel}" already exists. Enter a new label to restore this one.`, field: "label" },
            { status: 400 },
          );
        }
        const restored = { ...item, label: nextLabel, removedAt: null };
        archivedMoorings = archivedMoorings.filter((m) => m.id !== item.id);
        activeMoorings = [...activeMoorings, restored];
        return HttpResponse.json(restored);
      }),
      http.post("*/api/v1/admin/restricted-areas/:id/restore", ({ params }) => {
        const item = archivedRestricted.find((r) => r.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        archivedRestricted = archivedRestricted.filter((r) => r.id !== item.id);
        return HttpResponse.json({ ...item, removedAt: null });
      }),
      http.post("*/api/v1/admin/mooring-fields/:id/restore", ({ params }) => {
        const item = archivedFields.find((f) => f.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        archivedFields = archivedFields.filter((f) => f.id !== item.id);
        return HttpResponse.json({ ...item, removedAt: null });
      }),
    );

    const { user } = renderWithProviders(<AdminHarbor />);
    expect(await screen.findByText("Harbors (1)")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Archived" }));

    const harborsList = await screen.findByRole("list", { name: "Archived harbors" });
    expect(within(harborsList).getByText("West Neck")).toBeInTheDocument();

    const mooringsList = screen.getByRole("list", { name: "Archived moorings" });
    expect(within(mooringsList).getByText("M-2")).toBeInTheDocument();
    expect(within(mooringsList).getByText("M-1")).toBeInTheDocument();

    // Restore M-2 cleanly.
    const cleanMooringRow = within(mooringsList).getByText("M-2").closest("li")!;
    await user.click(within(cleanMooringRow).getByRole("button", { name: "Restore" }));
    expect(await screen.findByText("Mooring M-2 restored.")).toBeInTheDocument();

    // Restore conflicting harbor -> opens RestoreConflictDialog without nested forms.
    const conflictHarborRow = within(screen.getByRole("list", { name: "Archived harbors" })).getByText("West Neck").closest("li")!;
    await user.click(within(conflictHarborRow).getByRole("button", { name: "Restore" }));
    const harborDialog = await screen.findByRole("dialog", { name: "Restore harbor" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const harborInput = within(harborDialog).getByLabelText("New name");
    await user.clear(harborInput);
    await user.type(harborInput, "West Neck Historic");
    await user.click(within(harborDialog).getByRole("button", { name: "Restore harbor" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("Harbor West Neck Historic restored.")).toBeInTheDocument();

    // Restore conflicting mooring -> opens RestoreConflictDialog with "New label".
    const conflictMooringRow = within(screen.getByRole("list", { name: "Archived moorings" })).getByText("M-1").closest("li")!;
    await user.click(within(conflictMooringRow).getByRole("button", { name: "Restore" }));
    const mooringDialog = await screen.findByRole("dialog", { name: "Restore mooring" });
    const mooringInput = within(mooringDialog).getByLabelText("New label");
    await user.clear(mooringInput);
    await user.type(mooringInput, "M-1-OLD");
    await user.click(within(mooringDialog).getByRole("button", { name: "Restore mooring" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("Mooring M-1-OLD restored.")).toBeInTheDocument();

    // Restore restricted area and mooring field cleanly.
    const restrictedRow = within(screen.getByRole("list", { name: "Archived restricted areas" })).getByText("Old Swim Zone").closest("li")!;
    await user.click(within(restrictedRow).getByRole("button", { name: "Restore" }));
    expect(await screen.findByText("Restricted area Old Swim Zone restored.")).toBeInTheDocument();

    const fieldRow = within(screen.getByRole("list", { name: "Archived mooring fields" })).getByText("Old North Field").closest("li")!;
    await user.click(within(fieldRow).getByRole("button", { name: "Restore" }));
    expect(await screen.findByText("Mooring field Old North Field restored.")).toBeInTheDocument();

    // Switch back to Active and verify restored harbor and moorings appear.
    await user.click(screen.getByRole("tab", { name: "Active" }));
    expect(await screen.findByText("Harbors (2)")).toBeInTheDocument();
    expect(screen.getByText("Moorings (3)")).toBeInTheDocument();
  });
});
