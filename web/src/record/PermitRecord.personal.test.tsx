import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import userEvent from "@testing-library/user-event";
import PermitRecord from "./PermitRecord";
import { RecordHistory } from "./RecordHistory";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import { useLocation } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

// Shows the router state an invoice link passed, so a test can read it.
function InvoiceStateProbe() {
  const location = useLocation();
  return <p>Invoice from {(location.state as { from?: string } | null)?.from ?? "nowhere"}</p>;
}

const PERMIT_ID = "11111111-1111-1111-1111-111111111111";

const grantedView = {
  phase: "granted",
  permitId: PERMIT_ID,
  applicationId: "33333333-3333-3333-3333-333333333333",
  permitTypeName: "Kayak rack",
  permitNumber: "KAYAK-1",
  status: "active",
  conditional: false,
  periodStart: "2026-01-01",
  periodEnd: "2026-12-31",
  location: { kind: "spot", label: "Slot 1" },
  vesselName: "Sea Breeze",
  vesselType: "sailboat",
  vesselLoaFt: 28,
  holderName: "Jane Boater",
  holderEmail: "jane@x.test",
  approvedByName: "Boss Admin",
  fieldValues: {},
  charges: [
    {
      id: "c1",
      kind: "permit_fee",
      description: "Kayak rack permit",
      amountCents: 12000,
      glCode: "4200-KAYAK",
      status: "owed",
      permitId: PERMIT_ID,
      createdAt: "2026-01-01T00:00:00Z",
    },
  ],
  balanceCents: 12000,
  paymentState: "open",
  renewable: false,
  renewableNow: false,
  renewalGraceDays: 0,
  appliedAt: "2026-01-02T15:04:05Z",
  priceCents: 12000,
  // The server computes the fee; the page must render THAT, never priceCents (which is the
  // rate on a per-foot type). Keep the fixture shaped like the real response.
  pricingMode: "flat",
  minimumChargeCents: 0,
  estimatedFeeCents: 12000,
  billingPeriod: "seasonal",
  insurance: {
    insuredName: "Jane B. Trust",
    provider: "Acme Marine",
    policyNumber: "POL-123",
    effectiveDate: "2025-06-01",
    expiryDate: "2027-05-31",
  },
};

function mountKey(key: string, view: Record<string, unknown>) {
  server.use(
    http.get(`*/api/v1/permits/view/${key}`, () => HttpResponse.json(view)),
    http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
  );
  return renderWithProviders(<PermitRecord mode="personal" />, { route: `/permits/${key}`, path: "/permits/:key" });
}

