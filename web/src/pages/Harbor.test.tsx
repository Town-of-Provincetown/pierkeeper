import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import Harbor from "./Harbor";
import { AppLayout } from "../nav/AppLayout";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, server, loggedOutMeHandler } from "../test/server";
import { stubLocation } from "../test/stubLocation";
import { FOCUS_ZOOM } from "../map/startView";

// The tests of ?mooring= mount the real HarborMap on the fake MapLibre (convention #17).
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);
import { mapMock } from "../test/maplibreMock";

// The side box renders independently of the map; /map is failed so HarborMap (a MapLibre map
// jsdom can't render) never mounts, and we assert on the box.
const kayak = {
  id: "t1",
  name: "Kayak rack",
  slug: "kayak-rack",
  priceCents: 5000,
  billingPeriod: "seasonal",
  spatialMode: "none",
  waitlistMode: "none",
  capacityMode: "unlimited",
  soldOut: false,
  state: "open",
  requiresVessel: false,
  pricingMode: "flat",
  fields: [],
  inventory: null,
};

beforeEach(() => {
  mapMock.reset();
  server.use(
    http.get("*/api/v1/map", () => new HttpResponse(null, { status: 500 })),
    http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([kayak])),
    http.get("*/api/v1/vessel-types", () => HttpResponse.json([])),
    http.get("*/api/v1/me/profile", () => HttpResponse.json({ fields: [], values: {} })),
    http.get("*/api/v1/profile-fields", () => HttpResponse.json({ fields: [], builtInFields: [] })),
    http.get("*/api/v1/apply/permit-types/:id/quote", () => HttpResponse.json({ feeCents: 5000 })),
  );
});

