import { afterEach, describe, it, expect } from "vitest";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { Link, Route, Routes } from "react-router";
import { logbookItem } from "../test/logbook";
import PersonPage from "./PersonPage";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { defaultMe, defaultTenant, server } from "../test/server";

const ORIGINAL_INNER_WIDTH = window.innerWidth;

function setViewportWidth(width: number) {
  Object.defineProperty(window, "innerWidth", { writable: true, configurable: true, value: width });
}

afterEach(() => {
  setViewportWidth(ORIGINAL_INNER_WIDTH);
});

const USER_ID = "11111111-1111-1111-1111-111111111111";
const POLICY_ID = "22222222-2222-2222-2222-222222222222";

const adminUser = {
  id: USER_ID,
  email: "boater@x.test",
  role: "user",
  status: "active",
  displayName: "Cap Ahab",
  emailVerified: true,
  vesselCount: 1,
};

const aVessel = {
  id: "v1",
  userId: USER_ID,
  vesselTypeId: "t1",
  typeName: "Powerboat",
  name: "Sea Breeze",
  lengthFt: 24,
  commercial: true,
  insurancePolicyId: POLICY_ID,
  fieldValues: { draft_ft: 3.5, hull_color: "white" },
};

// One expired policy (expiry before today's 2026-xx date).
const aPolicy = {
  id: POLICY_ID,
  insuredName: "Ahab Fisheries LLC",
  provider: "Nantucket Mutual",
  policyNumber: "POL-42",
  effectiveDate: "2024-01-01",
  expiryDate: "2024-12-31",
  liabilityLimitCents: 50000000,
  hullId: "ABC12345D404",
  documentId: "d1",
};

const aProfile = {
  fields: [
    { key: "full_name", label: "Full name", type: "text", requirement: "required_to_submit", builtIn: true },
    { key: "mailing_address", label: "Mailing address", type: "address", requirement: "required_to_submit", builtIn: true },
    { key: "phone", label: "Phone", type: "text", requirement: "optional", builtIn: true },
  ],
  values: {
    full_name: "Cap Ahab",
    mailing_address: { street: "1 Main St", city: "Provincetown", state: "MA", zip: "02657" },
    phone: "555-1212",
  },
};

function mountHandlers() {
  server.use(
    http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
    http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
    http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
    http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
  );
  renderWithProviders(<PersonPage mode="admin" />, {
    route: `/console/users/${USER_ID}`,
    path: "/console/users/:id",
  });
}

