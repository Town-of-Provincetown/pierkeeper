import { describe, it, expect, beforeEach, vi } from "vitest";
import { useRef } from "react";
import { fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Routes, Route } from "react-router";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, defaultMe, loggedOutMeHandler } from "../test/server";
import { AppLayout, useNavArea } from "./AppLayout";
import { isActive, navAreaForPath } from "./navLinks";

let mounts = 0;
// A stand-in page. `area="none"` hides the bar, the way the marketing page does.
function Page({ name, area }: { name: string; area?: "none" }) {
  const counted = useRef(false);
  if (!counted.current) {
    counted.current = true;
    mounts++;
  }
  useNavArea(area ?? null);
  return <h1>{name}</h1>;
}

function app(route: string) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<Page name="Map page" />} />
        <Route path="/explore" element={<Page name="Explore page" />} />
        <Route path="/applications" element={<Page name="My permits page" />} />
        <Route path="/account/vessels" element={<Page name="Vessels page" />} />
        <Route path="/console/permits" element={<Page name="Console page" />} />
        <Route path="/console/users" element={<Page name="Users page" />} />
        <Route path="/permits/:key" element={<Page name="Record page" />} />
        <Route path="/welcome" element={<Page name="Marketing page" area="none" />} />
      </Route>
    </Routes>,
    { route },
  );
}

beforeEach(() => {
  mounts = 0;
  server.use(http.get("*/api/v1/admin/applications/open-count", () => HttpResponse.json({ count: 3 })));
});


// A link in the admin side menu, found again on every call: the menu re-renders when the
// signed-in state and the counts arrive, so an element found earlier can be a detached copy.
// The "Arrange menu" button is disabled until the saved menu order loads. A click on it
// before then does nothing, so wait until it is enabled.
async function arrangeButton(menu: HTMLElement) {
  const button = within(menu).getByRole("button", { name: "Arrange menu" });
  await waitFor(() => expect(button).toBeEnabled());
  return button;
}

function adminMenuLink(name: RegExp) {
  const menu = screen.getByRole("complementary", { name: "Admin pages" });
  return within(menu).getByRole("link", { name });
}

