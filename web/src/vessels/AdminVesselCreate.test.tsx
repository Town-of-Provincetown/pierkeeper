import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import type { components } from "@harbor/core";
import AdminVesselCreate from "./AdminVesselCreate";
import AdminVessels from "../pages/AdminVessels";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { server } from "../test/server";

type VesselType = components["schemas"]["VesselType"];
const customers = [
  { id: "jane", email: "jane@test.local", displayName: "Jane Owner", role: "user", status: "active", emailVerified: true },
  { id: "sam", email: "sam@test.local", displayName: "Sam Owner", role: "user", status: "active", emailVerified: true },
  { id: "inactive", email: "gone@test.local", displayName: "Inactive Owner", role: "user", status: "deactivated", emailVerified: true },
];
const kayak: VesselType = { id: "kayak", name: "Kayak", slug: "kayak", insuranceShow: "never", insuranceRequired: "optional", fields: [] };
const power: VesselType = { id: "power", name: "Powerboat", slug: "powerboat", insuranceShow: "always", insuranceRequired: "optional", fields: [
  { key: "registration_number", label: "Registration number", type: "text", show: "always", requirement: "required_to_submit" },
  { key: "captain", label: "Captain", type: "text", show: "commercial", requirement: "required_to_submit" },
] };
const saved = { id: "v14", userId: "owner-identity", ownerMemberId: "jane", ownerName: "Jane Owner", ownerEmail: "jane@test.local", vesselTypeId: "kayak", typeName: "Kayak", name: "Counter Kayak", lengthFt: 12, commercial: false, fieldValues: {} };
function toDirectoryPage(vessels: typeof saved[]) {
  return {
    items: vessels.map((v) => ({
      id: v.id,
      identityId: v.userId,
      ownerMemberId: v.ownerMemberId,
      ownerName: v.ownerName,
      ownerEmail: v.ownerEmail,
      vesselTypeId: v.vesselTypeId,
      typeName: v.typeName,
      name: v.name,
      lengthFt: v.lengthFt,
      commercial: v.commercial,
      insuranceStatus: "not_needed",
      locations: [],
      fieldValues: v.fieldValues ?? {},
    })),
    meta: {
      page: 1,
      pageSize: 25,
      total: vessels.length,
      from: vessels.length ? 1 : 0,
      to: vessels.length,
      view: "all",
      sort: "name",
      dir: "asc",
      viewCounts: { all: vessels.length, on_location: 0, insurance_needed: 0, removed: 0 },
    },
  };
}

function setup(types: VesselType[] = [kayak, power], people = customers) {
  server.use(
    http.get("*/api/v1/admin/users", () => HttpResponse.json(people)),
    http.get("*/api/v1/vessel-types", () => HttpResponse.json(types)),
    http.get("*/api/v1/admin/users/:id/insurance", ({ params }) => HttpResponse.json(params.id === "jane" ? [{ id: "jane-policy", insuredName: "Jane's policy" }] : [])),
    http.get("*/api/v1/admin/vessels", () => HttpResponse.json([saved])),
    http.get("*/api/v1/admin/vessels/directory", () => HttpResponse.json(toDirectoryPage([saved]))),
  );
  return renderWithProviders(<AdminVesselCreate />, { route: "/console/vessels/new", routes: [
    { path: "/console/vessels/new", element: <AdminVesselCreate /> },
    { path: "/console/vessels", element: <AdminVessels /> },
  ] });
}
async function choose(user: ReturnType<typeof setup>["user"], name = "Jane") {
  await user.type(await screen.findByRole("textbox", { name: "Search customers" }), name);
  await user.click(screen.getByRole("option", { name: new RegExp(name + " Owner") }));
  await screen.findByRole("button", { name: "Add vessel" });
}

