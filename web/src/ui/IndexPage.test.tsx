import { useState } from "react";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Link, useLocation, useNavigate } from "react-router";
import { server } from "../test/server";
import { renderWithProviders } from "../test/renderWithProviders";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import { useListDetail } from "../lib/useListDetail";
import {
  DirectoryRequestError,
  resolveReturnTo,
  toDirectoryApiQuery,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  type IndexUrlConfig,
} from "../lib/indexUrlState";
import { IndexPage, type DirectoryPageMeta, type IndexPageView } from "./IndexPage";
import type { SortableTableColumn } from "./SortableTable";
import type { TablePreferencePayload } from "./tablePreferences";

interface DirectoryPerson {
  id: string;
  name: string;
  email: string;
  mooring: string;
  balanceCents: number;
  state: TidelineState;
  stateLabel: string;
}

type ViewKey = "all" | "holders" | "waiting";
type SortKey = "name" | "balance";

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

function makePeopleFixture(count = 58): DirectoryPerson[] {
  return Array.from({ length: count }, (_, idx) => {
    const num = idx + 1;
    const padded = String(num).padStart(2, "0");
    const isHolder = num % 2 === 0;
    const isWaiting = num % 3 === 0;
    return {
      id: `person-${padded}`,
      name: `Harbor Person ${padded}`,
      email: `person${padded}@provincetown.example`,
      mooring: isHolder ? `M-${100 + num}` : "",
      balanceCents: num * 1250,
      state: isHolder ? "held" : isWaiting ? "asked_for" : "open",
      stateLabel: isHolder ? "Holder" : isWaiting ? "Waiting" : "Open",
    };
  });
}

const ALL_PEOPLE = makePeopleFixture(58);

const URL_CONFIG: IndexUrlConfig<ViewKey, SortKey, "status"> = {
  views: ["all", "holders", "waiting"],
  defaultView: "all",
  sorts: {
    name: { defaultDir: "asc" },
    balance: { defaultDir: "desc" },
  },
  defaultSort: "name",
  defaultDir: "asc",
  filters: {
    status: { values: ["held", "asked_for", "open"] },
  },
};

const VIEWS: readonly IndexPageView<ViewKey>[] = [
  { key: "all", label: "All" },
  { key: "holders", label: "Holders" },
  { key: "waiting", label: "Waiting" },
];

const COLUMNS: readonly SortableTableColumn<DirectoryPerson>[] = [
  {
    key: "name",
    label: "Name",
    locked: true,
    sortable: true,
    render: (p) => p.name,
  },
  {
    key: "mooring",
    label: "Mooring",
    sortable: false,
    render: (p) =>
      p.mooring ? (
        <span className="tideline-mono">{p.mooring}</span>
      ) : (
        <span className="text-tideline-muted">—</span>
      ),
  },
  {
    key: "balance",
    label: "Balance",
    sortable: true,
    initialSortDirection: "desc",
    tabular: true,
    align: "right",
    render: (p) => `$${(p.balanceCents / 100).toFixed(2)}`,
  },
  {
    key: "status",
    label: "Status",
    sortable: false,
    render: (p) => <StateGlyph state={p.state} label={p.stateLabel} size="sm" />,
  },
];

interface DirectoryHarnessProps {
  onAddPerson?: () => void;
  onExport?: () => void;
  serverPreferences?: TablePreferencePayload | null;
  preferencesError?: string | null;
  onRetryPreferences?: () => void;
  onColumnsSave?: (prefs: { order: string[]; hidden: string[] }) => void | Promise<void>;
  onColumnsReset?: () => void | Promise<void>;
  onDensityChange?: (next: "comfortable" | "compact") => void;
}

