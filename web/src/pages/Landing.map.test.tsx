import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";

// MapLibre cannot run in jsdom (convention #17): the shared fake records what the map drew.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import App from "../App";
import { ContextShell } from "../tenant/ContextShell";
import { currentSlug, syncContextFromLocation } from "../tenant/context";
import { mapMock } from "../test/maplibreMock";
import { server, defaultMe, defaultTenant } from "../test/server";
import { resetRegionCache } from "../map/useRegionTowns";
import { resetTownCache } from "../tenant/townCache";
import { DRIFT_COAST, driftDuration } from "../map/useMapDrift";

// The landing page over the one map, and the way to /explore (issue #263). Runs in the "root"
// Vitest project. The whole app renders in the real ContextShell, as in main.tsx.
const ORIGIN = window.location.origin;
const ROOT = `${ORIGIN}/api/v1`;
const TOWN = `${ORIGIN}/provincetown/api/v1`;

const towns = {
  type: "FeatureCollection",
  features: [
    { type: "Feature", id: "2500155500", geometry: { type: "Point", coordinates: [-70.2, 42.05] }, properties: { geoid: "2500155500", name: "Provincetown", state: "MA", slug: "provincetown", municipality: "Provincetown Harbor", color: "#0369a1" } },
  ],
};

// jsdom's location.assign and location.replace cannot be spied on: this proxy records them.
let realLocation: Location | null = null;
function spyLocation() {
  const real = window.location;
  realLocation = real;
  const assign = vi.fn();
  const replace = vi.fn();
  const proxy = new Proxy(real, {
    get(target, prop) {
      if (prop === "assign") return assign;
      if (prop === "replace") return replace;
      const v = Reflect.get(target, prop, target);
      return typeof v === "function" ? v.bind(target) : v;
    },
  });
  Object.defineProperty(window, "location", { value: proxy, writable: true, configurable: true });
  return { assign, replace };
}

function start(url: string) {
  window.history.replaceState(null, "", url);
  syncContextFromLocation();
  const spies = spyLocation();
  render(
    <ContextShell>
      <App />
    </ContextShell>,
  );
  return { ...spies, user: userEvent.setup() };
}

let signedIn = false;
let reduced = false;

beforeEach(() => {
  signedIn = false;
  reduced = false;
  resetRegionCache();
  resetTownCache();
  mapMock.reset();
  localStorage.clear();
  // jsdom has no matchMedia: the drift reads it.
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (q: string) => ({ matches: reduced && q.includes("reduce"), media: q, addEventListener() {}, removeEventListener() {} }),
  });
  server.use(
    http.get(`${ROOT}/auth/me`, () => (signedIn ? HttpResponse.json({ ...defaultMe, role: "" }) : new HttpResponse(null, { status: 401 }))),
    http.get(`${ROOT}/auth/memberships`, () => HttpResponse.json({ identity: { displayName: "Sam", email: "sam@x.test" }, isPlatformAdmin: false, municipalities: [] })),
    http.get(`${ROOT}/towns`, () => HttpResponse.json(towns)),
    http.get(`${TOWN}/tenant`, () => HttpResponse.json(defaultTenant)),
    http.get(`${TOWN}/auth/me`, () => new HttpResponse(null, { status: 401 })),
    http.get(`${TOWN}/auth/csrf`, () => HttpResponse.json({ token: "test-csrf" })),
    http.get(`${TOWN}/map`, () => new HttpResponse(null, { status: 404 })),
    http.get(`${TOWN}/inventory/available`, () => HttpResponse.json([])),
  );
});

afterEach(() => {
  if (realLocation) {
    Object.defineProperty(window, "location", { value: realLocation, writable: true, configurable: true });
    realLocation = null;
  }
  delete (window as { matchMedia?: unknown }).matchMedia;
  delete (window as { requestIdleCallback?: unknown }).requestIdleCallback;
  delete (window as { cancelIdleCallback?: unknown }).cancelIdleCallback;
});

