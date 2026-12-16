import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import type { components } from "@harbor/core";
import AdminUsers from "./AdminUsers";
import SendSelectedInvoicesPage from "../invoice/SendSelectedInvoicesPage";
import PersonPage from "../people/PersonPage";
import { resolveReturnTo } from "../lib/indexUrlState";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

type PeopleDirectoryItem = components["schemas"]["PeopleDirectoryItem"];
type DirectoryPageMeta = components["schemas"]["DirectoryPageMeta"];

const API = `${window.location.origin}/provincetown/api/v1`;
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

function makeItem(overrides: Partial<PeopleDirectoryItem> & { id: string }): PeopleDirectoryItem {
  return {
    identityId: `ident-${overrides.id}`,
    kind: "individual",
    displayName: "Person Name",
    email: `${overrides.id}@provincetown.example`,
    emailVerified: true,
    phone: null,
    role: "user",
    status: "active",
    hasAccount: true,
    vesselCount: 0,
    balanceCents: 0,
    hasBillingHistory: false,
    holds: [],
    customerSince: "2026-01-15T12:00:00Z",
    mailingAddress: null,
    residency: null,
    preferredContact: null,
    photoUpdatedAt: null,
    twoFactorKinds: [],
    ...overrides,
  };
}

const anAdmin = makeItem({
  id: "u1",
  email: "harbor@provincetown.example",
  role: "admin",
  status: "active",
  displayName: "Harbor Admin",
  emailVerified: true,
  vesselCount: 0,
});

const aBoater = makeItem({
  id: "u3",
  email: "boater@provincetown.example",
  role: "user",
  status: "active",
  displayName: "Boater Bob",
  emailVerified: true,
  vesselCount: 2,
  balanceCents: 0,
  hasBillingHistory: true,
  holds: [
    {
      id: "perm-1",
      kind: "permit",
      label: "P-114",
      permitTypeName: "Mooring permit",
      locationLabel: "M-114",
      href: "/console/permits/P-114",
    },
  ],
});

function installDirectoryHandlers(
  getPeople: () => PeopleDirectoryItem[],
  options: {
    captureQueries?: URLSearchParams[];
    prefs?: components["schemas"]["TablePreferenceRecord"][];
  } = {},
) {
  server.use(
    http.get(`${API}/admin/table-preferences`, () =>
      HttpResponse.json({ items: options.prefs ?? [] }),
    ),
    http.put(`${API}/admin/table-preferences/:listKey`, async ({ params, request }) => {
      const body = (await request.json()) as components["schemas"]["TablePreferenceInput"];
      return HttpResponse.json({
        listKey: String(params.listKey),
        schemaVersion: body.schemaVersion,
        columns: body.columns,
        density: body.density,
        activeView: body.activeView,
        savedViews: body.savedViews,
        updatedAt: "2026-12-14T12:00:00Z",
      });
    }),
    http.delete(`${API}/admin/table-preferences/:listKey`, () => new HttpResponse(null, { status: 204 })),
    http.get(`${API}/admin/people/directory`, ({ request }) => {
      const url = new URL(request.url);
      options.captureQueries?.push(url.searchParams);

      const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
      const view = url.searchParams.get("view") ?? "all";
      const holds = url.searchParams.get("holds") ?? "";
      const account = url.searchParams.get("account") ?? "";
      const kind = url.searchParams.get("kind") ?? "";
      const residency = url.searchParams.get("residency") ?? "";
      const sort = url.searchParams.get("sort") ?? "name";
      const dir = url.searchParams.get("dir") ?? "asc";
      const page = Math.max(1, Number(url.searchParams.get("page") ?? "1"));
      const pageSize = Math.max(1, Number(url.searchParams.get("pageSize") ?? "25"));

      const all = getPeople();
      const baseFiltered = all.filter((p) => {
        if (q) {
          const hay = [p.displayName ?? "", p.email, p.phone ?? ""].join(" ").toLowerCase();
          if (!hay.includes(q)) return false;
        }
        if (kind === "organization") return false;
        if (residency && residency !== "unknown") return false;
        if (account === "active" && p.status !== "active") return false;
        if (account === "deactivated" && p.status !== "deactivated") return false;
        if (account === "no_account" && p.hasAccount) return false;
        if (account === "staff" && p.role !== "admin") return false;
        const hasPermit = p.holds.some((h) => h.kind === "permit");
        const hasWait = p.holds.some((h) => h.kind === "waitlisted" || h.kind === "offered");
        if (holds === "any" && !hasPermit && !hasWait) return false;
        if (holds === "active_permit" && !hasPermit) return false;
        if (holds === "waitlisted" && !hasWait) return false;
        if (holds === "none" && (hasPermit || hasWait)) return false;
        return true;
      });

      const viewCounts: Record<string, number> = {
        all: baseFiltered.length,
        holders: baseFiltered.filter((p) => p.holds.some((h) => h.kind === "permit")).length,
        waiting: baseFiltered.filter((p) => p.holds.some((h) => h.kind === "waitlisted" || h.kind === "offered")).length,
        balance_due: baseFiltered.filter((p) => p.balanceCents > 0).length,
        no_account: baseFiltered.filter((p) => !p.hasAccount).length,
        organizations: 0,
      };

      const viewFiltered = baseFiltered.filter((p) => {
        if (view === "holders") return p.holds.some((h) => h.kind === "permit");
        if (view === "waiting") return p.holds.some((h) => h.kind === "waitlisted" || h.kind === "offered");
        if (view === "balance_due") return p.balanceCents > 0;
        if (view === "no_account") return !p.hasAccount;
        if (view === "organizations") return false;
        return true;
      });

      const sorted = [...viewFiltered].sort((a, b) => {
        let cmp = 0;
        if (sort === "vessels") cmp = a.vesselCount - b.vesselCount;
        else if (sort === "balance") cmp = a.balanceCents - b.balanceCents;
        else if (sort === "customerSince") cmp = a.customerSince.localeCompare(b.customerSince);
        else {
          const la = (a.displayName || a.email || a.phone || "").toLowerCase();
          const lb = (b.displayName || b.email || b.phone || "").toLowerCase();
          cmp = la.localeCompare(lb);
        }
        if (cmp === 0) cmp = a.id.localeCompare(b.id);
        return dir === "desc" ? -cmp : cmp;
      });

      const start = (page - 1) * pageSize;
      const items = sorted.slice(start, start + pageSize);
      const total = sorted.length;
      const meta: DirectoryPageMeta = {
        page,
        pageSize,
        total,
        from: items.length > 0 ? start + 1 : 0,
        to: items.length > 0 ? start + items.length : 0,
        view,
        sort,
        dir: dir === "desc" ? "desc" : "asc",
        viewCounts,
      };
      return HttpResponse.json({ items, meta });
    }),
  );
}

