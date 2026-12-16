import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { RequireAdmin } from "../auth/guards";
import { mapMock } from "../test/maplibreMock";
import { resetRegionCache } from "../map/useRegionTowns";
import type { MapData } from "../map/useMapData";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, loggedOutMeHandler, server } from "../test/server";
import { resetTownCache } from "../tenant/townCache";
import Harbor from "../pages/Harbor";
import { AppLayout } from "./AppLayout";
import { parseConsoleDetailRoute } from "./consoleState";
import { resolveSnapTarget } from "./ConsoleGrip";

const HARBOR_DATA: MapData = {
  settings: {
    centerLng: -70.1845,
    centerLat: 42.0584,
    defaultZoom: 13,
    defaultReservedRadiusM: 15,
    ownershipVisibility: "occupancy_only",
    hasDepthSurvey: true,
    depthRange: { minM: 0.8, maxM: 12.3 },
  },
  harbors: { type: "FeatureCollection", features: [] },
  restrictedAreas: null,
  mooringFields: null,
  moorings: {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Point", coordinates: [-70.1845, 42.0584] },
        properties: { id: "m-114", label: "M-114", status: "assigned" },
      },
    ],
  },
};

const ORIGINAL_WIDTH = window.innerWidth;
const ORIGINAL_HEIGHT = window.innerHeight;

function setViewport(width: number, height: number) {
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: width });
  Object.defineProperty(window, "innerHeight", { writable: true, configurable: true, value: height });
  fireEvent(window, new Event("resize"));
}

function mountConsoleApp(route = "/") {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<Harbor />} />
        <Route
          path="/console/permits"
          element={
            <RequireAdmin>
              <main>
                <h1>Permits queue</h1>
              </main>
            </RequireAdmin>
          }
        />
        <Route
          path="/console/users"
          element={
            <RequireAdmin>
              <main>
                <h1>People index</h1>
              </main>
            </RequireAdmin>
          }
        />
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
              <main>
                <h1>Mooring M-114</h1>
              </main>
            </RequireAdmin>
          }
        />
      </Route>
    </Routes>,
    { route },
  );
}

beforeEach(() => {
  mapMock.reset();
  resetRegionCache();
  resetTownCache();
  localStorage.clear();
  setViewport(1440, 900);
  server.use(
    http.get("*/api/v1/map", () => HttpResponse.json(HARBOR_DATA)),
    http.get("*/api/v1/apply/permit-types", () =>
      HttpResponse.json([
        {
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
        },
      ]),
    ),
    http.get("*/api/v1/me/profile", () => HttpResponse.json({ fields: [], values: {} })),
    http.get("*/api/v1/profile-fields", () => HttpResponse.json({ fields: [], builtInFields: [] })),
    http.get("*/api/v1/apply/permit-types/:id/quote", () => HttpResponse.json({ feeCents: 5000 })),
  );
});

afterEach(() => {
  setViewport(ORIGINAL_WIDTH, ORIGINAL_HEIGHT);
  delete (window as { matchMedia?: unknown }).matchMedia;
});

