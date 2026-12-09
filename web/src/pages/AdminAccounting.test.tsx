import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import AdminAccounting from "./AdminAccounting";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { server } from "../test/server";

const line = (over: Record<string, unknown>) => ({
  chargeId: "c1", kind: "manual", description: "Dock slip", amountCents: 30000, glCode: "7300-DOCK",
  method: "check", reference: "#1", at: "2026-09-10T15:00:00Z", invoiceId: "i1", invoiceReference: "2026-0001",
  holderUserId: "u1", holderName: "Ann Lee", holderEmail: "ann@x.test", clearing: false, ageDays: 0, ...over,
});

const earned = {
  from: "2026-09-01", to: "2026-09-30", timeZone: "UTC",
  collectedCents: 32500, refundedCents: 2500, netCents: 30000, clearingCents: 0,
  byGlCode: [
    { glCode: "6000-MISC", description: "Miscellaneous", collectedCents: 2500, refundedCents: 2500, netCents: 0, owedCents: 0 },
    { glCode: "7300-DOCK", description: "", collectedCents: 30000, refundedCents: 0, netCents: 30000, owedCents: 0 },
  ],
  byMethod: [{ method: "check", collectedCents: 32500, refundedCents: 2500, netCents: 30000 }],
  collected: [line({}), line({ chargeId: "c2", description: "Cleat", amountCents: 2500, glCode: "6000-MISC" })],
  refunded: [line({ chargeId: "c2", description: "Cleat", amountCents: 2500, glCode: "6000-MISC", at: "2026-09-12T15:00:00Z" })],
};

const owed = {
  asOf: "2026-09-30T12:00:00Z", totalCents: 1500,
  aging: { currentCents: 0, days31To60Cents: 1500, days61To90Cents: 0, over90Cents: 0 },
  byGlCode: [{ glCode: "6000-MISC", description: "Miscellaneous", collectedCents: 0, refundedCents: 0, netCents: 0, owedCents: 1500 }],
  byHolder: [{ holderUserId: "u1", name: "Ann Lee", email: "ann@x.test", owedCents: 1500, oldestAt: "2026-08-16T12:00:00Z", lines: 1 }],
  lines: [line({ chargeId: "c3", description: "Line disposal", amountCents: 1500, glCode: "6000-MISC", ageDays: 45, method: "" })],
};

describe("AdminAccounting", () => {
  it("shows revenue by GL code and method, and asks for the chosen range", async () => {
    const asked: URLSearchParams[] = [];
    server.use(
      http.get("*/api/v1/admin/accounting/earned", ({ request }) => {
        asked.push(new URL(request.url).searchParams);
        return HttpResponse.json(earned);
      }),
    );
    const { user } = renderWithProviders(<AdminAccounting />, { route: "/console/accounting" });

    expect(await screen.findByText(/Revenue and Accounts receivable/)).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Revenue", selected: true })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Accounts receivable", selected: false })).toBeInTheDocument();

    const byGL = await screen.findByRole("table", { name: "By GL code" });
    expect(within(byGL).getByText("7300-DOCK")).toBeInTheDocument();
    expect(within(byGL).getByText("Total").closest("tr")).toHaveTextContent("$325.00−$25.00$300.00");
    expect(screen.getByText("Net earned").parentElement).toHaveTextContent("$300.00");
    const all = screen.getByRole("table", { name: /Every payment and refund \(3\)/ });
    expect(within(all).getByText("Refund")).toBeInTheDocument();
    expect(asked[0].get("from")).toMatch(/^\d{4}-\d{2}-01$/);
    expect(asked[0].get("tz")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Last year" }));
    const y = new Date().getFullYear() - 1;
    await screen.findByRole("button", { name: "Last year", pressed: true });
    expect(asked.at(-1)?.get("from")).toBe(`${y}-01-01`);
    expect(asked.at(-1)?.get("to")).toBe(`${y}-12-31`);
  });

  it("keeps ?tab=earned working for the Revenue tab", async () => {
    server.use(http.get("*/api/v1/admin/accounting/earned", () => HttpResponse.json(earned)));
    renderWithProviders(<AdminAccounting />, { route: "/console/accounting?tab=earned" });

    expect(await screen.findByRole("tab", { name: "Revenue", selected: true })).toBeInTheDocument();
    expect(await screen.findByRole("table", { name: "By GL code" })).toBeInTheDocument();
  });

  it("says so when nothing was paid", async () => {
    server.use(
      http.get("*/api/v1/admin/accounting/earned", () =>
        HttpResponse.json({ ...earned, collectedCents: 0, refundedCents: 0, netCents: 0, byGlCode: [], byMethod: [], collected: [], refunded: [] })),
    );
    renderWithProviders(<AdminAccounting />, { route: "/console/accounting" });
    expect(await screen.findByText("No payments or refunds in this period.")).toBeInTheDocument();
  });

  it("shows accounts receivable by age, GL code and person, on the owed tab", async () => {
    server.use(http.get("*/api/v1/admin/accounting/owed", () => HttpResponse.json(owed)));
    renderWithProviders(<AdminAccounting />, { route: "/console/accounting?tab=owed" });

    expect(await screen.findByRole("tab", { name: "Accounts receivable", selected: true })).toBeInTheDocument();
    expect((await screen.findByText("Total owed")).parentElement).toHaveTextContent("$15.00");
    expect(screen.getByText("31–60 days").parentElement).toHaveTextContent("$15.00");
    const people = screen.getByRole("table", { name: /By person/ });
    expect(within(people).getByRole("link", { name: "Ann Lee" })).toHaveAttribute("href", "/console/users/u1");
    const lines = screen.getByRole("table", { name: /Every owed line/ });
    expect(within(lines).getByRole("link", { name: "2026-0001" })).toHaveAttribute("href", "/console/invoices/i1");
    expect(within(lines).getByText("45")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Download CSV" })).toBeEnabled();
  });
});
