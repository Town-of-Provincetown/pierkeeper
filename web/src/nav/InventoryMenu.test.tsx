import { describe, it, expect } from "vitest";
import { act } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import { api } from "../auth/csrf";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import { server, defaultMe, defaultTenant } from "../test/server";
import { AppLayout } from "./AppLayout";
import { inventoryMenuKey, ADMIN_GROUPS } from "./navLinks";
import AdminInventoryRecords from "../pages/AdminInventoryRecords";

const FIRST = "00000000-0000-0000-0000-0000000000a1";
const SECOND = "00000000-0000-0000-0000-0000000000a2";
const root = (id: string, name: string) => ({ id, name, slug: name.toLowerCase().replaceAll(" ", "-"), active: true, openCount: 0, totalCount: 0 });
const key = (id: string, slug = "provincetown") => inventoryMenuKey(slug, id);
function mount(route = "/console/users") {
  return renderWithProviders(<Routes><Route element={<AppLayout />}>
    <Route path="/console/users" element={<h1>People page</h1>} />
    <Route path="/console/inventory-records/:rootId" element={<AdminInventoryRecords />} />
  </Route></Routes>, { route });
}
function fixture(initial: string[] = []) {
  let roots = [root(FIRST, "Kayak racks")];
  let order = initial;
  const writes: string[][] = [];
  server.use(
    http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["sales.record"], isPlatformAdmin: true, adminNavigationOrder: order })),
    http.get("*/api/v1/admin/inventory", () => HttpResponse.json(roots)),
    http.put("*/api/v1/admin/navigation", async ({ request }) => {
      order = (await request.json() as { order: string[] }).order; writes.push(order);
      return HttpResponse.json({ order });
    }),
    http.patch("*/api/v1/admin/inventory/nodes/:id", async ({ params, request }) => {
      const body = await request.json() as { name: string };
      roots = roots.map((r) => r.id === params.id ? { ...r, name: body.name, slug: "renamed-link" } : r);
      return HttpResponse.json(roots.find((r) => r.id === params.id));
    }),
    http.post("*/api/v1/admin/inventory", () => { const next = root(SECOND, "Dock slips"); roots.push(next); return HttpResponse.json(next); }),
    http.delete("*/api/v1/admin/inventory/nodes/:id", ({ params }) => { roots = roots.filter((r) => r.id !== params.id); return new HttpResponse(null, { status: 204 }); }),
  );
  return { writes, roots: (next: typeof roots) => { roots = next; } };
}
async function menuReady() {
  const menu = await screen.findByRole("complementary", { name: "Admin pages" });
  await waitFor(() => expect(within(menu).getByRole("button", { name: "Arrange menu" })).toBeEnabled());
  return menu;
}
describe("municipality inventory navigation", () => {
  it("matches every application default without changing the catalog", async () => {
    fixture(); mount(); const menu = await menuReady();
    expect(within(menu).getAllByRole("heading").map((heading) => heading.textContent)).toEqual(["Helm Station", "Manifest", "Engine Room", "Platform", "Compliance", "Tracker"]);
    const labels = (name: string) => within(within(menu).getByRole("region", { name })).getAllByRole("link").map((link) => link.querySelector("span")?.textContent);
    expect(labels("Helm Station")).toEqual(["Logbook", "Needs you", "Issue a permit", "Sell a Product", "Review Applications", "Send Messages"]);
    expect(labels("Manifest")).toEqual(["Kayak racks", "Accounting", "People", "Vessels", "Moorings", "Fields & areas", "Waitlists", "Permits & applications", "PATONs"]);
    expect(labels("Engine Room")).toEqual(["Harbor settings", "Sign-in security", "Finances", "Permits", "Manage Products", "Set up Vessels", "Edit Applications", "Schema"]);
    expect(ADMIN_GROUPS[1].links.map((link) => link.label)).toEqual(["Accounting", "People", "Vessels", "Moorings", "Fields & areas", "Waitlists", "Permits & applications", "PATONs"]);
  });

  it("preserves a personally moved Manifest section across reloads", async () => {
    const prefs = fixture(); const first = mount(); const menu = await menuReady();
    await first.user.click(within(menu).getByRole("button", { name: "Arrange menu" }));
    within(menu).getByRole("button", { name: "Move Manifest section" }).focus();
    await first.user.keyboard("{End}");
    expect(within(menu).getAllByRole("heading").at(-1)).toHaveTextContent("Manifest");
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    await first.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes[0].indexOf("section:cargo")).toBeGreaterThan(prefs.writes[0].indexOf("section:setup"));
    first.unmount(); mount(); const restored = await menuReady();
    expect(within(restored).getAllByRole("heading").at(-1)).toHaveTextContent("Manifest");
    expect(within(within(restored).getByRole("region", { name: "Manifest" })).getByRole("link", { name: "Kayak racks" })).toBeInTheDocument();
  });

  it("persists tree placement through renames, additions, removals and a new session", async () => {
    const prefs = fixture(); const first = mount(); const menu = await menuReady();
    await first.user.click(within(menu).getByRole("button", { name: "Arrange menu" }));
    within(menu).getByRole("button", { name: "Move Kayak racks" }).focus(); await first.user.keyboard("{Home}");
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    await first.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes[0].slice(0, 2)).toEqual(["section:work", key(FIRST)]);
    await act(async () => { await api.PATCH("/admin/inventory/nodes/{id}", { params: { path: { id: FIRST } }, body: { name: "Beach storage" } }); });
    expect(await within(menu).findByRole("link", { name: "Beach storage" })).toHaveAttribute("href", `/console/inventory-records/${FIRST}`);
    expect(within(within(menu).getByRole("region", { name: "Helm Station" })).getAllByRole("link")[0]).toHaveTextContent("Beach storage");
    await act(async () => { await api.POST("/admin/inventory", { body: { name: "Dock slips" } }); });
    expect(await within(within(menu).getByRole("region", { name: "Manifest" })).findByRole("link", { name: "Dock slips" })).toBeInTheDocument();
    await act(async () => { await api.DELETE("/admin/inventory/nodes/{id}", { params: { path: { id: FIRST } } }); });
    await waitFor(() => expect(within(menu).queryByRole("link", { name: "Beach storage" })).toBeNull());
    await first.user.click(within(menu).getByRole("button", { name: "Arrange menu" }));
    within(menu).getByRole("button", { name: "Move Dock slips" }).focus(); await first.user.keyboard("{Home}");
    await waitFor(() => expect(prefs.writes).toHaveLength(2));
    await first.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes.at(-1)).not.toContain(key(FIRST));
    first.unmount(); mount(); const restored = await menuReady();
    expect(within(within(restored).getByRole("region", { name: "Helm Station" })).getAllByRole("link")[0]).toHaveTextContent("Dock slips");
  });

  it("hides other municipalities' trees while preserving their saved placements", async () => {
    const prefs = fixture(["section:setup", key(FIRST), "section:work", "section:cargo", "section:platform"]);
    const first = mount(); await menuReady(); first.unmount();
    prefs.roots([root(SECOND, "Marina slips")]);
    server.use(http.get("*/api/v1/tenant", () => HttpResponse.json({ ...defaultTenant, slug: "gloucester" })));
    const second = mount(); const menu = await menuReady();
    expect(within(menu).queryByRole("link", { name: "Kayak racks" })).toBeNull();
    expect(within(within(menu).getByRole("region", { name: "Manifest" })).getByRole("link", { name: "Marina slips" })).toBeInTheDocument();
    await second.user.click(within(menu).getByRole("button", { name: "Arrange menu" }));
    within(menu).getByRole("button", { name: "Move Marina slips" }).focus(); await second.user.keyboard("{Home}");
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    await second.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes[0]).toContain(key(FIRST)); expect(prefs.writes[0]).toContain(key(SECOND, "gloucester"));
    second.unmount(); prefs.roots([root(FIRST, "Kayak racks")]);
    server.use(http.get("*/api/v1/tenant", () => HttpResponse.json(defaultTenant)));
    mount(); const returned = await menuReady();
    expect(within(within(returned).getByRole("region", { name: "Engine Room" })).getByRole("link", { name: "Kayak racks" })).toBeInTheDocument();
    expect(within(returned).queryByRole("link", { name: "Marina slips" })).toBeNull();
  });

  it("keeps Permits available and prevents saving while the tree list is unavailable", async () => {
    fixture(); let fail = true;
    server.use(http.get("*/api/v1/admin/inventory", () => fail ? new HttpResponse(null, { status: 500 }) : HttpResponse.json([])));
    mount(); const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    expect(await within(menu).findByRole("alert")).toHaveTextContent("Could not refresh the location links");
    expect(within(menu).getByRole("link", { name: "Permits" })).toHaveAttribute("href", "/console/permit-types");
    expect(within(menu).getByRole("button", { name: "Arrange menu" })).toBeDisabled();
    fail = false; act(() => window.dispatchEvent(new Event("focus"))); await menuReady();
    expect(within(menu).queryByRole("alert")).toBeNull();
  });
});
