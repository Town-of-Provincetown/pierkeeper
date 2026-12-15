import { act, fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { delay, http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import type { components } from "@harbor/core";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import AdminWaitlists from "./AdminWaitlists";

type WaitlistDirectoryItem = components["schemas"]["WaitlistDirectoryItem"];
type WaitlistQueueSummary = components["schemas"]["WaitlistQueueSummary"];

const Q_MOORING = "11111111-1111-4111-8111-111111111001";
const Q_KAYAK = "11111111-1111-4111-8111-111111111002";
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

afterEach(() => {
  setViewportWidth(ORIGINAL_INNER_WIDTH);
  window.localStorage.clear();
});

function makeEntry(
  idx: number,
  overrides: Partial<WaitlistDirectoryItem> = {},
): WaitlistDirectoryItem {
  return {
    id: `22222222-2222-4222-8222-${String(idx).padStart(12, "0")}`,
    reference: `2026-${String(idx).padStart(4, "0")}`,
    applicationNumber: idx,
    status: "waitlisted",
    permitTypeId: Q_MOORING,
    permitTypeName: "Mooring Waitlist",
    position: idx,
    queueSize: 27,
    waitlistedAt: `2026-01-${String(((idx - 1) % 28) + 1).padStart(2, "0")}T10:00:00Z`,
    createdAt: "2026-01-01T00:00:00Z",
    rejectedOffers: 0,
    applicantUserId: `33333333-3333-4333-8333-${String(idx).padStart(12, "0")}`,
    applicantName: `Applicant ${String(idx).padStart(2, "0")}`,
    applicantEmail: `app${idx}@ptown.test`,
    vesselId: `44444444-4444-4444-8444-${String(idx).padStart(12, "0")}`,
    vesselName: `Boat ${idx}`,
    vesselTypeName: "Sailboat",
    vesselLengthFt: 24,
    location: { kind: "none", label: "", isOffered: false },
    suppressed: false,
    redactedFields: [],
    ...overrides,
  };
}

function makeQueues(counts?: { mTotal?: number; mWait?: number; mOff?: number }): WaitlistQueueSummary[] {
  return [
    {
      id: Q_MOORING,
      name: "Mooring Waitlist",
      slug: "mooring-waitlist",
      waitlistMode: "always",
      active: true,
      totalCount: counts?.mTotal ?? 27,
      waitlistedCount: counts?.mWait ?? 26,
      offeredCount: counts?.mOff ?? 1,
    },
    {
      id: Q_KAYAK,
      name: "Kayak Waitlist",
      slug: "kayak-waitlist",
      waitlistMode: "always",
      active: true,
      totalCount: 1,
      waitlistedCount: 1,
      offeredCount: 0,
    },
  ];
}

function mountWaitlists(route = "/console/waitlists") {
  return renderWithProviders(
    <Routes>
      <Route path="/console/waitlists" element={<AdminWaitlists />} />
      <Route path="/console/waitlists/:id" element={<h1>Entry detail</h1>} />
      <Route path="/console/vessels/:id" element={<h1>Vessel detail</h1>} />
      <Route path="/waitlists" element={<h1>Public waitlists</h1>} />
    </Routes>,
    { route },
  );
}

describe("AdminWaitlists", () => {
  it("renders empty state when zero permit types have a waitlist enabled", async () => {
    server.use(
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({
          queues: [],
          publicEnabled: false,
          items: [],
          meta: {
            page: 1,
            pageSize: 25,
            total: 0,
            from: 0,
            to: 0,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: { all: 0, waitlisted: 0, offered: 0 },
          },
        }),
      ),
    );
    mountWaitlists();
    expect(await screen.findByText("No permit types have a waitlist enabled.")).toBeInTheDocument();
  });

  it("renders empty queue cleanly when one open queue has zero entries", async () => {
    server.use(
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({
          queues: [
            {
              id: Q_MOORING,
              name: "Mooring Waitlist",
              slug: "mooring-waitlist",
              waitlistMode: "always",
              active: true,
              totalCount: 0,
              waitlistedCount: 0,
              offeredCount: 0,
            },
          ],
          publicEnabled: true,
          items: [],
          meta: {
            page: 1,
            pageSize: 25,
            total: 0,
            from: 0,
            to: 0,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: { all: 0, waitlisted: 0, offered: 0 },
          },
        }),
      ),
    );
    mountWaitlists();
    expect(await screen.findByText("No one waiting.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Offer to next/ })).toBeDisabled();
  });

  it("supports >25 pagination with full-queue rank, offered & kept-place states, ?queue= mount preservation, unavailable placeholders, and Offer to next", async () => {
    const allMooring = Array.from({ length: 27 }, (_, i) => {
      const idx = i + 1;
      if (idx === 1) {
        return makeEntry(1, {
          status: "offered",
          applicantName: "Maria Costa",
          location: { id: "55555555-5555-4555-8555-555555555084", kind: "mooring", label: "M-084", isOffered: true },
        });
      }
      if (idx === 2) {
        return makeEntry(2, {
          applicantName: "Kept Holder",
          rejectedOffers: 1,
        });
      }
      if (idx === 27) {
        return makeEntry(27, {
          applicantName: "Page Two Skipper",
          waitlistedAt: null,
        });
      }
      return makeEntry(idx);
    });
    const kayakEntry = makeEntry(28, {
      permitTypeId: Q_KAYAK,
      permitTypeName: "Kayak Waitlist",
      position: 1,
      queueSize: 1,
      applicantName: "Kayak Applicant",
    });

    let mWait = 26;
    let mOff = 1;
    const queries: string[] = [];

    server.use(
      http.get("*/api/v1/admin/waitlist/directory", async ({ request }) => {
        await delay(15);
        const url = new URL(request.url);
        queries.push(url.search);
        const queue = url.searchParams.get("queue") ?? "";
        const page = Number(url.searchParams.get("page") ?? "1");
        const pool =
          queue === Q_MOORING
            ? allMooring
            : queue === Q_KAYAK
              ? [kayakEntry]
              : [...allMooring, kayakEntry];
        const pageItems = pool.slice((page - 1) * 25, page * 25);
        return HttpResponse.json({
          queues: makeQueues({ mTotal: 27, mWait, mOff }),
          publicEnabled: true,
          items: pageItems,
          meta: {
            page,
            pageSize: 25,
            total: pool.length,
            from: pageItems.length ? (page - 1) * 25 + 1 : 0,
            to: (page - 1) * 25 + pageItems.length,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: {
              all: pool.length,
              waitlisted: pool.filter((x) => x.status === "waitlisted").length,
              offered: pool.filter((x) => x.status === "offered").length,
            },
          },
        });
      }),
      http.post("*/api/v1/admin/permit-types/:id/offer-next", () => {
        mWait = 25;
        mOff = 2;
        allMooring[1] = { ...allMooring[1], status: "offered" };
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = mountWaitlists(`/console/waitlists?queue=${Q_MOORING}`);

    // Initial mount preserves ?queue=<uuid> before async queue list arrives.
    expect(await screen.findByText("Maria Costa")).toBeInTheDocument();
    expect(queries[0]).toContain(`queue=${Q_MOORING}`);
    expect(screen.getByText("M-084")).toBeInTheDocument();
    expect(screen.getByText("Offered spot")).toBeInTheDocument();
    expect(screen.getByText("Kept Holder")).toBeInTheDocument();
    expect(screen.getByText("Kept place")).toBeInTheDocument();
    const keptRow = screen.getByText("Kept Holder").closest("tr")!;
    expect(within(keptRow).getByText("of 27")).toBeInTheDocument();

    // Turning on optional unavailable columns shows explicit "— · Schema pending" placeholders.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    await user.click(screen.getByRole("checkbox", { name: "Rate class" }));
    await user.click(screen.getByRole("checkbox", { name: "This season" }));
    await user.click(screen.getByRole("checkbox", { name: "Offer history" }));
    await user.keyboard("{Escape}");
    expect((await screen.findAllByText("— · Schema pending")).length).toBeGreaterThanOrEqual(3);

    // Next page keeps full-queue rank #27 of 27 for NULL waitlistedAt entry.
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Page Two Skipper")).toBeInTheDocument();
    const row = screen.getByText("Page Two Skipper").closest("tr")!;
    expect(within(row).getByText("#27")).toBeInTheDocument();
    expect(within(row).getByText("of 27")).toBeInTheDocument();
    expect(within(row).getByText("Unknown")).toBeInTheDocument();

    // Offer to next refreshes counts and shows feedback.
    await user.click(screen.getByRole("button", { name: /Offer to next in Mooring Waitlist/ }));
    expect(await screen.findByText("Offered to the next person on the waitlist.")).toBeInTheDocument();

    // Switch queue tab to Kayak Waitlist.
    const nav = screen.getByRole("navigation", { name: "Waitlist queues" });
    await user.click(within(nav).getByRole("button", { name: /Kayak Waitlist/ }));
    expect(await screen.findByText("Kayak Applicant")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("shows server error flash when Offer to next fails, renders 390 px mobile cards, 403 forbidden, and 500 Retry", async () => {
    setViewportWidth(390);
    server.use(
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({
          queues: makeQueues({ mTotal: 1, mWait: 1, mOff: 0 }),
          publicEnabled: false,
          items: [
            makeEntry(1, {
              applicantName: "Mobile Skipper",
              position: 3,
              queueSize: 12,
              location: { kind: "mooring_field", label: "West Field", isOffered: false },
            }),
          ],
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
      http.post("*/api/v1/admin/permit-types/:id/offer-next", () =>
        HttpResponse.json({ message: "Offer failed: no open spot." }, { status: 409 }),
      ),
    );

    const mobile = mountWaitlists();
    const cardLink = await screen.findByRole("link", { name: /Mobile Skipper/ });
    expect(cardLink.className).toContain("min-h-11");
    expect(screen.getByText(/#3 of 12/)).toBeInTheDocument();
    expect(screen.getByText("West Field")).toBeInTheDocument();
    await mobile.user.selectOptions(screen.getByLabelText("Queue for Offer to next"), Q_MOORING);
    await mobile.user.click(screen.getByRole("button", { name: /Offer to next in Mooring Waitlist/ }));
    expect(await screen.findByText("Offer failed: no open spot.")).toBeInTheDocument();
    mobile.unmount();

    // 403 Access denied
    server.use(
      http.get("*/api/v1/admin/waitlist/directory", () =>
        HttpResponse.json({ message: "Waitlists are not enabled for this Authority." }, { status: 403 }),
      ),
    );
    const forbiddenRender = mountWaitlists();
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
    forbiddenRender.unmount();

    // 500 error recovers on Retry
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/waitlist/directory", () => {
        if (fail) return HttpResponse.json({ message: "Server unavailable." }, { status: 500 });
        return HttpResponse.json({
          queues: [],
          publicEnabled: false,
          items: [],
          meta: {
            page: 1,
            pageSize: 25,
            total: 0,
            from: 0,
            to: 0,
            view: "all",
            sort: "rank",
            dir: "asc",
            viewCounts: { all: 0, waitlisted: 0, offered: 0 },
          },
        });
      }),
    );
    const errRender = mountWaitlists();
    expect(await screen.findByText("Server unavailable.")).toBeInTheDocument();
    fail = false;
    await errRender.user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No permit types have a waitlist enabled.")).toBeInTheDocument();
  });
});
