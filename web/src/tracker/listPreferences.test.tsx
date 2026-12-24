import { beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Link, useLocation } from "react-router";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import TrackerList from "./TrackerList";

// The tracker list remembers the last filters and view in this browser (#482).

const API = `${window.location.origin}/api/v1`;
const ops = { ...defaultMe, email: "ops@x.test", realm: "platform", role: "", isPlatformAdmin: true };
let itemQueries: string[];

function Page() {
  const { search } = useLocation();
  return (
    <>
      <Link to="/console/tracker">Items</Link>
      <Link to="/elsewhere">Elsewhere</Link>
      <output aria-label="Address">{search}</output>
      <TrackerList />
    </>
  );
}

const open = (route = "/console/tracker") => renderWithProviders(<></>, {
  route, apex: true,
  routes: [
    { path: "/console/tracker", element: <Page /> },
    { path: "/elsewhere", element: <Link to="/console/tracker">Items</Link> },
  ],
});
const address = () => screen.getByLabelText("Address").textContent;

beforeEach(() => {
  window.localStorage.clear();
  itemQueries = [];
  server.use(
    http.get("*/api/v1/auth/me", () => HttpResponse.json(ops)),
    http.get(`${API}/admin/tracker/items`, ({ request }) => {
      itemQueries.push(new URL(request.url).searchParams.toString());
      return HttpResponse.json([]);
    }),
    http.get(`${API}/admin/tracker/charts`, () => HttpResponse.json({ message: "none" }, { status: 500 })),
    http.get(`${API}/admin/tracker/email-settings`, () => HttpResponse.json({ emailsEnabled: true, newItems: true, newComments: true })),
    http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json({
      configured: false, readOnly: false, webhookConfigured: false, repo: "o/r", issuesSynced: 0, prsSynced: 0,
    })),
    http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json([])),
  );
});

describe("the remembered filters of the tracker list", () => {
  it("opens the last filters and view from the navigation, and reads the items one time", async () => {
    const { user } = open();
    await user.selectOptions(await screen.findByLabelText("Kind"), "bug");
    await user.selectOptions(screen.getByLabelText("Priority"), "P1");
    await user.click(screen.getByRole("button", { name: "Board" }));
    await user.click(screen.getByRole("link", { name: "Elsewhere" }));
    itemQueries.length = 0;
    await user.click(screen.getByRole("link", { name: "Items" }));

    expect(await screen.findByLabelText("Tracker board")).toBeInTheDocument();
    expect(screen.getByLabelText("Kind")).toHaveValue("bug");
    expect(screen.getByLabelText("Priority")).toHaveValue("P1");
    await waitFor(() => expect(itemQueries).toEqual(["kind=bug&status=open&priority=P1"]));
  });

  it("keeps the filters when the user selects the open page in the navigation again", async () => {
    const { user } = open();
    await user.selectOptions(await screen.findByLabelText("Area"), "maps");
    await user.click(screen.getByRole("link", { name: "Items" }));
    await waitFor(() => expect(address()).toBe("?area=maps"));
    expect(screen.getByLabelText("Area")).toHaveValue("maps");
  });

  it("lets a shared link win, and does not save it", async () => {
    window.localStorage.setItem("pk.tracker.list", "kind=bug&view=board");
    const { user } = open("/console/tracker?status=closed");
    expect(await screen.findByLabelText("Status")).toHaveValue("closed");
    expect(screen.getByLabelText("Kind")).toHaveValue("");
    expect(screen.getByRole("list", { name: "Tracker items" })).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Items" }));
    await waitFor(() => expect(address()).toBe("?kind=bug&view=board"));
  });

  it("goes back to the default list when the user clears the filters", async () => {
    window.localStorage.setItem("pk.tracker.list", "kind=bug");
    const { user } = open();
    await waitFor(() => expect(screen.getByLabelText("Kind")).toHaveValue("bug"));
    await user.selectOptions(screen.getByLabelText("Kind"), "");
    await waitFor(() => expect(address()).toBe(""));
    expect(screen.getByLabelText("Kind")).toHaveValue("");
    await user.click(screen.getByRole("link", { name: "Elsewhere" }));
    await user.click(screen.getByRole("link", { name: "Items" }));
    expect(await screen.findByLabelText("Kind")).toHaveValue("");
    expect(address()).toBe("");
  });

  it("does not remember the search text", async () => {
    const { user } = open();
    await user.selectOptions(await screen.findByLabelText("Kind"), "bug");
    await user.type(screen.getByLabelText("Search"), "map{Enter}");
    await waitFor(() => expect(address()).toBe("?kind=bug&q=map"));
    await user.click(screen.getByRole("link", { name: "Elsewhere" }));
    await user.click(screen.getByRole("link", { name: "Items" }));
    await waitFor(() => expect(address()).toBe("?kind=bug"));
    expect(screen.getByLabelText("Search")).toHaveValue("");
  });

  it("ignores a saved value that the tracker does not know", async () => {
    window.localStorage.setItem("pk.tracker.list", "status=staging_review&other=1&kind=bug");
    open();
    await waitFor(() => expect(address()).toBe("?kind=bug"));
    expect(screen.getByLabelText("Status")).toHaveValue("open");
  });

  it("still filters when the browser blocks storage", async () => {
    const get = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
    try {
      const { user } = open();
      await user.selectOptions(await screen.findByLabelText("Kind"), "bug");
      await waitFor(() => expect(itemQueries.at(-1)).toBe("kind=bug&status=open"));
    } finally {
      get.mockRestore();
      set.mockRestore();
    }
  });
});
