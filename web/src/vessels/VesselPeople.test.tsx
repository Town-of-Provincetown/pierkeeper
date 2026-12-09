import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { server } from "../test/server";
import { renderWithProviders, screen, within, waitFor } from "../test/renderWithProviders";
import VesselPage from "./VesselPage";
import { policySummary } from "./VesselInsurance";

const policy = {
  id: "pol1", insuredName: "Jane Doe", provider: "Marine Mutual", policyNumber: "P-1",
  expiryDate: "2099-06-30", liabilityLimitCents: 100000000, documentId: "doc1",
  agentName: "Sam Agent", agentEmail: "sam@example.test", agentPhone: "555-0101",
};
const vessel = {
  id: "v1", userId: "ident-1", ownerMemberId: "m1", ownerEmail: "jane@example.test", ownerName: "Jane Doe",
  vesselTypeId: "vt1", typeName: "Powerboat", name: "Sea Breeze", lengthFt: 24, commercial: false,
  fieldValues: {}, insurancePolicyId: "pol1", insurance: policy,
};

function setup(record: object = vessel) {
  server.use(
    http.get("*/api/v1/admin/vessels/v1", () => HttpResponse.json(record)),
    http.get("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json([])),
  );
  return renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
}

afterEach(() => vi.useRealTimers());

describe("vessel contacts and linked insurance", () => {
  it("loads only the accessible membership's contacts and identifies the policy agent's source", async () => {
    const requested: string[] = [];
    server.use(http.get("*/api/v1/admin/users/:id/profile", ({ params }) => {
      requested.push(String(params.id));
      return HttpResponse.json({
        fields: [{ key: "phone", type: "text", label: "Phone" }, { key: "mailing_address", type: "address", label: "Mailing address" }],
        values: { phone: "555-0199", mailing_address: { street: "1 Main St", city: "Provincetown", state: "MA", zip: "02657" }, operator: "Unlinked text" },
      });
    }));
    setup();
    const people = await screen.findByRole("region", { name: "Related people" });
    expect(await within(people).findByRole("link", { name: "555-0199" })).toHaveAttribute("href", "tel:555-0199");
    expect(within(people).getByRole("link", { name: "jane@example.test" })).toHaveAttribute("href", "mailto:jane@example.test");
    expect(within(people).getByText("1 Main St, Provincetown, MA, 02657")).toBeInTheDocument();
    expect(within(people).getByRole("link", { name: "Open person details" })).toHaveAttribute("href", "/console/users/m1");
    expect(within(people).getByText("Insurance agent · from the linked policy")).toBeInTheDocument();
    expect(within(people).getByRole("link", { name: "sam@example.test" })).toHaveAttribute("href", "mailto:sam@example.test");
    expect(within(people).queryByRole("link", { name: "Sam Agent" })).toBeNull();
    expect(within(people).queryByText("Unlinked text")).toBeNull();
    expect(requested).toEqual(["m1"]);
    const insurance = screen.getByRole("region", { name: "Documents" });
    expect(within(insurance).getByText("Marine Mutual")).toBeInTheDocument();
    expect(within(insurance).getByText("$1000000.00")).toBeInTheDocument();
    expect(within(insurance).getByRole("link", { name: "Open the certificate" })).toHaveAttribute("href", "/provincetown/api/v1/admin/documents/doc1");
    expect(within(insurance).queryByRole("button", { name: /Edit/ })).toBeNull();
    expect(within(screen.getByRole("banner", { name: "Vessel overview" })).getByText("Policy expires Jun 30, 2099")).toBeInTheDocument();
  });

  it.each([
    { ...vessel, ownerMemberId: null },
    { ...vessel, userId: null, ownerMemberId: null, ownerName: null, ownerEmail: "", insurance: null },
  ])("never requests a profile without a customer record in the municipality", async (record) => {
    let reads = 0;
    server.use(http.get("*/api/v1/admin/users/:id/profile", () => { reads++; return HttpResponse.json({ fields: [], values: {} }); }));
    setup(record);
    const people = await screen.findByRole("region", { name: "Related people" });
    expect(within(people).queryByRole("link", { name: "Open person details" })).toBeNull();
    expect(reads).toBe(0);
  });

  it("shows failed contact reads explicitly and retries without losing vessel facts", async () => {
    let reads = 0;
    server.use(http.get("*/api/v1/admin/users/m1/profile", () => {
      reads++;
      return reads === 1 ? HttpResponse.json({ message: "Unavailable" }, { status: 503 }) : HttpResponse.json({ fields: [], values: {} });
    }));
    const { user } = setup();
    await screen.findByText("Owner contacts could not be loaded.");
    await user.click(screen.getByRole("button", { name: "Retry contacts" }));
    await waitFor(() => expect(screen.queryByText("Owner contacts could not be loaded.")).toBeNull());
    expect(screen.getByRole("heading", { name: "Sea Breeze" })).toBeInTheDocument();
    await waitFor(() => expect(reads).toBe(2));
  });

  it("does not confuse a missing linked policy read with no policy", async () => {
    server.use(
      http.get("*/api/v1/vessels/v1", () => HttpResponse.json(vessel)),
      http.get("*/api/v1/insurance-policies/mine", () => HttpResponse.json({ message: "Unavailable" }, { status: 503 })),
      http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json([])),
    );
    renderWithProviders(<VesselPage mode="personal" />, { route: "/account/vessels/v1", path: "/account/vessels/:id" });
    expect(await screen.findByText("Policy details unavailable")).toBeInTheDocument();
    expect(screen.getByText("The linked policy could not be loaded.")).toBeInTheDocument();
    expect(screen.queryByText("No policy linked")).toBeNull();
    expect(screen.getByRole("link", { name: "Manage insurance" })).toHaveAttribute("href", "/account/insurance");
  });
});

it("summarizes policy dates without claiming verified coverage", () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-10-26T12:00:00Z"));
  expect(policySummary(null)).toBe("No policy linked");
  expect(policySummary({ insuredName: "Jane" })).toBe("Policy expiry not recorded");
  expect(policySummary({ insuredName: "Jane", expiryDate: "2026-10-25" })).toBe("Policy expired Oct 25, 2026");
  expect(policySummary({ insuredName: "Jane", expiryDate: "2026-10-26" })).toBe("Policy expires Oct 26, 2026");
  expect(policySummary({ insuredName: "Jane", effectiveDate: "2026-11-01", expiryDate: "2027-11-01" })).toBe("Policy starts Nov 1, 2026");
});
