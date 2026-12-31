import { http, HttpResponse } from "msw";
import { beforeEach, describe, expect, it } from "vitest";
import { server } from "../test/server";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { diagram, platformDiagram, type PlatformSchemaCounts, type SchemaCounts } from "./diagram";
import SchemaPage from "./SchemaPage";

const COUNTS: SchemaCounts = {
  people: 1204, admins: 1, customers: 1203, organizations: 0, moorings: 412, areas: 9, vessels: 388, patons: 6,
  vesselTypes: 5, permitTypes: 7, products: 2, applicationsInReview: 12, waitlistPlaces: 40, activePermits: 301,
  sales: 18, chargesOwed: 25, openInvoices: 1, payments: 290, inspections: 77, logEntries: 96, messages: 33, notices: 4,
};
const countsUrl = "*/api/v1/admin/schema/counts";
beforeEach(() => server.use(http.get(countsUrl, () => HttpResponse.json(COUNTS))));

const mount = async (route = "/console/schema") => {
  const view = renderWithProviders(<SchemaPage />, { route, path: "/console/schema" });
  await screen.findByRole("heading", { name: "Schema" });
  return view;
};

describe("Schema page of the platform", () => {
  it("shows the records of all authorities and the parts that only Superusers have", async () => {
    const all: PlatformSchemaCounts = {
      ...COUNTS, people: 5000, authorities: 3, superusers: 2, trackerItems: 860, complianceProviders: 9, complianceDevices: 4, researchSources: 120, researchLogos: 1,
    };
    server.use(http.get("*/api/v1/admin/platform/schema/counts", () => HttpResponse.json(all)));
    const { user } = renderWithProviders(<SchemaPage platform />, { route: "/console/platform/schema", path: "/console/platform/schema", apex: true });
    await screen.findByRole("heading", { name: "Platform schema" });
    expect(screen.getByText(/with the records of all Authorities/)).toBeInTheDocument();
    const drawing = screen.getByRole("group", { name: /Diagram/ });
    expect(await within(drawing).findByRole("button", { name: "Authority: 3 Authorities" })).toBeInTheDocument();
    for (const name of ["Person: 5,000 people, 2 Superusers", "Tracker item: 860 items", "Compliance: 9 providers, 4 devices", "Research: 120 sources, 1 logo"])
      expect(within(drawing).getByRole("button", { name })).toBeInTheDocument();
    // Vessels have no list for the whole platform.
    await user.click(within(drawing).getByRole("button", { name: /^Thing:/ }));
    const thing = screen.getByRole("region", { name: "Thing" });
    expect(within(thing).getByText("Each Authority has these records in its own Console.")).toBeInTheDocument();
    expect(within(thing).queryByRole("link")).not.toBeInTheDocument();
    expect(platformDiagram.boxes.flatMap((box) => box.counts?.map((count) => count.of) ?? []).sort()).toEqual(Object.keys(all).sort());
  });
});

describe("Schema page", () => {
  it("shows what this authority has, in the diagram and in the list for a phone", async () => {
    await mount();
    const drawing = screen.getByRole("group", { name: /Diagram/ });
    expect(await within(drawing).findByRole("button", { name: "Place: 412 moorings, 9 fields and areas" })).toBeInTheDocument();
    for (const name of ["Person: 1,204 people", "Privilege: 1 Admin, 1,203 Customers", "Organization: 0 organizations", "Obligation: 25 charges owed, 1 open invoice"]) {
      expect(within(drawing).getByRole("button", { name })).toBeInTheDocument();
    }
    expect(within(drawing).getByRole("button", { name: /^Authority: Provincetown/ })).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "Parts of PierKeeper" });
    expect(within(list).getByRole("button", { name: /^Request 12 in review, 40 on waitlists/ })).toBeInTheDocument();
    // Each number that the server sends has a place in a box.
    expect(diagram.boxes.flatMap((box) => box.counts?.map((count) => count.of) ?? []).sort()).toEqual(Object.keys(COUNTS).sort());
  });

  it("shows examples when the count fails, and counts again on Retry", async () => {
    server.use(http.get(countsUrl, () => new HttpResponse(null, { status: 500 }), { once: true }));
    const { user } = await mount();
    const drawing = screen.getByRole("group", { name: /Diagram/ });
    expect(await screen.findByRole("alert")).toHaveTextContent("We could not count the records.");
    expect(within(drawing).getByRole("button", { name: "Thing: vessels, PATONs" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await within(drawing).findByRole("button", { name: "Thing: 388 vessels, 6 PATONs" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows each part, explains the one you select, and links to its pages", async () => {
    const { user } = await mount();
    expect(document.title).toContain("Schema");
    const drawing = screen.getByRole("group", { name: "Diagram of the parts of PierKeeper" });
    expect(within(drawing).getAllByRole("button")).toHaveLength(14);
    expect(screen.queryByRole("region", { name: "Thing" })).not.toBeInTheDocument();

    await user.click(within(drawing).getByRole("button", { name: /^Thing:/ }));
    const thing = screen.getByRole("region", { name: "Thing" });
    expect(within(thing).getByRole("link", { name: "Open Vessels" })).toHaveAttribute("href", expect.stringMatching(/\/console\/vessels$/));
    expect(within(thing).getByText(/vessels, tenant_vessel_registrations/)).toBeInTheDocument();
    expect(within(drawing).getByRole("button", { name: /^Thing:/ })).toHaveAttribute("aria-pressed", "true");

    // A connection opens the part at its other end.
    await user.click(within(thing).getByRole("button", { name: "Thing is owned by a Person" }));
    expect(within(screen.getByRole("region", { name: "Person" })).getByRole("button", { name: "Person owns a Thing" })).toBeInTheDocument();

    // The same box again closes the details.
    await user.click(within(drawing).getByRole("button", { name: /^Person:/ }));
    expect(screen.queryByRole("region", { name: "Person" })).not.toBeInTheDocument();
  });

  it("works from the keyboard", async () => {
    const { user } = await mount();
    within(screen.getByRole("group", { name: /Diagram/ })).getByRole("button", { name: /^Offering:/ }).focus();
    await user.keyboard("{Enter}");
    expect(screen.getByRole("region", { name: "Offering" })).toBeInTheDocument();
    await user.keyboard("a");
    await user.keyboard(" ");
    expect(screen.queryByRole("region", { name: "Offering" })).not.toBeInTheDocument();
  });

  it("opens the part named in the address, also in the list for a phone", async () => {
    const { user } = await mount("/console/schema?part=agreement");
    expect(screen.getByRole("region", { name: "Agreement" })).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "Parts of PierKeeper" });
    const agreement = within(list).getByRole("button", { name: /^Agreement (permits|301)/ });
    expect(agreement).toHaveAttribute("aria-expanded", "true");
    await user.click(within(list).getByRole("button", { name: /^Message (questions|33)/ }));
    expect(agreement).toHaveAttribute("aria-expanded", "false");
    expect(within(list).getByRole("button", { name: "Message is about a Request" })).toBeInTheDocument();
  });
});
