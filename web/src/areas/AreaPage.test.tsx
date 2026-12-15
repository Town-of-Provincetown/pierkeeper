import { act, fireEvent } from "@testing-library/react";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { useLocation } from "react-router";
import type { components } from "@harbor/core";
import AreaPage from "./AreaPage";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

type AreaDetail = components["schemas"]["AreaDetail"];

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

const FIELD_POLYGON: GeoJSON.Polygon = {
  type: "Polygon",
  coordinates: [[[-70.19, 42.055], [-70.18, 42.055], [-70.18, 42.065], [-70.19, 42.065], [-70.19, 42.055]]],
};

const RESTRICTED_POLYGON: GeoJSON.Polygon = {
  type: "Polygon",
  coordinates: [[[-70.19, 42.04], [-70.18, 42.04], [-70.18, 42.05], [-70.19, 42.05], [-70.19, 42.04]]],
};

function makeFieldDetail(overrides?: Partial<AreaDetail>): AreaDetail {
  return {
    area: {
      id: "mf-inner",
      kind: "mooring_field",
      name: "Inner Harbor Mooring Field",
      harborName: "Main Harbor",
      archived: false,
      removedAt: null,
      createdAt: "2026-01-10T12:00:00Z",
      hasGeometry: true,
      geometry: FIELD_POLYGON as unknown as Record<string, unknown>,
      bbox: [-70.19, 42.055, -70.18, 42.065],
      centroidLng: -70.185,
      centroidLat: 42.06,
      areaSqM: 120000,
      minDepthM: 1.28,
      maxDepthM: 4.51,
      waitlistOpen: true,
      waitingCount: 2,
      mooringCounts: {
        total: 4,
        assigned: 1,
        available: 1,
        appliedFor: 1,
        expired: 1,
        inactive: 0,
        other: 0,
      },
    },
    moorings: [
      {
        id: "m-114",
        label: "M-114",
        status: "assigned",
        physicalState: "set_in_service",
        holderUserId: "u-maria",
        holderName: "Maria Costa",
        holderEmail: "maria@example.com",
        permitId: "p-114",
        permitNumber: "P-2026-114",
        vesselId: "v-heron",
        vesselName: "Blue Heron",
        vesselLengthFt: 23,
        surveyDepthM: 3.1,
        measuredDepthM: 3.2,
        ratedCapacityFt: 28,
        isOffPosition: false,
      },
      {
        id: "m-115",
        label: "M-115",
        status: "available",
        physicalState: "set_in_service",
        holderUserId: null,
        holderName: null,
        holderEmail: null,
        permitId: null,
        permitNumber: null,
        vesselId: null,
        vesselName: null,
        vesselLengthFt: null,
        surveyDepthM: 2.5,
        measuredDepthM: null,
        ratedCapacityFt: 24,
        isOffPosition: false,
      },
      {
        id: "m-116",
        label: "M-116",
        status: "applied_for",
        physicalState: "planned",
        holderUserId: null,
        holderName: null,
        holderEmail: null,
        permitId: null,
        permitNumber: null,
        vesselId: null,
        vesselName: null,
        vesselLengthFt: null,
        surveyDepthM: 2.2,
        measuredDepthM: null,
        ratedCapacityFt: 22,
        isOffPosition: false,
      },
      {
        id: "m-121",
        label: "M-121",
        status: "expired",
        physicalState: "damaged",
        holderUserId: null,
        holderName: null,
        holderEmail: null,
        permitId: null,
        permitNumber: null,
        vesselId: null,
        vesselName: null,
        vesselLengthFt: null,
        surveyDepthM: 1.9,
        measuredDepthM: null,
        ratedCapacityFt: 20,
        isOffPosition: true,
      },
    ],
    waitlist: [
      {
        applicationId: "app-w1",
        applicationNumber: 42,
        reference: "2026-0042",
        status: "offered",
        position: 1,
        queueSize: 2,
        permitTypeId: "pt-mooring",
        permitTypeName: "Seasonal mooring",
        applicantUserId: "u-silva",
        applicantName: "Robert Silva",
        applicantEmail: "robert@example.com",
        vesselId: "v-mist",
        vesselName: "Sea Mist",
        vesselLengthFt: 26,
        waitlistedAt: "2026-02-01T10:00:00Z",
        createdAt: "2026-02-01T10:00:00Z",
      },
      {
        applicationId: "app-w2",
        applicationNumber: 43,
        reference: "2026-0043",
        status: "waitlisted",
        position: 2,
        queueSize: 2,
        permitTypeId: "pt-mooring",
        permitTypeName: "Seasonal mooring",
        applicantUserId: "u-ana",
        applicantName: "Ana Lopes",
        applicantEmail: "ana@example.com",
        vesselId: null,
        vesselName: null,
        vesselLengthFt: null,
        waitlistedAt: "2026-02-02T10:00:00Z",
        createdAt: "2026-02-02T10:00:00Z",
      },
    ],
    activity: [
      {
        id: 501,
        occurredAt: "2026-10-15T14:00:00Z",
        recordedAt: "2026-10-15T14:00:00Z",
        kind: "setup.harbor",
        category: "setup",
        prominence: "major",
        actorKind: "staff",
        actorUserId: "u-dana",
        actorName: "Dana Reyes",
        subjectUserId: null,
        subjectName: "",
        vesselId: null,
        vesselName: "",
        mooringId: "m-114",
        applicationId: null,
        permitId: null,
        invoiceId: null,
        summary: "inspected mooring M-114 inside Inner Harbor Mooring Field",
        link: "/admin/moorings/m-114",
        detail: { mooringLabel: "M-114", fieldId: "mf-inner", fieldName: "Inner Harbor Mooring Field" },
      },
      {
        id: 502,
        occurredAt: "2026-10-14T11:30:00Z",
        recordedAt: "2026-10-14T11:30:00Z",
        kind: "permit.issued",
        category: "permits",
        prominence: "major",
        actorKind: "staff",
        actorUserId: "u-dana",
        actorName: "Dana Reyes",
        subjectUserId: "u-maria",
        subjectName: "Maria Costa",
        vesselId: "v-heron",
        vesselName: "Blue Heron",
        mooringId: "m-114",
        applicationId: null,
        permitId: "p-114",
        invoiceId: null,
        summary: "issued permit P-2026-114",
        link: "/admin/permits/P-2026-114",
        detail: { permitNumber: "P-2026-114", mooringLabel: "M-114" },
      },
    ],
    ...overrides,
  };
}

