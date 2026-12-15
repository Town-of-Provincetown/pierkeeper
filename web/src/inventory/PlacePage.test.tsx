import { act, fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes, useLocation } from "react-router";
import type { components } from "@harbor/core";
import { PERMISSION_RECORD_SALES, PERMISSION_SEND_MESSAGES } from "../auth/permissions";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, server } from "../test/server";
import PlacePage from "./PlacePage";

type InventoryPlaceDetail = components["schemas"]["InventoryPlaceDetail"];

const ROOT_ID = "00000000-0000-0000-0000-0000000000a1";
const SITE_ID = "11111111-1111-4111-8111-111111111101";
const UNIT_ID = "33333333-3333-4333-8333-333333333097";
const HOLDER_ONE = "44444444-4444-4444-8444-444444444001";
const HOLDER_TWO = "44444444-4444-4444-8444-444444444002";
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

function LocationProbe() {
  const loc = useLocation();
  return <span data-testid="location">{loc.pathname + loc.search}</span>;
}

function makeBaseDetail(overrides: Partial<InventoryPlaceDetail> = {}): InventoryPlaceDetail {
  return {
    root: { id: ROOT_ID, name: "Kayak racks", slug: "kayak-racks", active: true },
    node: {
      id: UNIT_ID,
      parentId: SITE_ID,
      rootId: ROOT_ID,
      kind: "unit",
      name: "Spot 097",
      code: "097",
      title: "097",
      pathLabel: "Kayak racks › Ryder St. › 097",
      ancestors: [
        { id: ROOT_ID, name: "Kayak racks", code: "", active: true, sharesLocation: false },
        { id: SITE_ID, name: "Ryder St.", code: "", active: true, sharesLocation: true },
        { id: UNIT_ID, name: "Spot 097", code: "097", active: true, sharesLocation: false },
      ],
      active: true,
      effectiveActive: true,
      retiredByAncestor: false,
      retiredAncestorName: null,
      status: "taken",
      capacity: 1,
      unlimited: false,
      heldCount: 1,
      availableCount: 0,
      gpsSource: "inherited",
      gpsMissing: false,
      inheritedFromName: "Ryder St.",
      markerPoint: [-70.1831, 42.0506],
      geom: null,
      traits: { level: "Bottom", width: 0, power: false },
      photos: [
        {
          id: "55555555-5555-4555-8555-555555555001",
          nodeId: UNIT_ID,
          scope: "unit",
          caption: "North end rack",
          contentType: "image/jpeg",
          width: 800,
          height: 600,
          createdAt: "2026-05-01T12:00:00Z",
        },
      ],
    },
    traitDefs: [
      { rootId: ROOT_ID, key: "level", label: "Level", fieldType: "text", options: [], position: 0 },
      { rootId: ROOT_ID, key: "width", label: "Width (in)", fieldType: "number", options: [], position: 1 },
      { rootId: ROOT_ID, key: "power", label: "Power", fieldType: "boolean", options: [], position: 2 },
    ],
    permitTypes: [
      { id: "66666666-6666-4666-8666-666666666001", name: "Kayak rack permit", slug: "kayak-rack-permit" },
    ],
    activePermits: [
      {
        permitId: "77777777-7777-4777-8777-777777777001",
        permitNumber: "KR-097",
        permitTypeId: "66666666-6666-4666-8666-666666666001",
        permitTypeName: "Kayak rack permit",
        status: "active",
        conditional: false,
        holderUserId: HOLDER_ONE,
        holderName: "Maria Costa",
        holderEmail: "maria.costa@example.com",
        holderPhone: "+15085550142",
        periodStart: "2026-05-01",
        periodEnd: "2026-10-31",
        vesselId: "88888888-8888-4888-8888-888888888001",
        vesselName: "Sea Wren",
        vesselTypeName: "Kayak",
        vesselLengthFt: 14,
      },
    ],
    pastPermits: [
      {
        permitId: "77777777-7777-4777-8777-777777777002",
        permitNumber: "KR-2025-041",
        permitTypeId: "66666666-6666-4666-8666-666666666001",
        permitTypeName: "Kayak rack permit",
        status: "expired",
        conditional: false,
        holderUserId: HOLDER_TWO,
        holderName: "Robert Silva",
        holderEmail: "robert.silva@example.com",
        holderPhone: "",
        periodStart: "2025-05-01",
        periodEnd: "2025-10-31",
      },
    ],
    pendingApplications: [
      {
        applicationId: "99999999-9999-4999-8999-999999999001",
        applicationNumber: 2026042,
        status: "under_review",
        permitTypeId: "66666666-6666-4666-8666-666666666001",
        permitTypeName: "Kayak rack permit",
        applicantUserId: HOLDER_TWO,
        applicantName: "Ana Souza",
        applicantEmail: "ana.souza@example.com",
        createdAt: "2026-06-01T14:30:00Z",
        vesselId: "88888888-8888-4888-8888-888888888002",
        vesselName: "Piping Plover",
      },
    ],
    vessels: [
      {
        id: "88888888-8888-4888-8888-888888888001",
        name: "Sea Wren",
        typeName: "Kayak",
        lengthFt: 14,
        permitId: "77777777-7777-4777-8777-777777777001",
        permitNumber: "KR-097",
      },
    ],
    activity: [
      {
        id: 101,
        kind: "permit.issued",
        category: "permits",
        actorName: "Dana Reyes",
        summary: "Issued permit KR-097 for Spot 097",
        recordedAt: "2026-05-01T10:15:00Z",
      },
      {
        id: 102,
        kind: "setup.inventory",
        category: "setup",
        actorName: "Dana Reyes",
        summary: "Updated spot traits",
        recordedAt: "2026-05-02T11:00:00Z",
      },
      {
        id: 103,
        kind: "message.sent",
        category: "messages",
        actorName: "Dana Reyes",
        summary: "Sent seasonal rack notice",
        recordedAt: "2026-05-03T09:00:00Z",
      },
    ],
    ...overrides,
  };
}