describe("Harbor map page", () => {
  it("holds the apply quick form in its side box (the navigation lives in the top bar)", async () => {
    const { user } = renderWithProviders(<Harbor />);
    await user.click(await screen.findByRole("radio", { name: /Kayak rack/ }));
    expect(screen.getByRole("button", { name: "Submit application" })).toBeEnabled();
    expect(await screen.findByText("$50.00")).toBeInTheDocument();
    // No admin or account links in the box.
    expect(screen.queryByRole("link", { name: "Users" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "My vessels" })).not.toBeInTheDocument();
  });

  it("keeps the side box below the floating bar and clear of the map control column on a phone", async () => {
    renderWithProviders(<Harbor />);
    const box = (await screen.findByRole("radio", { name: /Kayak rack/ })).closest(".absolute")!;
    // calc(100vw - 2rem) reached the zoom, base map and layers buttons on a 390 px screen, and
    // none of them could be tapped.
    expect(box.className).toContain("max-w-[calc(100vw-4.5rem)]");
    expect(box.className).toContain("top-20");
  });

  it("shows Manage <Authority> on the harbor card for town Admins and Superusers and hides it from Customers and Visitors", async () => {
    // Town Admin sees Manage Provincetown Harbor.
    const first = renderWithProviders(<Harbor />);
    const adminLink = await screen.findByRole("link", { name: "Manage Provincetown Harbor" });
    expect(adminLink).toHaveAttribute("href", "/console/permits?tab=queue");
    first.unmount();

    // Superuser sees Manage Provincetown Harbor.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "", isPlatformAdmin: true })),
    );
    const second = renderWithProviders(<Harbor />);
    expect(await screen.findByRole("link", { name: "Manage Provincetown Harbor" })).toHaveAttribute(
      "href",
      "/console/permits?tab=queue",
    );
    second.unmount();

    // Customer does not see Manage Provincetown Harbor.
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })));
    const third = renderWithProviders(<Harbor />);
    await screen.findByRole("radio", { name: /Kayak rack/ });
    expect(screen.queryByRole("link", { name: /Manage / })).not.toBeInTheDocument();
    third.unmount();

    // Visitor does not see Manage Provincetown Harbor.
    server.use(loggedOutMeHandler);
    renderWithProviders(<Harbor />);
    await screen.findByRole("radio", { name: /Kayak rack/ });
    expect(screen.queryByRole("link", { name: /Manage / })).not.toBeInTheDocument();
  });

  it("opens TownSheet and flies the map when selecting a town from the floating top bar search", async () => {
    const towns = {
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
            slug: "provincetown",
            municipality: "Provincetown Harbor",
            color: "#0369a1",
          },
        },
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: { geoid: "2500170605", name: "Truro", state: "MA", website: "https://www.truro-ma.gov" },
        },
      ],
    };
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
      http.get("*/api/v1/auth/memberships", () =>
        HttpResponse.json({
          identity: { displayName: "Test Admin", email: "admin@provincetown.example" },
          isPlatformAdmin: false,
          municipalities: [{ tenantId: "t-1", slug: "provincetown", name: "Provincetown Harbor", role: "admin", hasActivity: false }],
        }),
      ),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Harbor />} />
        </Route>
      </Routes>,
    );
    await screen.findByRole("radio", { name: /Kayak rack/ });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" });
    await user.type(search, "Prov");
    await user.click(within(bar).getByRole("option", { name: /Provincetown/i }));

    const sheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(within(sheet).getByRole("link", { name: "Manage Provincetown Harbor" })).toHaveAttribute(
      "href",
      "/provincetown/console/permits?tab=queue",
    );
    expect(screen.queryByRole("radio", { name: /Kayak rack/ })).not.toBeInTheDocument();
    expect(mapMock.last().eases.at(-1)).toMatchObject({ center: [-70.2, 42.05], zoom: 12 });

    await user.click(within(sheet).getByRole("button", { name: "Show the moorings" }));
    expect(screen.queryByRole("region", { name: "Provincetown Harbor" })).not.toBeInTheDocument();
    expect(screen.getByRole("radio", { name: /Kayak rack/ })).toBeInTheDocument();
  });

  it("supports superuser curation in TownSheet from the floating bar search on a harbor page", async () => {
    const towns = {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: { geoid: "2500170605", name: "Truro", state: "MA" },
        },
      ],
    };
    let hiddenPutBody: unknown = null;
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          id: "00000000-0000-0000-0000-000000000001",
          email: "super@pierkeeper.com",
          role: "",
          realm: "tenant",
          displayName: "Super",
          emailVerified: true,
          isPlatformAdmin: true,
        }),
      ),
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.put("*/api/v1/admin/towns/2500170605/hidden", async ({ request }) => {
        hiddenPutBody = await request.json();
        return HttpResponse.json({ geoid: "2500170605", name: "Truro", state: "MA", suggestedSlug: "truro-ma", hidden: true });
      }),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Harbor />} />
        </Route>
      </Routes>,
    );
    await screen.findByRole("radio", { name: /Kayak rack/ });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    await user.type(within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" }), "Truro");
    await user.click(within(bar).getByRole("option", { name: /Truro/i }));

    const sheet = await screen.findByRole("region", { name: "Truro" });
    await user.click(within(sheet).getByRole("button", { name: "Hide from Pierkeeper" }));
    expect(hiddenPutBody).toEqual({ hidden: true });
    await waitFor(() => expect(screen.queryByRole("region", { name: "Truro" })).not.toBeInTheDocument());
  });

  it("lists the products sold online beside the permits in the side box", async () => {
    server.use(http.get("*/api/v1/shop/products", () => HttpResponse.json([{ id: "p-ice", name: "Ice", unit: "bag", priceCents: 500, buyers: "anyone" }])));
    const { user } = renderWithProviders(<Harbor />);
    const row = await screen.findByRole("radiogroup", { name: "Products" });
    await user.click(screen.getByRole("radio", { name: "Ice · $5.00 / bag" }));
    expect(screen.getByLabelText("Total")).toHaveTextContent("$5.00");
    expect(screen.getByRole("button", { name: "Pay $5.00" })).toBeInTheDocument();
    expect(row).toBeInTheDocument();
  });

  it("renders the public status legend with all mooring statuses including expired, removed, and derelict", async () => {
    renderWithProviders(<Harbor />);
    expect(await screen.findByText("Expired – reserved")).toBeInTheDocument();
    expect(screen.getByText("Available")).toBeInTheDocument();
    expect(screen.getByText("Expired")).toBeInTheDocument();
    expect(screen.getByText("Removed")).toBeInTheDocument();
    expect(screen.getByText("Derelict")).toBeInTheDocument();
    expect(screen.getByText("Restricted area")).toBeInTheDocument();
  });

  it("asks a visitor to sign in", async () => {
    server.use(loggedOutMeHandler);
    renderWithProviders(<Harbor />);
    expect(await screen.findByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login");
  });

  it("opens empty search for a visitor on a harbor page without fetching memberships", async () => {
    let membershipsCalls = 0;
    const towns = {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          id: "2500155500",
          geometry: { type: "Point", coordinates: [-70.2, 42.05] },
          properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", municipality: "Provincetown Harbor" },
        },
        {
          type: "Feature",
          id: "2301309830",
          geometry: { type: "Point", coordinates: [-69.06, 44.21] },
          properties: { geoid: "2301309830", name: "Camden", state: "ME", slug: "camden", municipality: "Camden Harbor" },
        },
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: { geoid: "2500170605", name: "Truro", state: "MA" },
        },
      ],
    };
    server.use(
      loggedOutMeHandler,
      http.get("*/api/v1/towns", () => HttpResponse.json(towns)),
      http.get("*/api/v1/auth/memberships", () => {
        membershipsCalls += 1;
        return HttpResponse.json({ identity: { displayName: "", email: "" }, isPlatformAdmin: false, municipalities: [] });
      }),
      http.get("*/provincetown/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
      http.get("*/camden/api/v1/map", () =>
        HttpResponse.json({
          settings: { centerLng: -69.06, centerLat: 44.21, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Harbor />} />
        </Route>
      </Routes>,
    );
    await screen.findByRole("radio", { name: /Kayak rack/ });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    await user.click(within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" }));
    expect(within(bar).queryByRole("group", { name: "Your towns" })).not.toBeInTheDocument();
    const activeGroup = within(bar).getByRole("group", { name: "Active on PierKeeper" });
    expect(within(activeGroup).getAllByRole("option").map((el) => el.textContent)).toEqual([
      expect.stringContaining("Camden"),
      expect.stringContaining("Provincetown"),
    ]);
    expect(within(bar).queryByRole("option", { name: /Truro/i })).not.toBeInTheDocument();
    expect(membershipsCalls).toBe(0);

    await user.click(within(activeGroup).getByRole("option", { name: /Camden/i }));
    expect(await screen.findByRole("region", { name: "Camden Harbor" })).toBeInTheDocument();
    expect(mapMock.last().eases.at(-1)).toMatchObject({ center: [-69.06, 44.21], zoom: 12 });
    expect(membershipsCalls).toBe(0);
  });

  it("shows Your towns and Active on PierKeeper on a harbor page and clears Your towns on sign-out", async () => {
    const towns = {
      type: "FeatureCollection",
      features: [
        {
          type: "Feature",
          id: "2500155500",
          geometry: { type: "Point", coordinates: [-70.2, 42.05] },
          properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", municipality: "Provincetown Harbor" },
        },
        {
          type: "Feature",
          id: "2500926150",
          geometry: { type: "Point", coordinates: [-70.66, 42.61] },
          properties: { geoid: "2500926150", name: "Gloucester", state: "MA", slug: "gloucester", municipality: "Gloucester Harbor" },
        },
        {
          type: "Feature",
          id: "2301309830",
          geometry: { type: "Point", coordinates: [-69.06, 44.21] },
          properties: { geoid: "2301309830", name: "Camden", state: "ME", slug: "camden", municipality: "Camden Harbor" },
        },
      ],
    };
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
      http.get("*/api/v1/auth/memberships", () =>
        HttpResponse.json({
          identity: { displayName: "Test Admin", email: "admin@provincetown.example" },
          isPlatformAdmin: false,
          municipalities: [
            { tenantId: "t-1", slug: "provincetown", name: "Provincetown Harbor", role: "admin", hasActivity: false },
            { tenantId: "t-2", slug: "gloucester", name: "Gloucester Harbor", role: "user", hasActivity: true },
          ],
        }),
      ),
      http.post("*/api/v1/auth/logout", () => new HttpResponse(null, { status: 204 })),
    );
    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Harbor />} />
        </Route>
      </Routes>,
    );
    await screen.findByRole("radio", { name: /Kayak rack/ });
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" });
    await user.click(search);

    const yourGroup = await within(bar).findByRole("group", { name: "Your towns" });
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

    await user.click(within(bar).getByRole("button", { name: /Test Admin/ }));
    await user.click(within(bar).getByRole("button", { name: "Sign out" }));
    await within(bar).findByRole("link", { name: "Sign in" });

    await user.click(search);
    expect(within(bar).queryByRole("group", { name: "Your towns" })).not.toBeInTheDocument();
    const afterSignOutActive = within(bar).getByRole("group", { name: "Active on PierKeeper" });
    expect(within(afterSignOutActive).getAllByRole("option").map((el) => el.textContent)).toEqual([
      expect.stringContaining("Camden"),
      expect.stringContaining("Gloucester"),
      expect.stringContaining("Provincetown"),
    ]);
  });
});