function PeopleDirectoryHarness({
  onAddPerson = () => {},
  onExport = () => {},
  serverPreferences,
  preferencesError,
  onRetryPreferences,
  onColumnsSave,
  onColumnsReset,
  onDensityChange,
}: DirectoryHarnessProps) {
  const urlState = useIndexUrlState(URL_CONFIG);
  const location = useLocation();
  const navigate = useNavigate();
  const query = toDirectoryApiQuery(urlState.state, { pageSize: 25 });

  const { data, loading, error, forbidden, retry } = useAbortableDirectoryFetch(
    async (qObj, signal) => {
      const qs = new URLSearchParams();
      for (const [k, v] of Object.entries(qObj)) {
        if (Array.isArray(v)) v.forEach((item) => qs.append(k, item));
        else qs.set(k, String(v));
      }
      const res = await fetch(`${API}/admin/people/directory?${qs.toString()}`, { signal });
      if (!res.ok) {
        const body = (await res.json().catch(() => null)) as { message?: string } | null;
        throw new DirectoryRequestError(
          body?.message ?? "Could not load people directory.",
          res.status,
        );
      }
      return (await res.json()) as { items: DirectoryPerson[]; meta: DirectoryPageMeta };
    },
    query,
  );

  return (
    <div>
      <div data-testid="current-url">{location.pathname + location.search}</div>
      <button type="button" onClick={() => navigate(-1)} className="sr-only">
        Back
      </button>
      <button type="button" onClick={() => navigate(1)} className="sr-only">
        Forward
      </button>
      <IndexPage<DirectoryPerson, ViewKey>
        title="People"
        subtitle="Harbor customers, permit holders, and waitlisted applicants."
        storageKey="people"
        items={data?.items ?? []}
        meta={data?.meta ?? null}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        getRowLabel={(p) => p.name}
        getRowHref={(p) => urlState.getDetailHref(`/console/people/${p.id}`)}
        views={VIEWS}
        activeView={urlState.state.view}
        onViewChange={(v) => urlState.setView(v)}
        searchValue={urlState.state.q}
        onSearchChange={(q) => urlState.setQuery(q)}
        searchPlaceholder="Search name or email"
        filters={
          <label>
            <span className="sr-only">Status filter</span>
            <select
              aria-label="Status filter"
              value={(urlState.state.filters.status as string | undefined) ?? ""}
              onChange={(e) => urlState.setFilter("status", e.target.value || null)}
              className="min-h-10 rounded-lg border border-tideline-line bg-tideline-paper px-2.5 py-1.5 text-sm text-tideline-abyss"
            >
              <option value="">All statuses</option>
              <option value="held">Holder</option>
              <option value="asked_for">Waiting</option>
              <option value="open">Open</option>
            </select>
          </label>
        }
        toolbarExtras={
          <span className="text-xs text-tideline-slate" data-testid="toolbar-extra">
            25 per page
          </span>
        }
        sort={{ key: urlState.state.sort, direction: urlState.state.dir }}
        onSortChange={(next) => urlState.setSort(next)}
        onPageChange={(page) => urlState.setPage(page)}
        loading={loading}
        error={error}
        onRetry={retry}
        forbidden={forbidden}
        forbiddenAction={{ to: "/console/permits", label: "Back to permits" }}
        primaryAction={{ label: "Add person", onClick: onAddPerson }}
        exportAction={{ label: "Export", onClick: onExport }}
        serverPreferences={serverPreferences}
        preferencesError={preferencesError}
        onRetryPreferences={onRetryPreferences}
        onColumnsSave={onColumnsSave}
        onColumnsReset={onColumnsReset}
        onDensityChange={onDensityChange}
        renderPhoneCard={(p) => (
          <div className="rounded-xl border border-tideline-line bg-tideline-paper p-3.5">
            <div className="flex items-center justify-between gap-2">
              <Link
                to={urlState.getDetailHref(`/console/people/${p.id}`)}
                className="font-semibold text-tideline-abyss hover:text-tideline-magenta"
              >
                {p.name}
              </Link>
              <StateGlyph state={p.state} label={p.stateLabel} size="sm" />
            </div>
            <div className="mt-1 flex items-center justify-between text-xs text-tideline-slate">
              <span className="tideline-mono">{p.mooring || "—"}</span>
              <span className="tideline-tabular">${(p.balanceCents / 100).toFixed(2)}</span>
            </div>
          </div>
        )}
      />
    </div>
  );
}

function PersonDetailStub() {
  const { key } = useListDetail("/console/people", "id");
  const location = useLocation();
  const returnPath = resolveReturnTo({
    searchParams: location.search,
    state: location.state,
    fallback: "/console/people",
  });
  return (
    <div>
      <h1>Person {key}</h1>
      <Link to={returnPath}>Back to people</Link>
    </div>
  );
}

function installPeopleDirectoryApi(
  options: {
    delayByQuery?: Record<string, number>;
    statusOverride?: number;
  } = {},
) {
  const seenQueries: string[] = [];
  server.use(
    http.get(`${API}/admin/people/directory`, async ({ request }) => {
      const url = new URL(request.url);
      seenQueries.push(url.search);

      if (options.statusOverride && options.statusOverride >= 400) {
        return HttpResponse.json(
          { message: options.statusOverride === 403 ? "Forbidden" : "Server error" },
          { status: options.statusOverride },
        );
      }

      const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
      const delayMs = options.delayByQuery?.[q] ?? 0;
      if (delayMs > 0) {
        await new Promise<void>((resolve) => {
          const timer = setTimeout(resolve, delayMs);
          request.signal.addEventListener("abort", () => {
            clearTimeout(timer);
            resolve();
          });
        });
      }

      const view = (url.searchParams.get("view") ?? "all") as ViewKey;
      const status = url.searchParams.get("status") ?? "";
      const sort = (url.searchParams.get("sort") ?? "name") as SortKey;
      const dir = url.searchParams.get("dir") ?? "asc";
      const page = Math.max(1, Number(url.searchParams.get("page") ?? "1"));
      const pageSize = 25;

      const holdersCount = ALL_PEOPLE.filter((p) => p.state === "held").length;
      const waitingCount = ALL_PEOPLE.filter((p) => p.state === "asked_for").length;

      let filtered = ALL_PEOPLE.filter((p) => {
        if (view === "holders" && p.state !== "held") return false;
        if (view === "waiting" && p.state !== "asked_for") return false;
        if (status && p.state !== status) return false;
        if (q && !p.name.toLowerCase().includes(q) && !p.email.toLowerCase().includes(q)) {
          return false;
        }
        return true;
      });

      filtered = [...filtered].sort((a, b) => {
        const cmp =
          sort === "balance"
            ? a.balanceCents - b.balanceCents
            : a.name.localeCompare(b.name);
        return dir === "desc" ? -cmp : cmp;
      });

      const total = filtered.length;
      const start = (page - 1) * pageSize;
      const items = filtered.slice(start, start + pageSize);
      const from = items.length > 0 ? start + 1 : 0;
      const to = items.length > 0 ? start + items.length : 0;

      const meta: DirectoryPageMeta = {
        page,
        pageSize,
        total,
        from,
        to,
        view,
        sort,
        dir: dir === "desc" ? "desc" : "asc",
        viewCounts: {
          all: ALL_PEOPLE.length,
          holders: holdersCount,
          waiting: waitingCount,
        },
      };

      return HttpResponse.json({ items, meta });
    }),
  );
  return seenQueries;
}