describe("resident bar", () => {
  it.each(["/", "/explore"])("keeps the map on %s within the visible browser height below the banner", async (path) => {
    server.use(loggedOutMeHandler);
    app(path);
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(bar.closest("[data-floating-bar]")).toHaveClass("min-h-[calc(100dvh-var(--env-banner-h,0px))]");
  });

  it("renders a floating glass bar with chart search on / and /explore and a root brand link", async () => {
    server.use(loggedOutMeHandler);
    app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const header = bar.closest("header")!;
    expect(header).toHaveClass("tideline-glass-place", "fixed", "inset-x-3", "rounded-2xl");
    expect(header).not.toHaveClass("ocean-bar");
    expect(within(bar).getByRole("combobox", { name: "Search harbors, towns, or moorings" })).toBeInTheDocument();
    expect(within(bar).getByRole("link", { name: "Provincetown Harbor" })).toHaveAttribute("href", "/");
    expect(await within(bar).findByRole("link", { name: "Create account" })).toHaveClass("bg-tideline-magenta");

    app("/explore");
    const exploreBar = (await screen.findAllByRole("navigation", { name: "Main" })).at(-1)!;
    expect(exploreBar.closest("header")).toHaveClass("tideline-glass-place");
    expect(within(exploreBar).getByRole("combobox", { name: "Search harbors, towns, or moorings" })).toBeInTheDocument();
  });

  it("renders the solid OceanBar without chart search on non-chart pages", async () => {
    app("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const header = bar.closest("header")!;
    expect(header).toHaveClass("ocean-bar", "resident-bar");
    expect(header).not.toHaveClass("tideline-glass-place");
    expect(within(bar).queryByRole("combobox", { name: "Search harbors, towns, or moorings" })).not.toBeInTheDocument();
    expect(within(bar).getByRole("link", { name: "Provincetown Harbor" })).toHaveAttribute("href", "/");
  });

  it("sends a visitor to the root sign-in with the page they are on in next", async () => {
    server.use(loggedOutMeHandler);
    app("/permits/PV-1?tab=docs");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(await within(bar).findByRole("link", { name: "Sign in" })).toHaveAttribute(
      "href", "/login?next=%2Fprovincetown%2Fpermits%2FPV-1%3Ftab%3Ddocs",
    );
    expect(within(bar).getByRole("link", { name: "Create account" })).toHaveAttribute(
      "href", "/register?next=%2Fprovincetown%2Fpermits%2FPV-1%3Ftab%3Ddocs",
    );
  });

  it("shows the public links and the sign-in doors to a visitor", async () => {
    server.use(loggedOutMeHandler);
    app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    // The doors go to the root sign-in pages, and ?next= is this page of the town.
    expect(await within(bar).findByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login?next=%2Fprovincetown%2F");
    expect(within(bar).getByRole("link", { name: "Create account" })).toHaveAttribute("href", "/register?next=%2Fprovincetown%2F");
    expect(within(bar).getByRole("link", { name: "Map" })).toHaveAttribute("aria-current", "page");
    expect(within(bar).getByRole("link", { name: "Available" })).toHaveAttribute("href", "/available");
    expect(within(bar).getByRole("link", { name: "Apply" })).toHaveAttribute("href", "/apply");
    expect(within(bar).queryByRole("link", { name: "My permits" })).not.toBeInTheDocument();
    expect(within(bar).queryByRole("link", { name: /Manage harbor/ })).not.toBeInTheDocument();
    expect(within(bar).queryByRole("link", { name: "Platform admin" })).not.toBeInTheDocument();
  });

  it("gives a customer their own links and account menu, and no admin door", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })));
    const { user } = app("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(await within(bar).findByRole("link", { name: "My permits" })).toHaveAttribute("aria-current", "page");

    await user.click(within(bar).getByRole("button", { name: /Pat Boater/ }));
    expect(within(bar).getByRole("link", { name: "My vessels" })).toHaveAttribute("href", "/account/vessels");
    expect(within(bar).getByRole("link", { name: "My insurance" })).toHaveAttribute("href", "/account/insurance");
    expect(within(bar).getByRole("button", { name: "Sign out" })).toBeInTheDocument();
    expect(within(bar).queryByRole("link", { name: /Manage harbor/ })).not.toBeInTheDocument();
    expect(within(bar).queryByRole("link", { name: /Console/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Admin" })).not.toBeInTheDocument();
  });

  it("shows a customer what they owe, linked to Payments", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })),
      http.get("*/api/v1/me/account", () =>
        HttpResponse.json({ dueCents: 4200, openInvoiceCount: 2, unbilledCents: 500, unbilledCount: 1, lines: [] }),
      ),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const owed = await within(bar).findByRole("link", { name: "Balance due $42.00. See your payments." });
    expect(owed).toHaveTextContent("$42.00 due");
    expect(owed).toHaveAttribute("href", "/account/payments");
    await user.click(within(bar).getByRole("button", { name: /Pat Boater/ }));
    expect(within(bar).getByRole("link", { name: "Payments" })).toHaveAttribute("href", "/account/payments");
  });

  it("shows no balance button when nothing is owed", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })));
    app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    await within(bar).findByRole("button", { name: /Pat Boater/ });
    expect(within(bar).queryByRole("link", { name: /See your payments/ })).toBeNull();
  });

  it("shows no Manage harbor, Platform admin, or Console link to town admins or superusers in the top bar", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "admin", isPlatformAdmin: true, displayName: "Ada Admin" })),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(await within(bar).findByRole("button", { name: /Ada Admin/ })).toBeInTheDocument();
    expect(within(bar).queryByRole("link", { name: /Manage harbor/ })).toBeNull();
    expect(within(bar).queryByRole("link", { name: "Platform admin" })).toBeNull();
    await user.click(within(bar).getByRole("button", { name: /Ada Admin/ }));
    expect(within(bar).queryByRole("link", { name: /Console/i })).toBeNull();
    expect(within(bar).queryByRole("link", { name: /Manage/i })).toBeNull();
    expect(within(bar).getByRole("button", { name: "Sign out" })).toBeInTheDocument();

    // Also absent at the root for a superuser.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "", realm: "platform", isPlatformAdmin: true, displayName: "Ada Admin" })),
    );
    renderWithProviders(
      <Routes><Route element={<AppLayout />}><Route path="/" element={<Page name="Map page" />} /></Route></Routes>,
      { apex: true, route: "/" },
    );
    const rootBar = (await screen.findAllByRole("navigation", { name: "Main" })).at(-1)!;
    await within(rootBar).findByRole("button", { name: /Ada Admin/ });
    expect(within(rootBar).queryByRole("link", { name: "Platform admin" })).toBeNull();
    expect(within(rootBar).queryByRole("link", { name: /Manage harbor/ })).toBeNull();
  });

  it("uses light surface styling on the floating bar mobile menu", async () => {
    server.use(loggedOutMeHandler);
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const bell = within(bar).queryByRole("button", { name: /Notifications/ });
    expect(bell).toBeNull();
    await user.click(within(bar).getByRole("button", { name: "Open menu" }));
    const mobile = screen.getByRole("navigation", { name: "Mobile" });
    expect(mobile).toHaveClass("bg-tideline-paper/95", "rounded-b-2xl");
    expect(within(mobile).queryByRole("link", { name: /Manage harbor/ })).toBeNull();
    expect(within(mobile).queryByRole("link", { name: "Platform admin" })).toBeNull();
  });

  it("uses dark ink on the notification bell in floating bar mode", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })));
    app("/");
    const bell = await screen.findByRole("button", { name: /Notifications/ });
    expect(bell).toHaveClass("text-slate-600");
    expect(bell).not.toHaveClass("text-sky-100");
  });

  it("shows the unread conversations beside Messages in the account menu", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })),
      http.get("*/api/v1/me/inbox/count", () => HttpResponse.json({ unread: 2 })),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    await user.click(await within(bar).findByRole("button", { name: /Pat Boater/ }));
    const messages = within(bar).getByRole("link", { name: /^Messages/ });
    expect(messages).toHaveAttribute("href", "/account/messages");
    await waitFor(() => expect(within(messages).getByLabelText("2 unread conversations")).toBeInTheDocument());
  });

  it("marks the current mobile link and closes the menu after navigating to an account page", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })));
    const { user } = app("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    await within(bar).findByRole("link", { name: "My permits" });
    await user.click(within(bar).getByRole("button", { name: "Open menu" }));
    const mobile = screen.getByRole("navigation", { name: "Mobile" });
    expect(within(bar).getByRole("button", { name: "Close menu" })).toHaveAttribute("aria-controls", mobile.id);
    expect(within(mobile).getByRole("link", { name: "My permits" })).toHaveAttribute("aria-current", "page");
    await user.click(within(mobile).getByRole("link", { name: "My vessels" }));
    expect(await screen.findByRole("heading", { name: "Vessels page" })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Mobile" })).not.toBeInTheDocument();
    expect(within(bar).getByRole("button", { name: "Open menu" })).toHaveAttribute("aria-expanded", "false");
  });
});

