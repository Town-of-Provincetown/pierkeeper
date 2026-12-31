import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import type { components } from "@harbor/core";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { VesselsBox } from "./VesselsBox";

type AdminVessel = components["schemas"]["AdminVessel"];
type Vessel = components["schemas"]["Vessel"];
type VesselTenderLink = components["schemas"]["VesselTenderLink"];

const ORIGINAL_INNER_WIDTH = window.innerWidth;

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", {
    writable: true,
    configurable: true,
    value: width,
  });
}

afterEach(() => {
  setViewportWidth(ORIGINAL_INNER_WIDTH);
  vi.restoreAllMocks();
});

const parentVessel: AdminVessel = {
  id: "v-parent",
  userId: "ident-1",
  ownerMemberId: "m1",
  ownerEmail: "maria@example.test",
  ownerName: "Maria Costa",
  vesselTypeId: "vt-power",
  typeName: "Powerboat",
  name: "Blue Heron",
  lengthFt: 23,
  commercial: false,
  insurancePolicyId: null,
  fieldValues: { registration_number: "MS 4821 AB", town_permit_number: "M-114" },
  heroPhotoId: null,
  removedAt: null,
  roles: [
    {
      role: "Manager",
      identityId: "ident-1",
      userId: "m1",
      displayName: "Maria Costa",
      email: "maria@example.test",
      verified: true,
    },
    {
      role: "Associate",
      identityId: "ident-2",
      userId: "m2",
      displayName: "Ana Costa",
      email: "ana@example.test",
      verified: true,
    },
    {
      role: "Associate",
      identityId: "ident-unverified",
      userId: null,
      displayName: "Pending Person",
      email: null,
      verified: false,
    },
    // Defensive check: malformed Owner role must never render.
    {
      role: "Owner" as unknown as "Manager",
      identityId: "ident-owner",
      userId: null,
      displayName: "Legacy Label",
      email: null,
      verified: true,
    },
  ],
};

const tenderCandidate: AdminVessel = {
  id: "v-tender",
  userId: "ident-1",
  ownerMemberId: "m1",
  ownerEmail: "maria@example.test",
  ownerName: "Maria Costa",
  vesselTypeId: "vt-dinghy",
  typeName: "Dinghy",
  name: "Pip",
  lengthFt: 9,
  commercial: false,
  insurancePolicyId: null,
  fieldValues: {},
  heroPhotoId: null,
  removedAt: null,
  roles: [
    {
      role: "Manager",
      identityId: "ident-1",
      userId: "m1",
      displayName: "Maria Costa",
      email: "maria@example.test",
      verified: true,
    },
  ],
};

const activeTenderLink: VesselTenderLink = {
  id: "link-active",
  parentVesselId: "v-parent",
  parentVesselName: "Blue Heron",
  parentVesselTypeName: "Powerboat",
  parentVesselLengthFt: 23,
  parentVesselRemovedAt: null,
  tenderVesselId: "v-tender",
  tenderVesselName: "Pip",
  tenderVesselTypeName: "Dinghy",
  tenderVesselLengthFt: 9,
  tenderVesselRemovedAt: null,
  startAt: "2026-05-01T00:00:00Z",
  endAt: null,
  active: true,
  sourceKind: "staff_entry",
  sourceRef: "HARBOR-2026-14",
  recordedAt: "2026-05-01T12:00:00Z",
};

const endedTenderLink: VesselTenderLink = {
  id: "link-ended",
  parentVesselId: "v-parent",
  parentVesselName: "Blue Heron",
  parentVesselTypeName: "Powerboat",
  parentVesselLengthFt: 23,
  parentVesselRemovedAt: null,
  tenderVesselId: "v-old-tender",
  tenderVesselName: "Old Skiff",
  tenderVesselTypeName: "Skiff",
  tenderVesselLengthFt: 10,
  tenderVesselRemovedAt: null,
  startAt: "2025-04-01T00:00:00Z",
  endAt: "2025-10-31T00:00:00Z",
  active: false,
  sourceKind: "application",
  sourceRef: "APP-2025-09",
  recordedAt: "2025-04-01T12:00:00Z",
};

const removedTargetLink: VesselTenderLink = {
  id: "link-removed-target",
  parentVesselId: "v-parent",
  parentVesselName: "Blue Heron",
  parentVesselTypeName: "Powerboat",
  parentVesselLengthFt: 23,
  parentVesselRemovedAt: null,
  tenderVesselId: "v-removed",
  tenderVesselName: "Retired Dinghy",
  tenderVesselTypeName: "Dinghy",
  tenderVesselLengthFt: 8,
  tenderVesselRemovedAt: "2026-06-01T00:00:00Z",
  startAt: "2026-05-10T00:00:00Z",
  endAt: null,
  active: true,
  sourceKind: "document_evidence",
  sourceRef: null,
  recordedAt: "2026-05-10T12:00:00Z",
};