describe("AdminUsers at the root", () => {
  it("asks for a town slug because there is no town context, not because of the realm", async () => {
    server.use(http.get("*/api/v1/admin/users", () => HttpResponse.json([])));
    renderWithProviders(<AdminUsers />, { apex: true, route: "/console/users", path: "/console/users" });
    expect(await screen.findByLabelText(/Municipality/i)).toBeInTheDocument();
  });

  it("hides New person at the root, where the platform adds admins", async () => {
    server.use(http.get("*/api/v1/admin/users", () => HttpResponse.json([])));
    renderWithProviders(<AdminUsers />, { apex: true, route: "/console/users", path: "/console/users" });
    await screen.findByLabelText(/Municipality/i);
    expect(screen.queryByRole("heading", { name: "New person" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add person" })).not.toBeInTheDocument();
  });
});

describe("AdminUsers People IndexPage (#199)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    setViewportWidth(ORIGINAL_INNER_WIDTH);
    vi.restoreAllMocks();
  });

  it("creates an admin and refreshes the directory with success flash", async () => {
    let people = [anAdmin];
    installDirectoryHandlers(() => people);

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    await screen.findByText("harbor@provincetown.example");

    const created = makeItem({
      id: "u2",
      email: "newadmin@provincetown.example",
      role: "admin",
      displayName: "New Admin",
      emailVerified: false,
      hasAccount: false,
    });
    server.use(
      http.post("*/api/v1/admin/users", () => {
        people = [...people, created];
        return HttpResponse.json({
          id: created.id,
          email: created.email,
          role: created.role,
          status: created.status,
          displayName: created.displayName,
          emailVerified: created.emailVerified,
        });
      }),
    );

    await user.type(document.getElementById("au-email") as HTMLInputElement, "newadmin@provincetown.example");
    await user.click(screen.getByRole("button", { name: /add admin/i }));

    expect(
      await screen.findByText("Admin created — a set-password link was emailed."),
    ).toBeInTheDocument();
    expect(await screen.findByText("newadmin@provincetown.example")).toBeInTheDocument();
  });

  it("shows inline validation for an invalid email and blocks the call", async () => {
    installDirectoryHandlers(() => [anAdmin]);

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    await screen.findByText("harbor@provincetown.example");

    await user.type(document.getElementById("au-email") as HTMLInputElement, "not-an-email");
    await user.click(screen.getByRole("button", { name: /add admin/i }));

    expect(await screen.findByText("Enter a valid email address.")).toBeInTheDocument();
    expect(await screen.findByText("Please fix the highlighted fields.")).toBeInTheDocument();
  });

  it("shows an inline email error on a 409 conflict when adding an admin", async () => {
    installDirectoryHandlers(() => [anAdmin]);

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    await screen.findByText("harbor@provincetown.example");

    server.use(http.post("*/api/v1/admin/users", () => new HttpResponse(null, { status: 409 })));

    await user.type(document.getElementById("au-email") as HTMLInputElement, "harbor@provincetown.example");
    await user.click(screen.getByRole("button", { name: /add admin/i }));

    expect(
      await screen.findByText("That person already has admin access here."),
    ).toBeInTheDocument();
  });

  it("asks before blocking and names the towns where the block applies", async () => {
    let blocked = 0;
    let people = [aBoater];
    installDirectoryHandlers(() => people);
    server.use(
      http.get("*/api/v1/auth/memberships", () =>
        HttpResponse.json({
          identity: { displayName: "", email: "" },
          isPlatformAdmin: false,
          municipalities: [
            { tenantId: "t1", slug: "ptown", name: "Provincetown", role: "admin", hasActivity: true },
            { tenantId: "t2", slug: "glou", name: "Gloucester", role: "admin", hasActivity: false },
            { tenantId: "t3", slug: "bos", name: "Boston", role: "user", hasActivity: true },
          ],
        }),
      ),
      http.post("*/api/v1/admin/users/u3/deactivate", () => {
        blocked++;
        people = [makeItem({ ...aBoater, status: "deactivated" })];
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.click(await screen.findByRole("button", { name: "Block in my towns" }));
    const dialog = await screen.findByRole("dialog", { name: "Block in my towns" });
    expect(await within(dialog).findByText("Provincetown, Gloucester")).toBeInTheDocument();
    expect(within(dialog).queryByText(/Boston/)).not.toBeInTheDocument();
    expect(within(dialog).getByText(/cannot apply, buy or message/)).toBeInTheDocument();
    expect(blocked).toBe(0);

    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(blocked).toBe(0);

    await user.click(screen.getByRole("button", { name: "Block in my towns" }));
    const again = await screen.findByRole("dialog", { name: "Block in my towns" });
    await within(again).findByText("Provincetown, Gloucester");
    await user.click(within(again).getByRole("button", { name: "Block" }));
    await waitFor(() => expect(blocked).toBe(1));
    expect(await screen.findByRole("button", { name: "Unblock" })).toBeInTheDocument();
  });

  it("navigates from a list row to the user detail view and reactivates", async () => {
    const deactivated = makeItem({
      id: "u2",
      email: "former@provincetown.example",
      role: "admin",
      status: "deactivated",
      displayName: null,
      emailVerified: true,
    });

    let u2Status = "deactivated";
    let reactivateCalled = false;
    installDirectoryHandlers(() => [anAdmin, deactivated]);
    server.use(
      http.get("*/api/v1/admin/users/u2", () =>
        HttpResponse.json({
          id: deactivated.id,
          email: deactivated.email,
          role: deactivated.role,
          status: u2Status,
          displayName: deactivated.displayName,
          emailVerified: deactivated.emailVerified,
        }),
      ),
      http.get("*/api/v1/admin/users/u2/vessels", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/users/u2/insurance", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/users/u2/profile", () => HttpResponse.json({ fields: [], values: {} })),
      http.post("*/api/v1/admin/users/u2/reactivate", () => {
        reactivateCalled = true;
        u2Status = "active";
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      routes: [
        { path: "/console/users", element: <AdminUsers /> },
        { path: "/console/users/:id", element: <PersonPage mode="admin" /> },
      ],
    });

    const row = await screen.findByRole("link", { name: /former@provincetown\.example/ });
    expect(row.getAttribute("href")).toContain("/console/users/u2");
    await user.click(row);
    expect((await screen.findAllByText(/blocked/i)).length).toBeGreaterThan(0);

    await user.click(screen.getByRole("button", { name: /^unblock$/i }));

    expect(reactivateCalled).toBe(true);
    expect(await screen.findByText("Unblocked.")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /block in my towns/i })).toBeInTheDocument();
  });

  it("changes a member's role from the dropdown, disables your own, and shows action errors", async () => {
    const me = makeItem({
      ...anAdmin,
      id: "00000000-0000-0000-0000-000000000001",
      email: "admin@provincetown.example",
    });
    let put: { id: string; body: unknown } | null = null;
    let people = [me, aBoater];
    installDirectoryHandlers(() => people);
    server.use(
      http.put("*/api/v1/admin/users/:id/role", async ({ params, request }) => {
        const body = (await request.json()) as { role: string };
        put = { id: params.id as string, body };
        people = people.map((p) => (p.id === params.id ? { ...p, role: body.role } : p));
        return HttpResponse.json({ id: params.id, role: body.role });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });

    const boaterRole = await screen.findByRole("combobox", { name: "Role for boater@provincetown.example" });
    expect(boaterRole).toHaveDisplayValue("Customer");
    expect(screen.getByRole("combobox", { name: "Role for admin@provincetown.example" })).toBeDisabled();

    await user.selectOptions(boaterRole, "admin");
    expect(await screen.findByText("boater@provincetown.example is now Admin.")).toBeInTheDocument();
    expect(put).toEqual({ id: "u3", body: { role: "admin" } });

    // Server error on role change and block action surfaces clearly.
    const reason = "This is the last admin. Make another person an admin first.";
    server.use(
      http.put("*/api/v1/admin/users/:id/role", () => HttpResponse.json({ message: reason, field: "role" }, { status: 409 })),
      http.post("*/api/v1/admin/users/:id/deactivate", () => HttpResponse.json({ message: "A town needs at least one admin.", field: "role" }, { status: 409 })),
    );
    const updatedBoaterRole = await screen.findByRole("combobox", { name: "Role for boater@provincetown.example" });
    await waitFor(() => expect(updatedBoaterRole).toHaveDisplayValue("Admin"));
    await user.selectOptions(updatedBoaterRole, "user");
    expect(await screen.findByText(reason)).toBeInTheDocument();

    const blockButtons = screen.getAllByRole("button", { name: "Block in my towns" });
    await user.click(blockButtons[0]);
    const dialog = await screen.findByRole("dialog", { name: "Block in my towns" });
    await user.click(within(dialog).getByRole("button", { name: "Block" }));
    expect(await screen.findByText("A town needs at least one admin.")).toBeInTheDocument();
  });

  it("renders >25 people with 25-row paging, view tabs, filters, sorting, $0.00 vs —, and Schema pending states", async () => {
    const bulk: PeopleDirectoryItem[] = Array.from({ length: 28 }, (_, i) => {
      const n = i + 1;
      const padded = String(n).padStart(2, "0");
      return makeItem({
        id: `p-${padded}`,
        displayName: `Harbor Person ${padded}`,
        email: `person${padded}@provincetown.example`,
        vesselCount: n % 4,
        balanceCents: n === 1 ? 12500 : 0,
        hasBillingHistory: n === 1 || n === 2,
        hasAccount: n !== 3,
        holds:
          n <= 5
            ? [
                {
                  id: `pm-${padded}`,
                  kind: "permit",
                  label: `P-${100 + n}`,
                  permitTypeName: "Mooring permit",
                  href: `/console/permits/P-${100 + n}`,
                },
              ]
            : n <= 8
              ? [
                  {
                    id: `wl-${padded}`,
                    kind: "waitlisted",
                    label: `2026-00${padded}`,
                    permitTypeName: "Slip waitlist",
                    href: `/console/permits/wl-${padded}`,
                  },
                ]
              : [],
      });
    });

    const queries: URLSearchParams[] = [];
    installDirectoryHandlers(() => bulk, { captureQueries: queries });

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    const table = await screen.findByRole("table", { name: "People" });
    expect(within(table).getAllByRole("row")).toHaveLength(26); // 1 header + 25 rows
    expect(screen.getByText("Showing 1–25 of 28")).toBeInTheDocument();
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();

    // $0.00 (person 02 hasBillingHistory=true) vs — (person 03 hasBillingHistory=false), plus Schema pending Residency.
    expect(within(table).getByText("$125.00")).toBeInTheDocument();
    expect(within(table).getByText("$0.00")).toBeInTheDocument();
    expect(within(table).getAllByText("— · Schema pending").length).toBeGreaterThan(0);

    // Tab counts hydrated from server viewCounts.
    const tablist = screen.getByRole("tablist", { name: "Saved views" });
    expect(within(tablist).getByRole("tab", { name: /All/ })).toHaveTextContent("All28");
    expect(within(tablist).getByRole("tab", { name: /Holders/ })).toHaveTextContent("Holders5");
    expect(within(tablist).getByRole("tab", { name: /Waiting/ })).toHaveTextContent("Waiting3");
    expect(within(tablist).getByRole("tab", { name: /Balance due/ })).toHaveTextContent("Balance due1");
    expect(within(tablist).getByRole("tab", { name: /No account/ })).toHaveTextContent("No account1");
    expect(within(tablist).getByRole("tab", { name: /Organizations/ })).toHaveTextContent("Organizations0");

    // Next page shows rows 26–28.
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();
    expect(within(screen.getByRole("table", { name: "People" })).getByText("Harbor Person 28")).toBeInTheDocument();

    // Sorting by Balance resets page to 1 and queries sort=balance&dir=desc.
    await user.click(within(screen.getByRole("table", { name: "People" })).getByRole("button", { name: /Balance/ }));
    expect(await screen.findByText("Showing 1–25 of 28")).toBeInTheDocument();
    expect(queries.some((q) => q.get("sort") === "balance" && q.get("dir") === "desc")).toBe(true);

    // Organizations view stays empty-safe and visibly notes Schema pending.
    await user.click(within(screen.getByRole("tablist", { name: "Saved views" })).getByRole("tab", { name: /Organizations/ }));
    expect(await screen.findByText(/Organizations are schema pending/i)).toBeInTheDocument();

    // Filter by Holds = waitlisted.
    await user.click(within(screen.getByRole("tablist", { name: "Saved views" })).getByRole("tab", { name: /All/ }));
    await user.selectOptions(screen.getByRole("combobox", { name: "Holds filter" }), "waitlisted");
    expect(await screen.findByText("Showing 1–3 of 3")).toBeInTheDocument();
    expect(queries.some((q) => q.get("holds") === "waitlisted")).toBe(true);

    // Search narrows results cleanly.
    await user.selectOptions(screen.getByRole("combobox", { name: "Holds filter" }), "");
    await user.type(screen.getByRole("searchbox", { name: "Search people" }), "Person 14");
    expect(await screen.findByText("Showing 1–1 of 1")).toBeInTheDocument();
    expect(screen.getByText("Harbor Person 14")).toBeInTheDocument();
  });

  it("restores URL state on Back/Forward and detail return from /console/users/:id", async () => {
    const bulk = Array.from({ length: 28 }, (_, i) => {
      const n = String(i + 1).padStart(2, "0");
      return makeItem({ id: `p-${n}`, displayName: `Person ${n}` });
    });
    installDirectoryHandlers(() => bulk);

    function Harness() {
      const location = useLocation();
      const navigate = useNavigate();
      return (
        <div>
          <div data-testid="loc">{location.pathname + location.search}</div>
          <button type="button" onClick={() => navigate(-1)} className="sr-only">
            NavBack
          </button>
          <button type="button" onClick={() => navigate(1)} className="sr-only">
            NavForward
          </button>
          <AdminUsers />
        </div>
      );
    }

    function DetailReturnStub() {
      const { id } = useParams();
      const location = useLocation();
      const returnTo = resolveReturnTo({
        searchParams: location.search,
        state: location.state,
        fallback: "/console/users",
      });
      return (
        <div>
          <h1>Detail {id}</h1>
          <Link to={returnTo}>Back to people</Link>
        </div>
      );
    }

    const { user } = renderWithProviders(<></>, {
      route: "/console/users?page=2",
      routes: [
        { path: "/console/users", element: <Harness /> },
        { path: "/console/users/:id", element: <DetailReturnStub /> },
      ],
    });

    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();
    const rowLink = screen.getByRole("link", { name: /Person 26/ });
    expect(rowLink.getAttribute("href")).toContain("returnTo=%2Fconsole%2Fusers%3Fpage%3D2");

    // Navigate to detail and return -> restores exact page=2.
    await user.click(rowLink);
    expect(await screen.findByRole("heading", { name: "Detail p-26" })).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Back to people" }));
    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();
    expect(screen.getByTestId("loc")).toHaveTextContent("/console/users?page=2");

    // Change filter -> Back restores page=2 -> Forward restores filter.
    await user.selectOptions(screen.getByRole("combobox", { name: "Account filter" }), "active");
    await waitFor(() => expect(screen.getByTestId("loc")).toHaveTextContent("/console/users?account=active"));

    await user.click(screen.getByRole("button", { name: "NavBack" }));
    await waitFor(() => expect(screen.getByTestId("loc")).toHaveTextContent("/console/users?page=2"));
    expect(await screen.findByText("Showing 26–28 of 28")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "NavForward" }));
    await waitFor(() => expect(screen.getByTestId("loc")).toHaveTextContent("/console/users?account=active"));
  });

  it("truncates long names/emails safely and shows inline directory retry on error", async () => {
    const longPerson = makeItem({
      id: "long-1",
      displayName: "Bartholomew Alexander Montgomery-Fitzwilliam III of Provincetown Harbor",
      email: "bartholomew.alexander.montgomery.fitzwilliam.the.third@extremely-long-maritime-authority.example.com",
      mailingAddress: "1234 Commercial Street Extended Wharfside Building Suite 99B, Provincetown, MA, 02657",
    });

    let failFirst = true;
    server.use(
      http.get(`${API}/admin/table-preferences`, () => HttpResponse.json({ items: [] })),
      http.get(`${API}/admin/people/directory`, () => {
        if (failFirst) {
          return HttpResponse.json({ message: "People directory unavailable." }, { status: 500 });
        }
        return HttpResponse.json({
          items: [longPerson],
          meta: {
            page: 1,
            pageSize: 25,
            total: 1,
            from: 1,
            to: 1,
            view: "all",
            sort: "name",
            dir: "asc",
            viewCounts: { all: 1, holders: 0, waiting: 0, balance_due: 0, no_account: 0, organizations: 0 },
          },
        });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("People directory unavailable.");
    failFirst = false;
    await user.click(within(alert).getByRole("button", { name: "Retry" }));

    const link = await screen.findByRole("link", { name: /Bartholomew Alexander/ });
    expect(link).toHaveClass("truncate");
    const emailEl = screen.getByText(longPerson.email);
    expect(emailEl).toHaveClass("truncate");
  });

  it("renders 390 px phone cards with 44 px touch targets and hides desktop-only Columns", async () => {
    setViewportWidth(390);
    installDirectoryHandlers(() => [aBoater, anAdmin]);

    renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    const list = await screen.findByRole("list", { name: "People" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();

    const boaterLink = within(list).getByRole("link", { name: /Boater Bob/ });
    expect(boaterLink).toHaveClass("min-h-11");
    const roleSelect = within(list).getByRole("combobox", { name: "Role for boater@provincetown.example" });
    expect(roleSelect).toHaveClass("min-h-11");
    const blockBtn = within(list).getAllByRole("button", { name: "Block in my towns" })[0];
    expect(blockBtn).toHaveClass("min-h-11");
    expect(within(list).getByText("$0.00")).toBeInTheDocument();
    expect(within(list).getAllByText("— · Schema pending").length).toBeGreaterThan(0);
  });

  it("integrates #190 server table preferences (hydrate, save, reset, error retry, and URL view precedence)", async () => {
    let putBody: components["schemas"]["TablePreferenceInput"] | null = null;
    let deletedKey: string | null = null;
    let failPut = true;

    installDirectoryHandlers(() => [anAdmin, aBoater], {
      prefs: [
        {
          listKey: "people",
          schemaVersion: 1,
          columns: {
            order: ["name", "balance", "contact", "residency", "holds", "vessels", "account", "twoFactor", "customerSince", "mailingAddress", "preferredContact", "actions"],
            hidden: ["residency", "customerSince", "mailingAddress"],
          },
          density: "compact",
          activeView: "holders",
          updatedAt: "2026-12-14T10:00:00Z",
        },
      ],
    });
    server.use(
      http.put(`${API}/admin/table-preferences/:listKey`, async ({ request }) => {
        if (failPut) {
          return HttpResponse.json({ message: "Preferences save failed." }, { status: 500 });
        }
        putBody = (await request.json()) as components["schemas"]["TablePreferenceInput"];
        return HttpResponse.json({
          listKey: "people",
          schemaVersion: 1,
          columns: putBody.columns,
          density: putBody.density,
          activeView: putBody.activeView,
          updatedAt: "2026-12-14T12:00:00Z",
        });
      }),
      http.delete(`${API}/admin/table-preferences/:listKey`, ({ params }) => {
        deletedKey = String(params.listKey);
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    // Hydrated activeView="holders" applied when URL had no view param.
    await waitFor(() =>
      expect(
        within(screen.getByRole("tablist", { name: "Saved views" })).getByRole("tab", { name: /Holders/ }),
      ).toHaveAttribute("aria-selected", "true"),
    );
    // Applying the saved view can remount the table. Check the live table after hydration.
    await waitFor(() => {
      const table = screen.getByRole("table", { name: "People" });
      expect(table).toHaveAttribute("data-density", "compact");
      expect(within(table).queryByRole("columnheader", { name: "Residency" })).not.toBeInTheDocument();
      expect(within(table).getByRole("columnheader", { name: "Preferred contact" })).toBeInTheDocument();
    });

    // Density toggle triggers PUT and surfaces inline preference error + Retry.
    await user.click(screen.getByRole("button", { name: "Comfortable" }));
    const prefAlert = await screen.findByRole("alert");
    expect(prefAlert).toHaveTextContent("Preferences save failed.");

    failPut = false;
    await user.click(within(prefAlert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(putBody?.density).toBe("comfortable"));

    // Columns chooser reset calls DELETE /admin/table-preferences/people.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(deletedKey).toBe("people"));
  });

  it("keeps ?view= URL parameter precedence over saved server activeView preference", async () => {
    const queries: URLSearchParams[] = [];
    const holder = makeItem({
      ...aBoater,
      id: "u-holder",
      displayName: "Holder Hannah",
    });
    const waiter = makeItem({
      id: "u-waiter",
      displayName: "Waiter Will",
      email: "waiter@provincetown.example",
      holds: [
        {
          id: "wl-1",
          kind: "waitlisted",
          label: "2026-0099",
          permitTypeName: "Mooring waitlist",
          href: "/console/permits/wl-1",
        },
      ],
    });

    installDirectoryHandlers(() => [holder, waiter], {
      captureQueries: queries,
      prefs: [
        {
          listKey: "people",
          schemaVersion: 1,
          columns: {
            order: ["name", "residency", "contact", "holds", "vessels", "balance", "account", "twoFactor", "customerSince", "mailingAddress", "preferredContact", "actions"],
            hidden: [],
          },
          density: "comfortable",
          activeView: "holders",
          updatedAt: "2026-12-14T10:00:00Z",
        },
      ],
    });

    renderWithProviders(<AdminUsers />, {
      route: "/console/users?view=waiting",
      path: "/console/users",
    });

    expect(await screen.findByText("Waiter Will")).toBeInTheDocument();
    expect(screen.queryByText("Holder Hannah")).not.toBeInTheDocument();
    const waitingTab = within(screen.getByRole("tablist", { name: "Saved views" })).getByRole("tab", { name: /Waiting/ });
    await waitFor(() => expect(waitingTab).toHaveAttribute("aria-selected", "true"));
    expect(queries.length).toBeGreaterThan(0);
    expect(queries.every((q) => q.get("view") === "waiting")).toBe(true);
  });

  it("renders IndexPage 403 access denied state when /admin/people/directory returns 403", async () => {
    server.use(
      http.get(`${API}/admin/table-preferences`, () => HttpResponse.json({ items: [] })),
      http.get(`${API}/admin/people/directory`, () =>
        HttpResponse.json({ message: "Admin access required." }, { status: 403 }),
      ),
    );

    renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      path: "/console/users",
    });

    expect(await screen.findByRole("heading", { name: "Access denied" })).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view this directory.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Back to console" })).toHaveAttribute("href", "/console");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("leads with the name and the photo, and keeps contact details in the row", async () => {
    installDirectoryHandlers(() => [
      makeItem({ ...anAdmin, photoUpdatedAt: "2026-10-17T12:00:00Z" }),
      makeItem({ ...aBoater, displayName: null }),
    ]);

    renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });

    const adminLink = await screen.findByRole("link", { name: /Harbor Admin/ });
    expect(adminLink).toBeInTheDocument();
    expect(screen.getByText("harbor@provincetown.example")).toBeInTheDocument();
    const img = screen.getByRole("img", { name: "Photo of Harbor Admin" });
    expect(img.getAttribute("src")).toContain(`/api/v1/admin/users/${anAdmin.id}/photo/image?size=thumb&v=`);

    expect(screen.getByRole("link", { name: /boater@provincetown\.example/ })).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "No photo of boater@provincetown.example" })).toBeInTheDocument();
  });
});

describe("AdminUsers: New person", () => {
  const phoneOnly = makeItem({
    id: "p1",
    email: "",
    phone: "+15085550142",
    role: "user",
    status: "active",
    displayName: "Test Fisherman 15",
    emailVerified: false,
    hasAccount: false,
    vesselCount: 0,
  });
  const field = (label: RegExp | string) => screen.getByLabelText(label);

  beforeEach(() => {
    window.localStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    setViewportWidth(ORIGINAL_INNER_WIDTH);
    vi.restoreAllMocks();
  });

  it("shows the form with Name, Phone, Email and May buy on account without nested forms", async () => {
    installDirectoryHandlers(() => [aBoater]);
    renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await screen.findByText("boater@provincetown.example");
    expect(screen.getByRole("heading", { name: "New person" })).toBeInTheDocument();
    for (const l of ["Name", "Phone", "Email"]) expect(field(l)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "May buy on account" })).not.toBeChecked();
    expect(screen.queryByLabelText(/Account limit/)).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /set a password/i })).not.toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("refuses a name with no phone and no email, with no network call", async () => {
    let posted = 0;
    installDirectoryHandlers(() => []);
    server.use(http.post("*/api/v1/admin/people", () => { posted++; return HttpResponse.json({}); }));
    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Test Fisherman 15");
    await user.click(screen.getByRole("button", { name: "Add person" }));
    expect(await screen.findByText("Enter a phone number or an email address.")).toBeInTheDocument();
    expect(posted).toBe(0);
  });

  it("shows the server's phone error inline", async () => {
    installDirectoryHandlers(() => []);
    server.use(
      http.post("*/api/v1/admin/people", () =>
        HttpResponse.json({ message: "Enter a 10-digit phone number, for example 508-555-0142.", field: "phone" }, { status: 400 }),
      ),
    );
    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Test Fisherman 15");
    await user.type(field("Phone"), "555-0142");
    await user.click(screen.getByRole("button", { name: "Add person" }));
    expect(await screen.findByText("Enter a 10-digit phone number, for example 508-555-0142.")).toBeInTheDocument();
  });

  it("adds a phone-only person on account, collapses the form, and reloads directory", async () => {
    let body: unknown = null;
    let people: PeopleDirectoryItem[] = [aBoater];
    installDirectoryHandlers(() => people);
    server.use(
      http.post("*/api/v1/admin/people", async ({ request }) => {
        body = await request.json();
        people = [aBoater, phoneOnly];
        return HttpResponse.json({
          person: {
            id: phoneOnly.id,
            email: phoneOnly.email,
            phone: phoneOnly.phone,
            role: phoneOnly.role,
            status: phoneOnly.status,
            displayName: phoneOnly.displayName,
            emailVerified: phoneOnly.emailVerified,
          },
          existingAccount: false,
        });
      }),
    );

    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Test Fisherman 15");
    await user.type(field("Phone"), "508-555-0142");
    await user.click(screen.getByRole("checkbox", { name: "May buy on account" }));
    await user.type(field(/Account limit/), "500");
    await user.click(screen.getByRole("button", { name: "Add person" }));

    expect(await screen.findByText("Added Test Fisherman 15.")).toBeInTheDocument();
    expect(body).toEqual({ displayName: "Test Fisherman 15", phone: "508-555-0142", accountAllowed: true, accountLimitCents: 50000 });
    expect(screen.queryByLabelText("Name")).not.toBeInTheDocument();
    const newBtn = screen.getByRole("button", { name: "New person" });
    expect(newBtn).toHaveClass("bg-tideline-magenta");
    expect(await screen.findByRole("link", { name: /Test Fisherman 15/ })).toBeInTheDocument();
    expect(screen.getByText("(508) 555-0142")).toBeInTheDocument();
    expect(screen.getByText("no sign-in yet")).toBeInTheDocument();
  });

  it("offers a set-password link only when an email is typed, on by default", async () => {
    let body: Record<string, unknown> = {};
    installDirectoryHandlers(() => []);
    server.use(
      http.post("*/api/v1/admin/people", async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({
          person: { id: "p-email", email: "new@x.test", role: "user", status: "active", displayName: "Email Person", emailVerified: false },
          existingAccount: false,
        });
      }),
    );
    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Email Person");
    await user.type(field("Email"), "new@x.test");
    const box = screen.getByRole("checkbox", { name: "Send a link to set a password" });
    expect(box).toBeChecked();
    await user.click(screen.getByRole("button", { name: "Add person" }));
    await screen.findByText("Added Email Person.");
    expect(body).toEqual({ displayName: "Email Person", email: "new@x.test", sendSetPasswordLink: true });
  });

  it("names the person with the same phone and adds anyway on request", async () => {
    const bodies: Record<string, unknown>[] = [];
    installDirectoryHandlers(() => [phoneOnly]);
    server.use(
      http.post("*/api/v1/admin/people", async ({ request }) => {
        const b = (await request.json()) as Record<string, unknown>;
        bodies.push(b);
        if (!b.allowDuplicatePhone) {
          return HttpResponse.json({
            message: "A person in this town already has this phone number: Test Fisherman 15. Open that person, or add this one anyway.",
            field: "phone",
          }, { status: 409 });
        }
        return HttpResponse.json({
          person: { id: "p2", email: "", phone: phoneOnly.phone, role: "user", status: "active", displayName: "Test Fisherman 15 Wife", emailVerified: false },
          existingAccount: false,
        });
      }),
    );
    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Test Fisherman 15 Wife");
    await user.type(field("Phone"), "508-555-0142");
    await user.click(screen.getByRole("button", { name: "Add person" }));
    expect(await screen.findByText(/already has this phone number: Test Fisherman 15\./)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add anyway" }));
    expect(await screen.findByText("Added Test Fisherman 15 Wife.")).toBeInTheDocument();
    expect(bodies[1]).toMatchObject({ allowDuplicatePhone: true });
  });

  it("says when the email already has an account", async () => {
    installDirectoryHandlers(() => []);
    server.use(
      http.post("*/api/v1/admin/people", () =>
        HttpResponse.json({
          person: { id: "p-old", email: "old@x.test", role: "user", status: "active", displayName: "Old Account", emailVerified: true },
          existingAccount: true,
        }),
      ),
    );
    const { user } = renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    await user.type(await screen.findByLabelText("Name"), "Old Account");
    await user.type(field("Email"), "old@x.test");
    await user.click(screen.getByRole("button", { name: "Add person" }));
    expect(await screen.findByText("This email already has an account. We added it to your town.")).toBeInTheDocument();
  });

  it("labels a person with no name and no email by the phone", async () => {
    installDirectoryHandlers(() => [makeItem({ ...phoneOnly, displayName: null })]);
    renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    expect(await screen.findByRole("link", { name: /\(508\) 555-0142/ })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: /Role for \(508\) 555-0142/ })).toBeInTheDocument();
  });
});

