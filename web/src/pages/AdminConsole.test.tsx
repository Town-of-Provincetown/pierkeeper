import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import AdminConsole from "./AdminConsole";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

// A submitted non-mooring application — the single terminal Approve model: the queue
// row exposes Approve (grants directly), Waitlist, Reject — and NO "Start review" gate.
const submittedApp = {
  id: "a1",
  kind: "",
  status: "submitted",
  reference: "2026-0001",
  applicantEmail: "jane@example.com",
  applicantName: "Jane Boater",
  permitTypeName: "Kayak rack",
  fieldValues: {},
};

const permitTypes = [{ id: "t1", name: "Kayak rack", fields: [] }];

// Permits behind the granted fixtures below, so a card can act on its permit (assign #).
const permitsForQueue = [
  { id: "p2", applicationId: "a2", permitTypeId: "t1", permitTypeName: "Kayak rack", permitNumber: "", status: "active", fieldValues: {} },
];

function mount(apps: Record<string, unknown>[] = [submittedApp], onGrant?: (id: string) => void) {
  server.use(
    http.get("*/api/v1/admin/applications", () => HttpResponse.json(apps)),
    http.get("*/api/v1/admin/permit-types", () => HttpResponse.json(permitTypes)),
    http.get("*/api/v1/admin/permits", () => HttpResponse.json(permitsForQueue)),
    http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 0 })),
    http.get("*/api/v1/admin/permits/directory", ({ request }) => {
      const url = new URL(request.url);
      const stage = url.searchParams.get("stage") ?? "";
      const view = url.searchParams.get("view") ?? "needs_action";
      const items = apps
        .map((a) => {
          const permitStatus = typeof a.permitStatus === "string" ? a.permitStatus : "";
          const permitNumber = typeof a.permitNumber === "string" ? a.permitNumber : "";
          const granted = permitStatus !== "";
          const paymentFailed = Boolean(a.paymentFailed);
          const id = String(a.id);
          return {
            key: id,
            href: `/console/permits/${permitNumber || id}`,
            applicationId: id,
            permitId: granted ? `p-${id}` : null,
            reference: typeof a.reference === "string" ? a.reference : null,
            permitNumber: permitNumber || null,
            holderUserId: "u1",
            holderName: String(a.applicantName ?? ""),
            holderEmail: String(a.applicantEmail ?? ""),
            permitTypeId: "t1",
            permitTypeName: String(a.permitTypeName ?? "Kayak rack"),
            status: granted ? permitStatus : String(a.status ?? "submitted"),
            statusKind: granted ? "permit" : "application",
            applicationStatus: String(a.status ?? "submitted"),
            conditional: false,
            paymentState: typeof a.paymentState === "string" ? a.paymentState : "unbilled",
            balanceCents: typeof a.balanceCents === "number" ? a.balanceCents : 0,
            feeCents: typeof a.feeCents === "number" ? a.feeCents : 5000,
            feeEstimated: false,
            paidCents: typeof a.paidCents === "number" ? a.paidCents : 0,
            paymentFailed,
            year: 2026,
            periodStart: null,
            periodEnd: null,
            spotLabel: null,
            vesselId: null,
            vesselName: null,
            vesselLengthFt: null,
            isMooring: false,
            lane: paymentFailed || !granted ? "action" : "done",
            next: paymentFailed ? "Payment failed: follow up or cancel" : "Decide: approve, waitlist or reject",
            waitlistPosition: null,
            waitlistSize: null,
            createdAt: "2026-09-01T00:00:00Z",
          };
        })
        .filter((it) => {
          if (stage === "payment_failed" && !it.paymentFailed) return false;
          if (view === "needs_action" && it.lane !== "action") return false;
          return true;
        });
      return HttpResponse.json({
        items,
        meta: {
          page: 1,
          pageSize: 25,
          total: items.length,
          from: items.length ? 1 : 0,
          to: items.length,
          view,
          sort: "createdAt",
          dir: "desc",
          viewCounts: {
            needs_action: items.length,
            payment_due: 0,
            active: 0,
            ending_soon: 0,
            all: apps.length,
          },
        },
        filterOptions: {
          permitTypes: [{ id: "t1", name: "Kayak rack" }],
          years: [2026],
        },
      });
    }),
    http.get("*/api/v1/admin/charges", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/waitlist", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/waitlist/settings", () => HttpResponse.json({ enabled: false })),
    http.post("*/api/v1/admin/applications/:id/grant", ({ params }) => {
      onGrant?.(params.id as string);
      return new HttpResponse(null, { status: 204 });
    }),
  );
  // The console defaults to the Queue tab at /admin/permits.
  return renderWithProviders(<AdminConsole />, { route: "/console/permits", path: "/console/permits" });
}

