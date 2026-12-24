import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { CatalogLayerPicker } from "./CatalogLayerPicker";

const layer = (id: string, title: string) => ({
  catalogId: "c1", catalogTitle: "Data Catalog", id, title, kind: "vector", format: "pmtiles", url: "https://t.example/a.pmtiles", minZoom: 10, maxZoom: 16, tileSize: 256,
});

describe("CatalogLayerPicker", () => {
  it("offers the layers that reach the harbor and saves each choice at once", async () => {
    const saved: unknown[] = [];
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/catalog-layers", () =>
        HttpResponse.json([
          { layer: layer("eelgrass", "Eelgrass beds"), selected: false, coversHarbor: true },
          { layer: layer("far", "Far away"), selected: false, coversHarbor: false },
          { layer: layer("chosen", "Far but chosen"), selected: true, coversHarbor: false },
        ])),
      http.put("*/api/v1/admin/catalog-layers/:catalog/:layer", async ({ params, request }) => {
        saved.push([params.catalog, params.layer, await request.json()]);
        if (fail) return HttpResponse.json({ message: "The catalog does not have this layer now." }, { status: 404 });
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { user } = renderWithProviders(<CatalogLayerPicker />);
    const group = await screen.findByRole("group", { name: "Data Catalog" });
    expect(within(group).queryByText("Far away")).not.toBeInTheDocument();
    expect(within(group).getByRole("checkbox", { name: "Far but chosen" })).toBeChecked();

    await user.click(within(group).getByRole("checkbox", { name: "Eelgrass beds" }));
    expect(await screen.findByText("The catalog does not have this layer now.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(saved.at(-1)).toEqual(["c1", "eelgrass", { selected: true }]);
  });

  it("says what to do when no catalog is approved, and offers Retry after a failure", async () => {
    let down = true;
    server.use(http.get("*/api/v1/admin/catalog-layers", () => (down ? HttpResponse.json({}, { status: 500 }) : HttpResponse.json([]))));
    const { user } = renderWithProviders(<CatalogLayerPicker />);
    await screen.findByText("We could not load the catalog layers.");
    down = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/A super user approves catalogs/)).toBeInTheDocument();
  });
});
