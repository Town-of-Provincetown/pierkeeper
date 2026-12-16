import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { Routes, Route } from "react-router";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import { AppLayout } from "./AppLayout";

// The bells render inside the real layout; each page is a stand-in heading.
function app(route: string) {
  return renderWithProviders(
    <Routes>
      <Route element={<AppLayout />}>
        <Route path="/" element={<h1>Map page</h1>} />
        <Route path="/invoices/:id" element={<h1>Invoice page</h1>} />
        <Route path="/console/users" element={<h1>Users page</h1>} />
        <Route path="/console/permits/:key" element={<h1>Admin record page</h1>} />
      </Route>
    </Routes>,
    { route },
  );
}

const personal = {
  items: [
    { kind: "payment_due", title: "Pay $25.00", detail: "Invoice 2026-0007", href: "/invoices/inv-7", at: "2026-09-02T10:00:00Z" },
    { kind: "message", title: "New message from the harbormaster", detail: "Canoe rack application 2026-0003", href: "/permits/a3", at: "2026-09-01T10:00:00Z" },
  ],
  count: 2,
};

describe("NotificationBell", () => {
  it("shows the person's own count, opens their items, and a click takes them to act", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })),
      http.get("*/api/v1/me/action-items", () => HttpResponse.json(personal)),
    );
    const { user } = app("/");
    const bar = await screen.findByRole("navigation", { name: "Main" });
    const bell = await within(bar).findByRole("button", { name: "Notifications, 2 to do" });
    expect(within(bell).getByText("2")).toBeInTheDocument();

    await user.click(bell);
    const list = screen.getByRole("region", { name: "Your action items" });
    expect(within(list).getByText("New message from the harbormaster")).toBeInTheDocument();
    const pay = within(list).getByRole("link", { name: /Pay \$25\.00/ });
    expect(pay).toHaveAttribute("href", "/invoices/inv-7");

    await user.click(pay);
    expect(await screen.findByRole("heading", { name: "Invoice page" })).toBeInTheDocument();
    // Navigating closes the list.
    expect(screen.queryByRole("region", { name: "Your action items" })).not.toBeInTheDocument();
  });

  it("says when there is nothing to do", async () => {
    server.use(http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })));
    const { user } = app("/");
    await user.click(await screen.findByRole("button", { name: "Notifications, nothing to do" }));
    expect(screen.getByText("Nothing needs your attention.")).toBeInTheDocument();
  });

  it("has no bell for a visitor who is not signed in", async () => {
    server.use(http.get("*/api/v1/auth/me", () => new HttpResponse(null, { status: 401 })));
    app("/");
    await screen.findByRole("link", { name: "Sign in" });
    expect(screen.queryByRole("button", { name: /Notifications/ })).not.toBeInTheDocument();
  });

  it("the admin bar has its own bell with the municipality's items, linking to admin URLs", async () => {
    let personalRead = false;
    server.use(
      http.get("*/api/v1/me/action-items", () => {
        personalRead = true;
        return HttpResponse.json(personal);
      }),
      http.get("*/api/v1/admin/action-items", () =>
        HttpResponse.json({
          items: [
            { kind: "review", title: "Review the Canoe rack application from Jane", detail: "Application 2026-0003", href: "/console/permits/a3", at: "2026-09-01T10:00:00Z" },
          ],
          count: 1,
        }),
      ),
    );
    const { user } = app("/console/users");
    const bar = await screen.findByRole("navigation", { name: "Admin" });
    const bell = await within(bar).findByRole("button", { name: "Notifications, 1 to do" });
    // The bell uses Tideline slate ink and fog hover on the Paper Console sheet header.
    expect(bell).toHaveClass("text-tideline-slate", "hover:bg-tideline-fog");
    expect(bell).not.toHaveClass("text-sky-100");
    await user.click(bell);
    const list = screen.getByRole("region", { name: "Harbor action items" });
    const item = within(list).getByRole("link", { name: /Review the Canoe rack application/ });
    expect(item).toHaveAttribute("href", "/console/permits/a3");
    item.focus();
    expect(document.activeElement).toBe(item);
    const preHandled = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
    preHandled.preventDefault();
    document.dispatchEvent(preHandled);
    expect(screen.getByRole("region", { name: "Harbor action items" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("region", { name: "Harbor action items" })).not.toBeInTheDocument();
    expect(document.activeElement).toBe(bell);
    expect(screen.getByRole("navigation", { name: "Admin" })).toBeInTheDocument();
    await user.click(bell);
    await user.click(within(screen.getByRole("region", { name: "Harbor action items" })).getByRole("link", { name: /Review the Canoe rack application/ }));
    expect(await screen.findByRole("heading", { name: "Admin record page" })).toBeInTheDocument();
    // The admin area never reads the personal bell.
    await waitFor(() => expect(personalRead).toBe(false));
  });
});
