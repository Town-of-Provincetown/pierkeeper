import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";

// The landing page asks for the one map after the first paint; MapLibre cannot run in jsdom.
vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { Route, Routes } from "react-router";
import Landing from "./Landing";
import { AppLayout } from "../nav/AppLayout";
import { mapMock } from "../test/maplibreMock";
import { resetRegionCache } from "../map/useRegionTowns";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { loggedOutMeHandler, server } from "../test/server";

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
      },
    },
  ],
};

beforeEach(() => {
  mapMock.reset();
  resetRegionCache();
});

describe("Landing", () => {
  it("keeps the product panel over the chart until the services section", async () => {
    renderWithProviders(<Landing />, { apex: true });
    const preview = await screen.findByRole("region", { name: "Product screenshots" });
    const services = screen.getByRole("region", { name: "Supported waterfront services" });
    expect(preview.closest(".landing-solid")).toBeNull();
    expect(services.closest(".landing-solid")).toBeInTheDocument();
  });

  it("lets a visitor explore the product views without entering the app", async () => {
    const { user } = renderWithProviders(<Landing />, { apex: true });
    expect(await screen.findByRole("heading", { level: 1 })).toHaveTextContent(
      "A clearer view.",
    );
    const home = screen.getByRole("link", { name: "PierKeeper home" });
    expect(home.querySelector("img")?.src).toContain("wordmark.svg");
    expect(document.querySelector("footer img")?.getAttribute("src")).toEqual(home.querySelector("img")?.getAttribute("src"));
    expect(screen.getByRole("button", { name: /Harbor map/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await user.click(screen.getByRole("button", { name: /Applications/ }));
    expect(
      screen.getByRole("img", {
        name: /PierKeeper Permits & applications page/,
      }),
    ).toHaveAttribute("src", "/product/applications.jpg");
    expect(screen.getByRole("button", { name: /Harbor map/ })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    await user.click(screen.getByRole("button", { name: /Payments/ }));
    expect(
      screen.getByRole("img", { name: /PierKeeper Payments tab/ }),
    ).toHaveAttribute("src", "/product/payments.jpg");
    expect(
      screen.getByRole("link", { name: /Open full-size payments/ }),
    ).toHaveAttribute("href", "/product/payments.jpg");
    await user.click(screen.getByRole("button", { name: /Harbor map/ }));
    expect(
      screen.getByRole("img", {
        name: /PierKeeper harbor map with municipal/,
      }),
    ).toHaveAttribute("src", "/product/harbor.jpg");
  });

  it("names the product PierKeeper and its owner the Town of Provincetown", async () => {
    renderWithProviders(<Landing />, { apex: true });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.getByRole("link", { name: "PierKeeper home" })).toBeInTheDocument();
    expect(
      screen.getByText(`© ${new Date().getFullYear()} Town of Provincetown`),
    ).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/Menantic|inquiry@pierkeeper\.com/i);
    expect(document.body.textContent).not.toMatch(/harbor ?master/i);
  });

  it("provides sign-in links and expandable answers", async () => {
    const { user } = renderWithProviders(<Landing />, { apex: true });
    await screen.findByRole("heading", { level: 1 });
    expect(screen.queryByRole("link", { name: /Request a demo/ })).not.toBeInTheDocument();
    for (const link of screen.getAllByRole("link", { name: /Sign in/ }))
      expect(link).toHaveAttribute("href", "/login");
    const question = screen.getByText("Where do online payments go?");
    await user.click(question);
    expect(question.closest("details")).toHaveAttribute("open");
    await user.click(question);
    expect(question.closest("details")).not.toHaveAttribute("open");
  });

  it("renders floating ResidentBar and Tideline ChartControls in explore mode and opens TownSheet on search selection", async () => {
    server.use(
      loggedOutMeHandler,
      http.get("*/api/v1/towns", () => HttpResponse.json(TOWNS)),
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
          <Route path="/explore" element={<Landing explore />} />
        </Route>
      </Routes>,
      { apex: true, route: "/explore" },
    );
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(bar.closest("header")).toHaveClass("tideline-glass-place");
    expect(await within(bar).findByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login?next=%2Fexplore");
    expect(screen.queryByRole("heading", { name: "Towns of New England" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "List of municipalities" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "About PierKeeper" })).toHaveAttribute("href", "/");
    expect(screen.queryByRole("region", { name: "Chart legend" })).not.toBeInTheDocument();

    await waitFor(() => expect(mapMock.last().getSource("towns")?.data).toEqual(TOWNS));
    expect(mapMock.last().getLayer("chart-background")).toBeTruthy();
    expect(mapMock.last().getLayer("towns-dots")).toBeUndefined();
    expect(mapMock.last().getLayer("towns-hover-glow")).toBeTruthy();

    const search = within(bar).getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.type(search, "Prov");
    await user.click(within(bar).getByRole("option", { name: /Provincetown/i }));

    expect(await screen.findByRole("region", { name: "Provincetown Harbor" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "About PierKeeper" })).toHaveClass("hidden", "md:inline-flex");
    expect(mapMock.last().eases.at(-1)).toMatchObject({ center: [-70.2, 42.05], zoom: 12 });
  });

  it("offsets explore overlay and map below the environment banner and places About PierKeeper bottom-left", async () => {
    renderWithProviders(<Landing explore />, { apex: true });
    const overlay = await screen.findByRole("region", { name: "Explore the harbors" });
    expect(overlay).toHaveClass("top-[var(--env-banner-h,0px)]");
    expect(overlay).not.toHaveClass("inset-0");

    const aboutLink = screen.getByRole("link", { name: "About PierKeeper" });
    expect(aboutLink.parentElement).toHaveClass("bottom-6", "left-4");
    expect(aboutLink).not.toHaveClass("md:right-4", "right-4", "md:bottom-11");

    const css = readFileSync(resolve(import.meta.dirname, "Landing.css"), "utf8");
    expect(css).toMatch(/\.landing-map\s*\{[^}]*top:\s*var\(--env-banner-h,\s*0px\);/);
    expect(css).toMatch(/\.landing\[data-explore="true"\]\s*\{[^}]*height:\s*calc\(100svh - var\(--env-banner-h,\s*0px\)\);/);
  });
});
