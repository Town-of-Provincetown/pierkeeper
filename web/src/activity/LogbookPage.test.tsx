import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import LogbookPage from "./LogbookPage";
import { Logbook } from "./Logbook";
import { POLL_MS } from "./useActivityFeed";
import type { ActivityItem } from "./feedState";
import type { LogEntry } from "../incidents/types";

const MOORING = "00000000-0000-0000-0000-0000000000dd";
const PERMIT = "00000000-0000-0000-0000-0000000000ee";

const JANE = "00000000-0000-0000-0000-0000000000aa";
const PAT = "00000000-0000-0000-0000-0000000000bb";
const BOAT = "00000000-0000-0000-0000-0000000000cc";

function at(daysAgo: number, hour: number): string {
  const d = new Date();
  d.setDate(d.getDate() - daysAgo);
  d.setHours(hour, 15, 0, 0);
  return d.toISOString();
}

function row(id: number, over: Partial<ActivityItem> = {}): ActivityItem {
  const when = over.occurredAt ?? at(0, 1);
  return {
    id,
    occurredAt: when,
    recordedAt: when,
    kind: "application.submitted",
    category: "applications",
    prominence: "major",
    actorKind: "resident",
    actorUserId: JANE,
    actorName: "Jane Doe",
    subjectUserId: JANE,
    subjectName: "Jane Doe",
    vesselName: "",
    summary: "Jane Doe applied for a Kayak rack permit",
    link: "/console/permits/app-1",
    detail: {},
    ...over,
  };
}

const FIRST: ActivityItem[] = [
  row(3, { occurredAt: at(0, 2) }),
  row(2, {
    occurredAt: at(0, 1),
    kind: "person.signed_in",
    category: "people",
    prominence: "minor",
    actorUserId: PAT,
    actorName: "Pat Lee",
    subjectUserId: undefined,
    subjectName: "",
    summary: "Pat Lee signed in",
    link: "",
  }),
  row(1, {
    occurredAt: at(2, 9),
    kind: "payment.succeeded",
    category: "payments",
    vesselId: BOAT,
    vesselName: "Sea Breeze",
    summary: "Jane Doe paid $50.00 by card for Sea Breeze",
    link: "/console/invoices/inv-1",
  }),
];

function staffEntry(over: Partial<LogEntry> = {}): LogEntry {
  return {
    id: "00000000-0000-0000-0000-0000000000e1", entryType: "patrol", occurredAt: at(0, 2), recordedAt: at(0, 2), note: "Checked the float.",
    locationText: "Visitor float", authorName: "Officer Ray", subjects: [], attachments: [], incidents: [], createdAt: at(0, 2), updatedAt: at(0, 2), ...over,
  };
}

function entryRow(id: number, entry: LogEntry, over: Partial<ActivityItem> = {}): ActivityItem {
  return row(id, {
    occurredAt: entry.occurredAt, recordedAt: entry.recordedAt, kind: "log_entry.created", category: "harbor", actorKind: "staff",
    actorName: "Officer Ray", subjectUserId: undefined, subjectName: "", summary: "Officer Ray wrote an entry", link: "", entry, ...over,
  });
}

type Seen = URLSearchParams[];

// mockFeed answers the first page with FIRST (or opts.first) and a live poll (since=…) with `live()`.
function mockFeed(opts: { first?: ActivityItem[]; live?: () => ActivityItem[]; nextBefore?: number; older?: ActivityItem[] } = {}) {
  const pages: Seen = [];
  const polls: Seen = [];
  const counts: Seen = [];
  server.use(
    http.get("*/api/v1/admin/activity", ({ request }) => {
      const q = new URL(request.url).searchParams;
      const latestRecordedAt = new Date().toISOString();
      if (q.has("since")) {
        polls.push(q);
        return HttpResponse.json({ items: opts.live?.() ?? [], latestRecordedAt });
      }
      pages.push(q);
      if (q.has("before")) return HttpResponse.json({ items: opts.older ?? [], latestRecordedAt });
      return HttpResponse.json({ items: opts.first ?? FIRST, latestRecordedAt, nextBefore: opts.nextBefore });
    }),
    http.get("*/api/v1/admin/activity/counts", ({ request }) => {
      counts.push(new URL(request.url).searchParams);
      return HttpResponse.json({ counts: { applications: 4, payments: 2, people: 7 } });
    }),
    http.get("*/api/v1/admin/users", () =>
      HttpResponse.json([
        { id: JANE, email: "jane@example.com", displayName: "Jane Doe", role: "user", status: "active", createdAt: at(30, 9), emailVerified: true, vesselCount: 1 },
      ]),
    ),
    http.get("*/api/v1/admin/vessels", () =>
      HttpResponse.json([
        { id: BOAT, userId: JANE, ownerEmail: "jane@example.com", ownerName: "Jane Doe", vesselTypeId: "t", typeName: "Powerboat", name: "Sea Breeze", lengthFt: 24, commercial: false, fieldValues: {} },
      ]),
    ),
  );
  return { pages, polls, counts };
}

function page() {
  return renderWithProviders(<LogbookPage />, { route: "/console/activity", path: "/console/activity" });
}

afterEach(() => {
  vi.useRealTimers();
  Object.defineProperty(window, "scrollY", { value: 0, configurable: true, writable: true });
});

