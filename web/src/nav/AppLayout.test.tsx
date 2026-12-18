import { describe, it, expect, beforeEach, vi } from "vitest";
import { useRef } from "react";
import { fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Routes, Route } from "react-router";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server, defaultMe, loggedOutMeHandler } from "../test/server";
import { AppLayout, useNavArea } from "./AppLayout";
import { isActive, navAreaForPath } from "./navLinks";
import { registerShell, syncContextFromLocation } from "../tenant/context";
import { resetTownCache } from "../tenant/townCache";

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
        <Route path="/console/platform/people" element={<Page name="Platform accounts page" />} />
        <Route path="/permits/:key" element={<Page name="Record page" />} />
        <Route path="/welcome" element={<Page name="Marketing page" area="none" />} />
      </Route>
    </Routes>,
    { route },
  );
}

beforeEach(() => {
  mounts = 0;
  mapMock.reset();
  resetTownCache();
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
    expect(within(bar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
    const brandLink = within(bar).getByRole("link", { name: "Provincetown Harbor" });
    expect(brandLink).toHaveAttribute("href", "/");
    expect(brandLink).toHaveClass("sm:max-w-56");
    const brandLabel = within(brandLink).getByText("Provincetown Harbor");
    expect(brandLabel).toHaveClass("sm:truncate");
    expect(brandLabel).not.toHaveClass("truncate");
    expect(await within(bar).findByRole("link", { name: "Create account" })).toHaveClass("bg-tideline-magenta");

    app("/explore");
    const exploreBar = (await screen.findAllByRole("navigation", { name: "Main" })).at(-1)!;
    expect(exploreBar.closest("header")).toHaveClass("tideline-glass-place");
    expect(within(exploreBar).getByRole("combobox", { name: /^Search harbors, towns/ })).toBeInTheDocument();
  });

  it("renders the Tideline Paper ResidentBar inside a Glass Task sheet on Customer routes", async () => {
    let membershipsCalls = 0;
    server.use(
      http.get("*/api/v1/auth/memberships", () => {
        membershipsCalls += 1;
        return HttpResponse.json({ identity: { displayName: "", email: "" }, municipalities: [], isPlatformAdmin: false });
      }),
    );
    app("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const header = bar.closest("header")!;
    expect(header).toHaveClass("tideline-type", "bg-tideline-paper/92");
    expect(header).not.toHaveClass("tideline-glass-place");
    expect(document.querySelector('[data-resident-veil="1"]')).toBeInTheDocument();
    const residentSheet = document.querySelector('[data-resident-sheet="1"]');
    expect(residentSheet).toHaveClass("tideline-glass-task", "max-w-6xl");
    const backdropWrapper = document.querySelector('[data-chart-backdrop-wrapper="1"]') as HTMLElement;
    expect(backdropWrapper).toHaveClass("z-0");
    expect(backdropWrapper.style.backgroundColor).toBe("");
    expect(within(bar).queryByRole("combobox", { name: /^Search harbors, towns/ })).not.toBeInTheDocument();
    expect(within(bar).getByRole("link", { name: "Provincetown Harbor" })).toHaveAttribute("href", "/");
    await within(bar).findByRole("link", { name: "My permits" });
    expect(membershipsCalls).toBe(0);
  });

  it("dismisses the Customer Glass Task sheet via frosted margin, Esc, ← Chart, or mobile Back to chart", async () => {
    const { user, unmount } = app("/account/vessels");
    await screen.findByRole("navigation", { name: "Main" });
    const veil = document.querySelector('[data-resident-veil="1"]') as HTMLElement;
    expect(veil).toBeInTheDocument();

    // Clicking inside the sheet stays on the Customer route.
    await user.click(document.querySelector('[data-resident-sheet="1"]') as HTMLElement);
    expect(screen.queryByRole("heading", { name: "Map page" })).toBeNull();

    // Clicking the frosted chart margin returns to /.
    await user.click(veil);
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    unmount();

    // Pressing Esc on a Customer route returns to /.
    const { user: u2, unmount: unmount2 } = app("/applications");
    await screen.findByRole("navigation", { name: "Main" });
    await u2.keyboard("{Escape}");
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    unmount2();

    // Clicking mobile Back to chart returns to /.
    const { user: u3, unmount: unmount3 } = app("/account/vessels");
    await screen.findByRole("navigation", { name: "Main" });
    await u3.click(screen.getByRole("button", { name: "Back to chart" }));
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    unmount3();

    // Swiping down on the mobile handle returns to /.
    const { unmount: unmount4 } = app("/account/vessels");
    await screen.findByRole("navigation", { name: "Main" });
    const handle = screen.getByRole("button", { name: "Back to chart" }).parentElement!;
    fireEvent.touchStart(handle, { touches: [{ clientX: 50, clientY: 10 }] });
    fireEvent.touchEnd(handle, { changedTouches: [{ clientX: 50, clientY: 100 }] });
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    unmount4();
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
    expect(within(bar).getByRole("link", { name: "My documents" })).toHaveAttribute("href", "/account/documents");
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

  it("shows the Console grip (and no Manage harbor or Platform admin links in the nav) to town admins and superusers on /", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "admin", isPlatformAdmin: true, displayName: "Ada Admin" })),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(await within(bar).findByRole("button", { name: /Ada Admin/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Console" })).toHaveAttribute("data-console-grip", "true");
    expect(within(bar).queryByRole("link", { name: /Manage harbor/ })).toBeNull();
    expect(within(bar).queryByRole("link", { name: "Platform admin" })).toBeNull();
    await user.click(within(bar).getByRole("button", { name: /Ada Admin/ }));
    expect(within(bar).queryByRole("link", { name: /Console/i })).toBeNull();
    expect(within(bar).queryByRole("link", { name: /Manage/i })).toBeNull();
    expect(within(bar).getByRole("button", { name: "Sign out" })).toBeInTheDocument();

    // Superuser at root also sees the Console grip without Platform admin links in Main nav.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "", realm: "platform", isPlatformAdmin: true, displayName: "Ada Admin" })),
    );
    renderWithProviders(
      <Routes><Route element={<AppLayout />}><Route path="/" element={<Page name="Map page" />} /></Route></Routes>,
      { apex: true, route: "/" },
    );
    const rootBar = (await screen.findAllByRole("navigation", { name: "Main" })).at(-1)!;
    await within(rootBar).findByRole("button", { name: /Ada Admin/ });
    expect(screen.getAllByRole("button", { name: "Console" }).at(-1)).toHaveAttribute("data-console-grip", "true");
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

  it("shows Messages directly in ResidentBar and at the top of the mobile menu with the unread badge", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", displayName: "Pat Boater" })),
      http.get("*/api/v1/me/inbox/count", () => HttpResponse.json({ unread: 2 })),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const messages = await within(bar).findByRole("link", { name: /^Messages/ });
    expect(messages).toHaveAttribute("href", "/account/messages");
    await waitFor(() => expect(within(messages).getByLabelText("2 unread conversations")).toBeInTheDocument());

    await user.click(within(bar).getByRole("button", { name: "Open menu" }));
    const mobile = screen.getByRole("navigation", { name: "Mobile" });
    const mobileLinks = within(mobile).getAllByRole("link");
    expect(mobileLinks[0]).toHaveAttribute("href", "/account/messages");
    expect(within(mobileLinks[0]).getByLabelText("2 unread conversations")).toBeInTheDocument();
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
  it("renders the floating Tideline pill, Console grip, Half down sheet, live chart layer, and admin menu", async () => {
    const { container } = app("/console/users");
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(shell).toHaveAttribute("data-floating-bar", "true");
    expect(container.querySelector('[data-console-pill="true"]')).toHaveClass("tideline-glass-place");
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLElement;
    expect(grip).toHaveTextContent("Console");
    expect(screen.queryByRole("navigation", { name: "Main" })).not.toBeInTheDocument();

    expect(screen.queryByTestId("tideline-chart-backdrop")).not.toBeInTheDocument();
    expect(container.querySelector('[data-veil-backdrop="1"]')).toBeNull();
    const chartLayer = container.querySelector('[data-console-chart-layer="1"]') as HTMLElement;
    expect(chartLayer).toBeInTheDocument();
    expect(chartLayer).toHaveClass("fixed", "inset-x-0", "bottom-0", "z-0", "print:hidden");
    expect(chartLayer.className).toContain("--env-banner-h");
    expect(chartLayer.className).toContain("--impersonation-bar-h");

    const pill = container.querySelector('[data-console-pill="true"]') as HTMLElement;
    expect(pill.className).toContain("--env-banner-h");
    expect(pill.className).toContain("--impersonation-bar-h");

    const sheet = container.querySelector('[data-sheet-card="1"]');
    expect(sheet).toHaveClass(
      "tideline-glass-desk",
      "tideline-console-sheet",
      "print:h-auto",
    );
    expect(sheet).not.toHaveClass("max-w-6xl");
    expect(sheet).not.toHaveClass("max-h-[820px]");
    expect(sheet).toHaveAttribute("data-console-panel", "true");
    expect(sheet).toHaveAttribute("data-console-panel-position", "half");
    expect(container.firstElementChild).toHaveClass("tideline-surface", "tideline-type");

    const menu = screen.getByRole("complementary", { name: "Admin pages" });
    // The menu fills in once the signed-in person is known (its links follow permissions).
    expect(await within(menu).findByText("Helm Station")).toBeInTheDocument();
    expect(within(menu).getByText("Engine Room")).toBeInTheDocument();
    expect(within(menu).getByRole("link", { name: "People" })).toHaveAttribute("aria-current", "page");
    expect(within(menu).getByRole("link", { name: "Permits" })).toHaveAttribute("href", "/console/permit-types");
    expect(within(menu).getByRole("link", { name: "Harbor settings" })).toHaveAttribute("href", "/console/harbor");
    // Issuing a permit in person is a top-level action: first in the menu, and Chart magenta in the bar.
    expect(within(menu).getByRole("link", { name: "Issue a permit" })).toHaveAttribute("href", "/console/issue");
    const issueBarLink = within(bar).getByRole("link", { name: "+ Issue a permit" });
    expect(issueBarLink).toHaveAttribute("href", "/console/issue");
    expect(issueBarLink).toHaveClass("bg-tideline-magenta");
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

  it("retracts and opens the Console with a grip click, switches positions with the top bar buttons, and returns to / when clicking the brand link", async () => {
    const { container, user } = app("/console/users");
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLElement;
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;

    // The grip has no position menu: a click retracts an open Console and opens a retracted one.
    expect(grip).not.toHaveAttribute("aria-haspopup");
    await user.click(grip);
    expect(screen.queryByRole("region", { name: "Console positions" })).toBeNull();
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    expect(container.querySelector('[data-sheet-card="1"]')).toBeNull();
    expect(screen.queryByRole("complementary", { name: "Admin pages" })).not.toBeInTheDocument();

    await user.click(grip);
    expect(shell).toHaveAttribute("data-console-position", "half");

    const positions = screen.getByRole("group", { name: "Console position" });
    await user.click(within(positions).getByRole("button", { name: "Full down" }));
    expect(shell).toHaveAttribute("data-console-position", "full");
    expect(within(positions).getByRole("button", { name: "Full down" })).toHaveAttribute("aria-pressed", "true");
    await user.click(within(positions).getByRole("button", { name: "Half down" }));
    expect(shell).toHaveAttribute("data-console-position", "half");
    expect(await screen.findByRole("heading", { name: "Users page" })).toBeInTheDocument();

    await user.click(within(bar).getByRole("link", { name: /Provincetown Harbor/ }));
    expect(await screen.findByRole("heading", { name: "Map page" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Main" })).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Admin" })).not.toBeInTheDocument();
  });

  it("keeps Half down Console open when clicking inside the sheet or on the exposed chart layer", async () => {
    const { container, user } = app("/console/users");
    await screen.findByRole("navigation", { name: "Admin" });
    const sheet = container.querySelector('[data-sheet-card="1"]') as HTMLElement;
    const chartLayer = container.querySelector('[data-console-chart-layer="1"]') as HTMLElement;
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;

    await user.click(sheet);
    expect(screen.getByRole("heading", { name: "Users page" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "half");

    await user.click(chartLayer);
    expect(screen.getByRole("heading", { name: "Users page" })).toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "half");
  });

  it("pressing Esc closes modal dialog, then retracts Console and restores grip focus", async () => {
    const { container, user } = app("/console/users");
    await screen.findByRole("navigation", { name: "Admin" });
    const shell = container.querySelector('[data-console-shell="true"]') as HTMLElement;
    const grip = container.querySelector('[data-console-grip="true"]') as HTMLButtonElement;

    // Open Feedback modal dialog first and confirm Esc does not retract Console behind it.
    await user.click(await screen.findByRole("button", { name: "Feedback" }));
    expect(screen.getByRole("dialog", { name: "Send feedback" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Send feedback" })).not.toBeInTheDocument();
    expect(shell).toHaveAttribute("data-console-position", "half");

    // Focus inside sheet and press Esc -> retracts Console and restores focus to grip.
    const issueLink = within(screen.getByRole("complementary", { name: "Admin pages" })).getByRole("link", {
      name: "Issue a permit",
    });
    issueLink.focus();
    await user.keyboard("{Escape}");
    expect(shell).toHaveAttribute("data-console-position", "retracted");
    expect(container.querySelector('[data-sheet-card="1"]')).toBeNull();
    expect(grip).toHaveFocus();
  });

  it("supports the 390 px phone drawer toggle, scrim dismissal, Esc drawer dismissal, and closes on navigation", async () => {
    const originalWidth = window.innerWidth;
    Object.defineProperty(window, "innerWidth", { configurable: true, value: 390 });
    try {
      const { user } = app("/console/users");
      const bar = await screen.findByRole("navigation", { name: "Admin" });
      const menu = screen.getByRole("complementary", { name: "Admin pages" });
      expect(menu).toHaveClass("hidden");
      expect(menu).toHaveClass("bg-tideline-paper");
      expect(menu.className).not.toContain("backdrop-blur");

      const openBtn = within(bar).getByRole("button", { name: "Open admin menu" });
      expect(openBtn).toHaveAttribute("aria-expanded", "false");
      await user.click(openBtn);
      expect(menu).toHaveClass("flex");
      expect(menu).not.toHaveClass("hidden");

      // Esc closes the open phone drawer first without leaving the Console and restores focus.
      await user.keyboard("{Escape}");
      expect(menu).toHaveClass("hidden");
      expect(screen.getByRole("navigation", { name: "Admin" })).toBeInTheDocument();
      expect(openBtn).toHaveFocus();

      // Re-open and close via the drawer scrim.
      await user.click(within(bar).getByRole("button", { name: "Open admin menu" }));
      expect(menu).toHaveClass("flex");
      const closeControls = screen.getAllByRole("button", { name: "Close admin menu" });
      expect(closeControls.length).toBeGreaterThanOrEqual(2);
      await user.click(closeControls[1]);
      expect(menu).toHaveClass("hidden");

      // Re-open and navigate to close automatically.
      await user.click(within(bar).getByRole("button", { name: "Open admin menu" }));
      await user.click(await within(menu).findByRole("link", { name: /Review Applications/ }));
      expect(await screen.findByRole("heading", { name: "Console page" })).toBeInTheDocument();
      expect(menu).toHaveClass("hidden");
    } finally {
      Object.defineProperty(window, "innerWidth", { configurable: true, value: originalWidth });
    }
  });

  it("offsets the Tideline Console shell when the impersonation bar is shown", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          role: "admin",
          impersonation: {
            impersonatorId: "00000000-0000-0000-0000-000000000099",
            impersonatorName: "Olive Ops",
            targetName: "Harbor Admin",
            expiresAt: "2026-12-09T18:00:00Z",
          },
        }),
      ),
    );
    const { container } = app("/console/users");
    expect(await screen.findByRole("region", { name: "Impersonation status" })).toBeInTheDocument();
    expect(container.firstElementChild).toHaveStyle({ "--impersonation-bar-h": "2.75rem" });
    expect(container.querySelector('[data-console-chart-layer="1"]')?.className).toContain("--impersonation-bar-h");
    expect(container.querySelector('[data-console-pill="true"]')?.className).toContain("--impersonation-bar-h");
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

  it("matches whole path segments and distinguishes query-parameterized permit tabs", () => {
    const review = {
      to: "/console/permits?tab=queue",
      label: "Review Applications",
      defaultQuery: { tab: "queue" },
      activeFor: ["/console/applications/", "/console/invoices/", "/console/permits?tab=payments"],
    };
    const registry = {
      to: "/console/permits?tab=permits",
      label: "Permits & applications",
      activeFor: ["/console/permits/"],
    };
    const waitlists = {
      to: "/console/waitlists",
      label: "Waitlists",
      activeFor: ["/console/permits?tab=waitlists"],
    };
    expect(isActive(review, "/console/permits", "")).toBe(true);
    expect(isActive(review, "/console/permits", "?tab=queue")).toBe(true);
    expect(isActive(review, "/console/permits", "?tab=payments")).toBe(true);
    expect(isActive(review, "/console/permits", "?tab=permits&view=all")).toBe(false);
    expect(isActive(review, "/console/permits", "?tab=waitlists")).toBe(false);
    expect(isActive(review, "/console/permits/PT-1", "")).toBe(false);
    expect(isActive(review, "/console/permit-types", "")).toBe(false);
    expect(isActive(review, "/console/applications/abc", "")).toBe(true);

    expect(isActive(registry, "/console/permits", "")).toBe(false);
    expect(isActive(registry, "/console/permits", "?tab=queue")).toBe(false);
    expect(isActive(registry, "/console/permits", "?tab=permits&view=all")).toBe(true);
    expect(isActive(registry, "/console/permits", "?tab=waitlists")).toBe(false);
    expect(isActive(registry, "/console/permits/PT-1", "")).toBe(true);

    expect(isActive(waitlists, "/console/waitlists", "")).toBe(true);
    expect(isActive(waitlists, "/console/waitlists/w-1", "")).toBe(true);
    expect(isActive(waitlists, "/console/permits", "?tab=waitlists")).toBe(true);
    expect(isActive(waitlists, "/console/permits", "?tab=permits")).toBe(false);

    expect(isActive({ to: "/console/areas", label: "Fields & areas" }, "/console/areas/mooring_field/f-1", "")).toBe(true);
    expect(isActive({ to: "/console/moorings", label: "Moorings" }, "/console/moorings/m-1", "")).toBe(true);
    expect(isActive({ to: "/console/inventory-records/r1", label: "Racks" }, "/console/inventory-records/r1/u1", "")).toBe(true);
    expect(isActive({ to: "/", label: "Map" }, "/apply")).toBe(false);
    // The one Permits entry is also current on the Locations pages, but not on the records.
    const types = { to: "/console/permit-types", label: "Permits", activeFor: ["/console/inventory"] };
    expect(isActive(types, "/console/inventory")).toBe(true);
    expect(isActive(types, "/console/inventory/kayak-racks")).toBe(true);
    expect(isActive(types, "/console/inventory-records/abc")).toBe(false);
    // Tracker Items excludes /console/tracker/progress so only Progress marks active there.
    const trackerItems = { to: "/console/tracker", label: "Items", exclude: ["/console/tracker/progress"] };
    expect(isActive(trackerItems, "/console/tracker")).toBe(true);
    expect(isActive(trackerItems, "/console/tracker/12")).toBe(true);
    expect(isActive(trackerItems, "/console/tracker/progress")).toBe(false);
    expect(isActive({ to: "/console/tracker/progress", label: "Progress" }, "/console/tracker/progress")).toBe(true);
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
    for (const name of ["Issue a permit", "Logbook", "Needs you", "Review Applications", "Send Messages"]) {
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

describe("Impersonation top bar", () => {
  const OPS = "11111111-1111-1111-1111-111111111111";

  it("stays hidden when not impersonating and appears on every page when impersonating", async () => {
    app("/applications");
    await screen.findByRole("heading", { name: "My permits page" });
    expect(screen.queryByRole("region", { name: "Impersonation status" })).toBeNull();

    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          email: "jane@x.test",
          displayName: "Jane Doe",
          role: "user",
          isPlatformAdmin: false,
          impersonation: {
            impersonatorId: OPS,
            impersonatorName: "Olive Ops",
            targetName: "Jane Doe",
            expiresAt: "2026-12-09T18:00:00Z",
          },
        }),
      ),
    );
    app("/");
    const bar = await screen.findByRole("region", { name: "Impersonation status" });
    expect(within(bar).getByText("You are signed in as Jane Doe")).toHaveClass("min-w-0", "truncate");
    const btn = within(bar).getByRole("button", { name: "Return to my account" });
    expect(btn).toBeInTheDocument();
    expect(btn).toHaveClass("bg-amber-50", "text-amber-950", "shrink-0");
  });

  it("tracks wrapped impersonation bar height with ResizeObserver so bars do not overlap", async () => {
    let roCallback: ResizeObserverCallback | null = null;
    const observe = vi.fn();
    const disconnect = vi.fn();
    const OrigRO = window.ResizeObserver;
    window.ResizeObserver = class {
      constructor(cb: ResizeObserverCallback) {
        roCallback = cb;
      }
      observe = observe;
      unobserve = vi.fn();
      disconnect = disconnect;
    } as unknown as typeof ResizeObserver;
    const rectSpy = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.getAttribute("aria-label") === "Impersonation status") {
        return { width: 390, height: 76, top: 0, left: 0, right: 390, bottom: 76, x: 0, y: 0, toJSON() {} } as DOMRect;
      }
      return { width: 0, height: 0, top: 0, left: 0, right: 0, bottom: 0, x: 0, y: 0, toJSON() {} } as DOMRect;
    });
    try {
      server.use(
        http.get("*/api/v1/auth/me", () =>
          HttpResponse.json({
            ...defaultMe,
            email: "jane@x.test",
            displayName: "Jane Doe",
            role: "user",
            isPlatformAdmin: false,
            impersonation: {
              impersonatorId: OPS,
              impersonatorName: "Olive Ops",
              targetName: "Jane Doe",
              expiresAt: "2026-12-09T18:00:00Z",
            },
          }),
        ),
      );
      app("/");
      const bar = await screen.findByRole("region", { name: "Impersonation status" });
      await waitFor(() =>
        expect(bar.parentElement?.style.getPropertyValue("--impersonation-bar-h")).toBe("76px"),
      );
      expect(observe).toHaveBeenCalledWith(bar);
      expect(roCallback).not.toBeNull();
    } finally {
      rectSpy.mockRestore();
      window.ResizeObserver = OrigRO;
    }
  });

  it("returns to the super user account and switches to platform accounts", async () => {
    const orig = window.location.pathname;
    const unregister = registerShell();
    let stopCalls = 0;
    const superMe = {
      ...defaultMe,
      email: "ops@harbor.app",
      displayName: "Olive Ops",
      realm: "platform" as const,
      role: "",
      isPlatformAdmin: true,
    };
    const impersonatedMe = {
      ...defaultMe,
      email: "jane@x.test",
      displayName: "Jane Doe",
      role: "user",
      isPlatformAdmin: false,
      impersonation: {
        impersonatorId: OPS,
        impersonatorName: "Olive Ops",
        targetName: "Jane Doe",
        expiresAt: "2026-12-09T18:00:00Z",
      },
    };
    try {
      server.use(
        http.get("*/api/v1/auth/me", () => HttpResponse.json(stopCalls > 0 ? superMe : impersonatedMe)),
        http.post("*/api/v1/auth/impersonation/stop", () => {
          stopCalls++;
          return HttpResponse.json(superMe);
        }),
      );

      const { user } = app("/applications");
      const bar = await screen.findByRole("region", { name: "Impersonation status" });
      await user.click(within(bar).getByRole("button", { name: "Return to my account" }));

      await waitFor(() => expect(window.location.pathname).toBe("/console/platform/people"));
      expect(stopCalls).toBe(1);
      expect(screen.queryByRole("region", { name: "Impersonation status" })).toBeNull();
      expect(await screen.findByText("Returned to your super user account.")).toBeInTheDocument();
    } finally {
      unregister();
      window.history.replaceState(null, "", orig);
      syncContextFromLocation();
    }
  });

  it("shows an error flash when returning hits a server error and keeps the impersonation bar visible", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          email: "jane@x.test",
          displayName: "Jane Doe",
          role: "user",
          isPlatformAdmin: false,
          impersonation: {
            impersonatorId: OPS,
            impersonatorName: "Olive Ops",
            targetName: "Jane Doe",
            expiresAt: "2026-12-09T18:00:00Z",
          },
        }),
      ),
      http.post("*/api/v1/auth/impersonation/stop", () =>
        HttpResponse.json({ message: "Temporary error." }, { status: 500 }),
      ),
    );

    const { user } = app("/applications");
    const bar = await screen.findByRole("region", { name: "Impersonation status" });
    await user.click(within(bar).getByRole("button", { name: "Return to my account" }));

    expect(await screen.findByText("Temporary error.")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Impersonation status" })).toBeInTheDocument();
  });

  it("clears stale session state when stopImpersonation returns 401 or 403", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          email: "jane@x.test",
          displayName: "Jane Doe",
          role: "user",
          isPlatformAdmin: false,
          impersonation: {
            impersonatorId: OPS,
            impersonatorName: "Olive Ops",
            targetName: "Jane Doe",
            expiresAt: "2026-12-09T18:00:00Z",
          },
        }),
      ),
      http.post("*/api/v1/auth/impersonation/stop", () =>
        HttpResponse.json({ message: "Only an active super user can return to their account." }, { status: 403 }),
      ),
    );

    const { user } = app("/applications");
    const bar = await screen.findByRole("region", { name: "Impersonation status" });
    await user.click(within(bar).getByRole("button", { name: "Return to my account" }));

    expect(await screen.findByText("Only an active super user can return to their account.")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("region", { name: "Impersonation status" })).toBeNull());
  });
});

