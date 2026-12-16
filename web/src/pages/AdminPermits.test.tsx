import { act, fireEvent } from "@testing-library/react";
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { http, HttpResponse } from "msw";
import { useLocation } from "react-router";
import type { components } from "@harbor/core";
import AdminConsole from "./AdminConsole";
import SendSelectedInvoicesPage from "../invoice/SendSelectedInvoicesPage";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

type PermitsDirectoryItem = components["schemas"]["PermitsDirectoryItem"];

const ORIGINAL_INNER_WIDTH = window.innerWidth;

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", {
    writable: true,
    configurable: true,
    value: width,
  });
  act(() => {
    fireEvent(window, new Event("resize"));
  });
}

function LocationProbe() {
  const loc = useLocation();
  return <output data-testid="loc-probe">{`${loc.pathname}${loc.search}`}</output>;
}

const TYPE_MOORING_ID = "11111111-1111-1111-1111-111111111111";
const TYPE_RACK_ID = "22222222-2222-2222-2222-222222222222";

function makeRecord(
  overrides: Partial<PermitsDirectoryItem> & { key: string; holderName: string },
): PermitsDirectoryItem {
  return {
    href: `/console/permits/${overrides.permitNumber || overrides.applicationId || overrides.permitId || overrides.key}`,
    applicationId: overrides.key,
    permitId: null,
    reference: "2026-0001",
    permitNumber: null,
    holderUserId: "u-holder",
    holderEmail: "holder@example.com",
    permitTypeId: TYPE_RACK_ID,
    permitTypeName: "Kayak rack",
    status: "submitted",
    statusKind: "application",
    applicationStatus: "submitted",
    conditional: false,
    paymentState: "unbilled",
    balanceCents: 0,
    feeCents: 5000,
    feeEstimated: true,
    paidCents: 0,
    paymentFailed: false,
    year: 2026,
    periodStart: null,
    periodEnd: null,
    spotLabel: "Rack A-1",
    vesselId: null,
    vesselName: null,
    vesselLengthFt: null,
    isMooring: false,
    lane: "action",
    next: "Decide: approve, waitlist or reject",
    waitlistPosition: null,
    waitlistSize: null,
    createdAt: "2026-09-01T12:00:00Z",
    ...overrides,
  };
}

function makeFixtureRecords(): PermitsDirectoryItem[] {
  const base: PermitsDirectoryItem[] = [
    makeRecord({
      key: "a1",
      applicationId: "a1",
      reference: "2026-0001",
      holderName: "Sue Submitted",
      permitTypeId: TYPE_RACK_ID,
      permitTypeName: "Kayak rack",
      status: "submitted",
      statusKind: "application",
      paymentState: "unbilled",
      feeCents: 5000,
      feeEstimated: true,
      lane: "action",
      next: "Decide: approve, waitlist or reject",
    }),
    makeRecord({
      key: "a2",
      applicationId: "a2",
      permitId: "p2",
      reference: "2026-0002",
      permitNumber: "",
      holderName: "Ned Numberless",
      permitTypeId: TYPE_MOORING_ID,
      permitTypeName: "Mooring permit",
      isMooring: true,
      status: "active",
      statusKind: "permit",
      applicationStatus: "granted",
      paymentState: "paid",
      feeCents: 12000,
      feeEstimated: false,
      paidCents: 12000,
      lane: "action",
      next: "Assign a permit number",
    }),
    makeRecord({
      key: "a3",
      applicationId: "a3",
      permitId: "p3",
      reference: "2026-0003",
      permitNumber: "M-3",
      holderName: "Olive Owing",
      permitTypeId: TYPE_MOORING_ID,
      permitTypeName: "Mooring permit",
      isMooring: true,
      status: "active",
      statusKind: "permit",
      applicationStatus: "granted",
      paymentState: "open",
      balanceCents: 5000,
      feeCents: 7000,
      feeEstimated: false,
      paidCents: 2000,
      lane: "payment",
      next: "Payment required: $50.00 due ($20.00 paid)",
      periodStart: "2026-01-01",
      periodEnd: "2026-12-28",
    }),
    makeRecord({
      key: "a4",
      applicationId: "a4",
      permitId: "p4",
      reference: "2026-0004",
      permitNumber: "K-4",
      holderName: "Rae Refunded",
      permitTypeId: TYPE_RACK_ID,
      permitTypeName: "Kayak rack",
      status: "active",
      statusKind: "permit",
      applicationStatus: "granted",
      paymentState: "refunded",
      feeCents: 5000,
      feeEstimated: false,
      paidCents: 0,
      lane: "done",
      next: "Permit issued; payment refunded",
    }),
    makeRecord({
      key: "a5",
      applicationId: "a5",
      permitId: "p5",
      reference: "2026-0005",
      permitNumber: "M-5",
      holderName: "Bounced Bea",
      permitTypeId: TYPE_MOORING_ID,
      permitTypeName: "Mooring permit",
      isMooring: true,
      status: "active",
      statusKind: "permit",
      applicationStatus: "granted",
      paymentState: "open",
      balanceCents: 12000,
      feeCents: 12000,
      feeEstimated: false,
      paymentFailed: true,
      lane: "action",
      next: "Payment failed: follow up or cancel",
    }),
    makeRecord({
      key: "permit-p6",
      applicationId: null,
      permitId: "p6",
      reference: null,
      permitNumber: "OLD-9",
      holderName: "Pat Legacy",
      permitTypeId: TYPE_RACK_ID,
      permitTypeName: "Kayak rack",
      status: "expired",
      statusKind: "permit",
      applicationStatus: null,
      paymentState: null,
      feeCents: null,
      feeEstimated: false,
      year: 2024,
      periodStart: "2024-05-01",
      periodEnd: "2024-10-01",
      lane: "done",
      next: "Permit expired",
    }),
  ];

  // Add 22 more submitted records -> 28 total (>25 pagination).
  for (let i = 7; i <= 28; i++) {
    base.push(
      makeRecord({
        key: `a-${i}`,
        applicationId: `a-${i}`,
        reference: `2026-${String(i).padStart(4, "0")}`,
        holderName: `Applicant ${String(i).padStart(2, "0")}`,
        status: "submitted",
        lane: "action",
      }),
    );
  }
  return base;
}