const deniedTargetLink: VesselTenderLink = {
  id: "link-denied-target",
  parentVesselId: "v-denied-parent",
  parentVesselName: "Foreign Yacht",
  parentVesselTypeName: "Sailboat",
  parentVesselLengthFt: 36,
  parentVesselRemovedAt: null,
  tenderVesselId: "v-parent",
  tenderVesselName: "Blue Heron",
  tenderVesselTypeName: "Powerboat",
  tenderVesselLengthFt: 23,
  tenderVesselRemovedAt: null,
  startAt: "2026-05-15T00:00:00Z",
  endAt: null,
  active: true,
  sourceKind: "import_migration",
  sourceRef: null,
  recordedAt: "2026-05-15T12:00:00Z",
};

describe("VesselsBox", () => {
  it("renders verified Manager and Associate roles, active/ended tender links, Tideline typography, and omits links for ended, removed, or denied vessels", async () => {
    setViewportWidth(1440);
    let requestedStatus: string | null = null;
    server.use(
      http.get("*/api/v1/admin/vessels/v-parent/tender-links", ({ request }) => {
        requestedStatus = new URL(request.url).searchParams.get("status");
        return HttpResponse.json({
          vesselId: "v-parent",
          tenders: [activeTenderLink, endedTenderLink, removedTargetLink],
          parentVessels: [deniedTargetLink],
        });
      }),
    );

    renderWithProviders(
      <VesselsBox
        mode="admin"
        vessel={parentVessel}
        inaccessibleVesselIds={new Set(["v-denied-parent"])}
      />,
    );

    const card = await screen.findByRole("region", { name: "Tender links" });
    await waitFor(() => expect(requestedStatus).toBe("all"));

    // Verified roles: Manager and Associate render; unverified and Owner never render.
    const rolesRegion = await within(card).findByLabelText("Verified vessel roles");
    expect(within(rolesRegion).getByText("Manager")).toBeInTheDocument();
    expect(within(rolesRegion).getByText("Associate")).toBeInTheDocument();
    expect(within(rolesRegion).queryByText("Pending Person")).toBeNull();
    expect(within(rolesRegion).queryByText("Owner")).toBeNull();
    expect(within(rolesRegion).queryByText("Legacy Label")).toBeNull();

    // Active accessible tender renders as link with held StateGlyph, tabular dates, sourceKind, and mono sourceRef.
    const tendersList = within(card).getByRole("list", { name: "Tenders" });
    const pipLink = within(tendersList).getByRole("link", { name: "Pip" });
    expect(pipLink).toHaveAttribute("href", "/console/vessels/v-tender");
    expect(within(tendersList).getByText("Staff entry")).toBeInTheDocument();
    expect(within(tendersList).getByText("HARBOR-2026-14")).toHaveClass("tideline-mono");
    expect(within(tendersList).getByText("Since May 1, 2026")).toHaveClass("tideline-tabular");
    expect(tendersList.querySelector('svg[data-state="held"][data-shape="dot"]')).toBeInTheDocument();

    // Ended link renders Ended glyph and dates without a navigation link or End action.
    expect(within(tendersList).getByText("Old Skiff")).toBeInTheDocument();
    expect(within(tendersList).queryByRole("link", { name: "Old Skiff" })).toBeNull();
    expect(within(tendersList).getByText("Apr 1, 2025 – Oct 31, 2025")).toHaveClass("tideline-tabular");
    expect(within(tendersList).getByText("Application")).toBeInTheDocument();
    expect(tendersList.querySelector('svg[data-state="open"][data-shape="open-ring"]')).toBeInTheDocument();

    // Removed target vessel omits link and shows Removed state.
    expect(within(tendersList).getByText("Retired Dinghy")).toBeInTheDocument();
    expect(within(tendersList).queryByRole("link", { name: "Retired Dinghy" })).toBeNull();
    expect(within(tendersList).getByText("Removed")).toBeInTheDocument();

    // Denied/inaccessible parent vessel omits link.
    const parentsList = within(card).getByRole("list", { name: "Parent vessels" });
    expect(within(parentsList).getByText("Foreign Yacht")).toBeInTheDocument();
    expect(within(parentsList).queryByRole("link", { name: "Foreign Yacht" })).toBeNull();
    expect(within(parentsList).getByText("Import migration")).toBeInTheDocument();
  });

  it("retries failed tender-links loads and supports FormShell create/end with ErrorResponse validation and clean refresh", async () => {
    let listCalls = 0;
    let createCalls = 0;
    let endCalls = 0;
    let links: VesselTenderLink[] = [];

    server.use(
      http.get("*/api/v1/admin/vessels/v-parent/tender-links", () => {
        listCalls++;
        if (listCalls === 1) {
          return HttpResponse.json({ message: "Temporary failure" }, { status: 500 });
        }
        return HttpResponse.json({
          vesselId: "v-parent",
          tenders: links,
          parentVessels: [],
        });
      }),
      http.get("*/api/v1/admin/vessels", () =>
        HttpResponse.json([parentVessel, tenderCandidate]),
      ),
      http.post("*/api/v1/admin/vessels/v-parent/tender-links", async ({ request }) => {
        createCalls++;
        const body = (await request.json()) as {
          tenderVesselId: string;
          startAt?: string;
          sourceKind?: string;
          sourceRef?: string;
        };
        if (createCalls === 1) {
          return HttpResponse.json(
            { message: "This tender link would create a cycle.", field: "tenderVesselId" },
            { status: 409 },
          );
        }
        const created: VesselTenderLink = {
          ...activeTenderLink,
          id: "link-created",
          tenderVesselId: body.tenderVesselId,
          startAt: body.startAt ? `${body.startAt}T00:00:00Z` : activeTenderLink.startAt,
          sourceKind: (body.sourceKind as VesselTenderLink["sourceKind"]) ?? "staff_entry",
          sourceRef: body.sourceRef ?? null,
        };
        links = [created];
        return HttpResponse.json(created, { status: 201 });
      }),
      http.post("*/api/v1/admin/vessels/v-parent/tender-links/link-created/end", async ({ request }) => {
        endCalls++;
        const body = (await request.json()) as { endAt?: string };
        if (endCalls === 1) {
          return HttpResponse.json(
            { message: "End date must be on or after start date.", field: "endAt" },
            { status: 400 },
          );
        }
        const ended: VesselTenderLink = {
          ...links[0],
          endAt: body.endAt ? `${body.endAt}T00:00:00Z` : "2026-10-01T00:00:00Z",
          active: false,
        };
        links = [ended];
        return HttpResponse.json(ended);
      }),
    );

    const { user } = renderWithProviders(
      <VesselsBox mode="admin" vessel={parentVessel} />,
    );

    // Retry on initial 500 error.
    expect(await screen.findByText("Tender links could not be loaded.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No linked tenders.")).toBeInTheDocument();

    // Open + Link tender form.
    await user.click(screen.getByRole("button", { name: "+ Link tender" }));
    const tenderSelect = await screen.findByLabelText("Tender vessel");
    await user.selectOptions(tenderSelect, "v-tender");
    await user.type(screen.getByLabelText("Start date"), "2026-06-01");
    await user.selectOptions(screen.getByLabelText("Source"), "application");
    await user.type(screen.getByLabelText("Source reference"), "APP-77");

    const submitCreate = screen.getByRole("button", { name: "Link tender" });
    expect(submitCreate).toHaveClass("bg-tideline-magenta");
    await user.click(submitCreate);

    // Inline ErrorResponse { message, field } shown under tenderVesselId.
    expect(await screen.findByText("This tender link would create a cycle.")).toBeInTheDocument();
    expect(tenderSelect).toHaveAttribute("aria-invalid", "true");

    // Re-submit succeeds and refreshes cleanly without duplicate cards.
    await user.click(screen.getByRole("button", { name: "Link tender" }));
    expect(await screen.findByRole("link", { name: "Pip" })).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "Pip" })).toHaveLength(1);
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // End the active link with inline ErrorResponse validation and clean refresh.
    await user.click(screen.getByRole("button", { name: "End link" }));
    const endDateInput = screen.getByLabelText("End date");
    await user.type(endDateInput, "2026-01-01");
    const confirmEnd = screen.getByRole("button", { name: "Confirm end" });
    expect(confirmEnd).toHaveClass("bg-tideline-magenta");
    await user.click(confirmEnd);

    expect(await screen.findByText("End date must be on or after start date.")).toBeInTheDocument();
    expect(endDateInput).toHaveAttribute("aria-invalid", "true");

    await user.clear(endDateInput);
    await user.type(endDateInput, "2026-09-15");
    await user.click(screen.getByRole("button", { name: "Confirm end" }));

    await waitFor(() => expect(screen.getByText("Ended")).toBeInTheDocument());
    // Link to Pip is omitted once ended, and no duplicate row exists.
    expect(screen.queryByRole("link", { name: "Pip" })).toBeNull();
    expect(screen.getAllByText("Pip")).toHaveLength(1);
  });

  it("supports keyboard navigation, embedded FormShell with zero nested forms, and 390 px 44 px mobile touch targets", async () => {
    setViewportWidth(390);
    server.use(
      http.get("*/api/v1/admin/vessels/v-parent/tender-links", () =>
        HttpResponse.json({
          vesselId: "v-parent",
          tenders: [activeTenderLink],
          parentVessels: [],
        }),
      ),
      http.get("*/api/v1/admin/vessels/v-tender/tender-links", () =>
        HttpResponse.json({
          vesselId: "v-tender",
          tenders: [],
          parentVessels: [activeTenderLink],
        }),
      ),
      http.get("*/api/v1/admin/vessels", () =>
        HttpResponse.json([parentVessel, tenderCandidate]),
      ),
    );

    const { user } = renderWithProviders(
      <form>
        <VesselsBox
          mode="admin"
          embedded
          vessels={[parentVessel, tenderCandidate]}
          policies={[]}
        />
      </form>,
    );

    expect(await screen.findByText("MS 4821 AB", { exact: false })).toHaveClass("tideline-mono");
    expect(screen.getByText("23 ft")).toHaveClass("tideline-tabular");
    expect(await screen.findByText("Tender to Blue Heron")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // 44 px minimum touch targets on mobile (min-h-11).
    const addBtn = screen.getByRole("button", { name: "+ Link tender" });
    expect(addBtn).toHaveClass("min-h-11");

    // Keyboard: focus + Enter opens picker; Escape closes and returns focus.
    addBtn.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByLabelText("Parent vessel")).toHaveClass("min-h-11");
    expect(screen.getByLabelText("Tender vessel")).toHaveClass("min-h-11");
    expect(screen.getByRole("button", { name: "Link tender" })).toHaveClass("min-h-11", "bg-tideline-magenta");
    await user.keyboard("{Escape}");
    expect(screen.queryByLabelText("Tender vessel")).toBeNull();
    expect(screen.getByRole("button", { name: "+ Link tender" })).toHaveFocus();

    // Expand tender card via keyboard to check Tender links inside VesselCard.
    const pipToggle = screen.getByRole("button", { name: /Pip/i });
    expect(pipToggle).toHaveClass("min-h-11");
    pipToggle.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("link", { name: "Blue Heron" })).toHaveClass("min-h-11");
    expect(screen.getByRole("button", { name: "End link" })).toHaveClass("min-h-11");
  });

  it("keeps Customer views free of /admin/* requests and renders only verified Manager/Associate badges", async () => {
    const adminPaths: string[] = [];
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          id: "ident-1",
          email: "jane@example.test",
          role: "user",
          realm: "tenant",
          displayName: "Jane Boater",
          emailVerified: true,
          isPlatformAdmin: false,
          features: { insuranceExtraction: false },
        }),
      ),
      http.all("*/api/v1/admin/*", ({ request }) => {
        adminPaths.push(new URL(request.url).pathname);
        return HttpResponse.json({ message: "Forbidden" }, { status: 403 });
      }),
    );

    const customerVessel: Vessel = {
      id: "v-cust",
      vesselTypeId: "vt-power",
      typeName: "Powerboat",
      name: "Sea Otter",
      lengthFt: 20,
      commercial: false,
      insurancePolicyId: null,
      fieldValues: { registration_number: "MA-901" },
      heroPhotoId: null,
      roles: [
        {
          role: "Manager",
          identityId: "ident-1",
          userId: null,
          displayName: "Jane Boater",
          email: "jane@example.test",
          verified: true,
        },
        {
          role: "Owner" as unknown as "Manager",
          identityId: "ident-owner",
          userId: null,
          displayName: "Jane Boater",
          email: "jane@example.test",
          verified: true,
        },
      ],
    };

    renderWithProviders(
      <VesselsBox mode="personal" vessels={[customerVessel]} policies={[]} />,
    );

    expect(await screen.findByText("Sea Otter")).toBeInTheDocument();
    expect(screen.getByText("Manager")).toBeInTheDocument();
    expect(screen.queryByText("Owner")).toBeNull();
    expect(screen.queryByRole("button", { name: "+ Link tender" })).toBeNull();
    expect(screen.getByText("Reg MA-901")).toHaveClass("tideline-mono");
    expect(adminPaths).toEqual([]);
  });
});
