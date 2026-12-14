import { createElement } from "react";
import { describe, it, expect, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { Link, useLocation, useNavigate } from "react-router";
import { server } from "../test/server";
import { renderWithProviders } from "../test/renderWithProviders";
import { useListDetail } from "./useListDetail";
import {
  applyIndexUrlPatch,
  buildIndexSearchParams,
  createAbortableRequestManager,
  DirectoryRequestError,
  parseIndexUrlState,
  resolveReturnTo,
  serializeIndexUrlState,
  toDirectoryApiQuery,
  useAbortableDirectoryFetch,
  useIndexUrlState,
  withReturnTo,
  type IndexUrlConfig,
} from "./indexUrlState";

const DIRECTORY_CONFIG: IndexUrlConfig<
  "all" | "holders" | "waiting",
  "name" | "balance" | "createdAt",
  "status" | "tag"
> = {
  views: ["all", "holders", "waiting"],
  defaultView: "all",
  sorts: {
    name: { defaultDir: "asc" },
    balance: { defaultDir: "desc" },
    createdAt: { defaultDir: "desc" },
  },
  defaultSort: "name",
  defaultDir: "asc",
  filters: {
    status: { values: ["active", "waitlisted", "no_account"] },
    tag: { values: ["commercial", "resident", "priority"], multi: true },
  },
  scopeParam: "tab",
  scopes: ["people", "organizations"],
  defaultScope: "people",
};

describe("indexUrlState pure helpers", () => {
  it("parses empty URLs to defaults and drops redundant defaults on serialize", () => {
    const parsed = parseIndexUrlState("", DIRECTORY_CONFIG);
    expect(parsed).toEqual({
      q: "",
      view: "all",
      filters: {},
      sort: "name",
      dir: "asc",
      page: 1,
      scope: "people",
    });

    expect(serializeIndexUrlState(parsed, DIRECTORY_CONFIG)).toBe("");

    // Explicit redundant defaults in input URL also serialize to "".
    const redundant = parseIndexUrlState(
      "?q=%20%20&view=all&sort=name&dir=asc&page=1&tab=people",
      DIRECTORY_CONFIG,
    );
    expect(redundant).toEqual(parsed);
    expect(serializeIndexUrlState(redundant, DIRECTORY_CONFIG)).toBe("");
  });

  it("parses and canonicalizes single/multi filters, sort directions, scope, and page", () => {
    const parsed = parseIndexUrlState(
      "?view=waiting&q=Maria&status=active&tag=priority,commercial&tag=commercial&sort=balance&dir=asc&page=3&tab=organizations",
      DIRECTORY_CONFIG,
    );

    expect(parsed).toEqual({
      q: "Maria",
      view: "waiting",
      filters: {
        status: "active",
        tag: ["commercial", "priority"],
      },
      sort: "balance",
      dir: "asc",
      page: 3,
      scope: "organizations",
    });

    // Canonical order and deduplication of multi-value filter params.
    expect(serializeIndexUrlState(parsed, DIRECTORY_CONFIG)).toBe(
      "?tab=organizations&q=Maria&view=waiting&status=active&tag=commercial&tag=priority&sort=balance&dir=asc&page=3",
    );

    // Default dir for balance ("desc") is dropped when canonicalized.
    const defaultBalanceDir = parseIndexUrlState("?sort=balance&dir=desc", DIRECTORY_CONFIG);
    expect(defaultBalanceDir.dir).toBe("desc");
    expect(serializeIndexUrlState(defaultBalanceDir, DIRECTORY_CONFIG)).toBe("?sort=balance");
  });

  it("falls back safely for malformed or unknown view, sort, dir, page, scope, and filter values", () => {
    const cases = [
      "?page=0&view=unknown&sort=hacked&dir=sideways&status=bogus&tag=unknown&tab=nope",
      "?page=-4&view=&sort=&dir=ASC&status=&tag=,",
      "?page=NaN",
      "?page=1.5",
      "?page=2abc",
      "?page=9999999",
    ];

    for (const search of cases) {
      const state = parseIndexUrlState(search, DIRECTORY_CONFIG);
      expect(state).toEqual({
        q: "",
        view: "all",
        filters: {},
        sort: "name",
        dir: "asc",
        page: 1,
        scope: "people",
      });
    }

    // Mix of valid and invalid multi-filter values keeps only allowlisted ones.
    const mixed = parseIndexUrlState(
      "?tag=bogus&tag=resident&page=2",
      DIRECTORY_CONFIG,
    );
    expect(mixed.filters).toEqual({ tag: ["resident"] });
    expect(mixed.page).toBe(2);

    // Extremely long q is bounded safely.
    const longQ = "a".repeat(250);
    const bounded = parseIndexUrlState(`?q=${longQ}`, DIRECTORY_CONFIG);
    expect(bounded.q).toHaveLength(200);
  });

  it("resets page to 1 when q, view, filters, sort, dir, or scope change", () => {
    const page3 = parseIndexUrlState("?view=holders&page=3", DIRECTORY_CONFIG);
    expect(page3.page).toBe(3);

    expect(applyIndexUrlPatch(page3, { q: "costa" }, DIRECTORY_CONFIG).page).toBe(1);
    expect(applyIndexUrlPatch(page3, { view: "waiting" }, DIRECTORY_CONFIG).page).toBe(1);
    expect(applyIndexUrlPatch(page3, { filters: { status: "active" } }, DIRECTORY_CONFIG).page).toBe(1);
    expect(applyIndexUrlPatch(page3, { sort: "balance" }, DIRECTORY_CONFIG)).toMatchObject({
      sort: "balance",
      dir: "desc",
      page: 1,
    });
    expect(applyIndexUrlPatch(page3, { dir: "desc" }, DIRECTORY_CONFIG).page).toBe(1);
    expect(applyIndexUrlPatch(page3, { scope: "organizations" }, DIRECTORY_CONFIG).page).toBe(1);

    // Even if caller passes page: 4 alongside a filter change, page still resets to 1.
    expect(
      applyIndexUrlPatch(page3, { q: "costa", page: 4 }, DIRECTORY_CONFIG).page,
    ).toBe(1);

    // Updating only page preserves criteria and updates page.
    expect(applyIndexUrlPatch(page3, { page: 5 }, DIRECTORY_CONFIG)).toMatchObject({
      view: "holders",
      page: 5,
    });
  });

  it("preserves unrelated supported query params while canonicalizing owned params", () => {
    const existing = "?view=all&page=1&returnTo=%2Fconsole&highlight=p-9";
    const nextState = parseIndexUrlState("?view=waiting&page=2", DIRECTORY_CONFIG);
    const params = buildIndexSearchParams(nextState, DIRECTORY_CONFIG, existing);
    expect(params.get("returnTo")).toBe("/console");
    expect(params.get("highlight")).toBe("p-9");
    expect(params.get("view")).toBe("waiting");
    expect(params.get("page")).toBe("2");
  });

  it("formats clean API query objects and safe returnTo URLs", () => {
    const state = parseIndexUrlState(
      "?q=%20Maria%20&view=holders&status=active&tag=priority&sort=balance&page=2",
      DIRECTORY_CONFIG,
    );
    expect(toDirectoryApiQuery(state, { pageSize: 25 })).toEqual({
      page: 2,
      pageSize: 25,
      view: "holders",
      sort: "balance",
      dir: "desc",
      q: "Maria",
      status: "active",
      tag: ["priority"],
    });

    const detailHref = withReturnTo("/console/people/p-1?focus=notes#activity", "/console/people?view=holders&page=2");
    expect(detailHref).toBe(
      "/console/people/p-1?focus=notes&returnTo=%2Fconsole%2Fpeople%3Fview%3Dholders%26page%3D2#activity",
    );
    expect(
      resolveReturnTo({
        searchParams: new URLSearchParams(detailHref.split("#")[0].split("?")[1]),
        fallback: "/console/people",
      }),
    ).toBe("/console/people?view=holders&page=2");

    // Reject open redirects (protocol-relative, external, backslash) and prefer safe state fallback.
    expect(withReturnTo("/console/people/p-1", "//evil.example")).toBe("/console/people/p-1");
    expect(withReturnTo("/console/people/p-1", "/\\evil.example")).toBe("/console/people/p-1");
    expect(
      resolveReturnTo({
        searchParams: "?returnTo=https%3A%2F%2Fevil.example",
        state: { from: "//evil.example" },
        fallback: "/console/people",
      }),
    ).toBe("/console/people");
    expect(
      resolveReturnTo({
        searchParams: "?returnTo=%2F%5Cevil.example",
        state: { returnTo: "/console/people?page=4" },
        fallback: "/console/people",
      }),
    ).toBe("/console/people?page=4");
  });
});

describe("useIndexUrlState + useAbortableDirectoryFetch integration", () => {
  it("supports Back, Forward, reload, detail-page return (useListDetail), and stale-response cancellation", async () => {
    const API = `${window.location.origin}/provincetown/api/v1`;
    const controllers: AbortController[] = [];

    server.use(
      http.get(`${API}/admin/test-directory`, async ({ request }) => {
        const url = new URL(request.url);
        const q = url.searchParams.get("q") ?? "";
        const view = url.searchParams.get("view") ?? "all";
        const page = Number(url.searchParams.get("page") ?? "1");

        // Delay "slow" longer than "fast" to prove out-of-order response is cancelled/ignored.
        if (q === "slow") {
          await new Promise<void>((resolve) => {
            const timer = setTimeout(resolve, 120);
            request.signal.addEventListener("abort", () => {
              clearTimeout(timer);
              resolve();
            });
          });
        }

        return HttpResponse.json({
          label: `${view}|${q}|p${page}`,
        });
      }),
    );

    function ListView() {
      const location = useLocation();
      const navigate = useNavigate();
      const urlState = useIndexUrlState(DIRECTORY_CONFIG);
      const query = toDirectoryApiQuery(urlState.state);
      const { data, loading } = useAbortableDirectoryFetch(
        async (qObj, signal) => {
          const tracker = new AbortController();
          controllers.push(tracker);
          signal.addEventListener("abort", () => tracker.abort());
          const qs = new URLSearchParams();
          for (const [k, v] of Object.entries(qObj)) {
            if (Array.isArray(v)) v.forEach((item) => qs.append(k, item));
            else qs.set(k, String(v));
          }
          const res = await fetch(`${API}/admin/test-directory?${qs.toString()}`, { signal });
          if (!res.ok) throw new DirectoryRequestError("Failed", res.status);
          return (await res.json()) as { label: string };
        },
        query,
      );

      return createElement(
        "div",
        null,
        createElement("div", { "data-testid": "url" }, location.pathname + location.search),
        createElement("div", { "data-testid": "result" }, loading ? "loading" : (data?.label ?? "none")),
        createElement(
          "button",
          { type: "button", onClick: () => urlState.setView("waiting") },
          "View waiting",
        ),
        createElement(
          "button",
          { type: "button", onClick: () => urlState.setPage(2) },
          "Page 2",
        ),
        createElement(
          "button",
          { type: "button", onClick: () => urlState.setQuery("slow", { replace: false }) },
          "Query slow",
        ),
        createElement(
          "button",
          { type: "button", onClick: () => urlState.setQuery("fast", { replace: false }) },
          "Query fast",
        ),
        createElement(
          "button",
          { type: "button", onClick: () => navigate(-1) },
          "History Back",
        ),
        createElement(
          "button",
          { type: "button", onClick: () => navigate(1) },
          "History Forward",
        ),
        createElement(
          Link,
          { to: urlState.getDetailHref("/console/items/item-42") },
          "Open item 42",
        ),
      );
    }

    function DetailView() {
      const { key } = useListDetail("/console/items", "id");
      const location = useLocation();
      const navigate = useNavigate();
      const backHref = resolveReturnTo({
        searchParams: location.search,
        state: location.state,
        fallback: "/console/items",
      });
      return createElement(
        "div",
        null,
        createElement("div", { "data-testid": "detail-key" }, key),
        createElement(
          "button",
          { type: "button", onClick: () => navigate(backHref) },
          "Return to list",
        ),
      );
    }

    // 1. Simulate reload directly at a bookmarked URL with an unrelated preserved query param.
    const { user } = renderWithProviders(createElement("div"), {
      route: "/console/items?view=holders&page=2&keep=yes",
      routes: [
        { path: "/console/items", element: createElement(ListView) },
        { path: "/console/items/:id", element: createElement(DetailView) },
      ],
    });

    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("holders||p2"));
    expect(screen.getByTestId("url")).toHaveTextContent("/console/items?view=holders&page=2&keep=yes");

    // 2. Switching view resets page=1 while keeping unrelated `keep=yes`.
    await user.click(screen.getByRole("button", { name: "View waiting" }));
    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting||p1"));
    expect(screen.getByTestId("url")).toHaveTextContent("/console/items?keep=yes&view=waiting");

    // 3. Go to page 2, then open detail page and return via resolveReturnTo.
    await user.click(screen.getByRole("button", { name: "Page 2" }));
    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting||p2"));

    await user.click(screen.getByRole("link", { name: "Open item 42" }));
    expect(await screen.findByTestId("detail-key")).toHaveTextContent("item-42");

    await user.click(screen.getByRole("button", { name: "Return to list" }));
    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting||p2"));
    expect(screen.getByTestId("url")).toHaveTextContent("/console/items?keep=yes&view=waiting&page=2");

    // 4. Stale-response cancellation: start slow request, then immediately supersede with fast request.
    await user.click(screen.getByRole("button", { name: "Query slow" }));
    await user.click(screen.getByRole("button", { name: "Query fast" }));

    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting|fast|p1"));
    // Wait longer than the slow request's 120ms timer to prove it never overwrites "fast".
    await act(async () => {
      await new Promise((r) => setTimeout(r, 150));
    });
    expect(screen.getByTestId("result")).toHaveTextContent("waiting|fast|p1");
    expect(controllers.some((c) => c.signal.aborted)).toBe(true);

    // 5. Browser Back and Forward restore previous route state.
    await user.click(screen.getByRole("button", { name: "History Back" }));
    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting|slow|p1"));

    await user.click(screen.getByRole("button", { name: "History Forward" }));
    await waitFor(() => expect(screen.getByTestId("result")).toHaveTextContent("waiting|fast|p1"));
  });

  it("handles out-of-order promise resolution even if a transport ignores AbortSignal", async () => {
    const manager = createAbortableRequestManager();
    const first = manager.start();
    const second = manager.start();

    expect(first.signal.aborted).toBe(true);
    expect(first.isCurrent()).toBe(false);
    expect(second.signal.aborted).toBe(false);
    expect(second.isCurrent()).toBe(true);

    // Late resolution for first must be ignored via isCurrent().
    let applied: string | null = null;
    await Promise.resolve("stale").then((v) => {
      if (first.isCurrent()) applied = v;
    });
    await Promise.resolve("fresh").then((v) => {
      if (second.isCurrent()) applied = v;
    });
    expect(applied).toBe("fresh");

    const errorSpy = vi.fn();
    expect(new DirectoryRequestError("Forbidden", 403).status).toBe(403);
    expect(errorSpy).not.toHaveBeenCalled();
  });

  it("supports setFilter, clearFilters, setScope, reset, and 403 vs retryable error handling", async () => {
    const API = `${window.location.origin}/provincetown/api/v1`;
    let mode: "ok" | "403" | "500" = "403";

    server.use(
      http.get(`${API}/admin/test-errors`, () => {
        if (mode === "403") return HttpResponse.json({ message: "Forbidden" }, { status: 403 });
        if (mode === "500") return HttpResponse.json({ message: "Boom" }, { status: 500 });
        return HttpResponse.json({ ok: true });
      }),
    );

    function Harness() {
      const location = useLocation();
      const urlState = useIndexUrlState(DIRECTORY_CONFIG);
      const res = useAbortableDirectoryFetch(
        async (_q, signal) => {
          const r = await fetch(`${API}/admin/test-errors`, { signal });
          if (!r.ok) throw new DirectoryRequestError(r.status === 403 ? "Forbidden" : "Boom", r.status);
          return (await r.json()) as { ok: boolean };
        },
        urlState.state,
      );
      return createElement(
        "div",
        null,
        createElement("div", { "data-testid": "qs" }, location.search || "empty"),
        createElement("div", { "data-testid": "status" }, res.forbidden ? "forbidden" : (res.error ?? (res.data?.ok ? "ok" : "loading"))),
        createElement("button", { type: "button", onClick: () => urlState.setScope("organizations") }, "Org scope"),
        createElement("button", { type: "button", onClick: () => urlState.setFilter("tag", ["commercial", "resident"]) }, "Set tags"),
        createElement("button", { type: "button", onClick: () => urlState.clearFilters() }, "Clear filters"),
        createElement("button", { type: "button", onClick: () => urlState.reset() }, "Reset all"),
        createElement("button", { type: "button", onClick: () => res.retry() }, "Retry fetch"),
      );
    }

    const { user } = renderWithProviders(createElement(Harness), {
      route: "/console/items?view=holders&page=3",
      path: "/console/items",
    });

    await waitFor(() => expect(screen.getByTestId("status")).toHaveTextContent("forbidden"));

    mode = "500";
    await user.click(screen.getByRole("button", { name: "Org scope" }));
    expect(screen.getByTestId("qs")).toHaveTextContent("?tab=organizations&view=holders");
    await waitFor(() => expect(screen.getByTestId("status")).toHaveTextContent("Boom"));

    await user.click(screen.getByRole("button", { name: "Set tags" }));
    expect(screen.getByTestId("qs")).toHaveTextContent("?tab=organizations&view=holders&tag=commercial&tag=resident");

    await user.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(screen.getByTestId("qs")).toHaveTextContent("?tab=organizations&view=holders");

    mode = "ok";
    await user.click(screen.getByRole("button", { name: "Retry fetch" }));
    await waitFor(() => expect(screen.getByTestId("status")).toHaveTextContent("ok"));

    await user.click(screen.getByRole("button", { name: "Reset all" }));
    expect(screen.getByTestId("qs")).toHaveTextContent("empty");
  });
});
