import { describe, it, expect, vi } from "vitest";
import { fireEvent, render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { Route, Routes, useParams } from "react-router";
import Municipality from "./Municipality";
import { AuthProvider } from "../auth/AuthProvider";
import { appHost } from "../lib/appBase";
import { ContextShell } from "../tenant/ContextShell";
import { TenantThemeProvider } from "../tenant/TenantThemeProvider";
import { currentSlug, syncContextFromLocation, useContextSlug } from "../tenant/context";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, defaultMe, defaultTenant } from "../test/server";
import { stubLocation } from "../test/stubLocation";

// MapLibre cannot start under jsdom. Stub the picker with a move button so tests can exercise location autosave.
vi.mock("../map/LocationPicker", () => ({
  DEFAULT_LOCATION: { centerLng: -70.5, centerLat: 42.3, zoom: 8 },
  LocationPicker: ({ onChange }: { onChange: (v: { centerLng: number; centerLat: number; zoom: number }) => void }) => (
    <div data-testid="location-picker">
      <button type="button" onClick={() => onChange({ centerLng: -70.18, centerLat: 42.05, zoom: 13 })}>
        Move harbor pin
      </button>
    </div>
  ),
}));

const detail = {
  id: "m1",
  slug: "ptown",
  name: "Provincetown Harbor",
  primaryColor: "#0ea5e9",
  createdAt: "2026-01-01T00:00:00Z",
  admins: [],
};

function workspaceFor(m: typeof detail & { town?: Record<string, unknown> }) {
  const town = m.town as { geoid?: string; name?: string; state?: string; website?: string | null } | undefined;
  return {
    authority: {
      name: m.name,
      slug: m.slug,
      active: true,
      isCustomer: true,
      tenantId: m.id,
      primaryColor: m.primaryColor,
      logoUrl: null,
      townGeoid: town?.geoid ?? null,
      townName: town?.name ?? null,
      state: town?.state ?? null,
      coastal: true,
      hidden: false,
      website: town?.website ?? null,
      researchStatus: "not_researched",
      needsReviewCount: 0,
      researchState: town?.geoid ? { townGeoid: town.geoid, slug: m.slug } : undefined,
    },
    municipality: m,
    approvedFacts: [],
    proposedFacts: [],
    fields: [],
    proposedFields: [],
    settings: {
      autoApproveEnabled: false,
      autoApproveThreshold: 0.9,
      updatedAt: "2026-12-09T00:00:00Z",
    },
    auditLog: [],
  };
}