describe("AdminConsole — Queue tab", () => {
  it("a submitted row shows Approve (no Start review), Waitlist, Reject", async () => {
    mount();
    await screen.findByText("Jane Boater");
    expect(screen.getByRole("button", { name: /^approve$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^waitlist$/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^reject$/i })).toBeInTheDocument();
    // The Start-review gate is gone.
    expect(screen.queryByRole("button", { name: /start review/i })).not.toBeInTheDocument();
  });

  it("Approve reveals a permit-number input; Grant POSTs /grant with it (never /approve)", async () => {
    let grantedId: string | null = null;
    let sentPermit: string | null = null;
    let approveHit = false;
    const { user } = mount([submittedApp]);
    // Registered after mount so these take precedence over mount's default grant handler.
    server.use(
      http.post("*/api/v1/admin/applications/:id/approve", () => {
        approveHit = true;
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/admin/applications/:id/grant", async ({ params, request }) => {
        grantedId = params.id as string;
        const body = (await request.json()) as { permitNumber?: string };
        sentPermit = body.permitNumber ?? null;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    await screen.findByText("Jane Boater");

    // Approve reveals the permit-number input; Grant is disabled until it's filled.
    await user.click(screen.getByRole("button", { name: /^approve$/i }));
    const input = await screen.findByPlaceholderText(/permit number/i);
    expect(screen.getByRole("button", { name: /^grant$/i })).toBeDisabled();
    await user.type(input, "P-2026-1");
    await user.click(screen.getByRole("button", { name: /^grant$/i }));

    await waitFor(() => expect(grantedId).toBe("a1"));
    expect(sentPermit).toBe("P-2026-1");
    expect(approveHit).toBe(false);
  });

  it("makes the whole card one link to the record's own URL", async () => {
    mount();
    const open = await screen.findByRole("link", { name: "Open Kayak rack 2026-0001 for Jane Boater" });
    expect(open).toHaveAttribute("href", "/console/permits/a1");
  });

  it("sorts the queue into three columns by who acts next; finished records leave it", async () => {
    mount([
      { ...submittedApp, paymentState: "unbilled", balanceCents: 0 },
      // Granted but unnumbered: the harbormaster still owes it a permit number.
      { ...submittedApp, id: "a2", reference: "2026-0002", applicantName: "Numberless Ned", status: "granted",
        permitNumber: "", permitStatus: "active", paymentState: "open", balanceCents: 5000 },
      // Issued without full payment: payment is required. Part-paid, $20 of $70.
      { ...submittedApp, id: "a3", reference: "2026-0003", applicantName: "Owing Olive", status: "granted",
        permitNumber: "K-3", permitStatus: "active", paymentState: "open", balanceCents: 5000, paidCents: 2000,
        feeCents: 7000, feeEstimated: false },
      // Finished: it belongs on the Permits tab, not in the queue.
      { ...submittedApp, id: "a4", reference: "2026-0004", applicantName: "Refunded Rae", status: "granted",
        permitNumber: "K-4", permitStatus: "active", paymentState: "refunded", balanceCents: 0 },
    ]);
    await screen.findByText("Jane Boater");
    const action = screen.getByRole("list", { name: /needs your action/i });
    const payment = screen.getByRole("list", { name: /payment required/i });
    expect(screen.getByRole("list", { name: /waiting on others/i })).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: /^done/i })).not.toBeInTheDocument();
    expect(screen.queryByText("Refunded Rae")).not.toBeInTheDocument();

    expect(within(action).getByText("Jane Boater")).toBeInTheDocument();
    expect(within(action).getByText("Next: Decide: approve, waitlist or reject")).toBeInTheDocument();
    expect(within(action).getByText("Not billed")).toBeInTheDocument();
    expect(within(action).getByText("Numberless Ned")).toBeInTheDocument();
    expect(within(action).getByText("Next: Assign a permit number")).toBeInTheDocument();
    // The card that needs a number can take it right there.
    expect(within(action).getByRole("textbox", { name: "Assign permit number for Numberless Ned" })).toBeInTheDocument();

    expect(within(payment).getByText("Owing Olive")).toBeInTheDocument();
    expect(within(payment).getByText("Payment required: $50.00 due ($20.00 paid)")).toBeInTheDocument();
    expect(within(payment).getByText(/Permit #K-3/)).toBeInTheDocument();
    // The money reads at a glance: the fee, what is paid, what is due.
    expect(within(payment).getByText("Fee $70.00 · $20.00 paid · $50.00 due")).toBeInTheDocument();

    // The Queue badge counts only what needs the harbormaster (2).
    expect(screen.getByRole("button", { name: /queue/i })).toHaveTextContent("2");
  });

  it("puts a record whose bank payment failed under Needs your action, and the registry can filter it", async () => {
    const { user } = mount([
      { ...submittedApp, id: "a5", reference: "2026-0005", applicantName: "Bounced Bea", status: "granted",
        permitNumber: "K-5", permitStatus: "active", paymentState: "open", balanceCents: 35000, paymentFailed: true },
      { ...submittedApp, id: "a6", reference: "2026-0006", applicantName: "Owing Otto", status: "granted",
        permitNumber: "K-6", permitStatus: "active", paymentState: "open", balanceCents: 35000 },
    ]);
    await screen.findByText("Bounced Bea");
    const action = screen.getByRole("list", { name: /needs your action/i });
    expect(within(action).getByText("Bounced Bea")).toBeInTheDocument();
    expect(within(action).getByText("Next: Payment failed: follow up or cancel")).toBeInTheDocument();
    expect(within(screen.getByRole("list", { name: /payment required/i })).getByText("Owing Otto")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /^permits$/i }));
    const stageSelect = await screen.findByRole("combobox", { name: "Filter by stage" });
    await user.selectOptions(stageSelect, "payment_failed");
    const records = await screen.findByRole("table");
    expect(within(records).getByText("Bounced Bea")).toBeInTheDocument();
    expect(within(records).queryByText("Owing Otto")).not.toBeInTheDocument();
  });

  it("switches to the Permits tab and shows the registry", async () => {
    const { user } = mount();
    await screen.findByText("Jane Boater"); // queue loaded
    await user.click(screen.getByRole("button", { name: /^permits$/i }));
    // The registry lists every record, the submitted application included.
    expect(await screen.findByRole("searchbox", { name: "Search permits" })).toBeInTheDocument();
    const records = await screen.findByRole("table");
    expect(within(records).getByText("Jane Boater")).toBeInTheDocument();
  });
});

