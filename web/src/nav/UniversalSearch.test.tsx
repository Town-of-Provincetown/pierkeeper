import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Routes, Route } from "react-router";
import type { components } from "@harbor/core";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import { server, defaultMe, loggedOutMeHandler } from "../test/server";
import { AppLayout } from "./AppLayout";
import { resetTownCache } from "../tenant/townCache";

type SearchResult = components["schemas"]["SearchResult"];

const adminSearchFixture: SearchResult = {
  people: [
    {
      id: "11111111-1111-1111-1111-111111111111",
      userId: "22222222-2222-2222-2222-222222222222",
      name: "Alice Marina",
      label: "Alice Marina",
      email: "alice@ptown.test",
      phone: "+15085550142",
      role: "user",
      status: "active",
      emergencyContactName: "Sam Shore",
      emergencyContactPhone: "+15085550199",
      authorizedContacts: [
        {
          name: "Pat Mate",
          role: "First Mate",
          phone: "+15085550188",
          email: "pat@mate.test",
        },
      ],
      tenantSlug: "provincetown",
      tenantName: "Provincetown Harbor",
      to: "/console/users/22222222-2222-2222-2222-222222222222",
      quickAction: {
        id: "issue_permit",
        label: "Issue a permit",
        to: "/console/issue?customer=22222222-2222-2222-2222-222222222222",
      },
    },
  ],
  vessels: [
    {
      id: "33333333-3333-3333-3333-333333333333",
      name: "Kestrel",
      label: "Kestrel",
      number: "",
      typeName: "Sailboat",
      lengthFt: 24,
      ownerName: "Alice Marina",
      ownerPhone: "+15085550142",
      tenantSlug: "provincetown",
      tenantName: "Provincetown Harbor",
      to: "/console/vessels/33333333-3333-3333-3333-333333333333",
      quickAction: {
        id: "issue_permit",
        label: "Issue a permit",
        to: "/console/issue?customer=22222222-2222-2222-2222-222222222222&vessel=33333333-3333-3333-3333-333333333333",
      },
    },
  ],
  moorings: [
    {
      id: "44444444-4444-4444-4444-444444444444",
      label: "A-07",
      status: "assigned",
      holderName: "Alice Marina",
      vesselName: "Kestrel",
      permitNumber: "PT-2026-07",
      tenantSlug: "provincetown",
      tenantName: "Provincetown Harbor",
      to: "/console/moorings/44444444-4444-4444-4444-444444444444",
      quickAction: {
        id: "open_holder",
        label: "Open holder",
        to: "/console/users/22222222-2222-2222-2222-222222222222",
      },
    },
  ],
  slips: [
    {
      id: "55555555-5555-5555-5555-555555555555",
      label: "MacMillan Dock › SL-14",
      code: "SL-14",
      status: "occupied",
      holderName: "Alice Marina",
      permitNumber: "PT-SLIP-14",
      tenantSlug: "provincetown",
      tenantName: "Provincetown Harbor",
      to: "/console/inventory/macmillan-dock?node=55555555-5555-5555-5555-555555555555",
      quickAction: {
        id: "view_permit",
        label: "View permit",
        to: "/console/permits/PT-SLIP-14",
      },
    },
  ],
  permits: [
    {
      id: "66666666-6666-6666-6666-666666666666",
      permitKey: "PT-2026-07",
      permitNumber: "PT-2026-07",
      permitTypeName: "Seasonal Mooring",
      status: "active",
      holderName: "Alice Marina",
      vesselName: "Kestrel",
      locationLabel: "A-07",
      tenantSlug: "provincetown",
      tenantName: "Provincetown Harbor",
      to: "/console/permits/PT-2026-07",
      quickAction: {
        id: "open_holder",
        label: "Open holder",
        to: "/console/users/22222222-2222-2222-2222-222222222222",
      },
    },
  ],
};

