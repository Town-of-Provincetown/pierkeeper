import { act, fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import PermitRecord from "../record/PermitRecord";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, server } from "../test/server";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

const APP_ID = "11111111-1111-4111-8111-111111111041";
const MOORING_ID = "55555555-5555-4555-8555-555555555084";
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
});

const baseWaitlistedView = {
  phase: "application",
  applicationId: APP_ID,
  reference: "2025-0041",
  permitTypeName: "Mooring Waitlist",
  status: "waitlisted",
  conditional: false,
  location: { kind: "none", label: "", point: "" },
  vesselName: "Blue Heron",
  vesselType: "Sailboat",
  vesselLoaFt: 23,
  holderName: "Maria Costa",
  holderEmail: "maria@example.com",
  fieldValues: {},
  charges: [],
  balanceCents: 0,
  paymentState: "unbilled",
  appliedAt: "2025-03-01T12:00:00Z",
  priceCents: 2500,
  pricingMode: "flat",
  minimumChargeCents: 0,
  estimatedFeeCents: 2500,
  billingPeriod: "seasonal",
  waitlistPosition: 6,
  waitlistSize: 41,
  waitlistedAt: "2025-03-02T14:30:00Z" as string | null,
  rejectedOffers: 0,
  offerHistory: [] as Array<{
    outcome: string;
    actorKind: string;
    actorName?: string;
    summary: string;
    at: string;
  }>,
  activity: [
    {
      kind: "status",
      at: "2025-03-02T14:30:00Z",
      actorKind: "harbormaster",
      actorName: "Dana Reyes",
      summary: "Added to the waitlist",
      detail: "Internal note: verified residency slip.",
    },
    {
      kind: "email",
      at: "2025-03-02T14:31:00Z",
      actorKind: "system",
      actorName: "",
      summary: "Waitlist position update",
      detail: "Sent to maria@example.com · Delivered",
      email: {
        id: "em-1",
        kind: "status_waitlisted",
        subject: "Waitlist position update",
        recipientEmail: "maria@example.com",
        createdAt: "2025-03-02T14:31:00Z",
        deliveredAt: "2025-03-02T14:31:05Z",
        openCount: 1,
        clickCount: 0,
        events: [{ type: "delivered", occurredAt: "2025-03-02T14:31:05Z" }],
      },
    },
  ],
};

const baseAdminDetail = {
  id: APP_ID,
  kind: "point",
  status: "waitlisted",
  reference: "2025-0041",
  note: "Keep near Town Pier if possible.",
  createdAt: "2025-03-01T12:00:00Z",
  permitTypeName: "Mooring Waitlist",
  fieldValues: {},
  point: JSON.stringify({ type: "Point", coordinates: [-70.184, 42.048] }),
  waitlistPosition: 6,
  waitlistSize: 41,
  waitlistedAt: "2025-03-02T14:30:00Z" as string | null,
  rejectedOffers: 0,
  publicWaitlistSuppressed: true,
  publicWaitlistRedactedFields: [] as string[],
  applicant: {
    userId: "u-maria",
    displayName: "Maria Costa",
    email: "maria@example.com",
    phone: "(508) 555-0142",
    accountStatus: "active",
    emailVerified: true,
    createdAt: "2025-01-01T00:00:00Z",
    profileComplete: true,
  },
  vessel: {
    id: "v-heron",
    name: "Blue Heron",
    typeName: "Sailboat",
    lengthFt: 23,
    commercial: false,
    fieldValues: {},
  },
  vesselSnapshot: { name: "Blue Heron", type: "Sailboat", loaFt: 23, draftFt: 1.8 },
  events: [],
  messages: [],
};