describe("AdminConsole — Payments tab", () => {
  it("names whose charge each line is, linked to that person's page", async () => {
    server.use(
      http.get("*/api/v1/admin/applications", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permit-types", () => HttpResponse.json(permitTypes)),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 0 })),
      http.get("*/api/v1/admin/waitlist", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/waitlist/settings", () => HttpResponse.json({ enabled: false })),
      http.get("*/api/v1/admin/invoices", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/gl-codes", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/harbor/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/charges", () =>
        HttpResponse.json([
          { id: "c1", kind: "permit_fee", description: "Dock Box permit", amountCents: 5000, glCode: "4300", status: "owed", createdAt: "2026-09-01T00:00:00Z", holderUserId: "u7", holderEmail: "jane@x.test", holderName: "Jane Boater" },
        ]),
      ),
    );
    const { user } = renderWithProviders(<AdminConsole />, { route: "/console/permits?tab=payments", path: "/console/permits" });
    expect(await screen.findByRole("heading", { name: "Invoices" })).toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "Charges" }));
    const who = await screen.findByRole("link", { name: "Jane Boater" });
    expect(who).toHaveAttribute("href", "/console/users/u7");
  });
});

describe("AdminConsole — Waitlists tab", () => {
  it("toggles municipality /waitlists publication and updates per-row redaction and suppression", async () => {
    let publicEnabled = false;
    let entryState = {
      id: "app-1",
      reference: "2026-0001",
      applicationNumber: 1,
      status: "waitlisted" as const,
      permitTypeId: "pt-m",
      permitTypeName: "Mooring permit",
      position: 1,
      queueSize: 1,
      waitlistedAt: "2026-01-02T03:04:05Z",
      createdAt: "2026-01-02T00:00:00Z",
      rejectedOffers: 0,
      applicantUserId: "u-1",
      applicantName: "Ada Mariner",
      applicantEmail: "ada@example.test",
      vesselId: "v-1",
      vesselName: "Sea Breeze",
      vesselTypeName: "Sailboat",
      vesselLengthFt: 28,
      location: { kind: "none" as const, label: "", isOffered: false },
      suppressed: false,
      redactedFields: [] as string[],
    };
    const savedSettings: boolean[] = [];
    const savedDetails: { id: string; body: unknown }[] = [];

    server.use(
      http.get("*/api/v1/admin/applications", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permit-types", () =>
        HttpResponse.json([{ id: "pt-m", name: "Mooring permit", fields: [], waitlistMode: "always" }]),
      ),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 0 })),
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({
          queues: [
            {
              id: "pt-m",
              name: "Mooring permit",
              slug: "mooring-permit",
              waitlistMode: "always",
              active: true,
              totalCount: 1,
              waitlistedCount: 1,
              offeredCount: 0,
            },
          ],
          publicEnabled,
          items: [entryState],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: { all: 1, waitlisted: 1, offered: 0 },
          },
        }),
      ),
      http.put("*/api/v1/admin/waitlist/settings", async ({ request }) => {
        const body = (await request.json()) as { enabled: boolean };
        publicEnabled = body.enabled;
        savedSettings.push(body.enabled);
        return HttpResponse.json({ enabled: body.enabled });
      }),
      http.put("*/api/v1/admin/applications/:id/public-waitlist", async ({ params, request }) => {
        const body = (await request.json()) as { suppressed: boolean; redactedFields: string[] };
        entryState = { ...entryState, ...body };
        savedDetails.push({ id: params.id as string, body });
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=waitlists",
      path: "/console/permits",
    });

    const toggle = await screen.findByRole("checkbox", { name: /publish waitlists at \/waitlists/i });
    expect(toggle).not.toBeChecked();
    await user.click(toggle);
    await waitFor(() => expect(savedSettings).toEqual([true]));
    expect(await screen.findByRole("link", { name: /open \/waitlists/i })).toHaveAttribute("href", "/waitlists");

    expect(await screen.findByText("Ada Mariner")).toBeInTheDocument();
    expect(screen.getByText("Sea Breeze")).toBeInTheDocument();
    expect(screen.getByText(/28 ft/)).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: "Redact vessel for Ada Mariner" }));
    await waitFor(() => expect(savedDetails).toHaveLength(1));
    expect(savedDetails[0]).toEqual({
      id: "app-1",
      body: { suppressed: false, redactedFields: ["vesselName"] },
    });

    await user.click(screen.getByRole("checkbox", { name: "Redact name for Ada Mariner" }));
    await waitFor(() => expect(savedDetails).toHaveLength(2));
    expect(savedDetails[1]).toEqual({
      id: "app-1",
      body: { suppressed: false, redactedFields: ["vesselName", "applicantName"] },
    });

    await user.click(screen.getByRole("checkbox", { name: "Redact name for Ada Mariner" }));
    await waitFor(() => expect(savedDetails).toHaveLength(3));
    expect(savedDetails[2]).toEqual({
      id: "app-1",
      body: { suppressed: false, redactedFields: ["vesselName"] },
    });

    await user.click(screen.getByRole("checkbox", { name: "Suppress row for Ada Mariner" }));
    await waitFor(() => expect(savedDetails).toHaveLength(4));
    expect(savedDetails[3]).toEqual({
      id: "app-1",
      body: { suppressed: true, redactedFields: ["vesselName"] },
    });

    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("shows SaveStatus error and Retry when saving /waitlists setting fails", async () => {
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/applications", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 0 })),
      http.put("*/api/v1/admin/waitlist/settings", () => {
        if (fail) {
          return HttpResponse.json({ message: "Could not update waitlist setting." }, { status: 500 });
        }
        return HttpResponse.json({ enabled: true });
      }),
    );

    const { user } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=waitlists",
      path: "/console/permits",
    });

    const toggle = await screen.findByRole("checkbox", { name: /publish waitlists at \/waitlists/i });
    await user.click(toggle);
    expect(await screen.findByText("Could not update waitlist setting.")).toBeInTheDocument();
    const retry = screen.getByRole("button", { name: "Retry" });
    fail = false;
    await user.click(retry);
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
  });

  it("keeps row suppression across tab switches and shows closed permit types with queued entries", async () => {
    let entryState = {
      id: "app-closed-1",
      reference: "2026-0002",
      applicationNumber: 2,
      status: "waitlisted" as const,
      permitTypeId: "pt-closed",
      permitTypeName: "Closed Mooring",
      position: 1,
      queueSize: 1,
      waitlistedAt: "2026-01-03T00:00:00Z",
      createdAt: "2026-01-03T00:00:00Z",
      rejectedOffers: 0,
      applicantUserId: "u-2",
      applicantName: "Sam Skipper",
      applicantEmail: "sam@example.test",
      vesselId: "v-2",
      vesselName: "Harbor Gull",
      vesselTypeName: "Sailboat",
      vesselLengthFt: 24,
      location: { kind: "none" as const, label: "", isOffered: false },
      suppressed: false,
      redactedFields: [] as string[],
    };
    const savedDetails: { id: string; body: unknown }[] = [];
    server.use(
      http.get("*/api/v1/admin/applications", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permit-types", () =>
        HttpResponse.json([{ id: "pt-closed", name: "Closed Mooring", fields: [], waitlistMode: "none" }]),
      ),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 0 })),
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({
          queues: [
            {
              id: "pt-closed",
              name: "Closed Mooring",
              slug: "closed-mooring",
              waitlistMode: "none",
              active: true,
              totalCount: 1,
              waitlistedCount: 1,
              offeredCount: 0,
            },
          ],
          publicEnabled: true,
          items: [entryState],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: { all: 1, waitlisted: 1, offered: 0 },
          },
        }),
      ),
      http.put("*/api/v1/admin/applications/:id/public-waitlist", async ({ params, request }) => {
        const body = (await request.json()) as { suppressed: boolean; redactedFields: string[] };
        entryState = { ...entryState, ...body };
        savedDetails.push({ id: params.id as string, body });
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=waitlists",
      path: "/console/permits",
    });

    // Even when waitlistMode is "none", the closed type with queued entries appears in Waitlists.
    expect(await screen.findByText("Sam Skipper")).toBeInTheDocument();
    const queuesNav = screen.getByRole("navigation", { name: "Waitlist queues" });
    expect(within(queuesNav).getByRole("button", { name: /Closed Mooring/ })).toBeInTheDocument();

    const suppress = screen.getByRole("checkbox", { name: "Suppress row for Sam Skipper" });
    await user.click(suppress);
    await waitFor(() => expect(savedDetails).toHaveLength(1));
    expect(savedDetails[0]).toEqual({
      id: "app-closed-1",
      body: { suppressed: true, redactedFields: [] },
    });

    // Switch away to Queue and back to Waitlists: the saved suppressed state stays checked.
    await user.click(screen.getAllByRole("button", { name: /^queue$/i })[0]);
    await screen.findByRole("list", { name: /needs your action/i });
    await user.click(screen.getByRole("button", { name: /^waitlists$/i }));

    const suppressAfterSwitch = await screen.findByRole("checkbox", { name: "Suppress row for Sam Skipper" });
    expect(suppressAfterSwitch).toBeChecked();

    await user.click(screen.getByRole("checkbox", { name: "Redact vessel for Sam Skipper" }));
    await waitFor(() => expect(savedDetails).toHaveLength(2));
    expect(savedDetails[1]).toEqual({
      id: "app-closed-1",
      body: { suppressed: true, redactedFields: ["vesselName"] },
    });
  });
});
