import { describe, it, expect, vi, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";
import { act } from "@testing-library/react";

// MapLibre cannot run in jsdom (convention #17): the shared fake records what the map drew.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);
// The real activityBounds, observed: a test that proves the map did NOT move first waits until
// Region computed the frame from the answered memberships (a positive signal, not a fixed wait).
vi.mock("../lib/geoBounds", async (importOriginal) => {
  const real = await importOriginal<typeof import("../lib/geoBounds")>();
  return { ...real, activityBounds: vi.fn(real.activityBounds) };
});

import { Route, Routes } from "react-router";
import Region from "./Region";
import { AppLayout } from "../nav/AppLayout";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, defaultTenant, server } from "../test/server";
import { stubLocation } from "../test/stubLocation";
import type { MembershipList } from "../auth/AuthProvider";
import { activityBounds } from "../lib/geoBounds";
import { loadRegionTown, resetRegionCache } from "../map/useRegionTowns";
import { resetTownCache } from "../tenant/townCache";

// framedFrom waits until Region computed its frame from the towns and from memberships with
// these slugs, then lets React finish the effects of that render. It returns the frame.
async function framedFrom(slugs: string[]) {
  const spy = vi.mocked(activityBounds);
  const index = () => {
    for (let i = spy.mock.calls.length - 1; i >= 0; i--) {
      const [t, ms] = spy.mock.calls[i];
      if (t !== null && ms.map((m) => m.slug).join() === slugs.join()) return i;
    }
    return -1;
  };
  await waitFor(() => expect(index()).toBeGreaterThanOrEqual(0));
  await act(async () => {});
  return spy.mock.results[index()].value as ReturnType<typeof activityBounds>;
}

const towns = {
  type: "FeatureCollection",
  features: [
    { type: "Feature", id: "2500155500", geometry: { type: "Point", coordinates: [-70.2, 42.05] }, properties: { geoid: "2500155500", name: "Provincetown", state: "MA", censusKind: "town", center: [-70.1845, 42.0584], suggestedSlug: "provincetown-ma", slug: "provincetown", municipality: "Provincetown Harbor", color: "#0369a1" } },
    { type: "Feature", id: "2500170605", geometry: { type: "Point", coordinates: [-70.05, 41.99] }, properties: { geoid: "2500170605", name: "Truro", state: "MA", censusKind: "town", center: [-70.05, 41.99], suggestedSlug: "truro-ma", website: "https://www.truro-ma.gov" } },
  ],
};

// GET /auth/memberships: the towns of the person, each with hasActivity (a permit or an
// application there).
const list = (
  active: Record<string, boolean>,
  roles: Record<string, "admin" | "user"> = {},
  isPlatformAdmin = false,
): MembershipList => ({
  identity: { displayName: "Sam Boater", email: "sam@x.test" },
  isPlatformAdmin,
  municipalities: Object.entries(active).map(([slug, hasActivity], i) => ({
    tenantId: `0000000${i}-0000-0000-0000-000000000000`,
    slug,
    name: slug,
    role: roles[slug] ?? "user",
    hasActivity,
  })),
});
const memberships = (
  active: Record<string, boolean>,
  roles: Record<string, "admin" | "user"> = {},
  isPlatformAdmin = false,
) => http.get("*/api/v1/auth/memberships", () => HttpResponse.json(list(active, roles, isPlatformAdmin)));

beforeEach(() => {
  vi.mocked(activityBounds).mockClear();
  resetRegionCache();
  resetTownCache();
  mapMock.reset();
  localStorage.clear();
  server.use(memberships({}));
});

