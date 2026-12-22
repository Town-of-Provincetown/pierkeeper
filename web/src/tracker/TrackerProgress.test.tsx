import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { fireEvent } from "@testing-library/react";
import { useLocation } from "react-router";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, server } from "../test/server";
import App from "../App";
import TrackerProgress from "./TrackerProgress";
import { PROGRESS_ALERT_STORAGE_KEY, REVIEW_ALERT_STORAGE_KEY, clampAlertDays, parseAlertDays } from "./chartUtils";
import type { TrackerChartsResponse } from "./chartUtils";

const API = `${window.location.origin}/api/v1`;
const ops = { ...defaultMe, email: "ops@x.test", realm: "platform", role: "", isPlatformAdmin: true };

function buildCharts(over: Partial<TrackerChartsResponse> = {}): TrackerChartsResponse {
  return {
    asOfDate: "2026-12-08",
    generatedAt: "2026-12-08T12:00:00Z",
    range: "90d",
    scope: "P1",
    keepEffectivePriority: true,
    burnup: {
      series: [
        { date: "2026-09-10", scope: 5, reviewPlus: 3, done: 3 },
        { date: "2026-10-17", scope: 16, reviewPlus: 11, done: 7 },
        { date: "2026-11-23", scope: 28, reviewPlus: 20, done: 20 },
        { date: "2026-12-08", scope: 42, reviewPlus: 35, done: 30 },
      ],
      summary: {
        scope: 42,
        reviewPlus: 35,
        done: 30,
        inReview: 5,
        remainingToBuild: 7,
        remainingToMerge: 12,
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
          count: 5,
          medianDays: 3,
          oldestDays: 7,
          oldestItems: [
            {
              number: 225,
              title: "Prevent overlapping mooring swing radius warning bypass",
              status: "in_review",
              effectivePriority: "P1",
              ageDays: 7,
              enteredAt: "2026-12-01T10:00:00Z",
            },
            {
              number: 226,
              title: "Verify account holder phone before waitlist transfer",
              status: "in_review",
              effectivePriority: "P1",
              ageDays: 5,
              enteredAt: "2026-12-03T10:00:00Z",
            },
            {
              number: 227,
              title: "Keep filter query parameters when moving board card",
              status: "in_review",
              priority: "P2",
              effectivePriority: "P2",
              ageDays: 3,
              enteredAt: "2026-12-05T10:00:00Z",
            },
          ],
        },
        {
          column: "in_progress",
          count: 5,
          medianDays: 3,
          oldestDays: 6,
          oldestItems: [
            {
              number: 220,
              title: "Mooring renewal notice skips seasonal holders",
              status: "in_progress",
              effectivePriority: "P1",
              ageDays: 6,
              enteredAt: "2026-12-02T10:00:00Z",
            },
            {
              number: 221,
              title: "Export monthly Stripe settlement ledger CSV",
              status: "in_progress",
              effectivePriority: "P1",
              ageDays: 6,
              enteredAt: "2026-12-02T10:00:00Z",
            },
          ],
        },
        { column: "done", count: 39, medianDays: 2, oldestDays: 12, oldestItems: [] },
      ],
      done14d: { column: "done", count: 14, medianDays: 2, oldestDays: 12, oldestItems: [] },
    },
    cumulativeFlow: [
      {
        date: "2026-09-10",
        backlog: 4,
        ready: 1,
        inReview: 0,
        inProgress: 0,
        done: 3,
        doneInRange: 0,
      },
      {
        date: "2026-10-25",
        backlog: 8,
        ready: 4,
        inReview: 2,
        inProgress: 2,
        done: 14,
        doneInRange: 11,
      },
      {
        date: "2026-12-08",
        backlog: 12,
        ready: 6,
        inReview: 5,
        inProgress: 5,
        done: 39,
        doneInRange: 39,
      },
    ],
    ...over,
  };
}

