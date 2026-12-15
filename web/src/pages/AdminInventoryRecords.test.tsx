import { act, fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes, useLocation } from "react-router";
import type { components } from "@harbor/core";
import { AppLayout } from "../nav/AppLayout";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import AdminInventoryRecords from "./AdminInventoryRecords";

type InventoryRecordItem = components["schemas"]["InventoryRecordItem"];
type InventoryRecordsPage = components["schemas"]["InventoryRecordsPage"];
type InventoryTraitDef = components["schemas"]["InventoryTraitDef"];

const ROOT_ONE = "00000000-0000-0000-0000-0000000000a1";
const ROOT_TWO = "00000000-0000-0000-0000-0000000000a2";
const SITE_NORTH = "11111111-1111-4111-8111-111111111101";
const SITE_RACK = "11111111-1111-4111-8111-111111111102";
const PT_KAYAK = "22222222-2222-4222-8222-222222222201";
const PT_BEACH = "22222222-2222-4222-8222-222222222202";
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

afterEach(() => {
  setViewportWidth(ORIGINAL_INNER_WIDTH);
  window.localStorage.clear();
});

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="location">{loc.pathname + loc.search}</span>;
}

const TRAIT_DEFS: InventoryTraitDef[] = [
  { rootId: ROOT_ONE, key: "level", label: "Level", fieldType: "text", options: [], position: 0 },
  { rootId: ROOT_ONE, key: "width", label: "Width (in)", fieldType: "number", options: [], position: 1 },
  { rootId: ROOT_ONE, key: "power", label: "Power", fieldType: "boolean", options: [], position: 2 },
];

function makeItem(overrides: Partial<InventoryRecordItem> & { id: string; title: string }): InventoryRecordItem {
  return {
    parentId: SITE_NORTH,
    rootId: ROOT_ONE,
    name: overrides.title,
    code: overrides.title,
    pathLabel: "North Beach",
    siteId: SITE_NORTH,
    siteName: "North Beach",
    active: true,
    effectiveActive: true,
    retiredByAncestor: false,
    status: "open",
    capacity: 1,
    unlimited: false,
    heldCount: 0,
    availableCount: 1,
    gpsSource: "own",
    gpsMissing: false,
    markerPoint: [-70.18, 42.05],
    traits: {},
    permitTypes: [{ id: PT_KAYAK, name: "Kayak Storage", slug: "kayak-storage" }],
    holder: null,
    vessel: null,
    ...overrides,
  };
}

function makeFixtureItems(): InventoryRecordItem[] {
  const items: InventoryRecordItem[] = [
    makeItem({
      id: "unit-1",
      title: "A-01",
      pathLabel: "North Beach › Rack 1",
      siteId: SITE_RACK,
      siteName: "Rack 1",
      status: "taken",
      heldCount: 1,
      availableCount: 0,
      gpsSource: "inherited",
      gpsMissing: false,
      traits: { level: "Bottom", width: 0, power: false },
      holder: {
        permitId: "permit-1",
        permitNumber: "K-007",
        holderUserId: "user-1",
        name: "Jane Smith",
        email: "jane@example.test",
        periodStart: "2027-01-01",
        periodEnd: "2027-09-30",
        shared: false,
      },
      vessel: {
        id: "vessel-1",
        name: "Sea Duck",
        lengthFt: 14.5,
      },
    }),
    makeItem({
      id: "unit-2",
      title: "B-02",
      pathLabel: "North Beach › Closed Shelf",
      active: true,
      effectiveActive: false,
      retiredByAncestor: true,
      status: "retired",
      gpsSource: "none",
      gpsMissing: true,
      markerPoint: null,
      holder: {
        permitId: "permit-2",
        permitNumber: "K-008",
        holderUserId: "user-2",
        name: "Open Term Holder",
        email: "open@example.test",
        periodStart: "2027-01-01",
        periodEnd: null,
        shared: false,
      },
    }),
    makeItem({
      id: "unit-3",
      title: "C-03",
      pathLabel: "Open Apron",
      status: "open",
      capacity: 5,
      heldCount: 2,
      availableCount: 3,
      permitTypes: [{ id: PT_BEACH, name: "Beach Permit", slug: "beach-permit" }],
      holder: {
        permitId: "permit-3",
        permitNumber: "B-101",
        holderUserId: "user-3",
        name: "Bob Mariner",
        email: "bob@example.test",
        periodEnd: "2027-08-15",
        shared: true,
      },
      vessel: null,
    }),
  ];
  for (let i = 1; i <= 25; i++) {
    items.push(
      makeItem({
        id: `unit-z-${i}`,
        title: `Z-${String(i).padStart(2, "0")}`,
        pathLabel: "North Beach",
        status: "open",
      }),
    );
  }
  return items;
}

