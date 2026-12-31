import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Link, Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { RequireAdmin } from "../auth/guards";
import { mapMock } from "../test/maplibreMock";
import { resetRegionCache } from "../map/useRegionTowns";
import type { MapData } from "../map/useMapData";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, loggedOutMeHandler, server } from "../test/server";
import { resetTownCache } from "../tenant/townCache";
import Harbor from "../pages/Harbor";
import { GitHubSyncStatus } from "../tracker/GitHubPanel";
import { AppLayout } from "./AppLayout";
import { parseConsoleDetailRoute, useConsole } from "./consoleState";
import { resolveSnapTarget } from "./ConsoleGrip";
import { visibleBounds } from "./chartFrame";
import { mooringsFromMapData } from "./ConsoleInView";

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
                <ClearRecordProbe />
              </main>
            </RequireAdmin>
          }
        />
        <Route
          path="/console/issue"
          element={
            <RequireAdmin>
              <main>
                <h1>Issue a permit</h1>
              </main>
            </RequireAdmin>
          }
        />
        <Route
          path="/console/tracker"
          element={
            <RequireAdmin>
              <main>
                <h1>Tracker</h1>
                <GitHubSyncStatus
                  status={{
                    configured: true, readOnly: false,
                    repo: "Town-of-Provincetown/pierkeeper",
                    lastSyncedAt: "2026-12-15T12:00:00Z",
                    issuesSynced: 10,
                    prsSynced: 2,
                    webhookConfigured: true,
                  }}
                  onSynced={() => {}}
                />
              </main>
            </RequireAdmin>
          }
        />
      </Route>
    </Routes>,
    { route },
  );
}