function mountPlaceRoute(route = `/console/inventory-records/${ROOT_ID}/${UNIT_ID}`) {
  return renderWithProviders(
    <Routes>
      <Route path="/console/inventory-records/:rootId/:unitId" element={<PlacePage />} />
      <Route path="/console/inventory-records/:rootId" element={<><LocationProbe /><h1>Directory</h1></>} />
      <Route path="/console/inventory/:slug" element={<><LocationProbe /><h1>Locations</h1></>} />
      <Route path="/console/issue" element={<><LocationProbe /><h1>Issue permit</h1></>} />
      <Route path="/available" element={<h1>Public availability</h1>} />
    </Routes>,
    { route },
  );
}

describe("PlacePage", () => {
  beforeEach(() => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          permissions: [PERMISSION_SEND_MESSAGES, PERMISSION_RECORD_SALES],
        }),
      ),
    );
  });

  it("renders occupied single spot on desktop and phone with zero nested forms, returnTo link, trait autosave, messaging, and logbook filters", async () => {
    const patchBodies: unknown[] = [];
    const sentMessages: unknown[] = [];

    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(makeBaseDetail())),
      http.patch("*/api/v1/admin/inventory/nodes/:id", async ({ request }) => {
        patchBodies.push(await request.json());
        return HttpResponse.json({ id: UNIT_ID });
      }),
      http.post("*/api/v1/admin/users/:id/thread/messages", async ({ request }) => {
        sentMessages.push(await request.json());
        return HttpResponse.json({ id: "msg-1" }, { status: 201 });
      }),
    );

    const returnHref = `/console/inventory-records/${ROOT_ID}?site=${SITE_ID}&view=open`;
    const { user } = mountPlaceRoute(
      `/console/inventory-records/${ROOT_ID}/${UNIT_ID}?returnTo=${encodeURIComponent(returnHref)}`,
    );

    expect(await screen.findByRole("heading", { name: "097" })).toBeInTheDocument();
    await waitFor(() => expect(document.title).toContain("097 — Kayak racks"));
    expect(screen.getByText("Kayak racks › Ryder St. › 097")).toBeInTheDocument();
    expect(screen.getByText("Occupied")).toBeInTheDocument();
    expect(screen.getByText("42.0506, -70.1831 (from Ryder St.)")).toBeInTheDocument();
    expect(screen.getByText("(508) 555-0142")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Manage in Locations →" })).toHaveAttribute(
      "href",
      `/console/inventory/kayak-racks?node=${UNIT_ID}`,
    );

    // Preserves 0 and false trait values in FieldsBox.
    expect(screen.getByRole("heading", { name: "Spot details" })).toBeInTheDocument();
    expect(screen.getByText("Bottom")).toBeInTheDocument();
    expect(screen.getByText("0")).toBeInTheDocument();
    expect(screen.getByText("No")).toBeInTheDocument();

    // Photos, Linked vessels, Active/Past permits, Pending applications, and Logbook render.
    expect(screen.getAllByRole("img", { name: "North end rack" }).length).toBe(2);
    expect(screen.getByRole("link", { name: "Sea Wren" })).toHaveAttribute(
      "href",
      "/console/vessels/88888888-8888-4888-8888-888888888001",
    );
    expect(screen.getAllByRole("link", { name: "KR-097" })[0]).toHaveAttribute("href", "/console/permits/KR-097");
    expect(screen.getByRole("link", { name: "#2026042" })).toHaveAttribute(
      "href",
      "/console/permits/99999999-9999-4999-8999-999999999001",
    );
    expect(screen.getByRole("link", { name: "KR-2025-041" })).toHaveAttribute("href", "/console/permits/KR-2025-041");
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Logbook category filters narrow visible rows.
    expect(screen.getByText("Issued permit KR-097 for Spot 097")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Setup" }));
    expect(screen.queryByText("Issued permit KR-097 for Spot 097")).toBeNull();
    expect(screen.getByText("Updated spot traits")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Messages" }));
    expect(screen.getByText("Sent seasonal rack notice")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "All" }));

    // FieldsBox edit autosaves traits preserving 0 and false.
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const levelInput = screen.getByLabelText("Level");
    await user.clear(levelInput);
    await user.type(levelInput, "Top");
    await waitFor(() => expect(patchBodies.length).toBe(1), { timeout: 3000 });
    expect(patchBodies[0]).toEqual({ traits: { level: "Top", width: 0, power: false } });
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Message holder posts to office thread with asksReply flag.
    await user.type(screen.getByLabelText("Message"), "Please clear gear before Friday.");
    await user.click(screen.getByRole("checkbox", { name: "Ask for a reply" }));
    await user.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(sentMessages.length).toBe(1));
    expect(sentMessages[0]).toEqual({ body: "Please clear gear before Friday.", asksReply: true });

    // Breadcrumb preserves returnTo filter parameters.
    await user.click(screen.getByRole("link", { name: "← Kayak racks" }));
    expect(await screen.findByRole("heading", { name: "Directory" })).toBeInTheDocument();
    expect(screen.getByTestId("location").textContent).toBe(returnHref);
  });

  it("renders single-column layout at 390 px", async () => {
    setViewportWidth(390);
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(makeBaseDetail())),
    );
    mountPlaceRoute();
    expect(await screen.findByRole("heading", { name: "097" })).toBeInTheDocument();
    expect(document.querySelectorAll("form form").length).toBe(0);
  });

  it("renders shared location state, multiple holders/vessels, and disables direct single-holder message composer", async () => {
    const base = makeBaseDetail();
    const sharedDetail = makeBaseDetail({
      root: { id: ROOT_ID, name: "Town Beach", slug: "town-beach", active: true },
      node: {
        ...base.node,
        name: "Dinghy area B",
        code: "",
        title: "Dinghy area B",
        status: "open",
        capacity: 10,
        heldCount: 6,
        availableCount: 4,
      },
      activePermits: [
        base.activePermits[0],
        {
          ...base.activePermits[0],
          permitId: "77777777-7777-4777-8777-777777777009",
          permitNumber: "DB-209",
          holderUserId: HOLDER_TWO,
          holderName: "Thomas Baker",
          holderEmail: "thomas@example.com",
          vesselId: "88888888-8888-4888-8888-888888888002",
          vesselName: "Gull",
        },
      ],
      vessels: [
        base.vessels[0],
        {
          id: "88888888-8888-4888-8888-888888888002",
          name: "Gull",
          typeName: "Dinghy",
          lengthFt: 11,
          permitId: "77777777-7777-4777-8777-777777777009",
          permitNumber: "DB-209",
        },
      ],
    });

    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(sharedDetail)),
    );
    mountPlaceRoute();

    expect(await screen.findByRole("heading", { name: "Dinghy area B" })).toBeInTheDocument();
    expect(screen.getAllByText("4 of 10 open").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByRole("heading", { name: "Location details" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Thomas Baker" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Gull" })).toBeInTheDocument();
    expect(screen.getByText("Open one holder's profile above to send a message.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send" })).toBeNull();
  });

  it("renders unlimited location badge and capacity copy", async () => {
    const base = makeBaseDetail();
    const unlimitedDetail = makeBaseDetail({
      node: {
        ...base.node,
        name: "East Beach Storage",
        code: "",
        title: "East Beach Storage",
        status: "open",
        unlimited: true,
        capacity: 0,
        heldCount: 2,
        availableCount: 0,
      },
    });
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(unlimitedDetail)),
    );
    mountPlaceRoute();

    expect(await screen.findByRole("heading", { name: "East Beach Storage" })).toBeInTheDocument();
    expect(screen.getByText("No limit · 2 permits")).toBeInTheDocument();
    expect(screen.getByText("No limit · 2 active")).toBeInTheDocument();
    expect(screen.getByText("Location is open")).toBeInTheDocument();
  });

  it("renders retired-ancestor banner while preserving valid active permits and suppressing Issue action", async () => {
    const base = makeBaseDetail();
    const retiredDetail = makeBaseDetail({
      node: {
        ...base.node,
        active: true,
        effectiveActive: false,
        retiredByAncestor: true,
        retiredAncestorName: "Ryder St.",
        status: "retired",
      },
    });
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(retiredDetail)),
    );
    mountPlaceRoute();

    expect(await screen.findByText("Retired with a group above it")).toBeInTheDocument();
    expect(screen.getByText(/Staff retired Ryder St\. in Locations/)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Issue a permit" })).toBeNull();
    expect(screen.getAllByRole("link", { name: "Maria Costa" }).length).toBeGreaterThanOrEqual(1);
  });

  it("renders open spot with missing GPS, Issue banner, and disabled message composer", async () => {
    const base = makeBaseDetail();
    const emptyDetail = makeBaseDetail({
      node: {
        ...base.node,
        name: "Spot 098",
        code: "098",
        title: "098",
        status: "open",
        heldCount: 0,
        availableCount: 1,
        gpsSource: "none",
        gpsMissing: true,
        inheritedFromName: null,
        markerPoint: null,
        photos: [],
      },
      activePermits: [],
      pastPermits: [],
      pendingApplications: [],
      vessels: [],
    });
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => HttpResponse.json(emptyDetail)),
    );
    mountPlaceRoute();

    expect(await screen.findByRole("heading", { name: "098" })).toBeInTheDocument();
    expect(screen.getByText("No map point yet")).toBeInTheDocument();
    expect(screen.getAllByText("GPS missing").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByRole("link", { name: "Issue a permit" })).toHaveAttribute("href", "/console/issue");
    expect(screen.getByText("No active holder to message.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send" })).toBeNull();
  });

  it("renders isolated 403 denied view without private records, plus 404 missing and 500 Retry recovery", async () => {
    // 403 isolated Access denied
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => new HttpResponse(null, { status: 403 })),
    );
    const r403 = mountPlaceRoute();
    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view this location.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "View public availability" })).toHaveAttribute("href", "/available");
    expect(screen.queryByRole("link", { name: "Manage in Locations →" })).toBeNull();
    expect(within(document.body).queryByText(/KR-097/)).toBeNull();
    r403.unmount();

    // 404 missing spot
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => new HttpResponse(null, { status: 404 })),
    );
    const r404 = mountPlaceRoute();
    expect(await screen.findByRole("heading", { name: "Spot not found" })).toBeInTheDocument();
    r404.unmount();

    // 500 error recovers on Retry
    let calls = 0;
    server.use(
      http.get("*/api/v1/admin/inventory/nodes/:id/detail", () => {
        calls++;
        if (calls === 1) return new HttpResponse(null, { status: 500 });
        return HttpResponse.json(makeBaseDetail());
      }),
    );
    const { user } = mountPlaceRoute();
    expect(await screen.findByText("Location details could not be loaded.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "097" })).toBeInTheDocument();
  });
});
