import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { ChargesView } from "./AdminCharges";

const charge = (over: object) => ({
  id: "c1", kind: "permit_fee", description: "Dock box permit", amountCents: 5000, glCode: "4300", status: "owed",
  createdAt: "2026-09-01T00:00:00Z", holderUserId: "u7", holderEmail: "jane@x.test", holderName: "Jane Boater", ...over,
});

function setup(charges: object[], status = 204) {
  const calls: [string, unknown][] = [];
  server.use(
    http.get("*/api/v1/admin/charges", () => HttpResponse.json(charges)),
    http.post("*/api/v1/admin/charges/:id/record-payment", async ({ params, request }) => {
      calls.push([`pay ${String(params.id)}`, await request.json()]);
      return new HttpResponse(null, { status });
    }),
    http.post("*/api/v1/admin/charges/:id/void", ({ params }) => {
      calls.push([`void ${String(params.id)}`, null]);
      return new HttpResponse(null, { status });
    }),
    http.post("*/api/v1/admin/charges/export", async ({ request }) => {
      calls.push(["export", await request.json()]);
      return HttpResponse.text("Charge\r\n");
    }),
  );
  return calls;
}

describe("ChargesView", () => {
  it("names each kind of charge, and filters by kind and status", async () => {
    setup([
      charge({}),
      charge({ id: "c2", kind: "product", description: "Ice", status: "paid", method: "card", cardBrand: "visa", cardLast4: "4242" }),
    ]);
    const { user } = renderWithProviders(<ChargesView brand="#0ea5e9" />, { route: "/console/permits?tab=payments&list=charges" });
    const row = (await screen.findByText("Ice")).closest("tr")!;
    expect(within(row).getByText("Product")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Filter by kind"), "permit_fee");
    expect(screen.queryByText("Ice")).not.toBeInTheDocument();
    await user.click(screen.getByRole("tab", { name: /Paid/ }));
    expect(await screen.findByText("No charges match.")).toBeInTheDocument();
  });

  it("records a payment and voids from the panel of the charge", async () => {
    const calls = setup([charge({})]);
    const { user } = renderWithProviders(<ChargesView brand="#0ea5e9" />, { route: "/console/permits" });
    await user.click(await screen.findByRole("button", { name: "Manage Dock box permit" }));
    const panel = screen.getByRole("region", { name: "Charge Dock box permit" });
    await user.type(within(panel).getByLabelText(/Reference/), "#12");
    await user.click(within(panel).getByRole("button", { name: "Record" }));
    await waitFor(() => expect(calls).toEqual([["pay c1", { method: "cash", reference: "#12" }]]));
    await user.click(within(panel).getByRole("button", { name: "Void" }));
    await waitFor(() => expect(calls.at(-1)).toEqual(["void c1", null]));
    await user.click(within(panel).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("region", { name: "Charge Dock box permit" })).not.toBeInTheDocument();
  });

  it("says when a payment is refused", async () => {
    setup([charge({})], 409);
    const { user } = renderWithProviders(<ChargesView brand="#0ea5e9" />, { route: "/console/permits" });
    await user.click(await screen.findByRole("button", { name: "Manage Dock box permit" }));
    await user.click(screen.getByRole("button", { name: "Record" }));
    expect(await screen.findByText("Could not record payment.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Void" }));
    expect(await screen.findByText("Could not void charge.")).toBeInTheDocument();
  });

  it("exports the charges that the list shows", async () => {
    const calls = setup([charge({}), charge({ id: "c2", description: "Ice", kind: "product" })]);
    const { user } = renderWithProviders(<ChargesView brand="#0ea5e9" />, { route: "/console/permits?kind=product" });
    await screen.findByText("Ice");
    await user.click(screen.getByRole("button", { name: "Export" }));
    const dialog = screen.getByRole("dialog", { name: "Export charges" });
    expect(dialog).toHaveTextContent("The file holds the 1 charge that this list shows");
    await user.click(within(dialog).getByRole("button", { name: "Export" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]).toMatchObject(["export", { selectedIds: ["c2"] }]);
  });
});