describe("AdminUsers two-factor kinds (#635)", () => {
  it("shows which kinds of second factor each person has, never a label", async () => {
    installDirectoryHandlers(() => [
      makeItem({ ...anAdmin, twoFactorKinds: ["passkey", "totp"] }),
      makeItem({ ...aBoater, twoFactorKinds: [] }),
    ]);
    renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });
    expect(await screen.findByText(/Two-factor: Passkey, Authenticator app/)).toBeInTheDocument();
    expect(screen.getByText(/No two-factor/)).toBeInTheDocument();
  });
});

describe("AdminUsers selected invoices review (#239)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    window.sessionStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    window.sessionStorage.clear();
    setViewportWidth(ORIGINAL_INNER_WIDTH);
  });

  it("selects people across pages, reviews invoices on /console/invoices/send-selected, and restores selection on Cancel despite a server activeView preference", async () => {
    const people: PeopleDirectoryItem[] = Array.from({ length: 27 }, (_, idx) => {
      const n = String(idx + 1).padStart(2, "0");
      return makeItem({
        id: `u-${n}`,
        displayName: `Boater ${n}`,
        email: `boater${n}@provincetown.example`,
        balanceCents: idx < 2 ? 7500 : 0,
        hasBillingHistory: true,
        holds:
          idx === 0
            ? [
                {
                  id: "perm-1",
                  kind: "permit",
                  label: "P-1",
                  permitTypeName: "Mooring",
                  locationLabel: "M-1",
                  href: "/console/permits/P-1",
                },
              ]
            : [],
      });
    });

    const previewBodies: components["schemas"]["SelectedInvoicesRequest"][] = [];
    let sendCalls = 0;

    installDirectoryHandlers(() => people, {
      prefs: [
        {
          listKey: "people",
          schemaVersion: 1,
          columns: {
            order: [
              "name",
              "residency",
              "contact",
              "holds",
              "vessels",
              "balance",
              "account",
              "twoFactor",
              "customerSince",
              "mailingAddress",
              "preferredContact",
              "actions",
            ],
            hidden: ["customerSince", "mailingAddress", "preferredContact"],
          },
          density: "comfortable",
          activeView: "holders",
          updatedAt: "2026-12-14T12:00:00Z",
        },
      ],
    });

    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, async ({ request }) => {
        previewBodies.push(
          (await request.json()) as components["schemas"]["SelectedInvoicesRequest"],
        );
        return HttpResponse.json({
          scope: "people",
          eligibleCount: 2,
          uniqueRecipientCount: 2,
          totalBalanceCents: 15000,
          excludedMissingEmailCount: 0,
          excludedZeroBalanceCount: 0,
          excludedVoidedCount: 0,
          skippedRecentlySentCount: 0,
          skipSentWithinDays: 7,
          overrideResendWindow: false,
        });
      }),
      http.post(`${API}/admin/invoices/send-selected`, () => {
        sendCalls += 1;
        return HttpResponse.json({
          scope: "people",
          sent: 2,
          skipped: 0,
          failed: 0,
          notEmailed: 0,
          excludedZeroBalance: 0,
          excludedVoided: 0,
        });
      }),
    );

    function LocationProbe() {
      const loc = useLocation();
      return <output data-testid="users-loc">{`${loc.pathname}${loc.search}`}</output>;
    }

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users?q=Boater",
      routes: [
        {
          path: "/console/users",
          element: (
            <>
              <AdminUsers />
              <LocationProbe />
            </>
          ),
        },
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
      ],
    });

    // Select Boater 01 on page 1.
    await user.click(await screen.findByRole("checkbox", { name: "Select Boater 01" }));
    expect(screen.getByText("1 selected")).toBeInTheDocument();

    // Paginate to page 2 and select Boater 26.
    await user.click(screen.getByRole("button", { name: "Next" }));
    await user.click(await screen.findByRole("checkbox", { name: "Select Boater 26" }));
    expect(screen.getByText("2 selected")).toBeInTheDocument();

    // Click Send invoices -> navigates to /console/invoices/send-selected with both personIds.
    await user.click(screen.getByRole("button", { name: "Send invoices" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 2 invoices ($150.00)" }),
    ).toBeEnabled();
    expect(previewBodies).toHaveLength(1);
    expect(previewBodies[0]).toEqual({
      personIds: ["u-01", "u-26"],
      skipSentWithinDays: 7,
      overrideResendWindow: false,
    });
    expect(sendCalls).toBe(0);

    // Cancel returns to exact URL with selection preserved and without server activeView wiping it.
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByRole("checkbox", { name: "Select Boater 26" })).toBeChecked();
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    expect(screen.getByTestId("users-loc").textContent).toBe("/console/users?q=Boater&page=2");
    expect(sendCalls).toBe(0);

    // Clicking back to page 1 confirms Boater 01 is still checked too.
    await user.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByRole("checkbox", { name: "Select Boater 01" })).toBeChecked();
  });

  it("suppresses server activeView preference redirect when Cancel restores selection to bare /console/users", async () => {
    installDirectoryHandlers(() => [anAdmin, aBoater], {
      prefs: [
        {
          listKey: "people",
          schemaVersion: 1,
          columns: {
            order: [
              "name",
              "residency",
              "contact",
              "holds",
              "vessels",
              "balance",
              "account",
              "twoFactor",
              "customerSince",
              "mailingAddress",
              "preferredContact",
              "actions",
            ],
            hidden: ["customerSince", "mailingAddress", "preferredContact"],
          },
          density: "comfortable",
          activeView: "holders",
          updatedAt: "2026-12-14T12:00:00Z",
        },
      ],
    });

    server.use(
      http.post(`${API}/admin/invoices/send-selected/preview`, () =>
        HttpResponse.json({
          scope: "people",
          eligibleCount: 1,
          uniqueRecipientCount: 1,
          totalBalanceCents: 5000,
          excludedMissingEmailCount: 0,
          excludedZeroBalanceCount: 0,
          excludedVoidedCount: 0,
          skippedRecentlySentCount: 0,
          skipSentWithinDays: 7,
          overrideResendWindow: false,
        }),
      ),
    );

    function LocationProbe() {
      const loc = useLocation();
      return <output data-testid="users-loc">{`${loc.pathname}${loc.search}`}</output>;
    }

    const { user } = renderWithProviders(<AdminUsers />, {
      route: "/console/users",
      routes: [
        {
          path: "/console/users",
          element: (
            <>
              <AdminUsers />
              <LocationProbe />
            </>
          ),
        },
        { path: "/console/invoices/send-selected", element: <SendSelectedInvoicesPage /> },
      ],
    });

    // Wait for server preference (holders) to hydrate on first mount, then click All (drops view= from URL).
    const tablist = await screen.findByRole("tablist", { name: "Saved views" });
    await waitFor(() =>
      expect(within(tablist).getByRole("tab", { name: /Holders/ })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    await user.click(within(tablist).getByRole("tab", { name: /All/ }));
    await waitFor(() => expect(screen.getByTestId("users-loc").textContent).toBe("/console/users"));

    await user.click(await screen.findByRole("checkbox", { name: "Select Harbor Admin" }));
    await user.click(screen.getByRole("button", { name: "Send invoices" }));
    expect(
      await screen.findByRole("button", { name: "Review and send 1 invoice ($50.00)" }),
    ).toBeEnabled();

    // Cancel returns to bare /console/users; Trap A guard keeps All view & restored checkbox intact.
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByRole("checkbox", { name: "Select Harbor Admin" })).toBeChecked();
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByTestId("users-loc").textContent).toBe("/console/users");
  });

  it("hides selection checkboxes and Send invoices bar at 390px phone width", async () => {
    setViewportWidth(390);
    installDirectoryHandlers(() => [anAdmin, aBoater]);

    renderWithProviders(<AdminUsers />, { route: "/console/users", path: "/console/users" });

    expect(await screen.findByRole("link", { name: /Boater Bob/ })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /Select / })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send invoices" })).not.toBeInTheDocument();
  });
});