describe("Logbook", () => {
  it("shows the rows under day headings, with minor rows muted", async () => {
    const { pages } = mockFeed();
    page();
    expect(await screen.findByText(/applied for a Kayak rack permit/)).toBeInTheDocument();
    await waitFor(() => expect(document.title).toContain("Logbook"));
    expect(screen.getByRole("heading", { name: "Logbook", level: 1 })).toBeInTheDocument();
    expect(pages[0].has("person")).toBe(false);
    expect(pages[0].has("vessel")).toBe(false);

    const today = screen.getByRole("region", { name: "Today" });
    expect(within(today).getAllByRole("listitem")).toHaveLength(2);
    const older = screen.getAllByRole("region").find((r) => r.getAttribute("aria-label") !== "Today")!;
    expect(older.getAttribute("aria-label")).toMatch(/^\w{3}, \w{3} \d+/);

    const minor = screen.getByTestId("activity-2");
    expect(minor).toHaveAttribute("data-prominence", "minor");
    expect(minor.className).toContain("text-sm");
    expect(minor.className).toContain("text-slate-500");
    expect(screen.getByTestId("activity-3").className).toContain("text-sm");

    // Names link to the person; Open links to the record; the status says Live.
    expect(within(screen.getByTestId("activity-2")).getByRole("link", { name: "Pat Lee" })).toHaveAttribute("href", `/console/users/${PAT}`);
    expect(within(screen.getByTestId("activity-1")).getByRole("link", { name: /^Open/ })).toHaveAttribute("href", "/console/invoices/inv-1");
    expect(within(screen.getByTestId("activity-2")).queryByRole("link", { name: /^Open/ })).toBeNull();
    expect(screen.getByRole("status", { name: "Feed status" })).toHaveTextContent("Live");
    // The counts fill the chips.
    expect(await screen.findByRole("button", { name: "Vessels and people 7" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Everything 13" })).toHaveAttribute("aria-pressed", "true");
  });

  it("adds a polled row at the top with a highlight", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { polls } = mockFeed({ live: () => [row(4, { summary: "Jane Doe wrote a message", occurredAt: at(0, 23) }), FIRST[0]] });
    page();
    await screen.findByText(/applied for a Kayak rack permit/);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS);
    });
    await waitFor(() => expect(screen.getByTestId("activity-4")).toBeInTheDocument());
    expect(polls.length).toBeGreaterThan(0);
    // The window starts 5 minutes before the server clock.
    const since = new Date(polls[0].get("since")!).getTime();
    expect(Date.now() - since).toBeGreaterThanOrEqual(5 * 60 * 1000 - 1000);

    const today = screen.getByRole("region", { name: "Today" });
    const ids = within(today).getAllByRole("listitem").map((li) => li.getAttribute("data-testid"));
    expect(ids).toEqual(["activity-4", "activity-3", "activity-2"]); // no duplicate of row 3
    expect(screen.getByTestId("activity-4")).toHaveAttribute("data-highlight", "true");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(2100);
    });
    expect(screen.getByTestId("activity-4")).not.toHaveAttribute("data-highlight");
  });

  it.each(["the connection drops", "the browser comes online", "a request stalls"])("resumes live updates when %s", async (scenario) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { polls } = mockFeed({ live: () => [entryRow(4, staffEntry({ note: "Checked the east dock." }))] });
    page();
    await screen.findByText(/applied for a Kayak rack permit/);

    let interrupted!: Request;
    server.use(http.get("*/api/v1/admin/activity", async ({ request }) => {
      interrupted = request;
      if (scenario === "a request stalls") {
        await new Promise<void>((resolve) => request.signal.addEventListener("abort", () => resolve(), { once: true }));
      }
      return HttpResponse.error();
    }, { once: true }));

    await act(async () => { await vi.advanceTimersByTimeAsync(POLL_MS); });
    await waitFor(() => expect(interrupted).toBeDefined());
    const since = new URL(interrupted.url).searchParams.get("since");
    expect(since).toBeTruthy();

    const retryStart = Date.now();
    if (scenario === "the browser comes online") {
      fireEvent(window, new Event("online"));
    } else {
      const wait = scenario === "a request stalls" ? 30_000 : POLL_MS;
      await act(async () => { await vi.advanceTimersByTimeAsync(wait + 100); });
    }
    expect(await screen.findByText("Checked the east dock.")).toBeInTheDocument();
    if (scenario === "the browser comes online") expect(Date.now() - retryStart).toBeLessThan(POLL_MS);
    expect(polls[0].get("since")).toBe(since);
    if (scenario === "a request stalls") expect(interrupted.signal.aborted).toBe(true);
  });

  it("pages through nextSinceKey in one poll", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const keys: (string | null)[] = [];
    mockFeed();
    server.use(
      http.get("*/api/v1/admin/activity", ({ request }) => {
        const q = new URL(request.url).searchParams;
        const latestRecordedAt = new Date().toISOString();
        if (!q.has("since")) return HttpResponse.json({ items: FIRST, latestRecordedAt });
        keys.push(q.get("sinceKey"));
        if (!q.get("sinceKey")) return HttpResponse.json({ items: [row(5)], latestRecordedAt, nextSinceKey: "k1" });
        return HttpResponse.json({ items: [row(6)], latestRecordedAt });
      }),
    );
    page();
    await screen.findByText(/applied for a Kayak rack permit/);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS);
    });
    await waitFor(() => expect(screen.getByTestId("activity-6")).toBeInTheDocument());
    expect(screen.getByTestId("activity-5")).toBeInTheDocument();
    expect(keys.slice(0, 2)).toEqual([null, "k1"]);
  });

  it("pauses when scrolled down and shows the new rows on request", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    mockFeed({ live: () => [row(9, { summary: "Jane Doe paid $10.00", occurredAt: new Date().toISOString() })] });
    page();
    await screen.findByText(/applied for a Kayak rack permit/);

    Object.defineProperty(window, "scrollY", { value: 400, configurable: true, writable: true });
    fireEvent.scroll(window);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS);
    });
    const status = screen.getByRole("status", { name: "Feed status" });
    await waitFor(() => expect(status).toHaveTextContent("Paused — 1 new · Show"));
    expect(screen.queryByTestId("activity-9")).toBeNull();

    fireEvent.click(within(status).getByRole("button", { name: "Show" }));
    expect(screen.getByTestId("activity-9")).toBeInTheDocument();
    expect(status).toHaveTextContent("Live");
  });

  it("shows a person their own new entry at once, also when they scrolled down to log it", async () => {
    mockFeed({ live: () => [row(9, { summary: "The new entry", occurredAt: new Date().toISOString() })] });
    server.use(http.post("*/api/v1/admin/log-entries", () => HttpResponse.json(staffEntry(), { status: 201 })));
    const { user } = page();
    await screen.findByText(/applied for a Kayak rack permit/);
    await user.type(screen.getByLabelText("Note"), "Checked the float.");
    Object.defineProperty(window, "scrollY", { value: 400, configurable: true, writable: true });
    fireEvent.scroll(window);
    await user.click(screen.getByRole("button", { name: "Log it" }));
    expect(await screen.findByTestId("activity-9")).toBeInTheDocument();
  });

  it("shows a name in the note as a link, and corrects it with its link", async () => {
    let body: { note?: string; subjects?: unknown[] } = {};
    const entry = staffEntry({
      note: "Towed @Sea Breeze in.",
      subjects: [{ kind: "vessel", id: BOAT, name: "Sea Breeze", label: "Sea Breeze MS1234", roleLabel: "" }, { kind: "person", id: PAT, name: "Pat Lee", label: "Pat Lee", roleLabel: "" }],
    });
    mockFeed({ first: [row(4, { kind: "log_entry.created", category: "harbor", entry })] });
    server.use(http.post("*/api/v1/admin/log-entries/:id/correct", async ({ request }) => {
      body = (await request.json()) as typeof body;
      return HttpResponse.json(entry, { status: 201 });
    }));
    const { user } = page();
    const link = await screen.findByRole("link", { name: "@Sea Breeze" });
    expect(link).toHaveAttribute("href", expect.stringContaining(`/console/vessels/${BOAT}`));
    // The name in the note does not repeat below it. The other link does show there.
    expect(screen.getAllByRole("link", { name: /Sea Breeze/ })).toHaveLength(1);
    expect(screen.getByRole("link", { name: /Pat Lee/ })).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: /entry by/ }));
    await user.click(screen.getByRole("button", { name: "Correct" }));
    await user.clear(screen.getByLabelText("Corrected note"));
    await user.type(screen.getByLabelText("Corrected note"), "Towed nobody.");
    await user.click(screen.getByRole("button", { name: "Save correction" }));
    await waitFor(() => expect(body.note).toBe("Towed nobody."));
    expect(body.subjects).toEqual([{ kind: "person", id: PAT }]);
  });

  it("sends the filters, keeps the text of a search and clears a vessel", async () => {
    const { pages, counts } = mockFeed();
    const { user } = page();
    await screen.findByText(/applied for a Kayak rack permit/);

    await user.click(screen.getByRole("button", { name: /^Money/ }));
    await waitFor(() => expect(pages.at(-1)!.get("categories")).toBe("payments,sales"));
    expect(screen.getByRole("button", { name: /^Money/ })).toHaveAttribute("aria-pressed", "true");
    // The counts are for every category, so the choices keep their numbers.
    expect(counts.at(-1)!.has("categories")).toBe(false);

    await user.type(screen.getByRole("searchbox", { name: "Search the Logbook" }), "breeze");
    await waitFor(() => expect(pages.at(-1)!.get("q")).toBe("breeze"));
    expect(pages.at(-1)!.get("categories")).toBe("payments,sales");

    await user.click(within(await screen.findByTestId("activity-1")).getByRole("button", { name: "Sea Breeze" }));
    await waitFor(() => expect(pages.at(-1)!.get("vessel")).toBe(BOAT));
    await user.click(screen.getByRole("button", { name: "Remove the filter: Sea Breeze" }));
    await waitFor(() => expect(pages.at(-1)!.has("vessel")).toBe(false));
  });

  it("exports the rows that the filters match", async () => {
    mockFeed();
    const bodies: Record<string, unknown>[] = [];
    server.use(
      http.post("*/api/v1/admin/activity/export", async ({ request }) => {
        bodies.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.text("When\r\n");
      }),
    );
    const { user } = renderWithProviders(<LogbookPage />, {
      route: `/console/activity?q=float&cat=harbor&person=${JANE}&minor=0&order=oldest`,
      path: "/console/activity",
    });
    await user.click(await screen.findByRole("button", { name: "Export" }));
    const dialog = screen.getByRole("dialog", { name: "Export the Logbook" });
    await user.click(within(dialog).getByRole("checkbox", { name: "Customer" }));
    await user.click(within(dialog).getByRole("button", { name: "Export" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toMatchObject({
      columns: ["when", "category", "by", "activity", "note", "place", "vessel"],
      filters: { q: "float", sortDir: "asc", criteria: { categories: "harbor", person: JANE, minor: "false" } },
    });
  });

  it("reads the filters of an old address and names each one", async () => {
    const { pages } = mockFeed();
    renderWithProviders(<LogbookPage />, { route: `/console/activity?cat=payments&person=${JANE}&minor=0&order=oldest`, path: "/console/activity" });
    await screen.findByText(/applied for a Kayak rack permit/);
    expect(pages[0].get("categories")).toBe("payments");
    expect(pages[0].get("minor")).toBe("false");
    const other = within(screen.getByRole("list", { name: "Other filters" }));
    expect(other.getAllByRole("button").map((b) => b.textContent)).toEqual(["Payments ×", "Jane Doe ×", "Routine events hidden ×", "Oldest first ×"]);
    expect(screen.getByRole("status", { name: "Feed status" })).toHaveTextContent("Paused — showing the oldest first");
  });

  it("shows a staff entry in full and replaces it in place when it changes", async () => {
    const long = `Checked the lines on the visitor float after the wind moved to the northeast. ${"All held. ".repeat(6)}Lastword.`;
    const entry = staffEntry({ note: long });
    let live: ActivityItem[] = [];
    mockFeed({ first: [entryRow(5, entry), ...FIRST], live: () => live });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    page();
    expect(await screen.findByText(long)).toBeInTheDocument();

    live = [entryRow(5, { ...entry, id: "00000000-0000-0000-0000-0000000000e2", note: "One line had chafe.", correctsEntryId: entry.id }, { recordedAt: at(0, 3) })];
    await act(async () => { await vi.advanceTimersByTimeAsync(POLL_MS + 10); });
    expect(await screen.findByText("One line had chafe.")).toBeInTheDocument();
    expect(screen.queryByText(long)).not.toBeInTheDocument();
    expect(screen.getAllByTestId("activity-5")).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Corrected" })).toBeInTheDocument();
  });

  it("keeps ticks through a filter and offers the actions that fit their number", async () => {
    const rows = [entryRow(6, staffEntry({ note: "First." })), entryRow(5, staffEntry({ id: "00000000-0000-0000-0000-0000000000e5", note: "Second." }))];
    mockFeed({ first: rows });
    server.use(http.get("http://localhost/provincetown/api/v1/admin/activity", ({ request }) =>
      HttpResponse.json({ items: new URL(request.url).searchParams.has("categories") ? [] : rows, latestRecordedAt: new Date().toISOString() })));
    const { user } = page();
    await user.click(within(await screen.findByTestId("activity-6")).getByRole("checkbox"));
    const bar = () => within(screen.getByRole("toolbar", { name: "Actions for the ticked entries" }));
    expect(bar().getByRole("button", { name: "Correct" })).toBeInTheDocument();
    await user.click(within(screen.getByTestId("activity-5")).getByRole("checkbox"));
    expect(bar().queryByRole("button", { name: "Correct" })).not.toBeInTheDocument();
    expect(bar().getByRole("button", { name: "Share" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^Money/ }));
    await waitFor(() => expect(bar().getByRole("status")).toHaveTextContent("2 selected, 2 not in view"));
    await user.click(bar().getByRole("button", { name: "Share" }));
    expect((screen.getByLabelText("Text to share") as HTMLTextAreaElement).value).toMatch(/Second\.[\s\S]*First\./);
  });

  it("shares plain names for two people with the same name and keeps contacts that staff typed", async () => {
    const entry = staffEntry({
      note: "Met @Pat Lee pat@example.com and @Pat Lee +15085550100. Call +15085550100 or email pat@example.com.",
      subjects: [
        { kind: "person", id: PAT, name: "Pat Lee", label: "Pat Lee pat@example.com", roleLabel: "" },
        { kind: "person", id: JANE, name: "Pat Lee", label: "Pat Lee +15085550100", roleLabel: "" },
        { kind: "vessel", id: BOAT, name: "Sea Breeze", label: "Sea Breeze MS1234", roleLabel: "" },
      ],
    });
    mockFeed({ first: [entryRow(4, entry)] });
    const { user } = page();
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    await user.click(screen.getByRole("button", { name: "Share" }));
    const text = (screen.getByLabelText("Text to share") as HTMLTextAreaElement).value;
    expect(text.split("\n").slice(1)).toEqual([
      "Met @Pat Lee and @Pat Lee. Call +15085550100 or email pat@example.com.",
      "Visitor float, Pat Lee, Pat Lee, Sea Breeze MS1234",
    ]);
    await user.click(await screen.findByRole("button", { name: "Copy text" }));
    expect(await navigator.clipboard.readText()).toBe(text);
    expect(await screen.findByRole("link", { name: "@Pat Lee pat@example.com" })).toBeInTheDocument();
  });

  it.each(["+15085550101", "pat@example.com"])("keeps a contact out of Share when it stands in for a name (%s)", async (contact) => {
    const entry = staffEntry({
      note: `Helped @${contact}. Met @Jane Doe dock@example.com.`,
      subjects: [
        { kind: "person", id: PAT, name: contact, label: contact, roleLabel: "" },
        { kind: "person", id: JANE, name: "Jane Doe", label: "Jane Doe", roleLabel: "" },
      ],
    });
    mockFeed({ first: [entryRow(4, entry)] });
    const { user } = page();
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    await user.click(screen.getByRole("button", { name: "Share" }));
    const text = (screen.getByLabelText("Text to share") as HTMLTextAreaElement).value;
    expect(text.split("\n").slice(1)).toEqual([
      "Helped @No name on file. Met @Jane Doe dock@example.com.",
      "Visitor float, No name on file, Jane Doe",
    ]);
  });

  it("folds routine rows on the open page and shows them in a search", async () => {
    const minor = (id: number, summary: string) => row(id, { occurredAt: at(0, 3), prominence: "minor", category: "email", kind: "email.sent", summary, subjectName: "", actorName: "" });
    mockFeed({ first: [minor(9, "Sent the first email"), minor(8, "Sent the second email"), ...FIRST] });
    const { user } = page();
    const fold = await screen.findByRole("button", { name: /2 routine events/ });
    expect(screen.queryByText("Sent the first email")).not.toBeInTheDocument();
    await user.click(fold);
    expect(screen.getByText("Sent the first email")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /2 routine events/ }));
    expect(screen.queryByText("Sent the first email")).not.toBeInTheDocument();
    await user.type(screen.getByRole("searchbox", { name: "Search the Logbook" }), "email");
    await waitFor(() => expect(screen.getByText("Sent the first email")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /routine events/ })).not.toBeInTheDocument();
  });

  it("stays paused on a past range when the browser comes online", async () => {
    const { pages, polls } = mockFeed();
    const { user } = page();
    await screen.findByText(/applied for a Kayak rack permit/);
    await user.selectOptions(screen.getByRole("combobox", { name: "Dates" }), "yesterday");
    await waitFor(() => expect(pages.at(-1)!.get("to")).toBeTruthy());
    expect(new Date(pages.at(-1)!.get("from")!).getTime()).toBeLessThan(new Date(pages.at(-1)!.get("to")!).getTime());
    expect(await screen.findByRole("status", { name: "Feed status" })).toHaveTextContent("Paused — viewing a past range");
    await act(async () => { window.dispatchEvent(new Event("online")); });
    expect(polls).toHaveLength(0);
  });

  it("loads older rows with before", async () => {
    const { pages } = mockFeed({ nextBefore: 1, older: [row(0, { occurredAt: at(5, 9), summary: "Jane Doe joined" })] });
    const { user } = page();
    await screen.findByText(/applied for a Kayak rack permit/);
    await user.click(screen.getByRole("button", { name: "Load older" }));
    expect(await screen.findByTestId("activity-0")).toHaveTextContent("Jane Doe joined");
    expect(pages.at(-1)!.get("before")).toBe("1");
    expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
  });

  it("shows Superuser on behalf of Customer attribution in Logbook entries", async () => {
    mockFeed({
      first: [
        row(10, {
          occurredAt: at(0, 3),
          kind: "person.profile_updated",
          category: "people",
          actorKind: "resident",
          actorUserId: undefined,
          actorName: "Olive Ops",
          subjectUserId: JANE,
          subjectName: "Jane Doe",
          summary: "Olive Ops on behalf of Jane Doe updated their profile",
          link: `/console/users/${JANE}`,
          detail: {
            impersonatorName: "Olive Ops",
            impersonatedName: "Jane Doe",
            impersonatedUserId: JANE,
          },
        }),
        row(11, {
          occurredAt: at(0, 2),
          kind: "person.signed_in",
          category: "people",
          prominence: "minor",
          actorKind: "resident",
          actorUserId: undefined,
          actorName: "Olive Ops",
          subjectUserId: undefined,
          subjectName: "",
          summary: "signed in",
          link: "",
          detail: {
            impersonatorName: "Olive Ops",
            impersonatedName: "Pat Lee",
            impersonatedUserId: PAT,
          },
        }),
      ],
    });
    page();
    const row10 = await screen.findByTestId("activity-10");
    expect(row10).toHaveTextContent("Olive Ops on behalf of Jane Doe updated their profile");
    expect(within(row10).getByRole("link", { name: "Jane Doe" })).toHaveAttribute("href", `/console/users/${JANE}`);

    const row11 = screen.getByTestId("activity-11");
    expect(row11).toHaveTextContent("Olive Ops on behalf of Pat Lee: signed in");
    expect(within(row11).getByRole("link", { name: "Pat Lee" })).toHaveAttribute("href", `/console/users/${PAT}`);
  });

  it("renders Tideline subject pills with Geist Mono identifiers, shape-first cues, focus rings, and 390 px wrapping while omitting hidden subjects", async () => {
    Object.defineProperty(window, "innerWidth", { value: 390, configurable: true, writable: true });
    mockFeed({
      first: [
        row(20, {
          occurredAt: at(0, 4),
          kind: "permit.granted",
          category: "permits",
          subjectUserId: JANE,
          subjectName: "Jane Doe",
          vesselId: BOAT,
          vesselName: "Long Vessel Name That Must Wrap Cleanly On Narrow Phones",
          mooringId: MOORING,
          permitId: PERMIT,
          summary: "Granted mooring permit",
          link: `/console/permits/${PERMIT}`,
          detail: { mooringLabel: "M-114", permitNumber: "K-017" },
          subjects: [
            { kind: "person", id: JANE, link: `/console/users/${JANE}` },
            { kind: "vessel", id: BOAT, link: `/console/vessels/${BOAT}` },
            { kind: "mooring", id: MOORING, link: `/console/moorings/${MOORING}` },
            { kind: "permit", id: PERMIT, link: `/console/permits/${PERMIT}` },
            // Hidden/denied record from server (empty link) must never render a pill or name.
            { kind: "person", id: "00000000-0000-0000-0000-0000000000ff", link: "" },
          ],
        }),
      ],
    });
    renderWithProviders(<Logbook scope={{ kind: "person", id: PAT }} />);
    const row20 = await screen.findByTestId("activity-20");

    // Timestamp uses tabular numerals; category badge pairs shape + word.
    const timeEl = row20.querySelector("time");
    expect(timeEl).toHaveClass("tideline-tabular");
    expect(row20.querySelector('[data-category-badge="permits"]')).toHaveTextContent("Permits");

    // Subject pills wrap cleanly and carry shape-first cues, Geist Mono on identifiers, and focus rings.
    const pillContainer = row20.querySelector('[data-subject-pills="true"]')!;
    expect(pillContainer).toHaveClass("flex-wrap", "min-w-0");

    const mooringLink = within(row20).getByRole("link", { name: /Mooring.*M-114/ });
    expect(mooringLink).toHaveAttribute("href", `/console/moorings/${MOORING}`);
    expect(mooringLink).toHaveClass("focus-visible:outline-tideline-magenta", "max-w-full");
    expect(within(mooringLink).getByText("M-114")).toHaveClass("tideline-mono");
    expect(mooringLink.querySelector('svg[data-subject-kind="mooring"][data-glyph-shape="ring"]')).toBeInTheDocument();

    const permitLink = within(row20).getByRole("link", { name: /Permit.*K-017/ });
    expect(permitLink).toHaveAttribute("href", `/console/permits/${PERMIT}`);
    expect(within(permitLink).getByText("K-017")).toHaveClass("tideline-mono");
    expect(permitLink.querySelector('svg[data-subject-kind="permit"][data-glyph-shape="square"]')).toBeInTheDocument();

    const vesselLink = within(row20).getByRole("link", { name: /Vessel.*Long Vessel Name/ });
    expect(vesselLink).toHaveAttribute("href", `/console/vessels/${BOAT}`);
    expect(vesselLink.querySelector('svg[data-subject-kind="vessel"][data-glyph-shape="diamond"]')).toBeInTheDocument();

    // Only the 4 authorized pills render; the hidden subject is completely omitted.
    expect(within(pillContainer as HTMLElement).getAllByRole("link")).toHaveLength(4);
  });

  it("supports mooring and permit scopes, omits the active scope pill, and avoids duplicate rows on retry", async () => {
    let olderCalls = 0;
    const reads: URLSearchParams[] = [];
    const counts: URLSearchParams[] = [];
    server.use(
      http.get("*/api/v1/admin/activity", ({ request }) => {
        const q = new URL(request.url).searchParams;
        reads.push(q);
        const latestRecordedAt = new Date().toISOString();
        if (q.has("before")) {
          olderCalls++;
          if (olderCalls === 1) {
            return HttpResponse.json({ message: "Temporary failure" }, { status: 503 });
          }
          // Retry returns an overlapping row plus a new older row; neither may duplicate.
          return HttpResponse.json({
            items: [
              row(30, { occurredAt: at(0, 3), summary: "Mooring M-114 assigned", mooringId: MOORING }),
              row(29, { occurredAt: at(2, 8), summary: "Mooring M-114 inspected", mooringId: MOORING }),
            ],
            latestRecordedAt,
          });
        }
        return HttpResponse.json({
          items: [
            row(30, {
              occurredAt: at(0, 3),
              kind: "mooring.inspection_recorded",
              category: "permits",
              mooringId: MOORING,
              permitId: PERMIT,
              vesselId: BOAT,
              vesselName: "Sea Breeze",
              summary: "Mooring M-114 assigned to Sea Breeze",
              detail: { mooringLabel: "M-114", permitNumber: "M-2026-1" },
              subjects: [
                { kind: "mooring", id: MOORING, link: `/console/moorings/${MOORING}` },
                { kind: "vessel", id: BOAT, link: `/console/vessels/${BOAT}` },
                { kind: "permit", id: PERMIT, link: `/console/permits/${PERMIT}` },
              ],
            }),
          ],
          latestRecordedAt,
          nextBefore: 30,
        });
      }),
      http.get("*/api/v1/admin/activity/counts", ({ request }) => {
        counts.push(new URL(request.url).searchParams);
        return HttpResponse.json({ counts: { permits: 2 } });
      }),
      http.get("*/api/v1/admin/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([])),
    );

    const { user } = renderWithProviders(<Logbook scope={{ kind: "mooring", id: MOORING }} />, {
      route: `/console/moorings/${MOORING}`,
      path: "/console/moorings/:id",
    });

    const row30 = await screen.findByTestId("activity-30");
    // Mooring scope is sent on reads and counts, and the active mooring pill is omitted.
    expect(reads[0].get("mooring")).toBe(MOORING);
    expect(counts[0].get("mooring")).toBe(MOORING);
    // Mooring scope keeps Person, Vessel, and Search filters visible.
    expect(screen.getByRole("textbox", { name: "Search customers" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Vessel" })).toBeInTheDocument();
    const row30Pills = row30.querySelector('[data-subject-pills="true"]') as HTMLElement;
    expect(within(row30Pills).queryByRole("link", { name: /Mooring/ })).toBeNull();
    expect(within(row30Pills).getByRole("link", { name: /Vessel.*Sea Breeze/ })).toBeInTheDocument();
    expect(within(row30Pills).getByRole("link", { name: /Permit.*M-2026-1/ })).toBeInTheDocument();

    // Fail once on Load older, then retry: row 30 must not duplicate and row 29 appears once.
    await user.click(screen.getByRole("button", { name: "Load older" }));
    await waitFor(() => expect(olderCalls).toBe(1));
    await user.click(screen.getByRole("button", { name: "Load older" }));
    await waitFor(() => expect(screen.getByTestId("activity-29")).toBeInTheDocument());
    expect(screen.getAllByTestId("activity-30")).toHaveLength(1);
    expect(screen.getAllByTestId("activity-29")).toHaveLength(1);

    // Filter changes retain the mooring scope.
    await user.click(screen.getByRole("button", { name: /^Permits/ }));
    await waitFor(() => expect(reads.at(-1)!.get("mooring")).toBe(MOORING));
    expect(reads.at(-1)!.get("categories")).toBe("permits");
  });

  it("supports permit scope and omits the active permit pill", async () => {
    const reads: URLSearchParams[] = [];
    server.use(
      http.get("*/api/v1/admin/activity", ({ request }) => {
        const q = new URL(request.url).searchParams;
        reads.push(q);
        return HttpResponse.json({
          items: [
            row(40, {
              occurredAt: at(0, 3),
              permitId: PERMIT,
              mooringId: MOORING,
              summary: "Permit granted on mooring M-114",
              detail: { mooringLabel: "M-114", permitNumber: "M-2026-1" },
              subjects: [
                { kind: "permit", id: PERMIT, link: `/console/permits/${PERMIT}` },
                { kind: "mooring", id: MOORING, link: `/console/moorings/${MOORING}` },
              ],
            }),
          ],
          latestRecordedAt: new Date().toISOString(),
        });
      }),
      http.get("*/api/v1/admin/activity/counts", () => HttpResponse.json({ counts: { permits: 1 } })),
      http.get("*/api/v1/admin/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([])),
    );

    renderWithProviders(<Logbook scope={{ kind: "permit", id: PERMIT }} />, {
      route: `/console/permits/${PERMIT}`,
      path: "/console/permits/:key",
    });

    const row40 = await screen.findByTestId("activity-40");
    expect(reads[0].get("permit")).toBe(PERMIT);
    const row40Pills = row40.querySelector('[data-subject-pills="true"]') as HTMLElement;
    expect(within(row40Pills).queryByRole("link", { name: /Permit/ })).toBeNull();
    expect(within(row40Pills).getByRole("link", { name: /Mooring.*M-114/ })).toHaveAttribute("href", `/console/moorings/${MOORING}`);
  });
});

describe("a staff entry that changes while a person works with it", () => {
  const E2 = "00000000-0000-0000-0000-0000000000e2";
  const E3 = "00000000-0000-0000-0000-0000000000e3";
  const dialog = () => within(screen.getByRole("dialog", { name: "Correct this entry" }));
  const poll = () => act(async () => { await vi.advanceTimersByTimeAsync(POLL_MS + 10); });

  /** The server keeps one row for the entry. A search finds it by its present note. */
  function mockEntry(first: LogEntry) {
    let current = entryRow(5, first);
    const corrections: { id: string; body: { note?: string; entryType?: string; subjects?: { id: string }[] } }[] = [];
    const change = (next: LogEntry) => { current = entryRow(5, next, { recordedAt: at(0, 3) }); };
    mockFeed();
    server.use(
      http.get("*/api/v1/admin/activity", ({ request }) => {
        const q = new URL(request.url).searchParams.get("q") ?? "";
        return HttpResponse.json({ items: current.entry!.note.includes(q) ? [current] : [], latestRecordedAt: new Date().toISOString() });
      }),
      http.post("*/api/v1/admin/log-entries/:id/correct", async ({ request, params }) => {
        const body = (await request.json()) as (typeof corrections)[number]["body"];
        corrections.push({ id: String(params.id), body });
        if (params.id !== current.entry!.id) {
          return HttpResponse.json({ message: "log entry has already been superseded", field: "id" }, { status: 409 });
        }
        const next = { ...current.entry!, id: E3, note: body.note!, correctsEntryId: current.entry!.id };
        change(next);
        return HttpResponse.json(next, { status: 201 });
      }),
    );
    return { corrections, change };
  }

  async function openCorrection(user: ReturnType<typeof page>["user"]) {
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    await user.click(screen.getByRole("button", { name: "Correct" }));
  }

  it("does not replace the correction of another person with an old text", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const entry = staffEntry();
    const { corrections, change } = mockEntry(entry);
    const { user } = page();
    await openCorrection(user);
    await user.type(dialog().getByLabelText("Corrected note"), " All held.");

    change({ ...entry, id: E2, note: "One line had chafe.", entryType: "maintenance", correctsEntryId: entry.id });
    await poll();
    const warning = await dialog().findByRole("alert");
    expect(warning).toHaveTextContent("This entry has a newer version. We did not save your text.");
    expect(warning).toHaveTextContent("One line had chafe.");
    expect(dialog().getByLabelText("Corrected note")).toHaveValue("Checked the float. All held.");
    expect(dialog().getByRole("button", { name: "Save correction" })).toBeDisabled();
    expect(corrections).toEqual([]);

    // The person read the newer version. Their text stays, and the type comes from the newer version.
    await user.click(dialog().getByRole("button", { name: "Correct the newer version" }));
    expect(dialog().queryByRole("alert")).not.toBeInTheDocument();
    await user.click(dialog().getByRole("button", { name: "Save correction" }));
    expect(await screen.findByText("Corrected the entry.")).toBeInTheDocument();
    expect(corrections).toEqual([{ id: E2, body: { entryType: "maintenance", note: "Checked the float. All held." } }]);
  });

  it("starts from the newer note when the person did not change the text", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const entry = staffEntry();
    const { change } = mockEntry(entry);
    const { user } = page();
    await openCorrection(user);
    change({ ...entry, id: E2, note: "One line had chafe.", correctsEntryId: entry.id });
    await poll();
    await user.click(await dialog().findByRole("button", { name: "Correct the newer version" }));
    expect(dialog().getByLabelText("Corrected note")).toHaveValue("One line had chafe.");
  });

  it("keeps the links of the names in the text on the newer version", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const boat = { kind: "vessel" as const, id: BOAT, name: "Sea Breeze", label: "Sea Breeze", roleLabel: "" };
    const pat = { kind: "person" as const, id: PAT, name: "Pat Lee", label: "Pat Lee", roleLabel: "" };
    const jane = { kind: "person" as const, id: JANE, name: "Jane Doe", label: "Jane Doe", roleLabel: "" };
    const entry = staffEntry({ note: "Towed @Sea Breeze in for @Pat Lee.", subjects: [boat, pat] });
    const { corrections, change } = mockEntry(entry);
    const { user } = page();
    await openCorrection(user);
    await user.type(dialog().getByLabelText("Corrected note"), "{Backspace>14/}");
    // The newer version takes out the vessel and adds a link that is not in its note.
    change({ ...entry, id: E2, note: "Helped @Pat Lee.", subjects: [pat, jane], correctsEntryId: entry.id });
    await poll();
    await user.click(await dialog().findByRole("button", { name: "Correct the newer version" }));
    await user.click(dialog().getByRole("button", { name: "Save correction" }));
    await waitFor(() => expect(corrections).toHaveLength(1));
    expect(corrections[0].id).toBe(E2);
    expect(corrections[0].body.note).toBe("Towed @Sea Breeze in");
    // The person took out Pat Lee. The vessel is in the text, and Jane Doe comes from the newer version.
    expect(corrections[0].body.subjects?.map((l) => l.id).sort()).toEqual([JANE, BOAT].sort());
  });

  it("shows the newer version at once when the server refuses the correction", async () => {
    const entry = staffEntry();
    const { corrections, change } = mockEntry(entry);
    const { user } = page();
    await openCorrection(user);
    await user.type(dialog().getByLabelText("Corrected note"), " All held.");
    change({ ...entry, id: E2, note: "One line had chafe.", correctsEntryId: entry.id });
    // The page did not read the change yet.
    await user.click(dialog().getByRole("button", { name: "Save correction" }));
    expect(await dialog().findByText("One line had chafe.")).toBeInTheDocument();
    expect(dialog().getByLabelText("Corrected note")).toHaveValue("Checked the float. All held.");
    expect(corrections.map((c) => c.id)).toEqual([entry.id]);
  });

  it("tells the person about a refusal also when it cannot read the newer version", async () => {
    const entry = staffEntry();
    const { change } = mockEntry(entry);
    const { user } = page();
    await openCorrection(user);
    await user.type(dialog().getByLabelText("Corrected note"), " All held.");
    change({ ...entry, id: E2, note: "One line had chafe.", correctsEntryId: entry.id });
    server.use(http.get("*/api/v1/admin/activity", () => HttpResponse.json({ message: "Down." }, { status: 500 })));
    await user.click(dialog().getByRole("button", { name: "Save correction" }));
    expect(await dialog().findByText("This entry has a newer version. We did not save your text.")).toBeInTheDocument();
    expect(dialog().getByLabelText("Corrected note")).toHaveValue("Checked the float. All held.");
  });

  it("takes an entry off a search when its corrected note no longer matches", async () => {
    mockEntry(staffEntry({ note: "Old word zincplate" }));
    const { user } = renderWithProviders(<LogbookPage />, { route: "/console/activity?q=zincplate", path: "/console/activity" });
    await openCorrection(user);
    await user.clear(dialog().getByLabelText("Corrected note"));
    await user.type(dialog().getByLabelText("Corrected note"), "Motor");
    await user.click(dialog().getByRole("button", { name: "Save correction" }));
    expect(await screen.findByText("Corrected the entry.")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Old word zincplate")).not.toBeInTheDocument());
  });

  it("shares the newest text of a ticked entry that a search hides", async () => {
    const entry = staffEntry({ note: "Old word zincplate" });
    const { change } = mockEntry(entry);
    const { user } = renderWithProviders(<LogbookPage />, { route: "/console/activity?q=zincplate", path: "/console/activity" });
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    // Another person corrects the entry. This page did not read the change yet.
    change({ ...entry, id: E2, note: "Motor", correctsEntryId: entry.id });
    await user.click(screen.getByRole("button", { name: "Share" }));
    await waitFor(() => expect((screen.getByLabelText("Text to share") as HTMLTextAreaElement).value).toContain("Motor"));
    expect((screen.getByLabelText("Text to share") as HTMLTextAreaElement).value).not.toContain("zincplate");
    expect(screen.getByText("1 not in view", { exact: false })).toBeInTheDocument();
  });

  /** A server that applies the filters and the read window, as the real one does. */
  function mockServer(first: LogEntry) {
    // Yesterday, because 2:15 of today can still be in the future. Then each change looks older.
    let current = entryRow(5, first, { recordedAt: at(1, 1) });
    const state: { fail: boolean; hold?: Promise<void> } = { fail: false };
    mockFeed();
    server.use(
      http.get("*/api/v1/admin/activity", async ({ request }) => {
        if (state.fail) return HttpResponse.json({ message: "Down." }, { status: 500 });
        const q = new URL(request.url).searchParams;
        const entry = current.entry!;
        const linked = (id: string | null) => !id || entry.subjects.some((s) => s.id === id);
        const from = (name: string, time: string) => !q.get(name) || new Date(time) >= new Date(q.get(name)!);
        const matches = linked(q.get("vessel")) && linked(q.get("person")) && from("since", current.recordedAt)
          && from("from", entry.occurredAt) && (!q.get("to") || new Date(entry.occurredAt) <= new Date(q.get("to")!));
        const answer = { items: matches ? [current] : [], latestRecordedAt: new Date().toISOString() };
        await state.hold;
        return HttpResponse.json(answer);
      }),
      http.post("*/api/v1/admin/log-entries/:id/correct", () =>
        HttpResponse.json({ message: "log entry has already been superseded", field: "id" }, { status: 409 })),
    );
    return { state, change: (next: LogEntry) => { current = entryRow(5, next, { recordedAt: new Date().toISOString() }); } };
  }
  const go = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const shared = () => (screen.getByLabelText("Text to share") as HTMLTextAreaElement).value;

  /** Another person corrects a ticked entry on a paused page. Six minutes later the page shows another range. */
  async function changeDuringPause(range: string) {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const entry = staffEntry({ occurredAt: at(1, 9), recordedAt: at(1, 9), note: "Old note." });
    const { change } = mockServer(entry);
    const { user } = renderWithProviders(<LogbookPage />, { route: "/console/activity?range=yesterday", path: "/console/activity" });
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    change({ ...entry, id: E2, note: "Motor", correctsEntryId: entry.id });
    await go(6 * 60_000);
    await user.selectOptions(screen.getByRole("combobox", { name: "Dates" }), range);
    await go(1000);
    return user;
  }

  it.each(["today", "all"])("shares the newest text after a paused view, then %s", async (range) => {
    const user = await changeDuringPause(range);
    await user.click(screen.getByRole("button", { name: "Share" }));
    await waitFor(() => expect(shared()).toContain("Motor"));
    expect(shared()).not.toContain("Old note.");
  });

  it("shows the newer version of an entry that changed during a paused view", async () => {
    const user = await changeDuringPause("today");
    await user.click(screen.getByRole("button", { name: "Correct" }));
    await user.click(await dialog().findByRole("button", { name: "Correct the newer version" }));
    expect(dialog().getByLabelText("Corrected note")).toHaveValue("Motor");
    // The button is gone. The focus stays in the dialog, so the keyboard still works.
    expect(dialog().getByLabelText("Corrected note")).toHaveFocus();
  });

  it("warns that the text to share can be old when it cannot read the changes", async () => {
    const entry = staffEntry({ note: "Old note." });
    const { state, change } = mockServer(entry);
    const { user } = page();
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    change({ ...entry, id: E2, note: "Motor", correctsEntryId: entry.id });
    state.fail = true;
    await user.click(screen.getByRole("button", { name: "Share" }));
    expect(await screen.findByText("We could not read the latest changes, so this text can be old.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy text" })).toBeEnabled();
    state.fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(shared()).toContain("Motor"));
    expect(screen.queryByText(/this text can be old/)).not.toBeInTheDocument();
  });

  it("reads again for Share when an earlier read is not done", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const entry = staffEntry({ note: "Old note." });
    const { state, change } = mockServer(entry);
    const { user } = page();
    await user.click(await screen.findByRole("checkbox", { name: /entry by/ }));
    let release!: () => void;
    state.hold = new Promise((resolve) => { release = resolve; });
    await poll(); // This read has the old note, and it waits.
    change({ ...entry, id: E2, note: "Motor", correctsEntryId: entry.id });
    await user.click(screen.getByRole("button", { name: "Share" }));
    expect(screen.getByRole("button", { name: "Reading the latest changes…" })).toBeDisabled();
    state.hold = undefined;
    release();
    await waitFor(() => expect(screen.getByRole("button", { name: "Copy text" })).toBeEnabled());
    expect(shared()).toContain("Motor");
  });

  it.each([["vessel", BOAT], ["person", PAT]] as const)("takes an entry off a %s filter when it loses the link", async (kind, id) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const entry = staffEntry({ note: "Old note.", subjects: [{ kind, id, name: "X", label: "X", roleLabel: "" }] });
    const { change } = mockServer(entry);
    renderWithProviders(<LogbookPage />, { route: `/console/activity?${kind}=${id}`, path: "/console/activity" });
    await screen.findByText("Old note.");
    change({ ...entry, id: E2, note: "Motor", subjects: [], correctsEntryId: entry.id });
    await poll();
    await waitFor(() => expect(screen.queryByText("Old note.")).not.toBeInTheDocument());
  });
});