describe("Authority Logo in ResidentBar and AdminBar", () => {
  it("renders approved Authority Logo in ResidentBar across 390 px and 1440 px, preserving magenta CTAs", async () => {
    const approvedLogoUrl = "/api/v1/authorities/provincetown/logo?v=abc123def456";
    server.use(
      loggedOutMeHandler,
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9", logoUrl: approvedLogoUrl },
        }),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        resetTownCache();
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = app("/");
        const bar = await screen.findByRole("navigation", { name: "Main" });
        const img = within(bar).getByRole("img", { name: "Provincetown Harbor logo" });
        expect(img).toHaveAttribute("src", approvedLogoUrl);
        expect(within(bar).getByRole("link", { name: "Provincetown Harbor" })).toHaveAttribute("href", "/");
        expect(await within(bar).findByRole("link", { name: "Create account" })).toHaveClass("bg-tideline-magenta");
        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });

  it("falls back cleanly to PierKeeperMark and text in ResidentBar when logo is missing, unvalidated, or errors", async () => {
    server.use(
      loggedOutMeHandler,
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9", logoUrl: "https://evil.example/unvalidated.png" },
        }),
      ),
    );

    const first = app("/applications");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    expect(within(bar).queryByRole("img")).not.toBeInTheDocument();
    expect(within(bar).getByText("Provincetown Harbor")).toBeInTheDocument();
    first.unmount();

    resetTownCache();
    const approvedLogoUrl = "/api/v1/authorities/provincetown/logo?v=broken123456";
    server.use(
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9", logoUrl: approvedLogoUrl },
        }),
      ),
    );
    const second = app("/applications");
    const bar2 = await screen.findByRole("navigation", { name: "Main" });
    const img = await within(bar2).findByRole("img", { name: "Provincetown Harbor logo" });
    fireEvent.error(img);
    expect(within(bar2).queryByRole("img")).not.toBeInTheDocument();
    expect(within(bar2).getByText("Provincetown Harbor")).toBeInTheDocument();
    second.unmount();
  });

  it("renders approved Authority Logo in AdminBar across 390 px and 1440 px and falls back cleanly when missing or unvalidated", async () => {
    const approvedLogoUrl = "/api/v1/authorities/provincetown/logo?v=abc123def456";
    server.use(
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9", logoUrl: approvedLogoUrl },
        }),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        resetTownCache();
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = app("/console/users");
        const bar = await screen.findByRole("navigation", { name: "Admin" });
        const img = within(bar).getByRole("img", { name: "Provincetown Harbor logo" });
        expect(img).toHaveAttribute("src", approvedLogoUrl);
        expect(within(bar).getByText("Provincetown Harbor")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Console" })).toHaveAttribute("data-console-grip", "true");
        expect(within(bar).getByRole("link", { name: "+ Issue a permit" })).toHaveClass("bg-tideline-magenta");
        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }

    resetTownCache();
    server.use(
      http.get("*/api/v1/tenant", () =>
        HttpResponse.json({
          slug: "provincetown",
          name: "Provincetown Harbor",
          theme: { primaryColor: "#0ea5e9", logoUrl: "https://evil.example/unvalidated.png" },
        }),
      ),
    );
    const fallbackView = app("/console/users");
    const fallbackBar = await screen.findByRole("navigation", { name: "Admin" });
    expect(within(fallbackBar).queryByRole("img", { name: "Provincetown Harbor logo" })).not.toBeInTheDocument();
    expect(within(fallbackBar).getByText("Provincetown Harbor")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Console" })).toHaveAttribute("data-console-grip", "true");
    fallbackView.unmount();
  });

  it("renders one search box, and no second Universal search pill, in the Main and Admin bars at 1440 px and 390 px (#843)", async () => {
    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        // Over the chart, the one search box finds places and records.
        const chart = app("/");
        const chartBar = await screen.findByRole("navigation", { name: "Main" });
        expect(await within(chartBar).findAllByRole("combobox")).toHaveLength(1);
        // The record groups join once the signed-in person is known.
        await waitFor(() =>
          expect(within(chartBar).getByRole("combobox")).toHaveAccessibleName(/people, vessels, slips, or permits$/),
        );
        expect(within(chartBar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();
        chart.unmount();

        // A page bar with no chart keeps its one record search pill.
        const resident = app("/applications");
        const mainBar = await screen.findByRole("navigation", { name: "Main" });
        expect(await within(mainBar).findByRole("button", { name: "Universal search" })).toHaveClass("min-h-11");
        expect(within(mainBar).queryByRole("combobox")).not.toBeInTheDocument();
        resident.unmount();

        const admin = app("/console/users");
        const adminBar = await screen.findByRole("navigation", { name: "Admin" });
        expect(await within(adminBar).findAllByRole("combobox")).toHaveLength(1);
        expect(within(adminBar).queryByRole("button", { name: "Universal search" })).not.toBeInTheDocument();
        admin.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });
});

