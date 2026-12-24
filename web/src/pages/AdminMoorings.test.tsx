import { act, fireEvent } from "@testing-library/react";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes, useLocation } from "react-router";
import type { components } from "@harbor/core";
import BulkInspectionsPage from "../moorings/BulkInspectionsPage";
import AdminMoorings from "./AdminMoorings";
import { AppLayout } from "../nav/AppLayout";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

type MooringsDirectoryItem = components["schemas"]["MooringsDirectoryItem"];

const WEST_FIELD_ID = "11111111-1111-4111-8111-111111111111";
const EAST_FIELD_ID = "22222222-2222-4222-8222-222222222222";
const ORIGINAL_INNER_WIDTH = window.innerWidth;

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", {
    writable: true,
    configurable: true,
    value: width,
  });
  act(() => {
    fireEvent(window, new Event("resize"));
  });
}

function LocationProbe() {
  const loc = useLocation();
  return <output data-testid="loc-probe">{`${loc.pathname}${loc.search}`}</output>;
}

// The page inside the Console, over the chart.
function InConsole() {
  return (
    <>
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/console/moorings" element={<AdminMoorings />} />
        </Route>
      </Routes>
      <LocationProbe />
    </>
  );
}

function makeMooring(
  overrides: Partial<MooringsDirectoryItem> & { id: string; label: string },
): MooringsDirectoryItem {
  return {
    geom: { type: "Point", coordinates: [-70.18, 42.05] },
    reservedRadiusM: 15,
    fieldId: WEST_FIELD_ID,
    fieldName: "West Basin",
    status: "available",
    tenure: "available",
    physicalState: "set_in_service",
    holderUserId: null,
    holderName: null,
    holderEmail: null,
    permitId: null,
    permitNumber: null,
    vesselId: null,
    vesselName: null,
    vesselLoaFt: null,
    useClass: "recreational",
    season: null,
    inspectionState: "uninspected",
    lastInspectedAt: null,
    nextInspectionDueAt: null,
    inspectionOverdue: true,
    offPosition: false,
    latestPositionDistanceM: null,
    latestPositionObservedAt: null,
    depthMllwM: 4.5,
    ratedCapacityFt: 30,
    anchor: null,
    ...overrides,
  };
}

function makeFixtureMoorings(): MooringsDirectoryItem[] {
  const head: MooringsDirectoryItem[] = [
    makeMooring({
      id: "m-101",
      label: "M-101",
      fieldId: WEST_FIELD_ID,
      fieldName: "West Basin",
      status: "assigned",
      tenure: "assigned",
      physicalState: "set_in_service",
      holderUserId: "u-1",
      holderName: "Alice Skipper",
      holderEmail: "alice@ptown.test",
      permitId: "p-1",
      permitNumber: "PRM-101",
      vesselId: "v-1",
      vesselName: "Sea Breeze",
      vesselLoaFt: 28,
      useClass: "commercial",
      inspectionState: "passed",
      lastInspectedAt: "2026-06-01T12:00:00Z",
      nextInspectionDueAt: "2027-06-01T12:00:00Z",
      inspectionOverdue: false,
      offPosition: false,
      depthMllwM: 0,
      ratedCapacityFt: 0,
      anchor: "500 lb mushroom",
    }),
    makeMooring({
      id: "m-102",
      label: "M-102",
      fieldId: WEST_FIELD_ID,
      fieldName: "West Basin",
      status: "assigned",
      tenure: "assigned",
      physicalState: "out_of_water",
      holderUserId: "u-2",
      holderName: "Bob Mariner",
      holderEmail: "bob@ptown.test",
      permitId: "p-2",
      permitNumber: "PRM-102",
      vesselId: "v-2",
      vesselName: "Harbor Star",
      vesselLoaFt: 34,
      useClass: "commercial",
      inspectionState: "overdue",
      lastInspectedAt: "2024-04-01T12:00:00Z",
      nextInspectionDueAt: "2025-04-01T12:00:00Z",
      inspectionOverdue: true,
      offPosition: true,
      latestPositionDistanceM: 22.4,
      depthMllwM: 6.2,
      ratedCapacityFt: 40,
    }),
    makeMooring({
      id: "m-103",
      label: "M-103",
      fieldId: null,
      fieldName: null,
      status: "available",
      tenure: "available",
      physicalState: "damaged",
      useClass: null,
      inspectionState: "failed",
      lastInspectedAt: "2026-08-10T12:00:00Z",
      nextInspectionDueAt: "2027-08-10T12:00:00Z",
      inspectionOverdue: false,
      offPosition: true,
      depthMllwM: null,
      ratedCapacityFt: null,
      anchor: null,
    }),
  ];

  const rest = Array.from({ length: 25 }, (_, i) =>
    makeMooring({
      id: `m-${104 + i}`,
      label: `M-${String(104 + i).padStart(3, "0")}`,
      fieldId: i % 2 === 0 ? WEST_FIELD_ID : EAST_FIELD_ID,
      fieldName: i % 2 === 0 ? "West Basin" : "East Reach",
      status: "available",
      tenure: "available",
      physicalState: "set_in_service",
      useClass: "recreational",
      inspectionState: i === 0 ? "due" : "uninspected",
      nextInspectionDueAt: i === 0 ? "2027-01-05T12:00:00Z" : null,
      inspectionOverdue: i !== 0,
      offPosition: false,
      depthMllwM: 3 + i * 0.2,
      ratedCapacityFt: 25 + i,
    }),
  );

  return [...head, ...rest];
}

