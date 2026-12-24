import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Link, Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { resetRegionCache } from "../map/useRegionTowns";
import type { MapData } from "../map/useMapData";
import AdminPatons from "../patons/AdminPatons";
import AdminConsole from "../pages/AdminConsole";
import AdminInventoryRecords from "../pages/AdminInventoryRecords";
import AdminUsers from "../pages/AdminUsers";
import AdminVessels from "../pages/AdminVessels";
import AdminWaitlists from "../pages/AdminWaitlists";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { resetTownCache } from "../tenant/townCache";
import { AppLayout } from "./AppLayout";
import { framePadding, showsWell } from "./chartFrame";

const point = (lng: number, lat: number) => ({ type: "Point" as const, coordinates: [lng, lat] });

const MAP_DATA: MapData = {
  settings: { centerLng: -70.18, centerLat: 42.05, defaultZoom: 13, defaultReservedRadiusM: 15, ownershipVisibility: "occupancy_only" },
  harbors: { type: "FeatureCollection", features: [] },
  restrictedAreas: null,
  mooringFields: null,
  moorings: {
    type: "FeatureCollection",
    features: [
      { type: "Feature", geometry: point(-70.18, 42.05), properties: { id: "m-1", label: "E-101", status: "assigned" } },
    ],
  },
  patons: {
    type: "FeatureCollection",
    features: [
      { type: "Feature", geometry: point(-70.19, 42.04), properties: { id: "p-1", aidName: "Harbor buoy 1", latestStatus: "on_station" } },
    ],
  },
};

const paton = (id: string, aidName: string, lng: number, lat: number, extra = {}) => ({
  id,
  aidName,
  llnrOrLocalId: `PT-${id}`,
  structureType: "Buoy",
  waterway: "Sample Harbor",
  permittedLng: lng,
  permittedLat: lat,
  latestStatus: "on_station",
  latestDistanceM: null,
  latestCheckedAt: null,
  removedAt: null,
  ...extra,
});

const ACTIVE = [
  paton("p-1", "Harbor buoy 1", -70.19, 42.04),
  paton("p-2", "Harbor buoy 2", -70.17, 42.06, { latestStatus: "missing" }),
];
const ARCHIVED = [paton("p-3", "Old buoy", -70.3, 42.1, { removedAt: "2026-11-01T12:00:00Z" })];

type Marks = GeoJSON.FeatureCollection;
const marks = () => mapMock.last().sources.get("console-records")?.data as Marks | undefined;
const markLabels = () => marks()?.features.map((f) => f.properties?.label);
const paintOf = (name: string, prop: string) =>
  mapMock.last().paintSets.filter((p) => p.id.endsWith(name) && p.prop === prop).at(-1)?.value;

function mount(route: string) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/console/patons" element={<AdminPatons />} />
        <Route path="/console/patons/:id" element={<h1>PATON record</h1>} />
        <Route path="/console/users" element={<AdminUsers />} />
        <Route path="/console/vessels" element={<AdminVessels />} />
        <Route path="/console/permits" element={<AdminConsole />} />
        <Route path="/console/waitlists" element={<AdminWaitlists />} />
        <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
        <Route
          path="/console/activity"
          element={
            <main>
              <h1>Logbook</h1>
              <Link to="/console/patons">Show the PATONs</Link>
            </main>
          }
        />
      </Route>
    </Routes>,
    { route },
  );
}

const goTo = (name: string) =>
  fireEvent.click(within(screen.getByRole("group", { name: "Console position" })).getByRole("button", { name }));

beforeEach(() => {
  mapMock.reset();
  resetRegionCache();
  resetTownCache();
  localStorage.clear();
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: 1440 });
  Object.defineProperty(window, "innerHeight", { writable: true, configurable: true, value: 900 });
  server.use(
    http.get("*/api/v1/map", () => HttpResponse.json(MAP_DATA)),
    http.get("*/api/v1/admin/patons", ({ request }) =>
      HttpResponse.json(new URL(request.url).searchParams.get("archived") === "true" ? ARCHIVED : ACTIVE),
    ),
  );
});