describe("admin area", () => {
  it("replaces the resident bar with the admin bar and the admin menu", async () => {
    app("/console/users");
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    expect(within(bar).getByText("Management Panel")).toBeInTheDocument();
    expect(within(bar).getByRole("link", { name: "← Exit admin" })).toHaveAttribute("href", "/");
    expect(screen.queryByRole("navigation", { name: "Main" })).not.toBeInTheDocument();

    const menu = screen.getByRole("complementary", { name: "Admin pages" });
    // The menu fills in once the signed-in person is known (its links follow permissions).
    expect(await within(menu).findByText("Helm Station")).toBeInTheDocument();
    expect(within(menu).getByText("Engine Room")).toBeInTheDocument();
    expect(within(menu).getByRole("link", { name: "People" })).toHaveAttribute("aria-current", "page");
    expect(within(menu).getByRole("link", { name: "Permits" })).toHaveAttribute("href", "/console/permit-types");
    expect(within(menu).getByRole("link", { name: "Harbor settings" })).toHaveAttribute("href", "/console/harbor");
    // Issuing a permit in person is a top-level action: first in the menu, and in the bar.
    expect(within(menu).getByRole("link", { name: "Issue a permit" })).toHaveAttribute("href", "/console/issue");
    expect(within(bar).getByRole("link", { name: "+ Issue a permit" })).toHaveAttribute("href", "/console/issue");
    await waitFor(() => expect(within(adminMenuLink(/Review Applications/)).getByText("3")).toBeInTheDocument());
    // A tenant admin who is not a platform admin has no Platform group.
    expect(within(menu).queryByText("Platform")).not.toBeInTheDocument();
  });

  it("shows Messages to every admin, without a permission, with the unread conversations", async () => {
    server.use(http.get("*/api/v1/admin/inbox/count", () => HttpResponse.json({ unread: 4 })));
    app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    expect(await within(menu).findByRole("link", { name: /^Send Messages/ })).toHaveAttribute("href", "/console/messages");
    await waitFor(() => expect(within(adminMenuLink(/^Send Messages/)).getByLabelText("4 unread conversations")).toBeInTheDocument());
  });

  it("shows a capped unread count as 999+", async () => {
    server.use(http.get("*/api/v1/admin/inbox/count", () => HttpResponse.json({ unread: 1000, capped: true })));
    app("/console/users");
    await screen.findByRole("complementary", { name: "Admin pages" });
    await waitFor(() =>
      expect(within(adminMenuLink(/^Send Messages/)).getByLabelText("More than 999 unread conversations")).toHaveTextContent("999+"),
    );
  });

  it("offers Sell only to an admin with the sales.record permission", async () => {
    app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    // Wait for the real menu: before the person is known, Sell is absent for every admin.
    expect(await within(menu).findByRole("link", { name: "Manage Products" })).toHaveAttribute("href", "/console/products");
    expect(within(menu).queryByRole("link", { name: "Sell a Product" })).toBeNull();
    expect(screen.queryByRole("link", { name: "+ Sell a Product" })).toBeNull();
  });

  it("puts Sell beside Issue a permit, in the menu and the bar, with the permission", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["sales.record"] })));
    app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    const bar = screen.getByRole("navigation", { name: "Admin" });
    expect(await within(menu).findByRole("link", { name: "Sell a Product" })).toHaveAttribute("href", "/console/sell");
    expect(within(bar).getByRole("link", { name: "+ Sell a Product" })).toHaveAttribute("href", "/console/sell");
    const work = within(menu).getAllByRole("link").map((l) => l.textContent);
    expect(work.indexOf("Sell a Product")).toBe(work.indexOf("Issue a permit") + 1);
  });

  it("lists Logbook first in Helm Station by default", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["sales.record"] })));
    app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    expect(await within(menu).findByRole("link", { name: "Logbook" })).toHaveAttribute("href", "/console/activity");
    const work = within(menu).getAllByRole("link").map((l) => l.textContent);
    expect(work[0]).toBe("Logbook");
  });

  it("Exit admin returns to the resident area", async () => {
    const { user } = app("/console/users");
    await user.click(await screen.findByRole("link", { name: "← Exit admin" }));
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Main" })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Admin" })).not.toBeInTheDocument();
  });

  it("the URL alone decides the area: a shared record URL stays in the resident area for an admin", async () => {
    app("/permits/P-1");
    expect(await screen.findByRole("heading", { name: "Record page" })).toBeInTheDocument();
    expect(await screen.findByRole("navigation", { name: "Main" })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Admin" })).not.toBeInTheDocument();
  });

  it("a page with its own header gets no bar", async () => {
    app("/welcome");
    expect(await screen.findByRole("heading", { name: "Marketing page" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("navigation", { name: "Main" })).not.toBeInTheDocument());
    expect(screen.queryByRole("navigation", { name: "Admin" })).not.toBeInTheDocument();
    // Hiding the bar did not mount the page a second time.
    expect(mounts).toBe(1);
  });
});