// ?mooring=<id>: the root map opens a town home on one mooring (map/regionClick.ts).
describe("Harbor map page, ?mooring=", () => {
  const harbor = {
    settings: { defaultZoom: 12, defaultReservedRadiusM: 15, ownershipVisibility: "occupancy_only", centerLng: -70.2, centerLat: 42.0 },
    harbors: { type: "FeatureCollection", features: [] },
    restrictedAreas: null,
    mooringFields: null,
    moorings: {
      type: "FeatureCollection",
      features: [
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.3, 42.1] }, properties: { id: "m-1", label: "A-1", status: "available" } },
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.18, 42.05] }, properties: { id: "m-7", label: "A-7", status: "assigned" } },
      ],
    },
  };
  beforeEach(() => {
    mapMock.reset();
    server.use(http.get("*/api/v1/map", () => HttpResponse.json(harbor)));
  });

  it("starts on the mooring and opens its card", async () => {
    renderWithProviders(<Harbor />, { route: "/?mooring=m-7" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = mapMock.last();
    expect(map.options.center).toEqual([-70.18, 42.05]);
    expect(map.options.zoom as number).toBeGreaterThanOrEqual(FOCUS_ZOOM);
    await waitFor(() => expect(mapMock.popups).toHaveLength(1));
    expect(mapMock.popups[0].html).toContain("A-7");
    expect(mapMock.popups[0].html).not.toContain("A-1");
  });

  it("an unknown mooring starts on the harbor's start view and opens no card", async () => {
    renderWithProviders(<Harbor />, { route: "/?mooring=m-404" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    expect(mapMock.last().options.center).toEqual([-70.2, 42.0]);
    expect(mapMock.last().options.zoom).toBe(12);
    // The Kayak rack radio shows that the page has settled; no card opened meanwhile.
    expect(await screen.findByRole("radio", { name: /Kayak rack/ })).toBeInTheDocument();
    expect(mapMock.popups).toHaveLength(0);
  });

  it("handles in-town harbor/mooring picks locally and switches context for another town", async () => {
    const { assign } = stubLocation();
    server.use(
      http.get("*/api/v1/towns", () =>
        HttpResponse.json({
          type: "FeatureCollection",
          features: [
            {
              type: "Feature",
              id: "2500155500",
              geometry: { type: "Point", coordinates: [-70.2, 42.0] },
              properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", municipality: "Provincetown Harbor" },
            },
          ],
        }),
      ),
      http.get("*/api/v1/chart/search", ({ request }) => {
        const q = new URL(request.url).searchParams.get("q");
        if (q === "MacMillan") {
          return HttpResponse.json({
            harbors: [
              {
                id: "h-1",
                name: "MacMillan Harbor",
                tenantSlug: "provincetown",
                tenantName: "Provincetown Harbor",
                state: "MA",
                lng: -70.185,
                lat: 42.045,
              },
            ],
            moorings: [],
          });
        }
        if (q === "A-7") {
          return HttpResponse.json({
            harbors: [],
            moorings: [
              {
                id: "m-7",
                label: "A-7",
                status: "assigned",
                tenantSlug: "provincetown",
                tenantName: "Provincetown Harbor",
                state: "MA",
                lng: -70.18,
                lat: 42.05,
              },
            ],
          });
        }
        return HttpResponse.json({
          harbors: [],
          moorings: [
            {
              id: "m-glou",
              label: "GL-1",
              status: "available",
              tenantSlug: "gloucester",
              tenantName: "Gloucester Harbor",
              state: "MA",
              lng: -70.66,
              lat: 42.61,
            },
          ],
        });
      }),
      http.get("*/gloucester/api/v1/tenant", () =>
        HttpResponse.json({ slug: "gloucester", name: "Gloucester Harbor", theme: { primaryColor: "#16a34a" } }),
      ),
      http.get("*/gloucester/api/v1/auth/me", () => HttpResponse.json(defaultMe)),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/" element={<Harbor />} />
        </Route>
      </Routes>,
    );
    await screen.findByRole("radio", { name: /Kayak rack/ });
    const map = mapMock.last();

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" });

    // Pick a harbor in the current town: flies smoothly without leaving /provincetown/.
    await user.type(search, "MacMillan");
    await user.click(await within(bar).findByRole("option", { name: /MacMillan Harbor/i }));
    await waitFor(() =>
      expect(map.eases.some((e) => e.center?.[0] === -70.185 && (e as { zoom?: number }).zoom === 14)).toBe(true),
    );
    expect(window.location.pathname).toBe("/provincetown/");

    // Pick a mooring in the current town: jumps to it and opens its popup.
    await user.type(search, "A-7");
    await user.click(await within(bar).findByRole("option", { name: /A-7/i }));
    await waitFor(() => expect(mapMock.popups.some((p) => p.html.includes("A-7"))).toBe(true));

    // Re-pick the same mooring: flies camera to FOCUS_ZOOM.
    await user.type(search, "A-7");
    await user.click(await within(bar).findByRole("option", { name: /A-7/i }));
    await waitFor(() =>
      expect(map.eases.some((e) => e.center?.[0] === -70.18 && (e as { zoom?: number }).zoom === FOCUS_ZOOM)).toBe(true),
    );

    // Pick a mooring in another town: switches tenant context.
    await user.type(search, "GL-1");
    await user.click(await within(bar).findByRole("option", { name: /GL-1/i }));
    await waitFor(() =>
      expect(assign).toHaveBeenCalledWith("/gloucester/?mooring=m-glou&lng=-70.66&lat=42.61"),
    );
  });

  it("hides the quick apply form when permits are disabled for the Authority", async () => {
    server.use(
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9" },
          tier: "free",
          transactionFeeCents: 100,
          features: {
            chart: true,
            townSheet: true,
            messaging: true,
            waitlists: true,
            permits: false,
          },
        }),
      ),
    );

    renderWithProviders(<Harbor />);

    expect(
      await screen.findByText("Permits are not enabled for this Authority."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Submit application" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Apply for a mooring or another permit/)).not.toBeInTheDocument();
  });
});