function makeRestrictedDetail(): AreaDetail {
  return {
    area: {
      id: "ra-approach",
      kind: "restricted_area",
      name: "MacMillan Pier Approach",
      harborName: "Main Harbor",
      archived: false,
      removedAt: null,
      createdAt: "2026-01-12T12:00:00Z",
      hasGeometry: true,
      geometry: RESTRICTED_POLYGON as unknown as Record<string, unknown>,
      bbox: [-70.19, 42.04, -70.18, 42.05],
      centroidLng: -70.185,
      centroidLat: 42.045,
      areaSqM: 64000,
      minDepthM: 2.0,
      maxDepthM: 5.5,
      waitlistOpen: null,
      waitingCount: null,
      mooringCounts: undefined,
    },
    moorings: [],
    waitlist: [],
    activity: [
      {
        id: 601,
        occurredAt: "2026-10-10T09:00:00Z",
        recordedAt: "2026-10-10T09:00:00Z",
        kind: "setup.harbor",
        category: "setup",
        prominence: "major",
        actorKind: "staff",
        actorUserId: "u-dana",
        actorName: "Dana Reyes",
        subjectUserId: null,
        subjectName: "",
        vesselId: null,
        vesselName: "",
        mooringId: null,
        applicationId: null,
        permitId: null,
        invoiceId: null,
        summary: "added the restricted area MacMillan Pier Approach",
        link: "/admin/harbor",
        detail: { areaId: "ra-approach", areaName: "MacMillan Pier Approach" },
      },
    ],
  };
}