describe("navLinks", () => {
  it("puts /console and legacy /admin paths in the admin area and everything else in the resident area", () => {
    expect(navAreaForPath("/console/users")).toBe("admin");
    expect(navAreaForPath("/console")).toBe("admin");
    expect(navAreaForPath("/admin/users")).toBe("admin");
    expect(navAreaForPath("/admin")).toBe("admin");
    expect(navAreaForPath("/administrator")).toBe("resident");
    expect(navAreaForPath("/consoles")).toBe("resident");
    expect(navAreaForPath("/permits/P-1")).toBe("resident");
  });

  it("matches whole path segments and ignores the query", () => {
    const permits = { to: "/console/permits?tab=queue", label: "P", activeFor: ["/console/applications/"] };
    expect(isActive(permits, "/console/permits")).toBe(true);
    expect(isActive(permits, "/console/permit-types")).toBe(false);
    expect(isActive(permits, "/console/applications/abc")).toBe(true);
    expect(isActive({ to: "/", label: "Map" }, "/apply")).toBe(false);
    // The one Permits entry is also current on the Locations pages, but not on the records.
    const types = { to: "/console/permit-types", label: "Permits", activeFor: ["/console/inventory"] };
    expect(isActive(types, "/console/inventory")).toBe(true);
    expect(isActive(types, "/console/inventory/kayak-racks")).toBe(true);
    expect(isActive(types, "/console/inventory-records/abc")).toBe(false);
  });
});

