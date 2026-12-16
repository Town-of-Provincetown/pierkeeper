import { fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import type { components } from "@harbor/core";
import { createBulkSelectionHandoff, readBulkSelectionHandoff } from "../lib/bulkSelection";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import BulkInspectionsPage from "./BulkInspectionsPage";

const route = "/console/moorings/log-inspections";
const endpoint = "*/api/v1/admin/moorings/inspections/bulk";
const report = "dddddddd-dddd-dddd-dddd-ddddddddddd1";
const town = "provincetown";
const row = (name: string) => within(screen.getByRole("row", { name }));
const shared = () => within(screen.getByRole("group", { name: "Shared defaults" }));

async function openReview(ids = ["a", "b", "c", "removed"], nowMs?: number) {
  const { locationState } = createBulkSelectionHandoff({
    directory: "moorings", action: "log_inspections", tenantSlug: town, selectedRowIds: ids,
    metaByRowId: { removed: { label: "M-4", tenure: "removed" }, other: { label: "Unselected" } },
    returnTo: "/console/moorings?page=2", fallbackReturnTo: "/console/moorings", nowMs,
  });
  const rendered = renderWithProviders(<></>, { route, town, state: locationState, routes: [
    { path: route, element: <BulkInspectionsPage /> },
    { path: "/console/moorings", element: <h1>Directory</h1> },
  ] });
  await screen.findByRole("heading", { name: "Log inspections" });
  return rendered;
}

afterEach(() => {
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

describe("Bulk inspections", () => {
  it("links to Moorings for an expired selection", async () => {
    await openReview(["a"], 1);
    expect(screen.getByRole("link")).toHaveAttribute("href", "/console/moorings");
  });

  it("blocks batches over 200", async () => {
    await openReview(Array.from({ length: 201 }, (_, index) => String(index)));
    expect(screen.getByText(/Review up to 200/)).toBeInTheDocument();
    expect(screen.getByText("Log 201 inspections")).toBeDisabled();
  });

  it("preserves overrides on a phone, resets on request and validates the remaining rows", async () => {
    const { user } = await openReview();
    vi.stubGlobal("innerWidth", 390);
    fireEvent(window, new Event("resize"));
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    expect(screen.getByText(/M-4 · Excluded/)).toBeInTheDocument();
    await user.selectOptions(row("b").getByLabelText("Result"), "fail");
    await user.selectOptions(shared().getByLabelText("Result"), "needs_work");
    expect(row("a").getByLabelText("Result")).toHaveValue("needs_work");
    expect(row("b").getByLabelText("Result")).toHaveValue("fail");
    await user.click(row("c").getByText("Remove row"));
    await user.click(screen.getByText("Apply defaults to 2 rows"));
    expect(row("b").getByLabelText("Result")).toHaveValue("needs_work");
    fireEvent.change(shared().getByLabelText("Inspection date"), { target: { value: "" } });
    await user.click(screen.getByText("Log 2 inspections"));
    expect(row("a").getByText("Enter the inspection date.")).toBeInTheDocument();
    expect(row("b").getByText("Enter the inspector name.")).toBeInTheDocument();
    expect(screen.queryByText("Confirm 2 inspections")).toBeNull();
  });

  it("locks saved rows, keeps failed edits and sends only corrected rows on retry", async () => {
    const posts: components["schemas"]["BulkMooringInspectionsRequest"][] = [];
    server.use(
      http.post("*/api/v1/documents", () => HttpResponse.json({ id: report })),
      http.post(endpoint, async ({ request }) => {
        posts.push(await request.json() as components["schemas"]["BulkMooringInspectionsRequest"]);
        return HttpResponse.json(posts.length === 1 ? {
          savedCount: 1, errorCount: 2, results: [
            { mooringId: "b", status: "error", field: "reportDocumentId", error: "Report denied" },
            { mooringId: "c", status: "error", field: "mooringId", error: "Mooring access denied" },
            { mooringId: "a", status: "saved" },
          ],
        } : { savedCount: 1, errorCount: 0, results: [{ mooringId: "b", status: "saved" }] });
      }),
    );
    const { user } = await openReview();
    await user.type(shared().getByLabelText("Inspector name"), "Dana");
    await user.type(row("b").getByLabelText("Notes"), "Replace chain");
    await user.upload(shared().getByLabelText(/Inspection report/), new File(["test"], "report.pdf", { type: "application/pdf" }));
    await shared().findByText("Clear report");
    await user.click(screen.getByText("Log 3 inspections"));
    expect(posts).toHaveLength(0);
    expect(row("b").getByLabelText("Notes")).toBeDisabled();
    await user.click(screen.getByText("Confirm 3 inspections"));
    expect(await screen.findByText(/a · Saved/)).toBeInTheDocument();
    expect(screen.queryByRole("row", { name: "a" })).toBeNull();
    expect(readBulkSelectionHandoff("log_inspections", town)?.selectedRowIds).toEqual(["b", "c"]);
    expect(posts[0].items.map((item) => item.mooringId)).toEqual(["a", "b", "c"]);
    for (const item of posts[0].items) {
      expect(item.reportDocumentId).toBe(report);
      expect(item.clearReportDocumentId).toBeUndefined();
    }
    expect(row("b").getByText(/reportDocumentId · Report denied/)).toBeInTheDocument();
    expect(row("b").getByLabelText("Notes")).toHaveValue("Replace chain");
    expect(row("c").getByText(/Mooring access denied/)).toBeInTheDocument();
    await user.click(row("c").getByText("Remove row"));
    await user.click(row("b").getByText("Clear report"));
    await user.click(screen.getByText("Retry 1 inspection"));
    await user.click(screen.getByText("Confirm 1 inspection"));
    await screen.findByText("Directory");
    expect(posts[1].items).toEqual([expect.objectContaining({
      mooringId: "b", clearReportDocumentId: true, notes: "Replace chain", inspectorName: "Dana",
    })]);
    expect(posts[1].items[0].reportDocumentId).toBeUndefined();
    expect(readBulkSelectionHandoff("log_inspections", town)).toBeNull();
  });

  it.each([403, 401])("isolates the review after HTTP %i", async (status) => {
    server.use(http.post(endpoint, () => HttpResponse.json({ message: "Denied" }, { status })));
    const { user } = await openReview(["a"]);
    await user.type(shared().getByLabelText("Inspector name"), "Dana");
    await user.click(screen.getByText("Log 1 inspection"));
    await user.click(screen.getByText("Confirm 1 inspection"));
    await screen.findByText("Access denied");
    expect(screen.getByRole("link")).toHaveAttribute("href", "/");
    expect(screen.queryByRole("table")).toBeNull();
  });
});
