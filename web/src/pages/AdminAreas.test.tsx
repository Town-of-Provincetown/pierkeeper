import { act, fireEvent } from "@testing-library/react";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes, useLocation } from "react-router";
import type { components } from "@harbor/core";
import AdminAreas from "./AdminAreas";
import { AppLayout } from "../nav/AppLayout";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

type AreasDirectoryItem = components["schemas"]["AreasDirectoryItem"];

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
          <Route path="/console/areas" element={<AdminAreas />} />
        </Route>
      </Routes>
      <LocationProbe />
    </>
  );
}

const SAMPLE_POLYGON: GeoJSON.Polygon = {
  type: "Polygon",
  coordinates: [[[-70.19, 42.04], [-70.18, 42.04], [-70.18, 42.05], [-70.19, 42.05], [-70.19, 42.04]]],
};

function makeArea(
  overrides: Partial<AreasDirectoryItem> & { id: string; name: string },
): AreasDirectoryItem {
  return {
    kind: "mooring_field",
    harborName: "Main Harbor",
    hasGeometry: true,
    areaSqM: 25000,
    centroidLng: -70.185,
    centroidLat: 42.045,
    archived: false,
    removedAt: null,
    createdAt: "2026-01-01T00:00:00Z",
    mooringCount: 0,
    assignedMooringCount: 0,
    availableMooringCount: 0,
    waitlistOpen: false,
    waitingCount: 0,
    minDepthM: 1.5,
    maxDepthM: 4.5,
    ...overrides,
  };
}

function makeFixtureAreas(): AreasDirectoryItem[] {
  const head: AreasDirectoryItem[] = [
    makeArea({
      id: "mf-alpha",
      kind: "mooring_field",
      name: "Alpha Inner Field",
      mooringCount: 12,
      assignedMooringCount: 8,
      availableMooringCount: 4,
      waitlistOpen: true,
      waitingCount: 5,
      minDepthM: 2.0,
      maxDepthM: 5.0,
    }),
    makeArea({
      id: "mf-bravo",
      kind: "mooring_field",
      name: "Bravo Empty Field",
      mooringCount: 0,
      assignedMooringCount: 0,
      availableMooringCount: 0,
      waitlistOpen: false,
      waitingCount: 0,
      minDepthM: null,
      maxDepthM: null,
    }),
    makeArea({
      id: "mf-charlie",
      kind: "mooring_field",
      name: "Charlie No Geom Field",
      harborName: null,
      hasGeometry: false,
      areaSqM: null,
      centroidLng: null,
      centroidLat: null,
      mooringCount: null,
      assignedMooringCount: null,
      availableMooringCount: null,
      waitlistOpen: true,
      waitingCount: 3,
      minDepthM: null,
      maxDepthM: null,
    }),
    makeArea({
      id: "ra-delta",
      kind: "restricted_area",
      name: "Delta Restricted Channel",
      mooringCount: null,
      assignedMooringCount: null,
      availableMooringCount: null,
      waitlistOpen: null,
      waitingCount: null,
      minDepthM: 1.0,
      maxDepthM: 3.0,
    }),
    makeArea({
      id: "mf-archived",
      kind: "mooring_field",
      name: "Zulu Retired Field",
      archived: true,
      removedAt: "2026-10-01T00:00:00Z",
      mooringCount: 0,
      assignedMooringCount: 0,
      availableMooringCount: 0,
      waitlistOpen: false,
      waitingCount: 0,
    }),
  ];

  const rest = Array.from({ length: 23 }, (_, i) =>
    makeArea({
      id: `mf-extra-${i + 1}`,
      kind: i % 2 === 0 ? "mooring_field" : "restricted_area",
      name: `Harbor Area ${String(i + 1).padStart(2, "0")}`,
      mooringCount: i % 2 === 0 ? i + 1 : null,
      assignedMooringCount: i % 2 === 0 ? 1 : null,
      availableMooringCount: i % 2 === 0 ? i : null,
      waitlistOpen: i % 2 === 0 ? false : null,
      waitingCount: i % 2 === 0 ? i : null,
    }),
  );

  return [...head, ...rest];
}

