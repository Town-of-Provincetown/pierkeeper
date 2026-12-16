import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { render, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import MooringPage from "./MooringPage";
import App from "../App";
import { ADMIN_GROUPS, isActive } from "../nav/navLinks";
import { FlashProvider } from "../flash/FlashProvider";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { defaultMe, loggedOutMeHandler, server } from "../test/server";
import { currentBasePath } from "../tenant/context";
import { resetTownCache } from "../tenant/townCache";

const sampleFieldDefinitions = [
  {
    id: "def-1",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "bottom_type",
    label: "Bottom type",
    fieldType: "select" as const,
    required: false,
    options: ["Mud", "Sand", "Rock"],
    sortOrder: 1,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-2",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "chain_size_in",
    label: "Chain size (in)",
    fieldType: "number" as const,
    required: false,
    options: [],
    sortOrder: 2,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-3",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "winter_stick",
    label: "Winter stick",
    fieldType: "boolean" as const,
    required: false,
    options: [],
    sortOrder: 3,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-4",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "inspected_on",
    label: "Inspected on",
    fieldType: "date" as const,
    required: false,
    options: [],
    sortOrder: 4,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-5",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "anchor_tag",
    label: "Anchor tag",
    fieldType: "text" as const,
    required: false,
    options: [],
    sortOrder: 5,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-6",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "inspection_notes",
    label: "Inspection notes",
    fieldType: "textarea" as const,
    required: false,
    options: [],
    sortOrder: 6,
    archived: false,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
  {
    id: "def-archived",
    tenantId: "00000000-0000-0000-0000-000000000099",
    key: "retired_flag",
    label: "Retired flag",
    fieldType: "text" as const,
    required: false,
    options: [],
    sortOrder: 7,
    archived: true,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  },
];

const sampleMooring = {
  id: "11111111-1111-1111-1111-111111111111",
  geom: { type: "Point", coordinates: [-70.18456, 42.05123] },
  reservedRadiusM: 15,
  status: "assigned",
  physicalState: "set_in_service",
  ownerUserId: "22222222-2222-2222-2222-222222222222",
  label: "M-114",
  useClass: "Commercial",
  season: "Apr 15 – Nov 15",
  ratedCapacityFt: 36,
  transientUse: false,
  fieldValues: { bottom_type: "Mud", chain_size_in: 0.75, inspected: true },
  removedAt: null,
};

describe("MooringPage", () => {
  beforeEach(() => {
    server.use(http.get("*/api/v1/map", () => new HttpResponse(null, { status: 404 })));
  });

  it("renders loading state first and then ready Mooring fields in Tideline DetailsLayout", async () => {
    let resolveMooring!: (res: HttpResponse<typeof sampleMooring>) => void;
    const mooringResponse = new Promise<HttpResponse<typeof sampleMooring>>((resolve) => {
      resolveMooring = resolve;
    });
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () => mooringResponse),
      http.get("*/api/v1/map", () =>
        HttpResponse.json({
          settings: {
            defaultZoom: 13,
            defaultReservedRadiusM: 15,
            ownershipVisibility: "occupancy_only",
            depthUnit: "m",
          },
          restrictedAreas: { type: "FeatureCollection", features: [] },
          moorings: { type: "FeatureCollection", features: [] },
          mooringFields: { type: "FeatureCollection", features: [] },
        }),
      ),
    );

    const { container } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const loadingStatus = await screen.findByText("Loading mooring details…");
    expect(loadingStatus.closest('[role="status"]')).toBeInTheDocument();
    const crumb = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(crumb).getByRole("link", { name: "Moorings" })).toHaveAttribute("href", "/console/moorings");

    resolveMooring(HttpResponse.json(sampleMooring));

    const banner = await screen.findByRole("banner", { name: "Mooring overview" });
    expect(screen.getByRole("main")).toHaveClass("tideline-surface", "tideline-type");
    await waitFor(() => expect(document.title).toContain("Mooring"));

    // FactsBox label in .tideline-mono, coordinates & radius in .tideline-tabular, status with StateGlyph
    const labelValue = within(banner).getAllByText("M-114").find((el) => el.tagName === "DD");
    expect(labelValue).toHaveClass("tideline-mono");
    const coordsValue = within(banner).getByText("42.05123, -70.18456");
    expect(coordsValue).toHaveClass("tideline-tabular");
    const radiusValue = within(banner).getByText("15.0 m");
    expect(radiusValue).toHaveClass("tideline-tabular");

    expect(banner.querySelector('svg[data-state="held"][data-shape="dot"]')).toBeInTheDocument();
    expect(within(banner).getByText("Assigned")).toBeVisible();
    expect(within(banner).getByText("Physical: Set in service")).toBeVisible();
    expect(screen.queryByRole("note", { name: "Mooring availability" })).not.toBeInTheDocument();
    expect(within(banner).getByRole("link", { name: "View person record" })).toHaveAttribute(
      "href",
      `/console/users/${sampleMooring.ownerUserId}`,
    );

    // Primary Open map action uses Chart magenta and links to /?lng=...&lat=...
    const openMap = screen.getByRole("link", { name: "Open map" });
    expect(openMap).toHaveClass("bg-tideline-magenta", "min-h-11", "text-white");
    expect(openMap).toHaveAttribute("href", "/?lng=-70.18456&lat=42.05123");

    // Two-column responsive layout (stacks at 390 px, 1/3 + 2/3 at 1440 px)
    const grid = container.querySelector('[data-details-grid="two-column"]');
    expect(grid).toHaveClass("grid-cols-1", "lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]");

    // Existing Mooring fields and inline physicalState selector in DetailsCard
    const detailsRegion = screen.getByRole("region", { name: "Mooring details" });
    expect(within(detailsRegion).getByLabelText("Physical state")).toHaveValue("set_in_service");
    expect(within(detailsRegion).getByText("Set in service")).toBeInTheDocument();
    expect(within(detailsRegion).getByText("36 ft")).toHaveClass("tideline-tabular");
    expect(within(detailsRegion).getByText("Commercial")).toBeInTheDocument();
    expect(within(detailsRegion).getByText("Apr 15 – Nov 15")).toBeInTheDocument();
    expect(within(detailsRegion).getByText("No")).toBeInTheDocument();
    expect(within(detailsRegion).getByText(sampleMooring.id)).toHaveClass("tideline-mono");

    const customRegion = screen.getByRole("region", { name: "Custom fields" });
    expect(within(customRegion).getByText("bottom_type")).toHaveClass("tideline-mono");
    expect(within(customRegion).getByText("Mud")).toBeInTheDocument();
    expect(within(customRegion).getByText("Yes")).toBeInTheDocument();
  });

  it("renders missing state on 404 and 403", async () => {
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({ message: "We did not find that mooring." }, { status: 404 }),
      ),
    );

    const first = renderWithProviders(<MooringPage />, {
      route: "/console/moorings/missing-id",
      path: "/console/moorings/:id",
    });

    expect(await screen.findByText("We could not find this mooring.")).toBeInTheDocument();
    const crumb = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(crumb).getByRole("link", { name: "Moorings" })).toHaveAttribute("href", "/console/moorings");
    first.unmount();

    server.use(
      http.get("*/api/v1/admin/moorings/:id", () => new HttpResponse(null, { status: 403 })),
    );

    renderWithProviders(<MooringPage />, {
      route: "/console/moorings/forbidden-id",
      path: "/console/moorings/:id",
    });

    expect(await screen.findByText("We could not find this mooring.")).toBeInTheDocument();
  });

  it("renders error state on failure and recovers via Try again", async () => {
    let attempts = 0;
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () => {
        attempts += 1;
        if (attempts === 1) {
          return HttpResponse.json({ message: "Server error" }, { status: 500 });
        }
        return HttpResponse.json({
          ...sampleMooring,
          status: "available",
          ownerUserId: null,
          removedAt: "2026-10-05T12:00:00Z",
          fieldValues: {},
        });
      }),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Mooring details could not be loaded.",
    );

    await user.click(screen.getByRole("button", { name: "Try again" }));

    const banner = await screen.findByRole("banner", { name: "Mooring overview" });
    expect(banner.querySelector('svg[data-state="open"][data-shape="open-ring"]')).toBeInTheDocument();
    expect(within(banner).getByText("Available")).toBeVisible();
    expect(screen.getByRole("note", { name: "Archived mooring" })).toHaveTextContent(
      "Archived on Oct 5, 2026",
    );
    expect(await screen.findByText("No custom fields recorded.")).toBeInTheDocument();
  });

  it("requires Admin access in App routing and marks Moorings active in nav", async () => {
    const mooringsItem = ADMIN_GROUPS.flatMap((g) => g.links).find(
      (l) => l.to === "/console/moorings",
    )!;
    const harborItem = ADMIN_GROUPS.flatMap((g) => g.links).find(
      (l) => l.to === "/console/harbor",
    )!;
    expect(isActive(mooringsItem, `/console/moorings/${sampleMooring.id}`)).toBe(true);
    expect(isActive(harborItem, `/console/moorings/${sampleMooring.id}`)).toBe(false);

    const fetchSpy = vi.fn();
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })),
      http.get("*/api/v1/admin/moorings/:id", () => {
        fetchSpy();
        return HttpResponse.json(sampleMooring);
      }),
    );

    const customerView = render(
      <FlashProvider>
        <MemoryRouter
          basename={currentBasePath()}
          initialEntries={[`/provincetown/console/moorings/${sampleMooring.id}`]}
        >
          <App />
        </MemoryRouter>
      </FlashProvider>,
    );

    expect(await screen.findByRole("heading", { name: "Provincetown Harbor" })).toBeInTheDocument();
    expect(screen.queryByRole("banner", { name: "Mooring overview" })).not.toBeInTheDocument();
    expect(fetchSpy).not.toHaveBeenCalled();
    customerView.unmount();

    resetTownCache();
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json(defaultMe)));
    render(
      <FlashProvider>
        <MemoryRouter
          basename={currentBasePath()}
          initialEntries={[`/provincetown/console/moorings/${sampleMooring.id}`]}
        >
          <App />
        </MemoryRouter>
      </FlashProvider>,
    );

    expect(await screen.findByRole("banner", { name: "Mooring overview" })).toBeInTheDocument();
    expect(fetchSpy).toHaveBeenCalledTimes(1);
  });

  it("honors safe returnTo links back to Moorings and falls back safely on unsafe returnTo", async () => {
    const mooringsReturnView = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}?returnTo=${encodeURIComponent("/console/moorings?mode=map&status=assigned")}`,
      path: "/console/moorings/:id",
    });
    const mooringsBack = await within(mooringsReturnView.container).findByRole("link", {
      name: "Moorings",
    });
    expect(mooringsBack).toHaveAttribute(
      "href",
      expect.stringContaining("/console/moorings?mode=map&status=assigned"),
    );
    mooringsReturnView.unmount();

    const unsafeReturnView = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}?returnTo=${encodeURIComponent("//evil.example")}`,
      path: "/console/moorings/:id",
    });
    const fallbackBack = await within(unsafeReturnView.container).findByRole("link", {
      name: "Moorings",
    });
    expect(fallbackBack).toHaveAttribute("href", expect.stringMatching(/\/console\/moorings$/));
    unsafeReturnView.unmount();
  });

  it("shows independent physicalState and status StateGlyph pills plus an availability StateBanner when unpermitted", async () => {
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          status: "available",
          physicalState: "damaged",
          ownerUserId: null,
        }),
      ),
    );

    renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const header = await screen.findByRole("banner", { name: "Mooring overview" });
    expect(header.querySelector('svg[data-state="open"][data-shape="open-ring"]')).toBeInTheDocument();
    expect(header.querySelector('svg[data-state="lapses_soon"][data-shape="ringed-dot"]')).toBeInTheDocument();
    expect(within(header).getByText("Available")).toBeVisible();
    expect(within(header).getByText("Physical: Damaged")).toBeVisible();

    const availBanner = screen.getByRole("note", { name: "Mooring availability" });
    expect(availBanner.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(availBanner).getByText("Available for a permit")).toBeInTheDocument();

    const issueLink = within(availBanner).getByRole("link", { name: "Issue a permit" });
    expect(issueLink).toHaveClass("bg-tideline-magenta", "text-white");
    expect(issueLink).toHaveAttribute("href", `/console/issue?mooring=${sampleMooring.id}`);

    const offerLink = within(availBanner).getByRole("link", { name: "Offer" });
    expect(offerLink).toHaveAttribute("href", "/console/permits?tab=waitlists");
  });

  it("edits physicalState inline with autosave, keeps unsaved selection on ErrorResponse, and recovers via Retry", async () => {
    let attempt = 0;
    const puts: Array<Record<string, unknown>> = [];
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          status: "expired",
          physicalState: "unknown",
          ownerUserId: null,
        }),
      ),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        attempt += 1;
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        if (attempt === 1) {
          return HttpResponse.json(
            { message: "Choose a valid physical state.", field: "physicalState" },
            { status: 400 },
          );
        }
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const select = (await screen.findByLabelText("Physical state")) as HTMLSelectElement;
    expect(select).toHaveValue("unknown");
    expect(screen.getByRole("note", { name: "Mooring availability" })).toBeInTheDocument();

    await user.selectOptions(select, "out_of_water");

    expect(await screen.findByText("Choose a valid physical state.")).toBeInTheDocument();
    expect(select).toHaveAttribute("aria-invalid", "true");
    expect(select).toHaveValue("out_of_water");
    expect(puts).toEqual([{ physicalState: "out_of_water" }]);

    await user.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(screen.queryByText("Choose a valid physical state.")).not.toBeInTheDocument();
    expect(select).toHaveAttribute("aria-invalid", "false");
    expect(puts).toEqual([
      { physicalState: "out_of_water" },
      { physicalState: "out_of_water" },
    ]);

    const header = screen.getByRole("banner", { name: "Mooring overview" });
    expect(within(header).getByText("Physical: Out of water")).toBeVisible();
    expect(header.querySelector('svg[data-state="in_grace"][data-shape="half-dot"]')).toBeInTheDocument();
  });

  it("renders separate pills, availability banner, and inline physicalState controls across 1440 px and 390 px without nested forms", async () => {
    server.use(
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          status: "available",
          physicalState: "planned",
          ownerUserId: null,
        }),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<MooringPage />, {
          route: `/console/moorings/${sampleMooring.id}`,
          path: "/console/moorings/:id",
        });

        const header = await screen.findByRole("banner", { name: "Mooring overview" });
        expect(within(header).getByText("Available")).toBeVisible();
        expect(within(header).getByText("Physical: Planned")).toBeVisible();

        const availBanner = screen.getByRole("note", { name: "Mooring availability" });
        expect(within(availBanner).getByRole("link", { name: "Issue a permit" })).toHaveClass("bg-tideline-magenta");
        expect(within(availBanner).getByRole("link", { name: "Offer" })).toBeInTheDocument();

        const select = await screen.findByLabelText("Physical state");
        expect(select).toHaveClass("min-h-11", "w-full");
        expect(select).toHaveValue("planned");

        const grid = view.container.querySelector('[data-details-grid="two-column"]');
        expect(grid).toHaveClass("grid-cols-1", "lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]");
        expect(document.querySelectorAll("form form")).toHaveLength(0);

        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });

  it("renders configured mooring fields in FieldsBox, preserves false and 0, and edits text, textarea, number, boolean, date, and select fields inline", async () => {
    const puts: Array<Record<string, unknown>> = [];
    server.use(
      http.get("*/api/v1/admin/mooring-field-definitions", () =>
        HttpResponse.json(sampleFieldDefinitions),
      ),
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          fieldValues: {
            bottom_type: "Mud",
            chain_size_in: 0,
            winter_stick: false,
          },
        }),
      ),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const customRegion = await screen.findByRole("region", { name: "Custom fields" });
    await within(customRegion).findByText("Bottom type");

    const terms = Array.from(customRegion.querySelectorAll("dt")).map((el) => el.textContent);
    expect(terms).toEqual([
      "Bottom type",
      "Chain size (in)",
      "Winter stick",
      "Inspected on",
      "Anchor tag",
      "Inspection notes",
    ]);
    expect(within(customRegion).queryByText("Retired flag")).not.toBeInTheDocument();

    // 0 and false render as saved values rather than Unknown.
    expect(within(customRegion).getByText("0")).toHaveClass("tideline-tabular");
    expect(within(customRegion).getByText("No")).toBeInTheDocument();
    expect(within(customRegion).getAllByText("Unknown")).toHaveLength(3);

    // Clicking Unknown · Add restores keyboard focus to the field input directly.
    const addAnchorBtn = await within(customRegion).findByRole("button", { name: "Add Anchor tag" });
    await user.click(addAnchorBtn);

    const anchorInput = within(customRegion).getByLabelText("Anchor tag");
    expect(anchorInput).toHaveFocus();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    await user.type(anchorInput, "BK-44");
    await user.tab();
    expect(await within(customRegion).findByRole("status")).toHaveTextContent("Saved ✓");

    await user.type(within(customRegion).getByLabelText("Inspection notes"), "Replaced shackle");
    await user.tab();

    const chainInput = within(customRegion).getByLabelText("Chain size (in)");
    await user.clear(chainInput);
    await user.type(chainInput, "0.75");
    await user.tab();

    const dateInput = within(customRegion).getByLabelText("Inspected on");
    await user.clear(dateInput);
    await user.type(dateInput, "2026-09-29");
    await user.tab();

    await user.selectOptions(within(customRegion).getByLabelText("Bottom type"), "Sand");

    const winterCheckbox = within(customRegion).getByLabelText(/Winter stick/);
    expect(winterCheckbox).not.toBeChecked();
    await user.click(winterCheckbox);
    expect(winterCheckbox).toBeChecked();
    await user.click(winterCheckbox);
    expect(winterCheckbox).not.toBeChecked();

    await waitFor(() => {
      const last = puts[puts.length - 1];
      expect(last).toEqual({
        fieldValues: {
          bottom_type: "Sand",
          chain_size_in: 0.75,
          winter_stick: false,
          inspected_on: "2026-09-29",
          anchor_tag: "BK-44",
          inspection_notes: "Replaced shackle",
        },
      });
    });
    expect(await within(customRegion).findByRole("status")).toHaveTextContent("Saved ✓");

    await user.click(within(customRegion).getByRole("button", { name: "Done" }));

    expect(within(customRegion).getByText("Sand")).toBeInTheDocument();
    expect(within(customRegion).getByText("0.75")).toHaveClass("tideline-tabular");
    expect(within(customRegion).getByText("No")).toBeInTheDocument();
    expect(within(customRegion).getByText("Sep 29, 2026")).toHaveClass("tideline-tabular");
    expect(within(customRegion).getByText("BK-44")).toBeInTheDocument();
    expect(within(customRegion).getByText("Replaced shackle")).toBeInTheDocument();
  });

  it("maps ErrorResponse { message, field } to inline field errors without clearing drafts and retries cleanly", async () => {
    let allowSave = false;
    const puts: Array<Record<string, unknown>> = [];
    server.use(
      http.get("*/api/v1/admin/mooring-field-definitions", () =>
        HttpResponse.json(sampleFieldDefinitions),
      ),
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          fieldValues: {
            bottom_type: "Mud",
            chain_size_in: 0,
            winter_stick: false,
          },
        }),
      ),
      http.put("*/api/v1/admin/moorings/:id", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        if (!allowSave) {
          return HttpResponse.json(
            { message: "Bottom type must be Mud, Sand, or Rock.", field: "fieldValues.bottom_type" },
            { status: 400 },
          );
        }
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const customRegion = await screen.findByRole("region", { name: "Custom fields" });
    await user.click(await within(customRegion).findByRole("button", { name: "Add Anchor tag" }));

    const anchorInput = within(customRegion).getByLabelText("Anchor tag");
    await user.type(anchorInput, "UNSAVED-99");

    const bottomSelect = within(customRegion).getByLabelText("Bottom type");
    await user.selectOptions(bottomSelect, "Sand");

    const bottomFieldWrap = bottomSelect.closest('[data-edit-field="bottom_type"]') as HTMLElement;
    expect(
      await within(bottomFieldWrap).findByText("Bottom type must be Mud, Sand, or Rock."),
    ).toBeInTheDocument();
    expect(bottomSelect).toHaveAttribute("aria-invalid", "true");
    expect(bottomSelect).toHaveClass("border-red-400");
    expect(bottomSelect).toHaveValue("Sand");
    expect(anchorInput).toHaveValue("UNSAVED-99");

    allowSave = true;
    const putsBeforeRetry = puts.length;
    const status = within(customRegion).getByRole("status");
    expect(status).toHaveTextContent("Bottom type must be Mud, Sand, or Rock.");
    await user.click(within(status).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(puts.length).toBeGreaterThan(putsBeforeRetry);
      expect(status).toHaveTextContent("Saved ✓");
    });
    expect(
      within(bottomFieldWrap).queryByText("Bottom type must be Mud, Sand, or Rock."),
    ).not.toBeInTheDocument();
    expect(bottomSelect).not.toHaveAttribute("aria-invalid");
    expect(puts[puts.length - 1]).toEqual({
      fieldValues: {
        bottom_type: "Sand",
        chain_size_in: 0,
        winter_stick: false,
        anchor_tag: "UNSAVED-99",
      },
    });
  });

  it("omits edit controls in Customer and Visitor views while keeping Tideline values and Unknown states", async () => {
    for (const viewer of ["customer", "visitor"] as const) {
      server.use(
        viewer === "customer"
          ? http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" }))
          : loggedOutMeHandler,
        http.get("*/api/v1/admin/mooring-field-definitions", () =>
          HttpResponse.json(sampleFieldDefinitions),
        ),
        http.get("*/api/v1/admin/moorings/:id", () =>
          HttpResponse.json({
            ...sampleMooring,
            fieldValues: {
              bottom_type: "Mud",
              chain_size_in: 0,
              winter_stick: false,
            },
          }),
        ),
      );

      const view = renderWithProviders(<MooringPage />, {
        route: `/console/moorings/${sampleMooring.id}`,
        path: "/console/moorings/:id",
      });

      const customRegion = await screen.findByRole("region", { name: "Custom fields" });
      await within(customRegion).findByText("Bottom type");

      expect(within(customRegion).getByText("0")).toHaveClass("tideline-tabular");
      expect(within(customRegion).getByText("No")).toBeInTheDocument();
      expect(within(customRegion).getAllByText("Unknown")).toHaveLength(3);

      expect(within(customRegion).queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
      expect(within(customRegion).queryByRole("button", { name: /^Add / })).not.toBeInTheDocument();
      expect(view.container.querySelectorAll("input, select, textarea, form")).toHaveLength(0);

      view.unmount();
    }
  });

  it("renders inline error and recovers via Try again when field definitions fail to load", async () => {
    let attempts = 0;
    server.use(
      http.get("*/api/v1/admin/mooring-field-definitions", () => {
        attempts += 1;
        if (attempts === 1) {
          return HttpResponse.json({ message: "Server error" }, { status: 500 });
        }
        return HttpResponse.json(sampleFieldDefinitions);
      }),
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          fieldValues: { chain_size_in: 0, winter_stick: false },
        }),
      ),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${sampleMooring.id}`,
      path: "/console/moorings/:id",
    });

    const customRegion = await screen.findByRole("region", { name: "Custom fields" });
    expect(await within(customRegion).findByRole("alert")).toHaveTextContent(
      "Custom fields could not be loaded.",
    );
    expect(within(customRegion).queryByText("Unknown")).not.toBeInTheDocument();

    await user.click(within(customRegion).getByRole("button", { name: "Try again" }));

    expect(await within(customRegion).findByText("Bottom type")).toBeInTheDocument();
    expect(within(customRegion).getByText("0")).toHaveClass("tideline-tabular");
    expect(within(customRegion).getByText("No")).toBeInTheDocument();
  });

  it("renders configured FieldsBox cleanly at 1440 px and 390 px with zero nested forms", async () => {
    server.use(
      http.get("*/api/v1/admin/mooring-field-definitions", () =>
        HttpResponse.json(sampleFieldDefinitions),
      ),
      http.get("*/api/v1/admin/moorings/:id", () =>
        HttpResponse.json({
          ...sampleMooring,
          fieldValues: {
            bottom_type: "Mud",
            chain_size_in: 0,
            winter_stick: false,
          },
        }),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<MooringPage />, {
          route: `/console/moorings/${sampleMooring.id}`,
          path: "/console/moorings/:id",
        });

        const customRegion = await screen.findByRole("region", { name: "Custom fields" });
        await within(customRegion).findByText("Bottom type");

        const dl = customRegion.querySelector("dl");
        expect(dl).toHaveClass("grid-cols-1", "sm:grid-cols-2");

        const notesRow = customRegion.querySelector('[data-field-key="inspection_notes"]');
        expect(notesRow).toHaveClass("sm:col-span-2");

        const addBtn = await within(customRegion).findByRole("button", { name: "Add Anchor tag" });
        expect(addBtn).toHaveClass("min-h-11");

        await view.user.click(addBtn);
        expect(within(customRegion).getByLabelText("Anchor tag")).toHaveFocus();
        expect(document.querySelectorAll("form form")).toHaveLength(0);

        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });
});