describe("the chart shows the records of the page in the Console", () => {
  it("draws every PATON, fades the other records and frames the PATONs under the Console", async () => {
    mount("/console/patons");
    await waitFor(() => expect(markLabels()).toEqual(["Harbor buoy 1", "Harbor buoy 2"]));
    expect(marks()?.features.map((f) => f.properties?.icon)).toEqual(["paton-on_station", "paton-missing"]);
    await waitFor(() => expect(paintOf("moorings-pt", "circle-opacity")).toBe(0.3));
    expect(paintOf("moorings-label", "text-opacity")).toBe(0);

    await waitFor(() => expect(mapMock.last().fitted?.bounds).toEqual([[-70.19, 42.04], [-70.17, 42.06]]));
    // Half covers the top 50% of the chart.
    expect(mapMock.last().fitted?.options).toMatchObject({ padding: { top: 514 } });
  });

  it("follows the search and the View Tab, and draws an archived PATON that /map does not hold", async () => {
    const { user } = mount("/console/patons");
    await waitFor(() => expect(markLabels()).toHaveLength(2));
    await user.type(screen.getByRole("searchbox", { name: "Search PATONs" }), "buoy 2");
    await waitFor(() => expect(markLabels()).toEqual(["Harbor buoy 2"]));
    await user.clear(screen.getByRole("searchbox", { name: "Search PATONs" }));
    await user.click(screen.getByRole("tab", { name: /^Archived/ }));
    await waitFor(() => expect(markLabels()).toEqual(["Old buoy"]));
  });

  it("keeps the PATONs on the chart in each position and lists them in Visor", async () => {
    mount("/console/patons");
    await waitFor(() => expect(markLabels()).toHaveLength(2));
    goTo("Visor");
    expect(await screen.findByRole("list", { name: "PATONs in view" })).toBeInTheDocument();
    expect(markLabels()).toHaveLength(2);
    goTo("Retracted");
    expect(screen.queryByRole("heading", { name: "Private aids to navigation" })).toBeNull();
    expect(markLabels()).toHaveLength(2);
  });

  it.each(["Left side", "Right side"])("keeps the controls of the page in %s, and they work there", async (name) => {
    const { user, container } = mount("/console/patons");
    await waitFor(() => expect(markLabels()).toHaveLength(2));
    goTo(name);
    expect(screen.queryByRole("region", { name: "In view on the chart" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Private aids to navigation" })).toBeVisible();
    expect(screen.getByRole("group", { name: "Display mode" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Add PATON" })).toBeVisible();
    expect(screen.getByRole("group", { name: "Row density" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Columns" })).toBeVisible();

    // A View Tab and the search change the list and the chart, and the Console stays there.
    await user.type(screen.getByRole("searchbox", { name: "Search PATONs" }), "buoy 2");
    await waitFor(() => expect(markLabels()).toEqual(["Harbor buoy 2"]));
    await user.clear(screen.getByRole("searchbox", { name: "Search PATONs" }));
    await user.click(screen.getByRole("tab", { name: /^Archived/ }));
    await waitFor(() => expect(markLabels()).toEqual(["Old buoy"]));
    expect(container.querySelector("[data-console-shell]")).toHaveAttribute(
      "data-console-position",
      name === "Left side" ? "left" : "right",
    );
  });

  it("opens the record that was clicked on the chart, and shows only that record", async () => {
    mount("/console/patons");
    await waitFor(() => expect(markLabels()).toHaveLength(2));
    goTo("Left side");
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "console-records-icon" }, properties: { id: "p-2" } }]) as never;
    act(() => map.fire("click", { point: { x: 900, y: 400 }, lngLat: { lng: -70.17, lat: 42.06 } }));
    expect(await screen.findByRole("heading", { name: "PATON record" })).toBeInTheDocument();
    await waitFor(() => expect(markLabels()).toEqual(["Harbor buoy 2"]));
    // Nothing fades around one open record.
    expect(paintOf("moorings-pt", "circle-opacity")).toBe(1);

    // The way back shows the PATONs again, not the moorings.
    fireEvent.click(screen.getByRole("button", { name: "In view on the chart" }));
    expect(await screen.findByRole("heading", { name: "Private aids to navigation" })).toBeInTheDocument();
    await waitFor(() => expect(markLabels()).toHaveLength(2));
  });

  it("shows a PATON that a link opened, from the chart data", async () => {
    mount("/console/patons/p-1");
    await waitFor(() => expect(marks()?.features.map((f) => f.geometry)).toEqual([point(-70.19, 42.04)]));
  });

  it("shows the whole harbor for a page that has no located records", async () => {
    const { user } = mount("/console/activity");
    await screen.findByRole("heading", { name: "Logbook" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    expect(markLabels() ?? []).toEqual([]);
    await user.click(screen.getByRole("link", { name: "Show the PATONs" }));
    await waitFor(() => expect(markLabels()).toHaveLength(2));
  });

  it("shows a person at the mooring that they hold, and counts the people with no location", async () => {
    const person = (id: string, displayName: string, holds: unknown[]) => ({
      id,
      identityId: `i-${id}`,
      kind: "individual",
      displayName,
      email: `${id}@example.com`,
      emailVerified: true,
      phone: null,
      role: "resident",
      status: "active",
      hasAccount: true,
      vesselCount: 0,
      balanceCents: 0,
      hasBillingHistory: false,
      holds,
      customerSince: "2026-01-01T00:00:00Z",
      mailingAddress: null,
      residency: null,
      preferredContact: null,
      photoUpdatedAt: null,
      twoFactorKinds: [],
    });
    server.use(
      http.get("*/api/v1/admin/people/directory", () =>
        HttpResponse.json({
          items: [
            person("u-1", "Jane Doe", [
              { id: "h-1", kind: "permit", label: "M-001", permitTypeName: "Mooring", locationLabel: "E-101", mooringId: "m-1", href: "/console/permits/M-001" },
            ]),
            person("u-2", "Sam Carter", []),
          ],
          meta: { page: 1, pageSize: 25, total: 2, from: 1, to: 2, view: "all", sort: "name", dir: "asc", viewCounts: {} },
        }),
      ),
    );
    mount("/console/users");
    await waitFor(() => expect(markLabels()).toEqual(["Jane Doe"]));
    expect(marks()?.features[0].geometry).toEqual(point(-70.18, 42.05));
    goTo("Visor");
    const list = await screen.findByRole("list", { name: "People in view" });
    expect(within(list).getAllByRole("button")).toHaveLength(1);
    expect(screen.getByText("1 person in the list has no location on the chart.")).toBeInTheDocument();
  });
});

describe("the List and Map switch", () => {
  const meta = { page: 1, pageSize: 25, total: 40, from: 1, to: 25, view: "all", sort: "", dir: "asc", viewCounts: {} };

  it.each([
    ["/console/patons", "PATONs"],
    ["/console/vessels", "vessels"],
    ["/console/users", "people"],
    ["/console/permits?tab=permits", "permits"],
    ["/console/permits?tab=queue", "permits"],
    ["/console/waitlists", "waitlist entries"],
    ["/console/inventory-records/slips", "places"],
  ])("moves the Console of %s to Left side and back", async (route, many) => {
    const empty = () => HttpResponse.json({ items: [], filterOptions: { permitTypes: [], years: [] }, meta: { ...meta, total: 0, from: 0, to: 0 } });
    server.use(
      http.get("*/api/v1/admin/vessels/directory", empty),
      http.get("*/api/v1/admin/people/directory", empty),
      http.get("*/api/v1/admin/permits/directory", empty),
      http.get("*/api/v1/admin/waitlists/directory", empty),
    );
    const { user, container } = mount(route);
    const shell = () => container.querySelector("[data-console-shell]")?.getAttribute("data-console-position");
    await user.click(await screen.findByRole("button", { name: "Map" }));
    await waitFor(() => expect(shell()).toBe("left"));
    // The queue is not an index page, so it shows the compact list. Each other page keeps its controls.
    const compact = screen.queryByRole("searchbox", { name: `Filter ${many} in view` });
    if (route.endsWith("queue")) expect(compact).toBeInTheDocument();
    else expect(compact).toBeNull();
    await user.click(screen.getByRole("button", { name: "List" }));
    await waitFor(() => expect(shell()).toBe("half"));
  });

  it("says that the chart shows one page of a long list", async () => {
    server.use(http.get("*/api/v1/admin/vessels/directory", () => HttpResponse.json({ items: [], meta })));
    const { user } = mount("/console/vessels");
    await user.click(await screen.findByRole("button", { name: "Map" }));
    expect(await screen.findByText(/The chart shows one page of the list: 0 of 40 vessels/)).toBeInTheDocument();
  });
});

describe("the frame of the records", () => {
  const view = (zoom: number) => ({ zoom, bounds: [0, 0, 10, 10] as [number, number, number, number] });

  it("leaves the camera alone when the records show well in the part that the Console does not cover", () => {
    expect(showsWell([6, 1, 9, 4], view(14), "left", 1440)).toBe(true);
    expect(showsWell([1, 1, 9, 4], view(14), "left", 1440)).toBe(false);
    expect(showsWell([1, 1, 9, 4], view(14), "half", 1440)).toBe(true);
    expect(showsWell([1, 1, 9, 6], view(14), "half", 1440)).toBe(false);
    // The records are one small mark in the region.
    expect(showsWell([5, 1, 5.1, 1.1], view(9), "half", 1440)).toBe(false);
    expect(showsWell([5, 1, 5.1, 1.1], null, "half", 1440)).toBe(false);
  });

  it("leaves room for records beside a side panel on a phone", () => {
    const pad = framePadding("left", 390, 844) as { left: number; right: number };
    expect(pad.left + pad.right).toBeLessThan(390);
    expect(framePadding("right", 1440, 900)).toMatchObject({ left: 64, right: 640 });
  });
});