function filterAreas(
  all: AreasDirectoryItem[],
  sp: URLSearchParams,
): { scoped: AreasDirectoryItem[]; viewed: AreasDirectoryItem[] } {
  const q = (sp.get("q") ?? "").trim().toLowerCase();
  const kind = sp.get("kind") ?? "";
  const waitlist = sp.get("waitlist") ?? "";
  const geometry = sp.get("geometry") ?? "";
  const view = sp.get("view") ?? "all";

  const scoped = all.filter((a) => {
    if (q) {
      const hay = [a.name, a.harborName].filter(Boolean).join(" ").toLowerCase();
      if (!hay.includes(q)) return false;
    }
    if (kind && a.kind !== kind) return false;
    if (waitlist === "open" && (a.kind !== "mooring_field" || !a.waitlistOpen)) return false;
    if (waitlist === "closed" && (a.kind !== "mooring_field" || a.waitlistOpen !== false)) return false;
    if (geometry === "has_geometry" && !a.hasGeometry) return false;
    if (geometry === "missing" && a.hasGeometry) return false;
    return true;
  });

  const viewed = scoped.filter((a) => {
    if (view === "archived") return a.archived;
    if (a.archived) return false;
    if (view === "mooring_fields") return a.kind === "mooring_field";
    if (view === "restricted") return a.kind === "restricted_area";
    return true;
  });

  return { scoped, viewed };
}

function installDefaultAreasHandlers(
  fixtures: AreasDirectoryItem[],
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
        mooringFields: { type: "FeatureCollection", features: [] },
      }),
    ),
    http.get("*/api/v1/admin/areas/directory", ({ request }) => {
      const url = new URL(request.url);
      spy?.listRequests.push(url);
      const { scoped, viewed } = filterAreas(fixtures, url.searchParams);

      const sort = url.searchParams.get("sort") ?? "name";
      const dir = url.searchParams.get("dir") ?? "asc";
      const sorted = [...viewed].sort((a, b) => {
        let cmp = 0;
        if (sort === "kind") {
          cmp = a.kind.localeCompare(b.kind);
        } else if (sort === "moorings") {
          cmp = (a.mooringCount ?? -1) - (b.mooringCount ?? -1);
        } else if (sort === "waiting") {
          cmp = (a.waitingCount ?? -1) - (b.waitingCount ?? -1);
        } else {
          cmp = a.name.localeCompare(b.name);
        }
        return dir === "desc" ? -cmp : cmp;
      });

      const page = Number(url.searchParams.get("page") ?? "1");
      const pageSize = Number(url.searchParams.get("pageSize") ?? "25");
      const start = (page - 1) * pageSize;
      const items = sorted.slice(start, start + pageSize);

      return HttpResponse.json({
        items,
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
            all: scoped.filter((a) => !a.archived).length,
            mooring_fields: scoped.filter((a) => !a.archived && a.kind === "mooring_field").length,
            restricted: scoped.filter((a) => !a.archived && a.kind === "restricted_area").length,
            archived: scoped.filter((a) => a.archived).length,
          },
        },
      });
    }),
    http.get("*/api/v1/admin/areas/directory/map", ({ request }) => {
      const url = new URL(request.url);
      spy?.mapRequests.push(url);
      const { viewed } = filterAreas(fixtures, url.searchParams);
      const mapped = viewed.filter((a) => a.hasGeometry);
      const missingCount = viewed.length - mapped.length;
      const cap = Number(url.searchParams.get("cap") ?? "1000");
      const sliced = mapped.slice(0, cap);

      return HttpResponse.json({
        type: "FeatureCollection",
        cap,
        total: viewed.length,
        mappedTotal: mapped.length,
        missingGeometryCount: missingCount,
        truncated: mapped.length > sliced.length,
        features: sliced.map((a) => ({
          type: "Feature",
          geometry: SAMPLE_POLYGON,
          properties: {
            id: a.id,
            kind: a.kind,
            name: a.name,
            archived: a.archived,
            waitlistOpen: a.waitlistOpen ?? undefined,
            waitingCount: a.waitingCount ?? undefined,
            mooringCount: a.mooringCount ?? undefined,
          },
        })),
      });
    }),
  );
}