function isInspectionDueView(m: MooringsDirectoryItem): boolean {
  return m.inspectionState !== "passed" && m.inspectionState !== "due";
}

function applyDirectoryFilters(
  all: MooringsDirectoryItem[],
  sp: URLSearchParams,
): { scoped: MooringsDirectoryItem[]; viewed: MooringsDirectoryItem[] } {
  const q = (sp.get("q") ?? "").trim().toLowerCase();
  const field = sp.get("field") ?? "";
  const useClass = (sp.get("useClass") ?? "").trim().toLowerCase();
  const status = sp.get("status") ?? "";
  const physicalState = sp.get("physicalState") ?? "";
  const inspection = sp.get("inspection") ?? "";
  const view = sp.get("view") ?? "all";

  const scoped = all.filter((m) => {
    if (q) {
      const hay = [m.label, m.permitNumber, m.holderName, m.holderEmail, m.vesselName, m.fieldName]
        .filter(Boolean)
        .join(" ")
        .toLowerCase();
      if (!hay.includes(q)) return false;
    }
    if (field === "outside" && m.fieldId !== null) return false;
    if (field && field !== "outside" && m.fieldId !== field) return false;
    if (useClass === "unknown" && m.useClass) return false;
    if (useClass && useClass !== "unknown" && (m.useClass ?? "").toLowerCase() !== useClass) {
      return false;
    }
    if (status && m.tenure !== status) return false;
    if (physicalState && m.physicalState !== physicalState) return false;
    if (inspection && m.inspectionState !== inspection) return false;
    return true;
  });

  const viewed = scoped.filter((m) => {
    if (view === "assigned") return m.tenure === "assigned";
    if (view === "available") return m.tenure === "available";
    if (view === "inspection_due") return isInspectionDueView(m);
    if (view === "off_position") return m.offPosition;
    return true;
  });

  return { scoped, viewed };
}

