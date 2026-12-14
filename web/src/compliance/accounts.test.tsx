import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import { RequireSuperAdmin } from "../auth/guards";
import { registerShell, syncContextFromLocation } from "../tenant/context";
import { columnsStorageKey } from "../ui/tablePreferences";
import PlatformPeople from "./PlatformPeople";

// User Accounts (#315, #418): full-width Tideline SortableTable, saved views, pagination,
// StateGlyph status badges, and inline management controls opened by clicking a row.
const API = `${window.location.origin}/api/v1`;
const ops = { ...defaultMe, email: "ops@harbor.app", displayName: "Olive Ops", realm: "platform", role: "", isPlatformAdmin: true };
const OPS = "11111111-1111-1111-1111-111111111111";
const GUS = "33333333-3333-3333-3333-333333333333";
const LEE = "44444444-4444-4444-4444-444444444444";

const ORIGINAL_INNER_WIDTH = window.innerWidth;
function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: width });
  act(() => {
    fireEvent(window, new Event("resize"));
  });
}
beforeEach(() => {
  server.use(
    http.get(`${API}/admin/table-preferences`, () => HttpResponse.json({ items: [] })),
    http.put(`${API}/admin/table-preferences/:listKey`, async ({ params, request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      return HttpResponse.json({
        listKey: String(params.listKey),
        ...body,
        updatedAt: "2026-12-14T22:00:00Z",
      });
    }),
    http.delete(`${API}/admin/table-preferences/:listKey`, () => new HttpResponse(null, { status: 204 })),
  );
});
afterEach(() => {
  window.localStorage.clear();
  setViewportWidth(ORIGINAL_INNER_WIDTH);
});

const base = { status: "active", superUser: false, createdAt: "2026-01-01T00:00:00Z", hasPassword: true, emailVerified: true, locked: false, municipalities: [] };
const olive = { ...base, id: OPS, email: "ops@harbor.app", name: "Olive Ops", superUser: true, createdAt: "2026-01-15T00:00:00Z" };
const gus = { ...base, id: GUS, email: "gus@x.test", phone: "+15085550111", name: "Gus Guest", hasPassword: false, emailVerified: false, createdAt: "2026-03-05T00:00:00Z" };
const lee = {
  ...base, id: LEE, email: "lee@x.test", name: "Lee Locked", locked: true, lockedUntil: "2026-12-05T18:00:00Z",
  createdAt: "2026-02-10T00:00:00Z",
  municipalities: [{ slug: "provincetown", name: "Provincetown" }, { slug: "truro", name: "Truro" }],
};
const page = (accounts: unknown[], total = accounts.length, p = 1) => ({ accounts, total, page: p, pageSize: 50 });
const render = (route = "/console/platform/people") =>
  renderWithProviders(<PlatformPeople />, { route, path: "/console/platform/people", apex: true });

describe("user accounts", () => {
  it("renders full-width SortableTable with columns, StateGlyph badges, tabular dates, saved views, and URL pagination", async () => {
    setViewportWidth(1440);
    const seen: string[] = [];
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, ({ request }) => {
        const u = new URL(request.url);
        seen.push(u.search);
        if (u.searchParams.get("filter") === "locked") return HttpResponse.json(page([lee]));
        return HttpResponse.json(page([olive, gus, lee], 120, Number(u.searchParams.get("page") ?? 1)));
      }),
    );
    const { user, container } = render();

    expect(await screen.findByRole("heading", { name: "User Accounts", level: 1 })).toBeInTheDocument();
    expect(document.title).toContain("User Accounts");
    expect(screen.queryByRole("heading", { name: /Every account/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Manage/ })).not.toBeInTheDocument();
    expect(container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
    expect(container.querySelector(".max-w-none")).not.toBeNull();

    const table = await screen.findByRole("table", { name: "User Accounts" });
    const headers = within(table).getAllByRole("columnheader").map((th) => th.textContent?.replace(/[↑↓↕]/g, "").trim());
    expect(headers).toEqual(["Name", "Email", "Phone", "Authorities", "Role", "Program role", "Status", "Created"]);

    const tablist = screen.getByRole("tablist", { name: "Saved views" });
    expect(within(tablist).getAllByRole("tab").map((t) => t.textContent)).toEqual([
      "All",
      "Superusers",
      "Blocked",
      "Locked",
      "No password",
      "Email not verified",
    ]);

    const leeRow = (await screen.findByRole("button", { name: "Lee Locked" })).closest("tr")!;
    expect(within(leeRow).getByText("Provincetown, Truro")).toBeInTheDocument();
    expect(within(leeRow).getByText("Locked")).toBeInTheDocument();
    expect(leeRow.querySelector('svg[data-state="asked_for"][data-shape="halo-dot"]')).not.toBeNull();
    const leeCreatedCell = within(leeRow).getByRole("cell", { name: "Feb 10, 2026" });
    expect(leeCreatedCell).toHaveClass("tideline-tabular");

    const gusRow = screen.getByRole("button", { name: "Gus Guest" }).closest("tr")!;
    expect(within(gusRow).getByText("(508) 555-0111")).toBeInTheDocument();
    expect(within(gusRow).getByText("No password")).toBeInTheDocument();
    expect(within(gusRow).getByText("Email not verified")).toBeInTheDocument();
    expect(gusRow.querySelector('svg[data-state="open"][data-shape="open-ring"]')).not.toBeNull();
    expect(gusRow.querySelector('svg[data-state="in_grace"][data-shape="half-dot"]')).not.toBeNull();

    // Clicking a non-interactive cell opens the inline management panel; no Unlock button for Gus.
    await user.click(within(gusRow).getByRole("cell", { name: "gus@x.test" }));
    const gusPanel = await screen.findByRole("region", { name: "Manage Gus Guest" });
    expect(within(gusPanel).queryByRole("button", { name: "Unlock" })).not.toBeInTheDocument();
    await user.click(within(gusPanel).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("region", { name: "Manage Gus Guest" })).not.toBeInTheDocument();

    expect(screen.getByText("Page 1 of 3")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Page 2 of 3")).toBeInTheDocument();
    expect(seen).toContain("?page=2");

    await user.click(within(tablist).getByRole("tab", { name: "Locked" }));
    await waitFor(() => expect(seen).toContain("?filter=locked"));
    expect(within(tablist).getByRole("tab", { name: "Locked" })).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("button", { name: "Gus Guest" })).not.toBeInTheDocument();
  });

  it("sorts accounts by Name and Created date", async () => {
    setViewportWidth(1440);
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([olive, gus, lee]))),
    );
    const { user } = render();
    const table = await screen.findByRole("table", { name: "User Accounts" });

    await user.click(within(table).getByRole("button", { name: /Name/ }));
    let names = within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell")[0].textContent);
    expect(names).toEqual(["Gus Guest", "Lee Locked", "Olive Ops(you)"]);

    await user.click(within(table).getByRole("button", { name: /Created/ }));
    names = within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell")[0].textContent);
    expect(names).toEqual(["Olive Ops(you)", "Lee Locked", "Gus Guest"]);

    await user.click(within(table).getByRole("button", { name: /Created/ }));
    names = within(table).getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("cell")[0].textContent);
    expect(names).toEqual(["Gus Guest", "Lee Locked", "Olive Ops(you)"]);
  });

  it("asks before it sends the set-password email to an account with no password", async () => {
    let sent = false;
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([gus]))),
      http.post(`${API}/admin/platform/people/${GUS}/password-email`, () => {
        sent = true;
        return HttpResponse.json(gus);
      }),
    );
    const { user } = render();
    await user.click(await screen.findByRole("button", { name: "Gus Guest" }));
    const panel = await screen.findByRole("region", { name: "Manage Gus Guest" });
    await user.click(within(panel).getByRole("button", { name: "Send password email" }));
    expect(within(panel).getByText(/Send a set-password email to gus@x\.test\?/)).toBeInTheDocument();
    const sendBtn = within(panel).getByRole("button", { name: "Send the email" });
    expect(sendBtn).toHaveClass("bg-tideline-magenta!");
    await user.click(sendBtn);
    expect(await screen.findByText("PierKeeper sent a set-password email to gus@x.test.")).toBeInTheDocument();
    expect(sent).toBe(true);
  });

  it("sets a password typed two times, and shows the server's field error", async () => {
    const bodies: unknown[] = [];
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([lee]))),
      http.put(`${API}/admin/platform/people/${LEE}/password`, async ({ request }) => {
        const b = (await request.json()) as { password: string };
        bodies.push(b);
        if (b.password === "tooshort12") return HttpResponse.json({ message: "Use at least 10 characters.", field: "password" }, { status: 400 });
        return HttpResponse.json({ ...lee, locked: false });
      }),
    );
    const { user } = render();
    await user.click(await screen.findByRole("button", { name: "Lee Locked" }));
    const panel = await screen.findByRole("region", { name: "Manage Lee Locked" });
    await user.click(within(panel).getByRole("button", { name: "Set password" }));
    const form = within(panel).getByRole("form", { name: "Set password" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    expect(within(form).getByRole("button", { name: "Set the password" })).toHaveClass("bg-tideline-magenta!");

    // Two different entries: the page refuses before it asks the server.
    await user.type(within(form).getByLabelText(/^New password/), "firstpass123");
    await user.type(within(form).getByLabelText(/^Type it again/), "otherpass123");
    await user.click(within(form).getByRole("button", { name: "Set the password" }));
    expect(within(form).getByText("The two passwords are not the same. Type the same password two times.")).toBeInTheDocument();
    expect(bodies).toHaveLength(0);

    // The server's refusal shows under its field.
    await user.clear(within(form).getByLabelText(/^New password/));
    await user.clear(within(form).getByLabelText(/^Type it again/));
    await user.type(within(form).getByLabelText(/^New password/), "tooshort12");
    await user.type(within(form).getByLabelText(/^Type it again/), "tooshort12");
    await user.click(within(form).getByRole("button", { name: "Set the password" }));
    expect(await within(form).findByText("Use at least 10 characters.")).toBeInTheDocument();

    await user.clear(within(form).getByLabelText(/^New password/));
    await user.clear(within(form).getByLabelText(/^Type it again/));
    await user.type(within(form).getByLabelText(/^New password/), "goodpassword1");
    await user.type(within(form).getByLabelText(/^Type it again/), "goodpassword1");
    await user.click(within(form).getByRole("button", { name: "Set the password" }));
    expect(await screen.findByText(/Lee Locked's password changed\. Their sessions ended\./)).toBeInTheDocument();
    expect(bodies[bodies.length - 1]).toEqual({ password: "goodpassword1", confirmPassword: "goodpassword1" });
    expect(screen.queryByRole("form", { name: "Set password" })).not.toBeInTheDocument();
  });

  it("unlocks an account and signs a person out everywhere after a confirm", async () => {
    let current: Record<string, unknown> = { ...lee };
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([current]))),
      http.post(`${API}/admin/platform/people/${LEE}/unlock`, () => {
        current = { ...current, locked: false, lockedUntil: undefined };
        return HttpResponse.json(current);
      }),
      http.post(`${API}/admin/platform/people/${LEE}/sign-out`, () => HttpResponse.json(current)),
    );
    const { user } = render();
    await user.click(await screen.findByRole("button", { name: "Lee Locked" }));
    const panel = await screen.findByRole("region", { name: "Manage Lee Locked" });
    await user.click(within(panel).getByRole("button", { name: "Unlock" }));
    expect(within(panel).getByText(/The lock after five failed sign-ins ends now/)).toBeInTheDocument();
    await user.click(within(within(panel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Unlock" }));
    expect(await screen.findByText("Lee Locked can sign in again.")).toBeInTheDocument();
    const row = (await screen.findByRole("button", { name: "Lee Locked" })).closest("tr")!;
    expect(within(row).queryByText("Locked")).not.toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: "Lee Locked" }));
    const reopen = await screen.findByRole("region", { name: "Manage Lee Locked" });
    await user.click(within(reopen).getByRole("button", { name: "Sign out everywhere" }));
    await user.click(within(within(reopen).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Sign out everywhere" }));
    expect(await screen.findByText("Lee Locked is signed out everywhere.")).toBeInTheDocument();
  });

  it("lets a super user set their own password and keeps this session", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([olive]))),
      http.put(`${API}/admin/platform/people/${OPS}/password`, () => HttpResponse.json(olive)),
      http.post(`${API}/admin/platform/people/${OPS}/sign-out`, () => HttpResponse.json(olive)),
    );
    const { user } = render("/console/platform/people?filter=super_users");
    const tab = await screen.findByRole("tab", { name: "Superusers" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    await user.click(await screen.findByRole("button", { name: /Olive Ops/ }));
    const panel = await screen.findByRole("region", { name: "Manage Olive Ops" });
    await user.click(within(panel).getByRole("button", { name: "Set my password" }));
    const form = within(panel).getByRole("form", { name: "Set password" });
    await user.type(within(form).getByLabelText(/^New password/), "mynewpassword");
    await user.type(within(form).getByLabelText(/^Type it again/), "mynewpassword");
    await user.click(within(form).getByRole("button", { name: "Set the password" }));
    expect(await screen.findByText("Your password changed. Your other sessions ended. PierKeeper sent you an email that says so.")).toBeInTheDocument();

    await user.click(await screen.findByRole("button", { name: /Olive Ops/ }));
    const reopen = await screen.findByRole("region", { name: "Manage Olive Ops" });
    await user.click(within(reopen).getByRole("button", { name: "Sign out everywhere" }));
    expect(within(reopen).getByText("Sign out everywhere? Your other sessions end. This session stays open.")).toBeInTheDocument();
    await user.click(within(within(reopen).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Sign out everywhere" }));
    expect(await screen.findByText("Your other sessions ended. This session stays open.")).toBeInTheDocument();
  });

  it("lets a super user sign in as active, deactivated, or phone-only non-super users, and blocks super users", async () => {
    const PAT = "55555555-5555-5555-5555-555555555555";
    const BLOCKED = "66666666-6666-6666-6666-666666666666";
    const pat = { ...base, id: PAT, email: "", phone: "+15085550199", name: "Pat Phone", hasPassword: false, emailVerified: false };
    const blocked = { ...base, id: BLOCKED, email: "blocked@x.test", name: "Bob Blocked", status: "deactivated" as const };
    const impersonatedIds: string[] = [];
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/auth/memberships`, () => HttpResponse.json([])),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json({ accounts: [olive, gus, pat, blocked], total: 4, page: 1, pageSize: 50 })),
      http.post(`${API}/admin/platform/people/:id/impersonate`, ({ params }) => {
        const id = String(params.id);
        impersonatedIds.push(id);
        return HttpResponse.json({
          ...defaultMe,
          email: id === PAT ? "" : "gus@x.test",
          displayName: id === PAT ? "Pat Phone" : "Gus Guest",
          isPlatformAdmin: false,
          impersonation: {
            impersonatorId: OPS,
            impersonatorName: "Olive Ops",
            targetName: id === PAT ? "Pat Phone" : "Gus Guest",
            expiresAt: "2026-12-09T18:00:00Z",
          },
        });
      }),
    );

    const { user } = renderWithProviders(<PlatformPeople />, {
      route: "/console/platform/people",
      apex: true,
      routes: [
        { path: "/console/platform/people", element: <PlatformPeople /> },
        { path: "/", element: <h1>Landing page</h1> },
      ],
    });

    await user.click(await screen.findByRole("button", { name: /Olive Ops/ }));
    const olivePanel = await screen.findByRole("region", { name: "Manage Olive Ops" });
    expect(within(olivePanel).getByRole("button", { name: "Sign in as" })).toBeDisabled();
    expect(within(olivePanel).getByText("You cannot sign in as a super user.")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Bob Blocked" }));
    const blockedPanel = await screen.findByRole("region", { name: "Manage Bob Blocked" });
    expect(within(blockedPanel).getByRole("button", { name: "Sign in as" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Pat Phone" }));
    const patPanel = await screen.findByRole("region", { name: "Manage Pat Phone" });
    await user.click(within(patPanel).getByRole("button", { name: "Sign in as" }));
    expect(within(patPanel).getByText(/This account has no email, so no email is sent/)).toBeInTheDocument();
    await user.click(within(within(patPanel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("heading", { name: "Landing page" })).toBeInTheDocument();
    expect(impersonatedIds).toEqual([PAT]);
  });

  it("shows the refusal message when sign-in-as fails", async () => {
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json({ accounts: [gus], total: 1, page: 1, pageSize: 50 })),
      http.post(`${API}/admin/platform/people/${GUS}/impersonate`, () =>
        HttpResponse.json({ message: "You cannot sign in as a super user." }, { status: 403 }),
      ),
    );
    const { user } = render();
    await user.click(await screen.findByRole("button", { name: "Gus Guest" }));
    const panel = await screen.findByRole("region", { name: "Manage Gus Guest" });
    await user.click(within(panel).getByRole("button", { name: "Sign in as" }));
    expect(within(panel).getByText(/PierKeeper sends an email notice to gus@x\.test/)).toBeInTheDocument();
    await user.click(within(within(panel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Sign in" }));
    expect(await screen.findByText("You cannot sign in as a super user.")).toBeInTheDocument();
  });

  it("redirects to the person's town landing page without premature RequireSuperAdmin fallback to /", async () => {
    const orig = window.location.pathname;
    const unregister = registerShell();
    let impersonated = false;
    try {
      server.use(
        http.get(`${API}/auth/me`, () =>
          HttpResponse.json(
            impersonated
              ? {
                  ...defaultMe,
                  email: "gus@x.test",
                  displayName: "Gus Guest",
                  isPlatformAdmin: false,
                  impersonation: {
                    impersonatorId: OPS,
                    impersonatorName: "Olive Ops",
                    targetName: "Gus Guest",
                    expiresAt: "2026-12-09T18:00:00Z",
                  },
                }
              : ops,
          ),
        ),
        http.get(`${API}/auth/memberships`, () =>
          HttpResponse.json({
            identity: { displayName: "Gus Guest", email: "gus@x.test" },
            isPlatformAdmin: false,
            municipalities: [
              { tenantId: "00000000-0000-0000-0000-00000000000a", slug: "ptown", name: "Provincetown Harbor", role: "user", hasActivity: true },
            ],
          }),
        ),
        http.get(`${API}/admin/platform/people`, () => HttpResponse.json({ accounts: [gus], total: 1, page: 1, pageSize: 50 })),
        http.post(`${API}/admin/platform/people/${GUS}/impersonate`, () => {
          impersonated = true;
          return HttpResponse.json({
            ...defaultMe,
            email: "gus@x.test",
            displayName: "Gus Guest",
            isPlatformAdmin: false,
            impersonation: {
              impersonatorId: OPS,
              impersonatorName: "Olive Ops",
              targetName: "Gus Guest",
              expiresAt: "2026-12-09T18:00:00Z",
            },
          });
        }),
      );

      const { user } = renderWithProviders(<PlatformPeople />, {
        route: "/console/platform/people",
        apex: true,
        routes: [
          { path: "/console/platform/people", element: <RequireSuperAdmin><PlatformPeople /></RequireSuperAdmin> },
          { path: "/", element: <h1>Premature root redirect</h1> },
        ],
      });

      await user.click(await screen.findByRole("button", { name: "Gus Guest" }));
      const panel = await screen.findByRole("region", { name: "Manage Gus Guest" });
      await user.click(within(panel).getByRole("button", { name: "Sign in as" }));
      await user.click(within(within(panel).getByRole("group", { name: "Confirm" })).getByRole("button", { name: "Sign in" }));

      await waitFor(() => expect(window.location.pathname).toBe("/ptown"));
      expect(screen.queryByRole("heading", { name: "Premature root redirect" })).toBeNull();
    } finally {
      unregister();
      window.history.replaceState(null, "", orig);
      syncContextFromLocation();
    }
  });

  it("renders mobile cards at 390 px with StateGlyph badges, tabular dates, and inline card management", async () => {
    setViewportWidth(390);
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([olive, lee]))),
    );
    const { user } = render();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    const list = await screen.findByRole("list", { name: "User Accounts" });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);

    const leeCard = within(list).getByRole("button", { name: "Lee Locked" }).closest("li")!;
    expect(within(leeCard).getByText("Provincetown, Truro")).toBeInTheDocument();
    expect(within(leeCard).getByText("Feb 10, 2026")).toHaveClass("tideline-tabular");
    expect(leeCard.querySelector('svg[data-state="asked_for"][data-shape="halo-dot"]')).not.toBeNull();

    // Tap the card to open inline management controls inside the card; clicking non-interactive text inside keeps it open.
    await user.click(within(leeCard).getByRole("button", { name: "Lee Locked" }));
    const panel = await within(leeCard).findByRole("region", { name: "Manage Lee Locked" });
    await user.click(within(panel).getByRole("button", { name: "Unlock" }));
    const confirmText = within(panel).getByText(/The lock after five failed sign-ins ends now/);
    await user.click(confirmText);
    expect(within(leeCard).getByRole("region", { name: "Manage Lee Locked" })).toBeInTheDocument();
    await user.click(within(panel).getByRole("button", { name: "Close" }));
    expect(within(leeCard).queryByRole("region", { name: "Manage Lee Locked" })).not.toBeInTheDocument();
  });

  it("shows an inline error with Retry when loading user accounts fails", async () => {
    let fail = true;
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () =>
        fail ? HttpResponse.json({ message: "Database offline." }, { status: 500 }) : HttpResponse.json(page([olive])),
      ),
    );
    const { user } = render();
    expect(await screen.findByRole("alert")).toHaveTextContent("Database offline.");
    fail = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("button", { name: /Olive Ops/ })).toBeInTheDocument();
  });

  it("hydrates server table preferences and lets explicit URL ?filter= override saved activeView", async () => {
    setViewportWidth(1440);
    const seenPeopleQueries: string[] = [];
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, ({ request }) => {
        const search = new URL(request.url).search;
        seenPeopleQueries.push(search);
        if (search.includes("filter=locked")) return HttpResponse.json(page([lee]));
        if (search.includes("filter=super_users")) return HttpResponse.json(page([olive]));
        return HttpResponse.json(page([olive, gus, lee]));
      }),
      http.get(`${API}/admin/table-preferences`, () =>
        HttpResponse.json({
          items: [
            {
              listKey: "platform-user-accounts",
              schemaVersion: 1,
              columns: {
                order: ["name", "status", "email", "phone", "authorities", "role", "programRole", "createdAt"],
                hidden: ["phone", "authorities"],
              },
              density: "compact",
              activeView: "locked",
              updatedAt: "2026-12-14T22:00:00Z",
            },
          ],
        }),
      ),
    );

    // Without ?filter= in URL, saved activeView="locked" is applied automatically.
    const first = render("/console/platform/people");
    const table = await screen.findByRole("table", { name: "User Accounts" });
    await waitFor(() => expect(table).toHaveAttribute("data-density", "compact"));
    await waitFor(() => expect(seenPeopleQueries).toContain("?filter=locked"));
    expect(screen.getByRole("tab", { name: "Locked" })).toHaveAttribute("aria-selected", "true");
    const headers = within(table)
      .getAllByRole("columnheader")
      .map((th) => th.textContent?.replace(/[↑↓↕]/g, "").trim());
    expect(headers).toEqual(["Name", "Status", "Email", "Role", "Program role", "Created"]);
    first.unmount();

    // With explicit ?filter=super_users in URL, URL takes precedence over saved activeView="locked".
    render("/console/platform/people?filter=super_users");
    const table2 = await screen.findByRole("table", { name: "User Accounts" });
    await waitFor(() => expect(table2).toHaveAttribute("data-density", "compact"));
    expect(screen.getByRole("tab", { name: "Superusers" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Locked" })).toHaveAttribute("aria-selected", "false");
  });

  it("persists column, density, and view changes via PUT and resets columns via DELETE", async () => {
    setViewportWidth(1440);
    const puts: Array<{ listKey: string; body: Record<string, unknown> }> = [];
    const deletes: string[] = [];
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([olive, gus, lee]))),
      http.put(`${API}/admin/table-preferences/:listKey`, async ({ params, request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push({ listKey: String(params.listKey), body });
        return HttpResponse.json({
          listKey: String(params.listKey),
          ...body,
          updatedAt: "2026-12-14T22:00:00Z",
        });
      }),
      http.delete(`${API}/admin/table-preferences/:listKey`, ({ params }) => {
        deletes.push(String(params.listKey));
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = render();
    await screen.findByRole("table", { name: "User Accounts" });

    // Toggle Compact density -> PUT
    await user.click(screen.getByRole("button", { name: "Compact" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].listKey).toBe("platform-user-accounts");
    expect(puts[0].body.density).toBe("compact");

    // Switch view tab -> PUT
    await user.click(screen.getByRole("tab", { name: "Locked" }));
    await waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[1].body.activeView).toBe("locked");

    // Hide Email column -> PUT
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("checkbox", { name: /Email/ }));
    await waitFor(() => expect(puts).toHaveLength(3));
    expect((puts[2].body.columns as { hidden: string[] }).hidden).toContain("email");
    expect(window.localStorage.getItem(columnsStorageKey("platform-user-accounts"))).toBeTruthy();

    // Reset to default -> Done -> DELETE (not PUT) and localStorage stays cleared.
    await user.click(within(panel).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(deletes).toEqual(["platform-user-accounts"]));
    await user.click(within(panel).getByRole("button", { name: "Done" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(puts).toHaveLength(3);
    expect(window.localStorage.getItem(columnsStorageKey("platform-user-accounts"))).toBeNull();

    // Reset to default -> toggle column -> Done -> PUT IS called.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel2 = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel2).getByRole("button", { name: "Reset to default" }));
    await waitFor(() => expect(deletes).toHaveLength(2));
    await user.click(within(panel2).getByRole("checkbox", { name: /Phone/ }));
    await waitFor(() => expect(puts).toHaveLength(4));
    await user.click(within(panel2).getByRole("button", { name: "Done" }));
    await waitFor(() => expect(puts).toHaveLength(5));
  });

  it("shows inline error with Retry when loading, saving density, or resetting columns fails", async () => {
    setViewportWidth(1440);
    let failGet = true;
    let failPut = true;
    let failDelete = true;
    server.use(
      http.get(`${API}/auth/me`, () => HttpResponse.json(ops)),
      http.get(`${API}/admin/platform/people`, () => HttpResponse.json(page([olive]))),
      http.get(`${API}/admin/table-preferences`, () =>
        failGet
          ? HttpResponse.json({ message: "Could not load preferences." }, { status: 500 })
          : HttpResponse.json({ items: [] }),
      ),
      http.put(`${API}/admin/table-preferences/:listKey`, async ({ params, request }) => {
        if (failPut) {
          return HttpResponse.json({ message: "Could not save density." }, { status: 500 });
        }
        const body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ listKey: String(params.listKey), ...body, updatedAt: "2026-12-14T22:00:00Z" });
      }),
      http.delete(`${API}/admin/table-preferences/:listKey`, () =>
        failDelete
          ? HttpResponse.json({ message: "Could not reset columns." }, { status: 500 })
          : new HttpResponse(null, { status: 204 }),
      ),
    );

    const { user } = render();
    const loadAlert = await screen.findByRole("alert");
    expect(loadAlert).toHaveTextContent("Could not load preferences.");

    failGet = false;
    await user.click(within(loadAlert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());

    // Density save failure -> toolbar alert + Retry
    await user.click(screen.getByRole("button", { name: "Compact" }));
    const saveAlert = await screen.findByRole("alert");
    expect(saveAlert).toHaveTextContent("Could not save density.");
    failPut = false;
    await user.click(within(saveAlert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());

    // Column reset failure -> panel alert + Retry
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("button", { name: "Reset to default" }));
    const resetAlert = await within(panel).findByRole("alert");
    expect(resetAlert).toHaveTextContent("Could not reset columns.");
    failDelete = false;
    await user.click(within(panel).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(panel).queryByRole("alert")).not.toBeInTheDocument());
  });
});