describe("PermitRecord — personal view", () => {
  // These cases read the page as the HOLDER. An admin at the same URL gets the full record
  // page instead (see the admin case below).
  beforeEach(() => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, email: "jane@x.test", role: "user" })));
  });

  it("the personal view does not show an admin another person's record; it links to the admin view", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json(defaultMe)));
    mountKey("KAYAK-1", { ...grantedView, activity: [] });
    expect(await screen.findByText(/This record belongs to Jane Boater/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open it in the admin view →" })).toHaveAttribute("href", "/console/permits/KAYAK-1");
    // No record data and no admin page.
    expect(screen.queryByText("#KAYAK-1")).not.toBeInTheDocument();
    expect(screen.queryByText("Permit & payments")).not.toBeInTheDocument();
  });

  it("gives an admin who holds the permit their own view, with a link to the admin view", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, email: "jane@x.test" })));
    mountKey("KAYAK-1", grantedView);
    expect(await screen.findByText("#KAYAK-1")).toBeInTheDocument();
    // The holder page, not the admin record page.
    expect(screen.queryByText("Permit & payments")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Revoke permit" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open the admin view of this record →" })).toHaveAttribute(
      "href",
      "/console/permits/KAYAK-1",
    );
  });

  it("gives an admin who holds the permit the admin view at the admin URL", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, email: "jane@x.test" })),
      http.get("*/api/v1/permits/view/KAYAK-1", () => HttpResponse.json({ ...grantedView, activity: [] })),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/applications/:id/messages", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/applications/33333333-3333-3333-3333-333333333333", () =>
        HttpResponse.json({
          id: "33333333-3333-3333-3333-333333333333", kind: "", status: "granted", permitTypeName: "Kayak rack",
          fieldValues: {}, events: [], messages: [],
          applicant: { userId: "u1", email: "jane@x.test", displayName: "Jane Boater", accountStatus: "active", emailVerified: true },
          vesselSnapshot: {},
        }),
      ),
      http.get("*/api/v1/admin/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/profile-fields", () => HttpResponse.json({ fields: [], builtInFields: [] })),
      http.get("*/api/v1/permits/view/33333333-3333-3333-3333-333333333333", () => HttpResponse.json({ ...grantedView, activity: [] })),
    );
    renderWithProviders(<PermitRecord mode="admin" />, { route: "/console/permits/KAYAK-1", path: "/console/permits/:key" });
    expect(await screen.findByText("Permit & payments")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Revoke permit" })).toBeInTheDocument();
  });

  it("does not offer the admin view to a holder who is not an admin", async () => {
    mountKey("KAYAK-1", grantedView);
    expect(await screen.findByText("#KAYAK-1")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /admin view/ })).not.toBeInTheDocument();
  });

  it("links an owed fee to its invoice, and tells the invoice to come back to this permit", async () => {
    const view = { ...grantedView, charges: [{ ...grantedView.charges[0], invoiceId: "inv-5" }] };
    server.use(
      http.get("*/api/v1/permits/view/KAYAK-1", () => HttpResponse.json(view)),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/applications/:id/messages", () => HttpResponse.json([])),
      http.get("*/api/v1/invoices/inv-5", () =>
        HttpResponse.json({ id: "inv-5", reference: "2026-0005", status: "open", memo: "", issuedAt: "2026-01-01T00:00:00Z", totalCents: 12000, balanceCents: 12000, payable: true, payments: [] }),
      ),
    );
    const { user } = renderWithProviders(<></>, {
      route: "/permits/KAYAK-1",
      routes: [
        { path: "/permits/:key", element: <PermitRecord mode="personal" /> },
        { path: "/invoices/:id", element: <InvoiceStateProbe /> },
      ],
    });
    // The fee can be paid in place (below the charges), or from its invoice.
    const link = await screen.findByRole("link", { name: "open the invoice" });
    expect(link).toHaveAttribute("href", "/invoices/inv-5");
    // And it can be paid right in the Cost section: whole or part.
    expect(await screen.findByRole("button", { name: "Pay $120.00 online" })).toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Amount to pay now" })).toBeInTheDocument();
    await user.click(link);
    expect(await screen.findByText("Invoice from /permits/KAYAK-1")).toBeInTheDocument();
  });

  it("renders a granted permit: number, status, period, vessel, owner, approver and charges", async () => {
    mountKey("KAYAK-1", grantedView);
    expect(await screen.findByText("#KAYAK-1")).toBeInTheDocument();
    expect(screen.getByText("active")).toBeInTheDocument();
    expect(screen.getAllByText("Jan 1, 2026 – Dec 31, 2026").length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Sea Breeze/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/28 ft/).length).toBeGreaterThan(0);
    expect(screen.getAllByText("Jane Boater").length).toBeGreaterThan(0);
    expect(screen.getAllByText(/jane@x\.test/).length).toBeGreaterThan(0); // owner email (holder/admin)
    expect(screen.getByText("Boss Admin")).toBeInTheDocument(); // approved by
    expect(screen.getAllByText("Slot 1").length).toBeGreaterThan(0);
    // cost
    expect(screen.getByText("Kayak rack permit")).toBeInTheDocument();
    expect(screen.getAllByText(/Balance due/).length).toBeGreaterThan(0);
    expect(screen.getAllByText("$120.00").length).toBeGreaterThanOrEqual(2);
    // applied date + insurance + permit fee (the enrichments)
    expect(screen.getAllByText("Applied").length).toBeGreaterThan(0);
    expect(screen.getByText("Insurance")).toBeInTheDocument();
    expect(screen.getByText("Acme Marine")).toBeInTheDocument();
    expect(screen.getByText("POL-123")).toBeInTheDocument();
    expect(screen.getByText("Permit fee")).toBeInTheDocument();
    expect(screen.queryByText("Waitlist position")).not.toBeInTheDocument();
  });

  it("omits the owner email when the server didn't include it (non-holder/non-admin gating)", async () => {
    mountKey("KAYAK-2", { ...grantedView, permitNumber: "KAYAK-2", holderEmail: undefined });
    await screen.findByText("#KAYAK-2");
    expect(screen.queryByText("jane@x.test")).not.toBeInTheDocument();
  });

  it("renders 'Permit # pending' when a granted permit has no number", async () => {
    mountKey("33333333-3333-3333-3333-333333333333", { ...grantedView, permitNumber: "" });
    expect(await screen.findByText(/Permit # pending/)).toBeInTheDocument();
  });

  it("renders an application-phase record with its reference and no permit number", async () => {
    mountKey("44444444-4444-4444-4444-444444444444", {
      phase: "application",
      applicationId: "44444444-4444-4444-4444-444444444444",
      reference: "2026-0007",
      permitTypeName: "Mooring permit",
      status: "submitted",
      conditional: false,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
    });
    expect(await screen.findByText("2026-0007")).toBeInTheDocument();
    expect(screen.getByText("submitted")).toBeInTheDocument();
    expect(screen.queryByText(/Permit number/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Renew" })).not.toBeInTheDocument();
  });

  it("shows and submits outstanding requirements on an application record", async () => {
    let putBody: unknown = null;
    server.use(
      http.put("*/api/v1/me/profile", async ({ request }) => {
        putBody = await request.json();
        return HttpResponse.json({ values: {} });
      }),
    );
    const { user } = mountKey("55555555-5555-5555-5555-555555555555", {
      phase: "application",
      applicationId: "55555555-5555-5555-5555-555555555555",
      reference: "2026-0008",
      permitTypeName: "Mooring permit",
      status: "submitted",
      conditional: false,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      holderEmail: "jane@x.test",
      outstanding: [{ fieldKey: "emergency_contact", label: "Emergency contact", type: "text" }],
    });
    expect(await screen.findByText("Outstanding requirements")).toBeInTheDocument();
    expect(screen.getByText("Emergency contact")).toBeInTheDocument();
    await user.type(screen.getByLabelText(/^Emergency contact/), "Pat 508-555-0199");
    await user.click(screen.getByRole("button", { name: "Submit requirements" }));
    expect(await screen.findByText("Saved — thanks. We'll review your application.")).toBeInTheDocument();
    expect(putBody).toEqual({ values: { emergency_contact: "Pat 508-555-0199" } });
    // The holder can write to the harbormaster from the History.
    expect(screen.getByRole("textbox", { name: "Message to the harbormaster" })).toBeInTheDocument();
  });

  it("does not claim an unbilled application is paid up", async () => {
    // Charges are raised at GRANT. A submitted application has none, so a zero balance
    // means "not billed yet", not "settled" — saying "Paid up" told an applicant their
    // permit was square before the harbormaster had even seen it.
    mountKey("77777777-7777-7777-7777-777777777777", {
      phase: "application",
      applicationId: "77777777-7777-7777-7777-777777777777",
      reference: "2026-0005",
      permitTypeName: "Mooring permit",
      status: "submitted",
      conditional: false,
      priceCents: 800,
      pricingMode: "per_foot",
      minimumChargeCents: 0,
      vesselLoaFt: 90,
      estimatedFeeCents: 72000,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      paymentState: "unbilled",
    });
    expect(await screen.findByText("Nothing due yet")).toBeInTheDocument();
    expect(screen.queryByText(/Paid up/)).not.toBeInTheDocument();
    expect(screen.getByText(/nothing to pay yet/i)).toBeInTheDocument();
    // The estimate still shows, so the applicant knows what it will come to.
    expect(screen.getByText(/\$720\.00/)).toBeInTheDocument();
  });

  it("still says paid up once a charge exists and is settled", async () => {
    mountKey("PAID-1", {
      ...grantedView,
      permitNumber: "PAID-1",
      balanceCents: 0,
      paymentState: "paid",
      charges: [{ ...grantedView.charges[0], status: "paid" }],
    });
    expect(await screen.findByText("Paid up — $0.00")).toBeInTheDocument();
  });

  it("does not call a refunded permit fee paid up", async () => {
    // A refund leaves a zero balance, exactly like a settled permit, so reading the balance
    // alone showed "Paid up — $0.00" in green above a line marked refunded.
    mountKey("REFUND-1", {
      ...grantedView,
      permitNumber: "REFUND-1",
      balanceCents: 0,
      paymentState: "refunded",
      charges: [{ ...grantedView.charges[0], status: "refunded" }],
    });
    const cost = await screen.findByRole("region", { name: "Cost" });
    expect(within(cost).getAllByText("Refunded").length).toBeGreaterThan(0);
    expect(within(cost).getByText("Refunded in full")).toBeInTheDocument();
    expect(screen.queryByText(/Paid up/)).not.toBeInTheDocument();
  });

  it("shows a per-foot permit's real cost, not the per-foot rate", async () => {
    // A 90 ft boat on an $8/ft mooring owes $720. The page showed "$8.00" until the server
    // started computing the fee, because priceCents is the RATE on a per-foot type.
    mountKey("MOOR-9", {
      ...grantedView,
      permitNumber: "MOOR-9",
      permitTypeName: "Mooring permit",
      priceCents: 800,
      pricingMode: "per_foot",
      minimumChargeCents: 20000,
      vesselLoaFt: 90,
      estimatedFeeCents: 72000,
    });
    expect(await screen.findByText("Permit fee")).toBeInTheDocument();
    expect(screen.getByText(/\$720\.00/)).toBeInTheDocument();
    // The rate is still shown, as the explanation of where $720 came from.
    expect(screen.getByText(/\$8\.00 per foot/)).toBeInTheDocument();
    expect(screen.getByText(/× 90 ft/)).toBeInTheDocument();
    expect(screen.getByText(/minimum \$200\.00/)).toBeInTheDocument();
    // The rate must never stand alone as the cost.
    expect(screen.queryByText("$8.00 / Seasonal")).not.toBeInTheDocument();
  });

  it("shows a Review-your-information section with an add-insurance prompt to the holder", async () => {
    mountKey("66666666-6666-6666-6666-666666666666", {
      phase: "application",
      applicationId: "66666666-6666-6666-6666-666666666666",
      reference: "2026-0009",
      permitTypeName: "Mooring permit",
      status: "waitlisted",
      conditional: false,
      vesselName: "blue boss",
      vesselType: "Powerboat",
      vesselLoaFt: 23,
      holderEmail: "jane@x.test", // matches the holder viewer set in beforeEach → holder view
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      // no insurance → the prompt + Add insurance link
    });
    expect(await screen.findByText("Review your information")).toBeInTheDocument();
    expect(screen.getByText("Edit boat & insurance →")).toBeInTheDocument();
    expect(screen.getByText("none on file")).toBeInTheDocument();
    expect(screen.getByText(/No insurance is on file/i)).toBeInTheDocument();
    expect(screen.getByText("Update →")).toBeInTheDocument();
  });

  it("renews a renewable, in-window permit then shows 'Permit # pending'", async () => {
    let renewed = false;
    server.use(
      http.get("*/api/v1/permits/view/KAYAK-1", () =>
        HttpResponse.json(
          renewed
            ? { ...grantedView, permitNumber: "", renewable: true, renewableNow: true }
            : { ...grantedView, renewable: true, renewableNow: true },
        ),
      ),
      http.post(`*/api/v1/permits/${PERMIT_ID}/renew`, () => {
        renewed = true;
        return new HttpResponse(null, { status: 204 });
      }),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/applications/:id/messages", () => HttpResponse.json([])),
    );
    renderWithProviders(<PermitRecord mode="personal" />, { route: "/permits/KAYAK-1", path: "/permits/:key" });

    const renew = await screen.findByRole("button", { name: "Renew" });
    expect(renew).toBeEnabled();
    await userEvent.click(renew);
    await waitFor(() => expect(screen.getByText(/Permit # pending/)).toBeInTheDocument());
  });

  it("disables Renew outside the renewal window", async () => {
    mountKey("KAYAK-1", { ...grantedView, renewable: true, renewableNow: false });
    const renew = await screen.findByRole("button", { name: "Renew" });
    expect(renew).toBeDisabled();
    expect(screen.getByText(/Renewal window closed/)).toBeInTheDocument();
  });

  it("pairs upcoming renewal banner with StateGlyph lapses_soon and tideline-tabular date", async () => {
    const d = new Date();
    d.setDate(d.getDate() + 10);
    const iso = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    const expectedDate = d.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });

    mountKey("KAYAK-1", { ...grantedView, periodEnd: iso, renewable: true, renewableNow: true, renewalGraceDays: 14 });
    const region = await screen.findByRole("region", { name: "Permit renewal" });
    expect(region.querySelector('svg[data-state="lapses_soon"][data-shape="ringed-dot"]')).not.toBeNull();
    expect(within(region).getByText("Lapses soon")).toBeInTheDocument();
    const dateEl = within(region).getByText(expectedDate);
    expect(dateEl).toHaveClass("tideline-tabular");
    expect(within(region).getByRole("button", { name: "Renew" })).toHaveClass("bg-tideline-magenta");
  });

  it("pairs grace-window renewal banner with StateGlyph in_grace and tideline-tabular dates", async () => {
    const end = new Date();
    end.setDate(end.getDate() - 5);
    const endIso = `${end.getFullYear()}-${String(end.getMonth() + 1).padStart(2, "0")}-${String(end.getDate()).padStart(2, "0")}`;
    const expectedEnd = end.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });

    const graceEnd = new Date(end.getFullYear(), end.getMonth(), end.getDate() + 14);
    const expectedGraceEnd = graceEnd.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" });

    mountKey("KAYAK-1", { ...grantedView, periodEnd: endIso, renewable: true, renewableNow: true, renewalGraceDays: 14 });
    const region = await screen.findByRole("region", { name: "Permit renewal" });
    expect(region.querySelector('svg[data-state="in_grace"][data-shape="half-dot"]')).not.toBeNull();
    expect(within(region).getByText("In grace")).toBeInTheDocument();
    expect(within(region).getByText(expectedEnd)).toHaveClass("tideline-tabular");
    expect(within(region).getByText(expectedGraceEnd)).toHaveClass("tideline-tabular");
    expect(within(region).getByRole("button", { name: "Renew" })).toHaveClass("bg-tideline-magenta");
  });

  it("shows the harbormaster's messages in the History, with a reply box (so an email 'view & reply' link lands here)", async () => {
    mountKey("44444444-4444-4444-4444-444444444444", {
      phase: "application",
      applicationId: "44444444-4444-4444-4444-444444444444",
      reference: "2026-0007",
      permitTypeName: "Kayak rack",
      status: "awaiting_applicant",
      holderEmail: "jane@x.test",
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      activity: [
        { kind: "status", at: "2026-06-01T09:00:00Z", actorKind: "applicant", actorName: "", summary: "Application submitted", detail: "" },
        { kind: "message", at: "2026-06-01T10:00:00Z", actorKind: "harbormaster", actorName: "", summary: "The harbormaster wrote", detail: "", body: "Please send your registration." },
      ],
    });
    expect(await screen.findByText("Please send your registration.")).toBeInTheDocument();
    expect(screen.getByText(/The harbormaster asked for more information/)).toBeInTheDocument();
    expect(screen.getByPlaceholderText(/reply/i)).toBeInTheDocument();
    // The personal view has no filters and no delivery telemetry.
    expect(screen.queryByRole("group", { name: "Filter the history" })).not.toBeInTheDocument();
  });

  it("posts a reply to the harbormaster and reloads the History", async () => {
    let posted: unknown = null;
    server.use(
      http.post("*/api/v1/applications/44444444-4444-4444-4444-444444444444/messages", async ({ request }) => {
        posted = await request.json();
        return HttpResponse.json({ id: "m2", authorRole: "applicant", authorName: "Jane", body: "Here it is.", createdAt: "2026-06-02T10:00:00Z" });
      }),
    );
    const { user } = mountKey("44444444-4444-4444-4444-444444444444", {
      phase: "application",
      applicationId: "44444444-4444-4444-4444-444444444444",
      reference: "2026-0007",
      permitTypeName: "Kayak rack",
      status: "under_review",
      holderEmail: "jane@x.test",
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      activity: [],
    });
    await user.type(await screen.findByRole("textbox", { name: "Message to the harbormaster" }), "Here it is.");
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(posted).toEqual({ body: "Here it is." }));
  });

  it("marks the thread read when the holder opens their record", async () => {
    let marked = "";
    server.use(
      http.post("*/api/v1/applications/:id/read", ({ params }) => {
        marked = params.id as string;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    mountKey("KAYAK-1", grantedView);
    await screen.findByText("#KAYAK-1");
    await waitFor(() => expect(marked).toBe(grantedView.applicationId));
  });

  it("lists the record's history oldest first, as one conversation", async () => {
    const activity = [
      { kind: "status", at: "2026-09-01T10:00:00Z", actorKind: "applicant", actorName: "Jane Boater", summary: "Application submitted", detail: "" },
      { kind: "message", at: "2026-09-02T10:00:00Z", actorKind: "applicant", actorName: "Jane Boater", summary: "The applicant wrote", detail: "", body: "Is there room for a second kayak?" },
      { kind: "status", at: "2026-09-03T10:00:00Z", actorKind: "harbormaster", actorName: "Boss Admin", summary: "Permit granted", detail: "" },
      { kind: "email", at: "2026-09-03T10:00:01Z", actorKind: "system", actorName: "", summary: "Mooring permit application update", detail: "Sent to jane@x.test" },
      { kind: "payment", at: "2026-09-05T10:00:00Z", actorKind: "applicant", actorName: "", summary: "Paid $720.00 by card", detail: "" },
      { kind: "refund", at: "2026-09-07T10:00:00Z", actorKind: "harbormaster", actorName: "Boss Admin", summary: "Refunded $720.00", detail: "Returned to the original card" },
    ];
    mountKey("ACT-1", { ...grantedView, permitNumber: "ACT-1", activity });
    expect(await screen.findByText("#ACT-1")).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "History" });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(6);
    expect(items[0]).toHaveTextContent("Application submitted");
    // The viewer is the holder, so their own entries read "You".
    expect(items[0]).toHaveTextContent("You");
    expect(items[1]).toHaveTextContent("Is there room for a second kayak?");
    expect(items[1]).toHaveTextContent("You");
    expect(items[3]).toHaveTextContent("Sent to jane@x.test");
    expect(items[4]).toHaveTextContent("Paid $720.00 by card");
    expect(items[5]).toHaveTextContent("Refunded $720.00");
    expect(items[5]).toHaveTextContent("Returned to the original card");
    expect(items[5]).toHaveTextContent("Boss Admin");
  });

  it("says so when there is no activity yet", async () => {
    mountKey("QUIET-1", { ...grantedView, permitNumber: "QUIET-1", activity: [] });
    expect(await screen.findByText("#QUIET-1")).toBeInTheDocument();
    expect(screen.getByText("No activity yet.")).toBeInTheDocument();
  });

  it("shows a not-found state on 404", async () => {
    server.use(
      http.get("*/api/v1/permits/view/NOPE", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
    );
    renderWithProviders(<PermitRecord mode="personal" />, { route: "/permits/NOPE", path: "/permits/:key" });
    await waitFor(() => expect(screen.getByText(/Permit not found/)).toBeInTheDocument());
  });

  it("renders standard and special conditions for the holder", async () => {
    mountKey("COND-1", {
      ...grantedView,
      permitNumber: "COND-1",
      standardConditions: "Keep passage clear.",
      specialConditions: "Bow in only.",
    });
    expect(await screen.findByText("#COND-1")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Conditions" })).toBeInTheDocument();
    expect(screen.getByText("Keep passage clear.")).toBeInTheDocument();
    expect(screen.getByText("Bow in only.")).toBeInTheDocument();
  });

  it("hides the Conditions section when both conditions are empty", async () => {
    mountKey("COND-2", {
      ...grantedView,
      permitNumber: "COND-2",
      standardConditions: "",
      specialConditions: "",
    });
    expect(await screen.findByText("#COND-2")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Conditions" })).not.toBeInTheDocument();
  });

  it("shows waitlist position on waitlisted applications", async () => {
    mountKey("WL-1", {
      phase: "application",
      applicationId: "WL-1",
      reference: "2026-0010",
      permitTypeName: "Mooring permit",
      status: "waitlisted",
      waitlistPosition: 3,
      waitlistSize: 12,
      conditional: false,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
    });
    expect(await screen.findByText("Waitlist position")).toBeInTheDocument();
    expect(screen.getByText("#3 of 12")).toBeInTheDocument();
  });

  it("shows waitlist position on offered applications", async () => {
    mountKey("WL-2", {
      phase: "application",
      applicationId: "WL-2",
      reference: "2026-0011",
      permitTypeName: "Mooring permit",
      status: "offered",
      waitlistPosition: 1,
      waitlistSize: 4,
      conditional: false,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
    });
    expect(await screen.findByText("Waitlist position")).toBeInTheDocument();
    expect(screen.getByText("#1 of 4")).toBeInTheDocument();
  });

  it("omits waitlist position on non-waitlisted applications", async () => {
    mountKey("WL-3", {
      phase: "application",
      applicationId: "WL-3",
      reference: "2026-0012",
      permitTypeName: "Mooring permit",
      status: "submitted",
      waitlistPosition: null,
      waitlistSize: null,
      conditional: false,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
    });
    expect(await screen.findByText("2026-0012")).toBeInTheDocument();
    expect(screen.queryByText("Waitlist position")).not.toBeInTheDocument();
  });

  it("renders authorized Customer SubjectPills and .tideline-tabular timestamps in personal RecordHistory without exposing admin links or hidden records", async () => {
    mountKey("KAYAK-1", {
      ...grantedView,
      charges: [{ ...grantedView.charges[0], invoiceId: "inv-5" }],
      activity: [
        { kind: "status", at: "2026-09-01T10:00:00Z", actorKind: "applicant", actorName: "Jane Boater", summary: "Application submitted", detail: "" },
      ],
    });
    const history = await screen.findByRole("region", { name: "History" });
    const invoicePill = await within(history).findByRole("link", { name: /Invoice/ });
    expect(invoicePill).toHaveAttribute("href", "/invoices/inv-5");
    expect(within(history).queryByRole("link", { name: /Mooring|Person|Vessel|Permit/ })).toBeNull();
    expect(history.querySelector("time")).toHaveClass("tideline-tabular");

    // Direct check: RecordHistory omits self-scope, admin-only links, and hidden records in personal mode.
    renderWithProviders(
      <RecordHistory
        activity={[]}
        mode="personal"
        viewerIsHolder={true}
        awaitingApplicant={false}
        scope={{ kind: "permit", id: "p-self" }}
        subjects={[
          { kind: "permit", id: "p-self", label: "KAYAK-1", link: "/permits/KAYAK-1" },
          { kind: "vessel", id: "v1", label: "Sea Breeze", link: "/account/vessels/v1" },
          { kind: "mooring", id: "m1", label: "Secret M-99", link: "/console/moorings/m1" },
          { kind: "person", id: "u2", label: "Hidden Staff", link: "/console/users/u2" },
          { kind: "vessel", id: "v2", label: "Denied Boat", link: "", authorized: false },
        ]}
        onPosted={() => {}}
      />,
      { route: "/permits/KAYAK-1", path: "/permits/:key" },
    );
    expect(await screen.findByRole("link", { name: /Vessel.*Sea Breeze/ })).toHaveAttribute("href", "/account/vessels/v1");
    expect(screen.queryByText("Secret M-99")).toBeNull();
    expect(screen.queryByText("Hidden Staff")).toBeNull();
    expect(screen.queryByText("Denied Boat")).toBeNull();
    expect(screen.queryByRole("link", { name: /KAYAK-1/ })).toBeNull();
  });

  it("renders Tideline DetailsLayout, StateBannerGroup, FactsBox with LocationMap, FieldsBox fidelity, and zero nested forms on personal view", async () => {
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json({ settings: {} })),
      http.get("*/api/v1/permits/view/MOOR-1", () =>
        HttpResponse.json({
          ...grantedView,
          phase: "application",
          permitId: null,
          applicationId: "app-m1",
          reference: "2026-0005",
          permitNumber: "",
          permitTypeName: "Mooring permit",
          status: "awaiting_applicant",
          conditional: true,
          location: {
            kind: "mooring",
            label: "M-114",
            point: JSON.stringify({ type: "Point", coordinates: [-70.18345, 42.04912] }),
          },
          fieldValues: { f_bool: false, f_num: 0, f_doc: "doc-7" },
          outstanding: [{ fieldKey: "emergency_phone", label: "Emergency phone", type: "text" }],
          charges: [],
          balanceCents: 0,
          paymentState: "unbilled",
          insurance: null,
          activity: [],
        }),
      ),
      http.get("*/api/v1/apply/permit-types", () =>
        HttpResponse.json([
          {
            id: "t-moor",
            name: "Mooring permit",
            fields: [
              { id: "f_bool", label: "Commercial use", type: "boolean" },
              { id: "f_num", label: "Additional dinghies", type: "number" },
              { id: "f_opt", label: "Emergency VHF callsign", type: "text" },
              { id: "f_doc", label: "Harbor sketch", type: "document" },
            ],
          },
        ]),
      ),
    );

    const { container } = renderWithProviders(<PermitRecord mode="personal" />, {
      route: "/permits/MOOR-1",
      path: "/permits/:key",
    });

    const header = await screen.findByRole("banner", { name: "Permit record overview" });
    expect(screen.getByRole("main")).toHaveClass("tideline-surface", "tideline-type");
    expect(header.querySelector(".tideline-mono")).toHaveTextContent("2026-0005");
    expect(header.querySelector('svg[data-state="asked_for"][data-shape="halo-dot"]')).not.toBeNull();
    expect(within(header).getByText("Conditional")).toBeInTheDocument();
    expect(header.querySelector('[data-facts-chart="true"]')).not.toBeNull();
    expect(within(header).getByRole("link", { name: /Open chart/i })).toHaveAttribute(
      "href",
      "/?lng=-70.18345&lat=42.04912",
    );

    const banners = screen.getByTestId("details-state-banners");
    expect(banners.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(banners).getByText(/The harbormaster asked for 1 item before approval/)).toBeInTheDocument();

    // Left 1/3 column precedes right 2/3 column.
    const leftCol = container.querySelector('[data-details-column="left"]') as HTMLElement;
    const rightCol = container.querySelector('[data-details-column="right"]') as HTMLElement;
    expect(header.compareDocumentPosition(leftCol) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(leftCol.compareDocumentPosition(rightCol) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // FieldsBox keeps false ("No"), 0 ("0"), Unknown, and personal document link (/documents/doc-7).
    const details = within(leftCol).getByRole("region", { name: "Permit details" });
    expect(within(details).getByText("Commercial use")).toBeInTheDocument();
    expect(within(details).getByText("No")).toBeInTheDocument();
    expect(within(details).getByText("Additional dinghies")).toBeInTheDocument();
    expect(within(details).getByText("0")).toBeInTheDocument();
    expect(within(details).getByText("Emergency VHF callsign")).toBeInTheDocument();
    expect(within(details).getByText("Unknown")).toBeInTheDocument();
    expect(within(details).getByRole("link", { name: "View document" })).toHaveAttribute(
      "href",
      "/provincetown/api/v1/documents/doc-7",
    );

    // ReviewYourInfo sits in the left column with owner links.
    const reviewInfo = within(leftCol).getByRole("region", { name: "Review your information" });
    expect(within(reviewInfo).getByRole("link", { name: /Edit boat & insurance/ })).toHaveAttribute(
      "href",
      "/account/vessels",
    );
    expect(within(reviewInfo).getByRole("link", { name: /Update/ })).toHaveAttribute(
      "href",
      "/account/profile",
    );

    // Zero nested forms (OutstandingRequirements FormShell + ThreadComposer).
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    // 44 px touch target on Submit requirements & Send.
    expect(screen.getByRole("button", { name: "Submit requirements" })).toHaveClass("min-h-11");
    expect(screen.getByRole("button", { name: "Send" })).toHaveClass("min-h-11");
  });

  it("shows zero nested forms when InvoicePayPanel is open on a granted permit at 390 px", async () => {
    Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: 390 });
    try {
      const view = { ...grantedView, charges: [{ ...grantedView.charges[0], invoiceId: "inv-5" }] };
      server.use(
        http.get("*/api/v1/permits/view/KAYAK-1", () => HttpResponse.json(view)),
        http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
        http.get("*/api/v1/invoices/inv-5", () =>
          HttpResponse.json({
            id: "inv-5",
            reference: "2026-0005",
            status: "open",
            memo: "",
            issuedAt: "2026-01-01T00:00:00Z",
            totalCents: 12000,
            balanceCents: 12000,
            payable: true,
            payments: [],
          }),
        ),
      );
      renderWithProviders(<PermitRecord mode="personal" />, {
        route: "/permits/KAYAK-1",
        path: "/permits/:key",
      });
      await screen.findByRole("button", { name: "Pay $120.00 online" });
      expect(document.querySelectorAll("form form")).toHaveLength(0);
      expect(screen.getByRole("button", { name: "Send" })).toHaveClass("min-h-11");
    } finally {
      Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: 1024 });
    }
  });

  it("renders StateBannerGroup with balance-due + renewal actions on granted personal view and retries on load error", async () => {
    const d = new Date();
    d.setDate(d.getDate() + 10);
    const iso = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;

    let attempt = 0;
    server.use(
      http.get("*/api/v1/permits/view/KAYAK-1", () => {
        attempt++;
        if (attempt === 1) return new HttpResponse(null, { status: 500 });
        return HttpResponse.json({
          ...grantedView,
          periodEnd: iso,
          renewable: true,
          renewableNow: true,
          renewalGraceDays: 14,
          activity: [],
        });
      }),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
    );

    const { user } = renderWithProviders(<PermitRecord mode="personal" />, {
      route: "/permits/KAYAK-1",
      path: "/permits/:key",
    });

    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByText("Permit details could not be loaded.")).toBeInTheDocument();
    await user.click(retry);

    const banners = await screen.findByTestId("details-state-banners");
    expect(within(banners).getByText("Balance due $120.00 and renewal open")).toBeInTheDocument();
    expect(within(banners).getByRole("button", { name: "Pay $120.00" })).toBeInTheDocument();
    expect(within(banners).getByRole("button", { name: "Renew permit" })).toBeInTheDocument();
    expect(document.title).toContain("Permit KAYAK-1");
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});
