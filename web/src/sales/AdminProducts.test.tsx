import { describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import AdminProducts from "./AdminProducts";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

const codes = [
  { id: "gl-ice", code: "4100-ICE", description: "Ice", active: true, permitTypeCount: 0, usedByFee: false, chargeCount: 0 },
  { id: "gl-off", code: "9500-OFF", description: "Old", active: false, permitTypeCount: 0, usedByFee: false, chargeCount: 0 },
];
const ice = { id: "p-ice", name: "Ice", unit: "bag", priceCents: 500, glCodeId: "gl-ice", glCode: "4100-ICE", glCodeUsable: true, active: true, position: 0, saleCount: 3, onlineSale: "off" };
const bait = { id: "p-bait", name: "Bait", unit: "each", priceCents: 300, glCodeId: "gl-ice", glCode: "4100-ICE", glCodeUsable: true, active: true, position: 1, saleCount: 0, onlineSale: "off" };

function mount(products: object[], extra: Parameters<typeof server.use> = []) {
  let list = products;
  server.use(
    http.get("*/api/v1/admin/products", ({ request }) =>
      HttpResponse.json(new URL(request.url).searchParams.get("archived") === "true" ? [] : list),
    ),
    http.get("*/api/v1/admin/gl-codes", () => HttpResponse.json(codes)),
    ...extra,
  );
  const set = (l: object[]) => (list = l);
  return { ...renderWithProviders(<AdminProducts />), set };
}

describe("Products", () => {
  it("lists products; a sold one has no Delete; an online product says so", async () => {
    mount([{ ...ice, onlineSale: "anyone" }, bait]);
    const table = await screen.findByRole("table", { name: "Products" });
    const row = within(table).getByRole("button", { name: "Edit Ice" }).closest("tr")!;
    expect(row).toHaveTextContent("$5.00 / bag");
    expect(row).toHaveTextContent("4100-ICE");
    expect(within(row).getByRole("cell", { name: "3" })).toBeInTheDocument();
    expect(within(table).getAllByText("Anyone with an email")).toHaveLength(1);
    expect(within(table).getAllByRole("button", { name: /^Delete/ })).toHaveLength(1);
  });

  it("finds products with the View Tabs, the search and the online filter, and opens a row to edit", async () => {
    const rope = { ...bait, id: "p-rope", name: "Rope", active: false, position: 2 };
    const fuel = { ...bait, id: "p-fuel", name: "Fuel", glCodeUsable: false, onlineSale: "members", position: 3 };
    const { user } = mount([ice, bait, rope, fuel]);
    const names = () =>
      within(screen.getByRole("table", { name: "Products" }))
        .getAllByRole("button", { name: /^Edit / })
        .map((b) => b.getAttribute("aria-label")!.slice(5));
    await screen.findByRole("table", { name: "Products" });
    expect(names()).toEqual(["Ice", "Bait", "Rope", "Fuel"]);
    expect(screen.getByRole("tab", { name: /^All\s*4$/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("Needs a GL code")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^Inactive\s*1$/ }));
    expect(names()).toEqual(["Rope"]);
    await user.click(screen.getByRole("tab", { name: /^All\s*4$/ }));
    await user.selectOptions(screen.getByLabelText("Filter by online sale"), "members");
    expect(names()).toEqual(["Fuel"]);
    await user.selectOptions(screen.getByLabelText("Filter by online sale"), "");
    await user.type(screen.getByLabelText("Search products"), "nothing");
    expect(screen.getByText("No products match these filters.")).toBeInTheDocument();
    await user.clear(screen.getByLabelText("Search products"));

    await user.click(screen.getByRole("button", { name: "Price" }));
    expect(names()[3]).toBe("Ice");
    await user.click(screen.getByRole("button", { name: "Rope" }));
    expect(screen.getByRole("form", { name: "Edit Rope" })).toBeInTheDocument();
  });

  it("shows a load error with Retry", async () => {
    let fail = true;
    const { user } = mount([]);
    server.use(
      http.get("*/api/v1/admin/products", () =>
        fail ? HttpResponse.json({ message: "Products are not available." }, { status: 500 }) : HttpResponse.json([]),
      ),
    );
    expect(await screen.findByText("Products are not available.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No products yet. Add the first one.")).toBeInTheDocument();
  });

  it("creates a product: Active waits for a usable GL code, then the form collapses", async () => {
    let body: Record<string, unknown> | null = null;
    const r = mount([], [
      http.post("*/api/v1/admin/products", async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        r.set([ice]);
        return HttpResponse.json(ice);
      }),
    ]);
    const { user } = r;
    await user.click(await screen.findByRole("button", { name: "New product" }));
    const form = screen.getByRole("form", { name: "New product" });
    await user.type(within(form).getByLabelText("Name"), "Ice");
    await user.clear(within(form).getByLabelText("Unit"));
    await user.type(within(form).getByLabelText("Unit"), "bag");
    await user.type(within(form).getByLabelText("Price"), "5");
    const active = within(form).getByRole("checkbox", { name: /Active/ });
    expect(active).toBeDisabled();
    expect(within(form).getByText("Choose a GL code first.")).toBeInTheDocument();
    await user.click(within(form).getByRole("combobox", { name: "GL code" }));
    await user.click(within(form).getByRole("button", { name: /4100-ICE/ }));
    expect(active).toBeEnabled();
    expect(active).toBeChecked();
    // Sell online: off by default; the admin picks who may buy it from the home page.
    const online = within(form).getByRole("combobox", { name: "Sell online" });
    expect(online).toHaveValue("off");
    await user.selectOptions(online, "anyone");
    await user.click(within(form).getByRole("button", { name: "Add product" }));
    await waitFor(() => expect(body).toEqual({ name: "Ice", unit: "bag", priceCents: 500, glCodeId: "gl-ice", active: true, onlineSale: "anyone" }));
    await waitFor(() => expect(screen.queryByRole("form", { name: "New product" })).toBeNull());
    expect(await within(await screen.findByRole("table", { name: "Products" })).findByText("Ice")).toBeInTheDocument();
  });

  it("shows a 409 on the name under the name input", async () => {
    const { user } = mount([], [
      http.post("*/api/v1/admin/products", () => HttpResponse.json({ message: "A product named Ice already exists.", field: "name" }, { status: 409 })),
    ]);
    await user.click(await screen.findByRole("button", { name: "New product" }));
    const form = screen.getByRole("form", { name: "New product" });
    await user.type(within(form).getByLabelText("Name"), "Ice");
    await user.type(within(form).getByLabelText("Price"), "5");
    await user.click(within(form).getByRole("combobox", { name: "GL code" }));
    await user.click(within(form).getByRole("button", { name: /4100-ICE/ }));
    await user.click(within(form).getByRole("button", { name: "Add product" }));
    expect(await within(form).findByText("A product named Ice already exists.")).toBeInTheDocument();
  });

  it("shows a refusal on the unit under the Unit input, and flashes one with no input here", async () => {
    let n = 0;
    const { user } = mount([], [
      http.post("*/api/v1/admin/products", () =>
        n++ === 0
          ? HttpResponse.json({ message: "A unit is at most 30 characters.", field: "unit" }, { status: 400 })
          : HttpResponse.json({ message: "The position must be 0 or more.", field: "position" }, { status: 400 }),
      ),
    ]);
    await user.click(await screen.findByRole("button", { name: "New product" }));
    const form = screen.getByRole("form", { name: "New product" });
    await user.type(within(form).getByLabelText("Name"), "Ice");
    await user.type(within(form).getByLabelText("Price"), "5");
    await user.click(within(form).getByRole("combobox", { name: "GL code" }));
    await user.click(within(form).getByRole("button", { name: /4100-ICE/ }));
    await user.click(within(form).getByRole("button", { name: "Add product" }));
    expect(await within(form).findByText("A unit is at most 30 characters.")).toBeInTheDocument();
    expect(within(form).getByLabelText("Unit").className).toContain("border-red-500");
    await user.click(within(form).getByRole("button", { name: "Add product" }));
    expect(await screen.findByText("The position must be 0 or more.")).toBeInTheDocument();
  });

  it("edits in place: discrete controls save at once, typing debounces, validation blocks save, and Done flushes and closes", async () => {
    const bodies: Record<string, unknown>[] = [];
    const { user } = mount([ice], [
      http.put("*/api/v1/admin/products/p-ice", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        bodies.push(body);
        return HttpResponse.json({ ...ice, ...body });
      }),
    ]);
    await user.click(await screen.findByRole("button", { name: "Edit Ice" }));
    const form = screen.getByRole("form", { name: "Edit Ice" });
    expect(within(form).queryByRole("button", { name: "Save" })).toBeNull();
    expect(within(form).getByRole("button", { name: "Done" })).toBeInTheDocument();

    // Discrete select saves immediately.
    await user.selectOptions(within(form).getByRole("combobox", { name: "Sell online" }), "members");
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({ onlineSale: "members", glCodeId: "gl-ice", active: true });
    await waitFor(() => expect(within(form).getByRole("status")).toHaveTextContent("Saved ✓"));

    // Empty name shows inline error, blocks save, and keeps panel open on Done.
    const nameInput = within(form).getByLabelText("Name");
    await user.clear(nameInput);
    expect(within(form).getByText("Enter a name.")).toBeInTheDocument();
    await user.click(within(form).getByRole("button", { name: "Done" }));
    expect(screen.getByRole("form", { name: "Edit Ice" })).toBeInTheDocument();
    expect(bodies).toHaveLength(1);

    // Valid typing debounces and saves without clicking Done.
    await user.type(nameInput, "Crushed Ice");
    expect(within(form).getByRole("status")).toHaveTextContent("Changes waiting to be saved");
    await waitFor(() => expect(bodies).toHaveLength(2), { timeout: 2000 });
    expect(bodies[1]).toMatchObject({ name: "Crushed Ice" });
    await waitFor(() => expect(within(form).getByRole("status")).toHaveTextContent("Saved ✓"));

    // Editing price and clicking Done flushes and closes the panel.
    const price = within(form).getByLabelText("Price");
    await user.clear(price);
    await user.type(price, "6");
    await user.click(within(form).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(bodies).toHaveLength(3));
    expect(bodies[2]).toMatchObject({ name: "Crushed Ice", priceCents: 600 });
    await waitFor(() => expect(screen.queryByRole("form", { name: /Edit / })).toBeNull());
    expect(await screen.findByText(/\$6\.00 \/ bag/)).toBeInTheDocument();
  });

  it("keeps the edit panel open on error and recovers on Retry", async () => {
    let failNext = true;
    const { user } = mount([ice], [
      http.put("*/api/v1/admin/products/p-ice", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        if (failNext) return HttpResponse.json({ message: "Product save failed." }, { status: 500 });
        return HttpResponse.json({ ...ice, ...body });
      }),
    ]);
    await user.click(await screen.findByRole("button", { name: "Edit Ice" }));
    const form = screen.getByRole("form", { name: "Edit Ice" });
    const price = within(form).getByLabelText("Price");
    await user.clear(price);
    await user.type(price, "7");
    await user.click(within(form).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(within(form).getByRole("status")).toHaveTextContent("Product save failed."));
    expect(screen.getByRole("form", { name: "Edit Ice" })).toBeInTheDocument();

    failNext = false;
    await user.click(within(form).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(form).getByRole("status")).toHaveTextContent("Saved ✓"));
    await user.click(within(form).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("form", { name: "Edit Ice" })).toBeNull());
  });

  it("deletes an unsold product, and says why a delete is refused", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const { user } = mount([bait], [
      http.delete("*/api/v1/admin/products/p-bait", () =>
        HttpResponse.json({ message: "Bait has been sold, so it cannot be deleted. Make it inactive instead." }, { status: 409 }),
      ),
    ]);
    await user.click(await screen.findByRole("button", { name: "Delete Bait" }));
    expect(await screen.findByText("Bait has been sold, so it cannot be deleted. Make it inactive instead.")).toBeInTheDocument();
  });

  it("shows archived products and restores with the inline rename dialog on name conflict", async () => {
    let active = [ice];
    let archived = [
      { ...bait, name: "Ice", removedAt: "2026-12-09T12:00:00Z" },
      { ...bait, id: "p-clean", name: "Rope", removedAt: "2026-12-09T11:00:00Z" },
    ];
    const { user } = mount(active);
    server.use(
      http.get("*/api/v1/admin/products", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json(url.searchParams.get("archived") === "true" ? archived : active);
      }),
      http.post("*/api/v1/admin/products/:id/restore", async ({ params, request }) => {
        let body: { name?: string } = {};
        try { body = (await request.json()) as { name?: string }; } catch { body = {}; }
        const item = archived.find((p) => p.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        const nextName = body.name ?? item.name;
        if (active.some((p) => p.name.toLowerCase() === nextName.toLowerCase())) {
          return HttpResponse.json({ message: `An active product named "${nextName}" already exists.`, field: "name" }, { status: 400 });
        }
        const restored = { ...item, name: nextName, removedAt: null };
        archived = archived.filter((p) => p.id !== item.id);
        active = [...active, restored];
        return HttpResponse.json(restored);
      }),
    );

    await user.click(await screen.findByRole("tab", { name: /^Archived\s*2$/ }));
    const archList = screen.getByRole("table", { name: "Products" });
    expect(within(archList).getByText("Ice")).toBeInTheDocument();

    const cleanRow = within(archList).getByText("Rope").closest("tr")!;
    await user.click(within(cleanRow).getByRole("button", { name: "Restore" }));
    expect(await screen.findByText("Rope restored.")).toBeInTheDocument();

    const conflictRow = within(await screen.findByRole("table", { name: "Products" })).getByText("Ice").closest("tr")!;
    await user.click(within(conflictRow).getByRole("button", { name: "Restore" }));
    const dialog = await screen.findByRole("dialog", { name: "Restore product" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const input = within(dialog).getByLabelText("New name");
    await user.clear(input);
    await user.type(input, "Block Ice");
    await user.click(within(dialog).getByRole("button", { name: "Restore product" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("Block Ice restored.")).toBeInTheDocument();
    expect(await screen.findByText("No archived products.")).toBeInTheDocument();
  });
});
