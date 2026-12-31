import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { InvoicesView } from "./AdminInvoices";
import { refundMenuText } from "../invoice/InvoiceAdminActions";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

const openInvoice = {
  id: "inv-1",
  reference: "2026-0042",
  status: "open",
  memo: "",
  issuedAt: "2026-09-18T12:00:00Z",
  paidAt: null,
  totalCents: 35000,
  balanceCents: 35000,
  holderUserId: "u1",
  holderEmail: "bo@x.test",
  holderName: "Bo Boater",
  payments: [],
};

const glList = [{ id: "gl-1", code: "6000-MISC", description: "Misc", active: true }];
const users = [{ id: "u1", email: "bo@x.test", displayName: "Bo Boater" }];

function baseHandlers(overrides: {
  invoices?: object[];
  onRecord?: (id: string, body: Record<string, unknown>) => void;
  onVoid?: (id: string) => void;
  onResend?: (id: string, body: Record<string, unknown> | null) => void;
  onSendOpen?: (body: Record<string, unknown>) => void;
  onCreate?: (body: Record<string, unknown>) => void;
  recordStatus?: number;
  voidStatus?: number;
  createRefusal?: { message: string; field: string };
}) {
  server.use(
    http.get("*/api/v1/admin/invoices", () => HttpResponse.json(overrides.invoices ?? [openInvoice])),
    http.get("*/api/v1/admin/gl-codes", () => HttpResponse.json(glList)),
    http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json(users)),
    http.post("*/api/v1/admin/invoices", async ({ request }) => {
      overrides.onCreate?.((await request.json()) as Record<string, unknown>);
      if (overrides.createRefusal) return HttpResponse.json(overrides.createRefusal, { status: 400 });
      return HttpResponse.json({ ...openInvoice, id: "inv-new", reference: "2026-0043" });
    }),
    http.post("*/api/v1/admin/invoices/:id/record-payment", async ({ params, request }) => {
      overrides.onRecord?.(params.id as string, (await request.json()) as Record<string, unknown>);
      return new HttpResponse(null, { status: overrides.recordStatus ?? 204 });
    }),
    http.post("*/api/v1/admin/invoices/:id/void", ({ params }) => {
      overrides.onVoid?.(params.id as string);
      return new HttpResponse(null, { status: overrides.voidStatus ?? 204 });
    }),
    http.post("*/api/v1/admin/invoices/:id/resend", async ({ params, request }) => {
      const text = await request.text();
      overrides.onResend?.(params.id as string, text ? (JSON.parse(text) as Record<string, unknown>) : null);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("*/api/v1/admin/invoices/send-open", async ({ request }) => {
      overrides.onSendOpen?.((await request.json()) as Record<string, unknown>);
      return HttpResponse.json({ sent: 3, skipped: 1 });
    }),
  );
}

type User = ReturnType<typeof renderWithProviders>["user"];

/** The actions of an invoice are in the panel that Manage opens. */
async function manage(user: User, reference = "2026-0042") {
  await user.click(await screen.findByRole("button", { name: `Manage invoice ${reference}` }));
  return screen.getByRole("region", { name: `Invoice ${reference}` });
}

describe("AdminInvoices (InvoicesView)", () => {
  it("lists invoices with reference, holder, total, and due amount", async () => {
    baseHandlers({});
    renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    expect(await screen.findByText("2026-0042")).toBeInTheDocument();
    expect(screen.getByText(/bo boater/i)).toBeInTheDocument();
    expect(screen.getAllByText("$350.00")).toHaveLength(2); // the total and the balance
    expect(screen.getByRole("columnheader", { name: /balance due/i })).toBeInTheDocument();
  });

  it("exports the invoices that the list shows, in its order", async () => {
    const bodies: Record<string, unknown>[] = [];
    baseHandlers({
      invoices: [
        { ...openInvoice, id: "inv-a", reference: "2026-0001", memo: "Ice" },
        { ...openInvoice, id: "inv-b", reference: "2026-0002", memo: "Dock" },
        { ...openInvoice, id: "inv-c", reference: "2026-0003", memo: "Dock", status: "paid" },
        { ...openInvoice, id: "inv-d", reference: "2026-0004", memo: "Dock" },
      ],
    });
    server.use(
      http.post("*/api/v1/admin/invoices/export", async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.text("Invoice\r\n");
      }),
    );
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, {
      route: "/console/permits?tab=payments&view=open&q=dock&sort=reference&dir=desc",
    });
    await screen.findByText("2026-0004");
    await user.click(screen.getByRole("button", { name: "Export" }));
    const dialog = screen.getByRole("dialog", { name: "Export invoices" });
    expect(dialog).toHaveTextContent("The file holds the 2 invoices that this list shows on all its pages.");
    await user.click(within(dialog).getByRole("checkbox", { name: "Email" }));
    await user.click(within(dialog).getByRole("button", { name: "Export" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({
      selectedIds: ["inv-d", "inv-b"],
      columns: ["reference", "customer", "email", "status", "issued", "total", "balance", "memo"],
    });
  });

  it("records an offline payment on an open invoice", async () => {
    const recorded: [string, Record<string, unknown>][] = [];
    baseHandlers({ onRecord: (id, body) => recorded.push([id, body]) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    await manage(user);
    await user.type(screen.getByLabelText(/payment reference for 2026-0042/i), "#987");
    await user.click(screen.getByRole("button", { name: /record payment/i }));

    expect(await screen.findByText("Payment recorded.")).toBeInTheDocument();
    expect(recorded).toEqual([["inv-1", { method: "check", reference: "#987" }]]);
  });

  it("records a part-payment when the harbormaster enters an amount", async () => {
    const recorded: [string, Record<string, unknown>][] = [];
    baseHandlers({ onRecord: (id, body) => recorded.push([id, body]) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    await manage(user);
    await user.type(screen.getByLabelText(/amount paid for 2026-0042/i), "25");
    await user.click(screen.getByRole("button", { name: /record payment/i }));

    expect(await screen.findByText("Part-payment recorded.")).toBeInTheDocument();
    expect(recorded).toEqual([["inv-1", { method: "check", amountCents: 2500 }]]);
  });

  it("explains payment conflicts without assuming the invoice is already paid", async () => {
    baseHandlers({ recordStatus: 409 });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    await manage(user);
    await user.click(screen.getByRole("button", { name: /record payment/i }));

    expect(await screen.findByText(/may already be settled or have an active online checkout/i)).toBeInTheDocument();
  });

  it("explains void conflicts without assuming paid lines", async () => {
    baseHandlers({ voidStatus: 409 });
    const confirmSpy = window.confirm;
    window.confirm = () => true;
    try {
      const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
      await manage(user);
      await user.click(screen.getByRole("button", { name: /^void$/i }));

      expect(await screen.findByText(/may have a payment or an active online checkout/i)).toBeInTheDocument();
    } finally {
      window.confirm = confirmSpy;
    }
  });

  it("voids after confirm", async () => {
    const voided: string[] = [];
    baseHandlers({ onVoid: (id) => voided.push(id) });
    const confirmSpy = window.confirm;
    window.confirm = () => true;
    try {
      const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
      await manage(user);
      await user.click(screen.getByRole("button", { name: /^void$/i }));
      await waitFor(() => expect(voided).toEqual(["inv-1"]));
    } finally {
      window.confirm = confirmSpy;
    }
  });

  it("emails one invoice with a note, and says when it was last emailed", async () => {
    const sent: [string, Record<string, unknown> | null][] = [];
    baseHandlers({
      invoices: [{ ...openInvoice, lastEmailedAt: "2026-09-20T14:00:00Z" }],
      onResend: (id, body) => sent.push([id, body]),
    });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await manage(user);
    expect(screen.getByText(/Emailed Sep 20, 2026/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Email invoice" }));
    const panel = screen.getByRole("group", { name: "Email invoice 2026-0042" });
    expect(panel).toHaveTextContent("to bo@x.test");
    await user.type(within(panel).getByLabelText(/Note/), "Due before May.");
    await user.click(within(panel).getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sent).toEqual([["inv-1", { note: "Due before May." }]]));
    expect(await screen.findByText("Invoice 2026-0042 emailed to bo@x.test.")).toBeInTheDocument();
  });

  it("emails every open invoice, skipping recent ones by default", async () => {
    let body: Record<string, unknown> | null = null;
    baseHandlers({ onSendOpen: (b) => (body = b) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await screen.findByText("2026-0042");
    await user.click(screen.getByRole("button", { name: "Email open invoices" }));
    const panel = screen.getByRole("group", { name: "Email open invoices" });
    expect(panel).toHaveTextContent("(1 open)");
    await user.click(within(panel).getByRole("button", { name: "Send" }));
    await waitFor(() => expect(body).toEqual({ skipSentWithinDays: 7 }));
    expect(await screen.findByText("Emailed 3 invoices. Skipped 1 emailed in the last 7 days.")).toBeInTheDocument();
  });

  it("creates a manual invoice with cents + glCodeId from the form", async () => {
    let created: Record<string, unknown> | null = null;
    baseHandlers({ onCreate: (b) => (created = b) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    await screen.findByText("2026-0042");
    await user.click(screen.getByRole("button", { name: /new invoice/i }));
    await user.selectOptions(screen.getByLabelText(/customer to invoice/i), "u1");
    await user.type(screen.getByPlaceholderText("Dock repair"), "Repairs");
    await user.type(screen.getByLabelText("Line 1 description"), "Cleat replacement");
    await user.type(screen.getByLabelText("Line 1 amount"), "25");
    await user.type(document.getElementById("inv-line-0-gl") as HTMLInputElement, "6000-MISC");
    await user.click(await screen.findByRole("button", { name: /6000-MISC/ }));
    await user.click(screen.getByRole("button", { name: "Create and email" }));

    expect(await screen.findByText("Invoice created and emailed.")).toBeInTheDocument();
    expect(created).toMatchObject({
      holderUserId: "u1",
      memo: "Repairs",
      sendEmail: true,
      lines: [{ description: "Cleat replacement", amountCents: 2500, glCodeId: "gl-1" }],
    });
  });

  it("shows the server's reason when a line has an inactive GL code", async () => {
    const message = "Line 1: 6000-MISC is not an active GL code. Choose another one.";
    baseHandlers({ createRefusal: { message, field: "lines[0].glCodeId" } });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await screen.findByText("2026-0042");
    await user.click(screen.getByRole("button", { name: /new invoice/i }));
    await user.selectOptions(screen.getByLabelText(/customer to invoice/i), "u1");
    await user.type(screen.getByLabelText("Line 1 description"), "Cleat replacement");
    await user.type(screen.getByLabelText("Line 1 amount"), "25");
    await user.type(document.getElementById("inv-line-0-gl") as HTMLInputElement, "6000-MISC");
    await user.click(await screen.findByRole("button", { name: /6000-MISC/ }));
    await user.click(screen.getByRole("button", { name: "Create and email" }));
    expect(await screen.findByText(message)).toBeInTheDocument();
  });

  it("creates an invoice without emailing it", async () => {
    let created: Record<string, unknown> | null = null;
    baseHandlers({ onCreate: (b) => (created = b) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await screen.findByText("2026-0042");
    await user.click(screen.getByRole("button", { name: /new invoice/i }));
    await user.selectOptions(screen.getByLabelText(/customer to invoice/i), "u1");
    await user.type(screen.getByLabelText("Line 1 description"), "Cleat replacement");
    await user.type(screen.getByLabelText("Line 1 amount"), "25");
    await user.type(document.getElementById("inv-line-0-gl") as HTMLInputElement, "6000-MISC");
    await user.click(await screen.findByRole("button", { name: /6000-MISC/ }));
    await user.click(screen.getByLabelText("Email it to them now"));
    await user.click(screen.getByRole("button", { name: "Create invoice" }));
    expect(await screen.findByText(/Email it when you are ready/)).toBeInTheDocument();
    expect(created).toMatchObject({ sendEmail: false });
  });

  it("clears a selected GL id when the visible code is edited", async () => {
    let created: Record<string, unknown> | null = null;
    baseHandlers({ onCreate: (body) => (created = body) });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });

    await screen.findByText("2026-0042");
    await user.click(screen.getByRole("button", { name: /new invoice/i }));
    await user.selectOptions(screen.getByLabelText(/customer to invoice/i), "u1");
    await user.type(screen.getByLabelText("Line 1 description"), "Cleat replacement");
    await user.type(screen.getByLabelText("Line 1 amount"), "25");
    const glInput = document.getElementById("inv-line-0-gl") as HTMLInputElement;
    await user.type(glInput, "6000-MISC");
    await user.click(await screen.findByRole("button", { name: /6000-MISC/ }));
    await user.type(glInput, "-TYPO");
    await user.click(screen.getByRole("button", { name: "Create and email" }));

    expect(await screen.findByText(/every line needs.*gl code/i)).toBeInTheDocument();
    expect(created).toBeNull();
  });

  it("refunds from a drop-down menu that asks whether the permit continues", async () => {
    const refunded: { id: string; cancelPermit?: boolean }[] = [];
    let accepted = false;
    const paid = {
      ...openInvoice,
      id: "inv-2",
      reference: "2026-0043",
      status: "paid",
      balanceCents: 0,
      payments: [{
        id: "pay-7",
        amountCents: 35000,
        method: "card",
        status: "succeeded",
        reference: "pi_7",
        cardBrand: "visa",
        cardLast4: "4242",
        refundStatus: "none",
        refundedAmountCents: 0,
        charges: [{
          id: "charge-7",
          invoiceId: "inv-2",
          invoiceReference: "2026-0043",
          description: "Dock slip",
          amountCents: 35000,
          status: "paid",
        }],
      }],
    };
    server.use(
      http.get("*/api/v1/admin/invoices", () =>
        HttpResponse.json([{
          ...paid,
          payments: paid.payments.map((payment) => ({
            ...payment,
            refundStatus: accepted ? "pending" : "none",
          })),
        }]),
      ),
      http.get("*/api/v1/admin/gl-codes", () => HttpResponse.json(glList)),
      http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json(users)),
      http.post("*/api/v1/admin/payments/:id/refund", async ({ params, request }) => {
        const body = (await request.json()) as { cancelPermit?: boolean };
        refunded.push({ id: params.id as string, cancelPermit: body.cancelPermit });
        accepted = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await manage(user, "2026-0043");
    // Opening the menu sends nothing; it asks the question first.
    await user.click(screen.getByRole("button", { name: /refund \$350\.00 payment/i }));
    const menu = screen.getByRole("group", { name: "Refund options" });
    expect(within(menu).getByText("Refund the $350.00 Visa •••• 4242 payment?")).toBeInTheDocument();
    expect(within(menu).getByText(/Stripe returns \$350\.00 to Visa •••• 4242\./)).toBeInTheDocument();
    // The invoice lists its payments with the card that paid.
    expect(within(screen.getByRole("list", { name: "Payments on 2026-0043" })).getByText(/\$350\.00 by Visa •••• 4242/)).toBeInTheDocument();
    expect(refunded).toEqual([]);
    // "Keep the payment" closes it without refunding.
    await user.click(within(menu).getByRole("button", { name: "Keep the payment" }));
    expect(screen.queryByRole("group", { name: "Refund options" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /refund \$350\.00 payment/i }));
    await user.click(screen.getByRole("button", { name: /^Refund only/ }));
    await waitFor(() => expect(refunded).toEqual([{ id: "pay-7", cancelPermit: false }]));
    expect(await screen.findByText("Refund issued. The permit stays active and its fee is owed again.")).toBeInTheDocument();
    expect(await screen.findByText("Refund pending in Stripe")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /refund \$350\.00 payment/i })).not.toBeInTheDocument();
  });

  it("shows a clearing and a failed bank payment, and offers no refund on either", async () => {
    const bank = (over: Record<string, unknown>) => ({
      amountCents: 35000, method: "us_bank_account", reference: "pi_b", cardBrand: "us_bank_account", cardLast4: "6789",
      refundStatus: "none", refundedAmountCents: 0, createdAt: "2026-09-20T12:00:00Z", achFailedAt: null,
      charges: [{ id: "c1", invoiceId: "inv-1", invoiceReference: "2026-0042", description: "Dock slip", amountCents: 35000, status: "paid" }],
      ...over,
    });
    baseHandlers({
      invoices: [{
        ...openInvoice,
        payments: [
          bank({ id: "pay-clear", status: "processing" }),
          bank({ id: "pay-fail", status: "failed", achFailedAt: "2026-09-24T12:00:00Z", charges: [] }),
        ],
      }],
    });
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await manage(user);
    const list = await screen.findByRole("list", { name: "Payments on 2026-0042" });
    expect(within(list).getByText("$350.00 by Bank •••• 6789 · clearing")).toBeInTheDocument();
    const failedDate = new Date("2026-09-24T12:00:00Z").toLocaleDateString();
    expect(within(list).getByText(`$350.00 by Bank •••• 6789 · failed ${failedDate}`)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /refund \$350\.00 payment/i })).not.toBeInTheDocument();
  });

  it("shows the server's reason when a refund is refused", async () => {
    const paid = {
      ...openInvoice, status: "paid", balanceCents: 0,
      payments: [{
        id: "pay-9", amountCents: 35000, method: "card", status: "succeeded", reference: "pi_9",
        cardBrand: "visa", cardLast4: "4242", refundStatus: "none", refundedAmountCents: 0,
        charges: [{ id: "c9", invoiceId: "inv-1", invoiceReference: "2026-0042", description: "Dock slip", amountCents: 35000, status: "paid" }],
      }],
    };
    baseHandlers({ invoices: [paid] });
    server.use(
      http.post("*/api/v1/admin/payments/:id/refund", () =>
        HttpResponse.json({ message: "Wait until the bank payment clears before refunding it." }, { status: 409 }),
      ),
    );
    const { user } = renderWithProviders(<InvoicesView brand="#0ea5e9" />, { route: "/console/permits" });
    await user.click(await screen.findByRole("button", { name: /^Manage invoice/ }));
    await user.click(await screen.findByRole("button", { name: /refund \$350\.00 payment/i }));
    await user.click(screen.getByRole("button", { name: /^Refund only/ }));
    expect(await screen.findByText("Wait until the bank payment clears before refunding it.")).toBeInTheDocument();
  });
});

describe("refundMenuText", () => {
  const charges = [
    { invoiceReference: "2026-0002", description: "Dock Box permit", amountCents: 5000 },
    { invoiceReference: "2026-0002", description: "Card processing fee", amountCents: 181 },
  ];

  it("names the card when Stripe has told us which card paid", () => {
    const t = refundMenuText({ amountCents: 5181, method: "card", cardBrand: "mastercard", cardLast4: "4444", charges });
    expect(t.question).toBe("Refund the $51.81 Mastercard •••• 4444 payment?");
    expect(t.money).toContain("Stripe returns $51.81 to Mastercard •••• 4444.");
  });

  it("tells the harbormaster that Stripe returns a card payment by itself", () => {
    const t = refundMenuText({ amountCents: 5181, method: "card", charges });
    expect(t.question).toBe("Refund the $51.81 card payment?");
    expect(t.lines).toContain("2026-0002: Card processing fee ($1.81)");
    expect(t.money).toContain("Stripe returns $51.81 to the card that paid.");
    expect(t.money).not.toMatch(/office must return/);
  });

  it("tells the harbormaster that an offline refund moves no money by itself", () => {
    const t = refundMenuText({ amountCents: 5000, method: "check", charges: charges.slice(0, 1) });
    expect(t.question).toBe("Refund the $50.00 check payment?");
    expect(t.money).toContain("No money moves by itself: the office must return $50.00 to the payer.");
    expect(t.money).not.toMatch(/Stripe/);
    expect(refundMenuText({ amountCents: 100, method: "other", charges: [] }).question).toBe("Refund the $1.00 payment?");
  });

  it("names a bank payment and says Stripe returns it to the bank account", () => {
    const t = refundMenuText({ amountCents: 35000, method: "us_bank_account", cardBrand: "us_bank_account", cardLast4: "6789", charges: [] });
    expect(t.question).toBe("Refund the $350.00 Bank •••• 6789 payment?");
    expect(t.money).toContain("Stripe returns $350.00 to Bank •••• 6789.");
    expect(refundMenuText({ amountCents: 100, method: "us_bank_account", charges: [] }).money).toContain("the bank account that paid");
  });

  it("says what each choice does to the permit", () => {
    const t = refundMenuText({ amountCents: 100, method: "cash", charges: [] });
    expect(t.cancel).toMatch(/revoked/);
    expect(t.only).toMatch(/stays active and goes back to unpaid/);
  });
});