describe("WaitlistEntryDetails (#222)", () => {
  it("renders Admin Waitlisted details at 1440 px, Offer spot, inline Public waitlist edits, schema-pending placeholders, Unknown timestamp, and returnTo", async () => {
    setViewportWidth(1440);
    let viewState = { ...baseWaitlistedView };
    let detailState = { ...baseAdminDetail };
    const publicPuts: unknown[] = [];

    server.use(
      http.get(`*/api/v1/permits/view/${APP_ID}`, () => HttpResponse.json(viewState)),
      http.get(`*/api/v1/admin/applications/${APP_ID}`, () => HttpResponse.json(detailState)),
      http.get("*/api/v1/admin/permit-types", () =>
        HttpResponse.json([{ id: "pt-m", name: "Mooring Waitlist", fields: [] }]),
      ),
      http.get("*/api/v1/admin/profile-fields", () => HttpResponse.json({ fields: [] })),
      http.post("*/api/v1/moorings/validate", () => HttpResponse.json({ valid: true, reasons: [] })),
      http.post(`*/api/v1/admin/applications/${APP_ID}/offer`, () => {
        viewState = {
          ...viewState,
          status: "offered",
          offerHistory: [
            {
              outcome: "offered",
              actorKind: "harbormaster",
              actorName: "Dana Reyes",
              summary: "A spot was offered",
              at: "2025-04-01T10:00:00Z",
            },
          ],
        };
        detailState = { ...detailState, status: "offered" };
        return new HttpResponse(null, { status: 204 });
      }),
      http.put(`*/api/v1/admin/applications/${APP_ID}/public-waitlist`, async ({ request }) => {
        const body = (await request.json()) as { suppressed: boolean; redactedFields: string[] };
        publicPuts.push(body);
        detailState = {
          ...detailState,
          publicWaitlistSuppressed: body.suppressed,
          publicWaitlistRedactedFields: body.redactedFields,
        };
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const returnTo = encodeURIComponent("/console/waitlists?queue=pt-m&page=2");
    const first = renderWithProviders(
      <Routes>
        <Route
          path="/console/waitlists/:id"
          element={<PermitRecord mode="admin" defaultBack={{ to: "/console/waitlists", label: "Waitlists" }} />}
        />
      </Routes>,
      { route: `/console/waitlists/${APP_ID}?returnTo=${returnTo}` },
    );

    expect(await screen.findByRole("heading", { name: "Waitlist entry 2025-0041" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Waitlists/ })).toHaveAttribute(
      "href",
      "/console/waitlists?queue=pt-m&page=2",
    );
    expect(screen.getByText(/Queue #6 of 41/)).toBeInTheDocument();
    expect(screen.getAllByText("— · Schema pending")).toHaveLength(2);
    expect(screen.getByRole("heading", { name: "Entry details" })).toBeInTheDocument();
    expect(screen.getByText("0")).toBeInTheDocument();
    expect(screen.getByText("No offers made yet.")).toBeInTheDocument();

    // Toggle inline Public waitlist suppression -> Saved ✓
    await first.user.click(screen.getByRole("checkbox", { name: "Suppress row for Maria Costa" }));
    await waitFor(() => expect(publicPuts).toHaveLength(1));
    expect(publicPuts[0]).toEqual({ suppressed: false, redactedFields: [] });
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Offer spot -> moves record to offered and appends Offer history
    await first.user.click(screen.getByRole("button", { name: "Offer spot" }));
    expect(await screen.findByText("Spot offered to the applicant.")).toBeInTheDocument();
    expect(await screen.findByText("A spot was offered")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    first.unmount();

    // Historical NULL waitlistedAt shows "Unknown" (never falls back to appliedAt).
    viewState = { ...baseWaitlistedView, waitlistedAt: null };
    detailState = { ...baseAdminDetail, waitlistedAt: null };
    renderWithProviders(
      <Routes>
        <Route
          path="/console/waitlists/:id"
          element={<PermitRecord mode="admin" defaultBack={{ to: "/console/waitlists", label: "Waitlists" }} />}
        />
      </Routes>,
      { route: `/console/waitlists/${APP_ID}` },
    );
    expect(await screen.findByRole("heading", { name: "Waitlist entry 2025-0041" })).toBeInTheDocument();
    expect(screen.getAllByText("Unknown").length).toBeGreaterThanOrEqual(2);
  });

  it("renders Admin Offered entry with mooring link, declined-stay history, and email telemetry", async () => {
    setViewportWidth(1440);
    server.use(
      http.get(`*/api/v1/permits/view/${APP_ID}`, () =>
        HttpResponse.json({
          ...baseWaitlistedView,
          status: "offered",
          waitlistPosition: 2,
          rejectedOffers: 1,
          offeredMooringId: MOORING_ID,
          location: {
            kind: "mooring",
            label: "M-084",
            point: JSON.stringify({ type: "Point", coordinates: [-70.1842, 42.0484] }),
          },
          offerHistory: [
            {
              outcome: "declined_stay",
              actorKind: "applicant",
              actorName: "Maria Costa",
              summary: "Declined offer and kept place on the waitlist",
              at: "2025-03-10T11:00:00Z",
            },
            {
              outcome: "offered",
              actorKind: "system",
              summary: "A spot was offered",
              at: "2025-04-02T09:00:00Z",
            },
          ],
        }),
      ),
      http.get(`*/api/v1/admin/applications/${APP_ID}`, () =>
        HttpResponse.json({ ...baseAdminDetail, status: "offered", rejectedOffers: 1, offeredMooringId: MOORING_ID }),
      ),
      http.get("*/api/v1/admin/permit-types", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/profile-fields", () => HttpResponse.json({ fields: [] })),
      http.post("*/api/v1/moorings/validate", () => HttpResponse.json({ valid: true, reasons: [] })),
    );

    renderWithProviders(
      <Routes>
        <Route path="/console/waitlists/:id" element={<PermitRecord mode="admin" />} />
      </Routes>,
      { route: `/console/waitlists/${APP_ID}` },
    );

    expect(await screen.findByText("Offered · Mooring M-084 (#2 of 41)")).toBeInTheDocument();
    expect(screen.getByText("Kept place")).toBeInTheDocument();
    expect(screen.getByText("Declined offer and kept place on the waitlist")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "M-084" })).toHaveAttribute(
      "href",
      `/console/moorings/${MOORING_ID}`,
    );
    const historyList = screen.getByRole("list", { name: "History" });
    const openedBtn = within(historyList).getByRole("button", { name: "Opened" });
    expect(openedBtn).toBeInTheDocument();
    expect(openedBtn).toHaveAttribute("aria-expanded", "false");
  });

  it("renders distinct Customer Offered view at 390 px without admin internals or /console/moorings links", async () => {
    setViewportWidth(390);
    const declineBodies: unknown[] = [];
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({ ...defaultMe, email: "maria@example.com", role: "user" }),
      ),
      http.get(`*/api/v1/permits/view/${APP_ID}`, () =>
        HttpResponse.json({
          ...baseWaitlistedView,
          status: "offered",
          waitlistPosition: 2,
          rejectedOffers: 1,
          location: { kind: "mooring", label: "M-084", point: "" },
          offerHistory: [
            {
              outcome: "offered",
              actorKind: "system",
              summary: "A spot was offered",
              at: "2025-04-02T09:00:00Z",
            },
          ],
          activity: [
            {
              kind: "status",
              at: "2025-03-02T14:30:00Z",
              actorKind: "harbormaster",
              actorName: "",
              summary: "Added to the waitlist",
              detail: "",
            },
          ],
        }),
      ),
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([])),
      http.post(`*/api/v1/applications/${APP_ID}/decline-offer`, async ({ request }) => {
        declineBodies.push(await request.json());
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/permits/:key" element={<PermitRecord mode="personal" />} />
      </Routes>,
      { route: `/permits/${APP_ID}` },
    );

    expect(await screen.findByText("Spot offered · Mooring M-084")).toBeInTheDocument();
    const acceptBtn = screen.getByRole("button", { name: "Accept offer" });
    const stayBtn = screen.getByRole("button", { name: "Decline (stay on list)" });
    const leaveBtn = screen.getByRole("button", { name: "Decline (remove me)" });
    expect(acceptBtn.className).toContain("min-h-11");
    expect(stayBtn.className).toContain("min-h-11");
    expect(leaveBtn.className).toContain("min-h-11");

    // Offered mooring appears in plain text, NEVER as a /console/ link, and admin internals stay hidden.
    expect(screen.getAllByText("M-084").length).toBeGreaterThanOrEqual(1);
    for (const link of screen.queryAllByRole("link")) {
      expect(link.getAttribute("href") ?? "").not.toContain("/console/moorings/");
    }
    expect(screen.queryByRole("heading", { name: "Public waitlist" })).not.toBeInTheDocument();
    expect(screen.queryByText(/Internal note/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Delivered/)).not.toBeInTheDocument();

    await user.click(stayBtn);
    await waitFor(() => expect(declineBodies).toEqual([{ stay: true }]));
    expect(await screen.findByText("You kept your place on the waitlist.")).toBeInTheDocument();
  });

  it("renders isolated 403 denied view without console chrome or private entry IDs", async () => {
    server.use(
      http.get(`*/api/v1/permits/view/${APP_ID}`, () =>
        HttpResponse.json({ message: "Forbidden" }, { status: 403 }),
      ),
    );
    renderWithProviders(
      <Routes>
        <Route path="/console/waitlists/:id" element={<PermitRecord mode="admin" />} />
      </Routes>,
      { route: `/console/waitlists/${APP_ID}` },
    );
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
    expect(screen.getByText("Public waitlist listings at /waitlists omit private record identifiers.")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(APP_ID);
  });
});