function renderShell(route: string, opts: { apex?: boolean } = {}) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<h1>Map page</h1>} />
        <Route path="/applications" element={<h1>My permits page</h1>} />
        <Route path="/account/vessels/:id" element={<h1>Customer vessel detail</h1>} />
        <Route path="/apply" element={<h1>Apply page</h1>} />
        <Route path="/console/users" element={<h1>Users page</h1>} />
        <Route path="/console/users/:id" element={<h1>Admin person detail</h1>} />
        <Route path="/console/vessels/:id" element={<h1>Admin vessel detail</h1>} />
        <Route path="/console/moorings/:id" element={<h1>Admin mooring detail</h1>} />
        <Route path="/console/inventory/:slug" element={<h1>Admin inventory detail</h1>} />
        <Route path="/console/permits/:key" element={<h1>Admin permit detail</h1>} />
        <Route path="/console/issue" element={<h1>Issue permit page</h1>} />
        <Route path="/console/authorities" element={<h1>Authorities page</h1>} />
      </Route>
    </Routes>,
    { route, apex: opts.apex },
  );
}

beforeEach(() => {
  mapMock.reset();
  resetTownCache();
  server.use(http.get("*/api/v1/admin/applications/open-count", () => HttpResponse.json({ count: 0 })));
});

describe("UniversalSearch and the one top-bar search box", () => {
  it("stays hidden for anonymous visitors", async () => {
    server.use(loggedOutMeHandler);
    renderShell("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    await within(bar).findByRole("link", { name: "Sign in" });
    expect(within(bar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();
  });

  it("finds records in the one top-bar search box, shows grouped results with emergency chip, and supports keyboard navigation (#843)", async () => {
    const queries: string[] = [];
    server.use(
      http.get("*/api/v1/search", ({ request }) => {
        const q = new URL(request.url).searchParams.get("q") ?? "";
        queries.push(q);
        return HttpResponse.json(adminSearchFixture);
      }),
    );

    const { user } = renderShell("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const input = await within(bar).findByRole("combobox", {
      name: "Search harbors, towns, moorings, people, vessels, slips, or permits",
    });
    expect(input).toHaveAttribute("aria-keyshortcuts", "Meta+k Control+k");
    // The top bar has one search box only.
    expect(within(bar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();
    expect(within(bar).getAllByRole("combobox")).toHaveLength(1);

    await user.type(input, "555-0142");
    await waitFor(() => expect(queries).toContain("555-0142"));
    const listbox = screen.getByRole("listbox", { name: "Matching towns, harbors, moorings, and records" });

    // All five record groups render
    expect(await within(listbox).findByRole("group", { name: "People" })).toBeInTheDocument();
    expect(within(listbox).getByRole("group", { name: "Vessels" })).toBeInTheDocument();
    expect(within(listbox).getByRole("group", { name: "Mooring records" })).toBeInTheDocument();
    expect(within(listbox).getByRole("group", { name: "Slips" })).toBeInTheDocument();
    expect(within(listbox).getByRole("group", { name: "Permits" })).toBeInTheDocument();

    // Emergency contact phone chip + authorized contact summary render in the person row
    const emergencyLink = within(listbox).getByRole("link", { name: /Emergency.*Sam Shore.*\(508\) 555-0199/ });
    expect(emergencyLink).toHaveAttribute("href", "tel:+15085550199");
    expect(within(listbox).getByText(/Authorized: Pat Mate \(First Mate\)/)).toBeInTheDocument();

    // Keyboard navigation: two ArrowDown presses select the second option (Kestrel), Enter opens it
    const options = within(listbox).getAllByRole("option");
    await user.keyboard("{ArrowDown}");
    expect(options[0]).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{ArrowDown}");
    expect(options[1]).toHaveAttribute("aria-selected", "true");
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("heading", { name: "Admin vessel detail" })).toBeInTheDocument();
    expect(screen.queryByRole("listbox", { name: /records/ })).not.toBeInTheDocument();

    // Ctrl+K moves focus to the one search box; Escape closes its list
    const box = screen.getByRole("combobox", { name: /^Search harbors, towns/ });
    await user.click(screen.getByRole("heading", { name: "Admin vessel detail" }));
    await user.keyboard("{Control>}k{/Control}");
    expect(box).toHaveFocus();
    expect(box).toHaveAttribute("aria-expanded", "true");
    await user.keyboard("{Escape}");
    expect(box).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("heading", { name: "Admin vessel detail" })).toBeInTheDocument();
  });

  it("runs the role-scoped quick action button from the one search box in the Console bar", async () => {
    server.use(
      http.get("*/api/v1/search", () =>
        HttpResponse.json({
          ...adminSearchFixture,
          vessels: [],
          moorings: [],
          slips: [],
          permits: [],
        }),
      ),
    );

    const { user } = renderShell("/console/users");
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    const input = await within(bar).findByRole("combobox", { name: /^Search harbors, towns/ });
    expect(within(bar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();

    // Meta+K moves focus to the box
    await user.keyboard("{Meta>}k{/Meta}");
    expect(input).toHaveFocus();

    await user.type(input, "Alice");
    const listbox = screen.getByRole("listbox", { name: /records/ });
    const quickBtn = await within(listbox).findByRole("button", { name: "Issue a permit" });
    expect(quickBtn).toHaveClass("bg-tideline-magenta");

    await user.click(quickBtn);
    expect(await screen.findByRole("heading", { name: "Issue permit page" })).toBeInTheDocument();
    expect(screen.queryByRole("listbox", { name: /records/ })).not.toBeInTheDocument();
    expect(input).toHaveValue("");
  });

  it("shows Customer quick actions for customer-scoped results and reports search errors inline", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Alice Marina" })),
      http.get("*/api/v1/search", ({ request }) => {
        const q = new URL(request.url).searchParams.get("q") ?? "";
        if (q === "fail") {
          return HttpResponse.json({ message: "Search unavailable" }, { status: 500 });
        }
        return HttpResponse.json({
          people: [],
          vessels: [
            {
              id: "33333333-3333-3333-3333-333333333333",
              name: "Secret Dinghy",
              typeName: "Kayak",
              lengthFt: 10,
              ownerName: "Alice Marina",
              to: "/account/vessels/33333333-3333-3333-3333-333333333333",
              quickAction: {
                id: "apply_with_vessel",
                label: "Apply for a permit",
                to: "/apply",
              },
            },
          ],
          moorings: [],
          slips: [],
          permits: [],
        });
      }),
    );

    const { user } = renderShell("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    await user.click(await within(bar).findByRole("button", { name: "Universal search" }));
    const dialog = await screen.findByRole("dialog", { name: "Universal search" });
    const input = within(dialog).getByRole("combobox");

    await user.type(input, "fail");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Could not search records.");

    await user.clear(input);
    await user.type(input, "Dinghy");
    const applyBtn = await within(dialog).findByRole("button", { name: "Apply for a permit" });
    await user.click(applyBtn);
    expect(await screen.findByRole("heading", { name: "Apply page" })).toBeInTheDocument();
  });

  it("works in the root Console bar for Superusers and reports record search errors inline", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({ ...defaultMe, role: "", realm: "platform", isPlatformAdmin: true, displayName: "Ops Super" }),
      ),
      http.get("*/api/v1/search", () => HttpResponse.json({ message: "Search unavailable" }, { status: 500 })),
    );
    const { user } = renderShell("/console/authorities", { apex: true });
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    const input = await within(bar).findByRole("combobox", { name: /^Search harbors, towns/ });
    expect(within(bar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();
    await user.type(input, "zzz");
    const listbox = screen.getByRole("listbox", { name: /records/ });
    expect(await within(listbox).findByText("Could not search records.")).toBeInTheDocument();
  });
});
