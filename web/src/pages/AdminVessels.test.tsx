import { act, fireEvent } from "@testing-library/react";
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { http, HttpResponse } from "msw";
import { useLocation } from "react-router";
import type { components } from "@harbor/core";
import AdminVessels from "./AdminVessels";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

type VesselsDirectoryItem = components["schemas"]["VesselsDirectoryItem"];
type VesselType = components["schemas"]["VesselType"];

const TYPE_POWER_ID = "11111111-1111-4111-8111-111111111111";
const TYPE_KAYAK_ID = "22222222-2222-4222-8222-222222222222";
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

const VESSEL_TYPES: VesselType[] = [
  {
    id: TYPE_POWER_ID,
    name: "Powerboat",
    slug: "powerboat",
    insuranceShow: "always",
    insuranceRequired: "required",
    fields: [
      { key: "registration_number", label: "State reg", type: "text", show: "always", requirement: "required_to_submit" },
      { key: "hull_id", label: "HIN", type: "text", show: "always", requirement: "optional" },
      { key: "draft_ft", label: "Keel draft", type: "number", show: "always", requirement: "optional" },
    ],
  },
  {
    id: TYPE_KAYAK_ID,
    name: "Kayak",
    slug: "kayak",
    insuranceShow: "never",
    insuranceRequired: "optional",
    fields: [],
  },
];

function makeVessel(overrides: Partial<VesselsDirectoryItem> & { id: string; name: string }): VesselsDirectoryItem {
  return {
    identityId: "ident-1",
    ownerMemberId: "member-1",
    ownerName: "Jane Owner",
    ownerEmail: "jane@x.test",
    vesselTypeId: TYPE_POWER_ID,
    typeName: "Powerboat",
    lengthFt: 24,
    commercial: false,
    registrationNumber: null,
    townPermitNumber: null,
    hullId: null,
    documentationNumber: null,
    serialNumber: null,
    draftFt: null,
    makeModel: null,
    insuranceStatus: "valid",
    insuranceExpiryDate: "2027-06-01",
    insurancePolicyId: "pol-1",
    locations: [],
    heroPhotoId: null,
    removedAt: null,
    fieldValues: {},
    ...overrides,
  };
}

function makeFixtureVessels(): VesselsDirectoryItem[] {
  const special: VesselsDirectoryItem[] = [
    makeVessel({
      id: "v1",
      name: "Sea Breeze",
      commercial: true,
      lengthFt: 28,
      registrationNumber: "MA-123",
      hullId: "HIN123",
      documentationNumber: "1234567",
      draftFt: 0,
      makeModel: "Boston Whaler",
      insuranceStatus: "valid",
      locations: [
        { kind: "mooring", label: "M-14", permitId: "pm1", mooringId: "m14", permitNumber: "P-14", href: "/console/moorings/m14" },
      ],
    }),
    makeVessel({
      id: "v2",
      name: "Little Otter",
      vesselTypeId: TYPE_KAYAK_ID,
      typeName: "Kayak",
      ownerMemberId: null,
      ownerName: "Visitor Owner",
      ownerEmail: "visitor@other.test",
      lengthFt: 11,
      insuranceStatus: "not_needed",
      insuranceExpiryDate: null,
      insurancePolicyId: null,
    }),
    makeVessel({
      id: "v3",
      name: "Gone Fishing",
      heroPhotoId: "p7",
      removedAt: "2026-10-10T15:00:00Z",
      insuranceStatus: "missing",
      insuranceExpiryDate: null,
      insurancePolicyId: null,
      ownerName: "Pat Member",
      ownerEmail: "pat@x.test",
    }),
    makeVessel({
      id: "v4",
      name: "Unclaimed Dinghy",
      identityId: null,
      ownerMemberId: null,
      ownerName: null,
      ownerEmail: "",
      lengthFt: 10,
      insuranceStatus: "missing",
      insuranceExpiryDate: null,
      insurancePolicyId: null,
    }),
    makeVessel({
      id: "v5",
      name: "Harbor Lady",
      lengthFt: 32,
      draftFt: 4.5,
      insuranceStatus: "expired",
      locations: [
        { kind: "unit", label: "Pier › S4", permitId: "pm2", inventoryUnitId: "u4", permitNumber: "P-S4", href: "/console/permits/P-S4" },
      ],
    }),
  ];
  for (let i = 1; i <= 23; i++) {
    special.push(
      makeVessel({
        id: `vf-${i}`,
        name: `Zulu Craft ${String(i).padStart(2, "0")}`,
        lengthFt: 18 + i,
      }),
    );
  }
  return special;
}