describe("AdminAreas page (#185, #204)", () => {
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

  it("renders views, zero vs em-dash rules, missing geometry badge, editor links, >25 pagination, and table preferences", async () => {
    const fixtures = makeFixtureAreas();
    const putBodies: Array<Record<string, unknown>> = [];
    let resetCalls = 0;

    installDefaultAreasHandlers(fixtures);
    server.use(
      http.get("*/api/v1/admin/table-preferences", () => HttpResponse.json({ items: [] })),
      http.put("*/api/v1/admin/table-preferences/:listKey", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        putBodies.push(body);
        return HttpResponse.json({ listKey: "areas", updatedAt: "2026-12-15T00:00:00Z", ...body });
      }),
      http.delete("*/api/v1/admin/table-preferences/:listKey", () => {
        resetCalls++;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(
      <>
        <AdminAreas />
        <LocationProbe />
      </>,
      { route: "/console/areas" },
    );

    await waitFor(() => expect(document.title).toContain("Fields & areas"));
    expect(document.querySelectorAll("form form").length).toBe(0);

    // 4 saved view tabs with accurate counts.
    const tablist = await screen.findByRole("tablist");
    expect(within(tablist).getByRole("tab", { name: /All\s*27/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Mooring fields\s*15/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Restricted\s*12/ })).toBeInTheDocument();
    expect(within(tablist).getByRole("tab", { name: /Archived\s*1/ })).toBeInTheDocument();

    const table = await screen.findByRole("table");

    // Alpha Inner Field shows counts + Open waitlist + Area Details row link and Editor link to Harbor settings.
    const alphaRow = within(table).getByRole("row", { name: /Alpha Inner Field/ });
    expect(within(alphaRow).getByText("12")).toBeInTheDocument();
    expect(within(alphaRow).getByText("5")).toBeInTheDocument();
    expect(within(alphaRow).getByText("Open")).toBeInTheDocument();
    const alphaLinks = within(alphaRow).getAllByRole("link");
    expect(
      alphaLinks.some((el) =>
        (el.getAttribute("href") ?? "").includes(
          `/console/areas/mooring_field/mf-alpha?returnTo=${encodeURIComponent("/console/areas")}`,
        ),
      ),
    ).toBe(true);
    expect(
      within(alphaRow).getByRole("link", { name: "Edit in Harbor settings" }),
    ).toHaveAttribute("href", expect.stringContaining("/console/harbor"));

    // Bravo Empty Field renders explicit 0 rather than —.
    const bravoRow = within(table).getByRole("row", { name: /Bravo Empty Field/ });
    expect(within(bravoRow).getAllByText("0").length).toBeGreaterThanOrEqual(2);
    expect(within(bravoRow).getByText("Closed")).toBeInTheDocument();

    // Charlie Missing Geom renders No geometry badge and — for moorings while keeping waitlist count 3.
    const charlieRow = within(table).getByRole("row", { name: /Charlie No Geom Field/ });
    expect(within(charlieRow).getByText("No geometry")).toBeInTheDocument();
    expect(within(charlieRow).getByText("3")).toBeInTheDocument();

    // Delta Restricted Channel renders Restricted area and — for moorings, waiting, and rules.
    const deltaRow = within(table).getByRole("row", { name: /Delta Restricted Channel/ });
    expect(within(deltaRow).getByText("Restricted area")).toBeInTheDocument();
    expect(within(deltaRow).getAllByText("—").length).toBeGreaterThanOrEqual(3);

    // Primary CTA clearly routes to Harbor settings.
    expect(screen.getAllByRole("link", { name: "Edit in Harbor settings" })[0]).toHaveAttribute(
      "href",
      expect.stringContaining("/console/harbor"),
    );

    // Optional columns save/reset via /admin/table-preferences/areas.
    await user.click(screen.getByRole("button", { name: /Columns/i }));
    await user.click(screen.getByRole("checkbox", { name: "Depth range" }));
    await user.click(screen.getByRole("checkbox", { name: "Notices" }));
    await user.click(screen.getByRole("checkbox", { name: "Geometry" }));
    await user.click(screen.getByRole("button", { name: "Done" }));

    await waitFor(() => expect(putBodies.length).toBeGreaterThanOrEqual(1));
    expect(within(within(table).getByRole("row", { name: /Charlie No Geom Field/ })).getByText("Missing geometry")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Columns/i }));
    await user.click(screen.getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(resetCalls).toBe(1));
    await user.click(screen.getByRole("button", { name: "Done" }));

    // Pagination page 2 renders remaining 2 of 27 active areas.
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await within(screen.getByRole("table")).findByRole("row", { name: /Harbor Area 23/ })).toBeInTheDocument();
    expect(screen.getByTestId("loc-probe").textContent).toContain("page=2");
  });

  it("keeps identical filter queries across List | Map toggle and counts the areas with no location", async () => {
    const fixtures = makeFixtureAreas();
    const spy = { listRequests: [] as URL[], mapRequests: [] as URL[] };
    installDefaultAreasHandlers(fixtures, spy);

    const { user, unmount } = renderWithProviders(
      <InConsole />,
      { route: "/console/areas?view=mooring_fields&kind=mooring_field&waitlist=open&q=Alpha" },
    );

    await waitFor(() => expect(spy.listRequests.length).toBeGreaterThan(0));
    expect(spy.listRequests[0].searchParams.get("view")).toBe("mooring_fields");
    expect(spy.listRequests[0].searchParams.get("kind")).toBe("mooring_field");
    expect(spy.listRequests[0].searchParams.get("waitlist")).toBe("open");
    expect(spy.listRequests[0].searchParams.get("q")).toBe("Alpha");

    // The chart asks for the same areas as the list.
    await waitFor(() => expect(spy.mapRequests.length).toBeGreaterThan(0));
    expect(spy.mapRequests[0].searchParams.get("view")).toBe("mooring_fields");
    expect(spy.mapRequests[0].searchParams.get("kind")).toBe("mooring_field");
    expect(spy.mapRequests[0].searchParams.get("waitlist")).toBe("open");
    expect(spy.mapRequests[0].searchParams.get("q")).toBe("Alpha");

    // Map moves the Console to Left side. The chart highlights the areas of the list.
    await user.click(within(screen.getByRole("group", { name: "Display mode" })).getByRole("button", { name: "Map" }));
    expect(document.querySelector("[data-console-position]")).toHaveAttribute("data-console-position", "left");
    expect(screen.queryByRole("region", { name: "In view on the chart" })).toBeNull();
    await waitFor(() => {
      const marks = mapMock.last().sources.get("console-records")?.data as GeoJSON.FeatureCollection | undefined;
      expect(marks?.features.map((f) => f.properties?.id)).toEqual(["mf-alpha"]);
    });
    expect(screen.getByTestId("loc-probe").textContent).toContain("waitlist=open");

    unmount();

    // An area with no shape is not on the chart. The panel counts it.
    const second = renderWithProviders(<InConsole />, { route: "/console/areas?view=mooring_fields&geometry=missing" });
    await second.user.click(await screen.findByRole("button", { name: "Map" }));
    expect(await screen.findByText("1 area in the list has no location on the chart.")).toBeInTheDocument();
  });

  it("renders stacked 390px phone cards and shared top List | Map bar", async () => {
    const fixtures = makeFixtureAreas();
    installDefaultAreasHandlers(fixtures);

    setViewportWidth(390);

    const { user } = renderWithProviders(
      <InConsole />,
      { route: "/console/areas" },
    );

    const charlieLink = await screen.findByRole("link", { name: "Charlie No Geom Field" });
    expect(charlieLink).toHaveAttribute(
      "href",
      expect.stringContaining(
        `/console/areas/mooring_field/mf-charlie?returnTo=${encodeURIComponent("/console/areas")}`,
      ),
    );
    expect(screen.getByText("No geometry")).toBeInTheDocument();

    const mapButtons = screen.getAllByRole("button", { name: "Map" });
    expect(mapButtons).toHaveLength(1);
    await user.click(mapButtons[0]);

    // The cards and the controls stay in the side panel.
    expect(document.querySelector("[data-console-position]")).toHaveAttribute("data-console-position", "left");
    expect(screen.getByRole("link", { name: "Charlie No Geom Field" })).toBeInTheDocument();
  });

  it("handles 403 access denial and 500 error recovery via Retry", async () => {
    const fixtures = makeFixtureAreas();
    installDefaultAreasHandlers(fixtures);

    let fail = true;
    server.use(
      http.get("*/api/v1/admin/areas/directory", () => {
        if (fail) {
          return HttpResponse.json({ message: "Database busy." }, { status: 500 });
        }
        return HttpResponse.json({
          items: [fixtures[0]],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "name",
            dir: "asc",
            viewCounts: { all: 1, mooring_fields: 1, restricted: 0, archived: 0 },
          },
        });
      }),
    );

    const { user, unmount } = renderWithProviders(<AdminAreas />, { route: "/console/areas" });
    expect(await screen.findByText("Database busy.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: /Retry/i }));
    expect(await within(await screen.findByRole("table")).findByRole("row", { name: /Alpha Inner Field/ })).toBeInTheDocument();
    unmount();

    server.use(
      http.get("*/api/v1/admin/areas/directory", () =>
        HttpResponse.json({ message: "Admin access required." }, { status: 403 }),
      ),
    );

    renderWithProviders(<AdminAreas />, { route: "/console/areas" });
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
  });
});