function installDefaultMooringsHandlers(
  fixtures: MooringsDirectoryItem[],
  spy?: { listRequests: URL[]; mapRequests: URL[] },
) {
  server.use(
    http.get("*/api/v1/map", () =>
      HttpResponse.json({
        settings: {
          centerLng: -70.18,
          centerLat: 42.05,
          defaultZoom: 14,
          defaultReservedRadiusM: 15,
          ownershipVisibility: "occupancy_only",
          depthUnit: "ft",
        },
        harbors: { type: "FeatureCollection", features: [] },
        approvedWaters: null,
        restrictedAreas: { type: "FeatureCollection", features: [] },
        moorings: { type: "FeatureCollection", features: [] },
        mooringFields: {
          type: "FeatureCollection",
          features: [
            {
              type: "Feature",
              geometry: {
                type: "Polygon",
                coordinates: [[[-70.2, 42.04], [-70.18, 42.04], [-70.18, 42.06], [-70.2, 42.06], [-70.2, 42.04]]],
              },
              properties: { id: WEST_FIELD_ID, name: "West Basin" },
            },
            {
              type: "Feature",
              geometry: {
                type: "Polygon",
                coordinates: [[[-70.17, 42.04], [-70.15, 42.04], [-70.15, 42.06], [-70.17, 42.06], [-70.17, 42.04]]],
              },
              properties: { id: EAST_FIELD_ID, name: "East Reach" },
            },
          ],
        },
      }),
    ),
    http.get("*/api/v1/admin/moorings/directory", ({ request }) => {
      const url = new URL(request.url);
      spy?.listRequests.push(url);
      const { scoped, viewed } = applyDirectoryFilters(fixtures, url.searchParams);

      const sort = url.searchParams.get("sort") ?? "label";
      const dir = url.searchParams.get("dir") ?? "asc";
      const sorted = [...viewed].sort((a, b) => {
        let cmp = 0;
        if (sort === "holder") {
          cmp = (a.holderName ?? "").localeCompare(b.holderName ?? "");
        } else if (sort === "vessel") {
          cmp = (a.vesselName ?? "").localeCompare(b.vesselName ?? "");
        } else if (sort === "depth") {
          cmp = (a.depthMllwM ?? 0) - (b.depthMllwM ?? 0);
        } else if (sort === "ratedCapacity") {
          cmp = (a.ratedCapacityFt ?? 0) - (b.ratedCapacityFt ?? 0);
        } else {
          cmp = a.label.localeCompare(b.label);
        }
        return dir === "desc" ? -cmp : cmp;
      });

      const page = Number(url.searchParams.get("page") ?? "1");
      const pageSize = Number(url.searchParams.get("pageSize") ?? "25");
      const start = (page - 1) * pageSize;
      const items = sorted.slice(start, start + pageSize);

      return HttpResponse.json({
        items,
        useClasses: ["commercial", "recreational"],
        meta: {
          page,
          pageSize,
          total: sorted.length,
          from: items.length ? start + 1 : 0,
          to: start + items.length,
          view: url.searchParams.get("view") ?? "all",
          sort,
          dir,
          viewCounts: {
            all: scoped.length,
            assigned: scoped.filter((m) => m.tenure === "assigned").length,
            available: scoped.filter((m) => m.tenure === "available").length,
            inspection_due: scoped.filter(isInspectionDueView).length,
            off_position: scoped.filter((m) => m.offPosition).length,
          },
        },
      });
    }),
    http.get("*/api/v1/admin/moorings/directory/map", ({ request }) => {
      const url = new URL(request.url);
      spy?.mapRequests.push(url);
      const { viewed } = applyDirectoryFilters(fixtures, url.searchParams);
      const cap = Number(url.searchParams.get("cap") ?? "1000");
      const sliced = viewed.slice(0, cap);

      return HttpResponse.json({
        type: "FeatureCollection",
        cap,
        total: viewed.length,
        truncated: viewed.length > sliced.length,
        features: sliced.map((m) => ({
          type: "Feature",
          geometry: m.geom,
          properties: {
            id: m.id,
            label: m.label,
            status: m.tenure,
            tenure: m.tenure,
            physicalState: m.physicalState,
            holderName: m.holderName ?? undefined,
            vesselName: m.vesselName ?? undefined,
            ownerEmail: m.holderEmail ?? undefined,
          },
        })),
      });
    }),
  );
}