describe("Console V2 shell in town context", () => {
  it("exposes Console grip and shell only to Town Admins and Superusers, never to Customers or Visitors", async () => {
    // Customer sees ResidentBar only.
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })));
    const customer = mountConsoleApp("/");
    const customerBar = await screen.findByRole("navigation", { name: "Main" });
    await within(customerBar).findByRole("link", { name: "My permits" });
    expect(document.querySelector('[data-console-grip="true"]')).toBeNull();
    expect(document.querySelector('[data-console-shell="true"]')).toBeNull();
    customer.unmount();

    // Visitor sees ResidentBar only.
    server.use(loggedOutMeHandler);
    const visitor = mountConsoleApp("/");
    const visitorBar = await screen.findByRole("navigation", { name: "Main" });
    await within(visitorBar).findByRole("link", { name: "Sign in" });
    expect(document.querySelector('[data-console-grip="true"]')).toBeNull();
    expect(document.querySelector('[data-console-shell="true"]')).toBeNull();
    visitor.unmount();

    // Superuser inside a town sees Console grip.
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({ ...defaultMe, role: "", realm: "tenant", isPlatformAdmin: true }),
      ),
    );
    const superInTown = mountConsoleApp("/");
    expect(await screen.findByRole("button", { name: "Console" })).toHaveAttribute("data-console-grip", "true");
    expect(document.querySelector('[data-console-shell="true"]')).toHaveAttribute(
      "data-console-position",
      "retracted",
    );
    superInTown.unmount();
  });

  it("keeps one live MapFrame without map.resize, jumpTo, or fitBounds across / <-> /console/* and all 5 positions at 1440 px and 390 px", async () => {
    for (const [width, height] of [
      [1440, 900],
      [390, 844],
    ] as const) {
      mapMock.reset();
      setViewport(width, height);
      const { container, user, unmount } = mountConsoleApp("/");

      await screen.findByRole("button", { name: "Console" });
      await waitFor(() => expect(mapMock.maps).toHaveLength(1));
      const map = mapMock.last();
      const resizesAfterLoad = map.resizes;
      expect(resizesAfterLoad).toBe(1);

      // Simulate user panning and zooming away from default StartView.
      act(() => {
        map.jumpTo({ center: [-70.195, 42.062], zoom: 15.25 });
        map.fire("moveend", {});
      });

      const host = map.getContainer().parentElement!;
      const park = screen.getByTestId("map-frame-park");
      expect(park.contains(host)).toBe(false);
      expect(container.querySelector('[data-console-chart-layer="1"]')).toContainElement(host);

      // Open Console via grip click -> Half down on /console/permits.
      await user.click(await screen.findByRole("button", { name: "Console" }));
      expect(await screen.findByRole("heading", { name: "Permits queue" })).toBeInTheDocument();
      const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
      expect(shell).toHaveAttribute("data-console-position", "half");
      expect(screen.queryByTestId("tideline-chart-backdrop")).toBeNull();
      expect(park.contains(host)).toBe(false);

      // Switch to Full down -> chart controls hidden + chart layer inert, map untouched.
      await user.click(screen.getByRole("button", { name: "Console position" }));
      await user.click(screen.getByRole("button", { name: "Full down" }));
      expect(shell).toHaveAttribute("data-console-position", "full");
      expect(shell).toHaveAttribute("data-console-full", "true");
      const chartLayer = container.querySelector('[data-console-chart-layer="1"]') as HTMLElement;
      expect(chartLayer).toHaveAttribute("aria-hidden", "true");
      expect(chartLayer).toHaveAttribute("inert");
      expect(container.querySelector('[data-controls-hidden="true"]')).toBeInTheDocument();
      expect(container.querySelector(".depth-readout")).toBeNull();
      expect(container.querySelector("[data-corner-legend]")).toBeNull();

      // Switch back to Half down -> controls and readout restore immediately.
      await user.click(screen.getByRole("button", { name: "Console position" }));
      await user.click(screen.getByRole("button", { name: "Half down" }));
      expect(shell).toHaveAttribute("data-console-position", "half");
      expect(shell).not.toHaveAttribute("data-console-full");
      expect(chartLayer).not.toHaveAttribute("inert");
      expect(container.querySelector(".depth-readout")).toBeInTheDocument();

      // Retract via grip and navigate back to / via brand link -> zero resize or jump!
      await user.click(screen.getByRole("button", { name: "Console" }));
      expect(shell).toHaveAttribute("data-console-position", "retracted");
      await user.click(
        within(screen.getByRole("navigation", { name: "Admin" })).getByRole("link", {
          name: /Provincetown Harbor/,
        }),
      );
      await screen.findByRole("navigation", { name: "Main" });

      expect(mapMock.maps).toHaveLength(1);
      expect(map.removed).toBe(false);
      expect(map.resizes).toBe(resizesAfterLoad);
      expect(map.getCenter()).toEqual({ lng: -70.195, lat: 42.062 });
      expect(map.getZoom()).toBe(15.25);
      expect(map.fitted).toBeNull();
      expect(document.querySelectorAll("form form")).toHaveLength(0);
      unmount();
    }
  });

  it("deep-links directly to /console/moorings/:id, unlocks all 5 positions, supports Visor/Left side transitions, and enforces Retracted selection actions", async () => {
    const { container, user } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));

    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(container.querySelector("[data-console-selection-actions='true']")).toBeNull();

    // Visor and Left side are enabled because a single record is selected.
    await user.click(screen.getByRole("button", { name: "Console position" }));
    const region = screen.getByRole("region", { name: "Console positions" });
    expect(within(region).getByRole("button", { name: "Visor" })).toBeEnabled();
    expect(within(region).getByRole("button", { name: "Left side" })).toBeEnabled();

    await user.click(within(region).getByRole("button", { name: "Visor" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Mooring M-114" })).toBeInTheDocument();

    // Switch to Left side and check responsive drawer sizing classes.
    await user.click(screen.getByRole("button", { name: "Console position" }));
    await user.click(screen.getByRole("button", { name: "Left side" }));
    expect(shell).toHaveAttribute("data-console-position", "left");
    const panel = container.querySelector('[data-console-panel="true"]') as HTMLElement;
    expect(panel).toHaveClass("w-[72vw]", "max-w-[300px]", "md:w-[33.333%]");

    // Retract via Home key on grip -> Retracted shows selection actions for m-114.
    const grip = screen.getByRole("button", { name: "Console" });
    grip.focus();
    await user.keyboard("{Home}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    const actions = container.querySelector('[data-console-selection-actions="true"]') as HTMLElement;
    expect(actions).toBeInTheDocument();
    expect(within(actions).getByText("m-114")).toBeInTheDocument();

    // Clicking Open restores Visor; Clear returns to / without selection actions.
    await user.click(within(actions).getByRole("button", { name: "Open" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    await user.click(grip);
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    await user.click(
      within(container.querySelector('[data-console-selection-actions="true"]') as HTMLElement).getByRole(
        "button",
        { name: "Clear selection" },
      ),
    );
    await screen.findByRole("navigation", { name: "Main" });
    expect(container.querySelector('[data-console-selection-actions="true"]')).toBeNull();
  });

  it("disables detail-only positions when unselected, guards attempts to Half down, and transitions Visor -> Half down when navigating to an index", async () => {
    const { container, user, unmount } = mountConsoleApp("/console/permits");
    await screen.findByRole("heading", { name: "Permits queue" });

    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(container.querySelector('[data-console-selection-actions="true"]')).toBeNull();

    // Visor & Left side are disabled with Select a record first helper.
    await user.click(screen.getByRole("button", { name: "Console position" }));
    const positions = screen.getByRole("region", { name: "Console positions" });
    const visorBtn = within(positions).getByRole("button", { name: "Visor" });
    const leftBtn = within(positions).getByRole("button", { name: "Left side" });
    expect(visorBtn).toBeDisabled();
    expect(visorBtn).toHaveAttribute("aria-disabled", "true");
    expect(leftBtn).toBeDisabled();
    expect(leftBtn).toHaveAttribute("aria-disabled", "true");
    expect(within(positions).getByText("Select a record first.")).toBeInTheDocument();
    await user.keyboard("{Escape}");

    // Keyboard navigation on grip respects selection gating.
    const grip = screen.getByRole("button", { name: "Console" });
    grip.focus();
    await user.keyboard("{Home}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    await user.keyboard("{ArrowDown}");
    expect(shell).toHaveAttribute("data-console-position", "half");
    await user.keyboard("{End}");
    expect(shell).toHaveAttribute("data-console-position", "full");
    await user.keyboard("{ArrowUp}");
    expect(shell).toHaveAttribute("data-console-position", "half");
    await user.keyboard("{ArrowUp}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    await user.keyboard("{ArrowLeft}");
    expect(shell).toHaveAttribute("data-console-position", "half");
    unmount();

    // On a detail route in Visor, clicking an index link in the sidebar transitions Visor -> Half down.
    const detailView = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const detailShell = detailView.container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const detailGrip = within(detailView.container).getByRole("button", { name: "Console" });
    detailGrip.focus();
    await detailView.user.keyboard("{ArrowUp}");
    expect(detailShell).toHaveAttribute("data-console-position", "visor");
    // Open to Half down, then navigate to index from sidebar link while in Left side -> Half down.
    await detailView.user.keyboard("{ArrowDown}");
    expect(detailShell).toHaveAttribute("data-console-position", "half");
    await detailView.user.keyboard("{ArrowLeft}");
    expect(detailShell).toHaveAttribute("data-console-position", "left");
    // Open Moorings index via ArrowDown -> Half down, then click Moorings sidebar link.
    await detailView.user.keyboard("{ArrowDown}");
    expect(detailShell).toHaveAttribute("data-console-position", "half");
    await detailView.user.click(
      within(screen.getByRole("complementary", { name: "Admin pages" })).getByRole("link", {
        name: "Moorings",
      }),
    );
    expect(await screen.findByRole("heading", { name: "Moorings index" })).toBeInTheDocument();
    expect(detailShell).toHaveAttribute("data-console-position", "half");
  });

  it("supports pointer drag with live destination preview, 8 px threshold, snap on release, and pointercancel rollback", async () => {
    const { container } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
    grip.setPointerCapture = vi.fn();
    grip.releasePointerCapture = vi.fn();

    // Start in retracted via Home key.
    fireEvent.keyDown(grip, { key: "Home" });
    expect(shell).toHaveAttribute("data-console-position", "retracted");

    // Drag < 8 px does not enter preview mode.
    fireEvent.pointerDown(grip, { pointerId: 1, pointerType: "touch", clientX: 720, clientY: 80 });
    fireEvent.pointerMove(grip, { pointerId: 1, pointerType: "touch", clientX: 722, clientY: 83 });
    expect(shell).not.toHaveAttribute("data-console-preview");
    expect(container.querySelector('[data-console-preview-ghost="true"]')).toBeNull();
    fireEvent.pointerUp(grip, { pointerId: 1, pointerType: "touch", clientX: 722, clientY: 83 });

    // Drag downward to ~24% -> previews Visor and snaps on release.
    fireEvent.pointerDown(grip, { pointerId: 2, pointerType: "mouse", button: 0, clientX: 720, clientY: 80 });
    fireEvent.pointerMove(grip, { pointerId: 2, pointerType: "mouse", button: 0, clientX: 720, clientY: 220 });
    expect(grip.setPointerCapture).toHaveBeenCalledWith(2);
    expect(shell).toHaveAttribute("data-console-preview", "visor");
    expect(container.querySelector('[data-console-preview-ghost="true"]')).toHaveTextContent("Visor");
    fireEvent.pointerUp(grip, { pointerId: 2, pointerType: "mouse", button: 0, clientX: 720, clientY: 220 });
    expect(shell).not.toHaveAttribute("data-console-preview");
    expect(shell).toHaveAttribute("data-console-position", "visor");

    // Drag leftward -> previews Left side and snaps on release.
    fireEvent.pointerDown(grip, { pointerId: 3, pointerType: "touch", clientX: 720, clientY: 225 });
    fireEvent.pointerMove(grip, { pointerId: 3, pointerType: "touch", clientX: 160, clientY: 420 });
    expect(shell).toHaveAttribute("data-console-preview", "left");
    fireEvent.pointerUp(grip, { pointerId: 3, pointerType: "touch", clientX: 160, clientY: 420 });
    expect(shell).toHaveAttribute("data-console-position", "left");

    // Drag to Full down, then cancel mid-drag -> restores Left side cleanly.
    fireEvent.pointerDown(grip, { pointerId: 4, pointerType: "mouse", button: 0, clientX: 492, clientY: 450 });
    fireEvent.pointerMove(grip, { pointerId: 4, pointerType: "mouse", button: 0, clientX: 720, clientY: 800 });
    expect(shell).toHaveAttribute("data-console-preview", "full");
    fireEvent.pointerCancel(grip, { pointerId: 4 });
    expect(shell).not.toHaveAttribute("data-console-preview");
    expect(shell).toHaveAttribute("data-console-position", "left");
  });

  it("hides Harbor Apply Box and desktop legend while Console is open and restores them on Retracted", async () => {
    const { container, user } = mountConsoleApp("/");
    await screen.findByRole("radio", { name: /Kayak rack/ });
    expect(container.querySelector('[data-harbor-apply-box="true"]')).toHaveClass("top-20");
    const legend = container.querySelector('[data-harbor-legend="true"]') as HTMLElement;
    expect(within(legend).getByText("Available")).toBeInTheDocument();

    // Wrapper uses pointer-events-none so exposed water drags pass directly to MapLibre.
    const applyWrapper = container.querySelector('[data-harbor-apply-box="true"]')!.parentElement!;
    expect(applyWrapper).toHaveClass("pointer-events-none");

    // Open Console -> Harbor overlays unmount.
    await user.click(await screen.findByRole("button", { name: "Console" }));
    expect(await screen.findByRole("heading", { name: "Permits queue" })).toBeInTheDocument();
    expect(container.querySelector('[data-harbor-apply-box="true"]')).toBeNull();
    expect(container.querySelector('[data-harbor-legend="true"]')).toBeNull();
  });

  it("recenters the town chart via the Recenter control and honors reduced-motion/transparency rules", async () => {
    mountConsoleApp("/");
    await screen.findByRole("button", { name: "Console" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = mapMock.last();

    act(() => {
      map.jumpTo({ center: [-70.5, 42.3], zoom: 16, pitch: 55, bearing: 40 });
    });

    const recenterBtn = map.controls
      .map((c) => c.element?.querySelector<HTMLButtonElement>('button[data-map-recenter="true"]'))
      .find((b): b is HTMLButtonElement => b != null)!;
    expect(recenterBtn).toHaveAttribute("aria-label", "Recenter map");
    fireEvent.click(recenterBtn);

    expect(map.eases.at(-1)).toMatchObject({
      center: [-70.1845, 42.0584],
      zoom: 13,
      bearing: 0,
      pitch: 0,
    });

    const indexCss = readFileSync(resolve(import.meta.dirname, "../index.css"), "utf8");
    const tidelineCss = readFileSync(resolve(import.meta.dirname, "../tideline/tideline.css"), "utf8");
    expect(indexCss).toContain('[data-console-full="true"]');
    expect(indexCss).toContain(".pk-recenter-ctrl");
    expect(indexCss).toContain('[data-console-shell="true"] [data-harbor-apply-box="true"]');
    expect(tidelineCss).toContain('[data-console-shell="true"]');
    expect(tidelineCss).toContain("@media (prefers-reduced-transparency: reduce)");
    expect(tidelineCss).toContain("@media (prefers-reduced-motion: reduce)");
  });

  it("parses console detail routes and drag snap targets deterministically", () => {
    expect(parseConsoleDetailRoute("/console/moorings/m-1")).toEqual({
      kind: "mooring",
      id: "m-1",
      label: "m-1",
      route: "/console/moorings/m-1",
    });
    expect(parseConsoleDetailRoute("/console/vessels/new")).toBeNull();
    expect(parseConsoleDetailRoute("/console/authorities/compare")).toBeNull();
    expect(parseConsoleDetailRoute("/console/tracker/42")?.kind).toBe("tracker");
    expect(parseConsoleDetailRoute("/console/tracker/progress")).toBeNull();
    expect(parseConsoleDetailRoute("/console/areas/mooring_field/f-1")?.kind).toBe("area");
    expect(parseConsoleDetailRoute("/console/inventory-records/r1/u1")?.kind).toBe("place");
    expect(parseConsoleDetailRoute("/console/patons/p1/cg-2554")?.kind).toBe("paton");
    expect(parseConsoleDetailRoute("/console/authorities/provincetown/research")?.kind).toBe("authority");
    expect(parseConsoleDetailRoute("/console/incidents/shared/s1")?.kind).toBe("incident");
    expect(parseConsoleDetailRoute("/console/messages/people/u1")?.kind).toBe("message");

    expect(
      resolveSnapTarget({
        clientX: 195,
        clientY: 200,
        startX: 195,
        viewportW: 390,
        viewportH: 844,
        topOffsetPx: 0,
        hasSelectedRecord: false,
        currentPosition: "retracted",
      }),
    ).toBe("half");
  });
});
