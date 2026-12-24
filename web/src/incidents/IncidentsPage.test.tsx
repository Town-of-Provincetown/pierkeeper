import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import IncidentsPage from "./IncidentsPage";
import type { IncidentSummary, SharedIncidentReportSummary } from "./types";

const base: IncidentSummary = {
  id: "inc-1",
  incidentNumber: "INC-2026-001",
  title: "Loose float at the pier",
  incidentType: "mooring",
  status: "draft",
  occurredAt: "2026-12-10T10:00:00Z",
  locationText: "Float A",
  responsibleName: "Test Admin",
  entryCount: 2,
  reportCount: 0,
  activeShareCount: 0,
  createdByName: "Test Admin",
  createdAt: "2026-12-10T10:00:00Z",
  updatedAt: "2026-12-10T10:00:00Z",
};
const incidents: IncidentSummary[] = [
  base,
  { ...base, id: "inc-2", incidentNumber: "INC-2026-002", title: "Fuel on the water", incidentType: "environmental", status: "filed", occurredAt: "2026-12-12T10:00:00Z", reportCount: 1, activeShareCount: 1 },
  { ...base, id: "inc-3", incidentNumber: "INC-2026-003", title: "Skiff aground", incidentType: "grounding", occurredAt: "2026-12-11T10:00:00Z", locationText: "" },
];

function mount(list: IncidentSummary[], route = "/console/incidents") {
  const queries: URLSearchParams[] = [];
  server.use(
    http.get("*/api/v1/admin/incidents", ({ request }) => {
      const params = new URL(request.url).searchParams;
      queries.push(params);
      const type = params.get("incidentType");
      const q = params.get("q")?.toLowerCase();
      return HttpResponse.json(
        list.filter((i) => (!type || i.incidentType === type) && (!q || i.title.toLowerCase().includes(q))),
      );
    }),
  );
  return { queries, ...renderWithProviders(<IncidentsPage />, { route }) };
}

const width = window.innerWidth;
afterEach(() => {
  window.innerWidth = width;
});

describe("Incidents list", () => {
  it("shows the newest incident first, with a count on each status tab", async () => {
    const { user } = mount(incidents);
    const table = await screen.findByRole("table", { name: "Incidents" });
    const titles = () => within(table).getAllByRole("link").map((a) => a.textContent);
    expect(titles()).toEqual(["Fuel on the water", "Skiff aground", "Loose float at the pier"]);
    expect(screen.getByRole("tab", { name: /^All\s*3$/ })).toHaveAttribute("aria-selected", "true");
    expect(within(table).getByText("1 (1 shared)")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^Draft\s*2$/ }));
    expect(titles()).toEqual(["Skiff aground", "Loose float at the pier"]);
    await user.click(screen.getByRole("tab", { name: /^Filed\s*1$/ }));
    expect(titles()).toEqual(["Fuel on the water"]);
  });

  it("shows one Kanban column for each status, and the search and the type filter still apply", async () => {
    const { user, queries } = mount(incidents, "/console/incidents?view=filed");
    await screen.findByRole("table", { name: "Incidents" });
    await user.click(screen.getByRole("button", { name: "Kanban" }));

    const board = screen.getByRole("region", { name: "Incidents by status" });
    expect(within(board).getAllByRole("heading").map((h) => h.textContent)).toEqual(["Draft2", "Filed1"]);
    expect(within(within(board).getByRole("list", { name: "Draft" })).getAllByRole("listitem")).toHaveLength(2);
    expect(within(board).getByRole("link", { name: /Fuel on the water/ })).toHaveAttribute(
      "href",
      expect.stringContaining("/console/incidents/inc-2"),
    );
    expect(screen.queryByRole("table")).toBeNull();
    expect(screen.queryByRole("tab")).toBeNull();

    await user.selectOptions(screen.getByLabelText("Filter incident type"), "grounding");
    await waitFor(() => expect(within(board).queryByText("Fuel on the water")).toBeNull());
    expect(within(board).getByText("None")).toBeInTheDocument();
    expect(queries.at(-1)?.get("incidentType")).toBe("grounding");

    await user.click(screen.getByRole("button", { name: "List" }));
    expect(screen.getByRole("tab", { name: /^Filed\s*0$/ })).toHaveAttribute("aria-selected", "true");
  });

  it("shows a load error with Retry, and tells staff how to start when there is no incident", async () => {
    let fail = true;
    server.use(
      http.get("*/api/v1/admin/incidents", () =>
        fail ? HttpResponse.json({ message: "Incidents are not available." }, { status: 500 }) : HttpResponse.json([]),
      ),
    );
    const { user } = renderWithProviders(<IncidentsPage />, { route: "/console/incidents" });
    expect(await screen.findByText("Incidents are not available.")).toBeInTheDocument();
    fail = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No incidents yet.")).toBeInTheDocument();
    expect(screen.getByText(/to start an incident from them/)).toBeInTheDocument();
  });

  it("says when the server has more incidents than the list shows", async () => {
    const many = Array.from({ length: 200 }, (_, i) => ({ ...base, id: `inc-${i}`, incidentNumber: `INC-${i}` }));
    const { queries } = mount(many);
    expect(await screen.findByText(/shows the 200 newest incidents/)).toBeInTheDocument();
    expect(screen.getByText("Showing 1–25 of 200")).toBeInTheDocument();
    expect(queries[0].get("limit")).toBe("200");
  });

  it("shows cards on a phone", async () => {
    window.innerWidth = 390;
    mount(incidents);
    const list = await screen.findByRole("list", { name: "Incidents" });
    expect(within(list).getByRole("link", { name: /INC-2026-001.*Draft.*Loose float at the pier/ })).toBeInTheDocument();
  });

  it("searches and filters the reports that another Authority shared", async () => {
    const shared: SharedIncidentReportSummary = {
      shareId: "sh-1",
      originatingTenantId: "t-2",
      originatingTenantSlug: "wellfleet",
      originatingTenantName: "Wellfleet",
      incidentId: "inc-9",
      reportId: "r-9",
      incidentNumber: "INC-2026-009",
      versionNumber: 2,
      reportKind: "initial",
      title: "Shoal in the channel",
      incidentType: "navigation",
      occurredAt: "2026-12-01T10:00:00Z",
      locationText: "",
      approvedByName: "Other Admin",
      approvedAt: "2026-12-02T10:00:00Z",
      note: "For awareness",
      selectedAttachmentCount: 1,
    };
    server.use(
      http.get("*/api/v1/admin/incidents/shared", () =>
        HttpResponse.json([shared, { ...shared, shareId: "sh-2", title: "Lost anchor", incidentType: "other" }]),
      ),
    );
    const { user } = renderWithProviders(<IncidentsPage />, { route: "/console/incidents?tab=shared" });
    expect(await screen.findByText("Shoal in the channel")).toBeInTheDocument();
    expect(screen.getAllByText("INC-2026-009 · v2")).toHaveLength(2);
    await user.selectOptions(screen.getByLabelText("Filter incident type"), "other");
    expect(screen.queryByText("Shoal in the channel")).toBeNull();
    expect(screen.getByRole("link", { name: "Lost anchor" })).toHaveAttribute("href", expect.stringContaining("/shared/sh-2"));
    await user.type(screen.getByLabelText("Search shared reports"), "zzz");
    expect(screen.getByText("No shared reports match these filters.")).toBeInTheDocument();
  });
});