describe("Add vessel for an existing customer", () => {
  it("saves under the chosen customer through the admin endpoint and returns to the list", async () => {
    let posted: unknown;
    server.use(http.post("*/api/v1/admin/vessels", async ({ request }) => { posted = await request.json(); return HttpResponse.json(saved); }));
    const { user } = setup();
    expect(await screen.findByRole("textbox", { name: "Search customers" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /New customer/ })).not.toBeInTheDocument();
    await choose(user);
    await user.type(screen.getByLabelText("Name", { exact: true }), "Counter Kayak");
    await user.type(screen.getByLabelText(/Length \(ft\)/), "12");
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    expect(await screen.findByRole("heading", { name: "All vessels" })).toBeInTheDocument();
    const links = await screen.findAllByRole("link", { name: /Counter Kayak/ });
    expect(links[0].getAttribute("href")).toContain("/console/vessels/v14");
    expect(posted).toMatchObject({ customerUserId: "jane", vesselTypeId: "kayak", name: "Counter Kayak", lengthFt: 12 });
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("validates required type fields and commercial fields before saving", async () => {
    let requests = 0;
    server.use(http.post("*/api/v1/admin/vessels", () => { requests++; return HttpResponse.json(saved); }));
    const { user } = setup(); await choose(user);
    await user.selectOptions(screen.getByRole("combobox", { name: "Vessel type" }), "power");
    await user.type(screen.getByLabelText(/Length \(ft\)/), "24");
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    expect(await screen.findByText("This field is required.")).toBeInTheDocument();
    expect(screen.getByLabelText(/Registration number/)).toHaveFocus();
    expect(requests).toBe(0);
    await user.type(screen.getByLabelText(/Registration number/), "MA123");
    await user.click(screen.getByRole("checkbox", { name: /commercial/i }));
    expect(await screen.findByLabelText(/Captain/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    expect(requests).toBe(0);
    await user.type(screen.getByLabelText(/Captain/), "Jane");
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    await screen.findByRole("heading", { name: "All vessels" });
    expect(requests).toBe(1);
  });

  it("shows server field refusals and preserves entries for correction", async () => {
    server.use(http.post("*/api/v1/admin/vessels", () => HttpResponse.json({ message: "Registration is invalid.", field: "field.registration_number" }, { status: 400 })));
    const { user } = setup([power]); await choose(user);
    await user.type(screen.getByLabelText(/Length \(ft\)/), "24");
    await user.type(screen.getByLabelText(/Registration number/), "BAD");
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    await waitFor(() => expect(screen.getByLabelText(/Registration number/)).toHaveClass("border-red-400"));
    expect(screen.getByLabelText(/Registration number/)).toHaveValue("BAD");
    expect(screen.getByRole("heading", { name: "Add vessel" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add vessel" })).toBeEnabled();
  });

  it("clears vessel details and policies when switching customers, and excludes inactive customers", async () => {
    const { user } = setup([power]);
    await user.type(await screen.findByRole("textbox", { name: "Search customers" }), "Inactive");
    expect(screen.getByText("No customer matches.")).toBeInTheDocument();
    await user.clear(screen.getByRole("textbox", { name: "Search customers" }));
    await choose(user);
    await user.type(screen.getByLabelText("Name", { exact: true }), "Jane's vessel");
    expect(screen.getByRole("option", { name: "Jane's policy" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Manage policies" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add a policy" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Change customer" }));
    await choose(user, "Sam");
    expect(screen.getByLabelText("Name", { exact: true })).toHaveValue("");
    expect(screen.queryByRole("option", { name: "Jane's policy" })).not.toBeInTheDocument();
  });

  it("cancels without saving", async () => {
    let requests = 0;
    server.use(http.post("*/api/v1/admin/vessels", () => { requests++; return HttpResponse.json(saved); }));
    const { user } = setup(); await choose(user);
    await user.type(screen.getByLabelText("Name", { exact: true }), "Unsaved");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await screen.findByRole("heading", { name: "All vessels" });
    expect(requests).toBe(0);
  });

  it("uploads required documents for the customer and includes the references in the vessel", async () => {
    const docType: VesselType = { ...kayak, fields: [{ key: "registration_doc", label: "Registration document", type: "document", show: "always", requirement: "required_to_submit", config: { multiple: true } }] };
    let posted: unknown;
    server.use(
      http.post("*/api/v1/admin/users/jane/documents", () => HttpResponse.json({ id: "doc14", originalFilename: "registration.pdf" })),
      http.post("*/api/v1/admin/vessels", async ({ request }) => { posted = await request.json(); return HttpResponse.json(saved); }),
    );
    const { user } = setup([docType]); await choose(user);
    await user.type(screen.getByLabelText(/Length \(ft\)/), "12");
    await user.upload(screen.getByLabelText(/Registration document/), new File(["%PDF-1.4"], "registration.pdf", { type: "application/pdf" }));
    await screen.findByText("registration.pdf");
    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    await screen.findByRole("heading", { name: "All vessels" });
    expect(posted).toMatchObject({ customerUserId: "jane", fieldValues: { registration_doc: ["doc14"] } });
  });

  it("waits for a document upload before allowing save or customer changes", async () => {
    const docType: VesselType = { ...kayak, fields: [{ key: "registration_doc", label: "Registration document", type: "document", show: "always", requirement: "optional" }] };
    let finish: (() => void) | undefined;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    server.use(http.post("*/api/v1/admin/users/jane/documents", async () => {
      await pending;
      return HttpResponse.json({ id: "doc14", originalFilename: "registration.pdf" });
    }));
    const { user } = setup([docType]); await choose(user);
    await user.upload(screen.getByLabelText(/Registration document/), new File(["%PDF-1.4"], "registration.pdf", { type: "application/pdf" }));
    expect(screen.getByRole("button", { name: "Uploading…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Change customer" })).toBeDisabled();
    finish?.();
    await screen.findByText("registration.pdf");
    expect(screen.getByRole("button", { name: "Add vessel" })).toBeEnabled();
  });

  it("uploads multiple documents for the customer and keeps Add vessel disabled until every upload finishes", async () => {
    const docType: VesselType = { ...kayak, fields: [{ key: "registration_doc", label: "Registration document", type: "document", show: "always", requirement: "required_to_submit", config: { multiple: true } }] };
    let posted: unknown;
    let resolveFirst: (() => void) | undefined;
    let resolveSecond: (() => void) | undefined;
    const firstDone = new Promise<void>((resolve) => { resolveFirst = resolve; });
    const secondDone = new Promise<void>((resolve) => { resolveSecond = resolve; });
    let count = 0;
    server.use(
      http.post("*/api/v1/admin/users/jane/documents", async () => {
        count += 1;
        const n = count;
        if (n === 1) {
          await firstDone;
          return HttpResponse.json({ id: "doc14", originalFilename: "registration.pdf" });
        }
        await secondDone;
        return HttpResponse.json({ id: "doc15", originalFilename: "survey.pdf" });
      }),
      http.post("*/api/v1/admin/vessels", async ({ request }) => { posted = await request.json(); return HttpResponse.json(saved); }),
    );
    const { user } = setup([docType]); await choose(user);
    await user.type(screen.getByLabelText(/Length \(ft\)/), "12");
    await user.upload(screen.getByLabelText(/Registration document/), [
      new File(["%PDF-1.4"], "registration.pdf", { type: "application/pdf" }),
      new File(["%PDF-1.4"], "survey.pdf", { type: "application/pdf" }),
    ]);

    expect(screen.getByRole("button", { name: "Uploading…" })).toBeDisabled();
    resolveSecond?.();
    await screen.findByText("survey.pdf");
    expect(screen.getByRole("button", { name: "Uploading…" })).toBeDisabled();

    resolveFirst?.();
    await screen.findByText("registration.pdf");
    await waitFor(() => expect(screen.getByRole("button", { name: "Add vessel" })).toBeEnabled());

    await user.click(screen.getByRole("button", { name: "Add vessel" }));
    await screen.findByRole("heading", { name: "All vessels" });
    expect(posted).toMatchObject({ customerUserId: "jane", fieldValues: { registration_doc: ["doc15", "doc14"] } });
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("clears Uploading… and re-enables Add vessel when a conditional document field unmounts mid-upload", async () => {
    const docType: VesselType = {
      ...kayak,
      fields: [
        { key: "commercial_doc", label: "Commercial permit", type: "document", show: "commercial", requirement: "optional", config: { multiple: true } },
      ],
    };
    let finish: (() => void) | undefined;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    server.use(
      http.post("*/api/v1/admin/users/jane/documents", async () => {
        await pending;
        return HttpResponse.json({ id: "doc16", originalFilename: "commercial.pdf" });
      }),
    );

    const { user } = setup([docType]);
    await choose(user);

    await user.click(screen.getByRole("checkbox", { name: /commercial/i }));
    await user.upload(await screen.findByLabelText(/Commercial permit/), new File(["%PDF-1.4"], "commercial.pdf", { type: "application/pdf" }));
    expect(screen.getByRole("button", { name: "Uploading…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Change customer" })).toBeDisabled();

    // Hide the conditional document field while its upload is still pending.
    await user.click(screen.getByRole("checkbox", { name: /commercial/i }));
    expect(screen.queryByLabelText(/Commercial permit/)).not.toBeInTheDocument();

    finish?.();
    await waitFor(() => expect(screen.getByRole("button", { name: "Add vessel" })).toBeEnabled());
    expect(screen.getByRole("button", { name: "Change customer" })).toBeEnabled();

    // Re-showing the field later does not get stuck on Uploading….
    await user.click(screen.getByRole("checkbox", { name: /commercial/i }));
    await screen.findByLabelText(/Commercial permit/);
    expect(screen.getByRole("button", { name: "Add vessel" })).toBeEnabled();
  });

  it("offers a retry after a loading failure", async () => {
    const { user } = setup();
    server.use(http.get("*/api/v1/admin/users", () => HttpResponse.json({ message: "Customers unavailable." }, { status: 500 })));
    expect(await screen.findByRole("alert")).toHaveTextContent("Customers unavailable.");
    server.use(http.get("*/api/v1/admin/users", () => HttpResponse.json(customers)));
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("textbox", { name: "Search customers" })).toBeInTheDocument();
  });
});

it("records an unknown owner without customer insurance or personal document uploads", async () => {
  let posted: Record<string, unknown> | undefined;
  let policyRequests = 0;
  server.use(
    http.get("*/api/v1/admin/users/:id/insurance", () => { policyRequests++; return HttpResponse.json([]); }),
    http.post("*/api/v1/admin/vessels", async ({ request }) => { posted = await request.json() as Record<string, unknown>; return HttpResponse.json({ ...saved, userId: null, ownerEmail: "", ownerName: null, ownerMemberId: null }); }),
  );
  const discoveryType: VesselType = { ...kayak, insuranceShow: "always", insuranceRequired: "required", fields: [
    { key: "owner_doc", label: "Owner document", type: "document", show: "always", requirement: "required_to_submit" },
  ] };
  const { user } = setup([discoveryType]);
  await user.click(await screen.findByRole("button", { name: "Owner unknown" }));
  expect(screen.queryByRole("textbox", { name: "Search customers" })).not.toBeInTheDocument();
  expect(screen.queryByLabelText(/Owner document/)).not.toBeInTheDocument();
  expect(screen.queryByRole("combobox", { name: "Insurance policy" })).not.toBeInTheDocument();
  await user.type(screen.getByLabelText("Name", { exact: true }), "Discovered kayak");
  await user.type(screen.getByLabelText(/Length \(ft\)/), "12");
  await user.click(screen.getByRole("button", { name: "Add vessel" }));
  await screen.findByRole("heading", { name: "All vessels" });
  expect(posted).toMatchObject({ ownerUnknown: true, name: "Discovered kayak", lengthFt: 12, insurancePolicyId: null, fieldValues: {} });
  expect(posted).not.toHaveProperty("customerUserId");
  expect(policyRequests).toBe(0);
});

it("clears the unknown-owner draft before choosing a customer", async () => {
  const { user } = setup();
  await user.click(await screen.findByRole("button", { name: "Owner unknown" }));
  await user.type(screen.getByLabelText("Name", { exact: true }), "Unsaved discovery");
  await user.click(screen.getByRole("button", { name: "Choose customer instead" }));
  await choose(user);
  expect(screen.getByLabelText("Name", { exact: true })).toHaveValue("");
});

it("allows an unknown owner when the town has no customers", async () => {
  const { user } = setup([kayak], []);
  await screen.findByText("There are no active customers at this municipality.");
  const button = screen.getByRole("button", { name: "Owner unknown" });
  await user.click(button);
  expect(await screen.findByRole("button", { name: "Add vessel" })).toBeInTheDocument();
});