describe("PersonPage — admin view", () => {
  it("shows the admin-only account detail + the formatted profile (mailing address)", async () => {
    const { container } = (() => {
      server.use(
        http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...adminUser, phone: "+15085550142" })),
        http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
        http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
        http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      );
      return renderWithProviders(<PersonPage mode="admin" />, {
        route: `/console/users/${USER_ID}`,
        path: "/console/users/:id",
      });
    })();

    const header = await screen.findByRole("banner", { name: "Person overview" });
    expect(screen.getByRole("main")).toHaveClass("tideline-surface", "tideline-type");
    expect(container.querySelector('[data-details-grid="two-column"]')).toHaveClass(
      "grid-cols-1",
      "lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]",
    );
    expect(screen.queryByText(/arrange boxes/i)).not.toBeInTheDocument();

    // The admin sees the Tideline role, account status, and verification with StateGlyph shapes.
    expect(within(header).getByText("Customer")).toBeInTheDocument();
    expect(within(header).getByText("Active account")).toBeInTheDocument();
    expect(within(header).getByText("Email verified")).toBeInTheDocument();
    expect(header.querySelectorAll('svg[data-state="held"][data-shape="dot"]').length).toBeGreaterThanOrEqual(2);
    expect(within(header).getByRole("link", { name: "boater@x.test" })).toHaveAttribute("href", "mailto:boater@x.test");
    expect(within(header).getByRole("link", { name: "(508) 555-0142" })).toHaveAttribute("href", "tel:+15085550142");

    // Primary action uses Chart magenta (#C8197C via bg-tideline-magenta).
    expect(within(header).getByRole("link", { name: "Issue a permit" })).toHaveClass("bg-tideline-magenta");
    expect(screen.getByRole("button", { name: "Block in my towns" })).toBeInTheDocument();
    const footer = screen.getByRole("contentinfo", { name: "Viewer role" });
    expect(footer).toHaveTextContent("Seen as Admin");
    expect(within(footer).getByText("read all records")).toBeInTheDocument();
    expect(within(footer).getByText("edit person details")).toBeInTheDocument();
    expect(within(footer).getByText("block in granted towns")).toBeInTheDocument();
    expect(screen.queryByText(/auditor/i)).toBeNull();

    // Profile section renders the formatted mailing address.
    expect(screen.getByText("Mailing address")).toBeInTheDocument();
    expect(screen.getByText("1 Main St, Provincetown, MA, 02657")).toBeInTheDocument();
  });

  it("asks before it blocks, names the towns, and blocks only after Block", async () => {
    let blocked = 0;
    server.use(
      http.get("*/api/v1/auth/memberships", () =>
        HttpResponse.json({
          identity: { displayName: "", email: "" },
          isPlatformAdmin: false,
          municipalities: [{ tenantId: "t1", slug: "ptown", name: "Provincetown", role: "admin", hasActivity: true }],
        })),
      http.post(`*/api/v1/admin/users/${USER_ID}/deactivate`, () => { blocked++; return new HttpResponse(null, { status: 204 }); }),
    );
    mountHandlers();
    await userEvent.click(await screen.findByRole("button", { name: "Block in my towns" }));
    const dialog = await screen.findByRole("dialog", { name: "Block in my towns" });
    expect(await within(dialog).findByText("Provincetown")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Block" })).toHaveClass("bg-tideline-magenta");
    expect(blocked).toBe(0);
    await userEvent.click(within(dialog).getByRole("button", { name: "Block" }));
    await waitFor(() => expect(blocked).toBe(1));
  });

  it("says the page could not load when the network fails, instead of loading forever", async () => {
    server.use(http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.error()));
    renderWithProviders(<PersonPage mode="admin" />, { route: `/console/users/${USER_ID}`, path: "/console/users/:id" });
    expect(await screen.findByText("This page could not load. Check your connection and reload the page.")).toBeInTheDocument();
  });

  it("expands a vessel to show fieldValues + the linked policy", async () => {
    mountHandlers();

    const vesselToggle = await screen.findByRole("button", { name: /Sea Breeze/i });
    await userEvent.click(vesselToggle);

    // Expanded panel shows humanized fieldValues + the linked insurance policy details.
    expect(await screen.findByText("Draft Ft")).toBeInTheDocument();
    expect(screen.getByText("3.5")).toBeInTheDocument();
    expect(screen.getByText("Hull Color")).toBeInTheDocument();
    // The linked policy number appears inline in the expanded vessel panel.
    expect(screen.getByText("POL-42")).toBeInTheDocument();
  });

  it("expands an insurance policy to show full fields (with Expired badge)", async () => {
    mountHandlers();

    const policyToggle = await screen.findByRole("button", { name: /Nantucket Mutual/i });
    await userEvent.click(policyToggle);

    // Expanded policy panel shows the labeled fields.
    expect(await screen.findByText("Policy number")).toBeInTheDocument();
    expect(screen.getByText("Effective date")).toBeInTheDocument();
    expect(screen.getByText("Expiry date")).toBeInTheDocument();
    // Two Expired StateGlyph pills now (collapsed summary + expanded status row).
    expect(screen.getAllByText("Expired").length).toBeGreaterThanOrEqual(1);
    expect(document.querySelector('svg[data-state="lapses_soon"][data-shape="ringed-dot"]')).toBeInTheDocument();
    expect(screen.getByText("$500000.00")).toHaveClass("tideline-tabular");
    expect(screen.getByText("POL-42")).toHaveClass("tideline-mono");
    expect(screen.getByText("ABC12345D404")).toHaveClass("tideline-mono");
    expect(screen.getByRole("link", { name: /open the certificate/i })).toHaveAttribute("href", "/provincetown/api/v1/admin/documents/d1");
  });

  it("an admin edits the user's profile with the shared profile form", async () => {
    let saved: unknown = null;
    let puts = 0;
    server.use(
      http.put(`*/api/v1/admin/users/${USER_ID}/profile`, async ({ request }) => {
        puts++;
        saved = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    mountHandlers();
    await userEvent.click(await screen.findByRole("button", { name: "Edit profile" }));
    expect(screen.queryByRole("button", { name: "Save profile" })).toBeNull();
    const phone = await screen.findByLabelText("Phone");
    await userEvent.clear(phone);
    await userEvent.type(phone, "555-1212");
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(await screen.findByText("Enter a 10-digit phone number, for example 508-555-0142.")).toBeInTheDocument();
    expect(puts).toBe(0);
    await userEvent.clear(phone);
    await userEvent.type(phone, "508-555-9999");
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(saved).toMatchObject({ values: { phone: "508-555-9999", full_name: "Cap Ahab" } }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Done" })).toBeNull());
  });

  it("shows the profile phone as the phone of the account, the same way in the summary and the form", async () => {
    mountHandlers();
    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () =>
        HttpResponse.json({ ...aProfile, values: { ...aProfile.values, phone: "+15085550142" } })),
    );
    // The profile card shows the number the way the Contact card does.
    expect((await screen.findAllByText("(508) 555-0142")).length).toBeGreaterThan(0);
    await userEvent.click(await screen.findByRole("button", { name: "Edit profile" }));
    expect(await screen.findByLabelText("Phone")).toHaveValue("(508) 555-0142");
  });

  it("shows this customer's permits, applications and invoices, with admin links and actions", async () => {
    let asked = { apps: "", permits: "", invoices: "" };
    server.use(
      http.get("*/api/v1/admin/applications", ({ request }) => {
        asked = { ...asked, apps: new URL(request.url).searchParams.get("userId") ?? "" };
        return HttpResponse.json([
          { id: "a1", kind: "", status: "submitted", permitTypeName: "Kayak rack", reference: "2026-0004", applicantEmail: "boater@x.test", applicantName: "Cap Ahab", paymentState: "unbilled", balanceCents: 0, paidCents: 0 },
        ]);
      }),
      http.get("*/api/v1/admin/permits", ({ request }) => {
        asked = { ...asked, permits: new URL(request.url).searchParams.get("holderUserId") ?? "" };
        return HttpResponse.json([]);
      }),
      http.get("*/api/v1/admin/invoices", ({ request }) => {
        asked = { ...asked, invoices: new URL(request.url).searchParams.get("holderUserId") ?? "" };
        return HttpResponse.json([
          { id: "inv-9", reference: "2026-0009", status: "open", memo: "", issuedAt: "2026-09-01T00:00:00Z", totalCents: 4500, balanceCents: 4500, payments: [], holderUserId: USER_ID, holderEmail: "boater@x.test" },
        ]);
      }),
    );
    mountHandlers();

    // The record card links to the ADMIN record page (convention #20).
    const card = await screen.findByRole("link", { name: /Open Kayak rack 2026-0004/ });
    expect(card).toHaveAttribute("href", "/console/permits/a1");
    // The invoice is the admin row, with its actions, linking to the admin invoice page.
    expect(screen.getByRole("link", { name: "2026-0009" })).toHaveAttribute("href", "/console/invoices/inv-9");
    expect(screen.getByRole("button", { name: "Record payment" })).toBeInTheDocument();
    // The header states the balance due.
    expect(screen.getAllByText("$45.00").length).toBeGreaterThan(0);
    // Each list was read for THIS customer only.
    await waitFor(() => expect(asked).toEqual({ apps: USER_ID, permits: USER_ID, invoices: USER_ID }));
  });

  it("shows multi-queue waitlist pills in the header and waiting-since dates on rows, omitting missing dates", async () => {
    server.use(
      http.get("*/api/v1/admin/applications", () =>
        HttpResponse.json([
          {
            id: "w-moor",
            kind: "point",
            status: "waitlisted",
            permitTypeName: "Mooring permit",
            reference: "2026-0010",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 28,
            waitlistSize: 32,
            waitlistedAt: "2026-03-15T12:00:00Z",
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
          {
            id: "w-rack",
            kind: "",
            status: "offered",
            permitTypeName: "Kayak rack",
            reference: "2025-0004",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 1,
            waitlistSize: 4,
            waitlistedAt: null,
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
          {
            id: "w-nodate",
            kind: "",
            status: "waitlisted",
            permitTypeName: "Skiff rack",
            reference: "2025-0005",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 2,
            waitlistSize: 5,
            waitlistedAt: null,
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
          {
            id: "w-offered-dated",
            kind: "",
            status: "offered",
            permitTypeName: "Slip B",
            reference: "2025-0006",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 1,
            waitlistSize: 6,
            waitlistedAt: "2025-06-01T00:00:00Z",
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
          {
            id: "w-old",
            kind: "",
            status: "withdrawn",
            permitTypeName: "Dinghy dock",
            reference: "2024-0002",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 1,
            waitlistSize: 2,
            waitlistedAt: "2024-05-01T12:00:00Z",
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
        ]),
      ),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/invoices", () => HttpResponse.json([])),
    );
    const { user } = (() => {
      server.use(
        http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
        http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
        http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
        http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      );
      return renderWithProviders(<PersonPage mode="admin" />, {
        route: `/console/users/${USER_ID}`,
        path: "/console/users/:id",
      });
    })();

    const headerWaitlists = await screen.findByLabelText("Waitlist positions");
    const moorPill = within(headerWaitlists).getByRole("link", { name: /Mooring permit.*#28 of 32/ });
    expect(moorPill).toHaveAttribute("href", "/console/permits/w-moor");
    const rackPill = within(headerWaitlists).getByRole("link", { name: /Kayak rack.*#1 of 4.*Offered/ });
    expect(rackPill).toHaveAttribute("href", "/console/permits/w-rack");
    // Withdrawn application does not appear as an active waitlist pill.
    expect(within(headerWaitlists).queryByText(/Dinghy dock/)).toBeNull();

    const moorCard = screen.getByRole("link", { name: /Open Mooring permit 2026-0010/ }).closest("li") as HTMLElement;
    expect(moorCard).toHaveTextContent("On the waitlist (#28 of 32)");
    expect(moorCard).toHaveTextContent("Waiting since Mar 15, 2026");
    expect(within(moorCard).getByRole("link")).toHaveAttribute("href", "/console/permits/w-moor");

    // Missing waitlistedAt stays omitted on the Kayak rack card; offered rank still agrees with header.
    const rackCard = screen.getByRole("link", { name: /Open Kayak rack 2025-0004/ }).closest("li") as HTMLElement;
    expect(rackCard).toHaveTextContent("Waitlist #1 of 4");
    expect(rackCard).not.toHaveTextContent("Waiting since");

    // Waitlisted with missing waitlistedAt omits Waiting since and any extra bullet separator.
    const nodateCard = screen.getByRole("link", { name: /Open Skiff rack 2025-0005/ }).closest("li") as HTMLElement;
    expect(nodateCard).toHaveTextContent("On the waitlist (#2 of 5)");
    expect(nodateCard).not.toHaveTextContent("Waiting since");
    expect(nodateCard).not.toHaveTextContent("Waitlist #2 of 5 ·");

    // Offered with recorded waitlistedAt shows both #N of M and Waiting since <date>.
    const offeredDatedCard = screen.getByRole("link", { name: /Open Slip B 2025-0006/ }).closest("li") as HTMLElement;
    expect(offeredDatedCard).toHaveTextContent("Waitlist #1 of 6 · Waiting since Jun 1, 2025");

    // Filtering by Permit year narrows the list without altering server-computed ranks or header pills.
    await user.type(screen.getByLabelText("Permit year"), "2026");
    expect(screen.queryByRole("link", { name: /Open Kayak rack 2025-0004/ })).toBeNull();
    expect(screen.getByRole("link", { name: /Open Mooring permit 2026-0010/ }).closest("li")).toHaveTextContent("On the waitlist (#28 of 32)");
    expect(within(screen.getByLabelText("Waitlist positions")).getByRole("link", { name: /Kayak rack.*#1 of 4/ })).toBeInTheDocument();
  });

  it("shows the member's profile photo from the admin route, never a picker", async () => {
    mountHandlers();
    // server.use prepends, so this override wins over mountHandlers' user read.
    server.use(http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...adminUser, photoUpdatedAt: "2026-10-17T12:00:00Z" })));
    renderWithProviders(<PersonPage mode="admin" />, { route: `/console/users/${USER_ID}`, path: "/console/users/:id" });
    const img = await screen.findByRole("img", { name: "Photo of Cap Ahab" });
    expect(img.getAttribute("src")).toContain(`/api/v1/admin/users/${USER_ID}/photo/image?size=thumb&v=`);
    expect(screen.queryByRole("button", { name: /profile photo/ })).not.toBeInTheDocument();
  });

  it("shows a Blocked StateBanner above FactsBox with Chart magenta Unblock", async () => {
    let status = "deactivated";
    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...adminUser, status })),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.post(`*/api/v1/admin/users/${USER_ID}/reactivate`, () => {
        status = "active";
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const header = await screen.findByRole("banner", { name: "Person overview" });
    const blockedBanner = screen.getByRole("note", { name: "Blocked account" });
    expect(blockedBanner).toHaveClass("tideline-hatch-magenta");
    expect(blockedBanner.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(header).getByText("Blocked")).toBeInTheDocument();
    expect(header.querySelector('svg[data-state="asked_for"][data-shape="halo-dot"]')).toBeInTheDocument();

    const unblockBtn = within(blockedBanner).getByRole("button", { name: "Unblock" });
    expect(unblockBtn).toHaveClass("bg-tideline-magenta");
    await user.click(unblockBtn);
    await waitFor(() => expect(screen.queryByRole("note", { name: "Blocked account" })).toBeNull());
    expect(await within(header).findByText("Active account")).toBeInTheDocument();
  });

  it("shows a Superuser support-view banner above FactsBox with zero auditor UI", async () => {
    server.use(
      http.get("*/api/v1/tenant", () => HttpResponse.json({ ...defaultTenant, name: "Provincetown Harbor" })),
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({
          ...defaultMe,
          role: "",
          realm: "tenant",
          isPlatformAdmin: true,
          permissions: [],
        }),
      ),
    );
    mountHandlers();

    const header = await screen.findByRole("banner", { name: "Person overview" });
    const supportBanner = screen.getByRole("status", { name: "Support view" });
    expect(supportBanner).toHaveClass("tideline-hatch-magenta");
    expect(supportBanner).toHaveTextContent("Support view · Provincetown Harbor");
    expect(supportBanner).toHaveTextContent("Superuser");
    expect(supportBanner.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByRole("contentinfo", { name: "Viewer role" })).toHaveTextContent("Seen as Superuser");
    expect(screen.queryByText(/auditor/i)).toBeNull();
  });
});


it("shows actor and subject events in a person logbook and preserves scope while filtering", async () => {
  const reads: URLSearchParams[] = [];
  const counts: URLSearchParams[] = [];
  server.use(
    http.get("*/api/v1/admin/activity", ({ request }) => {
      const q = new URL(request.url).searchParams;
      reads.push(q);
      const items = q.has("before")
        ? [logbookItem(1, { summary: "An older person event", subjectUserId: USER_ID })]
        : [
            logbookItem(3, { summary: "Cap Ahab signed in", actorUserId: USER_ID, actorName: "Cap Ahab" }),
            logbookItem(2, { summary: "Staff updated Cap Ahab", subjectUserId: USER_ID, subjectName: "Cap Ahab" }),
          ];
      return HttpResponse.json({ items, latestRecordedAt: new Date().toISOString(), nextBefore: q.has("before") ? undefined : 2 });
    }),
    http.get("*/api/v1/admin/activity/counts", ({ request }) => {
      counts.push(new URL(request.url).searchParams);
      return HttpResponse.json({ counts: { people: 2 } });
    }),
    http.get("*/api/v1/admin/activity/vessels", () => HttpResponse.json([{ id: "v1", name: "Sea Breeze", ownerName: "Cap Ahab" }])),
  );
  mountHandlers();
  const book = await screen.findByRole("region", { name: "Logbook" });
  expect(await within(book).findByTestId("activity-3")).toHaveTextContent("Cap Ahab signed in");
  expect(within(book).getByTestId("activity-2")).toHaveTextContent("Staff updated Cap Ahab");
  expect(within(book).queryByRole("textbox", { name: "Search customers" })).toBeNull();
  expect(document.title).toContain("User");
  await userEvent.click(within(book).getByRole("button", { name: "Load older" }));
  await within(book).findByText("An older person event");
  expect(reads.at(-1)!.get("before")).toBe("2");
  await userEvent.click(within(book).getByRole("button", { name: /^People/ }));
  await waitFor(() => expect(reads.at(-1)!.get("categories")).toBe("people"));
  await userEvent.selectOptions(within(book).getByRole("combobox", { name: "Vessel" }), "v1");
  await waitFor(() => expect(reads.at(-1)!.get("vessel")).toBe("v1"));
  await userEvent.selectOptions(within(book).getByRole("combobox", { name: "Vessel" }), "");
  await waitFor(() => expect(reads.at(-1)!.has("vessel")).toBe(false));
  expect(reads.every((q) => q.get("person") === USER_ID)).toBe(true);
  expect(counts.length).toBeGreaterThan(0);
  expect(counts.every((q) => q.get("person") === USER_ID && !q.has("categories"))).toBe(true);

});

describe("PersonPage — admin view, the Logbook vessel filter (#826)", () => {
  const unrelated = { ...aVessel, id: "v9", userId: "u9", name: "Stranger", ownerEmail: "x@x.test", ownerName: "Someone Else" };

  it("offers only the vessels that the server links to the person", async () => {
    const asked: (string | null)[] = [];
    server.use(
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([unrelated])),
      http.get("*/api/v1/admin/activity/vessels", ({ request }) => {
        asked.push(new URL(request.url).searchParams.get("person"));
        return HttpResponse.json([
          { id: "v1", name: "Sea Breeze", ownerName: "Cap Ahab" },
          { id: "v2", name: "Past Vessel", ownerName: "" },
        ]);
      }),
    );
    mountHandlers();
    const picker = within(await screen.findByRole("region", { name: "Logbook" })).getByRole("combobox", { name: "Vessel" });
    await within(picker).findByRole("option", { name: "Past Vessel" });
    expect(within(picker).getAllByRole("option").map((o) => o.textContent)).toEqual(["Any vessel", "Sea Breeze · Cap Ahab", "Past Vessel"]);
    expect(asked).toEqual([USER_ID]);
  });

  it("is blank with no vessel choices when nothing links the person to a vessel", async () => {
    server.use(http.get("*/api/v1/admin/vessels", () => HttpResponse.json([unrelated])));
    mountHandlers();
    const picker = within(await screen.findByRole("region", { name: "Logbook" })).getByRole("combobox", { name: "Vessel" });
    await waitFor(() => expect(within(picker).getAllByRole("option").map((o) => o.textContent)).toEqual([""]));
    expect(picker).toHaveValue("");
  });
});

describe("PersonPage — admin view, phone and email", () => {
    const phoneOnly = { id: USER_ID, email: "", phone: "+15085550142", role: "user", status: "active", displayName: "Pat Phone", emailVerified: false, vesselCount: 0 };

    function mountPhoneOnly(handlers: Parameters<typeof server.use> = []) {
      server.use(
        ...handlers, // first, so a test can replace one of the default answers
        http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(phoneOnly)),
        http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
        http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
        http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      );
      renderWithProviders(<PersonPage mode="admin" />, { route: `/console/users/${USER_ID}`, path: "/console/users/:id" });
    }

    it("shows the phone as a formatted tel link, a No account banner with inline AddEmailForm, and a No sign-in yet glyph", async () => {
      mountPhoneOnly();
      const header = await screen.findByRole("banner", { name: "Person overview" });
      const noAccountBanner = screen.getByRole("note", { name: "No account" });
      expect(noAccountBanner).toHaveTextContent("Pat Phone has no account yet.");
      expect(noAccountBanner.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      expect(within(noAccountBanner).getByRole("button", { name: "Add email" })).toHaveClass("bg-tideline-magenta");

      const contact = screen.getByRole("region", { name: "Contact" });
      const link = within(contact).getByRole("link", { name: "(508) 555-0142" });
      expect(link.getAttribute("href")).toBe("tel:+15085550142");
      expect(within(contact).getByText("No email. This person cannot sign in.")).toBeInTheDocument();
      expect(within(header).getByText("No sign-in yet")).toBeInTheDocument();
      expect(header.querySelector('svg[data-state="open"][data-shape="open-ring"]')).toBeInTheDocument();
      expect(document.querySelectorAll("form form")).toHaveLength(0);
    });

    it("adds an email from the No account banner inline AddEmailForm and clears the banner", async () => {
      let sent: Record<string, unknown> | null = null;
      mountPhoneOnly([
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, async ({ request }) => {
          sent = (await request.json()) as Record<string, unknown>;
          return HttpResponse.json({ ...phoneOnly, email: "banner@x.test" });
        }),
      ]);
      const noAccountBanner = await screen.findByRole("note", { name: "No account" });
      await userEvent.type(within(noAccountBanner).getByLabelText("Email"), "banner@x.test");
      await userEvent.click(within(noAccountBanner).getByRole("button", { name: "Add email" }));
      expect(sent).toEqual({ email: "banner@x.test" });
      expect(await screen.findByText("Email added. A link to set a password was sent to banner@x.test.")).toBeInTheDocument();
      await waitFor(() => expect(screen.queryByRole("note", { name: "No account" })).toBeNull());
    });

    it("hides Add email and Edit phone and says why when only the person can change the contact details", async () => {
      const reason = "This person also uses PierKeeper in other towns, so only they can change their contact details.";
      mountPhoneOnly([http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...phoneOnly, contactLockedReason: reason }))]);
      const contact = await screen.findByRole("region", { name: "Contact" });
      expect(await within(contact).findByText(reason)).toBeInTheDocument();
      expect(within(contact).queryByRole("button", { name: "Edit phone" })).toBeNull();
      expect(within(contact).queryByRole("button", { name: "Add email" })).toBeNull();
      expect(within(contact).queryByLabelText("Email")).toBeNull();
      expect(within(contact).getByRole("link", { name: "(508) 555-0142" })).toBeInTheDocument();
      const noAccountBanner = screen.getByRole("note", { name: "No account" });
      expect(within(noAccountBanner).queryByRole("button", { name: "Add email" })).toBeNull();
      expect(within(noAccountBanner).getByText(reason)).toBeInTheDocument();
    });

    it("adds an email, flashes, and shows it in place with the sign-in badge gone", async () => {
      let sent: Record<string, unknown> | null = null;
      mountPhoneOnly([
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, async ({ request }) => {
          sent = (await request.json()) as Record<string, unknown>;
          return HttpResponse.json({ ...phoneOnly, email: "pat@x.test" });
        }),
      ]);
      const contact = await screen.findByRole("region", { name: "Contact" });
      await userEvent.type(within(contact).getByLabelText("Email"), "pat@x.test");
      await userEvent.click(within(contact).getByRole("button", { name: "Add email" }));
      expect(await screen.findByText("Email added. A link to set a password was sent to pat@x.test.")).toBeInTheDocument();
      expect(sent).toEqual({ email: "pat@x.test" });
      await waitFor(() => expect(within(contact).getByRole("link", { name: "pat@x.test" })).toBeInTheDocument());
      expect(within(contact).queryByRole("button", { name: "Add email" })).toBeNull();
      expect(screen.queryByText("No sign-in yet")).toBeNull();
    });

    it("shows a refusal on the email field and keeps the form", async () => {
      mountPhoneOnly([
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, () =>
          HttpResponse.json({ message: "That email already belongs to an account. Ask the person to sign in with it. Accounts are not merged.", field: "email" }, { status: 409 })),
      ]);
      const contact = await screen.findByRole("region", { name: "Contact" });
      await userEvent.type(within(contact).getByLabelText("Email"), "taken@x.test");
      await userEvent.click(within(contact).getByRole("button", { name: "Add email" }));
      expect(await within(contact).findByText(/That email already belongs to an account\./)).toBeInTheDocument();
      expect(within(contact).getByRole("button", { name: "Add email" })).toBeInTheDocument();
    });

    it("edits the phone in place with autosave, SaveStatus, and Done", async () => {
      let sent: Record<string, unknown> | null = null;
      mountPhoneOnly([
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, async ({ request }) => {
          sent = (await request.json()) as Record<string, unknown>;
          return HttpResponse.json({ ...phoneOnly, phone: "+16175550199" });
        }),
      ]);
      const contact = await screen.findByRole("region", { name: "Contact" });
      await userEvent.click(within(contact).getByRole("button", { name: "Edit phone" }));
      expect(within(contact).queryByRole("button", { name: "Save" })).toBeNull();
      const box = within(contact).getByLabelText("Phone");
      await userEvent.clear(box);
      await userEvent.type(box, "617-555-0199");
      await userEvent.tab();
      await waitFor(() => expect(sent).toEqual({ phone: "617-555-0199" }));
      expect(await within(contact).findByText("Saved ✓")).toBeInTheDocument();
      expect(within(contact).getByRole("link", { name: "(617) 555-0199" })).toBeInTheDocument();
      await userEvent.click(within(contact).getByRole("button", { name: "Done" }));
      expect(within(contact).queryByRole("button", { name: "Done" })).toBeNull();
    });

    it("blocks invalid phones inline and retries a server refusal without closing on Done", async () => {
      let puts = 0;
      let failServer = true;
      mountPhoneOnly([
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, () => {
          puts++;
          if (failServer) {
            return HttpResponse.json({ message: "Phone could not be saved.", field: "phone" }, { status: 400 });
          }
          return HttpResponse.json({ ...phoneOnly, phone: "+16175550199" });
        }),
      ]);
      const contact = await screen.findByRole("region", { name: "Contact" });
      await userEvent.click(within(contact).getByRole("button", { name: "Edit phone" }));
      const box = within(contact).getByLabelText("Phone");
      await userEvent.clear(box);
      await userEvent.click(within(contact).getByRole("button", { name: "Done" }));
      expect(await within(contact).findByText("A person needs a phone number or an email address.")).toBeInTheDocument();
      expect(puts).toBe(0);

      await userEvent.type(box, "555-1212");
      await userEvent.tab();
      expect(await within(contact).findByText("Enter a 10-digit phone number, for example 508-555-0142.")).toBeInTheDocument();
      expect(puts).toBe(0);

      await userEvent.clear(box);
      await userEvent.type(box, "617-555-0199");
      await userEvent.click(within(contact).getByRole("button", { name: "Done" }));
      expect((await within(contact).findAllByText("Phone could not be saved.")).length).toBeGreaterThan(0);
      expect(puts).toBe(1);
      expect(within(contact).getByRole("button", { name: "Done" })).toBeInTheDocument();

      failServer = false;
      await userEvent.click(within(contact).getByRole("button", { name: "Retry" }));
      expect(await within(contact).findByText("Saved ✓")).toBeInTheDocument();
      await userEvent.click(within(contact).getByRole("button", { name: "Done" }));
      expect(within(contact).queryByRole("button", { name: "Done" })).toBeNull();
    });
});