// theMap waits until the frame made the one map, and returns it.
async function theMap() {
  await waitFor(() => expect(mapMock.maps).toHaveLength(1));
  return mapMock.last();
}

describe("the landing page over the one map", () => {
  it("renders the text first, then the map, which is locked, drifts and fades in", async () => {
    // The browser's idle time is ours to give: the map waits for it.
    let idle: (() => void) | null = null;
    const w = window as unknown as Record<string, unknown>;
    w.requestIdleCallback = (fn: () => void) => {
      idle = fn;
      return 1;
    };
    w.cancelIdleCallback = () => {};
    start("/");
    expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent("A clearer view.");
    expect(document.querySelector(".landing")).not.toHaveAttribute("data-motion");
    // The text never waits for the map: no map exists until the browser is idle.
    await waitFor(() => expect(idle).not.toBeNull());
    expect(mapMock.maps).toHaveLength(0);
    act(() => idle!());
    const map = await theMap();
    await waitFor(() => expect(map.interactive).toBe(false));
    expect(map.options.center).toEqual([-70.9, 42.6]);
    expect(map.getLayer("chart-background")).toBeTruthy();
    expect(document.querySelector(".landing-map")).toHaveAttribute("aria-hidden", "true");
    await waitFor(() => expect(document.querySelector(".landing-map")).toHaveAttribute("data-ready", "true"));
    // The drift: a slow, linear move that does not respect an input event.
    expect(map.eases).toHaveLength(1);
    expect(map.eases[0].easing?.(0.3)).toBe(0.3);
    expect(map.eases[0].duration).toBeGreaterThanOrEqual(20_000);
    // The next leg starts when the first one ends.
    act(() => map.fire("moveend", {}));
    expect(map.eases).toHaveLength(2);
    // Scrolling and clicks reach the page: the map region lets no pointer through.
    expect(document.querySelector('[data-map-locked="true"]')).toHaveStyle({ pointerEvents: "none" });
  });

  it("a click on a locked map does nothing", async () => {
    const { assign, replace } = start("/");
    const map = await theMap();
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(towns));
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    expect(window.location.pathname).toBe("/");
    expect(assign).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("offers the map in the navigation and in the hero", async () => {
    start("/");
    await screen.findByRole("heading", { level: 1 });
    expect(screen.getByRole("link", { name: "Map" })).toHaveAttribute("href", "/explore");
    expect(screen.getByRole("link", { name: /Explore the harbors/ })).toHaveAttribute("href", "/explore");
  });

  it("returns from About PierKeeper with the wordmark and links on the same panel", async () => {
    const { user } = start("/explore");
    await user.click(await screen.findByRole("link", { name: "About PierKeeper" }));
    const links = await screen.findByRole("navigation", { name: "Main navigation" });
    const panel = links.closest(".landing-nav");
    expect(panel).toHaveClass("landing-glass");
    expect(panel).toContainElement(screen.getByRole("link", { name: "PierKeeper home" }));
    expect(within(links).getByRole("link", { name: "Map" })).toHaveAttribute("href", "/explore");
    expect(within(links).getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login");
    await waitFor(() => expect(document.querySelector(".landing-map")).toHaveAttribute("inert"));
  });

  it("goes to /explore on the same map, at the same view, and Back returns", async () => {
    const { assign, replace, user } = start("/");
    const map = await theMap();
    await waitFor(() => expect(map.eases).toHaveLength(1));
    // The visitor sees the camera somewhere on the coast.
    act(() => map.jumpTo({ center: [-71.1, 42.2], zoom: 6 }));
    const slot = document.querySelector(".landing-map-slot");
    const content = document.querySelector(".landing-content");
    const host = map.getContainer();

    await user.click(screen.getByRole("link", { name: /Explore the harbors/ }));

    // One client navigation, one map, the same view.
    expect(window.location.pathname).toBe("/explore");
    expect(assign).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(mapMock.maps).toHaveLength(1);
    expect(map.removed).toBe(false);
    expect(map.getCenter()).toEqual({ lng: -71.1, lat: 42.2 });
    expect(map.getZoom()).toBe(6);
    expect(document.querySelector(".landing-map-slot")).toBe(slot);
    expect(document.querySelector(".landing-content")).toBe(content);
    expect(map.getContainer()).toBe(host);
    // The map is the page now: usable, and the drift stopped where it was.
    await waitFor(() => expect(map.interactive).toBe(true));
    expect(map.stops).toBeGreaterThanOrEqual(1);
    const easesAtStop = map.eases.length;
    act(() => map.fire("moveend", {}));
    expect(map.eases).toHaveLength(easesAtStop);
    expect(document.querySelector(".landing")).toHaveAttribute("data-explore", "true");
    expect(content).toHaveAttribute("inert");
    expect(document.querySelector(".landing-map")).not.toHaveAttribute("aria-hidden");
    expect(document.querySelector('[data-map-locked="true"]')).toBeNull();
    // Floating ResidentBar holds search and Sign in on /explore; heading keeps focus.
    const heading = screen.getByRole("heading", { level: 1, name: "Explore the harbors" });
    expect(heading).toHaveFocus();
    const bar = screen.getByRole("navigation", { name: "Main" });
    expect(bar.closest("header")).toHaveClass("tideline-glass-place");
    expect(within(bar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
    expect(await within(bar).findByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login?next=%2Fexplore");
    expect(within(bar).getByRole("link", { name: "Create account" })).toHaveAttribute("href", "/register?next=%2Fexplore");
    expect(screen.queryByRole("heading", { name: "Towns of New England" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "List of municipalities" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Chart legend" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "About PierKeeper" })).toHaveAttribute("href", "/");
    await waitFor(() => expect(map.getLayer("towns-hover-glow")).toBeTruthy());
    expect(map.getLayer("towns-dots")).toBeUndefined();
    await waitFor(() => expect(document.title).toMatch(/^Map of the harbors/));

    // Back: the content returns, the map is locked again, from where the visitor left it.
    act(() => window.history.back());
    await waitFor(() => expect(window.location.pathname).toBe("/"));
    await waitFor(() => expect(map.interactive).toBe(false));
    expect(document.querySelector(".landing")).not.toHaveAttribute("data-explore");
    expect(content).not.toHaveAttribute("inert");
    expect(screen.queryByRole("heading", { name: "Explore the harbors" })).toBeNull();
    expect(mapMock.maps).toHaveLength(1);
    expect(map.getCenter()).toEqual({ lng: -71.1, lat: 42.2 });
    // The drift resumes.
    await waitFor(() => expect(map.eases.length).toBeGreaterThan(easesAtStop));
    expect(document.querySelector(".landing-map-slot")).toBe(slot);
  });

  it("opens TownSheet on town click and enters the town on Show the moorings on the same map", async () => {
    server.use(
      http.get(`${TOWN}/map`, () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: {
            type: "FeatureCollection",
            features: [
              { type: "Feature", geometry: { type: "Point", coordinates: [-70.2, 42.05] }, properties: { id: "m-1", status: "available" } },
            ],
          },
        }),
      ),
    );
    const { assign, replace, user } = start("/");
    const map = await theMap();
    await user.click(screen.getByRole("link", { name: /Explore the harbors/ }));
    await waitFor(() => expect(map.interactive).toBe(true));
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(towns));
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: towns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    const sheet = await screen.findByRole("region", { name: "Provincetown Harbor" });
    await waitFor(() => expect(within(sheet).getAllByText("1")).toHaveLength(2));
    await user.click(within(sheet).getByRole("button", { name: "Show the moorings" }));
    await waitFor(() => expect(currentSlug()).toBe("provincetown"));
    expect(window.location.pathname).toBe("/provincetown/");
    expect(assign).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(mapMock.maps).toHaveLength(1);
  });

  it("continues the same leg after a move that is not the end of a leg, and skips no waypoint", async () => {
    start("/");
    const map = await theMap();
    await waitFor(() => expect(map.eases).toHaveLength(1));
    const first = map.eases[0].center!;
    // A resize of the window (a phone hides its address bar) fires moveend in the middle of a leg.
    act(() => map.fire("moveend", {}));
    act(() => map.fire("moveend", {}));
    expect(map.eases).toHaveLength(3);
    expect(map.eases[1].center).toEqual(first);
    expect(map.eases[2].center).toEqual(first);
    // The camera reached the waypoint: the next leg goes to the next waypoint of the coast.
    act(() => {
      map.jumpTo({ center: first });
      map.fire("moveend", {});
    });
    const next = map.eases[3].center!;
    expect(next).not.toEqual(first);
    expect(Math.abs(DRIFT_COAST.findIndex((w) => w === next) - DRIFT_COAST.findIndex((w) => w === first))).toBe(1);
    // The map keeps the visitor's zoom after /explore: the pace over the screen stays slow.
    act(() => {
      map.jumpTo({ center: [-70.2, 42.05], zoom: 14 });
      map.fire("moveend", {});
    });
    const from = { lng: -70.2, lat: 42.05 };
    expect(map.eases[4].duration).toBe(driftDuration(from, map.eases[4].center!, 14));
    expect(driftDuration(from, map.eases[4].center!, 14)).toBeCloseTo(256 * driftDuration(from, map.eases[4].center!, 6), 0);
  });

  it("keeps the map behind the landing page out of the keyboard order", async () => {
    const { user } = start("/");
    await theMap();
    const mapBox = document.querySelector(".landing-map")!;
    expect(mapBox).toHaveAttribute("inert");
    await user.click(screen.getByRole("link", { name: /Explore the harbors/ }));
    await waitFor(() => expect(mapBox).not.toHaveAttribute("inert"));
  });

  it("does not drift with reduced motion, and the slide has no transition", async () => {
    reduced = true;
    start("/");
    const map = await theMap();
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(towns));
    expect(map.eases).toHaveLength(0);
    // The slide and the fade turn off in the same case (Landing.css reads data-motion).
    expect(document.querySelector(".landing")).toHaveAttribute("data-motion", "reduced");
  });

  it("stops the drift while the tab is hidden and resumes when it shows", async () => {
    start("/");
    const map = await theMap();
    await waitFor(() => expect(map.eases).toHaveLength(1));
    const hidden = (v: boolean) => {
      Object.defineProperty(document, "hidden", { configurable: true, get: () => v });
      act(() => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
    };
    try {
      const stops = map.stops;
      hidden(true);
      expect(map.stops).toBe(stops + 1);
      act(() => map.fire("moveend", {})); // the stop's own moveend
      expect(map.eases).toHaveLength(1);
      hidden(false);
      expect(map.eases).toHaveLength(2);
    } finally {
      delete (document as { hidden?: boolean }).hidden;
    }
  });

  it("keeps the landing text when the browser has no WebGL", async () => {
    mapMock.failCreate = true;
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      start("/");
      expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent("A clearer view.");
      await waitFor(() => expect(error).toHaveBeenCalledWith("The map could not start:", expect.any(Error)));
      expect(mapMock.maps).toHaveLength(0);
      expect(screen.getByRole("link", { name: /Explore the harbors/ })).toBeInTheDocument();
    } finally {
      error.mockRestore();
    }
  });

  it("shows the map at once for a link to /explore", async () => {
    start("/explore");
    expect(await screen.findByRole("heading", { level: 1, name: "Explore the harbors" })).toBeInTheDocument();
    const map = mapMock.last();
    expect(map.interactive).toBe(true);
    expect(map.eases).toHaveLength(0);
    expect(document.querySelector(".landing")).toHaveAttribute("data-explore", "true");
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(towns));
  });

  it("says so inline when the towns cannot be loaded", async () => {
    server.use(http.get(`${ROOT}/towns`, () => new HttpResponse(null, { status: 500 })));
    start("/explore");
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load the towns.");
  });

  it("leaves the root of a signed-in person as it is", async () => {
    signedIn = true;
    start("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(within(bar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Explore the harbors/ })).toBeNull();
    const map = await theMap();
    expect(map.interactive).toBe(true);
    expect(map.eases).toHaveLength(0);
  });

  it("shows a signed-in person the same map at /explore", async () => {
    signedIn = true;
    start("/explore");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(within(bar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
    expect((await theMap()).interactive).toBe(true);
  });

  it("opens empty search on /explore for a visitor without fetching memberships and opens TownSheet on selection", async () => {
    let membershipsCalls = 0;
    const exploreTowns = {
      type: "FeatureCollection",
      features: [
        ...towns.features,
        {
          type: "Feature",
          id: "2301309830",
          geometry: { type: "Point", coordinates: [-69.06, 44.21] },
          properties: { geoid: "2301309830", name: "Camden", state: "ME", slug: "camden", municipality: "Camden Harbor", color: "#0369a1" },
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
      http.get(`${ROOT}/auth/memberships`, () => {
        membershipsCalls += 1;
        return HttpResponse.json({ identity: { displayName: "", email: "" }, isPlatformAdmin: false, municipalities: [] });
      }),
      http.get(`${ROOT}/towns`, () => HttpResponse.json(exploreTowns)),
      http.get(`${TOWN}/map`, () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: { type: "FeatureCollection", features: [] },
        }),
      ),
    );

    const { user } = start("/explore");
    const map = await theMap();
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(exploreTowns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.click(search);

    const listbox = within(bar).getByRole("listbox", { name: "Your towns and active harbors" });
    expect(within(listbox).queryByRole("group", { name: "Your towns" })).not.toBeInTheDocument();
    const activeGroup = within(listbox).getByRole("group", { name: "Active on PierKeeper" });
    const options = within(activeGroup).getAllByRole("option");
    expect(options.map((el) => el.textContent)).toEqual([
      expect.stringContaining("Camden"),
      expect.stringContaining("Provincetown"),
    ]);
    expect(within(listbox).queryByRole("option", { name: /Truro/i })).not.toBeInTheDocument();
    expect(membershipsCalls).toBe(0);

    await user.click(options[1]);
    expect(await screen.findByRole("region", { name: "Provincetown Harbor" })).toBeInTheDocument();
    expect(map.eases.at(-1)).toMatchObject({ center: [-70.2, 42.05], zoom: 12 });
    expect(membershipsCalls).toBe(0);
  });

  it("navigates to a harbor and mooring picked from chart search on /explore", async () => {
    server.use(
      http.get(`${ROOT}/chart/search`, ({ request }) => {
        const q = new URL(request.url).searchParams.get("q");
        if (q === "MacMillan") {
          return HttpResponse.json({
            harbors: [
              {
                id: "h-pt",
                name: "MacMillan Harbor",
                tenantSlug: "provincetown",
                tenantName: "Provincetown Harbor",
                state: "MA",
                lng: -70.18,
                lat: 42.05,
              },
            ],
            moorings: [],
          });
        }
        return HttpResponse.json({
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
        });
      }),
      http.get(`${TOWN}/map`, () =>
        HttpResponse.json({
          settings: { centerLng: -70.2, centerLat: 42.05, defaultZoom: 13 },
          restrictedAreas: null,
          mooringFields: null,
          moorings: {
            type: "FeatureCollection",
            features: [
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.181, 42.049] },
                properties: { id: "m-101", label: "M-101", status: "available" },
              },
            ],
          },
        }),
      ),
    );

    const { user } = start("/explore");
    const map = await theMap();
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(towns));

    const bar = screen.getByRole("navigation", { name: "Main" });
    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.type(search, "MacMillan");

    await user.click(await within(bar).findByRole("option", { name: /MacMillan Harbor/i }));
    await waitFor(() => expect(currentSlug()).toBe("provincetown"));
    expect(window.location.pathname).toBe("/provincetown/");
    expect(window.location.search).toBe("?lng=-70.18&lat=42.05");

    // Reopen /explore and pick a mooring across towns.
    cleanup();
    mapMock.reset();
    const second = start("/explore");
    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(towns));
    const bar2 = screen.getByRole("navigation", { name: "Main" });
    await second.user.type(within(bar2).getByRole("combobox", { name: /^Search harbors, towns/ }), "M-101");
    await second.user.click(await within(bar2).findByRole("option", { name: /M-101/i }));
    await waitFor(() => expect(currentSlug()).toBe("provincetown"));
    expect(window.location.pathname).toBe("/provincetown/");
    expect(window.location.search).toBe("?mooring=m-101&lng=-70.181&lat=42.049");
    await waitFor(() => expect(mapMock.popups.some((p) => p.html.includes("M-101"))).toBe(true));
  });

  it("loads public facts for a listed town on /explore and skips /facts for customer towns", async () => {
    let ptownFactsCalls = 0;
    const exploreTowns = {
      type: "FeatureCollection",
      features: [
        ...towns.features,
        {
          type: "Feature",
          id: "2500170605",
          geometry: { type: "Point", coordinates: [-70.05, 41.99] },
          properties: { geoid: "2500170605", name: "Truro", state: "MA", website: "https://www.truro-ma.gov" },
        },
      ],
    };
    server.use(
      http.get(`${ROOT}/towns`, () => HttpResponse.json(exploreTowns)),
      http.get(`${ROOT}/towns/2500155500/facts`, () => {
        ptownFactsCalls += 1;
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
      http.get(`${ROOT}/towns/2500170605/facts`, () =>
        HttpResponse.json({
          isCustomer: false,
          checkedAt: "2026-11-19T12:00:00Z",
          moorings: [
            {
              id: "f-exp-1",
              fieldKey: "moorings.seasonal_fee",
              label: "Seasonal mooring fee",
              valueType: "rate",
              value: { amount_cents: 10000, period: "season", basis: "per_vessel" },
              summary: "Seasonal mooring from $100",
            },
          ],
          slips: [],
          transient: [],
          launchRamp: [],
          office: [],
          links: [
            {
              id: "f-exp-2",
              fieldKey: "links.regulations",
              label: "Harbor regulations link",
              valueType: "link",
              value: "https://www.truro-ma.gov/regs.pdf",
            },
          ],
        }),
      ),
    );

    start("/explore");
    const map = await theMap();
    await waitFor(() => expect(map.getSource("towns")?.data).toEqual(exploreTowns));

    // Customer town click triggers no /facts request.
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: exploreTowns.features[0].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.2, lat: 42.05 } }));
    await screen.findByRole("region", { name: "Provincetown Harbor" });
    expect(ptownFactsCalls).toBe(0);

    // Non-customer town click renders grouped public facts and checked date.
    map.queryRenderedFeatures = (() => [{ layer: { id: "towns-fill" }, properties: exploreTowns.features[1].properties }]) as never;
    act(() => map.fire("click", { point: { x: 0, y: 0 }, lngLat: { lng: -70.05, lat: 41.99 } }));
    const sheet = await screen.findByRole("region", { name: "Truro" });
    expect(await within(sheet).findByText("Seasonal mooring from $100")).toHaveClass("tideline-tabular");
    expect(within(sheet).getByRole("link", { name: "Harbor regulations" })).toHaveAttribute(
      "href",
      "https://www.truro-ma.gov/regs.pdf",
    );
    expect(within(sheet).getByText(/From the town's website, checked/)).toHaveTextContent(
      "From the town's website, checked Nov 19, 2026",
    );
  });
});
