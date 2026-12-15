import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import Apply from "./Apply";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { server } from "../test/server";
import { mapMock } from "../test/maplibreMock";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

const mooringType = {
  id: "pt-mooring",
  name: "Mooring",
  slug: "mooring-permit",
  description: "Annual mooring permit.",
  priceCents: 15000,
  billingPeriod: "seasonal",
  spatialMode: "mooring",
  waitlistMode: "none",
  capacityMode: "unlimited",
  soldOut: false,
  state: "open",
  requiresVessel: true,
  pricingMode: "flat",
  fields: [],
  inventory: null,
};

const fieldMapData = {
  settings: {
    centerLng: -70.18,
    centerLat: 42.05,
    defaultZoom: 14,
    defaultReservedRadiusM: 15,
    ownershipVisibility: "occupancy_only",
    mooringSwingAllowanceM: 5,
    depthSafetyMarginM: 0.5,
    hasDepthSurvey: false,
    hasSonarSurvey: false,
  },
  harbors: { type: "FeatureCollection", features: [] },
  approvedWaters: null,
  restrictedAreas: { type: "FeatureCollection", features: [] },
  mooringFields: {
    type: "FeatureCollection",
    features: [
      {
        type: "Feature",
        geometry: { type: "Polygon", coordinates: [[[-70.19, 42.04], [-70.18, 42.04], [-70.18, 42.05], [-70.19, 42.04]]] },
        properties: { id: "mf-open", name: "Inner Field", waitlistOpen: true },
      },
      {
        type: "Feature",
        geometry: { type: "Polygon", coordinates: [[[-70.17, 42.04], [-70.16, 42.04], [-70.16, 42.05], [-70.17, 42.04]]] },
        properties: { id: "mf-closed", name: "Outer Field", waitlistOpen: false },
      },
    ],
  },
  moorings: { type: "FeatureCollection", features: [] },
  eelgrass: { type: "FeatureCollection", features: [] },
  mooringBlocks: { type: "FeatureCollection", features: [] },
  structures: { type: "FeatureCollection", features: [] },
  patons: { type: "FeatureCollection", features: [] },
  permitAreas: [],
  waitlistCount: 0,
};

const vessel = {
  id: "v-1",
  name: "Sea Bird",
  typeName: "Sloop",
  lengthFt: 24,
  removedAt: null,
};

describe("Apply — mooring field waitlists", () => {
  beforeEach(() => {
    mapMock.reset();
    server.use(
      http.get("*/api/v1/apply/permit-types", () => HttpResponse.json([mooringType])),
      http.get("*/api/v1/map", () => HttpResponse.json(fieldMapData)),
      http.get("*/api/v1/vessel-types", () => HttpResponse.json([{ id: "vt1", name: "Sloop", slug: "sloop" }])),
      http.get("*/api/v1/vessels/mine", () => HttpResponse.json([vessel])),
      http.get("*/api/v1/insurance-policies/mine", () => HttpResponse.json([])),
      http.get("*/api/v1/me/profile", () => HttpResponse.json({ fields: [], values: {} })),
      http.get("*/api/v1/profile-fields", () => HttpResponse.json({ fields: [], builtInFields: [] })),
      http.get("*/api/v1/apply/permit-types/:id/quote", () => HttpResponse.json({ feeCents: 15000 })),
    );
  });

  it("joins an open mooring field waitlist with kind=field_waitlist and mooringFieldId", async () => {
    let posted: Record<string, unknown> | null = null;
    server.use(
      http.post("*/api/v1/applications", async ({ request }) => {
        posted = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ id: "app-wl-1", status: "waitlisted" }, { status: 200 });
      }),
    );

    const { user } = renderWithProviders(<Apply />, {
      routes: [
        { path: "/apply", element: <Apply /> },
        { path: "/permits/:key", element: <p>Waitlist record page</p> },
      ],
      route: "/apply",
    });

    await user.click(await screen.findByRole("radio", { name: /Mooring/ }));
    await user.click(await screen.findByRole("radio", { name: "Field waitlist" }));

    const select = screen.getByLabelText("Mooring field");
    expect(screen.getByRole("option", { name: "Inner Field" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "Outer Field" })).not.toBeInTheDocument();

    await user.selectOptions(select, "mf-open");
    await screen.findByRole("option", { name: /Sea Bird/i });
    await user.selectOptions(screen.getByLabelText(/Boat/), "v-1");
    await user.click(screen.getByRole("button", { name: "Join the waitlist" }));

    expect(await screen.findByText("Waitlist record page")).toBeInTheDocument();
    await waitFor(() =>
      expect(posted).toMatchObject({
        permitTypeId: "pt-mooring",
        kind: "field_waitlist",
        mooringFieldId: "mf-open",
        vesselId: "v-1",
      }),
    );
  });

  it("displays an inline error on the mooring field selector when the server returns 409", async () => {
    server.use(
      http.post("*/api/v1/applications", () =>
        HttpResponse.json(
          { message: "That mooring field's waitlist is closed.", field: "mooringFieldId" },
          { status: 409 },
        ),
      ),
    );

    const { user } = renderWithProviders(<Apply />, {
      routes: [{ path: "/apply", element: <Apply /> }],
      route: "/apply",
    });

    await user.click(await screen.findByRole("radio", { name: /Mooring/ }));
    await user.click(await screen.findByRole("radio", { name: "Field waitlist" }));
    await user.selectOptions(screen.getByLabelText("Mooring field"), "mf-open");
    await screen.findByRole("option", { name: /Sea Bird/i });
    await user.selectOptions(screen.getByLabelText(/Boat/), "v-1");
    await user.click(screen.getByRole("button", { name: "Join the waitlist" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("That mooring field's waitlist is closed.");
    expect(screen.getByLabelText("Mooring field")).toHaveClass("border-red-500");
  });
});