describe("console navigation updates (#217)", () => {
  function mountConsoleNav(route: string) {
    return renderWithProviders(
      <Routes>
        <Route element={<AppLayout />}>
          <Route path="/console/permits" element={<Page name="Permits console page" />} />
          <Route path="/console/permits/:key" element={<Page name="Permit detail page" />} />
          <Route path="/console/waitlists" element={<Page name="Waitlists page" />} />
          <Route path="/console/waitlists/:id" element={<Page name="Waitlist entry page" />} />
          <Route path="/console/areas" element={<Page name="Areas page" />} />
          <Route path="/console/areas/:kind/:id" element={<Page name="Area detail page" />} />
          <Route path="/console/users" element={<Page name="Users page" />} />
        </Route>
      </Routes>,
      { route },
    );
  }

  it.each([
    ["/console/permits?tab=permits", "Permits & applications"],
    ["/console/permits?tab=queue", "Review Applications"],
    ["/console/permits?tab=waitlists", "Waitlists"],
    ["/console/permits/PT-1", "Permits & applications"],
    ["/console/areas/mooring_field/f-1", "Fields & areas"],
    ["/console/waitlists/w-1", "Waitlists"],
  ] as const)("marks only %s active as %s", async (route, activeLabel) => {
    mountConsoleNav(route);
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "Fields & areas" });

    const activeLinks = within(menu)
      .getAllByRole("link")
      .filter((link) => link.getAttribute("aria-current") === "page");
    expect(activeLinks).toHaveLength(1);
    expect(activeLinks[0].textContent).toContain(activeLabel);
  });

  it("shows the Needs you count badge only when action items exceed zero", async () => {
    server.use(
      http.get("*/api/v1/admin/action-items", () => HttpResponse.json({ items: [], count: 2 })),
    );
    const withCount = mountConsoleNav("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: /Needs you/ });
    await waitFor(() =>
      expect(within(adminMenuLink(/Needs you/)).getByLabelText("2 items needing your action")).toHaveTextContent("2"),
    );
    withCount.unmount();

    server.use(
      http.get("*/api/v1/admin/action-items", () => HttpResponse.json({ items: [], count: 0 })),
    );
    mountConsoleNav("/console/users");
    const zeroMenu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(zeroMenu).findByRole("link", { name: /Needs you/ });
    expect(within(adminMenuLink(/Needs you/)).queryByLabelText(/items needing your action/)).toBeNull();
  });

  it("keeps a saved custom order and appends new Manifest links inside Manifest", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          adminNavigationOrder: [
            "section:setup",
            "/console/harbor",
            "section:work",
            "/console/activity",
            "section:cargo",
            "/console/users",
            "section:platform",
          ],
        }),
      ),
    );
    mountConsoleNav("/console/users");
    const menu = await screen.findByRole("complementary", { name: "Admin pages" });
    await within(menu).findByRole("link", { name: "Fields & areas" });

    expect(within(menu).getAllByRole("heading").map((h) => h.textContent)).toEqual([
      "Engine Room",
      "Helm Station",
      "Manifest",
    ]);
    const manifestLabels = within(within(menu).getByRole("region", { name: "Manifest" }))
      .getAllByRole("link")
      .map((l) => l.querySelector("span")?.textContent);
    expect(manifestLabels[0]).toBe("People");
    expect(manifestLabels).toContain("Fields & areas");
    expect(manifestLabels).toContain("Waitlists");
    expect(manifestLabels).toContain("Permits & applications");
  });
});