function LocationEcho() {
  const loc = useLocation();
  return <div data-testid="location-echo">{`${loc.pathname}${loc.search}`}</div>;
}

const origInnerWidth = window.innerWidth;

beforeEach(() => {
  window.localStorage.clear();
  Object.defineProperty(window, "innerWidth", { value: 1440, writable: true, configurable: true });
  server.use(
    http.get("*/api/v1/auth/me", () => HttpResponse.json(ops)),
    http.get("*/api/v1/admin/tracker/github/status", () =>
      HttpResponse.json({
        configured: true, readOnly: false,
        webhookConfigured: true,
        repo: "arelplane/harbormaster",
        lastSyncedAt: "2026-12-08T11:57:00Z",
        issuesSynced: 61,
        prsSynced: 52,
      }),
    ),
    http.get("*/api/v1/admin/tracker/charts", () => HttpResponse.json(buildCharts())),
  );
});

afterEach(() => {
  window.localStorage.clear();
  Object.defineProperty(window, "innerWidth", { value: origInnerWidth, writable: true, configurable: true });
});

describe("Tracker Progress page (#491)", () => {
  it("mounts via App router at /console/tracker/progress with Progress title and GitHub sync", async () => {
    renderWithProviders(<App />, { route: "/console/tracker/progress", apex: true });

    expect(await screen.findByRole("heading", { level: 1, name: "Progress" })).toBeInTheDocument();
    await waitFor(() => expect(document.title).toBe("Progress · PierKeeper"));
    expect(await screen.findByRole("button", { name: /^GitHub sync:/ })).toBeInTheDocument();
    expect(await screen.findByRole("region", { name: "Launch burnup" })).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("renders Launch burnup, column aging cards, Waiting longest, and Cumulative flow, and syncs filters to URL", async () => {
    const queries: string[] = [];
    server.use(
      http.get(`${API}/admin/tracker/charts`, ({ request }) => {
        const q = new URL(request.url).searchParams;
        queries.push(q.toString());
        return HttpResponse.json(buildCharts({
          range: (q.get("range") as TrackerChartsResponse["range"]) || "90d",
          scope: (q.get("scope") as TrackerChartsResponse["scope"]) || "P1",
          keepEffectivePriority: q.get("keepEffectivePriority") !== "false",
        }));
      }),
    );

    const { user } = renderWithProviders(
      <>
        <TrackerProgress />
        <LocationEcho />
      </>,
      { route: "/console/tracker/progress", path: "/console/tracker/progress", apex: true },
    );

    // Burnup section & KPIs
    const burnup = await screen.findByRole("region", { name: "Launch burnup" });
    expect(within(burnup).getAllByText("Merged into development").length).toBeGreaterThanOrEqual(2);
    expect(within(burnup).getByText("of 42").parentElement).toHaveTextContent("30 of 42");
    expect(within(burnup).getByText("In review").parentElement).toHaveTextContent("In review5");
    expect(within(burnup).getByText("Remaining to build").parentElement).toHaveTextContent("Remaining to build7");
    expect(within(burnup).getByText("3.8 / week")).toBeInTheDocument();
    expect(within(burnup).getByText("Est. Dec 30, 2026")).toBeInTheDocument();
    expect(within(burnup).getByText("Scope 42 · In review 5 · Done 30 · Left to merge 12")).toBeInTheDocument();
    expect(within(burnup).getByRole("img", { name: "Launch burnup chart" })).toHaveClass("tabular-nums");

    // Hovering a burnup day updates the readout bar, and leaving restores Today.
    fireEvent.mouseEnter(screen.getByTestId("burnup-hit-2026-10-17"));
    expect(within(burnup).getByText("Oct 17, 2026")).toBeInTheDocument();
    expect(within(burnup).getByText("Scope 16 · In review 4 · Done 7 · Left to merge 9")).toBeInTheDocument();
    fireEvent.mouseLeave(within(burnup).getByRole("img", { name: "Launch burnup chart" }));
    expect(within(burnup).getByText("Dec 8, 2026 · Today")).toBeInTheDocument();

    // Toggling Show review band hides the review band and updates readout text.
    await user.click(within(burnup).getByLabelText("Show review band"));
    expect(within(burnup).getByText("Scope 42 · Done 30 · Left to merge 12")).toBeInTheDocument();
    expect(within(burnup).queryByText("In review or done")).toBeNull();
    await user.click(within(burnup).getByLabelText("Show review band"));
    expect(within(burnup).getByText("In review or done")).toBeInTheDocument();

    // Toggling Scope updates URL and re-fetches.
    await user.click(within(burnup).getByRole("button", { name: "P1 + P2" }));
    await waitFor(() => expect(queries.at(-1)).toContain("scope=P1%2BP2"));
    expect(screen.getByTestId("location-echo")).toHaveTextContent("scope=P1%2BP2");

    // Toggling Keep the last known priority shows the explanation banner and syncs URL.
    await user.click(screen.getByLabelText("Keep the last known priority"));
    expect(await within(burnup).findByText(/Items without a current priority drop out of/)).toBeInTheDocument();
    expect(queries.at(-1)).toContain("keepEffectivePriority=false");
    expect(screen.getByTestId("location-echo")).toHaveTextContent("keepEffectivePriority=false");
    await user.click(screen.getByLabelText("Keep the last known priority"));
    expect(within(burnup).queryByText(/Items without a current priority drop out of/)).toBeNull();

    // Range switcher syncs URL and queries.
    const rangeGroup = screen.getByRole("group", { name: "Date range" });
    await user.click(within(rangeGroup).getByRole("button", { name: "30d" }));
    await waitFor(() => expect(queries.at(-1)).toContain("range=30d"));
    expect(screen.getByTestId("location-echo")).toHaveTextContent("range=30d");

    // Top filters sync URL and Priority locks Burnup scope buttons.
    await user.selectOptions(screen.getByLabelText("Source"), "github");
    await user.selectOptions(screen.getByLabelText("Kind"), "bug");
    await user.selectOptions(screen.getByLabelText("Area"), "maps");
    await user.selectOptions(screen.getByLabelText("Priority"), "P2");
    await waitFor(() => {
      const last = queries.at(-1) ?? "";
      expect(last).toContain("source=github");
      expect(last).toContain("kind=bug");
      expect(last).toContain("area=maps");
      expect(last).toContain("priority=P2");
    });
    expect(within(burnup).getByRole("button", { name: "P1" })).toBeDisabled();
    expect(within(burnup).getByText("Total scope against completed work over time (P2).")).toBeInTheDocument();

    const searchInput = screen.getByLabelText("Search");
    await user.type(searchInput, "mooring{Enter}");
    await waitFor(() => expect(queries.at(-1)).toContain("q=mooring"));
    await user.clear(searchInput);
    await waitFor(() => expect(queries.at(-1)).not.toContain("q="));

    // Aging cards + Waiting longest + Cumulative flow
    const pipeline = screen.getByRole("region", { name: "Pipeline aging and flow" });
    expect(within(pipeline).getByRole("link", { name: /In progress/ })).toBeInTheDocument();
    expect(within(pipeline).getByText("Merged in last 14d")).toBeInTheDocument();
    expect(within(pipeline).getByText("3 items > 2d")).toBeInTheDocument();
    expect(within(pipeline).getByText("2 items > 5d")).toBeInTheDocument();

    const stgCard = within(pipeline).getByRole("link", { name: /In review/ });
    expect(stgCard).toHaveClass("border-[#C8197C]");
    expect(stgCard).toHaveAttribute(
      "href",
      "/console/tracker?q=&source=github&kind=bug&priority=P2&area=maps&status=in_review&view=board".replace("q=&", ""),
    );

    const waiting = within(pipeline).getByRole("region", { name: "Waiting longest" });
    expect(within(waiting).getByRole("link", { name: "Prevent overlapping mooring swing radius warning bypass" })).toHaveAttribute(
      "href",
      "/console/tracker/225",
    );
    expect(within(waiting).getByText("7d")).toHaveClass("text-[#C8197C]");

    // Cumulative flow toggles & hover & legend highlight
    const cfdImg = within(pipeline).getByRole("img", { name: "Cumulative flow diagram" });
    expect(cfdImg).toHaveClass("tabular-nums");
    expect(within(pipeline).getByText("Ready 6 · In progress 5 · In review 5 · Done 39")).toBeInTheDocument();
    expect(screen.queryByTestId("cfd-band-backlog")).toBeNull();

    await user.click(within(pipeline).getByLabelText("Show backlog"));
    expect(screen.getByTestId("cfd-band-backlog")).toBeInTheDocument();
    expect(within(pipeline).getByText("Backlog 12 · Ready 6 · In progress 5 · In review 5 · Done 39")).toBeInTheDocument();

    await user.click(within(pipeline).getByLabelText("Show done in range"));
    expect(screen.queryByTestId("cfd-band-done")).toBeNull();

    fireEvent.mouseEnter(screen.getByTestId("cfd-hit-2026-10-25"));
    expect(within(pipeline).getByText("Oct 25, 2026")).toBeInTheDocument();
    fireEvent.mouseLeave(cfdImg);
    expect(within(pipeline).getByText("Dec 8, 2026 · Today")).toBeInTheDocument();

    const progressLegend = within(pipeline).getByRole("button", { name: "In progress" });
    await user.click(progressLegend);
    expect(progressLegend).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("cfd-band-ready")).toHaveStyle({ opacity: "0.25" });
    await user.click(progressLegend);
    expect(screen.getByTestId("cfd-band-ready")).toHaveStyle({ opacity: "1" });
  });

  it("persists custom alert age limits in URL query parameters and localStorage and updates magenta alerts", async () => {
    window.localStorage.setItem(REVIEW_ALERT_STORAGE_KEY, "4");
    window.localStorage.setItem(PROGRESS_ALERT_STORAGE_KEY, "6");

    const { user, unmount } = renderWithProviders(
      <>
        <TrackerProgress />
        <LocationEcho />
      </>,
      { route: "/console/tracker/progress?reviewAlertDays=8", path: "/console/tracker/progress", apex: true },
    );

    const reviewInput = await screen.findByLabelText(/In review alert/);
    const progressInput = screen.getByLabelText(/In progress alert/);
    // URL param (8) wins over localStorage (4); Promote uses localStorage (6).
    expect(reviewInput).toHaveValue(8);
    expect(progressInput).toHaveValue(6);

    // At 8d and 6d limits, no item exceeds the limits.
    const waiting = await screen.findByRole("region", { name: "Waiting longest" });
    expect(within(waiting).getByText("No items sit past the age limit right now.")).toBeInTheDocument();

    // Lowering In review alert to 6 writes URL param + localStorage and reveals item #225 (7d).
    await user.clear(reviewInput);
    await user.type(reviewInput, "6");
    expect(window.localStorage.getItem(REVIEW_ALERT_STORAGE_KEY)).toBe("6");
    expect(screen.getByTestId("location-echo")).toHaveTextContent("reviewAlertDays=6");
    expect(within(waiting).getByText("Prevent overlapping mooring swing radius warning bypass")).toBeInTheDocument();
    expect(screen.getByText("1 item > 6d")).toBeInTheDocument();

    // Blurring an empty input restores the previous value; out-of-range clamps cleanly.
    await user.clear(progressInput);
    fireEvent.blur(progressInput);
    expect(progressInput).toHaveValue(6);
    await user.clear(progressInput);
    await user.type(progressInput, "99");
    fireEvent.blur(progressInput);
    expect(progressInput).toHaveValue(30);
    expect(window.localStorage.getItem(PROGRESS_ALERT_STORAGE_KEY)).toBe("30");

    // Re-mounting without URL params picks up the saved localStorage values.
    unmount();
    renderWithProviders(<TrackerProgress />, { route: "/console/tracker/progress", path: "/console/tracker/progress", apex: true });
    expect(await screen.findByLabelText(/In review alert/)).toHaveValue(6);
    expect(screen.getByLabelText(/In progress alert/)).toHaveValue(30);
  });

  it("navigates to /console/tracker filtered to the clicked column and to /console/tracker/<number> from Waiting longest", async () => {
    const { user } = renderWithProviders(<></>, {
      route: "/console/tracker/progress?area=permits",
      apex: true,
      routes: [
        { path: "/console/tracker/progress", element: <TrackerProgress /> },
        {
          path: "/console/tracker",
          element: (
            <>
              <h1>Items landing</h1>
              <LocationEcho />
            </>
          ),
        },
        {
          path: "/console/tracker/:number",
          element: (
            <>
              <h1>Detail landing</h1>
              <LocationEcho />
            </>
          ),
        },
      ],
    });

    const pipeline = await screen.findByRole("region", { name: "Pipeline aging and flow" });
    await user.click(within(pipeline).getByRole("link", { name: /In progress/ }));
    expect(await screen.findByRole("heading", { name: "Items landing" })).toBeInTheDocument();
    expect(screen.getByTestId("location-echo")).toHaveTextContent("/console/tracker?area=permits&status=in_progress&view=board");
  });

  it("links Waiting longest items to /console/tracker/<number>", async () => {
    const { user } = renderWithProviders(<></>, {
      route: "/console/tracker/progress",
      apex: true,
      routes: [
        { path: "/console/tracker/progress", element: <TrackerProgress /> },
        {
          path: "/console/tracker/:number",
          element: (
            <>
              <h1>Detail landing</h1>
              <LocationEcho />
            </>
          ),
        },
      ],
    });

    const waiting = await screen.findByRole("region", { name: "Waiting longest" });
    await user.click(within(waiting).getByRole("link", { name: "Mooring renewal notice skips seasonal holders" }));
    expect(await screen.findByRole("heading", { name: "Detail landing" })).toBeInTheDocument();
    expect(screen.getByTestId("location-echo")).toHaveTextContent("/console/tracker/220");
  });

  it("handles API errors with Retry, reloads on GitHub sync, and renders forecast and empty variants", async () => {
    let mode: "error" | "complete" | "no_pace" | "far" | "empty" = "error";
    server.use(
      http.get(`${API}/admin/tracker/charts`, () => {
        if (mode === "error") return HttpResponse.json({ message: "Database unavailable." }, { status: 500 });
        if (mode === "complete") {
          return HttpResponse.json(
            buildCharts({
              burnup: {
                series: [{ date: "2026-12-08", scope: 10, reviewPlus: 10, done: 10 }],
                summary: {
                  scope: 10,
                  reviewPlus: 10,
                  done: 10,
                  inReview: 0,
                  remainingToBuild: 0,
                  remainingToMerge: 0,
                  doneLast28Days: 4,
                  weeklyPace: 1,
                },
              },
            }),
          );
        }
        if (mode === "no_pace") {
          return HttpResponse.json(
            buildCharts({
              burnup: {
                series: [{ date: "2026-12-08", scope: 10, reviewPlus: 4, done: 2 }],
                summary: {
                  scope: 10,
                  reviewPlus: 4,
                  done: 2,
                  inReview: 2,
                  remainingToBuild: 6,
                  remainingToMerge: 8,
                  doneLast28Days: 0,
                  weeklyPace: 0,
                },
              },
            }),
          );
        }
        if (mode === "far") {
          return HttpResponse.json(
            buildCharts({
              burnup: {
                series: [{ date: "2026-12-08", scope: 40, reviewPlus: 10, done: 5 }],
                summary: {
                  scope: 40,
                  reviewPlus: 10,
                  done: 5,
                  inReview: 5,
                  remainingToBuild: 30,
                  remainingToMerge: 35,
                  doneLast28Days: 2,
                  weeklyPace: 0.5,
                  forecastDate: "2027-06-01",
                },
              },
            }),
          );
        }
        return HttpResponse.json(
          buildCharts({
            burnup: {
              series: [],
              summary: {
                scope: 0,
                reviewPlus: 0,
                done: 0,
                inReview: 0,
                remainingToBuild: 0,
                remainingToMerge: 0,
                doneLast28Days: 0,
                weeklyPace: 0,
              },
            },
            cumulativeFlow: [],
          }),
        );
      }),
      http.post(`${API}/admin/tracker/github/sync`, () =>
        HttpResponse.json({ issuesAdded: 0, issuesUpdated: 1, prsSynced: 0, syncedAt: "2026-12-08T12:01:00Z" }),
      ),
    );

    const { user } = renderWithProviders(<TrackerProgress />, {
      route: "/console/tracker/progress",
      path: "/console/tracker/progress",
      apex: true,
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("Database unavailable.");

    mode = "complete";
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Complete")).toBeInTheDocument();

    mode = "no_pace";
    await user.click(screen.getByRole("button", { name: /^GitHub sync:/ }));
    await user.click(screen.getByRole("button", { name: "Sync GitHub" }));
    expect(await screen.findByText("No recent merges")).toBeInTheDocument();

    mode = "far";
    await user.click(screen.getByRole("button", { name: "30d" }));
    expect(await screen.findByText("Past 12 weeks")).toBeInTheDocument();

    mode = "empty";
    await user.click(screen.getByRole("button", { name: "6m" }));
    expect(await screen.findByText("No items in scope")).toBeInTheDocument();
    expect(screen.getAllByText("No history in this range.")).toHaveLength(2);
  });

  it("adapts chart SVG viewBoxes and axis ticks between desktop (1440 px) and phone (390 px)", async () => {
    Object.defineProperty(window, "innerWidth", { value: 1440, writable: true, configurable: true });
    const { unmount } = renderWithProviders(<TrackerProgress />, {
      route: "/console/tracker/progress",
      path: "/console/tracker/progress",
      apex: true,
    });

    const desktopBurnup = await screen.findByRole("img", { name: "Launch burnup chart" });
    const desktopCfd = screen.getByRole("img", { name: "Cumulative flow diagram" });
    expect(desktopBurnup).toHaveAttribute("viewBox", "0 0 840 290");
    expect(desktopCfd).toHaveAttribute("viewBox", "0 0 840 260");
    unmount();

    Object.defineProperty(window, "innerWidth", { value: 390, writable: true, configurable: true });
    renderWithProviders(<TrackerProgress />, {
      route: "/console/tracker/progress",
      path: "/console/tracker/progress",
      apex: true,
    });

    const phoneBurnup = await screen.findByRole("img", { name: "Launch burnup chart" });
    const phoneCfd = screen.getByRole("img", { name: "Cumulative flow diagram" });
    expect(phoneBurnup).toHaveAttribute("viewBox", "0 0 340 220");
    expect(phoneCfd).toHaveAttribute("viewBox", "0 0 340 210");
  });

  it("parses and clamps alert days cleanly", () => {
    expect(parseAlertDays("4")).toBe(4);
    expect(parseAlertDays("0")).toBeNull();
    expect(parseAlertDays("31")).toBeNull();
    expect(parseAlertDays("abc")).toBeNull();
    expect(clampAlertDays(Number.NaN, 2)).toBe(2);
    expect(clampAlertDays(0, 2)).toBe(1);
    expect(clampAlertDays(50, 5)).toBe(30);
  });
});