describe("Region (the map of the towns at the root)", () => {
  it("draws every town on a chart map that frames New England without extra overview panels", async () => {
    server.use(http.get("*/api/v1/towns", () => HttpResponse.json(towns)));
    renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Region />} />
        </Route>
      </Routes>,
      { apex: true },
    );
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    expect(screen.queryByRole("heading", { name: "Towns of New England" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "List of municipalities" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Chart legend" })).not.toBeInTheDocument();
    const bar = screen.getByRole("navigation", { name: "Main" });
    expect(within(bar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
    const map = mapMock.last();
    expect(map.options.center).toEqual([-70.9, 43.2]);
    expect(map.options.zoom).toBe(6);
    expect(map.getLayer("chart-background")).toBeTruthy();
    expect(map.getLayer("towns-dots")).toBeUndefined();
    expect(map.getLayer("towns-hover-glow")).toBeTruthy();
    expect(map.getLayer("towns-selected-glow")).toBeTruthy();
    expect(document.title).toMatch(/^Map/);
  });

  // Without a ContextShell, switchContext falls back to a document load. The move without a load
  // is proved in tenant/ContextShell.moves.test.tsx.
  it("opens TownSheet with live harbor counts on town click, and opens the town on Show the moorings", async () => {
    const { assign } = stubLocation();
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: {
            centerLng: -70.2,
            centerLat: 42.05,
            defaultZoom: 13,
            description: "Town moorings in outer harbor waters.",
            season: "May 1 – Oct 15",
            vhfChannel: "12",
          },
          waitlistCount: 7,
          harbors: {
            type: "FeatureCollection",
            features: [{ type: "Feature", properties: { name: "MacMillan Harbor" } }],
          },
          restrictedAreas: null,
          mooringFields: null,
          moorings: {
            type: "FeatureCollection",
            features: [
              { type: "Feature", geometry: { type: "Point", coordinates: [-70.2, 42.05] }, properties: { id: "m-1", status: "available" } },
              { type: "Feature", geometry: { type: "Point", coordinates: [-70.21, 42.05] }, properties: { id: "m-2", status: "assigned" } },
            ],
          },
        }),
      ),
      http.get("*/provincetown/api/v1/inventory/available", () => HttpResponse.json([])),
      http.get("*/provincetown/api/v1/tenant", () => HttpResponse.json(defaultTenant)),
      http.get("*/provincetown/api/v1/auth/me", () => new HttpResponse(null, { status: 401 })),
    );
    const { user } = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));

    const sheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    await waitFor(() => expect(within(sheet).getByText("2")).toBeInTheDocument());
    expect(within(sheet).getByText("1")).toBeInTheDocument();
    expect(within(sheet).getByText("7")).toBeInTheDocument();
    expect(within(sheet).getByText("Provincetown, MA")).toBeInTheDocument();
    expect(within(sheet).getByText("MacMillan Harbor · Season May 1 – Oct 15")).toBeInTheDocument();
    expect(within(sheet).getByText("Town moorings in outer harbor waters.")).toBeInTheDocument();
    expect(within(sheet).getByText("VHF Ch 12")).toBeInTheDocument();
    expect(JSON.stringify(map.filters.get("towns-selected-glow"))).toContain("2500155500");

    await user.click(within(sheet).getByRole("button", { name: "Show the moorings" }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown/"));
  });

  it("filters towns via floating bar search, opens TownSheet, and flies to the selected town", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/provincetown/api/v1/inventory/available", () => HttpResponse.json([])),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Region />} />
        </Route>
      </Routes>,
      { apex: true },
    );
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.type(search, "Prov");
    const option = within(bar).getByRole("option", { name: /Provincetown/i });
    await user.click(option);

    expect(await screen.findByRole("region", { name: "Provincetown Harbor" })).toBeInTheDocument();
    const map = mapMock.last();
    expect(map.eases.at(-1)).toMatchObject({ center: [-70.2, 42.05], zoom: 12 });

    await user.click(screen.getByRole("button", { name: "Close town sheet" }));
    expect(screen.queryByRole("region", { name: "Provincetown Harbor" })).not.toBeInTheDocument();
  });

  it("shows Manage <Authority> in TownSheet only to an Admin of that town or a Superuser", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/provincetown/api/v1/inventory/available", () => HttpResponse.json([])),
      memberships({ provincetown: false }, { provincetown: "admin" }),
    );
    const first = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    mapMock.last().queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => mapMock.last().fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    const adminSheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(await within(adminSheet).findByRole("link", { name: "Manage Provincetown Harbor" })).toHaveAttribute(
      "href",
      "/provincetown/console/permits?tab=queue",
    );
    first.unmount();
    mapMock.reset();

    // Superuser also sees Manage <Authority>.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, isPlatformAdmin: true, realm: "platform" })),
      memberships({}),
    );
    const second = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    mapMock.last().queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => mapMock.last().fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    const superSheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(await within(superSheet).findByRole("link", { name: "Manage Provincetown Harbor" })).toHaveAttribute(
      "href",
      "/provincetown/console/permits?tab=queue",
    );
    second.unmount();
    mapMock.reset();

    // Customer and Admin of another town do not see Manage <Authority>.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json(defaultMe)),
      memberships({ provincetown: true, gloucester: false }, { provincetown: "user", gloucester: "admin" }),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    mapMock.last().queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => mapMock.last().fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    const customerSheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    await framedFrom(["provincetown", "gloucester"]);
    expect(within(customerSheet).queryByRole("link", { name: /Manage / })).not.toBeInTheDocument();
  });

  it("says so inline when the towns cannot be loaded", async () => {
    server.use(http.get("*/api/v1/towns", () => new HttpResponse(null, { status: 500 })));
    renderWithProviders(<Region />, { apex: true });
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the towns.");
    expect(mapMock.last().getLayer("towns-fill")).toBeUndefined();
  });

  it("frames the towns where the person is active", async () => {
    server.use(http.get("*/api/v1/towns", () => HttpResponse.json(towns)), memberships({ provincetown: true, truro: false }));
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().fitted).not.toBeNull());
    const map = mapMock.last();
    // The map starts on New England, then frames the box of Provincetown only.
    expect(map.options.center).toEqual([-70.9, 43.2]);
    expect(map.fitted!.bounds).toEqual([[-70.2, 42.05], [-70.2, 42.05]]);
    expect(map.fitted!.options).toMatchObject({ maxZoom: 12 });
  });

  it("frames an admin's towns even when customer activity is false", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      memberships({ provincetown: false, truro: false }, { provincetown: "admin", truro: "user" }),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().fitted).not.toBeNull());
    expect(mapMock.last().fitted!.bounds).toEqual([[-70.2, 42.05], [-70.2, 42.05]]);
  });

  it("stays on New England with no activity", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      memberships({ provincetown: false, truro: false }),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    // Region read both answers and found no frame.
    expect(await framedFrom(["provincetown", "truro"])).toBeNull();
    const map = mapMock.last();
    expect(map.fitted).toBeNull();
    expect(map.getCenter()).toEqual({ lng: -70.9, lat: 43.2 });
    expect(map.getZoom()).toBe(6);
  });

  it("does not move a map the person already dragged", async () => {
    let release!: () => void;
    const gate = new Promise<void>((r) => {
      release = r;
    });
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/api/v1/auth/memberships", async () => {
        await gate;
        return HttpResponse.json(list({ provincetown: true }));
      }),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const map = mapMock.last();
    act(() => map.fire("dragstart", {}));
    release();
    // Region gave the map a frame (Provincetown), and the map did not use it.
    expect(await framedFrom(["provincetown"])).toEqual([-70.2, 42.05, -70.2, 42.05]);
    expect(map.fitted).toBeNull();
  });
  // Gloucester uses PierKeeper. Its harbor draws when the person zooms in on it.
  const withGlou = {
    ...towns,
    features: [
      ...towns.features,
      { type: "Feature", id: "2500926150", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { geoid: "2500926150", name: "Gloucester", state: "MA", slug: "glou", municipality: "Gloucester Harbor", color: "#b91c1c" } },
    ],
  };
  const glouHarbor = {
    settings: { centerLng: -70.66, centerLat: 42.61, defaultZoom: 13 },
    restrictedAreas: null,
    mooringFields: null,
    moorings: { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.66, 42.61] }, properties: { id: "m-7", label: "G-7", status: "available" } }] },
  };
  const zoomTo = (center: [number, number], zoom: number) => {
    const map = mapMock.last();
    act(() => {
      map.jumpTo({ center, zoom });
      map.fire("moveend", {});
    });
  };

  it("draws a town's harbor when the person zooms in", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(withGlou)),
      http.get("*/glou/api/v1/map", () => HttpResponse.json(glouHarbor)),
      http.get("*/glou/api/v1/inventory/available", () => HttpResponse.json([])),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(withGlou));
    zoomTo([-70.66, 42.61], 12);
    await waitFor(() => expect(mapMock.last().getLayer("t:glou:moorings-pt")).toBeTruthy());
    expect((mapMock.last().getSource("t:glou:moorings")?.data as GeoJSON.FeatureCollection).features[0].properties?.id).toBe("m-7");
  });

  it("still draws the other towns when one town's harbor fails to load", async () => {
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(withGlou)),
      http.get("*/glou/api/v1/map", () => new HttpResponse(null, { status: 500 })),
      http.get("*/glou/api/v1/inventory/available", () => HttpResponse.json([])),
      http.get("*/provincetown/api/v1/map", () => HttpResponse.json({ ...glouHarbor, moorings: { type: "FeatureCollection", features: [] } })),
      http.get("*/provincetown/api/v1/inventory/available", () => HttpResponse.json([])),
    );
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(withGlou));
    // Gloucester first (its read fails), then Provincetown.
    zoomTo([-70.66, 42.61], 12);
    zoomTo([-70.2, 42.05], 12);
    await waitFor(() => expect(mapMock.last().getLayer("t:provincetown:moorings-pt")).toBeTruthy());
    // Gloucester's read has answered, and the map has used the answer.
    await act(async () => {
      expect(await loadRegionTown(defaultMe.id, "glou")).toBeNull();
    });
    const map = mapMock.last();
    expect([...map.layers.keys()].some((id) => id.startsWith("t:glou:"))).toBe(false);
    // The towns layer and the page stay as they were: no message, the town still takes a click.
    expect(map.getLayer("towns-fill")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows TownSheet with Listed harbor and external website link for a town that does not use PierKeeper", async () => {
    server.use(http.get("*/api/v1/towns", () => HttpResponse.json(towns)));
    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const sheet = await screen.findByRole("region", { name: "Truro" });
    expect(within(sheet).getByText("Listed harbor")).toBeInTheDocument();
    expect(
      await within(sheet).findByText("This harbor is listed on the chart and does not run on PierKeeper yet."),
    ).toBeInTheDocument();
    const facts = within(sheet).getByLabelText("Public facts");
    expect(within(facts).getByText("Town of Truro, Massachusetts")).toBeInTheDocument();
    expect(within(facts).getByText("41.9900° N, 70.0500° W")).toBeInTheDocument();
    const website = within(sheet).getByRole("link", { name: "Visit town website" });
    expect(website).toHaveAttribute("href", "https://www.truro-ma.gov/");
    expect(website).toHaveAttribute("target", "_blank");
    expect(website).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.queryByRole("button", { name: "Show hidden towns" })).not.toBeInTheDocument();
    expect(within(sheet).queryByRole("button", { name: "Add this to Pierkeeper" })).not.toBeInTheDocument();
    expect(within(sheet).queryByRole("button", { name: "Hide from Pierkeeper" })).not.toBeInTheDocument();
  });

  it("lets a super user hide a town, toggle hidden towns on the map, and unhide it", async () => {
    const superMe = { ...defaultMe, isPlatformAdmin: true, realm: "platform" };
    const truroHidden = {
      ...towns.features[1],
      properties: { ...towns.features[1].properties, hidden: true },
    };
    let hiddenState = false;
    const hidePayloads: unknown[] = [];

    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
      http.get("*/api/v1/towns", () =>
        HttpResponse.json({
          type: "FeatureCollection",
          features: hiddenState ? [towns.features[0]] : towns.features,
        }),
      ),
      http.get("*/api/v1/admin/towns/geojson", () =>
        HttpResponse.json({
          type: "FeatureCollection",
          features: [towns.features[0], hiddenState ? truroHidden : towns.features[1]],
        }),
      ),
      http.put("*/api/v1/admin/towns/2500170605/hidden", async ({ request }) => {
        const body = (await request.json()) as { hidden: boolean };
        hidePayloads.push(body);
        hiddenState = body.hidden;
        return HttpResponse.json({
          geoid: "2500170605",
          name: "Truro",
          state: "MA",
          suggestedSlug: "truro-ma",
          hidden: hiddenState,
        });
      }),
    );

    const { user } = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const toggle = await screen.findByRole("button", { name: "Show hidden towns" });
    expect(toggle).toHaveAttribute("aria-pressed", "false");

    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const sheet = await screen.findByRole("region", { name: "Truro" });

    await user.click(within(sheet).getByRole("button", { name: "Hide from Pierkeeper" }));
    expect(hidePayloads).toEqual([{ hidden: true }]);
    await waitFor(() => expect(screen.queryByRole("region", { name: "Truro" })).not.toBeInTheDocument());
    await waitFor(() =>
      expect((map.getSource("towns")?.data as GeoJSON.FeatureCollection).features).toHaveLength(1),
    );

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    await waitFor(() =>
      expect((map.getSource("towns")?.data as GeoJSON.FeatureCollection).features).toHaveLength(2),
    );

    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: truroHidden.properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const hiddenSheet = await screen.findByRole("region", { name: "Truro" });
    expect(within(hiddenSheet).getByText("Hidden from Pierkeeper")).toBeInTheDocument();

    await user.click(within(hiddenSheet).getByRole("button", { name: "Show in Pierkeeper" }));
    expect(hidePayloads).toEqual([{ hidden: true }, { hidden: false }]);
    await waitFor(() => expect(within(hiddenSheet).getByText("Listed harbor")).toBeInTheDocument());
  });

  it("lets a super user activate an unlinked town from the map without a free slug input", async () => {
    const superMe = { ...defaultMe, isPlatformAdmin: true, realm: "platform" };
    const activatedBodies: unknown[] = [];

    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.post("*/api/v1/admin/authorities/activate", async ({ request }) => {
        const body = (await request.json()) as { townGeoid: string; primaryColor?: string };
        activatedBodies.push(body);
        return HttpResponse.json({
          id: "00000000-0000-0000-0000-000000000099",
          slug: "truro-ma",
          name: "Truro",
          primaryColor: body.primaryColor ?? "#0ea5e9",
          admins: [],
          createdAt: "2026-12-07T00:00:00Z",
        });
      }),
    );

    const { user } = renderWithProviders(<Region />, {
      apex: true,
      routes: [
        { path: "/", element: <Region /> },
        { path: "/console/authorities/:slug", element: <h1>Authority Detail</h1> },
      ],
    });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const sheet = await screen.findByRole("region", { name: "Truro" });

    await user.click(within(sheet).getByRole("button", { name: "Add this to Pierkeeper" }));
    const dialog = await screen.findByRole("dialog", { name: "Activate Truro, MA" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    expect(within(dialog).queryByLabelText(/Name/i)).toBeNull();
    expect(within(dialog).queryByLabelText(/Slug/i)).toBeNull();
    expect(within(dialog).getByText("Truro, MA")).toBeInTheDocument();
    expect(within(dialog).getByText(/\/truro-ma$/)).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Activate" }));

    expect(await screen.findByRole("heading", { name: "Authority Detail" })).toBeInTheDocument();
    expect(activatedBodies).toEqual([{ townGeoid: "2500170605", primaryColor: "#0ea5e9" }]);
  });

  it("closes AddTownDialog and shows the server message on 409 conflict", async () => {
    const superMe = { ...defaultMe, isPlatformAdmin: true, realm: "platform" };
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.post("*/api/v1/admin/authorities/activate", () =>
        HttpResponse.json({ message: "This town already has an active Authority.", field: "townGeoid" }, { status: 409 }),
      ),
    );

    const { user } = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const sheet = await screen.findByRole("region", { name: "Truro" });

    await user.click(within(sheet).getByRole("button", { name: "Add this to Pierkeeper" }));
    const dialog = await screen.findByRole("dialog", { name: "Activate Truro, MA" });
    await user.click(within(dialog).getByRole("button", { name: "Activate" }));

    expect(await screen.findByText("This town already has an active Authority.")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Activate Truro, MA" })).not.toBeInTheDocument());
  });

  it("shows Your towns and Active on PierKeeper in empty chart search for a customer and opens TownSheet on pick", async () => {
    const regionTowns = {
      type: "FeatureCollection",
      features: [
        ...towns.features,
        {
          type: "Feature",
          id: "2500926150",
          geometry: { type: "Point", coordinates: [-70.66, 42.61] },
          properties: { geoid: "2500926150", name: "Gloucester", state: "MA", slug: "gloucester", municipality: "Gloucester Harbor", color: "#b91c1c" },
        },
        {
          type: "Feature",
          id: "2301309830",
          geometry: { type: "Point", coordinates: [-69.06, 44.21] },
          properties: { geoid: "2301309830", name: "Camden", state: "ME", slug: "camden", municipality: "Camden Harbor", color: "#0369a1" },
        },
      ],
    };
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(regionTowns)),
      http.get("*/gloucester/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.66, centerLat: 42.61, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/gloucester/api/v1/inventory/available", () => HttpResponse.json([])),
      memberships({ provincetown: true, gloucester: false }),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Region />} />
        </Route>
      </Routes>,
      { apex: true },
    );
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(regionTowns));
    await framedFrom(["provincetown", "gloucester"]);

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.click(search);

    const yourGroup = within(bar).getByRole("group", { name: "Your towns" });
    const yourOptions = within(yourGroup).getAllByRole("option");
    expect(yourOptions).toHaveLength(1);
    expect(yourOptions[0]).toHaveTextContent("Provincetown");
    expect(yourOptions[0]).not.toHaveTextContent("Admin");

    const activeGroup = within(bar).getByRole("group", { name: "Active on PierKeeper" });
    const activeOptions = within(activeGroup).getAllByRole("option");
    expect(activeOptions).toHaveLength(2);
    expect(activeOptions[0]).toHaveTextContent("Camden");
    expect(activeOptions[1]).toHaveTextContent("Gloucester");
    expect(within(activeGroup).queryByRole("option", { name: /Provincetown/i })).not.toBeInTheDocument();

    await user.click(activeOptions[1]);
    expect(await screen.findByRole("region", { name: "Gloucester Harbor" })).toBeInTheDocument();
    expect(mapMock.last().eases.at(-1)).toMatchObject({ center: [-70.66, 42.61], zoom: 12 });
  });

  it("labels Admin towns in empty chart search for a multi-Authority admin and opens TownSheet with Manage link", async () => {
    const regionTowns = {
      type: "FeatureCollection",
      features: [
        ...towns.features,
        {
          type: "Feature",
          id: "2500926150",
          geometry: { type: "Point", coordinates: [-70.66, 42.61] },
          properties: { geoid: "2500926150", name: "Gloucester", state: "MA", slug: "gloucester", municipality: "Gloucester Harbor", color: "#b91c1c" },
        },
        {
          type: "Feature",
          id: "2301309830",
          geometry: { type: "Point", coordinates: [-69.06, 44.21] },
          properties: { geoid: "2301309830", name: "Camden", state: "ME", slug: "camden", municipality: "Camden Harbor", color: "#0369a1" },
        },
      ],
    };
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(regionTowns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/provincetown/api/v1/inventory/available", () => HttpResponse.json([])),
      memberships({ provincetown: false, gloucester: true }, { provincetown: "admin", gloucester: "user" }),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Region />} />
        </Route>
      </Routes>,
      { apex: true },
    );
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(regionTowns));
    await framedFrom(["provincetown", "gloucester"]);

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.click(search);

    const yourGroup = within(bar).getByRole("group", { name: "Your towns" });
    const yourOptions = within(yourGroup).getAllByRole("option");
    expect(yourOptions).toHaveLength(2);
    expect(yourOptions[0]).toHaveTextContent("Gloucester");
    expect(yourOptions[0]).not.toHaveTextContent("Admin");
    expect(yourOptions[1]).toHaveTextContent("Provincetown");
    expect(yourOptions[1]).toHaveTextContent("Admin");

    const activeGroup = within(bar).getByRole("group", { name: "Active on PierKeeper" });
    expect(within(activeGroup).getAllByRole("option").map((el) => el.textContent)).toEqual([
      expect.stringContaining("Camden"),
    ]);

    await user.click(yourOptions[1]);
    const sheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(await within(sheet).findByRole("link", { name: "Manage Provincetown Harbor" })).toHaveAttribute(
      "href",
      "/provincetown/console/permits?tab=queue",
    );
    expect(mapMock.last().eases.at(-1)).toMatchObject({ center: [-70.2, 42.05], zoom: 12 });
  });

  it("navigates to the authority and mooring when selecting a mooring from chart search", async () => {
    const { assign } = stubLocation();
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/api/v1/chart/search", () =>
        HttpResponse.json({
          harbors: [],
          moorings: [
            {
              id: "m-101",
              label: "M-101",
              status: "available",
              tenantSlug: "provincetown",
              tenantName: "Provincetown Harbor",
              state: "MA",
              lng: -70.181,
              lat: 42.049,
            },
          ],
        }),
      ),
      http.get("*/provincetown/api/v1/tenant", () => HttpResponse.json(defaultTenant)),
      http.get("*/provincetown/api/v1/auth/me", () => HttpResponse.json(defaultMe)),
      memberships({ provincetown: true }),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Region />} />
        </Route>
      </Routes>,
      { apex: true },
    );
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.type(search, "M-101");
    await user.click(await within(bar).findByRole("option", { name: /M-101/i }));

    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown/?mooring=m-101&lng=-70.181&lat=42.049"));
  });

  it("lets a super user set a listed town website from TownSheet and refreshes towns", async () => {
    const superMe = { ...defaultMe, isPlatformAdmin: true, realm: "platform" };
    let currentWebsite: string | undefined;
    const truroNoSite = {
      type: "Feature",
      id: "2500170605",
      geometry: { type: "Point", coordinates: [-70.05, 41.99] },
      properties: { geoid: "2500170605", name: "Truro", state: "MA", censusKind: "town", suggestedSlug: "truro-ma" },
    };
    const putPayloads: unknown[] = [];

    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
      http.get("*/api/v1/towns", () =>
        HttpResponse.json({
          type: "FeatureCollection",
          features: [
            towns.features[0],
            currentWebsite
              ? { ...truroNoSite, properties: { ...truroNoSite.properties, website: currentWebsite } }
              : truroNoSite,
          ],
        }),
      ),
      http.put("*/api/v1/admin/towns/2500170605/website", async ({ request }) => {
        const body = (await request.json()) as { website: string };
        putPayloads.push(body);
        currentWebsite = body.website || undefined;
        return HttpResponse.json({
          geoid: "2500170605",
          name: "Truro",
          state: "MA",
          suggestedSlug: "truro-ma",
          website: currentWebsite,
          hidden: false,
        });
      }),
    );

    const { user } = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toBeTruthy());

    const map = mapMock.last();
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: truroNoSite.properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));

    const sheet = await screen.findByRole("region", { name: "Truro" });
    expect(within(sheet).queryByRole("link", { name: "Visit town website" })).not.toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const input = within(sheet).getByLabelText("Town website") as HTMLInputElement;
    await user.type(input, "https://www.truro-ma.gov");
    await user.tab();

    await waitFor(() => expect(putPayloads).toEqual([{ website: "https://www.truro-ma.gov" }]));
    expect(await within(sheet).findByText("Saved ✓")).toBeInTheDocument();
    const websiteLink = await within(sheet).findByRole("link", { name: "Visit town website" });
    expect(websiteLink).toHaveAttribute("href", "https://www.truro-ma.gov/");
  });

  it("loads approved public facts for a non-customer town, does not fetch /facts for a customer town, and retries on failure", async () => {
    let customerFactsCalls = 0;
    let failTruro = true;
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/api/v1/towns/2500155500/facts", () => {
        customerFactsCalls += 1;
        return HttpResponse.json({
          isCustomer: true,
          checkedAt: null,
          moorings: [],
          slips: [],
          transient: [],
          launchRamp: [],
          office: [],
          links: [],
        });
      }),
      http.get("*/api/v1/towns/2500170605/facts", () => {
        if (failTruro) {
          return HttpResponse.json({ message: "Temporary outage" }, { status: 500 });
        }
        return HttpResponse.json({
          isCustomer: false,
          checkedAt: "2026-11-18T12:00:00Z",
          moorings: [
            {
              id: "f-m1",
              fieldKey: "moorings.seasonal_fee",
              label: "Seasonal mooring fee",
              valueType: "rate",
              value: { amount_cents: 800, period: "season", basis: "per_foot" },
              summary: "Seasonal mooring from $8/ft",
            },
            {
              id: "f-m2",
              fieldKey: "moorings.application_link",
              label: "Mooring application link",
              valueType: "link",
              value: "https://www.truro-ma.gov/mooring-app",
            },
          ],
          slips: [],
          transient: [],
          launchRamp: [],
          office: [
            {
              id: "f-o1",
              fieldKey: "office.official_website",
              label: "Official website",
              valueType: "link",
              value: "https://www.truro-ma.gov",
            },
          ],
          links: [],
        });
      }),
    );

    const { user } = renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const map = mapMock.last();

    // 1. Click customer town Provincetown -> NO /facts request.
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(customerFactsCalls).toBe(0);

    // 2. Click non-customer town Truro -> fails first, shows Try again, then retries cleanly.
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const truroSheet = await screen.findByRole("region", { name: "Truro" });
    expect(await within(truroSheet).findByRole("alert")).toHaveTextContent("Temporary outage");

    failTruro = false;
    await user.click(within(truroSheet).getByRole("button", { name: "Try again" }));
    expect(await within(truroSheet).findByText("Seasonal mooring from $8/ft")).toHaveClass("tideline-tabular");
    expect(within(truroSheet).getByText(/From the town's website, checked/)).toHaveTextContent(
      "From the town's website, checked Nov 18, 2026",
    );
    expect(within(truroSheet).getByRole("link", { name: "Mooring application" })).toHaveAttribute(
      "href",
      "https://www.truro-ma.gov/mooring-app",
    );
    expect(within(truroSheet).queryByRole("link", { name: "Visit town website" })).not.toBeInTheDocument();
  });

  it("ignores stale /facts responses when switching quickly between non-customer towns", async () => {
    const twoListedTowns = {
      type: "FeatureCollection",
      features: [
        towns.features[1],
        {
          type: "Feature",
          id: "2500174385",
          geometry: { type: "Point", coordinates: [-70.03, 41.93] },
          properties: { geoid: "2500174385", name: "Wellfleet", state: "MA", censusKind: "town", center: [-70.03, 41.93] },
        },
      ],
    };

    let resolveTruro!: (res: Response) => void;
    let truroSignalAborted = false;
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(twoListedTowns)),
      http.get("*/api/v1/towns/2500170605/facts", ({ request }) => {
        request.signal.addEventListener("abort", () => {
          truroSignalAborted = true;
        });
        return new Promise<Response>((resolve) => {
          resolveTruro = resolve;
        });
      }),
      http.get("*/api/v1/towns/2500174385/facts", () =>
        HttpResponse.json({
          isCustomer: false,
          checkedAt: "2026-11-22T12:00:00Z",
          moorings: [
            {
              id: "f-wf",
              fieldKey: "moorings.application_link",
              label: "Mooring application link",
              valueType: "link",
              value: "https://www.wellfleet-ma.gov/apply",
            },
          ],
          slips: [],
          transient: [],
          launchRamp: [],
          office: [],
          links: [],
        }),
      ),
    );

    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(twoListedTowns));
    const map = mapMock.last();

    // Click Truro (slow response), then immediately click Wellfleet.
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: twoListedTowns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    await screen.findByRole("region", { name: "Truro" });

    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: twoListedTowns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.03, lat: 41.93 } }));
    const wfSheet = await screen.findByRole("region", { name: "Wellfleet" });

    await waitFor(() => expect(truroSignalAborted).toBe(true));
    expect(await within(wfSheet).findByRole("link", { name: "Mooring application" })).toHaveAttribute(
      "href",
      "https://www.wellfleet-ma.gov/apply",
    );

    // Even if Truro's slow promise resolves late, Wellfleet's sheet must never display Truro's data.
    await act(async () => {
      resolveTruro(
        HttpResponse.json({
          isCustomer: false,
          checkedAt: "2026-11-01T12:00:00Z",
          moorings: [
            {
              id: "f-truro-stale",
              fieldKey: "moorings.application_link",
              label: "Mooring application link",
              valueType: "link",
              value: "https://www.truro-ma.gov/stale-apply",
            },
          ],
          slips: [],
          transient: [],
          launchRamp: [],
          office: [],
          links: [],
        }),
      );
    });
    expect(within(wfSheet).getByRole("link", { name: "Mooring application" })).toHaveAttribute(
      "href",
      "https://www.wellfleet-ma.gov/apply",
    );
  });

  it("passes logoUrl from GET /towns into TownSheet and ignores unapproved logos", async () => {
    const townsWithLogos = {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          id: "2500155500",
          geometry: { type: "Point", coordinates: [-70.2, 42.05] },
          properties: {
            geoid: "2500155500",
            name: "Provincetown",
            state: "MA",
            censusKind: "town",
            center: [-70.1845, 42.0584],
            suggestedSlug: "provincetown-ma",
            slug: "provincetown",
            municipality: "Provincetown Harbor",
            color: "#0369a1",
            logoUrl: "/api/v1/towns/2500155500/logo?v=abc123def456",
          },
        },
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: {
            geoid: "2500170605",
            name: "Truro",
            state: "MA",
            censusKind: "town",
            center: [-70.05, 41.99],
            suggestedSlug: "truro-ma",
          },
        },
      ],
    };
    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(townsWithLogos)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          harbors: { type: "FeatureCollection", features: [] },
          moorings: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
          waitlistCount: 0,
        }),
      ),
    );

    renderWithProviders(<Region />, { apex: true });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(townsWithLogos));
    const map = mapMock.last();

    map.queryRenderedFeatures = (() => [
      { layer: { id: "towns-fill" }, properties: townsWithLogos.features[0].properties },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));

    const ptSheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(within(ptSheet).getByRole("img", { name: "Provincetown Harbor logo" })).toHaveAttribute(
      "src",
      "/api/v1/towns/2500155500/logo?v=abc123def456",
    );

    map.queryRenderedFeatures = (() => [
      { layer: { id: "towns-fill" }, properties: townsWithLogos.features[1].properties },
    ]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));

    const trSheet = await screen.findByRole("region", { name: "Truro" });
    expect(within(trSheet).queryByRole("img")).not.toBeInTheDocument();
  });

  it("fits clicked polygon Authorities with responsive TownSheet padding, falls back for points, and honors reduced motion", async () => {
    const polygonTowns = {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          id: "2500155500",
          geometry: {
            type: "Polygon",
            coordinates: [[[-70.22, 42.02], [-70.14, 42.02], [-70.14, 42.08], [-70.22, 42.08], [-70.22, 42.02]]],
          },
          properties: {
            geoid: "2500155500",
            name: "Provincetown",
            state: "MA",
            censusKind: "town",
            slug: "provincetown",
            municipality: "Provincetown Harbor",
            color: "#0369a1",
          },
        },
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: {
            geoid: "2500170605",
            name: "Truro",
            state: "MA",
            censusKind: "town",
          },
        },
      ],
    };

    server.use(
      http.get("*/api/v1/towns", () => HttpResponse.json(polygonTowns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          harbors: { type: "FeatureCollection", features: [] },
          moorings: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
          waitlistCount: 0,
        }),
      ),
    );

    const origWidth = window.innerWidth;
    const origHeight = window.innerHeight;
    const origMatchMedia = window.matchMedia;
    let reduceMotion = false;
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: (q: string) => ({
        matches: reduceMotion && q.includes("reduce"),
        media: q,
        addEventListener() {},
        removeEventListener() {},
      }),
    });

    try {
      Object.defineProperty(window, "innerWidth", { value: 1440, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: 900, configurable: true, writable: true });

      const { user } = renderWithProviders(<Region />, { apex: true });
      await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(polygonTowns));
      const map = mapMock.last();

      // Desktop 1440px click on polygon Authority fits bounds with left TownSheet padding.
      map.queryRenderedFeatures = (() => [
        { layer: { id: "towns-fill" }, properties: polygonTowns.features[0].properties },
      ]) as never;
      act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.18, lat: 42.05 } }));
      expect(await screen.findByRole("region", { name: "Provincetown Harbor" })).toBeInTheDocument();
      expect(map.fitted).toEqual({
        bounds: [[-70.22, 42.02], [-70.14, 42.08]],
        options: {
          padding: { top: 96, right: 48, bottom: 48, left: 420 },
          maxZoom: 12,
          duration: 800,
        },
      });

      // A click inside the selected town must preserve a closer view of the harbor.
      const closeUp = { lng: -70.19, lat: 42.04 };
      map.jumpTo({ center: [closeUp.lng, closeUp.lat], zoom: 16 });
      act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: closeUp }));
      expect(map.getCenter()).toEqual(closeUp);
      expect(map.getZoom()).toBe(16);
      await user.click(screen.getByRole("button", { name: "Close town sheet" }));

      // Mobile 390px click with reduced motion fits bounds with bottom TownSheet padding and duration 0.
      Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: 844, configurable: true, writable: true });
      reduceMotion = true;
      act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.18, lat: 42.05 } }));
      expect(map.fitted).toEqual({
        bounds: [[-70.22, 42.02], [-70.14, 42.08]],
        options: {
          padding: { top: 88, right: 24, bottom: 514, left: 24 },
          maxZoom: 12,
          duration: 0,
        },
      });

      // Point-only Authority falls back to easeTo at zoom 12.
      reduceMotion = false;
      const fitCallsBeforePoint = vi.spyOn(map, "fitBounds");
      map.queryRenderedFeatures = (() => [
        { layer: { id: "towns-fill" }, properties: polygonTowns.features[1].properties },
      ]) as never;
      act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
      expect(await screen.findByRole("region", { name: "Truro" })).toBeInTheDocument();
      expect(fitCallsBeforePoint).not.toHaveBeenCalled();
      expect(map.eases.at(-1)).toEqual({
        center: [-70.05, 41.99],
        zoom: 12,
        duration: 800,
      });
    } finally {
      Object.defineProperty(window, "innerWidth", { value: origWidth, configurable: true, writable: true });
      Object.defineProperty(window, "innerHeight", { value: origHeight, configurable: true, writable: true });
      Object.defineProperty(window, "matchMedia", {
        configurable: true,
        writable: true,
        value: origMatchMedia,
      });
    }
  });
});