describe("IndexPage", () => {
  beforeEach(() => {
    window.localStorage.clear();
    setViewportWidth(1440);
  });

  afterEach(() => {
    setViewportWidth(ORIGINAL_INNER_WIDTH);
    vi.restoreAllMocks();
  });

  it("renders Tideline shell, #C8197C CTA, desktop-only Export, server viewCounts, 25-row pagination, and URL-backed sort/view/returnTo at 1440 px", async () => {
    setViewportWidth(1440);
    const seen = installPeopleDirectoryApi();
    const onAddPerson = vi.fn();
    const onExport = vi.fn();

    const { user, container } = renderWithProviders(<></>, {
      route: "/console/people",
      routes: [
        {
          path: "/console/people",
          element: <PeopleDirectoryHarness onAddPerson={onAddPerson} onExport={onExport} />,
        },
        {
          path: "/console/people/:id",
          element: <PersonDetailStub />,
        },
      ],
    });

    // Outer Tideline surface & typography + usePageTitle.
    expect(await screen.findByRole("heading", { name: "People", level: 1 })).toBeInTheDocument();
    expect(container.querySelector(".tideline-surface.tideline-type")).not.toBeNull();
    await waitFor(() => expect(document.title).toBe("People · Provincetown Harbor"));

    // Total badge + primary Chart-magenta CTA + desktop-only Export button.
    expect(await screen.findByLabelText("Total 58")).toHaveClass("tideline-tabular");
    const addBtn = screen.getByRole("button", { name: "Add person" });
    expect(addBtn).toHaveClass("bg-tideline-magenta", "min-h-11");
    await user.click(addBtn);
    expect(onAddPerson).toHaveBeenCalledTimes(1);

    const exportBtn = screen.getByRole("button", { name: "Export" });
    expect(exportBtn).toHaveClass("hidden", "md:inline-flex");
    await user.click(exportBtn);
    expect(onExport).toHaveBeenCalledTimes(1);

    // Server viewCounts hydrated onto tabs.
    const tablist = screen.getByRole("tablist", { name: "Saved views" });
    expect(within(tablist).getByRole("tab", { name: /All/ })).toHaveTextContent("All58");
    expect(within(tablist).getByRole("tab", { name: /Holders/ })).toHaveTextContent("Holders29");
    expect(within(tablist).getByRole("tab", { name: /Waiting/ })).toHaveTextContent("Waiting10");

    // Page 1 shows rows 1–25 and StateGlyph badges.
    const table = await screen.findByRole("table", { name: "People" });
    expect(within(table).getAllByRole("row")).toHaveLength(26); // 1 header + 25 rows
    expect(within(table).getByText("Harbor Person 01")).toBeInTheDocument();
    expect(within(table).queryByText("Harbor Person 26")).not.toBeInTheDocument();
    expect(table.querySelector('svg[data-state="held"][data-shape="dot"]')).not.toBeNull();

    const pagination = screen.getByRole("navigation", { name: "Pagination" });
    const rangeLabel = within(pagination).getByText("Showing 1–25 of 58");
    expect(rangeLabel).toHaveClass("tideline-tabular");
    expect(within(pagination).getByText("Page 1 of 3")).toHaveClass("tideline-tabular");
    const prevBtn = within(pagination).getByRole("button", { name: "Previous" });
    const nextBtn = within(pagination).getByRole("button", { name: "Next" });
    expect(prevBtn).toBeDisabled();
    expect(prevBtn).toHaveClass("min-h-11");
    expect(nextBtn).toBeEnabled();
    expect(nextBtn).toHaveClass("min-h-11");

    // Page 2 -> Showing 26–50 of 58
    await user.click(nextBtn);
    expect(await screen.findByText("Showing 26–50 of 58")).toBeInTheDocument();
    expect(within(pagination).getByText("Page 2 of 3")).toBeInTheDocument();
    expect(screen.getByText("Harbor Person 26")).toBeInTheDocument();
    expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?page=2");

    // Page 3 -> Showing 51–58 of 58, Next disabled; Previous returns to Page 2, then Next back to Page 3.
    await user.click(within(pagination).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 51–58 of 58")).toBeInTheDocument();
    expect(within(pagination).getByText("Page 3 of 3")).toBeInTheDocument();
    expect(within(pagination).getByRole("button", { name: "Next" })).toBeDisabled();

    await user.click(within(pagination).getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Showing 26–50 of 58")).toBeInTheDocument();
    await user.click(within(pagination).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 51–58 of 58")).toBeInTheDocument();

    // Open a detail row on page 3 and return -> restores exact page 3 state!
    await user.click(screen.getByRole("link", { name: "Harbor Person 51" }));
    expect(await screen.findByRole("heading", { name: "Person person-51" })).toBeInTheDocument();
    await user.click(screen.getByRole("link", { name: "Back to people" }));
    expect(await screen.findByText("Showing 51–58 of 58")).toBeInTheDocument();
    expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?page=3");

    // Clicking Balance sort header updates URL (default dir=desc omitted canonically) and resets page to 1.
    await user.click(within(screen.getByRole("table", { name: "People" })).getByRole("button", { name: /Balance/ }));
    await waitFor(() =>
      expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?sort=balance"),
    );
    expect(await screen.findByText("Showing 1–25 of 58")).toBeInTheDocument();
    expect(await screen.findByText("Harbor Person 58")).toBeInTheDocument();

    // Switching view tab resets page to 1 and keeps server viewCounts.
    const currentTablist = screen.getByRole("tablist", { name: "Saved views" });
    await user.click(within(currentTablist).getByRole("tab", { name: /Holders/ }));
    await waitFor(() =>
      expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?view=holders&sort=balance"),
    );
    expect(await screen.findByText("Showing 1–25 of 29")).toBeInTheDocument();
    expect(seen.some((s) => s.includes("view=holders"))).toBe(true);
  });

  it("renders stacked phone cards and hides desktop-only Export and Columns at 390 px", async () => {
    setViewportWidth(390);
    installPeopleDirectoryApi();

    renderWithProviders(<PeopleDirectoryHarness />, {
      route: "/console/people",
      path: "/console/people",
    });

    const list = await screen.findByRole("list", { name: "People" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(25);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Export" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();

    const addBtn = screen.getByRole("button", { name: "Add person" });
    expect(addBtn).toHaveClass("bg-tideline-magenta", "min-h-11");
  });

  it("renders the 403 permission screen without any table rows or crashing", async () => {
    installPeopleDirectoryApi({ statusOverride: 403 });

    renderWithProviders(<></>, {
      route: "/console/people",
      routes: [
        { path: "/console/people", element: <PeopleDirectoryHarness /> },
        { path: "/console/permits", element: <h1>Permits Queue</h1> },
      ],
    });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Access denied");
    expect(alert).toHaveTextContent("You do not have permission to view this directory.");
    expect(alert.querySelector('svg[data-state="lapses_soon"]')).not.toBeNull();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();

    const backLink = screen.getByRole("link", { name: "Back to permits" });
    expect(backLink).toHaveClass("min-h-11");
    expect(backLink).toHaveAttribute("href", "/console/permits");
  });

  it("shows inline error with Retry and recovers on retry", async () => {
    let fail = true;
    server.use(
      http.get(`${API}/admin/people/directory`, () => {
        if (fail) {
          return HttpResponse.json({ message: "Database temporarily unavailable." }, { status: 500 });
        }
        return HttpResponse.json({
          items: ALL_PEOPLE.slice(0, 25),
          meta: {
            page: 1,
            pageSize: 25,
            total: 58,
            from: 1,
            to: 25,
            view: "all",
            sort: "name",
            dir: "asc",
            viewCounts: { all: 58, holders: 29, waiting: 10 },
          },
        });
      }),
    );

    const { user } = renderWithProviders(<PeopleDirectoryHarness />, {
      route: "/console/people",
      path: "/console/people",
    });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Database temporarily unavailable.");

    fail = false;
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Harbor Person 01")).toBeInTheDocument();
  });

  it("wires #190 server preferences, preference error retry, density, and column callbacks", async () => {
    setViewportWidth(1440);
    installPeopleDirectoryApi();

    const onColumnsSave = vi.fn(async () => {});
    const onColumnsReset = vi.fn(async () => {});
    const onDensityChange = vi.fn();
    const onRetryPreferences = vi.fn();
    const serverPreferences: TablePreferencePayload = {
      schemaVersion: 1,
      columns: {
        order: ["name", "balance", "mooring", "status"],
        hidden: ["mooring"],
      },
      density: "compact",
    };

    const { user } = renderWithProviders(
      <PeopleDirectoryHarness
        serverPreferences={serverPreferences}
        preferencesError="Could not save column preferences."
        onRetryPreferences={onRetryPreferences}
        onColumnsSave={onColumnsSave}
        onColumnsReset={onColumnsReset}
        onDensityChange={onDensityChange}
      />,
      { route: "/console/people", path: "/console/people" },
    );

    const table = await screen.findByRole("table", { name: "People" });
    await waitFor(() => expect(table).toHaveAttribute("data-density", "compact"));
    expect(within(table).queryByRole("columnheader", { name: /Mooring/ })).not.toBeInTheDocument();

    // Preference alert + Retry button.
    const prefAlert = screen.getByRole("alert");
    expect(prefAlert).toHaveTextContent("Could not save column preferences.");
    await user.click(within(prefAlert).getByRole("button", { name: "Retry" }));
    expect(onRetryPreferences).toHaveBeenCalledTimes(1);

    // Density toggle invokes callback.
    await user.click(screen.getByRole("button", { name: "Comfortable" }));
    expect(onDensityChange).toHaveBeenCalledWith("comfortable");

    // Columns chooser save & reset invoke #190 callbacks.
    await user.click(screen.getByRole("button", { name: "Columns" }));
    const panel = screen.getByRole("region", { name: "Choose columns" });
    await user.click(within(panel).getByRole("checkbox", { name: /Mooring/ }));
    expect(onColumnsSave).toHaveBeenCalledWith({
      order: ["name", "balance", "mooring", "status"],
      hidden: [],
    });

    await user.click(within(panel).getByRole("button", { name: "Reset to default" }));
    expect(onColumnsReset).toHaveBeenCalledTimes(1);
  });

  it("cancels stale out-of-order search responses and restores filter/page state on History Back", async () => {
    setViewportWidth(1440);
    installPeopleDirectoryApi({
      delayByQuery: {
        "person 01": 120,
      },
    });

    const { user } = renderWithProviders(<PeopleDirectoryHarness />, {
      route: "/console/people?view=holders",
      path: "/console/people",
    });

    expect(await screen.findByText("Showing 1–25 of 29")).toBeInTheDocument();

    // Push a page=2 entry, then push a status filter entry (which resets page to 1).
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–29 of 29")).toBeInTheDocument();

    await user.selectOptions(screen.getByRole("combobox", { name: "Status filter" }), "held");
    await waitFor(() =>
      expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?view=holders&status=held"),
    );

    // Typing uses replace:true on the current entry while out-of-order search responses cancel cleanly.
    const search = screen.getByRole("searchbox", { name: "Search People" });
    await user.type(search, "person 01");
    await user.clear(search);
    await user.type(search, "person 02");

    await waitFor(() => expect(screen.getByText("Harbor Person 02")).toBeInTheDocument());
    await act(async () => {
      await new Promise((r) => setTimeout(r, 200));
    });
    expect(screen.getByText("Harbor Person 02")).toBeInTheDocument();
    expect(screen.queryByText("Harbor Person 01")).not.toBeInTheDocument();

    // Navigating History Back restores page 2 of holders view cleanly.
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(await screen.findByText("Showing 26–29 of 29")).toBeInTheDocument();
    expect(screen.getByTestId("current-url")).toHaveTextContent("/console/people?view=holders&page=2");
  });

  it("supports link CTAs, loading Export, hideTable map mode, and default /console 403 fallback", async () => {
    setViewportWidth(1440);
    renderWithProviders(
      <IndexPage
        title="Moorings"
        items={ALL_PEOPLE.slice(0, 2)}
        meta={{
          page: 1,
          pageSize: 25,
          total: 2,
          from: 1,
          to: 2,
          view: "all",
          sort: "name",
          dir: "asc",
          viewCounts: { all: 2 },
        }}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        headerBadge={{ state: "open", label: "2 open" }}
        primaryAction={{ label: "New mooring", to: "/console/moorings/new" }}
        exportAction={{ label: "Export CSV", loading: true }}
        hideTable
      >
        <div data-testid="map-view">Map canvas</div>
      </IndexPage>,
      { route: "/console/moorings", path: "/console/moorings" },
    );

    const ctaLink = await screen.findByRole("link", { name: "New mooring" });
    expect(ctaLink).toHaveAttribute("href", "/console/moorings/new");
    expect(ctaLink).toHaveClass("bg-tideline-magenta", "min-h-11");

    const exportBtn = screen.getByRole("button", { name: "Exporting…" });
    expect(exportBtn).toBeDisabled();
    expect(exportBtn).toHaveClass("hidden", "md:inline-flex");

    expect(screen.getByText("2 open")).toBeInTheDocument();
    expect(screen.getByTestId("map-view")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();

    renderWithProviders(
      <IndexPage
        title="Moorings"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        forbidden
      />,
      { route: "/console/moorings", path: "/console/moorings" },
    );
    const fallbackLink = await screen.findByRole("link", { name: "Back to console" });
    expect(fallbackLink).toHaveAttribute("href", "/console");
  });

  it("rejects unsafe URLs on 403, backLink, primaryAction.to, and exportAction.href, and sets aria-disabled on disabled/loading link CTAs", async () => {
    setViewportWidth(1440);
    const unsafePayloads = [
      "javascript:alert(1)",
      "//evil.example/steal",
      "/\\evil.example",
      "https://evil.example/phish",
      "/\t/evil.com",
      "/console\r\nSet-Cookie: a=b",
      "/console ",
    ];

    for (const payload of unsafePayloads) {
      const { unmount } = renderWithProviders(
        <IndexPage
          title="People"
          items={[]}
          columns={COLUMNS}
          getRowId={(p) => p.id}
          forbidden
          backLink={{ to: payload, label: "Unsafe back" }}
          forbiddenAction={{ to: payload, label: "Unsafe action" }}
        />,
        { route: "/console/people", path: "/console/people" },
      );

      const safeFallback = await screen.findByRole("link", { name: "Back to console" });
      expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
      expect(safeFallback).toHaveAttribute("href", "/console");
      unmount();
    }

    // When forbiddenAction is unsafe but backLink is safe, 403 falls back cleanly to safe backLink.
    const { unmount: unmountSafeFallback } = renderWithProviders(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        forbidden
        backLink={{ to: "/console/harbor", label: "Harbor" }}
        forbiddenAction={{ to: "//evil.example/steal", label: "Evil" }}
      />,
      { route: "/console/people", path: "/console/people" },
    );
    expect(await screen.findByRole("link", { name: "← Harbor" })).toHaveAttribute("href", "/console/harbor");
    expect(screen.getByRole("link", { name: "Harbor" })).toHaveAttribute("href", "/console/harbor");
    unmountSafeFallback();

    // Non-403: unsafe backLink omitted; unsafe primaryAction.to & exportAction.href render disabled buttons (no <a>/<Link>);
    // disabled/loading link CTAs carry aria-disabled="true".
    const { unmount: unmountUnsafeMain } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        backLink={{ to: "/\\evil.example", label: "Unsafe back" }}
        primaryAction={{ label: "New person", to: "//evil.example/new" }}
        exportAction={{ label: "Export CSV", href: "javascript:alert(1)" }}
      />,
      { route: "/console/people", path: "/console/people" },
    );

    const unsafePrimaryBtn = await screen.findByRole("button", { name: "New person" });
    expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
    expect(unsafePrimaryBtn).toBeDisabled();
    expect(unsafePrimaryBtn).toHaveAttribute("aria-disabled", "true");
    expect(unsafePrimaryBtn.tagName).toBe("BUTTON");

    const unsafeExportBtn = screen.getByRole("button", { name: "Export CSV" });
    expect(unsafeExportBtn).toBeDisabled();
    expect(unsafeExportBtn).toHaveAttribute("aria-disabled", "true");
    expect(unsafeExportBtn.tagName).toBe("BUTTON");
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    unmountUnsafeMain();

    // Safe primaryAction.to with disabled=true and safe exportAction.href with loading=true set aria-disabled="true" without active links.
    const { unmount: unmountDisabledLinks } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        backLink={{ to: "/console", label: "Console" }}
        primaryAction={{ label: "New person", to: "/console/people/new", disabled: true }}
        exportAction={{ label: "Export CSV", href: "/provincetown/api/v1/people.csv", loading: true }}
      />,
      { route: "/console/people", path: "/console/people" },
    );

    expect(await screen.findByRole("link", { name: "← Console" })).toHaveAttribute("href", "/console");
    expect(screen.getByRole("button", { name: "New person" })).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("button", { name: "Exporting…" })).toHaveAttribute("aria-disabled", "true");
    unmountDisabledLinks();

    // Safe exportAction.href with disabled=true sets aria-disabled="true" without active link.
    const { unmount: unmountDisabledHref } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction={{ label: "Export CSV", href: "/provincetown/api/v1/people.csv", disabled: true }}
      />,
      { route: "/console/people", path: "/console/people" },
    );
    const disabledExportBtn = await screen.findByRole("button", { name: "Export CSV" });
    expect(disabledExportBtn).toBeDisabled();
    expect(disabledExportBtn).toHaveAttribute("aria-disabled", "true");
    expect(screen.queryByRole("link", { name: "Export CSV" })).not.toBeInTheDocument();
    unmountDisabledHref();

    // Enabled safe exportAction.href renders an anchor link on desktop; custom ReactNode actions also render.
    const { unmount: unmountSafeExport } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction={{ label: "Export CSV", href: "/provincetown/api/v1/people.csv" }}
      />,
      { route: "/console/people", path: "/console/people" },
    );
    expect(await screen.findByRole("link", { name: "Export CSV" })).toHaveAttribute(
      "href",
      "/provincetown/api/v1/people.csv",
    );
    unmountSafeExport();

    const { unmount: unmountCustomNodes } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        primaryAction={<button type="button">Custom primary</button>}
        exportAction={<button type="button">Custom export</button>}
      />,
      { route: "/console/people", path: "/console/people" },
    );
    expect(await screen.findByRole("button", { name: "Custom primary" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Custom export" })).toBeInTheDocument();
    unmountCustomNodes();

    // Empty-string to/href fail URL validation and render disabled buttons with zero <a> links (inside and outside Router).
    const { unmount: unmountEmptyInRouter } = renderWithProviders(
      <IndexPage
        title="People"
        items={ALL_PEOPLE.slice(0, 1)}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        backLink={{ to: "", label: "Empty back" }}
        primaryAction={{ label: "New person", to: "" }}
        exportAction={{ label: "Export CSV", href: "" }}
      />,
      { route: "/console/people", path: "/console/people" },
    );
    const emptyPrimaryIn = await screen.findByRole("button", { name: "New person" });
    expect(emptyPrimaryIn).toBeDisabled();
    expect(emptyPrimaryIn).toHaveAttribute("aria-disabled", "true");
    const emptyExportIn = screen.getByRole("button", { name: "Export CSV" });
    expect(emptyExportIn).toBeDisabled();
    expect(emptyExportIn).toHaveAttribute("aria-disabled", "true");
    expect(screen.queryByRole("navigation", { name: "Breadcrumb" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    unmountEmptyInRouter();

    const { unmount: unmountEmptyOutside } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        backLink={{ to: "", label: "Empty back" }}
        primaryAction={{ label: "New person", to: "" }}
        exportAction={{ label: "Export CSV", href: "" }}
      />,
    );
    const emptyPrimaryOut = screen.getByRole("button", { name: "New person" });
    expect(emptyPrimaryOut).toBeDisabled();
    expect(emptyPrimaryOut).toHaveAttribute("aria-disabled", "true");
    const emptyExportOut = screen.getByRole("button", { name: "Export CSV" });
    expect(emptyExportOut).toBeDisabled();
    expect(emptyExportOut).toHaveAttribute("aria-disabled", "true");
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    unmountEmptyOutside();

    // Valid TypeScript partial exportAction objects render cleanly without throwing.
    const partialCases = [
      { action: { loading: true }, name: "Exporting…", disabled: true },
      { action: { disabled: true }, name: "Export", disabled: true },
      { action: {}, name: "Export", disabled: false },
      { action: { ariaLabel: "Export CSV" }, name: "Export CSV", disabled: false },
      { action: Object.assign(Object.create(null) as object, { disabled: true }), name: "Export", disabled: true },
    ];
    for (const testCase of partialCases) {
      const { unmount: unmountPartial } = render(
        <IndexPage
          title="People"
          items={[]}
          columns={COLUMNS}
          getRowId={(p) => p.id}
          exportAction={testCase.action}
        />,
      );
      const btn = screen.getByRole("button", { name: testCase.name });
      expect(btn.tagName).toBe("BUTTON");
      if (testCase.disabled) {
        expect(btn).toBeDisabled();
        expect(btn).toHaveAttribute("aria-disabled", "true");
      } else {
        expect(btn).toBeEnabled();
      }
      unmountPartial();
    }

    // Custom ReactNode variants (fragments, arrays, strings, iterables) still render cleanly.
    const { unmount: unmountFragmentExport } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction={
          <>
            <span>Fragment export</span>
          </>
        }
      />,
    );
    expect(screen.getByText("Fragment export")).toBeInTheDocument();
    unmountFragmentExport();

    const { unmount: unmountArrayExport } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction={[
          <button key="csv" type="button">
            Export CSV
          </button>,
          <button key="pdf" type="button">
            Export PDF
          </button>,
        ]}
      />,
    );
    expect(screen.getByRole("button", { name: "Export CSV" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Export PDF" })).toBeInTheDocument();
    unmountArrayExport();

    const { unmount: unmountStringExport } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction="Export ready"
      />,
    );
    expect(screen.getByText("Export ready")).toBeInTheDocument();
    unmountStringExport();

    const { unmount: unmountTextAndIterable } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        exportAction={new Set(["Set export"])}
      />,
    );
    expect(screen.getByText("Set export")).toBeInTheDocument();
    unmountTextAndIterable();

    // Outside Router context, SafeLink still renders safe anchors cleanly.
    const { unmount: unmountOutside } = render(
      <IndexPage
        title="People"
        items={[]}
        columns={COLUMNS}
        getRowId={(p) => p.id}
        backLink={{ to: "/console", label: "Console" }}
        primaryAction={{ label: "New person", to: "/console/people/new" }}
      />,
    );
    expect(screen.getByRole("link", { name: "← Console" })).toHaveAttribute("href", "/console");
    expect(screen.getByRole("link", { name: "New person" })).toHaveAttribute(
      "href",
      "/console/people/new",
    );
    unmountOutside();
  });

  it("keeps views, search, filters, toolbarExtras, and preferencesError mounted when hideTable is true, hides table-only controls, closes Choose columns, preserves indeterminate selection, and never nests forms", async () => {
    setViewportWidth(1440);
    const onViewChange = vi.fn();
    const onSearchChange = vi.fn();
    const onRetryPreferences = vi.fn();

    function MapToggleHarness({ syncColumnsProp = false }: { syncColumnsProp?: boolean }) {
      const [mode, setMode] = useState<"list" | "map">("list");
      return (
        <IndexPage<DirectoryPerson, ViewKey>
          title="Moorings"
          storageKey="moorings-map-test"
          items={ALL_PEOPLE.slice(0, 5)}
          meta={{
            page: 1,
            pageSize: 25,
            total: 5,
            from: 1,
            to: 5,
            view: "all",
            sort: "name",
            dir: "asc",
            viewCounts: { all: 5, holders: 2, waiting: 1 },
          }}
          columns={COLUMNS}
          getRowId={(p) => p.id}
          selectable
          defaultSelectedIds={[ALL_PEOPLE[0].id]}
          views={VIEWS}
          activeView="all"
          onViewChange={onViewChange}
          searchValue="Harbor"
          onSearchChange={onSearchChange}
          filters={
            <form onSubmit={(e) => e.preventDefault()}>
              <select aria-label="Field filter" defaultValue="">
                <option value="">All fields</option>
              </select>
            </form>
          }
          toolbarExtras={
            <button
              type="button"
              onClick={() => setMode((m) => (m === "list" ? "map" : "list"))}
            >
              {mode === "list" ? "Switch to Map" : "Switch to List"}
            </button>
          }
          preferencesError="Could not load column choices."
          onRetryPreferences={onRetryPreferences}
          showColumnsChooser={syncColumnsProp ? mode === "list" : true}
          hideTable={mode === "map"}
        >
          {mode === "map" && <div data-testid="map-canvas">Harbor map</div>}
        </IndexPage>
      );
    }

    const { user, container, unmount } = renderWithProviders(<MapToggleHarness />, {
      route: "/console/moorings",
      path: "/console/moorings",
    });

    expect(await screen.findByRole("table", { name: "Moorings" })).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Pagination" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Comfortable" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Compact" })).toBeInTheDocument();

    const selectAllBefore = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(selectAllBefore.checked).toBe(false);
    expect(selectAllBefore.indeterminate).toBe(true);

    await user.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.getByRole("region", { name: "Choose columns" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Switch to Map" }));

    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();
    expect(screen.queryByText("1 selected")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Comfortable" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Compact" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Columns" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(screen.getByTestId("map-canvas")).toBeInTheDocument();

    // Controls stay mounted and interactive in Map mode.
    expect(screen.getByRole("tablist", { name: "Saved views" })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Search Moorings" })).toHaveValue("Harbor");
    expect(screen.getByRole("combobox", { name: "Field filter" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load column choices.");

    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetryPreferences).toHaveBeenCalledTimes(1);

    expect(container.querySelectorAll("form form")).toHaveLength(0);

    // Switch back to List cleanly: Choose columns stays closed and select-all stays indeterminate.
    await user.click(screen.getByRole("button", { name: "Switch to List" }));
    expect(screen.getByRole("table", { name: "Moorings" })).toBeInTheDocument();
    expect(screen.queryByTestId("map-canvas")).not.toBeInTheDocument();
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Comfortable" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Compact" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();

    const selectAllAfter = screen.getByRole("checkbox", {
      name: "Select every row on this page",
    }) as HTMLInputElement;
    expect(selectAllAfter.checked).toBe(false);
    expect(selectAllAfter.indeterminate).toBe(true);
    expect(container.querySelectorAll("form form")).toHaveLength(0);

    // Saved-view tabs remain interactive in Map mode too.
    await user.click(screen.getByRole("button", { name: "Switch to Map" }));
    await user.click(screen.getByRole("tab", { name: /Holders/ }));
    expect(onViewChange).toHaveBeenCalledWith("holders");
    unmount();

    // Also verify when caller toggles showColumnsChooser alongside hideTable.
    const { user: user2 } = renderWithProviders(<MapToggleHarness syncColumnsProp />, {
      route: "/console/moorings",
      path: "/console/moorings",
    });
    expect(await screen.findByRole("table", { name: "Moorings" })).toBeInTheDocument();
    await user2.click(screen.getByRole("button", { name: "Columns" }));
    expect(screen.getByRole("region", { name: "Choose columns" })).toBeInTheDocument();
    await user2.click(screen.getByRole("button", { name: "Switch to Map" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    await user2.click(screen.getByRole("button", { name: "Switch to List" }));
    expect(screen.queryByRole("region", { name: "Choose columns" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Columns" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
  });

  it("hides stale Total badge and pagination bar when a refetch fails with an error", async () => {
    setViewportWidth(1440);
    let failPage2 = true;

    server.use(
      http.get(`${API}/admin/people/directory`, ({ request }) => {
        const url = new URL(request.url);
        const page = Number(url.searchParams.get("page") ?? "1");
        if (page === 2 && failPage2) {
          return HttpResponse.json({ message: "Timeout loading page 2" }, { status: 500 });
        }
        const pageSize = 25;
        const start = (page - 1) * pageSize;
        const slice = ALL_PEOPLE.slice(start, start + pageSize);
        return HttpResponse.json({
          items: slice,
          meta: {
            page,
            pageSize,
            total: ALL_PEOPLE.length,
            from: start + 1,
            to: start + slice.length,
            view: "all",
            sort: "name",
            dir: "asc",
            viewCounts: { all: ALL_PEOPLE.length, holders: 29, waiting: 10 },
          },
        });
      }),
    );

    const { user } = renderWithProviders(<PeopleDirectoryHarness />, {
      route: "/console/people",
      path: "/console/people",
    });

    expect(await screen.findByLabelText("Total 58")).toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "Pagination" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Next" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Timeout loading page 2");
    expect(screen.queryByLabelText("Total 58")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Pagination" })).not.toBeInTheDocument();

    failPage2 = false;
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Showing 26–50 of 58")).toBeInTheDocument();
    expect(screen.getByLabelText("Total 58")).toBeInTheDocument();
  });
});