describe("PersonPage — 390 px phone layout, Logbook tabs, and card error polish", () => {
  it("renders sticky summary, sorted Needs attention card, 44 px actions, keyboard-navigable tabs, and Logbook filter tabs at 390 px", async () => {
    setViewportWidth(390);
    const activityReads: URLSearchParams[] = [];
    server.use(
      http.get("*/api/v1/auth/me", () =>
        HttpResponse.json({ ...defaultMe, permissions: ["messages.send", "sales.record"] }),
      ),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () =>
        HttpResponse.json({ ...adminUser, phone: "+15085550142" }),
      ),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      http.get("*/api/v1/admin/applications", () =>
        HttpResponse.json([
          {
            id: "a-submitted",
            kind: "point",
            status: "submitted",
            permitTypeName: "Mooring permit",
            reference: "2026-0012",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
          {
            id: "a-offered",
            kind: "",
            status: "offered",
            permitTypeName: "Kayak rack",
            reference: "2026-0011",
            applicantEmail: "boater@x.test",
            applicantName: "Cap Ahab",
            waitlistPosition: 1,
            waitlistSize: 4,
            paymentState: "unbilled",
            balanceCents: 0,
            paidCents: 0,
          },
        ]),
      ),
      http.get("*/api/v1/admin/permits", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/invoices", () =>
        HttpResponse.json([
          {
            id: "inv-25",
            reference: "INV-2026-0031",
            status: "open",
            memo: "",
            issuedAt: "2026-10-01T00:00:00Z",
            totalCents: 2500,
            balanceCents: 2500,
            payments: [],
            holderUserId: USER_ID,
            holderEmail: "boater@x.test",
          },
        ]),
      ),
      http.get("*/api/v1/admin/activity", ({ request }) => {
        const q = new URL(request.url).searchParams;
        activityReads.push(q);
        return HttpResponse.json({
          items: [logbookItem(10, { summary: "Cap Ahab paid $25.00", category: "payments", subjectUserId: USER_ID })],
          latestRecordedAt: new Date().toISOString(),
        });
      }),
      http.get("*/api/v1/admin/activity/counts", () =>
        HttpResponse.json({ counts: { messages: 2, permits: 3, payments: 1 } }),
      ),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const summaryBar = await screen.findByRole("banner", { name: "Person summary bar" });
    expect(within(summaryBar).getByRole("link", { name: "← People" })).toHaveClass("min-h-11");
    expect(within(summaryBar).getByText("Cap Ahab")).toBeInTheDocument();
    expect(within(summaryBar).getByText("$25.00")).toHaveClass("tideline-tabular", "text-tideline-magenta");

    const needsCard = screen.getByRole("region", { name: "Needs attention" });
    const header = screen.getByRole("banner", { name: "Person overview" });
    expect(needsCard.compareDocumentPosition(header) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Urgent items are ordered: unpaid balance -> offered waitlist -> pending action.
    const urgentItems = within(needsCard).getAllByRole("listitem");
    expect(urgentItems).toHaveLength(3);
    expect(urgentItems[0]).toHaveTextContent("$25.00 due");
    expect(urgentItems[0]).toHaveTextContent("INV-2026-0031");
    expect(urgentItems[1]).toHaveTextContent("Kayak rack · Offered");
    expect(urgentItems[2]).toHaveTextContent("Mooring permit");

    const recordPayLink = within(urgentItems[0]).getByRole("link", { name: "Record payment" });
    expect(recordPayLink).toHaveClass("bg-tideline-magenta", "min-h-11");
    expect(recordPayLink).toHaveAttribute("href", "/console/invoices/inv-25");

    // Phone quick actions meet 44 px (min-h-11) with Chart magenta on primary actions.
    expect(within(header).getByRole("link", { name: "Call (508) 555-0142" })).toHaveClass("min-h-11");
    expect(within(header).getByRole("button", { name: "Message" })).toHaveClass("bg-tideline-magenta", "min-h-11");
    expect(within(header).getByRole("link", { name: "Issue a permit" })).toHaveClass("bg-tideline-magenta", "min-h-11");

    // 390 px tabs: Overview -> Logbook -> Details via keyboard navigation.
    const tablist = screen.getByRole("tablist", { name: "Person sections" });
    const overviewTab = within(tablist).getByRole("tab", { name: "Overview" });
    const logbookTab = within(tablist).getByRole("tab", { name: "Logbook" });
    const detailsTab = within(tablist).getByRole("tab", { name: "Details" });
    expect(overviewTab).toHaveAttribute("aria-selected", "true");
    expect(overviewTab).toHaveClass("min-h-11");
    expect(logbookTab).toHaveClass("min-h-11");
    expect(detailsTab).toHaveClass("min-h-11");
    const permitsCard = screen.getByRole("region", { name: "Permits & waitlists" });
    expect(permitsCard).toBeInTheDocument();
    expect(within(permitsCard).getByRole("link", { name: "+ Issue a permit" })).toHaveAttribute(
      "href",
      `/console/issue?customer=${USER_ID}`,
    );
    expect(within(permitsCard).getByRole("link", { name: "+ Issue a permit" })).toHaveClass(
      "bg-tideline-magenta",
      "min-h-11",
    );
    expect(screen.queryByRole("region", { name: "Logbook" })).toBeNull();

    overviewTab.focus();
    await user.keyboard("{ArrowRight}");
    expect(logbookTab).toHaveAttribute("aria-selected", "true");
    expect(logbookTab).toHaveFocus();

    const book = await screen.findByRole("region", { name: "Logbook" });
    const filterTabs = within(book).getByRole("tablist", { name: "Filter logbook" });
    const messagesTab = within(filterTabs).getByRole("tab", { name: /^Messages/ });
    const permitsTab = within(filterTabs).getByRole("tab", { name: /^Permits/ });
    const paymentsTab = within(filterTabs).getByRole("tab", { name: /^Payments/ });
    await user.click(messagesTab);
    await waitFor(() => expect(activityReads.at(-1)?.get("categories")).toBe("messages"));
    await user.keyboard("{ArrowRight}");
    expect(permitsTab).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(activityReads.at(-1)?.get("categories")).toBe("permits"));
    await user.click(paymentsTab);
    await waitFor(() => expect(activityReads.at(-1)?.get("categories")).toBe("payments"));

    // Navigate to Details tab and verify ProfileForm edits without nested <form> tags.
    logbookTab.focus();
    await user.keyboard("{ArrowRight}");
    expect(detailsTab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("region", { name: "Contact" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Profile" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Documents" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit profile" }));
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("renders DocumentsBox on /console/users/:id with admin downloadUrl, expired policy StateGlyph, and zero /documents/mine calls", async () => {
    let mineCalls = 0;
    server.use(
      http.get("*/api/v1/documents/mine", () => {
        mineCalls++;
        return HttpResponse.json([]);
      }),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      http.get(`*/api/v1/admin/users/${USER_ID}/documents`, () =>
        HttpResponse.json([
          {
            id: "doc-admin-1",
            filename: "ahab-expired-certificate.pdf",
            contentType: "application/pdf",
            sizeBytes: 8192,
            expiryDate: null,
            createdAt: "2024-01-05T12:00:00Z",
            finalizedAt: "2024-01-10T12:00:00Z",
            downloadUrl: "/provincetown/api/v1/admin/documents/doc-admin-1",
            sources: [
              { kind: "insurance", label: "Insurance: Nantucket Mutual", recordId: POLICY_ID },
              { kind: "vessel", label: "Vessel: Sea Breeze", recordId: "v1" },
            ],
            insurancePolicy: {
              id: POLICY_ID,
              insuredName: "Ahab Fisheries LLC",
              provider: "Nantucket Mutual",
              policyNumber: "POL-42",
              effectiveDate: "2024-01-01",
              expiryDate: "2024-12-31",
            },
          },
        ]),
      ),
    );

    renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const docsRegion = await screen.findByRole("region", { name: "Documents" });
    const link = await within(docsRegion).findByRole("link", {
      name: "ahab-expired-certificate.pdf",
    });
    expect(link).toHaveAttribute(
      "href",
      "/provincetown/api/v1/admin/documents/doc-admin-1",
    );
    expect(within(docsRegion).getByText("Insurance: Nantucket Mutual")).toBeInTheDocument();
    expect(within(docsRegion).getByText("Vessel: Sea Breeze")).toBeInTheDocument();
    expect(
      docsRegion.querySelector('svg[data-state="lapses_soon"][data-shape="ringed-dot"]'),
    ).toBeInTheDocument();
    expect(within(docsRegion).getByText("Expired Dec 31, 2024")).toHaveClass(
      "tideline-tabular",
    );
    expect(within(docsRegion).queryByText("555-1212")).toBeNull();
    expect(mineCalls).toBe(0);
  });

  it("surfaces MemberPermissions inline ErrorResponse when loading or saving fails", async () => {
    let failGet = true;
    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...adminUser, role: "admin" })),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.get(`*/api/v1/admin/users/${USER_ID}/permissions`, () =>
        failGet
          ? HttpResponse.json({ message: "Permissions unavailable right now." }, { status: 503 })
          : HttpResponse.json({
              role: "admin",
              permissions: [
                {
                  key: "messages.send",
                  label: "Send messages to customers",
                  description: "Email or notify customers.",
                  granted: false,
                  canChange: true,
                },
              ],
            }),
      ),
      http.put(`*/api/v1/admin/users/${USER_ID}/permissions`, () =>
        HttpResponse.json({ message: "Cannot update permission now.", field: "permissions" }, { status: 400 }),
      ),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const permsCard = await screen.findByRole("region", { name: "Permissions" });
    expect(within(permsCard).getByRole("alert")).toHaveTextContent("Permissions unavailable right now.");

    failGet = false;
    await user.click(within(permsCard).getByRole("button", { name: "Try again" }));
    const checkbox = await within(permsCard).findByRole("checkbox", { name: /Send messages to customers/ });
    await user.click(checkbox);
    expect(await within(permsCard).findByRole("alert")).toHaveTextContent("Cannot update permission now.");
  });

  it("mounts combined BillingBox instead of separate Invoices and Account sections and avoids $0.00 when invoices fail", async () => {
    let failInvoices = true;
    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.get(`*/api/v1/admin/users/${USER_ID}/account`, () =>
        HttpResponse.json({
          allowed: true,
          limitCents: 20000,
          unbilledCents: 500,
          unbilledCount: 1,
          unpaidCents: 1500,
          lines: [
            {
              id: "chg-1",
              description: "Ice × 1",
              amountCents: 500,
              quantity: 1,
              unitPriceCents: 500,
              productId: "prod-ice",
              createdAt: "2026-10-08T15:00:00Z",
            },
          ],
        }),
      ),
      http.get("*/api/v1/admin/invoices", () =>
        failInvoices
          ? HttpResponse.json({ message: "Billing records unavailable." }, { status: 500 })
          : HttpResponse.json([
              {
                id: "inv-25",
                reference: "INV-2026-0031",
                status: "open",
                memo: "",
                issuedAt: "2026-10-01T00:00:00Z",
                totalCents: 2500,
                balanceCents: 2500,
                payments: [],
                holderUserId: USER_ID,
                holderEmail: "boater@x.test",
              },
            ]),
      ),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const billing = await screen.findByRole("region", { name: "Billing" });
    expect(await within(billing).findByText("Buying on account")).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Invoices" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Account" })).toBeNull();
    expect(within(billing).getByRole("alert")).toHaveTextContent("Billing records unavailable.");
    expect(within(billing).queryByText("Current balance")).toBeNull();
    expect(within(billing).queryByText("$0.00")).toBeNull();

    const header = screen.getByRole("banner", { name: "Person overview" });
    expect(within(header).getByText("Unavailable")).toBeInTheDocument();
    expect(within(header).getByText("Billing unavailable")).toBeInTheDocument();
    expect(within(header).queryByText("$0.00 due")).toBeNull();

    failInvoices = false;
    await user.click(within(billing).getByRole("button", { name: "Retry" }));
    expect(await within(billing).findByRole("link", { name: "INV-2026-0031" })).toBeInTheDocument();
    expect(within(billing).getByText("Current balance")).toBeInTheDocument();
    expect(within(header).getByText("$25.00 due")).toBeInTheDocument();
  });
});