describe("AreaPage (#223)", () => {
  beforeEach(() => {
    setViewportWidth(1440);
    mapMock.reset();
    server.use(
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          settings: {
            defaultZoom: 14,
            defaultReservedRadiusM: 15,
            ownershipVisibility: "occupancy_only",
            depthUnit: "ft",
          },
          restrictedAreas: { type: "FeatureCollection", features: [] },
          moorings: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
        }),
      ),
    );
  });

  afterEach(() => {
    setViewportWidth(ORIGINAL_INNER_WIDTH);
  });

  it("renders mooring field details at 1440 px with HarborMap, counts, schema-pending placeholders, filters, and SubjectPills", async () => {
    const fixture = makeFieldDetail();
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-inner/detail", () =>
        HttpResponse.json(fixture),
      ),
    );

    const { user } = renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: `/console/areas/mooring_field/mf-inner?returnTo=${encodeURIComponent("/console/areas?view=mooring_fields")}`,
    });

    const heading = await screen.findByRole("heading", { name: "Inner Harbor Mooring Field" });
    expect(heading).toBeInTheDocument();
    expect(document.title).toContain("Inner Harbor Mooring Field");
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Return-to back link preserves filtered /console/areas path.
    expect(screen.getByRole("link", { name: /Fields & areas/i })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/areas?view=mooring_fields"),
    );

    // FactsBox counts, depth, waitlist, HarborMap preview, and Schema pending placeholders.
    const overview = screen.getByLabelText("Area overview");
    expect(within(overview).getByText("4 moorings (1 assigned · 1 available)")).toBeInTheDocument();
    expect(within(overview).getByText("2 waiting (Open)")).toBeInTheDocument();
    expect(within(overview).getByText("4.2 ft – 14.8 ft MLLW")).toBeInTheDocument();
    expect(within(overview).getByRole("link", { name: "Open chart →" })).toHaveAttribute(
      "href",
      expect.stringContaining("/"),
    );
    expect(mapMock.maps.length).toBeGreaterThanOrEqual(1);

    expect(screen.getAllByText("— · Schema pending")).toHaveLength(2);

    // Field waitlist card links to waitlist entry and user profile.
    const waitlistCard = screen.getByRole("region", { name: "Field waitlist" });
    expect(within(waitlistCard).getByRole("link", { name: "#1 of 2" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/waitlists/app-w1"),
    );
    expect(within(waitlistCard).getByRole("link", { name: "Robert Silva" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/users/u-silva"),
    );

    // Group messaging opens bulk message composer (no inline MessageComposer).
    expect(
      screen.getByRole("link", { name: "Message holders in this area" }),
    ).toHaveAttribute("href", expect.stringContaining("/console/messages/new"));

    // Moorings card shows Admin mooring/holder links and status filter works cleanly.
    const mooringsCard = screen.getByRole("region", { name: "Moorings in this field" });
    expect(within(mooringsCard).getByRole("link", { name: "M-114" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/moorings/m-114"),
    );
    expect(within(mooringsCard).getByRole("link", { name: "Maria Costa" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/users/u-maria"),
    );
    expect(within(mooringsCard).getByText("Off position")).toBeInTheDocument();

    const filterGroup = within(mooringsCard).getByRole("group", { name: "Filter moorings in field" });
    await user.click(within(filterGroup).getByRole("button", { name: "Available (1)" }));
    expect(within(mooringsCard).getByRole("link", { name: "M-115" })).toBeInTheDocument();
    expect(within(mooringsCard).queryByRole("link", { name: "M-114" })).not.toBeInTheDocument();

    // Scoped Logbook shows mooring and permit pills without duplicating the self area pill.
    const logbook = screen.getByRole("region", { name: "Logbook" });
    expect(within(logbook).getByText(/inspected mooring M-114/i)).toBeInTheDocument();
    const mooringPills = within(logbook).getAllByRole("link", { name: /Mooring.*M-114/ });
    expect(mooringPills).toHaveLength(2);
    expect(mooringPills[0]).toHaveAttribute(
      "href",
      expect.stringContaining("/console/moorings/m-114"),
    );
    expect(
      within(logbook).queryByRole("link", { name: /Area.*Inner Harbor Mooring Field/ }),
    ).not.toBeInTheDocument();
  });

  it("renders phone layout cleanly at 390 px with FactsBox and all controls", async () => {
    setViewportWidth(390);
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-inner/detail", () =>
        HttpResponse.json(makeFieldDetail()),
      ),
    );

    renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/mooring_field/mf-inner",
    });

    await screen.findByRole("heading", { name: "Inner Harbor Mooring Field" });
    const msgBtn = screen.getByRole("link", { name: "Message holders in this area" });
    expect(msgBtn.className).toContain("min-h-11");
    expect(screen.getByRole("region", { name: "Field waitlist" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Moorings in this field" })).toBeInTheDocument();
  });

  it("renders restricted area scenario with — counts, info banner, and Schema pending rows", async () => {
    server.use(
      http.get("*/api/v1/admin/areas/restricted_area/ra-approach/detail", () =>
        HttpResponse.json(makeRestrictedDetail()),
      ),
    );

    renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/restricted_area/ra-approach",
    });

    await screen.findByRole("heading", { name: "MacMillan Pier Approach" });
    expect(screen.getByText("Mooring placement blocked")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Placement restriction" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Field waitlist" })).not.toBeInTheDocument();
    expect(screen.getAllByText("— · Schema pending")).toHaveLength(2);
  });

  it("renders missing geometry state with action banner and preserves waitlist", async () => {
    const missingGeom = makeFieldDetail({
      area: {
        ...makeFieldDetail().area,
        hasGeometry: false,
        geometry: null,
        bbox: null,
        centroidLng: null,
        centroidLat: null,
        areaSqM: null,
        minDepthM: null,
        maxDepthM: null,
        mooringCounts: undefined,
        waitingCount: 2,
      },
      moorings: [],
    });
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-inner/detail", () =>
        HttpResponse.json(missingGeom),
      ),
    );

    renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/mooring_field/mf-inner",
    });

    await screen.findByRole("heading", { name: "Inner Harbor Mooring Field" });
    expect(screen.getAllByText("No map geometry").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByRole("region", { name: "Field waitlist" })).toBeInTheDocument();
    expect(
      screen.getByText("Draw this field's boundary in Harbor settings to see covered moorings."),
    ).toBeInTheDocument();
  });

  it("renders archived banner with restore link to Harbor settings", async () => {
    const archived = makeFieldDetail({
      area: {
        ...makeFieldDetail().area,
        archived: true,
        removedAt: "2026-11-02T12:00:00Z",
      },
    });
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-inner/detail", () =>
        HttpResponse.json(archived),
      ),
    );

    renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/mooring_field/mf-inner",
    });

    await screen.findByRole("heading", { name: "Inner Harbor Mooring Field" });
    expect(screen.getByText(/Archived on Nov 2, 2026/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Restore area" })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/harbor"),
    );
  });

  it("renders isolated 403 guard without Console chrome or /console/areas links, plus 404 and Retry", async () => {
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-denied/detail", () =>
        new HttpResponse(null, { status: 403 }),
      ),
      http.get("*/api/v1/admin/areas/mooring_field/mf-missing/detail", () =>
        new HttpResponse(null, { status: 404 }),
      ),
    );

    renderWithProviders(
      <>
        <AreaPage />
        <LocationProbe />
      </>,
      {
        path: "/console/areas/:kind/:id",
        route: "/console/areas/mooring_field/mf-denied",
      },
    );

    const denied = await screen.findByRole("region", { name: "Access denied" });
    expect(within(denied).getByText("403 · Access denied")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /Fields & areas/i })).not.toBeInTheDocument();
    expect(within(denied).getByRole("link", { name: "Open public chart" })).toHaveAttribute(
      "href",
      expect.stringMatching(/\/$/),
    );

    // 404 state
    renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/mooring_field/mf-missing",
    });
    expect(await screen.findByText("Area not found")).toBeInTheDocument();

    // 500 -> Retry recovery
    let attempt = 0;
    server.use(
      http.get("*/api/v1/admin/areas/mooring_field/mf-flaky/detail", () => {
        attempt++;
        if (attempt === 1) {
          return HttpResponse.json({ message: "db error" }, { status: 500 });
        }
        return HttpResponse.json(makeFieldDetail());
      }),
    );

    const { user } = renderWithProviders(<AreaPage />, {
      path: "/console/areas/:kind/:id",
      route: "/console/areas/mooring_field/mf-flaky",
    });

    const retryBtn = await screen.findByRole("button", { name: "Retry" });
    await user.click(retryBtn);
    expect(
      await screen.findByRole("heading", { name: "Inner Harbor Mooring Field" }),
    ).toBeInTheDocument();
  });
});
