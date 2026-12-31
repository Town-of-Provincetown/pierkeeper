import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent } from "@testing-library/react";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import { server, defaultMe } from "../test/server";
import TrackerList, { summarizeTrackerDiff } from "./TrackerList";
import TrackerNew from "./TrackerNew";
import TrackerItemPage from "./TrackerItemPage";
import TrackerApiKeys from "./TrackerApiKeys";
import { ago, syncState } from "./GitHubPanel";
import TrackerUnsubscribe from "./TrackerUnsubscribe";
import type { TrackerItem } from "./shared";
import type { components } from "@harbor/core";

type Entry = components["schemas"]["TrackerTimelineEntry"];

// The tracker of the platform console (#301): the list with its filters and search, the new
// item form (feature and bug templates), and the detail page (status, priority, areas, labels,
// duplicate, links).

const API = `${window.location.origin}/api/v1`;
const ops = { ...defaultMe, email: "ops@x.test", realm: "platform", role: "", isPlatformAdmin: true };
const PTOWN = "33333333-3333-3333-3333-333333333333";

const item = (over: Partial<TrackerItem> = {}): TrackerItem => ({
  id: "i1", number: 12, kind: "bug", title: "The map is blank", status: "backlog", areas: ["maps"], verified: false,
  partlyBuilt: false, reporterName: "ops@x.test", source: "console", assignees: [], pullRequests: [], githubIssues: [],
  sourceItems: [], githubBody: "",
  createdAt: "2026-12-05T10:00:00Z", updatedAt: "2026-12-05T11:00:00Z", whatItDoes: "", howItDoesIt: "",
  whatHappened: "The map shows nothing.", whatShouldHaveHappened: "The moorings show.",
  stepsToRecreate: "Open the map.", pageUrl: "", links: [], attachments: [], ...over,
});

beforeEach(() => {
  window.localStorage.clear(); // the list remembers its filters (#482)
  server.use(
    http.get("*/api/v1/auth/me", () => HttpResponse.json(ops)),
    http.get(`${API}/admin/tenants`, () => HttpResponse.json([{ id: PTOWN, slug: "ptown", name: "Provincetown", primaryColor: "#000" }])),
    http.get(`${API}/admin/tracker/items/:number/timeline`, () => HttpResponse.json([])),
    http.get(`${API}/admin/tracker/email-settings`, () => HttpResponse.json({ emailsEnabled: true, newItems: true, newComments: true })),
    http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json({
      configured: false, readOnly: false, webhookConfigured: false, repo: "arelplane/harbormaster", issuesSynced: 0, prsSynced: 0,
    })),
    http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json([])),
  );
});

describe("the tracker list", () => {
  it("shows the open items, filters by the address, and searches", async () => {
    const queries: string[] = [];
    server.use(http.get(`${API}/admin/tracker/items`, ({ request }) => {
      const q = new URL(request.url).searchParams;
      queries.push(q.toString());
      if (q.get("q") === "nothing") return HttpResponse.json([]);
      return HttpResponse.json([item({ priority: "P1", verified: true }), item({ id: "i2", number: 13, kind: "feature", title: "Export the permits", status: "ready", areas: ["permits", "platform"] })]);
    }));
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const list = await screen.findByRole("list", { name: "Tracker items" });
    const first = (await within(list).findByText("The map is blank")).closest("li")!;
    expect(within(first).getByText("#12")).toBeInTheDocument();
    expect(within(first).getByText("Bug")).toBeInTheDocument();
    expect(within(first).getByText("Backlog")).toBeInTheDocument();
    expect(within(first).getByText("P1")).toBeInTheDocument();
    expect(within(first).getByText("maps")).toBeInTheDocument();
    expect(within(first).getByText("verified")).toBeInTheDocument();
    expect(within(first).getByText(/Filed by ops@x.test/)).toBeInTheDocument();
    expect(within(first).getByRole("link")).toHaveAttribute("href", "/console/tracker/12");
    expect(queries[0]).toBe("status=open");

    await user.selectOptions(screen.getByLabelText("Kind"), "bug");
    await waitFor(() => expect(queries.at(-1)).toBe("kind=bug&status=open"));
    await user.selectOptions(screen.getByLabelText("Status"), "all");
    await waitFor(() => expect(queries.at(-1)).toBe("kind=bug"));
    await user.selectOptions(screen.getByLabelText("Area"), "maps");
    await user.selectOptions(screen.getByLabelText("Priority"), "P1");
    await waitFor(() => expect(queries.at(-1)).toBe("kind=bug&priority=P1&area=maps"));
    await user.type(screen.getByLabelText("Search"), "nothing{Enter}");
    expect(await screen.findByText("No items match.")).toBeInTheDocument();
    expect(queries.at(-1)).toContain("q=nothing");
  });
});

describe("a new item", () => {
  it("files a feature with its two parts, and opens it", async () => {
    let body: Record<string, unknown> | null = null;
    server.use(
      http.post(`${API}/admin/tracker/items`, async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json(item({ number: 14, kind: "feature", title: "Export" }), { status: 201 });
      }),
      http.get(`${API}/admin/tracker/items/14`, () => HttpResponse.json(item({ number: 14, kind: "feature", title: "Export" }))),
    );
    const { user } = renderWithProviders(<></>, {
      route: "/console/tracker/new", apex: true,
      routes: [{ path: "/console/tracker/new", element: <TrackerNew /> }, { path: "/console/tracker/:number", element: <TrackerItemPage /> }],
    });
    const form = await screen.findByRole("form", { name: "New tracker item" });
    // A feature asks for the feature template; the bug template is hidden.
    expect(within(form).getByLabelText(/^What it does/)).toBeInTheDocument();
    expect(within(form).queryByLabelText("What happened")).toBeNull();
    await user.click(within(form).getByRole("button", { name: "File the item" }));
    expect(within(form).getByText("Enter a title.")).toBeInTheDocument();
    expect(within(form).getByText("Write what the feature does.")).toBeInTheDocument();

    await user.type(within(form).getByLabelText(/^Title/), "Export");
    await user.type(within(form).getByLabelText(/^What it does/), "Exports the permits.");
    await user.type(within(form).getByLabelText(/How it does it/), "A button.");
    await user.selectOptions(within(form).getByLabelText("Priority"), "P2");
    await user.selectOptions(within(form).getByLabelText(/Municipality/), PTOWN);
    await user.click(within(form).getByLabelText("platform"));
    await user.click(within(form).getByLabelText("permits"));
    await user.click(within(form).getByRole("button", { name: "File the item" }));
    expect(await screen.findByRole("heading", { name: "#14 Export" })).toBeInTheDocument();
    expect(body).toMatchObject({ kind: "feature", title: "Export", whatItDoes: "Exports the permits.", howItDoesIt: "A button.",
      priority: "P2", municipalityId: PTOWN, areas: ["permits", "platform"] });
  });

  it("files a bug with its three parts, and shows the server's field error", async () => {
    server.use(http.post(`${API}/admin/tracker/items`, () =>
      HttpResponse.json({ message: "Enter the full address of the page, starting with https://.", field: "pageUrl" }, { status: 400 })));
    const { user } = renderWithProviders(<TrackerNew />, { route: "/console/tracker/new", path: "/console/tracker/new", apex: true });
    const form = await screen.findByRole("form", { name: "New tracker item" });
    await user.click(within(form).getByLabelText("Bug"));
    expect(within(form).queryByLabelText(/^What it does/)).toBeNull();
    await user.type(within(form).getByLabelText(/^Title/), "Blank map");
    await user.type(within(form).getByLabelText(/^What happened/), "Nothing shows.");
    await user.type(within(form).getByLabelText(/What should have happened/), "Moorings show.");
    await user.type(within(form).getByLabelText(/Steps to recreate/), "Open the map.");
    await user.click(within(form).getByRole("button", { name: "File the item" }));
    expect(await within(form).findByText("Enter the full address of the page, starting with https://.")).toBeInTheDocument();
  });
});