describe("PersonPage — embedded PersonComposer", () => {
  const OTHER_ID = "33333333-3333-3333-3333-333333333333";

  it("embeds PersonComposer for authorized admins, sends with a hidden subject, and omits attachments and Ask for a reply", async () => {
    const sent: unknown[] = [];
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["messages.send"] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([aVessel])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      http.post("*/api/v1/admin/messages", async ({ request }) => {
        const payload = await request.json();
        sent.push(payload);
        return HttpResponse.json(
          {
            id: "b1",
            senderEmail: defaultMe.email,
            subject: "Message from Provincetown Harbor",
            body: "Bring proof of insurance.",
            channels: ["email", "in_app"],
            audienceSummary: "1 person picked by hand",
            recipientCount: 1,
            createdAt: "2026-10-10T12:00:00Z",
            pending: 1,
            sent: 1,
            failed: 0,
            skipped: 0,
          },
          { status: 202 },
        );
      }),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const section = await screen.findByRole("region", { name: "Message Cap Ahab" });
    expect(screen.queryByRole("link", { name: "Send a message" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Message" })).toBeNull();
    expect(within(section).queryByLabelText(/Subject/i)).toBeNull();
    expect(within(section).queryByLabelText(/Ask for a reply/i)).toBeNull();
    expect(within(section).queryByText(/Add photos/i)).toBeNull();

    const emailBox = within(section).getByRole("checkbox", { name: "Email" });
    const inAppBox = within(section).getByRole("checkbox", { name: "In app" });
    const smsBox = within(section).getByRole("checkbox", { name: /SMS/i });
    expect(emailBox).toBeChecked();
    expect(inAppBox).toBeChecked();
    expect(smsBox).toBeDisabled();
    expect(smsBox).not.toBeChecked();

    // The checkboxes show the delivery. No sentence repeats them (#827).
    expect(within(section).queryByText(/gets this by/)).toBeNull();
    await user.click(emailBox);
    expect(within(section).queryByText(/gets this by/)).toBeNull();
    await user.click(inAppBox);
    expect(within(section).getByText("Choose at least one way to send it.")).toBeInTheDocument();
    await user.click(emailBox);
    await user.click(inAppBox);
    expect(within(section).queryByText("Choose at least one way to send it.")).toBeNull();

    const sendBtn = within(section).getByRole("button", { name: "Send to Cap Ahab" });
    expect(sendBtn).toHaveClass("bg-tideline-magenta", "min-h-11");
    expect(sendBtn).toBeDisabled();

    const messageInput = within(section).getByLabelText("Message");
    await user.type(messageInput, "Bring proof of insurance.");
    expect(sendBtn).toBeEnabled();
    await user.click(sendBtn);

    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({
      subject: "Message from Provincetown Harbor",
      body: "Bring proof of insurance.",
      channels: ["email", "in_app"],
      audience: { userIds: [USER_ID] },
    });
    await waitFor(() => expect(messageInput).toHaveValue(""));
    expect(await screen.findByText("Message sent to Cap Ahab.")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("sends email to an unclaimed person with an email address and activates SMS when the text sender is active", async () => {
    const sent: unknown[] = [];
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["messages.send"] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () =>
        HttpResponse.json({ ...adminUser, emailVerified: false, phone: "+15085550142" }),
      ),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.get("*/api/v1/admin/messages/channels", () =>
        HttpResponse.json([
          { key: "email", label: "Email", available: true, description: "Email" },
          { key: "in_app", label: "In the app", available: true, description: "In app" },
          { key: "sms", label: "Text message", available: true, description: "Text" },
        ]),
      ),
      http.post("*/api/v1/admin/messages", async ({ request }) => {
        sent.push(await request.json());
        return HttpResponse.json(
          {
            id: "b2",
            senderEmail: defaultMe.email,
            subject: "Message from Provincetown Harbor",
            body: "Your mooring permit is ready.",
            channels: ["email", "in_app", "sms"],
            audienceSummary: "1 person picked by hand",
            recipientCount: 1,
            createdAt: "2026-10-10T12:00:00Z",
            pending: 2,
            sent: 1,
            failed: 0,
            skipped: 0,
          },
          { status: 202 },
        );
      }),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const section = await screen.findByRole("region", { name: "Message Cap Ahab" });
    const smsBox = await within(section).findByRole("checkbox", { name: "SMS" });
    expect(smsBox).toBeEnabled();
    await user.click(smsBox);
    expect(smsBox).toBeChecked();
    expect(within(section).getByText(/^Text: \d+ of 640 characters\.$/)).toBeInTheDocument();
    expect(within(section).queryByText(/gets this by/)).toBeNull();

    await user.type(within(section).getByLabelText("Message"), "Your mooring permit is ready.");
    await user.click(within(section).getByRole("button", { name: "Send to Cap Ahab" }));

    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toEqual({
      subject: "Message from Provincetown Harbor",
      body: "Your mooring permit is ready.",
      channels: ["email", "in_app", "sms"],
      audience: { userIds: [USER_ID] },
    });
  });

  it("hides composer inputs and shows the reason for missing email, blocked account, or missing permission", async () => {
    const phoneOnly = { ...adminUser, email: "", phone: "+15085550142", displayName: "Pat Phone", emailVerified: false };
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["messages.send"] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(phoneOnly)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.put(`*/api/v1/admin/users/${USER_ID}/contact`, () =>
        HttpResponse.json({ ...phoneOnly, email: "pat@x.test" }),
      ),
    );

    const first = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const missingEmailSection = await screen.findByRole("region", { name: "Message Pat Phone" });
    expect(within(missingEmailSection).getByText(/No email address\./)).toBeInTheDocument();
    expect(within(missingEmailSection).queryByLabelText("Message")).toBeNull();
    expect(within(missingEmailSection).queryByRole("button", { name: /Send to/ })).toBeNull();

    // Adding an email activates the composer in place.
    const noAccountBanner = screen.getByRole("note", { name: "No account" });
    await first.user.type(within(noAccountBanner).getByLabelText("Email"), "pat@x.test");
    await first.user.click(within(noAccountBanner).getByRole("button", { name: "Add email" }));
    expect(await within(missingEmailSection).findByLabelText("Message")).toBeInTheDocument();
    first.unmount();

    // Blocked account hides inputs.
    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json({ ...adminUser, status: "deactivated" })),
    );
    const blockedView = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });
    const blockedSection = await screen.findByRole("region", { name: "Message Cap Ahab" });
    expect(within(blockedSection).getByText(/account is blocked in Provincetown Harbor/i)).toBeInTheDocument();
    expect(within(blockedSection).queryByLabelText("Message")).toBeNull();
    blockedView.unmount();

    // Missing messages.send permission hides inputs.
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: [] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
    );
    renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });
    const unpermittedSection = await screen.findByRole("region", { name: "Message Cap Ahab" });
    expect(within(unpermittedSection).getByText(/do not have permission to send messages/i)).toBeInTheDocument();
    expect(within(unpermittedSection).queryByLabelText("Message")).toBeNull();
  });

  it("keeps draft text for retry when POST /admin/messages returns an inline ErrorResponse", async () => {
    let attempts = 0;
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["messages.send"] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
      http.post("*/api/v1/admin/messages", () => {
        attempts++;
        if (attempts === 1) {
          return HttpResponse.json(
            { message: "Nobody matches the people you chose. Change the filters and try again.", field: "audience" },
            { status: 400 },
          );
        }
        return HttpResponse.json(
          {
            id: "b3",
            senderEmail: defaultMe.email,
            subject: "Message from Provincetown Harbor",
            body: "Check your mooring line.",
            channels: ["email", "in_app"],
            audienceSummary: "1 person picked by hand",
            recipientCount: 1,
            createdAt: "2026-10-10T12:00:00Z",
            pending: 1,
            sent: 1,
            failed: 0,
            skipped: 0,
          },
          { status: 202 },
        );
      }),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const section = await screen.findByRole("region", { name: "Message Cap Ahab" });
    const textarea = within(section).getByLabelText("Message");
    const sendBtn = within(section).getByRole("button", { name: "Send to Cap Ahab" });

    await user.type(textarea, "Check your mooring line.");
    await user.click(sendBtn);

    expect(await within(section).findByRole("alert")).toHaveTextContent(
      "Nobody matches the people you chose. Change the filters and try again.",
    );
    expect(textarea).toHaveValue("Check your mooring line.");
    expect(sendBtn).toBeEnabled();

    await user.click(sendBtn);
    await waitFor(() => expect(attempts).toBe(2));
    await waitFor(() => expect(textarea).toHaveValue(""));
    expect(within(section).queryByRole("alert")).toBeNull();
  });

  it("clears draft text when navigating to another person and lets 390 px Message button jump to the composer", async () => {
    setViewportWidth(390);
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, permissions: ["messages.send"] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${OTHER_ID}`, () =>
        HttpResponse.json({ ...adminUser, id: OTHER_ID, displayName: "Starbuck Mate", email: "starbuck@x.test" }),
      ),
      http.get("*/api/v1/admin/users/:id/vessels", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/users/:id/insurance", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/users/:id/profile", () => HttpResponse.json({ fields: [], values: {} })),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route
          path="/console/users/:id"
          element={
            <>
              <Link to={`/console/users/${OTHER_ID}`}>Next person</Link>
              <PersonPage mode="admin" />
            </>
          }
        />
      </Routes>,
      { route: `/console/users/${USER_ID}` },
    );

    const header = await screen.findByRole("banner", { name: "Person overview" });
    await user.click(within(header).getByRole("button", { name: "Message" }));

    const firstSection = await screen.findByRole("region", { name: "Message Cap Ahab" });
    const firstInput = within(firstSection).getByLabelText("Message");
    expect(firstInput).toHaveFocus();
    expect(within(firstSection).getByRole("button", { name: "Send to Cap Ahab" })).toHaveClass(
      "bg-tideline-magenta",
      "min-h-11",
    );
    await user.type(firstInput, "Stale draft for Ahab");
    expect(firstInput).toHaveValue("Stale draft for Ahab");

    await user.click(screen.getByRole("link", { name: "Next person" }));
    const nextSection = await screen.findByRole("region", { name: "Message Starbuck Mate" });
    expect(within(nextSection).getByLabelText("Message")).toHaveValue("");
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("renders VesselsBox with verified role badges, Tender to <Parent> badges, expanded tender links, and FormShell + Link tender on 390 px mobile", async () => {
    setViewportWidth(390);
    const parentV = {
      ...aVessel,
      id: "v1",
      name: "Blue Heron",
      fieldValues: { registration_number: "MS 4821 AB" },
      roles: [
        { role: "Manager", identityId: USER_ID, userId: USER_ID, displayName: "Cap Ahab", email: "boater@x.test", verified: true },
      ],
    };
    const tenderV = {
      ...aVessel,
      id: "v2",
      name: "Pip",
      typeName: "Dinghy",
      lengthFt: 9,
      commercial: false,
      insurancePolicyId: null,
      fieldValues: {},
      roles: [
        { role: "Associate", identityId: USER_ID, userId: USER_ID, displayName: "Cap Ahab", email: "boater@x.test", verified: true },
      ],
    };
    const link = {
      id: "tl-p1",
      parentVesselId: "v1",
      parentVesselName: "Blue Heron",
      parentVesselTypeName: "Powerboat",
      parentVesselLengthFt: 24,
      parentVesselRemovedAt: null,
      tenderVesselId: "v2",
      tenderVesselName: "Pip",
      tenderVesselTypeName: "Dinghy",
      tenderVesselLengthFt: 9,
      tenderVesselRemovedAt: null,
      startAt: "2026-05-01T00:00:00Z",
      endAt: null,
      active: true,
      sourceKind: "staff_entry",
      sourceRef: null,
      recordedAt: "2026-05-01T12:00:00Z",
    };

    server.use(
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(adminUser)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([parentV, tenderV])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([aPolicy])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json(aProfile)),
      http.get("*/api/v1/admin/vessels/v1/tender-links", () =>
        HttpResponse.json({ vesselId: "v1", tenders: [link], parentVessels: [] }),
      ),
      http.get("*/api/v1/admin/vessels/v2/tender-links", () =>
        HttpResponse.json({ vesselId: "v2", tenders: [], parentVessels: [link] }),
      ),
    );

    const { user } = renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });

    const tablist = await screen.findByRole("tablist", { name: "Person sections" });
    await user.click(within(tablist).getByRole("tab", { name: "Details" }));

    const vesselsRegion = await screen.findByRole("region", { name: "Vessels" });
    expect(within(vesselsRegion).getByText("Manager")).toBeInTheDocument();
    expect(within(vesselsRegion).getByText("Associate")).toBeInTheDocument();
    expect(await within(vesselsRegion).findByText("Tender to Blue Heron")).toBeInTheDocument();
    expect(within(vesselsRegion).queryByText("Owner")).toBeNull();
    expect(within(vesselsRegion).getByRole("button", { name: "+ Link tender" })).toHaveClass("min-h-11");

    await user.click(within(vesselsRegion).getByRole("button", { name: /Pip/i }));
    expect(await within(vesselsRegion).findByRole("link", { name: "Blue Heron" })).toHaveAttribute(
      "href",
      "/console/vessels/v1",
    );
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});

describe("PersonPage — password setup invitations (#169)", () => {
  const unclaimedUser = {
    ...adminUser,
    email: "maria@x.test",
    displayName: "Maria Costa",
    emailVerified: false,
    canInvite: true,
  };

  function mountInviteTarget(userPayload: Record<string, unknown>, extraHandlers: Parameters<typeof server.use> = []) {
    server.use(
      ...extraHandlers,
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(userPayload)),
      http.get(`*/api/v1/admin/users/${USER_ID}/vessels`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/insurance`, () => HttpResponse.json([])),
      http.get(`*/api/v1/admin/users/${USER_ID}/profile`, () => HttpResponse.json({ fields: [], values: {} })),
    );
    return renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });
  }

  it("sends an invitation for an eligible unclaimed person (including cross-town) with loading state, immediate cooldown update, and Logbook refresh", async () => {
    setViewportWidth(1440);
    let inviteCalls = 0;
    let activityCalls = 0;
    let resolveInvite!: () => void;
    const inviteGate = new Promise<void>((resolve) => {
      resolveInvite = resolve;
    });

    const { user } = mountInviteTarget(
      {
        ...unclaimedUser,
        contactLockedReason:
          "This person also uses PierKeeper in other towns, so only they can change their contact details.",
      },
      [
        http.get("*/api/v1/admin/activity", () => {
          activityCalls++;
          return HttpResponse.json({
            items:
              activityCalls > 1
                ? [logbookItem(42, { summary: "Test Admin sent an invitation to Maria Costa", category: "people", subjectUserId: USER_ID })]
                : [],
            latestRecordedAt: new Date().toISOString(),
          });
        }),
        http.post(`*/api/v1/admin/users/${USER_ID}/invite`, async () => {
          inviteCalls++;
          await inviteGate;
          return HttpResponse.json({
            sent: true,
            cooldownUntil: "2026-12-16T02:15:00Z",
          });
        }),
      ],
    );

    const header = await screen.findByRole("banner", { name: "Person overview" });
    expect(within(header).getByText("No account")).toBeInTheDocument();

    const banner = screen.getByRole("note", { name: "No account" });
    expect(banner).toHaveTextContent("Maria Costa has no account yet.");
    expect(banner).toHaveTextContent("maria@x.test");
    const inviteBtn = within(banner).getByRole("button", { name: "Send an invitation" });
    expect(inviteBtn).toHaveClass("bg-tideline-magenta");
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const clickPromise = user.click(inviteBtn);
    const sendingBtn = await within(banner).findByRole("button", { name: "Sending…" });
    expect(sendingBtn).toBeDisabled();

    resolveInvite();
    await clickPromise;

    expect(inviteCalls).toBe(1);
    expect(await screen.findByText("Invitation sent to maria@x.test.")).toBeInTheDocument();
    await waitFor(() => expect(banner).toHaveTextContent("Invitation sent."));
    expect(banner).toHaveTextContent(/Wait 15 minutes before sending another/);
    expect(within(banner).queryByRole("button", { name: "Send an invitation" })).toBeNull();
    expect(await screen.findByText("Test Admin sent an invitation to Maria Costa")).toBeInTheDocument();
  });

  it("offers inline Add email for missing-email people and transitions to cooldown after adding email", async () => {
    const { user } = mountInviteTarget(
      {
        ...unclaimedUser,
        email: "",
        phone: "+15085550142",
        canInvite: false,
        inviteBlockedReason: "missing_email",
      },
      [
        http.put(`*/api/v1/admin/users/${USER_ID}/contact`, () =>
          HttpResponse.json({
            ...unclaimedUser,
            email: "added@x.test",
            phone: "+15085550142",
            canInvite: false,
            inviteBlockedReason: "cooldown",
            inviteCooldownUntil: "2026-12-16T02:30:00Z",
          }),
        ),
      ],
    );

    const banner = await screen.findByRole("note", { name: "No account" });
    expect(within(banner).queryByRole("button", { name: "Send an invitation" })).toBeNull();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    await user.type(within(banner).getByLabelText("Email"), "added@x.test");
    await user.click(within(banner).getByRole("button", { name: "Add email" }));

    await waitFor(() => expect(banner).toHaveTextContent("Invitation sent."));
    expect(banner).toHaveTextContent("added@x.test");
    expect(banner).toHaveTextContent(/Wait 15 minutes before sending another/);
    expect(within(banner).queryByRole("button", { name: "Send an invitation" })).toBeNull();
  });

  it.each([
    {
      label: "cooldown",
      payload: {
        ...unclaimedUser,
        canInvite: false,
        inviteBlockedReason: "cooldown",
        inviteCooldownUntil: "2026-12-16T02:45:00Z",
      },
      expectedText: /An invitation was already sent to maria@x\.test\..*Wait 15 minutes before sending another/,
      expectBlockedBanner: false,
    },
    {
      label: "member_deactivated",
      payload: {
        ...unclaimedUser,
        status: "deactivated",
        canInvite: false,
        inviteBlockedReason: "member_deactivated",
      },
      expectedText: /blocked in Provincetown Harbor\. Unblock them first/i,
      expectBlockedBanner: true,
    },
    {
      label: "identity_deactivated",
      payload: {
        ...unclaimedUser,
        canInvite: false,
        inviteBlockedReason: "identity_deactivated",
      },
      expectedText: /Cannot send an invitation because this account is deactivated\./,
      expectBlockedBanner: false,
    },
    {
      label: "login_locked",
      payload: {
        ...unclaimedUser,
        canInvite: false,
        inviteBlockedReason: "login_locked",
      },
      expectedText: /temporarily locked/i,
      expectBlockedBanner: false,
    },
  ])("explains ineligible state $label inline without Send an invitation button", async ({ payload, expectedText, expectBlockedBanner }) => {
    mountInviteTarget(payload);
    const banner = await screen.findByRole("note", { name: "No account" });
    expect(banner).toHaveTextContent(expectedText);
    expect(within(banner).queryByRole("button", { name: "Send an invitation" })).toBeNull();
    if (expectBlockedBanner) {
      expect(screen.getByRole("note", { name: "Blocked account" })).toBeInTheDocument();
    }
  });

  it("omits the No account banner and invite action for an already claimed account", async () => {
    mountInviteTarget({
      ...adminUser,
      canInvite: false,
      inviteBlockedReason: "already_claimed",
    });
    await screen.findByRole("banner", { name: "Person overview" });
    expect(screen.queryByRole("note", { name: "No account" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Send an invitation" })).toBeNull();
  });

  it("shows an inline error with Retry on failure and recovers on retry, and handles 429 cooldown", async () => {
    let attempts = 0;
    const { user } = mountInviteTarget(unclaimedUser, [
      http.post(`*/api/v1/admin/users/${USER_ID}/invite`, () => {
        attempts++;
        if (attempts === 1) {
          return HttpResponse.json({ message: "Email delivery failed. Try again." }, { status: 500 });
        }
        return HttpResponse.json({ sent: true, cooldownUntil: "2026-12-16T03:00:00Z" });
      }),
    ]);

    const banner = await screen.findByRole("note", { name: "No account" });
    await user.click(within(banner).getByRole("button", { name: "Send an invitation" }));

    const alert = await within(banner).findByRole("alert");
    expect(alert).toHaveTextContent("Email delivery failed. Try again.");
    const retryBtn = within(alert).getByRole("button", { name: "Retry" });
    expect(retryBtn).toHaveClass("min-h-11");

    await user.click(retryBtn);
    await waitFor(() => expect(attempts).toBe(2));
    await waitFor(() => expect(banner).toHaveTextContent("Invitation sent."));
    expect(within(banner).queryByRole("alert")).toBeNull();
  });

  it("transitions immediately to cooldown state when the server answers 429", async () => {
    const { user } = mountInviteTarget(unclaimedUser, [
      http.post(`*/api/v1/admin/users/${USER_ID}/invite`, () =>
        HttpResponse.json(
          {
            message: "An invitation was sent recently. Wait 15 minutes before sending another.",
            field: "invite",
            cooldownUntil: "2026-12-16T03:15:00Z",
          },
          { status: 429 },
        ),
      ),
    ]);

    const banner = await screen.findByRole("note", { name: "No account" });
    await user.click(within(banner).getByRole("button", { name: "Send an invitation" }));

    await waitFor(() => expect(banner).toHaveTextContent("An invitation was already sent to maria@x.test."));
    expect(within(banner).queryByRole("button", { name: "Send an invitation" })).toBeNull();
  });

  it("keeps 44 px (min-h-11) touch targets at 390 px phone width with zero nested forms, and hides invite controls for non-admin personal view", async () => {
    setViewportWidth(390);
    const phoneView = mountInviteTarget(unclaimedUser);
    const banner = await screen.findByRole("note", { name: "No account" });
    expect(within(banner).getByRole("button", { name: "Send an invitation" })).toHaveClass(
      "bg-tideline-magenta",
      "min-h-11",
    );
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    phoneView.unmount();

    // Missing email on 390 px phone width keeps 44 px Add email button.
    const phoneMissingEmail = mountInviteTarget({
      ...unclaimedUser,
      email: "",
      phone: "+15085550142",
      canInvite: false,
      inviteBlockedReason: "missing_email",
    });
    const missingBanner = await screen.findByRole("note", { name: "No account" });
    expect(within(missingBanner).getByRole("button", { name: "Add email" })).toHaveClass(
      "bg-tideline-magenta",
      "min-h-11",
    );
    expect(document.querySelectorAll("form form")).toHaveLength(0);
    phoneMissingEmail.unmount();

    // Non-admin viewer denied on admin route (403 -> Person not found, no invite control).
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user", permissions: [] })),
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => new HttpResponse(null, { status: 403 })),
    );
    renderWithProviders(<PersonPage mode="admin" />, {
      route: `/console/users/${USER_ID}`,
      path: "/console/users/:id",
    });
    expect(await screen.findByRole("heading", { name: "Person not found" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send an invitation" })).toBeNull();
  });

  it("clears the invitation alert after a 409 blocked reload and inline Unblock", async () => {
    let currentUser: Record<string, unknown> = { ...unclaimedUser };
    let inviteCalls = 0;
    let reactivateCalls = 0;

    const { user } = mountInviteTarget(unclaimedUser, [
      http.get(`*/api/v1/admin/users/${USER_ID}`, () => HttpResponse.json(currentUser)),
      http.post(`*/api/v1/admin/users/${USER_ID}/invite`, () => {
        inviteCalls++;
        currentUser = {
          ...unclaimedUser,
          status: "deactivated",
          canInvite: false,
          inviteBlockedReason: "member_deactivated",
        };
        return HttpResponse.json(
          {
            message: "This person is blocked in this town. Unblock them before sending an invitation.",
            field: "status",
          },
          { status: 409 },
        );
      }),
      http.post(`*/api/v1/admin/users/${USER_ID}/reactivate`, () => {
        reactivateCalls++;
        currentUser = {
          ...unclaimedUser,
          status: "active",
          canInvite: true,
        };
        return new HttpResponse(null, { status: 204 });
      }),
    ]);

    const initialBanner = await screen.findByRole("note", { name: "No account" });
    await user.click(within(initialBanner).getByRole("button", { name: "Send an invitation" }));

    await waitFor(() => expect(inviteCalls).toBe(1));
    const blockedBanner = await screen.findByRole("note", { name: "Blocked account" });
    await waitFor(() =>
      expect(screen.getByRole("note", { name: "No account" })).toHaveTextContent(
        /blocked in Provincetown Harbor\. Unblock them first/i,
      ),
    );
    expect(
      within(screen.getByRole("note", { name: "No account" })).queryByRole("button", { name: "Send an invitation" }),
    ).toBeNull();

    await user.click(within(blockedBanner).getByRole("button", { name: "Unblock" }));

    await waitFor(() => expect(reactivateCalls).toBe(1));
    await waitFor(() => expect(screen.queryByRole("note", { name: "Blocked account" })).toBeNull());
    const freshBanner = await screen.findByRole("note", { name: "No account" });
    expect(await within(freshBanner).findByRole("button", { name: "Send an invitation" })).toBeInTheDocument();
    expect(within(freshBanner).queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});