describe("personal admin menu", () => {
  function preferences(initial: string[] = [], platform = false) {
    let order = initial;
    let fail = false;
    const writes: string[][] = [];
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, isPlatformAdmin: platform, adminNavigationOrder: order })),
      http.put("*/api/v1/admin/navigation", async ({ request }) => {
        const body = await request.json() as { order: string[] };
        writes.push(body.order);
        if (fail) return HttpResponse.json({ message: "Menu storage unavailable." }, { status: 500 });
        order = body.order;
        return HttpResponse.json({ order });
      }),
    );
    return { writes, fail: () => { fail = true; }, succeed: () => { fail = false; } };
  }

  it("keeps all headings visible during arrangement and autosaves a moved section immediately", async () => {
    const prefs = preferences([], true);
    const first = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    await first.user.click(await arrangeButton(menu));
    // A superuser sees Platform, Compliance and Tracker inside a town console too.
    expect(within(menu).getByRole("heading", { name: "Platform" })).toBeInTheDocument();
    expect(within(menu).getByRole("heading", { name: "Compliance" })).toBeInTheDocument();
    expect(within(menu).getByRole("heading", { name: "Tracker" })).toBeInTheDocument();
    for (const section of ["Helm Station", "Manifest", "Engine Room"]) {
      expect(within(menu).getByRole("heading", { name: section })).toBeInTheDocument();
      expect(within(menu).getByRole("button", { name: `Move ${section} section` })).toBeInTheDocument();
    }
    expect(within(menu).queryByRole("button", { name: "Save order" })).toBeNull();
    expect(within(menu).queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(within(menu).getByRole("button", { name: "Done" })).toBeInTheDocument();

    const setup = within(menu).getByRole("button", { name: "Move Engine Room section" });
    setup.focus(); await first.user.keyboard("{Home}");
    expect(setup).toHaveFocus();
    expect(within(menu).getAllByRole("heading")[0]).toHaveTextContent("Engine Room");
    expect(within(within(menu).getByRole("region", { name: "Engine Room" })).getByRole("button", { name: "Move Manage Products" })).toBeInTheDocument();
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    expect(prefs.writes[0][0]).toBe("section:setup");
    expect(await within(menu).findByText("Saved ✓")).toBeInTheDocument();

    await first.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(within(menu).getAllByRole("link")[0]).toHaveTextContent("Harbor settings");
    first.unmount(); app("/console/users");
    const restored = await screen.findByRole("complementary", { name: "Admin pages" });
    await waitFor(() => expect(within(restored).getAllByRole("heading")[0]).toHaveTextContent("Engine Room"));
    expect(within(restored).queryByRole("heading", { name: "Your menu" })).toBeNull();
  });

  it("autosaves pointer drag moves immediately on drop", async () => {
    const prefs = preferences();
    const { user } = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    await user.click(await arrangeButton(menu));

    const handle = within(menu).getByRole("button", { name: "Move Manage Products" });
    const targetRegion = within(menu).getByRole("region", { name: "Helm Station" });
    const origElementFromPoint = document.elementFromPoint;
    document.elementFromPoint = vi.fn(() => targetRegion);
    try {
      fireEvent.pointerDown(handle, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
      fireEvent.pointerUp(handle, { button: 0, clientX: 10, clientY: 5, pointerId: 1 });
    } finally {
      document.elementFromPoint = origElementFromPoint;
    }

    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    expect(prefs.writes[0].slice(0, 2)).toEqual(["section:work", "/console/products"]);
    expect(await within(menu).findByText("Saved ✓")).toBeInTheDocument();
  });

  it("moves links between sections without removing headings, and retains their origin description", async () => {
    const prefs = preferences();
    const first = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    await first.user.click(await arrangeButton(menu));
    within(menu).getByRole("button", { name: "Move Manage Products" }).focus();
    await first.user.keyboard("{Home}");
    const work = within(menu).getByRole("region", { name: "Helm Station" });
    expect(within(work).getByRole("button", { name: "Move Manage Products" })).toHaveFocus();
    expect(within(menu).getByRole("heading", { name: "Engine Room" })).toBeInTheDocument();
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    await first.user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes[0].slice(0, 2)).toEqual(["section:work", "/console/products"]);
    expect(within(work).getByRole("link", { name: "Manage Products" })).toHaveAccessibleDescription("Engine Room section");
    expect(within(menu).getByRole("link", { name: "People" })).toHaveAttribute("aria-current", "page");
    first.unmount(); app("/console/users");
    const restored = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(restored).findByRole("link", { name: "Manage Products" });
    expect(within(within(restored).getByRole("region", { name: "Helm Station" })).getAllByRole("link")[0]).toHaveTextContent("Manage Products");
  });

  it("keeps an empty section as a drop target and permits reordering it", async () => {
    const prefs = preferences();
    const first = app("/console/users");
    const { user } = first;
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    await user.click(await arrangeButton(menu));
    for (const name of ["Issue a permit", "Logbook", "Review Applications", "Send Messages"]) {
      within(menu).getByRole("button", { name: `Move ${name}` }).focus();
      await user.keyboard("{End}");
    }
    const work = within(menu).getByRole("region", { name: "Helm Station" });
    expect(within(work).getByRole("heading", { name: "Helm Station" })).toBeInTheDocument();
    expect(within(work).getByText("Drop links here.")).toBeInTheDocument();
    within(work).getByRole("button", { name: "Move Helm Station section" }).focus();
    await user.keyboard("{End}");
    expect(within(menu).getAllByRole("heading").at(-1)).toHaveTextContent("Helm Station");
    await waitFor(() => expect(prefs.writes.length).toBeGreaterThanOrEqual(1));
    // The server has the write; wait for its answer before the menu closes.
    expect(await within(menu).findByText("Saved ✓")).toBeInTheDocument();
    await user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    first.unmount(); app("/console/users");
    const restored = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(restored).findByRole("link", { name: "People" });
    const empty = within(restored).getByRole("region", { name: "Helm Station" });
    expect(within(empty).getByRole("heading", { name: "Helm Station" })).toBeInTheDocument();
    expect(within(empty).getByText("No menu items.")).toBeInTheDocument();
  });

  it("reads legacy orders while retaining link order within each section", async () => {
    preferences(["/admin/products", "/admin/activity"]);
    app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "Manage Products" });
    expect(within(menu).getAllByRole("heading")[0]).toHaveTextContent("Engine Room");
    expect(within(within(menu).getByRole("region", { name: "Engine Room" })).getAllByRole("link")[0]).toHaveTextContent("Manage Products");
    expect(within(within(menu).getByRole("region", { name: "Helm Station" })).getAllByRole("link")[0]).toHaveTextContent("Logbook");
  });

  it("preserves hidden links and sections without granting navigation access", async () => {
    const prefs = preferences(["section:platform", "/admin/municipalities", "section:work", "/admin/sell", "section:setup", "/admin/products"]);
    const { user } = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    expect(within(menu).queryByRole("link", { name: "Sell a Product" })).toBeNull();
    expect(within(menu).queryByRole("heading", { name: "Platform" })).toBeNull();
    await user.click(await arrangeButton(menu));
    within(menu).getByRole("button", { name: "Move Engine Room section" }).focus();
    await user.keyboard("{Home}");
    await waitFor(() => expect(prefs.writes).toHaveLength(1));
    await user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
    expect(prefs.writes[0]).toContain("/console/sell");
    expect(prefs.writes[0]).toContain("/console/authorities");
    expect(prefs.writes[0]).toContain("section:platform");
    expect(within(menu).queryByRole("link", { name: "Authority" })).toBeNull();
  });

  it("restores default sections at once and exits arrangement on Done", async () => {
    const prefs = preferences(["section:setup", "/console/products", "section:work", "section:platform"]);
    const { user } = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "Manage Products" });
    await user.click(await arrangeButton(menu));
    expect(within(menu).getAllByRole("heading")[0]).toHaveTextContent("Engine Room");
    await user.click(within(menu).getByRole("button", { name: "Restore default" }));
    await waitFor(() => expect(prefs.writes).toEqual([[]]));
    expect(await within(menu).findByText("Saved ✓")).toBeInTheDocument();
    expect(within(menu).getAllByRole("heading")[0]).toHaveTextContent("Helm Station");
    expect(within(menu).getByRole("button", { name: "Restore default" })).toBeDisabled();
    await user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
  });

  it("keeps layout edits available and offers Retry when saving fails", async () => {
    const prefs = preferences(); prefs.fail();
    const { user } = app("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "People" });
    await user.click(await arrangeButton(menu));
    within(menu).getByRole("button", { name: "Move Engine Room section" }).focus();
    await user.keyboard("{Home}");
    expect(await screen.findByText("Menu storage unavailable.")).toBeInTheDocument();
    expect(within(menu).getAllByRole("heading")[0]).toHaveTextContent("Engine Room");

    // Done stays open while save fails; Retry recovers and allows Done to close.
    await user.click(within(menu).getByRole("button", { name: "Done" }));
    expect(within(menu).getByRole("button", { name: "Done" })).toBeInTheDocument();

    prefs.succeed();
    await user.click(within(menu).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(within(menu).getByText("Saved ✓")).toBeInTheDocument());
    await user.click(within(menu).getByRole("button", { name: "Done" }));
    await within(menu).findByRole("button", { name: "Arrange menu" });
  });
});