function ClearRecordProbe() {
  const { selectRecord } = useConsole();
  return (
    <button type="button" onClick={() => selectRecord(null)}>
      Clear active record
    </button>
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

      // Open Console with the top bar position buttons -> Half down on /console/permits.
      const positionButtons = () => screen.getByRole("group", { name: "Console position" });
      await user.click(within(positionButtons()).getByRole("button", { name: "Half down" }));
      expect(await screen.findByRole("heading", { name: "Permits queue" })).toBeInTheDocument();
      const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
      expect(shell).toHaveAttribute("data-console-position", "half");
      expect(screen.queryByTestId("tideline-chart-backdrop")).toBeNull();
      expect(park.contains(host)).toBe(false);

      // Switch to Full down -> chart controls hidden + chart layer inert, map untouched.
      await user.click(within(positionButtons()).getByRole("button", { name: "Full down" }));
      expect(shell).toHaveAttribute("data-console-position", "full");
      expect(shell).toHaveAttribute("data-console-full", "true");
      const chartLayer = container.querySelector('[data-console-chart-layer="1"]') as HTMLElement;
      expect(chartLayer).toHaveAttribute("aria-hidden", "true");
      expect(chartLayer).toHaveAttribute("inert");
      expect(container.querySelector('[data-controls-hidden="true"]')).toBeInTheDocument();
      expect(container.querySelector(".depth-readout")).toBeNull();
      expect(container.querySelector("[data-corner-legend]")).toBeNull();

      // Switch back to Half down -> controls and readout restore immediately.
      await user.click(within(positionButtons()).getByRole("button", { name: "Half down" }));
      expect(shell).toHaveAttribute("data-console-position", "half");
      expect(shell).not.toHaveAttribute("data-console-full");
      expect(chartLayer).not.toHaveAttribute("inert");
      expect(container.querySelector(".depth-readout")).toBeInTheDocument();

      // Retract with the position buttons and navigate back to / via brand link -> zero resize or jump!
      await user.click(within(positionButtons()).getByRole("button", { name: "Retracted" }));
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

    // Visor, Left side and Right side are enabled because a single record is selected.
    const grip = screen.getByRole("button", { name: "Console" });
    const region = screen.getByRole("group", { name: "Console position" });
    expect(within(region).getByRole("button", { name: "Visor" })).toBeEnabled();
    expect(within(region).getByRole("button", { name: "Left side" })).toBeEnabled();
    expect(within(region).getByRole("button", { name: "Right side" })).toBeEnabled();

    await user.click(within(region).getByRole("button", { name: "Visor" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Mooring M-114" })).toBeInTheDocument();

    // Switch to Left side and check static CSS position hooks.
    await user.click(within(region).getByRole("button", { name: "Left side" }));
    expect(shell).toHaveAttribute("data-console-position", "left");
    const panel = container.querySelector('[data-console-panel="true"]') as HTMLElement;
    expect(panel).toHaveAttribute("data-console-panel-position", "left");
    const gripAnchor = container.querySelector('[data-console-grip-anchor="true"]') as HTMLElement;
    expect(gripAnchor).toHaveAttribute("data-console-grip-position", "left");
    expect(within(region).getByRole("button", { name: "Left side" })).toHaveAttribute("aria-pressed", "true");

    // Right side mirrors Left side and keeps the compact single-record details.
    await user.click(within(region).getByRole("button", { name: "Right side" }));
    expect(shell).toHaveAttribute("data-console-position", "right");
    expect(container.querySelector('[data-console-panel="true"]')).toHaveAttribute(
      "data-console-panel-position",
      "right",
    );
    expect(gripAnchor).toHaveAttribute("data-console-grip-position", "right");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Mooring M-114" })).toBeInTheDocument();

    // Retract via Home key on grip -> Retracted shows selection actions for m-114.
    grip.focus();
    await user.keyboard("{Home}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    const actions = container.querySelector('[data-console-selection-actions="true"]') as HTMLElement;
    expect(actions).toBeInTheDocument();
    expect(within(actions).getByText("m-114")).toBeInTheDocument();

    // Clicking Open restores Visor; Clear returns to / without selection actions.
    await user.click(within(actions).getByRole("button", { name: "Open" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    // A grip click retracts an open Console.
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

  it("never disables a position: without a record, Visor and the side positions list the moorings in view (#843)", async () => {
    const { container, user, unmount } = mountConsoleApp("/console/permits");
    await screen.findByRole("heading", { name: "Permits queue" });

    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(container.querySelector('[data-console-selection-actions="true"]')).toBeNull();

    // Every position button is enabled, with no record selected.
    const grip = screen.getByRole("button", { name: "Console" });
    const positions = screen.getByRole("group", { name: "Console position" });
    for (const btn of within(positions).getAllByRole("button")) {
      expect(btn).toBeEnabled();
      expect(btn.getAttribute("title")).not.toMatch(/select a record/);
    }
    expect(within(positions).getByRole("button", { name: "Half down" })).toHaveAttribute("aria-pressed", "true");

    // Visor without a record shows the moorings in view, and keeps the page mounted but hidden.
    await user.click(within(positions).getByRole("button", { name: "Visor" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    const inView = await screen.findByRole("region", { name: "In view on the chart" });
    expect(within(inView).getByRole("status")).toHaveTextContent(/moorings? in view/);
    expect(screen.getByRole("heading", { name: "Permits queue", hidden: true })).not.toBeVisible();

    // Left side and Right side list the same view.
    await user.click(within(positions).getByRole("button", { name: "Left side" }));
    expect(shell).toHaveAttribute("data-console-position", "left");
    expect(screen.getByRole("region", { name: "In view on the chart" })).toBeInTheDocument();
    await user.click(within(positions).getByRole("button", { name: "Right side" }));
    expect(shell).toHaveAttribute("data-console-position", "right");
    expect(screen.getByRole("region", { name: "In view on the chart" })).toBeInTheDocument();

    // Half down shows the page again.
    await user.click(within(positions).getByRole("button", { name: "Half down" }));
    expect(screen.queryByRole("region", { name: "In view on the chart" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Permits queue" })).toBeVisible();

    // Keyboard: a click target without a record still opens Half; ArrowLeft opens Left side.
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
    expect(shell).toHaveAttribute("data-console-position", "left");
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

    // Open Console with a grip click (no record selected -> Half down) -> Harbor overlays unmount.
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
    const appLayoutTsx = readFileSync(resolve(import.meta.dirname, "./AppLayout.tsx"), "utf8");
    const consoleGripTsx = readFileSync(resolve(import.meta.dirname, "./ConsoleGrip.tsx"), "utf8");

    // Static CSS must define all 5 panel, grip-anchor, and preview-ghost positions without Tailwind v4 ${} interpolation.
    expect(appLayoutTsx).not.toMatch(/TOP_OFFSET|\$\{TOP_OFFSET\}/);
    expect(consoleGripTsx).not.toMatch(/TOP_OFFSET|\$\{TOP_OFFSET\}/);
    expect(appLayoutTsx).toContain("print:overflow-visible");
    expect(consoleGripTsx).toContain("z-[31]");
    expect(indexCss).toContain("--console-top-offset: calc(var(--env-banner-h, 0px) + var(--impersonation-bar-h, 0px));");
    for (const pos of ["visor", "half", "full", "left", "right"]) {
      expect(indexCss).toContain(`[data-console-panel="true"][data-console-panel-position="${pos}"]`);
    }
    for (const pos of ["retracted", "visor", "half", "full", "left", "right"]) {
      expect(indexCss).toContain(`[data-console-grip-anchor="true"][data-console-grip-position="${pos}"]`);
      expect(indexCss).toContain(`[data-console-preview-ghost="true"][data-console-preview-position="${pos}"]`);
    }
    // The retracted grip sits in the middle of ConsoleTopPill (z-30), so it paints above it (z 31).
    expect(indexCss).toContain('[data-console-grip-anchor="true"] {\n  position: fixed;\n  z-index: 31;');
    expect(indexCss).toContain("top: calc(var(--console-top-offset, 0px) + 2.5rem);");
    // Left side and Right side use 40% of the width from 768 px.
    expect(indexCss).toContain("width: 40%;");
    expect(indexCss).toContain("left: calc(40% + 0.75rem);");
    expect(indexCss).toContain("left: calc(60% - 0.75rem);");
    expect(indexCss).toContain("left: calc(min(72vw, 300px) + 0.75rem);");

    // @media print matches (0, 2, 0) panel specificity and resets overflow, border, background, and shadow.
    expect(indexCss).toContain("@media print");
    expect(indexCss).toContain(
      '[data-console-panel="true"],\n  [data-console-panel="true"][data-console-panel-position] {',
    );
    expect(indexCss).toContain("overflow: visible;");
    expect(indexCss).toContain("border: 0;");
    expect(indexCss).toContain("background: transparent;");
    expect(indexCss).toContain("box-shadow: none;");
    expect(indexCss).toContain("transition: none;");

    // Background chart clearances and Full down hiding stay scoped strictly to [data-console-chart-layer="1"].
    expect(indexCss).toContain(
      '[data-floating-bar="true"] [data-controls-position="bottom-right"] .maplibregl-ctrl-top-right,',
    );
    expect(indexCss).toContain(
      '[data-console-shell="true"] [data-console-chart-layer="1"] .maplibregl-ctrl-top-right {',
    );
    expect(indexCss).toContain(
      '[data-console-shell="true"] [data-console-chart-layer="1"] .depth-readout {\n    top: 7.5rem;',
    );
    expect(indexCss).toContain(
      '[data-console-position="visor"] [data-console-chart-layer="1"] .depth-readout {\n    top: calc(25% + 2.25rem);',
    );
    expect(indexCss).toContain(
      '[data-console-position="half"] [data-console-chart-layer="1"] .depth-readout {\n    top: calc(50% + 2.25rem);',
    );
    expect(indexCss).toContain('[data-console-position="left"] [data-console-chart-layer="1"] .depth-readout');
    expect(indexCss).toContain("--tw-translate-x: 0px;");
    expect(indexCss).toContain("max-width: calc(100vw - 12rem);");
    expect(indexCss).toContain(
      '[data-console-position="left"] [data-console-chart-layer="1"] .depth-readout,\n  [data-console-position="right"] [data-console-chart-layer="1"] .depth-readout {\n    display: none;',
    );
    // Right side moves the chart controls clear of the right 40%.
    expect(indexCss).toContain("right: calc(40% + 0.75rem);");
    expect(indexCss).toContain('[data-console-shell="true"] [data-harbor-apply-box="true"] {\n    bottom: 11rem;');
    expect(indexCss).toContain(
      '[data-console-full="true"] [data-console-chart-layer="1"] :is(.maplibregl-ctrl-top-left, .maplibregl-ctrl-top-right, .maplibregl-ctrl-bottom-left, .depth-readout, [data-corner-legend]),',
    );
    expect(indexCss).toContain('[data-console-full="true"] [data-feedback-button="true"]');
    expect(indexCss).toContain(".pk-recenter-ctrl");
    expect(tidelineCss).toContain('[data-console-shell="true"]');
    expect(tidelineCss).toContain("@media (prefers-reduced-transparency: reduce)");
    expect(tidelineCss).toContain("@media (prefers-reduced-motion: reduce)");
  });

  it("does not swallow the next tap, click, or Enter after a drag without trailing click, and survives setPointerCapture errors", async () => {
    const { container, user } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;

    // Simulate synthetic pointer event throwing NotFoundError on setPointerCapture.
    grip.setPointerCapture = vi.fn(() => {
      throw new DOMException("No active pointer", "NotFoundError");
    });
    grip.releasePointerCapture = vi.fn(() => {
      throw new DOMException("No active pointer", "NotFoundError");
    });

    fireEvent.keyDown(grip, { key: "Home" });
    expect(shell).toHaveAttribute("data-console-position", "retracted");

    // Touch drag to Half down without a trailing click event.
    fireEvent.pointerDown(grip, { pointerId: 10, pointerType: "touch", clientX: 720, clientY: 80 });
    fireEvent.pointerMove(grip, { pointerId: 10, pointerType: "touch", clientX: 720, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-preview", "half");
    fireEvent.pointerUp(grip, { pointerId: 10, pointerType: "touch", clientX: 720, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Trailing same-tick synthetic click is suppressed without undoing snap.
    fireEvent.click(grip);
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Drag again to Visor without ANY trailing click, then tap/click immediately after timer tick.
    fireEvent.pointerDown(grip, { pointerId: 11, pointerType: "touch", clientX: 720, clientY: 450 });
    fireEvent.pointerMove(grip, { pointerId: 11, pointerType: "touch", clientX: 720, clientY: 220 });
    fireEvent.pointerUp(grip, { pointerId: 11, pointerType: "touch", clientX: 720, clientY: 220 });
    expect(shell).toHaveAttribute("data-console-position", "visor");

    await act(async () => {
      await new Promise((r) => setTimeout(r, 0));
    });
    await user.click(grip);
    expect(shell).toHaveAttribute("data-console-position", "retracted");

    // Drag to Half down without trailing click, then press Enter immediately without waiting.
    fireEvent.pointerDown(grip, { pointerId: 12, pointerType: "touch", clientX: 720, clientY: 80 });
    fireEvent.pointerMove(grip, { pointerId: 12, pointerType: "touch", clientX: 720, clientY: 450 });
    fireEvent.pointerUp(grip, { pointerId: 12, pointerType: "touch", clientX: 720, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-position", "half");

    grip.focus();
    await user.keyboard("{Enter}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
  });

  it("supports ArrowLeft and ArrowRight for the side positions, and Enter on the grip to retract and open", async () => {
    const { container, user } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
    const posBtn = screen.getByRole("button", { name: "Console" });

    // ArrowLeft -> Left side, then ArrowRight -> Half down.
    grip.focus();
    await user.keyboard("{ArrowLeft}");
    expect(shell).toHaveAttribute("data-console-position", "left");
    await user.keyboard("{ArrowRight}");
    expect(shell).toHaveAttribute("data-console-position", "half");

    // ArrowRight -> Right side, ArrowLeft from Right side -> Half down.
    await user.keyboard("{ArrowRight}");
    expect(shell).toHaveAttribute("data-console-position", "right");
    await user.keyboard("{ArrowLeft}");
    expect(shell).toHaveAttribute("data-console-position", "half");

    // The grip opens no menu. Enter on the grip retracts the open Console and opens it again.
    expect(posBtn).toBe(grip);
    await user.keyboard("{Enter}");
    expect(screen.queryByRole("region", { name: "Console positions" })).toBeNull();
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    await user.keyboard("{Enter}");
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(document.activeElement).toBe(grip);
  });

  it("enforces Esc precedence for AccountMenu, BaseMap menu, GitHubSyncStatus, and modal Dialog over ConsoleGrip", async () => {
    const { container, user, unmount } = mountConsoleApp("/console/permits");
    await screen.findByRole("heading", { name: "Permits queue" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");

    // The grip sits in the top bar, so it paints above the pill. Pill dropdowns open below the bar.
    expect(container.querySelector('[data-console-pill="true"]')).toHaveClass("z-30");
    expect(container.querySelector('[data-console-grip-anchor="true"]')).toHaveClass("z-[31]");

    // 1. AccountMenu open -> ignores defaultPrevented Escape, closes on real Escape and restores focus.
    const accountBtn = screen.getByRole("button", { name: /Test Admin/i });
    await user.click(accountBtn);
    expect(screen.getByRole("button", { name: "Sign out" })).toBeInTheDocument();
    const preHandledAcct = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    preHandledAcct.preventDefault();
    document.dispatchEvent(preHandledAcct);
    expect(screen.getByRole("button", { name: "Sign out" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("button", { name: "Sign out" })).toBeNull();
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(document.activeElement).toBe(accountBtn);

    // 2. BaseMap menu open -> closes on Escape, closes on focus leaving to ConsoleGrip, and closes on document Escape.
    const map = mapMock.last();
    const baseToggle = map.controls
      .map((c) => c.element?.querySelector<HTMLButtonElement>("button.map-basemap-toggle"))
      .find((b): b is HTMLButtonElement => b != null)!;
    const baseMenu = baseToggle.parentElement!.parentElement!.querySelector(".map-basemap-menu") as HTMLElement;
    fireEvent.click(baseToggle);
    expect(baseMenu.hidden).toBe(false);
    fireEvent.keyDown(baseMenu, { key: "Escape", bubbles: true });
    expect(baseMenu.hidden).toBe(true);
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Focus leaving BaseMap menu onto ConsoleGrip closes BaseMap cleanly.
    fireEvent.click(baseToggle);
    expect(baseMenu.hidden).toBe(false);
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
    fireEvent.focusIn(grip);
    expect(baseMenu.hidden).toBe(true);
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Document-level Escape closes BaseMap without retracting Console even when body holds focus.
    fireEvent.click(baseToggle);
    expect(baseMenu.hidden).toBe(false);
    fireEvent.keyDown(document.body, { key: "Escape", bubbles: true });
    expect(baseMenu.hidden).toBe(true);
    expect(shell).toHaveAttribute("data-console-position", "half");

    // 3. FeedbackDialog modal open -> Escape closes FeedbackDialog first and keeps the Console open.
    fireEvent.click(screen.getByRole("button", { name: "Feedback" }));
    expect(await screen.findByRole("dialog", { name: "Send feedback" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Send feedback" })).toBeNull());
    expect(shell).toHaveAttribute("data-console-position", "half");
    unmount();

    // 4. GitHubSyncStatus popover open -> ignores defaultPrevented Escape, closes on Escape without retracting Console.
    const trackerView = mountConsoleApp("/console/tracker");
    await screen.findByRole("heading", { name: "Tracker" });
    const trackerShell = trackerView.container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const syncBtn = screen.getByRole("button", { name: /GitHub sync:/ });
    await trackerView.user.click(syncBtn);
    expect(screen.getByRole("dialog", { name: "GitHub sync" })).toBeInTheDocument();
    const preHandledGh = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    preHandledGh.preventDefault();
    document.dispatchEvent(preHandledGh);
    expect(screen.getByRole("dialog", { name: "GitHub sync" })).toBeInTheDocument();
    await trackerView.user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "GitHub sync" })).toBeNull();
    expect(trackerShell).toHaveAttribute("data-console-position", "half");
    expect(document.activeElement).toBe(syncBtn);
  });

  it("transitions Visor -> Half down on + Issue a permit and selectRecord(null), and prevents 390 px pill overflow", async () => {
    setViewport(390, 844);
    server.use(
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          id: "t-1",
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0369a1", logoUrl: "/api/v1/towns/provincetown/logo" },
        }),
      ),
    );
    const { container, user, unmount } = mountConsoleApp("/console/moorings/MOORING-2026-LONGLABEL");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;

    // Retracted keeps a compact mobile logo cap and readable truncated record label at 390 px.
    grip.focus();
    await user.keyboard("{Home}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    const logo = screen.getByAltText("Provincetown Harbor logo");
    expect(logo).toHaveClass("max-w-10", "sm:max-w-24");
    const actions = container.querySelector('[data-console-selection-actions="true"]') as HTMLElement;
    expect(actions).toHaveClass("overflow-hidden");
    expect(within(actions).getByText("MOORING-2026-LONGLABEL")).toHaveClass("truncate", "max-w-24");

    // Open to Visor, then clear selection via selectRecord(null): Visor stays and lists the moorings in view (#843).
    await user.click(within(actions).getByRole("button", { name: "Open" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    await user.click(screen.getByRole("button", { name: "Clear active record" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(screen.getByRole("region", { name: "In view on the chart" })).toBeInTheDocument();
    unmount();

    // Detail route at desktop in Visor, clicking + Issue a permit in ConsoleTopPill -> Half down.
    setViewport(1440, 900);
    const issueTest = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const issueShell = issueTest.container.querySelector('[data-console-shell="true"]') as HTMLElement;
    await issueTest.user.click(
      within(screen.getByRole("group", { name: "Console position" })).getByRole("button", { name: "Visor" }),
    );
    expect(issueShell).toHaveAttribute("data-console-position", "visor");
    const issueLink = within(screen.getByRole("navigation", { name: "Admin" })).getByRole("link", {
      name: "+ Issue a permit",
    });
    await issueTest.user.click(issueLink);
    expect(await screen.findByRole("heading", { name: "Issue a permit" })).toBeInTheDocument();
    expect(issueShell).toHaveAttribute("data-console-position", "half");
  });

  it("parses console detail routes and drag snap targets deterministically", () => {
    expect(parseConsoleDetailRoute("/console/moorings/m-1")).toEqual({
      kind: "mooring",
      id: "m-1",
      label: "m-1",
      route: "/console/moorings/m-1",
    });
    expect(parseConsoleDetailRoute("/console/moorings/log-inspections")).toBeNull();
    expect(parseConsoleDetailRoute("/console/invoices/inv-1")?.kind).toBe("invoice");
    expect(parseConsoleDetailRoute("/console/invoices/send-selected")).toBeNull();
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

    const at = (clientX: number, clientY: number, startX: number, currentPosition: "half" | "left" | "right") =>
      resolveSnapTarget({
        clientX,
        clientY,
        startX,
        viewportW: 1440,
        viewportH: 900,
        topOffsetPx: 0,
        hasSelectedRecord: true,
        currentPosition,
      });
    expect(at(200, 450, 720, "half")).toBe("left");
    expect(at(1300, 450, 720, "half")).toBe("right");
    // A short pull sideways from the middle also picks a side.
    expect(at(820, 450, 720, "half")).toBe("right");
    expect(at(620, 450, 720, "half")).toBe("left");
    // From a side position, a pull to the middle returns to Half down, not to the other side.
    expect(at(700, 450, 576, "left")).toBe("half");
    expect(at(700, 450, 864, "right")).toBe("half");
    // With hasSelectedRecord false the snap keeps Half. The grip passes true for every position (#843).
    expect(
      resolveSnapTarget({
        clientX: 1300,
        clientY: 450,
        startX: 720,
        viewportW: 1440,
        viewportH: 900,
        topOffsetPx: 0,
        hasSelectedRecord: false,
        currentPosition: "half",
      }),
    ).toBe("half");
  });

  it("handles chart mooring selection, empty-water rules, drag suppression, breadcrumb transitions, and mid-drag Escape cancel", async () => {
    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          ...HARBOR_DATA,
          moorings: {
            type: "FeatureCollection",
            features: [
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.1845, 42.0584] },
                properties: { id: "m-114", label: "M-114", status: "available" },
              },
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.1824, 42.048] },
                properties: { id: "m-115", label: "M-115", status: "assigned" },
              },
            ],
          },
        }),
      ),
      http.get("*/api/v1/admin/moorings/:id", ({ params }) =>
        HttpResponse.json({
          id: String(params.id),
          label: params.id === "m-115" ? "M-115" : "M-114",
          status: params.id === "m-115" ? "assigned" : "available",
          physicalState: "serviceable",
          reservedRadiusM: 15,
          geom: { type: "Point", coordinates: [-70.1845, 42.0584] },
          fieldValues: {},
        }),
      ),
    );

    const { container, user } = renderWithProviders(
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
                <main>
                  <nav aria-label="Breadcrumb">
                    <Link to="/console/moorings">Moorings</Link>
                    <span aria-hidden="true">›</span>
                    <span>Mooring</span>
                  </nav>
                  <h1>Mooring detail</h1>
                </main>
              </RequireAdmin>
            }
          />
        </Route>
      </Routes>,
      { route: "/" },
    );

    await screen.findByRole("button", { name: "Console" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    const map = mapMock.last();
    let ptLayerId = "";
    let selLayerId = "";
    await waitFor(() => {
      ptLayerId = Array.from(map.layers.keys()).find((k) => k.endsWith("moorings-pt")) ?? "";
      selLayerId = Array.from(map.layers.keys()).find((k) => k.endsWith("moorings-selected")) ?? "";
      expect(ptLayerId).not.toBe("");
      expect(selLayerId).not.toBe("");
    });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
    grip.setPointerCapture = vi.fn();
    grip.releasePointerCapture = vi.fn();

    // 1. Retracted click on M-114 -> Visor + moorings-selected filter + no raw popup.
    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-114", label: "M-114", status: "available" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 20, y: 20 }, lngLat: { lng: -70.1845, lat: 42.0584 } }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(mapMock.popups).toHaveLength(0);
    await waitFor(() => expect(map.filters.get(selLayerId)).toEqual(["==", ["get", "id"], "m-114"]));

    // 2. Click M-115 while in Visor -> swaps record and stays Visor.
    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-115", label: "M-115", status: "assigned" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 40, y: 40 }, lngLat: { lng: -70.1824, lat: 42.048 } }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    await waitFor(() => expect(map.filters.get(selLayerId)).toEqual(["==", ["get", "id"], "m-115"]));

    // 3. Pointer drag > 6 px suppresses empty-water click in Visor.
    map.queryRenderedFeatures = (() => []) as never;
    const targetEl = map.getContainer();
    act(() => {
      fireEvent.mouseDown(targetEl, { clientX: 50, clientY: 50 });
      fireEvent.mouseMove(targetEl, { clientX: 80, clientY: 80 });
      fireEvent.mouseUp(targetEl, { clientX: 80, clientY: 80 });
      map.fire("click", { point: { x: 80, y: 80 }, lngLat: { lng: -70.18, lat: 42.04 } });
    });
    expect(shell).toHaveAttribute("data-console-position", "visor");

    // 4. Genuine water click in Visor -> retracts and clears selection/actions/highlight.
    act(() => {
      fireEvent.mouseDown(targetEl, { clientX: 90, clientY: 90 });
      fireEvent.mouseUp(targetEl, { clientX: 90, clientY: 90 });
      map.fire("click", { point: { x: 90, y: 90 }, lngLat: { lng: -70.18, lat: 42.04 } });
    });
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    expect(container.querySelector('[data-console-selection-actions="true"]')).toBeNull();
    await waitFor(() => expect(map.filters.get(selLayerId)).toEqual(["==", ["get", "id"], ""]));

    // 5. Left side and Half down keep selection and position on empty-water click.
    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-114", label: "M-114", status: "available" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 20, y: 20 }, lngLat: { lng: -70.1845, lat: 42.0584 } }));
    grip.focus();
    await user.keyboard("{ArrowLeft}");
    expect(shell).toHaveAttribute("data-console-position", "left");
    map.queryRenderedFeatures = (() => []) as never;
    act(() => map.fire("click", { point: { x: 120, y: 120 }, lngLat: { lng: -70.18, lat: 42.04 } }));
    expect(shell).toHaveAttribute("data-console-position", "left");
    expect(map.filters.get(selLayerId)).toEqual(["==", ["get", "id"], "m-114"]);

    // 6. Breadcrumb parent Link transitions Visor/Left -> Half down, while Full down stays Full down.
    const crumbNav = screen.getByRole("navigation", { name: "Breadcrumb" });
    await user.click(within(crumbNav).getByRole("link", { name: "Moorings" }));
    expect(await screen.findByRole("heading", { name: "Moorings index" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "half");

    map.queryRenderedFeatures = (() => [
      { layer: { id: ptLayerId }, properties: { id: "m-114", label: "M-114", status: "available" } },
    ]) as never;
    act(() => map.fire("click", { point: { x: 20, y: 20 }, lngLat: { lng: -70.1845, lat: 42.0584 } }));
    expect(shell).toHaveAttribute("data-console-position", "half");
    grip.focus();
    await user.keyboard("{End}");
    expect(shell).toHaveAttribute("data-console-position", "full");
    await user.click(within(screen.getByRole("navigation", { name: "Breadcrumb" })).getByRole("link", { name: "Moorings" }));
    expect(await screen.findByRole("heading", { name: "Moorings index" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "full");

    // 7. The grip opens no menu: it has no popup, and the drag below starts from Full down.
    expect(grip).not.toHaveAttribute("aria-haspopup");
    expect(shell).toHaveAttribute("data-console-position", "full");

    // 8. Mid-drag Escape cancels drag preview without changing Console position. The top band is Visor,
    // with or without a record (#843).
    fireEvent.pointerDown(grip, { pointerId: 11, pointerType: "mouse", button: 0, clientX: 720, clientY: 450 });
    fireEvent.pointerMove(grip, { pointerId: 11, pointerType: "mouse", button: 0, clientX: 720, clientY: 220 });
    expect(shell).toHaveAttribute("data-console-preview", "visor");
    await user.keyboard("{Escape}");
    expect(shell).not.toHaveAttribute("data-console-preview");
    expect(shell).toHaveAttribute("data-console-position", "full");
    fireEvent.pointerUp(grip, { pointerId: 11, pointerType: "mouse", button: 0, clientX: 720, clientY: 220 });
    expect(shell).toHaveAttribute("data-console-position", "full");
  });

  it("toggles the Console on a touch tap (pointerdown/pointerup without click) after a touch drag and ignores the trailing compatibility click", async () => {
    const { container } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;

    fireEvent.keyDown(grip, { key: "Home" });
    expect(shell).toHaveAttribute("data-console-position", "retracted");

    // Brisk touch drag to Half down without a synthetic click event.
    fireEvent.pointerDown(grip, { pointerId: 21, pointerType: "touch", clientX: 720, clientY: 80 });
    fireEvent.pointerMove(grip, { pointerId: 21, pointerType: "touch", clientX: 720, clientY: 450 });
    fireEvent.pointerUp(grip, { pointerId: 21, pointerType: "touch", clientX: 720, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Next touch tap (pointerdown + pointerup, no browser click) retracts the Console immediately.
    fireEvent.pointerDown(grip, { pointerId: 22, pointerType: "touch", clientX: 720, clientY: 450 });
    fireEvent.pointerUp(grip, { pointerId: 22, pointerType: "touch", clientX: 720, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    expect(screen.queryByRole("region", { name: "Console positions" })).toBeNull();

    // Trailing compatibility click on the same tap must not open the Console again.
    fireEvent.click(grip);
    expect(shell).toHaveAttribute("data-console-position", "retracted");

    // The next tap opens Visor, because a record is selected.
    fireEvent.pointerDown(grip, { pointerId: 23, pointerType: "touch", clientX: 720, clientY: 40 });
    fireEvent.pointerUp(grip, { pointerId: 23, pointerType: "touch", clientX: 720, clientY: 40 });
    expect(shell).toHaveAttribute("data-console-position", "visor");
  });

  it("keeps the middle of the top bar free for the Console tab, with page actions on the left and position buttons on the right", async () => {
    setViewport(1440, 900);
    const { container } = mountConsoleApp("/console/permits");
    await screen.findByRole("heading", { name: "Permits queue" });
    const nav = screen.getByRole("navigation", { name: "Admin" });
    expect(nav).toHaveClass("lg:grid", "lg:grid-cols-[minmax(0,1fr)_11rem_minmax(0,1fr)]");
    const [left, slot, right] = Array.from(nav.children) as HTMLElement[];
    expect(slot).toHaveAttribute("data-console-grip-slot", "true");
    expect(within(left).getByRole("link", { name: "+ Issue a permit" })).toBeInTheDocument();
    expect(within(right).queryByRole("link", { name: "+ Issue a permit" })).toBeNull();
    expect(within(right).getByRole("group", { name: "Console position" })).toBeInTheDocument();
    expect(container.querySelector('[data-console-grip-anchor="true"]')).toHaveAttribute(
      "data-console-grip-position",
      "half",
    );
  });

  it("opens the admin menu as a drawer from the left in Left side and Retracted, and from the right in Right side (#843)", async () => {
    setViewport(1440, 900);
    const { container, user } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const region = screen.getByRole("group", { name: "Console position" });
    const bar = screen.getByRole("navigation", { name: "Admin" });

    // Half: the menu is a column in the panel, and the toggle shows only below 768 px.
    expect(screen.getByRole("complementary", { name: "Admin pages" })).toHaveAttribute(
      "data-admin-menu-placement",
      "panel",
    );
    expect(within(bar).getByRole("button", { name: "Open admin menu" })).toHaveClass("md:hidden");

    // Left side: the toggle shows at every width and opens the drawer from the left edge.
    await user.click(within(region).getByRole("button", { name: "Left side" }));
    expect(shell).toHaveAttribute("data-console-position", "left");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    const toggle = within(bar).getByRole("button", { name: "Open admin menu" });
    expect(toggle).not.toHaveClass("md:hidden");
    await user.click(toggle);
    let menu = screen.getByRole("complementary", { name: "Admin pages" });
    expect(menu).toHaveAttribute("data-admin-menu-placement", "left");
    expect(menu).toHaveClass("left-0", "tideline-admin-menu-drawer");
    expect(container.querySelector('[data-admin-menu-drawer="left"]')).not.toBeNull();
    expect(within(bar).getByRole("button", { name: "Close admin menu" })).toHaveAttribute("aria-expanded", "true");

    // Escape closes the drawer first and keeps the Console in Left side.
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    expect(shell).toHaveAttribute("data-console-position", "left");

    // Right side: the same menu slides out from the right edge.
    await user.click(within(region).getByRole("button", { name: "Right side" }));
    await user.click(within(bar).getByRole("button", { name: "Open admin menu" }));
    menu = screen.getByRole("complementary", { name: "Admin pages" });
    expect(menu).toHaveAttribute("data-admin-menu-placement", "right");
    expect(menu).toHaveClass("right-0", "border-l");
    expect(container.querySelector('[data-admin-menu-drawer="right"]')).not.toBeNull();

    // A new position closes the drawer. In Retracted the menu is still one click away.
    await user.click(within(region).getByRole("button", { name: "Retracted" }));
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Open admin menu" }));
    expect(screen.getByRole("complementary", { name: "Admin pages" })).toHaveAttribute(
      "data-admin-menu-placement",
      "left",
    );
    await user.click(screen.getAllByRole("button", { name: "Close admin menu" })[0]);
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).toBeNull();
  });

  it("keeps the admin menu drawer CSS: slide from each edge, and no motion for reduced motion", () => {
    const css = readFileSync(resolve(__dirname, "../index.css"), "utf8");
    expect(css).toContain('[data-admin-menu-placement="left"].tideline-admin-menu-drawer');
    expect(css).toContain("animation: tideline-admin-menu-in-right 180ms ease-out;");
    expect(css).toMatch(/prefers-reduced-motion: reduce\)\s*{\s*\.tideline-admin-menu-drawer\s*{\s*animation: none !important;/);
  });

  it("lists the moorings in view by status, opens one in place, and returns to the list (#843)", async () => {
    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          ...HARBOR_DATA,
          moorings: {
            type: "FeatureCollection",
            features: [
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.1845, 42.0584] },
                properties: { id: "m-114", label: "M-114", status: "assigned", holderName: "Alice Marina", vesselName: "Kestrel" },
              },
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.1844, 42.0583] },
                properties: { id: "m-115", label: "M-115", status: "available" },
              },
              {
                type: "Feature",
                geometry: { type: "Point", coordinates: [-70.1843, 42.0582] },
                properties: { id: "m-12", label: "M-12", status: "applied_for", permitNumber: "PT-2026-12" },
              },
            ],
          },
        }),
      ),
    );
    const { container, user } = mountConsoleApp("/console/permits");
    await screen.findByRole("heading", { name: "Permits queue" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const positions = screen.getByRole("group", { name: "Console position" });

    await user.click(within(positions).getByRole("button", { name: "Left side" }));
    const region = await screen.findByRole("region", { name: "In view on the chart" });
    const list = await within(region).findByRole("list", { name: "Moorings in view" });
    // Sorted by label in number order, with holder, vessel and permit on the second line.
    const rows = within(list).getAllByRole("button");
    expect(rows.map((r) => r.querySelector(".tideline-mono")?.textContent)).toEqual(["M-12", "M-114", "M-115"]);
    expect(within(list).getByText("Alice Marina · Kestrel")).toBeInTheDocument();
    expect(within(list).getByText("PT-2026-12")).toBeInTheDocument();

    // Status chips count the moorings in view; Applied for comes first because it needs action.
    const chips = within(region).getByRole("group", { name: "Filter by status" });
    const chipNames = within(chips).getAllByRole("button").map((b) => b.textContent);
    expect(chipNames).toEqual(["All 3", "Applied for 1", "Available 1", "Assigned 1"]);
    await user.click(within(chips).getByRole("button", { name: /Available/ }));
    expect(within(list).getAllByRole("button")).toHaveLength(1);
    await user.click(within(chips).getByRole("button", { name: /^All/ }));

    // The text filter matches the holder, the vessel and the permit.
    await user.type(within(region).getByRole("searchbox", { name: "Filter moorings in view" }), "kestrel");
    expect(within(list).getAllByRole("button")).toHaveLength(1);

    // A row opens the record in Left side, with a way back to the list.
    await user.click(within(list).getByRole("button", { name: /M-114/ }));
    expect(await screen.findByRole("heading", { name: "Mooring M-114" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "left");
    expect(screen.queryByRole("region", { name: "In view on the chart" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "In view on the chart" }));
    expect(await screen.findByRole("region", { name: "In view on the chart" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "left");
  });

  it("reads moorings from the chart data and keeps only the part of the chart beside the panel", () => {
    const moorings = mooringsFromMapData({
      type: "FeatureCollection",
      features: [
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.2, 42] }, properties: { id: "a", label: "A-1", status: "assigned" } },
        { type: "Feature", geometry: { type: "Polygon", coordinates: [] }, properties: { id: "b" } },
        { type: "Feature", geometry: { type: "Point", coordinates: [-70.1, 42] }, properties: { label: "no id" } },
      ],
    });
    expect(moorings).toMatchObject([{ id: "a", label: "A-1", status: { key: "assigned" }, places: [{ point: [-70.2, 42] }] }]);
    expect(mooringsFromMapData(null)).toEqual([]);

    const view = { zoom: 14, bounds: [0, 0, 10, 8] as [number, number, number, number] };
    expect(visibleBounds(view, "left", 1440)).toEqual([4, 0, 10, 8]);
    expect(visibleBounds(view, "right", 1440)).toEqual([0, 0, 6, 8]);
    expect(visibleBounds(view, "visor", 1440)).toEqual([0, 0, 10, 6]);
    expect(visibleBounds(view, "half", 1440)).toEqual([0, 0, 10, 4]);
    // Below 768 px a side panel covers 72% of the width, at most 300 px.
    expect(visibleBounds(view, "left", 390)[0]).toBeCloseTo(7.2);
    expect(visibleBounds(view, "left", 600)[0]).toBeCloseTo(5);
  });

  it("moves the tab with the pointer during a drag and snaps to Right side", async () => {
    setViewport(1440, 900);
    const { container } = mountConsoleApp("/console/moorings/m-114");
    await screen.findByRole("heading", { name: "Mooring M-114" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;
    const anchor = container.querySelector('[data-console-grip-anchor="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");

    fireEvent.pointerDown(grip, { pointerId: 31, pointerType: "mouse", button: 0, clientX: 720, clientY: 450 });
    fireEvent.pointerMove(grip, { pointerId: 31, pointerType: "mouse", button: 0, clientX: 760, clientY: 600 });
    // The tab and the panel follow the pointer while it moves.
    expect(anchor).toHaveAttribute("data-console-grip-dragging", "true");
    expect(anchor.style.left).toBe("760px");
    expect(anchor.style.top).toBe("600px");
    expect(shell).toHaveAttribute("data-console-dragging", "true");
    expect(shell.style.getPropertyValue("--console-drag-y")).toBe("600px");
    expect(shell).toHaveAttribute("data-console-preview", "half");

    // Over the right part of the chart, the tab shows the Right side target.
    fireEvent.pointerMove(grip, { pointerId: 31, pointerType: "mouse", button: 0, clientX: 1300, clientY: 450 });
    expect(shell).toHaveAttribute("data-console-preview", "right");
    expect(grip).toHaveTextContent("Right side");
    fireEvent.pointerUp(grip, { pointerId: 31, pointerType: "mouse", button: 0, clientX: 1300, clientY: 450 });

    expect(shell).toHaveAttribute("data-console-position", "right");
    expect(shell).not.toHaveAttribute("data-console-dragging");
    expect(shell.style.getPropertyValue("--console-drag-y")).toBe("");
    expect(anchor).not.toHaveAttribute("data-console-grip-dragging");
    expect(anchor.style.left).toBe("");
    expect(grip).toHaveTextContent("Console");
  });
});
