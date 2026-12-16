import { act, fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { useLocation } from "react-router";
import type { components } from "@harbor/core";
import {
  bulkHandoffStorageKey,
  createBulkSelectionHandoff,
  type BulkRestoreLocationState,
} from "../lib/bulkSelection";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import SendSelectedInvoicesPage, {
  type PermitInvoiceSelectionMeta,
  type PersonInvoiceSelectionMeta,
} from "./SendSelectedInvoicesPage";

type SelectedInvoicesRequest = components["schemas"]["SelectedInvoicesRequest"];
type SelectedInvoicesPreview = components["schemas"]["SelectedInvoicesPreview"];
type SendSelectedInvoicesResult = components["schemas"]["SendSelectedInvoicesResult"];

const API = `${window.location.origin}/provincetown/api/v1`;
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

function ReturnTargetProbe() {
  const loc = useLocation();
  const state = loc.state as BulkRestoreLocationState | null;
  return (
    <div>
      <output data-testid="return-url">{`${loc.pathname}${loc.search}`}</output>
      <output data-testid="return-restore">
        {state?.bulkRestore ? JSON.stringify(state.bulkRestore) : "none"}
      </output>
    </div>
  );
}

function makePreview(
  overrides: Partial<SelectedInvoicesPreview> = {},
): SelectedInvoicesPreview {
  return {
    scope: "people",
    eligibleCount: 3,
    uniqueRecipientCount: 2,
    totalBalanceCents: 25000,
    excludedMissingEmailCount: 1,
    excludedZeroBalanceCount: 2,
    excludedVoidedCount: 1,
    skippedRecentlySentCount: 1,
    skipSentWithinDays: 7,
    overrideResendWindow: false,
    ...overrides,
  };
}

function makeSendResult(
  overrides: Partial<SendSelectedInvoicesResult> = {},
): SendSelectedInvoicesResult {
  return {
    scope: "people",
    sent: 3,
    skipped: 1,
    failed: 0,
    notEmailed: 1,
    excludedZeroBalance: 2,
    excludedVoided: 1,
    ...overrides,
  };
}

describe("SendSelectedInvoicesPage (#239)", () => {
  beforeEach(() => {
    window.sessionStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    window.sessionStorage.clear();
    setViewportWidth(ORIGINAL_INNER_WIDTH);
  });

  it("auto-previews People selection, requires two-step confirmation, displays all 6 result counts, and clears handoff on success", async () => {
    const previewBodies: SelectedInvoicesRequest[] = [];
    const sendBodies: SelectedInvoicesRequest[] = [];

    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, async ({ request }) => {
        const body = (await request.json()) as SelectedInvoicesRequest;
        previewBodies.push(body);
        return HttpResponse.json(makePreview());
      }),
      http.post(`${API}/admin/invoices/send-selected`, async ({ request }) => {
        const body = (await request.json()) as SelectedInvoicesRequest;
        sendBodies.push(body);
        return HttpResponse.json(makeSendResult());
      }),
    );

    const { locationState } = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2"],
      metaByRowId: {
        u1: { label: "Alice Anchor", email: "alice@example.com" },
        u2: { label: "Bob Buoy", email: "bob@example.com" },
      },
      returnTo: "/console/users?q=a&page=2",
      fallbackReturnTo: "/console/users",
    });

    const { user } = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/users", element: <ReturnTargetProbe /> },
      ],
    });

    expect(
      await screen.findByRole("button", { name: "Review and send 3 invoices ($250.00)" }),
    ).toBeEnabled();
    expect(document.title).toContain("Send selected invoices");
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Mount preview sent personIds + explicit default resend fields; zero send calls yet.
    expect(previewBodies).toHaveLength(1);
    expect(previewBodies[0]).toEqual({
      personIds: ["u1", "u2"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    expect(sendBodies).toHaveLength(0);

    // Preview summary metrics and exclusions render clearly.
    const totals = screen.getByLabelText("Preview totals");
    expect(within(totals).getByText("3")).toBeInTheDocument();
    expect(within(totals).getByText("2")).toBeInTheDocument();
    expect(within(totals).getByText("$250.00")).toBeInTheDocument();
    expect(screen.getByText("Skipped (emailed within 7 days)")).toBeInTheDocument();
    expect(screen.getByText("Excluded (missing email address)")).toBeInTheDocument();
    expect(screen.getByText("Excluded (paid or $0.00 balance)")).toBeInTheDocument();
    expect(screen.getByText("Excluded (voided invoices)")).toBeInTheDocument();

    // Add an optional note before confirming.
    await user.type(
      screen.getByLabelText(/Note \(optional, shown above each invoice\)/i),
      "  Please pay before May 1.  ",
    );

    // Step 1 opens inline confirmation without sending yet.
    await user.click(
      screen.getByRole("button", { name: "Review and send 3 invoices ($250.00)" }),
    );
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Send 3 open invoices totaling $250.00 to 2 unique recipients?");
    expect(sendBodies).toHaveLength(0);

    // Step 2 confirms and sends.
    await user.click(within(alert).getByRole("button", { name: "Confirm and send" }));
    await waitFor(() => expect(sendBodies).toHaveLength(1));
    expect(sendBodies[0]).toEqual({
      personIds: ["u1", "u2"],
      note: "Please pay before May 1.",
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });

    // All 6 result counts display in Delivery result card and handoff is cleared.
    const counts = await screen.findByLabelText("Delivery counts");
    expect(within(counts).getByText("Sent").nextElementSibling).toHaveTextContent("3");
    expect(within(counts).getByText("Skipped (recently sent)").nextElementSibling).toHaveTextContent("1");
    expect(within(counts).getByText("Failed").nextElementSibling).toHaveTextContent("0");
    expect(within(counts).getByText("Not emailed (missing email)").nextElementSibling).toHaveTextContent("1");
    expect(within(counts).getByText("Excluded (paid or $0.00)").nextElementSibling).toHaveTextContent("2");
    expect(within(counts).getByText("Excluded (voided)").nextElementSibling).toHaveTextContent("1");
    expect(
      window.sessionStorage.getItem(bulkHandoffStorageKey("provincetown", "send_invoices")),
    ).toBeNull();

    // Back returns to exact originating URL without restoring selection.
    await user.click(screen.getByRole("button", { name: "Back to People" }));
    expect(await screen.findByTestId("return-url")).toHaveTextContent("/console/users?q=a&page=2");
    expect(screen.getByTestId("return-restore")).toHaveTextContent("none");
  });

  it("maps Permits rows to granted permitIds, surfaces ungranted exclusions, shows shared-invoice note, and skips API when all selected rows are ungranted", async () => {
    const previewBodies: SelectedInvoicesRequest[] = [];
    const sendBodies: SelectedInvoicesRequest[] = [];

    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, async ({ request }) => {
        const body = (await request.json()) as SelectedInvoicesRequest;
        previewBodies.push(body);
        return HttpResponse.json(
          makePreview({
            scope: "permits",
            eligibleCount: 1,
            uniqueRecipientCount: 1,
            totalBalanceCents: 12500,
            skippedRecentlySentCount: 0,
            excludedMissingEmailCount: 0,
            excludedZeroBalanceCount: 0,
            excludedVoidedCount: 0,
          }),
        );
      }),
      http.post(`${API}/admin/invoices/send-selected`, async ({ request }) => {
        sendBodies.push((await request.json()) as SelectedInvoicesRequest);
        return HttpResponse.json(makeSendResult({ scope: "permits", sent: 1 }));
      }),
    );

    const mixed = createBulkSelectionHandoff<PermitInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "permits",
      action: "send_invoices",
      selectedRowIds: ["a3", "permit-p6", "a1"],
      metaByRowId: {
        a3: {
          permitId: "p3",
          applicationId: "a3",
          label: "Permit #M-3",
          holderName: "Olive Owing",
          permitTypeName: "Mooring permit",
        },
        "permit-p6": {
          permitId: "p6",
          applicationId: null,
          label: "Permit #OLD-9",
          holderName: "Pat Legacy",
          permitTypeName: "Kayak rack",
        },
        a1: {
          permitId: null,
          applicationId: "a1",
          label: "#2026-0001",
          holderName: "Sue Submitted",
          permitTypeName: "Kayak rack",
        },
      },
      returnTo: "/console/permits?tab=permits&view=all",
      fallbackReturnTo: "/console/permits?tab=permits",
    });

    const { unmount } = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: mixed.locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/permits", element: <ReturnTargetProbe /> },
      ],
    });

    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($125.00)" }),
    ).toBeEnabled();
    expect(previewBodies).toHaveLength(1);
    expect(previewBodies[0]).toEqual({
      permitIds: ["p3", "p6"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    expect(
      screen.getByText("Ungranted applications (no permit issued)").nextElementSibling,
    ).toHaveTextContent("1");
    expect(
      screen.getByText("Shared invoices across selected permits are counted and emailed once."),
    ).toBeInTheDocument();
    expect(sendBodies).toHaveLength(0);
    unmount();

    // All-ungranted selection skips preview API completely, disables Send, and restores all on Cancel.
    const allUngranted = createBulkSelectionHandoff<PermitInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "permits",
      action: "send_invoices",
      selectedRowIds: ["a1", "a2"],
      metaByRowId: {
        a1: {
          permitId: null,
          applicationId: "a1",
          label: "#2026-0001",
          holderName: "Sue Submitted",
          permitTypeName: "Kayak rack",
        },
        a2: {
          permitId: null,
          applicationId: "a2",
          label: "#2026-0002",
          holderName: "Sam Waiting",
          permitTypeName: "Mooring permit",
        },
      },
      returnTo: "/console/permits?tab=permits&view=all&page=2",
      fallbackReturnTo: "/console/permits?tab=permits",
    });

    const { user } = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: allUngranted.locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/permits", element: <ReturnTargetProbe /> },
      ],
    });

    expect(
      await screen.findByText(/None of the selected rows have a granted permit yet/i),
    ).toBeInTheDocument();
    // Still only the 1 preview from the mixed test above — zero new calls!
    expect(previewBodies).toHaveLength(1);
    expect(sendBodies).toHaveLength(0);
    expect(
      screen.getByText("Ungranted applications (no permit issued)").nextElementSibling,
    ).toHaveTextContent("2");
    expect(screen.getByRole("button", { name: "Review and send invoices" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByTestId("return-url")).toHaveTextContent(
      "/console/permits?tab=permits&view=all&page=2",
    );
    expect(JSON.parse(screen.getByTestId("return-restore").textContent ?? "{}")).toMatchObject({
      directory: "permits",
      selectedRowIds: ["a1", "a2"],
    });
  });

  it("invalidates stale previews on resend days, override toggle, and row removal; validates inputs inline; offers Convention #25 override hint", async () => {
    const previewBodies: SelectedInvoicesRequest[] = [];
    let sendCalls = 0;

    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, async ({ request }) => {
        const body = (await request.json()) as SelectedInvoicesRequest;
        previewBodies.push(body);
        if (body.skipSentWithinDays === 7 && !body.overrideResendWindow) {
          // First preview for 2 people: 0 eligible because 2 were recently sent.
          if ((body.personIds?.length ?? 0) === 2) {
            return HttpResponse.json(
              makePreview({
                eligibleCount: 0,
                uniqueRecipientCount: 0,
                totalBalanceCents: 0,
                skippedRecentlySentCount: 2,
                excludedMissingEmailCount: 0,
                excludedZeroBalanceCount: 0,
                excludedVoidedCount: 0,
              }),
            );
          }
        }
        return HttpResponse.json(
          makePreview({
            eligibleCount: body.personIds?.length ?? 1,
            uniqueRecipientCount: body.personIds?.length ?? 1,
            totalBalanceCents: (body.personIds?.length ?? 1) * 5000,
            skippedRecentlySentCount: 0,
            skipSentWithinDays: body.skipSentWithinDays,
            overrideResendWindow: body.overrideResendWindow,
          }),
        );
      }),
      http.post(`${API}/admin/invoices/send-selected`, () => {
        sendCalls += 1;
        return HttpResponse.json(makeSendResult());
      }),
    );

    const { locationState } = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2"],
      metaByRowId: {
        u1: { label: "Alice Anchor", email: "alice@example.com" },
        u2: { label: "Bob Buoy", email: "bob@example.com" },
      },
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    const { user } = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/users", element: <ReturnTargetProbe /> },
      ],
    });

    // Zero-eligible preview due to recent sends disables Send and gives inline override guidance.
    expect(
      await screen.findByText(/Turn on Override resend window and refresh the preview/i),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Review and send invoices" })).toBeDisabled();

    // Toggle override -> marks preview stale immediately.
    await user.click(screen.getByRole("checkbox", { name: /Override resend window/i }));
    expect(screen.getByText("Preview out of date")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Review and send invoices" })).toBeDisabled();

    // Refresh preview -> becomes current with 2 eligible invoices.
    await user.click(screen.getByRole("button", { name: "Refresh preview" }));
    const step1Btn = await screen.findByRole("button", {
      name: "Review and send 2 invoices ($100.00)",
    });
    expect(step1Btn).toBeEnabled();
    expect(previewBodies[1]).toMatchObject({ overrideResendWindow: true, skipSentWithinDays: 7 });

    // Open Step-2 confirmation, then edit note -> confirmation collapses.
    await user.click(step1Btn);
    expect(screen.getByRole("alert")).toHaveTextContent("Send 2 open invoices");
    const noteField = screen.getByLabelText(/Note \(optional/i);
    await user.type(noteField, "Updated note");
    expect(screen.queryByRole("button", { name: "Confirm and send" })).not.toBeInTheDocument();

    // Note > 2000 Unicode runes shows inline error and disables Send.
    fireEvent.change(noteField, { target: { value: "a".repeat(2001) } });
    expect(
      screen.getByText("The note is too long. Use 2000 characters or fewer."),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Review and send 2 invoices ($100.00)" }),
    ).toBeDisabled();
    fireEvent.change(noteField, { target: { value: "Short note" } });

    // Re-open confirmation, then change skipSentWithinDays -> collapses confirmation and marks stale.
    await user.click(
      screen.getByRole("button", { name: "Review and send 2 invoices ($100.00)" }),
    );
    expect(screen.getByRole("button", { name: "Confirm and send" })).toBeInTheDocument();
    const skipInput = screen.getByLabelText(/Skip invoices emailed within \(days\)/i);
    fireEvent.change(skipInput, { target: { value: "-2" } });
    expect(screen.queryByRole("button", { name: "Confirm and send" })).not.toBeInTheDocument();
    expect(screen.getByText("Preview out of date")).toBeInTheDocument();
    expect(screen.getByText("Enter a whole number of days, 0 or more.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Refresh preview" })).toBeDisabled();

    // Fix skipSentWithinDays to 3 and refresh preview.
    fireEvent.change(skipInput, { target: { value: "3" } });
    await user.click(screen.getByRole("button", { name: "Refresh preview" }));
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Review and send 2 invoices ($100.00)" }),
      ).toBeEnabled(),
    );

    // Removing a selected record marks preview stale and requires Refresh preview.
    await user.click(screen.getByRole("button", { name: "Remove Bob Buoy" }));
    expect(screen.getByText("Preview out of date")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Review and send invoices" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Refresh preview" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($50.00)" }),
    ).toBeEnabled();
    expect(previewBodies[previewBodies.length - 1]).toMatchObject({
      personIds: ["u1"],
      skipSentWithinDays: 3,
      overrideResendWindow: true,
    });

    // Cancel STILL restores original handoff.selectedRowIds (both u1 and u2) with zero sends!
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByTestId("return-url")).toHaveTextContent("/console/users");
    expect(JSON.parse(screen.getByTestId("return-restore").textContent ?? "{}")).toMatchObject({
      directory: "people",
      selectedRowIds: ["u1", "u2"],
    });
    expect(sendCalls).toBe(0);
  });

  it("retries only failures safely under default window, override window, 0-day window, and total failure", async () => {
    const sendBodies: SelectedInvoicesRequest[] = [];
    let attempt = 0;

    // Case 1: Default 7-day window partial failure -> retry keeps skipSentWithinDays: 7, override: false.
    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, () =>
        HttpResponse.json(makePreview({ eligibleCount: 3, totalBalanceCents: 15000 })),
      ),
      http.post(`${API}/admin/invoices/send-selected`, async ({ request }) => {
        sendBodies.push((await request.json()) as SelectedInvoicesRequest);
        attempt += 1;
        if (attempt === 1) {
          return HttpResponse.json(makeSendResult({ sent: 2, skipped: 0, failed: 1 }));
        }
        return HttpResponse.json(makeSendResult({ sent: 1, skipped: 2, failed: 0 }));
      }),
    );

    const handoff1 = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2"],
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    const first = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: handoff1.locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/users", element: <ReturnTargetProbe /> },
      ],
    });

    await first.user.click(
      await screen.findByRole("button", { name: "Review and send 3 invoices ($150.00)" }),
    );
    await first.user.click(screen.getByRole("button", { name: "Confirm and send" }));
    expect(await screen.findByRole("button", { name: "Retry failed invoices" })).toBeInTheDocument();
    expect(screen.queryByText(/Retry uses a 1-day resend window/i)).not.toBeInTheDocument();

    await first.user.click(screen.getByRole("button", { name: "Retry failed invoices" }));
    await waitFor(() => expect(sendBodies).toHaveLength(2));
    expect(sendBodies[1]).toEqual({
      personIds: ["u1", "u2"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Retry failed invoices" })).not.toBeInTheDocument(),
    );
    first.unmount();

    // Case 2: Override partial failure -> retry forces overrideResendWindow: false, skipSentWithinDays: 1.
    sendBodies.length = 0;
    attempt = 0;
    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, async ({ request }) => {
        const body = (await request.json()) as SelectedInvoicesRequest;
        return HttpResponse.json(
          makePreview({
            eligibleCount: 2,
            totalBalanceCents: 10000,
            skipSentWithinDays: body.skipSentWithinDays,
            overrideResendWindow: body.overrideResendWindow,
          }),
        );
      }),
      http.post(`${API}/admin/invoices/send-selected`, async ({ request }) => {
        sendBodies.push((await request.json()) as SelectedInvoicesRequest);
        attempt += 1;
        if (attempt === 1) {
          return HttpResponse.json(makeSendResult({ sent: 1, skipped: 0, failed: 1 }));
        }
        return HttpResponse.json(makeSendResult({ sent: 1, skipped: 1, failed: 0 }));
      }),
    );

    const handoff2 = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2"],
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    const second = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: handoff2.locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/users", element: <ReturnTargetProbe /> },
      ],
    });

    await screen.findByRole("button", { name: "Review and send 2 invoices ($100.00)" });
    await second.user.click(screen.getByRole("checkbox", { name: /Override resend window/i }));
    await second.user.click(screen.getByRole("button", { name: "Refresh preview" }));
    await second.user.click(
      await screen.findByRole("button", { name: "Review and send 2 invoices ($100.00)" }),
    );
    await second.user.click(screen.getByRole("button", { name: "Confirm and send" }));

    expect(await screen.findByText(/Retry uses a 1-day resend window/i)).toBeInTheDocument();
    await second.user.click(screen.getByRole("button", { name: "Retry failed invoices" }));
    await waitFor(() => expect(sendBodies).toHaveLength(2));
    expect(sendBodies[0]).toMatchObject({ overrideResendWindow: true, skipSentWithinDays: 7 });
    expect(sendBodies[1]).toEqual({
      personIds: ["u1", "u2"],
      overrideResendWindow: false,
      skipSentWithinDays: 1,
    });
    second.unmount();

    // Case 3: Total failure (sent: 0, failed: 2) under override -> retry preserves override: true.
    sendBodies.length = 0;
    attempt = 0;
    server.use(
      http.post(`${API}/admin/invoices/send-selected`, async ({ request }) => {
        sendBodies.push((await request.json()) as SelectedInvoicesRequest);
        attempt += 1;
        if (attempt === 1) {
          return HttpResponse.json(makeSendResult({ sent: 0, skipped: 0, failed: 2 }));
        }
        return HttpResponse.json(makeSendResult({ sent: 2, skipped: 0, failed: 0 }));
      }),
    );

    const handoff3 = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1", "u2"],
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    const third = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: handoff3.locationState,
      routes: [
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
        { path: "/console/users", element: <ReturnTargetProbe /> },
      ],
    });

    await screen.findByRole("button", { name: "Review and send 2 invoices ($100.00)" });
    await third.user.click(screen.getByRole("checkbox", { name: /Override resend window/i }));
    await third.user.click(screen.getByRole("button", { name: "Refresh preview" }));
    await third.user.click(
      await screen.findByRole("button", { name: "Review and send 2 invoices ($100.00)" }),
    );
    await third.user.click(screen.getByRole("button", { name: "Confirm and send" }));

    expect(await screen.findByRole("button", { name: "Retry failed invoices" })).toBeInTheDocument();
    expect(screen.queryByText(/Retry uses a 1-day resend window/i)).not.toBeInTheDocument();
    await third.user.click(screen.getByRole("button", { name: "Retry failed invoices" }));
    await waitFor(() => expect(sendBodies).toHaveLength(2));
    expect(sendBodies[1]).toEqual({
      personIds: ["u1", "u2"],
      overrideResendWindow: true,
      skipSentWithinDays: 7,
    });
  });

  it("handles preview 500 with Retry, 400 field errors, 403 denied, empty handoff, and 390px touch targets", async () => {
    // 1. Direct visit with no handoff fires zero API calls.
    let apiCalls = 0;
    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, () => {
        apiCalls += 1;
        return HttpResponse.json(makePreview());
      }),
      http.post(`${API}/admin/invoices/send-selected`, () => {
        apiCalls += 1;
        return HttpResponse.json(makeSendResult());
      }),
    );

    const empty = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      path: "/console/invoices/send-selected",
    });
    expect(await screen.findByRole("heading", { name: "No records selected" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open People" })).toHaveAttribute("href", "/console/users");
    expect(screen.getByRole("link", { name: "Open Permits" })).toHaveAttribute(
      "href",
      "/console/permits?tab=permits",
    );
    expect(apiCalls).toBe(0);
    empty.unmount();

    // 2. Preview 500 -> Retry -> 400 field error -> success at 390px width.
    setViewportWidth(390);
    let step = 0;
    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, () => {
        step += 1;
        if (step === 1) {
          return HttpResponse.json({ message: "Database temporarily busy." }, { status: 500 });
        }
        if (step === 2) {
          return HttpResponse.json(
            { message: "Note rejected by server.", field: "note" },
            { status: 400 },
          );
        }
        return HttpResponse.json(makePreview({ eligibleCount: 1, totalBalanceCents: 4000 }));
      }),
    );

    const { locationState } = createBulkSelectionHandoff<PersonInvoiceSelectionMeta>({
      tenantSlug: "provincetown",
      directory: "people",
      action: "send_invoices",
      selectedRowIds: ["u1"],
      metaByRowId: { u1: { label: "Alice Anchor", email: "alice@example.com" } },
      returnTo: "/console/users",
      fallbackReturnTo: "/console/users",
    });

    const mobile = renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: locationState,
      path: "/console/invoices/send-selected",
    });

    expect(await screen.findByText("Database temporarily busy.")).toBeInTheDocument();
    await mobile.user.click(screen.getByRole("button", { name: "Retry" }));
    expect((await screen.findAllByText("Note rejected by server.")).length).toBeGreaterThanOrEqual(1);

    await mobile.user.click(screen.getByRole("button", { name: "Retry" }));
    const sendBtn = await screen.findByRole("button", {
      name: "Review and send 1 invoice ($40.00)",
    });
    expect(sendBtn.className).toContain("min-h-11");
    expect(screen.getByRole("button", { name: "Cancel" }).className).toContain("min-h-11");
    expect(screen.getByRole("button", { name: "← Back to People" }).className).toContain("min-h-11");
    expect(document.querySelectorAll("form form").length).toBe(0);
    mobile.unmount();

    // 3. Preview 403 permission error omits Retry button.
    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, () =>
        HttpResponse.json({ message: "Admin access required." }, { status: 403 }),
      ),
    );
    renderWithProviders(<SendSelectedInvoicesPage />, {
      route: "/console/invoices/send-selected",
      state: locationState,
      path: "/console/invoices/send-selected",
    });
    expect(await screen.findByText("Admin access required.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });
});
