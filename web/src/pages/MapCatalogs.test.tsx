import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import MapCatalogs from "./MapCatalogs";

const LIST = "https://data.example/layers.json";
const catalog = { id: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", url: LIST, title: "Data Catalog", layers: ["Eelgrass beds", "Roads"], checkedAt: "2026-12-24T05:00:00Z", checkError: "" };
const render = () => renderWithProviders(<MapCatalogs />, { route: "/console/platform/map-catalogs", path: "/console/platform/map-catalogs", apex: true });

describe("MapCatalogs", () => {
  it("approves a catalog, shows a refusal at the address, and removes a catalog after a second step", async () => {
    let rows: (typeof catalog)[] = [];
    server.use(
      http.get("*/api/v1/admin/map-catalogs", () => HttpResponse.json(rows)),
      http.post("*/api/v1/admin/map-catalogs", async ({ request }) => {
        const { url } = (await request.json()) as { url: string };
        if (url !== LIST) return HttpResponse.json({ message: "This address is not a map layer list.", field: "url" }, { status: 400 });
        rows = [catalog];
        return HttpResponse.json(catalog);
      }),
      http.delete("*/api/v1/admin/map-catalogs/:id", () => {
        rows = [];
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { user } = render();
    expect(await screen.findByText("No catalog is approved yet.")).toBeInTheDocument();
    expect(document.title).toContain("Map catalogs");

    const box = screen.getByLabelText("Address of the map layer list");
    await user.type(box, "https://data.example/");
    await user.click(screen.getByRole("button", { name: "Approve catalog" }));
    expect(await screen.findByText("This address is not a map layer list.")).toBeInTheDocument();

    await user.clear(box);
    await user.type(box, LIST);
    await user.click(screen.getByRole("button", { name: "Approve catalog" }));
    const row = await screen.findByRole("listitem", { name: "Data Catalog" });
    expect(within(row).getByText("Eelgrass beds, Roads")).toBeInTheDocument();
    expect(box).toHaveValue("");

    await user.click(within(row).getByRole("button", { name: /^Remove/ }));
    expect(within(row).getByText("Its layers leave every Chart.")).toBeInTheDocument();
    await user.click(within(row).getByRole("button", { name: "Keep" }));
    await user.click(within(row).getByRole("button", { name: /^Remove/ }));
    await user.click(within(row).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(screen.queryByRole("listitem", { name: "Data Catalog" })).not.toBeInTheDocument());
  });

  it("says when the last read failed, and offers Retry when the page cannot load", async () => {
    let down = true;
    server.use(
      http.get("*/api/v1/admin/map-catalogs", () =>
        down ? HttpResponse.json({}, { status: 500 }) : HttpResponse.json([{ ...catalog, checkError: "We could not read this address." }])),
    );
    const { user } = render();
    await screen.findByText("We could not load the catalogs.");
    down = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(/maps keep the last good copy. We could not read this address./)).toBeInTheDocument();
  });
});