function setupDirectoryHandlers(
  allItems: InventoryRecordItem[],
  options?: { delayMs?: number; rootActive?: boolean; renamedRoot?: string },
) {
  const capturedQueries: string[] = [];
  const rootOneName = options?.renamedRoot ?? "Renamed Beach Racks";
  const rootOneActive = options?.rootActive ?? true;
  const savedPrefsWrites: unknown[] = [];

  server.use(
    http.get("*/api/v1/admin/inventory", () =>
      HttpResponse.json([
        { id: ROOT_ONE, parentId: null, rootId: ROOT_ONE, kind: "group", name: rootOneName, slug: "town-beach", code: "", position: 0, active: rootOneActive, sharesLocation: false, traits: {}, openCount: 26, totalCount: allItems.length, capacity: 0, unlimited: false, heldCount: 2 },
        { id: ROOT_TWO, parentId: null, rootId: ROOT_TWO, kind: "group", name: "Harbor Docks", slug: "harbor-docks", code: "", position: 1, active: false, sharesLocation: false, traits: {}, openCount: 0, totalCount: 0, capacity: 0, unlimited: false, heldCount: 0 },
      ]),
    ),
    http.put("*/api/v1/admin/table-preferences/:listKey", async ({ params, request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      savedPrefsWrites.push(body);
      return HttpResponse.json({
        listKey: params.listKey,
        updatedAt: "2027-01-01T00:00:00Z",
        ...body,
      });
    }),
    http.get("*/api/v1/admin/inventory/:rootId/records", async ({ params, request }) => {
      if (options?.delayMs) {
        await new Promise((r) => setTimeout(r, options.delayMs));
      }
      const rid = String(params.rootId);
      capturedQueries.push(`${rid}:${new URL(request.url).search}`);
      const url = new URL(request.url);
      const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
      const view = url.searchParams.get("view") ?? "all";
      const site = url.searchParams.get("site") ?? "";
      const permitType = url.searchParams.get("permitType") ?? "";
      const statusFilter = url.searchParams.get("status") ?? "";
      const page = Math.max(1, Number(url.searchParams.get("page") ?? "1"));
      const pageSize = Math.max(1, Number(url.searchParams.get("pageSize") ?? "25"));

      const sourceItems = rid === ROOT_TWO ? [makeItem({ id: "dock-1", rootId: ROOT_TWO, title: "Slip 1", pathLabel: "Main Dock", status: "open" })] : allItems;
      const filteredScope = sourceItems.filter((it) => {
        if (q) {
          const hay = `${it.title} ${it.pathLabel} ${it.holder?.name ?? ""} ${it.holder?.permitNumber ?? ""} ${it.vessel?.name ?? ""}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        if (site && it.siteId !== site) return false;
        if (permitType && !it.permitTypes.some((pt) => pt.id === permitType)) return false;
        if (statusFilter && it.status !== statusFilter) return false;
        return true;
      });

      const viewCounts = {
        all: filteredScope.length,
        open: filteredScope.filter((i) => i.status === "open").length,
        shared: filteredScope.filter((i) => i.unlimited || i.capacity > 1).length,
        retired: filteredScope.filter((i) => i.status === "retired").length,
      };

      const viewItems = filteredScope.filter((i) => {
        if (view === "open") return i.status === "open";
        if (view === "shared") return i.unlimited || i.capacity > 1;
        if (view === "retired") return i.status === "retired";
        return true;
      });

      const total = viewItems.length;
      const start = (page - 1) * pageSize;
      const slice = viewItems.slice(start, start + pageSize);

      const payload: InventoryRecordsPage = {
        root:
          rid === ROOT_TWO
            ? { id: ROOT_TWO, name: "Harbor Docks", slug: "harbor-docks", active: false }
            : { id: ROOT_ONE, name: rootOneName, slug: "town-beach", active: rootOneActive },
        traitDefs: rid === ROOT_TWO ? [] : TRAIT_DEFS,
        sites: [
          { id: SITE_NORTH, name: "North Beach", label: "North Beach", active: true },
          { id: SITE_RACK, name: "Rack 1", label: "North Beach › Rack 1", active: true },
        ],
        permitTypes: [
          { id: PT_KAYAK, name: "Kayak Storage", slug: "kayak-storage" },
          { id: PT_BEACH, name: "Beach Permit", slug: "beach-permit" },
        ],
        items: slice,
        meta: {
          page,
          pageSize,
          total,
          from: slice.length ? start + 1 : 0,
          to: start + slice.length,
          view,
          sort: url.searchParams.get("sort") ?? "place",
          dir: (url.searchParams.get("dir") as "asc" | "desc") ?? "asc",
          viewCounts,
        },
      };
      return HttpResponse.json(payload);
    }),
  );

  return { capturedQueries, savedPrefsWrites };
}

function renderWithAppLayout(route = `/console/inventory-records/${ROOT_ONE}`) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
        <Route path="/console/inventory-records/:rootId/:unitId" element={<><LocationProbe /><h1>Place details</h1></>} />
        <Route path="/console/inventory/:slug" element={<><LocationProbe /><h1>Tree editor</h1></>} />
        <Route path="/console/permits/:id" element={<h1>Permit record</h1>} />
        <Route path="/console/vessels/:id" element={<h1>Vessel record</h1>} />
      </Route>
    </Routes>,
    { route },
  );
}

describe("inventory record directory", () => {
  it("renders dynamic root tabs, nested units, retired ancestors, GPS missing, holders, vessels, and detail links", async () => {
    setupDirectoryHandlers(makeFixtureItems());
    const { user } = renderWithAppLayout();

    expect(await screen.findByRole("heading", { name: "Renamed Beach Racks" })).toBeInTheDocument();
    await waitFor(() => expect(document.title).toContain("Renamed Beach Racks"));

    // Dynamic root tabs without hardcoded municipality names.
    const rootTabs = screen.getByRole("navigation", { name: "Locations" });
    expect(within(rootTabs).getByRole("link", { name: "Renamed Beach Racks" })).toHaveAttribute("aria-current", "page");
    expect(within(rootTabs).getByRole("link", { name: /Harbor Docks/ })).toHaveTextContent("(Retired)");

    // Active menu item in sidebar matches current rootId.
    const menu = screen.getByRole("complementary", { name: "Admin pages" });
    expect(await within(menu).findByRole("link", { name: "Renamed Beach Racks" })).toHaveAttribute("aria-current", "page");
    expect(within(menu).getByRole("link", { name: /Harbor Docks/ })).not.toHaveAttribute("aria-current");

    // Table rows show nested paths, ancestor retirement, GPS missing, holder/term, shared count, and vessel links.
    const table = screen.getByRole("table", { name: "Renamed Beach Racks" });
    expect(within(table).getByText("North Beach › Rack 1")).toBeInTheDocument();
    expect(within(table).getByText("North Beach › Closed Shelf")).toBeInTheDocument();
    expect(within(table).getByText("Retired")).toBeInTheDocument();
    expect(within(table).getByText("Parent retired")).toBeInTheDocument();
    expect(within(table).getByText("GPS missing")).toBeInTheDocument();
    expect(within(table).getByText("Jan 1, 2027 – Sep 30, 2027")).toBeInTheDocument();
    expect(within(table).getByText("Open-ended")).toBeInTheDocument();
    expect(within(table).getByText("2 holders")).toBeInTheDocument();
    expect(within(table).getByRole("link", { name: "Jane Smith · K-007" })).toHaveAttribute("href", "/console/permits/permit-1");
    expect(within(table).getByRole("link", { name: "Sea Duck (14.5 ft)" })).toHaveAttribute("href", "/console/vessels/vessel-1");

    expect(document.querySelectorAll("form form").length).toBe(0);

    // Switch root tab dynamically and verify new tree loads cleanly.
    await user.click(within(rootTabs).getByRole("link", { name: /Harbor Docks/ }));
    expect(await screen.findByRole("heading", { name: "Harbor Docks" })).toBeInTheDocument();
    expect(await screen.findByText("Slip 1")).toBeInTheDocument();

    // Navigate via row link to Place Details with returnTo preserved.
    await user.click(screen.getByRole("link", { name: /^Slip 1/ }));
    expect(await screen.findByRole("heading", { name: "Place details" })).toBeInTheDocument();
    expect(screen.getByTestId("location").textContent).toBe(
      `/console/inventory-records/${ROOT_TWO}/dock-1?returnTo=${encodeURIComponent(`/console/inventory-records/${ROOT_TWO}`)}`,
    );
  });

  it("supports pagination across >25 rows, saved views, search history, and preserves ?site=<uuid> on initial mount", async () => {
    const { capturedQueries } = setupDirectoryHandlers(makeFixtureItems(), { delayMs: 25 });
    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<><LocationProbe /><AdminInventoryRecords /></>} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}?site=${SITE_RACK}` },
    );

    // Preserved ?site=<uuid> is sent before async sites options settle.
    expect(await screen.findByText("A-01")).toBeInTheDocument();
    expect(screen.queryByText("C-03")).toBeNull();
    expect(capturedQueries[0]).toContain(`site=${SITE_RACK}`);
    expect((screen.getByRole("combobox", { name: "Site filter" }) as HTMLSelectElement).value).toBe(SITE_RACK);

    // Clear site filter to see all 28 rows and paginate across 25 rows/page.
    await user.selectOptions(screen.getByRole("combobox", { name: "Site filter" }), "");
    expect(await screen.findByText("Showing 1–25 of 28")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();
    expect(screen.getByTestId("location").textContent).toContain("page=2");

    // Search history and saved views.
    await user.type(screen.getByRole("searchbox"), "Jane");
    await waitFor(() => expect(screen.getByTestId("location").textContent).toContain("q=Jane"));
    expect(await screen.findByText("A-01")).toBeInTheDocument();

    await user.clear(screen.getByRole("searchbox"));
    await user.click(screen.getByRole("tab", { name: /Shared/ }));
    expect(await screen.findByText("2 holders")).toBeInTheDocument();

    await user.selectOptions(screen.getByRole("combobox", { name: "Permit type filter" }), PT_BEACH);
    await waitFor(() => expect(screen.getByTestId("location").textContent).toContain(`permitType=${PT_BEACH}`));
  });

  it("persists optional trait columns under 'places' preferences and keeps 0 and false distinct from —", async () => {
    const { savedPrefsWrites } = setupDirectoryHandlers(makeFixtureItems());
    server.use(
      http.get("*/api/v1/admin/table-preferences", () =>
        HttpResponse.json({
          items: [
            {
              listKey: "places",
              schemaVersion: 1,
              columns: {
                order: ["place", "status", "level", "width", "power", "holder", "term", "vessel", "permitTypes"],
                hidden: [],
              },
              density: "comfortable",
              activeView: "open",
              updatedAt: "2027-01-01T00:00:00Z",
            },
          ],
        }),
      ),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}?view=all` },
    );

    // Explicit ?view=all overrides stored activeView="open".
    expect(await screen.findByRole("tab", { name: /All/ })).toHaveAttribute("aria-selected", "true");

    const table = await screen.findByRole("table", { name: "Renamed Beach Racks" });
    expect(await within(table).findByRole("columnheader", { name: "Width (in)" })).toBeInTheDocument();
    expect(within(table).getByRole("columnheader", { name: "Power" })).toBeInTheDocument();

    const rowOne = (await within(table).findByText("A-01")).closest("tr")!;
    expect(within(rowOne).getByText("Bottom")).toBeInTheDocument();
    expect(within(rowOne).getByText("0")).toBeInTheDocument();
    expect(within(rowOne).getByText("No")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Columns" }));
    await user.click(screen.getByRole("checkbox", { name: "Power" }));
    await user.click(await screen.findByRole("button", { name: "Done" }));
    await waitFor(() => expect(savedPrefsWrites.length).toBeGreaterThan(0));
  });

  it("renders 390 px phone cards cleanly without desktop column controls or nested forms", async () => {
    setViewportWidth(390);
    setupDirectoryHandlers(makeFixtureItems().slice(0, 3));

    renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}` },
    );

    const slotLink = await screen.findByRole("link", { name: "A-01" });
    expect(slotLink).toHaveAttribute(
      "href",
      `/console/inventory-records/${ROOT_ONE}/unit-1?returnTo=${encodeURIComponent(`/console/inventory-records/${ROOT_ONE}`)}`,
    );
    expect(slotLink.className).toContain("min-h-11");
    expect(screen.getByText("GPS missing")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).toBeNull();
    expect(document.querySelectorAll("form form").length).toBe(0);
  });

  it("handles empty retired root, 404 unavailable root, 403 forbidden, and 500 error with retry", async () => {
    setupDirectoryHandlers([], { rootActive: false });
    const emptyRender = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}` },
    );
    expect(await screen.findByText("No items in this tree yet.")).toBeInTheDocument();
    expect(screen.getByText(/Retired location/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Manage this inventory" })).toHaveAttribute("href", "/console/inventory/town-beach");
    emptyRender.unmount();

    server.use(
      http.get("*/api/v1/admin/inventory/:rootId/records", () => new HttpResponse(null, { status: 404 })),
    );
    const missingRender = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}` },
    );
    expect(await screen.findByText("This location is not available in this municipality.")).toBeInTheDocument();
    expect(screen.queryByRole("searchbox")).toBeNull();
    missingRender.unmount();

    server.use(
      http.get("*/api/v1/admin/inventory/:rootId/records", () =>
        HttpResponse.json({ message: "Forbidden" }, { status: 403 }),
      ),
    );
    const deniedRender = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}` },
    );
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
    deniedRender.unmount();

    let attempts = 0;
    setupDirectoryHandlers(makeFixtureItems().slice(0, 1));
    server.use(
      http.get("*/api/v1/admin/inventory/:rootId/records", () => {
        attempts += 1;
        if (attempts === 1) {
          return HttpResponse.json({ message: "Temporary inventory error." }, { status: 500 });
        }
        return HttpResponse.json({
          root: { id: ROOT_ONE, name: "Renamed Beach Racks", slug: "town-beach", active: true },
          traitDefs: TRAIT_DEFS,
          sites: [],
          permitTypes: [],
          items: makeFixtureItems().slice(0, 1),
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "place",
            dir: "asc",
            viewCounts: { all: 1, open: 0, shared: 0, retired: 0 },
          },
        });
      }),
    );
    const retryRender = renderWithProviders(
      <Routes>
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
      </Routes>,
      { route: `/console/inventory-records/${ROOT_ONE}` },
    );
    await retryRender.user.click(await within(await screen.findByRole("alert")).findByRole("button", { name: "Retry" }));
    expect(await screen.findByText("A-01")).toBeInTheDocument();
    expect(attempts).toBe(2);
  });
});