describe("AdminMoorings page (#253)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    mapMock.reset();
    setViewportWidth(1440);
  });

  afterEach(() => {
    Object.defineProperty(window, "innerWidth", {
      writable: true,
      configurable: true,
      value: ORIGINAL_INNER_WIDTH,
    });
  });

  it("restores desktop selection across pages on Cancel and reloads counts after confirmation", async () => {
    const fixtures = makeFixtureMoorings();
    installDefaultMooringsHandlers(fixtures);
    const posts: unknown[] = [];
    server.use(
      http.get("*/api/v1/admin/table-preferences", () => HttpResponse.json({ items: [] })),
      http.post("*/api/v1/admin/moorings/inspections/bulk", async ({ request }) => {
        posts.push(await request.json());
        fixtures[27].inspectionState = "passed";
        return HttpResponse.json({ savedCount: 2, errorCount: 0, results: [
          { mooringId: "m-101", status: "saved" }, { mooringId: "m-128", status: "saved" },
        ] });
      }),
    );
    const { user } = renderWithProviders(<></>, {
      route: "/console/moorings",
      routes: [
        { path: "/console/moorings", element: <><AdminMoorings /><LocationProbe /></> },
        { path: "/console/moorings/log-inspections", element: <BulkInspectionsPage /> },
      ],
    });
    await user.click(await screen.findByLabelText("Select M-101"));
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(await screen.findByLabelText("Select M-128"));
    await user.click(screen.getByText("Log inspections"));
    expect(screen.getByRole("row", { name: "M-101" })).toHaveTextContent("Alice Skipper");
    expect(screen.getByRole("row", { name: "M-128" })).toBeInTheDocument();
    await user.click(screen.getByText("Cancel"));
    expect(await screen.findByLabelText("Select M-128")).toBeChecked();
    expect(screen.getByTestId("loc-probe")).toHaveTextContent("page=2");
    expect(posts).toHaveLength(0);
    setViewportWidth(390);
    expect(screen.queryByLabelText("Select M-128")).toBeNull();
    expect(screen.queryByText("Log inspections")).toBeNull();
    setViewportWidth(1440);
    await user.click(await screen.findByText("Log inspections"));
    await user.type(screen.getAllByLabelText("Inspector name")[0], "Dana");
    await user.click(screen.getByText("Log 2 inspections"));
    expect(posts).toHaveLength(0);
    await user.click(screen.getByText("Confirm 2 inspections"));
    expect(await screen.findByRole("tab", { name: /Inspection due\s*25/ })).toBeInTheDocument();
    expect(screen.queryByText("Log inspections")).toBeNull();
    expect(posts).toHaveLength(1);
  });

  it("renders 1440px desktop table with 5 view tabs, 6 default columns, optional 0-valued columns, prefs, and pagination across >25 moorings", async () => {
    const fixtures = makeFixtureMoorings();
    const putBodies: unknown[] = [];
    let resetCalls = 0;

    installDefaultMooringsHandlers(fixtures);
    server.use(
      http.get("*/api/v1/admin/table-preferences", () => HttpResponse.json({ items: [] })),
      http.put("*/api/v1/admin/table-preferences/:listKey", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        putBodies.push(body);
        return HttpResponse.json({ listKey: "moorings", updatedAt: "2026-12-15T00:00:00Z", ...body });
      }),
      http.delete("*/api/v1/admin/table-preferences/:listKey", () => {
        resetCalls++;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(
      <>
        <AdminMoorings />
        <LocationProbe />
      </>,
      { route: "/console/moorings" },
    );

    await waitFor(() => expect(document.title).toContain("Moorings"));
    expect(document.querySelectorAll("form form").length).toBe(0);

    // 5 saved view tabs with counts.
    const tablist = await screen.findByRole("tablist");
    expect(await within(tablist).findByRole("tab", { name: /All\s*28/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Assigned\s*2/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Available\s*26/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Inspection due\s*26/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Off position\s*2/ })).toBeInTheDocument();

    // Default 6 columns on desktop table, page 1 shows 25 rows.
    const table = await screen.findByRole("table");
    const row1 = within(table).getByRole("row", { name: /M-101/ });
    expect(within(row1).getByRole("link", { name: /M-101/ })).toHaveAttribute(
      "href",
      expect.stringContaining(`/console/moorings/m-101?returnTo=${encodeURIComponent("/console/moorings")}`),
    );
    expect(within(row1).getAllByRole("link")).toHaveLength(1);
    expect(within(row1).getByText("Alice Skipper")).toBeInTheDocument();
    expect(within(row1).getByText("Sea Breeze")).toBeInTheDocument();
    expect(within(row1).getByText("commercial")).toBeInTheDocument();

    const row3 = within(table).getByRole("row", { name: /M-103/ });
    expect(within(row3).getByText("Outside fields")).toBeInTheDocument();
    expect(within(row3).getByText("Damaged")).toBeInTheDocument();
    expect(within(row3).getByText("Off position")).toBeInTheDocument();

    // Primary CTA Add a mooring links to Harbor settings.
    expect(screen.getByRole("link", { name: "Add a mooring" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/harbor"),
    );

    // Turn on optional columns (Depth at MLLW, Rated to, Anchor) -> saves #190 prefs and keeps 0 ft vs —.
    await user.click(screen.getByRole("button", { name: /Columns/i }));
    await user.click(screen.getByRole("checkbox", { name: "Depth at MLLW" }));
    await user.click(screen.getByRole("checkbox", { name: "Rated to" }));
    await user.click(screen.getByRole("checkbox", { name: "Anchor" }));
    await user.click(screen.getByRole("button", { name: "Done" }));

    await waitFor(() => expect(putBodies.length).toBeGreaterThanOrEqual(1));
    expect(within(within(table).getByRole("row", { name: /M-101/ })).getByText("0 ft")).toBeInTheDocument();
    expect(within(within(table).getByRole("row", { name: /M-101/ })).getByText("500 lb mushroom")).toBeInTheDocument();

    // Reset columns calls DELETE /admin/table-preferences/moorings.
    await user.click(screen.getByRole("button", { name: /Columns/i }));
    await user.click(screen.getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(resetCalls).toBe(1));
    await user.click(screen.getByRole("button", { name: "Done" }));

    // Page 2 shows remaining 3 rows (26-28 of 28).
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await within(screen.getByRole("table")).findByRole("row", { name: /M-128/ })).toBeInTheDocument();
    expect(screen.getByTestId("loc-probe").textContent).toContain("page=2");
  });

  it("preserves ?field=<uuid> across initial mount and keeps identical filters across List | Map toggle", async () => {
    const fixtures = makeFixtureMoorings();
    const spy = { listRequests: [] as URL[], mapRequests: [] as URL[] };
    installDefaultMooringsHandlers(fixtures, spy);

    const { user } = renderWithProviders(
      <InConsole />,
      {
        route: `/console/moorings?view=off_position&field=${WEST_FIELD_ID}&useClass=commercial`,
      },
    );

    // Mounted URL filter survives even while /map field options are loading asynchronously.
    await waitFor(() => expect(spy.listRequests.length).toBeGreaterThan(0));
    expect(spy.listRequests[0].searchParams.get("field")).toBe(WEST_FIELD_ID);
    expect(spy.listRequests[0].searchParams.get("view")).toBe("off_position");
    expect(spy.listRequests[0].searchParams.get("useClass")).toBe("commercial");

    const table = await screen.findByRole("table");
    expect(within(table).getByRole("row", { name: /M-102/ })).toBeInTheDocument();
    expect(within(table).queryByRole("row", { name: /M-101/ })).toBeNull();

    // The chart asks for the same moorings as the list.
    await waitFor(() => expect(spy.mapRequests.length).toBeGreaterThan(0));
    expect(spy.mapRequests[0].searchParams.get("field")).toBe(WEST_FIELD_ID);
    expect(spy.mapRequests[0].searchParams.get("view")).toBe("off_position");
    expect(spy.mapRequests[0].searchParams.get("useClass")).toBe("commercial");

    // Map moves the Console to Left side. The chart highlights the moorings of the list.
    await user.click(within(screen.getByRole("group", { name: "Display mode" })).getByRole("button", { name: "Map" }));
    // The panel keeps the rows and each control of the page.
    expect(within(await screen.findByRole("table")).getByRole("row", { name: /M-102/ })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Row density" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toBeInTheDocument();
    expect(document.querySelector("[data-console-position]")).toHaveAttribute("data-console-position", "left");
    await waitFor(() => {
      const marks = mapMock.last().sources.get("console-records")?.data as GeoJSON.FeatureCollection | undefined;
      expect(marks?.features.map((f) => f.properties?.id)).toEqual(["m-102"]);
    });

    // List brings the table back with the same filters.
    const compact = screen.getByRole("group", { name: "Display mode" });
    expect(within(compact).getByRole("button", { name: "Map" })).toHaveAttribute("aria-pressed", "true");
    await user.click(within(compact).getByRole("button", { name: "List" }));
    expect(document.querySelector("[data-console-position]")).toHaveAttribute("data-console-position", "half");
    expect(await screen.findByRole("table")).toBeInTheDocument();
    const locText = screen.getByTestId("loc-probe").textContent ?? "";
    expect(locText).toContain(`field=${WEST_FIELD_ID}`);
    expect(locText).toContain("view=off_position");
    expect(locText).toContain("useClass=commercial");
  });

  it("tells why the chart shows no moorings, and tries again", async () => {
    const fixtures = makeFixtureMoorings();
    installDefaultMooringsHandlers(fixtures);
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/moorings/directory/map", () =>
        fail
          ? HttpResponse.json({ message: "Map read failed." }, { status: 500 })
          : HttpResponse.json({
              type: "FeatureCollection",
              cap: 1000,
              total: 1,
              truncated: false,
              features: [{ type: "Feature", geometry: fixtures[0].geom, properties: { id: "m-101", label: "M-101", status: "assigned" } }],
            }),
      ),
    );
    const { user } = renderWithProviders(<InConsole />, { route: "/console/moorings" });
    await user.click(await screen.findByRole("button", { name: "Map" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Map read failed.");
    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    const marks = mapMock.last().sources.get("console-records")?.data as GeoJSON.FeatureCollection | undefined;
    expect(marks?.features.map((f) => f.properties?.id)).toEqual(["m-101"]);
  });

  it("tells how many moorings the chart leaves out, and supports 390px phone cards and segmented List | Map bar", async () => {
    const fixtures = makeFixtureMoorings();
    installDefaultMooringsHandlers(fixtures);
    server.use(
      http.get("*/api/v1/admin/moorings/directory/map", () =>
        HttpResponse.json({
          type: "FeatureCollection",
          cap: 1000,
          total: 1240,
          truncated: true,
          features: [
            {
              type: "Feature",
              geometry: fixtures[0].geom,
              properties: { id: "m-101", label: "M-101", status: "assigned" },
            },
          ],
        }),
      ),
    );

    setViewportWidth(390);

    const { user } = renderWithProviders(
      <InConsole />,
      { route: "/console/moorings?status=assigned" },
    );

    // Phone card links to MooringPage with safe returnTo context.
    const cardLink = await screen.findByRole("link", { name: "M-101" });
    expect(cardLink).toHaveAttribute(
      "href",
      expect.stringContaining(`returnTo=${encodeURIComponent("/console/moorings?status=assigned")}`),
    );

    // One top segmented List | Map bar switches cleanly on phone too.
    const mapButtons = screen.getAllByRole("button", { name: "Map" });
    expect(mapButtons).toHaveLength(1);
    await user.click(mapButtons[0]);

    expect(
      await screen.findByText(/The chart shows 1 of 1240 moorings\./),
    ).toBeInTheDocument();
  });

  it("handles 403 permission denial and 500 error recovery via Retry", async () => {
    const fixtures = makeFixtureMoorings();
    installDefaultMooringsHandlers(fixtures);

    let fail = true;
    server.use(
      http.get("*/api/v1/admin/moorings/directory", () => {
        if (fail) {
          return HttpResponse.json({ message: "Database busy." }, { status: 500 });
        }
        return HttpResponse.json({
          items: [fixtures[0]],
          useClasses: ["commercial"],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "label",
            dir: "asc",
            viewCounts: { all: 1, assigned: 1, available: 0, inspection_due: 0, off_position: 0 },
          },
        });
      }),
    );

    const { user, unmount } = renderWithProviders(<AdminMoorings />, {
      route: "/console/moorings",
    });

    expect(await screen.findByText("Database busy.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: /Retry/i }));
    expect(await within(await screen.findByRole("table")).findByRole("row", { name: /M-101/ })).toBeInTheDocument();
    unmount();

    server.use(
      http.get("*/api/v1/admin/moorings/directory", () =>
        HttpResponse.json({ message: "Admin access required." }, { status: 403 }),
      ),
    );

    renderWithProviders(<AdminMoorings />, { route: "/console/moorings" });
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
  });
});
