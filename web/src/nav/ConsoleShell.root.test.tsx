import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { RequireSuperAdmin } from "../auth/guards";
import { mapMock } from "../test/maplibreMock";
import { resetRegionCache } from "../map/useRegionTowns";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, loggedOutMeHandler, server } from "../test/server";
import { resetTownCache } from "../tenant/townCache";
import Region from "../pages/Region";
import { AppLayout } from "./AppLayout";

const ORIGIN = window.location.origin;
const ROOT_API = `${ORIGIN}/api/v1`;

const TOWNS: GeoJSON.FeatureCollection = {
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
  ],
};

const superMe = {
  ...defaultMe,
  role: "",
  realm: "platform",
  isPlatformAdmin: true,
  displayName: "Olive Ops",
  email: "ops@pierkeeper.com",
};

function mountRootConsole(route = "/") {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<Region />} />
        <Route
          path="/console/authorities"
          element={
            <RequireSuperAdmin>
              <main>
                <h1>Authorities list</h1>
              </main>
            </RequireSuperAdmin>
          }
        />
        <Route
          path="/console/authorities/:slug"
          element={
            <RequireSuperAdmin>
              <main>
                <h1>Provincetown authority</h1>
              </main>
            </RequireSuperAdmin>
          }
        />
      </Route>
    </Routes>,
    { route, apex: true },
  );
}

beforeEach(() => {
  mapMock.reset();
  resetRegionCache();
  resetTownCache();
  localStorage.clear();
  server.use(
    http.get(`${ROOT_API}/auth/me`, () => HttpResponse.json(superMe)),
    http.get(`${ROOT_API}/towns`, () => HttpResponse.json(TOWNS)),
    http.get(`${ROOT_API}/auth/memberships`, () =>
      HttpResponse.json({
        identity: { displayName: "Olive Ops", email: "ops@pierkeeper.com" },
        isPlatformAdmin: true,
        municipalities: [
          {
            tenantId: "t-1",
            slug: "provincetown",
            name: "Provincetown Harbor",
            role: "admin",
            hasActivity: true,
          },
        ],
      }),
    ),
  );
});

afterEach(() => {
  delete (window as { matchMedia?: unknown }).matchMedia;
});

describe("Console V2 shell at apex (platform root)", () => {
  it("keeps Region map live without resize or re-fit across /, /console/authorities, and /console/authorities/:slug", async () => {
    const { container, user } = mountRootConsole("/");
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    await waitFor(() => expect(mapMock.last().fitted).not.toBeNull());

    const map = mapMock.last();
    const resizesAfterLoad = map.resizes;
    expect(resizesAfterLoad).toBe(1);

    // User pans and zooms Region map; Recenter resets back to NEW_ENGLAND.
    act(() => {
      map.jumpTo({ center: [-70.2, 42.05], zoom: 11 });
      map.fire("moveend", {});
    });

    // Show hidden towns control is visible in Retracted state.
    expect(screen.getByRole("button", { name: "Show hidden towns" })).toBeInTheDocument();

    // Open Console via grip -> Half down -> /console/authorities without re-fitting or resizing.
    await user.click(screen.getByRole("button", { name: "Console" }));
    await user.click(within(screen.getByRole("region", { name: "Console positions" })).getByRole("button", { name: "Half down" }));
    expect(await screen.findByRole("heading", { name: "Authorities list" })).toBeInTheDocument();
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(screen.queryByTestId("tideline-chart-backdrop")).toBeNull();

    // Return to / via brand link -> user view preserved and Show hidden towns restored.
    await user.click(
      within(screen.getByRole("navigation", { name: "Admin" })).getByRole("link", { name: /PierKeeper/ }),
    );
    expect(await screen.findByRole("button", { name: "Show hidden towns" })).toBeInTheDocument();
    expect(mapMock.maps).toHaveLength(1);
    expect(map.resizes).toBe(resizesAfterLoad);
    expect(map.getCenter()).toEqual({ lng: -70.2, lat: 42.05 });
    expect(map.getZoom()).toBe(11);

    // Clicking Recenter returns to NEW_ENGLAND start view.
    const recenter = map.controls
      .map((c) => c.element?.querySelector<HTMLButtonElement>('button[data-map-recenter="true"]'))
      .find((b): b is HTMLButtonElement => b != null)!;
    fireEvent.click(recenter);
    expect(map.eases.at(-1)).toMatchObject({
      center: [-70.9, 43.2],
      zoom: 6,
      bearing: 0,
      pitch: 0,
    });
  });

  it("deep-links directly to /console/authorities/:slug with NEW_ENGLAND start and unlocks detail positions", async () => {
    const { container, user } = mountRootConsole("/console/authorities/provincetown");
    expect(await screen.findByRole("heading", { name: "Provincetown authority" })).toBeInTheDocument();
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));

    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");

    await user.click(screen.getByRole("button", { name: "Console" }));
    const positions = screen.getByRole("region", { name: "Console positions" });
    expect(within(positions).getByRole("button", { name: "Visor" })).toBeEnabled();
    expect(within(positions).getByRole("button", { name: "Left side" })).toBeEnabled();

    await user.click(within(positions).getByRole("button", { name: "Visor" }));
    expect(shell).toHaveAttribute("data-console-position", "visor");
    expect(mapMock.maps).toHaveLength(1);
    expect(mapMock.last().resizes).toBe(1);
  });

  it("hides Console grip and Console shell from non-superuser signed-in viewers and visitors at root", async () => {
    server.use(
      http.get(`${ROOT_API}/auth/me`, () =>
        HttpResponse.json({ ...defaultMe, role: "admin", realm: "platform", isPlatformAdmin: false }),
      ),
    );
    const nonSuper = mountRootConsole("/");
    await screen.findByRole("navigation", { name: "Main" });
    await waitFor(() => expect(mapMock.maps).toHaveLength(1));
    expect(document.querySelector('[data-console-grip="true"]')).toBeNull();
    expect(document.querySelector('[data-console-shell="true"]')).toBeNull();
    nonSuper.unmount();

    server.use(loggedOutMeHandler);
    renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/explore" element={<Region />} />
        </Route>
      </Routes>,
      { route: "/explore", apex: true },
    );
    await screen.findByRole("link", { name: "Sign in" });
    expect(document.querySelector('[data-console-grip="true"]')).toBeNull();
    expect(document.querySelector('[data-console-shell="true"]')).toBeNull();
  });
});