function matchesView(item: PermitsDirectoryItem, view: string): boolean {
  switch (view) {
    case "needs_action":
      return item.lane === "action";
    case "payment_due":
      return item.paymentState === "open" || item.paymentFailed;
    case "active":
      return item.statusKind === "permit" && item.status === "active";
    case "ending_soon":
      return item.permitNumber === "M-3";
    case "all":
    default:
      return true;
  }
}

function installRegistryHandlers(
  records: PermitsDirectoryItem[],
  opts: {
    onGrant?: (id: string, permitNumber: string) => Response | void;
    onAssign?: (id: string, permitNumber: string) => void;
    onRevoke?: (id: string, refund?: boolean) => void;
    onRefund?: (id: string, cancel?: boolean) => void;
    requests?: URL[];
    prefs?: components["schemas"]["TablePreferenceRecord"][];
  } = {},
) {
  const putBodies: unknown[] = [];
  let resetCalls = 0;

  server.use(
    http.get("*/api/v1/admin/applications", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/permit-types", () =>
      HttpResponse.json([
        { id: TYPE_MOORING_ID, name: "Mooring permit", fields: [] },
        { id: TYPE_RACK_ID, name: "Kayak rack", fields: [] },
      ]),
    ),
    http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/permits/pending-count", () => HttpResponse.json({ count: 1 })),
    http.get("*/api/v1/admin/waitlist", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/waitlist/settings", () => HttpResponse.json({ enabled: false })),
    http.get("*/api/v1/admin/charges", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/invoices", () => HttpResponse.json([])),
    http.get("*/api/v1/admin/table-preferences", () =>
      HttpResponse.json({ items: opts.prefs ?? [] }),
    ),
    http.put("*/api/v1/admin/table-preferences/permits", async ({ request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      putBodies.push(body);
      return HttpResponse.json({
        listKey: "permits",
        updatedAt: "2026-09-01T00:00:00Z",
        ...body,
      });
    }),
    http.delete("*/api/v1/admin/table-preferences/permits", () => {
      resetCalls++;
      return new HttpResponse(null, { status: 204 });
    }),
    http.get("*/api/v1/admin/permits/directory", ({ request }) => {
      const url = new URL(request.url);
      opts.requests?.push(url);

      const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
      const view = url.searchParams.get("view") ?? "needs_action";
      const typeFilter = url.searchParams.get("type") ?? "";
      const stage = url.searchParams.get("stage") ?? "";
      const year = url.searchParams.get("year") ?? "";
      const page = Number(url.searchParams.get("page") ?? "1");
      const pageSize = Number(url.searchParams.get("pageSize") ?? "25");

      const scoped = records.filter((item) => {
        if (q) {
          const hay = [item.permitNumber, item.reference, item.holderName, item.holderEmail, item.permitTypeName]
            .filter(Boolean)
            .join(" ")
            .toLowerCase();
          if (!hay.includes(q)) return false;
        }
        if (typeFilter && item.permitTypeId !== typeFilter) return false;
        if (year && String(item.year ?? "") !== year) return false;
        if (stage === "payment_failed" && !item.paymentFailed) return false;
        if (stage === "expired" && !(item.statusKind === "permit" && item.status === "expired")) return false;
        if (stage === "pending_number" && !(item.statusKind === "permit" && item.status === "active" && !item.permitNumber)) return false;
        return true;
      });

      const viewed = scoped.filter((it) => matchesView(it, view));
      const start = (page - 1) * pageSize;
      const items = viewed.slice(start, start + pageSize);

      return HttpResponse.json({
        items,
        meta: {
          page,
          pageSize,
          total: viewed.length,
          from: items.length ? start + 1 : 0,
          to: start + items.length,
          view,
          sort: url.searchParams.get("sort") ?? "createdAt",
          dir: url.searchParams.get("dir") ?? "desc",
          viewCounts: {
            needs_action: scoped.filter((it) => matchesView(it, "needs_action")).length,
            payment_due: scoped.filter((it) => matchesView(it, "payment_due")).length,
            active: scoped.filter((it) => matchesView(it, "active")).length,
            ending_soon: scoped.filter((it) => matchesView(it, "ending_soon")).length,
            all: scoped.length,
          },
        },
        filterOptions: {
          permitTypes: [
            { id: TYPE_MOORING_ID, name: "Mooring permit" },
            { id: TYPE_RACK_ID, name: "Kayak rack" },
          ],
          years: [2026, 2024],
        },
      });
    }),
    http.post("*/api/v1/admin/applications/:id/grant", async ({ params, request }) => {
      const body = (await request.json()) as { permitNumber: string };
      const custom = opts.onGrant?.(params.id as string, body.permitNumber);
      if (custom) return custom;
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("*/api/v1/admin/permits/:id/assign-number", async ({ params, request }) => {
      const body = (await request.json()) as { permitNumber: string };
      opts.onAssign?.(params.id as string, body.permitNumber);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("*/api/v1/admin/permits/:id/revoke", async ({ params, request }) => {
      const body = (await request.json()) as { refund?: boolean };
      opts.onRevoke?.(params.id as string, body.refund);
      return HttpResponse.json({ refundedCount: 0, refundedCents: 0 });
    }),
    http.post("*/api/v1/admin/permits/:id/refund", async ({ params, request }) => {
      const body = (await request.json()) as { cancelPermit?: boolean };
      opts.onRefund?.(params.id as string, body.cancelPermit);
      return HttpResponse.json({ refundedCount: 1, refundedCents: 5000 });
    }),
  );

  return { putBodies, getResetCalls: () => resetCalls };
}

describe("AdminPermits on IndexPage (#182, #201)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    window.sessionStorage.clear();
    setViewportWidth(ORIGINAL_INNER_WIDTH);
  });

  it("loads ?tab=permits with server viewCounts, combined Type+Year filters across >25 pages, returnTo links, and table preferences", async () => {
    const records = makeFixtureRecords();
    const requests: URL[] = [];
    const { putBodies, getResetCalls } = installRegistryHandlers(records, { requests });

    const { user } = renderWithProviders(
      <>
        <AdminConsole />
        <LocationProbe />
      </>,
      { route: "/console/permits?tab=permits&view=all", path: "/console/permits" },
    );

    const table = await screen.findByRole("table");
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Server view tabs present with counts from the full 28-record dataset.
    const tablists = screen.getAllByRole("tablist");
    const viewTabs = tablists[0];
    expect(within(viewTabs).getByRole("tab", { name: /Needs your action\s*25/ })).toBeInTheDocument();
    expect(within(viewTabs).getByRole("tab", { name: /Payment due\s*2/ })).toBeInTheDocument();
    expect(within(viewTabs).getByRole("tab", { name: /Active\s*4/ })).toBeInTheDocument();
    expect(within(viewTabs).getByRole("tab", { name: /Ending in 30 days\s*1/ })).toBeInTheDocument();
    expect(within(viewTabs).getByRole("tab", { name: /All\s*28/ })).toBeInTheDocument();

    // Joined record & returnTo preservation + refunded never says "Paid".
    const sueLink = within(table).getByRole("link", { name: /#2026-0001/ });
    expect(sueLink).toHaveAttribute(
      "href",
      expect.stringContaining(`/console/permits/a1?returnTo=${encodeURIComponent("/console/permits?tab=permits&view=all")}`),
    );
    const raeRow = within(table).getByRole("row", { name: /Rae Refunded/ });
    expect(within(raeRow).getByText("Refunded")).toBeInTheDocument();
    expect(within(raeRow).queryByText("Paid")).not.toBeInTheDocument();

    // Page 2 loads the remaining 3 of 28 records while keeping tab=permits in the URL.
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await within(screen.getByRole("table")).findByText("Applicant 28")).toBeInTheDocument();
    expect(screen.getByTestId("loc-probe").textContent).toContain("tab=permits");
    expect(screen.getByTestId("loc-probe").textContent).toContain("page=2");

    // Combined Type + Year filters use server-provided filterOptions and reset page to 1.
    await user.selectOptions(screen.getByRole("combobox", { name: "Filter by permit type" }), TYPE_RACK_ID);
    await user.selectOptions(screen.getByRole("combobox", { name: "Filter by year" }), "2024");
    await waitFor(() => {
      const last = requests[requests.length - 1];
      expect(last.searchParams.get("type")).toBe(TYPE_RACK_ID);
      expect(last.searchParams.get("year")).toBe("2024");
      expect(last.searchParams.get("page")).toBe("1");
    });
    expect(await within(screen.getByRole("table")).findByText("Pat Legacy")).toBeInTheDocument();

    // Save and reset "permits" table preferences.
    await user.click(screen.getByRole("button", { name: /Columns/i }));
    await user.click(screen.getByRole("checkbox", { name: "Location" }));
    await waitFor(() => expect(putBodies.length).toBeGreaterThanOrEqual(1));
    await user.click(await screen.findByRole("button", { name: "Done" }));

    await user.click(screen.getByRole("button", { name: /Columns/i }));
    const resetBtn = await screen.findByRole("button", { name: "Reset to default" });
    await waitFor(() => expect(resetBtn).toBeEnabled());
    await user.click(resetBtn);
    await waitFor(() => expect(getResetCalls()).toBe(1));
  });

  it("handles inline quick actions, refreshes rows on success, and surfaces server errors", async () => {
    const records = makeFixtureRecords().slice(0, 6);
    const assigned: [string, string][] = [];
    const revoked: [string, boolean | undefined][] = [];
    let failGrantOnce = true;

    installRegistryHandlers(records, {
      onGrant: (_id, permitNumber) => {
        if (failGrantOnce) {
          failGrantOnce = false;
          return HttpResponse.json(
            { message: `Permit number ${permitNumber} is already in use.` },
            { status: 409 },
          );
        }
        return undefined;
      },
      onAssign: (id, num) => assigned.push([id, num]),
      onRevoke: (id, refund) => revoked.push([id, refund]),
    });

    const { user } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits&view=all",
      path: "/console/permits",
    });

    const table = await screen.findByRole("table");
    const sueRow = within(table).getByRole("row", { name: /Sue Submitted/ });
    await user.click(within(sueRow).getByRole("button", { name: "Approve" }));
    await user.type(within(sueRow).getByRole("textbox", { name: "Permit number" }), "K-99");
    await user.click(within(sueRow).getByRole("button", { name: "Grant" }));
    expect(await screen.findByText(/Permit number K-99 is already in use\./)).toBeInTheDocument();

    await user.click(within(sueRow).getByRole("button", { name: "Grant" }));
    expect(await screen.findByText("Permit granted.")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText(/Loading permits/)).not.toBeInTheDocument());

    const nedRow = await screen.findByRole("row", { name: /Ned Numberless/ });
    await user.type(
      within(nedRow).getByRole("textbox", { name: "Assign permit number for Ned Numberless" }),
      "M-2026-14",
    );
    await user.click(within(nedRow).getByRole("button", { name: "Assign #" }));
    await waitFor(() => expect(assigned).toEqual([["p2", "M-2026-14"]]));
    expect(await screen.findByText("Permit number assigned.")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText(/Loading permits/)).not.toBeInTheDocument());

    const oliveRow = await screen.findByRole("row", { name: /Olive Owing/ });
    await user.click(within(oliveRow).getByRole("button", { name: "Revoke" }));
    await user.click(within(oliveRow).getByRole("button", { name: /^Revoke without/ }));
    await waitFor(() => expect(revoked).toEqual([["p3", false]]));
  });

  it("renders stacked 390px phone cards, 403 denied, and 500 Retry recovery", async () => {
    const records = makeFixtureRecords().slice(0, 3);
    installRegistryHandlers(records);

    setViewportWidth(390);
    const { unmount } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits",
      path: "/console/permits",
    });

    const nedCardLink = await screen.findByRole("link", {
      name: /Open Mooring permit 2026-0002 for Ned Numberless/,
    });
    expect(nedCardLink.className).toContain("min-h-11");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    unmount();

    // 500 error + Retry recovery
    setViewportWidth(1440);
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/permits/directory", () => {
        if (fail) {
          return HttpResponse.json({ message: "Database unavailable." }, { status: 500 });
        }
        return HttpResponse.json({
          items: [records[0]],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "needs_action",
            sort: "createdAt",
            dir: "desc",
            viewCounts: { needs_action: 1, payment_due: 0, active: 0, ending_soon: 0, all: 1 },
          },
          filterOptions: { permitTypes: [], years: [] },
        });
      }),
    );

    const { user, unmount: unmount2 } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits",
      path: "/console/permits",
    });
    expect(await screen.findByText("Database unavailable.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: /Retry/i }));
    expect(await screen.findByText("Sue Submitted")).toBeInTheDocument();
    unmount2();

    // 403 access denial
    server.use(
      http.get("*/api/v1/admin/permits/directory", () =>
        HttpResponse.json({ message: "Forbidden" }, { status: 403 }),
      ),
    );
    renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits",
      path: "/console/permits",
    });
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
  });

  it("maps selected permits across pages to granted permitIds, excludes ungranted rows, restores selection on Cancel despite server activeView preference, and hides selection at 390px (#239)", async () => {
    const records = makeFixtureRecords();
    const previewBodies: components["schemas"]["SelectedInvoicesRequest"][] = [];
    let sendCalls = 0;

    installRegistryHandlers(records, {
      prefs: [
        {
          listKey: "permits",
          schemaVersion: 1,
          columns: {
            order: [
              "record",
              "holder",
              "type",
              "stage",
              "payment",
              "term",
              "location",
              "vessel",
              "season",
              "rateClass",
              "actions",
            ],
            hidden: ["location", "vessel", "season", "rateClass"],
          },
          density: "comfortable",
          activeView: "active",
          updatedAt: "2026-12-14T12:00:00Z",
        },
      ],
    });

    server.use(
      http.post("*/api/v1/admin/invoices/send-selected/preview", async ({ request }) => {
        previewBodies.push(
          (await request.json()) as components["schemas"]["SelectedInvoicesRequest"],
        );
        return HttpResponse.json({
          scope: "permits",
          eligibleCount: 1,
          uniqueRecipientCount: 1,
          totalBalanceCents: 5000,
          excludedMissingEmailCount: 0,
          excludedZeroBalanceCount: 1,
          excludedVoidedCount: 0,
          skippedRecentlySentCount: 0,
          skipSentWithinDays: 7,
          overrideResendWindow: false,
        });
      }),
      http.post("*/api/v1/admin/invoices/send-selected", () => {
        sendCalls += 1;
        return HttpResponse.json({
          scope: "permits",
          sent: 1,
          skipped: 0,
          failed: 0,
          notEmailed: 0,
          excludedZeroBalance: 1,
          excludedVoided: 0,
        });
      }),
    );

    const { user, unmount } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits&view=all",
      routes: [
        {
          path: "/console/permits",
          element: (
            <>
              <AdminConsole />
              <LocationProbe />
            </>
          ),
        },
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
      ],
    });

    // Clean checkbox labels never say "Select Open ...".
    const oliveCheckbox = await screen.findByRole("checkbox", {
      name: "Select Mooring permit M-3 for Olive Owing",
    });
    expect(screen.queryByRole("checkbox", { name: /^Select Open / })).not.toBeInTheDocument();

    // Select granted permit (a3 -> p3), backfilled permit (permit-p6 -> p6), and ungranted app (a1 -> null).
    await user.click(oliveCheckbox);
    await user.click(
      screen.getByRole("checkbox", { name: "Select Kayak rack OLD-9 for Pat Legacy" }),
    );
    await user.click(
      screen.getByRole("checkbox", { name: "Select Kayak rack 2026-0001 for Sue Submitted" }),
    );
    expect(screen.getByText("3 selected")).toBeInTheDocument();

    // Paginate to page 2 and select one more ungranted application (a-28).
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(
      await screen.findByRole("checkbox", { name: "Select Kayak rack 2026-0028 for Applicant 28" }),
    );
    expect(screen.getByText("4 selected")).toBeInTheDocument();

    // Click Send invoices -> preview receives ONLY granted permitIds ["p3", "p6"]!
    await user.click(screen.getByRole("button", { name: "Send invoices" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($50.00)" }),
    ).toBeEnabled();
    expect(previewBodies).toHaveLength(1);
    expect(previewBodies[0]).toEqual({
      permitIds: ["p3", "p6"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    expect(
      screen.getByText("Ungranted applications (no permit issued)").nextElementSibling,
    ).toHaveTextContent("2");
    expect(sendCalls).toBe(0);

    // Cancel returns to exact Permits URL + page 2 and restores all 4 selected checkboxes!
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(
      await screen.findByRole("checkbox", {
        name: "Select Kayak rack 2026-0028 for Applicant 28",
      }),
    ).toBeChecked();
    expect(screen.getByText("4 selected")).toBeInTheDocument();
    expect(screen.getByTestId("loc-probe").textContent).toBe(
      "/console/permits?tab=permits&view=all&page=2",
    );

    // Re-opening Send invoices from page 2 still preserves page-1 permitId metadata!
    await user.click(screen.getByRole("button", { name: "Send invoices" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($50.00)" }),
    ).toBeEnabled();
    expect(previewBodies).toHaveLength(2);
    expect(previewBodies[1]).toEqual({
      permitIds: ["p3", "p6"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    expect(sendCalls).toBe(0);
    unmount();

    // Verify 390px omits checkboxes and Send invoices selection bar completely.
    setViewportWidth(390);
    renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits&view=all",
      path: "/console/permits",
    });
    expect(
      await screen.findByRole("link", { name: /Open Mooring permit M-3 for Olive Owing/ }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /Select / })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send invoices" })).not.toBeInTheDocument();
  });

  it("suppresses server activeView preference redirect when Cancel restores selection to the default Permits view (#239)", async () => {
    const records = makeFixtureRecords().slice(0, 6);
    installRegistryHandlers(records, {
      prefs: [
        {
          listKey: "permits",
          schemaVersion: 1,
          columns: {
            order: [
              "record",
              "holder",
              "type",
              "stage",
              "payment",
              "term",
              "location",
              "vessel",
              "season",
              "rateClass",
              "actions",
            ],
            hidden: ["location", "vessel", "season", "rateClass"],
          },
          density: "comfortable",
          activeView: "active",
          updatedAt: "2026-12-14T12:00:00Z",
        },
      ],
    });

    server.use(
      http.post("*/api/v1/admin/invoices/send-selected/preview", () =>
        HttpResponse.json({
          scope: "permits",
          eligibleCount: 1,
          uniqueRecipientCount: 1,
          totalBalanceCents: 12000,
          excludedMissingEmailCount: 0,
          excludedZeroBalanceCount: 0,
          excludedVoidedCount: 0,
          skippedRecentlySentCount: 0,
          skipSentWithinDays: 7,
          overrideResendWindow: false,
        }),
      ),
    );

    const { user } = renderWithProviders(<AdminConsole />, {
      route: "/console/permits?tab=permits",
      routes: [
        {
          path: "/console/permits",
          element: (
            <>
              <AdminConsole />
              <LocationProbe />
            </>
          ),
        },
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
      ],
    });

    // Wait for server preference ("active") to hydrate first, then switch back to default "Needs your action" (omits view=).
    const tablist = await screen.findByRole("tablist", { name: "Saved views" });
    await waitFor(() =>
      expect(within(tablist).getByRole("tab", { name: /Active/ })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    await user.click(within(tablist).getByRole("tab", { name: /Needs your action/ }));
    await waitFor(() =>
      expect(screen.getByTestId("loc-probe").textContent).toBe("/console/permits?tab=permits"),
    );

    await user.click(
      await screen.findByRole("checkbox", { name: "Select Mooring permit M-5 for Bounced Bea" }),
    );
    await user.click(screen.getByRole("button", { name: "Send invoices" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($120.00)" }),
    ).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    // Even after server preference (activeView: "active") resolves, needs_action stays active and checkbox stays checked!
    expect(
      await screen.findByRole("checkbox", { name: "Select Mooring permit M-5 for Bounced Bea" }),
    ).toBeChecked();
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByTestId("loc-probe").textContent).toBe("/console/permits?tab=permits");
  });
});