function setupDirectoryHandlers(vessels: VesselsDirectoryItem[], options?: { delayTypesMs?: number }) {
  const capturedQueries: string[] = [];
  server.use(
    http.put("*/api/v1/admin/table-preferences/:listKey", async ({ params, request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      return HttpResponse.json({ listKey: params.listKey, ...body });
    }),
    http.get("*/api/v1/vessel-types", async () => {
      if (options?.delayTypesMs) {
        await new Promise((r) => setTimeout(r, options.delayTypesMs));
      }
      return HttpResponse.json(VESSEL_TYPES);
    }),
    http.get("*/api/v1/admin/vessels/directory", ({ request }) => {
      const url = new URL(request.url);
      capturedQueries.push(url.search);
      const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
      const view = url.searchParams.get("view") || "all";
      const sort = url.searchParams.get("sort") || "name";
      const dir = url.searchParams.get("dir") || "asc";
      const type = url.searchParams.get("type") ?? "";
      const insurance = url.searchParams.get("insurance") ?? "";
      const location = url.searchParams.get("location") ?? "";
      const commercial = url.searchParams.get("commercial") ?? "";
      const page = Math.max(1, Number(url.searchParams.get("page") ?? "1") || 1);
      const pageSize = Number(url.searchParams.get("pageSize") ?? "25") || 25;

      const filteredScope = vessels.filter((v) => {
        if (q) {
          const hay = [v.name, v.registrationNumber ?? "", v.hullId ?? "", v.ownerName ?? "", v.ownerEmail].join(" ").toLowerCase();
          if (!hay.includes(q)) return false;
        }
        if (type && v.vesselTypeId !== type) return false;
        if (insurance && v.insuranceStatus !== insurance) return false;
        if (location === "on_location" && v.locations.length === 0) return false;
        if (location === "not_on_location" && v.locations.length > 0) return false;
        if (commercial === "true" && !v.commercial) return false;
        if (commercial === "false" && v.commercial) return false;
        return true;
      });

      const matchesView = (v: VesselsDirectoryItem, vKey: string) => {
        if (vKey === "on_location") return v.locations.length > 0;
        if (vKey === "insurance_needed") return !v.removedAt && (v.insuranceStatus === "missing" || v.insuranceStatus === "expired");
        if (vKey === "removed") return !!v.removedAt;
        return true;
      };

      const viewCounts = {
        all: filteredScope.length,
        on_location: filteredScope.filter((v) => matchesView(v, "on_location")).length,
        insurance_needed: filteredScope.filter((v) => matchesView(v, "insurance_needed")).length,
        removed: filteredScope.filter((v) => matchesView(v, "removed")).length,
      };

      const matched = filteredScope.filter((v) => matchesView(v, view));
      matched.sort((a, b) => {
        let cmp = 0;
        if (sort === "loa") cmp = a.lengthFt - b.lengthFt;
        else if (sort === "draft") {
          if (a.draftFt == null && b.draftFt == null) cmp = 0;
          else if (a.draftFt == null) return 1;
          else if (b.draftFt == null) return -1;
          else cmp = a.draftFt - b.draftFt;
        } else if (sort === "owner") {
          cmp = (a.ownerName || a.ownerEmail || "").localeCompare(b.ownerName || b.ownerEmail || "");
        } else {
          cmp = a.name.localeCompare(b.name);
        }
        if (cmp === 0) return a.id.localeCompare(b.id);
        return dir === "desc" ? -cmp : cmp;
      });

      const start = (page - 1) * pageSize;
      const items = matched.slice(start, start + pageSize);
      return HttpResponse.json({
        items,
        meta: {
          page,
          pageSize,
          total: matched.length,
          from: items.length ? start + 1 : 0,
          to: start + items.length,
          view,
          sort,
          dir,
          viewCounts,
        },
      });
    }),
  );
  return { capturedQueries };
}

function VesselDetailStub() {
  const loc = useLocation();
  return <div data-testid="vessel-detail">{loc.pathname + loc.search}</div>;
}

describe("AdminVessels IndexPage (#200)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    setViewportWidth(ORIGINAL_INNER_WIDTH);
  });

  it("renders >25 vessels with paging, view counts, badges, unknown/out-of-town owners, avatars, and configured labels", async () => {
    const vessels = makeFixtureVessels();
    setupDirectoryHandlers(vessels);

    const { user } = renderWithProviders(<AdminVessels />, {
      route: "/console/vessels",
      path: "/console/vessels",
    });

    expect(await screen.findByText("Showing 1–25 of 28")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /All\s*28/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /On a location\s*2/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Insurance needed\s*2/ })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Removed\s*1/ })).toBeInTheDocument();

    // Configured field label from /vessel-types overrides default "Registration".
    expect(screen.getByRole("button", { name: "State reg" })).toBeInTheDocument();

    // Scope desktop table checks to <table>; avatars, badges, location links, and owner links.
    const table = screen.getByRole("table", { name: "All vessels" });
    const seaLink = within(table).getByRole("link", { name: /Sea Breeze/ });
    expect(seaLink.getAttribute("href")).toContain("/console/vessels/v1");
    expect(within(table).getByText("USCG documentation")).toBeInTheDocument();
    expect(within(table).getByText("1234567")).toBeInTheDocument();
    expect(within(table).getByText("commercial")).toBeInTheDocument();
    expect(within(table).getByText("Removed")).toBeInTheDocument();
    expect(within(table).getByRole("link", { name: "M-14" })).toHaveAttribute("href", "/console/moorings/m14");
    expect(within(table).getByRole("link", { name: "Pier › S4" })).toHaveAttribute("href", "/console/permits/P-S4");
    expect(within(table).getByRole("img", { name: "Photo of Gone Fishing" }).getAttribute("src")).toContain(
      "/api/v1/admin/vessels/v3/photos/p7/image?size=thumb",
    );
    expect(within(table).getByRole("img", { name: "No photo of Sea Breeze" })).toBeInTheDocument();

    // Owner unknown vs out-of-town plain text vs member link.
    expect(within(table).getByText("Owner unknown")).toBeInTheDocument();
    expect(within(table).getByText("Visitor Owner").closest("a")).toBeNull();
    expect(within(table).getByRole("link", { name: "Pat Member" })).toHaveAttribute("href", "/console/users/member-1");

    // Clicking Vessel header toggles descending sort and resets on second click.
    await user.click(screen.getByRole("button", { name: "Vessel" }));
    await waitFor(() => {
      const headerCell = screen.getByRole("button", { name: "Vessel" }).closest("th");
      expect(headerCell).toHaveAttribute("aria-sort", "descending");
      expect(within(screen.getByRole("table", { name: "All vessels" })).getAllByRole("link", { name: /Zulu Craft/ })[0].getAttribute("href")).toContain("/console/vessels/vf-23");
    });
    await user.click(screen.getByRole("button", { name: "Vessel" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Vessel" }).closest("th")).toHaveAttribute("aria-sort", "ascending");
    });

    // Page 2 shows rows 26-28.
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();

    // Columns drawer shows Draft and renders 0 ft distinct from —.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    await user.click(screen.getByRole("checkbox", { name: "Keel draft" }));
    await user.click(await screen.findByRole("button", { name: "Done" }));
    await user.click(screen.getByRole("button", { name: "Previous" }));
    expect(await within(screen.getByRole("table", { name: "All vessels" })).findByText("0 ft")).toBeInTheDocument();
  });

  it("preserves ?type=<uuid> before /vessel-types resolves, filters, searches, and restores detail return", async () => {
    const vessels = makeFixtureVessels();
    const { capturedQueries } = setupDirectoryHandlers(vessels, { delayTypesMs: 60 });

    const { user } = renderWithProviders(<AdminVessels />, {
      route: `/console/vessels?type=${TYPE_KAYAK_ID}`,
      routes: [
        { path: "/console/vessels", element: <AdminVessels /> },
        { path: "/console/vessels/:id", element: <VesselDetailStub /> },
      ],
    });

    // Initial request must already send type=<uuid> even before /vessel-types resolves.
    await screen.findByText("Showing 1–1 of 1");
    const table = screen.getByRole("table", { name: "All vessels" });
    expect(within(table).getByRole("link", { name: /Little Otter/ })).toBeInTheDocument();
    expect(capturedQueries[0]).toContain(`type=${TYPE_KAYAK_ID}`);
    await waitFor(() => {
      expect((screen.getByLabelText("Vessel type filter") as HTMLSelectElement).value).toBe(TYPE_KAYAK_ID);
    });

    // Reset type filter and filter commercial vessels.
    await user.selectOptions(screen.getByLabelText("Vessel type filter"), "");
    await user.selectOptions(screen.getByLabelText("Commercial filter"), "true");
    await waitFor(() => {
      const updated = screen.getByRole("table", { name: "All vessels" });
      expect(within(updated).getByRole("link", { name: /Sea Breeze/ })).toBeInTheDocument();
      expect(within(updated).queryByRole("link", { name: /Little Otter/ })).not.toBeInTheDocument();
    });

    // Navigating to detail carries returnTo.
    await user.click(within(screen.getByRole("table", { name: "All vessels" })).getByRole("link", { name: /Sea Breeze/ }));
    const stub = await screen.findByTestId("vessel-detail");
    expect(stub.textContent).toContain("/console/vessels/v1");
    expect(stub.textContent).toContain("returnTo=");
  });

  it("integrates #190 server preferences with ?view= URL precedence and error retry", async () => {
    const vessels = makeFixtureVessels();
    setupDirectoryHandlers(vessels);
    let failPrefs = true;
    server.use(
      http.get("*/api/v1/admin/table-preferences", () => {
        if (failPrefs) {
          return HttpResponse.json({ message: "Preferences unavailable." }, { status: 503 });
        }
        return HttpResponse.json({
          items: [
            {
              listKey: "vessels",
              schemaVersion: 1,
              columns: { order: ["vessel", "owner", "loa", "registration", "location", "insurance", "draft", "hullId", "makeModel"], hidden: ["hullId", "makeModel"] },
              density: "compact",
              activeView: "on_location",
              savedViews: [],
            },
          ],
        });
      }),
    );

    const { user } = renderWithProviders(<AdminVessels />, {
      route: "/console/vessels?view=removed",
      path: "/console/vessels",
    });

    // Preferences retry banner recovers cleanly while ?view=removed keeps precedence over activeView=on_location.
    expect(await screen.findByText(/Preferences unavailable/)).toBeInTheDocument();
    failPrefs = false;
    await user.click(within(screen.getByRole("alert")).getByRole("button", { name: "Retry" }));

    await waitFor(() => {
      expect(screen.getByRole("tab", { name: /Removed/ })).toHaveAttribute("aria-selected", "true");
      expect(within(screen.getByRole("table", { name: "All vessels" })).getByRole("link", { name: /Gone Fishing/ })).toBeInTheDocument();
    });
  });

  it("renders 403 forbidden state cleanly", async () => {
    server.use(
      http.get("*/api/v1/admin/vessels/directory", () =>
        HttpResponse.json({ message: "Admin required." }, { status: 403 }),
      ),
    );

    renderWithProviders(<AdminVessels />, { route: "/console/vessels", path: "/console/vessels" });
    expect(await screen.findByText("403 · Permission required")).toBeInTheDocument();
  });

  it("renders retry error and empty states cleanly", async () => {
    let mode: "500" | "empty" = "500";
    server.use(
      http.get("*/api/v1/admin/vessels/directory", () => {
        if (mode === "500") {
          return HttpResponse.json({ message: "Temporary failure." }, { status: 500 });
        }
        return HttpResponse.json({
          items: [],
          meta: { page: 1, pageSize: 25, total: 0, from: 0, to: 0, view: "all", sort: "name", dir: "asc", viewCounts: { all: 0, on_location: 0, insurance_needed: 0, removed: 0 } },
        });
      }),
    );

    const { user } = renderWithProviders(<AdminVessels />, { route: "/console/vessels", path: "/console/vessels" });
    expect(await screen.findByText(/Temporary failure/)).toBeInTheDocument();
    mode = "empty";
    await user.click(within(screen.getByRole("alert")).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No vessels.")).toBeInTheDocument();
  });

  it("renders 390 px phone cards with 44 px touch targets and hides desktop Columns", async () => {
    setViewportWidth(390);
    setupDirectoryHandlers(makeFixtureVessels().slice(0, 4));

    renderWithProviders(<AdminVessels />, {
      route: "/console/vessels",
      path: "/console/vessels",
    });

    const seaLink = await screen.findByRole("link", { name: "Sea Breeze" });
    expect(seaLink.className).toContain("min-h-11");
    expect(screen.getByRole("link", { name: "M-14" }).className).toContain("min-h-11");
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
  });
});