describe("Municipality", () => {
  it("shows the Authority address, max-w-none layout, back link, and no Remove the link or Domains section", async () => {
    const m = {
      ...detail,
      town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
    };
    server.use(http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(m))));

    renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    expect(await screen.findByText(/Address:/)).toBeInTheDocument();
    expect(document.title).toContain("Authority");
    const breadcrumb = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(breadcrumb).getByRole("link", { name: "Authorities" })).toHaveAttribute("href", "/console/authorities");
    expect(breadcrumb.parentElement).toHaveClass("max-w-none");
    const link = screen.getByRole("link", { name: `${appHost()}/ptown` });
    expect(link).toHaveAttribute("href", "/ptown");
    expect(screen.queryByRole("heading", { name: "Domains" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove the link" })).not.toBeInTheDocument();
  });

  const ptown = { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma" };

  it("links the Authority to its town and saves the town website", async () => {
    let current: typeof detail & { town?: Record<string, unknown> } = { ...detail };
    const bodies: unknown[] = [];
    let searched = "";
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(current))),
      http.get("*/api/v1/admin/towns", ({ request }) => {
        searched = new URL(request.url).searchParams.get("q") ?? "";
        return HttpResponse.json([
          ptown,
          { geoid: "2500170605", name: "Truro", state: "MA", suggestedSlug: "truro-ma", municipalitySlug: "truro" },
        ]);
      }),
      http.put("*/api/v1/admin/tenants/m1/town", async ({ request }) => {
        const body = (await request.json()) as { townGeoid: string; website?: string };
        bodies.push(body);
        current = { ...detail, town: { ...ptown, website: body.website || null, municipalitySlug: "ptown" } };
        return HttpResponse.json(current);
      }),
    );

    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    expect(await screen.findByText("No town is linked.")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Town name"), "provincetown");
    await user.click(screen.getByRole("button", { name: "Search" }));
    expect(await screen.findByText("Truro, MA")).toBeInTheDocument();
    expect(searched).toBe("provincetown");
    expect(screen.getByText("Used by /truro")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link Truro, MA" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Link Provincetown, MA" }));
    expect(await screen.findByText("Provincetown, MA", { selector: "strong" })).toBeInTheDocument();
    expect(bodies[0]).toEqual({ townGeoid: "2500155500" });

    await user.type(screen.getByLabelText("Town website"), "https://www.provincetown-ma.gov");
    fireEvent.blur(screen.getByLabelText("Town website"));
    const websiteForm = screen.getByRole("form", { name: "Edit town website" });
    expect(await within(websiteForm).findByText("Saved ✓")).toBeInTheDocument();
    expect(bodies[1]).toEqual({ townGeoid: "2500155500", website: "https://www.provincetown-ma.gov" });
    expect(screen.queryByRole("button", { name: "Save website" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove the link" })).not.toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("blocks invalid town website format without losing the draft, shows server errors with Retry, and asks for 2 letters before a search", async () => {
    let putCalls = 0;
    let failNext = true;
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () =>
        HttpResponse.json(workspaceFor({ ...detail, town: { ...ptown, municipalitySlug: "ptown" } })),
      ),
      http.put("*/api/v1/admin/tenants/m1/town", async ({ request }) => {
        putCalls += 1;
        const body = (await request.json()) as { townGeoid: string; website?: string };
        if (failNext) {
          return HttpResponse.json(
            { message: "Enter the full address of the website, for example https://www.provincetown-ma.gov.", field: "website" },
            { status: 400 },
          );
        }
        return HttpResponse.json({ ...detail, town: { ...ptown, website: body.website || null, municipalitySlug: "ptown" } });
      }),
    );

    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    await user.type(await screen.findByLabelText("Town name"), "p");
    await user.click(screen.getByRole("button", { name: "Search" }));
    expect(await screen.findByText("Type at least 2 letters of the town's name.")).toBeInTheDocument();

    const websiteInput = screen.getByLabelText("Town website");
    await user.type(websiteInput, "provincetown");
    fireEvent.blur(websiteInput);
    expect(
      await screen.findByText("Enter the full address of the website, for example https://www.provincetown-ma.gov."),
    ).toBeInTheDocument();
    expect(websiteInput).toHaveValue("provincetown");
    expect(putCalls).toBe(0);

    await user.clear(websiteInput);
    await user.type(websiteInput, "https://www.provincetown-ma.gov");
    fireEvent.blur(websiteInput);
    const websiteForm = screen.getByRole("form", { name: "Edit town website" });
    expect(await within(websiteForm).findByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(putCalls).toBe(1);

    failNext = false;
    await user.click(within(websiteForm).getByRole("button", { name: "Retry" }));
    expect(await within(websiteForm).findByText("Saved ✓")).toBeInTheDocument();
    expect(putCalls).toBe(2);
  });

  it("autosaves branding fields, color picker, and harbor location with validation and retry", async () => {
    const patches: unknown[] = [];
    const locs: unknown[] = [];
    let failPatch = false;
    let failLoc = true;
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
      http.patch("*/api/v1/admin/tenants/m1", async ({ request }) => {
        const body = (await request.json()) as { name?: string; primaryColor?: string; logoUrl?: string };
        patches.push(body);
        if (failPatch) return HttpResponse.json({ message: "Server busy." }, { status: 500 });
        return HttpResponse.json({
          ...detail,
          name: body.name ?? detail.name,
          primaryColor: body.primaryColor ?? detail.primaryColor,
          ...(body.logoUrl ? { logoUrl: body.logoUrl } : {}),
        });
      }),
      http.put("*/api/v1/admin/tenants/m1/location", async ({ request }) => {
        const body = await request.json();
        locs.push(body);
        if (failLoc) return HttpResponse.json({ message: "Location error." }, { status: 500 });
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    const brandingForm = await screen.findByRole("form", { name: "Branding" });
    expect(screen.queryByRole("button", { name: "Save branding" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save location" })).not.toBeInTheDocument();
    expect(within(brandingForm).queryByLabelText("Logo URL (optional)")).not.toBeInTheDocument();

    const nameInput = within(brandingForm).getByLabelText("Name");
    await user.clear(nameInput);
    fireEvent.blur(nameInput);
    expect(within(brandingForm).getByText("Name is required.")).toBeInTheDocument();
    expect(patches).toHaveLength(0);

    await user.type(nameInput, "Provincetown Harbormaster");
    expect(await within(brandingForm).findByText("Saved ✓")).toBeInTheDocument();
    expect(patches[0]).toEqual({ name: "Provincetown Harbormaster", primaryColor: "#0ea5e9" });

    fireEvent.change(within(brandingForm).getByLabelText("Brand color"), { target: { value: "#0369a1" } });
    await waitFor(() => expect(patches).toHaveLength(2));
    expect(patches[1]).toEqual({ name: "Provincetown Harbormaster", primaryColor: "#0369a1" });

    failPatch = true;
    await user.clear(nameInput);
    await user.type(nameInput, "Provincetown Harbor Dept");
    fireEvent.blur(nameInput);
    expect(await within(brandingForm).findByText("Server busy.")).toBeInTheDocument();
    expect(nameInput).toHaveValue("Provincetown Harbor Dept");

    failPatch = false;
    await user.click(within(brandingForm).getByRole("button", { name: "Retry" }));
    expect(await within(brandingForm).findByText("Saved ✓")).toBeInTheDocument();
    expect(patches[3]).toEqual({
      name: "Provincetown Harbor Dept",
      primaryColor: "#0369a1",
    });

    const locSection = screen.getByRole("region", { name: "Harbor location" });
    await user.click(within(locSection).getByRole("button", { name: "Move harbor pin" }));
    expect(await within(locSection).findByText("Location error.")).toBeInTheDocument();
    expect(locs).toHaveLength(1);

    failLoc = false;
    await user.click(within(locSection).getByRole("button", { name: "Retry" }));
    expect(await within(locSection).findByText("Saved ✓")).toBeInTheDocument();
    expect(locs).toHaveLength(2);
    expect(locs[1]).toEqual({ centerLat: 42.05, centerLng: -70.18, zoom: 13 });
  });

  it("shows the server's message on a 409 and then marks the town as used", async () => {
    let taken = false;
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
      http.get("*/api/v1/admin/towns", () =>
        HttpResponse.json([taken ? { ...ptown, municipalitySlug: "other" } : ptown]),
      ),
      http.put("*/api/v1/admin/tenants/m1/town", () => {
        taken = true;
        return HttpResponse.json({ message: "That town is used by another municipality." }, { status: 409 });
      }),
    );
    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });
    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    await user.type(await screen.findByLabelText("Town name"), "provincetown");
    await user.click(screen.getByRole("button", { name: "Search" }));
    await user.click(await screen.findByRole("button", { name: "Link Provincetown, MA" }));
    expect(await screen.findByText("That town is used by another municipality.")).toBeInTheDocument();
    expect(await screen.findByText("Used by /other")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Link Provincetown, MA" })).not.toBeInTheDocument();
  });

  it("enables the Link button again after a network error", async () => {
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
      http.get("*/api/v1/admin/towns", () => HttpResponse.json([ptown])),
      http.put("*/api/v1/admin/tenants/m1/town", () => HttpResponse.error()),
    );
    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });
    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    await user.type(await screen.findByLabelText("Town name"), "provincetown");
    await user.click(screen.getByRole("button", { name: "Search" }));
    const link = await screen.findByRole("button", { name: "Link Provincetown, MA" });
    await user.click(link);
    await vi.waitFor(() => expect(screen.getByRole("button", { name: "Link Provincetown, MA" })).toBeEnabled());
  });

  it("does not count commas in the 2-letter check", async () => {
    server.use(http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))));
    const { user } = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });
    await user.click(await screen.findByRole("button", { name: /Authority details/ }));
    await user.type(await screen.findByLabelText("Town name"), ", ,");
    await user.click(screen.getByRole("button", { name: "Search" }));
    expect(await screen.findByText("Type at least 2 letters of the town's name.")).toBeInTheDocument();
  });

  describe("admins", () => {
    const superMe = { ...defaultMe, id: "s1", email: "ops@harbor.app", role: undefined, realm: "platform", isPlatformAdmin: true };
    const boss = { id: "a1", email: "boss@ptown.example", role: "admin", status: "active", emailVerified: true };
    const mount = () =>
      renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });

    it("lets a super user add himself as admin, then shows him in the list", async () => {
      let admins: unknown[] = [boss];
      const bodies: unknown[] = [];
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins } as typeof detail)),
        ),
        http.get("*/api/v1/admin/tenants/by-slug/ptown", () => HttpResponse.json({ ...detail, admins })),
        http.post("*/api/v1/admin/users", async ({ request }) => {
          const body = (await request.json()) as { email: string };
          bodies.push(body);
          const added = { id: "a2", email: body.email, role: "admin", status: "active", emailVerified: true };
          admins = [...admins, added];
          return HttpResponse.json(added);
        }),
      );
      const { user } = mount();
      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("boss@ptown.example")).toBeInTheDocument();
      await user.click(await screen.findByRole("button", { name: "Add me as admin" }));
      expect(await screen.findByText("ops@harbor.app")).toBeInTheDocument();
      expect(bodies).toEqual([{ email: "ops@harbor.app", tenantSlug: "ptown" }]);
      expect(screen.queryByRole("button", { name: "Add me as admin" })).not.toBeInTheDocument();
      expect(screen.getByLabelText("Give admin access (email)")).toBeInTheDocument();
    });

    it("hides the button when the super user is already an admin of the town", async () => {
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins: [boss, { ...boss, id: "a2", email: "OPS@harbor.app" }] } as typeof detail)),
        ),
      );
      const { user } = mount();
      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("OPS@harbor.app")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Add me as admin" })).not.toBeInTheDocument();
    });

    it("shows the button again when the super user's admin record is deactivated", async () => {
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins: [{ ...boss, email: "ops@harbor.app", status: "deactivated" }] } as typeof detail)),
        ),
      );
      const { user } = mount();
      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByRole("button", { name: "Add me as admin" })).toBeInTheDocument();
    });

    it("links each admin email to /<slug>/console/users/<id>, preserves status/empty state, wraps long emails, and guards missing id or slug", async () => {
      const longEmail = "very.long.harbormaster.administrator.name@provincetown-harbor-department.example";
      const admins = [
        boss,
        { id: "a2", email: longEmail, role: "admin", status: "invited", emailVerified: false },
        { id: "", email: "missing-id@ptown.example", role: "admin", status: "active", emailVerified: true },
      ];
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins } as typeof detail)),
        ),
      );

      const { assign } = stubLocation();
      const first = mount();
      await first.user.click(await screen.findByRole("button", { name: /Authority details/ }));

      const bossLink = await screen.findByRole("link", { name: "boss@ptown.example" });
      expect(bossLink).toHaveAttribute("href", "/ptown/console/users/a1");
      expect(bossLink.closest("li")).toHaveTextContent("active · verified");
      expect(bossLink.closest("li")).toHaveClass("flex-wrap");

      const longLink = screen.getByRole("link", { name: longEmail });
      expect(longLink).toHaveAttribute("href", "/ptown/console/users/a2");
      expect(longLink).toHaveClass("min-w-0", "max-w-full", "break-all");
      expect(longLink.closest("li")).toHaveTextContent("invited · unverified");

      // Missing admin id falls back cleanly to text instead of a broken link.
      expect(screen.getByText("missing-id@ptown.example")).toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "missing-id@ptown.example" })).not.toBeInTheDocument();

      // Plain click invokes ContextLink / switchContext (assign outside ContextShell).
      await first.user.click(bossLink);
      expect(assign).toHaveBeenCalledWith("/ptown/console/users/a1");
      first.unmount();

      // Missing municipality slug guards cleanly and preserves the empty state when admins is empty.
      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, slug: "", admins: [boss] } as typeof detail)),
        ),
      );
      const noSlugRender = mount();
      await noSlugRender.user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("boss@ptown.example")).toBeInTheDocument();
      expect(screen.queryByRole("link", { name: "boss@ptown.example" })).not.toBeInTheDocument();
      noSlugRender.unmount();

      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins: [] } as typeof detail)),
        ),
      );
      const emptyRender = mount();
      await emptyRender.user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("No admins yet.")).toBeInTheDocument();
    });

    it("switches context from the platform console to /<slug>/console/users/<id> inside ContextShell without a document load", async () => {
      function PersonRouteProbe() {
        const { id = "" } = useParams();
        const slug = useContextSlug();
        return <div data-testid="person-target">{`${slug ?? "root"}:${id}`}</div>;
      }

      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor({ ...detail, admins: [boss] } as typeof detail)),
        ),
        http.get("*/ptown/api/v1/tenant", () =>
          HttpResponse.json({ ...defaultTenant, slug: "ptown", name: "Provincetown Harbor" }),
        ),
        http.get("*/ptown/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, isPlatformAdmin: true })),
        http.get("*/ptown/api/v1/auth/memberships", () =>
          HttpResponse.json({ identity: { displayName: "", email: "" }, municipalities: [], isPlatformAdmin: true }),
        ),
      );

      window.history.replaceState(null, "", "/console/authorities/ptown");
      syncContextFromLocation();
      const realLocation = window.location;
      const assign = vi.fn();
      const replace = vi.fn();
      const locationProxy = new Proxy(realLocation, {
        get(target, prop) {
          if (prop === "assign") return assign;
          if (prop === "replace") return replace;
          const v = Reflect.get(target, prop, target);
          return typeof v === "function" ? v.bind(target) : v;
        },
      });
      Object.defineProperty(window, "location", { value: locationProxy, writable: true, configurable: true });
      const user = userEvent.setup();

      try {
        render(
          <ContextShell>
            <TenantThemeProvider>
              <AuthProvider>
                <Routes>
                  <Route path="/console/authorities/:slug" element={<Municipality />} />
                  <Route path="/console/users/:id" element={<PersonRouteProbe />} />
                </Routes>
              </AuthProvider>
            </TenantThemeProvider>
          </ContextShell>,
        );

        expect(currentSlug()).toBeNull();
        await user.click(await screen.findByRole("button", { name: /Authority details/ }));
        const bossLink = await screen.findByRole("link", { name: "boss@ptown.example" });
        expect(bossLink).toHaveAttribute("href", "/ptown/console/users/a1");

        await user.click(bossLink);

        expect(await screen.findByTestId("person-target")).toHaveTextContent("ptown:a1");
        expect(window.location.pathname).toBe("/ptown/console/users/a1");
        expect(currentSlug()).toBe("ptown");
        expect(assign).not.toHaveBeenCalled();
        expect(replace).not.toHaveBeenCalled();
      } finally {
        Object.defineProperty(window, "location", { value: realLocation, writable: true, configurable: true });
      }
    });
  });

  describe("research again and tracked sources", () => {
    const superMe = { ...defaultMe, id: "s1", email: "ops@harbor.app", role: undefined, realm: "platform", isPlatformAdmin: true };
    const mount = () =>
      renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });

    it("queues research again from the header and refreshes tracked sources", async () => {
      let postCount = 0;
      let sourcesRequests = 0;
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(
            workspaceFor({
              ...detail,
              town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
            }),
          ),
        ),
        http.post("*/api/v1/admin/authorities/ptown/research-again", () => {
          postCount += 1;
          return HttpResponse.json({
            townGeoid: "2500155500",
            slug: "ptown",
            researchRequestedAt: "2026-12-09T10:00:00Z",
          });
        }),
        http.get("*/api/v1/admin/authorities/ptown/sources", () => {
          sourcesRequests += 1;
          return HttpResponse.json({
            townGeoid: "2500155500",
            state: {
              townGeoid: "2500155500",
              slug: "ptown",
              sourceChangedAt: "2026-12-09T09:00:00Z",
              sourceChangeReason: "Source content changed",
              researchRequestedAt: postCount > 0 ? "2026-12-09T10:00:00Z" : null,
            },
            sources: [
              {
                url: "https://www.provincetown-ma.gov/harbor",
                format: "html",
                contentType: "text/html",
                lastStatus: 200,
                lastCheckedAt: "2026-12-09T09:00:00Z",
                errorCount: 0,
                factCount: 4,
              },
              {
                url: "https://www.provincetown-ma.gov/fees.pdf",
                format: "pdf",
                contentType: "application/pdf",
                lastStatus: 404,
                lastCheckedAt: "2026-12-09T09:05:00Z",
                errorCount: 2,
                lastError: "HTTP 404",
                factCount: 1,
              },
            ],
          });
        }),
      );

      const { user } = mount();
      const researchBtn = await screen.findByRole("button", { name: "Research again" });
      expect(sourcesRequests).toBe(0);

      const toggle = screen.getByRole("button", { name: /Tracked sources/ });
      expect(toggle).toHaveAttribute("aria-expanded", "false");
      await user.click(toggle);
      expect(toggle).toHaveAttribute("aria-expanded", "true");

      expect(await screen.findByText("https://www.provincetown-ma.gov/harbor")).toBeInTheDocument();
      expect(screen.getByText("https://www.provincetown-ma.gov/fees.pdf")).toBeInTheDocument();
      expect(screen.getByText("HTML")).toBeInTheDocument();
      expect(screen.getByText("PDF")).toBeInTheDocument();
      expect(screen.getByText("200")).toBeInTheDocument();
      expect(screen.getByText("404")).toBeInTheDocument();
      expect(screen.getByText("HTTP 404")).toBeInTheDocument();
      expect(screen.getByText("Source content changed")).toBeInTheDocument();
      expect(sourcesRequests).toBe(1);

      await user.click(researchBtn);
      expect(await screen.findByText("Authority queued for research.")).toBeInTheDocument();
      expect(postCount).toBe(1);
      await waitFor(() => expect(sourcesRequests).toBe(2));
      expect(document.querySelectorAll("form form")).toHaveLength(0);
    });

    it("shows loading, empty, and retryable error states in the Tracked sources drawer", async () => {
      let failSources = true;
      let releaseLoad!: () => void;
      const slowFirst = new Promise<void>((resolve) => {
        releaseLoad = resolve;
      });
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
        http.get("*/api/v1/admin/authorities/ptown/sources", async () => {
          if (failSources) {
            await slowFirst;
            return HttpResponse.json({ message: "Sources unavailable." }, { status: 500 });
          }
          return HttpResponse.json({
            townGeoid: null,
            state: { slug: "ptown" },
            sources: [],
          });
        }),
      );

      const { user } = mount();
      await user.click(await screen.findByRole("button", { name: /Tracked sources/ }));
      expect(screen.getByText("Loading tracked sources…")).toBeInTheDocument();
      releaseLoad();

      expect(await screen.findByText("Sources unavailable.")).toBeInTheDocument();
      failSources = false;
      const sourcesRegion = screen.getByRole("region", { name: "Tracked sources" });
      await user.click(within(sourcesRegion).getByRole("button", { name: "Retry" }));
      expect(await screen.findByText("No tracked sources yet.")).toBeInTheDocument();
    });

    it("surfaces server error on 403/409 from Research again and hides controls from non-superusers", async () => {
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(superMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
        http.post("*/api/v1/admin/authorities/ptown/research-again", () =>
          HttpResponse.json({ message: "Forbidden." }, { status: 403 }),
        ),
      );
      const { user } = mount();
      await user.click(await screen.findByRole("button", { name: "Research again" }));
      expect(await screen.findByText("Forbidden.")).toBeInTheDocument();

      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(defaultMe)),
        http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(detail))),
      );
      mount();
      await waitFor(() => expect(screen.getAllByText(/Address:/).length).toBeGreaterThanOrEqual(2));
      expect(screen.getAllByRole("button", { name: "Research again" })).toHaveLength(1);
    });
  });

  describe("authority logo", () => {
    const approvedLogo = {
      id: "logo-app-1",
      townGeoid: "2500155500",
      state: "approved",
      contentType: "image/png",
      byteSize: 2048,
      sha256: "a".repeat(64),
      width: 120,
      height: 80,
      url: "/api/v1/authorities/ptown/logo?v=aaaaaaaaaaaa",
      previewUrl: "/api/v1/admin/authorities/ptown/logos/logo-app-1/file",
      proposerName: "ops@harbor.app",
      createdAt: "2026-12-09T00:00:00Z",
    };

    it("uploads, surfaces inline field errors, replaces, and removes a customer Authority logo without nested forms", async () => {
      const m = {
        ...detail,
        town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
      };
      let logoState: { approved?: typeof approvedLogo; proposed?: typeof approvedLogo } = {};
      let failUpload = true;

      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json({ ...workspaceFor(m), logo: logoState }),
        ),
        http.post("*/api/v1/admin/authorities/ptown/logo", () => {
          if (failUpload) {
            return HttpResponse.json(
              { message: "SVG files cannot contain <script>.", field: "file" },
              { status: 400 },
            );
          }
          logoState = { approved: approvedLogo };
          return HttpResponse.json(logoState);
        }),
        http.delete("*/api/v1/admin/authorities/ptown/logo", () => {
          logoState = {};
          return HttpResponse.json(logoState);
        }),
      );

      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });

      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      const logoRegion = await screen.findByRole("region", { name: "Authority Logo" });
      expect(within(logoRegion).getByText("No approved logo yet.")).toBeInTheDocument();
      expect(screen.queryByLabelText("Logo URL (optional)")).not.toBeInTheDocument();

      const fileInput = within(logoRegion).getByLabelText("Upload Authority logo") as HTMLInputElement;

      // Empty file is rejected inline without hitting server.
      await user.upload(fileInput, new File([], "empty.png", { type: "image/png" }));
      expect(await within(logoRegion).findByText("Choose a logo file. The file is empty.")).toBeInTheDocument();

      // Oversized file (> 2 MB) is rejected inline before hitting server.
      await user.upload(
        fileInput,
        new File([new Uint8Array(2 * 1024 * 1024 + 1)], "huge.png", { type: "image/png" }),
      );
      expect(await within(logoRegion).findByText("Logo file must be 2 MB or smaller.")).toBeInTheDocument();

      // Server 400 error on malicious SVG shows inline under the file control.
      await user.upload(
        fileInput,
        new File(["<svg><script>alert(1)</script></svg>"], "evil.svg", { type: "image/svg+xml" }),
      );
      expect(await within(logoRegion).findByText("SVG files cannot contain <script>.")).toBeInTheDocument();

      // Valid PNG upload succeeds and renders approved preview + Replace + Remove.
      failUpload = false;
      await user.upload(
        fileInput,
        new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "seal.png", { type: "image/png" }),
      );
      const img = await within(logoRegion).findByRole("img", { name: "Provincetown Harbor approved logo" });
      expect(img).toHaveAttribute("src", "/api/v1/authorities/ptown/logo?v=aaaaaaaaaaaa");
      expect(within(logoRegion).getByText("PNG · 120×80 · 2 KB")).toBeInTheDocument();
      expect(within(logoRegion).getByRole("button", { name: "Replace logo" })).toBeInTheDocument();

      // Server 413 response on replace shows inline size error.
      server.use(
        http.post("*/api/v1/admin/authorities/ptown/logo", () =>
          HttpResponse.json({ message: "Too big." }, { status: 413 }),
        ),
      );
      await user.upload(
        fileInput,
        new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "seal2.png", { type: "image/png" }),
      );
      expect(await within(logoRegion).findByText("Logo file must be 2 MB or smaller.")).toBeInTheDocument();

      // Removing logo clears approved state.
      await user.click(within(logoRegion).getByRole("button", { name: "Remove logo" }));
      expect(await within(logoRegion).findByText("No approved logo yet.")).toBeInTheDocument();
      expect(document.querySelectorAll("form form")).toHaveLength(0);
    });

    it("previews, approves, and rejects a proposed logo on a non-customer Authority", async () => {
      const proposed = {
        id: "logo-prop-1",
        townGeoid: "2500174385",
        state: "proposed",
        contentType: "image/svg+xml",
        byteSize: 512,
        sha256: "b".repeat(64),
        width: 100,
        height: 40,
        url: "",
        previewUrl: "/api/v1/admin/authorities/wellfleet-ma/logos/logo-prop-1/file",
        sourceUrl: "https://www.wellfleet-ma.gov/harbor",
        sourceKind: "official",
        proposerName: "Research bot (API key)",
        createdAt: "2026-12-09T00:00:00Z",
      };
      let logoState: { approved?: Record<string, unknown>; proposed?: typeof proposed } = { proposed };
      const decisions: unknown[] = [];

      server.use(
        http.get("*/api/v1/admin/authorities/wellfleet-ma/research", () =>
          HttpResponse.json({
            authority: {
              name: "Wellfleet",
              slug: "wellfleet-ma",
              active: false,
              isCustomer: false,
              townGeoid: "2500174385",
              townName: "Wellfleet",
              state: "MA",
              coastal: true,
              hidden: false,
              website: "https://www.wellfleet-ma.gov",
              researchStatus: "up_to_date",
              needsReviewCount: 0,
            },
            municipality: null,
            logo: logoState,
            approvedFacts: [],
            proposedFacts: [],
            fields: [],
            proposedFields: [],
            settings: { autoApproveEnabled: false, autoApproveThreshold: 0.9, updatedAt: "2026-12-09T00:00:00Z" },
            auditLog: [],
          }),
        ),
        http.post("*/api/v1/admin/authorities/wellfleet-ma/logo/decision", async ({ request }) => {
          const body = (await request.json()) as { decision: string };
          decisions.push(body);
          if (body.decision === "approve") {
            logoState = {
              approved: {
                ...proposed,
                state: "approved",
                url: "/api/v1/authorities/wellfleet-ma/logo?v=bbbbbbbbbbbb",
              },
            };
          } else {
            logoState = { approved: logoState.approved };
          }
          return HttpResponse.json(logoState);
        }),
      );

      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/wellfleet-ma",
        path: "/console/authorities/:slug",
        apex: true,
      });

      const detailsBtn = await screen.findByRole("button", { name: /Authority details/ });
      expect(within(detailsBtn).getByText("Pending logo")).toBeInTheDocument();
      await user.click(detailsBtn);

      const logoRegion = await screen.findByRole("region", { name: "Authority Logo" });
      const proposedImg = within(logoRegion).getByRole("img", { name: "Wellfleet proposed logo" });
      expect(proposedImg).toHaveAttribute("src", "/api/v1/admin/authorities/wellfleet-ma/logos/logo-prop-1/file");
      expect(within(logoRegion).getByText("Proposed by Research bot (API key)")).toBeInTheDocument();
      expect(within(logoRegion).getByRole("link", { name: /Source/ })).toHaveAttribute(
        "href",
        "https://www.wellfleet-ma.gov/harbor",
      );

      await user.click(within(logoRegion).getByRole("button", { name: "Approve" }));
      const approvedImg = await within(logoRegion).findByRole("img", { name: "Wellfleet approved logo" });
      expect(approvedImg).toHaveAttribute("src", "/api/v1/authorities/wellfleet-ma/logo?v=bbbbbbbbbbbb");
      expect(decisions[0]).toEqual({ decision: "approve" });
      expect(document.querySelectorAll("form form")).toHaveLength(0);
    });

    it("rejects a proposed logo while keeping any approved logo, and handles unlinked customer Authorities", async () => {
      const proposed = {
        id: "logo-prop-2",
        townGeoid: "2500155500",
        state: "proposed",
        contentType: "image/webp",
        byteSize: 1_500_000,
        sha256: "c".repeat(64),
        width: 64,
        height: 64,
        url: "",
        previewUrl: "/api/v1/admin/authorities/ptown/logos/logo-prop-2/file",
        proposerName: "Research bot (API key)",
        createdAt: "2026-12-09T00:00:00Z",
      };
      const approvedJpeg = {
        ...approvedLogo,
        contentType: "image/jpeg",
        byteSize: 1_200_000,
        sourceUrl: "https://www.provincetown-ma.gov/harbor",
      };
      let logoState: { approved?: typeof approvedJpeg; proposed?: typeof proposed } = {
        approved: approvedJpeg,
        proposed,
      };
      const m = {
        ...detail,
        town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
      };

      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json({ ...workspaceFor(m), logo: logoState }),
        ),
        http.post("*/api/v1/admin/authorities/ptown/logo/decision", async () => {
          logoState = { approved: approvedJpeg };
          return HttpResponse.json(logoState);
        }),
      );

      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });

      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      const logoRegion = await screen.findByRole("region", { name: "Authority Logo" });
      expect(within(logoRegion).getByText("JPEG · 120×80 · 1.1 MB")).toBeInTheDocument();
      expect(within(logoRegion).getByText("WebP · 64×64 · 1.4 MB")).toBeInTheDocument();
      expect(within(logoRegion).getByRole("link", { name: /Source/ })).toHaveAttribute(
        "href",
        "https://www.provincetown-ma.gov/harbor",
      );
      await user.click(within(logoRegion).getByRole("button", { name: "Reject" }));
      await waitFor(() => {
        expect(within(logoRegion).queryByRole("img", { name: "Provincetown Harbor proposed logo" })).not.toBeInTheDocument();
      });
      expect(within(logoRegion).getByRole("img", { name: "Provincetown Harbor approved logo" })).toBeInTheDocument();
    });

    it("prompts to link a town before managing logos on an unlinked customer Authority", async () => {
      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor(detail)),
        ),
      );
      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });
      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("Link this Authority to a town to upload or manage its logo.")).toBeInTheDocument();
    });
  });

  describe("Tier and features configuration", () => {
    it("displays default free tier in the header and saves tier, per-transaction fee, and feature overrides without nested forms", async () => {
      let current = {
        ...detail,
        tier: "free" as "free" | "standard" | "custom",
        transactionFeeCents: 100,
        features: {
          chart: true,
          townSheet: true,
          messaging: true,
          waitlists: true,
          permits: true,
        },
        town: {
          geoid: "2500155500",
          name: "Provincetown",
          state: "MA",
          suggestedSlug: "provincetown-ma",
          municipalitySlug: "ptown",
        },
      };
      let lastPatchBody: Record<string, unknown> | null = null;

      server.use(
        http.get("*/api/v1/admin/authorities/ptown/research", () =>
          HttpResponse.json(workspaceFor(current)),
        ),
        http.patch("*/api/v1/admin/tenants/m1", async ({ request }) => {
          const body = (await request.json()) as Record<string, unknown>;
          lastPatchBody = body;
          if (typeof body.transactionFeeCents === "number" && body.transactionFeeCents === 99999) {
            return HttpResponse.json(
              { message: "Fee exceeds cap.", field: "transactionFeeCents" },
              { status: 400 },
            );
          }
          current = {
            ...current,
            name: typeof body.name === "string" ? body.name : current.name,
            primaryColor:
              typeof body.primaryColor === "string" ? body.primaryColor : current.primaryColor,
            tier: (body.tier as "free" | "standard" | "custom") ?? current.tier,
            transactionFeeCents:
              typeof body.transactionFeeCents === "number"
                ? body.transactionFeeCents
                : current.transactionFeeCents,
            features: (body.features as typeof current.features) ?? current.features,
          };
          return HttpResponse.json(current);
        }),
      );

      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/ptown",
        path: "/console/authorities/:slug",
        apex: true,
      });

      expect(await screen.findByText("Free · $1.00 / tx")).toBeInTheDocument();

      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByRole("heading", { name: "Tier and features" })).toBeInTheDocument();
      expect(document.querySelectorAll("form form")).toHaveLength(0);

      const feeInput = screen.getByLabelText("Per-transaction fee ($)");
      await user.clear(feeInput);
      await user.type(feeInput, "abc");
      await user.click(screen.getByRole("button", { name: "Save tier and features" }));
      expect(await screen.findByText("Enter a non-negative dollar amount.")).toBeInTheDocument();
      expect(lastPatchBody).toBeNull();

      await user.clear(feeInput);
      await user.type(feeInput, "25000000.00");
      await user.click(screen.getByRole("button", { name: "Save tier and features" }));
      expect(await screen.findByText("Enter a fee up to $21,474,836.47.")).toBeInTheDocument();
      expect(lastPatchBody).toBeNull();

      await user.clear(feeInput);
      await user.type(feeInput, "999.99");
      await user.click(screen.getByRole("button", { name: "Save tier and features" }));
      expect(await screen.findByText("Fee exceeds cap.")).toBeInTheDocument();

      await user.selectOptions(screen.getByLabelText("Tier"), "standard");
      await user.clear(feeInput);
      await user.type(feeInput, "2.50");
      await user.click(screen.getByRole("checkbox", { name: "Permits" }));

      // Trigger branding autosave so `municipality` refreshes while Tier edits are unsaved.
      const brandingForm = screen.getByRole("form", { name: "Branding" });
      const brandName = within(brandingForm).getByLabelText("Name");
      await user.clear(brandName);
      await user.type(brandName, "Provincetown Harbormaster");
      fireEvent.blur(brandName);
      expect(await within(brandingForm).findByText("Saved ✓")).toBeInTheDocument();
      expect(screen.getByLabelText("Tier")).toHaveValue("standard");
      expect(feeInput).toHaveValue("2.50");
      expect(screen.getByRole("checkbox", { name: "Permits" })).not.toBeChecked();

      await user.click(screen.getByRole("button", { name: "Save tier and features" }));

      await waitFor(() => {
        expect(lastPatchBody).toEqual({
          tier: "standard",
          transactionFeeCents: 250,
          features: {
            chart: true,
            townSheet: true,
            messaging: true,
            waitlists: true,
            permits: false,
          },
        });
      });

      const tierForm = screen
        .getByRole("button", { name: "Save tier and features" })
        .closest("form")!;
      expect(await within(tierForm).findByText("Saved ✓")).toBeInTheDocument();
      expect(await screen.findByText("Standard · $2.50 / tx")).toBeInTheDocument();
    });

    it("shows the free tier summary for non-activated listed towns", async () => {
      const ws = {
        ...workspaceFor(detail),
        authority: {
          name: "Wellfleet",
          slug: "wellfleet-ma",
          active: false,
          isCustomer: false,
          tenantId: null,
          primaryColor: null,
          logoUrl: null,
          townGeoid: "2500174385",
          townName: "Wellfleet",
          state: "MA",
          coastal: true,
          hidden: false,
          website: "https://www.wellfleet-ma.gov",
          tier: "free" as const,
          transactionFeeCents: 100,
          features: {
            chart: true,
            townSheet: true,
            messaging: false,
            waitlists: false,
            permits: false,
          },
          researchStatus: "not_researched" as const,
          needsReviewCount: 0,
        },
        municipality: null,
      };
      server.use(
        http.get("*/api/v1/admin/authorities/wellfleet-ma/research", () => HttpResponse.json(ws)),
      );

      const { user } = renderWithProviders(<Municipality />, {
        route: "/console/authorities/wellfleet-ma",
        path: "/console/authorities/:slug",
        apex: true,
      });

      expect(await screen.findByText("Free · $1.00 / tx")).toBeInTheDocument();
      await user.click(await screen.findByRole("button", { name: /Authority details/ }));
      expect(await screen.findByText("Free tier · $1.00 per transaction")).toBeInTheDocument();
      expect(
        screen.getByText(
          "Chart and TownSheet are active. Activate this Authority to enable permits and customize tier, fee, and features.",
        ),
      ).toBeInTheDocument();
    });
  });

  it("applies Tideline surfaces, StateGlyph badges, Geist Mono metadata, and responsive 1440 px / 390 px layout", async () => {
    const m = {
      ...detail,
      town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
    };
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({ ...defaultMe, id: "s1", email: "ops@harbor.app", realm: "platform", isPlatformAdmin: true }),
      ),
      http.get("*/api/v1/admin/authorities/ptown/research", () => HttpResponse.json(workspaceFor(m))),
      http.get("*/api/v1/admin/authorities/ptown/sources", () =>
        HttpResponse.json({
          townGeoid: "2500155500",
          state: { townGeoid: "2500155500", slug: "ptown" },
          sources: [
            { url: "https://www.provincetown-ma.gov/pending", format: "html", errorCount: 0, factCount: 1, lastCheckedAt: "2026-12-09T09:00:00Z" },
            { url: "https://www.provincetown-ma.gov/err", format: "html", lastError: "Timeout", errorCount: 1, factCount: 0, lastCheckedAt: "2026-12-09T09:00:00Z" },
          ],
        }),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<Municipality />, {
          route: "/console/authorities/ptown",
          path: "/console/authorities/:slug",
          apex: true,
        });

        const heading = await screen.findByRole("heading", { level: 1, name: "Provincetown Harbor" });
        const surface = heading.closest(".tideline-surface");
        expect(surface).not.toBeNull();
        expect(surface).toHaveClass("tideline-type");

        const researchBtn = screen.getByRole("button", { name: "Research again" });
        expect(researchBtn).toHaveClass("bg-tideline-paper!");
        expect(researchBtn).not.toHaveClass("bg-tideline-magenta!");
        expect(researchBtn.closest("div.shrink-0")).toHaveClass("max-w-full");

        const openChartLink = screen.getByRole("link", { name: "Open town chart →" });
        expect(openChartLink).toHaveClass("bg-tideline-paper", "border-tideline-line");

        expect(screen.getByText("ptown")).toHaveClass("tideline-mono");
        expect(screen.getByText("GEOID: 2500155500")).toHaveClass("tideline-mono");

        // Open Tracked sources on desktop pass to exercise Pending and Error status glyphs.
        if (width === 1440) {
          await view.user.click(screen.getByRole("button", { name: /Tracked sources/ }));
          expect(await screen.findByText("Pending")).toBeInTheDocument();
          expect(screen.getByText("Error")).toBeInTheDocument();
          expect(screen.getByText("Timeout")).toBeInTheDocument();
        }
        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });

  it("shows the approved Authority Logo in TownSheetPreview and omits unapproved or missing logos", async () => {
    const m = {
      ...detail,
      town: { geoid: "2500155500", name: "Provincetown", state: "MA", suggestedSlug: "provincetown-ma", municipalitySlug: "ptown" },
    };
    const approvedUrl = "/api/v1/authorities/ptown/logo?v=aaaaaaaaaaaa";
    const baseWs = workspaceFor(m);
    let currentLogoUrl: string | null = approvedUrl;
    server.use(
      http.get("*/api/v1/admin/authorities/ptown/research", () =>
        HttpResponse.json({
          ...baseWs,
          authority: { ...baseWs.authority, logoUrl: currentLogoUrl },
          logo: currentLogoUrl
            ? {
                approved: {
                  id: "logo-app-1",
                  townGeoid: "2500155500",
                  state: "approved",
                  contentType: "image/png",
                  byteSize: 1024,
                  sha256: "a".repeat(64),
                  width: 120,
                  height: 80,
                  url: currentLogoUrl,
                  previewUrl: "/api/v1/admin/authorities/ptown/logos/logo-app-1/file",
                  proposerName: "Test",
                  createdAt: "2026-12-09T10:00:00Z",
                },
              }
            : {},
        }),
      ),
      http.get("*/api/v1/admin/authorities/ptown/sources", () =>
        HttpResponse.json({ state: { townGeoid: "2500155500", slug: "ptown" }, sources: [] }),
      ),
    );

    const view = renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    const preview = await screen.findByRole("region", { name: "Town Sheet preview" });
    expect(within(preview).getByRole("img", { name: "Provincetown Harbor logo" })).toHaveAttribute("src", approvedUrl);
    expect(within(preview).getByRole("link", { name: "Request a mooring" })).toHaveClass("bg-tideline-magenta");
    view.unmount();

    currentLogoUrl = "https://evil.example/unvalidated.png";
    renderWithProviders(<Municipality />, {
      route: "/console/authorities/ptown",
      path: "/console/authorities/:slug",
      apex: true,
    });

    const fallbackPreview = await screen.findByRole("region", { name: "Town Sheet preview" });
    expect(within(fallbackPreview).queryByRole("img")).not.toBeInTheDocument();
  });
});