describe("the item page", () => {
  it("autosaves the status, priority, areas, labels, and text fields in place with debounce and retry", async () => {
    const bodies: Record<string, unknown>[] = [];
    let current = item();
    let fail = false;
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(current)),
      http.put(`${API}/admin/tracker/items/12`, async ({ request }) => {
        const b = (await request.json()) as Record<string, unknown>;
        bodies.push(b);
        if (fail) return HttpResponse.json({ message: "Temporary error." }, { status: 500 });
        current = item({
          title: String(b.title ?? current.title),
          status: b.status as TrackerItem["status"],
          priority: b.priority as TrackerItem["priority"],
          areas: (b.areas as TrackerItem["areas"]) ?? current.areas,
          verified: Boolean(b.verified),
          updatedAt: "2026-12-05T12:00:00Z",
        });
        return HttpResponse.json(current);
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    expect(await screen.findByRole("heading", { name: "#12 The map is blank" })).toBeInTheDocument();
    const form = screen.getByRole("form", { name: "Edit the item" });
    expect(within(form).getByLabelText(/^What happened/)).toHaveValue("The map shows nothing.");
    expect(within(form).queryByRole("button", { name: "Save" })).not.toBeInTheDocument();

    // Discrete controls save immediately.
    await user.selectOptions(within(form).getByLabelText("Status"), "in_progress");
    await waitFor(() => expect(bodies).toHaveLength(1));
    await user.selectOptions(within(form).getByLabelText("Priority"), "P1");
    await waitFor(() => expect(bodies).toHaveLength(2));
    await user.click(within(form).getByLabelText("mobile"));
    await waitFor(() => expect(bodies).toHaveLength(3));
    await user.click(within(form).getByLabelText("verified"));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();
    expect(bodies.at(-1)).toMatchObject({ status: "in_progress", priority: "P1", areas: ["maps", "mobile"], verified: true, partlyBuilt: false });
    expect(bodies.at(-1)).not.toHaveProperty("duplicateOf");
    expect(screen.getAllByText("In progress").length).toBeGreaterThan(0);

    // Inline validation blocks invalid title without sending a request or losing the draft.
    const countBefore = bodies.length;
    const titleInput = within(form).getByLabelText(/^Title/);
    await user.clear(titleInput);
    fireEvent.blur(titleInput);
    expect(within(form).getByText("Enter a title.")).toBeInTheDocument();
    expect(bodies).toHaveLength(countBefore);

    // Debounced typing saves after ~800ms without blurring, and recovers via Retry on error.
    fail = true;
    await user.type(titleInput, "Harbor map is blank");
    expect(await within(form).findByText("Temporary error.")).toBeInTheDocument();
    fail = false;
    await user.click(within(form).getByRole("button", { name: "Retry" }));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();
    expect(bodies.at(-1)).toMatchObject({ title: "Harbor map is blank" });
  });

  it("closes an item as a duplicate of another item once a duplicate number is entered", async () => {
    const bodies: Record<string, unknown>[] = [];
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())),
      http.put(`${API}/admin/tracker/items/12`, async ({ request }) => {
        const b = (await request.json()) as Record<string, unknown>;
        bodies.push(b);
        return HttpResponse.json(item({ status: "duplicate", duplicateOf: 7, closedAt: "2026-12-05T12:00:00Z" }));
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const form = await screen.findByRole("form", { name: "Edit the item" });
    await user.selectOptions(within(form).getByLabelText("Status"), "duplicate");
    expect(within(form).getByText("Enter the number of the item that this item duplicates.")).toBeInTheDocument();
    expect(bodies).toHaveLength(0);

    const dupInput = within(form).getByLabelText(/^A duplicate of item/);
    await user.type(dupInput, "#7");
    fireEvent.blur(dupInput);
    expect(await screen.findByRole("link", { name: "item 7" })).toHaveAttribute("href", "/console/tracker/7");
    expect(bodies).toHaveLength(1);
    expect(bodies[0]).toMatchObject({ status: "duplicate", duplicateOf: 7 });
  });

  it("adds and removes a link, and shows a refused address", async () => {
    let current = item();
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(current)),
      http.post(`${API}/admin/tracker/items/12/links`, async ({ request }) => {
        const { url } = (await request.json()) as { url: string };
        if (!url.startsWith("https://github.com/")) {
          return HttpResponse.json({ message: "Enter the address of a pull request or a commit on github.com.", field: "url" }, { status: 400 });
        }
        current = item({ links: [{ id: "l1", kind: "pull_request", url, createdAt: "2026-12-05T12:00:00Z" }] });
        return HttpResponse.json(current);
      }),
      http.delete(`${API}/admin/tracker/items/12/links/l1`, () => {
        current = item();
        return HttpResponse.json(current);
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const links = await screen.findByRole("region", { name: "Links" });
    expect(within(links).getByText("No links yet.")).toBeInTheDocument();
    const add = within(links).getByRole("form", { name: "Add a link" });
    await user.type(within(add).getByLabelText(/^Address on github.com/), "https://example.com/pull/1");
    await user.click(within(add).getByRole("button", { name: "Add the link" }));
    expect(await within(add).findByText("Enter the address of a pull request or a commit on github.com.")).toBeInTheDocument();
    await user.clear(within(add).getByLabelText(/^Address on github.com/));
    await user.type(within(add).getByLabelText(/^Address on github.com/), "https://github.com/arelplane/harbormaster/pull/301");
    await user.click(within(add).getByRole("button", { name: "Add the link" }));
    expect(await within(links).findByRole("link", { name: "arelplane/harbormaster/pull/301" })).toHaveAttribute("href", "https://github.com/arelplane/harbormaster/pull/301");
    expect(within(links).getByText("Pull request")).toBeInTheDocument();
    await user.click(within(links).getByRole("button", { name: /Remove/ }));
    expect(await within(links).findByText("No links yet.")).toBeInTheDocument();
    // The link form is not inside the item form (convention #19).
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("says when the item does not exist", async () => {
    server.use(http.get(`${API}/admin/tracker/items/99`, () => new HttpResponse(null, { status: 404 })));
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/99", path: "/console/tracker/:number", apex: true });
    expect(await screen.findByRole("heading", { name: "Item not found" })).toBeInTheDocument();
    expect(screen.getByText("There is no tracker item 99.")).toBeInTheDocument();
  });
});

describe("the comments and the history (#303)", () => {
  const filed: Entry = { id: "e1", type: "created", at: "2026-12-05T10:00:00Z", actorName: "ops@x.test", changes: [], mine: false };
  const changed: Entry = {
    id: "e2", type: "changed", at: "2026-12-05T10:30:00Z", actorName: "ann@x.test", mine: false, changes: [
      { field: "status", from: "backlog", to: "in_progress" }, { field: "priority", from: "", to: "P1" },
      { field: "whatHappened", from: "Blank.", to: "The map shows nothing." },
    ],
  };
  const linked: Entry = { id: "e3", type: "link_added", at: "2026-12-05T10:40:00Z", actorName: "ann@x.test", mine: false,
    changes: [{ field: "link", from: "", to: "https://github.com/arelplane/harbormaster/pull/9" }] };
  const unlinked: Entry = { id: "e4", type: "link_removed", at: "2026-12-05T10:45:00Z", actorName: "ann@x.test", mine: false,
    changes: [{ field: "link", from: "https://github.com/arelplane/harbormaster/pull/9", to: "" }] };
  const annSays: Entry = { id: "c1", type: "comment", at: "2026-12-05T11:00:00Z", actorName: "ann@x.test", body: "I see it too.", changes: [], mine: false, editedAt: "2026-12-05T11:05:00Z" };
  const mine = (body: string, editedAt?: string): Entry => ({ id: "c2", type: "comment", at: "2026-12-05T12:00:00Z", actorName: "ops@x.test", body, changes: [], mine: true, editedAt });

  it("shows the history and the comments in one list, adds a comment and edits your own", async () => {
    let posted: unknown = null;
    let edited: unknown = null;
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json([filed, changed, linked, unlinked, annSays])),
      http.post(`${API}/admin/tracker/items/12/comments`, async ({ request }) => {
        posted = await request.json();
        return HttpResponse.json([filed, changed, linked, unlinked, annSays, mine("Fixed on staging?")], { status: 201 });
      }),
      http.put(`${API}/admin/tracker/items/12/comments/c2`, async ({ request }) => {
        edited = await request.json();
        return HttpResponse.json([filed, changed, linked, unlinked, annSays, mine("Fixed on staging.", "2026-12-05T12:10:00Z")]);
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const section = await screen.findByRole("region", { name: "Comments and history" });
    const timeline = await within(section).findByRole("list", { name: "Timeline" });
    expect(within(timeline).getByText("filed this item")).toBeInTheDocument();
    const statusLine = within(timeline).getByText(/changed the status from/).closest("li")!;
    expect(statusLine).toHaveTextContent("changed the status from Backlog to In progress");
    expect(within(timeline).getByText(/changed the priority from/).closest("li")).toHaveTextContent("from none to P1");
    expect(within(timeline).getByText(/changed What happened/)).toBeInTheDocument();
    expect(within(timeline).getByText("The map shows nothing.")).toBeInTheDocument();
    expect(within(timeline).getByRole("link", { name: "arelplane/harbormaster/pull/9" })).toHaveAttribute("href", "https://github.com/arelplane/harbormaster/pull/9");
    expect(within(timeline).getByText(/removed the link/)).toBeInTheDocument();
    const ann = within(timeline).getByRole("article", { name: "Comment by ann@x.test" });
    expect(within(ann).getByText("I see it too.")).toBeInTheDocument();
    expect(within(ann).getByText("(edited)")).toBeInTheDocument();
    // Not your own comment: no Edit.
    expect(within(ann).queryByRole("button", { name: /Edit/ })).toBeNull();

    const add = within(section).getByRole("form", { name: "Add a comment" });
    await user.click(within(add).getByRole("button", { name: "Add the comment" }));
    expect(within(add).getByText("Write the comment.")).toBeInTheDocument();
    expect(posted).toBeNull();
    await user.type(within(add).getByLabelText(/^Add a comment/), "Fixed on staging?");
    await user.click(within(add).getByRole("button", { name: "Add the comment" }));
    const own = await within(timeline).findByRole("article", { name: "Comment by ops@x.test" });
    expect(within(own).getByText("Fixed on staging?")).toBeInTheDocument();
    expect(posted).toEqual({ body: "Fixed on staging?" });
    expect(within(add).getByLabelText(/^Add a comment/)).toHaveValue("");

    await user.click(within(own).getByRole("button", { name: /Edit/ }));
    const form = within(own).getByRole("form", { name: "Edit the comment" });
    expect(within(form).queryByRole("button", { name: "Save the comment" })).not.toBeInTheDocument();
    await user.click(within(form).getByRole("button", { name: "Done" }));
    expect(within(own).queryByRole("form", { name: "Edit the comment" })).toBeNull();

    await user.click(within(own).getByRole("button", { name: /Edit/ }));
    const form2 = within(own).getByRole("form", { name: "Edit the comment" });
    await user.clear(within(form2).getByLabelText(/^Your comment/));
    await user.click(within(form2).getByRole("button", { name: "Done" }));
    expect(within(form2).getByText("Write the comment.")).toBeInTheDocument();
    expect(within(own).getByRole("form", { name: "Edit the comment" })).toBeInTheDocument();
    expect(edited).toBeNull();

    await user.type(within(form2).getByLabelText(/^Your comment/), "Fixed on staging.");
    fireEvent.blur(within(form2).getByLabelText(/^Your comment/));
    expect(await within(form2).findByText("Saved ✓")).toBeInTheDocument();
    await user.click(within(form2).getByRole("button", { name: "Done" }));
    expect(within(own).queryByRole("form", { name: "Edit the comment" })).toBeNull();
    expect(await within(timeline).findByText("Fixed on staging.")).toBeInTheDocument();
    expect(edited).toEqual({ body: "Fixed on staging." });
    expect(within(within(timeline).getByRole("article", { name: "Comment by ops@x.test" })).getByText("(edited)")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("shows the server's refusal of an edit next to the comment", async () => {
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json([filed, mine("Long")])),
      http.put(`${API}/admin/tracker/items/12/comments/c2`, () =>
        HttpResponse.json({ message: "Write a comment of at most 20000 characters.", field: "body" }, { status: 400 })),
      http.post(`${API}/admin/tracker/items/12/comments`, () =>
        HttpResponse.json({ message: "Write a comment of at most 20000 characters.", field: "body" }, { status: 400 })),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const own = await screen.findByRole("article", { name: "Comment by ops@x.test" });
    await user.click(within(own).getByRole("button", { name: /Edit/ }));
    await user.type(within(own).getByLabelText(/^Your comment/), " more");
    await user.click(within(own).getByRole("button", { name: "Done" }));
    expect(await within(own).findByText("Write a comment of at most 20000 characters.")).toBeInTheDocument();
    expect(within(own).getByRole("form", { name: "Edit the comment" })).toBeInTheDocument();
    expect(within(own).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    // The server refuses a new comment too: the message shows under the box.
    const add = screen.getByRole("form", { name: "Add a comment" });
    await user.type(within(add).getByLabelText(/^Add a comment/), "Too long");
    await user.click(within(add).getByRole("button", { name: "Add the comment" }));
    expect(await within(add).findByText("Write a comment of at most 20000 characters.")).toBeInTheDocument();
  });

  it("shows an inline refusal that names no field and allows Retry", async () => {
    let fail = true;
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json([filed, mine("Mine")])),
      http.put(`${API}/admin/tracker/items/12/comments/c2`, () => {
        if (fail) return HttpResponse.json({ message: "You can edit only your own comments." }, { status: 403 });
        return HttpResponse.json([filed, mine("Mine more", "2026-12-05T12:10:00Z")]);
      }),
      http.post(`${API}/admin/tracker/items/12/comments`, () => new HttpResponse(null, { status: 404 })),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const own = await screen.findByRole("article", { name: "Comment by ops@x.test" });
    await user.click(within(own).getByRole("button", { name: /Edit/ }));
    await user.type(within(own).getByLabelText(/^Your comment/), " more");
    await user.click(within(own).getByRole("button", { name: "Done" }));
    expect(await within(own).findByText("You can edit only your own comments.")).toBeInTheDocument();
    expect(within(own).getByRole("form", { name: "Edit the comment" })).toBeInTheDocument();
    expect(within(own).getByLabelText(/^Your comment/)).toHaveValue("Mine more");
    fail = false;
    await user.click(within(own).getByRole("button", { name: "Retry" }));
    expect(await within(own).findByText("Saved ✓")).toBeInTheDocument();
    await user.click(within(own).getByRole("button", { name: "Done" }));
    expect(within(own).queryByRole("form", { name: "Edit the comment" })).toBeNull();
    const add = screen.getByRole("form", { name: "Add a comment" });
    await user.type(within(add).getByLabelText(/^Add a comment/), "Hello");
    await user.click(within(add).getByRole("button", { name: "Add the comment" }));
    // The text stays, so nothing is lost.
    await waitFor(() => expect(within(add).getByRole("button", { name: "Add the comment" })).toBeEnabled());
    expect(within(add).getByLabelText(/^Add a comment/)).toHaveValue("Hello");
  });

  it("shows the labels, the kind and the duplicate in words", async () => {
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json([{ ...changed, changes: [
        { field: "kind", from: "bug", to: "feature" }, { field: "verified", from: "false", to: "true" },
        { field: "duplicateOf", from: "", to: "7" }, { field: "areas", from: "maps", to: "maps, mobile" },
      ] }])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const timeline = await screen.findByRole("list", { name: "Timeline" });
    expect(await within(timeline).findByText(/changed the kind/)).toHaveTextContent("from Bug to Feature");
    expect(within(timeline).getByText(/changed the verified label/)).toHaveTextContent("from off to on");
    expect(within(timeline).getByText(/changed the duplicate/)).toHaveTextContent("from none to item 7");
    expect(within(timeline).getByText(/changed the areas/)).toHaveTextContent("from maps to maps, mobile");
  });
});

describe("the tracker emails (#303)", () => {
  it("turns each kind of email off and on for your own account", async () => {
    const puts: unknown[] = [];
    let current = { emailsEnabled: true, newItems: true, newComments: true };
    server.use(
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([])),
      http.put(`${API}/admin/tracker/email-settings`, async ({ request }) => {
        const body = (await request.json()) as Partial<typeof current>;
        puts.push(body);
        current = { ...current, ...body };
        current.emailsEnabled = current.newItems || current.newComments;
        return HttpResponse.json(current);
      }),
    );
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const items = await screen.findByLabelText("Email me when another super user files an item");
    const comments = screen.getByLabelText("Email me when another super user adds a comment");
    expect(items).toBeChecked();
    expect(comments).toBeChecked();

    // Turn off the emails about comments only: the emails about new items stay on.
    await user.click(comments);
    await waitFor(() => expect(comments).not.toBeChecked());
    expect(items).toBeChecked();
    expect(await screen.findByText("You will not get the emails about new comments.")).toBeInTheDocument();
    await user.click(items);
    await waitFor(() => expect(items).not.toBeChecked());
    await user.click(comments);
    await waitFor(() => expect(comments).toBeChecked());
    expect(await screen.findByText("You will get the emails about new comments.")).toBeInTheDocument();
    expect(puts).toEqual([{ newComments: false }, { newItems: false }, { newComments: true }]);
  });
});

describe("the unsubscribe link of a tracker email", () => {
  it("changes nothing when it opens, then turns off the kind of the link", async () => {
    const tokens: (string | null)[] = [];
    server.use(
      http.post(`${API}/tracker/email-unsubscribe`, ({ request }) => {
        tokens.push(new URL(request.url).searchParams.get("token"));
        return HttpResponse.json({ kind: "new_comments" });
      }),
    );
    const { user } = renderWithProviders(<TrackerUnsubscribe />, { route: "/unsubscribe?token=abc", path: "/unsubscribe", apex: true });
    const button = await screen.findByRole("button", { name: "Unsubscribe" });
    expect(tokens).toEqual([]);
    await user.click(button);
    expect(await screen.findByText(/You will not get emails about new comments in the tracker/)).toBeInTheDocument();
    expect(tokens).toEqual(["abc"]);
    expect(screen.queryByRole("button", { name: "Unsubscribe" })).not.toBeInTheDocument();
    expect(document.title).toContain("Unsubscribe");
  });

  it("shows the server's refusal of a link that does not work", async () => {
    server.use(
      http.post(`${API}/tracker/email-unsubscribe`, () =>
        HttpResponse.json({ message: "This unsubscribe link does not work." }, { status: 404 })),
    );
    const { user } = renderWithProviders(<TrackerUnsubscribe />, { route: "/unsubscribe?token=old", path: "/unsubscribe", apex: true });
    await user.click(await screen.findByRole("button", { name: "Unsubscribe" }));
    expect(await screen.findByText("This unsubscribe link does not work.")).toBeInTheDocument();
  });

  it("says that a link with no token is not complete, and sends nothing", async () => {
    let sent = false;
    server.use(http.post(`${API}/tracker/email-unsubscribe`, () => { sent = true; return HttpResponse.json({ kind: "new_items" }); }));
    renderWithProviders(<TrackerUnsubscribe />, { route: "/unsubscribe", path: "/unsubscribe", apex: true });
    expect(await screen.findByText("This unsubscribe link is not complete.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Unsubscribe" })).not.toBeInTheDocument();
    expect(sent).toBe(false);
  });
});

describe("the agent API keys (#305, #423)", () => {
  it("creates tracker and research keys, shows scope badges and matching API bases, and revokes a key", async () => {
    type Key = components["schemas"]["TrackerApiKey"];
    const old: Key = { id: "k1", name: "Verifier", scope: "tracker", hint: "wxyz", createdByName: "ann@x.test", createdAt: "2026-12-01T10:00:00Z", lastUsedAt: "2026-12-02T10:00:00Z" };
    let keys: Key[] = [old];
    const posts: unknown[] = [];
    let revoked = "";
    server.use(
      http.get(`${API}/admin/tracker/api-keys`, () => HttpResponse.json(keys)),
      http.post(`${API}/admin/tracker/api-keys`, async ({ request }) => {
        const body = (await request.json()) as { name: string; scope?: Key["scope"] };
        posts.push(body);
        if (body.name === "taken") return HttpResponse.json({ message: "Write a name of at most 80 characters.", field: "name" }, { status: 400 });
        if (body.name === "bad-scope") return HttpResponse.json({ message: "Choose the scope tracker or research.", field: "scope" }, { status: 400 });
        const scope = body.scope ?? "tracker";
        const key: Key = {
          id: scope === "research" ? "k3" : "k2",
          name: body.name,
          scope,
          hint: scope === "research" ? "rstu" : "abcd",
          createdByName: "ops@x.test",
          createdAt: "2026-12-07T10:00:00Z",
        };
        keys = [key, ...keys];
        return HttpResponse.json({ key, token: scope === "research" ? "pkt_researchvaluerstu" : "pkt_secretvalueabcd" }, { status: 201 });
      }),
      http.post(`${API}/admin/tracker/api-keys/:id/revoke`, ({ params }) => {
        revoked = String(params.id);
        keys = keys.map((k) => (k.id === revoked ? { ...k, revokedAt: "2026-12-07T11:00:00Z", revokedByName: "ops@x.test" } : k));
        return HttpResponse.json(keys.find((k) => k.id === revoked));
      }),
    );
    const { user } = renderWithProviders(<TrackerApiKeys />, { route: "/console/tracker/api-keys", path: "/console/tracker/api-keys", apex: true });
    expect(await screen.findByRole("heading", { name: "Agent API keys" })).toBeInTheDocument();
    expect(document.title).toContain("Agent API keys");
    const list = await screen.findByRole("list", { name: "API keys" });
    expect(await within(list).findByText("Verifier")).toBeInTheDocument();
    expect(within(list).getByText("Tracker", { selector: "span" })).toBeInTheDocument();
    expect(within(list).getByText("ends in wxyz")).toBeInTheDocument();
    expect(within(list).getByText(/Created by ann@x.test/)).toHaveTextContent("last used");
    expect(screen.queryByText(/pkt_/)).not.toBeInTheDocument();

    // The name is required; the server's refusal shows on the named field (name or scope).
    await user.click(screen.getByRole("button", { name: "Create key" }));
    expect(await screen.findByText(/Enter a name for the key/)).toBeInTheDocument();
    expect(posts).toEqual([]);
    const form = screen.getByRole("form", { name: "New API key" });
    expect(within(form).getByLabelText("Scope")).toHaveValue("tracker");

    await user.type(within(form).getByLabelText(/^Name of the key/), "taken");
    await user.click(within(form).getByRole("button", { name: "Create key" }));
    expect(await within(form).findByText("Write a name of at most 80 characters.")).toBeInTheDocument();

    await user.clear(within(form).getByLabelText(/^Name of the key/));
    await user.type(within(form).getByLabelText(/^Name of the key/), "bad-scope");
    await user.click(within(form).getByRole("button", { name: "Create key" }));
    expect(await within(form).findByText("Choose the scope tracker or research.")).toBeInTheDocument();

    // A new tracker key shows one time with /api/v1/tracker/items, at the top of the list.
    await user.clear(within(form).getByLabelText(/^Name of the key/));
    await user.type(within(form).getByLabelText(/^Name of the key/), "Builder agent");
    await user.click(within(form).getByRole("button", { name: "Create key" }));
    const fresh = await screen.findByRole("region", { name: "New key" });
    expect(within(fresh).getByText("pkt_secretvalueabcd")).toBeInTheDocument();
    expect(within(fresh).getByText(/only this one time/)).toBeInTheDocument();
    expect(within(fresh).getByText(`${window.location.origin}/api/v1/tracker/items`)).toBeInTheDocument();
    expect(posts.at(-1)).toEqual({ name: "Builder agent", scope: "tracker" });
    await user.click(within(fresh).getByRole("button", { name: "Copy" }));
    expect(await within(fresh).findByRole("button", { name: "Copied" })).toBeInTheDocument();
    expect(await navigator.clipboard.readText()).toBe("pkt_secretvalueabcd");
    expect(within(form).getByLabelText(/^Name of the key/)).toHaveValue("");
    expect(within(list).getAllByRole("listitem")[0]).toHaveTextContent("Builder agent");
    expect(within(list).getAllByRole("listitem")[0]).toHaveTextContent("Tracker");
    expect(within(list).getAllByRole("listitem")[0]).toHaveTextContent("never used");
    await user.click(within(fresh).getByRole("button", { name: "Done" }));
    expect(screen.queryByText("pkt_secretvalueabcd")).not.toBeInTheDocument();

    // A research key shows /api/v1/research/ and its Research badge, then resets Scope to tracker.
    await user.type(within(form).getByLabelText(/^Name of the key/), "Harbor researcher");
    await user.selectOptions(within(form).getByLabelText("Scope"), "research");
    await user.click(within(form).getByRole("button", { name: "Create key" }));
    const freshResearch = await screen.findByRole("region", { name: "New key" });
    expect(within(freshResearch).getByText("pkt_researchvaluerstu")).toBeInTheDocument();
    expect(within(freshResearch).getByText(`${window.location.origin}/api/v1/research/`)).toBeInTheDocument();
    expect(posts.at(-1)).toEqual({ name: "Harbor researcher", scope: "research" });
    expect(within(form).getByLabelText("Scope")).toHaveValue("tracker");
    const researchRow = within(list).getAllByRole("listitem")[0];
    expect(researchRow).toHaveTextContent("Harbor researcher");
    expect(within(researchRow).getByText("Research", { selector: "span" })).toBeInTheDocument();

    // Revoke asks first, then the key shows as revoked with no button.
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const row = within(list).getByText("Verifier").closest("li")!;
    await user.click(within(row).getByRole("button", { name: "Revoke" }));
    expect(confirm).toHaveBeenCalled();
    await waitFor(() => expect(revoked).toBe("k1"));
    await waitFor(() => expect(within(list).getByText("Verifier").closest("li")!).toHaveTextContent("revoked by ops@x.test"));
    expect(within(within(list).getByText("Verifier").closest("li")!).queryByRole("button", { name: "Revoke" })).not.toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    confirm.mockRestore();
  });

  it("opens from the tracker list", async () => {
    server.use(http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([])));
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    await user.click(await screen.findByRole("button", { name: "API keys" }));
    // The page leaves the list for the keys page.
    await waitFor(() => expect(screen.queryByRole("list", { name: "Tracker items" })).not.toBeInTheDocument());
  });
});

describe("the files (#304)", () => {
  type Attachment = components["schemas"]["TrackerAttachment"];
  const shot: Attachment = { id: "f1", filename: "screen.png", contentType: "image/png", sizeBytes: 3 * 1024 * 1024, uploaderName: "ops@x.test", createdAt: "2026-12-05T12:00:00Z" };
  const log: Attachment = { id: "f2", filename: "console.txt", contentType: "text/plain", sizeBytes: 300, uploaderName: "ops@x.test", createdAt: "2026-12-05T12:01:00Z", commentId: "c2" };
  const png = (name = "screen.png") => new File(["\x89PNG\r\n\x1a\n"], name, { type: "image/png" });
  // jsdom files do not survive formData() parsing here, and this test environment renames a
  // jsdom File to "blob". So the test reads the raw body: the type of the file and the comment.
  const sent = async (request: Request) => {
    const raw = await request.text();
    return { type: /name="file"; filename="[^"]+"\r\nContent-Type: ([^\r]+)/.exec(raw)?.[1] ?? "", commentId: /name="commentId"\r\n\r\n([^\r]+)/.exec(raw)?.[1] ?? null };
  };

  it("files a new item with its files, and says which file the server refused", async () => {
    const uploads: { type: string; commentId: string | null }[] = [];
    server.use(
      http.post(`${API}/admin/tracker/items`, () => HttpResponse.json(item({ number: 14 }), { status: 201 })),
      http.post(`${API}/admin/tracker/items/14/attachments`, async ({ request }) => {
        const s = await sent(request);
        uploads.push(s);
        if (s.type === "application/pdf") return HttpResponse.json({ message: "Attach a PDF, a PNG or JPEG image, or a text file. This file is a different type.", field: "file" }, { status: 400 });
        return HttpResponse.json(item({ number: 14, attachments: [shot] }), { status: 201 });
      }),
      http.get(`${API}/admin/tracker/items/14`, () => HttpResponse.json(item({ number: 14, attachments: [shot] }))),
    );
    const { user } = renderWithProviders(<></>, {
      route: "/console/tracker/new", apex: true,
      routes: [{ path: "/console/tracker/new", element: <TrackerNew /> }, { path: "/console/tracker/:number", element: <TrackerItemPage /> }],
    });
    const form = await screen.findByRole("form", { name: "New tracker item" });
    await user.click(within(form).getByLabelText("Bug"));
    await user.type(within(form).getByLabelText(/^Title/), "Blank map");
    await user.type(within(form).getByLabelText(/^What happened/), "Nothing shows.");
    // The page refuses a type that the server does not accept, before the save.
    fireEvent.change(within(form).getByLabelText("Add file"), { target: { files: [new File(["GIF89a"], "anim.gif", { type: "image/gif" })] } });
    expect(within(form).getByText("anim.gif is not a PDF, a PNG or JPEG image, or a text file.")).toBeInTheDocument();
    await user.upload(within(form).getByLabelText("Add file"), [png(), new File(["x"], "fake.pdf", { type: "application/pdf" }), new File(["y"], "extra.txt", { type: "text/plain" })]);
    const chosen = within(form).getByRole("list", { name: "Files to attach" });
    expect(within(chosen).getAllByRole("listitem")).toHaveLength(3);
    await user.click(within(chosen).getByRole("button", { name: "Remove extra.txt" }));
    expect(within(chosen).getAllByRole("listitem")).toHaveLength(2);
    await user.click(within(form).getByRole("button", { name: "File the item" }));
    expect(await screen.findByRole("heading", { name: "#14 The map is blank" })).toBeInTheDocument();
    expect(uploads).toEqual([{ type: "image/png", commentId: null }, { type: "application/pdf", commentId: null }]);
    expect(await screen.findByText(/Item 14 filed, but a file was not attached\. fake\.pdf: Attach a PDF/)).toBeInTheDocument();
  });

  it("shows the files of the item and of a comment, attaches and removes a file", async () => {
    let current = item({ attachments: [shot, log] });
    const mineWithFile: Entry = { id: "c2", type: "comment", at: "2026-12-05T12:00:00Z", actorName: "ops@x.test", body: "The log.", changes: [], mine: true };
    const history: Entry[] = [
      { id: "e5", type: "file_added", at: "2026-12-05T12:00:00Z", actorName: "ops@x.test", mine: false, changes: [{ field: "file", from: "", to: "screen.png" }] },
      { id: "e6", type: "file_removed", at: "2026-12-05T12:02:00Z", actorName: "ann@x.test", mine: false, changes: [{ field: "file", from: "old.pdf", to: "" }] },
      mineWithFile,
    ];
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(current)),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json(history)),
      http.post(`${API}/admin/tracker/items/12/attachments`, () => {
        current = item({ attachments: [shot, log, { ...shot, id: "f3", filename: "second.png" }], updatedAt: "2026-12-05T13:00:00Z" });
        return HttpResponse.json(current, { status: 201 });
      }),
      http.delete(`${API}/admin/tracker/items/12/attachments/f1`, () => {
        current = item({ attachments: [log], updatedAt: "2026-12-05T14:00:00Z" });
        return HttpResponse.json(current);
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const files = await screen.findByRole("region", { name: "Files of the item" });
    // An image shows as a small picture that opens full size.
    const img = within(files).getByRole("img", { name: "screen.png" });
    expect(img).toHaveAttribute("src", "/api/v1/admin/tracker/items/12/attachments/f1/file");
    expect(img.closest("a")).toHaveAttribute("href", "/api/v1/admin/tracker/items/12/attachments/f1/file");
    expect(img.closest("a")).toHaveAttribute("target", "_blank");
    // The text file of the comment shows under the comment as a link, not in the item's files.
    expect(within(files).queryByText("console.txt")).toBeNull();
    const comment = await screen.findByRole("article", { name: "Comment by ops@x.test" });
    expect(within(comment).getByRole("link", { name: "console.txt" })).toHaveAttribute("href", "/api/v1/admin/tracker/items/12/attachments/f2/file");
    expect(within(comment).queryByRole("img")).toBeNull();
    // The history names each file.
    const timeline = screen.getByRole("list", { name: "Timeline" });
    expect(within(timeline).getByText(/added the file/)).toHaveTextContent("added the file screen.png");
    expect(within(timeline).getByText(/removed the file/)).toHaveTextContent("removed the file old.pdf");

    expect(within(files).getByText("3.0 MB")).toBeInTheDocument();
    const attach = within(files).getByRole("form", { name: "Attach files" });
    // The button opens the browser's file chooser (the hidden input).
    await user.click(within(attach).getByRole("button", { name: "Add file" }));
    await user.upload(within(attach).getByLabelText("Add file"), png("second.png"));
    await user.click(within(attach).getByRole("button", { name: "Attach the file" }));
    expect(await within(files).findByRole("img", { name: "second.png" })).toBeInTheDocument();
    expect(await screen.findByText("File attached.")).toBeInTheDocument();

    await user.click(within(files).getByRole("button", { name: "Remove screen.png" }));
    await waitFor(() => expect(within(files).queryByRole("img", { name: "screen.png" })).toBeNull());
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("adds a comment with a file: the file goes with the new comment", async () => {
    let current = item();
    const uploads: { type: string; commentId: string | null }[] = [];
    const own: Entry = { id: "c9", type: "comment", at: "2026-12-05T12:00:00Z", actorName: "ops@x.test", body: "See the picture.", changes: [], mine: true };
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(current)),
      http.post(`${API}/admin/tracker/items/12/comments`, () => HttpResponse.json([own], { status: 201 })),
      http.post(`${API}/admin/tracker/items/12/attachments`, async ({ request }) => {
        uploads.push(await sent(request));
        current = item({ attachments: [{ ...shot, commentId: "c9" }], updatedAt: "2026-12-05T13:00:00Z" });
        return HttpResponse.json(current, { status: 201 });
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const add = await screen.findByRole("form", { name: "Add a comment" });
    await user.type(within(add).getByLabelText(/^Add a comment/), "See the picture.");
    await user.upload(within(add).getByLabelText("Add file"), png());
    await user.click(within(add).getByRole("button", { name: "Add the comment" }));
    await waitFor(() => expect(uploads).toEqual([{ type: "image/png", commentId: "c9" }]));
    expect(await screen.findByText("Comment added.")).toBeInTheDocument();
    expect(within(add).queryByRole("list", { name: "Files to attach" })).toBeNull();
  });
});

describe("export and import (#333)", () => {
  const file = { format: "pierkeeper-tracker", version: 1, instance: { id: "inst", name: "staging.pierkeeper.com" }, exportedAt: "2026-12-07T10:00:00Z", items: [] };

  it("exports the items of the filter as a file", async () => {
    const queries: string[] = [];
    server.use(
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([])),
      http.get(`${API}/admin/tracker/export`, ({ request }) => {
        queries.push(new URL(request.url).searchParams.toString());
        return HttpResponse.json({ ...file, items: [{ key: "inst#1" }, { key: "inst#2" }] });
      }),
    );
    const create = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:x");
    const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker?kind=bug", path: "/console/tracker", apex: true });
    await user.click(await screen.findByRole("button", { name: "Export" }));
    expect(await screen.findByText("Exported 2 items.")).toBeInTheDocument();
    expect(queries).toEqual(["kind=bug&status=open"]);
    expect(click).toHaveBeenCalled();
    expect((click.mock.contexts[0] as HTMLAnchorElement).download).toBe("tracker-staging.pierkeeper.com-2026-12-07.json");
    create.mockRestore();
    revoke.mockRestore();
    click.mockRestore();
  });

  it("imports a file, shows the result and reads the list again, or says why nothing changed", async () => {
    let lists = 0;
    let sent: unknown = null;
    let refuse = false;
    server.use(
      http.get(`${API}/admin/tracker/items`, () => {
        lists++;
        return HttpResponse.json([]);
      }),
      http.post(`${API}/admin/tracker/import`, async ({ request }) => {
        sent = await request.json();
        if (refuse) return HttpResponse.json({ message: 'Item "x" (y): Choose bug or feature.', field: "file" }, { status: 400 });
        return HttpResponse.json({ added: [20, 21], updated: [4], unchanged: [] });
      }),
    );
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    await screen.findByText("No items match.");
    const input = screen.getByLabelText("Import file");
    await user.upload(input, new File([JSON.stringify(file)], "tracker.json", { type: "application/json" }));
    expect(await screen.findByText("Import done: 2 added, 1 updated, 0 with no change.")).toBeInTheDocument();
    expect(sent).toEqual(file);
    await waitFor(() => expect(lists).toBe(2));

    refuse = true;
    await user.upload(input, new File([JSON.stringify(file)], "tracker.json", { type: "application/json" }));
    expect(await screen.findByText(/Nothing was imported\. Item "x" \(y\): Choose bug or feature\./)).toBeInTheDocument();

    await user.upload(input, new File(["not json"], "notes.json", { type: "application/json" }));
    expect(await screen.findByText(/The file is not a tracker export\./)).toBeInTheDocument();
  });

  it("shows where an imported item came from in its history", async () => {
    server.use(
      http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item({ source: "import" }))),
      http.get(`${API}/admin/tracker/items/12/timeline`, () => HttpResponse.json([
        { id: "e1", type: "imported", at: "2026-12-05T10:00:00Z", actorName: "ops@x.test", mine: false, changes: [{ field: "source", from: "", to: "staging.pierkeeper.com item 4" }] },
      ])),
      http.get(`${API}/admin/tracker/items/12/attachments`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const timeline = await screen.findByRole("list", { name: "Timeline" });
    expect(await within(timeline).findByText(/imported this item from/)).toHaveTextContent("staging.pierkeeper.com item 4");
  });
});

describe("GitHub mirror (#353)", () => {
  const prStaging = {
    number: 410, title: "Mirror PR", state: "open" as const, draft: false, headRef: "feat/353", baseRef: "staging",
    authorLogin: "petergene", url: "https://github.com/arelplane/harbormaster/pull/410",
    linkedIssueNumbers: [353], createdAt: "2026-12-07T12:00:00Z", updatedAt: "2026-12-07T12:30:00Z",
  };
  const prMaster = {
    number: 411, title: "Release to master", state: "open" as const, draft: false, headRef: "staging", baseRef: "master",
    authorLogin: "arel", url: "https://github.com/arelplane/harbormaster/pull/411",
    linkedIssueNumbers: [353], createdAt: "2026-12-07T12:40:00Z", updatedAt: "2026-12-07T12:50:00Z",
  };
  const prOther = {
    number: 412, title: "Other branch PR", state: "open" as const, draft: true, headRef: "exp", baseRef: "develop",
    authorLogin: "pete", url: "https://github.com/arelplane/harbormaster/pull/412",
    linkedIssueNumbers: [], createdAt: "2026-12-07T12:45:00Z", updatedAt: "2026-12-07T12:55:00Z",
  };
  const ghItem = item({
    id: "gh1", number: 50, kind: "feature", title: "Tracker mirror", status: "ready", priority: "P1",
    areas: ["platform"], source: "github", githubIssueNumber: 353, githubState: "open",
    githubUrl: "https://github.com/arelplane/harbormaster/issues/353",
    assignees: ["petergene"], pullRequests: [prStaging, prMaster], reporterName: "petergene",
  });

  it("shows GitHub items, open pull requests by branch, source filter, sync, board view and column move", async () => {
    const queries: string[] = [];
    let synced = false;
    let movedTo: string | null = null;
    server.use(
      http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json({
        configured: true, readOnly: false, webhookConfigured: true, repo: "arelplane/harbormaster",
        lastSyncedAt: "2026-12-07T13:00:00Z", issuesSynced: 2, prsSynced: 2,
      })),
      http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json([prStaging, prMaster, prOther])),
      http.get(`${API}/admin/tracker/items`, ({ request }) => {
        const q = new URL(request.url).searchParams;
        queries.push(q.toString());
        if (q.get("source") === "other") return HttpResponse.json([item()]);
        return HttpResponse.json([ghItem]);
      }),
      http.post(`${API}/admin/tracker/github/sync`, () => {
        synced = true;
        return HttpResponse.json({ issuesAdded: 1, issuesUpdated: 1, prsSynced: 2, syncedAt: "2026-12-07T13:05:00Z" });
      }),
      http.put(`${API}/admin/tracker/items/50/column`, async ({ request }) => {
        const body = (await request.json()) as { status: string };
        movedTo = body.status;
        return HttpResponse.json({ ...ghItem, status: body.status });
      }),
    );

    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });

    // The open pull requests are rows of the list, by target branch: staging, master, then others.
    const list = await screen.findByRole("list", { name: "Tracker items" });
    const prRows = await within(list).findAllByRole("article", { name: /^Pull request #/ });
    expect(prRows.map((r) => r.getAttribute("aria-label"))).toEqual(["Pull request #410", "Pull request #411", "Pull request #412"]);
    expect(within(prRows[0]).getByText("Waiting for staging")).toBeInTheDocument();
    expect(within(prRows[1]).getByText("Waiting for master")).toBeInTheDocument();
    expect(within(prRows[2]).getByText("Into develop")).toBeInTheDocument();
    expect(within(prRows[2]).getByText("Draft")).toBeInTheDocument();
    expect(within(prRows[0]).getByRole("link", { name: "Mirror PR" })).toHaveAttribute("href", prStaging.url);
    expect(screen.queryByRole("region", { name: "Open pull requests" })).not.toBeInTheDocument();

    expect(within(list).getByText("Tracker mirror")).toBeInTheDocument();
    expect(within(list).getByRole("link", { name: "GitHub #353" })).toHaveAttribute("href", ghItem.githubUrl);
    expect(within(list).getByText("Open on GitHub")).toBeInTheDocument();
    expect(within(list).getByText("Assigned to petergene")).toBeInTheDocument();
    expect(within(list).getByRole("link", { name: /PR #411.*staging → master/ })).toHaveAttribute("href", prMaster.url);

    await user.selectOptions(screen.getByLabelText("Column for #50"), "in_progress");
    await waitFor(() => expect(movedTo).toBe("in_progress"));

    await user.selectOptions(screen.getByLabelText("Source"), "other");
    await waitFor(() => expect(queries.at(-1)).toBe("status=open&source=other"));
    expect(await within(list).findByText("The map is blank")).toBeInTheDocument();
    // Ideas and feedback are not pull requests.
    expect(within(list).queryByRole("article", { name: /^Pull request #/ })).not.toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Source"), "github");
    await waitFor(() => expect(queries.at(-1)).toBe("status=open&source=github"));
    await user.selectOptions(screen.getByLabelText("Source"), "all");
    await waitFor(() => expect(queries.at(-1)).toBe("status=open"));

    const indicator = screen.getByRole("button", { name: /^GitHub sync: Synced/ });
    expect(indicator).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("button", { name: "Sync GitHub" })).not.toBeInTheDocument();
    await user.click(indicator);
    const details = screen.getByRole("dialog", { name: "GitHub sync" });
    expect(within(details).getByText("arelplane/harbormaster")).toBeInTheDocument();
    expect(within(details).getByText("Live updates")).toBeInTheDocument();
    await user.click(within(details).getByRole("button", { name: "Sync GitHub" }));
    await waitFor(() => expect(synced).toBe(true));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "GitHub sync" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Board" }));
    const board = await screen.findByLabelText("Tracker board");
    expect(within(board).getByRole("region", { name: "Ready" })).toBeInTheDocument();
    expect(within(board).getByRole("region", { name: "In progress" })).toBeInTheDocument();
    expect(within(board).getByRole("region", { name: "In review" })).toBeInTheDocument();
    expect(within(board).getAllByRole("region").map((el) => el.getAttribute("aria-label"))).toEqual(["Backlog", "Ready", "In progress", "In review", "Done"]);
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("filters to the pull requests, puts them in In progress, and moves an item by drag and drop", async () => {
    const queries: string[] = [];
    let movedTo: string | null = null;
    server.use(
      http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json([prMaster, prStaging])),
      http.get(`${API}/admin/tracker/items`, ({ request }) => {
        queries.push(new URL(request.url).searchParams.toString());
        return HttpResponse.json([ghItem]);
      }),
      http.put(`${API}/admin/tracker/items/50/column`, async ({ request }) => {
        const body = (await request.json()) as { status: string };
        movedTo = body.status;
        return HttpResponse.json({ ...ghItem, status: body.status });
      }),
    );

    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker?view=board", path: "/console/tracker", apex: true });

    // The board takes the full width; the columns keep a minimum width and scroll sideways (#371).
    const board = await screen.findByLabelText("Tracker board");
    expect(board.closest(".max-w-none")).not.toBeNull();
    // `relative` keeps sr-only labels inside the scroll container so narrow viewports do not scroll the whole page sideways.
    expect(board).toHaveClass("relative", "grid-flow-col", "auto-cols-[minmax(15rem,1fr)]", "overflow-x-auto");
    // A wide screen keeps the minimum width too: the board scrolls sideways, it does not squeeze the columns.
    expect(board.className).not.toMatch(/xl:/);
    // A narrow screen never stacks the columns one under the other.
    expect(board).not.toHaveClass("sm:grid-cols-2");
    expect(board).not.toHaveClass("lg:grid-cols-4");
    const inProgress = within(board).getByRole("region", { name: "In progress" });
    expect(inProgress).toHaveClass("snap-start");
    const ready = within(board).getByRole("region", { name: "Ready" });
    expect(await within(inProgress).findByRole("article", { name: "Pull request #410" })).toBeInTheDocument();
    expect(within(inProgress).getByRole("article", { name: "Pull request #411" })).toBeInTheDocument();
    expect(within(inProgress).getByText("2")).toBeInTheDocument();
    // A pull request cannot be dragged or moved.
    expect(within(inProgress).getByRole("article", { name: "Pull request #410" })).not.toHaveAttribute("draggable");
    expect(within(inProgress).queryByLabelText(/Column for/)).not.toBeInTheDocument();

    // Drag the item from Ready and drop it on In review.
    const card = within(ready).getByRole("article", { name: "Item #50" });
    expect(card).toHaveAttribute("draggable", "true");
    // A pull request label fits its card: parts wrap cleanly inside narrow cards, and long
    // branches shorten with an ellipsis (#371).
    const prLabel = within(card).getByRole("link", { name: /PR #410/ });
    expect(prLabel).toHaveClass("max-w-full", "min-w-0", "flex-wrap");
    expect(prLabel).toHaveAttribute("title", "PR #410 → staging · open");
    expect(within(prLabel).getByText("→ staging")).toHaveClass("truncate");
    const inReview = within(board).getByRole("region", { name: "In review" });
    const dataTransfer = { setData: vi.fn(), getData: () => "50", effectAllowed: "", dropEffect: "" };
    fireEvent.dragStart(card, { dataTransfer });
    expect(dataTransfer.setData).toHaveBeenCalledWith("text/plain", "50");
    fireEvent.dragOver(inReview, { dataTransfer });
    fireEvent.drop(inReview, { dataTransfer });
    await waitFor(() => expect(movedTo).toBe("in_review"));
    expect(await within(inReview).findByRole("article", { name: "Item #50" })).toBeInTheDocument();

    // A drop with no drag started moves nothing.
    movedTo = null;
    fireEvent.drop(ready, { dataTransfer });
    expect(movedTo).toBeNull();

    // The Source filter "Pull requests" shows only the pull requests and asks for no items.
    const before = queries.length;
    await user.selectOptions(screen.getByLabelText("Source"), "pulls");
    expect(await within(board).findByRole("article", { name: "Pull request #410" })).toBeInTheDocument();
    expect(within(board).queryByRole("article", { name: "Item #50" })).not.toBeInTheDocument();
    expect(queries.length).toBe(before);
    expect(screen.queryByRole("button", { name: /Export/ })).not.toBeInTheDocument();

    // A filter that a pull request cannot match hides the pull requests.
    await user.selectOptions(screen.getByLabelText("Source"), "github");
    await waitFor(() => expect(queries.at(-1)).toBe("status=open&source=github"));
    expect(within(board).queryByRole("article", { name: /^Pull request #/ })).not.toBeInTheDocument();
  });

  it("searches the pull requests by title or number in the list", async () => {
    server.use(
      http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json([prStaging, prMaster])),
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerList />, { route: "/console/tracker?source=pulls&q=%23411", path: "/console/tracker", apex: true });
    const list = await screen.findByRole("list", { name: "Tracker items" });
    expect(await within(list).findByRole("article", { name: "Pull request #411" })).toBeInTheDocument();
    expect(within(list).queryByRole("article", { name: "Pull request #410" })).not.toBeInTheDocument();
    expect(within(list).queryByText("No items match.")).not.toBeInTheDocument();
  });

  it("shows GitHub mirror item detail and autosaves its board column", async () => {
    let movedTo: string | null = null;
    let fail = false;
    server.use(
      http.get(`${API}/admin/tracker/items/50`, () => HttpResponse.json(ghItem)),
      http.put(`${API}/admin/tracker/items/50/column`, async ({ request }) => {
        const body = (await request.json()) as { status: string };
        if (fail) return HttpResponse.json({ message: "GitHub error." }, { status: 502 });
        movedTo = body.status;
        return HttpResponse.json({ ...ghItem, status: body.status });
      }),
    );

    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/50", path: "/console/tracker/:number", apex: true });
    expect(await screen.findByRole("link", { name: /Open issue #353 on GitHub/ })).toHaveAttribute("href", ghItem.githubUrl);
    expect(screen.queryByRole("form", { name: "Edit the item" })).toBeNull();
    expect(screen.getByRole("region", { name: "Pull requests" })).toHaveTextContent("#410 Mirror PR");

    const form = screen.getByRole("form", { name: "Change GitHub project status" });
    expect(within(form).getByText(/Done means merged into development/)).toBeInTheDocument();
    expect(within(form).getAllByRole("option").map((el) => el.textContent)).toEqual([
      "Backlog", "Ready", "In progress", "In review", "Done",
    ]);
    expect(within(form).queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    await user.selectOptions(within(form).getByLabelText("GitHub project status"), "in_progress");
    await waitFor(() => expect(movedTo).toBe("in_progress"));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();

    await user.selectOptions(within(form).getByLabelText("GitHub project status"), "in_review");
    await waitFor(() => expect(movedTo).toBe("in_review"));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();

    fail = true;
    await user.selectOptions(within(form).getByLabelText("GitHub project status"), "in_progress");
    expect(await within(form).findByText("GitHub error.")).toBeInTheDocument();
    fail = false;
    await user.click(within(form).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(movedTo).toBe("in_progress"));
    expect(await within(form).findByText("Saved ✓")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});

describe("GitHub sync indicator in the page header", () => {
  const base = { configured: true, readOnly: false, webhookConfigured: false, repo: "arelplane/harbormaster", issuesSynced: 3, prsSynced: 1 };
  const now = Date.parse("2026-12-08T12:00:00Z");

  it("gives one state and one short word for each case", () => {
    expect(syncState({ ...base, configured: false }, now)).toBe("off");
    expect(syncState(base, now)).toBe("never");
    expect(syncState({ ...base, lastSyncedAt: "2026-12-06T12:00:00Z" }, now)).toBe("stale");
    expect(syncState({ ...base, webhookConfigured: true, lastSyncedAt: "2026-12-06T12:00:00Z" }, now)).toBe("synced");
    expect(syncState({ ...base, lastSyncedAt: "2026-12-08T11:57:00Z" }, now)).toBe("synced");
    expect(ago("2026-12-08T11:59:30Z", now)).toBe("just now");
    expect(ago("2026-12-08T11:57:00Z", now)).toBe("3m ago");
    expect(ago("2026-12-08T09:00:00Z", now)).toBe("3h ago");
    expect(ago("2026-12-04T12:00:00Z", now)).toBe("4d ago");
  });

  it("asks for a sync when the mirror was never synced, and shows the state when sync is off", async () => {
    server.use(http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json(base)));
    const { user, unmount } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const indicator = await screen.findByRole("button", { name: "GitHub sync: Not synced" });
    await user.click(indicator);
    expect(within(screen.getByRole("dialog", { name: "GitHub sync" })).getByText("Never")).toBeInTheDocument();
    await user.click(document.body);
    expect(screen.queryByRole("dialog", { name: "GitHub sync" })).not.toBeInTheDocument();
    unmount();

    server.use(http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json({ ...base, configured: false })));
    const second = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    await second.user.click(await screen.findByRole("button", { name: "GitHub sync: GitHub off" }));
    const details = screen.getByRole("dialog", { name: "GitHub sync" });
    expect(within(details).getByText("GitHub sync is not configured.")).toBeInTheDocument();
    expect(within(details).queryByRole("button", { name: "Sync GitHub" })).not.toBeInTheDocument();
  });

  it("explains the limits of a site that only reads public GitHub data", async () => {
    server.use(http.get(`${API}/admin/tracker/github/status`, () => HttpResponse.json({ ...base, readOnly: true, lastSyncedAt: new Date().toISOString() })));
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    await user.click(await screen.findByRole("button", { name: "GitHub sync: Synced just now" }));
    const details = screen.getByRole("dialog", { name: "GitHub sync" });
    expect(within(details).getByText(/This site only reads public GitHub data/)).toBeInTheDocument();
    expect(within(details).getByRole("button", { name: "Sync GitHub" })).toBeEnabled();
  });
});

describe("create and link GitHub issues (#354)", () => {
  const linked510 = {
    githubIssueNumber: 510,
    url: "https://github.com/arelplane/harbormaster/issues/510",
    inMirror: true,
    trackerNumber: 51,
    title: "Waitlist alerts",
    status: "in_progress" as const,
    githubState: "open" as const,
    priority: "P1" as const,
    assignees: ["petergene"],
    pullRequests: [{
      number: 700, title: "Fix #510", state: "open" as const, draft: false, headRef: "fix-510", baseRef: "staging",
      authorLogin: "petergene", url: "https://github.com/arelplane/harbormaster/pull/700",
      linkedIssueNumbers: [510], createdAt: "2026-12-07T12:00:00Z", updatedAt: "2026-12-07T12:30:00Z",
    }],
    createdAt: "2026-12-07T12:00:00Z",
  };
  const linked600 = {
    githubIssueNumber: 600,
    url: "https://github.com/arelplane/harbormaster/issues/600",
    inMirror: false,
    assignees: [],
    pullRequests: [],
    createdAt: "2026-12-07T12:05:00Z",
  };

  it("shows the linked issue and prevents accidental retries when the project write fails", async () => {
    let created = false;
    const message = "Created and linked GitHub issue #510. Set its status in project 3, then sync. Do not create another issue.";
    server.use(
      http.get(`${API}/admin/tracker/items/15`, () =>
        HttpResponse.json(item({ number: 15, githubIssues: created ? [linked510] : [] }))),
      http.post(`${API}/admin/tracker/items/15/github-issues/create`, () => {
        created = true;
        return HttpResponse.json({ field: "projectStatus", message }, { status: 502 });
      }),
    );
    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/15", path: "/console/tracker/:number", apex: true });
    const section = await screen.findByRole("region", { name: "GitHub issues" });
    const create = within(section).getByRole("button", { name: "Create GitHub issue" });
    await user.click(create);
    expect(await within(section).findByText(message)).toBeInTheDocument();
    expect(await within(section).findByRole("link", { name: "GitHub #510" })).toHaveAttribute("href", linked510.url);
    expect(create).toBeDisabled();
  });

  it("creates a GitHub issue and opens the new GitHub mirror item", async () => {
    const idea = item({ number: 15, kind: "feature", title: "Waitlist alerts", whatItDoes: "Emails people.", whatHappened: "" });
    const mirror = item({
      id: "i51", number: 51, kind: "feature", title: "Waitlist alerts", source: "github",
      githubIssueNumber: 510, githubState: "open", githubUrl: linked510.url, whatItDoes: "", whatHappened: "",
    });
    server.use(
      http.get(`${API}/admin/tracker/items/15`, () => HttpResponse.json(idea)),
      http.get(`${API}/admin/tracker/items/51`, () => HttpResponse.json(mirror)),
      http.get(`${API}/admin/tracker/items/51/timeline`, () => HttpResponse.json([])),
      http.post(`${API}/admin/tracker/items/15/github-issues/create`, () =>
        HttpResponse.json({
          ...idea,
          status: "duplicate",
          duplicateOf: 51,
          closedAt: "2026-12-08T12:00:00Z",
          githubIssues: [linked510],
        }, { status: 201 })),
    );

    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/15", path: "/console/tracker/:number", apex: true });
    const section = await screen.findByRole("region", { name: "GitHub issues" });
    expect(within(section).getByText("No GitHub issues linked yet.")).toBeInTheDocument();

    await user.click(within(section).getByRole("button", { name: "Create GitHub issue" }));
    expect(await screen.findByRole("heading", { name: "#51 Waitlist alerts" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open issue #510 on GitHub →" })).toHaveAttribute("href", linked510.url);
    expect(screen.getByText("Created GitHub issue #510.")).toBeInTheDocument();
  });

  it("creates a GitHub issue, links an existing issue with field errors, unlinks, and renders timeline events", async () => {
    const idea = item({
      number: 15, kind: "feature", title: "Waitlist alerts", whatItDoes: "Emails people.", whatHappened: "",
      githubIssues: [linked510],
    });
    let linkRefuse = false;
    server.use(
      http.get(`${API}/admin/tracker/items/15`, () => HttpResponse.json(idea)),
      http.get(`${API}/admin/tracker/items/15/timeline`, () => HttpResponse.json([
        { id: "e1", type: "github_issue_created", at: "2026-12-07T12:00:00Z", actorName: "ops@x.test", mine: false, changes: [{ field: "githubIssue", from: "", to: linked510.url }] },
        { id: "e2", type: "github_issue_linked", at: "2026-12-07T12:05:00Z", actorName: "ops@x.test", mine: false, changes: [{ field: "githubIssue", from: "", to: linked600.url }] },
        { id: "e3", type: "github_issue_unlinked", at: "2026-12-07T12:10:00Z", actorName: "ops@x.test", mine: false, changes: [{ field: "githubIssue", from: linked600.url, to: "" }] },
      ])),
      http.post(`${API}/admin/tracker/items/15/github-issues/create`, () =>
        HttpResponse.json({ ...idea, githubIssues: [linked510, linked600] }, { status: 201 })),
      http.post(`${API}/admin/tracker/items/15/github-issues`, async ({ request }) => {
        if (linkRefuse) {
          return HttpResponse.json({ message: "There is no GitHub issue #9999.", field: "githubIssueNumber" }, { status: 400 });
        }
        const body = (await request.json()) as { githubIssueNumber: number };
        expect(body.githubIssueNumber).toBe(600);
        return HttpResponse.json({ ...idea, githubIssues: [linked510, linked600] });
      }),
      http.delete(`${API}/admin/tracker/items/15/github-issues/600`, () =>
        HttpResponse.json({ ...idea, githubIssues: [linked510] })),
    );

    const { user } = renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/15", path: "/console/tracker/:number", apex: true });
    const section = await screen.findByRole("region", { name: "GitHub issues" });
    expect(within(section).getByRole("link", { name: "GitHub #510" })).toHaveAttribute("href", linked510.url);
    expect(within(section).getByRole("link", { name: "Tracker #51" })).toHaveAttribute("href", "/console/tracker/51");
    expect(within(section).getByRole("link", { name: /PR #700/ })).toHaveAttribute("href", linked510.pullRequests[0].url);

    // Stay on the item when creation returns an issue without a mirror tracker number yet.
    await user.click(within(section).getByRole("button", { name: "Create GitHub issue" }));
    expect(await within(section).findByRole("link", { name: "GitHub #600" })).toBeInTheDocument();
    expect(screen.getByText("Created GitHub issue #600.")).toBeInTheDocument();

    await user.click(within(section).getByRole("button", { name: "Remove GitHub issue #600" }));
    await waitFor(() => expect(within(section).queryByRole("link", { name: "GitHub #600" })).toBeNull());

    // Invalid input client validation, then server field error, then valid link, then unlink.
    const linkForm = within(section).getByRole("form", { name: "Link a GitHub issue" });
    await user.click(within(linkForm).getByRole("button", { name: "Link issue" }));
    expect(within(linkForm).getByText("Enter a GitHub issue number.")).toBeInTheDocument();

    linkRefuse = true;
    await user.type(within(linkForm).getByLabelText(/Existing GitHub issue number/), "9999");
    await user.click(within(linkForm).getByRole("button", { name: "Link issue" }));
    expect(await within(linkForm).findByText("There is no GitHub issue #9999.")).toBeInTheDocument();

    linkRefuse = false;
    await user.clear(within(linkForm).getByLabelText(/Existing GitHub issue number/));
    await user.type(within(linkForm).getByLabelText(/Existing GitHub issue number/), "#600");
    await user.click(within(linkForm).getByRole("button", { name: "Link issue" }));
    expect(await within(section).findByRole("link", { name: "GitHub #600" })).toBeInTheDocument();
    expect(within(section).getByText("Not in mirror yet")).toBeInTheDocument();

    await user.click(within(section).getByRole("button", { name: "Remove GitHub issue #600" }));
    await waitFor(() => expect(within(section).queryByRole("link", { name: "GitHub #600" })).toBeNull());

    const timeline = await screen.findByRole("list", { name: "Timeline" });
    expect(within(timeline).getByText(/created GitHub issue/)).toBeInTheDocument();
    expect(within(timeline).getByText(/^linked GitHub issue/)).toBeInTheDocument();
    expect(within(timeline).getByText(/^unlinked GitHub issue/)).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});

describe("full-width responsive tracker layouts (#386)", () => {
  it("renders the tracker list and board full width with responsive board columns", async () => {
    server.use(http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([item()])));
    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const list = await screen.findByRole("list", { name: "Tracker items" });
    const shell = list.closest("main")!.firstElementChild as HTMLElement;
    expect(shell).toHaveClass("max-w-none");
    expect(shell).not.toHaveClass("max-w-6xl");

    await user.click(screen.getByRole("button", { name: "Board" }));
    const board = await screen.findByLabelText("Tracker board");
    expect(board.closest("main")!.firstElementChild).toHaveClass("max-w-none");
    expect(board).toHaveClass("auto-cols-[minmax(15rem,1fr)]", "overflow-x-auto");
    expect(board).not.toHaveClass("xl:grid-cols-7");
  });

  it("renders a local tracker item full width in a responsive multi-column layout", async () => {
    server.use(http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item())));
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
    const layout = await screen.findByTestId("tracker-item-layout");
    const shell = layout.closest("main")!.firstElementChild as HTMLElement;
    expect(shell).toHaveClass("max-w-none");
    expect(shell).not.toHaveClass("max-w-3xl");
    expect(layout).toHaveClass("lg:grid-cols-12");
    expect(within(layout).getByRole("form", { name: "Edit the item" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "GitHub issues" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "Files of the item" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "Links" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "Comments and history" })).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("renders a GitHub mirror tracker item full width in two columns", async () => {
    const ghItem = item({
      number: 77,
      source: "github",
      githubIssueNumber: 386,
      githubState: "open",
      githubUrl: "https://github.com/arelplane/harbormaster/issues/386",
    });
    server.use(
      http.get(`${API}/admin/tracker/items/77`, () => HttpResponse.json(ghItem)),
      http.get(`${API}/admin/tracker/items/77/timeline`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/77", path: "/console/tracker/:number", apex: true });
    const layout = await screen.findByTestId("tracker-item-layout");
    expect(layout.closest("main")!.firstElementChild).toHaveClass("max-w-none");
    expect(layout).toHaveClass("lg:grid-cols-12");
    expect(within(layout).getByRole("region", { name: "Description" })).toBeInTheDocument();
    expect(screen.queryByText("The full text and discussion of this issue stay on GitHub.")).not.toBeInTheDocument();
    expect(within(layout).getByRole("form", { name: "Change GitHub project status" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "Pull requests" })).toBeInTheDocument();
    expect(within(layout).getByRole("region", { name: "Comments and history" })).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("renders the not-found tracker item state full width", async () => {
    server.use(http.get(`${API}/admin/tracker/items/999`, () => HttpResponse.json({ message: "Not found" }, { status: 404 })));
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/999", path: "/console/tracker/:number", apex: true });
    const msg = await screen.findByText("There is no tracker item 999.");
    expect(msg.closest("main")!.firstElementChild).toHaveClass("max-w-none");
  });

  it("renders the new item and API keys pages full width", async () => {
    server.use(http.get(`${API}/admin/tracker/api-keys`, () => HttpResponse.json([])));
    const { unmount } = renderWithProviders(<TrackerNew />, { route: "/console/tracker/new", path: "/console/tracker/new", apex: true });
    const form = await screen.findByRole("form", { name: "New tracker item" });
    const newShell = form.closest("main")!.firstElementChild as HTMLElement;
    expect(newShell).toHaveClass("max-w-none");
    expect(newShell).not.toHaveClass("max-w-3xl");
    unmount();

    renderWithProviders(<TrackerApiKeys />, { route: "/console/tracker/api-keys", path: "/console/tracker/api-keys", apex: true });
    const keyForm = await screen.findByRole("form", { name: "New API key" });
    const keysShell = keyForm.closest("main")!.firstElementChild as HTMLElement;
    expect(keysShell).toHaveClass("max-w-none");
    expect(keysShell).not.toHaveClass("max-w-3xl");
  });
});

describe("GitHub issue description and context (#441)", () => {
  const ghDetail = (over: Partial<TrackerItem> = {}): TrackerItem => item({
    id: "gh-441",
    number: 88,
    kind: "feature",
    title: "Show GitHub description",
    status: "ready",
    source: "github",
    githubIssueNumber: 441,
    githubState: "open",
    githubUrl: "https://github.com/arelplane/harbormaster/issues/441",
    assignees: ["petergene"],
    reporterName: "petergene",
    ...over,
  });

  it("renders formatted Markdown safely and hides the old placeholder", async () => {
    const md = [
      "## What it does",
      "",
      "Shows **bold**, *italic*, ~~old~~, `inlineCode`, and [docs](https://pierkeeper.com/docs).",
      "Visit (http://example.com/a(b)). Also see https://staging.pierkeeper.com/console/tracker.",
      "",
      "### Subheading",
      "",
      "#### Minor heading",
      "",
      "> > > > Deep quote",
      "",
      "- Bullet one",
      "- Bullet two",
      "",
      "3. Third step",
      "4. Fourth step",
      "",
      "- [x] Sync description",
      "- [ ] Verify on staging",
      "- Plain note inside task list",
      "",
      "```ts",
      "const safe = '<script>nope</script>';",
      "```",
      "",
      "~~~",
      "tilde fence",
      "~~~",
      "",
      "---",
      "",
      "Trailing *unclosed and [not a link](https://missing-close",
    ].join("\n");

    server.use(
      http.get(`${API}/admin/tracker/items/88`, () => HttpResponse.json(ghDetail({ githubBody: md }))),
      http.get(`${API}/admin/tracker/items/88/timeline`, () => HttpResponse.json([])),
    );

    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/88", path: "/console/tracker/:number", apex: true });

    const desc = await screen.findByRole("region", { name: "Description" });
    expect(screen.queryByText("The full text and discussion of this issue stay on GitHub.")).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Related tracker items" })).not.toBeInTheDocument();
    expect(within(desc).getByRole("link", { name: "Open issue #441 on GitHub →" })).toHaveAttribute(
      "href",
      "https://github.com/arelplane/harbormaster/issues/441",
    );
    expect(within(desc).getByRole("heading", { level: 3, name: "What it does" })).toBeInTheDocument();
    expect(within(desc).getByRole("heading", { level: 4, name: "Subheading" })).toBeInTheDocument();
    expect(within(desc).getByRole("heading", { level: 5, name: "Minor heading" })).toBeInTheDocument();
    expect(within(desc).getByText("bold").tagName).toBe("STRONG");
    expect(within(desc).getByText("italic").tagName).toBe("EM");
    expect(within(desc).getByText("old").tagName).toBe("DEL");
    expect(within(desc).getByText("inlineCode").tagName).toBe("CODE");
    expect(within(desc).getByRole("link", { name: "docs" })).toHaveAttribute("href", "https://pierkeeper.com/docs");
    expect(within(desc).getByRole("link", { name: "http://example.com/a(b)" })).toHaveAttribute("href", "http://example.com/a(b)");
    expect(within(desc).getByRole("link", { name: "https://staging.pierkeeper.com/console/tracker" })).toHaveAttribute(
      "href",
      "https://staging.pierkeeper.com/console/tracker",
    );
    expect(within(desc).getByText("Deep quote")).toBeInTheDocument();
    expect(within(desc).getByText("Bullet one").closest("ul")).toBeInTheDocument();
    expect(within(desc).getByText("Third step").closest("ol")).toHaveAttribute("start", "3");

    const doneBox = within(desc).getByRole("checkbox", { name: "Completed task" });
    const todoBox = within(desc).getByRole("checkbox", { name: "Incomplete task" });
    expect(doneBox).toBeChecked();
    expect(doneBox).toBeDisabled();
    expect(todoBox).not.toBeChecked();
    expect(todoBox).toBeDisabled();
    expect(within(desc).getByText("Plain note inside task list")).toBeInTheDocument();
    expect(within(desc).getByText("const safe = '<script>nope</script>';")).toBeInTheDocument();
    expect(within(desc).getByText("tilde fence")).toBeInTheDocument();
    expect(within(desc).getByRole("separator")).toBeInTheDocument();
    expect(within(desc).getByText(/Trailing \*unclosed/)).toBeInTheDocument();
    expect(desc.querySelector("script")).toBeNull();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("shows the empty-description message when the GitHub body is empty or whitespace", async () => {
    server.use(
      http.get(`${API}/admin/tracker/items/88`, () => HttpResponse.json(ghDetail({ githubBody: "  \n\t " }))),
      http.get(`${API}/admin/tracker/items/88/timeline`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/88", path: "/console/tracker/:number", apex: true });
    const desc = await screen.findByRole("region", { name: "Description" });
    expect(within(desc).getByText("This issue has no description on GitHub.")).toBeInTheDocument();
  });

  it("renders raw HTML and non-http links as plain text", async () => {
    const unsafe = [
      `<script>alert("xss")</script> <img src=x onerror=alert(1)> <a href="https://evil.test">raw</a>`,
      "",
      `[Click me](javascript:alert(1)) and [data](data:text/html,hi) and [local](/admin/delete) and [bad](http://[invalid).`,
    ].join("\n");

    server.use(
      http.get(`${API}/admin/tracker/items/88`, () => HttpResponse.json(ghDetail({ githubBody: unsafe }))),
      http.get(`${API}/admin/tracker/items/88/timeline`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/88", path: "/console/tracker/:number", apex: true });
    const desc = await screen.findByRole("region", { name: "Description" });

    expect(desc.querySelector("script")).toBeNull();
    expect(desc.querySelector("img")).toBeNull();
    expect(within(desc).getByText(/<script>alert\("xss"\)<\/script>/)).toBeInTheDocument();
    expect(within(desc).getByText(/<img src=x onerror=alert\(1\)>/)).toBeInTheDocument();
    expect(within(desc).getByText(/Click me/)).toBeInTheDocument();
    expect(within(desc).queryByRole("link", { name: "Click me" })).not.toBeInTheDocument();
    expect(within(desc).queryByRole("link", { name: "data" })).not.toBeInTheDocument();
    expect(within(desc).queryByRole("link", { name: "local" })).not.toBeInTheDocument();
    expect(within(desc).queryByRole("link", { name: "bad" })).not.toBeInTheDocument();
    expect(within(desc).queryByRole("link", { name: "raw" })).not.toBeInTheDocument();
  });

  it("shows related local tracker items with links, badges, and reporter names", async () => {
    const ghWithSources = ghDetail({
      githubBody: "Context test.",
      sourceItems: [
        {
          number: 23,
          kind: "feature",
          title: "Tracker item #361 feedback",
          status: "backlog",
          source: "feedback",
          reporterName: "pete@pierkeeper.com",
          createdAt: "2026-12-04T10:00:00Z",
        },
        {
          number: 31,
          kind: "bug",
          title: "Console note about markdown",
          status: "in_progress",
          source: "console",
          reporterName: "ops@x.test",
          createdAt: "2026-12-05T10:00:00Z",
        },
      ],
    });
    server.use(
      http.get(`${API}/admin/tracker/items/88`, () => HttpResponse.json(ghWithSources)),
      http.get(`${API}/admin/tracker/items/88/timeline`, () => HttpResponse.json([])),
    );
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/88", path: "/console/tracker/:number", apex: true });

    const related = await screen.findByRole("region", { name: "Related tracker items" });
    expect(within(related).getByRole("link", { name: "#23 Tracker item #361 feedback" })).toHaveAttribute("href", "/console/tracker/23");
    expect(within(related).getByRole("link", { name: "#31 Console note about markdown" })).toHaveAttribute("href", "/console/tracker/31");
    expect(within(related).getByText("Feedback")).toBeInTheDocument();
    expect(within(related).getByText("Filed by pete@pierkeeper.com")).toBeInTheDocument();
    expect(within(related).getByText("Filed by ops@x.test")).toBeInTheDocument();
  });
});

describe("the sender of feedback", () => {
  const open = (over: Partial<TrackerItem>) => {
    server.use(http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item({ source: "feedback", ...over }))));
    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true });
  };

  it("shows the name, the email, the role and the municipality", async () => {
    open({
      sender: { name: "Jane Doe", email: "jane@x.test", role: "customer" },
      municipality: { id: PTOWN, slug: "ptown", name: "Provincetown" },
    });
    const card = await screen.findByRole("region", { name: "Sent by" });
    expect(within(card).getByText("Jane Doe")).toBeInTheDocument();
    expect(within(card).getByRole("link", { name: "jane@x.test" })).toHaveAttribute("href", "mailto:jane@x.test");
    expect(within(card).getByText("Customer")).toBeInTheDocument();
    expect(within(card).getByText("Provincetown")).toBeInTheDocument();
    expect(within(card).getByText(/never copies it to GitHub/)).toBeInTheDocument();
  });

  it("says when the account has no name or email", async () => {
    open({ sender: { name: "", email: "", role: "admin" } });
    const card = await screen.findByRole("region", { name: "Sent by" });
    expect(within(card).getByText("No name on the account")).toBeInTheDocument();
    expect(within(card).getByText("No email on the account")).toBeInTheDocument();
    expect(within(card).getByText("Town admin")).toBeInTheDocument();
  });

  it("shows no card for an item that a super user wrote", async () => {
    open({ source: "console" });
    await screen.findByRole("region", { name: "GitHub issues" });
    expect(screen.queryByRole("region", { name: "Sent by" })).toBeNull();
  });
});

describe("the empty parts of feedback", () => {
  const open = (over: Partial<TrackerItem>) => {
    server.use(http.get(`${API}/admin/tracker/items/12`, () => HttpResponse.json(item({
      kind: "bug", whatItDoes: "", howItDoesIt: "", whatHappened: "The map is blank.", whatShouldHaveHappened: "", stepsToRecreate: "", ...over,
    }))));
    return renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/12", path: "/console/tracker/:number", apex: true }).user;
  };

  it("wait behind Add details", async () => {
    const user = open({ source: "feedback" });
    expect(await screen.findByLabelText("What happened")).toHaveValue("The map is blank.");
    expect(screen.queryByLabelText(/What should have happened/)).toBeNull();
    expect(screen.queryByLabelText(/Steps to recreate/)).toBeNull();

    await user.click(screen.getByRole("button", { name: "Add details" }));
    expect(screen.getByLabelText(/What should have happened/)).toBeInTheDocument();
    expect(screen.getByLabelText(/Steps to recreate/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add details" })).toBeNull();
  });

  it("show when they have text, and stay while the user empties them", async () => {
    const user = open({ source: "feedback", stepsToRecreate: "Open the map." });
    const steps = await screen.findByLabelText(/Steps to recreate/);
    expect(screen.queryByLabelText(/What should have happened/)).toBeNull();
    await user.clear(steps);
    expect(screen.getByLabelText(/Steps to recreate/)).toHaveValue("");
  });

  it("always show for an item that a super user wrote", async () => {
    open({ source: "console" });
    expect(await screen.findByLabelText(/What should have happened/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add details" })).toBeNull();
  });
});

describe("compact launch summary strip (#491)", () => {
  const chartsFixture = (over: {
    done?: number;
    scope?: number;
    inReview?: number;
    remainingToBuild?: number;
    reviewCount?: number;
    reviewOldest?: number;
    progressCount?: number;
    progressOldest?: number;
  } = {}) => ({
    asOfDate: "2026-12-08",
    generatedAt: "2026-12-08T12:00:00Z",
    range: "30d",
    scope: "P1",
    keepEffectivePriority: true,
    burnup: {
      series: [{ date: "2026-12-08", scope: over.scope ?? 42, reviewPlus: (over.done ?? 30) + (over.inReview ?? 5), done: over.done ?? 30 }],
      summary: {
        scope: over.scope ?? 42,
        reviewPlus: (over.done ?? 30) + (over.inReview ?? 5),
        done: over.done ?? 30,
        inReview: over.inReview ?? 5,
        remainingToBuild: over.remainingToBuild ?? 7,
        remainingToMerge: (over.scope ?? 42) - (over.done ?? 30),
        doneLast28Days: 15,
        weeklyPace: 3.75,
        forecastDate: "2026-12-30",
      },
    },
    columnAging: {
      columns: [
        { column: "backlog", count: 12, medianDays: 12, oldestDays: 108, oldestItems: [] },
        { column: "ready", count: 6, medianDays: 2, oldestDays: 4, oldestItems: [] },
        {
          column: "in_review",
          count: over.reviewCount ?? 5,
          medianDays: 3,
          oldestDays: over.reviewOldest ?? 7,
          oldestItems: [
            { number: 225, title: "Stale review bug", status: "in_review", effectivePriority: "P1", ageDays: over.reviewOldest ?? 7, enteredAt: "2026-12-01T10:00:00Z" },
          ],
        },
        {
          column: "in_progress",
          count: over.progressCount ?? 5,
          medianDays: 3,
          oldestDays: over.progressOldest ?? 6,
          oldestItems: [
            { number: 220, title: "Stale active bug", status: "in_progress", effectivePriority: "P1", ageDays: over.progressOldest ?? 6, enteredAt: "2026-12-02T10:00:00Z" },
          ],
        },
        { column: "done", count: 14, medianDays: 2, oldestDays: 12, oldestItems: [] },
      ],
      done14d: { column: "done", count: 14, medianDays: 2, oldestDays: 12, oldestItems: [] },
    },
    cumulativeFlow: [],
  });

  it("keeps List | Board without a Charts tab, shows P1 progress and stale magenta rings, and filters on click", async () => {
    window.localStorage.clear();
    const itemQueries: string[] = [];
    const chartQueries: string[] = [];
    const stgItem = item({ id: "s1", number: 225, title: "Stale review bug", status: "in_review", priority: "P1" });
    const proItem = item({ id: "p1", number: 220, title: "Stale active bug", status: "in_progress", priority: "P1" });

    server.use(
      http.get(`${API}/admin/tracker/items`, ({ request }) => {
        const q = new URL(request.url).searchParams;
        itemQueries.push(q.toString());
        if (q.get("status") === "in_review") return HttpResponse.json([stgItem]);
        return HttpResponse.json([stgItem, proItem]);
      }),
      http.get(`${API}/admin/tracker/charts`, ({ request }) => {
        chartQueries.push(new URL(request.url).searchParams.toString());
        return HttpResponse.json(chartsFixture());
      }),
    );

    const { user } = renderWithProviders(<TrackerList />, {
      route: "/console/tracker?area=maps",
      apex: true,
      routes: [
        { path: "/console/tracker", element: <TrackerList /> },
        { path: "/console/tracker/progress", element: <h1>Progress destination</h1> },
      ],
    });

    const viewGroup = await screen.findByRole("group", { name: "View" });
    expect(within(viewGroup).getByRole("button", { name: "List" })).toBeInTheDocument();
    expect(within(viewGroup).getByRole("button", { name: "Board" })).toBeInTheDocument();
    expect(within(viewGroup).queryByRole("button", { name: "Charts" })).toBeNull();

    const strip = await screen.findByRole("region", { name: "Launch and review summary" });
    expect(await within(strip).findByText(/30/)).toBeInTheDocument();
    expect(within(strip).getByText(/\/ 42 done · 5 in review · 7 left/)).toBeInTheDocument();

    const p1Link = within(strip).getByRole("link", { name: /P1 launch/ });
    expect(p1Link).toHaveAttribute("href", "/console/tracker/progress?area=maps&scope=P1");

    const openProgress = within(strip).getByRole("link", { name: "Open progress →" });
    expect(openProgress).toHaveAttribute("href", "/console/tracker/progress?area=maps");

    const stgBtn = within(strip).getByRole("button", { name: /In review · 5 \(oldest 7d\)/ });
    const proBtn = within(strip).getByRole("button", { name: /In progress · 5 \(oldest 6d\)/ });
    expect(stgBtn).toHaveClass("border-[#C8197C]", "text-[#C8197C]");
    expect(proBtn).toHaveClass("border-[#C8197C]", "text-[#C8197C]");
    expect(stgBtn.querySelector("circle")).toHaveAttribute("stroke", "#C8197C");
    expect(proBtn.querySelector("circle")).toHaveAttribute("stroke", "#C8197C");

    // Clicking a column pill filters Items to that column without altering the P1 launch strip query.
    await user.click(stgBtn);
    await waitFor(() => expect(itemQueries.at(-1)).toContain("status=in_review"));
    expect(stgBtn).toHaveAttribute("aria-pressed", "true");
    expect(chartQueries[0]).not.toContain("status=");

    // Board view highlights stale columns and cards in Chart magenta.
    await user.click(screen.getByRole("button", { name: "Board" }));
    const board = await screen.findByLabelText("Tracker board");
    const stgCol = within(board).getByRole("region", { name: "In review" });
    expect(stgCol).toHaveClass("border-[#C8197C]");
    const stgCard = within(stgCol).getByRole("article", { name: "Item #225" });
    expect(stgCard).toHaveClass("border-[#C8197C]");
    expect(within(stgCard).getByText("7d")).toHaveClass("text-[#C8197C]");

    // Clicking Open progress navigates to /console/tracker/progress.
    await user.click(within(strip).getByRole("link", { name: "Open progress →" }));
    expect(await screen.findByRole("heading", { name: "Progress destination" })).toBeInTheDocument();
  });

  it("uses localStorage alert limits on the summary strip, handles chart load errors with Retry, and refreshes after moving a card", async () => {
    window.localStorage.setItem("pk.tracker.reviewAlertDays", "10");
    window.localStorage.setItem("pk.tracker.progressAlertDays", "10");
    let failCharts = true;
    let moved = false;
    const stgItem = item({ id: "s1", number: 225, title: "Stale review bug", status: "in_review", priority: "P1", source: "github", githubIssueNumber: 375, githubState: "open" });

    server.use(
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json([stgItem])),
      http.get(`${API}/admin/tracker/charts`, () => {
        if (failCharts) return HttpResponse.json({ message: "Charts unavailable." }, { status: 500 });
        return HttpResponse.json(chartsFixture({
          reviewCount: moved ? 0 : 1,
          reviewOldest: moved ? 0 : 7,
          progressCount: moved ? 1 : 0,
          progressOldest: 0,
        }));
      }),
      http.put(`${API}/admin/tracker/items/225/column`, () => {
        moved = true;
        return HttpResponse.json({ ...stgItem, status: "in_progress" });
      }),
    );

    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const strip = await screen.findByRole("region", { name: "Launch and review summary" });
    expect(await within(strip).findByText("Charts unavailable.")).toBeInTheDocument();

    failCharts = false;
    await user.click(within(strip).getByRole("button", { name: "Retry" }));
    const stgBtn = await within(strip).findByRole("button", { name: /In review · 1 \(oldest 7d\)/ });
    // Because localStorage limit is 10d, 7d is NOT stale (no magenta ring).
    expect(stgBtn).not.toHaveClass("border-[#C8197C]");
    expect(stgBtn.querySelector("circle")).toHaveAttribute("stroke", "#5F7075");

    // Moving the item updates the strip counts immediately.
    await user.selectOptions(screen.getByLabelText("Column for #225"), "in_progress");
    expect(await within(strip).findByRole("button", { name: "In review · 0" })).toBeInTheDocument();
    window.localStorage.clear();
  });
});

describe("Tideline look for tracker pages (#314)", () => {
  it("opts TrackerList into Tideline surface/typography, shape-plus-word glyphs, and magenta action cues", async () => {
    const items = [
      item({
        id: "t1", number: 12, kind: "bug", status: "in_review", priority: "P1",
        areas: ["maps"], verified: true, source: "github", githubIssueNumber: 353,
        githubState: "open", githubUrl: "https://github.com/arelplane/harbormaster/issues/353",
      }),
      item({
        id: "t2", number: 13, kind: "feature", status: "in_progress", priority: "P2",
        areas: ["permits"], partlyBuilt: true,
      }),
      item({
        id: "t3", number: 14, kind: "feature", status: "ready", priority: "P3",
        areas: ["billing"],
      }),
      item({
        id: "t4", number: 15, kind: "bug", status: "will_not_do", areas: [],
      }),
      item({
        id: "t5", number: 16, kind: "feature", status: "duplicate", duplicateOf: 12, areas: [],
      }),
      item({
        id: "t6", number: 17, kind: "feature", status: "in_progress", areas: [],
      }),
      item({
        id: "t7", number: 18, kind: "feature", status: "done", areas: [],
        source: "github", githubIssueNumber: 354, githubState: "closed",
        githubUrl: "https://github.com/arelplane/harbormaster/issues/354",
      }),
    ];
    server.use(http.get(`${API}/admin/tracker/items`, () => HttpResponse.json(items)));

    renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });

    const list = await screen.findByRole("list", { name: "Tracker items" });
    const surface = list.closest(".tideline-surface");
    expect(surface).not.toBeNull();
    expect(surface).toHaveClass("tideline-surface", "tideline-type");
    expect(document.title).toContain("Tracker");

    // Primary button uses Chart magenta; secondary buttons stay calm Paper/Line.
    expect(screen.getByRole("button", { name: "New item" })).toHaveClass("bg-tideline-magenta!");
    expect(screen.getByRole("button", { name: "API keys" })).not.toHaveClass("bg-tideline-magenta!");
    expect(screen.getByRole("button", { name: "Export" })).not.toHaveClass("bg-tideline-magenta!");
    expect(screen.getByRole("button", { name: "Import" })).not.toHaveClass("bg-tideline-magenta!");

    // Item numbers, GitHub links, and area names use Geist Mono.
    const row12 = (await within(list).findByText("#12")).closest("li")!;
    expect(within(row12).getByText("#12")).toHaveClass("tideline-mono", "tideline-tabular");
    expect(within(row12).getByRole("link", { name: "GitHub #353" })).toHaveClass("tideline-mono", "tideline-tabular");
    expect(within(row12).getByText("maps")).toHaveClass("tideline-mono");

    // Badges pair SVG shape glyphs with visible words, and magenta marks only action items.
    const p1Word = within(row12).getByText("P1");
    expect(p1Word.parentElement?.parentElement).toHaveClass("border-tideline-magenta", "text-tideline-magenta");
    expect(p1Word.parentElement?.querySelector("svg")).toHaveAttribute("data-state", "lapses_soon");

    const stgWord = within(row12).getByText("In review", { selector: "span" });
    expect(stgWord.parentElement?.querySelector("svg")).toHaveAttribute("data-state", "asked_for");
    expect(stgWord.closest(".border-tideline-magenta\\/55")).not.toBeNull();

    const row13 = within(list).getByText("#13").closest("li")!;
    const proWord = within(row13).getByText("In progress", { selector: "span" });
    expect(proWord.parentElement?.querySelector("svg")).toHaveAttribute("data-state", "in_grace");
    const p2Word = within(row13).getByText("P2", { selector: "span" });
    expect(p2Word.parentElement?.querySelector("svg")).toHaveAttribute("data-state", "in_grace");
    expect(p2Word.closest(".border-tideline-magenta")).toBeNull();
    const partlyWord = within(row13).getByText("partly built", { selector: "span" });
    expect(partlyWord.parentElement?.querySelector("svg")).toHaveAttribute("data-state", "in_grace");

    const row14 = within(list).getByText("#14").closest("li")!;
    expect(within(row14).getByText("Ready", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "target-dot");
    expect(within(row14).getByText("P3", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-state", "open");
    expect(within(row14).getByText("Feature", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "square-diamond");

    const row15 = within(list).getByText("#15").closest("li")!;
    expect(within(row15).getByText("Bug", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "triangle");
    expect(within(row15).getByText("Will not do", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "slashed-ring");

    const row16 = within(list).getByText("#16").closest("li")!;
    expect(within(row16).getByText("Duplicate", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "double-ring");

    const row17 = within(list).getByText("#17").closest("li")!;
    expect(within(row17).getByText("In progress", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-state", "in_grace");

    const row18 = within(list).getByText("#18").closest("li")!;
    expect(within(row18).getByText("Done", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-state", "held");
    expect(within(row18).getByText("Closed on GitHub", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-state", "held");

    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("applies Tideline surface, mono areas, and magenta primary CTA on TrackerNew", async () => {
    renderWithProviders(<TrackerNew />, { route: "/console/tracker/new", path: "/console/tracker/new", apex: true });

    const form = await screen.findByRole("form", { name: "New tracker item" });
    expect(form.closest(".tideline-surface")).toHaveClass("tideline-surface", "tideline-type");
    expect(form).toHaveClass("bg-tideline-paper", "border-tideline-line");
    expect(within(form).getByRole("button", { name: "File the item" })).toHaveClass("bg-tideline-magenta!");
    expect(within(form).getByRole("button", { name: "Cancel" })).not.toHaveClass("bg-tideline-magenta!");
    expect(within(form).getByText("maps")).toHaveClass("tideline-mono");
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("applies Tideline surface, mono links, and magenta action cues on TrackerItemPage", async () => {
    const gh = item({
      id: "gh-314",
      number: 77,
      source: "github",
      status: "in_review",
      priority: "P1",
      githubIssueNumber: 314,
      githubState: "open",
      githubUrl: "https://github.com/arelplane/harbormaster/issues/314",
      githubBody: "Use `Tideline` tokens.",
      pullRequests: [{
        number: 512,
        title: "Tideline tracker",
        state: "open",
        draft: false,
        headRef: "agy/314-tracker-tideline",
        baseRef: "staging",
        authorLogin: "petergene",
        url: "https://github.com/arelplane/harbormaster/pull/512",
        linkedIssueNumbers: [314],
        createdAt: "2026-12-09T00:00:00Z",
        updatedAt: "2026-12-09T01:00:00Z",
      }],
    });
    server.use(
      http.get(`${API}/admin/tracker/items/77`, () => HttpResponse.json(gh)),
      http.get(`${API}/admin/tracker/items/77/timeline`, () => HttpResponse.json([])),
    );

    renderWithProviders(<TrackerItemPage />, { route: "/console/tracker/77", path: "/console/tracker/:number", apex: true });

    const layout = await screen.findByTestId("tracker-item-layout");
    expect(layout.closest(".tideline-surface")).toHaveClass("tideline-surface", "tideline-type");
    expect(screen.getByRole("link", { name: "Open issue #314 on GitHub →" })).toHaveClass("tideline-mono");
    expect(screen.getByRole("button", { name: "Add the comment" })).toHaveClass("bg-tideline-magenta!");
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("applies Tideline surface, magenta Copy/Create cues, and mono token styling on TrackerApiKeys", async () => {
    server.use(
      http.get(`${API}/admin/tracker/api-keys`, () => HttpResponse.json([
        { id: "k1", name: "Builder", scope: "tracker", hint: "abcd", createdByName: "ops@x.test", createdAt: "2026-12-01T10:00:00Z" },
      ])),
      http.post(`${API}/admin/tracker/api-keys`, () =>
        HttpResponse.json({
          key: { id: "k2", name: "Verifier", scope: "research", hint: "efgh", createdByName: "ops@x.test", createdAt: "2026-12-09T00:00:00Z" },
          token: "pkt_tideline_secret_efgh",
        }, { status: 201 }),
      ),
    );

    const { user } = renderWithProviders(<TrackerApiKeys />, { route: "/console/tracker/api-keys", path: "/console/tracker/api-keys", apex: true });

    const form = await screen.findByRole("form", { name: "New API key" });
    expect(form.closest(".tideline-surface")).toHaveClass("tideline-surface", "tideline-type");
    expect(within(form).getByRole("button", { name: "Create key" })).toHaveClass("bg-tideline-magenta!");
    expect(await screen.findByText("ends in abcd")).toHaveClass("tideline-mono", "tideline-tabular");
    const trackerBadge = within(screen.getByRole("list", { name: "API keys" })).getByText("Tracker", { selector: "span" });
    expect(trackerBadge.parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "scope-tracker");

    await user.type(within(form).getByLabelText(/^Name of the key/), "Verifier");
    await user.selectOptions(within(form).getByLabelText("Scope"), "research");
    await user.click(within(form).getByRole("button", { name: "Create key" }));

    const fresh = await screen.findByRole("region", { name: "New key" });
    expect(fresh).toHaveClass("border-tideline-magenta", "bg-tideline-paper");
    expect(within(fresh).getByText("Copy key now")).toBeInTheDocument();
    expect(within(fresh).getByText("Research", { selector: "span" }).parentElement?.querySelector("svg")).toHaveAttribute("data-glyph-shape", "scope-research");
    expect(within(fresh).getByText("pkt_tideline_secret_efgh")).toHaveClass("tideline-mono");
    expect(within(fresh).getByRole("button", { name: "Copy" })).toHaveClass("bg-tideline-magenta!");
    expect(within(fresh).getByRole("button", { name: "Done" })).not.toHaveClass("bg-tideline-magenta!");
  });

  it("uses Tideline AuthShell and Tideline link classes on TrackerUnsubscribe", async () => {
    renderWithProviders(<TrackerUnsubscribe />, { route: "/unsubscribe?token=abc", path: "/unsubscribe", apex: true });

    const btn = await screen.findByRole("button", { name: "Unsubscribe" });
    expect(btn.closest("main")).toHaveClass("tideline-surface", "tideline-type");
    expect(btn).toHaveClass("bg-tideline-magenta!");
    expect(screen.getByRole("link", { name: "Open the tracker" })).toHaveClass("text-tideline-slate");
  });
});

describe("open-page GitHub refresh (#385)", () => {
  const basePR = {
    number: 410,
    title: "Mirror PR",
    state: "open" as const,
    draft: false,
    headRef: "fix-385",
    baseRef: "staging",
    authorLogin: "petergene",
    url: "https://github.com/arelplane/harbormaster/pull/410",
    linkedIssueNumbers: [385],
    createdAt: "2026-12-08T10:00:00Z",
    updatedAt: "2026-12-08T10:05:00Z",
  };
  const addedPR = {
    number: 412,
    title: "Follow-up PR",
    state: "open" as const,
    draft: false,
    headRef: "fix-386",
    baseRef: "master",
    authorLogin: "petergene",
    url: "https://github.com/arelplane/harbormaster/pull/412",
    linkedIssueNumbers: [386],
    createdAt: "2026-12-08T10:10:00Z",
    updatedAt: "2026-12-08T10:15:00Z",
  };
  const chartsSnapshot = (done: number) => ({
    asOfDate: "2026-12-08",
    generatedAt: "2026-12-08T12:00:00Z",
    range: "30d",
    scope: "P1",
    keepEffectivePriority: true,
    burnup: {
      series: [{ date: "2026-12-08", scope: 10, reviewPlus: 8, done }],
      summary: {
        scope: 10,
        reviewPlus: 8,
        done,
        inReview: 8 - done,
        remainingToBuild: 2,
        remainingToMerge: 10 - done,
        doneLast28Days: done,
        weeklyPace: 2,
        forecastDate: "2026-12-20",
      },
    },
    columnAging: {
      columns: [
        { column: "backlog", count: 1, medianDays: 1, oldestDays: 2, oldestItems: [] },
        { column: "ready", count: 1, medianDays: 1, oldestDays: 1, oldestItems: [] },
        { column: "in_review", count: 1, medianDays: 1, oldestDays: 1, oldestItems: [] },
        { column: "in_progress", count: 0, medianDays: 0, oldestDays: 0, oldestItems: [] },
        { column: "done", count: done, medianDays: 1, oldestDays: 2, oldestItems: [] },
      ],
      done14d: { column: "done", count: done, medianDays: 1, oldestDays: 2, oldestItems: [] },
    },
    cumulativeFlow: [],
  });

  const setVisibility = (state: DocumentVisibilityState) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, value: state });
  };

  afterEach(() => {
    vi.useRealTimers();
    setVisibility("visible");
  });

  it("polls every 30s while visible, updates without skeleton flashes, and shows a dismissible Tideline notice", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let currentItems = [
      item({
        id: "gh-385",
        number: 50,
        kind: "bug",
        title: "Old tracker title",
        status: "ready",
        priority: "P2",
        areas: ["platform"],
        source: "github",
        githubIssueNumber: 385,
        githubState: "open",
        githubUrl: "https://github.com/arelplane/harbormaster/issues/385",
      }),
    ];
    let currentPRs = [basePR];
    let currentDone = 4;
    let statusCalls = 0;

    server.use(
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json(currentItems)),
      http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json(currentPRs)),
      http.get(`${API}/admin/tracker/charts`, () => HttpResponse.json(chartsSnapshot(currentDone))),
      http.get(`${API}/admin/tracker/github/status`, () => {
        statusCalls += 1;
        return HttpResponse.json({
          configured: true,
          webhookConfigured: true,
          repo: "arelplane/harbormaster",
          lastSyncedAt: "2026-12-08T12:00:00Z",
          issuesSynced: currentItems.length,
          prsSynced: currentPRs.length,
        });
      }),
    );

    const { user } = renderWithProviders(<TrackerList />, { route: "/console/tracker", path: "/console/tracker", apex: true });
    const list = await screen.findByRole("list", { name: "Tracker items" });
    expect(await within(list).findByText("Old tracker title")).toBeInTheDocument();
    expect(await screen.findByText(/\/ 10 done/)).toHaveTextContent("4 / 10 done");
    expect(screen.queryByRole("status", { name: "Live tracker updates" })).not.toBeInTheDocument();

    // Update GitHub mirror data on the server, then advance 30s.
    currentItems = [
      {
        ...currentItems[0],
        title: "New tracker title",
        status: "in_review",
        updatedAt: "2026-12-08T12:01:00Z",
      },
    ];
    currentPRs = [basePR, addedPR];
    currentDone = 5;

    const statusCallsBeforePoll = statusCalls;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });

    await waitFor(() => expect(statusCalls).toBeGreaterThan(statusCallsBeforePoll));
    // Existing list DOM node stays mounted with no loading skeleton flash.
    expect(screen.getByRole("list", { name: "Tracker items" })).toBe(list);
    expect(screen.queryByText("Loading…")).not.toBeInTheDocument();
    expect(await within(list).findByText("New tracker title")).toBeInTheDocument();
    expect(within(list).getByRole("article", { name: "Pull request #412" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Launch and review summary" })).toHaveTextContent("5 / 10 done");

    const notice = screen.getByRole("status", { name: "Live tracker updates" });
    expect(notice).toHaveTextContent("Tracker updated");
    expect(notice).toHaveTextContent("1 item updated · 1 pull request added");
    expect(notice.closest(".tideline-type")).not.toBeNull();
    // Informational notice stays calm Paper/Slate, not Chart magenta.
    expect(notice.className).not.toMatch(/magenta|#C8197C/);

    const dismiss = within(notice).getByRole("button", { name: "Dismiss update notice" });
    expect(dismiss).toHaveClass("min-h-11", "min-w-11");
    await user.click(dismiss);
    expect(screen.queryByRole("status", { name: "Live tracker updates" })).not.toBeInTheDocument();

    // A subsequent 30s poll with no visible changes does not re-open the notice.
    const callsBeforeQuietPoll = statusCalls;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    await waitFor(() => expect(statusCalls).toBeGreaterThan(callsBeforeQuietPoll));
    expect(screen.queryByRole("status", { name: "Live tracker updates" })).not.toBeInTheDocument();
  });

  it("pauses while hidden, refreshes on visibilitychange and focus, and preserves URL filters, search input, and scroll", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let currentItems = [
      item({
        id: "gh-385",
        number: 50,
        kind: "bug",
        title: "Initial filtered bug",
        status: "ready",
        areas: ["maps"],
        source: "github",
        githubIssueNumber: 385,
        githubState: "open",
      }),
    ];
    let currentPRs = [basePR];
    let itemRequests = 0;

    server.use(
      http.get(`${API}/admin/tracker/items`, () => {
        itemRequests += 1;
        return HttpResponse.json(currentItems);
      }),
      http.get(`${API}/admin/tracker/github/pull-requests`, () => HttpResponse.json(currentPRs)),
      http.get(`${API}/admin/tracker/charts`, () => HttpResponse.json(chartsSnapshot(4))),
    );

    const scrollToSpy = vi.spyOn(window, "scrollTo").mockImplementation(() => {});
    const { user } = renderWithProviders(<TrackerList />, {
      route: "/console/tracker?area=maps&kind=bug&status=ready",
      path: "/console/tracker",
      apex: true,
    });
    const list = await screen.findByRole("list", { name: "Tracker items" });
    expect(await within(list).findByText("Initial filtered bug")).toBeInTheDocument();

    const searchBox = screen.getByLabelText("Search");
    await user.type(searchBox, "draft filter");
    expect(searchBox).toHaveValue("draft filter");

    // Hide the tab: 30s intervals must not fire while hidden.
    const countWhileVisible = itemRequests;
    setVisibility("hidden");
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(itemRequests).toBe(countWhileVisible);

    // PR-only change while kind=bug hides pull requests produces no false notice, while item updates do.
    currentPRs = [basePR, addedPR];
    currentItems = [{ ...currentItems[0], title: "Title after visibility restore", updatedAt: "2026-12-08T12:02:00Z" }];
    setVisibility("visible");
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });

    expect(await within(list).findByText("Title after visibility restore")).toBeInTheDocument();
    const visNotice = screen.getByRole("status", { name: "Live tracker updates" });
    expect(visNotice).toHaveTextContent("1 item updated");
    expect(visNotice).not.toHaveTextContent("pull request");

    // Filters, unsubmitted search input, and scroll position stay intact.
    expect(screen.getByLabelText("Area")).toHaveValue("maps");
    expect(screen.getByLabelText("Kind")).toHaveValue("bug");
    expect(screen.getByLabelText("Status")).toHaveValue("ready");
    expect(searchBox).toHaveValue("draft filter");
    expect(scrollToSpy).not.toHaveBeenCalled();

    // Window focus triggers an immediate refresh too.
    await user.click(within(visNotice).getByRole("button", { name: "Dismiss update notice" }));
    currentItems = [{ ...currentItems[0], title: "Title after window focus", updatedAt: "2026-12-08T12:03:00Z" }];
    act(() => {
      window.dispatchEvent(new Event("focus"));
    });
    expect(await within(list).findByText("Title after window focus")).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Live tracker updates" })).toHaveTextContent("1 item updated");
    scrollToSpy.mockRestore();
  });

  it("skips overwriting board state during an active drag and applies updates after drag ends", async () => {
    let currentItems = [
      item({
        id: "gh-50",
        number: 50,
        kind: "feature",
        title: "Board card before drag",
        status: "ready",
        source: "github",
        githubIssueNumber: 353,
        githubState: "open",
      }),
    ];
    server.use(
      http.get(`${API}/admin/tracker/items`, () => HttpResponse.json(currentItems)),
      http.get(`${API}/admin/tracker/charts`, () => HttpResponse.json(chartsSnapshot(4))),
    );

    renderWithProviders(<TrackerList />, {
      route: "/console/tracker?view=board",
      path: "/console/tracker",
      apex: true,
    });
    const board = await screen.findByLabelText("Tracker board");
    const ready = within(board).getByRole("region", { name: "Ready" });
    const card = await within(ready).findByRole("article", { name: "Item #50" });
    expect(within(card).getByText("Board card before drag")).toBeInTheDocument();

    // Begin dragging #50, then update server data and fire focus.
    const dataTransfer = { setData: vi.fn(), getData: () => "50", effectAllowed: "", dropEffect: "" };
    fireEvent.dragStart(card, { dataTransfer });

    currentItems = [
      {
        ...currentItems[0],
        title: "Board card updated on GitHub",
        status: "in_review",
        updatedAt: "2026-12-08T12:05:00Z",
      },
    ];
    act(() => {
      window.dispatchEvent(new Event("focus"));
    });

    // While drag is active, the card stays in Ready with its pre-drag state.
    expect(within(ready).getByRole("article", { name: "Item #50" })).toHaveTextContent("Board card before drag");
    expect(screen.queryByRole("status", { name: "Live tracker updates" })).not.toBeInTheDocument();

    // After drag ends, the next focus refresh applies the GitHub changes cleanly.
    fireEvent.dragEnd(card);
    act(() => {
      window.dispatchEvent(new Event("focus"));
    });
    const staging = within(board).getByRole("region", { name: "In review" });
    expect(await within(staging).findByText("Board card updated on GitHub")).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Live tracker updates" })).toHaveTextContent("1 item updated");
  });

  it("summarizes added, updated, and removed items and pull requests cleanly", () => {
    const a = item({ id: "a", number: 1, title: "One" });
    const b = item({ id: "b", number: 2, title: "Two" });
    expect(summarizeTrackerDiff([a], [a], [basePR], [basePR])).toBeNull();
    expect(
      summarizeTrackerDiff(
        [a],
        [{ ...a, title: "One edited" }, b],
        [basePR],
        [addedPR],
      ),
    ).toBe("1 item added · 1 item updated · 1 pull request added · 1 pull request removed");
  });
});
